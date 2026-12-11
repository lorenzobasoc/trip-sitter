package web

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"trip-sitter/internal/review"
)

func readStatic(t *testing.T, name string) string {
	t.Helper()
	b, err := staticFS.ReadFile("static/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// Un backend di head che non parte annulla il giro: il Round non esiste, quindi il messaggio va alla pagina di caricamento.
func TestBackendStartFailureShowsMessage(t *testing.T) {
	const msg = "uvicorn exited with code 1: ImportError in routers/trips.py"
	l := liveAt(t, context.Background(), t.TempDir())
	l.Progress(review.Event{Step: "base started"})
	l.Progress(review.Event{Step: "head started", Err: msg})
	var body struct {
		Steps []struct {
			Step  string `json:"step"`
			State string `json:"state"`
			Err   string `json:"err"`
		} `json:"steps"`
	}
	if err := json.Unmarshal([]byte(do(t, l, http.MethodGet, "/api/progress", "").Body.String()), &body); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, s := range body.Steps {
		if s.Step == "head started" {
			found = true
			if s.State != "fail" || s.Err != msg {
				t.Fatalf("head started = %+v, atteso fail con l'errore del backend", s)
			}
		}
	}
	if !found {
		t.Fatal("passo \"head started\" non trovato in /api/progress")
	}
}

// Un backend di head che cade dopo il primo passo di replay del lato head: il replay ha già chiuso "head started",
// ma l'errore deve arrivare lo stesso e restare sul passo.
func TestHeadErrorAfterReplayStaysOnStep(t *testing.T) {
	const msg = "head non pronto: connection refused"
	l := liveAt(t, context.Background(), t.TempDir())
	l.Progress(review.Event{Step: "base started"})
	l.Progress(review.Event{Step: "replay", Done: 3, Total: 9})
	l.Progress(review.Event{Step: "head started"})
	l.Progress(review.Event{Step: "replay", Done: 4, Total: 9})
	l.Progress(review.Event{Step: "head started", Err: msg})
	if st := stepStates(t, l)["head started"]; st != "fail" {
		t.Fatalf("head started = %q dopo l'errore, atteso fail", st)
	}
}

func TestCSSHasFocusVisible(t *testing.T) {
	if css := readStatic(t, "app.css"); !strings.Contains(css, ":focus-visible") {
		t.Fatal("app.css senza :focus-visible")
	}
}

// Nessun testo sotto 12px: font-size e la forma abbreviata font: 700 14px/1 …
func TestCSSNoFontUnder12px(t *testing.T) {
	css := readStatic(t, "app.css")
	for _, re := range []*regexp.Regexp{
		regexp.MustCompile(`font-size:\s*([\d.]+)px`),
		regexp.MustCompile(`\bfont:\s*(?:\d{3}\s+)?([\d.]+)px`),
	} {
		for _, m := range re.FindAllStringSubmatch(css, -1) {
			if size, _ := strconv.ParseFloat(m[1], 64); size < 12 {
				t.Errorf("font sotto 12px: %s", m[0])
			}
		}
	}
}

func TestCSSNoDimTextColor(t *testing.T) {
	if css := readStatic(t, "app.css"); strings.Contains(strings.ToLower(css), "#2b5a3a") {
		t.Fatal("app.css usa #2b5a3a, più scuro di var(--muted)")
	}
}

func TestCSSHasNarrowBreakpoint(t *testing.T) {
	if css := readStatic(t, "app.css"); !strings.Contains(css, "@media (max-width: 760px)") {
		t.Fatal("manca il breakpoint @media (max-width: 760px)")
	}
}

// Le scorciatoie della riga di prompt: TAB è nativo, R va al Recap.
func TestPromptShowsKeyHints(t *testing.T) {
	r, stateDir := testRound(t)
	body := do(t, Handler(stateDir, r, nil, make(chan string, 1)), http.MethodGet, "/backend", "").Body.String()
	for _, want := range []string{"TAB next", "R recap"} {
		if !strings.Contains(body, want) {
			t.Errorf("riga di prompt senza %q", want)
		}
	}
}

// Una sola funzione per le richieste in app.js; restano fuori il long poll della decisione (GET /api/decision) e nav, che scarica le pagine.
func TestAppJSHasOneRequestFunction(t *testing.T) {
	if n := strings.Count(readStatic(t, "app.js"), "fetch("); n != 3 {
		t.Fatalf("app.js chiama fetch %d volte, attese 3 (request, nav e il long poll della decisione)", n)
	}
}
