package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"trip-sitter/internal/config"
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
	} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("output di init non contiene %q:\n%s", want, out.String())
		}
	}
}
