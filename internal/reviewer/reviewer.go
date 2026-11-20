// Package reviewer fa rileggere le modifiche a un revisore AI e abbina le sue segnalazioni alle differenze osservate.
package reviewer

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"text/template"
	"time"

	"trip-sitter/internal/intent"
	"trip-sitter/internal/model"
)

//go:embed prompt.tmpl
var promptSrc string

var promptTmpl = template.Must(template.New("prompt").Parse(promptSrc))

// timeout: claude -p non ha limiti suoi; senza tetto un revisore bloccato bloccherebbe lo Stop hook.
const timeout = 5 * time.Minute

type Finding struct {
	ID          string   `json:"id"` // f001…
	File        string   `json:"file"`
	Line        int      `json:"line"`
	Text        string   `json:"text"`
	Severity    string   `json:"severity"`     // high|medium|low, secondo il revisore
	ConfirmedBy []string `json:"confirmed_by"` // Key delle change che la provano
	Status      string   `json:"status"`       // confirmed|unverified
}

type Input struct {
	Diff    string // hunk di head rispetto alla base, file non tracciati compresi
	Intents []intent.Intent
	Changes []model.Change // già filtrate dal rumore
}

// Runner manda il prompt al revisore e restituisce il suo testo di risposta.
type Runner func(ctx context.Context, prompt string) ([]byte, error)

// ClaudeRunner esegue command (es. "claude -p --output-format json …") in dir con il prompt su stdin e la env
// TRIP_SITTER_REVIEWER=1; restituisce il campo "result" dell'output JSON.
func ClaudeRunner(command, dir string) Runner {
	return func(ctx context.Context, prompt string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, "sh", "-c", command)
		cmd.Dir = dir
		cmd.Stdin = strings.NewReader(prompt)
		cmd.Env = append(os.Environ(), "TRIP_SITTER_REVIEWER=1")
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		if err := cmd.Run(); err != nil {
			return nil, fmt.Errorf("revisore: %w: %s", err, strings.TrimSpace(stderr.String()))
		}
		var out struct {
			Result  string `json:"result"`
			IsError bool   `json:"is_error"`
		}
		if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
			return nil, fmt.Errorf("revisore: output non JSON: %w", err)
		}
		if out.IsError {
			return nil, fmt.Errorf("revisore: %s", out.Result)
		}
		return []byte(out.Result), nil
	}
}

type labeled struct {
	Label string
	model.Change
}

type promptData struct {
	Changes []labeled
	Intents []intent.Intent
	Diff    string
}

type rawFinding struct {
	File        string   `json:"file"`
	Line        int      `json:"line"`
	Text        string   `json:"text"`
	Severity    string   `json:"severity"`
	ConfirmedBy []string `json:"confirmed_by"`
}

// Review chiede al revisore le segnalazioni e le abbina alle change. missed sono le Key delle change alte e medie
// che nessuna segnalazione cita. Errore se il runner fallisce o l'output non contiene un array di segnalazioni.
func Review(ctx context.Context, run Runner, in Input) (findings []Finding, missed []string, err error) {
	labels := make([]labeled, len(in.Changes))
	keyOf := make(map[string]string, len(in.Changes))
	for i, c := range in.Changes {
		labels[i] = labeled{Label: fmt.Sprintf("C%d", i+1), Change: c}
		keyOf[labels[i].Label] = c.Key
	}
	var prompt bytes.Buffer
	if err := promptTmpl.Execute(&prompt, promptData{Changes: labels, Intents: in.Intents, Diff: in.Diff}); err != nil {
		return nil, nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	out, err := run(ctx, prompt.String())
	if err != nil {
		return nil, nil, err
	}
	raw, err := parseFindings(string(out))
	if err != nil {
		return nil, nil, err
	}

	cited := map[string]bool{}
	findings = make([]Finding, 0, len(raw))
	for i, r := range raw {
		f := Finding{
			ID: fmt.Sprintf("f%03d", i+1), File: r.File, Line: r.Line, Text: r.Text, Severity: r.Severity,
			ConfirmedBy: []string{}, Status: "unverified",
		}
		for _, label := range r.ConfirmedBy {
			key, ok := keyOf[label]
			if !ok || slices.Contains(f.ConfirmedBy, key) {
				continue // etichetta sconosciuta o ripetuta
			}
			f.ConfirmedBy = append(f.ConfirmedBy, key)
			cited[key] = true
		}
		if len(f.ConfirmedBy) > 0 {
			f.Status = "confirmed"
		}
		findings = append(findings, f)
	}
	for _, c := range in.Changes {
		if (c.Relevance == "high" || c.Relevance == "medium") && !cited[c.Key] {
			missed = append(missed, c.Key)
		}
	}
	return findings, missed, nil
}

// parseFindings legge il primo array JSON di segnalazioni nel testo, anche dentro un blocco markdown.
func parseFindings(text string) ([]rawFinding, error) {
	for i := strings.IndexByte(text, '['); i >= 0; {
		var got []rawFinding
		if err := json.NewDecoder(strings.NewReader(text[i:])).Decode(&got); err == nil {
			return got, nil
		}
		next := strings.IndexByte(text[i+1:], '[')
		if next < 0 {
			break
		}
		i += 1 + next
	}
	return nil, fmt.Errorf("nessun array JSON di segnalazioni nell'output del revisore")
}
