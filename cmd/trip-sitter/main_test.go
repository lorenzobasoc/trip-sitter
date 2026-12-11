package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"trip-sitter/internal/backend"
	"trip-sitter/internal/config"
	"trip-sitter/internal/evidence"
	"trip-sitter/internal/review"
)

func gitInit(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if out, err := exec.Command("git", "-C", dir, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	return dir
}

func TestInit(t *testing.T) {
	dir := gitInit(t)
	var out bytes.Buffer
	if err := runInit(dir, &out); err != nil {
		t.Fatal(err)
	}
	if _, err := config.Load(dir); err != nil {
		t.Fatalf("config non valida: %v", err)
	}
	cfgPath := filepath.Join(dir, ".trip-sitter.json")
	if err := os.WriteFile(cfgPath, []byte(`{"backend":{"dir":"custom"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := runInit(dir, &out); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(dir)
	if err != nil || cfg.Backend.Dir != "custom" {
		t.Fatalf("la config è stata sovrascritta: %+v, %v", cfg, err)
	}
	exclude, err := os.ReadFile(filepath.Join(dir, ".git", "info", "exclude"))
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{".trip-sitter/", ".trip-sitter-preview/"} {
		if n := strings.Count(string(exclude), line+"\n"); n != 1 {
			t.Fatalf("%q compare %d volte in exclude:\n%s", line, n, exclude)
		}
	}
}

func TestInitNotGitRepo(t *testing.T) {
	err := runInit(t.TempDir(), &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "git") {
		t.Fatalf("errore inatteso: %v", err)
	}
}

func TestInitPrintsSnippets(t *testing.T) {
	var out bytes.Buffer
	if err := runInit(gitInit(t), &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`"command": "trip-sitter review --hook"`,
		`"timeout": 1800`,
		`"Stop"`,
		"claude mcp add trip-sitter -- trip-sitter mcp",
		`"PostToolUse"`,
		`"PostToolUseFailure"`,
		`"matcher": "Bash"`,
		`"command": "trip-sitter hook post-tool-use"`,
	} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("output di init non contiene %q:\n%s", want, out.String())
		}
	}
	var snippet struct {
		Hooks map[string]json.RawMessage `json:"hooks"`
	}
	if err := json.Unmarshal([]byte(settingsSnippet), &snippet); err != nil {
		t.Fatalf("lo snippet non è JSON valido: %v", err)
	}
	for _, ev := range []string{"Stop", "PostToolUse", "PostToolUseFailure"} {
		if _, ok := snippet.Hooks[ev]; !ok {
			t.Fatalf("lo snippet non contiene %s", ev)
		}
	}
}

func TestHookNeverFails(t *testing.T) {
	var stderr bytes.Buffer
	if code := runHookPostToolUse(t.TempDir(), strings.NewReader("{non json"), &stderr); code != 0 {
		t.Fatalf("exit code %d, atteso 0", code)
	}
	if stderr.Len() == 0 {
		t.Fatal("l'errore non è finito su stderr")
	}
}

func TestHookRecordsNothingForReviewer(t *testing.T) {
	dir := t.TempDir()
	payload := `{"tool_name":"Bash","tool_input":{"command":"pytest -q"},"tool_response":{"stdout":"ok","stderr":""}}`
	stateDir := filepath.Join(dir, ".trip-sitter")

	t.Setenv("TRIP_SITTER_REVIEWER", "")
	if code := runHookPostToolUse(dir, strings.NewReader(payload), &bytes.Buffer{}); code != 0 {
		t.Fatalf("exit code %d", code)
	}
	if got, _ := evidence.Since(stateDir, time.Time{}); len(got) != 1 {
		t.Fatalf("senza env attesa 1 registrazione, trovate %d", len(got))
	}

	t.Setenv("TRIP_SITTER_REVIEWER", "1")
	if code := runHookPostToolUse(dir, strings.NewReader(payload), &bytes.Buffer{}); code != 0 {
		t.Fatalf("exit code %d", code)
	}
	if got, _ := evidence.Since(stateDir, time.Time{}); len(got) != 1 {
		t.Fatalf("con TRIP_SITTER_REVIEWER=1 non deve registrare nulla, trovate %d", len(got))
	}
}

// repoWithCommit è un repo con un commit vuoto: senza HEAD `git diff` fallisce.
func repoWithCommit(t *testing.T) string {
	t.Helper()
	dir := gitInit(t)
	out, err := exec.Command("git", "-C", dir, "-c", "user.name=test", "-c", "user.email=test@example.com",
		"commit", "-q", "--allow-empty", "-m", "init").CombinedOutput()
	if err != nil {
		t.Fatalf("git commit: %v\n%s", err, out)
	}
	if err := runInit(dir, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestReviewHookWithoutChanges(t *testing.T) {
	dir := repoWithCommit(t)
	var out, errOut bytes.Buffer
	serve := func(*review.Round) (string, error) {
		t.Fatal("serve non doveva essere chiamato senza modifiche")
		return "", nil
	}
	if err := runReview(context.Background(), dir, true, strings.NewReader("{}"), &out, &errOut, fakeSession{serve}); err != nil {
		t.Fatal(err)
	}
	if out.Len() != 0 {
		t.Fatalf("il hook senza modifiche non deve stampare nulla, ha stampato %q", out.String())
	}
}

func TestReviewWithoutHookSavesRound(t *testing.T) {
	dir := repoWithCommit(t)
	cmp := filepath.Join(dir, "frontend", "src", "components")
	if err := os.MkdirAll(cmp, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cmp, "Cart.tsx"), []byte("export default function Cart() { return null }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Senza questo, review.Run lancerebbe il revisore AI (claude -p): il test non deve chiamare la rete.
	cfg := strings.Replace(defaultConfig, `"base_ref": "HEAD",`, `"base_ref": "HEAD", "reviewer": {"disabled": true},`, 1)
	if err := os.WriteFile(filepath.Join(dir, config.FileName), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	var got []string
	serve := func(r *review.Round) (string, error) {
		got = r.Components
		return "approved", nil
	}
	if err := runReview(context.Background(), dir, false, strings.NewReader(""), &out, &bytes.Buffer{}, fakeSession{serve}); err != nil {
		t.Fatal(err)
	}
	if out.String() != "decisione: approved\n" {
		t.Fatalf("stdout = %q", out.String())
	}
	if strings.Join(got, ",") != "Cart" {
		t.Fatalf("componenti passati a serve = %v", got)
	}
	latest, err := review.Latest(filepath.Join(dir, ".trip-sitter"))
	if err != nil || latest == nil || latest.N != 1 {
		t.Fatalf("giro salvato: %+v, %v", latest, err)
	}
}

// Claude Code lancia gli hook nella sua cwd corrente (es. frontend/): la root è CLAUDE_PROJECT_DIR.
func TestProjectDirPrefersClaudeProjectDir(t *testing.T) {
	root := t.TempDir()
	t.Setenv("CLAUDE_PROJECT_DIR", root)
	if got, err := projectDir(); err != nil || got != root {
		t.Fatalf("projectDir() = %q, %v; voglio %q", got, err, root)
	}
	t.Setenv("CLAUDE_PROJECT_DIR", "")
	wd, _ := os.Getwd()
	if got, err := projectDir(); err != nil || got != wd {
		t.Fatalf("senza env: projectDir() = %q, %v; voglio %q", got, err, wd)
	}
}

// fakeSession: sessione di prova senza pagina; serve è la decisione.
type fakeSession struct {
	serve func(*review.Round) (string, error)
}

func (f fakeSession) Progress(review.Event) {}

func (f fakeSession) Serve(r *review.Round) (string, error) { return f.serve(r) }

// Il giro deve fermarsi anche su SIGTERM (il sistema, kill): così le anteprime vanno via con il giro.
func TestReviewContextCancelsOnSIGTERM(t *testing.T) {
	ctx, stop := reviewContext()
	defer stop()
	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ctx.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("SIGTERM non annulla il contesto del giro")
	}
}

// Con la config di init, il primo giro non deve eseguire reset_db: senza seed.py fallirebbe.
func TestInitConfigRunsNoResetDB(t *testing.T) {
	dir := repoWithCommit(t)
	if err := os.MkdirAll(filepath.Join(dir, "backend"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := backend.ResetDB(context.Background(), cfg.Backend, dir, os.Environ()); err != nil {
		t.Fatalf("reset_db della config di init: %v", err)
	}
}
