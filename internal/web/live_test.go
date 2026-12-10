package web

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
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
