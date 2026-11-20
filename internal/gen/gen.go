// Package gen produce le richieste per il replay: quelle generate da Schemathesis dallo schema OpenAPI
// e quelle scritte a mano in .trip-sitter/requests.json.
package gen

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"trip-sitter/internal/config"
	"trip-sitter/internal/model"
)

// Generate esegue Schemathesis contro serverURL+openapi e restituisce le richieste uniche del report HAR,
// ordinate e con ID r001…
func Generate(ctx context.Context, cfg config.Config, serverURL, outDir string, env []string) ([]model.Request, error) {
	outDir, err := filepath.Abs(outDir)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return nil, err
	}
	harPath := filepath.Join(outDir, "requests.har")
	args := []string{"run", serverURL + cfg.Backend.OpenAPI,
		"--max-examples", strconv.Itoa(cfg.Backend.MaxExamples),
		"--seed", "0", // stesse richieste a ogni giro: le change restano confrontabili tra giri
		"--report", "har", "--report-dir", outDir, "--report-har-path", harPath}
	for k, v := range cfg.Headers {
		args = append(args, "-H", k+":"+v)
	}
	// sh risolve schemathesis nel PATH di env (venv del target), non in quello del processo.
	cmd := exec.CommandContext(ctx, "sh", append([]string{"-c", `schemathesis "$@"`, "schemathesis"}, args...)...)
	cmd.Env = env
	cmd.Dir = outDir // cache .hypothesis/ e .schemathesis/ restano fuori dal progetto
	// Exit code != 0 significa failure trovate: non è un errore del tool, conta il HAR.
	out, _ := cmd.CombinedOutput()
	raw, err := os.ReadFile(harPath)
	if err != nil {
		return nil, fmt.Errorf("schemathesis non ha prodotto il HAR: %w\n%s", err, out)
	}

	var har struct {
		Log struct {
			Entries []struct {
				Request struct {
					Method   string `json:"method"`
					URL      string `json:"url"`
					PostData *struct {
						Text string `json:"text"`
					} `json:"postData"`
				} `json:"request"`
			} `json:"entries"`
		} `json:"log"`
	}
	if err := json.Unmarshal(raw, &har); err != nil {
		return nil, fmt.Errorf("HAR di schemathesis: %w", err)
	}
	byKey := map[string]model.Request{}
	for _, e := range har.Log.Entries {
		u, err := url.Parse(e.Request.URL)
		if err != nil {
			return nil, err
		}
		r := model.Request{Method: e.Request.Method, Path: u.RequestURI(), Source: "schemathesis"}
		if e.Request.PostData != nil && e.Request.PostData.Text != "" {
			// ponytail: i body non JSON (form, negative testing) vengono scartati, perché json.RawMessage
			// romperebbe il salvataggio del giro. Se servono, aggiungere un campo body grezzo a model.Request.
			if !json.Valid([]byte(e.Request.PostData.Text)) {
				continue
			}
			r.Body = json.RawMessage(e.Request.PostData.Text)
		}
		key := r.Method + " " + r.Path + " " + string(r.Body)
		if _, ok := byKey[key]; !ok {
			byKey[key] = r
		}
	}
	reqs := make([]model.Request, 0, len(byKey))
	for i, key := range slices.Sorted(maps.Keys(byKey)) {
		r := byKey[key]
		r.ID = fmt.Sprintf("r%03d", i+1)
		reqs = append(reqs, r)
	}
	return reqs, nil
}

// LoadExtra legge <stateDir>/requests.json (richieste scritte a mano); file assente → nil, nil.
func LoadExtra(stateDir string) ([]model.Request, error) {
	data, err := os.ReadFile(filepath.Join(stateDir, "requests.json"))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var reqs []model.Request
	if err := json.Unmarshal(data, &reqs); err != nil {
		return nil, fmt.Errorf("requests.json: %w", err)
	}
	for i := range reqs {
		reqs[i].ID = fmt.Sprintf("x%03d", i+1)
		reqs[i].Source = "extra"
	}
	return reqs, nil
}

var httpMethods = []string{"get", "put", "post", "delete", "options", "head", "patch", "trace"}

// Templates restituisce "METHOD /path" per ogni operazione dello schema OpenAPI, ordinati.
func Templates(openapi []byte) ([]string, error) {
	var doc struct {
		Paths map[string]map[string]json.RawMessage `json:"paths"`
	}
	if err := json.Unmarshal(openapi, &doc); err != nil {
		return nil, fmt.Errorf("schema OpenAPI: %w", err)
	}
	var out []string
	for path, ops := range doc.Paths {
		for method := range ops {
			if slices.Contains(httpMethods, method) {
				out = append(out, strings.ToUpper(method)+" "+path)
			}
		}
	}
	slices.Sort(out)
	return out, nil
}

var paramRe = regexp.MustCompile(`\{[^}]*\}`)

// Endpoint restituisce il template OpenAPI che corrisponde a method e path (senza query string);
// senza corrispondenza restituisce "METHOD path".
func Endpoint(method, path string, templates []string) string {
	if i := strings.IndexByte(path, '?'); i >= 0 {
		path = path[:i]
	}
	for _, t := range templates {
		m, tpl, _ := strings.Cut(t, " ")
		if m != method {
			continue
		}
		parts := paramRe.Split(tpl, -1)
		for i := range parts {
			parts[i] = regexp.QuoteMeta(parts[i])
		}
		if regexp.MustCompile("^" + strings.Join(parts, "[^/]+") + "$").MatchString(path) {
			return t
		}
	}
	return method + " " + path
}
