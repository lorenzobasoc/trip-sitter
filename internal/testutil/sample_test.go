package testutil

import (
	"os/exec"
	"strings"
	"testing"

	"trip-sitter/internal/config"
)

func TestNewSampleRepo(t *testing.T) {
	dir := NewSampleRepo(t)
	out, err := exec.Command("git", "-C", dir, "status", "--porcelain").Output()
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Split(strings.TrimRight(string(out), "\n"), "\n")
	want := []string{
		" M backend/app/main.py",
		" M backend/app/pricing.py",
		" M frontend/src/components/Cart.tsx",
		"?? backend/app/coupons.py",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("git status:\n%s\nvoluto:\n%s", out, strings.Join(want, "\n"))
	}
}

func TestSampleConfigLoads(t *testing.T) {
	cfg, err := config.Load(NewSampleRepo(t))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Backend.Dir != "backend" {
		t.Fatalf("Backend.Dir = %q", cfg.Backend.Dir)
	}
}
