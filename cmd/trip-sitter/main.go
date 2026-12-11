package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"trip-sitter/internal/agent"
	"trip-sitter/internal/config"
	"trip-sitter/internal/evidence"
	"trip-sitter/internal/model"
	"trip-sitter/internal/preview"
	"trip-sitter/internal/review"
	"trip-sitter/internal/web"
	"trip-sitter/internal/workspace"
)

const defaultConfig = `{
  "base_ref": "HEAD",
  "copy_files": [".env"],
  "backend": {
    "dir": "backend",
    "start": "uvicorn app.main:app --port {port}"
  },
  "frontend": {
    "dir": "frontend",
    "components": "src/components"
  }
}
`

var excludeLines = []string{".trip-sitter/", ".trip-sitter-preview/"}

// settingsSnippet va in .claude/settings.json; init non lo scrive da solo.
const settingsSnippet = `{
  "hooks": {
    "Stop": [
      {
        "hooks": [
          { "type": "command", "command": "trip-sitter review --hook", "timeout": 1800 }
        ]
      }
    ],
    "PostToolUse": [
      {
        "matcher": "Bash",
        "hooks": [
          { "type": "command", "command": "trip-sitter hook post-tool-use" }
        ]
      }
    ],
    "PostToolUseFailure": [
      {
        "matcher": "Bash",
        "hooks": [
          { "type": "command", "command": "trip-sitter hook post-tool-use" }
        ]
      }
    ]
  }
}`

const mcpCommand = "claude mcp add trip-sitter -- trip-sitter mcp"

func main() {
	cmd := ""
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	switch cmd {
	case "init":
		if err := runInit(".", os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, "errore:", err)
			os.Exit(1)
		}
	case "mcp":
		if err := runMCP(); err != nil {
			fmt.Fprintln(os.Stderr, "errore:", err)
			os.Exit(1)
		}
	case "review":
		hook := false
		switch {
		case len(os.Args) == 2:
		case len(os.Args) == 3 && os.Args[2] == "--hook":
			hook = true
		default:
			fmt.Fprintln(os.Stderr, "uso: trip-sitter review [--hook]")
			os.Exit(2)
		}
		if err := runReviewCmd(hook); err != nil {
			fmt.Fprintln(os.Stderr, "errore:", err)
			os.Exit(1)
		}
	case "hook":
		if len(os.Args) != 3 || os.Args[2] != "post-tool-use" {
			fmt.Fprintln(os.Stderr, "uso: trip-sitter hook post-tool-use")
			os.Exit(2)
		}
		dir, err := projectDir()
		if err != nil {
			fmt.Fprintln(os.Stderr, "trip-sitter hook post-tool-use:", err)
			os.Exit(0)
		}
		os.Exit(runHookPostToolUse(dir, os.Stdin, os.Stderr))
	default:
		fmt.Fprintln(os.Stderr, "uso: trip-sitter init | review [--hook] | mcp | hook post-tool-use")
		os.Exit(2)
	}
}

// projectDir è la root del progetto: CLAUDE_PROJECT_DIR se Claude Code la passa
// (gli hook partono nella cwd corrente dell'agente, es. frontend/), altrimenti la directory corrente.
func projectDir() (string, error) {
	if d := os.Getenv("CLAUDE_PROJECT_DIR"); d != "" {
		return d, nil
	}
	return filepath.Abs(".")
}

// reviewContext è annullato da Ctrl+C: chiude la pagina e le anteprime.
func reviewContext() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
}

// runReviewCmd esegue `review` (o `review --hook`) sulla root del progetto; Ctrl+C chiude la pagina e le anteprime.
func runReviewCmd(hook bool) error {
	sigCtx, stop := reviewContext()
	defer stop()
	ctx, cancel := context.WithCancel(sigCtx)
	defer cancel()
	dir, err := projectDir()
	if err != nil {
		return err
	}
	sess := &liveSession{ctx: ctx, cancel: cancel, dir: dir, stderr: os.Stderr}
	defer sess.close()
	err = runReview(ctx, dir, hook, os.Stdin, os.Stdout, os.Stderr, sess)
	if err != nil && sess.failed {
		if hook {
			// La pagina fa polling ogni 300ms: il server resta su per un secondo, così l'errore arriva prima della chiusura.
			time.Sleep(time.Second)
		} else {
			// Il backend di head non è partito: la pagina di caricamento resta con il messaggio finché non si ferma (Ctrl+C).
			fmt.Fprintf(os.Stderr, "%v\nla pagina resta aperta con l'errore: Ctrl+C per chiuderla\n", err)
			<-ctx.Done()
		}
	}
	if sess.err != nil {
		return sess.err
	}
	return err
}

// runReview esegue un giro su dir. Con hook delega a agent.StopHook; senza, stampa la decisione su stdout.
func runReview(ctx context.Context, dir string, hook bool, stdin io.Reader, stdout, stderr io.Writer, sess agent.Session) error {
	if hook {
		return agent.StopHook(ctx, dir, stdin, stdout, sess)
	}
	cfg, err := config.Load(dir)
	if err != nil {
		return err
	}
	r, err := review.RunProgress(ctx, dir, cfg, os.Environ(), sess.Progress)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := review.Save(filepath.Join(dir, ".trip-sitter"), r); err != nil {
		return err
	}
	decision, err := sess.Serve(r)
	if err != nil {
		return err
	}
	fmt.Fprintln(stdout, "decisione:", decision)
	return nil
}

// liveSession è la pagina di un giro in questo processo. Parte al primo passo (o alla decisione): la pagina di
// caricamento e il browser si aprono prima che il giro finisca. Se la pagina non parte il giro si annulla.
type liveSession struct {
	ctx    context.Context
	cancel context.CancelFunc
	dir    string
	stderr io.Writer
	live   *web.Live
	err    error
	failed bool // un passo del giro ha riportato un errore: la pagina lo mostra
}

// start avvia la pagina una volta e apre il browser; true se la pagina è attiva.
func (s *liveSession) start() bool {
	if s.live != nil || s.err != nil {
		return s.live != nil
	}
	live, err := web.StartLive(s.ctx, filepath.Join(s.dir, ".trip-sitter"))
	if err != nil {
		s.err = err
		s.cancel()
		return false
	}
	s.live = live
	if err := exec.Command("open", live.URL()).Run(); err != nil {
		fmt.Fprintf(s.stderr, "avviso: browser non aperto, apri %s a mano (%v)\n", live.URL(), err)
	}
	return true
}

// Progress mostra un passo del giro nella pagina di caricamento.
func (s *liveSession) Progress(e review.Event) {
	if s.start() {
		s.live.Progress(e)
		s.failed = s.failed || e.Err != ""
	}
}

// Serve avvia le anteprime, poi passa la pagina alla review e attende la decisione.
// Le anteprime si fermano al ritorno. Un'anteprima che non parte non ferma il giro: la card Frontend lo dice.
func (s *liveSession) Serve(r *review.Round) (string, error) {
	if !s.start() {
		return "", s.err
	}
	s.live.Progress(review.Event{Step: "components and preview"})
	pv, stop := startPreviews(s.ctx, s.dir, r, s.stderr)
	defer stop()
	return s.live.Serve(r, pv)
}

func (s *liveSession) close() {
	if s.live != nil {
		s.live.Close()
	}
}

// startPreviews avvia l'anteprima di base e quella di head dei componenti toccati. Il base non riceve i componenti
// nuovi (preview.BaseComponents). Se una anteprima non parte, l'altra parte lo stesso: stop ferma i processi avviati.
func startPreviews(ctx context.Context, dir string, r *review.Round, stderr io.Writer) (pv web.Previews, stop func()) {
	pv, stop = web.Previews{}, func() {}
	if len(r.Components) == 0 {
		return pv, stop
	}
	stateDir := filepath.Join(dir, ".trip-sitter")
	cfg, err := config.Load(dir)
	if err != nil {
		fmt.Fprintf(stderr, "avviso: anteprime non avviate (%v)\n", err)
		return pv, stop
	}
	isNew := map[string]bool{}
	for _, a := range r.Affected {
		isNew[a.Name] = a.New
	}
	headComps := make(map[string]map[string]preview.Scenario, len(r.Components))
	for _, c := range r.Components {
		sc, err := preview.LoadFixtures(stateDir, c)
		if err != nil {
			fmt.Fprintf(stderr, "avviso: anteprime non avviate (%v)\n", err)
			return pv, stop
		}
		headComps[c] = sc
	}
	logDir := filepath.Join(stateDir, "logs")
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		fmt.Fprintf(stderr, "avviso: anteprime non avviate (%v)\n", err)
		return pv, stop
	}
	type side struct {
		name, dir string
		slot      int // 0 base, 1 head: indice dell'URL in web.Previews
		comps     map[string]map[string]preview.Scenario
		port      int
		recorded  []model.Response
	}
	var sides []side
	if baseDir, err := workspace.PrepareBase(dir, cfg); err != nil {
		fmt.Fprintf(stderr, "avviso: anteprima base non avviata (%v)\n", err)
	} else {
		sides = append(sides, side{"base", filepath.Join(baseDir, cfg.Frontend.Dir), 0, preview.BaseComponents(headComps, isNew), cfg.Frontend.Ports[0], r.Base})
	}
	sides = append(sides, side{"head", filepath.Join(dir, cfg.Frontend.Dir), 1, headComps, cfg.Frontend.Ports[1], r.Head})
	var procs []func()
	stop = func() {
		for _, p := range procs {
			p()
		}
	}
	urls := make(map[string][2]string, len(r.Components))
	for _, side := range sides {
		if err := preview.WriteHarness(side.dir, side.comps, byRequest(side.recorded), r.Requests); err != nil {
			fmt.Fprintf(stderr, "avviso: anteprima %s non avviata (%v)\n", side.name, err)
			continue
		}
		p, err := preview.Start(ctx, side.dir, side.port, filepath.Join(logDir, "preview-"+side.name+".log"))
		if err != nil {
			fmt.Fprintf(stderr, "avviso: anteprima %s non avviata (%v)\n", side.name, err)
			continue
		}
		procs = append(procs, func() { _ = p.Stop() })
		for name := range side.comps {
			u := urls[name]
			u[side.slot] = fmt.Sprintf("http://127.0.0.1:%d/?component=%s", side.port, name)
			urls[name] = u
		}
	}
	for name, u := range urls {
		pv[name] = u
	}
	return pv, stop
}

// byRequest indicizza le risposte per RequestID.
func byRequest(resps []model.Response) map[string]model.Response {
	m := make(map[string]model.Response, len(resps))
	for _, resp := range resps {
		m[resp.RequestID] = resp
	}
	return m
}

// runHookPostToolUse registra il comando Bash dell'agente. Ritorna sempre 0: gli errori vanno solo su stderr.
// Con TRIP_SITTER_REVIEWER=1 (il revisore AI) non registra nulla.
func runHookPostToolUse(projectDir string, stdin io.Reader, stderr io.Writer) int {
	if os.Getenv("TRIP_SITTER_REVIEWER") == "1" {
		_, _ = io.Copy(io.Discard, stdin)
		return 0
	}
	if err := evidence.Record(filepath.Join(projectDir, ".trip-sitter"), stdin); err != nil {
		fmt.Fprintln(stderr, "trip-sitter hook post-tool-use:", err)
	}
	return 0
}

// runMCP serve il server MCP su stdio, con lo stato della root del progetto.
func runMCP() error {
	dir, err := projectDir()
	if err != nil {
		return err
	}
	return agent.NewMCPServer(filepath.Join(dir, ".trip-sitter")).Run(context.Background(), &mcp.StdioTransport{})
}

// runInit crea .trip-sitter.json (se manca) e esclude lo stato del tool da git.
func runInit(dir string, out io.Writer) error {
	exclude, err := exec.Command("git", "-C", dir, "rev-parse", "--path-format=absolute", "--git-path", "info/exclude").Output()
	if err != nil {
		return fmt.Errorf("%s non è un repository git: esegui `git init` prima", dir)
	}
	excludePath := strings.TrimSpace(string(exclude))

	cfgPath := filepath.Join(dir, config.FileName)
	if _, err := os.Stat(cfgPath); os.IsNotExist(err) {
		if err := os.WriteFile(cfgPath, []byte(defaultConfig), 0o644); err != nil {
			return err
		}
		fmt.Fprintf(out, "creato %s\n", cfgPath)
	} else {
		fmt.Fprintf(out, "%s esiste già, non lo modifico\n", cfgPath)
	}

	if err := os.MkdirAll(filepath.Dir(excludePath), 0o755); err != nil {
		return err
	}
	cur, err := os.ReadFile(excludePath)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	have := map[string]bool{}
	for _, l := range strings.Split(string(cur), "\n") {
		have[strings.TrimSpace(l)] = true
	}
	add := ""
	for _, l := range excludeLines {
		if !have[l] {
			add += l + "\n"
		}
	}
	if add != "" {
		if len(cur) > 0 && !strings.HasSuffix(string(cur), "\n") {
			add = "\n" + add
		}
		f, err := os.OpenFile(excludePath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			return err
		}
		defer f.Close()
		if _, err := f.WriteString(add); err != nil {
			return err
		}
	}

	fmt.Fprintf(out, "\nAggiungi a .claude/settings.json (non lo modifico):\n%s\n", settingsSnippet)
	fmt.Fprintf(out, "\nRegistra il server MCP:\n  %s\n", mcpCommand)
	return nil
}
