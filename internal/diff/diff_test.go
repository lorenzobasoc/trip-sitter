package diff

import (
	"testing"

	"trip-sitter/internal/model"
)

func response(id string, status int, body string) model.Response {
	return model.Response{RequestID: id, Status: status, Body: []byte(body)}
}

func TestCompareRemovedField(t *testing.T) {
	changes := Compare("GET /items", response("r001", 200, `{"a":1,"b":2}`), response("r001", 200, `{"a":1}`))
	if len(changes) != 1 {
		t.Fatalf("got %d changes: %+v", len(changes), changes)
	}
	got := changes[0]
	if got.Kind != "removed" || got.Path != "/b" || got.Base != "2" || got.Head != "" || got.Relevance != "high" {
		t.Fatalf("unexpected change: %+v", got)
	}
	if got.RequestID != "r001" || got.Endpoint != "GET /items" {
		t.Fatalf("missing identity: %+v", got)
	}
}

func TestCompareChangedValue(t *testing.T) {
	changes := Compare("POST /checkout", response("r002", 200, `{"total":90}`), response("r002", 200, `{"total":85}`))
	if len(changes) != 1 {
		t.Fatalf("got %d changes: %+v", len(changes), changes)
	}
	got := changes[0]
	if got.Kind != "changed" || got.Path != "/total" || got.Base != "90" || got.Head != "85" || got.Relevance != "high" {
		t.Fatalf("unexpected change: %+v", got)
	}
}

func TestCompareAddedField(t *testing.T) {
	changes := Compare("GET /items", response("r001", 200, `{"a":1}`), response("r001", 200, `{"a":1,"b":3}`))
	if len(changes) != 1 || changes[0].Kind != "added" || changes[0].Path != "/b" || changes[0].Head != "3" || changes[0].Relevance != "medium" {
		t.Fatalf("unexpected changes: %+v", changes)
	}
}

func TestCompareStatus(t *testing.T) {
	changes := Compare("GET /health", response("r001", 200, `{}`), response("r001", 500, `{}`))
	if len(changes) != 1 || changes[0].Kind != "status" || changes[0].Path != "" || changes[0].Base != "200" || changes[0].Head != "500" || changes[0].Relevance != "high" {
		t.Fatalf("unexpected changes: %+v", changes)
	}
}

func TestCompareNonJSON(t *testing.T) {
	changes := Compare("GET /page", response("r001", 200, `<html>a`), response("r001", 200, `<html>b`))
	if len(changes) != 1 || changes[0].Kind != "changed" || changes[0].Path != "" || changes[0].Base != `<html>a` || changes[0].Head != `<html>b` {
		t.Fatalf("unexpected changes: %+v", changes)
	}

	if changes := Compare("GET /empty", response("r002", 204, ""), response("r002", 204, "")); len(changes) != 0 {
		t.Fatalf("blank 204 responses changed: %+v", changes)
	}

	if changes := Compare("GET /mixed", response("r003", 200, `{"a":1}`), response("r003", 200, `not json`)); len(changes) != 1 || changes[0].Path != "" {
		t.Fatalf("mixed JSON did not fall back to raw comparison: %+v", changes)
	}
}

func TestCompareQueries(t *testing.T) {
	base := response("r001", 200, `{}`)
	head := response("r001", 200, `{}`)
	base.Queries = []string{"SELECT 1"}
	head.Queries = []string{"SELECT 1", "SELECT 2"}
	changes := Compare("GET /items", base, head)
	if len(changes) != 1 || changes[0].Kind != "queries" || changes[0].Relevance != "medium" {
		t.Fatalf("unexpected query changes: %+v", changes)
	}

	base.Queries = []string{"SELECT 1", "SELECT 2"}
	head.Queries = []string{"SELECT 2", "SELECT 1"}
	changes = Compare("GET /items", base, head)
	if len(changes) != 1 || changes[0].Kind != "reordered" || changes[0].Relevance != "low" {
		t.Fatalf("query reorder not recognized: %+v", changes)
	}
}

func TestCompareCalls(t *testing.T) {
	base := response("r001", 200, `{}`)
	head := response("r001", 200, `{}`)
	base.Calls = []model.Call{{Method: "GET", URL: "/users", Status: 200}}
	head.Calls = []model.Call{{Method: "GET", URL: "/users", Status: 200}, {Method: "GET", URL: "/teams", Status: 200}}
	changes := Compare("GET /items", base, head)
	if len(changes) != 1 || changes[0].Kind != "calls" || changes[0].Relevance != "medium" {
		t.Fatalf("unexpected call changes: %+v", changes)
	}

	head.Calls[0].Status = 503
	head.Calls = head.Calls[:1]
	base.Calls = base.Calls[:1]
	if changes := Compare("GET /items", base, head); len(changes) != 0 {
		t.Fatalf("call status alone changed call identity: %+v", changes)
	}
}

func TestNoiseAndShape(t *testing.T) {
	const (
		id1 = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
		id2 = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	)
	endpoints := map[string]string{"r001": "GET /users", "r002": "POST /users"}
	run1 := []model.Response{
		response("r001", 200, `[{"id":"`+id1+`","last_seen":"2026-01-01T10:00:00Z","created_at":"2026-01-01T10:00:00Z"}]`),
		response("r002", 200, `[{"id":"stable","last_seen":"same"}]`),
	}
	run2 := []model.Response{
		response("r002", 200, `[{"id":"stable","last_seen":"same"}]`),
		response("r001", 200, `[{"id":"`+id2+`","last_seen":"2026-01-02T10:00:00Z","created_at":"2026-01-01T10:00:00Z"}]`),
	}
	noise := NoisePaths(endpoints, run1, run2)
	for _, key := range []string{"GET /users|/*/id", "GET /users|/*/last_seen"} {
		if !noise[key] {
			t.Errorf("missing noise path %q in %v", key, noise)
		}
	}
	if noise["POST /users|/*/id"] || noise["POST /users|/*/last_seen"] {
		t.Errorf("responses were paired by slice position: %v", noise)
	}

	base := response("r001", 200, `[{"id":"`+id1+`","last_seen":"2026-01-01T10:00:00Z","created_at":"2026-01-01T10:00:00Z"}]`)
	head := response("r001", 200, `[{"id":"`+id2+`","last_seen":"2026-01-02T10:00:00Z","created_at":"01/01/2026"}]`)
	filtered := Filter(Compare("GET /users", base, head), noise, nil)
	if len(filtered) != 1 || filtered[0].Path != "/0/created_at" {
		t.Fatalf("noise/shape filter got %+v", filtered)
	}
	// Un UUID o un timestamp stabile sul base e diverso sulla head è una differenza reale.
	if changes := Compare("GET /users", response("r004", 200, `[{"id":"`+id1+`"}]`), response("r004", 200, `[{"id":"`+id2+`"}]`)); len(Filter(changes, nil, nil)) != 1 {
		t.Fatalf("UUID change on a field stable on base was filtered: %+v", Filter(changes, nil, nil))
	}

	timestampBase := response("r003", 200, `{"built_at":"2026-01-01T10:00:00Z"}`)
	timestampHead := response("r003", 200, `{"built_at":"2027-01-01T10:00:00Z"}`)
	if filtered := Filter(Compare("GET /users", timestampBase, timestampHead), nil, nil); len(filtered) != 1 {
		t.Fatalf("timestamp change on a field stable on base was filtered: %+v", filtered)
	}
}

func TestFilterBodyNoisePreservesMetadata(t *testing.T) {
	base := model.Response{
		RequestID: "r001",
		Status:    200,
		Body:      []byte(`[1,2]`),
		Queries:   []string{"SELECT a", "SELECT b"},
	}
	repeat := base
	repeat.Body = []byte(`[2,1]`)
	noise := NoisePaths(map[string]string{"r001": "GET /items"}, []model.Response{base}, []model.Response{repeat})

	head := base
	head.Status = 500
	head.Queries = []string{"SELECT extra"}
	head.Calls = []model.Call{{Method: "GET", URL: "http://localhost/rate"}}
	filtered := Filter(Compare("GET /items", base, head), noise, nil)
	for _, kind := range []string{"status", "queries", "calls"} {
		found := false
		for _, change := range filtered {
			if change.Kind == kind {
				found = true
			}
		}
		if !found {
			t.Errorf("body noise hid %s change: noise=%v changes=%+v", kind, noise, filtered)
		}
	}

	base.Queries = []string{"SELECT a", "SELECT b"}
	head = base
	head.Queries = []string{"SELECT b", "SELECT a"}
	filtered = Filter(Compare("GET /items", base, head), noise, nil)
	if len(filtered) != 1 || filtered[0].Kind != "reordered" {
		t.Fatalf("body noise hid query reorder: noise=%v changes=%+v", noise, filtered)
	}

	textBase := model.Response{RequestID: "r002", Status: 200, Body: []byte(`"a"`), Queries: []string{"SELECT 1"}}
	textRepeat := textBase
	textRepeat.Body = []byte(`"b"`)
	textNoise := NoisePaths(map[string]string{"r002": "GET /items"}, []model.Response{textBase}, []model.Response{textRepeat})
	textHead := textBase
	textHead.Body = []byte(`"b"`)
	textHead.Status = 500
	textHead.Queries = []string{"SELECT 2"}
	textHead.Calls = []model.Call{{Method: "GET", URL: "/health"}}
	filtered = Filter(Compare("GET /items", textBase, textHead), textNoise, nil)
	for _, kind := range []string{"status", "queries", "calls"} {
		found := false
		for _, change := range filtered {
			if change.Kind == kind {
				found = true
			}
		}
		if !found {
			t.Errorf("root text noise hid %s change: noise=%v changes=%+v", kind, textNoise, filtered)
		}
	}
	for _, change := range filtered {
		if change.Kind == "changed" {
			t.Errorf("root text noise was not filtered: noise=%v changes=%+v", textNoise, filtered)
		}
	}
}

func TestNormalizePath(t *testing.T) {
	if got, want := NormalizePath("/0/items/12/id"), "/*/items/*/id"; got != want {
		t.Fatalf("NormalizePath() = %q, want %q", got, want)
	}
}

func TestKeyStable(t *testing.T) {
	base, head := response("r001", 200, `{"items":[1,2]}`), response("r001", 200, `{"items":[1,3]}`)
	first, second := Compare("GET /items", base, head), Compare("GET /items", base, head)
	if len(first) != 1 || len(second) != 1 || first[0].Key == "" || first[0].Key != second[0].Key {
		t.Fatalf("unstable key: first=%+v second=%+v", first, second)
	}
}

func TestCompareArraysAndJSONPointers(t *testing.T) {
	t.Run("array order with duplicates", func(t *testing.T) {
		changes := Compare("GET /items", response("r001", 200, `[1,2,2]`), response("r001", 200, `[2,1,2]`))
		if len(changes) != 1 || changes[0].Kind != "reordered" || changes[0].Path != "" || changes[0].Relevance != "low" {
			t.Fatalf("unexpected reorder: %+v", changes)
		}
	})

	t.Run("array index changes and tail", func(t *testing.T) {
		changes := Compare("GET /items", response("r001", 200, `[1,2]`), response("r001", 200, `[1,3,4]`))
		if len(changes) != 2 || changes[0].Kind != "changed" || changes[0].Path != "/1" || changes[1].Kind != "added" || changes[1].Path != "/2" {
			t.Fatalf("unexpected array diff: %+v", changes)
		}
	})

	t.Run("escaped object keys and exact integers", func(t *testing.T) {
		changes := Compare("GET /items", response("r001", 200, `{"a/b":{"~key":9007199254740993}}`), response("r001", 200, `{"a/b":{"~key":9007199254740994}}`))
		if len(changes) != 1 || changes[0].Path != "/a~1b/~0key" || changes[0].Base != "9007199254740993" || changes[0].Head != "9007199254740994" {
			t.Fatalf("unexpected pointer or rounded integer: %+v", changes)
		}
	})
}

// Un campo nuovo in head che cambia a ogni run (now, id casuale) è rumore, misurato sulla head.
func TestAddedVolatileFieldIsNoise(t *testing.T) {
	endpoints := map[string]string{"r001": "GET /items"}
	base := response("r001", 200, `{"a":1}`)
	added := NoisePaths(endpoints, []model.Response{response("r001", 200, `{"a":1,"now":"t1"}`)}, []model.Response{response("r001", 200, `{"a":1,"now":"t2"}`)})
	if filtered := Filter(Compare("GET /items", base, response("r001", 200, `{"a":1,"now":"t1"}`)), nil, added); len(filtered) != 0 {
		t.Fatalf("volatile added field shown: %+v", filtered)
	}

	// Un campo presente in base e stabile lì, diverso in head, resta una differenza anche se varia in head.
	base = response("r001", 200, `{"v":"x"}`)
	added = NoisePaths(endpoints, []model.Response{response("r001", 200, `{"v":"t1"}`)}, []model.Response{response("r001", 200, `{"v":"t2"}`)})
	if filtered := Filter(Compare("GET /items", base, response("r001", 200, `{"v":"t1"}`)), nil, added); len(filtered) != 1 {
		t.Fatalf("changed field hidden by head noise: %+v", filtered)
	}
}
