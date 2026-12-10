package web

import (
	"cmp"
	"encoding/json"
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

// endpointKeys: gli endpoint della mappa una volta ciascuno. gen.Endpoint prende il primo template che combacia,
// quindi i percorsi senza parametri vengono prima di quelli con {id}: /users/me batte /users/{id}.
func endpointKeys(r *review.Round) []string {
	var keys []string
	seen := map[string]bool{}
	for _, ep := range slices.Concat(r.Endpoints, endpointsOfChanges(r)) {
		if !seen[ep] {
			seen[ep] = true
			keys = append(keys, ep)
		}
	}
	slices.SortStableFunc(keys, func(a, b string) int {
		return cmp.Compare(strings.Count(a, "{"), strings.Count(b, "{"))
	})
	return keys
}

// endpointNodes: un nodo per endpoint della mappa. Diffs conta le change per Key, una volta ciascuna.
func endpointNodes(r *review.Round) []endpointNode {
	keys := endpointKeys(r)
	reqs := map[string]int{}
	for _, q := range r.Requests {
		reqs[gen.Endpoint(q.Method, q.Path, keys)]++
	}
	out := make([]endpointNode, 0, len(keys))
	for _, ep := range keys {
		m, p, _ := strings.Cut(ep, " ")
		n := endpointNode{Method: m, Path: p, Requests: reqs[ep]}
		var removed, added bool
		counted := map[string]bool{}
		for _, c := range r.Changes {
			switch {
			case c.Endpoint != ep:
			case c.Kind == "removed-endpoint":
				removed = true
			case c.Kind == "new-endpoint":
				added = true
			case !counted[c.Key]:
				counted[c.Key] = true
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
	keys := endpointKeys(r)
	idx, first := -1, -1
	for i, q := range r.Requests {
		if gen.Endpoint(q.Method, q.Path, keys) != endpoint {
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
		return []pipeNode{{Title: "REQUEST"}, {Title: "QUERIES"}, {Title: "CALLS"}, {Title: "RESPONSE"}}
	}
	q := r.Requests[idx]
	var b, h model.Response
	if idx < len(r.Base) && idx < len(r.Head) {
		b, h = r.Base[idx], r.Head[idx]
	}
	body := bodyChanges(r, idx)
	return []pipeNode{
		{Title: "REQUEST", Lines: []pipeLine{{Text: q.Method + " " + q.Path}}},
		{Title: "QUERIES", Lines: sided(b.Queries, h.Queries), Diverges: !slices.Equal(b.Queries, h.Queries)},
		{Title: "CALLS", Lines: callLines(b.Calls, h.Calls), Diverges: !sameCalls(b.Calls, h.Calls)},
		{Title: "RESPONSE", Lines: append(sided([]string{fmt.Sprint(b.Status)}, []string{fmt.Sprint(h.Status)}), bodyLines(body)...), Diverges: b.Status != h.Status || len(body) > 0},
	}
}

// divergent: prima e dopo differiscono in query, chiamate, stato o contenuto della risposta.
func divergent(r *review.Round, i int) bool {
	b, h := r.Base[i], r.Head[i]
	return !slices.Equal(b.Queries, h.Queries) || !sameCalls(b.Calls, h.Calls) || b.Status != h.Status || len(bodyChanges(r, i)) > 0
}

// bodyChanges: le change della risposta della richiesta i, stato incluso. Query e chiamate hanno i loro passi;
// il riordino delle sole query (Base uguale alle query di prima) è loro, un riordino della radice del corpo resta.
func bodyChanges(r *review.Round, i int) []model.Change {
	if i >= len(r.Base) {
		return nil
	}
	queries, _ := json.Marshal(r.Base[i].Queries)
	id := r.Requests[i].ID
	var out []model.Change
	for _, c := range r.Changes {
		switch {
		case c.RequestID != id, c.Kind == "queries", c.Kind == "calls", c.Kind == "new-endpoint", c.Kind == "removed-endpoint":
		case c.Kind == "reordered" && c.Base == string(queries):
		default:
			out = append(out, c)
		}
	}
	return out
}

// bodyLines: una riga per change del corpo, senza lo stato (già in RESPONSE come before/after).
func bodyLines(cs []model.Change) []pipeLine {
	var out []pipeLine
	for _, c := range cs {
		if c.Kind != "status" {
			out = append(out, pipeLine{Text: strings.TrimSpace(c.Kind + " " + c.Path)})
		}
	}
	return out
}

// sameCalls: stessi metodo e URL in stesso ordine; lo stato non conta.
func sameCalls(b, h []model.Call) bool {
	return slices.Equal(callKeys(b), callKeys(h))
}

func callKeys(cs []model.Call) []string {
	out := make([]string, 0, len(cs))
	for _, c := range cs {
		out = append(out, c.Method+" "+c.URL)
	}
	return out
}

func callLines(b, h []model.Call) []pipeLine {
	if sameCalls(b, h) {
		return plain(callTexts(h))
	}
	return sided(callTexts(b), callTexts(h))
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
