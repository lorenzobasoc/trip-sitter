package web

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"trip-sitter/internal/feedback"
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
	return recapOf(r, open, time.Second)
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
	if got := recapFor(t, r, stateDir).Unseen; got != (unseenCount{Changes: 3, Findings: 1}) {
		t.Fatalf("Unseen = %+v, atteso {3 1}", got)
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
