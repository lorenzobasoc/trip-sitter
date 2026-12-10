package web

import "trip-sitter/internal/review"

// Card è una delle quattro card della barra dei passi (01 TEST … 04 RECAP).
type Card struct {
	N      int
	Title  string
	State  string // ok | review | wait | none | fail
	Big    string
	Href   string // vuoto: card disabilitata
	Active bool
}

// Label è l'etichetta dello stato con il glifo: mai solo colore.
func (c Card) Label() string { return stateLabels[c.State] }

var stateLabels = map[string]string{
	"ok":     "✓ OK",
	"review": "! TO REVIEW",
	"wait":   "… WAITING",
	"none":   "— NOTHING TO REVIEW",
	"fail":   "✗ ERROR",
}

// Action è un bottone del titolo; senza Href è un bottone, non un link.
type Action struct{ Label, Href string }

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

// sidesOf dice quali lati hanno modifiche.
func sidesOf(r *review.Round) (be, fe bool) { return r.Area.BE, r.Area.FE }

// cards restituisce sempre quattro card; active è il numero (1-4) della pagina corrente.
// Segnaposto: stati e conteggi veri arrivano con il Task 2.
func cards(r *review.Round, active int) []Card {
	be, fe := sidesOf(r)
	cs := []Card{
		{N: 1, Title: "TEST", State: "wait", Big: "—", Href: "/tests"},
		{N: 2, Title: "BACKEND", State: "review", Big: "? changes", Href: "/backend"},
		{N: 3, Title: "FRONTEND", State: "review", Big: "? changes", Href: "/frontend"},
		{N: 4, Title: "RECAP", State: "wait", Big: "decide", Href: "/recap"},
	}
	if !be {
		cs[1] = Card{N: 2, Title: "BACKEND", State: "none", Big: "0 changes"}
	}
	if !fe {
		cs[2] = Card{N: 3, Title: "FRONTEND", State: "none", Big: "0 changes"}
	}
	for i := range cs {
		cs[i].Active = cs[i].N == active
	}
	return cs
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
