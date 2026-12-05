package app

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	webpush "github.com/SherClockHolmes/webpush-go"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestObservationSendsOnceAndSurvivesRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "db")
	db, err := OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec("INSERT INTO users(id,username,password) VALUES(1,'test','test')")
	if err != nil {
		t.Fatal(err)
	}
	private, public, err := webpush.GenerateVAPIDKeys()
	if err != nil {
		t.Fatal(err)
	}
	receiver, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sub := webpush.Subscription{Endpoint: "https://push.example.com/test", Keys: webpush.Keys{Auth: base64.RawURLEncoding.EncodeToString(make([]byte, 16)), P256dh: base64.RawURLEncoding.EncodeToString(receiver.PublicKey().Bytes())}}
	raw, _ := json.Marshal(sub)
	_, err = db.Exec("INSERT INTO subscriptions(endpoint,user_id,body) VALUES(?,1,?)", sub.Endpoint, string(raw))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	o := Observation{ID: strings.Repeat("a", 64), UserID: 1, StopID: 23158, Routes: []string{"r/d"}, Start: now.Add(-time.Minute), Target: now, End: now.Add(10 * time.Minute), Prepare: 5, Margin: 3, Next: now, Status: "active"}
	raw, _ = json.Marshal(o)
	_, err = db.Exec("INSERT INTO observations(id,user_id,body,status,next,end_at) VALUES(?,1,?,'active',?,?)", o.ID, string(raw), now.Unix(), o.End.Unix())
	if err != nil {
		t.Fatal(err)
	}
	sends := 0
	fetches := 0
	a := &App{DB: db, Push: &PushSender{Public: public, Private: private, Contact: "mailto:test@example.com", Client: &http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
		sends++
		if r.Header.Get("TTL") != "60" || r.Header.Get("Content-Encoding") != "aes128gcm" || !strings.HasPrefix(r.Header.Get("Authorization"), "vapid ") {
			t.Error("invalid Web Push headers")
		}
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), "Пора выходить") || len(body) < 100 {
			t.Error("payload not encrypted")
		}
		return &http.Response{StatusCode: 201, Body: io.NopCloser(strings.NewReader("")), Header: make(http.Header)}, nil
	})}}, Cache: NewBoardCache(func(context.Context, int) (Board, error) {
		fetches++
		return Board{Routes: []Route{{ID: "r", Direction: "d", Number: "571", Forecasts: []Forecast{{Arrival: now.Add(8 * time.Minute), Telemetry: true}}}}}, nil
	})}
	a.Cache.now = func() time.Time { return now }
	a.process(context.Background(), o, now)
	var state string
	_ = db.QueryRow("SELECT status FROM observations WHERE id=?", o.ID).Scan(&state)
	if state != "sent" || sends != 1 {
		t.Fatalf("state=%s sends=%d", state, sends)
	}
	var stored string
	if err := db.QueryRow("SELECT body FROM observations WHERE id=?", o.ID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	var saved Observation
	if json.Unmarshal([]byte(stored), &saved) != nil || saved.Notified == nil || saved.Notified.Number != "571" {
		t.Fatal("sent forecast not retained for dashboard")
	}
	db.Close()
	db, err = OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	a.DB = db
	// Even a stale scheduler item cannot claim an already sent observation after restart.
	a.process(context.Background(), o, now)
	if sends != 1 || fetches != 1 {
		t.Fatalf("duplicate work sends=%d fetches=%d", sends, fetches)
	}
	o.End = now
	a.process(context.Background(), o, now)
	if fetches != 1 {
		t.Fatal("expired observation fetched upstream")
	}
}
func TestNoTelemetryNeverSends(t *testing.T) {
	now := time.Now()
	o := Observation{Start: now.Add(-time.Minute), Target: now, End: now.Add(time.Hour), Prepare: 5, Margin: 3, Routes: []string{"r/d"}}
	for _, b := range []Board{
		{FetchedAt: now, Routes: []Route{{ID: "r", Direction: "d", Forecasts: []Forecast{{Arrival: now.Add(8 * time.Minute), Telemetry: false}}}}},
		{FetchedAt: now.Add(-2 * time.Minute), Routes: []Route{{ID: "r", Direction: "d", Forecasts: []Forecast{{Arrival: now.Add(8 * time.Minute), Telemetry: true}}}}},
		{FetchedAt: now, Stale: true, Routes: []Route{{ID: "r", Direction: "d", Forecasts: []Forecast{{Arrival: now.Add(8 * time.Minute), Telemetry: true}}}}},
	} {
		if _, ok := Choose(o, b, now); ok {
			t.Fatal("unsafe notification candidate")
		}
	}
}
func TestIdleSchedulerDoesNotFetch(t *testing.T) {
	db, err := OpenDB(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	a := &App{DB: db, wake: make(chan struct{}, 1), Cache: NewBoardCache(func(context.Context, int) (Board, error) { t.Error("idle upstream request"); return Board{}, nil })}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { a.Run(ctx); close(done) }()
	a.signal()
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("scheduler did not stop")
	}
}
