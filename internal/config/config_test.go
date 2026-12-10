package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, content string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".trip-sitter.json"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestLoadDefaults(t *testing.T) {
	cfg, err := Load(write(t, `{"backend":{"dir":"backend"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.BaseRef != "HEAD" || cfg.Backend.Port != 18080 || cfg.Backend.MaxExamples != 5 ||
		cfg.Frontend.Ports != [2]int{18101, 18102} {
		t.Fatalf("defaults non applicati: %+v", cfg)
	}
}

func TestLoadMissing(t *testing.T) {
	_, err := Load(t.TempDir())
	if err == nil || !strings.Contains(err.Error(), ".trip-sitter.json") {
		t.Fatalf("errore inatteso: %v", err)
	}
}

func TestLoadInvalidJSON(t *testing.T) {
	dir := write(t, `{not json`)
	_, err := Load(dir)
	if err == nil || !strings.Contains(err.Error(), filepath.Join(dir, ".trip-sitter.json")) {
		t.Fatalf("errore inatteso: %v", err)
	}
}

func TestLoadReviewerDefaults(t *testing.T) {
	cfg, err := Load(write(t, `{}`))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Reviewer.Command != "claude -p --output-format json --allowedTools Read,Grep,Glob" || cfg.Reviewer.Disabled {
		t.Fatalf("default revisore: %+v", cfg.Reviewer)
	}
	cfg, err = Load(write(t, `{"reviewer":{"disabled":true}}`))
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Reviewer.Disabled {
		t.Fatalf("disabled non letto: %+v", cfg.Reviewer)
	}
}

// Le cartelle del progetto possono scriversi con / finale o ./: devono risultare pulite.
func TestLoadCleansDirs(t *testing.T) {
	cfg, err := Load(write(t, `{"backend":{"dir":"./backend/"},"frontend":{"dir":"frontend/"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Backend.Dir != "backend" || cfg.Frontend.Dir != "frontend" {
		t.Fatalf("cartelle non pulite: backend %q, frontend %q", cfg.Backend.Dir, cfg.Frontend.Dir)
	}
}
