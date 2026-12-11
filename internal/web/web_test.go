package web

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"trip-sitter/internal/feedback"
	"trip-sitter/internal/intent"
	"trip-sitter/internal/model"
	"trip-sitter/internal/review"
	"trip-sitter/internal/reviewer"
	"trip-sitter/internal/rules"
	"trip-sitter/internal/workspace"
)

func testRound(t *testing.T) (*review.Round, string) {
	t.Helper()
	return &review.Round{
		N:        1,
		Requests: []model.Request{{ID: "r001", Method: "POST", Path: "/checkout"}},
		Changes: []model.Change{{
			Key: "k1", RequestID: "r001", Endpoint: "POST /checkout", Kind: "changed",
			Path: "/total", Base: "90", Head: "85", Relevance: "high", New: true,
		}},
		Intents:     []intent.Intent{{ID: "sconto-15", Title: "Sconto 15%"}},
		ByIntent:    map[string][]intent.Hunk{"sconto-15": {{File: "backend/pricing.py", Start: 3, End: 4, Text: "+RATE = 0.15"}}},
		Undeclared:  []intent.Hunk{{File: "backend/main.py", Start: 10, End: 12, Text: "+created = 1"}},
		Components:  []string{"Cart"},
		FrontendDir: "frontend",
		BackendDir:  "backend",
	}, t.TempDir()
}

func do(t *testing.T, h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if l, ok := h.(*Live); ok { // Live accetta solo il proprio indirizzo come Host
		req.Host = l.ln.Addr().String()
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestApprove(t *testing.T) {
	r, stateDir := testRound(t)
	rec := do(t, Handler(stateDir, r, nil, make(chan string, 1)), http.MethodPost, "/api/approve", `{"key":"k1","round":1}`)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("approve = %d: %s", rec.Code, rec.Body.String())
	}
	approved, err := review.Approved(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	if !approved["k1"] {
		t.Fatalf("k1 non approvata: %v", approved)
	}
}

func TestApproveUnknownKey(t *testing.T) {
	r, stateDir := testRound(t)
	rec := do(t, Handler(stateDir, r, nil, make(chan string, 1)), http.MethodPost, "/api/approve", `{"key":"nope","round":1}`)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("approve con key sconosciuta = %d, atteso 404", rec.Code)
	}
}

// La forma con key segue il round come quella con group: un'approvazione da una pagina vecchia non passa.
func TestApproveKeyNeedsRound(t *testing.T) {
	r, stateDir := testRound(t)
	rec := do(t, Handler(stateDir, r, nil, make(chan string, 1)), http.MethodPost, "/api/approve", `{"key":"k1"}`)
	if rec.Code != http.StatusConflict {
		t.Fatalf("approve con key senza round = %d, atteso 409", rec.Code)
	}
	if apps, _ := review.Approvals(stateDir); len(apps) != 0 {
		t.Fatalf("approvato senza round: %v", apps)
	}
}

func TestCommentOnChangeHasEvidence(t *testing.T) {
	r, stateDir := testRound(t)
	body := `{"round":1,"target":{"kind":"change","ref":"k1"},"text":"Questa differenza non è voluta: correggila."}`
	rec := do(t, Handler(stateDir, r, nil, make(chan string, 1)), http.MethodPost, "/api/comments", body)
	if rec.Code != http.StatusOK {
		t.Fatalf("comments = %d: %s", rec.Code, rec.Body.String())
	}
	open, err := feedback.Open(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(open) != 1 {
		t.Fatalf("attesi 1 commento aperto, trovati %d", len(open))
	}
	if open[0].Evidence["head"] != "85" {
		t.Fatalf("evidence = %v, atteso head 85", open[0].Evidence)
	}
}

func TestDecision(t *testing.T) {
	r, stateDir := testRound(t)
	decided := make(chan string, 1)
	h := Handler(stateDir, r, nil, decided)

	if rec := do(t, h, http.MethodPost, "/api/decision", `{"round":1,"decision":"maybe"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("decisione sconosciuta = %d, atteso 400", rec.Code)
	}
	addFeedback(t, stateDir, feedback.Comment{Round: 1, Target: feedback.Target{Kind: "change", Ref: "k1"}, Text: "x"})
	if rec := do(t, h, http.MethodPost, "/api/decision", `{"round":1,"decision":"sent_back"}`); rec.Code != http.StatusNoContent {
		t.Fatalf("decision = %d: %s", rec.Code, rec.Body.String())
	}
	if got := <-decided; got != "sent_back" {
		t.Fatalf("canale = %q, atteso sent_back", got)
	}
	if rec := do(t, h, http.MethodPost, "/api/decision", `{"round":1,"decision":"approved"}`); rec.Code != http.StatusConflict {
		t.Fatalf("seconda decisione = %d, atteso 409", rec.Code)
	}
	latest, err := review.Latest(stateDir)
	if err != nil || latest == nil {
		t.Fatalf("Latest: %v, %v", latest, err)
	}
	if latest.Decision != "sent_back" {
		t.Fatalf("Decision salvata = %q", latest.Decision)
	}
}

func TestFEPage(t *testing.T) {
	r, stateDir := testRound(t)
	pv := Previews{"Cart": {"http://127.0.0.1:18101/?component=Cart", "http://127.0.0.1:18102/?component=Cart"}}
	h := Handler(stateDir, r, pv, make(chan string, 1))
	rec := do(t, h, http.MethodGet, "/fe/Cart", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /fe/Cart = %d", rec.Code)
	}
	for _, want := range []string{"18102", "scenario=default", "trip-sitter · Cart · round 1", `id="base"`, `id="head"`, "data-guide", "Hold", `id="notes-data"`} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Fatalf("la pagina FE non contiene %q", want)
		}
	}
	if rec := do(t, h, http.MethodGet, "/fe/Nope", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("componente sconosciuto = %d, atteso 404", rec.Code)
	}
}

// Un commento su un elemento porta l'HTML di entrambi i lati, non solo di quello cliccato.
func TestCommentOnElementCarriesBothSides(t *testing.T) {
	r, stateDir := testRound(t)
	pv := Previews{"Cart": {"http://127.0.0.1:18101/", "http://127.0.0.1:18102/"}}
	body := `{"round":1,"target":{"kind":"element","ref":"Cart|default|head|button.pay"},"text":"Il bottone è sparito.","base_html":"<button>Pay</button>","head_html":"<button>Pagare</button>"}`
	rec := do(t, Handler(stateDir, r, pv, make(chan string, 1)), http.MethodPost, "/api/comments", body)
	if rec.Code != http.StatusOK {
		t.Fatalf("comments = %d: %s", rec.Code, rec.Body.String())
	}
	open, err := feedback.Open(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(open) != 1 {
		t.Fatalf("attesi 1 commento aperto, trovati %d", len(open))
	}
	ev := open[0].Evidence
	if ev["side"] != "head" || ev["selector"] != "button.pay" || ev["scenario"] != "default" {
		t.Fatalf("evidence = %v", ev)
	}
	if ev["base_html"] != "<button>Pay</button>" || ev["head_html"] != "<button>Pagare</button>" {
		t.Fatalf("evidence = %v, attesi entrambi i lati", ev)
	}
}

// Un lato senza elemento corrispondente diventa un marcatore, non una stringa vuota.
func TestCommentOnElementMissingSide(t *testing.T) {
	r, stateDir := testRound(t)
	pv := Previews{"Cart": {"http://127.0.0.1:18101/", "http://127.0.0.1:18102/"}}
	body := `{"round":1,"target":{"kind":"element","ref":"Cart|default|head|button.pay"},"text":"Compare solo qui.","base_html":"","head_html":"<button>Pagare</button>"}`
	if rec := do(t, Handler(stateDir, r, pv, make(chan string, 1)), http.MethodPost, "/api/comments", body); rec.Code != http.StatusOK {
		t.Fatalf("comments = %d: %s", rec.Code, rec.Body.String())
	}
	open, err := feedback.Open(stateDir)
	if err != nil || len(open) != 1 {
		t.Fatalf("Open: %v, %d commenti", err, len(open))
	}
	if open[0].Evidence["base_html"] != "(no matching element on base)" {
		t.Fatalf("base_html = %v", open[0].Evidence["base_html"])
	}
}

// La pagina componenti elenca solo le note dello scenario mostrato, numerate.
func TestFEPageListsNotes(t *testing.T) {
	r, stateDir := testRound(t)
	pv := Previews{"Cart": {"http://127.0.0.1:18101/?component=Cart", "http://127.0.0.1:18102/?component=Cart"}}
	h := Handler(stateDir, r, pv, make(chan string, 1))
	do(t, h, http.MethodPost, "/api/comments", `{"round":1,"target":{"kind":"element","ref":"Cart|default|head|button.pay"},"text":"Nota uno."}`)
	do(t, h, http.MethodPost, "/api/comments", `{"round":1,"target":{"kind":"element","ref":"Cart|altro|base|h1"},"text":"Altro scenario."}`)
	body := do(t, h, http.MethodGet, "/fe/Cart", "").Body.String()
	if !strings.Contains(body, `data-n="1"`) || !strings.Contains(body, "button.pay") || !strings.Contains(body, "Nota uno.") {
		t.Fatalf("la pagina FE non elenca la nota: %s", body)
	}
	if strings.Contains(body, "Altro scenario.") {
		t.Fatalf("la pagina FE mostra una nota di un altro scenario")
	}
}

// Il testo della nota è dell'utente: deve arrivare escapato.
func TestFEPageEscapesNotes(t *testing.T) {
	r, stateDir := testRound(t)
	pv := Previews{"Cart": {"http://127.0.0.1:18101/", "http://127.0.0.1:18102/"}}
	h := Handler(stateDir, r, pv, make(chan string, 1))
	do(t, h, http.MethodPost, "/api/comments", `{"round":1,"target":{"kind":"element","ref":"Cart|default|base|p"},"text":"<b>x</b>"}`)
	body := do(t, h, http.MethodGet, "/fe/Cart", "").Body.String()
	if !strings.Contains(body, "&lt;b&gt;") {
		t.Fatalf("la nota non è escapata nella pagina FE")
	}
}

// verdictRound: una sola change alta, nessun hunk non dichiarato né endpoint non testato.
func verdictRound() *review.Round {
	return &review.Round{
		N:       1,
		Changes: []model.Change{{Key: "k1", Endpoint: "POST /checkout", Kind: "changed", Path: "/total", Base: "90", Head: "85", Relevance: "high"}},
	}
}

func testFinding() reviewer.Finding {
	return reviewer.Finding{ID: "f001", File: "app/pricing.py", Line: 12, Text: "sconto applicato due volte", Severity: "high", ConfirmedBy: []string{"k1"}, Status: "confirmed"}
}

func TestCommentOnFindingHasEvidence(t *testing.T) {
	r, stateDir := testRound(t)
	r.Findings = []reviewer.Finding{testFinding()}
	body := `{"round":1,"target":{"kind":"finding","ref":"f001"},"text":"Confermo: lo sconto è doppio."}`
	if rec := do(t, Handler(stateDir, r, nil, make(chan string, 1)), http.MethodPost, "/api/comments", body); rec.Code != http.StatusOK {
		t.Fatalf("comments = %d: %s", rec.Code, rec.Body.String())
	}
	open, err := feedback.Open(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(open) != 1 || open[0].Evidence["file"] != "app/pricing.py" {
		t.Fatalf("commento aperto = %+v, atteso evidence file app/pricing.py", open)
	}
}

func TestCommentOnUnknownFinding(t *testing.T) {
	r, stateDir := testRound(t)
	body := `{"round":1,"target":{"kind":"finding","ref":"f999"},"text":"?"}`
	if rec := do(t, Handler(stateDir, r, nil, make(chan string, 1)), http.MethodPost, "/api/comments", body); rec.Code != http.StatusNotFound {
		t.Fatalf("finding sconosciuta = %d, atteso 404", rec.Code)
	}
}

func TestAcceptRuleAPI(t *testing.T) {
	r, stateDir := testRound(t)
	rec := do(t, Handler(stateDir, r, nil, make(chan string, 1)), http.MethodPost, "/api/rules", `{"endpoint":"GET /users","path":"/*/last_seen"}`)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("rules = %d: %s", rec.Code, rec.Body.String())
	}
	got, err := rules.Load(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(got, rules.Rule{Endpoint: "GET /users", Path: "/*/last_seen", Action: "ignore"}) {
		t.Fatalf("regole salvate = %+v", got)
	}
}

func TestAcceptRuleRejectsEmpty(t *testing.T) {
	r, stateDir := testRound(t)
	h := Handler(stateDir, r, nil, make(chan string, 1))
	for _, body := range []string{`{"endpoint":"","path":"/*/last_seen"}`, `{"endpoint":"GET /users","path":""}`} {
		if rec := do(t, h, http.MethodPost, "/api/rules", body); rec.Code != http.StatusBadRequest {
			t.Fatalf("%s = %d, atteso 400", body, rec.Code)
		}
	}
}

func TestStaticStyle(t *testing.T) {
	r, stateDir := testRound(t)
	rec := do(t, Handler(stateDir, r, nil, make(chan string, 1)), http.MethodGet, "/static/style.css", "")
	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/css") {
		t.Fatalf("GET /static/style.css = %d, %q", rec.Code, rec.Header().Get("Content-Type"))
	}
}

func linesRound(t *testing.T) (*review.Round, string) {
	t.Helper()
	return &review.Round{
		N:        1,
		Area:     workspace.Area{BE: true},
		Intents:  []intent.Intent{{ID: "sconto-15", Title: "Sconto 15%"}, {ID: "tasse", Title: "Tasse"}},
		ByIntent: map[string][]intent.Hunk{"sconto-15": {{File: "backend/trips.py", Start: 36, End: 37, Text: "+q = q.filter(x)\n+items = q.all()"}}},
		Changes: []model.Change{
			{Key: "k1", Endpoint: "GET /trips", Kind: "changed", Path: "/items", Base: "5", Head: "3", Relevance: "high", Intents: []string{"sconto-15"}},
			{Key: "k2", Endpoint: "GET /tax", Kind: "changed", Path: "/rate", Base: "1", Head: "2", Relevance: "medium", Intents: []string{"tasse"}},
		},
	}, t.TempDir()
}

func TestCommentOnLinesHasEvidence(t *testing.T) {
	r, stateDir := linesRound(t)
	rec := do(t, Handler(stateDir, r, nil, make(chan string, 1)), http.MethodPost, "/api/comments", `{"round":1,"target":{"kind":"lines","ref":"backend/trips.py:36-37"},"text":"use the time zone"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST = %d: %s", rec.Code, rec.Body.String())
	}
	open, err := feedback.Open(stateDir)
	if err != nil || len(open) != 1 {
		t.Fatalf("Open = %+v, %v; voluto 1 commento", open, err)
	}
	ev := open[0].Evidence
	if ev["intent_id"] != "sconto-15" || ev["lines"] != "36-37" || ev["text"] != "q = q.filter(x)\nitems = q.all()" {
		t.Fatalf("evidenza = %+v", ev)
	}
}

func TestCommentOnLinesOutsideHunk(t *testing.T) {
	r, stateDir := linesRound(t)
	h := Handler(stateDir, r, nil, make(chan string, 1))
	for _, ref := range []string{"backend/trips.py:30-40", "backend/trips.py:36-40", "backend/other.py:36-37"} {
		body := `{"round":1,"target":{"kind":"lines","ref":"` + ref + `"},"text":"x"}`
		if rec := do(t, h, http.MethodPost, "/api/comments", body); rec.Code != http.StatusNotFound {
			t.Fatalf("%s: POST = %d, voluto 404", ref, rec.Code)
		}
	}
}

func TestCommentOnIntent(t *testing.T) {
	r, stateDir := linesRound(t)
	h := Handler(stateDir, r, nil, make(chan string, 1))
	if rec := do(t, h, http.MethodPost, "/api/comments", `{"round":1,"target":{"kind":"intent","ref":"sconto-15"},"text":"keep it simple"}`); rec.Code != http.StatusOK {
		t.Fatalf("POST = %d", rec.Code)
	}
	body := do(t, h, http.MethodGet, "/backend?change=1", "").Body.String()
	if !strings.Contains(body, "YOU › CHANGE") || !strings.Contains(body, "keep it simple") {
		t.Fatalf("il commento sull'intento non compare nella pagina")
	}
}

func TestChangePageShowsLineNumbersAndComment(t *testing.T) {
	r, stateDir := linesRound(t)
	h := Handler(stateDir, r, nil, make(chan string, 1))
	if rec := do(t, h, http.MethodPost, "/api/comments", `{"round":1,"target":{"kind":"lines","ref":"backend/trips.py:36-37"},"text":"use the time zone"}`); rec.Code != http.StatusOK {
		t.Fatalf("POST = %d", rec.Code)
	}
	body := do(t, h, http.MethodGet, "/backend?change=1", "").Body.String()
	for _, want := range []string{`data-n="36"`, `data-n="37"`, `>36</button>`, "LINES 36-37", "use the time zone", "Change 1 of 2 · Sconto 15%"} {
		if !strings.Contains(body, want) {
			t.Fatalf("la pagina non contiene %q", want)
		}
	}
}

func TestChangePageOpensFirstOpen(t *testing.T) {
	r, stateDir := linesRound(t)
	r.Changes[0].Approved = true
	r.ApprovedRefs = []string{review.HunkKey(r.ByIntent["sconto-15"][0])}
	body := do(t, Handler(stateDir, r, nil, make(chan string, 1)), http.MethodGet, "/backend", "").Body.String()
	if !strings.Contains(body, "Change 2 of 2 · Tasse") {
		t.Fatalf("senza ?change non si apre la prima modifica con voci aperte")
	}
}

func TestChangePageUnknownNumber(t *testing.T) {
	r, stateDir := linesRound(t)
	if rec := do(t, Handler(stateDir, r, nil, make(chan string, 1)), http.MethodGet, "/backend?change=9", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("GET ?change=9 = %d, voluto 404", rec.Code)
	}
}

func TestApproveGroupApprovesAllItsKeys(t *testing.T) {
	r, stateDir := linesRound(t)
	r.Changes = append(r.Changes, model.Change{Key: "k3", Endpoint: "GET /trips", Kind: "added", Path: "/x", Head: "1", Relevance: "low", Intents: []string{"sconto-15"}})
	h := Handler(stateDir, r, nil, make(chan string, 1))
	if rec := do(t, h, http.MethodPost, "/api/approve", `{"group":"A","side":"backend","round":1}`); rec.Code != http.StatusNoContent {
		t.Fatalf("POST = %d: %s", rec.Code, rec.Body.String())
	}
	if !r.Changes[0].Approved || !r.Changes[2].Approved || r.Changes[1].Approved {
		t.Fatalf("approvate = %v %v %v; voluto k1 e k3 sì, k2 no", r.Changes[0].Approved, r.Changes[1].Approved, r.Changes[2].Approved)
	}
	apps, err := review.Approvals(stateDir)
	if err != nil || len(apps) != 2 {
		t.Fatalf("approved.json = %+v, %v; voluti 2", apps, err)
	}
}

func TestApproveGroupWithOpenCommentKeepsThatKeyOpen(t *testing.T) {
	r, stateDir := linesRound(t)
	r.Changes = append(r.Changes, model.Change{Key: "k3", Endpoint: "GET /trips", Kind: "added", Path: "/x", Head: "1", Relevance: "low", Intents: []string{"sconto-15"}})
	if _, err := feedback.Add(stateDir, feedback.Comment{Round: 1, Target: feedback.Target{Kind: "change", Ref: "k1"}, Text: "not yet"}); err != nil {
		t.Fatal(err)
	}
	h := Handler(stateDir, r, nil, make(chan string, 1))
	if rec := do(t, h, http.MethodPost, "/api/approve", `{"group":"A","side":"backend","round":1}`); rec.Code != http.StatusNoContent {
		t.Fatalf("POST = %d", rec.Code)
	}
	if r.Changes[0].Approved || !r.Changes[2].Approved {
		t.Fatalf("k1 con commento aperto deve restare aperta; k3 approvata")
	}
}

func TestSkipApprovesNothing(t *testing.T) {
	r, stateDir := linesRound(t)
	h := Handler(stateDir, r, nil, make(chan string, 1))
	if rec := do(t, h, http.MethodGet, "/backend?change=1", ""); rec.Code != http.StatusOK {
		t.Fatalf("GET = %d", rec.Code)
	}
	apps, _ := review.Approvals(stateDir)
	refs, _ := review.ApprovedRefs(stateDir)
	if r.Changes[0].Approved || len(apps) != 0 || len(refs) != 0 {
		t.Fatalf("SKIP non deve approvare nulla: approved=%v approvals=%v refs=%v", r.Changes[0].Approved, apps, refs)
	}
}

func TestApproveGroupUnknown(t *testing.T) {
	r, stateDir := linesRound(t)
	if rec := do(t, Handler(stateDir, r, nil, make(chan string, 1)), http.MethodPost, "/api/approve", `{"group":"Z","side":"backend","round":1}`); rec.Code != http.StatusNotFound {
		t.Fatalf("POST = %d, voluto 404", rec.Code)
	}
}

// Un gruppo fatto solo di un hunk non dichiarato si chiude con l'approvazione del gruppo X.
func TestApproveGroupClearsUndeclaredHunk(t *testing.T) {
	r := &review.Round{N: 1, Area: workspace.Area{BE: true}, Undeclared: []intent.Hunk{{File: "backend/main.py", Start: 10, End: 12, Text: "+created = 1\n+x = 2"}}}
	stateDir := t.TempDir()
	h := Handler(stateDir, r, nil, make(chan string, 1))
	if cardOf(t, cards(r, nil, 2, feState{}), 2).State != "review" {
		t.Fatalf("prima dell'approvazione la card BACKEND deve essere da rivedere")
	}
	if rec := do(t, h, http.MethodPost, "/api/approve", `{"group":"X","side":"backend","round":1}`); rec.Code != http.StatusNoContent {
		t.Fatalf("POST = %d: %s", rec.Code, rec.Body.String())
	}
	refs, err := review.ApprovedRefs(stateDir)
	if err != nil || !slices.Equal(refs, []string{review.HunkKey(r.Undeclared[0])}) {
		t.Fatalf("approved-refs = %v, %v", refs, err)
	}
	if cardOf(t, cards(r, nil, 2, feState{}), 2).State != "ok" {
		t.Fatalf("dopo l'approvazione la card BACKEND deve essere ok")
	}
	if len(review.Blocking(r).Undeclared) != 0 {
		t.Fatalf("l'hunk approvato non deve più bloccare il verdetto")
	}
}

// Un'approvazione vale solo per il contenuto approvato: stesso ID e stesse righe, testo diverso, torna aperta.
func TestApprovalDoesNotCarryToChangedContent(t *testing.T) {
	r := &review.Round{N: 1, Area: workspace.Area{BE: true},
		Undeclared: []intent.Hunk{{File: "backend/main.py", Start: 10, End: 12, Text: "+created = 1"}},
		Findings:   []reviewer.Finding{{ID: "f001", File: "backend/main.py", Line: 11, Text: "old", Status: "unverified"}},
		Untested:   []string{"GET /x"},
	}
	stateDir := t.TempDir()
	h := Handler(stateDir, r, nil, make(chan string, 1))
	for _, g := range []string{"X", "Y"} {
		if rec := do(t, h, http.MethodPost, "/api/approve", `{"group":"`+g+`","side":"backend","round":1}`); rec.Code != http.StatusNoContent {
			t.Fatalf("approve %s = %d: %s", g, rec.Code, rec.Body.String())
		}
	}
	refs, err := review.ApprovedRefs(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	next := &review.Round{N: 2, Area: workspace.Area{BE: true},
		Undeclared:   []intent.Hunk{{File: "backend/main.py", Start: 10, End: 12, Text: "+created = 2"}},
		Findings:     []reviewer.Finding{{ID: "f001", File: "backend/main.py", Line: 11, Text: "new", Status: "confirmed", ConfirmedBy: []string{"k"}}},
		Untested:     []string{"GET /x"},
		ApprovedRefs: refs,
	}
	for _, g := range pageGroups(next, nil) {
		for _, e := range g.Entries {
			if e.State == "approved" {
				t.Fatalf("voce %s del gruppo %s approvata con contenuto nuovo", e.Key, g.Letter)
			}
		}
	}
	if len(review.Blocking(next).Undeclared) != 1 {
		t.Fatalf("l'hunk con testo nuovo deve bloccare il verdetto")
	}
}

// Un intento con un hunk e nessuna differenza è una modifica da rivedere: resta aperto fino all'approvazione.
func TestIntentHunkWithoutDifferenceStaysOpen(t *testing.T) {
	r := &review.Round{N: 1, Area: workspace.Area{BE: true}, Intents: []intent.Intent{{ID: "sconto-15", Title: "Sconto 15%"}},
		ByIntent: map[string][]intent.Hunk{"sconto-15": {{File: "backend/pricing.py", Start: 3, End: 4, Text: "+RATE = 0.15"}}}}
	stateDir := t.TempDir()
	if got := cardOf(t, cards(r, nil, 2, feState{}), 2); got.State != "review" {
		t.Fatalf("prima dell'approvazione la card BACKEND è %q, voluto review", got.State)
	}
	if rec := do(t, Handler(stateDir, r, nil, make(chan string, 1)), http.MethodPost, "/api/approve", `{"group":"A","side":"backend","round":1}`); rec.Code != http.StatusNoContent {
		t.Fatalf("POST = %d: %s", rec.Code, rec.Body.String())
	}
	if got := cardOf(t, cards(r, nil, 2, feState{}), 2); got.State != "ok" {
		t.Fatalf("dopo l'approvazione la card BACKEND è %q, voluto ok", got.State)
	}
}

// Un commento di riga su un hunk non dichiarato tiene quell'hunk aperto anche se il gruppo viene approvato.
func TestGroupApprovalKeepsHunkWithLinesComment(t *testing.T) {
	r := &review.Round{N: 1, Area: workspace.Area{BE: true},
		Undeclared: []intent.Hunk{{File: "backend/main.py", Start: 10, End: 12, Text: "+created = 1\n+x = 2\n+y = 3"}}}
	stateDir := t.TempDir()
	if _, err := feedback.Add(stateDir, feedback.Comment{Round: 1, Target: feedback.Target{Kind: "lines", Ref: "backend/main.py:10-11"}, Text: "check"}); err != nil {
		t.Fatal(err)
	}
	h := Handler(stateDir, r, nil, make(chan string, 1))
	if rec := do(t, h, http.MethodPost, "/api/approve", `{"group":"X","side":"backend","round":1}`); rec.Code != http.StatusNoContent {
		t.Fatalf("POST = %d: %s", rec.Code, rec.Body.String())
	}
	if refs, _ := review.ApprovedRefs(stateDir); len(refs) != 0 {
		t.Fatalf("l'hunk con commento aperto è stato approvato: %v", refs)
	}
	open, _ := feedback.Open(stateDir)
	if !groupOpen(groupAt(pageGroups(r, open), "X")) {
		t.Fatalf("il gruppo X deve restare aperto")
	}
}

// Un commento di riga ritira l'approvazione di hunk e differenze del gruppo: rimandato indietro, il round dopo le riapre.
func TestSendBackWithdrawsApprovalOfCommentedLines(t *testing.T) {
	r, stateDir := linesRound(t)
	h := Handler(stateDir, r, nil, make(chan string, 1))
	if rec := do(t, h, http.MethodPost, "/api/approve", `{"group":"A","side":"backend","round":1}`); rec.Code != http.StatusNoContent {
		t.Fatalf("approve = %d: %s", rec.Code, rec.Body.String())
	}
	if _, err := feedback.Add(stateDir, feedback.Comment{Round: 1, Target: feedback.Target{Kind: "lines", Ref: "backend/trips.py:36-37"}, Text: "use the time zone"}); err != nil {
		t.Fatal(err)
	}
	if rec := do(t, h, http.MethodPost, "/api/decision", `{"round":1,"decision":"sent_back"}`); rec.Code != http.StatusNoContent {
		t.Fatalf("decision = %d: %s", rec.Code, rec.Body.String())
	}
	// Round 2 con lo stesso contenuto; il commento è già stato consegnato all'agente, quindi non è più aperto.
	next, _ := linesRound(t)
	next.N = 2
	approved, _ := review.Approved(stateDir)
	refs, _ := review.ApprovedRefs(stateDir)
	review.Mark(r, approved, next)
	next.ApprovedRefs = refs
	for _, e := range groupAt(pageGroups(next, nil), "A").Entries {
		if e.State == "approved" {
			t.Fatalf("voce %s del gruppo A approvata nonostante il commento rimandato indietro", e.Key)
		}
	}
}

// Un commento d'intento tiene tutto il gruppo: approvando il gruppo non si approva niente e il gruppo resta aperto.
func TestIntentCommentHoldsWholeGroup(t *testing.T) {
	r, stateDir := linesRound(t)
	if _, err := feedback.Add(stateDir, feedback.Comment{Round: 1, Target: feedback.Target{Kind: "intent", Ref: "sconto-15"}, Text: "not this way"}); err != nil {
		t.Fatal(err)
	}
	h := Handler(stateDir, r, nil, make(chan string, 1))
	if rec := do(t, h, http.MethodPost, "/api/approve", `{"group":"A","side":"backend","round":1}`); rec.Code != http.StatusNoContent {
		t.Fatalf("POST = %d: %s", rec.Code, rec.Body.String())
	}
	apps, _ := review.Approvals(stateDir)
	refs, _ := review.ApprovedRefs(stateDir)
	if len(apps)+len(refs) != 0 || r.Changes[0].Approved {
		t.Fatalf("con commento d'intento non deve approvare niente: approvals=%v refs=%v", apps, refs)
	}
	open, _ := feedback.Open(stateDir)
	if !groupOpen(groupAt(pageGroups(r, open), "A")) {
		t.Fatalf("il gruppo A con commento d'intento deve restare aperto")
	}
}

// Una segnalazione confermata con un commento aperto resta aperta, anche se la change che la prova è approvata.
func TestConfirmedFindingWithOpenCommentStaysOpen(t *testing.T) {
	r, stateDir := linesRound(t)
	r.Changes[0].Approved = true
	r.Findings = []reviewer.Finding{{ID: "f001", File: "backend/trips.py", Line: 36, Text: "x", Status: "confirmed", ConfirmedBy: []string{"k1"}}}
	stateOfFinding := func(open []feedback.Comment) string {
		for _, e := range groupAt(pageGroups(r, open), "A").Entries {
			if e.Kind == "finding" {
				return e.State
			}
		}
		t.Fatalf("la segnalazione non è nel gruppo A")
		return ""
	}
	r.ApprovedRefs = []string{review.FindingKey(r.Findings[0])}
	if got := stateOfFinding(nil); got != "approved" {
		t.Fatalf("approvata la segnalazione, senza commenti è %q, voluto approved", got)
	}
	open, err := feedback.Add(stateDir, feedback.Comment{Round: 1, Target: feedback.Target{Kind: "finding", Ref: "f001"}, Text: "not yet"})
	if err != nil {
		t.Fatal(err)
	}
	if got := stateOfFinding([]feedback.Comment{open}); got != "open" {
		t.Fatalf("con commento aperto la segnalazione è %q, voluto open", got)
	}
}

// Il body di /api/approve deve essere JSON: un form text/plain da un'altra pagina non approva nulla.
func TestApproveRejectsNonJSONBody(t *testing.T) {
	r, stateDir := linesRound(t)
	req := httptest.NewRequest(http.MethodPost, "/api/approve", strings.NewReader(`{"group":"A","side":"backend","round":1}`))
	req.Header.Set("Content-Type", "text/plain")
	rec := httptest.NewRecorder()
	Handler(stateDir, r, nil, make(chan string, 1)).ServeHTTP(rec, req)
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("POST text/plain = %d, voluto 415", rec.Code)
	}
	if apps, _ := review.Approvals(stateDir); len(apps) != 0 {
		t.Fatalf("una richiesta text/plain ha approvato %+v", apps)
	}
}

// L'approvazione di gruppo è riferita al round mostrato: un round diverso è un conflitto.
func TestGroupApprovalRejectsOtherRound(t *testing.T) {
	r, stateDir := linesRound(t)
	h := Handler(stateDir, r, nil, make(chan string, 1))
	if rec := do(t, h, http.MethodPost, "/api/approve", `{"group":"A","side":"backend","round":7}`); rec.Code != http.StatusConflict {
		t.Fatalf("POST = %d, voluto 409", rec.Code)
	}
	if apps, _ := review.Approvals(stateDir); len(apps) != 0 {
		t.Fatalf("un round diverso ha approvato %+v", apps)
	}
}

// Senza differenze né hunk non dichiarati, la riga degli import ignorati resta nella pagina.
func TestIgnoredImportsShownWithEmptyUndeclared(t *testing.T) {
	r := &review.Round{N: 1, Area: workspace.Area{BE: true}, IgnoredImports: 2}
	gs := pageGroups(r, nil)
	if len(gs) != 1 || gs[0].Letter != "X" || !strings.Contains(groupInfo(gs[0], r.IgnoredImports), "2 import hunks ignored") {
		t.Fatalf("gruppi = %+v, voluto il solo gruppo X con \"2 import hunks ignored\"", gs)
	}
}

// findingEntryOf è la voce segnalazione del gruppo, o fallisce se non c'è.
func findingEntryOf(t *testing.T, g group) entry {
	t.Helper()
	for _, e := range g.Entries {
		if e.Kind == "finding" {
			return e
		}
	}
	t.Fatalf("il gruppo %s non ha segnalazioni: %+v", g.Letter, g.Entries)
	return entry{}
}

// Una segnalazione confermata non è approvata da sola: la change che la prova approvata non basta.
func TestFindingConfirmedByApprovedChangeStaysOpen(t *testing.T) {
	r, _ := linesRound(t)
	r.Changes[0].Approved = true
	r.Findings = []reviewer.Finding{{ID: "f001", File: "backend/trips.py", Line: 36, Text: "x", Status: "confirmed", ConfirmedBy: []string{"k1"}}}
	if e := findingEntryOf(t, groupAt(pageGroups(r, nil), "A")); e.State != "open" {
		t.Fatalf("segnalazione confermata da una change approvata è %q, voluto open", e.State)
	}
	if !slices.Contains(review.Blocking(r).Findings, "f001") {
		t.Fatalf("la segnalazione non approvata deve bloccare il verdetto")
	}
}

// Una segnalazione si sposta con l'hunk non dichiarato anche quando l'hunk è approvato: resta nel gruppo X.
func TestFindingStaysWithApprovedUndeclaredHunk(t *testing.T) {
	r := &review.Round{N: 1, Area: workspace.Area{BE: true},
		Undeclared: []intent.Hunk{{File: "backend/main.py", Start: 10, End: 12, Text: "+created = 1"}},
		Findings:   []reviewer.Finding{{ID: "f001", File: "backend/main.py", Line: 11, Text: "x", Status: "unverified"}},
	}
	r.ApprovedRefs = []string{review.HunkKey(r.Undeclared[0])}
	gs := pageGroups(r, nil)
	if e := findingEntryOf(t, groupAt(gs, "X")); e.Ref != "f001" {
		t.Fatalf("la segnalazione non è nel gruppo X: %+v", gs)
	}
}

// Un intento senza hunk e senza change non è "approved": non c'è niente da approvare.
func TestEmptyIntentSaysNothingToReview(t *testing.T) {
	r := &review.Round{N: 1, Area: workspace.Area{BE: true}, Intents: []intent.Intent{{ID: "a", Title: "Sconto"}}}
	gs := pageGroups(r, nil)
	cp, ok := changePageOf(r, sideBackend, gs, nil, "1")
	if !ok || cp.State != "nothing to review" {
		t.Fatalf("stato pagina = %+v, voluto \"nothing to review\"", cp)
	}
	if info := groupInfo(gs[0], 0); !strings.HasSuffix(info, "nothing to review") {
		t.Fatalf("riga del gruppo = %q, voluto \"nothing to review\" in fondo", info)
	}
}

// Il gruppo X vuoto resta per gli import ignorati: anche lui dice "nothing to review".
func TestEmptyUndeclaredGroupSaysNothingToReview(t *testing.T) {
	r := &review.Round{N: 1, Area: workspace.Area{BE: true}, IgnoredImports: 2}
	gs := pageGroups(r, nil)
	cp, ok := changePageOf(r, sideBackend, gs, nil, "1")
	if !ok || cp.State != "nothing to review" {
		t.Fatalf("stato pagina = %+v, voluto \"nothing to review\"", cp)
	}
	if info := groupInfo(gs[0], 2); !strings.HasSuffix(info, "nothing to review") {
		t.Fatalf("riga del gruppo = %q, voluto \"nothing to review\" in fondo", info)
	}
}

// La riga del gruppo conta gli hunk dell'intento come gli hunk non dichiarati.
func TestGroupInfoCountsIntentHunks(t *testing.T) {
	r := &review.Round{N: 1, Area: workspace.Area{BE: true}, Intents: []intent.Intent{{ID: "a", Title: "Sconto"}},
		ByIntent: map[string][]intent.Hunk{"a": {{File: "backend/pricing.py", Start: 3, End: 4, Text: "+RATE = 0.15"}}}}
	if info := groupInfo(groupAt(pageGroups(r, nil), "A"), 0); !strings.Contains(info, "1 hunk") {
		t.Fatalf("riga del gruppo = %q, voluto \"1 hunk\"", info)
	}
}

func TestCommentDeleteRestoreEditAPI(t *testing.T) {
	r, stateDir := testRound(t)
	h := Handler(stateDir, r, nil, make(chan string, 1))
	addFeedback(t, stateDir, feedback.Comment{Round: 1, Target: feedback.Target{Kind: "change", Ref: "k1"}, Text: "uno"})
	if rec := do(t, h, http.MethodDelete, "/api/comments/c001", ""); rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE = %d", rec.Code)
	}
	if open, _ := feedback.Open(stateDir); len(open) != 0 {
		t.Fatalf("dopo DELETE restano %+v", open)
	}
	if rec := do(t, h, http.MethodPost, "/api/comments/c001/restore", ""); rec.Code != http.StatusNoContent {
		t.Fatalf("restore = %d", rec.Code)
	}
	if rec := do(t, h, http.MethodPost, "/api/comments/c001", `{"text":"nuovo"}`); rec.Code != http.StatusNoContent {
		t.Fatalf("edit = %d: %s", rec.Code, rec.Body.String())
	}
	if open, _ := feedback.Open(stateDir); len(open) != 1 || open[0].Text != "nuovo" {
		t.Fatalf("dopo edit: %+v", open)
	}
	if rec := do(t, h, http.MethodDelete, "/api/comments/c999", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("DELETE di un ID inesistente = %d, atteso 404", rec.Code)
	}
}

// decisionServer è il server del test con finestra di annullamento data; decided è il canale della decisione.
func decisionServer(t *testing.T, window time.Duration) (*server, *review.Round, string, chan string) {
	t.Helper()
	r, stateDir := testRound(t)
	decided := make(chan string, 2)
	s := newServer(stateDir, r, nil, decided)
	s.undoWindow = window
	return s, r, stateDir, decided
}

func TestDecisionApprovedWithOpenComments409(t *testing.T) {
	r, stateDir := testRound(t)
	addFeedback(t, stateDir, feedback.Comment{Round: 1, Target: feedback.Target{Kind: "change", Ref: "k1"}, Text: "x"})
	rec := do(t, Handler(stateDir, r, nil, make(chan string, 1)), http.MethodPost, "/api/decision", `{"round":1,"decision":"approved","approve_unseen":true}`)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "comments pending") {
		t.Fatalf("approved con commenti = %d %q", rec.Code, rec.Body.String())
	}
}

func TestDecisionSentBackWithoutComments409(t *testing.T) {
	r, stateDir := testRound(t)
	rec := do(t, Handler(stateDir, r, nil, make(chan string, 1)), http.MethodPost, "/api/decision", `{"round":1,"decision":"sent_back"}`)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "no comments") {
		t.Fatalf("sent_back senza commenti = %d %q", rec.Code, rec.Body.String())
	}
}

func TestDecisionTwice409(t *testing.T) {
	r, stateDir := testRound(t)
	addFeedback(t, stateDir, feedback.Comment{Round: 1, Target: feedback.Target{Kind: "change", Ref: "k1"}, Text: "x"})
	h := Handler(stateDir, r, nil, make(chan string, 2))
	if rec := do(t, h, http.MethodPost, "/api/decision", `{"round":1,"decision":"sent_back"}`); rec.Code != http.StatusNoContent {
		t.Fatalf("sent_back = %d", rec.Code)
	}
	if rec := do(t, h, http.MethodPost, "/api/decision", `{"round":1,"decision":"approved"}`); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "decision already recorded") {
		t.Fatalf("seconda decisione = %d %q", rec.Code, rec.Body.String())
	}
}

func TestDecisionDoubleClickRecordsOnce(t *testing.T) {
	s, _, _, decided := decisionServer(t, 20*time.Millisecond)
	h := s.routes()
	if rec := do(t, h, http.MethodPost, "/api/decision", `{"round":1,"decision":"approved","approve_unseen":true}`); rec.Code != http.StatusNoContent {
		t.Fatalf("primo click = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := do(t, h, http.MethodPost, "/api/decision", `{"round":1,"decision":"approved","approve_unseen":true}`); rec.Code != http.StatusConflict {
		t.Fatalf("secondo click = %d, atteso 409", rec.Code)
	}
	if got := <-decided; got != "approved" {
		t.Fatalf("canale = %q", got)
	}
	select {
	case got := <-decided:
		t.Fatalf("decisione registrata due volte: %q", got)
	case <-time.After(60 * time.Millisecond):
	}
}

func TestDecisionUnseenNeedsConfirm(t *testing.T) {
	r, stateDir := testRound(t)
	rec := do(t, Handler(stateDir, r, nil, make(chan string, 1)), http.MethodPost, "/api/decision", `{"round":1,"decision":"approved"}`)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "unseen changes") {
		t.Fatalf("approved senza conferma = %d %q", rec.Code, rec.Body.String())
	}
	if apps, _ := review.Approvals(stateDir); len(apps) != 0 {
		t.Fatalf("approvazioni scritte senza conferma: %+v", apps)
	}
}

func TestDecisionApproveUnseenApprovesAll(t *testing.T) {
	s, r, stateDir, decided := decisionServer(t, 20*time.Millisecond)
	h := s.routes()
	if rec := do(t, h, http.MethodPost, "/api/decision", `{"round":1,"decision":"approved","approve_unseen":true}`); rec.Code != http.StatusNoContent {
		t.Fatalf("approved = %d: %s", rec.Code, rec.Body.String())
	}
	if got := waitDecided(t, decided); got != "approved" {
		t.Fatalf("canale = %q", got)
	}
	for _, g := range pageGroups(r, nil) {
		for _, e := range g.Entries {
			if e.State != "approved" {
				t.Fatalf("voce %s ancora aperta dopo approve_unseen: %+v", e.Key, e)
			}
		}
	}
	if apps, _ := review.Approved(stateDir); !apps["k1"] {
		t.Fatalf("k1 non approvata su disco: %v", apps)
	}
}

func TestSentBackApprovesNothing(t *testing.T) {
	r, stateDir := testRound(t)
	addFeedback(t, stateDir, feedback.Comment{Round: 1, Target: feedback.Target{Kind: "change", Ref: "k1"}, Text: "x"})
	if rec := do(t, Handler(stateDir, r, nil, make(chan string, 1)), http.MethodPost, "/api/decision", `{"round":1,"decision":"sent_back"}`); rec.Code != http.StatusNoContent {
		t.Fatalf("sent_back = %d", rec.Code)
	}
	if apps, _ := review.Approvals(stateDir); len(apps) != 0 || r.Changes[0].Approved {
		t.Fatalf("sent_back ha approvato: %+v", apps)
	}
}

func TestUndoWithinWindow(t *testing.T) {
	s, r, stateDir, decided := decisionServer(t, time.Hour)
	h := s.routes()
	addFeedback(t, stateDir, feedback.Comment{Round: 1, Target: feedback.Target{Kind: "change", Ref: "k1"}, Text: "x"})
	if rec := do(t, h, http.MethodPost, "/api/decision", `{"round":1,"decision":"approved","approve_unseen":true}`); rec.Code != http.StatusConflict {
		t.Fatalf("approved con commento aperto = %d, atteso 409", rec.Code)
	}
	if err := feedback.Remove(stateDir, "c001"); err != nil {
		t.Fatal(err)
	}
	if rec := do(t, h, http.MethodPost, "/api/decision", `{"round":1,"decision":"approved","approve_unseen":true}`); rec.Code != http.StatusNoContent {
		t.Fatalf("approved = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := do(t, h, http.MethodPost, "/api/decision/undo", ""); rec.Code != http.StatusNoContent {
		t.Fatalf("undo = %d: %s", rec.Code, rec.Body.String())
	}
	if apps, _ := review.Approvals(stateDir); len(apps) != 0 || r.Changes[0].Approved {
		t.Fatalf("undo non ha tolto le approvazioni: %+v", apps)
	}
	if latest, _ := review.Latest(stateDir); latest != nil && latest.Decision == "approved" {
		t.Fatal("undo non ha tolto la decisione salvata")
	}
	addFeedback(t, stateDir, feedback.Comment{Round: 1, Target: feedback.Target{Kind: "change", Ref: "k1"}, Text: "y"})
	if rec := do(t, h, http.MethodPost, "/api/decision", `{"round":1,"decision":"sent_back"}`); rec.Code != http.StatusNoContent {
		t.Fatalf("dopo undo la decisione non si può ripetere: %d", rec.Code)
	}
	if got := <-decided; got != "sent_back" {
		t.Fatalf("canale = %q, atteso sent_back (approved annullata non si consegna)", got)
	}
}

func TestUndoAfterWindow409(t *testing.T) {
	s, _, _, decided := decisionServer(t, 20*time.Millisecond)
	h := s.routes()
	if rec := do(t, h, http.MethodPost, "/api/decision", `{"round":1,"decision":"approved","approve_unseen":true}`); rec.Code != http.StatusNoContent {
		t.Fatalf("approved = %d", rec.Code)
	}
	select {
	case got := <-decided:
		if got != "approved" {
			t.Fatalf("canale = %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("la finestra non si è chiusa")
	}
	if rec := do(t, h, http.MethodPost, "/api/decision/undo", ""); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "too late") {
		t.Fatalf("undo dopo la finestra = %d %q", rec.Code, rec.Body.String())
	}
}

// Una scrittura che fallisce alla scadenza lascia il round aperto: nulla resta approvato, la pagina lo dice e l'utente può riprovare.
func TestConfirmFailureKeepsRoundOpen(t *testing.T) {
	s, r, stateDir, decided := decisionServer(t, 20*time.Millisecond)
	h := s.routes()
	// rounds è un file: review.Save non riesce a crearlo, quindi la decisione non si salva.
	if err := os.WriteFile(filepath.Join(stateDir, "rounds"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if rec := do(t, h, http.MethodPost, "/api/decision", `{"round":1,"decision":"approved","approve_unseen":true}`); rec.Code != http.StatusNoContent {
		t.Fatalf("approved = %d: %s", rec.Code, rec.Body.String())
	}
	st := waitDecision(t, h)
	if st.Pending || st.Done || st.Error == "" {
		t.Fatalf("dopo il fallimento: %+v", st)
	}
	if body := do(t, h, http.MethodGet, "/recap", "").Body.String(); strings.Contains(body, `data-error=""`) {
		t.Fatal("la pagina non mostra l'errore di consegna")
	}
	select {
	case got := <-decided:
		t.Fatalf("la decisione %q è partita nonostante il fallimento", got)
	default:
	}
	if apps, _ := review.Approvals(stateDir); len(apps) != 0 || r.Changes[0].Approved || len(r.ApprovedRefs) != 0 {
		t.Fatalf("approvazioni rimaste dopo il fallimento: %+v, refs %v", apps, r.ApprovedRefs)
	}
	if r.Decision != "" {
		t.Fatalf("Decision = %q dopo il fallimento", r.Decision)
	}
	// Il round è ancora aperto: un nuovo tentativo riuscito consegna e cancella l'errore.
	if err := os.Remove(filepath.Join(stateDir, "rounds")); err != nil {
		t.Fatal(err)
	}
	if rec := do(t, h, http.MethodPost, "/api/decision", `{"round":1,"decision":"approved","approve_unseen":true}`); rec.Code != http.StatusNoContent {
		t.Fatalf("nuovo tentativo = %d: %s", rec.Code, rec.Body.String())
	}
	if got := waitDecided(t, decided); got != "approved" {
		t.Fatalf("canale = %q", got)
	}
}

// Nulla viene scritto prima della scadenza: approve_unseen decide, ma il disco cambia solo alla conferma.
func TestDecisionWritesNothingBeforeWindow(t *testing.T) {
	s, r, stateDir, _ := decisionServer(t, time.Hour)
	if rec := do(t, s.routes(), http.MethodPost, "/api/decision", `{"round":1,"decision":"approved","approve_unseen":true}`); rec.Code != http.StatusNoContent {
		t.Fatalf("approved = %d: %s", rec.Code, rec.Body.String())
	}
	if apps, _ := review.Approvals(stateDir); len(apps) != 0 {
		t.Fatalf("approvazioni scritte prima della scadenza: %+v", apps)
	}
	if latest, _ := review.Latest(stateDir); latest != nil {
		t.Fatalf("round salvato prima della scadenza: decisione %q", latest.Decision)
	}
	if r.Changes[0].Approved {
		t.Fatal("la change risulta approvata prima della scadenza")
	}
}

// Un click da una pagina vecchia (round non più corrente) non approva né registra nulla.
func TestDecisionStaleRoundIsRejected(t *testing.T) {
	r, stateDir := testRound(t)
	addFeedback(t, stateDir, feedback.Comment{Round: 1, Target: feedback.Target{Kind: "change", Ref: "k1"}, Text: "x"})
	decided := make(chan string, 1)
	h := Handler(stateDir, r, nil, decided)
	if rec := do(t, h, http.MethodPost, "/api/decision", `{"round":2,"decision":"sent_back"}`); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "round 2") {
		t.Fatalf("sent_back di un round vecchio = %d %q", rec.Code, rec.Body.String())
	}
	if rec := do(t, h, http.MethodPost, "/api/decision", `{"round":2,"decision":"approved","approve_unseen":true}`); rec.Code != http.StatusConflict {
		t.Fatalf("approved di un round vecchio = %d, atteso 409", rec.Code)
	}
	select {
	case got := <-decided:
		t.Fatalf("il round vecchio ha registrato %q", got)
	default:
	}
	if apps, _ := review.Approvals(stateDir); len(apps) != 0 {
		t.Fatalf("approvazioni da un round vecchio: %+v", apps)
	}
}

// Undo e restore arrivano solo da JavaScript: un form text/plain non passa.
func TestUndoAndRestoreRequireJSON(t *testing.T) {
	s, _, stateDir, _ := decisionServer(t, time.Hour)
	h := s.routes()
	addFeedback(t, stateDir, feedback.Comment{Round: 1, Target: feedback.Target{Kind: "change", Ref: "k1"}, Text: "x"})
	for _, path := range []string{"/api/decision/undo", "/api/comments/c001/restore"} {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader("x=1"))
		req.Header.Set("Content-Type", "text/plain")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnsupportedMediaType {
			t.Fatalf("POST %s con text/plain = %d, atteso 415", path, rec.Code)
		}
	}
}

// Dopo una decisione le regole non si accettano più, come gli altri scritti.
func TestRulesBlockedAfterDecision(t *testing.T) {
	r, stateDir := testRound(t)
	addFeedback(t, stateDir, feedback.Comment{Round: 1, Target: feedback.Target{Kind: "change", Ref: "k1"}, Text: "x"})
	h := Handler(stateDir, r, nil, make(chan string, 1))
	if rec := do(t, h, http.MethodPost, "/api/decision", `{"round":1,"decision":"sent_back"}`); rec.Code != http.StatusNoContent {
		t.Fatalf("sent_back = %d", rec.Code)
	}
	if rec := do(t, h, http.MethodPost, "/api/rules", `{"endpoint":"GET /x","path":"/y"}`); rec.Code != http.StatusConflict {
		t.Fatalf("rules dopo la decisione = %d, atteso 409", rec.Code)
	}
}

// GET /api/decision dice alla pagina se la decisione è in attesa, con i secondi che restano, e se è stata annullata.
func TestDecisionStateReportsPending(t *testing.T) {
	s, _, _, _ := decisionServer(t, time.Hour)
	h := s.routes()
	if st := waitDecisionNow(t, h); st.Pending || st.Done {
		t.Fatalf("prima della decisione: %+v", st)
	}
	if rec := do(t, h, http.MethodPost, "/api/decision", `{"round":1,"decision":"approved","approve_unseen":true}`); rec.Code != http.StatusNoContent {
		t.Fatalf("approved = %d", rec.Code)
	}
	if st := waitDecisionNow(t, h); !st.Pending || st.RemainingMS <= 0 {
		t.Fatalf("in attesa: %+v", st)
	}
	if rec := do(t, h, http.MethodPost, "/api/decision/undo", `{}`); rec.Code != http.StatusNoContent {
		t.Fatalf("undo = %d", rec.Code)
	}
	if st := waitDecisionNow(t, h); st.Pending || st.Done || st.Error != "" {
		t.Fatalf("dopo l'annullamento: %+v", st)
	}
}

// Ricaricando durante la finestra la pagina riprende il toast dell'UNDO con i secondi che restano.
func TestRecapShowsPendingUndo(t *testing.T) {
	s, _, _, _ := decisionServer(t, time.Minute)
	h := s.routes()
	if rec := do(t, h, http.MethodPost, "/api/decision", `{"round":1,"decision":"approved","approve_unseen":true}`); rec.Code != http.StatusNoContent {
		t.Fatalf("approved = %d", rec.Code)
	}
	body := do(t, h, http.MethodGet, "/recap", "").Body.String()
	if !strings.Contains(body, `data-pending-seconds="59"`) || !strings.Contains(body, `data-round="1"`) {
		t.Fatalf("il Recap non riprende la finestra in attesa")
	}
}

// waitDecided aspetta la decisione consegnata a Serve.
func waitDecided(t *testing.T, decided <-chan string) string {
	t.Helper()
	select {
	case got := <-decided:
		return got
	case <-time.After(2 * time.Second):
		t.Fatal("la decisione non è arrivata")
	}
	return ""
}

// waitDecision aspetta che la decisione in attesa finisca (consegnata o fallita) e restituisce lo stato.
func waitDecision(t *testing.T, h http.Handler) decisionView {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		st := waitDecisionNow(t, h)
		if !st.Pending || time.Now().After(deadline) {
			return st
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// waitDecisionNow legge lo stato della decisione adesso.
func waitDecisionNow(t *testing.T, h http.Handler) decisionView {
	t.Helper()
	// Richiesta con il contesto già chiuso: la GET risponde subito con lo stato, senza aspettare la consegna.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/decision", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var st decisionView
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	return st
}

// Un revisore non disponibile si dice nel Recap: il giro va avanti senza le sue segnalazioni.
func TestRecapReviewerError(t *testing.T) {
	r, stateDir := testRound(t)
	r.ReviewerError = "boom"
	if body := do(t, Handler(stateDir, r, nil, make(chan string, 1)), http.MethodGet, "/recap", "").Body.String(); !strings.Contains(body, "Reviewer unavailable: boom") {
		t.Fatal("con ReviewerError il Recap non mostra \"Reviewer unavailable\"")
	}
}

// Una change che il revisore non cita porta il badge sulla sua pagina.
func TestChangePageMissedBadge(t *testing.T) {
	r, stateDir := testRound(t)
	r.Area.BE = true
	r.Changes[0].Intents = []string{"sconto-15"}
	r.Missed = []string{"k1"}
	if body := do(t, Handler(stateDir, r, nil, make(chan string, 1)), http.MethodGet, "/backend", "").Body.String(); !strings.Contains(body, "not cited by the reviewer") {
		t.Fatal("la change non citata non ha il badge")
	}
}

// calls con un oggetto per chiamata: una riga per chiamata, con l'esito.
func TestChangePageCallsOnePerLine(t *testing.T) {
	r, stateDir := testRound(t)
	r.Area.BE = true
	r.Changes[0].Kind = "calls"
	r.Changes[0].Intents = []string{"sconto-15"}
	r.Changes[0].Head = `[{"method":"GET","url":"http://x/rate","status":200},{"method":"POST","url":"http://x/pay","status":0}]`
	body := do(t, Handler(stateDir, r, nil, make(chan string, 1)), http.MethodGet, "/backend", "").Body.String()
	for _, want := range []string{"GET http://x/rate · 200", "POST http://x/pay · no response"} {
		if !strings.Contains(body, want) {
			t.Fatalf("la pagina non contiene %q", want)
		}
	}
}

// calls come lista di stringhe, e queries: stessa resa, una riga per elemento.
func TestChangePageStringListsOnePerLine(t *testing.T) {
	for _, kind := range []string{"calls", "queries"} {
		r, stateDir := testRound(t)
		r.Area.BE = true
		r.Changes[0].Kind = kind
		r.Changes[0].Intents = []string{"sconto-15"}
		r.Changes[0].Head = `["GET http://127.0.0.1:18999/rate","GET http://127.0.0.1:18999/rate"]`
		body := do(t, Handler(stateDir, r, nil, make(chan string, 1)), http.MethodGet, "/backend", "").Body.String()
		if !strings.Contains(body, "GET http://127.0.0.1:18999/rate\nGET http://127.0.0.1:18999/rate") {
			t.Fatalf("%s: le stringhe non sono una per riga", kind)
		}
	}
}

// Approvare una Key segna tutte le sue occorrenze: il verdetto del Recap diventa "Ready for PR".
func TestApproveMarksAllWithKey(t *testing.T) {
	r, stateDir := verdictRound(), t.TempDir()
	r.Changes = append(r.Changes, model.Change{Key: "k1", Endpoint: "POST /checkout", Kind: "changed", Path: "/total", Base: "90", Head: "85", Relevance: "high"})
	h := Handler(stateDir, r, nil, make(chan string, 1))
	if rec := do(t, h, http.MethodPost, "/api/approve", `{"key":"k1","round":1}`); rec.Code != http.StatusNoContent {
		t.Fatalf("approve = %d: %s", rec.Code, rec.Body.String())
	}
	body := do(t, h, http.MethodGet, "/recap", "").Body.String()
	if strings.Contains(body, "Not ready") || !strings.Contains(body, "Ready for PR") {
		t.Fatal("dopo l'approvazione di una Key condivisa il verdetto non è \"Ready for PR\"")
	}
}

// La seconda approvazione, fatta dalla pagina, propone la regola nello stesso giro.
func TestApproveSuggestsRuleInSameRound(t *testing.T) {
	r, stateDir := testRound(t)
	r.N = 2
	old := r.Changes[0]
	old.Key = "k0"
	if err := review.Approve(stateDir, old, 1); err != nil {
		t.Fatal(err)
	}
	h := Handler(stateDir, r, nil, make(chan string, 1))
	if rec := do(t, h, http.MethodPost, "/api/approve", `{"key":"k1","round":2}`); rec.Code != http.StatusNoContent {
		t.Fatalf("approve = %d: %s", rec.Code, rec.Body.String())
	}
	if body := do(t, h, http.MethodGet, "/recap", "").Body.String(); !strings.Contains(body, "PROPOSED RULES") {
		t.Fatal("dopo la seconda approvazione la regola non è proposta")
	}
}

// Accettata una regola, sparisce dal Recap.
func TestAcceptRuleHidesSuggestion(t *testing.T) {
	r, stateDir := testRound(t)
	r.SuggestedRules = []rules.Rule{{Endpoint: "GET /users", Path: "/*/last_seen", Action: "ignore"}}
	h := Handler(stateDir, r, nil, make(chan string, 1))
	if body := do(t, h, http.MethodGet, "/recap", "").Body.String(); !strings.Contains(body, "/*/last_seen") {
		t.Fatal("la regola proposta non compare nel Recap")
	}
	if rec := do(t, h, http.MethodPost, "/api/rules", `{"endpoint":"GET /users","path":"/*/last_seen"}`); rec.Code != http.StatusNoContent {
		t.Fatalf("rules = %d: %s", rec.Code, rec.Body.String())
	}
	if body := do(t, h, http.MethodGet, "/recap", "").Body.String(); strings.Contains(body, "/*/last_seen") || strings.Contains(body, "PROPOSED RULES") {
		t.Fatal("dopo Accetta la regola è ancora nel Recap")
	}
}

// La pagina chiede l'esito subito dopo la decisione e aspetta: anche se Serve ha già chiuso il server
// alla decisione, la richiesta in corso riceve l'esito. Qui il server è vero, e Shutdown parte alla decisione.
func TestApprovalConfirmationReachesPage(t *testing.T) {
	s, _, _, decided := decisionServer(t, 200*time.Millisecond)
	srv := &http.Server{Handler: s.routes()}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.Serve(ln) }()
	go func() {
		<-decided // come Serve: alla decisione il server si chiude
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	}()
	base := "http://" + ln.Addr().String()
	res, err := http.Post(base+"/api/decision", "application/json", strings.NewReader(`{"round":1,"decision":"approved","approve_unseen":true}`))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("approved = %d", res.StatusCode)
	}
	res, err = http.Get(base + "/api/decision")
	if err != nil {
		t.Fatalf("GET dopo la decisione: %v", err)
	}
	defer res.Body.Close()
	var st decisionView
	if err := json.NewDecoder(res.Body).Decode(&st); err != nil {
		t.Fatal(err)
	}
	if !st.Done || st.Error != "" || st.Pending {
		t.Fatalf("esito = %+v, atteso consegnata", st)
	}
}

// Ctrl+C con una approvazione in attesa: il timer non scrive più niente dopo abort.
func TestAbortCancelsPendingApproval(t *testing.T) {
	s, r, stateDir, decided := decisionServer(t, 20*time.Millisecond)
	h := s.routes()
	if rec := do(t, h, http.MethodPost, "/api/decision", `{"round":1,"decision":"approved","approve_unseen":true}`); rec.Code != http.StatusNoContent {
		t.Fatalf("approved = %d: %s", rec.Code, rec.Body.String())
	}
	s.abort()
	select {
	case got := <-decided:
		t.Fatalf("abort non ha fermato la decisione: %q", got)
	case <-time.After(80 * time.Millisecond):
	}
	if apps, _ := review.Approvals(stateDir); len(apps) != 0 || r.Changes[0].Approved {
		t.Fatalf("approvazioni scritte dopo l'abort: %+v", apps)
	}
	if latest, _ := review.Latest(stateDir); latest != nil {
		t.Fatalf("decisione salvata dopo l'abort: %q", latest.Decision)
	}
}

// Una modifica dei commenti cancella l'errore di consegna: il round va avanti.
func TestCommentWriteClearsFailure(t *testing.T) {
	s, _, _, _ := decisionServer(t, time.Hour)
	h := s.routes()
	s.failed = "mkdir: boom" // lasciato da una consegna fallita
	if rec := do(t, h, http.MethodPost, "/api/comments", `{"round":1,"target":{"kind":"change","ref":"k1"},"text":"x"}`); rec.Code != http.StatusOK {
		t.Fatalf("comments = %d: %s", rec.Code, rec.Body.String())
	}
	if st := waitDecisionNow(t, h); st.Error != "" {
		t.Fatalf("l'errore resta dopo un commento: %+v", st)
	}
}

// Se il disco non si lascia pulire, lo stato in memoria si pulisce comunque e l'errore torna.
func TestRevertKeepsMemoryWhenDiskFails(t *testing.T) {
	s, r, stateDir, _ := decisionServer(t, time.Hour)
	r.Changes[0].Approved = true
	r.ApprovedRefs = []string{"ref1"}
	// approved.json è una cartella: review.Revert non riesce a leggerlo.
	if err := os.Mkdir(filepath.Join(stateDir, "approved.json"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := s.revert([]string{"k1"}, []string{"ref1"}); err == nil {
		t.Fatal("revert senza errore con il disco rotto")
	}
	if r.Changes[0].Approved || len(r.ApprovedRefs) != 0 {
		t.Fatalf("stato in memoria non pulito: approved=%v refs=%v", r.Changes[0].Approved, r.ApprovedRefs)
	}
}

// Frontend › Components: una card per componente, con stato e etichetta; quella scelta è aria-current e ha il confronto.
func TestComponentsPageCards(t *testing.T) {
	r, stateDir := frontendRound(t)
	r.Affected = append(r.Affected, workspace.Affected{Name: "DateFilter", File: "frontend/src/components/DateFilter.tsx", New: true})
	r.Components = []string{"Cart", "DateFilter"}
	writeFixture(t, stateDir, "Cart", "pieno")
	h := Handler(stateDir, r, Previews{"Cart": cartPreviews["Cart"], "DateFilter": {"", "http://127.0.0.1:18102/?component=DateFilter"}}, make(chan string, 1))
	if rec := do(t, h, http.MethodPost, "/api/visual", `{"component":"Cart","scenario":"pieno","same":false}`); rec.Code != http.StatusNoContent {
		t.Fatalf("POST = %d", rec.Code)
	}
	body := do(t, h, http.MethodGet, "/frontend/components?component=Cart", "").Body.String()
	for _, want := range []string{"Cart.tsx", "DateFilter.tsx", "! LOOKS DIFFERENT", "NEW</span>", `aria-current="true"`, "/fe/Cart?embed=1"} {
		if !strings.Contains(body, want) {
			t.Errorf("/frontend/components non contiene %q", want)
		}
	}
	if strings.Contains(body, "Full app") {
		t.Error("la scheda Full app non deve comparire prima del Task 19")
	}
}

// Il confronto in linea (embed=1) non mostra la cornice: niente navigazione né barra dello scenario.
func TestFEEmbedHidesChrome(t *testing.T) {
	r, stateDir := frontendRound(t)
	writeFixture(t, stateDir, "Cart", "pieno")
	h := Handler(stateDir, r, cartPreviews, make(chan string, 1))
	page := do(t, h, http.MethodGet, "/fe/Cart?embed=1&scenario=pieno", "").Body.String()
	if strings.Contains(page, "fe-back") || strings.Contains(page, `class="top"`) || !strings.Contains(page, "embed") {
		t.Fatal("con embed=1 la pagina mostra ancora la cornice")
	}
	full := do(t, h, http.MethodGet, "/fe/Cart", "").Body.String()
	if !strings.Contains(full, "fe-back") {
		t.Fatal("senza embed la navigazione deve esserci")
	}
}

// Un commento sull'elemento aperto dentro un intento porta l'ID dell'intento nelle prove.
func TestElementCommentCarriesIntentID(t *testing.T) {
	r, stateDir := frontendRound(t)
	h := Handler(stateDir, r, cartPreviews, make(chan string, 1))
	body := `{"round":1,"target":{"kind":"element","ref":"Cart|pieno|head|button.pay"},"text":"too small","head_html":"<button>","intent_id":"sconto-15"}`
	if rec := do(t, h, http.MethodPost, "/api/comments", body); rec.Code != http.StatusOK {
		t.Fatalf("POST = %d: %s", rec.Code, rec.Body.String())
	}
	open, err := feedback.Open(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(open) != 1 || open[0].Evidence["intent_id"] != "sconto-15" {
		t.Fatalf("prove del commento = %v, voluto intent_id sconto-15", open)
	}
}

// clearEntries toglie le voci del giro di prova: il giro è senza modifiche.
func clearEntries(r *review.Round) {
	r.ByIntent = map[string][]intent.Hunk{}
	r.Undeclared = nil
	r.Changes = nil
}

// Un commento da una pagina di un round vecchio non entra nel round nuovo.
func TestCommentRejectsOtherRound(t *testing.T) {
	r, stateDir := testRound(t)
	h := Handler(stateDir, r, nil, make(chan string, 1))
	if rec := do(t, h, http.MethodPost, "/api/comments", `{"round":2,"target":{"kind":"change","ref":"k1"},"text":"old tab"}`); rec.Code != http.StatusConflict {
		t.Fatalf("commento su un altro round = %d, voluto 409", rec.Code)
	}
	if open, _ := feedback.Open(stateDir); len(open) != 0 {
		t.Fatalf("commento salvato su un altro round: %+v", open)
	}
}

// Nessun testo sotto 12px nel foglio di stile della review.
func TestNoTextUnder12px(t *testing.T) {
	css, err := staticFS.ReadFile("static/style.css")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range regexp.MustCompile(`font(?:-size)?:\s*(\d+)px`).FindAllStringSubmatch(string(css), -1) {
		if n, _ := strconv.Atoi(m[1]); n < 12 {
			t.Errorf("font-size %dpx in style.css, minimo 12px", n)
		}
	}
}

// Ogni differenza, segnalazione e hunk non dichiarato si commenta dalla sua card: anche una differenza senza intento.
func TestEveryItemOffersComment(t *testing.T) {
	r, stateDir := testRound(t)
	r.Area.BE = true
	r.Findings = []reviewer.Finding{{ID: "f001", File: "backend/main.py", Line: 11, Text: "x", Status: "unverified"}}
	h := Handler(stateDir, r, nil, make(chan string, 1))
	var body string
	for _, page := range []string{"/backend?change=1", "/backend?change=2", "/backend?change=3"} {
		body += do(t, h, http.MethodGet, page, "").Body.String()
	}
	for _, want := range []string{`data-kind="change" data-ref="k1"`, `data-kind="finding" data-ref="f001"`, `data-kind="undeclared" data-ref="backend/main.py:10-12"`} {
		if !strings.Contains(body, want) {
			t.Errorf("manca il composer %s", want)
		}
	}
}

// Una round il cui solo punto aperto è una differenza in "Not linked to a change" offre il commento su quella differenza.
func TestNotLinkedChangeOffersComment(t *testing.T) {
	r := &review.Round{N: 1, Area: workspace.Area{BE: true}, Changes: []model.Change{{Key: "k9", Endpoint: "GET /x", Kind: "changed", Path: "/a", Base: "1", Head: "2", Relevance: "low"}}}
	h := Handler(t.TempDir(), r, nil, make(chan string, 1))
	body := do(t, h, http.MethodGet, "/backend", "").Body.String()
	if !strings.Contains(body, `data-action="open-composer" data-kind="change"`) || !strings.Contains(body, `data-kind="change" data-ref="k9"`) {
		t.Fatal("la differenza non collegata a nessun intento non offre il commento")
	}
}

// Un commento su un hunk non dichiarato tiene le differenze del suo gruppo, come un commento di riga.
func TestUndeclaredCommentHoldsGroupDifferences(t *testing.T) {
	r, stateDir := testRound(t)
	r.Area.BE = true
	r.Changes[0].Undeclared = true
	h := Handler(stateDir, r, nil, make(chan string, 1))
	if rec := do(t, h, http.MethodPost, "/api/comments", `{"round":1,"target":{"kind":"undeclared","ref":"backend/main.py:10-12"},"text":"x"}`); rec.Code != http.StatusOK {
		t.Fatalf("commento su hunk = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := do(t, h, http.MethodPost, "/api/approve", `{"group":"X","side":"backend","round":1}`); rec.Code != http.StatusNoContent {
		t.Fatalf("approve = %d: %s", rec.Code, rec.Body.String())
	}
	apps, _ := review.Approvals(stateDir)
	refs, _ := review.ApprovedRefs(stateDir)
	if len(apps)+len(refs) != 0 {
		t.Fatalf("con commento su hunk approvato: %v %v", apps, refs)
	}
}
