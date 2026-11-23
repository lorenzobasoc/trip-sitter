package capture

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"trip-sitter/internal/config"
	"trip-sitter/internal/model"
	"trip-sitter/internal/testutil"
	"trip-sitter/internal/workspace"
)

func TestShimCapturesCheckout(t *testing.T) {
	rates := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"rate":1}`)
	}))
	t.Cleanup(rates.Close)

	c := checkoutCapture(t, rates.URL, "r001", nil)
	if len(c.Calls) != 1 {
		t.Fatalf("calls = %+v, voluto 1", c.Calls)
	}
	if c.Calls[0].Status != 200 || c.Calls[0].Method != "GET" || !strings.HasSuffix(c.Calls[0].URL, "/rate") {
		t.Fatalf("call = %+v", c.Calls[0])
	}
	found := false
	for _, q := range c.Queries {
		if strings.Contains(q, "SELECT") || strings.Contains(q, "INSERT") {
			found = true
		}
	}
	if !found {
		t.Fatalf("queries = %q, voluto SELECT o INSERT", c.Queries)
	}
}

// Servizio dei tassi giù: la connessione viene rifiutata, il checkout va comunque a 200
// (pricing.py ignora l'errore), ma la chiamata deve restare registrata con status 0.
func TestShimRecordsCallWithoutResponse(t *testing.T) {
	ratesURL := "http://127.0.0.1:" + strconv.Itoa(freePort(t)) // porta appena chiusa
	c := checkoutCapture(t, ratesURL, "r002", nil)
	if len(c.Calls) != 1 {
		t.Fatalf("calls = %+v, voluto 1 con status 0", c.Calls)
	}
	if c.Calls[0].Status != 0 || c.Calls[0].Method != "GET" || !strings.HasSuffix(c.Calls[0].URL, "/rate") {
		t.Fatalf("call = %+v", c.Calls[0])
	}
}

// TestShimRecordsChangedLines: con TRIP_SITTER_LINES il shim registra le righe di pricing.py
// eseguite dalla richiesta; seed.py non viene eseguito e non deve comparire.
func TestShimRecordsChangedLines(t *testing.T) {
	rates := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"rate":1}`)
	}))
	t.Cleanup(rates.Close)

	var pricing, seed string
	var observed []int
	c := checkoutCapture(t, rates.URL, "r003", func(backend string) []string {
		pricing = filepath.Join(backend, "app", "pricing.py")
		seed = filepath.Join(backend, "seed.py")
		data, err := os.ReadFile(pricing)
		if err != nil {
			t.Fatal(err)
		}
		for i := 1; i <= strings.Count(string(data), "\n"); i++ {
			observed = append(observed, i)
		}
		lines, err := json.Marshal(map[string][]int{pricing: observed, seed: observed})
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(t.TempDir(), "lines.json")
		if err := os.WriteFile(path, lines, 0o644); err != nil {
			t.Fatal(err)
		}
		return []string{"TRIP_SITTER_LINES=" + path}
	})
	if len(c.Lines[pricing]) == 0 {
		t.Fatalf("lines = %+v, voluto righe di pricing.py", c.Lines)
	}
	in := map[int]bool{}
	for _, l := range observed {
		in[l] = true
	}
	for _, l := range c.Lines[pricing] {
		if !in[l] {
			t.Fatalf("riga %d di pricing.py non osservata", l)
		}
	}
	if _, ok := c.Lines[seed]; ok {
		t.Fatalf("seed.py non eseguito ma presente in lines: %v", c.Lines[seed])
	}
}

// checkoutCapture avvia il backend di base con RATES_URL=ratesURL, invia POST /checkout
// con header x-trip-sitter-id=reqID e restituisce la capture di quella richiesta.
// extraEnv (se non nil) riceve la directory del backend e aggiunge variabili d'ambiente.
func checkoutCapture(t *testing.T, ratesURL, reqID string, extraEnv func(backend string) []string) Capture {
	t.Helper()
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
	backend := filepath.Join(base, cfg.Backend.Dir)
	shim, err := ShimDir()
	if err != nil {
		t.Fatal(err)
	}
	capFile := filepath.Join(t.TempDir(), "capture.jsonl")

	// reset_db: il DB di esempio non è committato, va creato prima di avviare il backend.
	reset := exec.Command("sh", "-c", cfg.Backend.ResetDB)
	reset.Dir = backend
	reset.Env = testutil.BackendEnv()
	if out, err := reset.CombinedOutput(); err != nil {
		t.Fatalf("reset_db: %v\n%s", err, out)
	}

	port := freePort(t)
	start := "exec " + strings.ReplaceAll(cfg.Backend.Start, "{port}", strconv.Itoa(port))
	srv := exec.Command("sh", "-c", start)
	srv.Dir = backend
	srv.Env = append(testutil.BackendEnv(),
		"PYTHONPATH="+shim,
		"TRIP_SITTER_CAPTURE="+capFile,
		"RATES_URL="+ratesURL,
	)
	if extraEnv != nil {
		srv.Env = append(srv.Env, extraEnv(backend)...)
	}
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Process.Kill(); _ = srv.Wait() })
	base_url := "http://127.0.0.1:" + strconv.Itoa(port)
	waitHTTP(t, base_url+cfg.Backend.Health)

	req, err := http.NewRequest("POST", base_url+"/checkout", strings.NewReader(`{"items":[{"price":120}]}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-trip-sitter-id", reqID)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /checkout: status %d", resp.StatusCode)
	}

	// La riga viene scritta a fine risposta: attendo che compaia nel file.
	var caps map[string]Capture
	deadline := time.Now().Add(5 * time.Second)
	for {
		caps, err = Read(capFile)
		if _, ok := caps[reqID]; ok || time.Now().After(deadline) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	c, ok := caps[reqID]
	if !ok {
		t.Fatalf("manca %s in %v", reqID, caps)
	}
	return c
}

func TestReadSkipsBadLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "capture.jsonl")
	data := `{"id":"r001","queries":["SELECT 1"],"calls":[]}
non è json
{"id":"r002","queries":[],"calls":[{"method":"GET","url":"http://x/rate","status":200}]}
`
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
	caps, err := Read(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(caps) != 2 {
		t.Fatalf("caps = %+v, voluti 2", caps)
	}
	if caps["r002"].Calls[0].Status != 200 {
		t.Fatalf("r002 = %+v", caps["r002"])
	}
}

func TestMerge(t *testing.T) {
	resps := []model.Response{{RequestID: "r001"}, {RequestID: "r002"}}
	caps := map[string]Capture{"r001": {
		ID:      "r001",
		Queries: []string{"SELECT 1"},
		Calls:   []model.Call{{Method: "GET", URL: "http://x/rate", Status: 200}},
		Lines:   map[string][]int{"/x/pricing.py": {7, 9}},
	}}
	Merge(resps, caps)
	if !reflect.DeepEqual(resps[0].Queries, []string{"SELECT 1"}) || len(resps[0].Calls) != 1 {
		t.Fatalf("r001 = %+v", resps[0])
	}
	if !reflect.DeepEqual(resps[0].Lines, map[string][]int{"/x/pricing.py": {7, 9}}) {
		t.Fatalf("r001 lines = %+v", resps[0].Lines)
	}
	if resps[1].Queries != nil || resps[1].Calls != nil || resps[1].Lines != nil {
		t.Fatalf("r002 = %+v, voluto invariato", resps[1])
	}
}

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func waitHTTP(t *testing.T, url string) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if resp, err := http.Get(url); err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("backend non risponde su %s", url)
}
