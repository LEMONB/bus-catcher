package app

import (
	"context"
	"crypto/ecdh"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	webpush "github.com/SherClockHolmes/webpush-go"
)

type PushSender struct {
	Public, Private, Contact string
	Client                   *http.Client
}

func publicIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() {
		return false
	}
	for _, s := range []string{"100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4", "2001:db8::/32", "2001::/32", "2002::/16", "64:ff9b::/96"} {
		if netip.MustParsePrefix(s).Contains(ip) {
			return false
		}
	}
	return true
}
func validEndpoint(s string) bool {
	u, e := url.Parse(s)
	if e != nil || len(s) > 4096 || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" || (u.Port() != "" && u.Port() != "443") {
		return false
	}
	if ip, e := netip.ParseAddr(u.Hostname()); e == nil {
		return publicIP(ip)
	}
	return strings.Contains(u.Hostname(), ".") && !strings.HasSuffix(u.Hostname(), ".local")
}
func NewPushClient() *http.Client {
	tr := &http.Transport{MaxIdleConns: 4, MaxIdleConnsPerHost: 2, IdleConnTimeout: 30 * time.Second, TLSHandshakeTimeout: 5 * time.Second, ResponseHeaderTimeout: 8 * time.Second}
	tr.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil || port != "443" {
			return nil, errors.New("invalid push destination")
		}
		ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		if err != nil || len(ips) == 0 {
			return nil, errors.New("push DNS failed")
		}
		for _, ip := range ips {
			if !publicIP(ip) {
				return nil, errors.New("private push destination")
			}
		}
		return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, net.JoinHostPort(ips[0].String(), port))
	}
	return &http.Client{Transport: tr, Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}
func (a *App) subscribe(w http.ResponseWriter, r *http.Request, id int64) {
	if a.Push == nil {
		http.Error(w, "Push не настроен", 503)
		return
	}
	var input struct {
		Endpoint       string       `json:"endpoint"`
		Keys           webpush.Keys `json:"keys"`
		ExpirationTime any          `json:"expirationTime"`
	}
	if decode(r, &input) != nil || !validEndpoint(input.Endpoint) {
		http.Error(w, "Некорректная подписка", 400)
		return
	}
	auth, e1 := base64.RawURLEncoding.DecodeString(strings.TrimRight(input.Keys.Auth, "="))
	key, e2 := base64.RawURLEncoding.DecodeString(strings.TrimRight(input.Keys.P256dh, "="))
	_, e3 := ecdh.P256().NewPublicKey(key)
	if e1 != nil || e2 != nil || e3 != nil || len(auth) != 16 {
		http.Error(w, "Некорректные ключи подписки", 400)
		return
	}
	var count int
	var owner int64
	_ = a.DB.QueryRow("SELECT user_id FROM subscriptions WHERE endpoint=?", input.Endpoint).Scan(&owner)
	if owner != 0 && owner != id {
		http.Error(w, "Отключите подписку в предыдущем аккаунте", 409)
		return
	}
	if a.DB.QueryRow("SELECT COUNT(*) FROM subscriptions WHERE user_id=?", id).Scan(&count) != nil || (count >= 5 && owner == 0) {
		http.Error(w, "Достигнут лимит устройств", 409)
		return
	}
	raw, _ := json.Marshal(webpush.Subscription{Endpoint: input.Endpoint, Keys: input.Keys})
	if _, err := a.DB.Exec("INSERT INTO subscriptions(endpoint,user_id,body) VALUES(?,?,?) ON CONFLICT(endpoint) DO UPDATE SET body=excluded.body WHERE user_id=excluded.user_id", input.Endpoint, id, string(raw)); err != nil {
		http.Error(w, "Не удалось сохранить подписку", 500)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}
func (a *App) unsubscribe(w http.ResponseWriter, r *http.Request, id int64) {
	var input struct {
		Endpoint string `json:"endpoint"`
	}
	if decode(r, &input) != nil {
		http.Error(w, "Неверные данные", 400)
		return
	}
	if _, err := a.DB.Exec("DELETE FROM subscriptions WHERE endpoint=? AND user_id=?", input.Endpoint, id); err != nil {
		http.Error(w, "Не удалось отключить подписку", 500)
		return
	}
	// With no receiving devices, there is no reason to keep querying forecasts.
	if _, err := a.DB.Exec("UPDATE observations SET status='cancelled' WHERE user_id=? AND status='active' AND NOT EXISTS (SELECT 1 FROM subscriptions WHERE user_id=?)", id, id); err != nil {
		http.Error(w, "Не удалось отключить наблюдение", 500)
		return
	}
	a.signal()
	writeJSON(w, map[string]bool{"ok": true})
}
func (a *App) send(ctx context.Context, o Observation, c Candidate) bool {
	rows, err := a.DB.Query("SELECT body FROM subscriptions WHERE user_id=?", o.UserID)
	if err != nil {
		return false
	}
	var subs []webpush.Subscription
	for rows.Next() {
		var raw string
		if rows.Scan(&raw) != nil {
			continue
		}
		var s webpush.Subscription
		if json.Unmarshal([]byte(raw), &s) == nil {
			subs = append(subs, s)
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return false
	}
	payload, _ := json.Marshal(map[string]string{"title": "Пора собираться", "body": "Автобус " + c.Number + " скоро на остановке. Пора собираться!", "tag": "observation-" + o.ID, "observationId": o.ID})
	accepted := false
	for _, s := range subs {
		if !validEndpoint(s.Endpoint) {
			continue
		}
		res, err := webpush.SendNotificationWithContext(ctx, payload, &s, &webpush.Options{HTTPClient: a.Push.Client, Subscriber: a.Push.Contact, VAPIDPublicKey: a.Push.Public, VAPIDPrivateKey: a.Push.Private, TTL: 60, Topic: o.ID[:32], Urgency: webpush.UrgencyHigh})
		if err != nil {
			continue
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
		res.Body.Close()
		if res.StatusCode >= 200 && res.StatusCode < 300 {
			accepted = true
		}
		if res.StatusCode == 404 || res.StatusCode == 410 {
			_, _ = a.DB.Exec("DELETE FROM subscriptions WHERE endpoint=?", s.Endpoint)
		}
	}
	return accepted
}
