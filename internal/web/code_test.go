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

// Un file non tracciato con una riga vuota e una che inizia con "-": ogni riga è aggiunta e numerata.
func TestCodeLinesUntrackedFile(t *testing.T) {
	got := codeLines(intent.Hunk{File: "notes.txt", Start: 1, End: 3, Text: "+a\n+\n+-b"})
	want := []codeLine{{N: 1, Mark: "+", Text: "a"}, {N: 2, Mark: "+", Text: ""}, {N: 3, Mark: "+", Text: "-b"}}
	if !slices.Equal(got, want) {
		t.Fatalf("codeLines = %+v, voluto %+v", got, want)
	}
}
