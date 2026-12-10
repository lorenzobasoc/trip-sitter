package web

import (
	"strconv"
	"strings"

	"trip-sitter/internal/intent"
)

// codeLine è una riga di un hunk: N è la riga di head (0 per le righe cancellate), Mark "+" o "-".
type codeLine struct {
	N    int
	Mark string
	Text string
}

// codeLines numera le righe + a partire da Start; le righe - non esistono in head e hanno N 0.
func codeLines(h intent.Hunk) []codeLine {
	var out []codeLine
	n := h.Start
	for _, line := range strings.Split(h.Text, "\n") {
		if line == "" {
			continue
		}
		mark, text := line[:1], line[1:]
		if mark == "-" {
			out = append(out, codeLine{Mark: mark, Text: text})
			continue
		}
		out = append(out, codeLine{N: n, Mark: mark, Text: text})
		n++
	}
	return out
}

// chosenLines unisce le righe + di h tra start e end: il testo di un commento sulle righe.
func chosenLines(h intent.Hunk, start, end int) string {
	var out []string
	for _, l := range codeLines(h) {
		if l.Mark == "+" && l.N >= start && l.N <= end {
			out = append(out, l.Text)
		}
	}
	return strings.Join(out, "\n")
}

// parseLinesRef legge "file:start-end"; il file può contenere ":", le righe no.
func parseLinesRef(ref string) (file string, start, end int, ok bool) {
	i := strings.LastIndex(ref, ":")
	if i < 0 {
		return "", 0, 0, false
	}
	a, b, found := strings.Cut(ref[i+1:], "-")
	if !found {
		return "", 0, 0, false
	}
	start, errA := strconv.Atoi(a)
	end, errB := strconv.Atoi(b)
	if errA != nil || errB != nil || start > end {
		return "", 0, 0, false
	}
	return ref[:i], start, end, true
}
