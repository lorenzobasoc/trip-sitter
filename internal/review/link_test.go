package review

import (
	"slices"
	"testing"

	"trip-sitter/internal/intent"
	"trip-sitter/internal/model"
)

func TestLink(t *testing.T) {
	r := &Round{
		ByIntent: map[string][]intent.Hunk{
			"a": {{File: "backend/app/pricing.py", Start: 10, End: 12}},
			"b": {{File: "backend/app/cart.py", Start: 5, End: 5}},
		},
		Intents:    []intent.Intent{{ID: "a"}, {ID: "b"}},
		Undeclared: []intent.Hunk{{File: "backend/app/main.py", Start: 40, End: 41}},
		Head: []model.Response{
			{RequestID: "r1", Lines: map[string][]int{"backend/app/pricing.py": {11}}},
			{RequestID: "r2", Lines: map[string][]int{"backend/app/main.py": {40}}},
			{RequestID: "r3"},
			{RequestID: "r4", Lines: map[string][]int{"backend/app/cart.py": {5}, "backend/app/pricing.py": {12}, "backend/app/main.py": {41}}},
		},
		Changes: []model.Change{
			{RequestID: "r1"},
			{RequestID: "r2"},
			{RequestID: "r3"},
			{RequestID: "r4"},
		},
	}
	Link(r)
	c := r.Changes
	if !slices.Equal(c[0].Intents, []string{"a"}) || c[0].Undeclared {
		t.Errorf("c1: Intents = %v, Undeclared = %v", c[0].Intents, c[0].Undeclared)
	}
	if c[1].Intents != nil || !c[1].Undeclared {
		t.Errorf("c2: Intents = %v, Undeclared = %v", c[1].Intents, c[1].Undeclared)
	}
	if c[2].Intents != nil || c[2].Undeclared {
		t.Errorf("c3: Intents = %v, Undeclared = %v", c[2].Intents, c[2].Undeclared)
	}
	if !slices.Equal(c[3].Intents, []string{"a", "b"}) || !c[3].Undeclared {
		t.Errorf("c4: Intents = %v, Undeclared = %v", c[3].Intents, c[3].Undeclared)
	}
}

// TestLinkNoLines: senza righe eseguite (Head senza Lines) nessuna change viene toccata.
func TestLinkNoLines(t *testing.T) {
	r := &Round{
		ByIntent:   map[string][]intent.Hunk{"a": {{File: "backend/app/pricing.py", Start: 10, End: 12}}},
		Intents:    []intent.Intent{{ID: "a"}},
		Undeclared: []intent.Hunk{{File: "backend/app/main.py", Start: 40, End: 41}},
		Head:       []model.Response{{RequestID: "r1"}},
		Changes:    []model.Change{{RequestID: "r1"}},
	}
	Link(r)
	if c := r.Changes[0]; c.Intents != nil || c.Undeclared {
		t.Fatalf("Intents = %v, Undeclared = %v", c.Intents, c.Undeclared)
	}
}
