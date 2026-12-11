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
	writeFiles(t, frontendDir, map[string]string{"src/components/Cart.tsx": "export default function Cart() { return null }\n"})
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

// TestBaseHarnessOmitsNewComponent: il componente nuovo esiste solo in head. Il harness di base lo esclude (il chiamante
// filtra), quindi non importa il suo file, e gli altri componenti restano; quello di head li importa tutti.
func TestBaseHarnessOmitsNewComponent(t *testing.T) {
	cart := map[string]Scenario{"pieno": {"items": []any{}}}
	all := map[string]map[string]Scenario{"Cart": cart, "DateFilter": {"default": {}}}
	base := t.TempDir()
	writeFiles(t, base, map[string]string{"src/components/Cart.tsx": "export default function Cart() { return null }\n"})
	if err := WriteHarness(base, BaseComponents(all, map[string]bool{"DateFilter": true}), nil, nil); err != nil {
		t.Fatal(err)
	}
	head := t.TempDir()
	writeFiles(t, head, map[string]string{
		"src/components/Cart.tsx":       "export default function Cart() { return null }\n",
		"src/components/DateFilter.tsx": "export default function DateFilter() { return null }\n",
	})
	if err := WriteHarness(head, all, nil, nil); err != nil {
		t.Fatal(err)
	}
	read := func(dir string) string {
		data, err := os.ReadFile(filepath.Join(dir, ".trip-sitter-preview", "entry.tsx"))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	if b := read(base); strings.Contains(b, "DateFilter") || !strings.Contains(b, "../src/components/Cart") {
		t.Errorf("harness di base: DateFilter escluso e Cart presente, got:\n%s", b)
	}
	if h := read(head); !strings.Contains(h, "../src/components/DateFilter") || !strings.Contains(h, "../src/components/Cart") {
		t.Errorf("harness di head: voleva DateFilter e Cart, got:\n%s", h)
	}
	if !strings.Contains(read(base), "ts-snapshot") {
		t.Error("entry.tsx senza il messaggio ts-snapshot")
	}
}

// TestHeadHarnessSkipsRemovedComponent: un componente cancellato in head non ha file da importare; il harness non lo
// importa (vite rifiuta tutta l'anteprima) e lo segna assente.
func TestHeadHarnessSkipsRemovedComponent(t *testing.T) {
	head := t.TempDir()
	writeFiles(t, head, map[string]string{"src/components/Cart.tsx": "export default function Cart() { return null }\n"})
	comps := map[string]map[string]Scenario{"Cart": {"default": {}}, "EventLog": {"default": {}}}
	if err := WriteHarness(head, comps, nil, nil); err != nil {
		t.Fatal(err)
	}
	data := readEntry(t, head)
	if strings.Contains(data, "../src/components/EventLog") || !strings.Contains(data, `"EventLog": null`) {
		t.Errorf("harness di head: EventLog non importato e null nella mappa, got:\n%s", data)
	}
}

// TestWriteHarnessLoadsGlobalCSS: il CSS globale lo importa il main dell'app, non i componenti: il harness lo carica
// nello stesso ordine, prima dei componenti.
func TestWriteHarnessLoadsGlobalCSS(t *testing.T) {
	frontendDir := t.TempDir()
	writeFiles(t, frontendDir, map[string]string{
		"src/main.tsx":            "import './index.css'\nimport { createRoot } from 'react-dom/client'\n",
		"src/index.css":           "body { margin: 0 }\n",
		"src/components/Cart.tsx": "export default function Cart() { return null }\n",
	})
	comps := map[string]map[string]Scenario{"Cart": {"default": {}}}
	if err := WriteHarness(frontendDir, comps, nil, nil); err != nil {
		t.Fatal(err)
	}
	if data := readEntry(t, frontendDir); !strings.Contains(data, `import "../src/index.css"`) {
		t.Errorf("entry.tsx non carica il CSS globale di main.tsx, got:\n%s", data)
	}
}

// writeFiles crea i file (percorsi con /) sotto dir.
func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		full := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func readEntry(t *testing.T, frontendDir string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(frontendDir, ".trip-sitter-preview", "entry.tsx"))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestPreviewServes(t *testing.T) {
	testutil.RequireDeps(t)
	frontendDir := filepath.Join(testutil.NewSampleRepo(t), "frontend")
	// EventLog è cancellato in head (non c'è nell'app di esempio): vite deve servire comunque l'anteprima.
	comps := map[string]map[string]Scenario{
		"Cart":     {"pieno": {"items": []any{map[string]any{"price": 100}}}},
		"EventLog": {"default": {}},
	}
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
