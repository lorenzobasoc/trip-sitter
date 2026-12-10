package web

import (
	"slices"
	"testing"

	"trip-sitter/internal/intent"
	"trip-sitter/internal/model"
	"trip-sitter/internal/review"
	"trip-sitter/internal/reviewer"
	"trip-sitter/internal/rules"
)

// groupsOf costruisce le viste come index (una changeView e una findingView per voce) e le raggruppa.
func groupsOf(r *review.Round) []group {
	var cs []changeView
	for _, c := range r.Changes {
		cs = append(cs, changeView{Change: c, Count: 1})
	}
	var fs []findingView
	for _, f := range r.Findings {
		fs = append(fs, findingView{Finding: f})
	}
	return buildGroups(r, cs, fs, review.Blocking(r), nil)
}

func groupAt(gs []group, letter string) group {
	i := slices.IndexFunc(gs, func(g group) bool { return g.Letter == letter })
	if i < 0 {
		return group{}
	}
	return gs[i]
}

func keysOf(es []entry) []string {
	var ks []string
	for _, e := range es {
		ks = append(ks, e.Key)
	}
	return ks
}

func TestGroupsPlaceChangeByIntent(t *testing.T) {
	r := &review.Round{
		Intents: []intent.Intent{{ID: "a", Title: "Sconto"}, {ID: "b", Title: "Tasse", Rationale: "Aliquota nuova"}},
		Changes: []model.Change{{Key: "k1", Relevance: "high", Intents: []string{"b"}}},
	}
	gs := groupsOf(r)
	b := groupAt(gs, "B")
	if len(gs) != 2 || b.Title != "Tasse" || b.Note != "Aliquota nuova" || !slices.Equal(keysOf(b.Entries), []string{"B1"}) {
		t.Fatalf("gruppi = %+v", gs)
	}
	if e := b.Entries[0]; e.Kind != "change" || e.Ref != "k1" || e.State != "open" || !e.Blocking {
		t.Fatalf("voce = %+v", e)
	}
}

func TestGroupsUndeclaredChange(t *testing.T) {
	r := &review.Round{
		Changes:    []model.Change{{Key: "k1", Relevance: "low", Undeclared: true}},
		Undeclared: []intent.Hunk{{File: "backend/main.py", Start: 10, End: 12}},
	}
	x := groupAt(groupsOf(r), "X")
	if x.Title != "Undeclared changes" || !slices.Equal(keysOf(x.Entries), []string{"X1", "X2"}) {
		t.Fatalf("gruppo X = %+v", x)
	}
	if x.Entries[0].Ref != "k1" || x.Entries[1].Kind != "undeclared" || x.Entries[1].Ref != "backend/main.py:10-12" {
		t.Fatalf("voci X = %+v", x.Entries)
	}
}

func TestGroupsNotLinked(t *testing.T) {
	r := &review.Round{Changes: []model.Change{{Key: "k1", Relevance: "low"}}}
	y := groupAt(groupsOf(r), "Y")
	if y.Title != "Not linked to a change" || !slices.Equal(keysOf(y.Entries), []string{"Y1"}) {
		t.Fatalf("gruppo Y = %+v", y)
	}
}

func TestGroupsNoIntents(t *testing.T) {
	r := &review.Round{
		Changes: []model.Change{{Key: "k1", Relevance: "low", Undeclared: true}, {Key: "k2", Relevance: "low"}},
	}
	gs := groupsOf(r)
	if got := []string{gs[0].Letter, gs[1].Letter}; len(gs) != 2 || !slices.Equal(got, []string{"X", "Y"}) {
		t.Fatalf("gruppi visibili = %+v", gs)
	}
}

func TestGroupsFindingByLine(t *testing.T) {
	r := &review.Round{
		Intents:  []intent.Intent{{ID: "a", Title: "Sconto"}},
		ByIntent: map[string][]intent.Hunk{"a": {{File: "backend/pricing.py", Start: 3, End: 4}}},
		Changes:  []model.Change{{Key: "k1", Relevance: "low", Intents: []string{"a"}}},
		Findings: []reviewer.Finding{
			{ID: "f1", File: "backend/pricing.py", Line: 4, Status: "confirmed", ConfirmedBy: []string{"k1"}},
			{ID: "f2", File: "backend/other.py", Line: 9, Status: "unverified"},
		},
	}
	gs := groupsOf(r)
	a := groupAt(gs, "A")
	if !slices.Equal(keysOf(a.Entries), []string{"A1", "A2", "A3"}) || a.Entries[1].Ref != "f1" || a.Entries[1].State != "open" {
		t.Fatalf("gruppo A = %+v", a.Entries)
	}
	if y := groupAt(gs, "Y"); !slices.Equal(keysOf(y.Entries), []string{"Y1"}) || y.Entries[0].State != "unverified" {
		t.Fatalf("gruppo Y = %+v", y.Entries)
	}
}

// Una riga fuori dagli hunk ma nello stesso file va all'intento che tocca quel file, poi a X se c'è un hunk non dichiarato nel file.
func TestGroupsFindingSameFile(t *testing.T) {
	r := &review.Round{
		Intents: []intent.Intent{{ID: "a", Title: "Sconto"}, {ID: "b", Title: "Tasse"}},
		ByIntent: map[string][]intent.Hunk{
			"a": {{File: "backend/main.py", Start: 1, End: 2}},
			"b": {{File: "backend/pricing.py", Start: 7, End: 12}},
		},
		Findings: []reviewer.Finding{{ID: "f1", File: "backend/pricing.py", Line: 13, Status: "unverified"}},
	}
	gs := groupsOf(r)
	if b := groupAt(gs, "B"); !slices.Equal(keysOf(b.Entries), []string{"B1", "B2"}) || b.Entries[0].Ref != "f1" {
		t.Fatalf("gruppo B = %+v, atteso f1", b.Entries)
	}
	if y := groupAt(gs, "Y"); len(y.Entries) != 0 {
		t.Fatalf("gruppo Y = %+v, atteso vuoto", y.Entries)
	}

	r = &review.Round{
		Intents:    []intent.Intent{{ID: "a", Title: "Sconto"}},
		ByIntent:   map[string][]intent.Hunk{"a": {{File: "backend/main.py", Start: 1, End: 2}}},
		Undeclared: []intent.Hunk{{File: "backend/pricing.py", Start: 20, End: 21}},
		Findings:   []reviewer.Finding{{ID: "f1", File: "backend/pricing.py", Line: 13, Status: "unverified"}},
	}
	if x := groupAt(groupsOf(r), "X"); !slices.Equal(keysOf(x.Entries), []string{"X1", "X2"}) || x.Entries[1].Ref != "f1" {
		t.Fatalf("gruppo X = %+v, atteso f1 in coda", x.Entries)
	}
}

func TestGroupsChangeInTwoIntents(t *testing.T) {
	r := &review.Round{
		Intents: []intent.Intent{{ID: "a"}, {ID: "b"}},
		Changes: []model.Change{{Key: "k1", Relevance: "low", Intents: []string{"a", "b"}}},
	}
	gs := groupsOf(r)
	a, b := groupAt(gs, "A"), groupAt(gs, "B")
	if !slices.Equal(keysOf(a.Entries), []string{"A1"}) || len(b.Entries) != 0 || !slices.Equal(a.Entries[0].Also, []string{"B"}) {
		t.Fatalf("gruppi A = %+v, B = %+v", a, b)
	}
}

func TestGroupKeysSequential(t *testing.T) {
	r := &review.Round{
		Intents: []intent.Intent{{ID: "a"}},
		Changes: []model.Change{
			{Key: "k1", Relevance: "low", Intents: []string{"a"}},
			{Key: "k2", Relevance: "low", Intents: []string{"a"}},
			{Key: "k3", Relevance: "low", Undeclared: true},
		},
		Undeclared: []intent.Hunk{{File: "backend/main.py", Start: 10, End: 12}},
	}
	gs := groupsOf(r)
	if a := keysOf(groupAt(gs, "A").Entries); !slices.Equal(a, []string{"A1", "A2"}) {
		t.Fatalf("chiavi A = %v", a)
	}
	if x := keysOf(groupAt(gs, "X").Entries); !slices.Equal(x, []string{"X1", "X2"}) {
		t.Fatalf("chiavi X = %v", x)
	}
}

func TestBlockingOrder(t *testing.T) {
	r := &review.Round{
		Intents:  []intent.Intent{{ID: "a"}},
		ByIntent: map[string][]intent.Hunk{"a": {{File: "backend/pricing.py", Start: 3, End: 4}}},
		Changes: []model.Change{
			{Key: "m", Relevance: "medium", Intents: []string{"a"}},
			{Key: "h", Relevance: "high", Intents: []string{"a"}},
		},
		Findings:   []reviewer.Finding{{ID: "f1", File: "backend/pricing.py", Line: 3, Status: "confirmed", ConfirmedBy: []string{"h"}}},
		Undeclared: []intent.Hunk{{File: "backend/main.py", Start: 10, End: 12}},
		Untested:   []string{"GET /old"},
	}
	got := keysOf(blockingEntries(groupsOf(r)))
	if want := []string{"A2", "A3", "X1", "A1", "Y1"}; !slices.Equal(got, want) {
		t.Fatalf("ordine bloccanti = %v, atteso %v", got, want)
	}
}

func TestPlaceRulesByFirstChange(t *testing.T) {
	r := &review.Round{
		Intents: []intent.Intent{{ID: "a"}, {ID: "b"}},
		Changes: []model.Change{
			{Key: "k1", Endpoint: "GET /users", Path: "/0/last_seen", Relevance: "low", Intents: []string{"b"}},
			{Key: "k2", Endpoint: "GET /users", Path: "/1/last_seen", Relevance: "low", Intents: []string{"a"}},
		},
	}
	gs := groupsOf(r)
	rest := placeRules(gs, r.Changes, []rules.Rule{{Endpoint: "GET /users", Path: "/*/last_seen"}, {Endpoint: "GET /x", Path: "/y"}})
	a, b := groupAt(gs, "A"), groupAt(gs, "B")
	if len(b.Rules) != 1 || b.Rules[0].Key != "B1" || len(a.Rules) != 0 {
		t.Fatalf("regola agganciata a %+v, atteso al margine di B1", gs)
	}
	if len(rest) != 1 || rest[0].Endpoint != "GET /x" {
		t.Fatalf("regole senza change = %+v, atteso solo GET /x", rest)
	}
}

func TestFindingViaConfirmingChange(t *testing.T) {
	r := &review.Round{
		Changes:  []model.Change{{Key: "k1", Relevance: "low"}},
		Findings: []reviewer.Finding{{ID: "f1", File: "x.py", Line: 1, Status: "confirmed", ConfirmedBy: []string{"gone", "k1"}}},
	}
	f := groupAt(groupsOf(r), "Y").Entries[1]
	if f.Kind != "finding" || f.Via != "Y1" {
		t.Fatalf("finding = %+v, atteso Via Y1", f)
	}
}
