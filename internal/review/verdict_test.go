package review

import (
	"slices"
	"testing"

	"trip-sitter/internal/intent"
	"trip-sitter/internal/model"
	"trip-sitter/internal/reviewer"
)

func hasReason(v Verdict, want string) bool {
	return slices.Contains(v.Reasons, want)
}

func TestVerdictNotReadyHigh(t *testing.T) {
	v := ComputeVerdict(&Round{Changes: []model.Change{{Key: "h1", Relevance: "high"}}})
	if v.Level != "not_ready" || !hasReason(v, "1 differenza alta non approvata") {
		t.Fatalf("verdict = %+v", v)
	}
}

func TestVerdictConfirmedFindingOpen(t *testing.T) {
	r := &Round{
		Changes:  []model.Change{{Key: "m1", Relevance: "medium"}, {Key: "h1", Relevance: "high", Approved: true}},
		Findings: []reviewer.Finding{{Status: "confirmed", ConfirmedBy: []string{"m1"}}},
	}
	v := ComputeVerdict(r)
	if v.Level != "not_ready" || !hasReason(v, "1 segnalazione confermata aperta") {
		t.Fatalf("verdict = %+v", v)
	}
}

func TestVerdictCheckUndeclared(t *testing.T) {
	v := ComputeVerdict(&Round{Undeclared: []intent.Hunk{{File: "main.py"}}})
	if v.Level != "check" || !hasReason(v, "1 modifica non dichiarata") {
		t.Fatalf("verdict = %+v", v)
	}
}

func TestVerdictCheckUntested(t *testing.T) {
	v := ComputeVerdict(&Round{Untested: []string{"GET /coupons"}})
	if v.Level != "check" || !hasReason(v, "1 endpoint non testato") {
		t.Fatalf("verdict = %+v", v)
	}
}

func TestVerdictReady(t *testing.T) {
	r := &Round{
		Changes:  []model.Change{{Key: "m1", Relevance: "medium", Approved: true}, {Key: "l1", Relevance: "low"}},
		Findings: []reviewer.Finding{{Status: "confirmed", ConfirmedBy: []string{"m1"}}},
	}
	for name, round := range map[string]*Round{"vuoto": {}, "tutto approvato": r} {
		v := ComputeVerdict(round)
		if v.Level != "ready" || len(v.Reasons) != 0 {
			t.Fatalf("%s: verdict = %+v", name, v)
		}
	}
}

func TestVerdictPlural(t *testing.T) {
	r := &Round{Changes: []model.Change{
		{Key: "h1", Relevance: "high"}, {Key: "h2", Relevance: "high"},
		{Key: "m1", Relevance: "medium"}, {Key: "m2", Relevance: "medium"},
	}}
	v := ComputeVerdict(r)
	for _, want := range []string{"2 differenze alte non approvate", "2 differenze medie non approvate"} {
		if !hasReason(v, want) {
			t.Fatalf("manca %q in %+v", want, v.Reasons)
		}
	}
}

func TestVerdictCountsKeysOnce(t *testing.T) {
	r := &Round{Changes: []model.Change{
		{Key: "k1", Relevance: "medium"}, {Key: "k1", Relevance: "medium"}, {Key: "k1", Relevance: "medium"},
	}}
	v := ComputeVerdict(r)
	if len(v.Reasons) != 1 || v.Reasons[0] != "1 differenza media non approvata" {
		t.Fatalf("reasons = %v", v.Reasons)
	}
}
