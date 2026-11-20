package testutil

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Root restituisce la root della repo del tool.
func Root() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "..", "..")
}

func nodeModules() string {
	return filepath.Join(Root(), "testdata", "sampleapp", "frontend", "node_modules")
}

// RequireDeps salta il test se mancano il venv Python o node_modules dell'app di esempio.
func RequireDeps(t *testing.T) {
	t.Helper()
	for _, p := range []string{filepath.Join(Root(), "testdata", ".venv"), nodeModules()} {
		if _, err := os.Stat(p); err != nil {
			t.Skip("esegui make testdeps")
		}
	}
}

// BackendEnv è os.Environ() con testdata/.venv/bin in testa al PATH.
func BackendEnv() []string {
	venvBin := filepath.Join(Root(), "testdata", ".venv", "bin")
	env := []string{"PATH=" + venvBin + string(os.PathListSeparator) + os.Getenv("PATH")}
	for _, e := range os.Environ() {
		if !strings.HasPrefix(e, "PATH=") {
			env = append(env, e)
		}
	}
	return env
}

// NewSampleRepo copia l'app di esempio in una repo git temporanea (base committata)
// e applica sampleapp-head.patch senza committare.
func NewSampleRepo(t *testing.T) string {
	t.Helper()
	src := filepath.Join(Root(), "testdata", "sampleapp")
	dst := t.TempDir()
	err := filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if d.IsDir() && (name == "node_modules" || name == "__pycache__") {
			return filepath.SkipDir
		}
		rel, _ := filepath.Rel(src, path)
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if strings.HasSuffix(name, ".db") {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, info.Mode().Perm())
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(nodeModules(), filepath.Join(dst, "frontend", "node_modules")); err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dst, "-c", "user.name=Test", "-c", "user.email=test@example.com"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q")
	exclude := filepath.Join(dst, ".git", "info", "exclude")
	if err := os.MkdirAll(filepath.Dir(exclude), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exclude, []byte(".trip-sitter/\n.trip-sitter-preview/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", "-A")
	git("commit", "-q", "-m", "base")
	git("apply", filepath.Join(Root(), "testdata", "sampleapp-head.patch"))
	return dst
}
