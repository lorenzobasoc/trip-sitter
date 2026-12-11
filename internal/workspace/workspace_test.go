package workspace

import (
	"os"
	"os/exec"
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

// writeFiles crea i file (percorsi con /) sotto dir.
func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		full := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

var feCfg = config.Frontend{Dir: "frontend", Components: "src/components"}

func TestAddedFilesIncludesUntracked(t *testing.T) {
	dir, _ := sample(t)
	writeFiles(t, dir, map[string]string{"frontend/src/components/DateFilter.tsx": "export default function DateFilter() { return null }\n"})
	added, err := AddedFiles(dir, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(added, "frontend/src/components/DateFilter.tsx") {
		t.Errorf("manca il non tracciato nuovo: %v", added)
	}
	if slices.Contains(added, "frontend/src/components/Cart.tsx") {
		t.Errorf("Cart.tsx esiste in base, non è aggiunto: %v", added)
	}
}

func TestAffectedDirectComponent(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"frontend/src/components/Cart.tsx": "export default function Cart() {}\n"})
	got, err := AffectedComponents(dir, []string{"frontend/src/components/Cart.tsx"}, nil, feCfg)
	if err != nil {
		t.Fatal(err)
	}
	want := []Affected{{Name: "Cart", File: "frontend/src/components/Cart.tsx"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestAffectedViaChangedTsFile(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"frontend/src/hooks/useTrips.ts":       "export const useTrips = () => []\n",
		"frontend/src/components/TripList.tsx": "import { useTrips } from '../hooks/useTrips'\nexport default function TripList() { return useTrips() }\n",
	})
	got, err := AffectedComponents(dir, []string{"frontend/src/hooks/useTrips.ts"}, nil, feCfg)
	if err != nil {
		t.Fatal(err)
	}
	want := []Affected{{Name: "TripList", File: "frontend/src/components/TripList.tsx", Via: "frontend/src/hooks/useTrips.ts"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestAffectedTransitive(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"frontend/src/hooks/useTrips.ts":        "export const useTrips = () => []\n",
		"frontend/src/components/B.tsx":         "import { useTrips } from '../hooks/useTrips'\nexport default function B() { return useTrips() }\n",
		"frontend/src/components/A.tsx":         "import B from './B'\nexport default function A() { return B() }\n",
		"frontend/src/components/Unrelated.tsx": "export default function Unrelated() { return null }\n",
	})
	got, err := AffectedComponents(dir, []string{"frontend/src/hooks/useTrips.ts"}, nil, feCfg)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, a := range got {
		if a.Via != "frontend/src/hooks/useTrips.ts" {
			t.Errorf("%s: Via = %q", a.Name, a.Via)
		}
		names = append(names, a.Name)
	}
	if !reflect.DeepEqual(names, []string{"A", "B"}) {
		t.Fatalf("componenti = %v, want [A B]", names)
	}
}

func TestAffectedNewComponent(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"frontend/src/components/DateFilter.tsx": "export default function DateFilter() {}\n"})
	file := "frontend/src/components/DateFilter.tsx"
	got, err := AffectedComponents(dir, []string{file}, []string{file}, feCfg)
	if err != nil {
		t.Fatal(err)
	}
	want := []Affected{{Name: "DateFilter", File: file, New: true}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

// TestAffectedRemovedComponent: il componente cancellato in head non è su disco, ma il giro lo tocca.
func TestAffectedRemovedComponent(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"frontend/src/components/Cart.tsx": "export default function Cart() {}\n"})
	got, err := AffectedComponents(dir, []string{"frontend/src/components/EventLog.tsx"}, nil, feCfg)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, a := range got {
		names = append(names, a.Name)
	}
	if !slices.Equal(names, []string{"EventLog"}) {
		t.Fatalf("componenti toccati = %v, voluto [EventLog]", names)
	}
	if !got[0].Removed {
		t.Errorf("EventLog non è segnato Removed: %+v", got[0])
	}
}

// TestAffectedRenamedAwayComponent: un componente rinominato con git mv è cancellato sotto il vecchio nome.
func TestAffectedRenamedAwayComponent(t *testing.T) {
	dir, _ := sample(t)
	cmd := exec.Command("git", "mv", "frontend/src/components/Cart.tsx", "frontend/src/components/Renamed.tsx")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git mv: %v\n%s", err, out)
	}
	changed, err := ChangedFiles(dir, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	added, err := AddedFiles(dir, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	got, err := AffectedComponents(dir, changed, added, feCfg)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, a := range got {
		names = append(names, a.Name)
	}
	if !slices.Contains(names, "Cart") {
		t.Errorf("il vecchio nome Cart non è tra i toccati: %v", names)
	}
}

func TestAffectedIgnoresNonComponents(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"frontend/src/utils/format.ts":      "export const money = (n: number) => String(n)\n",
		"frontend/src/main.tsx":             "import Cart from './components/Cart'\n",
		"frontend/src/components/Cart.tsx":  "export default function Cart() {}\n",
		"frontend/src/components/Other.tsx": "export default function Other() {}\n",
	})
	changed := []string{"frontend/src/utils/format.ts", "frontend/src/main.tsx"}
	got, err := AffectedComponents(dir, changed, nil, feCfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("un file non componente non rende nessun componente toccato: %+v", got)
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

// Un componente rinominato con git mv è un file nuovo: deve comparire tra gli aggiunti, non come rinomina.
func TestAddedFilesRenameIsAdded(t *testing.T) {
	dir, _ := sample(t)
	cmd := exec.Command("git", "mv", "frontend/src/components/Cart.tsx", "frontend/src/components/Renamed.tsx")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git mv: %v\n%s", err, out)
	}
	added, err := AddedFiles(dir, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(added, "frontend/src/components/Renamed.tsx") {
		t.Errorf("la rinomina non è un aggiunto: %v", added)
	}
}

// File di test e storie accanto al componente, e componenti in sottocartelle, non sono componenti della preview.
func TestAffectedSkipsColocatedAndNestedFiles(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"frontend/src/components/Cart.tsx":         "export default function Cart() {}\n",
		"frontend/src/components/Cart.test.tsx":    "export {}\n",
		"frontend/src/components/Cart.stories.tsx": "export {}\n",
		"frontend/src/components/ui/Button.tsx":    "export default function Button() {}\n",
	})
	changed := []string{"frontend/src/components/Cart.tsx", "frontend/src/components/Cart.test.tsx", "frontend/src/components/ui/Button.tsx"}
	got, err := AffectedComponents(dir, changed, nil, feCfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Name != "Cart" {
		t.Errorf("voleva solo Cart: %+v", got)
	}
}
