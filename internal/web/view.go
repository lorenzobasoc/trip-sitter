package web

import (
	"cmp"
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	"trip-sitter/internal/diff"
	"trip-sitter/internal/feedback"
	"trip-sitter/internal/intent"
	"trip-sitter/internal/model"
	"trip-sitter/internal/review"
	"trip-sitter/internal/rules"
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
	Rules   []ruleView // regole proposte agganciate al margine del gruppo
}

// ruleView è una regola proposta e la voce change a cui sta nel margine.
type ruleView struct {
	rules.Rule
	Key string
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

// OpenCount: voci ancora aperte del gruppo, per la nav.
func (g group) OpenCount() int {
	n := 0
	for _, e := range g.Entries {
		if e.State == "open" {
			n++
		}
	}
	return n
}

// placeRules aggancia ogni regola al margine del gruppo della prima change (in ordine di round) con stesso endpoint e path;
// restituisce quelle senza una change da cui agganciarsi.
func placeRules(gs []group, changes []model.Change, rs []rules.Rule) []rules.Rule {
	var rest []rules.Rule
	for _, rule := range rs {
		if !placeRule(gs, changes, rule) {
			rest = append(rest, rule)
		}
	}
	return rest
}

func placeRule(gs []group, changes []model.Change, rule rules.Rule) bool {
	for _, c := range changes {
		if c.Endpoint != rule.Endpoint || diff.NormalizePath(c.Path) != rule.Path {
			continue
		}
		for i := range gs {
			for _, e := range gs[i].Entries {
				if e.Kind == "change" && e.Ref == c.Key {
					gs[i].Rules = append(gs[i].Rules, ruleView{Rule: rule, Key: e.Key})
					return true
				}
			}
		}
	}
	return false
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
		if g < 0 && covers(b.Undeclared, f.File, f.Line) {
			g = x
		}
		// Riga fuori dagli hunk ma nello stesso file: va all'intento che tocca il file, altrimenti a X.
		if g < 0 {
			g = slices.IndexFunc(gs[:n], func(gr group) bool { return inFile(gr.Hunks, f.File) })
		}
		if g < 0 && inFile(b.Undeclared, f.File) {
			g = x
		}
		if g < 0 {
			g = y
		}
		st := "open"
		switch {
		case held: // un commento aperto la tiene aperta, anche se la change che la prova è approvata
		case slices.Contains(r.ApprovedRefs, key), f.Status == "confirmed" && !slices.Contains(b.Findings, f.ID) && provedByApproved(changes, f.ConfirmedBy):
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

// provedByApproved dice se una change che prova la segnalazione è approvata: solo allora la segnalazione confermata si chiude.
func provedByApproved(changes []changeView, confirmedBy []string) bool {
	return slices.ContainsFunc(changes, func(c changeView) bool { return c.Approved && slices.Contains(confirmedBy, c.Key) })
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

// linesIn dice se il riferimento di righe "file:start-end" sta dentro l'hunk.
func linesIn(ref string, h intent.Hunk) bool {
	file, start, end, ok := parseLinesRef(ref)
	return ok && file == h.File && start >= h.Start && end <= h.End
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
