package web

import (
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"trip-sitter/internal/evidence"
	"trip-sitter/internal/feedback"
	"trip-sitter/internal/review"
	"trip-sitter/internal/rules"
)

// recapData è il corpo della pagina Recap: l'unica decisione del round.
type recapData struct {
	Round         int
	Verdict       verdictView
	VerdictLine   string // commenti da inviare, poi le ragioni del verdetto
	Backend       []commentRow
	Frontend      []commentRow
	ReviewerError string       // il revisore non ha risposto: il giro va avanti, ma senza le sue segnalazioni
	Rules         []rules.Rule // regole proposte: ACCEPT o NOT NOW
	Unseen        unseenCount
	Payload       string     // feedback.Format dei commenti aperti: quello che riceve l'agente
	CanApprove    bool       // nessun commento aperto: la decisione è APPROVE ROUND
	Open          int        // commenti aperti: il conteggio di SEND BACK TO AGENT
	KeepHref      string     // KEEP REVIEWING e SHOW: la prima pagina con modifiche
	UndoSeconds   int        // finestra di annullamento, per il toast
	Chips         []sideChip // senza commenti: lo stato dei lati nel riquadro
	AllReviewed   bool       // senza commenti: tutte le card sono ok e nessun revisore in errore, altrimenti NOT ALL REVIEWED
	Summary       string     // senza commenti: "7 differences approved by you · 42/42 tests"
	HasBackend    bool       // il lato ha modifiche: la sua riga vuota dice "no comments", non "no changes"
	HasFrontend   bool
	Pending       bool   // approvazione in attesa della fine della finestra: il toast dell'UNDO riparte da UndoLeft
	UndoLeft      int    // secondi che restano per annullare
	Failure       string // ultimo errore di consegna: la pagina lo mostra con RETRY
}

// sideChip è un lato nel riquadro ALL GOOD: Done quando ha modifiche e sono tutte approvate,
// Changed quando ne ha ma non ancora tutte approvate, nessuno dei due se non ha modifiche.
type sideChip struct {
	Label         string
	Done, Changed bool
}

// sideChipOf è il riquadro di un lato: Done se ha voci e sono tutte approvate, Changed se ne ha ancora da approvare.
func sideChipOf(label string, gs []group) sideChip {
	entries, unapproved := 0, 0
	for _, g := range gs {
		for _, e := range g.Entries {
			entries++
			if e.State != "approved" {
				unapproved++
			}
		}
	}
	return sideChip{Label: label, Done: entries > 0 && unapproved == 0, Changed: unapproved > 0}
}

// commentRow è un commento nel Recap: dove è scritto, cosa dice, e la pagina dove tornare.
type commentRow struct{ ID, Where, Text, Href, Detail string }

// unseenCount sono le voci aperte che l'utente non ha ancora guardato: Changes sono le differenze, Code i pezzi di codice,
// Findings i problemi.
type unseenCount struct{ Changes, Code, Findings int }

// recap è la pagina Recap: commenti per lato, verdetto provvisorio, regole proposte e la decisione.
func (s *server) recap(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	open, err := feedback.Open(s.stateDir)
	if err != nil {
		s.mu.Unlock()
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	rd := recapOf(s.r, open, s.undoWindow, s.frontendState())
	rd.Failure = s.failed
	if s.pending != nil {
		rd.Pending = true
		rd.UndoLeft = max(0, int(time.Until(s.pending.until)/time.Second))
	}
	s.mu.Unlock()
	s.page(w, "Recap", 4, Heading{}, pageBody{Recap: rd})
}

// recapOf costruisce il Recap dai commenti aperti; il chiamante tiene s.mu.
func recapOf(r *review.Round, open []feedback.Comment, undo time.Duration, fs feState) *recapData {
	gs := pageGroups(r, open)
	be, fe := sidesOf(r, gs)
	d := &recapData{
		Round:         r.N,
		Verdict:       verdictOf(r),
		ReviewerError: r.ReviewerError,
		Rules:         r.SuggestedRules,
		Unseen:        unseenOf(r, gs, open),
		Payload:       feedback.Format(open),
		CanApprove:    len(open) == 0,
		Open:          len(open),
		KeepHref:      keepHref(be),
		UndoSeconds:   int(undo / time.Second),
	}
	d.VerdictLine = verdictLine(d.Verdict, len(open))
	d.HasBackend, d.HasFrontend = be, fe
	d.Chips = []sideChip{
		sideChipOf("BACKEND", sideGroups(gs, r.FrontendDir, sideBackend)),
		sideChipOf("FRONTEND", sideGroups(gs, r.FrontendDir, sideFrontend)),
	}
	d.AllReviewed = recapCard(cards(r, open, 4, fs)).State == "ok" && r.ReviewerError == ""
	d.Summary = summaryOf(r, gs)
	for _, c := range open {
		row := commentRow{ID: c.ID, Where: whereOf(r, c), Text: c.Text, Href: commentHref(r, gs, c)}
		if parts := strings.SplitN(c.Target.Ref, "|", 4); c.Target.Kind == "element" && len(parts) == 4 {
			row.Detail = parts[3]
		}
		if c.Target.Kind == "element" || strings.HasPrefix(row.Href, "/frontend") {
			d.Frontend = append(d.Frontend, row)
		} else {
			d.Backend = append(d.Backend, row)
		}
	}
	return d
}

// summaryOf: "7 differences approved by you · 42/42 tests"; una parte senza dati non c'è.
func summaryOf(r *review.Round, gs []group) string {
	var parts []string
	approved := 0
	for _, g := range gs {
		for _, e := range g.Entries {
			if e.Kind == "change" && e.State == "approved" {
				approved++
			}
		}
	}
	if approved > 0 {
		parts = append(parts, counted(approved, "difference")+" approved by you")
	}
	passed, total := 0, 0
	for _, t := range evidence.ParseTests(r.Commands) {
		passed += t.Passed
		total += t.Passed + t.Failed
	}
	if total > 0 {
		parts = append(parts, fmt.Sprintf("%d/%d tests", passed, total))
	}
	return strings.Join(parts, " · ")
}

func verdictOf(r *review.Round) verdictView {
	v := review.ComputeVerdict(r)
	st := verdictStyles[v.Level]
	return verdictView{Verdict: v, Label: st.Label, Class: st.Class}
}

// verdictLine: "2 comments to send · 1 untested endpoint"; senza nulla da dire, "no open differences".
func verdictLine(v verdictView, open int) string {
	var parts []string
	if open > 0 {
		parts = append(parts, counted(open, "comment")+" to send")
	}
	parts = append(parts, v.Reasons...)
	if len(parts) == 0 {
		return "no open differences"
	}
	return strings.Join(parts, " · ")
}

// keepHref è la prima pagina con modifiche: backend prima, come la root.
func keepHref(be bool) string {
	if be {
		return "/backend"
	}
	return "/frontend"
}

// whereOf dice dove è scritto il commento: endpoint, intento, file:riga, componente · selettore, o il riferimento.
func whereOf(r *review.Round, c feedback.Comment) string {
	ref := c.Target.Ref
	switch c.Target.Kind {
	case "change":
		for _, ch := range r.Changes {
			if ch.Key == ref {
				return ch.Endpoint
			}
		}
	case "intent":
		for i, in := range r.Intents {
			if in.ID == ref {
				return intentLetter(i) + " · " + in.Title
			}
		}
	case "finding":
		for _, f := range r.Findings {
			if f.ID == ref {
				return fmt.Sprintf("%s:%d", f.File, f.Line)
			}
		}
	case "element":
		if parts := strings.SplitN(ref, "|", 4); len(parts) == 4 {
			return elementLabel(parts[0], parts[2], parts[3], c.Evidence)
		}
	}
	return ref
}

var (
	tagName = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9-]*`)
	htmlTag = regexp.MustCompile(`<[^>]*>`)
)

// elementLabel è il titolo di un commento su elemento: "Cart · button "Pay now"". Il tag è quello dell'ultimo pezzo del
// selettore; il testo è quello visibile dell'elemento sul lato commentato, se c'è.
func elementLabel(component, side, selector string, ev map[string]any) string {
	tag := "element"
	if f := strings.Fields(selector); len(f) > 0 {
		if t := tagName.FindString(f[len(f)-1]); t != "" {
			tag = t
		}
	}
	label := component + " · " + tag
	if html, _ := ev[side+"_html"].(string); strings.HasPrefix(html, "<") {
		text := strings.Join(strings.Fields(htmlTag.ReplaceAllString(html, " ")), " ")
		if r := []rune(text); len(r) > 40 {
			text = string(r[:40]) + "…"
		}
		if text != "" {
			label += ` "` + text + `"`
		}
	}
	return label
}

// commentHref è la pagina dove il commento è stato scritto: la modifica del suo lato, o la pagina del componente.
func commentHref(r *review.Round, gs []group, c feedback.Comment) string {
	sides := []string{sideBackend, sideFrontend}
	if c.Target.Kind == "element" {
		if parts := strings.SplitN(c.Target.Ref, "|", 3); len(parts) >= 2 {
			return "/fe/" + url.PathEscape(parts[0]) + "?scenario=" + url.QueryEscape(parts[1])
		}
		return "/frontend"
	}
	if c.Target.Kind == "intent" {
		for _, side := range sides {
			for i, g := range sideGroups(gs, r.FrontendDir, side) {
				if g.Intent != nil && g.Intent.ID == c.Target.Ref {
					return sideHref(side, i)
				}
			}
		}
	}
	for _, side := range sides {
		for i, g := range sideGroups(gs, r.FrontendDir, side) {
			for _, e := range g.Entries {
				if commented(e, []feedback.Comment{c}) {
					return sideHref(side, i)
				}
			}
		}
	}
	return "/backend"
}

// unseenOf conta le voci aperte che non hanno un commento: le segnalazioni a parte, gli hunk sono pezzi di codice,
// il resto sono differenze. Una voce commentata è già stata guardata.
func unseenOf(r *review.Round, gs []group, open []feedback.Comment) unseenCount {
	var u unseenCount
	for _, g := range gs {
		for _, e := range g.Entries {
			switch {
			case e.State == "approved" || held(r, g, e, open):
			case e.Kind == "finding":
				u.Findings++
			case e.Kind == "hunk" || e.Kind == "undeclared":
				u.Code++
			default:
				u.Changes++
			}
		}
	}
	return u
}

// openEntries elenca le voci aperte di tutti i gruppi: le Key delle change e le ref delle altre.
func openEntries(gs []group) (keys, refs []string) {
	for _, g := range gs {
		for _, e := range g.Entries {
			if e.State == "approved" {
				continue
			}
			if e.Kind == "change" {
				keys = append(keys, e.Ref)
			} else {
				refs = append(refs, e.Approval)
			}
		}
	}
	return keys, refs
}

// unseenText: "5 differences and 1 problem", "" se non c'è niente da guardare.
func unseenText(u unseenCount) string {
	var parts []string
	if u.Changes > 0 {
		parts = append(parts, counted(u.Changes, "difference"))
	}
	if u.Code > 0 {
		parts = append(parts, counted(u.Code, "code block"))
	}
	if u.Findings > 0 {
		parts = append(parts, counted(u.Findings, "problem"))
	}
	if len(parts) == 0 {
		return ""
	}
	if len(parts) == 1 {
		return parts[0]
	}
	return strings.Join(parts[:len(parts)-1], ", ") + " and " + parts[len(parts)-1]
}
