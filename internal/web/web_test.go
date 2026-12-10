package web

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"

	"trip-sitter/internal/evidence"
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
		Intents:    []intent.Intent{{ID: "sconto-15", Title: "Sconto 15%"}},
		ByIntent:   map[string][]intent.Hunk{"sconto-15": {{File: "backend/pricing.py", Start: 3, End: 4, Text: "+RATE = 0.15"}}},
		Undeclared: []intent.Hunk{{File: "backend/main.py", Start: 10, End: 12, Text: "+created = 1"}},
		Components: []string{"Cart"},
	}, t.TempDir()
}

func do(t *testing.T, h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestIndexSections(t *testing.T) {
	r, stateDir := testRound(t)
	rec := do(t, Handler(stateDir, r, nil, make(chan string, 1)), http.MethodGet, "/legacy", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET / = %d", rec.Code)
	}
	for _, want := range []string{"Undeclared changes", "POST /checkout"} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Fatalf("la pagina non contiene %q", want)
		}
	}
}

func TestIndexShowsCommands(t *testing.T) {
	r, stateDir := testRound(t)
	r.Commands = []evidence.Command{{Command: "pytest -q", Stdout: "3 passed"}}
	rec := do(t, Handler(stateDir, r, nil, make(chan string, 1)), http.MethodGet, "/legacy", "")
	for _, want := range []string{"pytest -q", "exit code not reported", "3 passed"} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Fatalf("la sezione comandi non contiene %q", want)
		}
	}
}

func TestApprove(t *testing.T) {
	r, stateDir := testRound(t)
	rec := do(t, Handler(stateDir, r, nil, make(chan string, 1)), http.MethodPost, "/api/approve", `{"key":"k1"}`)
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

func TestApproveShowsOnReload(t *testing.T) {
	r, stateDir := testRound(t)
	h := Handler(stateDir, r, nil, make(chan string, 1))
	if rec := do(t, h, http.MethodPost, "/api/approve", `{"key":"k1"}`); rec.Code != http.StatusNoContent {
		t.Fatalf("approve = %d: %s", rec.Code, rec.Body.String())
	}
	rec := do(t, h, http.MethodGet, "/legacy", "")
	if !strings.Contains(rec.Body.String(), "· approved") {
		t.Fatalf("dopo l'approvazione la pagina non mostra il badge \"approved\"")
	}
}

func TestApproveUnknownKey(t *testing.T) {
	r, stateDir := testRound(t)
	rec := do(t, Handler(stateDir, r, nil, make(chan string, 1)), http.MethodPost, "/api/approve", `{"key":"nope"}`)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("approve con key sconosciuta = %d, atteso 404", rec.Code)
	}
}

func TestCommentOnChangeHasEvidence(t *testing.T) {
	r, stateDir := testRound(t)
	body := `{"target":{"kind":"change","ref":"k1"},"text":"Questa differenza non è voluta: correggila."}`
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

	if rec := do(t, h, http.MethodPost, "/api/decision", `{"decision":"maybe"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("decisione sconosciuta = %d, atteso 400", rec.Code)
	}
	if rec := do(t, h, http.MethodPost, "/api/decision", `{"decision":"sent_back"}`); rec.Code != http.StatusNoContent {
		t.Fatalf("decision = %d: %s", rec.Code, rec.Body.String())
	}
	if got := <-decided; got != "sent_back" {
		t.Fatalf("canale = %q, atteso sent_back", got)
	}
	if rec := do(t, h, http.MethodPost, "/api/decision", `{"decision":"approved"}`); rec.Code != http.StatusConflict {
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
	body := `{"target":{"kind":"element","ref":"Cart|default|head|button.pay"},"text":"Il bottone è sparito.","base_html":"<button>Pay</button>","head_html":"<button>Pagare</button>"}`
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
	body := `{"target":{"kind":"element","ref":"Cart|default|head|button.pay"},"text":"Compare solo qui.","base_html":"","head_html":"<button>Pagare</button>"}`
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
	do(t, h, http.MethodPost, "/api/comments", `{"target":{"kind":"element","ref":"Cart|default|head|button.pay"},"text":"Nota uno."}`)
	do(t, h, http.MethodPost, "/api/comments", `{"target":{"kind":"element","ref":"Cart|altro|base|h1"},"text":"Altro scenario."}`)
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
	do(t, h, http.MethodPost, "/api/comments", `{"target":{"kind":"element","ref":"Cart|default|base|p"},"text":"<b>x</b>"}`)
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

func TestVerdictNotReady(t *testing.T) {
	r, stateDir := verdictRound(), t.TempDir()
	body := do(t, Handler(stateDir, r, nil, make(chan string, 1)), http.MethodGet, "/legacy", "").Body.String()
	for _, want := range []string{"Not ready", "1 unapproved high difference"} {
		if !strings.Contains(body, want) {
			t.Fatalf("la pagina non contiene %q", want)
		}
	}
}

func TestVerdictAfterApprove(t *testing.T) {
	r, stateDir := verdictRound(), t.TempDir()
	h := Handler(stateDir, r, nil, make(chan string, 1))
	if rec := do(t, h, http.MethodPost, "/api/approve", `{"key":"k1"}`); rec.Code != http.StatusNoContent {
		t.Fatalf("approve = %d: %s", rec.Code, rec.Body.String())
	}
	body := do(t, h, http.MethodGet, "/legacy", "").Body.String()
	if strings.Contains(body, "Not ready") || !strings.Contains(body, "Ready for PR") {
		t.Fatalf("dopo l'approvazione il verdetto non è \"Ready for PR\"")
	}
}

func TestVerdictEmptyRound(t *testing.T) {
	r := &review.Round{N: 1}
	body := do(t, Handler(t.TempDir(), r, nil, make(chan string, 1)), http.MethodGet, "/legacy", "").Body.String()
	if !strings.Contains(body, "Ready for PR") {
		t.Fatalf("round vuoto: la pagina non contiene \"Ready for PR\"")
	}
}

func testFinding() reviewer.Finding {
	return reviewer.Finding{ID: "f001", File: "app/pricing.py", Line: 12, Text: "sconto applicato due volte", Severity: "high", ConfirmedBy: []string{"k1"}, Status: "confirmed"}
}

func TestIndexFindings(t *testing.T) {
	r, stateDir := testRound(t)
	r.Findings = []reviewer.Finding{testFinding()}
	rec := do(t, Handler(stateDir, r, nil, make(chan string, 1)), http.MethodGet, "/legacy", "")
	for _, want := range []string{"app/pricing.py:12", "Reviewer · confirmed · Y1"} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Fatalf("la sezione segnalazioni non contiene %q", want)
		}
	}
}

func TestIndexReviewerError(t *testing.T) {
	r, stateDir := testRound(t)
	r.ReviewerError = "boom"
	rec := do(t, Handler(stateDir, r, nil, make(chan string, 1)), http.MethodGet, "/legacy", "")
	if !strings.Contains(rec.Body.String(), "Reviewer unavailable: boom") {
		t.Fatalf("con ReviewerError la pagina non mostra \"Reviewer unavailable\"")
	}
}

func TestIndexMissedBadge(t *testing.T) {
	r, stateDir := testRound(t)
	r.Changes = append(r.Changes, model.Change{Key: "k2", Endpoint: "POST /checkout", Kind: "changed", Path: "/tax", Relevance: "medium"})
	r.Missed = []string{"k2"}
	rec := do(t, Handler(stateDir, r, nil, make(chan string, 1)), http.MethodGet, "/legacy", "")
	if !strings.Contains(rec.Body.String(), "not cited by the reviewer") {
		t.Fatalf("la change non citata non ha il badge")
	}
}

func TestCommentOnFindingHasEvidence(t *testing.T) {
	r, stateDir := testRound(t)
	r.Findings = []reviewer.Finding{testFinding()}
	body := `{"target":{"kind":"finding","ref":"f001"},"text":"Confermo: lo sconto è doppio."}`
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
	body := `{"target":{"kind":"finding","ref":"f999"},"text":"?"}`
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

func TestAcceptRuleHidesSuggestion(t *testing.T) {
	r, stateDir := testRound(t)
	r.SuggestedRules = []rules.Rule{{Endpoint: "GET /users", Path: "/*/last_seen", Action: "ignore"}}
	h := Handler(stateDir, r, nil, make(chan string, 1))
	if body := do(t, h, http.MethodGet, "/legacy", "").Body.String(); !strings.Contains(body, "/*/last_seen") {
		t.Fatalf("la regola proposta non compare in pagina")
	}
	if rec := do(t, h, http.MethodPost, "/api/rules", `{"endpoint":"GET /users","path":"/*/last_seen"}`); rec.Code != http.StatusNoContent {
		t.Fatalf("rules = %d: %s", rec.Code, rec.Body.String())
	}
	body := do(t, h, http.MethodGet, "/legacy", "").Body.String()
	if strings.Contains(body, "/*/last_seen") || !strings.Contains(body, "No proposed rules.") {
		t.Fatalf("dopo Accetta la regola è ancora in pagina")
	}
}

func TestApproveMarksAllWithKey(t *testing.T) {
	r, stateDir := verdictRound(), t.TempDir()
	r.Changes = append(r.Changes, model.Change{Key: "k1", Endpoint: "POST /checkout", Kind: "changed", Path: "/total", Base: "90", Head: "85", Relevance: "high"})
	h := Handler(stateDir, r, nil, make(chan string, 1))
	if rec := do(t, h, http.MethodPost, "/api/approve", `{"key":"k1"}`); rec.Code != http.StatusNoContent {
		t.Fatalf("approve = %d: %s", rec.Code, rec.Body.String())
	}
	body := do(t, h, http.MethodGet, "/legacy", "").Body.String()
	if strings.Contains(body, `data-state="open"`) {
		t.Fatalf("dopo l'approvazione la change con Key k1 è ancora aperta")
	}
	if strings.Contains(body, "Not ready") || !strings.Contains(body, "Ready for PR") {
		t.Fatalf("dopo l'approvazione di una Key condivisa il verdetto non è \"Ready for PR\"")
	}
}

func TestIndexGroupsByKey(t *testing.T) {
	r, stateDir := testRound(t)
	k1 := model.Change{Key: "k1", Endpoint: "POST /checkout", Kind: "calls", Relevance: "high"}
	r.Changes = []model.Change{k1, k1, k1, {Key: "k2", Endpoint: "GET /users", Kind: "added", Path: "/x", Relevance: "low"}}
	body := do(t, Handler(stateDir, r, nil, make(chan string, 1)), http.MethodGet, "/legacy", "").Body.String()
	if n := strings.Count(body, `data-kind="change"`); n != 2 {
		t.Fatalf("righe delle differenze = %d, attese 2 (una per Key)", n)
	}
	if !strings.Contains(body, "in 3 requests") {
		t.Fatalf("la riga della Key k1 non dice \"in 3 requests\"")
	}
	if n := strings.Count(body, `data-ref="k1"`); n != 1 {
		t.Fatalf("data-ref=\"k1\" compare %d volte, atteso 1", n)
	}
}

func TestSummaryCountsKeys(t *testing.T) {
	r, stateDir := testRound(t)
	c := model.Change{Key: "k1", Endpoint: "POST /checkout", Kind: "changed", Path: "/total", Relevance: "high"}
	r.Changes = []model.Change{c, c, c}
	body := do(t, Handler(stateDir, r, nil, make(chan string, 1)), http.MethodGet, "/legacy", "").Body.String()
	if n := strings.Count(body, `data-kind="change"`); n != 1 {
		t.Fatalf("la Key compare %d volte, attesa 1", n)
	}
}

// Dopo "Correggi" la pagina si ricarica: il commento deve vedersi, non solo il contatore.
func TestIndexListsOpenComments(t *testing.T) {
	r, stateDir := testRound(t)
	h := Handler(stateDir, r, nil, make(chan string, 1))
	do(t, h, http.MethodPost, "/api/comments", `{"target":{"kind":"change","ref":"k1"},"text":"Questa differenza non è voluta: correggila."}`)
	body := do(t, h, http.MethodGet, "/legacy", "").Body.String()
	for _, want := range []string{"Open comments", "correggila"} {
		if !strings.Contains(body, want) {
			t.Fatalf("la pagina non contiene %q", want)
		}
	}
}

// Un commento su un elemento si legge come Componente · scenario · lato, non col riferimento grezzo.
func TestIndexElementCommentReadable(t *testing.T) {
	r, stateDir := testRound(t)
	pv := Previews{"Cart": {"http://127.0.0.1:18101/", "http://127.0.0.1:18102/"}}
	h := Handler(stateDir, r, pv, make(chan string, 1))
	if rec := do(t, h, http.MethodPost, "/api/comments", `{"target":{"kind":"element","ref":"Cart|pieno|head|button.pay"},"text":"Keep the old label Paga"}`); rec.Code != http.StatusOK {
		t.Fatalf("comments = %d: %s", rec.Code, rec.Body.String())
	}
	body := do(t, h, http.MethodGet, "/legacy", "").Body.String()
	if !strings.Contains(body, "Cart · pieno · head") || strings.Contains(body, "Cart|pieno|head") {
		t.Fatalf("la lista dei commenti non mostra Cart · pieno · head")
	}
}

// La seconda approvazione, fatta dalla pagina, deve proporre la regola nello stesso giro.
func TestApproveSuggestsRuleInSameRound(t *testing.T) {
	r, stateDir := testRound(t)
	r.N = 2
	old := r.Changes[0]
	old.Key = "k0"
	if err := review.Approve(stateDir, old, 1); err != nil {
		t.Fatal(err)
	}
	h := Handler(stateDir, r, nil, make(chan string, 1))
	if rec := do(t, h, http.MethodPost, "/api/approve", `{"key":"k1"}`); rec.Code != http.StatusNoContent {
		t.Fatalf("approve = %d: %s", rec.Code, rec.Body.String())
	}
	if body := do(t, h, http.MethodGet, "/legacy", "").Body.String(); strings.Contains(body, "No proposed rules.") {
		t.Fatalf("dopo la seconda approvazione la regola non è proposta")
	}
}

func TestIndexCallsOnePerLine(t *testing.T) {
	r, stateDir := testRound(t)
	r.Changes = []model.Change{{Key: "k1", Endpoint: "GET /pay", Kind: "calls", Relevance: "high",
		Head: `[{"method":"GET","url":"http://x/rate","status":200},{"method":"POST","url":"http://x/pay","status":0}]`}}
	body := do(t, Handler(stateDir, r, nil, make(chan string, 1)), http.MethodGet, "/legacy", "").Body.String()
	for _, want := range []string{"GET http://x/rate · 200", "POST http://x/pay · no response"} {
		if !strings.Contains(body, want) {
			t.Fatalf("la pagina non contiene %q", want)
		}
	}
}

func TestIndexCallsStringArray(t *testing.T) {
	r, stateDir := testRound(t)
	r.Changes = []model.Change{{Key: "k1", Endpoint: "GET /pay", Kind: "calls", Relevance: "high",
		Head: `["GET http://127.0.0.1:18999/rate","GET http://127.0.0.1:18999/rate"]`}}
	body := do(t, Handler(stateDir, r, nil, make(chan string, 1)), http.MethodGet, "/legacy", "").Body.String()
	if !strings.Contains(body, "GET http://127.0.0.1:18999/rate\nGET http://127.0.0.1:18999/rate") {
		t.Fatalf("le chiamate come stringhe non sono una per riga")
	}
}

func TestStaticStyle(t *testing.T) {
	r, stateDir := testRound(t)
	rec := do(t, Handler(stateDir, r, nil, make(chan string, 1)), http.MethodGet, "/static/style.css", "")
	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/css") {
		t.Fatalf("GET /static/style.css = %d, %q", rec.Code, rec.Header().Get("Content-Type"))
	}
}

func TestIndexByIntent(t *testing.T) {
	r, stateDir := testRound(t)
	r.Changes[0].Intents = []string{"sconto-15"}
	body := do(t, Handler(stateDir, r, nil, make(chan string, 1)), http.MethodGet, "/legacy", "").Body.String()
	for _, want := range []string{"Sconto 15%", `id="e-A1"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("la vista per intento non contiene %q", want)
		}
	}
}

func TestIndexBlockingView(t *testing.T) {
	r, stateDir := testRound(t)
	r.Changes = []model.Change{
		{Key: "k1", Endpoint: "POST /checkout", Kind: "changed", Path: "/total", Head: "85", Relevance: "high"},
		{Key: "k2", Endpoint: "GET /users", Kind: "added", Path: "/x", Head: "77", Relevance: "low", Approved: true},
	}
	body := do(t, Handler(stateDir, r, nil, make(chan string, 1)), http.MethodGet, "/legacy?view=blocking", "").Body.String()
	if !strings.Contains(body, `id="e-Y1"`) || strings.Contains(body, `id="e-Y2"`) {
		t.Fatalf("vista Blocking: attesa la change alta e non quella approvata")
	}
}

func TestIndexSendBackDisabled(t *testing.T) {
	r, stateDir := testRound(t)
	body := do(t, Handler(stateDir, r, nil, make(chan string, 1)), http.MethodGet, "/legacy", "").Body.String()
	if !regexp.MustCompile(`<button[^>]*data-action="send-back"[^>]*disabled`).MatchString(body) {
		t.Fatalf("con 0 commenti il bottone send-back non è disabilitato")
	}
}

func TestIndexCommandsCollapsed(t *testing.T) {
	r, stateDir := testRound(t)
	r.Commands = []evidence.Command{{Command: "pytest -q", Stdout: "3 passed"}}
	body := do(t, Handler(stateDir, r, nil, make(chan string, 1)), http.MethodGet, "/legacy", "").Body.String()
	i := strings.Index(body, "3 passed")
	if i < 0 || strings.LastIndex(body[:i], "<details") < strings.LastIndex(body[:i], "</details>") {
		t.Fatalf("lo stdout del comando non è dentro un <details>")
	}
}

// linesRound: un giro con due intenti (sconto ha un hunk di due righe), una change per intento.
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
	rec := do(t, Handler(stateDir, r, nil, make(chan string, 1)), http.MethodPost, "/api/comments", `{"target":{"kind":"lines","ref":"backend/trips.py:36-37"},"text":"use the time zone"}`)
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
		body := `{"target":{"kind":"lines","ref":"` + ref + `"},"text":"x"}`
		if rec := do(t, h, http.MethodPost, "/api/comments", body); rec.Code != http.StatusNotFound {
			t.Fatalf("%s: POST = %d, voluto 404", ref, rec.Code)
		}
	}
}

func TestCommentOnIntent(t *testing.T) {
	r, stateDir := linesRound(t)
	h := Handler(stateDir, r, nil, make(chan string, 1))
	if rec := do(t, h, http.MethodPost, "/api/comments", `{"target":{"kind":"intent","ref":"sconto-15"},"text":"keep it simple"}`); rec.Code != http.StatusOK {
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
	if rec := do(t, h, http.MethodPost, "/api/comments", `{"target":{"kind":"lines","ref":"backend/trips.py:36-37"},"text":"use the time zone"}`); rec.Code != http.StatusOK {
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
	if rec := do(t, h, http.MethodPost, "/api/approve", `{"group":"A","round":1}`); rec.Code != http.StatusNoContent {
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
	if rec := do(t, h, http.MethodPost, "/api/approve", `{"group":"A","round":1}`); rec.Code != http.StatusNoContent {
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
	if rec := do(t, Handler(stateDir, r, nil, make(chan string, 1)), http.MethodPost, "/api/approve", `{"group":"Z","round":1}`); rec.Code != http.StatusNotFound {
		t.Fatalf("POST = %d, voluto 404", rec.Code)
	}
}

// Un gruppo fatto solo di un hunk non dichiarato si chiude con l'approvazione del gruppo X.
func TestApproveGroupClearsUndeclaredHunk(t *testing.T) {
	r := &review.Round{N: 1, Area: workspace.Area{BE: true}, Undeclared: []intent.Hunk{{File: "backend/main.py", Start: 10, End: 12, Text: "+created = 1\n+x = 2"}}}
	stateDir := t.TempDir()
	h := Handler(stateDir, r, nil, make(chan string, 1))
	if cardOf(t, cards(r, nil, 2), 2).State != "review" {
		t.Fatalf("prima dell'approvazione la card BACKEND deve essere da rivedere")
	}
	if rec := do(t, h, http.MethodPost, "/api/approve", `{"group":"X","round":1}`); rec.Code != http.StatusNoContent {
		t.Fatalf("POST = %d: %s", rec.Code, rec.Body.String())
	}
	refs, err := review.ApprovedRefs(stateDir)
	if err != nil || !slices.Equal(refs, []string{review.HunkKey(r.Undeclared[0])}) {
		t.Fatalf("approved-refs = %v, %v", refs, err)
	}
	if cardOf(t, cards(r, nil, 2), 2).State != "ok" {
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
		if rec := do(t, h, http.MethodPost, "/api/approve", `{"group":"`+g+`","round":1}`); rec.Code != http.StatusNoContent {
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
	if got := cardOf(t, cards(r, nil, 2), 2); got.State != "review" {
		t.Fatalf("prima dell'approvazione la card BACKEND è %q, voluto review", got.State)
	}
	if rec := do(t, Handler(stateDir, r, nil, make(chan string, 1)), http.MethodPost, "/api/approve", `{"group":"A","round":1}`); rec.Code != http.StatusNoContent {
		t.Fatalf("POST = %d: %s", rec.Code, rec.Body.String())
	}
	if got := cardOf(t, cards(r, nil, 2), 2); got.State != "ok" {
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
	if rec := do(t, h, http.MethodPost, "/api/approve", `{"group":"X","round":1}`); rec.Code != http.StatusNoContent {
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
	req := httptest.NewRequest(http.MethodPost, "/api/approve", strings.NewReader(`{"group":"A","round":1}`))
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
	if rec := do(t, h, http.MethodPost, "/api/approve", `{"group":"A","round":7}`); rec.Code != http.StatusConflict {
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
	cp, ok := changePageOf(r, gs, nil, "1")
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
	cp, ok := changePageOf(r, gs, nil, "1")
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
