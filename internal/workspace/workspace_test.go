package workspace

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"trip-sitter/internal/config"
	"trip-sitter/internal/testutil"
)

func sample(t *testing.T) (string, config.Config) {
	t.Helper()
	dir := testutil.NewSampleRepo(t)
	cfg, err := config.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	return dir, cfg
}

func TestComponents(t *testing.T) {
	cfg := config.Frontend{Dir: "frontend", Components: "src/components"}
	got := Components([]string{"frontend/src/components/Cart.tsx", "frontend/src/main.tsx"}, cfg)
	if !reflect.DeepEqual(got, []string{"Cart"}) {
		t.Fatalf("got %v", got)
	}
}

func TestChangedFilesIncludesUntracked(t *testing.T) {
	dir, _ := sample(t)
	files, err := ChangedFiles(dir, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"backend/app/coupons.py", "backend/app/main.py", "frontend/src/components/Cart.tsx"} {
		if !slices.Contains(files, want) {
			t.Errorf("manca %s in %v", want, files)
		}
	}
}

func TestChangedFilesExcludesToolState(t *testing.T) {
	dir, _ := sample(t)
	for _, p := range []string{".trip-sitter/x.json", "frontend/.trip-sitter-preview/a.tsx"} {
		full := filepath.Join(dir, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	files, err := ChangedFiles(dir, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if strings.Contains(f, ".trip-sitter") {
			t.Errorf("file del tool tra i cambiati: %s", f)
		}
	}
}

func TestClassify(t *testing.T) {
	cfg := config.Config{Backend: config.Backend{Dir: "backend"}, Frontend: config.Frontend{Dir: "frontend"}}
	for _, c := range []struct {
		files []string
		want  Area
	}{
		{[]string{"backend/app/main.py"}, Area{BE: true}},
		{[]string{"frontend/src/a.tsx", "backend/x.py"}, Area{BE: true, FE: true}},
		{[]string{"README.md"}, Area{}},
	} {
		if got := Classify(c.files, cfg); got != c.want {
			t.Errorf("%v: got %+v, want %+v", c.files, got, c.want)
		}
	}
}

func TestPrepareBase(t *testing.T) {
	dir, cfg := sample(t)
	for i := 0; i < 2; i++ { // la seconda chiamata ricrea il worktree
		base, err := PrepareBase(dir, cfg)
		if err != nil {
			t.Fatalf("chiamata %d: %v", i+1, err)
		}
		if want := filepath.Join(dir, ".trip-sitter", "worktrees", "base"); base != want {
			t.Fatalf("baseDir %s, atteso %s", base, want)
		}
		pricing, err := os.ReadFile(filepath.Join(base, "backend/app/pricing.py"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(pricing), "0.10") {
			t.Fatalf("pricing.py di base non ha il 10%%:\n%s", pricing)
		}
		if _, err := os.Stat(filepath.Join(base, "backend/.env")); err != nil {
			t.Fatalf(".env non copiato: %v", err)
		}
		if _, err := os.Stat(filepath.Join(base, "backend/app/coupons.py")); err == nil {
			t.Fatal("coupons.py non dovrebbe esistere in base")
		}
		link, err := os.Readlink(filepath.Join(base, "frontend", "node_modules"))
		if err != nil || !filepath.IsAbs(link) {
			t.Fatalf("symlink node_modules assente o relativo: %q %v", link, err)
		}
	}
}
