package web

import (
	"net/http"
	"regexp"
	"strings"
	"testing"
	"trip-sitter/internal/intent"

	"trip-sitter/internal/evidence"
	"trip-sitter/internal/model"
	"trip-sitter/internal/review"
	"trip-sitter/internal/workspace"
)

// cardOf restituisce la card con quel numero (1-4).
func cardOf(t *testing.T, cs []Card, n int) Card {
	t.Helper()
	return cs[n-1]
}

func TestTestCardStates(t *testing.T) {
	cases := []struct {
		name  string
		cmds  []evidence.Command
		state string
		big   string
	}{
		{"nessun test", nil, "review", "no tests"},
		{"tutti passano", []evidence.Command{{Command: "pytest", Stdout: "42 passed in 1s"}}, "ok", "42/42"},
		{"un tool fallisce", []evidence.Command{{Command: "pytest", Stdout: "3 failed, 39 passed in 1s"}}, "fail", "3 failed"},
		{"un tool sconosciuto", []evidence.Command{{Command: "pytest", Stdout: "42 passed"}, {Command: "npx vite build", Stdout: "transforming"}}, "review", "no tests"},
		{"somma di tool", []evidence.Command{{Command: "pytest", Stdout: "40 passed"}, {Command: "npx vitest run", Stdout: " Tests  2 passed (2)"}}, "ok", "42/42"},
	}
	for _, c := range cases {
		r, _ := testRound(t)
		r.Commands = c.cmds
		got := cardOf(t, cards(r, nil, 1, feState{}), 1)
		if got.State != c.state || got.Big != c.big {
			t.Fatalf("%s: stato %q big %q, attesi %q %q", c.name, got.State, got.Big, c.state, c.big)
		}
	}
}

func TestBackendCardNew5xxFails(t *testing.T) {
	cases := []struct {
		name       string
		base, head string
		approved   bool
		wantFail   bool
	}{
		{"5xx non approvato, prima 200", "200", "500", false, true},
		{"5xx approvato", "200", "500", true, false},
		{"5xx già prima", "500", "500", false, false},
	}
	for _, c := range cases {
		r, _ := testRound(t)
		r.Area = workspace.Area{BE: true}
		r.Head = []model.Response{{RequestID: "r001", Status: 200}}
		r.Changes = []model.Change{{Key: "s1", Kind: "status", Base: c.base, Head: c.head, Relevance: "high", Approved: c.approved, Endpoint: "POST /checkout", RequestID: "r001"}}
		got := cardOf(t, cards(r, nil, 2, feState{}), 2)
		if (got.State == "fail") != c.wantFail {
			t.Fatalf("%s: stato %q, fail atteso %v", c.name, got.State, c.wantFail)
		}
	}
}

func TestBackendCardHeadDownFails(t *testing.T) {
	r, _ := testRound(t)
	r.Area = workspace.Area{BE: true}
	r.Head = []model.Response{{RequestID: "r001", Status: 0}}
	if got := cardOf(t, cards(r, nil, 2, feState{}), 2); got.State != "fail" || got.Big != "after down" {
		t.Fatalf("after non risponde: stato %q big %q, attesi fail \"after down\"", got.State, got.Big)
	}
}

// Un hunk frontend aperto è una modifica da rivedere, anche senza componenti toccati.
func TestFrontendCardOpenChangeIsReview(t *testing.T) {
	r, _ := testRound(t)
	r.Area = workspace.Area{FE: true}
	r.Components = nil
	r.Undeclared = append(r.Undeclared, intent.Hunk{File: "frontend/src/main.tsx", Start: 1, End: 1, Text: "+x"})
	if got := cardOf(t, cards(r, nil, 3, feState{}), 3); got.State != "review" || got.Big != "1 change" {
		t.Fatalf("FE con un hunk aperto: stato %q big %q, attesi review \"1 change\"", got.State, got.Big)
	}
}

// Nell'interfaccia non compaiono le parole base e head (si dice before e after); il tag <head> non conta.
func TestUINeverSaysBaseOrHead(t *testing.T) {
	bare := regexp.MustCompile(`(?i)\b(base|head)\b`)
	r, stateDir := testRound(t)
	r.Area = workspace.Area{BE: true}
	r.Head = []model.Response{{RequestID: "r001", Status: 0}}
	r.Untested = []string{"GET /x"}
	h := Handler(stateDir, r, nil, make(chan string, 1))
	for _, path := range []string{"/tests", "/backend"} {
		body := strings.NewReplacer("<head>", "", "</head>", "").Replace(do(t, h, http.MethodGet, path, "").Body.String())
		if m := bare.FindString(body); m != "" {
			t.Fatalf("GET %s: la pagina contiene %q", path, m)
		}
	}
}

func TestTestsPageCommandExitLabel(t *testing.T) {
	r, stateDir := testRound(t)
	ok := 0
	r.Commands = []evidence.Command{{Command: "make lint"}, {Command: "make test", ExitCode: &ok}}
	body := do(t, Handler(stateDir, r, nil, make(chan string, 1)), http.MethodGet, "/tests", "").Body.String()
	if strings.Contains(body, "exit code not reported") {
		t.Fatalf("comando senza codice d'uscita: la pagina mostra un'etichetta di esito")
	}
	if !strings.Contains(body, "exit 0") {
		t.Fatalf("comando con codice 0: manca \"exit 0\"")
	}
}

func TestBackendCardCountsOpenChanges(t *testing.T) {
	r, _ := testRound(t)
	r.Area = workspace.Area{BE: true}
	r.Head = []model.Response{{RequestID: "r001", Status: 200}}
	// testRound: l'hunk dell'intento va al gruppo A, la riga non dichiarata al gruppo X, la change alta al gruppo Y: tre gruppi aperti.
	got := cardOf(t, cards(r, nil, 2, feState{}), 2)
	if got.State != "review" || got.Big != "3 changes" {
		t.Fatalf("stato %q big %q, attesi review \"2 changes\"", got.State, got.Big)
	}
}

func TestBackendCardOkWhenAllApproved(t *testing.T) {
	r, _ := testRound(t)
	r.Area = workspace.Area{BE: true}
	r.Head = []model.Response{{RequestID: "r001", Status: 200}}
	r.Changes[0].Approved = true
	r.Undeclared = nil
	r.Findings = nil
	r.ApprovedRefs = []string{review.HunkKey(r.ByIntent["sconto-15"][0])}
	if got := cardOf(t, cards(r, nil, 2, feState{}), 2); got.State != "ok" || got.Big != "approved" {
		t.Fatalf("stato %q big %q, attesi ok \"approved\"", got.State, got.Big)
	}
}

func TestRecapCardState(t *testing.T) {
	r, _ := testRound(t)
	r.Area = workspace.Area{}
	clearEntries(r)
	if got := cardOf(t, cards(r, nil, 4, feState{}), 4); got.State != "wait" || got.Big != "decide" {
		t.Fatalf("con test mancanti: stato %q big %q, attesi wait \"decide\"", got.State, got.Big)
	}
	r.Commands = []evidence.Command{{Command: "pytest", Stdout: "5 passed in 1s"}}
	if got := cardOf(t, cards(r, nil, 4, feState{}), 4); got.State != "ok" || got.Big != "approve" {
		t.Fatalf("niente da vedere: stato %q big %q, attesi ok \"approve\"", got.State, got.Big)
	}
}

func TestTestsPageListsUntested(t *testing.T) {
	r, stateDir := testRound(t)
	r.Commands = []evidence.Command{{Command: "pytest -q", Stdout: "3 failed, 39 passed in 8s"}}
	r.Untested = []string{"DELETE /cart/{id}"}
	body := do(t, Handler(stateDir, r, nil, make(chan string, 1)), http.MethodGet, "/tests", "").Body.String()
	for _, want := range []string{"pytest", "3 failed, 39 passed", "pytest -q", "DELETE /cart/{id}", "1 request"} {
		if !strings.Contains(body, want) {
			t.Fatalf("/tests non contiene %q", want)
		}
	}
}

func TestBackendCardNoneWithoutEntries(t *testing.T) {
	r := &review.Round{N: 1, Area: workspace.Area{BE: true}}
	c := backendCard(r, nil)
	if c.State != "none" || c.Big != "0 changes" {
		t.Fatalf("backendCard senza voci = %s %q, atteso none \"0 changes\"", c.State, c.Big)
	}
}
