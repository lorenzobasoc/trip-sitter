package web

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"trip-sitter/internal/gen"
	"trip-sitter/internal/model"
	"trip-sitter/internal/review"
)

// endpointNode è un endpoint della mappa; State è changed|new|removed|same|untested.
type endpointNode struct {
	Method, Path, State string
	Requests, Diffs     int
}

// Key è "GET /trips": con questo nome l'endpoint si apre in ?endpoint=.
func (n endpointNode) Key() string { return n.Method + " " + n.Path }

// endpointGroup raggruppa gli endpoint per risorsa: il primo segmento del percorso.
type endpointGroup struct {
	Name  string
	Nodes []endpointNode
}

// pipeNode è un passo della pipeline di un endpoint; Diverges segna il passo in cui prima e dopo differiscono.
type pipeNode struct {
	Title    string
	Lines    []pipeLine
	Diverges bool
}

// pipeLine è una riga di un passo; Side è "" (uguale nei due lati), "base" (prima) o "head" (dopo).
type pipeLine struct{ Side, Text string }

// endpointMap raggruppa gli endpoint del giro per risorsa, con stato, richieste e differenze.
func endpointMap(r *review.Round) []endpointGroup {
	nodes := endpointNodes(r)
	slices.SortFunc(nodes, func(a, b endpointNode) int {
		return cmp.Or(cmp.Compare(a.Path, b.Path), cmp.Compare(a.Method, b.Method))
	})
	var out []endpointGroup
	for _, n := range nodes {
		name := resourceOf(n.Path)
		i := slices.IndexFunc(out, func(g endpointGroup) bool { return g.Name == name })
		if i < 0 {
			out = append(out, endpointGroup{Name: name})
			i = len(out) - 1
		}
		out[i].Nodes = append(out[i].Nodes, n)
	}
	slices.SortFunc(out, func(a, b endpointGroup) int { return cmp.Compare(a.Name, b.Name) })
	return out
}

// endpointNodes: un nodo per endpoint di head, per endpoint rimosso e per endpoint di una change.
func endpointNodes(r *review.Round) []endpointNode {
	var keys []string
	seen := map[string]bool{}
	for _, ep := range slices.Concat(r.Endpoints, endpointsOfChanges(r)) {
		if !seen[ep] {
			seen[ep] = true
			keys = append(keys, ep)
		}
	}
	reqs := map[string]int{}
	for _, q := range r.Requests {
		reqs[gen.Endpoint(q.Method, q.Path, keys)]++
	}
	out := make([]endpointNode, 0, len(keys))
	for _, ep := range keys {
		m, p, _ := strings.Cut(ep, " ")
		n := endpointNode{Method: m, Path: p, Requests: reqs[ep]}
		var removed, added bool
		for _, c := range r.Changes {
			switch {
			case c.Endpoint != ep:
			case c.Kind == "removed-endpoint":
				removed = true
			case c.Kind == "new-endpoint":
				added = true
			default:
				n.Diffs++
			}
		}
		switch {
		case removed:
			n.State = "removed"
		case added:
			n.State = "new"
		case n.Diffs > 0:
			n.State = "changed"
		case slices.Contains(r.Untested, ep):
			n.State = "untested"
		default:
			n.State = "same"
		}
		out = append(out, n)
	}
	return out
}

func endpointsOfChanges(r *review.Round) []string {
	var out []string
	for _, c := range r.Changes {
		out = append(out, c.Endpoint)
	}
	return out
}

// resourceOf: "trips" per /trips/{id}/flights; "/" per la radice.
func resourceOf(path string) string {
	name, _, _ := strings.Cut(strings.TrimPrefix(path, "/"), "/")
	if name == "" {
		return "/"
	}
	return name
}

// findNode cerca l'endpoint "GET /trips" tra i nodi della mappa.
func findNode(r *review.Round, endpoint string) (endpointNode, bool) {
	for _, n := range endpointNodes(r) {
		if n.Key() == endpoint {
			return n, true
		}
	}
	return endpointNode{}, false
}

// pipeline: i passi REQUEST, QUERIES, CALLS, RESPONSE per una richiesta dell'endpoint; nil se l'endpoint non è nella mappa.
// Mostra la prima richiesta che differisce tra prima e dopo, altrimenti la prima.
func pipeline(r *review.Round, endpoint string) []pipeNode {
	if _, ok := findNode(r, endpoint); !ok {
		return nil
	}
	idx, first := -1, -1
	for i, q := range r.Requests {
		if gen.Endpoint(q.Method, q.Path, []string{endpoint}) != endpoint {
			continue
		}
		if first < 0 {
			first = i
		}
		if i < len(r.Base) && i < len(r.Head) && divergent(r, i) {
			idx = i
			break
		}
	}
	if idx < 0 {
		idx = first
	}
	if idx < 0 {
		return []pipeNode{
			{Title: "REQUEST", Lines: []pipeLine{{Text: "no request reaches it"}}},
			{Title: "QUERIES"}, {Title: "CALLS"}, {Title: "RESPONSE"},
		}
	}
	q := r.Requests[idx]
	var b, h model.Response
	if idx < len(r.Base) && idx < len(r.Head) {
		b, h = r.Base[idx], r.Head[idx]
	}
	bodyTexts := bodyChanges(r, q.ID)
	statusDiv := b.Status != h.Status
	return []pipeNode{
		{Title: "REQUEST", Lines: []pipeLine{{Text: q.Method + " " + q.Path}}},
		{Title: "QUERIES", Lines: sided(b.Queries, h.Queries), Diverges: !slices.Equal(b.Queries, h.Queries)},
		{Title: "CALLS", Lines: sided(callTexts(b.Calls), callTexts(h.Calls)), Diverges: !slices.Equal(b.Calls, h.Calls)},
		{Title: "RESPONSE", Lines: append(sided([]string{fmt.Sprint(b.Status)}, []string{fmt.Sprint(h.Status)}), plain(bodyTexts)...), Diverges: statusDiv || len(bodyTexts) > 0},
	}
}

// divergent: prima e dopo differiscono in query, chiamate, stato o contenuto della risposta.
func divergent(r *review.Round, i int) bool {
	b, h := r.Base[i], r.Head[i]
	return !slices.Equal(b.Queries, h.Queries) || !slices.Equal(b.Calls, h.Calls) || b.Status != h.Status || len(bodyChanges(r, r.Requests[i].ID)) > 0
}

// bodyChanges: le change della risposta di una richiesta, "changed /0/id"; query e chiamate hanno i loro passi.
func bodyChanges(r *review.Round, requestID string) []string {
	var out []string
	for _, c := range r.Changes {
		if c.RequestID != requestID || c.Kind == "queries" || c.Kind == "calls" || c.Kind == "new-endpoint" || c.Kind == "removed-endpoint" {
			continue
		}
		out = append(out, strings.TrimSpace(c.Kind+" "+c.Path))
	}
	return out
}

func callTexts(cs []model.Call) []string {
	out := make([]string, 0, len(cs))
	for _, c := range cs {
		out = append(out, fmt.Sprintf("%s %s %d", c.Method, c.URL, c.Status))
	}
	return out
}

// sided: uguali nei due lati → righe neutre; diversi → prima con Side base, poi dopo con Side head.
func sided(before, after []string) []pipeLine {
	if slices.Equal(before, after) {
		return plain(after)
	}
	return append(withSide("base", before), withSide("head", after)...)
}

func plain(texts []string) []pipeLine { return withSide("", texts) }

func withSide(side string, texts []string) []pipeLine {
	out := make([]pipeLine, 0, len(texts))
	for _, t := range texts {
		out = append(out, pipeLine{Side: side, Text: t})
	}
	return out
}
