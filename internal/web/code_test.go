package web

import (
	"slices"
	"testing"

	"trip-sitter/internal/intent"
)

func TestCodeLinesNumbersPlusLines(t *testing.T) {
	got := codeLines(intent.Hunk{File: "backend/app/pricing.py", Start: 36, End: 37, Text: "-old = 1\n+new = 2\n+new = 3"})
	want := []codeLine{{N: 0, Mark: "-", Text: "old = 1"}, {N: 36, Mark: "+", Text: "new = 2"}, {N: 37, Mark: "+", Text: "new = 3"}}
	if !slices.Equal(got, want) {
		t.Fatalf("codeLines = %+v, voluto %+v", got, want)
	}
}
