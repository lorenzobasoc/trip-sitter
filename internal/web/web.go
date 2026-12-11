// Package web serve la UI grezza della review e raccoglie approvazioni, commenti e decisione.
package web

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"maps"
	"mime"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"trip-sitter/internal/diff"
	"trip-sitter/internal/evidence"
	"trip-sitter/internal/feedback"
	"trip-sitter/internal/model"
	"trip-sitter/internal/preview"
	"trip-sitter/internal/review"
	"trip-sitter/internal/reviewer"
	"trip-sitter/internal/rules"
	"trip-sitter/internal/workspace"
)

// Previews: componente → [URL base, URL head] dell'anteprima.
type Previews map[string][2]string

//go:embed templates/fe.html templates/shell.html templates/page.html templates/change.html templates/recap.html templates/components.html templates/loading.html
var templatesFS embed.FS

//go:embed static
var staticFS embed.FS

var (
	feTmpl    = template.Must(template.ParseFS(templatesFS, "templates/fe.html"))
	shellTmpl = template.Must(template.New("shell").Funcs(template.FuncMap{"counted": counted, "unseenText": unseenText}).ParseFS(templatesFS, "templates/shell.html", "templates/page.html", "templates/change.html", "templates/recap.html", "templates/components.html")).Lookup("shell")
)

var errUnknownTarget = errors.New("unknown target")

var kindLabels = map[string]string{
	"removed":          "field removed",
	"added":            "field added",
	"changed":          "value changed",
	"status":           "status changed",
	"queries":          "queries changed",
	"calls":            "outbound calls changed",
	"reordered":        "same items, different order",
	"new-endpoint":     "new endpoint",
	"removed-endpoint": "endpoint removed",
}

var relevanceLabels = map[string]string{"high": "High", "medium": "Medium", "low": "Low"}

var statusLabels = map[string]string{"confirmed": "confirmed", "unverified": "unverified"}

type verdictStyle struct{ Label, Class string }

var verdictStyles = map[string]verdictStyle{
	"not_ready": {"Not ready", "verdict-not-ready"},
	"check":     {"Check", "verdict-check"},
	"ready":     {"Ready for PR", "verdict-ready"},
}

type server struct {
	stateDir string
	project  string // nome della cartella del progetto
	branch   string // ramo git del progetto; "" se non è un repository
	r        *review.Round
	pv       Previews
	decided  chan<- string
	// undoWindow: per quanto un "approved" si può annullare prima di essere consegnato all'agente.
	undoWindow time.Duration
	mu         sync.Mutex // protegge done, pending, failed e la scrittura della decisione
	done       bool       // la decisione è stata consegnata: il round è chiuso
	pending    *pendingDecision
	failed     string                     // ultimo errore di consegna: il round resta aperto finché l'utente non riprova
	visual     map[string]map[string]bool // confronto prima/dopo per componente e scenario, da POST /api/visual
}

// pendingDecision è un "approved" dentro la finestra di annullamento: keys e refs sono le voci aperte da approvare alla scadenza.
type pendingDecision struct {
	keys, refs []string
	until      time.Time
	resolved   chan struct{} // chiuso quando la decisione finisce: consegnata, fallita o annullata
}

// Handler serve le rotte della review. La decisione viene inviata su decided al più una volta.
func Handler(stateDir string, r *review.Round, pv Previews, decided chan<- string) http.Handler {
	return newServer(stateDir, r, pv, decided).routes()
}

func newServer(stateDir string, r *review.Round, pv Previews, decided chan<- string) *server {
	return &server{stateDir: stateDir, project: filepath.Base(filepath.Dir(stateDir)), branch: branchOf(stateDir), r: r, pv: pv, decided: decided, undoWindow: 10 * time.Second, visual: map[string]map[string]bool{}}
}

func (s *server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.root)
	mux.HandleFunc("GET /tests", s.tests)
	mux.HandleFunc("GET /backend", s.backend)
	mux.HandleFunc("GET /backend/map", s.backendMap)
	mux.HandleFunc("GET /frontend", s.frontend)
	mux.HandleFunc("GET /frontend/components", s.frontendComponents)
	mux.HandleFunc("GET /recap", s.recap)
	mux.HandleFunc("GET /fe/{component}", s.fe)
	mux.Handle("GET /static/", http.FileServerFS(staticFS))
	mux.HandleFunc("POST /api/approve", s.approve)
	mux.HandleFunc("POST /api/comments", s.comment)
	mux.HandleFunc("POST /api/comments/{id}", s.editComment)
	mux.HandleFunc("DELETE /api/comments/{id}", s.deleteComment)
	mux.HandleFunc("POST /api/comments/{id}/restore", s.restoreComment)
	mux.HandleFunc("POST /api/rules", s.acceptRule)
	mux.HandleFunc("POST /api/decision", s.decision)
	mux.HandleFunc("GET /api/decision", s.getDecision)
	mux.HandleFunc("POST /api/decision/undo", s.undo)
	mux.HandleFunc("POST /api/visual", s.postVisual)
	mux.HandleFunc("GET /api/visual", s.getVisual)
	return mux
}

type verdictView struct {
	review.Verdict
	Label string
	Class string
}

// changeView è una riga della pagina: una per Key, con i dati della prima occorrenza.
type changeView struct {
	model.Change
	KindLabel      string
	RelevanceLabel string
	RelevanceClass string
	Missed         bool
	Count          int // occorrenze della Key nel round
}

type findingView struct {
	reviewer.Finding
	SeverityLabel string
	StatusLabel   string
}

type commandView struct {
	Time    string
	Command string
	Esito   string
	Stdout  string
	Stderr  string
}

// branchOf legge il ramo git del progetto; "" se la cartella non è un repository.
func branchOf(stateDir string) string {
	out, err := workspace.Git(filepath.Dir(stateDir), "rev-parse", "--abbrev-ref", "HEAD")
	if b := strings.TrimSpace(out); err == nil && b != "HEAD" { // "HEAD" = detached
		return b
	}
	return ""
}

// sides dice quali lati hanno modifiche, letto sotto lock.
func (s *server) sides() (be, fe bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return sidesOf(s.r, s.allGroups())
}

// allGroups sono i gruppi di entrambi i lati con le voci aperte; il chiamante tiene s.mu. Se i commenti non si leggono
// non ci sono voci e i lati dipendono solo dall'area.
func (s *server) allGroups() []group {
	open, _ := feedback.Open(s.stateDir)
	return pageGroups(s.r, open)
}

// shellData è il contesto di ogni pagina della shell.
type shellData struct {
	Title, Project, Branch string
	Round                  int
	Cards                  []Card
	Head                   Heading
	pageBody
}

// pageBody è il corpo di una pagina, oltre al titolo: ogni pagina valorizza solo il suo campo.
type pageBody struct {
	Tests      *testsPage      // solo la pagina Tests
	Map        *mapPage        // solo la pagina Endpoint map
	Change     *changePage     // solo le pagine Changes dei due lati
	Components *componentsPage // solo la pagina Frontend › Components
	Recap      *recapData      // solo la pagina Recap: la sua barra di decisione sostituisce la riga di prompt
	Prompt     string          // testo della riga di prompt in basso
	Visual     []visualJob     // confronti prima/dopo ancora da fare: il browser li esegue e ricarica la pagina
}

// page rende una pagina della shell; active è il numero (1-4) della card corrente.
func (s *server) page(w http.ResponseWriter, title string, active int, head Heading, body pageBody) {
	s.mu.Lock()
	open, err := feedback.Open(s.stateDir)
	if err != nil {
		s.mu.Unlock()
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	cs := cards(s.r, open, active, s.frontendState())
	round := s.r.N
	s.mu.Unlock()
	if head.Title != "" && head.Primary.Label == "" { // il Recap non ha titolo: la sua unica azione è la barra di decisione
		head.Primary = nextAction(cs, active)
	}
	s.render(w, shellTmpl, shellData{
		Title:    fmt.Sprintf("trip-sitter · %s · round %d", title, round),
		Project:  s.project,
		Branch:   s.branch,
		Round:    round,
		Cards:    cs,
		Head:     head,
		pageBody: body,
	})
}

// root va al primo lato con modifiche (backend prima); senza modifiche mostra il Recap.
func (s *server) root(w http.ResponseWriter, req *http.Request) {
	be, fe := s.sides()
	switch {
	case be:
		http.Redirect(w, req, "/backend", http.StatusFound)
	case fe:
		http.Redirect(w, req, "/frontend", http.StatusFound)
	default:
		s.recap(w, req)
	}
}

func (s *server) tests(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	body := testsOf(s.r)
	s.mu.Unlock()
	s.page(w, "Tests", 1, Heading{Title: "Tests"}, pageBody{Tests: body})
}

// testsPage è il corpo della pagina Tests: esiti dei tool, comandi registrati, richieste e endpoint non testati.
type testsPage struct {
	Runs, Commands, Untested []rowView
	Requests                 int
}

// rowView è una riga delle cornici: nome, valore e, se c'è, uno stato con etichetta.
type rowView struct {
	Name, Value, State, Label string
}

func testsOf(r *review.Round) *testsPage {
	p := &testsPage{Requests: len(r.Requests)}
	for _, t := range evidence.ParseTests(r.Commands) {
		state := map[string]string{"pass": "ok", "fail": "fail", "unknown": "review"}[t.State]
		p.Runs = append(p.Runs, rowView{Name: t.Tool, Value: runSummary(t), State: state, Label: stateLabels[state]})
	}
	for _, c := range r.Commands {
		cv := commandOf(c)
		row := rowView{Name: cv.Time, Value: cv.Command, Label: cv.Esito}
		switch {
		case c.Failed:
			row.State, row.Label = "fail", "failed"
		case c.ExitCode == nil: // senza codice d'uscita nessuna etichetta di esito
			row.Label = ""
		}
		p.Commands = append(p.Commands, row)
	}
	for _, e := range r.Untested {
		p.Untested = append(p.Untested, rowView{Name: e, Value: "no request reaches it", State: "review", Label: stateLabels["review"]})
	}
	return p
}

// runSummary: "3 failed, 39 passed"; senza conteggi, lo stato in parole.
func runSummary(t evidence.TestRun) string {
	var parts []string
	if t.Failed > 0 {
		parts = append(parts, fmt.Sprintf("%d failed", t.Failed))
	}
	if t.Passed > 0 {
		parts = append(parts, fmt.Sprintf("%d passed", t.Passed))
	}
	if len(parts) == 0 {
		parts = append(parts, map[string]string{"pass": "passed", "fail": "failed", "unknown": "no summary"}[t.State])
	}
	return strings.Join(parts, ", ")
}

// backend è la pagina Changes: un gruppo aperto (?change=n, altrimenti il primo con voci aperte), gli altri chiusi.
func (s *server) backend(w http.ResponseWriter, req *http.Request) {
	if be, _ := s.sides(); !be {
		http.NotFound(w, req)
		return
	}
	s.mu.Lock()
	open, err := feedback.Open(s.stateDir)
	if err != nil {
		s.mu.Unlock()
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	gs := sideGroups(pageGroups(s.r, open), s.r.FrontendDir, sideBackend)
	cp, ok := changePageOf(s.r, sideBackend, gs, open, req.URL.Query().Get("change"))
	prompt := ""
	if cp != nil && !cp.Empty {
		prompt = fmt.Sprintf("%s written · %s still to review", counted(len(open), "comment"), counted(unapprovedChanges(s.r, open), "difference"))
	}
	s.mu.Unlock()
	if !ok {
		http.NotFound(w, req)
		return
	}
	head := Heading{Title: "Backend", Tabs: []Tab{{Label: "Changes", Href: "/backend", Active: true}, {Label: "Endpoint map", Href: "/backend/map"}}}
	switch {
	case cp.Empty:
		head.Primary = Action{Label: "NEXT · RECAP ▶", Href: "/recap"}
	default:
		head.Title = fmt.Sprintf("Change %d of %d · %s", cp.Pos, cp.Total, cp.Title)
		head.Subtitle = "See what changed, then approve it or write what needs fixing."
		head.Primary = Action{Label: "APPROVE AND NEXT ▶", Group: cp.Letter, Next: cp.Next, Side: sideBackend}
		head.Secondary = Action{Label: "SKIP FOR NOW", Href: cp.Next}
	}
	s.page(w, "Backend", 2, head, pageBody{Change: cp, Prompt: prompt})
}

// unapprovedChanges conta le Key delle change ancora da approvare (una per Key).
func unapprovedChanges(r *review.Round, open []feedback.Comment) int {
	n := 0
	for _, g := range sideGroups(pageGroups(r, open), r.FrontendDir, sideBackend) {
		for _, e := range g.Entries {
			if e.Kind == "change" && e.State != "approved" {
				n++
			}
		}
	}
	return n
}

func (s *server) backendMap(w http.ResponseWriter, req *http.Request) {
	if be, _ := s.sides(); !be {
		http.NotFound(w, req)
		return
	}
	s.mu.Lock()
	m := mapOf(s.r, req.URL.Query().Get("endpoint"))
	s.mu.Unlock()
	s.page(w, "Backend", 2, Heading{Title: "Backend", Tabs: []Tab{{Label: "Changes", Href: "/backend"}, {Label: "Endpoint map", Href: "/backend/map", Active: true}}}, pageBody{Map: m, Prompt: "Click an endpoint to see the path of its request"})
}

// mapPage è il corpo della pagina Endpoint map: i gruppi e, se l'endpoint esiste, il suo dettaglio.
type mapPage struct {
	Groups   []endpointGroup
	Selected *endpointNode
	Pipe     []pipeNode
}

func mapOf(r *review.Round, endpoint string) *mapPage {
	p := &mapPage{Groups: endpointMap(r)}
	if n, ok := findNode(r, endpoint); ok {
		p.Selected = &n
		p.Pipe = pipeline(r, endpoint)
	}
	return p
}

func commandOf(c evidence.Command) commandView {
	esito := "exit code not reported"
	if c.ExitCode != nil {
		esito = "exit " + strconv.Itoa(*c.ExitCode)
	}
	return commandView{Time: c.Time.Format("15:04:05"), Command: c.Command, Esito: esito, Stdout: c.Stdout, Stderr: c.Stderr}
}

// elementNote è un commento su un elemento della pagina componenti; N lo numera nello scenario.
type elementNote struct {
	N        int    `json:"n"`
	Side     string `json:"side"`
	Selector string `json:"selector"`
	Text     string `json:"text"`
}

type feData struct {
	Component string
	Scenario  string
	Scenarios []string
	Base      string // vuoto: componente nuovo, solo head a tutta larghezza
	Head      string
	Round     int
	Notes     []elementNote
	Embed     bool   // ?embed=1: dentro la pagina Changes, senza cornice e navigazione
	Intent    string // ?intent=: l'intento in cui è aperto il confronto, passato ai commenti
}

func (s *server) fe(w http.ResponseWriter, req *http.Request) {
	name := req.PathValue("component")
	urls, ok := s.pv[name]
	if !ok {
		http.NotFound(w, req)
		return
	}
	scenarios, err := preview.LoadFixtures(s.stateDir, name)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	names := slices.Sorted(maps.Keys(scenarios))
	scenario := req.URL.Query().Get("scenario")
	if _, ok := scenarios[scenario]; !ok {
		scenario = names[0]
	}
	open, err := feedback.Open(s.stateDir)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	prefix := name + "|" + scenario + "|"
	var notes []elementNote
	for _, c := range open {
		if c.Target.Kind != "element" || !strings.HasPrefix(c.Target.Ref, prefix) {
			continue
		}
		side, selector, _ := strings.Cut(strings.TrimPrefix(c.Target.Ref, prefix), "|")
		notes = append(notes, elementNote{N: len(notes) + 1, Side: side, Selector: selector, Text: c.Text})
	}
	suffix := "&scenario=" + url.QueryEscape(scenario)
	d := feData{
		Component: name,
		Scenario:  scenario,
		Scenarios: names,
		Head:      urls[1] + suffix,
		Round:     s.r.N,
		Notes:     notes,
		Embed:     req.URL.Query().Get("embed") == "1",
		Intent:    req.URL.Query().Get("intent"),
	}
	if urls[0] != "" {
		d.Base = urls[0] + suffix
	}
	s.render(w, feTmpl, d)
}

// approve approva una change (key) o le voci di un gruppo (group) del lato (side) che non hanno un commento aperto.
// Il gruppo è riferito al round mostrato (round): se non è più quello attuale il click è vecchio, 409.
func (s *server) approve(w http.ResponseWriter, req *http.Request) {
	var body struct {
		Key   string `json:"key"`
		Group string `json:"group"`
		Side  string `json:"side"`
		Round int    `json:"round"`
	}
	if !decodeBody(w, req, &body) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed() {
		http.Error(w, errDecided.Error(), http.StatusConflict)
		return
	}
	if body.Round != s.r.N {
		http.Error(w, fmt.Sprintf("round %d is not the current round %d", body.Round, s.r.N), http.StatusConflict)
		return
	}
	var keys, refs []string
	if body.Group != "" {
		if body.Side != sideBackend && body.Side != sideFrontend {
			http.Error(w, "side must be backend or frontend", http.StatusBadRequest)
			return
		}
		open, err := feedback.Open(s.stateDir)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		gs := sideGroups(pageGroups(s.r, open), s.r.FrontendDir, body.Side)
		if keys, refs, err = groupEntries(s.r, gs, body.Group, open); errors.Is(err, errUnknownGroup) {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		} else if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	} else {
		if !slices.ContainsFunc(s.r.Changes, func(c model.Change) bool { return c.Key == body.Key }) {
			http.Error(w, "unknown change", http.StatusNotFound)
			return
		}
		keys = []string{body.Key}
	}
	if err := s.approveEntries(keys, refs); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

var errUnknownGroup = errors.New("unknown group")

// groupEntries elenca le Key e le chiavi di approvazione delle voci del gruppo letter di gs che non sono trattenute da un commento aperto.
func groupEntries(r *review.Round, gs []group, letter string, open []feedback.Comment) (keys, refs []string, err error) {
	i := slices.IndexFunc(gs, func(g group) bool { return g.Letter == letter })
	if i < 0 {
		return nil, nil, errUnknownGroup
	}
	for _, e := range gs[i].Entries {
		if held(r, gs[i], e, open) {
			continue
		}
		if e.Kind == "change" {
			keys = append(keys, e.Ref)
		} else {
			refs = append(refs, e.Approval)
		}
	}
	return keys, refs, nil
}

// heldEntries elenca le Key e le chiavi di approvazione delle voci trattenute dai commenti aperti: sono le approvazioni che un rinvio ritira.
func heldEntries(r *review.Round, gs []group, open []feedback.Comment) (keys, refs []string) {
	for _, g := range gs {
		for _, e := range g.Entries {
			if !held(r, g, e, open) {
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

// approveEntries approva le Key e registra le voci non-change, poi ricalcola le regole proposte; il chiamante tiene s.mu.
func (s *server) approveEntries(keys, refs []string) error {
	for _, key := range keys {
		i := slices.IndexFunc(s.r.Changes, func(c model.Change) bool { return c.Key == key })
		if i < 0 {
			continue
		}
		if err := review.Approve(s.stateDir, s.r.Changes[i], s.r.N); err != nil {
			return err
		}
		for j := range s.r.Changes { // stessa Key in più richieste: le approvo tutte, pagina e verdetto leggono da qui
			if s.r.Changes[j].Key == key {
				s.r.Changes[j].Approved = true
			}
		}
	}
	if len(refs) > 0 {
		if err := review.ApproveRefs(s.stateDir, refs); err != nil {
			return err
		}
		for _, ref := range refs {
			if !slices.Contains(s.r.ApprovedRefs, ref) {
				s.r.ApprovedRefs = append(s.r.ApprovedRefs, ref)
			}
		}
	}
	return s.refreshRules()
}

// refreshRules ricalcola le regole proposte: una seconda approvazione può farne nascere una, la si propone già in questo giro.
func (s *server) refreshRules() error {
	apps, err := review.Approvals(s.stateDir)
	if err != nil {
		return err
	}
	stored, err := rules.Load(s.stateDir)
	if err != nil {
		return err
	}
	s.r.SuggestedRules = rules.Suggest(apps, stored)
	return nil
}

// acceptRule salva la regola proposta e la toglie dalle proposte della pagina servita.
func (s *server) acceptRule(w http.ResponseWriter, req *http.Request) {
	var body struct {
		Endpoint string `json:"endpoint"`
		Path     string `json:"path"`
	}
	if !decodeBody(w, req, &body) {
		return
	}
	if body.Endpoint == "" || body.Path == "" {
		http.Error(w, "endpoint and path are required", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed() {
		http.Error(w, errDecided.Error(), http.StatusConflict)
		return
	}
	if err := rules.Add(s.stateDir, rules.Rule{Endpoint: body.Endpoint, Path: body.Path, Action: "ignore"}); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	p := diff.NormalizePath(body.Path)
	s.r.SuggestedRules = slices.DeleteFunc(s.r.SuggestedRules, func(x rules.Rule) bool {
		return x.Endpoint == body.Endpoint && diff.NormalizePath(x.Path) == p
	})
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) comment(w http.ResponseWriter, req *http.Request) {
	var body struct {
		Target   feedback.Target `json:"target"`
		Text     string          `json:"text"`
		BaseHTML string          `json:"base_html"` // solo element: l'iframe non lo mette nel target
		HeadHTML string          `json:"head_html"`
		IntentID string          `json:"intent_id"` // solo element: il confronto è aperto dentro un intento
		Round    int             `json:"round"`
	}
	if !decodeBody(w, req, &body) {
		return
	}
	text := strings.TrimSpace(body.Text)
	if text == "" {
		http.Error(w, "empty comment", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// Una pagina aperta su un round vecchio non aggiunge commenti al round nuovo.
	if body.Round != s.r.N {
		http.Error(w, fmt.Sprintf("round %d is not the current round %d", body.Round, s.r.N), http.StatusConflict)
		return
	}
	if s.closed() {
		http.Error(w, errDecided.Error(), http.StatusConflict)
		return
	}
	s.failed = ""
	ev, err := s.evidence(body.Target, body.BaseHTML, body.HeadHTML)
	if errors.Is(err, errUnknownTarget) {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if body.IntentID != "" && body.Target.Kind == "element" {
		ev["intent_id"] = body.IntentID
	}
	saved, err := feedback.Add(s.stateDir, feedback.Comment{Round: s.r.N, Target: body.Target, Text: text, Evidence: ev})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(saved)
}

// evidence costruisce le prove del commento a partire dal round; errUnknownTarget se il riferimento non esiste.
func (s *server) evidence(t feedback.Target, baseHTML, headHTML string) (map[string]any, error) {
	switch t.Kind {
	case "change":
		c, ok := s.change(t.Ref)
		if !ok {
			return nil, errUnknownTarget
		}
		ev := map[string]any{"endpoint": c.Endpoint, "base": c.Base, "head": c.Head}
		if q, ok := s.request(c.RequestID); ok {
			ev["request"] = q.Method + " " + q.Path
		}
		return ev, nil
	case "undeclared":
		// Il ref è "file:start-end": il file può contenere ":", le righe no.
		i := strings.LastIndex(t.Ref, ":")
		if i < 0 {
			return nil, fmt.Errorf("invalid ref: %q", t.Ref)
		}
		file, lines := t.Ref[:i], t.Ref[i+1:]
		for _, h := range s.r.Undeclared {
			if h.File == file && lines == fmt.Sprintf("%d-%d", h.Start, h.End) {
				return map[string]any{"file": h.File, "lines": lines, "text": h.Text}, nil
			}
		}
		return nil, errUnknownTarget
	case "finding":
		for _, f := range s.r.Findings {
			if f.ID == t.Ref {
				return map[string]any{"file": f.File, "line": f.Line, "text": f.Text, "confirmed_by": f.ConfirmedBy}, nil
			}
		}
		return nil, errUnknownTarget
	case "intent":
		for _, in := range s.r.Intents {
			if in.ID == t.Ref {
				return map[string]any{"intent_id": in.ID, "title": in.Title}, nil
			}
		}
		return nil, errUnknownTarget
	case "lines":
		// Il ref è "file:start-end" di head: deve stare dentro un solo hunk, dell'intento o non dichiarato.
		file, start, end, ok := parseLinesRef(t.Ref)
		if !ok {
			return nil, fmt.Errorf("invalid lines ref: %q", t.Ref)
		}
		lines := fmt.Sprintf("%d-%d", start, end)
		for _, in := range s.r.Intents {
			for _, h := range s.r.ByIntent[in.ID] {
				if h.File == file && h.Start <= start && end <= h.End {
					return map[string]any{"file": file, "lines": lines, "text": chosenLines(h, start, end), "intent_id": in.ID}, nil
				}
			}
		}
		for _, h := range s.r.Undeclared {
			if h.File == file && h.Start <= start && end <= h.End {
				return map[string]any{"file": file, "lines": lines, "text": chosenLines(h, start, end)}, nil
			}
		}
		return nil, errUnknownTarget
	case "element":
		// Il ref è "componente|scenario|side|selector"; il selettore può contenere "|" e resta in coda.
		parts := strings.SplitN(t.Ref, "|", 4)
		if len(parts) != 4 || (parts[2] != "base" && parts[2] != "head") {
			return nil, fmt.Errorf("invalid element ref: %q", t.Ref)
		}
		if _, ok := s.pv[parts[0]]; !ok {
			return nil, errUnknownTarget
		}
		// Un lato senza elemento corrispondente resta esplicito nelle prove.
		if baseHTML == "" {
			baseHTML = "(no matching element on base)"
		}
		if headHTML == "" {
			headHTML = "(no matching element on head)"
		}
		return map[string]any{"component": parts[0], "scenario": parts[1], "side": parts[2], "selector": parts[3], "base_html": baseHTML, "head_html": headHTML}, nil
	}
	return nil, fmt.Errorf("invalid target kind: %q", t.Kind)
}

// errDecided: il round ha già una decisione (in attesa di annullamento o consegnata).
var errDecided = errors.New("decision already recorded")

// closed dice se il round non accetta più approvazioni né commenti: c'è una decisione in attesa o consegnata. Il chiamante tiene s.mu.
func (s *server) closed() bool { return s.done || s.pending != nil }

// decision registra la decisione del round. "sent_back" non approva niente e va subito all'agente.
// "approved" non scrive nulla: resta annullabile per undoWindow, poi confirm approva le voci e salva la decisione.
// approve_unseen approva anche le voci aperte che l'utente non ha guardato.
func (s *server) decision(w http.ResponseWriter, req *http.Request) {
	var body struct {
		Round         int    `json:"round"`
		Decision      string `json:"decision"`
		ApproveUnseen bool   `json:"approve_unseen"`
	}
	if !decodeBody(w, req, &body) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if body.Round != s.r.N {
		http.Error(w, fmt.Sprintf("round %d is not the current round %d", body.Round, s.r.N), http.StatusConflict)
		return
	}
	if body.Decision != "approved" && body.Decision != "sent_back" {
		http.Error(w, "invalid decision", http.StatusBadRequest)
		return
	}
	if s.closed() {
		http.Error(w, errDecided.Error(), http.StatusConflict)
		return
	}
	open, err := feedback.Open(s.stateDir)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if body.Decision == "sent_back" {
		if len(open) == 0 {
			http.Error(w, "no comments", http.StatusConflict)
			return
		}
		// Un commento non ritira da solo le approvazioni di ciò che tocca: il round dopo quel contenuto è di nuovo da approvare.
		keys, refs := heldEntries(s.r, pageGroups(s.r, open), open)
		if err := s.revert(keys, refs); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		s.r.Decision = "sent_back"
		if err := review.Save(s.stateDir, s.r); err != nil {
			s.r.Decision = ""
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		s.finish("sent_back")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if len(open) > 0 {
		http.Error(w, "comments pending", http.StatusConflict)
		return
	}
	keys, refs := openEntries(pageGroups(s.r, open))
	if len(keys)+len(refs) > 0 && !body.ApproveUnseen {
		http.Error(w, "unseen changes", http.StatusConflict)
		return
	}
	s.failed = ""
	p := &pendingDecision{keys: keys, refs: refs, until: time.Now().Add(s.undoWindow), resolved: make(chan struct{})}
	s.pending = p
	time.AfterFunc(s.undoWindow, func() { s.confirm(p) })
	w.WriteHeader(http.StatusNoContent)
}

// confirm alla scadenza della finestra approva le voci e salva la decisione, se nel frattempo non è stata annullata.
// Se una scrittura fallisce il round resta aperto: s.failed lo dice alla pagina e l'utente può riprovare.
func (s *server) confirm(p *pendingDecision) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pending != p {
		return
	}
	s.pending = nil
	defer close(p.resolved) // dopo consegna o errore: chi aspetta l'esito lo legge
	if err := s.deliver(p); err != nil {
		s.failed = err.Error()
		return
	}
	s.finish("approved")
}

// abort toglie l'approvazione in attesa quando il server si chiude.
func (s *server) abort() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.clearPending()
}

// clearPending toglie la decisione in attesa e sblocca chi aspetta il suo esito. Il chiamante tiene s.mu.
func (s *server) clearPending() {
	if s.pending == nil {
		return
	}
	close(s.pending.resolved)
	s.pending = nil
}

// deliver scrive le approvazioni e la decisione; se una scrittura fallisce toglie quanto già scritto.
func (s *server) deliver(p *pendingDecision) error {
	if err := s.approveEntries(p.keys, p.refs); err != nil {
		return s.rollback(p, err)
	}
	s.r.Decision = "approved"
	if err := review.Save(s.stateDir, s.r); err != nil {
		s.r.Decision = ""
		return s.rollback(p, err)
	}
	return nil
}

// rollback toglie le approvazioni di p e restituisce l'errore di partenza, con quello di annullamento se anche questo fallisce.
func (s *server) rollback(p *pendingDecision, err error) error {
	if rerr := s.revert(p.keys, p.refs); rerr != nil {
		return fmt.Errorf("%w (annullamento: %v)", err, rerr)
	}
	return err
}

// finish chiude il round e consegna la decisione a Serve; il canale è bufferizzato, senza lettore la decisione si perde senza bloccare. Il chiamante tiene s.mu.
func (s *server) finish(decision string) {
	s.done = true
	select {
	case s.decided <- decision:
	default:
	}
}

// decisionView è lo stato della decisione per la pagina: in attesa (con i secondi che restano), consegnata, o fallita.
type decisionView struct {
	Pending     bool   `json:"pending"`
	RemainingMS int64  `json:"remaining_ms"`
	Done        bool   `json:"done"`
	Error       string `json:"error,omitempty"`
}

// getDecision dice alla pagina com'è finita la decisione (GET /api/decision).
// Con una decisione in attesa la richiesta aspetta la sua fine (consegnata, fallita o annullata): la pagina la chiede
// subito dopo la decisione, e il server può chiudersi solo dopo che le richieste in corso hanno risposto.
func (s *server) getDecision(w http.ResponseWriter, req *http.Request) {
	s.mu.Lock()
	p := s.pending
	s.mu.Unlock()
	if p != nil {
		select {
		case <-p.resolved:
		case <-req.Context().Done(): // la pagina se ne è andata: si risponde con lo stato del momento
		}
	}
	s.mu.Lock()
	v := decisionView{Done: s.done, Error: s.failed}
	if s.pending != nil {
		v.Pending = true
		v.RemainingMS = max(0, time.Until(s.pending.until).Milliseconds())
	}
	s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// undo annulla un "approved" entro la finestra: nulla è stato ancora scritto, basta togliere la decisione in attesa.
func (s *server) undo(w http.ResponseWriter, req *http.Request) {
	if !requireJSON(w, req) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pending == nil {
		if s.done {
			http.Error(w, "too late", http.StatusConflict)
		} else {
			http.Error(w, "nothing to undo", http.StatusConflict)
		}
		return
	}
	s.clearPending()
	w.WriteHeader(http.StatusNoContent)
}

// revert toglie da disco e dal round le approvazioni date; serve a disfare una consegna fallita. Il chiamante tiene s.mu.
func (s *server) revert(keys, refs []string) error {
	err := review.Revert(s.stateDir, keys, refs)
	for j := range s.r.Changes { // la memoria si pulisce anche se il disco no: la pagina non deve mostrare approvato ciò che non lo è
		if slices.Contains(keys, s.r.Changes[j].Key) {
			s.r.Changes[j].Approved = false
		}
	}
	s.r.ApprovedRefs = slices.DeleteFunc(s.r.ApprovedRefs, func(ref string) bool { return slices.Contains(refs, ref) })
	if err != nil {
		return err
	}
	return s.refreshRules()
}

// editComment cambia il testo di un commento (POST /api/comments/{id}).
func (s *server) editComment(w http.ResponseWriter, req *http.Request) {
	var body struct {
		Text string `json:"text"`
	}
	if !decodeBody(w, req, &body) {
		return
	}
	text := strings.TrimSpace(body.Text)
	if text == "" {
		http.Error(w, "empty comment", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed() {
		http.Error(w, errDecided.Error(), http.StatusConflict)
		return
	}
	s.failed = ""
	s.commentWrite(w, feedback.Edit(s.stateDir, req.PathValue("id"), text))
}

// deleteComment elimina un commento (DELETE /api/comments/{id}); restoreComment lo riporta.
func (s *server) deleteComment(w http.ResponseWriter, req *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed() {
		http.Error(w, errDecided.Error(), http.StatusConflict)
		return
	}
	s.failed = ""
	s.commentWrite(w, feedback.Remove(s.stateDir, req.PathValue("id")))
}

func (s *server) restoreComment(w http.ResponseWriter, req *http.Request) {
	if !requireJSON(w, req) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed() {
		http.Error(w, errDecided.Error(), http.StatusConflict)
		return
	}
	s.failed = ""
	s.commentWrite(w, feedback.Restore(s.stateDir, req.PathValue("id")))
}

// commentWrite risponde a una modifica di commento: 204, 404 se l'ID non c'è, 500 per gli altri errori.
func (s *server) commentWrite(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, feedback.ErrNotFound):
		http.Error(w, err.Error(), http.StatusNotFound)
	case err != nil:
		http.Error(w, err.Error(), http.StatusInternalServerError)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *server) change(key string) (model.Change, bool) {
	for _, c := range s.r.Changes {
		if c.Key == key {
			return c, true
		}
	}
	return model.Change{}, false
}

func (s *server) request(id string) (model.Request, bool) {
	if id == "" {
		return model.Request{}, false
	}
	for _, q := range s.r.Requests {
		if q.ID == id {
			return q, true
		}
	}
	return model.Request{}, false
}

func (s *server) render(w http.ResponseWriter, t *template.Template, data any) {
	var buf bytes.Buffer
	if err := t.Execute(&buf, data); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(buf.Bytes())
}

// requireJSON risponde 415 se il Content-Type non è application/json e restituisce false.
// Un form text/plain da un'altra pagina non può inviare application/json senza preflight: così non passa.
func requireJSON(w http.ResponseWriter, req *http.Request) bool {
	if mt, _, _ := mime.ParseMediaType(req.Header.Get("Content-Type")); mt != "application/json" {
		http.Error(w, "Content-Type must be application/json", http.StatusUnsupportedMediaType)
		return false
	}
	return true
}

// decodeBody legge il JSON della richiesta; in caso di errore risponde 400 (415 se il Content-Type non è JSON) e restituisce false.
func decodeBody(w http.ResponseWriter, req *http.Request, v any) bool {
	if !requireJSON(w, req) {
		return false
	}
	if err := json.NewDecoder(req.Body).Decode(v); err != nil {
		http.Error(w, "invalid JSON: "+err.Error(), http.StatusBadRequest)
		return false
	}
	return true
}
