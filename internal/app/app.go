package app

import (
	"bytes"
	"crypto/ecdh"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"time"
)

func New(dbPath, cataloguePath, origin, public, private, contact string) (*App, error) {
	u, e := url.Parse(origin)
	if e != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") || u.Path != "" {
		return nil, errors.New("PUBLIC_ORIGIN must be an origin without trailing slash")
	}
	raw, err := os.ReadFile(cataloguePath)
	if err != nil {
		return nil, err
	}
	var catalogue Catalogue
	if err = json.Unmarshal(raw, &catalogue); err != nil {
		return nil, err
	}
	if len(catalogue.Stops) == 0 {
		return nil, errors.New("empty catalogue")
	}
	db, err := OpenDB(dbPath)
	if err != nil {
		return nil, err
	}
	a := &App{DB: db, Origin: origin, Catalogue: catalogue, wake: make(chan struct{}, 1)}
	transport := &http.Transport{MaxIdleConns: 2, MaxIdleConnsPerHost: 2, IdleConnTimeout: 30 * time.Second, TLSHandshakeTimeout: 5 * time.Second}
	a.Provider = &Provider{DB: db, Base: "https://api.moscowapp.mos.ru/v8.2", Client: &http.Client{Timeout: 10 * time.Second, Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, Stops: map[int]Stop{}}
	for _, s := range catalogue.Stops {
		a.Provider.Stops[s.ID] = s
	}
	a.Cache = NewBoardCache(a.Provider.Fetch)
	if public != "" || private != "" {
		pub, e1 := base64.RawURLEncoding.DecodeString(public)
		priv, e2 := base64.RawURLEncoding.DecodeString(private)
		key, e3 := ecdh.P256().NewPrivateKey(priv)
		if e1 != nil || e2 != nil || e3 != nil || !bytes.Equal(key.PublicKey().Bytes(), pub) || contact == "" {
			db.Close()
			return nil, errors.New("invalid VAPID keys/contact")
		}
		a.Push = &PushSender{Public: public, Private: private, Contact: contact, Client: NewPushClient()}
	}
	return a, nil
}
