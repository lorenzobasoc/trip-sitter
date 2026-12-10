//go:build manual

package web

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"trip-sitter/internal/diff"
	"trip-sitter/internal/evidence"
	"trip-sitter/internal/feedback"
	"trip-sitter/internal/intent"
	"trip-sitter/internal/model"
	"trip-sitter/internal/review"
	"trip-sitter/internal/reviewer"
	"trip-sitter/internal/rules"
	"trip-sitter/internal/workspace"
)

// Pagine del componente Cart: base senza sconto, head con la riga "Loyalty −10%" in più.
const (
	cartBase = `<!doctype html><meta charset="utf-8"><title>Cart</title>
<h1>Cart</h1>
<ul><li>Espresso <span>€ 60.00</span></li><li>Croissant <span>€ 40.00</span></li></ul>
<p>Total <strong>€ 100.00</strong></p>
<button class="pay">Pay</button>
`
	cartHead = `<!doctype html><meta charset="utf-8"><title>Cart</title>
<h1>Cart</h1>
<ul><li>Espresso <span>€ 60.00</span></li><li>Croissant <span>€ 40.00</span></li></ul>
<p>Loyalty −10%</p>
<p>Total <strong>€ 90.00</strong></p>
<button class="pay">Pay</button>
`
)

// TestManualServeFixture serve la review con dati realistici su 127.0.0.1:18100 finché non si fa Ctrl-C.
// Le anteprime del componente Cart sono su 127.0.0.1:18101.
// Esecuzione: go test -tags manual -run TestManualServeFixture -timeout 0 ./internal/web/
func TestManualServeFixture(t *testing.T) {
	pages := http.NewServeMux()
	pages.HandleFunc("GET /base", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, cartBase) })
	pages.HandleFunc("GET /head", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, cartHead) })
	pln, err := net.Listen("tcp", "127.0.0.1:18101")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = http.Serve(pln, pages) }()

	stateDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(stateDir, "fixtures", "Cart"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stateDir, "fixtures", "Cart", "pieno.json"), []byte(`{"items":[{"price":100}]}`), 0o644); err != nil {
		t.Fatal(err)
	}

	const callsHead = `[{"method":"GET","url":"/rate","status":200},{"method":"GET","url":"/rate","status":200}]`
	totalKey := diff.Key("POST /cart/total", "changed", "/total", "85.50")
	callsKey := diff.Key("GET /rate", "calls", "", callsHead)
	total := model.Change{Key: totalKey, Endpoint: "POST /cart/total", Kind: "changed", Path: "/total", Base: "90.00", Head: "85.50", Relevance: "high", New: true, Intents: []string{"loyalty-discount"}}
	var changes []model.Change
	for _, rid := range []string{"r001", "r002", "r003"} {
		c := total
		c.RequestID = rid
		changes = append(changes, c)
	}
	changes = append(changes,
		model.Change{Key: callsKey, RequestID: "r004", Endpoint: "GET /rate", Kind: "calls", Base: `[{"method":"GET","url":"/rate","status":200}]`, Head: callsHead, Relevance: "high", Intents: []string{"rate-cache"}},
		model.Change{Key: diff.Key("GET /cart/{id}", "added", "/items/1/discount", "10"), RequestID: "r005", Endpoint: "GET /cart/{id}", Kind: "added", Path: "/items/1/discount", Head: "10", Relevance: "medium", Intents: []string{"loyalty-discount"}},
		model.Change{Key: diff.Key("GET /users", "changed", "/0/created_at", `"2026-11-23T08:14:00Z"`), RequestID: "r006", Endpoint: "GET /users", Kind: "changed", Path: "/0/created_at", Base: `"2026-11-02T08:14:00Z"`, Head: `"2026-11-23T08:14:00Z"`, Relevance: "low", Approved: true, Undeclared: true},
		model.Change{Key: diff.Key("POST /cart/{id}/items", "new-endpoint", "", ""), RequestID: "r008", Endpoint: "POST /cart/{id}/items", Kind: "new-endpoint", Relevance: "medium"},
		model.Change{Key: diff.Key("DELETE /items/{id}", "removed-endpoint", "", ""), Endpoint: "DELETE /items/{id}", Kind: "removed-endpoint", Relevance: "high"},
	)

	var seed strings.Builder
	for i := 1; i <= 200; i++ {
		fmt.Fprintf(&seed, "seed row %03d ok\n", i)
	}
	ok := 0
	now := time.Now()

	r := &review.Round{
		N:         3,
		CreatedAt: now,
		Area:      workspace.Area{BE: true, FE: true},
		Requests: []model.Request{
			{ID: "r001", Method: "POST", Path: "/cart/total"},
			{ID: "r002", Method: "POST", Path: "/cart/total"},
			{ID: "r003", Method: "POST", Path: "/cart/total"},
			{ID: "r004", Method: "GET", Path: "/rate"},
			{ID: "r005", Method: "GET", Path: "/cart/42"},
			{ID: "r006", Method: "GET", Path: "/users"},
			{ID: "r007", Method: "GET", Path: "/health"},
			{ID: "r008", Method: "POST", Path: "/cart/7/items"},
		},
		Base: []model.Response{
			{RequestID: "r001", Status: 200, Queries: []string{"SELECT price FROM items WHERE cart_id = ?"}},
			{RequestID: "r002", Status: 200}, {RequestID: "r003", Status: 200},
			{RequestID: "r004", Status: 200, Calls: []model.Call{{Method: "GET", URL: "/rate", Status: 200}}},
			{RequestID: "r005", Status: 200}, {RequestID: "r006", Status: 200}, {RequestID: "r007", Status: 200},
			{RequestID: "r008", Status: 404},
		},
		Head: []model.Response{
			{RequestID: "r001", Status: 200, Queries: []string{"SELECT price FROM items WHERE cart_id = ?", "SELECT tier FROM customers WHERE id = ?"}},
			{RequestID: "r002", Status: 200}, {RequestID: "r003", Status: 200},
			{RequestID: "r004", Status: 200, Calls: []model.Call{{Method: "GET", URL: "/rate", Status: 200}, {Method: "GET", URL: "/rate", Status: 200}}},
			{RequestID: "r005", Status: 200}, {RequestID: "r006", Status: 200}, {RequestID: "r007", Status: 200},
			{RequestID: "r008", Status: 201},
		},
		Changes: changes,
		Intents: []intent.Intent{
			{ID: "loyalty-discount", Title: "Apply 10% loyalty discount to cart total"},
			{ID: "rate-cache", Title: "Cache exchange rate per request"},
		},
		ByIntent: map[string][]intent.Hunk{
			"rate-cache":       {{File: "backend/app/pricing.py", Start: 13, End: 15, Text: "+_rates: dict[str, float] = {}\n+def get_rate(currency: str) -> float:\n+    return _rates.setdefault(currency, fetch_rate(currency))"}},
			"loyalty-discount": {{File: "backend/app/pricing.py", Start: 20, End: 22, Text: "-    return subtotal\n+    if customer.is_loyal:\n+        return subtotal * 0.10\n+    return 0.0"}},
		},
		Undeclared: []intent.Hunk{
			{File: "backend/app/main.py", Start: 41, End: 41, Text: `+            "created_at": u.created_at.strftime("%Y-%m-%dT%H:%M:%SZ"),`},
			{File: "frontend/src/components/Cart.tsx", Start: 12, End: 14, Text: `+  const [coupon, setCoupon] = useState("")`},
		},
		Components: []string{"Cart"},
		Endpoints:  []string{"POST /cart/total", "GET /rate", "GET /cart/{id}", "POST /cart/{id}/items", "GET /users", "GET /health", "DELETE /cart/{id}"},
		Untested:   []string{"DELETE /cart/{id}"},
		Commands: []evidence.Command{
			{Time: now, Command: "cd backend && pytest -q", ExitCode: &ok, Stdout: "...\n3 passed in 0.42s\n"},
			{Time: now, Command: "python seed.py --rows 200", ExitCode: &ok, Stdout: seed.String()},
		},
		Findings: []reviewer.Finding{
			{ID: "f001", File: "backend/app/pricing.py", Line: 15, Text: "The rate is still fetched on every call: the cache does not hold across calls to /rate.", Severity: "high", ConfirmedBy: []string{callsKey}, Status: "confirmed"},
			{ID: "f002", File: "backend/app/pricing.py", Line: 22, Text: "The 10% discount also applies to carts under 100, which the intent does not describe.", Severity: "medium", Status: "unverified"},
		},
		SuggestedRules: []rules.Rule{{Endpoint: "GET /users", Path: "/*/last_seen", Action: "ignore"}},
	}
	// TS_FIXTURE_NOCOMMENTS=1 non aggiunge commenti: serve a fotografare il Recap senza commenti.
	if os.Getenv("TS_FIXTURE_NOCOMMENTS") == "" {
		if _, err := feedback.Add(stateDir, feedback.Comment{
			Round:    r.N,
			Target:   feedback.Target{Kind: "change", Ref: totalKey},
			Text:     "Check the loyalty tier too, not only the subtotal.",
			Evidence: map[string]any{"endpoint": "POST /cart/total", "base": "90.00", "head": "85.50"},
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := feedback.Add(stateDir, feedback.Comment{
			Round:    r.N,
			Target:   feedback.Target{Kind: "lines", Ref: "backend/app/pricing.py:21-22"},
			Text:     "Use the customer's tier, not only the loyalty flag.",
			Evidence: map[string]any{"file": "backend/app/pricing.py", "lines": "21-22", "intent_id": "loyalty-discount"},
		}); err != nil {
			t.Fatal(err)
		}

		if _, err := feedback.Add(stateDir, feedback.Comment{
			Round:    r.N,
			Target:   feedback.Target{Kind: "element", Ref: "Cart|pieno|head|button.pay"},
			Text:     "The Pay button is too small on mobile.",
			Evidence: map[string]any{"component": "Cart", "scenario": "pieno", "side": "head", "selector": "button.pay", "base_html": "(no matching element on base)", "head_html": `<button class="pay">Pay</button>`},
		}); err != nil {
			t.Fatal(err)
		}

	}

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Println("Review di prova su " + URL + " (Ctrl-C per fermare)")
	srv := &http.Server{Handler: Handler(stateDir, r, Previews{"Cart": {"http://127.0.0.1:18101/base?x=1", "http://127.0.0.1:18101/head?x=1"}}, make(chan string, 1)), ReadHeaderTimeout: 10 * time.Second}
	t.Fatal(srv.Serve(ln))
}
