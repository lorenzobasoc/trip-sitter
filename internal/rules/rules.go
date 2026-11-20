// Package rules tiene le regole di rumore imparate dalle approvazioni ripetute (feature 13).
package rules

import (
	"cmp"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"trip-sitter/internal/diff"
	"trip-sitter/internal/model"
)

type Rule struct {
	Endpoint string `json:"endpoint"` // "GET /users"
	Path     string `json:"path"`     // normalizzato, es. "/*/last_seen"
	Action   string `json:"action"`   // "ignore" (unica azione nell'MVP)
}

func path(stateDir string) string { return filepath.Join(stateDir, "rules.json") }

// key è la chiave di una regola, stesso formato di diff.NoisePaths e diff.Filter.
func key(endpoint, pointer string) string { return endpoint + "|" + diff.NormalizePath(pointer) }

// Load legge rules.json; file mancante → nil, nil.
func Load(stateDir string) ([]Rule, error) {
	data, err := os.ReadFile(path(stateDir))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var all []Rule
	if err := json.Unmarshal(data, &all); err != nil {
		return nil, fmt.Errorf("rules.json: %w", err)
	}
	return all, nil
}

// Add salva r con Path normalizzato e Action "ignore" se vuota; una regola con stesso Endpoint e Path non si ripete.
func Add(stateDir string, r Rule) error {
	if r.Action == "" {
		r.Action = "ignore"
	}
	r.Path = diff.NormalizePath(r.Path)
	all, err := Load(stateDir)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(all, func(x Rule) bool { return key(x.Endpoint, x.Path) == key(r.Endpoint, r.Path) }) {
		return nil
	}
	data, err := json.MarshalIndent(append(all, r), "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(path(stateDir), data, 0o644)
}

// Suggest propone una regola per Endpoint + path normalizzato delle change "changed" approvate in almeno due giri
// diversi con almeno due Key diverse. Le regole già in existing non si ripropongono; ordine per Endpoint, poi Path.
func Suggest(approvals []model.Approval, existing []Rule) []Rule {
	type group struct {
		rule   Rule
		rounds map[int]bool
		keys   map[string]bool
	}
	have := make(map[string]bool, len(existing))
	for _, r := range existing {
		have[key(r.Endpoint, r.Path)] = true
	}
	groups := make(map[string]*group)
	for _, a := range approvals {
		if a.Kind != "changed" {
			continue
		}
		k := key(a.Endpoint, a.Path)
		g, ok := groups[k]
		if !ok {
			g = &group{rule: Rule{Endpoint: a.Endpoint, Path: diff.NormalizePath(a.Path), Action: "ignore"}, rounds: map[int]bool{}, keys: map[string]bool{}}
			groups[k] = g
		}
		g.rounds[a.Round] = true
		g.keys[a.Key] = true
	}
	var out []Rule
	for k, g := range groups {
		if len(g.rounds) >= 2 && len(g.keys) >= 2 && !have[k] {
			out = append(out, g.rule)
		}
	}
	slices.SortFunc(out, func(a, b Rule) int {
		return cmp.Or(cmp.Compare(a.Endpoint, b.Endpoint), cmp.Compare(a.Path, b.Path))
	})
	return out
}

// NoiseKeys: chiavi "endpoint|path" per diff.Filter, stesso formato di diff.NoisePaths.
func NoiseKeys(rs []Rule) map[string]bool {
	keys := make(map[string]bool, len(rs))
	for _, r := range rs {
		keys[key(r.Endpoint, r.Path)] = true
	}
	return keys
}
