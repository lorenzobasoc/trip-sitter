package web

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
	"trip-sitter/internal/intent"

	"trip-sitter/internal/evidence"
	"trip-sitter/internal/feedback"
	"trip-sitter/internal/model"
	"trip-sitter/internal/review"
	"trip-sitter/internal/reviewer"
	"trip-sitter/internal/rules"
)

func addFeedback(t *testing.T, stateDir string, c feedback.Comment) feedback.Comment {
	t.Helper()
	saved, err := feedback.Add(stateDir, c)
	if err != nil {
		t.Fatal(err)
	}
	return saved
}

// recapFor costruisce il Recap con i commenti aperti, come fa la pagina.
func recapFor(t *testing.T, r *review.Round, stateDir string) *recapData {
	t.Helper()
	open, err := feedback.Open(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	return recapOf(r, open, time.Second, feState{})
}

func TestRecapListsCommentsBySide(t *testing.T) {
	r, stateDir := testRound(t)
	addFeedback(t, stateDir, feedback.Comment{Round: 1, Target: feedback.Target{Kind: "change", Ref: "k1"}, Text: "pagination is missing"})
	addFeedback(t, stateDir, feedback.Comment{Round: 1, Target: feedback.Target{Kind: "element", Ref: "Cart|pieno|head|button.pay"}, Text: "button too small",
		Evidence: map[string]any{"component": "Cart", "scenario": "pieno", "side": "head", "selector": "button.pay"}})
	d := recapFor(t, r, stateDir)
	if len(d.Backend) != 1 || d.Backend[0].Text != "pagination is missing" || d.Backend[0].Where != "POST /checkout" {
		t.Fatalf("Backend = %+v", d.Backend)
	}
	if len(d.Frontend) != 1 || d.Frontend[0].Text != "button too small" || d.Frontend[0].Href != "/fe/Cart?scenario=pieno" {
		t.Fatalf("Frontend = %+v", d.Frontend)
	}
	if d.CanApprove {
		t.Fatal("con commenti aperti non si può approvare")
	}
}

func TestRecapShowsVerdictLineProvisional(t *testing.T) {
	r, stateDir := testRound(t)
	body := do(t, Handler(stateDir, r, nil, make(chan string, 1)), http.MethodGet, "/recap", "").Body.String()
	if !strings.Contains(body, "PROVISIONAL") {
		t.Fatalf("manca la riga del verdetto provvisorio:\n%s", body)
	}
}

func TestRecapShowsRules(t *testing.T) {
	r, stateDir := testRound(t)
	r.SuggestedRules = []rules.Rule{{Endpoint: "GET /users", Path: "/*/created_at", Action: "ignore"}}
	body := do(t, Handler(stateDir, r, nil, make(chan string, 1)), http.MethodGet, "/recap", "").Body.String()
	for _, want := range []string{"Ignore /*/created_at in GET /users", "ACCEPT", "NOT NOW"} {
		if !strings.Contains(body, want) {
			t.Fatalf("Recap senza %q", want)
		}
	}
}

func TestRecapUnseenCount(t *testing.T) {
	r, stateDir := testRound(t)
	r.Findings = []reviewer.Finding{{ID: "f001", File: "backend/pricing.py", Line: 3, Text: "x", Severity: "high", Status: "unverified"}}
	// testRound: una change non approvata, un hunk dell'intento, un hunk non dichiarato; più una segnalazione.
	// Gli hunk sono pezzi di codice, non differenze.
	if got := recapFor(t, r, stateDir).Unseen; got != (unseenCount{Changes: 1, Code: 2, Findings: 1}) {
		t.Fatalf("Unseen = %+v, atteso {1 2 1}", got)
	}
}

// Una voce con un commento aperto è già stata guardata: non conta più tra quelle da vedere.
func TestRecapUnseenSkipsCommented(t *testing.T) {
	r, stateDir := testRound(t)
	r.Findings = []reviewer.Finding{{ID: "f001", File: "backend/pricing.py", Line: 3, Text: "x", Severity: "high", Status: "unverified"}}
	addFeedback(t, stateDir, feedback.Comment{Round: 1, Target: feedback.Target{Kind: "change", Ref: "k1"}, Text: "uno"})
	addFeedback(t, stateDir, feedback.Comment{Round: 1, Target: feedback.Target{Kind: "undeclared", Ref: review.HunkRef(r.Undeclared[0])}, Text: "due"})
	if got := recapFor(t, r, stateDir).Unseen; got != (unseenCount{Code: 1, Findings: 1}) {
		t.Fatalf("Unseen = %+v, atteso {0 1 1}: change e hunk commentati non contano", got)
	}
}

func TestUnseenTextNamesCodeBlocks(t *testing.T) {
	if got := unseenText(unseenCount{Changes: 1, Code: 2, Findings: 1}); got != "1 difference, 2 code blocks and 1 problem" {
		t.Fatalf("unseenText = %q", got)
	}
	if got := unseenText(unseenCount{Code: 1}); got != "1 code block" {
		t.Fatalf("unseenText solo codice = %q", got)
	}
}

// Il commento su un elemento ha come titolo componente, tag e testo visibile; il selettore resta come dettaglio.
func TestRecapElementTitleIsReadable(t *testing.T) {
	r, stateDir := testRound(t)
	const sel = "div.cart > button.pay:nth-child(2)"
	addFeedback(t, stateDir, feedback.Comment{Round: 1, Target: feedback.Target{Kind: "element", Ref: "Cart|pieno|head|" + sel}, Text: "button too small",
		Evidence: map[string]any{"component": "Cart", "scenario": "pieno", "side": "head", "selector": sel, "head_html": `<button class="pay">Pay <b>now</b></button>`}})
	row := recapFor(t, r, stateDir).Frontend[0]
	if row.Where != `Cart · button "Pay now"` {
		t.Fatalf("Where = %q, atteso il titolo leggibile", row.Where)
	}
	if row.Detail != sel {
		t.Fatalf("Detail = %q, atteso il selettore", row.Detail)
	}
}

func TestRecapPayloadEqualsFormat(t *testing.T) {
	r, stateDir := testRound(t)
	addFeedback(t, stateDir, feedback.Comment{Round: 1, Target: feedback.Target{Kind: "change", Ref: "k1"}, Text: "uno"})
	addFeedback(t, stateDir, feedback.Comment{Round: 1, Target: feedback.Target{Kind: "intent", Ref: "sconto-15"}, Text: "due"})
	open, _ := feedback.Open(stateDir)
	if got := recapFor(t, r, stateDir).Payload; got != feedback.Format(open) {
		t.Fatalf("Payload = %q, atteso feedback.Format", got)
	}
}

func TestRecapEscapesCommentText(t *testing.T) {
	r, stateDir := testRound(t)
	addFeedback(t, stateDir, feedback.Comment{Round: 1, Target: feedback.Target{Kind: "change", Ref: "k1"}, Text: "<script>x</script>&"})
	body := do(t, Handler(stateDir, r, nil, make(chan string, 1)), http.MethodGet, "/recap", "").Body.String()
	if !strings.Contains(body, "&lt;script&gt;x&lt;/script&gt;&amp;") || strings.Contains(body, "<script>x</script>") {
		t.Fatal("il testo del commento non è escapato nell'HTML")
	}
	if p := recapFor(t, r, stateDir).Payload; !strings.Contains(p, "<script>x</script>&") {
		t.Fatalf("Payload cambiato: %q", p)
	}
}

// Senza commenti il Recap ha un solo bottone primario, dentro il riquadro, e niente barra di decisione.
func TestRecapNoCommentsOnePrimaryInsidePanel(t *testing.T) {
	r, stateDir := testRound(t)
	body := do(t, Handler(stateDir, r, nil, make(chan string, 1)), http.MethodGet, "/recap", "").Body.String()
	if n := strings.Count(body, `btn primary`); n != 1 {
		t.Fatalf("bottoni primari = %d, atteso 1", n)
	}
	for _, want := range []string{"approve-round", "NO COMMENTS", "closes the round · you can undo for 10 seconds"} {
		if !strings.Contains(body, want) {
			t.Fatalf("il riquadro ALL GOOD non contiene %q", want)
		}
	}
	if strings.Contains(body, "decision-bar") || strings.Contains(body, "KEEP REVIEWING") {
		t.Fatal("senza commenti non deve esserci la barra di decisione")
	}
}

// Il riquadro dice quante differenze hai approvato e i test passati; un lato senza modifiche è dato come tale.
func TestRecapNoCommentsSummary(t *testing.T) {
	r, stateDir := testRound(t)
	r.Area.BE = true
	h := Handler(stateDir, r, nil, make(chan string, 1))
	if rec := do(t, h, http.MethodPost, "/api/approve", `{"key":"k1","round":1}`); rec.Code != http.StatusNoContent {
		t.Fatalf("approve = %d", rec.Code)
	}
	body := do(t, h, http.MethodGet, "/recap", "").Body.String()
	if !strings.Contains(body, "1 difference approved by you") {
		t.Fatal("il riquadro non riassume le differenze approvate")
	}
	if !strings.Contains(body, "FRONTEND —") {
		t.Fatal("un lato senza modifiche non è segnato con —")
	}
}

// Un lato vuoto dice se non ha modifiche o solo commenti, e il riquadro tratteggiato c'è solo con commenti aperti.
func TestRecapEmptySideBlocks(t *testing.T) {
	r, stateDir := testRound(t)
	r.Area.BE = true
	r.Area.FE = true
	addFeedback(t, stateDir, feedback.Comment{Round: 1, Target: feedback.Target{Kind: "change", Ref: "k1"}, Text: "x"})
	body := do(t, Handler(stateDir, r, nil, make(chan string, 1)), http.MethodGet, "/recap", "").Body.String()
	if !strings.Contains(body, "no frontend comments") || strings.Contains(body, "no frontend changes in this round") {
		t.Fatal("frontend con modifiche e senza commenti: la riga vuota non è quella giusta")
	}
	if !strings.Contains(body, "empty-side") {
		t.Fatal("il lato senza commenti non ha il riquadro tratteggiato")
	}
}

// La card del Recap pronta dice READY, le altre restano con la loro etichetta.
func TestCardFourLabelReady(t *testing.T) {
	if got := (Card{N: 4, State: "ok"}).Label(); got != "✓ READY" {
		t.Fatalf("card 04 ok = %q", got)
	}
	if got := (Card{N: 2, State: "ok"}).Label(); got != "✓ OK" {
		t.Fatalf("card 02 ok = %q", got)
	}
}

// Con modifiche ancora da guardare il riquadro non dice ALL GOOD, e un lato con modifiche non è ✓.
func TestRecapNotAllReviewed(t *testing.T) {
	r, stateDir := testRound(t)
	r.Area.BE, r.Area.FE = true, true
	r.Undeclared = append(r.Undeclared, intent.Hunk{File: "frontend/src/components/Cart.tsx", Start: 12, End: 14, Text: "+const [coupon, setCoupon] = useState(\"\")"})
	body := do(t, Handler(stateDir, r, nil, make(chan string, 1)), http.MethodGet, "/recap", "").Body.String()
	if strings.Contains(body, "ALL GOOD") || !strings.Contains(body, "NOT ALL REVIEWED") {
		t.Fatal("con modifiche da guardare il Recap dice ALL GOOD")
	}
	if strings.Contains(body, "FRONTEND ✓") || !strings.Contains(body, "FRONTEND !") {
		t.Fatal("il lato FRONTEND con modifiche è segnato come fatto")
	}
}

// Tutto approvato e test verdi: il riquadro dice ALL GOOD.
func TestRecapAllGoodWhenEverythingApproved(t *testing.T) {
	r, stateDir := testRound(t)
	r.Area.BE = true // il frontend resta "da vedere" finché le anteprime non ci sono (Task 6)
	r.Changes[0].Intents = []string{"sconto-15"}
	r.Head = []model.Response{{RequestID: "r001", Status: 200}}
	ok := 0
	r.Commands = []evidence.Command{{Command: "pytest -q", ExitCode: &ok, Stdout: "3 passed in 0.42s\n"}}
	h := Handler(stateDir, r, nil, make(chan string, 1))
	for _, g := range []string{"A", "X"} {
		if rec := do(t, h, http.MethodPost, "/api/approve", fmt.Sprintf(`{"group":%q,"side":"backend","round":1}`, g)); rec.Code != http.StatusNoContent {
			t.Fatalf("approve %s = %d: %s", g, rec.Code, rec.Body.String())
		}
	}
	body := do(t, h, http.MethodGet, "/recap", "").Body.String()
	if !strings.Contains(body, ">ALL GOOD<") || strings.Contains(body, "NOT ALL REVIEWED") {
		t.Fatal("tutto approvato e i test verdi, ma il Recap non dice ALL GOOD")
	}
}

// Un commento su un file del frontend va nel lato FRONTEND del Recap, non in BACKEND.
func TestRecapFrontendFileCommentIsFrontend(t *testing.T) {
	r, stateDir := frontendRound(t)
	h := Handler(stateDir, r, cartPreviews, make(chan string, 1))
	for _, ref := range []string{cartFile + ":5-6", "backend/pricing.py:3-4"} {
		if rec := do(t, h, http.MethodPost, "/api/comments", `{"round":1,"target":{"kind":"lines","ref":"`+ref+`"},"text":"x"}`); rec.Code != http.StatusOK {
			t.Fatalf("POST %s = %d: %s", ref, rec.Code, rec.Body.String())
		}
	}
	d := recapFor(t, r, stateDir)
	if len(d.Frontend) != 1 || len(d.Backend) != 1 || d.Frontend[0].Where == d.Backend[0].Where {
		t.Fatalf("frontend = %+v, backend = %+v; voluto un commento per lato", d.Frontend, d.Backend)
	}
}

// Un commento d'intento su un intento che sta solo nel frontend va nel lato FRONTEND del Recap.
func TestRecapIntentCommentOnFrontendOnly(t *testing.T) {
	r, stateDir := frontendRound(t)
	r.Changes = nil
	r.ByIntent["sconto-15"] = []intent.Hunk{{File: cartFile, Start: 5, End: 6, Text: "+const total = 1"}}
	h := Handler(stateDir, r, cartPreviews, make(chan string, 1))
	if rec := do(t, h, http.MethodPost, "/api/comments", `{"round":1,"target":{"kind":"intent","ref":"sconto-15"},"text":"x"}`); rec.Code != http.StatusOK {
		t.Fatalf("POST = %d: %s", rec.Code, rec.Body.String())
	}
	if d := recapFor(t, r, stateDir); len(d.Frontend) != 1 || len(d.Backend) != 0 {
		t.Fatalf("frontend = %+v, backend = %+v; voluto il commento nel FRONTEND", d.Frontend, d.Backend)
	}
}
