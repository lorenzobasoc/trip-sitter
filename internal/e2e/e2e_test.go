// Package e2e valida le feature del MVP sull'app di esempio: un giro completo con un revisore finto.
package e2e

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"trip-sitter/internal/config"
	"trip-sitter/internal/diff"
	"trip-sitter/internal/evidence"
	"trip-sitter/internal/intent"
	"trip-sitter/internal/model"
	"trip-sitter/internal/review"
	"trip-sitter/internal/reviewer"
	"trip-sitter/internal/testutil"
)

// fakeReviewer scrive uno script sh che fa da `claude -p`: legge il prompt su stdin e risponde con
// {"result": "<array JSON>", "is_error": false}. Cerca nel prompt la riga di POST /checkout /total e ne prende
// l'etichetta (C<n>): la segnalazione la cita (confirmed). Aggiunge una segnalazione senza etichette (unverified).
// Non cita created_at, quindi quella change deve finire tra le sfuggite.
func fakeReviewer(t *testing.T) string {
	t.Helper()
	script := `#!/bin/sh
prompt=$(cat)
label=$(printf '%s\n' "$prompt" | sed -n 's/^\(C[0-9][0-9]*\): POST \/checkout \/total \[.*/\1/p' | head -n 1)
if [ -z "$label" ]; then
  echo '{"result":"etichetta di POST /checkout /total non trovata nel prompt","is_error":true}'
  exit 0
fi
arr="[{\"file\":\"backend/app/pricing.py\",\"line\":16,\"text\":\"Lo sconto passa dal 10% al 15%\",\"severity\":\"high\",\"confirmed_by\":[\"$label\"]},{\"file\":\"backend/app/main.py\",\"line\":40,\"text\":\"Il conteggio degli utenti non viene usato\",\"severity\":\"low\",\"confirmed_by\":[]}]"
esc=$(printf '%s' "$arr" | sed 's/"/\\"/g')
printf '{"result":"%s","is_error":false}\n' "$esc"
`
	path := filepath.Join(t.TempDir(), "fake-reviewer.sh")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return "sh '" + path + "'"
}

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// find restituisce le change di r che soddisfano pred.
func find(r *review.Round, pred func(model.Change) bool) []model.Change {
	var out []model.Change
	for _, c := range r.Changes {
		if pred(c) {
			out = append(out, c)
		}
	}
	return out
}

// dump elenca tutte le change di r, per i messaggi di errore.
func dump(r *review.Round) string {
	if len(r.Changes) == 0 {
		return "  (nessuna change)\n"
	}
	var b strings.Builder
	for _, c := range r.Changes {
		fmt.Fprintf(&b, "  %s %s [%s, %s] %s -> %s new=%v approved=%v key=%s\n",
			c.Endpoint, c.Path, c.Kind, c.Relevance, c.Base, c.Head, c.New, c.Approved, c.Key)
	}
	return b.String()
}

// keyOf restituisce la Key della change di r con endpoint, path e kind dati, oppure "" se manca.
func keyOf(r *review.Round, endpoint, path, kind string) string {
	for _, c := range r.Changes {
		if c.Endpoint == endpoint && c.Path == path && c.Kind == kind {
			return c.Key
		}
	}
	return ""
}

func TestValidationSample(t *testing.T) {
	testutil.RequireDeps(t)
	dir := testutil.NewSampleRepo(t)
	cfg, err := config.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Backend.Port = freePort(t)
	cfg.Reviewer.Command = fakeReviewer(t)
	// Il servizio tassi deve rispondere: lo shim registra una chiamata in uscita solo se httpx riceve una risposta.
	rates := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"rate":1}`)
	}))
	t.Cleanup(rates.Close)
	env := append(testutil.BackendEnv(), "RATES_URL="+rates.URL)
	stateDir := filepath.Join(dir, ".trip-sitter")
	ctx := context.Background()

	// Feature 8: intento dichiarato sul solo calcola_sconto.
	if err := intent.Declare(stateDir, intent.Intent{
		ID:        "sconto-15",
		Title:     "Sconto al 15%",
		Rationale: "Aumento dello sconto sopra 100",
		Symbols:   []string{"backend/app/pricing.py::calcola_sconto"},
	}); err != nil {
		t.Fatal(err)
	}
	// Feature 11: un comando Bash dell'agente registrato prima del primo giro (come fa l'hook PostToolUse).
	payload := `{"tool_name":"Bash","tool_input":{"command":"pytest -q"},"tool_response":{"stdout":"1 passed in 0.02s\n","stderr":""}}`
	if err := evidence.Record(stateDir, strings.NewReader(payload)); err != nil {
		t.Fatal(err)
	}

	// Primo giro.
	r1, err := review.Run(ctx, dir, cfg, env)
	if err != nil {
		t.Fatal(err)
	}
	if r1.N != 1 {
		t.Fatalf("N = %d, voluto 1", r1.N)
	}
	if r1.ReviewerError != "" {
		t.Fatalf("revisore finto in errore: %s", r1.ReviewerError)
	}
	t.Logf("primo giro, change:\n%s", dump(r1))

	// Feature 1: ogni POST /checkout 200 ha le sue query, 1 chiamata al tasso in base e 2 in head.
	checkouts := 0
	for i, q := range r1.Requests {
		if q.Method != http.MethodPost || q.Path != "/checkout" || r1.Base[i].Status != http.StatusOK {
			continue
		}
		checkouts++
		b, h := r1.Base[i], r1.Head[i]
		if len(b.Queries) == 0 || len(h.Queries) == 0 || len(b.Calls) != 1 || len(h.Calls) != 2 {
			t.Errorf("feature 1, richiesta %s: queries base=%d head=%d, chiamate base=%d (voluto 1) head=%d (voluto 2)",
				q.ID, len(b.Queries), len(h.Queries), len(b.Calls), len(h.Calls))
		}
	}
	if checkouts == 0 {
		t.Errorf("feature 1: nessuna richiesta POST /checkout con risposta 200 tra quelle generate")
	}

	// Bullet 1: /total 90->85 alta su POST /checkout, e una change calls media.
	if !slices.ContainsFunc(r1.Changes, func(c model.Change) bool {
		return c.Endpoint == "POST /checkout" && c.Path == "/total" && c.Kind == "changed" && c.Relevance == "high" && c.Base == "90" && c.Head == "85"
	}) {
		t.Errorf("manca la change alta /total 90->85 su POST /checkout. change:\n%s", dump(r1))
	}
	if len(find(r1, func(c model.Change) bool {
		return c.Endpoint == "POST /checkout" && c.Kind == "calls" && c.Relevance == "medium"
	})) == 0 {
		t.Errorf("manca la change calls media su POST /checkout. change:\n%s", dump(r1))
	}

	// Bullet 2: nessuna change su last_seen o id.
	if noise := find(r1, func(c model.Change) bool {
		return strings.HasSuffix(c.Path, "/last_seen") || strings.HasSuffix(c.Path, "/id")
	}); len(noise) > 0 {
		t.Errorf("rumore su last_seen/id: %+v. change:\n%s", noise, dump(r1))
	}

	// Bullet 3: created_at cambiato (alta) e query in più su GET /users (media).
	createdAt := find(r1, func(c model.Change) bool {
		return c.Endpoint == "GET /users" && c.Kind == "changed" && diff.NormalizePath(c.Path) == "/*/created_at"
	})
	if len(createdAt) == 0 {
		t.Errorf("manca la change changed su /*/created_at di GET /users. change:\n%s", dump(r1))
	} else if createdAt[0].Relevance != "high" {
		t.Errorf("created_at: relevance %q, voluto high (valore cambiato). change:\n%s", createdAt[0].Relevance, dump(r1))
	}
	if len(find(r1, func(c model.Change) bool {
		return c.Endpoint == "GET /users" && c.Kind == "queries" && c.Relevance == "medium"
	})) == 0 {
		t.Errorf("manca la change queries media su GET /users. change:\n%s", dump(r1))
	}

	// Bullet 4: new-endpoint media per GET /coupons. Feature 9: il nuovo endpoint riceve richieste generate.
	if len(find(r1, func(c model.Change) bool {
		return c.Endpoint == "GET /coupons" && c.Kind == "new-endpoint" && c.Relevance == "medium"
	})) == 0 {
		t.Errorf("manca il new-endpoint media per GET /coupons. change:\n%s", dump(r1))
	}
	if slices.Contains(r1.Untested, "GET /coupons") {
		t.Errorf("feature 9: GET /coupons non riceve richieste generate, untested = %v", r1.Untested)
	}

	// Bullet 5: main.py è tra le modifiche non dichiarate; pricing.py è sotto sconto-15 (feature 8).
	if !slices.ContainsFunc(r1.Undeclared, func(h intent.Hunk) bool { return h.File == "backend/app/main.py" }) {
		t.Errorf("backend/app/main.py non è tra le modifiche non dichiarate: %+v", r1.Undeclared)
	}
	if !slices.ContainsFunc(r1.ByIntent["sconto-15"], func(h intent.Hunk) bool { return h.File == "backend/app/pricing.py" }) {
		t.Errorf("pricing.py non è sotto l'intento sconto-15: %+v", r1.ByIntent)
	}

	// Bullet 7: il comando dell'agente è tra le prove del giro.
	if !slices.ContainsFunc(r1.Commands, func(c evidence.Command) bool { return c.Command == "pytest -q" }) {
		t.Errorf("pytest -q non è in Round.Commands: %+v", r1.Commands)
	}

	// Bullet 8 (feature 10): la segnalazione su pricing.py cita /total (confirmed); created_at è tra le sfuggite.
	totalKey := keyOf(r1, "POST /checkout", "/total", "changed")
	createdKey := ""
	if len(createdAt) > 0 {
		createdKey = createdAt[0].Key
	}
	if totalKey == "" {
		t.Fatalf("change /total non trovata, impossibile verificare le segnalazioni. change:\n%s", dump(r1))
	}
	if !slices.ContainsFunc(r1.Findings, func(f reviewer.Finding) bool {
		return f.File == "backend/app/pricing.py" && f.Status == "confirmed" && slices.Contains(f.ConfirmedBy, totalKey)
	}) {
		t.Errorf("nessuna segnalazione confirmed su pricing.py con la Key di /total (%s). segnalazioni: %+v", totalKey, r1.Findings)
	}
	if !slices.ContainsFunc(r1.Findings, func(f reviewer.Finding) bool { return f.Status == "unverified" && len(f.ConfirmedBy) == 0 }) {
		t.Errorf("manca la segnalazione senza differenze (unverified). segnalazioni: %+v", r1.Findings)
	}
	if createdKey == "" || !slices.Contains(r1.Missed, createdKey) {
		t.Errorf("Missed non contiene la Key di created_at (%s): missed = %v", createdKey, r1.Missed)
	}

	// Bullet 9 (feature 12): primo giro, /total alta non approvata, quindi Non pronto.
	if v := review.ComputeVerdict(r1); v.Level != "not_ready" {
		t.Errorf("primo giro: verdetto %q %v, voluto not_ready. change:\n%s", v.Level, v.Reasons, dump(r1))
	}

	// Secondo giro: approvo /total come fa la UI (review.Approve), poi un nuovo Run.
	if err := review.Save(stateDir, r1); err != nil {
		t.Fatal(err)
	}
	total := find(r1, func(c model.Change) bool { return c.Key == totalKey })[0]
	if err := review.Approve(stateDir, total, r1.N); err != nil {
		t.Fatal(err)
	}
	r2, err := review.Run(ctx, dir, cfg, env)
	if err != nil {
		t.Fatal(err)
	}
	if r2.N != 2 {
		t.Fatalf("N del secondo giro = %d, voluto 2", r2.N)
	}
	if r2.ReviewerError != "" {
		t.Fatalf("revisore finto in errore al secondo giro: %s", r2.ReviewerError)
	}
	if err := review.Save(stateDir, r2); err != nil {
		t.Fatal(err)
	}
	t.Logf("secondo giro, change:\n%s", dump(r2))

	// Bullet 6 (feature 3): la change approvata nel giro precedente non è più nuova e risulta approvata.
	approvedTotal := find(r2, func(c model.Change) bool { return c.Key == totalKey })
	switch {
	case len(approvedTotal) == 0:
		t.Errorf("la change /total (%s) non compare nel secondo giro. change:\n%s", totalKey, dump(r2))
	case !approvedTotal[0].Approved || approvedTotal[0].New:
		t.Errorf("/total nel secondo giro: Approved=%v New=%v, voluto Approved=true New=false. change:\n%s",
			approvedTotal[0].Approved, approvedTotal[0].New, dump(r2))
	}

	// Verdetto dopo aver approvato tutte le change del secondo giro. Come in web.approve, l'approvazione
	// va sia in approved.json sia sulla change del giro in memoria: il verdetto si calcola su quella.
	for i := range r2.Changes {
		if err := review.Approve(stateDir, r2.Changes[i], r2.N); err != nil {
			t.Fatal(err)
		}
		r2.Changes[i].Approved = true
	}
	// Una segnalazione confermata si approva da sé, come la sua voce nella pagina: la change che la prova non basta.
	for _, f := range r2.Findings {
		if f.Status != "confirmed" {
			continue
		}
		if err := review.ApproveRefs(stateDir, []string{review.FindingKey(f)}); err != nil {
			t.Fatal(err)
		}
		r2.ApprovedRefs = append(r2.ApprovedRefs, review.FindingKey(f))
	}
	if v := review.ComputeVerdict(r2); v.Level != "check" {
		t.Errorf("dopo aver approvato tutte le change: verdetto %q %v, voluto check (resta la modifica non dichiarata). change:\n%s",
			v.Level, v.Reasons, dump(r2))
	}
}
