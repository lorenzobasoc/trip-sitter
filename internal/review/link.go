package review

import (
	"path/filepath"

	"trip-sitter/internal/intent"
	"trip-sitter/internal/model"
)

// Link collega ogni change alle righe eseguite dalla sua richiesta in head: intenti e non dichiarate.
func Link(r *Round) {
	for i := range r.Changes {
		c := &r.Changes[i]
		lines := executedLines(r.Head, c.RequestID)
		for _, in := range r.Intents {
			if touches(r.ByIntent[in.ID], lines) {
				c.Intents = append(c.Intents, in.ID)
			}
		}
		c.Undeclared = touches(r.Undeclared, lines)
	}
}

// executedLines restituisce le righe (per file relativo alla root) eseguite dalla richiesta requestID.
func executedLines(head []model.Response, requestID string) map[string][]int {
	for _, resp := range head {
		if resp.RequestID == requestID {
			return resp.Lines
		}
	}
	return nil
}

// touches dice se una riga eseguita cade in uno degli hunk.
func touches(hunks []intent.Hunk, lines map[string][]int) bool {
	for _, h := range hunks {
		for _, n := range lines[h.File] {
			if h.Start <= n && n <= h.End {
				return true
			}
		}
	}
	return false
}

// headLines: righe di head degli hunk per percorso assoluto, da passare allo shim con TRIP_SITTER_LINES.
func headLines(projectDir string, hunks []intent.Hunk) map[string][]int {
	out := map[string][]int{}
	for _, h := range hunks {
		path := filepath.Join(projectDir, h.File)
		for n := h.Start; n <= h.End; n++ {
			out[path] = append(out[path], n)
		}
	}
	return out
}

// relLines riporta le chiavi dello shim (percorsi assoluti) a percorsi relativi alla root del progetto.
func relLines(projectDir string, lines map[string][]int) map[string][]int {
	out := make(map[string][]int, len(lines))
	for path, ns := range lines {
		rel, _ := filepath.Rel(projectDir, path) // entrambi assoluti: non fallisce
		out[rel] = ns
	}
	return out
}
