package web

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"trip-sitter/internal/intent"
	"trip-sitter/internal/review"
	"trip-sitter/internal/workspace"
)

const cartFile = "frontend/src/components/Cart.tsx"

// frontendRound: un giro con una change del backend e un hunk del frontend nello stesso intento.
func frontendRound(t *testing.T) (*review.Round, string) {
	t.Helper()
	r, stateDir := testRound(t)
	r.Area = workspace.Area{BE: true, FE: true}
	r.Changes[0].Intents = []string{"sconto-15"}
	r.ByIntent["sconto-15"] = append(r.ByIntent["sconto-15"], intent.Hunk{File: cartFile, Start: 5, End: 6, Text: "+const total = 1"})
	r.Affected = []workspace.Affected{{Name: "Cart", File: cartFile}}
	r.Components = []string{"Cart"}
	return r, stateDir
}

// cartPreviews: anteprime di Cart attive (le pagine non si caricano: il test non le apre).
var cartPreviews = Previews{"Cart": {"http://127.0.0.1:18101/?component=Cart", "http://127.0.0.1:18102/?component=Cart"}}

func TestComponentStates(t *testing.T) {
	cases := []struct {
		name string
		a    workspace.Affected
		scen map[string]bool
		want string
	}{
		{"nuovo solo in head", workspace.Affected{Name: "D", New: true}, nil, "new"},
		{"rimosso in head", workspace.Affected{Name: "E", Removed: true}, nil, "removed"},
		{"nessun confronto ancora", workspace.Affected{Name: "C"}, nil, "pending"},
		{"identico in tutti gli scenari", workspace.Affected{Name: "C"}, map[string]bool{"pieno": true, "vuoto": true}, "same"},
		{"uno scenario diverso", workspace.Affected{Name: "C"}, map[string]bool{"pieno": true, "vuoto": false}, "changed"},
		// Un confronto parziale non prova che il componente è uguale: restano scenari da misurare.
		{"parziale, identico", workspace.Affected{Name: "C"}, map[string]bool{"pieno": true}, "pending"},
		{"parziale, già diverso", workspace.Affected{Name: "C"}, map[string]bool{"pieno": false}, "changed"},
	}
	for _, c := range cases {
		total := 2
		if c.name == "nessun confronto ancora" || c.name == "nuovo solo in head" {
			total = 0
		}
		if got := componentState(c.a, c.scen, total); got != c.want {
			t.Errorf("%s: %s, voluto %s", c.name, got, c.want)
		}
	}
}

func TestFrontendCardFailsWithoutPreview(t *testing.T) {
	r, _ := frontendRound(t)
	if got := cardOf(t, cards(r, nil, 3, feState{Previews: false}), 3); got.State != "fail" || got.Big != "no preview" {
		t.Fatalf("componenti senza anteprima: %s %q, voluto fail \"no preview\"", got.State, got.Big)
	}
	if got := cardOf(t, cards(r, nil, 3, feState{Previews: true}), 3); got.State == "fail" {
		t.Fatalf("con anteprima la card non deve essere fail: %+v", got)
	}
}

// Senza fixture il componente non si confronta: la card 03 chiede di aggiungerli, con il testo fisso.
func TestNoScenariosAsksForFixtures(t *testing.T) {
	r, stateDir := frontendRound(t)
	h := Handler(stateDir, r, cartPreviews, make(chan string, 1))
	body := do(t, h, http.MethodGet, "/frontend/components", "").Body.String()
	if !strings.Contains(body, "no scenarios: ask the agent to add fixtures") {
		t.Fatal("il componente senza scenari non chiede le fixture")
	}
	fs := feState{Previews: true, NoScenarios: map[string]bool{"Cart": true}}
	if got := cardOf(t, cards(r, nil, 3, fs), 3); got.State != "review" {
		t.Fatalf("card 03 senza scenari: %s %q, voluta review", got.State, got.Big)
	}
}

// writeFixture crea fixtures/<component>/<scenario>.json vuoto.
func writeFixture(t *testing.T, stateDir, component, scenario string) {
	t.Helper()
	dir := filepath.Join(stateDir, "fixtures", component)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, scenario+".json"), []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestVisualAPIRoundTrip(t *testing.T) {
	r, stateDir := frontendRound(t)
	writeFixture(t, stateDir, "Cart", "pieno")
	h := Handler(stateDir, r, cartPreviews, make(chan string, 1))
	if rec := do(t, h, http.MethodPost, "/api/visual", `{"component":"Cart","scenario":"pieno","same":true}`); rec.Code != http.StatusNoContent {
		t.Fatalf("POST = %d: %s", rec.Code, rec.Body.String())
	}
	var got map[string]map[string]bool
	if err := json.Unmarshal(do(t, h, http.MethodGet, "/api/visual", "").Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !got["Cart"]["pieno"] {
		t.Fatalf("GET /api/visual = %v, voluto Cart/pieno true", got)
	}
	if rec := do(t, h, http.MethodPost, "/api/visual", `{"component":"Nope","scenario":"pieno","same":true}`); rec.Code != http.StatusNotFound {
		t.Fatalf("componente sconosciuto = %d, voluto 404", rec.Code)
	}
	if rec := do(t, h, http.MethodPost, "/api/visual", `{"component":"Cart","scenario":"","same":true}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("scenario vuoto = %d, voluto 400", rec.Code)
	}
	// Dopo il risultato il confronto non è più da fare: la card legge "same".
	if jobs := visualJobs(r, feState{Scenarios: map[string][]string{"Cart": {"pieno"}}, Visual: map[string]map[string]bool{"Cart": {"pieno": true}}}, cartPreviews); len(jobs) != 0 {
		t.Fatalf("confronto già fatto ancora in coda: %+v", jobs)
	}
}

// Su /frontend si approva solo il lato frontend del gruppo: le voci backend dello stesso intento restano aperte, e viceversa.
func TestApproveOneSideKeepsOtherOpen(t *testing.T) {
	r, stateDir := frontendRound(t)
	h := Handler(stateDir, r, cartPreviews, make(chan string, 1))
	feHunk := review.HunkKey(r.ByIntent["sconto-15"][1])
	beHunk := review.HunkKey(r.ByIntent["sconto-15"][0])
	if rec := do(t, h, http.MethodPost, "/api/approve", `{"group":"A","side":"frontend","round":1}`); rec.Code != http.StatusNoContent {
		t.Fatalf("approve frontend = %d: %s", rec.Code, rec.Body.String())
	}
	refs, _ := review.ApprovedRefs(stateDir)
	apps, _ := review.Approved(stateDir)
	if !containsStr(refs, feHunk) || containsStr(refs, beHunk) || apps["k1"] {
		t.Fatalf("approvo il frontend di A: refs %v, change k1 approvata %v", refs, apps["k1"])
	}
	if rec := do(t, h, http.MethodPost, "/api/approve", `{"group":"A","side":"backend","round":1}`); rec.Code != http.StatusNoContent {
		t.Fatalf("approve backend = %d: %s", rec.Code, rec.Body.String())
	}
	refs, _ = review.ApprovedRefs(stateDir)
	apps, _ = review.Approved(stateDir)
	if !apps["k1"] || !containsStr(refs, beHunk) {
		t.Fatalf("approvo il backend di A: k1 %v, refs %v", apps["k1"], refs)
	}
}

func TestApproveNeedsSide(t *testing.T) {
	r, stateDir := frontendRound(t)
	h := Handler(stateDir, r, cartPreviews, make(chan string, 1))
	if rec := do(t, h, http.MethodPost, "/api/approve", `{"group":"A","round":1}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("gruppo senza lato = %d, voluto 400", rec.Code)
	}
}

func TestFrontendDisabledWhenNoFrontendChanges(t *testing.T) {
	r, stateDir := frontendRound(t)
	r.Area.FE = false
	r.ByIntent["sconto-15"] = r.ByIntent["sconto-15"][:1] // solo il backend: nessuna voce frontend
	r.Affected, r.Components = nil, nil
	h := Handler(stateDir, r, cartPreviews, make(chan string, 1))
	for _, p := range []string{"/frontend", "/frontend/components"} {
		if rec := do(t, h, http.MethodGet, p, ""); rec.Code != http.StatusNotFound {
			t.Fatalf("GET %s senza modifiche frontend = %d, voluto 404", p, rec.Code)
		}
	}
}

func TestFrontendChangeEmbedsComparison(t *testing.T) {
	r, stateDir := frontendRound(t)
	writeFixture(t, stateDir, "Cart", "pieno")
	h := Handler(stateDir, r, cartPreviews, make(chan string, 1))
	body := do(t, h, http.MethodGet, "/frontend?change=1", "").Body.String()
	if !strings.Contains(body, "/fe/Cart?embed=1") {
		t.Fatal("la modifica frontend non incorpora il prima/dopo del componente")
	}
	if !strings.Contains(body, "COMPONENTS IN THIS CHANGE") || strings.Contains(body, "Full app") {
		t.Fatal("manca la riga dei componenti, o compare la scheda Full app")
	}
}

// Un componente nuovo (solo in head) ha una sola iframe a tutta larghezza: niente base.
func TestNewComponentShowsHeadOnly(t *testing.T) {
	r, stateDir := frontendRound(t)
	r.Affected = []workspace.Affected{{Name: "DateFilter", File: "frontend/src/components/DateFilter.tsx", New: true}}
	r.Components = []string{"DateFilter"}
	pv := Previews{"DateFilter": {"", "http://127.0.0.1:18102/?component=DateFilter"}}
	h := Handler(stateDir, r, pv, make(chan string, 1))
	body := do(t, h, http.MethodGet, "/fe/DateFilter", "").Body.String()
	if strings.Contains(body, `id="base"`) || !strings.Contains(body, "single") || !strings.Contains(body, `id="head"`) {
		t.Fatalf("componente nuovo: voluta solo la head a tutta larghezza")
	}
}

func containsStr(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// visual.js legge component, scenario, base e head in minuscolo: il JSON della pagina deve usare quei nomi.
func TestVisualJobJSONKeys(t *testing.T) {
	data, err := json.Marshal(visualJob{Component: "Cart", Scenario: "pieno", Base: "http://b", Head: "http://h"})
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{`"component"`, `"scenario"`, `"base"`, `"head"`} {
		if !strings.Contains(string(data), k) {
			t.Errorf("%s manca in %s", k, data)
		}
	}
}

// Una modifica fuori dalla cartella frontend è del backend anche se l'area dice solo frontend: deve essere raggiungibile
// e contare nella card 02, senza far comparire ALL GOOD.
func TestRootHunkWithFEAreaIsBackend(t *testing.T) {
	r, stateDir := testRound(t)
	r.Area = workspace.Area{FE: true}
	r.ByIntent["sconto-15"] = []intent.Hunk{{File: "main.go", Start: 1, End: 2, Text: "+x"}}
	r.Undeclared = nil
	r.Requests = nil // senza richieste, "after down" non si accende
	h := Handler(stateDir, r, nil, make(chan string, 1))
	if rec := do(t, h, http.MethodGet, "/backend", ""); rec.Code != http.StatusOK {
		t.Fatalf("GET /backend = %d, voluto 200", rec.Code)
	}
	if got := cardOf(t, cards(r, nil, 2, feState{}), 2); got.State != "review" {
		t.Fatalf("card 02: %s %q, voluta review", got.State, got.Big)
	}
	if recapOf(r, nil, 0, feState{}).AllReviewed {
		t.Fatal("ALL GOOD con una voce backend non approvata")
	}
}

// Componenti presenti ma nessuna voce frontend approvata: "approved" non si può dire. Senza differenze è "0 changes".
func TestFrontendCardNoEntriesIsNotApproved(t *testing.T) {
	r, _ := frontendRound(t)
	cases := []struct {
		name string
		fs   feState
		want string
	}{
		{"misurato identico", feState{Previews: true, Visual: map[string]map[string]bool{"Cart": {"pieno": true}}, Scenarios: map[string][]string{"Cart": {"pieno"}}}, "none"},
		{"misurato diverso", feState{Previews: true, Visual: map[string]map[string]bool{"Cart": {"pieno": false}}, Scenarios: map[string][]string{"Cart": {"pieno"}}}, "review"},
	}
	for _, c := range cases {
		if got := frontendCard(r, nil, c.fs); got.State != c.want {
			t.Errorf("%s: %s %q, voluto %s", c.name, got.State, got.Big, c.want)
		}
	}
}

// Il titolo di Components dice lo stesso numero della card 03.
func TestComponentsHeadingMatchesCard(t *testing.T) {
	r, stateDir := frontendRound(t)
	r.Affected = append(r.Affected, workspace.Affected{Name: "TripList", File: "frontend/src/components/TripList.tsx", Via: "frontend/src/useTrips.ts"})
	r.Components = []string{"Cart", "TripList"}
	writeFixture(t, stateDir, "Cart", "pieno")
	writeFixture(t, stateDir, "TripList", "pieno")
	h := Handler(stateDir, r, cartPreviews, make(chan string, 1))
	for _, name := range []string{"Cart", "TripList"} {
		if rec := do(t, h, http.MethodPost, "/api/visual", `{"component":"`+name+`","scenario":"pieno","same":false}`); rec.Code != http.StatusNoContent {
			t.Fatalf("POST %s = %d", name, rec.Code)
		}
	}
	body := do(t, h, http.MethodGet, "/frontend/components", "").Body.String()
	if !strings.Contains(body, "You have 1 frontend change to review") {
		t.Fatalf("titolo di Components non coincide con la card 03 (1 gruppo aperto)")
	}
}

// Uno scenario che non esiste nelle fixture non entra nei risultati.
func TestVisualRejectsUnknownScenario(t *testing.T) {
	r, stateDir := frontendRound(t)
	writeFixture(t, stateDir, "Cart", "pieno")
	h := Handler(stateDir, r, cartPreviews, make(chan string, 1))
	if rec := do(t, h, http.MethodPost, "/api/visual", `{"component":"Cart","scenario":"nope","same":true}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("scenario sconosciuto = %d, voluto 400", rec.Code)
	}
}

// La voce X vuota (solo import ignorati) resta nel backend, non nel frontend.
func TestSideGroupsKeepsIgnoredImportsOnBackend(t *testing.T) {
	gs := []group{{Letter: "X", Title: "Undeclared changes"}}
	if got := sideGroups(gs, "frontend", sideBackend); len(got) != 1 {
		t.Errorf("backend: %d gruppi, voluto 1", len(got))
	}
	if got := sideGroups(gs, "frontend", sideFrontend); len(got) != 0 {
		t.Errorf("frontend: %d gruppi, voluto 0", len(got))
	}
}

// Senza fixture il componente non ha scenari: LoadFixtures darebbe "default", ma un risultato non si può registrare.
func TestVisualRejectsComponentWithoutFixtures(t *testing.T) {
	r, stateDir := frontendRound(t)
	h := Handler(stateDir, r, cartPreviews, make(chan string, 1))
	if rec := do(t, h, http.MethodPost, "/api/visual", `{"component":"Cart","scenario":"default","same":true}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("componente senza fixture = %d, voluto 400", rec.Code)
	}
}

// Le pagine del confronto non dicono base né head: BEFORE e AFTER THE AGENT, nell'embed e nella pagina intera.
func TestFEPagesUseBeforeAfterWording(t *testing.T) {
	r, stateDir := frontendRound(t)
	h := Handler(stateDir, r, cartPreviews, make(chan string, 1))
	for _, p := range []string{"/fe/Cart?scenario=pieno", "/fe/Cart?embed=1&scenario=pieno"} {
		body := do(t, h, http.MethodGet, p, "").Body.String()
		if !strings.Contains(body, "BEFORE") || !strings.Contains(body, "AFTER THE AGENT") {
			t.Errorf("%s: mancano le etichette BEFORE / AFTER THE AGENT", p)
		}
		if strings.Contains(body, "Base") || strings.Contains(body, "Head") {
			t.Errorf("%s: testo base/head ancora visibile", p)
		}
	}
	// Il composer di un elemento dice before/after: base e head restano solo nei dati inviati.
	if js := do(t, h, http.MethodGet, "/static/fe.js", "").Body.String(); strings.Contains(js, "on ${side}") || strings.Contains(js, "· ${side}") {
		t.Error("fe.js: il composer dice base/head invece di before/after")
	}
}

// Le pagine frontend dicono come si commenta un elemento dell'anteprima.
func TestAltHintOnFrontendPages(t *testing.T) {
	r, stateDir := frontendRound(t)
	writeFixture(t, stateDir, "Cart", "pieno")
	h := Handler(stateDir, r, cartPreviews, make(chan string, 1))
	escaped := strings.ReplaceAll(altHint, "+", "&#43;") // html/template scrive il + così
	for _, p := range []string{"/frontend?change=1", "/frontend/components"} {
		if body := do(t, h, http.MethodGet, p, "").Body.String(); !strings.Contains(body, escaped) {
			t.Errorf("%s: manca il suggerimento Alt+click", p)
		}
	}
}

// La pagina intera e il confronto in linea usano il foglio del design nuovo (app.css), non quello vecchio.
func TestFEPagesUseSharedCSS(t *testing.T) {
	r, stateDir := frontendRound(t)
	h := Handler(stateDir, r, cartPreviews, make(chan string, 1))
	for _, p := range []string{"/fe/Cart?scenario=pieno", "/fe/Cart?embed=1&scenario=pieno"} {
		body := do(t, h, http.MethodGet, p, "").Body.String()
		if !strings.Contains(body, "/static/app.css") || strings.Contains(body, "/static/style.css") {
			t.Errorf("%s: il foglio non è app.css", p)
		}
		if !strings.Contains(body, `<body class="app `) {
			t.Errorf("%s: il body non prende lo stile app (font, colori)", p)
		}
	}
}

// Dal confronto in linea si apre la pagina intera a tutta larghezza, con lo stesso scenario e l'intento.
func TestCompareLinksToFullWidthPage(t *testing.T) {
	r, stateDir := frontendRound(t)
	writeFixture(t, stateDir, "Cart", "pieno")
	h := Handler(stateDir, r, cartPreviews, make(chan string, 1))
	for p, want := range map[string]string{
		"/frontend?change=1":                  `href="/fe/Cart?intent=sconto-15&amp;scenario=pieno"`,
		"/frontend/components?component=Cart": `href="/fe/Cart?scenario=pieno"`,
	} {
		body := do(t, h, http.MethodGet, p, "").Body.String()
		if !strings.Contains(body, want) || !strings.Contains(body, "Open full width") {
			t.Errorf("%s: manca il link a tutta larghezza %s", p, want)
		}
	}
}

// Senza voci frontend "REVIEW THE FIRST" porterebbe a una pagina vuota: il bottone è il passo successivo, e resta un solo primary.
func TestComponentsPrimaryFollowsEntries(t *testing.T) {
	r, stateDir := frontendRound(t)
	h := Handler(stateDir, r, cartPreviews, make(chan string, 1))
	if body := do(t, h, http.MethodGet, "/frontend/components", "").Body.String(); !strings.Contains(body, "REVIEW THE FIRST") {
		t.Fatal("con voci frontend manca REVIEW THE FIRST")
	}

	r.ByIntent["sconto-15"] = r.ByIntent["sconto-15"][:1] // solo il backend: nessuna voce frontend
	writeFixture(t, stateDir, "Cart", "pieno")
	h = Handler(stateDir, r, cartPreviews, make(chan string, 1))
	if rec := do(t, h, http.MethodPost, "/api/visual", `{"component":"Cart","scenario":"pieno","same":false}`); rec.Code != http.StatusNoContent {
		t.Fatalf("POST = %d", rec.Code)
	}
	body := do(t, h, http.MethodGet, "/frontend/components", "").Body.String()
	if strings.Contains(body, "REVIEW THE FIRST") || !strings.Contains(body, "NEXT · RECAP") {
		t.Fatal("senza voci frontend il primo bottone deve andare al Recap")
	}
	if n := strings.Count(body, `btn primary`); n != 1 {
		t.Fatalf("bottoni primary = %d, voluto 1", n)
	}
}

// Il frontend è pronto per il confronto solo con una anteprima head viva; una base sola non basta.
func TestPreviewsUpNeedsHeadURL(t *testing.T) {
	cases := []struct {
		name string
		pv   Previews
		want bool
	}{
		{"nessuna", nil, false},
		{"entrambe vuote", Previews{"Cart": {"", ""}}, false},
		{"solo base", Previews{"Cart": {"http://b", ""}}, false},
		{"head viva", Previews{"Cart": {"", "http://h"}}, true},
	}
	for _, c := range cases {
		if got := previewsUp(c.pv); got != c.want {
			t.Errorf("%s: %v, voluto %v", c.name, got, c.want)
		}
	}
}

// Un componente identico in tutti gli scenari resta apribile con il suo confronto, e si dice "same HTML".
func TestSameComponentStaysOpenable(t *testing.T) {
	r, stateDir := frontendRound(t)
	writeFixture(t, stateDir, "Cart", "pieno")
	h := Handler(stateDir, r, cartPreviews, make(chan string, 1))
	if rec := do(t, h, http.MethodPost, "/api/visual", `{"component":"Cart","scenario":"pieno","same":true}`); rec.Code != http.StatusNoContent {
		t.Fatalf("POST = %d: %s", rec.Code, rec.Body.String())
	}
	body := do(t, h, http.MethodGet, "/frontend?change=1", "").Body.String()
	if !strings.Contains(body, "/fe/Cart?embed=1") || !strings.Contains(body, "SAME HTML") || strings.Contains(body, "NO CHANGE") {
		t.Fatal("il componente identico deve restare apribile e dire SAME HTML")
	}
}

// Un commento su un elemento dell'anteprima tiene il lato frontend: con l'intento o senza, approvare non approva niente.
func TestElementCommentHoldsGroupApproval(t *testing.T) {
	for _, extra := range []string{`,"intent_id":"sconto-15"`, ``} {
		r, stateDir := frontendRound(t)
		h := Handler(stateDir, r, cartPreviews, make(chan string, 1))
		if rec := do(t, h, http.MethodPost, "/api/comments", `{"round":1,"target":{"kind":"element","ref":"Cart|pieno|head|.total"},"text":"x"`+extra+`}`); rec.Code != http.StatusOK {
			t.Fatalf("commento su elemento = %d: %s", rec.Code, rec.Body.String())
		}
		if rec := do(t, h, http.MethodPost, "/api/approve", `{"group":"A","side":"frontend","round":1}`); rec.Code != http.StatusNoContent {
			t.Fatalf("approve = %d: %s", rec.Code, rec.Body.String())
		}
		apps, _ := review.Approvals(stateDir)
		refs, _ := review.ApprovedRefs(stateDir)
		if len(apps)+len(refs) != 0 {
			t.Fatalf("commento su elemento (%s) e approvazione: approvato %v %v", extra, apps, refs)
		}
	}
}

// Approvato il frontend, un commento su un elemento e rimandato indietro: al round dopo il frontend è da approvare di nuovo.
func TestElementCommentSendBackWithdrawsApproval(t *testing.T) {
	for _, extra := range []string{`,"intent_id":"sconto-15"`, ``} {
		r, stateDir := frontendRound(t)
		h := Handler(stateDir, r, cartPreviews, make(chan string, 1))
		if rec := do(t, h, http.MethodPost, "/api/approve", `{"group":"A","side":"frontend","round":1}`); rec.Code != http.StatusNoContent {
			t.Fatalf("approve = %d: %s", rec.Code, rec.Body.String())
		}
		if rec := do(t, h, http.MethodPost, "/api/comments", `{"round":1,"target":{"kind":"element","ref":"Cart|pieno|head|.total"},"text":"x"`+extra+`}`); rec.Code != http.StatusOK {
			t.Fatalf("commento su elemento = %d: %s", rec.Code, rec.Body.String())
		}
		if rec := do(t, h, http.MethodPost, "/api/decision", `{"round":1,"decision":"sent_back"}`); rec.Code != http.StatusNoContent {
			t.Fatalf("decision = %d: %s", rec.Code, rec.Body.String())
		}
		next, _ := frontendRound(t)
		next.N = 2
		approved, _ := review.Approved(stateDir)
		refs, _ := review.ApprovedRefs(stateDir)
		review.Mark(r, approved, next)
		next.ApprovedRefs = refs
		for _, g := range sideGroups(pageGroups(next, nil), next.FrontendDir, sideFrontend) {
			for _, e := range g.Entries {
				if e.State == "approved" {
					t.Fatalf("commento su elemento (%s) rimandato: voce %s del gruppo %s ancora approvata", extra, e.Key, g.Letter)
				}
			}
		}
	}
}

// Un componente cancellato dal giro: la card dice che è stato rimosso, senza anteprima né confronto da chiedere.
func TestRemovedComponentSaysSo(t *testing.T) {
	r, _ := frontendRound(t)
	r.Affected = []workspace.Affected{{Name: "EventLog", File: "frontend/src/components/EventLog.tsx", Removed: true}}
	r.Components = []string{"EventLog"}
	cv := componentViews(r, feState{}, Previews{})
	if len(cv) != 1 {
		t.Fatalf("componenti: %d, voluto 1", len(cv))
	}
	if got := cv[0]; got.State != "removed" || got.Label != "− REMOVED" || got.Why != "was removed" || got.Note != "" {
		t.Fatalf("componente rimosso: %+v", got)
	}
}

func TestRemovedComponentHasNoVisualJob(t *testing.T) {
	r, _ := frontendRound(t)
	r.Affected = []workspace.Affected{{Name: "EventLog", File: "frontend/src/components/EventLog.tsx", Removed: true}}
	fs := feState{Scenarios: map[string][]string{"EventLog": {"pieno"}}}
	pv := Previews{"EventLog": {"http://127.0.0.1:18101/?component=EventLog", "http://127.0.0.1:18102/?component=EventLog"}}
	if jobs := visualJobs(r, fs, pv); len(jobs) != 0 {
		t.Fatalf("componente rimosso: %d confronti visivi, voluti 0", len(jobs))
	}
}
