package preview

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"trip-sitter/internal/model"
	"trip-sitter/internal/testutil"
)

func TestLoadFixtures(t *testing.T) {
	stateDir := filepath.Join(testutil.Root(), "testdata", "sampleapp", ".trip-sitter")
	got, err := LoadFixtures(stateDir, "Cart")
	if err != nil {
		t.Fatal(err)
	}
	if got["pieno"]["items"].([]any)[0].(map[string]any)["price"] != float64(100) {
		t.Fatalf("fixture pieno = %#v", got["pieno"])
	}
	if len(got["vuoto"]["items"].([]any)) != 0 {
		t.Fatalf("fixture vuoto = %#v", got["vuoto"])
	}

	got, err = LoadFixtures(t.TempDir(), "Cart")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || len(got["default"]) != 0 {
		t.Fatalf("fixtures assenti = %#v, voluto default vuoto", got)
	}
}

func TestWriteHarness(t *testing.T) {
	frontendDir := t.TempDir()
	reqs := []model.Request{{
		ID: "r001", Method: "POST", Path: "/checkout",
		Body: json.RawMessage(`{"items":[{"price":100}]}`),
	}}
	comps := map[string]map[string]Scenario{
		"Cart": {"pieno": {"items": []any{map[string]any{"price": 100}}}},
	}
	recorded := map[string]model.Response{
		"r001": {RequestID: "r001", Status: http.StatusOK, Body: []byte(`{"total":85}`)},
	}
	if err := WriteHarness(frontendDir, comps, recorded, reqs); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(frontendDir, ".trip-sitter-preview", "entry.tsx"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"../src/components/Cart", `"pieno"`, `POST /checkout`, `\"total\":85`, "ts-ready", "ts-select", "ts-lookup", "ts-pins"} {
		if !strings.Contains(string(data), want) {
			t.Errorf("entry.tsx manca %q", want)
		}
	}
}

func TestPreviewServes(t *testing.T) {
	testutil.RequireDeps(t)
	frontendDir := filepath.Join(testutil.NewSampleRepo(t), "frontend")
	comps := map[string]map[string]Scenario{"Cart": {"pieno": {"items": []any{map[string]any{"price": 100}}}}}
	reqs := []model.Request{{ID: "r001", Method: "POST", Path: "/checkout", Body: json.RawMessage(`{"items":[{"price":100}]}`)}}
	recorded := map[string]model.Response{"r001": {RequestID: "r001", Status: http.StatusOK, Body: []byte(`{"total":85}`)}}
	if err := WriteHarness(frontendDir, comps, recorded, reqs); err != nil {
		t.Fatal(err)
	}

	port := freePort(t)
	logPath := filepath.Join(t.TempDir(), "vite.log")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	p, err := Start(ctx, frontendDir, port, logPath)
	if err != nil {
		if log, readErr := os.ReadFile(logPath); readErr == nil {
			t.Fatalf("Start: %v\n%s", err, log)
		}
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Stop() })

	for _, path := range []string{"/", "/entry.tsx"} {
		resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d%s", port, path))
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Errorf("GET %s status = %d, voluto 200", path, resp.StatusCode)
		}
	}
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}
