package web

import (
	"net/http"
	"regexp"
	"strings"
	"testing"

	"trip-sitter/internal/workspace"
)

func TestRootRedirectsToSideWithChanges(t *testing.T) {
	cases := []struct {
		area workspace.Area
		want string
	}{
		{workspace.Area{BE: true}, "/backend"},
		{workspace.Area{FE: true}, "/frontend"},
		{workspace.Area{BE: true, FE: true}, "/backend"},
	}
	for _, c := range cases {
		r, stateDir := testRound(t)
		r.Area = c.area
		clearEntries(r) // l'area decide: senza voci, una voce backend renderebbe il lato raggiungibile
		rec := do(t, Handler(stateDir, r, nil, make(chan string, 1)), http.MethodGet, "/", "")
		if rec.Code != http.StatusFound || rec.Header().Get("Location") != c.want {
			t.Fatalf("area %+v: GET / = %d %q, atteso 302 a %s", c.area, rec.Code, rec.Header().Get("Location"), c.want)
		}
	}
}

func TestRootWithNoChangesRenders(t *testing.T) {
	r, stateDir := testRound(t)
	r.Area = workspace.Area{}
	clearEntries(r)
	rec := do(t, Handler(stateDir, r, nil, make(chan string, 1)), http.MethodGet, "/", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET / = %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "APPROVE ROUND") {
		t.Fatalf("la pagina non contiene APPROVE ROUND")
	}
	if n := strings.Count(body, "0 changes"); n != 2 {
		t.Fatalf("\"0 changes\" = %d volte, attese 2 (Backend e Frontend)", n)
	}
	if n := strings.Count(body, `aria-disabled="true"`); n != 2 {
		t.Fatalf("aria-disabled = %d volte, attese 2", n)
	}
}

func TestDisabledSideNotLinked(t *testing.T) {
	r, stateDir := testRound(t)
	r.Area = workspace.Area{BE: true}
	h := Handler(stateDir, r, nil, make(chan string, 1))
	if body := do(t, h, http.MethodGet, "/backend", "").Body.String(); strings.Contains(body, `href="/frontend"`) {
		t.Fatalf("con un solo lato con modifiche la pagina linka /frontend")
	}
	if rec := do(t, h, http.MethodGet, "/frontend", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("GET /frontend senza modifiche = %d, atteso 404", rec.Code)
	}
}

func TestShellHasLogoRoundAndFourCards(t *testing.T) {
	r, stateDir := testRound(t)
	r.Area = workspace.Area{BE: true, FE: true}
	body := do(t, Handler(stateDir, r, nil, make(chan string, 1)), http.MethodGet, "/backend", "").Body.String()
	for _, want := range []string{"/static/logo.svg", "round 1", `round-n">R1<`} {
		if !strings.Contains(body, want) {
			t.Fatalf("la shell non contiene %q", want)
		}
	}
	last := -1
	for _, want := range []string{"01 TEST", "02 BACKEND", "03 FRONTEND", "04 RECAP"} {
		i := strings.Index(body, want)
		if i <= last {
			t.Fatalf("card %q assente o fuori ordine", want)
		}
		last = i
	}
	if n := strings.Count(body, `aria-current="step"`); n != 1 {
		t.Fatalf("aria-current=\"step\" = %d volte, attesa 1", n)
	}
}

func TestOnePrimaryActionPerPage(t *testing.T) {
	primary := regexp.MustCompile(`class="[^"]*\bprimary\b`)
	r, stateDir := testRound(t)
	r.Area = workspace.Area{BE: true, FE: true}
	h := Handler(stateDir, r, nil, make(chan string, 1))
	for _, path := range []string{"/tests", "/backend", "/backend/map", "/frontend", "/frontend/components", "/recap"} {
		rec := do(t, h, http.MethodGet, path, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s = %d", path, rec.Code)
		}
		if n := len(primary.FindAllString(rec.Body.String(), -1)); n != 1 {
			t.Fatalf("GET %s: elementi primary = %d, atteso 1", path, n)
		}
	}
	r.Area = workspace.Area{}
	clearEntries(r)
	body := do(t, Handler(stateDir, r, nil, make(chan string, 1)), http.MethodGet, "/", "").Body.String()
	if n := len(primary.FindAllString(body, -1)); n != 1 {
		t.Fatalf("GET /: elementi primary = %d, atteso 1", n)
	}
}

func TestCardGlyphAndLabelNotColorOnly(t *testing.T) {
	want := map[string]string{
		"ok":     "✓ OK",
		"review": "! TO REVIEW",
		"wait":   "… WAITING",
		"none":   "— NOTHING TO REVIEW",
		"fail":   "✗ ERROR",
	}
	for state, label := range want {
		if got := (Card{State: state}).Label(); got != label {
			t.Fatalf("stato %q: etichetta %q, attesa %q", state, got, label)
		}
	}
	r, stateDir := testRound(t)
	r.Area = workspace.Area{BE: true}
	if body := do(t, Handler(stateDir, r, nil, make(chan string, 1)), http.MethodGet, "/backend", "").Body.String(); !strings.Contains(body, "! TO REVIEW") {
		t.Fatalf("la pagina renderizzata non contiene l'etichetta \"! TO REVIEW\"")
	}
}

func TestFontsServed(t *testing.T) {
	r, stateDir := testRound(t)
	rec := do(t, Handler(stateDir, r, nil, make(chan string, 1)), http.MethodGet, "/static/fonts/jetbrains-mono-400.woff2", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET font = %d", rec.Code)
	}
}
