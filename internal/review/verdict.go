package review

import (
	"fmt"

	"trip-sitter/internal/reviewer"
)

// Verdict dice se il giro è pronto per la PR. Non blocca lo Stop hook: è solo un'indicazione.
type Verdict struct {
	Level   string   `json:"level"`   // not_ready | check | ready
	Reasons []string `json:"reasons"` // in italiano, una per clausola scattata, con il conteggio
}

// ComputeVerdict applica le regole in ordine. Una segnalazione confermata è "aperta" se almeno una delle sue
// ConfirmedBy è una change di r non approvata.
func ComputeVerdict(r *Round) Verdict {
	approved := make(map[string]bool, len(r.Changes))
	var high, medium int
	for _, c := range r.Changes {
		_, seen := approved[c.Key]
		approved[c.Key] = c.Approved
		if c.Approved || seen {
			continue // una Key conta una volta sola, anche se compare in più richieste
		}
		switch c.Relevance {
		case "high":
			high++
		case "medium":
			medium++
		}
	}
	open := 0
	for _, f := range r.Findings {
		if f.Status == "confirmed" && isOpen(f, approved) {
			open++
		}
	}

	var notReady, check []string
	if high > 0 {
		notReady = append(notReady, count(high, "differenza alta non approvata", "differenze alte non approvate"))
	}
	if open > 0 {
		notReady = append(notReady, count(open, "segnalazione confermata aperta", "segnalazioni confermate aperte"))
	}
	if len(r.Undeclared) > 0 {
		check = append(check, count(len(r.Undeclared), "modifica non dichiarata", "modifiche non dichiarate"))
	}
	if medium > 0 {
		check = append(check, count(medium, "differenza media non approvata", "differenze medie non approvate"))
	}
	if len(r.Untested) > 0 {
		check = append(check, count(len(r.Untested), "endpoint non testato", "endpoint non testati"))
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
