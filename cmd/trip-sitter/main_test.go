package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"trip-sitter/internal/config"
	"trip-sitter/internal/evidence"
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
	for _, ev := range []string{"Stop", "PostToolUse"} {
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
