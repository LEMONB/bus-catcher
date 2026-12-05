package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestProviderVerifiedMappingAndRouteCache(t *testing.T) {
	db, err := OpenDB(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	calls := map[string]int{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls[r.URL.Path]++
		switch r.URL.Path {
		case "/suggest":
			w.Write([]byte(`{"data":[{"id":"b63d1017-5120-4775-a131-e4efc01f8835","route":{"number":"571"}}]}`))
		case "/route_v3/b63d1017-5120-4775-a131-e4efc01f8835":
			raw, _ := os.ReadFile("testdata/route.json")
			w.Write(raw)
		case "/stop_v2/8adfb129-bdb0-4653-bc5f-ac06e3ca194b":
			raw, _ := os.ReadFile("testdata/board.json")
			w.Write(raw)
		default:
			t.Errorf("unexpected upstream request %s", r.URL)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	p := Provider{DB: db, Base: server.URL, Client: server.Client(), Stops: map[int]Stop{23158: {ID: 23158, Lat: 55.87081, Lon: 37.584644, Numbers: []string{"571"}}}}
	b, err := p.Fetch(context.Background(), 23158)
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Routes) != 1 || b.Routes[0].Direction != "608997fa-429c-485f-8326-a08f9581651a" {
		t.Fatalf("wrong direction: %+v", b)
	}
	_, err = p.Fetch(context.Background(), 23158)
	if err != nil {
		t.Fatal(err)
	}
	if calls["/suggest"] != 1 || calls["/route_v3/b63d1017-5120-4775-a131-e4efc01f8835"] != 1 || calls["/stop_v2/8adfb129-bdb0-4653-bc5f-ac06e3ca194b"] != 2 {
		t.Fatalf("duplicate metadata requests: %v", calls)
	}
}
func TestProviderRetryAfterIsGlobal(t *testing.T) {
	count := 0
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count++
		w.Header().Set("Retry-After", "600")
		w.WriteHeader(429)
	}))
	defer s.Close()
	p := Provider{Base: s.URL, Client: s.Client()}
	var result any
	if p.get(context.Background(), "/a", &result) == nil {
		t.Fatal("expected rate limit")
	}
	if p.get(context.Background(), "/b", &result) == nil || count != 1 {
		t.Fatal("backoff was bypassed")
	}
	if time.Until(p.pause) < 9*time.Minute {
		t.Fatal("Retry-After ignored")
	}
}
func TestCatalogueUniqueAndTarget(t *testing.T) {
	raw, e := os.ReadFile("../../data/catalogue.json")
	if e != nil {
		t.Fatal(e)
	}
	var c Catalogue
	if json.Unmarshal(raw, &c) != nil {
		t.Fatal("invalid catalogue")
	}
	ids := map[int]bool{}
	for _, s := range c.Stops {
		if ids[s.ID] || s.Lat < 50 || s.Lat > 60 || s.Lon < 30 || s.Lon > 45 || len(s.Numbers) == 0 {
			t.Fatalf("invalid stop %+v", s)
		}
		ids[s.ID] = true
	}
	if len(ids) < 5000 || !ids[23158] {
		t.Fatal("incomplete catalogue")
	}
}
