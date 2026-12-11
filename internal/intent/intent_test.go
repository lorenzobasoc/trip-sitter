package intent

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"trip-sitter/internal/testutil"
)

func TestSymbolRangePython(t *testing.T) {
	src := []byte("def a():\n    return 1\n\ndef b():\n    x = 2\n    return x\n")
	got := SymbolRanges("app/x.py", src, "b")
	if len(got) != 1 || got[0] != [2]int{4, 6} {
		t.Fatalf("SymbolRanges(b) = %v; voluto [[4 6]]", got)
	}
}

func TestSymbolRangeTSX(t *testing.T) {
	src := []byte("import { useState } from 'react'\n\nexport default function Cart({ items }) {\n  return <div />\n}\n")
	got := SymbolRanges("src/Cart.tsx", src, "Cart")
	if len(got) != 1 || got[0] != [2]int{3, 5} {
		t.Fatalf("SymbolRanges(Cart) = %v; voluto [[3 5]]", got)
	}
}

func TestDeclareUpsert(t *testing.T) {
	dir := t.TempDir()
	if err := Declare(dir, Intent{ID: "sconto-15", Title: "primo"}); err != nil {
		t.Fatal(err)
	}
	if err := Declare(dir, Intent{ID: "sconto-15", Title: "secondo"}); err != nil {
		t.Fatal(err)
	}
	got, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Title != "secondo" {
		t.Fatalf("Load = %+v; voluto 1 intento con titolo \"secondo\"", got)
	}
}

func TestParseDiffPureDeletion(t *testing.T) {
	out := "diff --git a/a.py b/a.py\nindex 1..2 100644\n--- a/a.py\n+++ b/a.py\n@@ -10,2 +9,0 @@\n-x\n-y\n"
	got := parseDiff(out)
	if len(got) != 1 || got[0].File != "a.py" || got[0].Start != 10 || got[0].End != 10 {
		t.Fatalf("parseDiff = %+v; voluto un hunk su a.py 10..10", got)
	}
}

func TestAssignSample(t *testing.T) {
	dir := testutil.NewSampleRepo(t)
	hunks, err := ChangedHunks(dir, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	intents := []Intent{{
		ID:      "sconto-15",
		Title:   "Sconto al 15%",
		Symbols: []string{"backend/app/pricing.py::calcola_sconto"},
	}}
	byIntent, undeclared, err := Assign(dir, hunks, intents)
	if err != nil {
		t.Fatal(err)
	}

	claimed := byIntent["sconto-15"]
	if !hasFile(claimed, "backend/app/pricing.py") {
		t.Fatalf("sconto-15 = %+v; manca l'hunk di pricing.py", claimed)
	}
	if hasFile(undeclared, "backend/app/pricing.py") {
		t.Fatalf("pricing.py finisce tra le non dichiarate: %+v", undeclared)
	}
	if !hasFile(undeclared, "backend/app/main.py") {
		t.Fatalf("undeclared = %+v; manca main.py", undeclared)
	}
	if !hasFile(undeclared, "frontend/src/components/Cart.tsx") {
		t.Fatalf("undeclared = %+v; manca Cart.tsx", undeclared)
	}
	var coupons *Hunk
	for i := range undeclared {
		if undeclared[i].File == "backend/app/coupons.py" {
			coupons = &undeclared[i]
		}
	}
	if coupons == nil || coupons.Start != 1 || coupons.End != 8 || !strings.Contains(coupons.Text, "/coupons") {
		t.Fatalf("coupons.py non è un hunk intero: %+v", coupons)
	}
}

func hasFile(hunks []Hunk, file string) bool {
	for _, h := range hunks {
		if h.File == file {
			return true
		}
	}
	return false
}

// Un file non tracciato ha tutte le righe aggiunte: il testo porta il prefisso "+" su ogni riga.
func TestWholeFileMarksEveryLineAsAdded(t *testing.T) {
	h := wholeFile("notes.txt", []byte("a\n\n-b\n"))
	if h.Text != "+a\n+\n+-b" || h.Start != 1 || h.End != 3 {
		t.Fatalf("wholeFile = %q %d-%d, voluto \"+a\\n+\\n+-b\" 1-3", h.Text, h.Start, h.End)
	}
}

// "\ No newline at end of file" non è una riga di codice: non entra nell'hunk.
func TestParseDiffSkipsNoNewlineMarker(t *testing.T) {
	out := "diff --git a/x.py b/x.py\n--- a/x.py\n+++ b/x.py\n@@ -1 +1 @@\n-a = 1\n\\ No newline at end of file\n+a = 2\n\\ No newline at end of file"
	hs := parseDiff(out)
	if len(hs) != 1 || hs[0].Text != "-a = 1\n+a = 2" {
		t.Fatalf("parseDiff = %+v, voluto un hunk con \"-a = 1\\n+a = 2\"", hs)
	}
}

func TestSymbolRangeTSTypes(t *testing.T) {
	src := []byte("export interface Status {\n  ok: boolean\n}\n\ntype Kind = 'a' | 'b'\n\nenum Color {\n  Red,\n  Blue,\n}\n")
	for name, want := range map[string][2]int{"Status": {1, 3}, "Kind": {5, 5}, "Color": {7, 10}} {
		if got := SymbolRanges("types.ts", src, name); len(got) != 1 || got[0] != want {
			t.Errorf("SymbolRanges(%s) = %v; voluto [%v]", name, got, want)
		}
	}
}

func TestSymbolRangeTSMethodQualified(t *testing.T) {
	src := []byte("class A {\n  run() {}\n}\n\nclass B {\n  run() {}\n}\n")
	if got := SymbolRanges("svc.ts", src, "B.run"); len(got) != 1 || got[0] != [2]int{6, 6} {
		t.Fatalf("SymbolRanges(B.run) = %v; voluto [[6 6]]", got)
	}
}

// Due metodi omonimi: il simbolo qualificato reclama solo il suo, quello nudo reclama entrambi.
func TestAssignMethodByQualifiedName(t *testing.T) {
	dir := t.TempDir()
	src := "class A:\n    def run(self):\n        return 1\n\nclass B:\n    def run(self):\n        return 2\n"
	if err := os.WriteFile(filepath.Join(dir, "svc.py"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	hunks := []Hunk{{File: "svc.py", Start: 3, End: 3}, {File: "svc.py", Start: 7, End: 7}}
	cases := []struct {
		sym                 string
		claimed, undeclared []int
	}{
		{"svc.py::B.run", []int{7}, []int{3}},
		{"svc.py::A.run", []int{3}, []int{7}},
		{"svc.py::run", []int{3, 7}, nil},
	}
	for _, c := range cases {
		byIntent, undeclared, err := Assign(dir, hunks, []Intent{{ID: "x", Symbols: []string{c.sym}}})
		if err != nil {
			t.Fatal(err)
		}
		if got := startLines(byIntent["x"]); !slices.Equal(got, c.claimed) {
			t.Errorf("%s: reclamati %v; voluto %v", c.sym, got, c.claimed)
		}
		if got := startLines(undeclared); !slices.Equal(got, c.undeclared) {
			t.Errorf("%s: non dichiarati %v; voluti %v", c.sym, got, c.undeclared)
		}
	}
}

func startLines(hunks []Hunk) []int {
	var out []int
	for _, h := range hunks {
		out = append(out, h.Start)
	}
	return out
}

// Un symlink a cartella (es. backend/.venv) non ignorato non deve far fallire il giro.
func TestChangedHunksSkipsSymlinkToDir(t *testing.T) {
	dir := testutil.NewSampleRepo(t)
	if err := os.Symlink(t.TempDir(), filepath.Join(dir, "backend", ".venv")); err != nil {
		t.Fatal(err)
	}
	hunks, err := ChangedHunks(dir, "HEAD")
	if err != nil {
		t.Fatalf("ChangedHunks: %v", err)
	}
	if !hasFile(hunks, "backend/app/pricing.py") {
		t.Fatalf("mancano gli hunk della repo: %+v", hunks)
	}
}
