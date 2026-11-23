package web

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"

	"trip-sitter/internal/intent"
	"trip-sitter/internal/review"
)

// entry è una voce della guida: una differenza, una segnalazione, un hunk non dichiarato o un endpoint non testato.
type entry struct {
	Key      string // chiave sulla guida: lettera del gruppo + posizione, "A1"
	Kind     string // "change" | "finding" | "undeclared" | "untested"
	State    string // "open" | "approved" | "unverified"
	Blocking bool
	Ref      string   // target del commento: Key della change | ID della finding | "file:start-end"
	Also     []string // lettere degli altri intenti (solo change)
	Change   *changeView
	Finding  *findingView
	Hunk     *intent.Hunk
	Endpoint string // solo untested
}

// group è un intento (o X / Y) con le sue voci.
type group struct {
	Letter  string
	Title   string
	Note    string         // rationale dell'intento o nota del gruppo (Copy)
	Intent  *intent.Intent // nil per Undeclared / Not linked
	Hunks   []intent.Hunk  // righe rivendicate dall'intento
	Entries []entry
}

// buildGroups mette ogni voce nel gruppo dell'intento che la rivendica; gli intenti restano anche se vuoti.
func buildGroups(r *review.Round, changes []changeView, findings []findingView, b review.Blockers) []group {
	n := len(r.Intents)
	gs := make([]group, n+2) // gli intenti, poi X e Y
	pos := map[string]int{}  // ID intento → indice in gs
	for i := range r.Intents {
		in := &r.Intents[i]
		pos[in.ID] = i
		gs[i] = group{Letter: intentLetter(i), Title: in.Title, Note: in.Rationale, Intent: in, Hunks: r.ByIntent[in.ID]}
	}
	x, y := n, n+1
	gs[x] = group{Letter: "X", Title: "Undeclared changes", Note: "Changed lines no intent claims, and the differences they cause."}
	gs[y] = group{Letter: "Y", Title: "Not linked to an intent", Note: "These requests ran no changed line."}

	for i := range changes {
		c := &changes[i]
		g := y
		var also []string
		switch {
		case len(c.Intents) > 0:
			g = pos[c.Intents[0]]
			for _, id := range c.Intents[1:] {
				also = append(also, gs[pos[id]].Letter)
			}
		case c.Undeclared:
			g = x
		}
		st := "open"
		if c.Approved {
			st = "approved"
		}
		blocking := slices.Contains(b.High, c.Key) || slices.Contains(b.Medium, c.Key)
		gs[g].Entries = append(gs[g].Entries, entry{Kind: "change", State: st, Blocking: blocking, Ref: c.Key, Also: also, Change: c})
	}
	for i := range b.Undeclared {
		h := &b.Undeclared[i]
		ref := fmt.Sprintf("%s:%d-%d", h.File, h.Start, h.End)
		gs[x].Entries = append(gs[x].Entries, entry{Kind: "undeclared", State: "open", Blocking: true, Ref: ref, Hunk: h})
	}
	for i := range findings {
		f := &findings[i]
		g := slices.IndexFunc(gs[:n], func(gr group) bool { return covers(gr.Hunks, f.File, f.Line) })
		if g < 0 {
			g = y
			if covers(b.Undeclared, f.File, f.Line) {
				g = x
			}
		}
		st := "open"
		switch {
		case f.Status == "unverified":
			st = "unverified"
		case f.Status == "confirmed" && !slices.Contains(b.Findings, f.ID):
			st = "approved"
		}
		blocking := slices.Contains(b.Findings, f.ID)
		gs[g].Entries = append(gs[g].Entries, entry{Kind: "finding", State: st, Blocking: blocking, Ref: f.ID, Finding: f})
	}
	for _, u := range b.Untested {
		gs[y].Entries = append(gs[y].Entries, entry{Kind: "untested", State: "open", Blocking: true, Endpoint: u})
	}

	for i := range gs {
		for j := range gs[i].Entries {
			gs[i].Entries[j].Key = gs[i].Letter + strconv.Itoa(j+1)
		}
	}
	// X e Y compaiono solo se hanno voci.
	return slices.DeleteFunc(gs, func(g group) bool { return g.Intent == nil && len(g.Entries) == 0 })
}

// blockingEntries elenca le voci bloccanti: change alte, segnalazioni, hunk non dichiarati, change medie, endpoint non testati.
func blockingEntries(groups []group) []entry {
	var out []entry
	for _, g := range groups {
		for _, e := range g.Entries {
			if e.Blocking {
				out = append(out, e)
			}
		}
	}
	slices.SortStableFunc(out, func(a, b entry) int { return cmp.Compare(blockRank(a), blockRank(b)) })
	return out
}

func blockRank(e entry) int {
	switch {
	case e.Kind == "change" && e.Change.Relevance == "high":
		return 0
	case e.Kind == "finding":
		return 1
	case e.Kind == "undeclared":
		return 2
	case e.Kind == "change":
		return 3
	}
	return 4
}

// covers: un hunk contiene la riga file:line (Start e End inclusi).
func covers(hs []intent.Hunk, file string, line int) bool {
	return slices.ContainsFunc(hs, func(h intent.Hunk) bool {
		return h.File == file && h.Start <= line && line <= h.End
	})
}

// intentLetter: A…W per i primi intenti in ordine di dichiarazione; oltre, I24, I25… (posizione 1-based).
func intentLetter(i int) string {
	if i < 23 { // shortcut: 23 lettere, oltre si passa al prefisso I; se servono molti intenti, chiavi numeriche
		return string(rune('A' + i))
	}
	return "I" + strconv.Itoa(i+1)
}
