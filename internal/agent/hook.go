package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"trip-sitter/internal/config"
	"trip-sitter/internal/feedback"
	"trip-sitter/internal/review"
	"trip-sitter/internal/workspace"
)

// Session è la pagina di un giro: riceve i passi mentre il giro gira, poi la decisione dell'utente.
type Session interface {
	Progress(review.Event)
	Serve(*review.Round) (string, error)
}

// StopHook esegue un giro quando l'agente si ferma e attende la decisione della sessione.
// Nessun file cambiato: esce senza output. "approved": nessun output.
// "sent_back": stdout {"decision":"block","reason":...} con i commenti aperti, poi li segna come inviati.
// L'input del hook (stop_hook_active compreso) non cambia il giro: ogni Stop con modifiche ne apre uno nuovo.
func StopHook(ctx context.Context, projectDir string, stdin io.Reader, stdout io.Writer, sess Session) error {
	// Il revisore AI è un claude -p nello stesso progetto: il suo Stop non deve aprire un altro giro (ricorsione).
	if os.Getenv("TRIP_SITTER_REVIEWER") == "1" {
		return nil
	}
	if _, err := io.Copy(io.Discard, stdin); err != nil {
		return err
	}
	cfg, err := config.Load(projectDir)
	if err != nil {
		return err
	}
	files, err := workspace.ChangedFiles(projectDir, cfg.BaseRef)
	if err != nil {
		return err
	}
	if len(files) == 0 {
		return nil
	}
	r, err := review.RunProgress(ctx, projectDir, cfg, os.Environ(), sess.Progress)
	if err != nil {
		return err
	}
	// La pagina può essere caduta durante il giro (porta occupata): niente giro salvato senza pagina.
	if err := ctx.Err(); err != nil {
		return err
	}
	stateDir := filepath.Join(projectDir, ".trip-sitter")
	if err := review.Save(stateDir, r); err != nil {
		return err
	}
	decision, err := sess.Serve(r)
	if err != nil {
		return err
	}
	r.Decision = decision
	if err := review.Save(stateDir, r); err != nil {
		return err
	}
	switch decision {
	case "approved":
		return nil
	case "sent_back":
		open, err := feedback.Open(stateDir)
		if err != nil {
			return err
		}
		if len(open) == 0 {
			return nil
		}
		ids := make([]string, len(open))
		for i, c := range open {
			ids[i] = c.ID
		}
		if err := json.NewEncoder(stdout).Encode(map[string]string{"decision": "block", "reason": feedback.Format(open)}); err != nil {
			return err
		}
		return feedback.MarkSent(stateDir, ids)
	}
	return fmt.Errorf("decisione sconosciuta %q", decision)
}
