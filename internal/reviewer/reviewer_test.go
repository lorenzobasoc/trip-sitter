package reviewer

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"trip-sitter/internal/model"
)

func testChanges() []model.Change {
	return []model.Change{
		{Key: "k1", Endpoint: "POST /checkout", Kind: "changed", Path: "/total", Base: "90", Head: "85", Relevance: "high"},
		{Key: "k2", Endpoint: "GET /users", Kind: "changed", Path: "/0/created_at", Base: `"2026-01-01"`, Head: `"01/01/2026"`, Relevance: "high"},
	}
}

func fixedRunner(text string) Runner {
	return func(context.Context, string) ([]byte, error) { return []byte(text), nil }
}

const twoFindings = "Ecco la review:\n```json\n" +
	`[{"file":"pricing.py","line":12,"text":"Il totale cambia.","severity":"high","confirmed_by":["C1"]},` +
	`{"file":"x.py","line":3,"text":"Dubbio.","severity":"low","confirmed_by":[]}]` +
	"\n```\n"

func TestReviewConfirmed(t *testing.T) {
	findings, missed, err := Review(context.Background(), fixedRunner(twoFindings), Input{Changes: testChanges()})
	if err != nil {
		t.Fatal(err)
	}
	if len(findings) != 2 {
		t.Fatalf("findings = %+v", findings)
	}
	f1, f2 := findings[0], findings[1]
	if f1.ID != "f001" || f1.Status != "confirmed" || !reflect.DeepEqual(f1.ConfirmedBy, []string{"k1"}) {
		t.Errorf("f001 = %+v", f1)
	}
	if f2.ID != "f002" || f2.Status != "unverified" {
		t.Errorf("f002 = %+v", f2)
	}
	if !reflect.DeepEqual(missed, []string{"k2"}) {
		t.Errorf("missed = %v, voluto [k2]", missed)
	}
}

func TestReviewUnknownLabel(t *testing.T) {
	text := `[{"file":"pricing.py","line":1,"text":"x","severity":"high","confirmed_by":["C9"]}]`
	findings, _, err := Review(context.Background(), fixedRunner(text), Input{Changes: testChanges()})
	if err != nil {
		t.Fatal(err)
	}
	if len(findings) != 1 || findings[0].Status != "unverified" || len(findings[0].ConfirmedBy) != 0 {
		t.Fatalf("findings = %+v", findings)
	}
}

func TestReviewBadOutput(t *testing.T) {
	if _, _, err := Review(context.Background(), fixedRunner("non so"), Input{Changes: testChanges()}); err == nil {
		t.Fatal("errore atteso per output senza array JSON")
	}
}

func TestReviewRunnerError(t *testing.T) {
	run := func(context.Context, string) ([]byte, error) { return nil, errors.New("claude mancante") }
	if _, _, err := Review(context.Background(), run, Input{Changes: testChanges()}); err == nil {
		t.Fatal("errore del runner non propagato")
	}
}

func TestPromptContainsChanges(t *testing.T) {
	var prompt string
	run := func(_ context.Context, p string) ([]byte, error) {
		prompt = p
		return []byte("[]"), nil
	}
	const diff = "+    total = total - 5"
	_, _, err := Review(context.Background(), run, Input{Diff: diff, Changes: testChanges()})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"C1", "POST /checkout", "90", "85", diff} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt senza %q:\n%s", want, prompt)
		}
	}
}

func TestClaudeRunnerPassesEnvAndResult(t *testing.T) {
	// Il comando finto legge il prompt da stdin e stampa il JSON di claude -p; controlla la env del revisore.
	command := `cat >/dev/null; test "$TRIP_SITTER_REVIEWER" = 1 && echo '{"type":"result","result":"[]"}'`
	out, err := ClaudeRunner(command, t.TempDir())(context.Background(), "prompt")
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != "[]" {
		t.Fatalf("output = %q, voluto []", out)
	}
}
