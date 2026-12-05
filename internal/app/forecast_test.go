package app

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestBoardCacheSharesAndThrottles(t *testing.T) {
	now := time.Date(2026, 12, 5, 8, 0, 0, 0, time.UTC)
	var calls atomic.Int32
	cache := NewBoardCache(func(context.Context, int) (Board, error) { calls.Add(1); return Board{Routes: []Route{}}, nil })
	cache.now = func() time.Time { return now }
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() { _, _ = cache.Get(context.Background(), 23158, time.Minute) })
	}
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatalf("got %d upstream calls", calls.Load())
	}
	now = now.Add(59 * time.Second)
	_, _ = cache.Get(context.Background(), 23158, 0)
	if calls.Load() != 1 {
		t.Fatal("manual refresh bypassed minimum interval")
	}
	now = now.Add(time.Second)
	_, _ = cache.Get(context.Background(), 23158, 0)
	if calls.Load() != 2 {
		t.Fatal("manual refresh did not run after interval")
	}
}
func TestBoardErrorRetainsDataAndBackoff(t *testing.T) {
	now := time.Now()
	calls := 0
	cache := NewBoardCache(func(context.Context, int) (Board, error) {
		calls++
		if calls > 1 {
			return Board{}, errors.New("offline")
		}
		return Board{Routes: []Route{{ID: "r"}}}, nil
	})
	cache.now = func() time.Time { return now }
	_, _ = cache.Get(context.Background(), 1, time.Minute)
	now = now.Add(time.Minute)
	b, err := cache.Get(context.Background(), 1, 0)
	if err == nil || len(b.Routes) != 1 || !b.Stale {
		t.Fatal("lost stale data or failure")
	}
	_, _ = cache.Get(context.Background(), 1, 0)
	if calls != 2 {
		t.Fatal("manual bypassed error backoff")
	}
}
func TestObservationTiming(t *testing.T) {
	now := time.Date(2026, 12, 5, 8, 48, 0, 0, time.UTC)
	o := Observation{Start: now.Add(2 * time.Minute), Target: now.Add(12 * time.Minute), End: now.Add(22 * time.Minute), Prepare: 5, Margin: 3, Routes: []string{"r/d"}}
	b := Board{FetchedAt: now, Routes: []Route{{ID: "r", Direction: "d", Forecasts: []Forecast{{Arrival: now.Add(20 * time.Minute), Telemetry: true}, {Arrival: now.Add(10 * time.Minute), Telemetry: false}}}}}
	c, ok := Choose(o, b, now)
	if !ok || !c.Leave.Equal(o.Target) {
		t.Fatal("wrong candidate")
	}
	if got := NextCheck(now, c.Leave); !got.Equal(now.Add(5 * time.Minute)) {
		t.Fatal("far polling too frequent")
	}
	if got := NextCheck(c.Leave.Add(-2*time.Minute), c.Leave); !got.Equal(c.Leave.Add(-time.Minute)) {
		t.Fatal("near polling must be once a minute")
	}
	b.Routes[0].Forecasts[0].Telemetry = false
	if _, ok = Choose(o, b, now); ok {
		t.Fatal("schedule-only must not trigger push")
	}
}

func TestTenObservationsShareOneForecast(t *testing.T) {
	now := time.Now()
	calls := 0
	cache := NewBoardCache(func(context.Context, int) (Board, error) {
		calls++
		return Board{Routes: []Route{{ID: "r", Direction: "d", Forecasts: []Forecast{{Arrival: now.Add(20 * time.Minute), Telemetry: true}}}}}, nil
	})
	cache.now = func() time.Time { return now }
	for range 10 {
		b, err := cache.Get(context.Background(), 23158, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		o := Observation{Start: now, Target: now.Add(12 * time.Minute), End: now.Add(22 * time.Minute), Prepare: 5, Margin: 3, Routes: []string{"r/d"}}
		if _, ok := Choose(o, b, now); !ok {
			t.Fatal("missing candidate")
		}
	}
	if calls != 1 {
		t.Fatalf("ten observations caused %d upstream calls", calls)
	}
}
