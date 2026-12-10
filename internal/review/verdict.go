package review

import (
	"fmt"
	"slices"

	"trip-sitter/internal/intent"
	"trip-sitter/internal/reviewer"
)

// Verdict dice se il giro è pronto per la PR. Non blocca lo Stop hook: è solo un'indicazione.
type Verdict struct {
	Level   string   `json:"level"`   // not_ready | check | ready
	Reasons []string `json:"reasons"` // in inglese, una per clausola scattata, con il conteggio
}

// Blockers: ciò che tiene il verdetto lontano da "ready". Le Key compaiono una volta sola, nell'ordine di r.Changes.
type Blockers struct {
	High, Medium []string // Key delle change non approvate
	Findings     []string // ID delle segnalazioni confermate aperte
	Undeclared   []intent.Hunk
	Untested     []string
}

// Blocking elenca ciò che tiene il giro lontano da "ready". Una segnalazione confermata è "aperta" se almeno una delle sue
// ConfirmedBy è una change di r non approvata.
func Blocking(r *Round) Blockers {
	approved := make(map[string]bool, len(r.Changes))
	var b Blockers
	for _, c := range r.Changes {
		_, seen := approved[c.Key]
		approved[c.Key] = c.Approved
		if c.Approved || seen {
			continue // una Key conta una volta sola, anche se compare in più richieste
		}
		switch c.Relevance {
		case "high":
			b.High = append(b.High, c.Key)
		case "medium":
			b.Medium = append(b.Medium, c.Key)
		}
	}
	for _, f := range r.Findings {
		if f.Status == "confirmed" && isOpen(f, approved) && !slices.Contains(r.ApprovedRefs, FindingKey(f)) {
			b.Findings = append(b.Findings, f.ID)
		}
	}
	for _, h := range r.Undeclared {
		if !slices.Contains(r.ApprovedRefs, HunkKey(h)) {
			b.Undeclared = append(b.Undeclared, h)
		}
	}
	for _, e := range r.Untested {
		if !slices.Contains(r.ApprovedRefs, UntestedKey(r.N, e)) {
			b.Untested = append(b.Untested, e)
		}
	}
	return b
}

// ComputeVerdict applica le regole in ordine, sulle voci di Blocking.
func ComputeVerdict(r *Round) Verdict {
	b := Blocking(r)
	var notReady, check []string
	if len(b.High) > 0 {
		notReady = append(notReady, count(len(b.High), "unapproved high difference", "unapproved high differences"))
	}
	if len(b.Findings) > 0 {
		notReady = append(notReady, count(len(b.Findings), "open confirmed finding", "open confirmed findings"))
	}
	if len(b.Undeclared) > 0 {
		check = append(check, count(len(b.Undeclared), "undeclared change", "undeclared changes"))
	}
	if len(b.Medium) > 0 {
		check = append(check, count(len(b.Medium), "unapproved medium difference", "unapproved medium differences"))
	}
	if len(b.Untested) > 0 {
		check = append(check, count(len(b.Untested), "untested endpoint", "untested endpoints"))
	}

	v := Verdict{Level: "ready", Reasons: append(notReady, check...)}
	switch {
	case len(notReady) > 0:
		v.Level = "not_ready"
	case len(check) > 0:
		v.Level = "check"
	}
	if v.Reasons == nil {
		v.Reasons = []string{}
	}
	return v
}

// isOpen: almeno una ConfirmedBy è una change di r non approvata.
func isOpen(f reviewer.Finding, approved map[string]bool) bool {
	for _, k := range f.ConfirmedBy {
		if ok, found := approved[k]; found && !ok {
			return true
		}
	}
	return false
}

// count: "1 <singolare>" o "N <plurale>".
func count(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}
