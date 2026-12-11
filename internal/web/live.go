package web

import (
	"context"
	"encoding/json"
	"fmt"
	"html/template"
	"net"
	"net/http"
	"slices"
	"sync"
	"time"

	"trip-sitter/internal/review"
)

// listenAddr è dove ascolta la review; i test lo sostituiscono con una porta libera.
var listenAddr = "127.0.0.1:18100"

var loadingTmpl = template.Must(template.ParseFS(templatesFS, "templates/loading.html"))

// liveSteps sono i passi della pagina di caricamento, nell'ordine in cui partono.
var liveSteps = []string{"base started", "replay", "head started", "reviewer", "components and preview"}

// step è un passo della pagina: state è wait, run, done, skip o fail.
type step struct {
	Step  string `json:"step"`
	State string `json:"state"`
	Done  int    `json:"done"`
	Total int    `json:"total"`
	Err   string `json:"err,omitempty"`
}

// Live è il server della review: ascolta prima del giro e mostra la pagina di caricamento; poi passa alle pagine di review.
type Live struct {
	ctx      context.Context
	stateDir string
	round    int
	ln       net.Listener
	srv      *http.Server
	loading  http.Handler
	closed   chan struct{}
	once     sync.Once

	mu     sync.Mutex
	steps  []step
	review http.Handler // nil finché il giro non è finito
}

// StartLive ascolta su listenAddr e mostra la pagina di caricamento. Con ctx annullato il server si chiude.
func StartLive(ctx context.Context, stateDir string) (*Live, error) {
	ln, err := net.Listen("tcp", listenAddr)
	if err != nil {
		return nil, fmt.Errorf("la porta %s è occupata: un'altra istanza di trip-sitter è attiva (%w)", listenAddr, err)
	}
	prev, err := review.Latest(stateDir)
	if err != nil {
		ln.Close()
		return nil, err
	}
	l := &Live{ctx: ctx, stateDir: stateDir, round: 1, ln: ln, closed: make(chan struct{})}
	if prev != nil {
		l.round = prev.N + 1
	}
	for _, name := range liveSteps {
		l.steps = append(l.steps, step{Step: name, State: "wait"})
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", l.loadingPage)
	mux.Handle("GET /static/", http.FileServerFS(staticFS))
	mux.Handle("GET /", http.RedirectHandler("/", http.StatusFound))
	l.loading = mux
	l.srv = &http.Server{Handler: l, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = l.srv.Serve(ln) }()
	go func() {
		select {
		case <-ctx.Done():
			l.Close()
		case <-l.closed:
		}
	}()
	return l, nil
}

// URL è la radice della review su questo server.
func (l *Live) URL() string { return "http://" + l.ln.Addr().String() + "/" }

// ServeHTTP: /api/progress sempre; le altre rotte vanno alla pagina di caricamento, poi alla review.
// Solo l'indirizzo del server o localhost con la sua porta: un altro nome di host è DNS rebinding. La pagina non si
// incorpora da altri siti (le anteprime dei componenti sono altre porte e parlano con la pagina via postMessage).
func (l *Live) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	_, port, _ := net.SplitHostPort(l.ln.Addr().String())
	if req.Host != l.ln.Addr().String() && req.Host != net.JoinHostPort("localhost", port) {
		http.Error(w, "forbidden host", http.StatusForbidden)
		return
	}
	w.Header().Set("Content-Security-Policy", "frame-ancestors 'self'")
	l.mu.Lock()
	rv := l.review
	l.mu.Unlock()
	switch {
	case req.URL.Path == "/api/progress":
		l.progress(w)
	case rv != nil:
		rv.ServeHTTP(w, req)
	default:
		l.loading.ServeHTTP(w, req)
	}
}

func (l *Live) loadingPage(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = loadingTmpl.Execute(w, l.round)
}

// progress dice alla pagina i passi e se la review è pronta (GET /api/progress).
func (l *Live) progress(w http.ResponseWriter) {
	l.mu.Lock()
	v := struct {
		Steps []step `json:"steps"`
		Ready bool   `json:"ready"`
	}{slices.Clone(l.steps), l.review != nil}
	l.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// Progress aggiorna la pagina con un passo del giro. Un passo fatto non torna in corsa.
// head started non chiude il replay (il replay continua sul head); un replay chiude un head started in corso.
func (l *Live) Progress(e review.Event) {
	l.mu.Lock()
	defer l.mu.Unlock()
	i := slices.IndexFunc(l.steps, func(s step) bool { return s.Step == e.Step })
	// Un passo fatto non torna in corsa, ma un errore arriva anche su un passo già chiuso dal replay.
	if i < 0 || (l.steps[i].State == "done" && e.Err == "") {
		return
	}
	switch e.Step {
	case "head started":
		l.settle(i, "replay")
	case "replay":
		l.settle(i, "")
		if h := slices.IndexFunc(l.steps, func(s step) bool { return s.Step == "head started" }); h >= 0 && l.steps[h].State == "run" {
			l.steps[h].State = "done"
		}
	default:
		l.settle(i, "")
	}
	s := &l.steps[i]
	s.State, s.Done, s.Total, s.Err = "run", e.Done, e.Total, e.Err
	if e.Err != "" {
		s.State = "fail"
	}
}

// settle chiude i passi prima di upto (salvo keep): quelli in corso diventano fatti, quelli mai partiti saltati. Il chiamante tiene l.mu.
func (l *Live) settle(upto int, keep string) {
	for j := range upto {
		if l.steps[j].Step == keep {
			continue
		}
		switch l.steps[j].State {
		case "run":
			l.steps[j].State = "done"
		case "wait":
			l.steps[j].State = "skip"
		}
	}
}

// Serve passa alle pagine di review, attende la decisione e chiude il server. Con ctx annullato un'approvazione in attesa si toglie.
func (l *Live) Serve(r *review.Round, pv Previews) (string, error) {
	decided := make(chan string, 1)
	s := newServer(l.stateDir, r, pv, decided)
	l.mu.Lock()
	l.settle(len(l.steps), "")
	l.review = s.routes()
	l.mu.Unlock()

	var decision string
	var err error
	select {
	case decision = <-decided:
	case <-l.ctx.Done():
		// Ctrl+C: un'approvazione ancora in attesa non deve più essere scritta dopo la chiusura.
		s.abort()
		select {
		case decision = <-decided: // la decisione era già consegnata
		default:
			err = l.ctx.Err()
		}
	}
	l.Close()
	return decision, err
}

// Close chiude il server e aspetta le richieste in corso. Si può chiamare più volte.
func (l *Live) Close() {
	l.once.Do(func() {
		close(l.closed)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = l.srv.Shutdown(ctx)
	})
}
