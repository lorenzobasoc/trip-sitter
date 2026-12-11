package web

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"trip-sitter/internal/review"
)

// liveAt avvia un Live su una porta libera (listenAddr di default non si tocca nei test).
func liveAt(t *testing.T, ctx context.Context, stateDir string) *Live {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	old := listenAddr
	listenAddr = ln.Addr().String()
	ln.Close()
	t.Cleanup(func() { listenAddr = old })
	l, err := StartLive(ctx, stateDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(l.Close)
	return l
}

type progressBody struct {
	Steps []struct {
		Step  string `json:"step"`
		State string `json:"state"`
		Done  int    `json:"done"`
		Total int    `json:"total"`
	} `json:"steps"`
	Ready bool `json:"ready"`
}

func TestLiveServesLoadingBeforeRound(t *testing.T) {
	l := liveAt(t, context.Background(), t.TempDir())
	body := do(t, l, http.MethodGet, "/", "").Body.String()
	for _, want := range []string{"ROUND 1 IN PROGRESS", "/static/loading.js", "usually about 25 seconds"} {
		if !strings.Contains(body, want) {
			t.Errorf("pagina di caricamento senza %q", want)
		}
	}
}

func TestLiveProgressJSON(t *testing.T) {
	l := liveAt(t, context.Background(), t.TempDir())
	l.Progress(review.Event{Step: "base started"})
	l.Progress(review.Event{Step: "replay", Done: 3, Total: 10})
	var got progressBody
	if err := json.Unmarshal([]byte(do(t, l, http.MethodGet, "/api/progress", "").Body.String()), &got); err != nil {
		t.Fatal(err)
	}
	if got.Ready || len(got.Steps) != 5 {
		t.Fatalf("progress = %+v", got)
	}
	if got.Steps[0].State != "done" || got.Steps[1].State != "run" || got.Steps[1].Done != 3 || got.Steps[1].Total != 10 || got.Steps[2].State != "wait" {
		t.Fatalf("stati = %+v", got.Steps)
	}
}

func TestLiveSwitchesToReviewWhenServed(t *testing.T) {
	r, stateDir := testRound(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	l := liveAt(t, ctx, stateDir)
	done := make(chan error, 1)
	go func() {
		_, err := l.Serve(r, nil)
		done <- err
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		var got progressBody
		_ = json.Unmarshal([]byte(do(t, l, http.MethodGet, "/api/progress", "").Body.String()), &got)
		if got.Ready {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("Serve non ha portato il Live a pronto")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if body := do(t, l, http.MethodGet, "/", "").Body.String(); strings.Contains(body, "loading.js") {
		t.Fatal("dopo Serve la radice è ancora la pagina di caricamento")
	}
	cancel()
	if err := <-done; err == nil {
		t.Fatal("Serve con contesto annullato deve restituire l'errore")
	}
}

func TestLoadingPageReducedMotionFallback(t *testing.T) {
	l := liveAt(t, context.Background(), t.TempDir())
	if body := do(t, l, http.MethodGet, "/", "").Body.String(); !strings.Contains(body, "prefers-reduced-motion") {
		t.Fatal("la pagina di caricamento non ha il ramo prefers-reduced-motion")
	}
}

func TestLiveListenFailureMessage(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	old := listenAddr
	listenAddr = ln.Addr().String()
	t.Cleanup(func() { listenAddr = old })
	_, err = StartLive(context.Background(), t.TempDir())
	if err == nil || !strings.Contains(err.Error(), listenAddr) || !strings.Contains(err.Error(), "un'altra istanza") {
		t.Fatalf("errore = %v; voluto la porta e 'un'altra istanza'", err)
	}
}

// stepStates legge gli stati dei passi da GET /api/progress.
func stepStates(t *testing.T, l *Live) map[string]string {
	t.Helper()
	var got progressBody
	if err := json.Unmarshal([]byte(do(t, l, http.MethodGet, "/api/progress", "").Body.String()), &got); err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, s := range got.Steps {
		out[s.Step] = s.State
	}
	return out
}

// Con tre passaggi di replay (base, base, head) i passi non tornano indietro: un fatto non torna in corsa.
func TestLiveNoStepGoesBackToRun(t *testing.T) {
	l := liveAt(t, context.Background(), t.TempDir())
	seq := []review.Event{
		{Step: "base started"},
		{Step: "replay", Done: 2, Total: 9},
		{Step: "replay", Done: 5, Total: 9},
		{Step: "head started"},
		{Step: "replay", Done: 7, Total: 9},
		{Step: "reviewer"},
	}
	prev := stepStates(t, l)
	for _, e := range seq {
		l.Progress(e)
		cur := stepStates(t, l)
		for name, was := range prev {
			if was == "done" && cur[name] != "done" {
				t.Fatalf("dopo %q il passo %q è passato da done a %s", e.Step, name, cur[name])
			}
		}
		prev = cur
	}
	if st := stepStates(t, l); st["head started"] != "done" || st["replay"] != "done" {
		t.Fatalf("a fine giro head = %s, replay = %s", st["head started"], st["replay"])
	}
}

// head started non chiude il replay: il replay chiude quando parte il revisore.
func TestLiveHeadStartedKeepsReplayRunning(t *testing.T) {
	l := liveAt(t, context.Background(), t.TempDir())
	l.Progress(review.Event{Step: "base started"})
	l.Progress(review.Event{Step: "replay", Done: 1, Total: 9})
	l.Progress(review.Event{Step: "head started"})
	if st := stepStates(t, l); st["replay"] != "run" || st["head started"] != "run" {
		t.Fatalf("dopo head started: replay = %s, head = %s", st["replay"], st["head started"])
	}
}

func TestLiveRedirectsOtherPathsToRoot(t *testing.T) {
	l := liveAt(t, context.Background(), t.TempDir())
	rec := do(t, l, http.MethodGet, "/tests", "")
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/" {
		t.Fatalf("GET /tests = %d, Location %q; voluto 302 a /", rec.Code, rec.Header().Get("Location"))
	}
}

// La pagina di caricamento non deve dichiarare nomi di base/head nell'interfaccia.
func TestLoadingLabelsAvoidBaseHead(t *testing.T) {
	l := liveAt(t, context.Background(), t.TempDir())
	js := do(t, l, http.MethodGet, "/static/loading.js", "").Body.String()
	for _, bad := range []string{"base backend", "head backend"} {
		if strings.Contains(js, bad) {
			t.Errorf("loading.js contiene %q", bad)
		}
	}
	if !strings.Contains(js, "preparing before-code and traffic") || !strings.Contains(js, "after-code started") {
		t.Error("etichette before/after mancanti in loading.js")
	}
}

// Un nome di host che non è il server (DNS rebinding) non arriva né alle pagine né alle API; localhost con la porta sì.
func TestLiveRejectsForeignHost(t *testing.T) {
	l := liveAt(t, context.Background(), t.TempDir())
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		req := httptest.NewRequest(method, "/api/decision", strings.NewReader(`{"round":1,"decision":"approved"}`))
		req.Host = "evil.example"
		rec := httptest.NewRecorder()
		l.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s con Host evil.example = %d, atteso 403", method, rec.Code)
		}
	}
	_, port, _ := net.SplitHostPort(l.ln.Addr().String())
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Host = "localhost:" + port
	rec := httptest.NewRecorder()
	l.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("GET con Host localhost:%s = %d, atteso 200", port, rec.Code)
	}
	if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "frame-ancestors 'self'") {
		t.Errorf("Content-Security-Policy = %q, atteso frame-ancestors 'self'", csp)
	}
}
