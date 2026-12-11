// Package review orchestra un giro di review: base e head replicati, confronto, rilevanza, approvazioni.
package review

import (
	"cmp"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"trip-sitter/internal/backend"
	"trip-sitter/internal/config"
	"trip-sitter/internal/diff"
	"trip-sitter/internal/evidence"
	"trip-sitter/internal/gen"
	"trip-sitter/internal/intent"
	"trip-sitter/internal/model"
	"trip-sitter/internal/proc"
	"trip-sitter/internal/reviewer"
	"trip-sitter/internal/rules"
	"trip-sitter/internal/workspace"
)

// maxDiffBytes: ponytail: tetto al diff nel prompt del revisore; oltre, il revisore legge i file con Read.
const maxDiffBytes = 200_000

type Round struct {
	N          int                      `json:"n"`
	CreatedAt  time.Time                `json:"created_at"`
	Area       workspace.Area           `json:"area"`
	Requests   []model.Request          `json:"requests"`
	Base       []model.Response         `json:"base"` // primo run di base
	Head       []model.Response         `json:"head"`
	Changes    []model.Change           `json:"changes"` // ordinate: alta, media, bassa; poi per endpoint
	ByIntent   map[string][]intent.Hunk `json:"by_intent"`
	Undeclared []intent.Hunk            `json:"undeclared"`
	Intents    []intent.Intent          `json:"intents"`
	Components []string                 `json:"components"` // nomi dei componenti toccati, anche indiretti (da Affected)
	Affected   []workspace.Affected     `json:"affected"`
	// FrontendDir e BackendDir: le cartelle dei due lati; un hunk o una segnalazione sotto FrontendDir è frontend, il resto backend.
	FrontendDir string             `json:"frontend_dir"`
	BackendDir  string             `json:"backend_dir"`
	Decision    string             `json:"decision"`  // "" | "approved" | "sent_back"
	Commands    []evidence.Command `json:"commands"`  // comandi Bash dell'agente dal giro precedente
	Findings    []reviewer.Finding `json:"findings"`  // segnalazioni del revisore AI
	Missed      []string           `json:"missed"`    // Key delle change alte/medie che nessuna segnalazione cita
	Untested    []string           `json:"untested"`  // template di head che nessuna richiesta raggiunge
	Endpoints   []string           `json:"endpoints"` // template OpenAPI di head
	// IgnoredImports: hunk non dichiarati fatti solo di import, scartati prima della pagina.
	IgnoredImports int `json:"ignored_imports"`
	// ApprovedRefs: voci non-change approvate con il loro gruppo: chiavi legate al contenuto (HunkKey, FindingKey, UntestedKey).
	ApprovedRefs []string `json:"approved_refs"`
	// SuggestedRules: regole proposte dalle approvazioni ripetute (feature 13), calcolate a ogni giro.
	SuggestedRules []rules.Rule `json:"suggested_rules"`
	// ReviewerError: revisore non disponibile (il giro va avanti comunque).
	ReviewerError string `json:"reviewer_error,omitempty"`
}

// Event è un passo del giro. Step: "base started", "replay", "head started", "reviewer".
// Per "replay", Done e Total contano le richieste inviate sul lato in corso (Total = richieste del giro).
type Event struct {
	Step        string
	Done, Total int
	Err         string
}

// Progress riceve i passi del giro nell'ordine in cui partono.
type Progress func(Event)

func emit(p Progress, e Event) {
	if p != nil {
		p(e)
	}
}

// Run esegue un giro su projectDir (stato in <projectDir>/.trip-sitter) senza salvarlo.
// Se il giro tocca il backend: base e head due volte ciascuno; gli endpoint nuovi non passano dal confronto.
func Run(ctx context.Context, projectDir string, cfg config.Config, env []string) (*Round, error) {
	return RunProgress(ctx, projectDir, cfg, env, nil)
}

// RunProgress è Run che riporta i passi a p (nil per non riportarli).
func RunProgress(ctx context.Context, projectDir string, cfg config.Config, env []string, p Progress) (*Round, error) {
	projectDir, err := filepath.Abs(projectDir)
	if err != nil {
		return nil, err
	}
	stateDir := filepath.Join(projectDir, ".trip-sitter")
	env = slices.Clone(env)
	for k, v := range cfg.Backend.Env {
		env = append(env, k+"="+v) // a parità di nome vince l'ultima
	}
	files, err := workspace.ChangedFiles(projectDir, cfg.BaseRef)
	if err != nil {
		return nil, err
	}
	added, err := workspace.AddedFiles(projectDir, cfg.BaseRef)
	if err != nil {
		return nil, err
	}
	affected, err := workspace.AffectedComponents(projectDir, files, added, cfg.Frontend)
	if err != nil {
		return nil, err
	}
	r := &Round{CreatedAt: time.Now(), Area: workspace.Classify(files, cfg), Affected: affected, FrontendDir: cfg.Frontend.Dir, BackendDir: cfg.Backend.Dir}
	for _, a := range affected {
		if !slices.Contains(r.Components, a.Name) {
			r.Components = append(r.Components, a.Name)
		}
	}
	hunks, err := intent.ChangedHunks(projectDir, cfg.BaseRef)
	if err != nil {
		return nil, err
	}
	if r.Intents, err = intent.Load(stateDir); err != nil {
		return nil, err
	}
	if r.ByIntent, r.Undeclared, err = intent.Assign(projectDir, hunks, r.Intents); err != nil {
		return nil, err
	}
	r.Undeclared, r.IgnoredImports = dropImports(r.Undeclared)
	if r.Area.BE {
		if err := runBackend(ctx, projectDir, stateDir, cfg, env, hunks, r, p); err != nil {
			return nil, err
		}
	}

	prev, err := Latest(stateDir)
	if err != nil {
		return nil, err
	}
	approved, err := Approved(stateDir)
	if err != nil {
		return nil, err
	}
	if r.ApprovedRefs, err = ApprovedRefs(stateDir); err != nil {
		return nil, err
	}
	r.N = 1
	var since time.Time
	if prev != nil {
		r.N = prev.N + 1
		since = prev.CreatedAt
	}
	if r.Commands, err = evidence.Since(stateDir, since); err != nil {
		return nil, err
	}
	apps, err := Approvals(stateDir)
	if err != nil {
		return nil, err
	}
	stored, err := rules.Load(stateDir)
	if err != nil {
		return nil, err
	}
	r.SuggestedRules = rules.Suggest(apps, stored)
	Mark(prev, approved, r)
	slices.SortStableFunc(r.Changes, func(a, b model.Change) int {
		return cmp.Or(cmp.Compare(rank(a.Relevance), rank(b.Relevance)), cmp.Compare(a.Endpoint, b.Endpoint))
	})
	if !cfg.Reviewer.Disabled {
		in := reviewer.Input{Diff: diffText(hunks), Intents: r.Intents, Changes: r.Changes}
		run := reviewer.ClaudeRunner(cfg.Reviewer.Command, projectDir)
		emit(p, Event{Step: "reviewer"})
		if r.Findings, r.Missed, err = reviewer.Review(ctx, run, in); err != nil {
			r.Findings, r.Missed, r.ReviewerError = nil, nil, err.Error()
		}
	}
	return r, nil
}

// dropImports toglie gli hunk non dichiarati fatti solo di import; restituisce quanti ne ha tolti.
func dropImports(hs []intent.Hunk) ([]intent.Hunk, int) {
	kept := slices.DeleteFunc(slices.Clone(hs), intent.IsImportOnly)
	return kept, len(hs) - len(kept)
}

// HunkRef è il riferimento di un hunk non dichiarato: "file:start-end".
func HunkRef(h intent.Hunk) string {
	return fmt.Sprintf("%s:%d-%d", h.File, h.Start, h.End)
}

// HunkKey è la chiave di approvazione di un hunk: il riferimento più l'hash del testo, così un contenuto diverso non eredita l'approvazione.
func HunkKey(h intent.Hunk) string { return HunkRef(h) + ":" + sha(h.Text) }

// FindingKey è la chiave di approvazione di una segnalazione: file, riga e prove (le change che la confermano).
// Il testo non entra: il revisore lo riscrive a ogni giro. Senza prove (non approvabile) resta il testo.
func FindingKey(f reviewer.Finding) string {
	if len(f.ConfirmedBy) == 0 {
		return sha(f.File + "|" + f.Text)
	}
	evidence := slices.Clone(f.ConfirmedBy)
	slices.Sort(evidence)
	return sha(f.File + "|" + strconv.Itoa(f.Line) + "|" + strings.Join(evidence, ","))
}

// UntestedKey è la chiave di un endpoint non testato: vale solo per il giro che lo ha visto.
func UntestedKey(n int, endpoint string) string { return fmt.Sprintf("untested:%d:%s", n, endpoint) }

func sha(s string) string {
	sum := sha1.Sum([]byte(s))
	return hex.EncodeToString(sum[:])
}

// diffText riunisce gli hunk di head per il revisore: file:righe, poi le righe +/-.
func diffText(hunks []intent.Hunk) string {
	var b strings.Builder
	for _, h := range hunks {
		fmt.Fprintf(&b, "--- %s:%d-%d\n%s\n", h.File, h.Start, h.End, h.Text)
	}
	if b.Len() > maxDiffBytes {
		return strings.ToValidUTF8(b.String()[:maxDiffBytes], "") + "\n[diff troncato]"
	}
	return b.String()
}

// runBackend riempie r con richieste, risposte e cambiamenti del backend.
func runBackend(ctx context.Context, projectDir, stateDir string, cfg config.Config, env []string, hunks []intent.Hunk, r *Round, p Progress) error {
	emit(p, Event{Step: "base started"})
	// Una pagina che non parte annulla il giro prima di toccare il worktree (PrepareBase).
	if err := ctx.Err(); err != nil {
		return err
	}
	stored, err := rules.Load(stateDir)
	if err != nil {
		return err
	}
	base, err := workspace.PrepareBase(projectDir, cfg)
	if err != nil {
		return err
	}
	reqs, err := generate(ctx, cfg, projectDir, stateDir, env)
	if err != nil {
		// Il backend di head è quello che non parte: il passo "after-code started" porta il messaggio.
		emit(p, Event{Step: "head started", Err: err.Error()})
		return err
	}
	extra, err := gen.LoadExtra(stateDir)
	if err != nil {
		return err
	}
	reqs = append(reqs, extra...)
	// Quattro passaggi di replay (base, base, head, head): il conteggio è cumulativo sul totale.
	pass := 0
	rctx := backend.WithReplayProgress(ctx, func(done int) {
		emit(p, Event{Step: "replay", Done: pass*len(reqs) + min(done, len(reqs)), Total: 4 * len(reqs)})
	})

	logDir := filepath.Join(stateDir, "logs")
	// Solo il lato head registra le righe eseguite: lo shim legge gli hunk da questo file.
	linesPath := filepath.Join(logDir, "head-lines.json")
	if err := writeJSON(linesPath, headLines(projectDir, hunks)); err != nil {
		return err
	}
	headEnv := append(slices.Clone(env), "TRIP_SITTER_LINES="+linesPath)
	base1, baseOpenAPI, err := sideRun(rctx, cfg, backend.Base, base, reqs, env, logDir)
	if err != nil {
		return err
	}
	pass++
	base2, _, err := sideRun(rctx, cfg, backend.Base, base, reqs, env, logDir)
	if err != nil {
		return err
	}
	pass++
	emit(p, Event{Step: "head started"})
	head, headOpenAPI, err := sideRun(rctx, cfg, backend.Head, projectDir, reqs, headEnv, logDir)
	if err != nil {
		emit(p, Event{Step: "head started", Err: err.Error()})
		return err
	}
	pass++
	// La seconda head misura il rumore dei campi nuovi, che la base non ha.
	head2, _, err := sideRun(rctx, cfg, backend.Head, projectDir, reqs, headEnv, logDir)
	if err != nil {
		emit(p, Event{Step: "head started", Err: err.Error()})
		return err
	}
	for i := range head {
		head[i].Lines = relLines(projectDir, head[i].Lines)
	}
	baseTpl, err := gen.Templates(baseOpenAPI)
	if err != nil {
		return fmt.Errorf("base: %w", err)
	}
	headTpl, err := gen.Templates(headOpenAPI)
	if err != nil {
		return fmt.Errorf("head: %w", err)
	}
	r.Endpoints = headTpl

	// Gli endpoint si nominano con i template di head, poi quelli di base (per i rimossi).
	templates := slices.Concat(headTpl, baseTpl)
	endpoints := make(map[string]string, len(reqs))
	for _, q := range reqs {
		endpoints[q.ID] = gen.Endpoint(q.Method, q.Path, templates)
	}
	r.Untested = untested(headTpl, endpoints)
	var compared []model.Change
	for i, q := range reqs {
		ep := endpoints[q.ID]
		if skipCompare(ep, q.Path, baseTpl, headTpl) {
			continue
		}
		compared = append(compared, diff.Compare(ep, base1[i], head[i])...)
	}
	noise := diff.NoisePaths(endpoints, base1, base2)
	maps.Copy(noise, rules.NoiseKeys(stored))
	changes := diff.Filter(compared, noise, diff.NoisePaths(endpoints, head, head2))

	r.Requests, r.Base, r.Head = reqs, base1, head
	r.Changes = append(EndpointChanges(baseTpl, headTpl), changes...)
	// I new-endpoint non passano dal confronto: si collegano alla prima richiesta del loro endpoint.
	for i := range r.Changes {
		c := &r.Changes[i]
		if c.Kind != "new-endpoint" {
			continue
		}
		for _, q := range reqs {
			if endpoints[q.ID] == c.Endpoint {
				c.RequestID = q.ID
				break
			}
		}
	}
	Link(r)
	return nil
}

// generate avvia il backend di head senza shim solo per Schemathesis, poi lo ferma.
func generate(ctx context.Context, cfg config.Config, projectDir, stateDir string, env []string) ([]model.Request, error) {
	if err := backend.ResetDB(ctx, cfg.Backend, projectDir, env); err != nil {
		return nil, err
	}
	logDir := filepath.Join(stateDir, "logs")
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		return nil, err
	}
	logPath := filepath.Join(logDir, "head-gen.log")
	command := strings.ReplaceAll(cfg.Backend.Start, "{port}", strconv.Itoa(cfg.Backend.Port))
	p, err := proc.Start(ctx, filepath.Join(projectDir, cfg.Backend.Dir), command, env, logPath)
	if err != nil {
		return nil, err
	}
	defer func() { _ = p.Stop() }()
	serverURL := "http://127.0.0.1:" + strconv.Itoa(cfg.Backend.Port)
	if err := p.WaitHTTP(ctx, serverURL+cfg.Backend.Health, 30*time.Second); err != nil {
		return nil, fmt.Errorf("head non pronto: %w (log: %s)", err, logPath)
	}
	return gen.Generate(ctx, cfg, serverURL, filepath.Join(stateDir, "gen"), env)
}

// untested: template di head che nessun endpoint di una richiesta raggiunge.
func untested(headTpl []string, endpoints map[string]string) []string {
	hit := make(map[string]bool, len(endpoints))
	for _, ep := range endpoints {
		hit[ep] = true
	}
	var out []string
	for _, t := range headTpl {
		if !hit[t] {
			out = append(out, t)
		}
	}
	return out
}

// skipCompare: niente confronto per gli endpoint solo in head o solo in base (c'è EndpointChanges) e per i metodi non
// dichiarati su un path che esiste da un solo lato (404 contro 405 non dice nulla di più).
func skipCompare(ep, path string, baseTpl, headTpl []string) bool {
	if slices.Contains(baseTpl, ep) {
		return !slices.Contains(headTpl, ep)
	}
	return slices.Contains(headTpl, ep) || hasPath(baseTpl, path) != hasPath(headTpl, path)
}

// hasPath dice se path corrisponde a un template, con qualunque metodo.
func hasPath(templates []string, path string) bool {
	for _, t := range templates {
		m, _, _ := strings.Cut(t, " ")
		if gen.Endpoint(m, path, []string{t}) == t {
			return true
		}
	}
	return false
}

// sideRun replaya reqs su un lato più una GET all'OpenAPI in coda; restituisce le risposte alle reqs e l'OpenAPI.
func sideRun(ctx context.Context, cfg config.Config, side backend.Side, dir string, reqs []model.Request, env []string, logDir string) ([]model.Response, []byte, error) {
	openapi := model.Request{ID: "openapi", Method: http.MethodGet, Path: cfg.Backend.OpenAPI}
	resps, err := backend.Run(ctx, cfg, side, dir, append(slices.Clone(reqs), openapi), env, logDir)
	if err != nil {
		return nil, nil, err
	}
	last := resps[len(resps)-1]
	if last.Status != http.StatusOK {
		return nil, nil, fmt.Errorf("%s: %s risponde %d", side, cfg.Backend.OpenAPI, last.Status)
	}
	return resps[:len(reqs)], last.Body, nil
}

// EndpointChanges: new-endpoint (media) per i template solo in head, removed-endpoint (alta) per quelli solo in base.
func EndpointChanges(baseTpl, headTpl []string) []model.Change {
	var out []model.Change
	for _, ep := range headTpl {
		if !slices.Contains(baseTpl, ep) {
			out = append(out, endpointChange(ep, "new-endpoint", "medium"))
		}
	}
	for _, ep := range baseTpl {
		if !slices.Contains(headTpl, ep) {
			out = append(out, endpointChange(ep, "removed-endpoint", "high"))
		}
	}
	return out
}

func endpointChange(endpoint, kind, relevance string) model.Change {
	return model.Change{Key: diff.Key(endpoint, kind, "", ""), Endpoint: endpoint, Kind: kind, Relevance: relevance}
}

func rank(relevance string) int {
	switch relevance {
	case "high":
		return 0
	case "medium":
		return 1
	}
	return 2
}

// Mark imposta New (chiave assente in prev) e Approved (chiave in approved) sulle change di cur.
func Mark(prev *Round, approved map[string]bool, cur *Round) {
	seen := map[string]bool{}
	if prev != nil {
		for _, c := range prev.Changes {
			seen[c.Key] = true
		}
	}
	for i := range cur.Changes {
		cur.Changes[i].New = !seen[cur.Changes[i].Key]
		cur.Changes[i].Approved = approved[cur.Changes[i].Key]
	}
}

func roundsDir(stateDir string) string { return filepath.Join(stateDir, "rounds") }

func approvedPath(stateDir string) string { return filepath.Join(stateDir, "approved.json") }

// Save scrive il giro in <stateDir>/rounds/<N>.json.
func Save(stateDir string, r *Round) error {
	return writeJSON(filepath.Join(roundsDir(stateDir), strconv.Itoa(r.N)+".json"), r)
}

// Latest restituisce il giro con N più alto; senza giri restituisce nil, nil.
func Latest(stateDir string) (*Round, error) {
	entries, err := os.ReadDir(roundsDir(stateDir))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	latest := -1
	for _, e := range entries {
		if n, err := strconv.Atoi(strings.TrimSuffix(e.Name(), ".json")); err == nil && n > latest {
			latest = n
		}
	}
	if latest < 0 {
		return nil, nil
	}
	data, err := os.ReadFile(filepath.Join(roundsDir(stateDir), strconv.Itoa(latest)+".json"))
	if err != nil {
		return nil, err
	}
	var r Round
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, fmt.Errorf("giro %d: %w", latest, err)
	}
	return &r, nil
}

// Approve aggiunge c ad approved.json (una volta per chiave), con Path normalizzato.
func Approve(stateDir string, c model.Change, round int) error {
	all, err := Approvals(stateDir)
	if err != nil {
		return err
	}
	for _, a := range all {
		if a.Key == c.Key {
			return nil
		}
	}
	all = append(all, model.Approval{Key: c.Key, Endpoint: c.Endpoint, Path: diff.NormalizePath(c.Path), Kind: c.Kind, Round: round})
	return writeJSON(approvedPath(stateDir), all)
}

// Approvals legge approved.json; file assente → nil, nil.
func Approvals(stateDir string) ([]model.Approval, error) {
	data, err := os.ReadFile(approvedPath(stateDir))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var all []model.Approval
	if err := json.Unmarshal(data, &all); err != nil {
		return nil, fmt.Errorf("approved.json: %w", err)
	}
	return all, nil
}

// Approved restituisce le chiavi approvate.
func Approved(stateDir string) (map[string]bool, error) {
	all, err := Approvals(stateDir)
	if err != nil {
		return nil, err
	}
	ok := make(map[string]bool, len(all))
	for _, a := range all {
		ok[a.Key] = true
	}
	return ok, nil
}

func refsPath(stateDir string) string { return filepath.Join(stateDir, "approved-refs.json") }

// ApprovedRefs legge le voci non-change approvate; file assente → nil, nil.
func ApprovedRefs(stateDir string) ([]string, error) {
	data, err := os.ReadFile(refsPath(stateDir))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var refs []string
	if err := json.Unmarshal(data, &refs); err != nil {
		return nil, fmt.Errorf("approved-refs.json: %w", err)
	}
	return refs, nil
}

// ApproveRefs aggiunge le voci non-change ad approved-refs.json, una volta per ref.
func ApproveRefs(stateDir string, refs []string) error {
	all, err := ApprovedRefs(stateDir)
	if err != nil {
		return err
	}
	for _, ref := range refs {
		if !slices.Contains(all, ref) {
			all = append(all, ref)
		}
	}
	return writeJSON(refsPath(stateDir), all)
}

// Revert toglie da approved.json le Key e da approved-refs.json le ref date: l'annullamento di un'approvazione.
func Revert(stateDir string, keys, refs []string) error {
	apps, err := Approvals(stateDir)
	if err != nil {
		return err
	}
	apps = slices.DeleteFunc(apps, func(a model.Approval) bool { return slices.Contains(keys, a.Key) })
	if err := writeJSON(approvedPath(stateDir), apps); err != nil {
		return err
	}
	all, err := ApprovedRefs(stateDir)
	if err != nil {
		return err
	}
	all = slices.DeleteFunc(all, func(ref string) bool { return slices.Contains(refs, ref) })
	return writeJSON(refsPath(stateDir), all)
}

func writeJSON(path string, v any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}
