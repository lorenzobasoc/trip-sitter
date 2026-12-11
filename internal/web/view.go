package web

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	"trip-sitter/internal/feedback"
	"trip-sitter/internal/intent"
	"trip-sitter/internal/model"
	"trip-sitter/internal/review"
	"trip-sitter/internal/workspace"
)

// entry è una voce della guida: una differenza, una segnalazione, un hunk non dichiarato o un endpoint non testato.
type entry struct {
	Key      string // chiave sulla guida: lettera del gruppo + posizione, "A1"
	Kind     string // "change" | "finding" | "undeclared" | "untested"
	State    string // "open" | "approved" | "unverified"
	Blocking bool
	Ref      string   // target del commento: Key della change | ID della finding | "file:start-end"
	Approval string   // chiave in ApprovedRefs (hunk, segnalazione, endpoint non testato); "" per le change
	Also     []string // lettere degli altri intenti (solo change)
	Via      string   // solo finding: Key della voce change che la conferma, se è in pagina
	Change   *changeView
	Finding  *findingView
	Hunk     *intent.Hunk // hunk dell'intento (Kind "hunk") o non dichiarato (Kind "undeclared")
	Endpoint string       // solo untested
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

// valueLines mostra i valori di calls e queries una voce per riga; se il JSON non si legge, resta com'è.
func valueLines(kind, v string) string {
	switch kind {
	case "calls":
		var cs []model.Call
		if json.Unmarshal([]byte(v), &cs) == nil && len(cs) > 0 {
			lines := make([]string, len(cs))
			for i, c := range cs {
				esito := strconv.Itoa(c.Status)
				if c.Status == 0 {
					esito = "no response"
				}
				lines[i] = c.Method + " " + c.URL + " · " + esito
			}
			return strings.Join(lines, "\n")
		}
		// calls può anche essere una lista di stringhe: stessa resa di queries.
		fallthrough
	case "queries":
		var qs []string
		if json.Unmarshal([]byte(v), &qs) == nil && len(qs) > 0 {
			return strings.Join(qs, "\n")
		}
	}
	return v
}

// buildGroups mette ogni voce nel gruppo dell'intento che la rivendica; gli intenti restano anche se vuoti.
// open sono i commenti aperti: una segnalazione commentata resta aperta.
func buildGroups(r *review.Round, changes []changeView, findings []findingView, b review.Blockers, open []feedback.Comment) []group {
	n := len(r.Intents)
	gs := make([]group, n+2) // gli intenti, poi X e Y
	pos := map[string]int{}  // ID intento → indice in gs
	for i := range r.Intents {
		in := &r.Intents[i]
		pos[in.ID] = i
		gs[i] = group{Letter: intentLetter(i), Title: in.Title, Note: in.Rationale, Intent: in, Hunks: r.ByIntent[in.ID]}
	}
	x, y := n, n+1
	gs[x] = group{Letter: "X", Title: "Undeclared changes", Note: "Changed lines no change declares, and the differences they cause."}
	gs[y] = group{Letter: "Y", Title: "Not linked to a change", Note: "These requests ran no changed line."}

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
	for i := range r.Undeclared {
		h := &r.Undeclared[i]
		key := review.HunkKey(*h)
		st, blocking := "open", true
		if slices.Contains(r.ApprovedRefs, key) {
			st, blocking = "approved", false
		}
		gs[x].Entries = append(gs[x].Entries, entry{Kind: "undeclared", State: st, Blocking: blocking, Ref: review.HunkRef(*h), Approval: key, Hunk: h})
	}
	for i := range findings {
		f := &findings[i]
		key := review.FindingKey(f.Finding)
		held := commented(entry{Kind: "finding", Ref: f.ID}, open)
		g := slices.IndexFunc(gs[:n], func(gr group) bool { return covers(gr.Hunks, f.File, f.Line) })
		if g < 0 && covers(r.Undeclared, f.File, f.Line) {
			g = x
		}
		// Riga fuori dagli hunk ma nello stesso file: va all'intento che tocca il file, altrimenti a X.
		if g < 0 {
			g = slices.IndexFunc(gs[:n], func(gr group) bool { return inFile(gr.Hunks, f.File) })
		}
		if g < 0 && inFile(r.Undeclared, f.File) {
			g = x
		}
		if g < 0 {
			g = y
		}
		st := "open"
		switch {
		case held: // un commento aperto la tiene aperta
		case slices.Contains(r.ApprovedRefs, key): // approvata da sola: la change che la prova non basta
			st = "approved"
		case f.Status == "unverified":
			st = "unverified"
		}
		blocking := slices.Contains(b.Findings, f.ID) || held
		gs[g].Entries = append(gs[g].Entries, entry{Kind: "finding", State: st, Blocking: blocking, Ref: f.ID, Approval: key, Finding: f})
	}
	for _, u := range r.Untested {
		key := review.UntestedKey(r.N, u)
		st, blocking := "open", true
		if slices.Contains(r.ApprovedRefs, key) {
			st, blocking = "approved", false
		}
		gs[y].Entries = append(gs[y].Entries, entry{Kind: "untested", State: st, Blocking: blocking, Ref: u, Approval: key, Endpoint: u})
	}
	// Gli hunk dell'intento sono voci da approvare: un gruppo con solo hunk e nessuna differenza resta aperto.
	for i := range r.Intents {
		for j := range gs[i].Hunks {
			h := &gs[i].Hunks[j]
			key := review.HunkKey(*h)
			st := "open"
			if slices.Contains(r.ApprovedRefs, key) {
				st = "approved"
			}
			gs[i].Entries = append(gs[i].Entries, entry{Kind: "hunk", State: st, Ref: review.HunkRef(*h), Approval: key, Hunk: h})
		}
	}

	for i := range gs { // un'approvazione precedente non vale finché c'è un commento aperto che la tiene
		for j := range gs[i].Entries {
			if e := &gs[i].Entries[j]; e.State == "approved" && held(r, gs[i], *e, open) {
				e.State = "open"
			}
		}
	}
	for i := range gs {
		for j := range gs[i].Entries {
			gs[i].Entries[j].Key = gs[i].Letter + strconv.Itoa(j+1)
		}
	}
	byRef := map[string]string{} // Key della change → chiave della sua voce
	for _, g := range gs {
		for _, e := range g.Entries {
			if e.Kind == "change" {
				byRef[e.Ref] = e.Key
			}
		}
	}
	for i := range gs {
		for j := range gs[i].Entries {
			e := &gs[i].Entries[j]
			if e.Kind != "finding" {
				continue
			}
			for _, k := range e.Finding.ConfirmedBy {
				if v, ok := byRef[k]; ok {
					e.Via = v
					break
				}
			}
		}
	}
	// X e Y compaiono solo se hanno voci; X resta anche vuoto se ci sono import ignorati da dichiarare.
	return slices.DeleteFunc(gs, func(g group) bool {
		return g.Intent == nil && len(g.Entries) == 0 && (g.Letter != "X" || r.IgnoredImports == 0)
	})
}

// commented dice se una voce ha un commento aperto: il suo, o un commento di riga dentro il suo hunk.
func commented(e entry, open []feedback.Comment) bool {
	for _, c := range open {
		if c.Target.Kind == "lines" {
			if e.Hunk != nil && linesIn(c.Target.Ref, *e.Hunk) {
				return true
			}
			continue
		}
		if c.Target.Kind == e.Kind && c.Target.Ref == e.Ref {
			return true
		}
	}
	return false
}

// held dice se un commento aperto trattiene la voce: non si approva e si mostra aperta, anche se era approvata.
// Un commento d'intento, o un commento su un elemento con quell'intento, tiene tutto il gruppo. Un hunk trattenuto
// (hunkHeld) tiene anche le differenze del gruppo.
func held(r *review.Round, g group, e entry, open []feedback.Comment) bool {
	if g.Intent != nil && slices.ContainsFunc(open, func(c feedback.Comment) bool {
		id, _ := c.Evidence["intent_id"].(string)
		return c.Target.Kind == "intent" && c.Target.Ref == g.Intent.ID || c.Target.Kind == "element" && id == g.Intent.ID
	}) {
		return true
	}
	if commented(e, open) {
		return true
	}
	if e.Hunk != nil && hunkHeld(r, e, open) {
		return true
	}
	return e.Kind == "change" && slices.ContainsFunc(g.Entries, func(h entry) bool {
		return h.Hunk != nil && hunkHeld(r, h, open)
	})
}

// hunkHeld dice se un commento aperto tiene l'hunk: un commento di riga che ci cade dentro, un commento sull'hunk
// non dichiarato, o un commento su un elemento senza intento di un componente che tocca il file dell'hunk.
func hunkHeld(r *review.Round, h entry, open []feedback.Comment) bool {
	for _, c := range open {
		switch c.Target.Kind {
		case "lines":
			if linesIn(c.Target.Ref, *h.Hunk) {
				return true
			}
		case "undeclared":
			if c.Target.Ref == review.HunkRef(*h.Hunk) {
				return true
			}
		case "element":
			_, byIntent := c.Evidence["intent_id"]
			if !byIntent && componentTouches(r, c, h.Hunk.File) {
				return true
			}
		}
	}
	return false
}

// componentTouches dice se il componente di un commento su un elemento tocca il file, direttamente o come file da cui dipende.
func componentTouches(r *review.Round, c feedback.Comment, file string) bool {
	name, _ := c.Evidence["component"].(string)
	return slices.ContainsFunc(r.Affected, func(a workspace.Affected) bool {
		return a.Name == name && (a.File == file || a.Via != "" && a.Via == file)
	})
}

// linesIn dice se il riferimento di righe "file:start-end" sta dentro l'hunk.
func linesIn(ref string, h intent.Hunk) bool {
	file, start, end, ok := parseLinesRef(ref)
	return ok && file == h.File && start >= h.Start && end <= h.End
}

// covers: un hunk contiene la riga file:line (Start e End inclusi).
func covers(hs []intent.Hunk, file string, line int) bool {
	return slices.ContainsFunc(hs, func(h intent.Hunk) bool {
		return h.File == file && h.Start <= line && line <= h.End
	})
}

// inFile: un hunk sta nello stesso file, a qualsiasi riga.
func inFile(hs []intent.Hunk, file string) bool {
	return slices.ContainsFunc(hs, func(h intent.Hunk) bool { return h.File == file })
}

// intentLetter: A…W per i primi intenti in ordine di dichiarazione; oltre, I24, I25… (posizione 1-based).
func intentLetter(i int) string {
	if i < 23 { // shortcut: 23 lettere, oltre si passa al prefisso I; se servono molti intenti, chiavi numeriche
		return string(rune('A' + i))
	}
	return "I" + strconv.Itoa(i+1)
}

// changeViews prepara le righe della pagina: una per Key, con i dati della prima occorrenza.
func changeViews(r *review.Round) []changeView {
	var changes []changeView
	pos := map[string]int{} // Key → indice in changes: la stessa Key compare in più richieste, una riga sola
	for _, c := range r.Changes {
		if i, ok := pos[c.Key]; ok {
			cv := &changes[i]
			cv.Count++
			cv.Undeclared = cv.Undeclared || c.Undeclared
			for _, id := range c.Intents {
				if !slices.Contains(cv.Intents, id) {
					cv.Intents = append(cv.Intents, id)
				}
			}
			continue
		}
		pos[c.Key] = len(changes)
		changes = append(changes, changeView{Change: c, KindLabel: kindLabels[c.Kind], RelevanceLabel: relevanceLabels[c.Relevance], RelevanceClass: c.Relevance, Missed: slices.Contains(r.Missed, c.Key), Count: 1})
	}
	return changes
}

// findingViews prepara le segnalazioni del revisore per la pagina.
func findingViews(r *review.Round) []findingView {
	var out []findingView
	for _, f := range r.Findings {
		out = append(out, findingView{Finding: f, SeverityLabel: relevanceLabels[f.Severity], StatusLabel: statusLabels[f.Status]})
	}
	return out
}

// pageGroups sono i gruppi della pagina (intenti, X, Y) con le loro voci.
func pageGroups(r *review.Round, open []feedback.Comment) []group {
	return buildGroups(r, changeViews(r), findingViews(r), review.Blocking(r), open)
}
