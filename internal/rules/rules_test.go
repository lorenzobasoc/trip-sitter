package rules

import (
	"slices"
	"testing"

	"trip-sitter/internal/diff"
	"trip-sitter/internal/model"
)

func approval(key, endpoint, path string, round int) model.Approval {
	return model.Approval{Key: key, Endpoint: endpoint, Path: path, Kind: "changed", Round: round}
}

func TestSuggestTwoRounds(t *testing.T) {
	apps := []model.Approval{
		approval("a", "GET /users", "/*/last_seen", 1),
		approval("b", "GET /users", "/*/last_seen", 2),
	}
	got := Suggest(apps, nil)
	want := []Rule{{Endpoint: "GET /users", Path: "/*/last_seen", Action: "ignore"}}
	if !slices.Equal(got, want) {
		t.Fatalf("Suggest = %+v, atteso %+v", got, want)
	}
}

func TestSuggestSameKeyNotCounted(t *testing.T) {
	apps := []model.Approval{
		approval("a", "GET /users", "/*/last_seen", 1),
		approval("a", "GET /users", "/*/last_seen", 2),
	}
	if got := Suggest(apps, nil); len(got) != 0 {
		t.Fatalf("stessa Key in due giri non deve proporre: %+v", got)
	}
}

func TestSuggestSkipsExisting(t *testing.T) {
	apps := []model.Approval{
		approval("a", "GET /users", "/*/last_seen", 1),
		approval("b", "GET /users", "/*/last_seen", 2),
	}
	existing := []Rule{{Endpoint: "GET /users", Path: "/*/last_seen", Action: "ignore"}}
	if got := Suggest(apps, existing); len(got) != 0 {
		t.Fatalf("regola già presente proposta di nuovo: %+v", got)
	}
}

func TestNoiseKeysFilters(t *testing.T) {
	rs := []Rule{{Endpoint: "GET /users", Path: "/*/last_seen", Action: "ignore"}}
	changes := []model.Change{{Endpoint: "GET /users", Kind: "changed", Path: "/0/last_seen", Base: `"a"`, Head: `"b"`}}
	if got := diff.Filter(changes, NoiseKeys(rs), nil); len(got) != 0 {
		t.Fatalf("la change su /0/last_seen doveva essere filtrata: %+v", got)
	}
}

func TestLoadMissing(t *testing.T) {
	got, err := Load(t.TempDir())
	if err != nil || got != nil {
		t.Fatalf("Load senza file = %+v, %v; atteso nil, nil", got, err)
	}
}

func TestAddNoDuplicates(t *testing.T) {
	dir := t.TempDir()
	r := Rule{Endpoint: "GET /users", Path: "/0/last_seen"} // Action vuota
	if err := Add(dir, r); err != nil {
		t.Fatal(err)
	}
	if err := Add(dir, r); err != nil {
		t.Fatal(err)
	}
	got, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	want := []Rule{{Endpoint: "GET /users", Path: "/*/last_seen", Action: "ignore"}}
	if !slices.Equal(got, want) {
		t.Fatalf("Load = %+v, atteso %+v", got, want)
	}
}
