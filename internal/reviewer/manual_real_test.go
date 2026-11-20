//go:build manual

// Verifica a mano con claude vero (spende token): go test -tags manual -run TestManualRealClaude -v ./internal/reviewer/

package reviewer_test

import (
	"context"
	"encoding/json"
	"net"
	"testing"

	"trip-sitter/internal/config"
	"trip-sitter/internal/review"
	"trip-sitter/internal/testutil"
)

func TestManualRealClaude(t *testing.T) {
	testutil.RequireDeps(t)
	dir := testutil.NewSampleRepo(t)
	cfg, err := config.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	cfg.Backend.Port = l.Addr().(*net.TCPAddr).Port
	l.Close()
	r, err := review.Run(context.Background(), dir, cfg, testutil.BackendEnv())
	if err != nil {
		t.Fatal(err)
	}
	byKey := map[string]string{}
	for _, c := range r.Changes {
		byKey[c.Key] = c.Endpoint + " " + c.Path + " " + c.Base + "→" + c.Head
	}
	out, _ := json.MarshalIndent(map[string]any{"error": r.ReviewerError, "findings": r.Findings, "missed": r.Missed}, "", "  ")
	t.Log(string(out))
	for _, f := range r.Findings {
		for _, k := range f.ConfirmedBy {
			t.Logf("%s %s:%d ← %s", f.ID, f.File, f.Line, byKey[k])
		}
	}
}
