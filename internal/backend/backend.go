// Package backend riavvia il backend di un lato (base o head), replay delle richieste e raccolta delle capture.
package backend

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"trip-sitter/internal/capture"
	"trip-sitter/internal/config"
	"trip-sitter/internal/model"
	"trip-sitter/internal/proc"
)

type Side string

const (
	Base Side = "base"
	Head Side = "head"
)

// ResetDB esegue cfg.ResetDB nella directory del backend di sideDir.
func ResetDB(ctx context.Context, cfg config.Backend, sideDir string, env []string) error {
	cmd := exec.CommandContext(ctx, "sh", "-c", cfg.ResetDB)
	cmd.Dir = filepath.Join(sideDir, cfg.Dir)
	cmd.Env = env
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("reset_db in %s: %w\n%s", cmd.Dir, err, out)
	}
	return nil
}

// Run riavvia il backend di un lato con lo shim di cattura, replay delle richieste e merge delle capture.
// Log e capture stanno in logDir (<side>.log, <side>-capture.jsonl).
func Run(ctx context.Context, cfg config.Config, side Side, sideDir string, reqs []model.Request, env []string, logDir string) ([]model.Response, error) {
	port := cfg.Backend.Port
	ln, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(port))
	if err != nil {
		return nil, fmt.Errorf("%s: porta %d occupata: %w", side, port, err)
	}
	ln.Close()

	if err := ResetDB(ctx, cfg.Backend, sideDir, env); err != nil {
		return nil, fmt.Errorf("%s: %w", side, err)
	}
	shim, err := capture.ShimDir()
	if err != nil {
		return nil, err
	}
	capFile := filepath.Join(logDir, string(side)+"-capture.jsonl")
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		return nil, err
	}
	_ = os.Remove(capFile)
	logPath := filepath.Join(logDir, string(side)+".log")
	command := strings.ReplaceAll(cfg.Backend.Start, "{port}", strconv.Itoa(port))
	p, err := proc.Start(ctx, filepath.Join(sideDir, cfg.Backend.Dir), command,
		append(slices.Clone(env), "PYTHONPATH="+withShim(env, shim), "TRIP_SITTER_CAPTURE="+capFile), logPath)
	if err != nil {
		return nil, fmt.Errorf("avvio %s: %w (log: %s)", side, err, logPath)
	}

	baseURL := "http://127.0.0.1:" + strconv.Itoa(port)
	if err := p.WaitHTTP(ctx, baseURL+cfg.Backend.Health, 30*time.Second); err != nil {
		_ = p.Stop()
		return nil, fmt.Errorf("backend %s non pronto: %w (log: %s)", side, err, logPath)
	}

	resps, err := Replay(ctx, baseURL, reqs, cfg.Headers)
	_ = p.Stop() // il file di capture è completo solo a processo terminato
	if err != nil {
		return nil, fmt.Errorf("replay %s: %w (log: %s)", side, err, logPath)
	}
	caps, err := capture.Read(capFile)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	capture.Merge(resps, caps)
	return resps, nil
}

// withShim antepone lo shim al PYTHONPATH di env (l'ultimo a parità di nome, come per exec): i moduli dell'utente restano importabili.
func withShim(env []string, shim string) string {
	existing := ""
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "PYTHONPATH="); ok {
			existing = v
		}
	}
	if existing == "" {
		return shim
	}
	return shim + string(os.PathListSeparator) + existing
}

type replayKey struct{}

// WithReplayProgress: fn riceve quante richieste Replay ha già inviato, dopo ognuna.
func WithReplayProgress(ctx context.Context, fn func(done int)) context.Context {
	return context.WithValue(ctx, replayKey{}, fn)
}

// Replay invia le richieste in ordine a baseURL; headers e x-trip-sitter-id vanno su ogni richiesta.
func Replay(ctx context.Context, baseURL string, reqs []model.Request, headers map[string]string) ([]model.Response, error) {
	out := make([]model.Response, 0, len(reqs))
	for _, r := range reqs {
		var body io.Reader
		if r.Body != nil {
			body = bytes.NewReader(r.Body)
		}
		req, err := http.NewRequestWithContext(ctx, r.Method, baseURL+r.Path, body)
		if err != nil {
			return nil, err
		}
		if r.Body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		for k, v := range r.Headers {
			req.Header.Set(k, v)
		}
		req.Header.Set("x-trip-sitter-id", r.ID)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return nil, fmt.Errorf("%s %s: %w", r.Method, r.Path, err)
		}
		b, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			return nil, err
		}
		out = append(out, model.Response{RequestID: r.ID, Status: resp.StatusCode, Body: b})
		if fn, ok := ctx.Value(replayKey{}).(func(int)); ok {
			fn(len(out))
		}
	}
	return out, nil
}
