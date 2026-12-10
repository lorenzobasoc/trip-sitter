package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"trip-sitter/internal/feedback"
	"trip-sitter/internal/intent"
	"trip-sitter/internal/review"
	"trip-sitter/internal/testutil"
)

// changedRepo crea una repo con un file modificato fuori da backend/frontend: il giro non tocca i servizi.
func changedRepo(t *testing.T) (dir, stateDir string) {
	t.Helper()
	dir = t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=Test", "-c", "user.email=test@example.com"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-q")
	write("README.md", "uno\n")
	write(".trip-sitter.json", `{"reviewer":{"disabled":true}}`+"\n") // niente claude vero nei test
	git("add", "README.md")
	git("commit", "-q", "-m", "base")
	write("README.md", "due\n")
	return dir, filepath.Join(dir, ".trip-sitter")
}

func TestStopHookSentBack(t *testing.T) {
	dir, stateDir := changedRepo(t)
	var stdout bytes.Buffer
	serve := func(r *review.Round) (string, error) {
		_, err := feedback.Add(stateDir, feedback.Comment{
			Round:  r.N,
			Target: feedback.Target{Kind: "undeclared", Ref: "README.md:1-1"},
			Text:   "Il README non doveva cambiare.",
		})
		return "sent_back", err
	}
	if err := StopHook(context.Background(), dir, strings.NewReader("{}"), &stdout, fakeSession{serve}); err != nil {
		t.Fatal(err)
	}
	var out struct {
		Decision string `json:"decision"`
		Reason   string `json:"reason"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		t.Fatalf("stdout non è JSON: %v\n%s", err, stdout.String())
	}
	if out.Decision != "block" || !strings.Contains(out.Reason, "Il README non doveva cambiare.") {
		t.Fatalf("output = %+v; voluto block con il testo del commento", out)
	}
	if open, _ := feedback.Open(stateDir); len(open) != 0 {
		t.Fatalf("commenti ancora aperti dopo il blocco: %+v", open)
	}
}

func TestStopHookApproved(t *testing.T) {
	dir, _ := changedRepo(t)
	var stdout bytes.Buffer
	serve := func(*review.Round) (string, error) { return "approved", nil }
	if err := StopHook(context.Background(), dir, strings.NewReader("{}"), &stdout, fakeSession{serve}); err != nil {
		t.Fatal(err)
	}
	if stdout.Len() != 0 {
		t.Fatalf("stdout non vuoto: %s", stdout.String())
	}
}

func TestStopHookNoChanges(t *testing.T) {
	dir := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=Test", "-c", "user.email=test@example.com"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("uno\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".trip-sitter.json"), []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", "README.md")
	git("commit", "-q", "-m", "base")
	var stdout bytes.Buffer
	serve := func(*review.Round) (string, error) {
		t.Fatal("serve chiamato senza modifiche")
		return "", nil
	}
	if err := StopHook(context.Background(), dir, strings.NewReader("{}"), &stdout, fakeSession{serve}); err != nil {
		t.Fatal(err)
	}
	if stdout.Len() != 0 {
		t.Fatalf("stdout non vuoto: %s", stdout.String())
	}
}

func TestDeclareChangeTool(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	serverT, clientT := mcp.NewInMemoryTransports()
	if _, err := NewMCPServer(dir).Connect(ctx, serverT, nil); err != nil {
		t.Fatal(err)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "v0.0.1"}, nil)
	cs, err := client.Connect(ctx, clientT, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name: "declare_change",
		Arguments: map[string]any{
			"intent_id": "sconto-15",
			"title":     "Sconto al 15%",
			"rationale": "Richiesta commerciale",
			"symbols":   []string{"backend/app/pricing.py::calcola_sconto"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("tool in errore: %+v", res.Content)
	}
	got, err := intent.Load(dir)
	if err != nil || len(got) != 1 || got[0].ID != "sconto-15" {
		t.Fatalf("intent.Load = %+v, %v; voluto sconto-15", got, err)
	}
}

func TestStopHookSkipsInsideReviewer(t *testing.T) {
	dir, _ := changedRepo(t)
	t.Setenv("TRIP_SITTER_REVIEWER", "1")
	var stdout bytes.Buffer
	serve := func(*review.Round) (string, error) {
		t.Fatal("serve chiamato dentro il revisore")
		return "", nil
	}
	if err := StopHook(context.Background(), dir, strings.NewReader("{}"), &stdout, fakeSession{serve}); err != nil {
		t.Fatal(err)
	}
	if stdout.Len() != 0 {
		t.Fatalf("stdout non vuoto: %s", stdout.String())
	}
}

// fakeSession: sessione di prova senza pagina; serve è la decisione.
type fakeSession struct {
	serve func(*review.Round) (string, error)
}

func (f fakeSession) Progress(review.Event) {}

func (f fakeSession) Serve(r *review.Round) (string, error) { return f.serve(r) }

// recordSession registra i passi e se uno arriva dopo Serve.
type recordSession struct {
	events []review.Event
	served bool
	late   bool
}

func (s *recordSession) Progress(e review.Event) {
	s.late = s.late || s.served
	s.events = append(s.events, e)
}

func (s *recordSession) Serve(*review.Round) (string, error) {
	s.served = true
	return "approved", nil
}

func TestStopHookReportsProgressBeforeServe(t *testing.T) {
	testutil.RequireDeps(t)
	dir := testutil.NewSampleRepo(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	cfg := `{"copy_files":["backend/.env"],"backend":{"dir":"backend","start":"uvicorn app.main:app --port {port}","reset_db":"python seed.py","port":` + strconv.Itoa(port) + `},"frontend":{"dir":"frontend","components":"src/components"},"reviewer":{"disabled":true}}`
	if err := os.WriteFile(filepath.Join(dir, ".trip-sitter.json"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", filepath.Join(testutil.Root(), "testdata", ".venv", "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
	sess := &recordSession{}
	var out bytes.Buffer
	if err := StopHook(context.Background(), dir, strings.NewReader("{}"), &out, sess); err != nil {
		t.Fatal(err)
	}
	if len(sess.events) == 0 || sess.events[0].Step != "base started" {
		t.Fatalf("passi = %+v", sess.events)
	}
	if !sess.served || sess.late {
		t.Fatalf("served = %v, passo arrivato dopo Serve = %v", sess.served, sess.late)
	}
}
