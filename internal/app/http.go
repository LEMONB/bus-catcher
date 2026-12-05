package app

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"
)

type attempt struct {
	Count int
	Until time.Time
}
type App struct {
	DB        *sql.DB
	Origin    string
	Catalogue Catalogue
	Provider  *Provider
	Cache     *BoardCache
	Push      *PushSender
	wake      chan struct{}
	authMu    sync.Mutex
	attempts  map[string]attempt
}

func (a *App) Handler(dist string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), time.Second)
		defer cancel()
		if a.DB.PingContext(ctx) != nil {
			http.Error(w, "database unavailable", 503)
			return
		}
		writeJSON(w, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("POST /api/register", a.auth)
	mux.HandleFunc("POST /api/login", a.auth)
	mux.HandleFunc("POST /api/logout", func(w http.ResponseWriter, r *http.Request) {
		if c, e := r.Cookie("session"); e == nil {
			_, _ = a.DB.Exec("DELETE FROM sessions WHERE token=?", digest(c.Value))
		}
		a.cookie(w, "", -1)
		writeJSON(w, map[string]bool{"ok": true})
	})
	mux.HandleFunc("GET /api/me", a.private(func(w http.ResponseWriter, r *http.Request, id int64) {
		var name string
		if err := a.DB.QueryRow("SELECT username FROM users WHERE id=?", id).Scan(&name); err != nil {
			http.Error(w, "Ошибка аккаунта", 500)
			return
		}
		writeJSON(w, map[string]string{"username": name})
	}))
	mux.HandleFunc("GET /api/stops", a.private(func(w http.ResponseWriter, r *http.Request, id int64) { writeJSON(w, a.Catalogue) }))
	mux.HandleFunc("GET /api/board/{id}", a.private(a.board))
	mux.HandleFunc("POST /api/board/{id}/refresh", a.private(a.board))
	mux.HandleFunc("GET /api/observations", a.private(a.observations))
	mux.HandleFunc("POST /api/observations", a.private(a.createObservation))
	mux.HandleFunc("DELETE /api/observations/{id}", a.private(a.cancelObservation))
	mux.HandleFunc("GET /api/push/key", a.private(func(w http.ResponseWriter, r *http.Request, id int64) {
		if a.Push == nil {
			http.Error(w, "Push пока не настроен на сервере", 503)
			return
		}
		writeJSON(w, map[string]string{"publicKey": a.Push.Public})
	}))
	mux.HandleFunc("POST /api/push/status", a.private(func(w http.ResponseWriter, r *http.Request, id int64) {
		var body struct {
			Endpoint string `json:"endpoint"`
		}
		if decode(r, &body) != nil {
			http.Error(w, "Неверные данные", 400)
			return
		}
		var count int
		if a.DB.QueryRow("SELECT COUNT(*) FROM subscriptions WHERE endpoint=? AND user_id=?", body.Endpoint, id).Scan(&count) != nil {
			http.Error(w, "Ошибка подписки", 500)
			return
		}
		public := ""
		if a.Push != nil {
			public = a.Push.Public
		}
		writeJSON(w, map[string]any{"connected": count == 1, "publicKey": public})
	}))
	mux.HandleFunc("POST /api/push/subscriptions", a.private(a.subscribe))
	mux.HandleFunc("DELETE /api/push/subscriptions", a.private(a.unsubscribe))
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
	files := http.FileServer(http.Dir(dist))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		path := filepath.Join(dist, filepath.Clean("/"+r.URL.Path))
		info, err := os.Stat(path)
		if err != nil || info.IsDir() {
			if r.URL.Path != "/" {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Cache-Control", "no-cache")
			http.ServeFile(w, r, filepath.Join(dist, "index.html"))
			return
		}
		if strings.HasPrefix(r.URL.Path, "/assets/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		files.ServeHTTP(w, r)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: https://tile.openstreetmap.org; connect-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'")
		if strings.HasPrefix(r.URL.Path, "/api/") {
			w.Header().Set("Cache-Control", "no-store")
		}
		if r.Method != "GET" && r.Method != "HEAD" && r.Header.Get("Origin") != a.Origin {
			http.Error(w, "Недопустимый источник запроса", 403)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
		mux.ServeHTTP(w, r)
	})
}
func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(v)
}
func decode(r *http.Request, v any) error {
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return err
	}
	var extra any
	if d.Decode(&extra) != io.EOF {
		return errors.New("extra body")
	}
	return nil
}
func digest(s string) string { b := sha256.Sum256([]byte(s)); return hex.EncodeToString(b[:]) }
func randomID() string {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}
func (a *App) cookie(w http.ResponseWriter, token string, age int) {
	http.SetCookie(w, &http.Cookie{Name: "session", Value: token, Path: "/", MaxAge: age, HttpOnly: true, Secure: strings.HasPrefix(a.Origin, "https://"), SameSite: http.SameSiteStrictMode})
}
func (a *App) private(next func(http.ResponseWriter, *http.Request, int64)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie("session")
		if err != nil {
			http.Error(w, "Войдите в аккаунт", 401)
			return
		}
		var id int64
		if err = a.DB.QueryRow("SELECT user_id FROM sessions WHERE token=? AND expires>?", digest(c.Value), time.Now().Unix()).Scan(&id); err != nil {
			http.Error(w, "Войдите в аккаунт", 401)
			return
		}
		next(w, r, id)
	}
}
func (a *App) auth(w http.ResponseWriter, r *http.Request) {
	a.authMu.Lock()
	defer a.authMu.Unlock()
	ip, _, _ := net.SplitHostPort(r.RemoteAddr)
	now := time.Now()
	if a.attempts == nil {
		a.attempts = map[string]attempt{}
	}
	for k, v := range a.attempts {
		if now.After(v.Until) {
			delete(a.attempts, k)
		}
	}
	v := a.attempts[ip]
	if v.Count >= 10 || len(a.attempts) >= 1024 {
		http.Error(w, "Слишком много попыток. Подождите 15 минут", 429)
		return
	}
	if v.Count == 0 {
		v.Until = now.Add(15 * time.Minute)
	}
	v.Count++
	a.attempts[ip] = v
	var input struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if decode(r, &input) != nil {
		http.Error(w, "Некорректные данные", 400)
		return
	}
	input.Username = strings.ToLower(strings.TrimSpace(input.Username))
	if utf8.RuneCountInString(input.Username) < 3 || len(input.Username) > 80 || len(input.Password) < 10 || len(input.Password) > 72 {
		http.Error(w, "Имя: от 3 символов. Пароль: от 10 до 72 байт", 400)
		return
	}
	var id int64
	if r.URL.Path == "/api/register" {
		var count int
		if a.DB.QueryRow("SELECT COUNT(*) FROM users").Scan(&count) != nil || count >= 1000 {
			http.Error(w, "Регистрация временно недоступна", 503)
			return
		}
		password, err := bcrypt.GenerateFromPassword([]byte(input.Password), bcrypt.DefaultCost)
		if err != nil {
			http.Error(w, "Ошибка регистрации", 500)
			return
		}
		result, err := a.DB.Exec("INSERT INTO users(username,password) VALUES(?,?)", input.Username, password)
		if err != nil {
			http.Error(w, "Не удалось зарегистрировать это имя", 409)
			return
		}
		id, _ = result.LastInsertId()
	} else {
		var password []byte
		err := a.DB.QueryRow("SELECT id,password FROM users WHERE username=?", input.Username).Scan(&id, &password)
		if err != nil || bcrypt.CompareHashAndPassword(password, []byte(input.Password)) != nil {
			http.Error(w, "Неверное имя или пароль", 401)
			return
		}
	}
	token := randomID()
	_, err := a.DB.Exec("DELETE FROM sessions WHERE expires<?", now.Unix())
	if err == nil {
		_, err = a.DB.Exec("INSERT INTO sessions(token,user_id,expires) VALUES(?,?,?)", digest(token), id, now.Add(30*24*time.Hour).Unix())
	}
	if err != nil {
		http.Error(w, "Ошибка сохранения сессии", 500)
		return
	}
	a.cookie(w, token, 30*24*3600)
	writeJSON(w, map[string]string{"username": input.Username})
}
func (a *App) board(w http.ResponseWriter, r *http.Request, _ int64) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil {
		http.Error(w, "Неверная остановка", 400)
		return
	}
	if _, ok := a.Provider.Stops[id]; !ok {
		http.NotFound(w, r)
		return
	}
	age := 2 * time.Minute
	if r.Method == "POST" {
		age = 0
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	b, err := a.Cache.Get(ctx, id, age)
	if err != nil && b.FetchedAt.IsZero() {
		http.Error(w, err.Error(), 503)
		return
	}
	writeJSON(w, b)
}
