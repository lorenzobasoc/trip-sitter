// Package preview genera e avvia l'anteprima locale di un componente frontend.
package preview

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"text/template"
	"time"

	"trip-sitter/internal/model"
	"trip-sitter/internal/proc"
)

//go:embed harness/*.tmpl
var harnessTemplates embed.FS

// Scenario contiene le props da passare a un componente.
type Scenario map[string]any

// LoadFixtures carica fixtures/<component>/*.json da stateDir.
func LoadFixtures(stateDir, component string) (map[string]Scenario, error) {
	if !validComponent(component) {
		return nil, fmt.Errorf("componente non valido: %q", component)
	}
	dir := filepath.Join(stateDir, "fixtures", component)
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return map[string]Scenario{"default": {}}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("leggi fixture %s: %w", dir, err)
	}
	out := make(map[string]Scenario)
	for _, entry := range entries {
		if filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return nil, fmt.Errorf("leggi fixture %s: %w", entry.Name(), err)
		}
		if !info.Mode().IsRegular() {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			return nil, fmt.Errorf("leggi fixture %s: %w", entry.Name(), err)
		}
		var props Scenario
		if err := json.Unmarshal(data, &props); err != nil {
			return nil, fmt.Errorf("fixture %s non valida: %w", entry.Name(), err)
		}
		if props == nil {
			return nil, fmt.Errorf("fixture %s deve contenere un oggetto JSON", entry.Name())
		}
		name := strings.TrimSuffix(entry.Name(), ".json")
		out[name] = props
	}
	if len(out) == 0 {
		return map[string]Scenario{"default": {}}, nil
	}
	return out, nil
}

type replayEntry struct {
	Key      string `json:"key"`
	Body     string `json:"body"`
	Status   int    `json:"status"`
	Response string `json:"response"`
}

type harnessData struct {
	Styles     string
	Imports    string
	Components string
	Scenarios  string
	Responses  string
}

// BaseComponents toglie dall'anteprima di base i componenti nuovi (solo in head): non esistono alla base e il loro
// import farebbe fallire l'intera anteprima.
func BaseComponents(all map[string]map[string]Scenario, isNew map[string]bool) map[string]map[string]Scenario {
	out := make(map[string]map[string]Scenario, len(all))
	for name, sc := range all {
		if !isNew[name] {
			out[name] = sc
		}
	}
	return out
}

// WriteHarness genera i due file di anteprima nella directory frontend dedicata.
func WriteHarness(frontendDir string, comps map[string]map[string]Scenario, recorded map[string]model.Response, reqs []model.Request) error {
	if err := ensureHarnessDir(frontendDir); err != nil {
		return err
	}
	names := make([]string, 0, len(comps))
	for name := range comps {
		if !validComponent(name) {
			return fmt.Errorf("componente non valido: %q", name)
		}
		names = append(names, name)
	}
	sort.Strings(names)

	var imports, components strings.Builder
	for i, name := range names {
		if i > 0 {
			components.WriteString(",\n")
		}
		if !componentFile(frontendDir, name) {
			// Cancellato in questo lato: un import fallirebbe e vite non servirebbe nemmeno gli altri. Il entry lo dichiara assente.
			fmt.Fprintf(&components, "  %s: null", strconv.Quote(name))
			continue
		}
		alias := fmt.Sprintf("M%d", i)
		fmt.Fprintf(&imports, "import * as %s from %s;\n", alias, strconv.Quote("../src/components/"+name))
		fmt.Fprintf(&components, "  %s: %s.default ?? %s.%s", strconv.Quote(name), alias, alias, name)
	}
	componentMap := "{\n" + components.String() + "\n}"
	scenarioJSON, err := json.Marshal(comps)
	if err != nil {
		return fmt.Errorf("serializza fixture: %w", err)
	}
	responseList := make([]replayEntry, 0, len(reqs))
	for _, req := range reqs {
		response, ok := recorded[req.ID]
		if !ok {
			continue
		}
		method := strings.ToUpper(strings.TrimSpace(req.Method))
		if method == "" {
			method = "GET"
		}
		responseList = append(responseList, replayEntry{
			Key:      method + " " + req.Path,
			Body:     string(req.Body),
			Status:   response.Status,
			Response: string(response.Body),
		})
	}
	responseJSON, err := json.Marshal(responseList)
	if err != nil {
		return fmt.Errorf("serializza risposte: %w", err)
	}
	data := harnessData{
		Styles:     globalStyles(frontendDir),
		Imports:    imports.String(),
		Components: componentMap,
		Scenarios:  string(scenarioJSON),
		Responses:  string(responseJSON),
	}
	for _, file := range []string{"index.html.tmpl", "entry.tsx.tmpl"} {
		tmpl, err := template.ParseFS(harnessTemplates, "harness/"+file)
		if err != nil {
			return err
		}
		var content bytes.Buffer
		if err := tmpl.Execute(&content, data); err != nil {
			return err
		}
		name := strings.TrimSuffix(file, ".tmpl")
		if err := atomicWrite(filepath.Join(frontendDir, ".trip-sitter-preview", name), content.Bytes()); err != nil {
			return fmt.Errorf("scrivi harness %s: %w", name, err)
		}
	}
	return nil
}

// Start avvia Vite solo su localhost e restituisce quando il server risponde.
func Start(ctx context.Context, frontendDir string, port int, logPath string) (*proc.Proc, error) {
	if port < 1 || port > 65535 {
		return nil, fmt.Errorf("porta preview non valida: %d", port)
	}
	dir, err := filepath.Abs(frontendDir)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(dir)
	if err != nil {
		return nil, fmt.Errorf("frontend %s: %w", dir, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("frontend %s non è una directory", dir)
	}
	if err := checkPort(port); err != nil {
		return nil, err
	}
	command := fmt.Sprintf("npx --offline --no-install vite .trip-sitter-preview --host 127.0.0.1 --port %d --strictPort", port)
	for _, config := range []string{"vite.config.ts", "vite.config.js", "vite.config.mts", "vite.config.mjs", "vite.config.cts", "vite.config.cjs"} {
		if info, err := os.Stat(filepath.Join(dir, config)); err == nil && info.Mode().IsRegular() {
			command += " --config " + config
			break
		}
	}
	p, err := proc.Start(ctx, dir, command, os.Environ(), logPath)
	if err != nil {
		return nil, fmt.Errorf("avvio preview: %w (log: %s)", err, logPath)
	}
	hctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		select {
		case <-p.Done():
			cancel()
		case <-hctx.Done():
		}
	}()
	url := fmt.Sprintf("http://127.0.0.1:%d/", port)
	if err := proc.WaitHTTP(hctx, url, 30*time.Second); err != nil {
		select {
		case <-p.Done():
			err = fmt.Errorf("processo terminato: %v", p.Err())
		default:
		}
		_ = p.Stop()
		return nil, fmt.Errorf("preview non pronta: %w (log: %s)", err, logPath)
	}
	return p, nil
}

// cssImportRe cattura gli import di CSS senza nome (import './x.css'): quelli sono i CSS globali.
var cssImportRe = regexp.MustCompile(`(?m)^\s*import\s+['"](\.{1,2}/[^'"]+\.css)['"]`)

// globalStyles importa nel harness i CSS globali del main dell'app, nello stesso ordine; "" se l'app non ne ha.
func globalStyles(frontendDir string) string {
	for _, entry := range []string{"main.tsx", "main.jsx", "main.ts", "main.js", "index.tsx", "index.jsx"} {
		data, err := os.ReadFile(filepath.Join(frontendDir, "src", entry))
		if err != nil {
			continue
		}
		var b strings.Builder
		for _, m := range cssImportRe.FindAllStringSubmatch(string(data), -1) {
			rel := path.Join("src", m[1]) // relativo alla root del frontend
			if isFile(filepath.Join(frontendDir, filepath.FromSlash(rel))) {
				fmt.Fprintf(&b, "import %s;\n", strconv.Quote("../"+rel)) // il harness sta in .trip-sitter-preview/
			}
		}
		return b.String()
	}
	return ""
}

// componentFile dice se il componente esiste in src/components con un'estensione che vite risolve.
func componentFile(frontendDir, name string) bool {
	for _, ext := range []string{".tsx", ".ts", ".jsx", ".js"} {
		if isFile(filepath.Join(frontendDir, "src", "components", name+ext)) {
			return true
		}
	}
	return false
}

func isFile(file string) bool {
	info, err := os.Stat(file)
	return err == nil && info.Mode().IsRegular()
}

// validComponent restricts names used in static import paths and export references.
func validComponent(name string) bool {
	// shortcut: ASCII JavaScript identifiers only, support Unicode if component naming expands.
	if name == "" {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		letter := c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z'
		if !letter && c != '_' && c != '$' && (i == 0 || c < '0' || c > '9') {
			return false
		}
	}
	return true
}

func ensureHarnessDir(frontendDir string) error {
	if info, err := os.Lstat(filepath.Join(frontendDir, ".trip-sitter-preview")); err == nil {
		if !info.IsDir() {
			return fmt.Errorf("%s/.trip-sitter-preview non è una directory", frontendDir)
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	return os.MkdirAll(filepath.Join(frontendDir, ".trip-sitter-preview"), 0o755)
}

func atomicWrite(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".preview-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func checkPort(port int) error {
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return fmt.Errorf("porta preview %d non disponibile: %w", port, err)
	}
	return ln.Close()
}
