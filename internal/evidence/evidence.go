// Package evidence registra i comandi Bash lanciati dall'agente (hook PostToolUse) come prove per il giro di review.
package evidence

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

// maxOutput sono i caratteri (rune, non byte) di stdout e stderr che si tengono: quelli finali.
const maxOutput = 4000

const logName = "commands.jsonl"

// Command è un comando lanciato dall'agente con il suo output.
type Command struct {
	Time     time.Time `json:"time"`
	Command  string    `json:"command"`
	ExitCode *int      `json:"exit_code,omitempty"` // nil se il payload dell'hook non lo riporta
	Stdout   string    `json:"stdout"`              // ultime 4000 battute
	Stderr   string    `json:"stderr"`              // ultime 4000 battute
	Failed   bool      `json:"failed,omitempty"`    // PostToolUseFailure: il comando è uscito con errore; Stderr è il campo error
}

// hookInput tiene grezzi tool_input e tool_response: la loro forma dipende dal tool.
type hookInput struct {
	ToolName     string          `json:"tool_name"`
	ToolInput    json.RawMessage `json:"tool_input"`
	ToolResponse json.RawMessage `json:"tool_response"`
	Error        string          `json:"error"`
}

// Record legge il payload di PostToolUse (o PostToolUseFailure, senza tool_response) da payload e, se il tool è Bash,
// aggiunge il comando a stateDir/commands.jsonl. Gli altri tool non producono nulla.
func Record(stateDir string, payload io.Reader) error {
	var in hookInput
	if err := json.NewDecoder(payload).Decode(&in); err != nil {
		return fmt.Errorf("payload dell'hook: %w", err)
	}
	if in.ToolName != "Bash" {
		return nil
	}
	var input struct {
		Command string `json:"command"`
	}
	if err := json.Unmarshal(in.ToolInput, &input); err != nil {
		return fmt.Errorf("tool_input di Bash: %w", err)
	}
	cmd := Command{Time: time.Now(), Command: input.Command}
	if in.ToolResponse == nil { // PostToolUseFailure
		cmd.Failed = true
		cmd.Stderr = tail(in.Error)
	} else {
		var resp struct {
			Stdout string `json:"stdout"`
			Stderr string `json:"stderr"`
		}
		if err := json.Unmarshal(in.ToolResponse, &resp); err != nil {
			return fmt.Errorf("tool_response di Bash: %w", err)
		}
		cmd.Stdout, cmd.Stderr = tail(resp.Stdout), tail(resp.Stderr)
	}
	line, err := json.Marshal(cmd)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(stateDir, logName), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(append(line, '\n'))
	return err
}

// Since restituisce i comandi registrati dopo t, in ordine di registrazione; senza file, nessun comando.
// Le righe illeggibili (es. una scrittura interrotta) si saltano: una prova persa non deve bloccare la review.
func Since(stateDir string, t time.Time) ([]Command, error) {
	data, err := os.ReadFile(filepath.Join(stateDir, logName))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Command
	for _, line := range bytes.Split(data, []byte("\n")) {
		var c Command
		if json.Unmarshal(line, &c) == nil && c.Time.After(t) {
			out = append(out, c)
		}
	}
	return out, nil
}

// tail tiene gli ultimi maxOutput caratteri. Si conta in rune, quindi non si spezza mai un carattere UTF-8:
// per testo ASCII coincide con i byte, per il resto il valore in byte può arrivare a 4 volte maxOutput.
func tail(s string) string {
	r := []rune(s)
	if len(r) <= maxOutput {
		return s
	}
	return string(r[len(r)-maxOutput:])
}
