package review

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"trip-sitter/internal/config"
	"trip-sitter/internal/intent"
	"trip-sitter/internal/model"
	"trip-sitter/internal/reviewer"
	"trip-sitter/internal/rules"
	"trip-sitter/internal/testutil"
)

func TestEndpointChanges(t *testing.T) {
	got := EndpointChanges([]string{"GET /users"}, []string{"GET /users", "GET /coupons"})
	if len(got) != 1 || got[0].Kind != "new-endpoint" || got[0].Relevance != "medium" || got[0].Endpoint != "GET /coupons" {
		t.Fatalf("new endpoint: %+v", got)
	}
	got = EndpointChanges([]string{"GET /users", "GET /coupons"}, []string{"GET /users"})
	if len(got) != 1 || got[0].Kind != "removed-endpoint" || got[0].Relevance != "high" || got[0].Endpoint != "GET /coupons" {
		t.Fatalf("removed endpoint: %+v", got)
	}
}

func TestMark(t *testing.T) {
	prev := &Round{Changes: []model.Change{{Key: "a"}}}
	cur := &Round{Changes: []model.Change{{Key: "a"}, {Key: "b"}}}
	Mark(prev, map[string]bool{"b": true}, cur)
	if cur.Changes[0].New || cur.Changes[0].Approved {
		t.Fatalf("a: %+v", cur.Changes[0])
	}
	if !cur.Changes[1].New || !cur.Changes[1].Approved {
		t.Fatalf("b: %+v", cur.Changes[1])
	}
}

func TestApproveRecords(t *testing.T) {
	dir := t.TempDir()
	c := model.Change{Key: "k1", Endpoint: "POST /checkout", Kind: "changed", Path: "/items/0/price", Relevance: "high"}
	if err := Approve(dir, c, 1); err != nil {
		t.Fatal(err)
	}
	if err := Approve(dir, c, 2); err != nil {
		t.Fatal(err)
	}
	apps, err := Approvals(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(apps) != 1 || apps[0].Path != "/items/*/price" {
		t.Fatalf("Approvals = %+v", apps)
	}
	ok, err := Approved(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !ok["k1"] {
		t.Fatalf("Approved = %v", ok)
	}
}

func TestSaveLatest(t *testing.T) {
	dir := t.TempDir()
	if r, err := Latest(dir); err != nil || r != nil {
		t.Fatalf("Latest vuoto = %v, %v; voluto nil, nil", r, err)
	}
	if err := Save(dir, &Round{N: 1}); err != nil {
		t.Fatal(err)
	}
	if err := Save(dir, &Round{N: 2}); err != nil {
		t.Fatal(err)
	}
	r, err := Latest(dir)
	if err != nil || r == nil || r.N != 2 {
		t.Fatalf("Latest = %+v, %v; voluto N=2", r, err)
	}
}

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func TestRunSample(t *testing.T) {
	testutil.RequireDeps(t)
	dir := testutil.NewSampleRepo(t)
	cfg, err := config.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Backend.Port = freePort(t)
	cfg.Reviewer.Disabled = true // niente claude vero nei test
	pricing := intent.Intent{ID: "sconto-15", Title: "Sconto 15%", Symbols: []string{"backend/app/pricing.py"}}
	if err := intent.Declare(filepath.Join(dir, ".trip-sitter"), pricing); err != nil {
		t.Fatal(err)
	}

	r, err := Run(context.Background(), dir, cfg, testutil.BackendEnv())
	if err != nil {
		t.Fatal(err)
	}
	if r.N != 1 {
		t.Fatalf("N = %d, voluto 1", r.N)
	}
	var total, coupons, users bool
	for _, c := range r.Changes {
		if c.Endpoint == "POST /checkout" && c.Path == "/total" && c.Kind == "changed" && c.Relevance == "high" {
			total = true
			if !slices.Equal(c.Intents, []string{"sconto-15"}) || c.Undeclared {
				t.Errorf("/total: Intents = %v, Undeclared = %v", c.Intents, c.Undeclared)
			}
		}
		if c.Endpoint == "GET /users" && c.Undeclared && len(c.Intents) == 0 {
			users = true
		}
		if c.Endpoint == "GET /coupons" && c.Kind == "new-endpoint" {
			coupons = true
			// coupons.py è un file nuovo non dichiarato: la richiesta esegue righe non dichiarate.
			if c.RequestID == "" || !c.Undeclared || len(c.Intents) != 0 {
				t.Errorf("/coupons: RequestID = %q, Intents = %v, Undeclared = %v", c.RequestID, c.Intents, c.Undeclared)
			}
		}
		if strings.HasSuffix(c.Endpoint, " /coupons") && c.Kind != "new-endpoint" {
			t.Errorf("rumore sul path nuovo: %+v", c)
		}
	}
	if !total || !coupons || !users {
		t.Fatalf("changes = %+v", r.Changes)
	}
}

func TestSkipCompare(t *testing.T) {
	base := []string{"GET /users/{id}", "GET /old"}
	head := []string{"GET /users/{id}", "GET /coupons", "POST /users/{id}"}
	cases := []struct {
		ep, path string
		want     bool
	}{
		{"GET /coupons", "/coupons", true},     // endpoint solo in head
		{"POST /users/{id}", "/users/7", true}, // metodo nuovo su path esistente
		{"DELETE /coupons", "/coupons", true},  // metodo non dichiarato su path nuovo: 404 vs 405
		{"DELETE /old", "/old", true},          // metodo non dichiarato su path rimosso: 405 vs 404
		{"GET /old", "/old", true},             // endpoint rimosso: solo "endpoint removed", niente 404 da ogni richiesta
		{"GET /users/{id}", "/users/7", false}, // endpoint su entrambi
		{"DELETE /users/7", "/users/7", false}, // non dichiarato su entrambi: 405 vs 405
	}
	for _, c := range cases {
		if got := skipCompare(c.ep, c.path, base, head); got != c.want {
			t.Errorf("%s: got %v want %v", c.ep, got, c.want)
		}
	}
}

// newRepo: repo git con README.md "uno" committato; il test ci scrive sopra per avere una modifica.
func newRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=Test", "-c", "user.email=test@example.com"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("uno\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("init", "-q")
	git("add", "README.md")
	git("commit", "-q", "-m", "base")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("due\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// TestRunReviewerFailureKeepsRound: un revisore che fallisce non blocca il giro, l'errore finisce in ReviewerError.
func TestRunReviewerFailureKeepsRound(t *testing.T) {
	dir := newRepo(t)
	cfg := config.Config{BaseRef: "HEAD", Reviewer: config.Reviewer{Command: "false"}}

	r, err := Run(context.Background(), dir, cfg, os.Environ())
	if err != nil {
		t.Fatalf("Run con revisore in errore: %v", err)
	}
	if r.ReviewerError == "" || len(r.Findings) != 0 {
		t.Fatalf("ReviewerError = %q, Findings = %+v", r.ReviewerError, r.Findings)
	}
}

func TestUntested(t *testing.T) {
	got := untested([]string{"GET /coupons", "GET /users"}, map[string]string{"r001": "GET /users", "r002": "GET /users"})
	if !slices.Equal(got, []string{"GET /coupons"}) {
		t.Fatalf("untested = %v", got)
	}
	if got := untested([]string{"GET /users"}, map[string]string{"r001": "GET /users"}); len(got) != 0 {
		t.Fatalf("untested tutto coperto = %v", got)
	}
}

// TestRunSuggestsRules: le regole proposte si calcolano in Run anche senza backend (qui il diff non tocca il BE).
func TestRunSuggestsRules(t *testing.T) {
	dir := newRepo(t)
	stateDir := filepath.Join(dir, ".trip-sitter")
	change := func(key, path string) model.Change {
		return model.Change{Key: key, Endpoint: "GET /users", Kind: "changed", Path: path, Relevance: "high"}
	}
	if err := Approve(stateDir, change("a", "/0/last_seen"), 1); err != nil {
		t.Fatal(err)
	}
	if err := Approve(stateDir, change("b", "/1/last_seen"), 2); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{BaseRef: "HEAD", Reviewer: config.Reviewer{Disabled: true}}

	r, err := Run(context.Background(), dir, cfg, os.Environ())
	if err != nil {
		t.Fatal(err)
	}
	want := []rules.Rule{{Endpoint: "GET /users", Path: "/*/last_seen", Action: "ignore"}}
	if !slices.Equal(r.SuggestedRules, want) {
		t.Fatalf("SuggestedRules = %+v, atteso %+v", r.SuggestedRules, want)
	}
}

func TestRunFillsEndpoints(t *testing.T) {
	testutil.RequireDeps(t)
	dir := testutil.NewSampleRepo(t)
	cfg, err := config.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Backend.Port = freePort(t)
	cfg.Reviewer.Disabled = true
	r, err := Run(context.Background(), dir, cfg, testutil.BackendEnv())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(r.Endpoints, "POST /checkout") || !slices.Contains(r.Endpoints, "GET /coupons") {
		t.Fatalf("Endpoints = %v, voluti i template di head", r.Endpoints)
	}
}

func TestRunDropsImportOnlyUndeclared(t *testing.T) {
	testutil.RequireDeps(t)
	dir := testutil.NewSampleRepo(t)
	cfg, err := config.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Backend.Port = freePort(t)
	cfg.Reviewer.Disabled = true
	r, err := Run(context.Background(), dir, cfg, testutil.BackendEnv())
	if err != nil {
		t.Fatal(err)
	}
	if r.IgnoredImports != 2 {
		t.Fatalf("IgnoredImports = %d, voluti 2 (i due import di backend/app/main.py)", r.IgnoredImports)
	}
	for _, h := range r.Undeclared {
		if intent.IsImportOnly(h) {
			t.Fatalf("un hunk di soli import resta in Undeclared: %+v", h)
		}
	}
}

func TestRevertUndoesOnlyTheGivenApprovals(t *testing.T) {
	dir := t.TempDir()
	keep := model.Change{Key: "k1", Endpoint: "POST /checkout", Kind: "changed", Path: "/a"}
	drop := model.Change{Key: "k2", Endpoint: "POST /checkout", Kind: "changed", Path: "/b"}
	if err := Approve(dir, keep, 1); err != nil {
		t.Fatal(err)
	}
	if err := Approve(dir, drop, 1); err != nil {
		t.Fatal(err)
	}
	if err := ApproveRefs(dir, []string{"r1", "r2"}); err != nil {
		t.Fatal(err)
	}
	if err := Revert(dir, []string{"k2"}, []string{"r2"}); err != nil {
		t.Fatal(err)
	}
	ok, _ := Approved(dir)
	refs, _ := ApprovedRefs(dir)
	if !ok["k1"] || ok["k2"] || !slices.Equal(refs, []string{"r1"}) {
		t.Fatalf("dopo Revert: approvate %v, refs %v; voluto solo k1 e r1", ok, refs)
	}
}

func TestRunProgressEmitsStepsInOrder(t *testing.T) {
	testutil.RequireDeps(t)
	dir := testutil.NewSampleRepo(t)
	cfg, err := config.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Backend.Port = freePort(t)
	cfg.Reviewer.Disabled = true
	var seq []string
	var last Event
	prev := -1
	p := func(e Event) {
		if len(seq) == 0 || seq[len(seq)-1] != e.Step {
			seq = append(seq, e.Step)
		}
		if e.Step == "replay" {
			if e.Done < prev {
				t.Errorf("replay torna indietro: %d dopo %d", e.Done, prev)
			}
			prev = e.Done
			last = e
		}
	}
	r, err := RunProgress(context.Background(), dir, cfg, testutil.BackendEnv(), p)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"base started", "replay", "head started", "replay"}; !slices.Equal(seq, want) {
		t.Fatalf("passi = %v, voluti %v", seq, want)
	}
	if last.Total != 4*len(r.Requests) || last.Done != last.Total {
		t.Fatalf("ultimo replay = %+v, richieste %d (quattro passaggi)", last, len(r.Requests))
	}
}

// Un backend di head che non parte annulla il giro con un passo "head started" in errore: la pagina di caricamento lo mostra.
func TestRunProgressReportsHeadStartFailure(t *testing.T) {
	testutil.RequireDeps(t)
	dir := testutil.NewSampleRepo(t)
	cfg, err := config.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Backend.Port = freePort(t)
	cfg.Backend.Start = "sleep 60"
	cfg.Reviewer.Disabled = true
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var failed Event
	p := func(e Event) {
		if e.Err != "" {
			failed = e
		}
	}
	if _, err := RunProgress(ctx, dir, cfg, testutil.BackendEnv(), p); err == nil {
		t.Fatal("RunProgress con head che non parte non ha dato errore")
	}
	if failed.Step != "head started" || failed.Err == "" {
		t.Fatalf("evento di errore = %+v, atteso head started con il messaggio", failed)
	}
}

// backend.env arriva ai comandi del backend e vince sull'ambiente di chi lancia il giro.
func TestRunPassesBackendEnv(t *testing.T) {
	dir := newRepo(t)
	if err := os.MkdirAll(filepath.Join(dir, "backend"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "backend", "app.py"), []byte("x = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "env.txt")
	cfg := config.Config{BaseRef: "HEAD", Reviewer: config.Reviewer{Disabled: true}, Backend: config.Backend{
		Dir: "backend", Port: freePort(t), Env: map[string]string{"SOURCE": "fixture"},
		// reset_db gira prima dell'avvio: scrive la variabile, poi fallisce e ferma il giro senza servire un backend vero.
		ResetDB: `echo "$SOURCE" > ` + out + `; exit 1`,
	}}

	if _, err := Run(context.Background(), dir, cfg, append(os.Environ(), "SOURCE=live")); err == nil {
		t.Fatal("atteso l'errore di reset_db")
	}
	got, err := os.ReadFile(out)
	if err != nil || strings.TrimSpace(string(got)) != "fixture" {
		t.Fatalf("SOURCE = %q (%v), atteso fixture", got, err)
	}
}

// Un backend di head che muore all'avvio (errore di sintassi) dà subito il suo output, senza aspettare la porta.
func TestGenerateFailsFastWhenHeadExits(t *testing.T) {
	cfg := config.Config{Backend: config.Backend{
		Dir: ".", Port: freePort(t), ResetDB: "true", Health: "/",
		Start: "echo 'SyntaxError: boom' >&2; exit 1",
	}}
	start := time.Now()
	_, err := generate(context.Background(), cfg, t.TempDir(), t.TempDir(), os.Environ())
	if d := time.Since(start); err == nil || d > 5*time.Second || !strings.Contains(err.Error(), "SyntaxError: boom") {
		t.Fatalf("err = %v dopo %s, voluti l'output del processo subito", err, d)
	}
}

// La chiave di una segnalazione confermata non dipende dal testo, che il revisore riscrive a ogni giro.
func TestFindingKeyIgnoresRewrittenText(t *testing.T) {
	f := reviewer.Finding{File: "backend/pricing.py", Line: 15, Text: "the rate is fetched on every call", Status: "confirmed", ConfirmedBy: []string{"k1"}}
	rewritten := f
	rewritten.Text = "the cache does not hold across calls to /rate"
	if FindingKey(rewritten) != FindingKey(f) {
		t.Fatal("una riscrittura del testo cambia la chiave: l'approvazione si perde")
	}
	otherEvidence := f
	otherEvidence.ConfirmedBy = []string{"k2"}
	moved := f
	moved.Line = 40
	if FindingKey(otherEvidence) == FindingKey(f) || FindingKey(moved) == FindingKey(f) {
		t.Fatal("segnalazioni con altra prova o altra riga hanno la stessa chiave")
	}
}
