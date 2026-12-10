package web

import (
	"fmt"
	"slices"
	"strconv"

	"trip-sitter/internal/evidence"
	"trip-sitter/internal/feedback"
	"trip-sitter/internal/model"
	"trip-sitter/internal/review"
)

// Card è una delle quattro card della barra dei passi (01 TEST … 04 RECAP).
type Card struct {
	N      int
	Title  string
	State  string // ok | review | wait | none | fail
	Big    string
	Href   string // vuoto: card disabilitata
	Active bool
}

// Label è l'etichetta dello stato con il glifo: mai solo colore. La card del Recap pronta dice READY.
func (c Card) Label() string {
	if c.N == 4 && c.State == "ok" {
		return "✓ READY"
	}
	return stateLabels[c.State]
}

var stateLabels = map[string]string{
	"ok":     "✓ OK",
	"review": "! TO REVIEW",
	"wait":   "… WAITING",
	"none":   "— NOTHING TO REVIEW",
	"fail":   "✗ ERROR",
}

// Action è un bottone del titolo; senza Href è un bottone, non un link.
// Group e Next: il bottone approva il gruppo e poi va a Next.
type Action struct {
	Label, Href string
	Group, Next string
	Side        string // lato del gruppo: backend o frontend
}

// Tab è una scheda sotto il titolo.
type Tab struct {
	Label, Href string
	Active      bool
}

// Heading è il titolo di una pagina con azioni e schede.
type Heading struct {
	Title, Subtitle string
	Primary         Action
	Secondary       Action
	Tabs            []Tab
}

// sidesOf dice quali lati hanno voci: il lato di un'area è acceso anche se l'area non lo dice, così una voce è sempre
// raggiungibile. Lo smistamento per cartella sta in sideGroups.
func sidesOf(r *review.Round, gs []group) (be, fe bool) {
	return r.Area.BE || hasEntries(sideGroups(gs, r.FrontendDir, sideBackend)), r.Area.FE || hasEntries(sideGroups(gs, r.FrontendDir, sideFrontend))
}

// cards restituisce sempre quattro card; active è il numero (1-4) della pagina corrente.
// Legge i dati che approve modifica: il chiamante tiene s.mu.
func cards(r *review.Round, open []feedback.Comment, active int, fs feState) []Card {
	gs := pageGroups(r, open)
	cs := []Card{
		testCard(evidence.ParseTests(r.Commands)),
		backendCard(r, sideGroups(gs, r.FrontendDir, sideBackend)),
		frontendCard(r, sideGroups(gs, r.FrontendDir, sideFrontend), fs),
	}
	cs = append(cs, recapCard(cs))
	for i := range cs {
		cs[i].Active = cs[i].N == active
	}
	return cs
}

// testCard: fail se un tool fallisce, review se non ne gira nessuno o uno non dà un riepilogo, altrimenti ok.
func testCard(runs []evidence.TestRun) Card {
	c := Card{N: 1, Title: "TEST", Href: "/tests"}
	var passed, failed int
	var failing, unknown bool
	for _, r := range runs {
		switch r.State {
		case "fail":
			failing = true
		case "unknown":
			unknown = true
		}
		passed += r.Passed
		failed += r.Failed
	}
	switch {
	case failing && failed > 0:
		c.State, c.Big = "fail", fmt.Sprintf("%d failed", failed)
	case failing:
		c.State, c.Big = "fail", "failed"
	case unknown || len(runs) == 0:
		c.State, c.Big = "review", "no tests"
	case passed+failed > 0:
		c.State, c.Big = "ok", fmt.Sprintf("%d/%d", passed, passed+failed)
	default:
		c.State, c.Big = "ok", "passed"
	}
	return c
}

// backendCard: fail se il lato after non risponde o ha uno status ≥ 500 non approvato; none se nessun gruppo ha voci;
// review se restano gruppi aperti. gs sono i gruppi del backend.
func backendCard(r *review.Round, gs []group) Card {
	if !r.Area.BE && !hasEntries(gs) {
		return Card{N: 2, Title: "BACKEND", State: "none", Big: "0 changes"}
	}
	c := Card{N: 2, Title: "BACKEND", Href: "/backend"}
	n := openGroups(gs)
	switch {
	case headDown(r):
		c.State, c.Big = "fail", "after down"
	case newServerError(r):
		c.State, c.Big = "fail", "after 5xx"
	case !hasEntries(gs):
		c.State, c.Big = "none", "0 changes"
	case n > 0:
		c.State, c.Big = "review", counted(n, "change")
	default:
		c.State, c.Big = "ok", "approved"
	}
	return c
}

// hasEntries: almeno un gruppo ha una voce, approvata o no.
func hasEntries(gs []group) bool {
	return slices.ContainsFunc(gs, func(g group) bool { return len(g.Entries) > 0 })
}

// frontendCard: fail se ci sono componenti toccati e nessuna anteprima parte; review se restano gruppi aperti,
// un componente senza scenari o un confronto da fare; none senza voci né componenti. gs sono i gruppi del frontend.
func frontendCard(r *review.Round, gs []group, fs feState) Card {
	if !r.Area.FE && !hasEntries(gs) {
		return Card{N: 3, Title: "FRONTEND", State: "none", Big: "0 changes"}
	}
	c := Card{N: 3, Title: "FRONTEND", Href: "/frontend"}
	n := frontendCount(r, gs, fs)
	noScenarios, pending := false, false
	for _, a := range r.Affected {
		noScenarios = noScenarios || fs.NoScenarios[a.Name]
		pending = pending || !a.New && componentState(a, fs.Visual[a.Name], len(fs.Scenarios[a.Name])) == "pending" && !fs.NoScenarios[a.Name]
	}
	switch {
	case len(r.Components) > 0 && !fs.Previews:
		c.State, c.Big = "fail", "no preview"
	case n > 0:
		c.State, c.Big = "review", counted(n, "change")
	case noScenarios:
		c.State, c.Big = "review", "no scenarios"
	case pending:
		c.State, c.Big = "review", "to compare"
	case !hasEntries(gs):
		c.State, c.Big = "none", "0 changes"
	default:
		c.State, c.Big = "ok", "approved"
	}
	return c
}

// frontendCount è quanti cambi aspettano il frontend: i gruppi aperti, o, senza voci, i componenti nuovi o diversi.
// Card 03 e il titolo di Components usano questo stesso numero. Con voci approvate un componente diverso non blocca:
// non c'è un'azione per approvarlo a parte.
func frontendCount(r *review.Round, gs []group, fs feState) int {
	if n := openGroups(gs); n > 0 {
		return n
	}
	if hasEntries(gs) {
		return 0
	}
	n := 0
	for _, a := range r.Affected {
		if st := componentState(a, fs.Visual[a.Name], len(fs.Scenarios[a.Name])); st == "new" || st == "changed" {
			n++
		}
	}
	return n
}

// recapCard: ok se nelle card 01-03 non resta niente da vedere, altrimenti wait.
func recapCard(cs []Card) Card {
	c := Card{N: 4, Title: "RECAP", Href: "/recap", State: "ok", Big: "approve"}
	if slices.ContainsFunc(cs, func(x Card) bool { return x.State == "review" || x.State == "fail" }) {
		c.State, c.Big = "wait", "decide"
	}
	return c
}

// openGroups conta i gruppi con almeno una voce non approvata; il gruppo non dichiarato (X) è incluso.
func openGroups(gs []group) int {
	n := 0
	for _, g := range gs {
		if groupOpen(g) {
			n++
		}
	}
	return n
}

// groupOpen: il gruppo ha almeno una voce non approvata.
func groupOpen(g group) bool {
	return slices.ContainsFunc(g.Entries, func(e entry) bool { return e.State != "approved" })
}

// headDown: il lato after non risponde a nessuna richiesta (o non ha girato affatto).
func headDown(r *review.Round) bool {
	if len(r.Head) == 0 {
		return len(r.Requests) > 0
	}
	return !slices.ContainsFunc(r.Head, func(h model.Response) bool { return h.Status != 0 })
}

// newServerError: uno status passato a ≥ 500 dopo il before, non approvato.
func newServerError(r *review.Round) bool {
	return slices.ContainsFunc(r.Changes, func(c model.Change) bool {
		n, _ := strconv.Atoi(c.Head)
		return c.Kind == "status" && !c.Approved && c.Head != c.Base && n >= 500
	})
}

// counted scrive "1 change" o "3 changes".
func counted(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return fmt.Sprintf("%d %ss", n, word)
}

// nextAction è il bottone primario delle pagine segnaposto: la card abilitata dopo active.
func nextAction(cs []Card, active int) Action {
	for _, c := range cs[active:] {
		if c.Href != "" {
			return Action{Label: "NEXT · " + c.Title + " ▶", Href: c.Href}
		}
	}
	return Action{}
}
