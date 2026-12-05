package app

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"
)

func TestDashboardReadsOnlyCachedForecastsAndOwnObservations(t *testing.T) {
	db, err := OpenDB(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Now()
	walk := 4
	o := Observation{ID: "one", StopID: 1, Routes: []string{"r/d"}, Start: now, Target: now.Add(10 * time.Minute), End: now.Add(20 * time.Minute), Prepare: 2, Walk: &walk, Status: "active"}
	raw, _ := json.Marshal(o)
	for _, q := range []string{"INSERT INTO users VALUES(1,'one','x'),(2,'two','x')"} {
		if _, err = db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	for _, uid := range []int{1, 2} {
		if _, err = db.Exec("INSERT INTO observations VALUES(?, ?, ?, 'active', 0, ?)", uid, uid, string(raw), o.End.Unix()); err != nil {
			t.Fatal(err)
		}
	}
	calls := 0
	cache := NewBoardCache(func(context.Context, int) (Board, error) {
		calls++
		return Board{FetchedAt: now, Routes: []Route{{ID: "r", Direction: "d", Number: "571", Forecasts: []Forecast{{Arrival: now.Add(14 * time.Minute), Telemetry: true}}}}}, nil
	})
	a := &App{DB: db, Cache: cache}
	check := func(want int) {
		t.Helper()
		w := httptest.NewRecorder()
		a.observations(w, httptest.NewRequest("GET", "/api/observations", nil), 1)
		var out []struct {
			Candidates []Candidate `json:"candidates"`
		}
		if json.Unmarshal(w.Body.Bytes(), &out) != nil || len(out) != 1 || len(out[0].Candidates) != want {
			t.Fatalf("dashboard: %s", w.Body.String())
		}
	}
	check(0)
	if calls != 0 {
		t.Fatal("dashboard fetched upstream")
	}
	_, _ = cache.Get(context.Background(), 1, time.Minute)
	check(1)
	check(1)
	if calls != 1 {
		t.Fatal("dashboard refreshed upstream")
	}
}

func TestSeparatePreparationAndWalkPreserveLegacyTiming(t *testing.T) {
	now := time.Now()
	walk := 4
	o := Observation{Start: now.Add(time.Minute), Target: now.Add(10 * time.Minute), End: now.Add(20 * time.Minute), Prepare: 2, Walk: &walk, Margin: 1, Routes: []string{"r/d"}}
	b := Board{FetchedAt: now, Routes: []Route{{ID: "r", Direction: "d", Number: "571", Forecasts: []Forecast{{Arrival: now.Add(15 * time.Minute), Telemetry: true}, {Arrival: now.Add(18 * time.Minute), Telemetry: true}}}}}
	c, ok := Choose(o, b, now)
	if !ok || !c.Departure.Equal(o.Target) || !c.Leave.Equal(o.Target.Add(-2*time.Minute)) {
		t.Fatalf("incorrect split timing: %+v", c)
	}
	if len(Candidates(o, b, now)) != 2 {
		t.Fatal("missing alternatives")
	}
	o.Walk = nil
	c, ok = Choose(o, b, now)
	if !ok || !c.Leave.Equal(now.Add(12*time.Minute)) || !c.Departure.IsZero() {
		t.Fatal("legacy semantics changed")
	}
}

func TestMultipleTripsMigrationLimitAndPreparationWindow(t *testing.T) {
	path := filepath.Join(t.TempDir(), "db")
	db, err := OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec("INSERT INTO users VALUES(1,'one','x'); INSERT INTO subscriptions VALUES('https://push.example/one',1,'{}'); CREATE UNIQUE INDEX one_active ON observations(user_id) WHERE status='active'; INSERT INTO observations VALUES('legacy',1,'{}','active',0,1)")
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	db, err = OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Now()
	walk := 4
	input := Observation{StopID: 1, Routes: []string{"r/d"}, Start: now.Add(10 * time.Minute), Target: now.Add(20 * time.Minute), End: now.Add(30 * time.Minute), Prepare: 3, Walk: &walk, Margin: 2}
	raw, _ := json.Marshal(map[string]any{"stopId": input.StopID, "routes": input.Routes, "start": input.Start, "target": input.Target, "end": input.End, "prepare": input.Prepare, "walk": *input.Walk, "margin": input.Margin})
	a := &App{DB: db, wake: make(chan struct{}, 1), Push: &PushSender{}, Provider: &Provider{Stops: map[int]Stop{1: {ID: 1}}}, Cache: NewBoardCache(nil)}
	a.Cache.entries[1] = &cachedBoard{board: Board{Routes: []Route{{ID: "r", Direction: "d", Number: "571"}}}}
	for i := 0; i < 10; i++ {
		w := httptest.NewRecorder()
		a.createObservation(w, httptest.NewRequest("POST", "/api/observations", bytes.NewReader(raw)), 1)
		if i == 9 {
			if w.Code != 409 {
				t.Fatalf("limit ignored: %d", w.Code)
			}
			continue
		}
		if w.Code != 200 {
			t.Fatal(w.Body.String())
		}
		var o Observation
		_ = json.Unmarshal(w.Body.Bytes(), &o)
		if !o.Next.Equal(input.Start.Add(-5*time.Minute)) || len(o.Numbers) != 1 {
			t.Fatalf("late scheduler start or missing routes: %+v", o)
		}
	}
	var count int
	_ = db.QueryRow("SELECT COUNT(*) FROM observations WHERE user_id=1 AND status='active'").Scan(&count)
	if count != 10 {
		t.Fatalf("active trips=%d", count)
	}
	walk = 0
	raw, _ = json.Marshal(map[string]any{"stopId": input.StopID, "routes": input.Routes, "start": input.Start, "target": input.Target, "end": input.End, "prepare": input.Prepare, "walk": *input.Walk, "margin": input.Margin})
	w := httptest.NewRecorder()
	a.createObservation(w, httptest.NewRequest("POST", "/api/observations", bytes.NewReader(raw)), 1)
	if w.Code != 400 {
		t.Fatal("invalid walking duration accepted")
	}
}
