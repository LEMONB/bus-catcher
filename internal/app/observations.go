package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"
)

func (a *App) signal() {
	select {
	case a.wake <- struct{}{}:
	default:
	}
}
func (a *App) observations(w http.ResponseWriter, r *http.Request, id int64) {
	rows, err := a.DB.Query("SELECT body,status FROM observations WHERE user_id=? ORDER BY end_at DESC LIMIT 10", id)
	if err != nil {
		http.Error(w, "Ошибка наблюдений", 500)
		return
	}
	defer rows.Close()
	out := []Observation{}
	for rows.Next() {
		var raw, status string
		if rows.Scan(&raw, &status) != nil {
			http.Error(w, "Ошибка наблюдений", 500)
			return
		}
		var o Observation
		if json.Unmarshal([]byte(raw), &o) != nil {
			continue
		}
		o.Status = status
		if status == "sending" {
			o.Message = "Отправка началась; подтверждения доставки нет"
		}
		out = append(out, o)
	}
	if rows.Err() != nil {
		http.Error(w, "Ошибка наблюдений", 500)
		return
	}
	writeJSON(w, out)
}
func (a *App) createObservation(w http.ResponseWriter, r *http.Request, id int64) {
	var input struct {
		StopID  int       `json:"stopId"`
		Routes  []string  `json:"routes"`
		Target  time.Time `json:"target"`
		Start   time.Time `json:"start"`
		End     time.Time `json:"end"`
		Prepare int       `json:"prepare"`
		Margin  int       `json:"margin"`
	}
	if decode(r, &input) != nil {
		http.Error(w, "Неверные данные наблюдения", 400)
		return
	}
	now := time.Now()
	_, stopOK := a.Provider.Stops[input.StopID]
	if !stopOK || len(input.Routes) == 0 || len(input.Routes) > 20 || input.Prepare < 1 || input.Prepare > 60 || input.Margin < 0 || input.Margin > 30 || input.Start.After(input.Target) || input.Target.After(input.End) || !input.End.After(now) || input.End.Sub(input.Start) > 2*time.Hour || input.End.After(now.Add(48*time.Hour)) {
		http.Error(w, "Проверьте остановку, маршруты и время (не более 48 часов вперёд)", 400)
		return
	}
	// Validate against already loaded metadata without creating another forecast request.
	a.Cache.mu.Lock()
	entry := a.Cache.entries[input.StopID]
	valid := map[string]bool{}
	if entry != nil {
		for _, route := range entry.board.Routes {
			valid[route.ID+"/"+route.Direction] = true
		}
	}
	a.Cache.mu.Unlock()
	for _, route := range input.Routes {
		if !valid[route] {
			http.Error(w, "Сначала загрузите табло и выберите маршруты", 400)
			return
		}
	}
	var subscriptions int
	if a.Push == nil || a.DB.QueryRow("SELECT COUNT(*) FROM subscriptions WHERE user_id=?", id).Scan(&subscriptions) != nil || subscriptions == 0 {
		http.Error(w, "Сначала подключите уведомления на устройстве", 409)
		return
	}
	o := Observation{ID: randomID(), UserID: id, StopID: input.StopID, Routes: input.Routes, Target: input.Target, Start: input.Start, End: input.End, Prepare: input.Prepare, Margin: input.Margin, Status: "active", Next: input.Start.Add(-2 * time.Minute)}
	if o.Next.Before(now) {
		o.Next = now
	}
	raw, _ := json.Marshal(o)
	if _, err := a.DB.Exec("INSERT INTO observations(id,user_id,body,status,next,end_at) VALUES(?,?,?,?,?,?)", o.ID, id, string(raw), o.Status, o.Next.Unix(), o.End.Unix()); err != nil {
		http.Error(w, "У вас уже есть активное наблюдение либо сохранение недоступно", 409)
		return
	}
	a.signal()
	writeJSON(w, o)
}
func (a *App) cancelObservation(w http.ResponseWriter, r *http.Request, id int64) {
	result, err := a.DB.Exec("UPDATE observations SET status='cancelled' WHERE id=? AND user_id=? AND status='active'", r.PathValue("id"), id)
	if err != nil {
		http.Error(w, "Не удалось отменить наблюдение", 500)
		return
	}
	n, _ := result.RowsAffected()
	if n == 0 {
		http.Error(w, "Наблюдение уже завершено или отправляется", 409)
		return
	}
	a.signal()
	writeJSON(w, map[string]bool{"ok": true})
}
func (a *App) saveObservation(o Observation) error {
	raw, _ := json.Marshal(o)
	_, err := a.DB.Exec("UPDATE observations SET body=?,status=?,next=? WHERE id=? AND status='active'", string(raw), o.Status, o.Next.Unix(), o.ID)
	return err
}
func (a *App) process(ctx context.Context, o Observation, now time.Time) {
	if !now.Before(o.End) {
		o.Status = "expired"
		o.Message = "Окно выхода закончилось"
		_ = a.saveObservation(o)
		return
	}
	b, err := a.Cache.Get(ctx, o.StopID, time.Minute)
	o.Next = now.Add(2 * time.Minute)
	if err != nil {
		o.Message = "Источник недоступен. Старый прогноз не используется для push"
		if b.NextAllowed.After(o.Next) {
			o.Next = b.NextAllowed
		}
	} else if c, ok := Choose(o, b, now); ok {
		o.Next = NextCheck(now, c.Leave)
		o.Message = fmt.Sprintf("Автобус %s: ожидаемый сигнал %s", c.Number, c.Leave.In(moscow).Format("15:04"))
		if !c.Leave.After(now) && !now.Before(o.Start) {
			// Claim before sending: after a crash an uncertain send is never repeated.
			result, e := a.DB.Exec("UPDATE observations SET status='sending' WHERE id=? AND status='active'", o.ID)
			if e != nil {
				return
			}
			n, _ := result.RowsAffected()
			if n == 0 {
				return
			}
			o.Status = "failed"
			o.Message = "Не удалось подтвердить отправку. Проверьте табло вручную"
			if a.Push != nil && a.send(ctx, o, c) {
				o.Status = "sent"
				o.Message = "Уведомление передано push-сервису"
			}
			raw, _ := json.Marshal(o)
			_, _ = a.DB.Exec("UPDATE observations SET body=?,status=? WHERE id=? AND status='sending'", string(raw), o.Status, o.ID)
			return
		}
	} else {
		o.Message = "Ждём подходящий прогноз по телеметрии"
	}
	if o.Next.After(o.End) {
		o.Next = o.End
	}
	_ = a.saveObservation(o)
}

var moscow = time.FixedZone("Europe/Moscow", 3*3600)

func (a *App) Run(ctx context.Context) {
	for {
		rows, err := a.DB.Query("SELECT body,user_id FROM observations WHERE status='active' AND next<=? ORDER BY next LIMIT 128", time.Now().Unix())
		if err == nil {
			var due []Observation
			for rows.Next() {
				var raw string
				var uid int64
				if rows.Scan(&raw, &uid) != nil {
					continue
				}
				var o Observation
				if json.Unmarshal([]byte(raw), &o) == nil {
					o.UserID = uid
					due = append(due, o)
				}
			}
			rows.Close()
			for _, o := range due {
				if ctx.Err() != nil {
					return
				}
				work, cancel := context.WithTimeout(ctx, 60*time.Second)
				a.process(work, o, time.Now())
				cancel()
			}
		}
		// No periodic wakeups when nobody is observing.
		var next *int64
		delay := 24 * time.Hour
		if a.DB.QueryRow("SELECT MIN(next) FROM observations WHERE status='active'").Scan(&next) == nil && next != nil {
			delay = time.Until(time.Unix(*next, 0))
			if delay < time.Second {
				delay = time.Second
			}
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-a.wake:
			timer.Stop()
		case <-timer.C:
		}
	}
}
