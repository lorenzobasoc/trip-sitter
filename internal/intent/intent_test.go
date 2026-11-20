package intent

import (
	"strings"
	"testing"

	"trip-sitter/internal/testutil"
)

func TestSymbolRangePython(t *testing.T) {
	src := []byte("def a():\n    return 1\n\ndef b():\n    x = 2\n    return x\n")
	start, end, ok := SymbolRange("app/x.py", src, "b")
	if !ok || start != 4 || end != 6 {
		t.Fatalf("SymbolRange(b) = %d,%d,%v; voluto 4,6,true", start, end, ok)
	}
}

func TestSymbolRangeTSX(t *testing.T) {
	src := []byte("import { useState } from 'react'\n\nexport default function Cart({ items }) {\n  return <div />\n}\n")
	start, end, ok := SymbolRange("src/Cart.tsx", src, "Cart")
	if !ok || start != 3 || end != 5 {
		t.Fatalf("SymbolRange(Cart) = %d,%d,%v; voluto 3,5,true", start, end, ok)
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
