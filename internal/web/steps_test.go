package web

import (
	"net/http"
	"strings"
	"testing"

	"trip-sitter/internal/evidence"
	"trip-sitter/internal/model"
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
		got := cardOf(t, cards(r, 1), 1)
		if got.State != c.state || got.Big != c.big {
			t.Fatalf("%s: stato %q big %q, attesi %q %q", c.name, got.State, got.Big, c.state, c.big)
		}
	}
}

func TestBackendCardNew5xxFails(t *testing.T) {
	r, _ := testRound(t)
	r.Area = workspace.Area{BE: true}
	r.Head = []model.Response{{RequestID: "r001", Status: 200}}
	r.Changes = []model.Change{{Key: "s1", Kind: "status", Base: "200", Head: "500", Relevance: "high", New: true, Endpoint: "POST /checkout", RequestID: "r001"}}
	if got := cardOf(t, cards(r, 2), 2); got.State != "fail" {
		t.Fatalf("status 500 nuovo: stato %q, atteso fail", got.State)
	}
	r.Changes[0].New = false
	if got := cardOf(t, cards(r, 2), 2); got.State == "fail" {
		t.Fatalf("status 500 non nuovo: stato fail, atteso review")
	}
}

func TestBackendCardHeadDownFails(t *testing.T) {
	r, _ := testRound(t)
	r.Area = workspace.Area{BE: true}
	r.Head = []model.Response{{RequestID: "r001", Status: 0}}
	if got := cardOf(t, cards(r, 2), 2); got.State != "fail" {
		t.Fatalf("head non risponde: stato %q, atteso fail", got.State)
	}
}

func TestBackendCardCountsOpenChanges(t *testing.T) {
	r, _ := testRound(t)
	r.Area = workspace.Area{BE: true}
	r.Head = []model.Response{{RequestID: "r001", Status: 200}}
	// testRound: la change alta non dichiarata va al gruppo Y, la riga non dichiarata al gruppo X: due gruppi aperti.
	got := cardOf(t, cards(r, 2), 2)
	if got.State != "review" || got.Big != "2 changes" {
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
	if got := cardOf(t, cards(r, 2), 2); got.State != "ok" || got.Big != "approved" {
		t.Fatalf("stato %q big %q, attesi ok \"approved\"", got.State, got.Big)
	}
}

func TestRecapCardState(t *testing.T) {
	r, _ := testRound(t)
	r.Area = workspace.Area{}
	if got := cardOf(t, cards(r, 4), 4); got.State != "wait" || got.Big != "decide" {
		t.Fatalf("con test mancanti: stato %q big %q, attesi wait \"decide\"", got.State, got.Big)
	}
	r.Commands = []evidence.Command{{Command: "pytest", Stdout: "5 passed in 1s"}}
	if got := cardOf(t, cards(r, 4), 4); got.State != "ok" || got.Big != "approve" {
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
