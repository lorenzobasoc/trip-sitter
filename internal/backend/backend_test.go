package backend

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"trip-sitter/internal/config"
	"trip-sitter/internal/model"
	"trip-sitter/internal/testutil"
	"trip-sitter/internal/workspace"
)

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func checkoutReqs() []model.Request {
	return []model.Request{{
		ID: "r001", Method: "POST", Path: "/checkout",
		Body:   json.RawMessage(`{"items":[{"price":100}]}`),
		Source: "extra",
	}}
}

func TestRunBaseAndHead(t *testing.T) {
	testutil.RequireDeps(t)
	dir := testutil.NewSampleRepo(t)
	cfg, err := config.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	base, err := workspace.PrepareBase(dir, cfg)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Backend.Port = freePort(t)

	rates := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"rate":1}`)
	}))
	t.Cleanup(rates.Close)
	env := append(testutil.BackendEnv(), "RATES_URL="+rates.URL)
	logDir := t.TempDir()

	cases := []struct {
		side  Side
		dir   string
		total string
		calls int
	}{
		{Base, base, `"total":90`, 1},
		{Head, dir, `"total":85`, 2},
	}
	for _, c := range cases {
		resps, err := Run(context.Background(), cfg, c.side, c.dir, checkoutReqs(), env, logDir)
		if err != nil {
			t.Fatalf("%s: %v", c.side, err)
		}
		if len(resps) != 1 || resps[0].RequestID != "r001" || resps[0].Status != http.StatusOK {
			t.Fatalf("%s: resps = %+v", c.side, resps)
		}
		if !strings.Contains(string(resps[0].Body), c.total) {
			t.Fatalf("%s: body = %s, voluto %s", c.side, resps[0].Body, c.total)
		}
		if len(resps[0].Calls) != c.calls {
			t.Fatalf("%s: calls = %+v, voluto %d", c.side, resps[0].Calls, c.calls)
		}
	}
}

func TestRunStartFailureNamesSideAndLog(t *testing.T) {
	testutil.RequireDeps(t)
	dir := testutil.NewSampleRepo(t)
	cfg, err := config.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Backend.Port = freePort(t)
	cfg.Backend.Start = "false"
	logDir := t.TempDir()

	_, err = Run(context.Background(), cfg, Base, dir, checkoutReqs(), testutil.BackendEnv(), logDir)
	if err == nil {
		t.Fatal("nessun errore con start=false")
	}
	if !strings.Contains(err.Error(), "base") || !strings.Contains(err.Error(), filepath.Join(logDir, "base.log")) {
		t.Fatalf("errore = %v, voluti side e log", err)
	}
}

func TestRunPortInUse(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	port := l.Addr().(*net.TCPAddr).Port
	cfg := config.Config{Backend: config.Backend{Port: port, Start: "true"}}

	_, err = Run(context.Background(), cfg, Head, t.TempDir(), checkoutReqs(), nil, t.TempDir())
	if err == nil || !strings.Contains(err.Error(), strconv.Itoa(port)) {
		t.Fatalf("errore = %v, voluto la porta %d", err, port)
	}
}

func TestRunKeepsUserPythonPath(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 non nel PATH")
	}
	mods := t.TempDir()
	if err := os.WriteFile(filepath.Join(mods, "userlib.py"), []byte("X = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{Backend: config.Backend{
		Dir: ".", Port: freePort(t), ResetDB: "true", Health: "/",
		Start: "python3 -c 'import userlib' && python3 -m http.server {port} --bind 127.0.0.1",
	}}
	env := append(slices.Clone(os.Environ()), "PYTHONPATH="+mods)

	if _, err := Run(context.Background(), cfg, Base, t.TempDir(), nil, env, t.TempDir()); err != nil {
		t.Fatalf("il PYTHONPATH dell'utente non arriva al backend: %v", err)
	}
}
