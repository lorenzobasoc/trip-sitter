package web

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"trip-sitter/internal/model"
	"trip-sitter/internal/review"
	"trip-sitter/internal/workspace"
)

// mapRound: GET /trips cambiato, POST /trips/{id}/flights nuovo, DELETE /flights/{id} rimosso,
// GET /trips/{id}/export non testato, GET /flights/{id} invariato.
func mapRound() *review.Round {
	return &review.Round{
		N:         2,
		Area:      workspace.Area{BE: true},
		Endpoints: []string{"GET /trips", "POST /trips/{id}/flights", "GET /trips/{id}/export", "GET /flights/{id}"},
		Requests: []model.Request{
			{ID: "r001", Method: "GET", Path: "/trips?from=2026-01-01"},
			{ID: "r002", Method: "POST", Path: "/trips/7/flights"},
			{ID: "r003", Method: "GET", Path: "/flights/3"},
		},
		Base: []model.Response{
			{RequestID: "r001", Status: 200, Queries: []string{"SELECT * FROM trips"}},
			{RequestID: "r002", Status: 404},
			{RequestID: "r003", Status: 200},
		},
		Head: []model.Response{
			{RequestID: "r001", Status: 200, Queries: []string{"SELECT * FROM trips WHERE date >= :from"}},
			{RequestID: "r002", Status: 201},
			{RequestID: "r003", Status: 200},
		},
		Changes: []model.Change{
			{Key: "k1", RequestID: "r001", Endpoint: "GET /trips", Kind: "queries", Relevance: "high"},
			{Key: "k2", RequestID: "r001", Endpoint: "GET /trips", Kind: "changed", Path: "/0/id", Relevance: "high"},
			{Key: "k3", Endpoint: "POST /trips/{id}/flights", Kind: "new-endpoint", Relevance: "medium"},
			{Key: "k4", Endpoint: "DELETE /flights/{id}", Kind: "removed-endpoint", Relevance: "high"},
		},
		Untested: []string{"GET /trips/{id}/export"},
	}
}

func nodeOf(t *testing.T, gs []endpointGroup, key string) endpointNode {
	t.Helper()
	for _, g := range gs {
		for _, n := range g.Nodes {
			if n.Method+" "+n.Path == key {
				return n
			}
		}
	}
	t.Fatalf("nessun nodo %q in %+v", key, gs)
	return endpointNode{}
}

func TestEndpointMapStates(t *testing.T) {
	gs := endpointMap(mapRound())
	want := map[string]string{
		"GET /trips":               "changed",
		"POST /trips/{id}/flights": "new",
		"DELETE /flights/{id}":     "removed",
		"GET /trips/{id}/export":   "untested",
		"GET /flights/{id}":        "same",
	}
	for key, state := range want {
		if got := nodeOf(t, gs, key).State; got != state {
			t.Errorf("%s: stato %q, atteso %q", key, got, state)
		}
	}
}

func TestEndpointMapCountsRequestsAndDiffs(t *testing.T) {
	gs := endpointMap(mapRound())
	if n := nodeOf(t, gs, "GET /trips"); n.Requests != 1 || n.Diffs != 2 {
		t.Errorf("GET /trips: richieste %d, differenze %d; attese 1 e 2", n.Requests, n.Diffs)
	}
	if n := nodeOf(t, gs, "POST /trips/{id}/flights"); n.Requests != 1 || n.Diffs != 0 {
		t.Errorf("POST flights: richieste %d, differenze %d; attese 1 e 0", n.Requests, n.Diffs)
	}
	if n := nodeOf(t, gs, "GET /trips/{id}/export"); n.Requests != 0 {
		t.Errorf("export: richieste %d, attese 0", n.Requests)
	}
}

func TestEndpointMapGroupsByFirstSegment(t *testing.T) {
	gs := endpointMap(mapRound())
	var names []string
	for _, g := range gs {
		names = append(names, g.Name)
	}
	if !slices.Equal(names, []string{"flights", "trips"}) {
		t.Fatalf("gruppi = %v, attesi [flights trips]", names)
	}
	for _, g := range gs {
		if g.Name == "trips" && len(g.Nodes) != 3 {
			t.Errorf("gruppo trips: %d nodi, attesi 3", len(g.Nodes))
		}
	}
}

func TestPipelineMarksDivergence(t *testing.T) {
	nodes := pipeline(mapRound(), "GET /trips")
	if len(nodes) != 4 {
		t.Fatalf("pipeline: %d nodi, attesi 4", len(nodes))
	}
	q := nodes[1]
	if q.Title != "QUERIES" || !q.Diverges {
		t.Fatalf("nodo QUERIES = %+v, atteso con Diverges", q)
	}
	sides := map[string]bool{}
	for _, l := range q.Lines {
		sides[l.Side] = true
	}
	if !sides["base"] || !sides["head"] {
		t.Errorf("linee QUERIES = %+v, attese linee base e head", q.Lines)
	}
}

func TestPipelineUnknownEndpoint(t *testing.T) {
	if got := pipeline(mapRound(), "GET /nope"); got != nil {
		t.Errorf("pipeline di endpoint sconosciuto = %+v, atteso nil", got)
	}
}

func TestMapPageShowsLegendAndDetail(t *testing.T) {
	rec := do(t, Handler(t.TempDir(), mapRound(), nil, make(chan string, 1)), http.MethodGet, "/backend/map?endpoint=GET%20/trips", "")
	body := rec.Body.String()
	for _, want := range []string{"QUERIES", `class="legend"`, "GET /trips", "unchanged"} {
		if !strings.Contains(body, want) {
			t.Errorf("pagina mappa senza %q", want)
		}
	}
}
