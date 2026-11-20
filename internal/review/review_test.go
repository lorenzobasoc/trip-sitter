package review

import (
	"context"
	"net"
	"testing"

	"trip-sitter/internal/config"
	"trip-sitter/internal/model"
	"trip-sitter/internal/testutil"
)

func TestEndpointChanges(t *testing.T) {
	got := EndpointChanges([]string{"GET /users"}, []string{"GET /users", "GET /coupons"})
	if len(got) != 1 || got[0].Kind != "new-endpoint" || got[0].Relevance != "medium" || got[0].Endpoint != "GET /coupons" {
		t.Fatalf("new endpoint: %+v", got)
	}
	got = EndpointChanges([]string{"GET /users", "GET /coupons"}, []string{"GET /users"})
	if len(got) != 1 || got[0].Kind != "removed-endpoint" || got[0].Relevance != "high" || got[0].Endpoint != "GET /coupons" {
		t.Fatalf("removed endpoint: %+v", got)
	}
}

func TestMark(t *testing.T) {
	prev := &Round{Changes: []model.Change{{Key: "a"}}}
	cur := &Round{Changes: []model.Change{{Key: "a"}, {Key: "b"}}}
	Mark(prev, map[string]bool{"b": true}, cur)
	if cur.Changes[0].New || cur.Changes[0].Approved {
		t.Fatalf("a: %+v", cur.Changes[0])
	}
	if !cur.Changes[1].New || !cur.Changes[1].Approved {
		t.Fatalf("b: %+v", cur.Changes[1])
	}
}

func TestApproveRecords(t *testing.T) {
	dir := t.TempDir()
	c := model.Change{Key: "k1", Endpoint: "POST /checkout", Kind: "changed", Path: "/items/0/price", Relevance: "high"}
	if err := Approve(dir, c, 1); err != nil {
		t.Fatal(err)
	}
	if err := Approve(dir, c, 2); err != nil {
		t.Fatal(err)
	}
	apps, err := Approvals(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(apps) != 1 || apps[0].Path != "/items/*/price" {
		t.Fatalf("Approvals = %+v", apps)
	}
	ok, err := Approved(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !ok["k1"] {
		t.Fatalf("Approved = %v", ok)
	}
}

func TestSaveLatest(t *testing.T) {
	dir := t.TempDir()
	if r, err := Latest(dir); err != nil || r != nil {
		t.Fatalf("Latest vuoto = %v, %v; voluto nil, nil", r, err)
	}
	if err := Save(dir, &Round{N: 1}); err != nil {
		t.Fatal(err)
	}
	if err := Save(dir, &Round{N: 2}); err != nil {
		t.Fatal(err)
	}
	r, err := Latest(dir)
	if err != nil || r == nil || r.N != 2 {
		t.Fatalf("Latest = %+v, %v; voluto N=2", r, err)
	}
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

func TestRunSample(t *testing.T) {
	testutil.RequireDeps(t)
	dir := testutil.NewSampleRepo(t)
	cfg, err := config.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Backend.Port = freePort(t)

	r, err := Run(context.Background(), dir, cfg, testutil.BackendEnv())
	if err != nil {
		t.Fatal(err)
	}
	if r.N != 1 {
		t.Fatalf("N = %d, voluto 1", r.N)
	}
	var total, coupons bool
	for _, c := range r.Changes {
		if c.Endpoint == "POST /checkout" && c.Path == "/total" && c.Kind == "changed" && c.Relevance == "high" {
			total = true
		}
		if c.Endpoint == "GET /coupons" && c.Kind == "new-endpoint" {
			coupons = true
		}
	}
	if !total || !coupons {
		t.Fatalf("changes = %+v", r.Changes)
	}
}
