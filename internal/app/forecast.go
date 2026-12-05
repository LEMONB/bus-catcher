package app

import (
	"context"
	"errors"
	"sort"
	"sync"
	"time"
)

type Forecast struct {
	Arrival   time.Time `json:"arrival"`
	Telemetry bool      `json:"telemetry"`
}
type Route struct {
	ID          string     `json:"id"`
	Direction   string     `json:"direction"`
	Number      string     `json:"number"`
	Destination string     `json:"destination"`
	Polyline    string     `json:"polyline,omitempty"`
	Forecasts   []Forecast `json:"forecasts"`
}
type Board struct {
	StopID      int       `json:"stopId"`
	Routes      []Route   `json:"routes"`
	FetchedAt   time.Time `json:"fetchedAt"`
	NextAllowed time.Time `json:"nextAllowed"`
	Stale       bool      `json:"stale"`
}
type cachedBoard struct {
	board    Board
	next     time.Time
	failures int
	used     time.Time
}
type BoardCache struct {
	mu      sync.Mutex
	entries map[int]*cachedBoard
	fetch   func(context.Context, int) (Board, error)
	now     func() time.Time
}

func NewBoardCache(fetch func(context.Context, int) (Board, error)) *BoardCache {
	return &BoardCache{entries: make(map[int]*cachedBoard), fetch: fetch, now: time.Now}
}

// Serialize upstream work as well as coalescing requests for the same stop.
func (c *BoardCache) Get(ctx context.Context, id int, maxAge time.Duration) (Board, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	e := c.entries[id]
	if e == nil {
		if len(c.entries) >= 128 {
			var oldest int
			var at time.Time
			for k, v := range c.entries {
				if at.IsZero() || v.used.Before(at) {
					oldest = k
					at = v.used
				}
			}
			delete(c.entries, oldest)
		}
		e = &cachedBoard{}
		c.entries[id] = e
	}
	e.used = now
	if now.Before(e.next) || (!e.board.FetchedAt.IsZero() && now.Sub(e.board.FetchedAt) < maxAge) {
		if e.board.Stale {
			return e.board, errors.New("прогноз временно недоступен")
		}
		return e.board, nil
	}
	b, err := c.fetch(ctx, id)
	now = c.now()
	if err != nil {
		e.failures++
		delay := time.Minute * time.Duration(1<<min(e.failures-1, 3))
		if delay > 5*time.Minute {
			delay = 5 * time.Minute
		}
		var retry *RetryError
		if errors.As(err, &retry) && retry.After > delay {
			delay = retry.After
		}
		e.next = now.Add(delay)
		e.board.StopID = id
		e.board.Stale = true
		e.board.NextAllowed = e.next
		return e.board, err
	}
	e.next = now.Add(time.Minute)
	b.StopID = id
	if b.FetchedAt.IsZero() {
		b.FetchedAt = now
	}
	b.NextAllowed = e.next
	b.Stale = false
	e.board = b
	e.failures = 0
	return b, nil
}

// Peek never waits for upstream work or initiates a request.
func (c *BoardCache) Peek(id int) (Board, bool) {
	if !c.mu.TryLock() {
		return Board{}, false
	}
	defer c.mu.Unlock()
	e := c.entries[id]
	if e == nil {
		return Board{}, false
	}
	return e.board, true
}

type Observation struct {
	Notified *Candidate `json:"notified,omitempty"`
	ID       string     `json:"id"`
	UserID   int64      `json:"-"`
	StopID   int        `json:"stopId"`
	Routes   []string   `json:"routes"`
	Target   time.Time  `json:"target"`
	Start    time.Time  `json:"start"`
	End      time.Time  `json:"end"`
	Prepare  int        `json:"prepare"`
	Walk     *int       `json:"walk,omitempty"`
	Numbers  []string   `json:"numbers,omitempty"`
	Margin   int        `json:"margin"`
	Status   string     `json:"status"`
	Next     time.Time  `json:"nextCheckAt"`
	Message  string     `json:"message"`
}
type Candidate struct {
	Leave       time.Time `json:"prepareAt"`
	Departure   time.Time `json:"departure,omitempty"`
	Arrival     time.Time `json:"arrival"`
	Number      string    `json:"number"`
	Destination string    `json:"destination"`
}

// Old observations used one combined preparation/walk duration and keep that timing.
func (o Observation) signalStart() time.Time {
	if o.Walk != nil {
		return o.Start.Add(-time.Duration(o.Prepare) * time.Minute)
	}
	return o.Start
}
func Candidates(o Observation, b Board, now time.Time) []Candidate {
	out := []Candidate{}
	if b.Stale || b.FetchedAt.IsZero() || now.Sub(b.FetchedAt) > time.Minute {
		return out
	}
	selected := make(map[string]bool, len(o.Routes))
	for _, r := range o.Routes {
		selected[r] = true
	}
	for _, r := range b.Routes {
		if !selected[r.ID+"/"+r.Direction] {
			continue
		}
		for _, f := range r.Forecasts {
			lead := o.Prepare
			if o.Walk != nil {
				lead += *o.Walk
			}
			signal := f.Arrival.Add(-time.Duration(lead+o.Margin) * time.Minute)
			windowTime := signal
			departure := time.Time{}
			if o.Walk != nil {
				departure = signal.Add(time.Duration(o.Prepare) * time.Minute)
				windowTime = departure
			}
			if !f.Telemetry || windowTime.Before(o.Start) || windowTime.After(o.End) || f.Arrival.Before(now.Add(time.Duration(lead)*time.Minute)) {
				continue
			}
			out = append(out, Candidate{Leave: signal, Departure: departure, Arrival: f.Arrival, Number: r.Number, Destination: r.Destination})
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i].Leave, out[j].Leave
		if o.Walk != nil {
			a, b = out[i].Departure, out[j].Departure
		}
		da, db := absDuration(a.Sub(o.Target)), absDuration(b.Sub(o.Target))
		if da == db {
			return a.Before(b)
		}
		return da < db
	})
	return out
}
func Choose(o Observation, b Board, now time.Time) (Candidate, bool) {
	choices := Candidates(o, b, now)
	if len(choices) == 0 {
		return Candidate{}, false
	}
	return choices[0], true
}
func absDuration(v time.Duration) time.Duration {
	if v < 0 {
		return -v
	}
	return v
}
func NextCheck(now, leave time.Time) time.Time {
	next := leave.Add(-2 * time.Minute)
	if next.Before(now.Add(time.Minute)) {
		next = now.Add(time.Minute)
	}
	if next.After(now.Add(5 * time.Minute)) {
		next = now.Add(5 * time.Minute)
	}
	return next
}
