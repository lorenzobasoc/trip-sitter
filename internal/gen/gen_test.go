package gen

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"trip-sitter/internal/backend"
	"trip-sitter/internal/config"
	"trip-sitter/internal/proc"
	"trip-sitter/internal/testutil"
)

func TestEndpoint(t *testing.T) {
	templates := []string{"GET /users/{id}"}
	cases := []struct {
		method, path, want string
	}{
		{"GET", "/users/abc?x=1", "GET /users/{id}"},
		{"GET", "/nope?x=1", "GET /nope"},
		{"POST", "/users/abc", "POST /users/abc"},
	}
	for _, c := range cases {
		if got := Endpoint(c.method, c.path, templates); got != c.want {
			t.Errorf("Endpoint(%s, %s) = %q, voluto %q", c.method, c.path, got, c.want)
		}
	}
}

func TestTemplates(t *testing.T) {
	openapi := []byte(`{"openapi":"3.1.0","paths":{"/users":{"get":{}},"/users/{id}":{"get":{},"delete":{}},"/health":{"parameters":[],"get":{}}}}`)
	got, err := Templates(openapi)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"DELETE /users/{id}", "GET /health", "GET /users", "GET /users/{id}"}
	if !slices.Equal(got, want) {
		t.Fatalf("Templates = %q, voluto %q", got, want)
	}
}

func TestLoadExtraMissing(t *testing.T) {
	reqs, err := LoadExtra(t.TempDir())
	if err != nil || reqs != nil {
		t.Fatalf("LoadExtra = %v, %v; voluto nil, nil", reqs, err)
	}
}

func TestLoadExtra(t *testing.T) {
	dir := t.TempDir()
	data := `[{"method":"POST","path":"/checkout","body":{"items":[{"price":100}]}}]`
	if err := os.WriteFile(filepath.Join(dir, "requests.json"), []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
	reqs, err := LoadExtra(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(reqs) != 1 || reqs[0].ID != "x001" || reqs[0].Source != "extra" || reqs[0].Path != "/checkout" || string(reqs[0].Body) != `{"items":[{"price":100}]}` {
		t.Fatalf("LoadExtra = %+v", reqs)
	}
}

// startHead avvia il backend di head (con RequireDeps già verificato) e ne restituisce config e URL.
func startHead(t *testing.T) (config.Config, string) {
	t.Helper()
	dir := testutil.NewSampleRepo(t)
	cfg, err := config.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	cfg.Backend.Port = port

	ctx := context.Background()
	env := testutil.BackendEnv()
	if err := backend.ResetDB(ctx, cfg.Backend, dir, env); err != nil {
		t.Fatal(err)
	}
	command := strings.ReplaceAll(cfg.Backend.Start, "{port}", strconv.Itoa(port))
	p, err := proc.Start(ctx, filepath.Join(dir, cfg.Backend.Dir), command, env, filepath.Join(t.TempDir(), "head.log"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Stop() })
	serverURL := "http://127.0.0.1:" + strconv.Itoa(port)
	if err := proc.WaitHTTP(ctx, serverURL+cfg.Backend.Health, 30*time.Second); err != nil {
		t.Fatal(err)
	}
	return cfg, serverURL
}

func TestGenerateSample(t *testing.T) {
	testutil.RequireDeps(t)
	cfg, serverURL := startHead(t)

	reqs, err := Generate(context.Background(), cfg, serverURL, t.TempDir(), testutil.BackendEnv())
	if err != nil {
		t.Fatal(err)
	}
	coupons := false
	for i, r := range reqs {
		if want := fmt.Sprintf("r%03d", i+1); r.ID != want {
			t.Fatalf("ID = %s, voluto %s", r.ID, want)
		}
		if r.Source != "schemathesis" {
			t.Fatalf("Source = %s", r.Source)
		}
		if strings.HasPrefix(r.Path, "/coupons") {
			coupons = true
		}
	}
	if !coupons {
		t.Fatalf("nessuna richiesta a /coupons tra %d richieste", len(reqs))
	}
}

// Schemathesis finto: scrive un HAR fisso e salva gli argomenti ricevuti.
const fakeSchemathesis = `#!/bin/sh
echo "$@" > args.txt
while [ $# -gt 0 ]; do [ "$1" = --report-har-path ] && har="$2"; shift; done
cat > "$har" <<'HAR'
{"log":{"entries":[
 {"request":{"method":"POST","url":"http://x/checkout","postData":{"text":"{\"items\":[]}"}}},
 {"request":{"method":"POST","url":"http://x/checkout","postData":{"text":"items=1"}}}
]}}
HAR
`

func TestGenerateSeedAndNonJSONBody(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "schemathesis"), []byte(fakeSchemathesis), 0o755); err != nil {
		t.Fatal(err)
	}
	out := t.TempDir()
	cfg := config.Config{Backend: config.Backend{OpenAPI: "/openapi.json", MaxExamples: 5}}
	reqs, err := Generate(context.Background(), cfg, "http://x", out, []string{"PATH=" + bin + ":/usr/bin:/bin"})
	if err != nil {
		t.Fatal(err)
	}
	if len(reqs) != 1 || string(reqs[0].Body) != `{"items":[]}` {
		t.Fatalf("voluta solo la richiesta con body JSON, ottenuto %+v", reqs)
	}
	args, _ := os.ReadFile(filepath.Join(out, "args.txt"))
	if !strings.Contains(string(args), "--seed") {
		t.Fatalf("manca --seed negli argomenti: %s", args)
	}
}
