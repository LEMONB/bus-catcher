package app

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAuthAndOrigin(t *testing.T) {
	db, err := OpenDB(filepath.Join(t.TempDir(), "app.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	a := &App{DB: db, Origin: "https://bus.test", wake: make(chan struct{}, 1)}
	h := a.Handler(t.TempDir())
	req := httptest.NewRequest("POST", "https://bus.test/api/register", strings.NewReader(`{"username":"tester","password":"long-password"}`))
	req.Header.Set("Origin", "https://evil.test")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 403 {
		t.Fatalf("cross-site accepted: %d", w.Code)
	}
	req = httptest.NewRequest("POST", "https://bus.test/api/register", strings.NewReader(`{"username":"tester","password":"long-password"}`))
	req.Header.Set("Origin", "https://bus.test")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 200 {
		t.Fatalf("register %d %s", w.Code, w.Body.String())
	}
	cookies := w.Result().Cookies()
	if len(cookies) != 1 || !cookies[0].HttpOnly || !cookies[0].Secure || cookies[0].SameSite != http.SameSiteStrictMode {
		t.Fatal("unsafe cookie")
	}
	req = httptest.NewRequest("GET", "https://bus.test/api/me", nil)
	req.AddCookie(cookies[0])
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 200 {
		t.Fatal("session failed")
	}
	req = httptest.NewRequest("GET", "https://bus.test/api/me", nil)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 401 {
		t.Fatal("anonymous accepted")
	}
}

func TestStaticShellAndNoAPIFallback(t *testing.T) {
	db, err := OpenDB(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	dir := t.TempDir()
	if err = os.WriteFile(filepath.Join(dir, "index.html"), []byte("<html>shell</html>"), 0600); err != nil {
		t.Fatal(err)
	}
	a := &App{DB: db, Origin: "https://bus.test"}
	h := a.Handler(dir)
	for _, tc := range []struct {
		path   string
		status int
	}{{"/", 200}, {"/api/missing", 404}, {"/assets/missing.js", 404}, {"/health", 200}} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", tc.path, nil))
		if w.Code != tc.status {
			t.Errorf("%s: %d", tc.path, w.Code)
		}
		if got := w.Header().Get("Referrer-Policy"); got != "strict-origin-when-cross-origin" {
			t.Errorf("%s: tile requests need the site origin as Referer, got policy %q", tc.path, got)
		}
	}
}

func TestDisconnectLastDeviceCancelsOnlyOwnersObservation(t *testing.T) {
	db, err := OpenDB(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, q := range []string{
		"INSERT INTO users(id,username,password) VALUES(1,'one','x'),(2,'two','x')",
		"INSERT INTO observations(id,user_id,body,status,next,end_at) VALUES('one',1,'{}','active',0,9999999999),('two',2,'{}','active',0,9999999999)",
		"INSERT INTO subscriptions(endpoint,user_id,body) VALUES('https://push.example/one',1,'{}')",
	} {
		if _, err = db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	a := &App{DB: db, wake: make(chan struct{}, 1)}
	r := httptest.NewRequest("DELETE", "/api/push/subscriptions", strings.NewReader(`{"endpoint":"https://push.example/one"}`))
	w := httptest.NewRecorder()
	a.unsubscribe(w, r, 1)
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	for id, want := range map[string]string{"one": "cancelled", "two": "active"} {
		var state string
		_ = db.QueryRow("SELECT status FROM observations WHERE id=?", id).Scan(&state)
		if state != want {
			t.Fatalf("%s: %s", id, state)
		}
	}
}

func TestCreateDuringWindowAndOwnerOnlyCancellation(t *testing.T) {
	db, err := OpenDB(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec("INSERT INTO users(id,username,password) VALUES(1,'one','x'),(2,'two','x'); INSERT INTO subscriptions(endpoint,user_id,body) VALUES('https://push.example/one',1,'{}')")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	a := &App{DB: db, wake: make(chan struct{}, 1), Push: &PushSender{}, Provider: &Provider{Stops: map[int]Stop{23158: {ID: 23158}}}, Cache: NewBoardCache(nil)}
	a.Cache.entries[23158] = &cachedBoard{board: Board{Routes: []Route{{ID: "r", Direction: "d"}}}}
	body, _ := json.Marshal(map[string]any{"stopId": 23158, "routes": []string{"r/d"}, "start": now.Add(-5 * time.Minute), "target": now.Add(5 * time.Minute), "end": now.Add(15 * time.Minute), "prepare": 5, "margin": 3})
	r := httptest.NewRequest("POST", "/api/observations", bytes.NewReader(body))
	w := httptest.NewRecorder()
	a.createObservation(w, r, 1)
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	var o Observation
	if json.Unmarshal(w.Body.Bytes(), &o) != nil {
		t.Fatal("bad response")
	}
	r = httptest.NewRequest("DELETE", "/api/observations/"+o.ID, nil)
	r.SetPathValue("id", o.ID)
	w = httptest.NewRecorder()
	a.cancelObservation(w, r, 2)
	if w.Code != 409 {
		t.Fatal("other account cancelled observation")
	}
	w = httptest.NewRecorder()
	a.cancelObservation(w, r, 1)
	if w.Code != 200 {
		t.Fatal("owner could not cancel")
	}
}
