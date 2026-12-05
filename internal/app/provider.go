package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"
)

type Stop struct {
	ID        int      `json:"id"`
	Name      string   `json:"name"`
	Direction string   `json:"direction"`
	Lat       float64  `json:"lat"`
	Lon       float64  `json:"lon"`
	Numbers   []string `json:"numbers"`
}
type Catalogue struct {
	Source  string `json:"source"`
	Updated string `json:"updated"`
	Stops   []Stop `json:"stops"`
}
type RetryError struct{ After time.Duration }

func (e *RetryError) Error() string {
	return "источник временно ограничил запросы"
}

type Provider struct {
	DB     *sql.DB
	Base   string
	Client *http.Client
	Stops  map[int]Stop
	mu     sync.Mutex
	pause  time.Time
}

func (p *Provider) get(ctx context.Context, path string, out any) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if time.Now().Before(p.pause) {
		return &RetryError{time.Until(p.pause)}
	}
	req, err := http.NewRequestWithContext(ctx, "GET", p.Base+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	res, err := p.Client.Do(req)
	if err != nil {
		return errors.New("источник недоступен")
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		delay := time.Minute
		if n, e := strconv.Atoi(res.Header.Get("Retry-After")); e == nil && n > 0 {
			delay = time.Duration(n) * time.Second
		} else if date, e := http.ParseTime(res.Header.Get("Retry-After")); e == nil && time.Until(date) > delay {
			delay = time.Until(date)
		}
		if res.StatusCode == 429 || res.StatusCode >= 500 {
			p.pause = time.Now().Add(delay)
			return &RetryError{delay}
		}
		return fmt.Errorf("источник вернул HTTP %d", res.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(out)
}

type sourceBoard struct {
	Name       string `json:"name"`
	InternalID int    `json:"internal_id,string"`
	Paths      []struct {
		ID          string `json:"id"`
		Number      string `json:"number"`
		Destination string `json:"lastStopName"`
		Forecasts   []struct {
			Seconds   int    `json:"time"`
			Telemetry int    `json:"byTelemetry"`
			Direction string `json:"routePathId"`
		} `json:"externalForecast"`
	} `json:"routePath"`
}
type sourceRoute struct {
	Directions []struct {
		Paths []struct {
			ID          string `json:"id"`
			Polyline    string `json:"encodedPolyline"`
			Destination string `json:"endStopName"`
			Stops       []struct {
				ID  string  `json:"id"`
				Lat float64 `json:"lat"`
				Lon float64 `json:"lon"`
			} `json:"stops"`
		} `json:"routePaths"`
	} `json:"directions"`
}

func (p *Provider) route(ctx context.Context, id string) (sourceRoute, error) {
	var r sourceRoute
	var raw string
	var saved int64
	err := p.DB.QueryRow("SELECT body,saved FROM route_cache WHERE id=?", id).Scan(&raw, &saved)
	if err == nil && time.Since(time.Unix(saved, 0)) < 7*24*time.Hour {
		return r, json.Unmarshal([]byte(raw), &r)
	}
	if err = p.get(ctx, "/route_v3/"+url.PathEscape(id), &r); err != nil {
		return r, err
	}
	bytes, _ := json.Marshal(r)
	_, err = p.DB.Exec("INSERT INTO route_cache(id,body,saved) VALUES(?,?,?) ON CONFLICT(id) DO UPDATE SET body=excluded.body,saved=excluded.saved", id, string(bytes), time.Now().Unix())
	return r, err
}
func (p *Provider) resolve(ctx context.Context, s Stop) (string, *sourceBoard, error) {
	var id string
	if err := p.DB.QueryRow("SELECT uuid FROM stop_mapping WHERE id=?", s.ID).Scan(&id); err == nil {
		return id, nil, nil
	}
	for _, number := range s.Numbers {
		var result struct {
			Data []struct {
				ID    string `json:"id"`
				Route struct {
					Number string `json:"number"`
				} `json:"route"`
			} `json:"data"`
		}
		if err := p.get(ctx, "/suggest?types=Route&query="+url.QueryEscape(number), &result); err != nil {
			return "", nil, err
		}
		for _, entry := range result.Data {
			if entry.Route.Number != number {
				continue
			}
			r, err := p.route(ctx, entry.ID)
			if err != nil {
				return "", nil, err
			}
			for _, d := range r.Directions {
				for _, path := range d.Paths {
					for _, candidate := range path.Stops {
						if distance(s.Lat, s.Lon, candidate.Lat, candidate.Lon) > 80 {
							continue
						}
						var b sourceBoard
						if err = p.get(ctx, "/stop_v2/"+url.PathEscape(candidate.ID), &b); err != nil {
							return "", nil, err
						}
						if b.InternalID != s.ID {
							continue
						}
						_, err = p.DB.Exec("INSERT INTO stop_mapping(id,uuid) VALUES(?,?) ON CONFLICT(id) DO UPDATE SET uuid=excluded.uuid", s.ID, candidate.ID)
						return candidate.ID, &b, err
					}
				}
			}
		}
	}
	return "", nil, errors.New("не удалось подтвердить остановку в источнике прогнозов")
}
func (p *Provider) Fetch(ctx context.Context, id int) (Board, error) {
	s, ok := p.Stops[id]
	if !ok {
		return Board{}, errors.New("неизвестная остановка")
	}
	uuid, initial, err := p.resolve(ctx, s)
	if err != nil {
		return Board{}, err
	}
	var b sourceBoard
	if initial != nil {
		b = *initial
	} else if err = p.get(ctx, "/stop_v2/"+url.PathEscape(uuid), &b); err != nil {
		return Board{}, err
	}
	if b.InternalID != id {
		return Board{}, errors.New("источник изменил идентификатор остановки")
	}
	now := time.Now()
	out := Board{Routes: []Route{}, FetchedAt: now}
	for _, path := range b.Paths {
		grouped := map[string][]Forecast{}
		for _, f := range path.Forecasts {
			if f.Seconds < 0 || f.Seconds > 86400 {
				continue
			}
			grouped[f.Direction] = append(grouped[f.Direction], Forecast{now.Add(time.Duration(f.Seconds) * time.Second), f.Telemetry == 1})
		}
		// Directions also exist when no vehicle has a forecast.
		r, err := p.route(ctx, path.ID)
		if err != nil {
			return Board{}, err
		}
		for _, d := range r.Directions {
			for _, rp := range d.Paths {
				contains := false
				for _, stop := range rp.Stops {
					if stop.ID == uuid {
						contains = true
						break
					}
				}
				if !contains {
					continue
				}
				dest := rp.Destination
				if dest == "" {
					dest = path.Destination
				}
				out.Routes = append(out.Routes, Route{ID: path.ID, Direction: rp.ID, Number: path.Number, Destination: dest, Polyline: rp.Polyline, Forecasts: grouped[rp.ID]})
			}
		}
	}
	return out, nil
}
func distance(a, b, c, d float64) float64 {
	x := (b - d) * math.Cos((a+c)*math.Pi/360)
	return math.Hypot(a-c, x) * 111195
}
