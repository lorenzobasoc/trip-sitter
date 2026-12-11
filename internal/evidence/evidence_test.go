package evidence

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func bashPayload(t *testing.T, command, stdout, stderr string) string {
	t.Helper()
	b, err := json.Marshal(map[string]any{
		"tool_name":     "Bash",
		"tool_input":    map[string]string{"command": command},
		"tool_response": map[string]string{"stdout": stdout, "stderr": stderr},
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// writeCommands scrive commands.jsonl con orari fissi, per testare Since senza attese.
func writeCommands(t *testing.T, dir string, cmds ...Command) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	for _, c := range cmds {
		if err := enc.Encode(c); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "commands.jsonl"), buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestRecordBash(t *testing.T) {
	dir := t.TempDir()
	if err := Record(dir, strings.NewReader(bashPayload(t, "pytest -q", "3 passed", ""))); err != nil {
		t.Fatal(err)
	}
	got, err := Since(dir, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Command != "pytest -q" || got[0].Stdout != "3 passed" {
		t.Fatalf("Since = %+v", got)
	}
	if got[0].ExitCode != nil {
		t.Fatalf("ExitCode = %d, ma il payload non lo riporta", *got[0].ExitCode)
	}
}

func TestRecordIgnoresOtherTools(t *testing.T) {
	dir := t.TempDir()
	payload := `{"tool_name":"Edit","tool_input":{"file_path":"a.py"},"tool_response":{"filePath":"a.py"}}`
	if err := Record(dir, strings.NewReader(payload)); err != nil {
		t.Fatal(err)
	}
	got, err := Since(dir, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("Since = %+v, attesi nessun comando", got)
	}
}

func TestRecordTruncates(t *testing.T) {
	dir := t.TempDir()
	stdout := strings.Repeat("a", 6000) + strings.Repeat("b", 4000)
	stderr := strings.Repeat("è", 5000) // 2 byte ciascuna: il troncamento conta caratteri, non byte
	if err := Record(dir, strings.NewReader(bashPayload(t, "make", stdout, stderr))); err != nil {
		t.Fatal(err)
	}
	got, err := Since(dir, time.Time{})
	if err != nil || len(got) != 1 {
		t.Fatalf("Since = %+v, %v", got, err)
	}
	if len(got[0].Stdout) != 4000 || got[0].Stdout != strings.Repeat("b", 4000) {
		t.Fatalf("stdout troncato male: len %d", len(got[0].Stdout))
	}
	if got[0].Stderr != strings.Repeat("è", 4000) || !utf8.ValidString(got[0].Stderr) {
		t.Fatalf("stderr troncato male: %d caratteri", utf8.RuneCountInString(got[0].Stderr))
	}
}

func TestSince(t *testing.T) {
	dir := t.TempDir()
	t1 := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	writeCommands(t, dir,
		Command{Time: t1, Command: "uno"},
		Command{Time: t1.Add(time.Minute), Command: "due"},
	)
	got, err := Since(dir, t1)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Command != "due" {
		t.Fatalf("Since(t1) = %+v", got)
	}
	got, err = Since(t.TempDir(), time.Time{})
	if err != nil || len(got) != 0 {
		t.Fatalf("senza file: %+v, %v", got, err)
	}
}

func TestSinceSkipsCorruptLines(t *testing.T) {
	dir := t.TempDir()
	good := `{"time":"2026-01-01T00:00:00Z","command":"pytest -q"}`
	if err := os.WriteFile(filepath.Join(dir, "commands.jsonl"), []byte(good+"\n{\"time\":\"2026-01-0\n"+good+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := Since(dir, time.Time{})
	if err != nil || len(got) != 2 {
		t.Fatalf("got %d comandi, err %v", len(got), err)
	}
}

// Il payload di PostToolUseFailure non ha tool_response: il campo error è l'output, e il comando è fallito.
func TestRecordFailedBash(t *testing.T) {
	dir := t.TempDir()
	payload := `{"tool_name":"Bash","tool_input":{"command":"./pytest"},"error":"Command exited with non-zero status code 1"}`
	if err := Record(dir, strings.NewReader(payload)); err != nil {
		t.Fatal(err)
	}
	got, err := Since(dir, time.Time{})
	if err != nil || len(got) != 1 || !strings.Contains(got[0].Stderr, "non-zero status code 1") {
		t.Fatalf("Since = %+v, %v", got, err)
	}
	runs := ParseTests(got)
	if len(runs) != 1 || runs[0].Tool != "pytest" || runs[0].State != "fail" {
		t.Fatalf("ParseTests = %+v, atteso pytest fail", runs)
	}
}

// Un fallimento dopo un successo dello stesso tool vince: la card Test non resta verde.
func TestRecordFailureAfterPassIsFail(t *testing.T) {
	dir := t.TempDir()
	for _, p := range []string{
		bashPayload(t, "pytest", "42 passed in 8s", ""),
		`{"tool_name":"Bash","tool_input":{"command":"./pytest"},"error":"Command exited with non-zero status code 1"}`,
	} {
		if err := Record(dir, strings.NewReader(p)); err != nil {
			t.Fatal(err)
		}
	}
	got, err := Since(dir, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if runs := ParseTests(got); len(runs) != 1 || runs[0].State != "fail" {
		t.Fatalf("ParseTests = %+v, atteso fail", runs)
	}
}
