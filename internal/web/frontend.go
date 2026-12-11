package web

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"trip-sitter/internal/feedback"
	"trip-sitter/internal/preview"
	"trip-sitter/internal/review"
	"trip-sitter/internal/workspace"
)

// I due lati della review: un hunk o una segnalazione sotto Round.FrontendDir è frontend, il resto è backend.
const (
	sideBackend  = "backend"
	sideFrontend = "frontend"
)

// feState è lo stato del frontend che le card e il Recap leggono: anteprime partite, confronto prima/dopo e scenari.
type feState struct {
	Previews    bool                       // almeno un'anteprima è partita
	Visual      map[string]map[string]bool // componente → scenario → identico (da POST /api/visual)
	Scenarios   map[string][]string        // componente → nomi degli scenari
	NoScenarios map[string]bool            // componente senza fixture
}

// frontendState legge lo stato del frontend; il chiamante tiene s.mu.
func (s *server) frontendState() feState {
	fs := feState{Previews: previewsUp(s.pv), Visual: s.visual, Scenarios: map[string][]string{}, NoScenarios: map[string]bool{}}
	for _, c := range s.r.Components {
		if scenarios, err := preview.LoadFixtures(s.stateDir, c); err == nil {
			fs.Scenarios[c] = slices.Sorted(maps.Keys(scenarios))
		}
		fs.NoScenarios[c] = !hasFixtures(s.stateDir, c)
	}
	return fs
}

// previewsUp dice se almeno un componente ha l'anteprima head viva: la sola base non fa un confronto.
func previewsUp(pv Previews) bool {
	for _, u := range pv {
		if u[1] != "" {
			return true
		}
	}
	return false
}

// hasFixtures dice se il componente ha almeno un fixtures/<componente>/*.json.
func hasFixtures(stateDir, component string) bool {
	entries, err := os.ReadDir(filepath.Join(stateDir, "fixtures", component))
	if err != nil {
		return false
	}
	return slices.ContainsFunc(entries, func(e os.DirEntry) bool { return filepath.Ext(e.Name()) == ".json" })
}

// isFrontendEntry dice se una voce sta nel lato frontend: un hunk o una segnalazione sotto dir.
func isFrontendEntry(e entry, dir string) bool {
	if dir == "" {
		return false
	}
	switch e.Kind {
	case "hunk", "undeclared":
		return strings.HasPrefix(e.Hunk.File, dir+"/")
	case "finding":
		return strings.HasPrefix(e.Finding.File, dir+"/")
	}
	return false
}

// sideGroups tiene in ogni gruppo le sole voci del lato. Un gruppo senza voci del lato sparisce; un gruppo che non ha
// voci affatto resta nel backend.
func sideGroups(gs []group, dir, side string) []group {
	var out []group
	for _, g := range gs {
		var mine []entry
		for _, e := range g.Entries {
			if isFrontendEntry(e, dir) == (side == sideFrontend) {
				mine = append(mine, e)
			}
		}
		// Un gruppo senza voci resta nel backend: è l'X che riporta gli import ignorati.
		if len(mine) == 0 && (side != sideBackend || len(g.Entries) > 0) {
			continue
		}
		g.Entries = mine
		out = append(out, g)
	}
	return out
}

// componentState dice come si presenta un componente: new (solo in head), changed (uno scenario diverso),
// same (identico in tutti i total scenari), pending (nessun confronto ancora, o solo una parte: "no change" non si dice
// finché non sono misurati tutti).
func componentState(a workspace.Affected, scenarios map[string]bool, total int) string {
	switch {
	case a.New:
		return "new"
	case a.Removed:
		return "removed"
	case len(scenarios) == 0:
		return "pending"
	}
	for _, same := range scenarios {
		if !same {
			return "changed"
		}
	}
	if len(scenarios) < total {
		return "pending"
	}
	return "same"
}

var componentLabels = map[string]string{
	"new":     "+ NEW",
	"removed": "− REMOVED",
	"changed": "! LOOKS DIFFERENT",
	"same":    "✓ SAME HTML",
	"pending": "… TO COMPARE",
}

// compView è un componente toccato come lo mostrano le pagine frontend.
type compView struct {
	Name, File, Via string
	State, Label    string
	Why, Count      string // due righe della card: come è toccato, quanti scenari differiscono
	Note            string // testo al posto del confronto: nessun scenario, anteprima ferma, nessun cambio visivo
	Scenarios       []string
	Scenario        string // scenario mostrato dal confronto in linea
	Selected        bool
	Href            string
	Embed           string // /fe/<nome>?embed=1…: il confronto in linea ("" se non c'è)
	Full            string // la stessa pagina senza embed: a tutta larghezza ("" se non c'è confronto)
}

// componentViews prepara i componenti toccati, nell'ordine di Affected; senza confronto in linea (Embed vuoto).
func componentViews(r *review.Round, fs feState, pv Previews) []compView {
	out := make([]compView, 0, len(r.Affected))
	for _, a := range r.Affected {
		scen := fs.Visual[a.Name]
		cv := compView{Name: a.Name, File: a.File, Via: a.Via, State: componentState(a, scen, len(fs.Scenarios[a.Name])), Scenarios: fs.Scenarios[a.Name]}
		cv.Label = componentLabels[cv.State]
		cv.Why = "edited directly"
		if a.Via != "" {
			cv.Why = "uses " + path.Base(a.Via) + " (edited)"
		}
		if a.New {
			cv.Why = "only exists after"
		}
		if a.Removed {
			cv.Why = "was removed"
		}
		diff := 0
		for _, same := range scen {
			if !same {
				diff++
			}
		}
		switch cv.State {
		case "changed":
			cv.Count = fmt.Sprintf("%d of %d scenarios differ", diff, len(scen))
		case "same":
			cv.Count = fmt.Sprintf("same HTML in %d %s", len(scen), plural(len(scen), "scenario"))
		}
		switch {
		case a.Removed: // head non l'ha più: niente anteprima né scenari da chiedere
			cv.Scenarios = nil
		case fs.NoScenarios[a.Name]:
			cv.Scenarios = nil
			cv.Note = "no scenarios: ask the agent to add fixtures"
			cv.Count = "no scenarios"
		case pv[a.Name][1] == "" || !a.New && pv[a.Name][0] == "":
			cv.Note = "preview not running"
		}
		if a.New && !fs.NoScenarios[a.Name] {
			cv.Count = fmt.Sprintf("%d %s · shown full width", len(cv.Scenarios), plural(len(cv.Scenarios), "scenario"))
		}
		out = append(out, cv)
	}
	return out
}

func plural(n int, word string) string {
	if n == 1 {
		return word
	}
	return word + "s"
}

// withEmbed mette nel componente il confronto in linea: /fe/<nome> con lo scenario scelto e, se c'è, la change.
func withEmbed(cv *compView, scenario, intent string) {
	if cv.Note != "" || len(cv.Scenarios) == 0 {
		return
	}
	cv.Scenario = scenario
	if !slices.Contains(cv.Scenarios, scenario) {
		cv.Scenario = cv.Scenarios[0]
	}
	q := url.Values{"embed": {"1"}, "scenario": {cv.Scenario}}
	if intent != "" {
		q.Set("intent", intent)
	}
	cv.Embed = "/fe/" + url.PathEscape(cv.Name) + "?" + q.Encode()
	delete(q, "embed")
	cv.Full = "/fe/" + url.PathEscape(cv.Name) + "?" + q.Encode()
}

// pick sceglie il componente mostrato: quello chiesto per nome, altrimenti il primo cambiato, altrimenti il primo.
func pick(cs []compView, name string) *compView {
	if len(cs) == 0 {
		return nil
	}
	i := slices.IndexFunc(cs, func(c compView) bool { return c.Name == name })
	if i < 0 {
		i = max(slices.IndexFunc(cs, func(c compView) bool { return c.State == "changed" }), 0)
	}
	return &cs[i]
}

// visualJob è un confronto ancora da fare: il browser carica base e head di component/scenario e manda il risultato.
type visualJob struct {
	Component string `json:"component"`
	Scenario  string `json:"scenario"`
	Base      string `json:"base"`
	Head      string `json:"head"`
}

// visualJobs elenca i confronti senza risultato per i componenti non nuovi che hanno entrambe le anteprime.
func visualJobs(r *review.Round, fs feState, pv Previews) []visualJob {
	var out []visualJob
	for _, a := range r.Affected {
		urls := pv[a.Name]
		if a.New || a.Removed || urls[0] == "" || urls[1] == "" || fs.NoScenarios[a.Name] {
			continue
		}
		for _, sc := range fs.Scenarios[a.Name] {
			if _, ok := fs.Visual[a.Name][sc]; ok {
				continue
			}
			q := "&scenario=" + url.QueryEscape(sc)
			out = append(out, visualJob{Component: a.Name, Scenario: sc, Base: urls[0] + q, Head: urls[1] + q})
		}
	}
	return out
}

// groupFiles sono i file degli hunk e delle segnalazioni del gruppo: a questi si legano i componenti.
func groupFiles(g group) []string {
	var files []string
	for _, e := range g.Entries {
		switch {
		case e.Hunk != nil:
			files = append(files, e.Hunk.File)
		case e.Finding != nil:
			files = append(files, e.Finding.File)
		}
	}
	return files
}

// groupComponents dà al gruppo i componenti che toccano i suoi file, o (solo al primo) quelli che non ne toccano nessuno.
func groupComponents(gs []group, i int, cs []compView) []compView {
	all := map[string]bool{}
	for _, g := range gs {
		for _, f := range groupFiles(g) {
			all[f] = true
		}
	}
	files := map[string]bool{}
	for _, f := range groupFiles(gs[i]) {
		files[f] = true
	}
	var out []compView
	for _, c := range cs {
		matched := files[c.File] || c.Via != "" && files[c.Via]
		unmatched := !all[c.File] && (c.Via == "" || !all[c.Via])
		if matched || i == 0 && unmatched {
			out = append(out, c)
		}
	}
	return out
}

// altHint è la riga di comando delle pagine frontend: come si commenta un elemento dell'anteprima.
const altHint = "Alt+click an element in the preview to comment on it"

// sideHref è la pagina di un lato con la modifica i (0-based).
func sideHref(side string, i int) string { return fmt.Sprintf("/%s?change=%d", side, i+1) }

// frontend è la pagina Frontend › Changes: i gruppi con voci frontend, con il confronto dei componenti in linea.
func (s *server) frontend(w http.ResponseWriter, req *http.Request) {
	s.mu.Lock()
	open, err := feedback.Open(s.stateDir)
	if err != nil {
		s.mu.Unlock()
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	all := pageGroups(s.r, open)
	if _, fe := sidesOf(s.r, all); !fe {
		s.mu.Unlock()
		http.NotFound(w, req)
		return
	}
	gs := sideGroups(all, s.r.FrontendDir, sideFrontend)
	cp, ok := changePageOf(s.r, sideFrontend, gs, open, req.URL.Query().Get("change"))
	if !ok {
		s.mu.Unlock()
		http.NotFound(w, req)
		return
	}
	fs := s.frontendState()
	cs := componentViews(s.r, fs, s.pv)
	var intent string
	if !cp.Empty {
		cur := cp.Pos - 1
		cp.Components = groupComponents(gs, cur, cs)
		if g := gs[cur]; g.Intent != nil {
			intent = g.Intent.ID
		}
		for i := range cp.Components {
			cp.Components[i].Href = fmt.Sprintf("%s&component=%s", sideHref(sideFrontend, cur), url.QueryEscape(cp.Components[i].Name))
		}
		if p := pick(cp.Components, req.URL.Query().Get("component")); p != nil {
			p.Selected = true
			cp.Preview = p
			withEmbed(p, req.URL.Query().Get("scenario"), intent)
		}
	}
	jobs := visualJobs(s.r, fs, s.pv)
	prompt := altHint
	if !cp.Empty {
		prompt = fmt.Sprintf("%s written · %s still to review · %s", counted(len(open), "comment"), counted(openGroups(gs), "change"), altHint)
	}
	s.mu.Unlock()
	head := Heading{Title: "Frontend", Tabs: []Tab{{Label: "Changes", Href: "/frontend", Active: true}, {Label: "Components", Href: "/frontend/components"}}}
	switch {
	case cp.Empty:
		head.Title = "Frontend"
		head.Primary = Action{Label: "NEXT · RECAP ▶", Href: "/recap"}
	default:
		head.Title = fmt.Sprintf("Change %d of %d · %s", cp.Pos, cp.Total, cp.Title)
		head.Subtitle = "See what changed, then approve it or write what needs fixing."
		head.Primary = Action{Label: "APPROVE AND NEXT ▶", Group: cp.Letter, Next: cp.Next, Side: sideFrontend}
		head.Secondary = Action{Label: "SKIP FOR NOW", Href: cp.Next}
	}
	s.page(w, "Frontend", 3, head, pageBody{Change: cp, Prompt: prompt, Visual: jobs})
}

// componentsPage è il corpo di Frontend › Components: una card per componente e il confronto di quello scelto.
type componentsPage struct {
	Cards    []compView
	Selected *compView
	Tabs     []scenarioTab
}

// scenarioTab è uno scenario del componente scelto: un link che cambia il confronto.
type scenarioTab struct {
	Name, Href string
	Active     bool
}

// frontendComponents è la pagina Frontend › Components.
func (s *server) frontendComponents(w http.ResponseWriter, req *http.Request) {
	s.mu.Lock()
	open, err := feedback.Open(s.stateDir)
	if err != nil {
		s.mu.Unlock()
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	all := pageGroups(s.r, open)
	if _, fe := sidesOf(s.r, all); !fe {
		s.mu.Unlock()
		http.NotFound(w, req)
		return
	}
	fs := s.frontendState()
	cs := componentViews(s.r, fs, s.pv)
	for i := range cs {
		cs[i].Href = "/frontend/components?component=" + url.QueryEscape(cs[i].Name)
	}
	cp := &componentsPage{Cards: cs}
	if sel := pick(cs, req.URL.Query().Get("component")); sel != nil {
		sel.Selected = true
		cp.Selected = sel
		withEmbed(sel, req.URL.Query().Get("scenario"), "")
		for _, sc := range sel.Scenarios {
			cp.Tabs = append(cp.Tabs, scenarioTab{Name: sc, Href: "/frontend/components?component=" + url.QueryEscape(sel.Name) + "&scenario=" + url.QueryEscape(sc), Active: sc == sel.Scenario})
		}
	}
	// Lo stesso numero della card 03, così titolo e card non dicono due cose diverse.
	fgs := sideGroups(all, s.r.FrontendDir, sideFrontend)
	n := frontendCount(s.r, fgs, fs)
	jobs := visualJobs(s.r, fs, s.pv)
	s.mu.Unlock()
	head := Heading{Title: "No frontend component to review", Subtitle: "Components the agent touched. Pick one to compare before and after.", Tabs: []Tab{{Label: "Changes", Href: "/frontend"}, {Label: "Components", Href: "/frontend/components", Active: true}}}
	if n > 0 {
		head.Title = "You have " + counted(n, "frontend change") + " to review"
	}
	// Un solo primary per pagina: con voci da rivedere porta alla prima, altrimenti al passo successivo.
	head.Primary = Action{Label: "NEXT · RECAP ▶", Href: "/recap"}
	if n > 0 && hasEntries(fgs) {
		head.Primary = Action{Label: "REVIEW THE FIRST ▶", Href: "/frontend"}
	}
	s.page(w, "Frontend", 3, head, pageBody{Components: cp, Visual: jobs, Prompt: altHint})
}

// postVisual registra il confronto di un componente e scenario (POST /api/visual).
func (s *server) postVisual(w http.ResponseWriter, req *http.Request) {
	var body struct {
		Component string `json:"component"`
		Scenario  string `json:"scenario"`
		Same      bool   `json:"same"`
	}
	if !decodeBody(w, req, &body) {
		return
	}
	if body.Scenario == "" {
		http.Error(w, "scenario is required", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !slices.ContainsFunc(s.r.Affected, func(a workspace.Affected) bool { return a.Name == body.Component }) {
		http.Error(w, "unknown component", http.StatusNotFound)
		return
	}
	// Solo gli scenari delle fixture contano: un nome inventato non può far passare un componente per confrontato.
	scenarios, err := preview.LoadFixtures(s.stateDir, body.Component)
	if _, ok := scenarios[body.Scenario]; err != nil || !ok || !hasFixtures(s.stateDir, body.Component) {
		http.Error(w, "unknown scenario", http.StatusBadRequest)
		return
	}
	if s.visual[body.Component] == nil {
		s.visual[body.Component] = map[string]bool{}
	}
	s.visual[body.Component][body.Scenario] = body.Same
	w.WriteHeader(http.StatusNoContent)
}

// getVisual restituisce il confronto registrato: componente → scenario → identico (GET /api/visual).
func (s *server) getVisual(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(s.visual)
}
