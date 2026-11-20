package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"trip-sitter/internal/evidence"
	"trip-sitter/internal/feedback"
	"trip-sitter/internal/intent"
	"trip-sitter/internal/model"
	"trip-sitter/internal/review"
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
	rec := do(t, Handler(stateDir, r, nil, make(chan string, 1)), http.MethodGet, "/", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET / = %d", rec.Code)
	}
	for _, want := range []string{"Modifiche non dichiarate", "POST /checkout"} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Fatalf("la pagina non contiene %q", want)
		}
	}
}

func TestIndexShowsCommands(t *testing.T) {
	r, stateDir := testRound(t)
	r.Commands = []evidence.Command{{Command: "pytest -q", Stdout: "3 passed"}}
	rec := do(t, Handler(stateDir, r, nil, make(chan string, 1)), http.MethodGet, "/", "")
	for _, want := range []string{"pytest -q", "esito non riportato", "3 passed"} {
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
	rec := do(t, h, http.MethodGet, "/", "")
	if !strings.Contains(rec.Body.String(), "approvata") {
		t.Fatalf("dopo l'approvazione la pagina non mostra \"approvata\"")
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
	for _, want := range []string{"18102", "scenario=default"} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Fatalf("la pagina FE non contiene %q", want)
		}
	}
	if rec := do(t, h, http.MethodGet, "/fe/Nope", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("componente sconosciuto = %d, atteso 404", rec.Code)
	}
}
