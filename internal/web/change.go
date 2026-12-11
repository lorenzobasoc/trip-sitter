package web

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"trip-sitter/internal/feedback"
	"trip-sitter/internal/review"
)

// changePage è il corpo della pagina Backend › Changes: il gruppo aperto, gli altri gruppi chiusi sotto.
type changePage struct {
	Empty      bool // nessun gruppo: nessuna modifica nel round
	Pos, Total int  // "Change Pos of Total"
	Letter     string
	Title      string
	Note       string
	Intent     string     // ID dell'intento ("" per X e Y): target di COMMENT THIS CHANGE
	Notes      []noteView // commenti sull'intento
	Hunks      []hunkView
	Behavior   []behaviorView
	Problems   []problemView
	Untested   []untestedView
	State      string     // "to review: not approved yet" | "approved"
	Next       string     // pagina della modifica successiva con voci aperte, o il Recap
	Others     []otherRow // gli altri gruppi, chiusi
	Side       string     // lato della pagina: backend o frontend
	Components []compView // frontend: i componenti di questa modifica, con il loro stato
	Preview    *compView  // frontend: il componente il cui prima/dopo è aperto in linea
}

// hunkView è un hunk con le righe numerate e i commenti sulle sue righe.
type hunkView struct {
	File       string
	Start, End int
	Approved   bool
	Lines      []lineView
	Notes      []noteView // commenti sull'hunk intero o su un intervallo che non finisce su una riga +
	Kind, Ref  string     // solo hunk non dichiarato: il target del suo commento ("" niente bottone)
}

type lineView struct {
	codeLine
	Commented bool // la riga sta dentro un intervallo commentato
	Notes     []noteView
}

// noteView è un commento scritto: etichetta ("CHANGE", "PROBLEM", "LINES 36-37") e testo.
type noteView struct{ Label, Text string }

type behaviorView struct {
	Name, Relevance, Before, After string
	Approved                       bool
	Missed                         bool // il revisore non cita questa change
	Notes                          []noteView
	Kind, Ref                      string // target del commento su questa change
}

type untestedView struct {
	Endpoint string
	Approved bool
}

type problemView struct {
	Title, Text, Where string
	Approved           bool
	Notes              []noteView
	Kind, Ref          string // target del commento su questa segnalazione
}

// otherRow è un gruppo chiuso sotto la modifica corrente: un link alla sua pagina.
type otherRow struct{ Href, Letter, Title, Info string }

// changePageOf costruisce la pagina del lato side sul gruppo n (1-based, param); "" apre il primo con voci aperte.
// gs sono i gruppi del lato. Restituisce false se il numero non esiste.
func changePageOf(r *review.Round, side string, gs []group, open []feedback.Comment, param string) (*changePage, bool) {
	if len(gs) == 0 {
		return &changePage{Empty: true, Side: side}, true
	}
	cur := max(slices.IndexFunc(gs, groupOpen), 0)
	if param != "" {
		n, err := strconv.Atoi(param)
		if err != nil || n < 1 || n > len(gs) {
			return nil, false
		}
		cur = n - 1
	}
	g := gs[cur]
	p := &changePage{Pos: cur + 1, Total: len(gs), Letter: g.Letter, Title: g.Title, Note: g.Note, Next: nextChange(side, gs, cur), State: groupState(g), Side: side}
	if g.Intent != nil {
		p.Intent = g.Intent.ID
		p.Notes = notesFor(open, "intent", g.Intent.ID)
	}
	p.Hunks = hunksOf(g, open)
	for _, e := range g.Entries {
		switch e.Kind {
		case "change":
			p.Behavior = append(p.Behavior, behaviorOf(e, open))
		case "finding":
			p.Problems = append(p.Problems, problemOf(e, open))
		case "untested":
			p.Untested = append(p.Untested, untestedView{Endpoint: e.Endpoint, Approved: e.State == "approved"})
		}
	}
	for i, o := range gs {
		if i != cur {
			p.Others = append(p.Others, otherRow{Href: sideHref(side, i), Letter: o.Letter, Title: o.Title, Info: groupInfo(o, r.IgnoredImports)})
		}
	}
	return p, true
}

// nextChange: la modifica dopo cur del lato con voci aperte, altrimenti il Recap.
func nextChange(side string, gs []group, cur int) string {
	for i := cur + 1; i < len(gs); i++ {
		if groupOpen(gs[i]) {
			return sideHref(side, i)
		}
	}
	return "/recap"
}

// groupInfo è la riga chiusa di un gruppo: conteggi per tipo, poi lo stato.
func groupInfo(g group, ignored int) string {
	var changes, hunks, problems, untested int
	for _, e := range g.Entries {
		switch e.Kind {
		case "change":
			changes++
		case "undeclared", "hunk":
			hunks++
		case "finding":
			problems++
		case "untested":
			untested++
		}
	}
	var parts []string
	if changes > 0 {
		parts = append(parts, counted(changes, "difference"))
	}
	if hunks > 0 {
		parts = append(parts, counted(hunks, "hunk"))
	}
	if problems > 0 {
		parts = append(parts, counted(problems, "problem"))
	}
	if untested > 0 {
		parts = append(parts, counted(untested, "untested endpoint"))
	}
	if g.Letter == "X" && ignored > 0 {
		parts = append(parts, counted(ignored, "import hunk")+" ignored")
	}
	parts = append(parts, groupShort(g))
	return strings.Join(parts, " · ")
}

// groupState è lo stato del gruppo nella pagina: senza voci non c'è niente da approvare.
func groupState(g group) string {
	switch {
	case len(g.Entries) == 0:
		return "nothing to review"
	case groupOpen(g):
		return "to review: not approved yet"
	}
	return "approved"
}

// groupShort è lo stato del gruppo nella riga chiusa.
func groupShort(g group) string {
	switch {
	case len(g.Entries) == 0:
		return "nothing to review"
	case groupOpen(g):
		return "to review"
	}
	return "approved"
}

// hunksOf raccoglie gli hunk del gruppo (quelli dell'intento e i non dichiarati) con i commenti sulle righe.
func hunksOf(g group, open []feedback.Comment) []hunkView {
	var out []hunkView
	for _, e := range g.Entries {
		if e.Hunk == nil || (e.Kind != "hunk" && e.Kind != "undeclared") {
			continue
		}
		h := *e.Hunk
		v := hunkView{File: h.File, Start: h.Start, End: h.End, Approved: e.State == "approved", Notes: notesFor(open, "undeclared", review.HunkRef(h))}
		if e.Kind == "undeclared" {
			v.Kind, v.Ref = "undeclared", review.HunkRef(h)
		}
		for _, l := range codeLines(h) {
			v.Lines = append(v.Lines, lineView{codeLine: l})
		}
		for _, c := range open {
			if c.Target.Kind != "lines" {
				continue
			}
			file, start, end, ok := parseLinesRef(c.Target.Ref)
			if !ok || file != h.File || start < h.Start || end > h.End {
				continue
			}
			for k := range v.Lines {
				if l := &v.Lines[k]; l.Mark == "+" && l.N >= start && l.N <= end {
					l.Commented = true
				}
			}
			note := noteView{Label: fmt.Sprintf("LINES %d-%d", start, end), Text: c.Text}
			if i := slices.IndexFunc(v.Lines, func(l lineView) bool { return l.Mark == "+" && l.N == end }); i >= 0 {
				v.Lines[i].Notes = append(v.Lines[i].Notes, note)
			} else {
				v.Notes = append(v.Notes, note)
			}
		}
		out = append(out, v)
	}
	return out
}

func behaviorOf(e entry, open []feedback.Comment) behaviorView {
	c := e.Change
	name := c.Endpoint
	if c.Path != "" {
		name += " · " + strings.TrimPrefix(c.Path, "/")
	}
	return behaviorView{
		Name:      name,
		Relevance: c.RelevanceLabel,
		Before:    valueLines(c.Kind, c.Base),
		After:     valueLines(c.Kind, c.Head),
		Approved:  e.State == "approved",
		Missed:    c.Missed,
		Notes:     notesFor(open, "change", e.Ref),
		Kind:      "change",
		Ref:       e.Ref,
	}
}

func problemOf(e entry, open []feedback.Comment) problemView {
	f := e.Finding
	return problemView{
		Title:    "AI REVIEWER · " + strings.ToUpper(f.StatusLabel),
		Text:     f.Text,
		Where:    fmt.Sprintf("%s:%d · %s", f.File, f.Line, f.SeverityLabel),
		Approved: e.State == "approved",
		Notes:    notesFor(open, "finding", e.Ref),
		Kind:     "finding",
		Ref:      e.Ref,
	}
}

// notesFor dà i commenti aperti con target kind e ref dati.
func notesFor(open []feedback.Comment, kind, ref string) []noteView {
	var out []noteView
	for _, c := range open {
		if c.Target.Kind == kind && c.Target.Ref == ref {
			label := "CHANGE"
			if kind == "finding" {
				label = "PROBLEM"
			}
			out = append(out, noteView{Label: label, Text: c.Text})
		}
	}
	return out
}
