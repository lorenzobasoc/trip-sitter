// Package capture legge le query SQL e le chiamate in uscita registrate dallo shim Python.
package capture

import (
	"bufio"
	_ "embed"
	"encoding/json"
	"os"
	"path/filepath"

	"trip-sitter/internal/model"
)

//go:embed shim/sitecustomize.py
var sitecustomize []byte

// Capture è una riga di capture.jsonl: query e chiamate in uscita di una richiesta.
type Capture struct {
	ID      string           `json:"id"`
	Queries []string         `json:"queries"`
	Calls   []model.Call     `json:"calls"`
	Lines   map[string][]int `json:"lines"` // righe eseguite dei file osservati, per percorso assoluto
}

// ShimDir scrive lo shim in una directory temporanea e la restituisce (da mettere in PYTHONPATH).
// ponytail: una dir per chiamata, nessuna pulizia; ok per l'MVP.
func ShimDir() (string, error) {
	dir, err := os.MkdirTemp("", "trip-sitter-shim-")
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(dir, "sitecustomize.py"), sitecustomize, 0o644); err != nil {
		return "", err
	}
	return dir, nil
}

// Read legge capture.jsonl (una riga per richiesta). Le righe non valide vengono saltate.
func Read(path string) (map[string]Capture, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	caps := map[string]Capture{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 64<<20) // una riga può contenere molte query
	for sc.Scan() {
		var c Capture
		if err := json.Unmarshal(sc.Bytes(), &c); err != nil || c.ID == "" {
			continue
		}
		caps[c.ID] = c
	}
	return caps, sc.Err()
}

// Merge riempie Queries, Calls e Lines di ogni risposta con la capture della stessa RequestID.
func Merge(resps []model.Response, caps map[string]Capture) {
	for i := range resps {
		if c, ok := caps[resps[i].RequestID]; ok {
			resps[i].Queries = c.Queries
			resps[i].Calls = c.Calls
			resps[i].Lines = c.Lines
		}
	}
}
