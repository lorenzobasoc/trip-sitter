// Package feedback raccoglie i commenti del revisore con le prove, e li formatta per l'agente.
package feedback

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// ErrNotFound: nessun commento con l'ID dato, o non modificabile (eliminato).
var ErrNotFound = errors.New("comment not found")

type Target struct {
	Kind string `json:"kind"` // change|element|intent|undeclared|finding|lines
	Ref  string `json:"ref"`  // Key della change | "Cart|pieno|head|<selettore>" | intent ID | "file:start-end" | ID finding (f001)
}

type Comment struct {
	ID       string         `json:"id"`
	Round    int            `json:"round"`
	Target   Target         `json:"target"`
	Text     string         `json:"text"`
	Evidence map[string]any `json:"evidence"` // change: request, endpoint, base, head; element: component, scenario, side, selector, base_html, head_html; undeclared: file, lines, text
	Status   string         `json:"status"`   // open|sent|deleted
}

func path(stateDir string) string { return filepath.Join(stateDir, "feedback.json") }

func load(stateDir string) ([]Comment, error) {
	data, err := os.ReadFile(path(stateDir))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var all []Comment
	if err := json.Unmarshal(data, &all); err != nil {
		return nil, fmt.Errorf("feedback.json: %w", err)
	}
	return all, nil
}

func save(stateDir string, all []Comment) error {
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(all, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path(stateDir), data, 0o644)
}

// Add aggiunge c con ID progressivo (c001, c002…) e Status "open".
// ponytail: i commenti non si cancellano, quindi l'ID è il conteggio+1.
func Add(stateDir string, c Comment) (Comment, error) {
	all, err := load(stateDir)
	if err != nil {
		return Comment{}, err
	}
	c.ID = fmt.Sprintf("c%03d", len(all)+1)
	c.Status = "open"
	if err := save(stateDir, append(all, c)); err != nil {
		return Comment{}, err
	}
	return c, nil
}

// Open restituisce i commenti ancora da inviare all'agente.
func Open(stateDir string) ([]Comment, error) {
	all, err := load(stateDir)
	if err != nil {
		return nil, err
	}
	var open []Comment
	for _, c := range all {
		if c.Status == "open" {
			open = append(open, c)
		}
	}
	return open, nil
}

// update applica fn al commento id e salva; ErrNotFound se l'ID non c'è o fn lo rifiuta.
func update(stateDir, id string, fn func(*Comment) error) error {
	all, err := load(stateDir)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(all, func(c Comment) bool { return c.ID == id })
	if i < 0 {
		return ErrNotFound
	}
	if err := fn(&all[i]); err != nil {
		return err
	}
	return save(stateDir, all)
}

// Remove elimina il commento: esce da Open, ma resta nel file, così il suo ID non si riusa.
func Remove(stateDir, id string) error {
	return update(stateDir, id, func(c *Comment) error {
		c.Status = "deleted"
		return nil
	})
}

// Restore riporta in Open un commento eliminato.
func Restore(stateDir, id string) error {
	return update(stateDir, id, func(c *Comment) error {
		if c.Status == "deleted" {
			c.Status = "open"
		}
		return nil
	})
}

// Edit cambia il testo di un commento non eliminato.
func Edit(stateDir, id, text string) error {
	return update(stateDir, id, func(c *Comment) error {
		if c.Status == "deleted" {
			return ErrNotFound
		}
		c.Text = text
		return nil
	})
}

// MarkSent segna come inviati i commenti con gli ID dati.
func MarkSent(stateDir string, ids []string) error {
	all, err := load(stateDir)
	if err != nil {
		return err
	}
	for i := range all {
		if slices.Contains(ids, all[i].ID) {
			all[i].Status = "sent"
		}
	}
	return save(stateDir, all)
}

// Format rende i commenti in markdown: un blocco per commento, con testo e prove (chiavi in ordine).
func Format(cs []Comment) string {
	var b strings.Builder
	for i, c := range cs {
		if i > 0 {
			b.WriteString("\n")
		}
		fmt.Fprintf(&b, "## %s (%s, round %d)\n\n%s\n\nProve:\n", c.ID, c.Target.Kind, c.Round, c.Text)
		keys := make([]string, 0, len(c.Evidence))
		for k := range c.Evidence {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			fmt.Fprintf(&b, "- %s: %v\n", k, c.Evidence[k])
		}
	}
	return b.String()
}
