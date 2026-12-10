package feedback

import (
	"errors"
	"strings"
	"testing"
)

func TestFeedbackLifecycle(t *testing.T) {
	dir := t.TempDir()
	a, err := Add(dir, Comment{Round: 1, Target: Target{Kind: "intent", Ref: "sconto-15"}, Text: "uno"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := Add(dir, Comment{Round: 1, Target: Target{Kind: "intent", Ref: "sconto-15"}, Text: "due"})
	if err != nil {
		t.Fatal(err)
	}
	if a.ID != "c001" || b.ID != "c002" || a.Status != "open" {
		t.Fatalf("Add = %+v, %+v; voluto c001 e c002 aperti", a, b)
	}
	open, err := Open(dir)
	if err != nil || len(open) != 2 {
		t.Fatalf("Open = %+v, %v; voluti 2 commenti", open, err)
	}
	if err := MarkSent(dir, []string{a.ID}); err != nil {
		t.Fatal(err)
	}
	open, err = Open(dir)
	if err != nil || len(open) != 1 || open[0].ID != b.ID {
		t.Fatalf("dopo MarkSent: Open = %+v, %v; voluto solo %s", open, err, b.ID)
	}
}

func TestFormatContainsEvidence(t *testing.T) {
	c := Comment{
		ID:     "c001",
		Round:  1,
		Target: Target{Kind: "change", Ref: "k1"},
		Text:   "Il totale in checkout è cambiato senza motivo.",
		Evidence: map[string]any{
			"request":  "r001",
			"endpoint": "POST /checkout",
			"base":     "90",
			"head":     "85",
		},
	}
	got := Format([]Comment{c})
	for _, want := range []string{"POST /checkout", "90", "85", c.Text} {
		if !strings.Contains(got, want) {
			t.Fatalf("Format non contiene %q:\n%s", want, got)
		}
	}
}

func TestRemoveHidesFromOpen(t *testing.T) {
	dir := t.TempDir()
	a, _ := Add(dir, Comment{Round: 1, Target: Target{Kind: "intent", Ref: "x"}, Text: "uno"})
	if err := Remove(dir, a.ID); err != nil {
		t.Fatal(err)
	}
	open, err := Open(dir)
	if err != nil || len(open) != 0 {
		t.Fatalf("dopo Remove: Open = %+v, %v; voluto nessun commento", open, err)
	}
}

func TestRestoreBringsBack(t *testing.T) {
	dir := t.TempDir()
	a, _ := Add(dir, Comment{Round: 1, Target: Target{Kind: "intent", Ref: "x"}, Text: "uno"})
	_ = Remove(dir, a.ID)
	if err := Restore(dir, a.ID); err != nil {
		t.Fatal(err)
	}
	open, err := Open(dir)
	if err != nil || len(open) != 1 || open[0].ID != a.ID {
		t.Fatalf("dopo Restore: Open = %+v, %v; voluto %s", open, err, a.ID)
	}
}

func TestRemoveKeepsIDsUnique(t *testing.T) {
	dir := t.TempDir()
	a, _ := Add(dir, Comment{Round: 1, Target: Target{Kind: "intent", Ref: "x"}, Text: "uno"})
	_ = Remove(dir, a.ID)
	b, err := Add(dir, Comment{Round: 1, Target: Target{Kind: "intent", Ref: "x"}, Text: "due"})
	if err != nil {
		t.Fatal(err)
	}
	if b.ID == a.ID {
		t.Fatalf("ID %s riusato dopo Remove", b.ID)
	}
}

func TestEdit(t *testing.T) {
	dir := t.TempDir()
	a, _ := Add(dir, Comment{Round: 1, Target: Target{Kind: "intent", Ref: "x"}, Text: "uno"})
	if err := Edit(dir, a.ID, "nuovo testo"); err != nil {
		t.Fatal(err)
	}
	open, _ := Open(dir)
	if len(open) != 1 || open[0].Text != "nuovo testo" {
		t.Fatalf("dopo Edit: %+v; voluto il testo nuovo", open)
	}
	if err := Edit(dir, "c999", "x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Edit di un ID inesistente = %v, atteso ErrNotFound", err)
	}
}
