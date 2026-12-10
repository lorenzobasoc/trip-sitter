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
	if v.Level != "not_ready" || !hasReason(v, "1 unapproved high difference") {
		t.Fatalf("verdict = %+v", v)
	}
}

func TestVerdictConfirmedFindingOpen(t *testing.T) {
	r := &Round{
		Changes:  []model.Change{{Key: "m1", Relevance: "medium"}, {Key: "h1", Relevance: "high", Approved: true}},
		Findings: []reviewer.Finding{{Status: "confirmed", ConfirmedBy: []string{"m1"}}},
	}
	v := ComputeVerdict(r)
	if v.Level != "not_ready" || !hasReason(v, "1 open confirmed finding") {
		t.Fatalf("verdict = %+v", v)
	}
}

func TestVerdictCheckUndeclared(t *testing.T) {
	v := ComputeVerdict(&Round{Undeclared: []intent.Hunk{{File: "main.py"}}})
	if v.Level != "check" || !hasReason(v, "1 undeclared change") {
		t.Fatalf("verdict = %+v", v)
	}
}

func TestVerdictCheckUntested(t *testing.T) {
	v := ComputeVerdict(&Round{Untested: []string{"GET /coupons"}})
	if v.Level != "check" || !hasReason(v, "1 untested endpoint") {
		t.Fatalf("verdict = %+v", v)
	}
}

func TestVerdictReady(t *testing.T) {
	f := reviewer.Finding{ID: "f001", File: "a.py", Text: "x", Status: "confirmed", ConfirmedBy: []string{"m1"}}
	r := &Round{
		Changes:      []model.Change{{Key: "m1", Relevance: "medium", Approved: true}, {Key: "l1", Relevance: "low"}},
		Findings:     []reviewer.Finding{f},
		ApprovedRefs: []string{FindingKey(f)},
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
	for _, want := range []string{"2 unapproved high differences", "2 unapproved medium differences"} {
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
	if len(v.Reasons) != 1 || v.Reasons[0] != "1 unapproved medium difference" {
		t.Fatalf("reasons = %v", v.Reasons)
	}
}

func TestBlockingKeysOnce(t *testing.T) {
	r := &Round{Changes: []model.Change{{Key: "k", Relevance: "high"}, {Key: "k", Relevance: "high"}}}
	if b := Blocking(r); !slices.Equal(b.High, []string{"k"}) {
		t.Fatalf("High = %v, voluto [k]", b.High)
	}
	r = &Round{Changes: []model.Change{{Key: "k", Relevance: "high", Approved: true}}}
	if b := Blocking(r); len(b.High) != 0 {
		t.Fatalf("High = %v, voluto vuoto", b.High)
	}
}

// Una segnalazione confermata da una change approvata non è approvata da sola: blocca finché non si approva lei.
func TestVerdictFindingNeedsItsOwnApproval(t *testing.T) {
	f := reviewer.Finding{ID: "f001", File: "a.py", Text: "x", Status: "confirmed", ConfirmedBy: []string{"m1"}}
	r := &Round{
		Changes:  []model.Change{{Key: "m1", Relevance: "medium", Approved: true}},
		Findings: []reviewer.Finding{f},
	}
	if v := ComputeVerdict(r); v.Level != "not_ready" || !hasReason(v, "1 open confirmed finding") {
		t.Fatalf("verdict = %+v", v)
	}
}
