package sim

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"transitlab/internal/ports"
)

// Путь приёма телематики, путь проверки готовности и заголовок ключа
// доступа HTTP API Transit Lab (api/openapi.yaml).
const (
	TelemetryPath = "/api/v1/telemetry"
	ReadyPath     = "/readyz"
	HeaderAPIKey  = "X-API-Key"
)

// Значения настроек отправки потока по умолчанию: число точек в запросе,
// начальная и наибольшая пауза перед повтором после сбоя, срок запроса,
// срок досылки накопленных точек после последней доставки и период отчёта
// о ходе отправки.
const (
	DefaultStreamBatch   = 500
	DefaultRetryMin      = 500 * time.Millisecond
	DefaultRetryMax      = 30 * time.Second
	DefaultStreamTimeout = 15 * time.Second
	DefaultDrainTimeout  = 2 * time.Minute
	DefaultProgressEvery = 30 * time.Second
)

// maxErrorBody - предельный размер тела ответа об ошибке в сообщении, байт.
const maxErrorBody = 512

// ErrStreamRejected возвращается Stream, если API отклонил запрос без
// права повтора (ответ 4xx, кроме 408 и 429): неверный ключ, источник,
// формат или размер пачки.
var ErrStreamRejected = errors.New("sim: stream rejected by API")

// ErrStreamIncomplete возвращается Stream, если после последней доставки за
// DrainTimeout связь с API не восстановилась и часть точек не отправлена.
var ErrStreamIncomplete = errors.New("sim: stream incomplete")

// Clock - источник времени отправителя: текущий момент и ожидание с отменой
// по контексту. Тесты подставляют виртуальные часы.
type Clock interface {
	Now() time.Time
	Sleep(ctx context.Context, d time.Duration) error
}

// wallClock - системные часы.
type wallClock struct{}

// Now возвращает системное время.
func (wallClock) Now() time.Time { return time.Now() }

// Sleep ждёт d или отмены ctx.
func (wallClock) Sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// StreamConfig - настройки отправки потока доставок в HTTP API (POST
// /api/v1/telemetry, JSON-массив точек формата point-json, ключ в заголовке
// X-API-Key, source_id в параметре запроса, если задан).
//
// Темп: Speed = 1 - реальное время, Speed > 1 - ускоренное, Speed = 0 - без
// ожидания. Доставка отправляется в момент начала отправки плюс
// (received_at - received_at первой доставки) / Speed; при WallClock
// (только с Speed = 1) - когда системное время достигает её received_at.
// Время измерения точек не меняется: в ускоренном режиме это время
// сценария (стр. 40 спецификации).
//
// Сбой запроса (нет связи, таймаут, 408, 429, 5xx) переводит отправитель в
// офлайн: точки накапливаются в буфере каждого ТС с ограничениями Buffer
// (срок хранения по времени приёма сценария, записи, байты; удаляются самые
// старые, потери считаются; нулевое значение Buffer - буфер сценария по
// умолчанию, 2 ч). Повтор - через RetryMin с удвоением до
// RetryMax (не раньше Retry-After). После восстановления первой уходит
// самая новая точка каждого ТС, затем история перемешанными пачками по
// MaxBatch; новые доставки отправляются раньше остатка истории. Seed задаёт
// перемешивание. Остальные поля: срок запроса, срок досылки после последней
// доставки, HTTP-клиент, часы и отчёт о ходе отправки Progress раз в
// ProgressEvery; нулевые значения заменяются значениями по умолчанию.
type StreamConfig struct {
	BaseURL        string
	APIKey         string
	SourceID       string
	Speed          float64
	WallClock      bool
	MaxBatch       int
	Buffer         Buffer
	RetryMin       time.Duration
	RetryMax       time.Duration
	RequestTimeout time.Duration
	DrainTimeout   time.Duration
	Seed           uint64
	HTTPClient     *http.Client
	Clock          Clock
	Progress       func(StreamStats)
	ProgressEvery  time.Duration
}

// withDefaults проверяет настройки и заполняет значения по умолчанию.
func (c StreamConfig) withDefaults() (StreamConfig, error) {
	switch {
	case c.BaseURL == "":
		return c, errors.New("sim: stream base URL is empty")
	case c.Speed < 0:
		return c, errors.New("sim: stream speed must not be negative")
	case c.WallClock && c.Speed != 1:
		return c, errors.New("sim: wall-clock alignment needs speed 1")
	case c.MaxBatch < 0 || c.Buffer.MaxAgeS < 0 || c.Buffer.MaxAgeS > maxBufferAgeS || c.Buffer.MaxRecords < 0 || c.Buffer.MaxBytes < 0:
		return c, errors.New("sim: stream batch and buffer limits must be non-negative, buffer age at most 86400 s")
	}
	if c.MaxBatch == 0 {
		c.MaxBatch = DefaultStreamBatch
	}
	if c.Buffer == (Buffer{}) {
		c.Buffer = DefaultScenario().Buffer
	}
	if c.RetryMin <= 0 {
		c.RetryMin = DefaultRetryMin
	}
	if c.RetryMax < c.RetryMin {
		c.RetryMax = max(DefaultRetryMax, c.RetryMin)
	}
	if c.RequestTimeout <= 0 {
		c.RequestTimeout = DefaultStreamTimeout
	}
	if c.DrainTimeout <= 0 {
		c.DrainTimeout = DefaultDrainTimeout
	}
	if c.ProgressEvery <= 0 {
		c.ProgressEvery = DefaultProgressEvery
	}
	if c.HTTPClient == nil {
		c.HTTPClient = &http.Client{}
	}
	if c.Clock == nil {
		c.Clock = wallClock{}
	}
	return c, nil
}

// StreamStats - итог отправки. Deliveries - доставки на входе; Sent -
// точки в успешных запросах, из них Backfilled - из офлайн-буфера;
// Accepted, Duplicates, Conflicts, Rejected - суммы ответов API; Requests
// и FailedRequests - успешные и неудачные запросы; Outages - переходы в
// офлайн; Buffered - доставки, попавшие в офлайн-буфер; LostAge,
// LostRecords, LostBytes - потери буфера по причинам; Unsent - точки,
// оставшиеся в буфере в конце. Sent + потери + Unsent = Deliveries.
// LagP50S, LagP95S, LagMaxS - задержка отправки доставок без буфера
// относительно расписания темпа, с (0 при Speed = 0); ElapsedS - время
// отправки по часам отправителя; PointsPerS - Sent / ElapsedS.
type StreamStats struct {
	Deliveries     int     `json:"deliveries"`
	Requests       int     `json:"requests"`
	FailedRequests int     `json:"failed_requests"`
	Sent           int     `json:"points_sent"`
	Backfilled     int     `json:"backfilled"`
	Accepted       int     `json:"accepted"`
	Duplicates     int     `json:"duplicates"`
	Conflicts      int     `json:"conflicts"`
	Rejected       int     `json:"rejected"`
	Outages        int     `json:"outages"`
	Buffered       int     `json:"buffered"`
	LostAge        int     `json:"lost_age"`
	LostRecords    int     `json:"lost_records"`
	LostBytes      int     `json:"lost_bytes"`
	Unsent         int     `json:"unsent"`
	LagP50S        float64 `json:"lag_p50_s"`
	LagP95S        float64 `json:"lag_p95_s"`
	LagMaxS        float64 `json:"lag_max_s"`
	ElapsedS       float64 `json:"elapsed_s"`
	PointsPerS     float64 `json:"points_per_s"`
}

// Lost возвращает общее число потерь офлайн-буфера отправителя.
func (s StreamStats) Lost() int { return s.LostAge + s.LostRecords + s.LostBytes }

// streamer - состояние отправки: настройки, доставки по времени приёма,
// опорные моменты сценария и часов, офлайн-буферы по ТС, очередь истории
// после восстановления, состояние связи и счётчики.
type streamer struct {
	cfg       StreamConfig
	endpoint  string
	ds        []Delivery
	simStart  time.Time
	wallStart time.Time
	simNow    time.Time
	backlog   map[string]*offlineBuffer
	history   []emitted
	rng       *rng
	down      bool
	retryAt   time.Time
	backoff   time.Duration
	stats     StreamStats
	lags      []float64
	lastShown time.Time
}

// outgoing - точка к отправке: содержимое, время измерения и плановый
// момент отправки (нулевой - точка из офлайн-буфера).
type outgoing struct {
	point DevicePoint
	t     time.Time
	due   time.Time
}

// Stream отправляет доставки ds в API в порядке received_at с темпом и
// офлайн-буфером из cfg (StreamConfig) и возвращает итог. Ошибка
// ErrStreamRejected - API отклонил запрос без права повтора;
// ErrStreamIncomplete - часть точек не отправлена за DrainTimeout; ошибка
// контекста - отправка прервана. Итог заполнен и при ошибке.
func Stream(ctx context.Context, ds []Delivery, cfg StreamConfig) (StreamStats, error) {
	cfg, err := cfg.withDefaults()
	if err != nil {
		return StreamStats{}, err
	}
	u, err := url.Parse(strings.TrimRight(cfg.BaseURL, "/") + TelemetryPath)
	if err != nil {
		return StreamStats{}, fmt.Errorf("sim: stream URL: %w", err)
	}
	if cfg.SourceID != "" {
		u.RawQuery = url.Values{"source_id": {cfg.SourceID}}.Encode()
	}
	s := &streamer{cfg: cfg, endpoint: u.String(), backlog: map[string]*offlineBuffer{}, rng: newRNG(cfg.Seed, "stream", streamTransport)}
	s.ds = append([]Delivery(nil), ds...)
	sort.SliceStable(s.ds, func(i, j int) bool { return s.ds[i].ReceivedAt.Before(s.ds[j].ReceivedAt) })
	s.stats.Deliveries = len(s.ds)
	if len(s.ds) > 0 {
		s.simStart = s.ds[0].ReceivedAt
	}
	return s.run(ctx)
}

// due возвращает плановый момент отправки доставки d по часам отправителя.
func (s *streamer) due(d Delivery) time.Time {
	switch {
	case s.cfg.WallClock:
		return d.ReceivedAt
	case s.cfg.Speed == 0:
		return s.wallStart
	}
	return s.wallStart.Add(time.Duration(float64(d.ReceivedAt.Sub(s.simStart)) / s.cfg.Speed))
}

// run выполняет цикл отправки до исчерпания доставок и буферов, отказа
// API, истечения срока досылки или отмены контекста.
func (s *streamer) run(ctx context.Context) (StreamStats, error) {
	clock := s.cfg.Clock
	s.wallStart = clock.Now()
	s.lastShown = s.wallStart
	var live []outgoing
	var drainBy time.Time
	i := 0
	for {
		if err := ctx.Err(); err != nil {
			return s.finish(live), err
		}
		now := clock.Now()
		for i < len(s.ds) && !s.due(s.ds[i]).After(now) {
			d := s.ds[i]
			live = append(live, outgoing{point: d.Row.DevicePoint, t: d.EventTime, due: s.due(d)})
			if d.ReceivedAt.After(s.simNow) {
				s.simNow = d.ReceivedAt
			}
			i++
		}
		s.report(now)
		if i == len(s.ds) && drainBy.IsZero() {
			drainBy = now.Add(s.cfg.DrainTimeout)
		}
		if s.down && now.Before(s.retryAt) {
			s.buffer(live, true)
			live = nil
			if i == len(s.ds) && !now.Before(drainBy) {
				break
			}
			wake := s.retryAt
			if i < len(s.ds) {
				wake = minTime(wake, s.due(s.ds[i]))
			} else {
				wake = minTime(wake, drainBy)
			}
			if err := clock.Sleep(ctx, wake.Sub(now)); err != nil {
				return s.finish(nil), err
			}
			continue
		}
		var batch []outgoing
		source := ""
		switch {
		case s.down:
			s.buffer(live, true)
			live = nil
			batch, source = s.current(), "current"
			if len(batch) == 0 {
				s.down = false
				continue
			}
		case len(live) > 0:
			n := min(len(live), s.cfg.MaxBatch)
			batch, live, source = live[:n:n], live[n:], "live"
		case len(s.history) > 0:
			n := min(len(s.history), s.cfg.MaxBatch)
			for _, p := range s.history[:n] {
				batch = append(batch, outgoing{point: p.point, t: p.t})
			}
			s.history, source = s.history[n:], "history"
		default:
			if i == len(s.ds) {
				return s.finish(nil), nil
			}
			if err := clock.Sleep(ctx, s.due(s.ds[i]).Sub(now)); err != nil {
				return s.finish(nil), err
			}
			continue
		}
		retryAfter, ok, err := s.send(ctx, batch, now)
		if err != nil {
			return s.finish(append(batch, live...)), err
		}
		if !ok {
			s.buffer(batch, source == "live")
			s.buffer(live, true)
			live = nil
			s.rebufferHistory()
			s.fail(now, retryAfter)
			continue
		}
		if source == "current" {
			s.down, s.backoff = false, 0
			s.startHistory()
		}
	}
	return s.finish(live), fmt.Errorf("%w: %d points still buffered after %v", ErrStreamIncomplete, s.backlogLen(), s.cfg.DrainTimeout)
}

// fail переводит отправитель в офлайн или продлевает паузу повтора:
// первая пауза RetryMin, затем удвоение до RetryMax, не раньше retryAfter.
func (s *streamer) fail(now time.Time, retryAfter time.Duration) {
	if !s.down {
		s.down = true
		s.stats.Outages++
		s.backoff = s.cfg.RetryMin
	} else {
		s.backoff = min(2*s.backoff, s.cfg.RetryMax)
	}
	s.retryAt = now.Add(max(s.backoff, retryAfter))
}

// buffer помещает точки в офлайн-буферы их ТС; fresh - точки ещё не
// буферизовались (учитываются в Buffered).
func (s *streamer) buffer(points []outgoing, fresh bool) {
	for _, p := range points {
		b := s.backlog[p.point.VehicleID]
		if b == nil {
			b = &offlineBuffer{cfg: s.cfg.Buffer}
			s.backlog[p.point.VehicleID] = b
		}
		b.push(emitted{point: p.point, t: p.t, size: pointSize(p.point)}, s.simNow)
		if fresh {
			s.stats.Buffered++
		}
	}
}

// vehicles возвращает ТС с офлайн-буфером в порядке идентификаторов.
func (s *streamer) vehicles() []string {
	ids := make([]string, 0, len(s.backlog))
	for id := range s.backlog {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// current извлекает из офлайн-буферов самую новую точку каждого ТС с учётом
// срока хранения на текущий момент сценария.
func (s *streamer) current() []outgoing {
	var out []outgoing
	for _, id := range s.vehicles() {
		b := s.backlog[id]
		b.expire(s.simNow)
		if p, ok := b.popNewest(); ok {
			out = append(out, outgoing{point: p.point, t: p.t})
		}
	}
	return out
}

// startHistory переносит остаток офлайн-буферов в очередь истории и
// перемешивает её.
func (s *streamer) startHistory() {
	for _, id := range s.vehicles() {
		b := s.backlog[id]
		b.expire(s.simNow)
		s.history = append(s.history, b.drain()...)
	}
	for i := len(s.history) - 1; i > 0; i-- {
		j := s.rng.intn(i + 1)
		s.history[i], s.history[j] = s.history[j], s.history[i]
	}
}

// rebufferHistory возвращает неотправленную очередь истории в офлайн-буферы.
func (s *streamer) rebufferHistory() {
	hist := s.history
	s.history = nil
	for _, p := range hist {
		s.buffer([]outgoing{{point: p.point, t: p.t}}, false)
	}
}

// backlogLen возвращает число точек в офлайн-буферах и очереди истории.
func (s *streamer) backlogLen() int {
	n := len(s.history)
	for _, b := range s.backlog {
		n += len(b.items)
	}
	return n
}

// send отправляет пачку batch одним запросом. Возвращает ok = true при
// успешном ответе; ok = false и паузу Retry-After - при сбое, после
// которого запрос можно повторить; ошибку - при отказе без права повтора
// или отмене контекста.
func (s *streamer) send(ctx context.Context, batch []outgoing, now time.Time) (time.Duration, bool, error) {
	points := make([]DevicePoint, len(batch))
	for i, p := range batch {
		points[i] = p.point
	}
	body, err := json.Marshal(points)
	if err != nil {
		return 0, false, err
	}
	rctx, cancel := context.WithTimeout(ctx, s.cfg.RequestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(rctx, http.MethodPost, s.endpoint, bytes.NewReader(body))
	if err != nil {
		return 0, false, err
	}
	req.Header.Set(HeaderAPIKey, s.cfg.APIKey)
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.cfg.HTTPClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return 0, false, ctx.Err()
		}
		s.stats.FailedRequests++
		return 0, false, nil
	}
	defer resp.Body.Close()
	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	switch code := resp.StatusCode; {
	case code >= 200 && code < 300 && readErr == nil:
	case code == http.StatusRequestTimeout || code == http.StatusTooManyRequests || code >= 500 || readErr != nil:
		s.stats.FailedRequests++
		secs, _ := strconv.Atoi(resp.Header.Get("Retry-After"))
		return time.Duration(max(secs, 0)) * time.Second, false, nil
	default:
		msg := string(raw)
		if len(msg) > maxErrorBody {
			msg = msg[:maxErrorBody]
		}
		return 0, false, fmt.Errorf("%w: HTTP %d: %s", ErrStreamRejected, code, strings.TrimSpace(msg))
	}
	var res ports.IngestResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return 0, false, fmt.Errorf("%w: undecodable response: %v", ErrStreamRejected, err)
	}
	s.stats.Requests++
	s.stats.Sent += len(batch)
	s.stats.Accepted += res.Accepted
	s.stats.Duplicates += res.Duplicates
	s.stats.Conflicts += res.Conflicts
	s.stats.Rejected += res.Rejected
	for _, p := range batch {
		if p.due.IsZero() {
			s.stats.Backfilled++
		} else if s.cfg.Speed > 0 {
			s.lags = append(s.lags, now.Sub(p.due).Seconds())
		}
	}
	return 0, true, nil
}

// report вызывает Progress не чаще раза в ProgressEvery.
func (s *streamer) report(now time.Time) {
	if s.cfg.Progress == nil || now.Sub(s.lastShown) < s.cfg.ProgressEvery {
		return
	}
	s.lastShown = now
	s.cfg.Progress(s.snapshot(nil))
}

// snapshot возвращает текущий итог; live - доставки, ещё не отправленные и
// не буферизованные (входят в Unsent).
func (s *streamer) snapshot(live []outgoing) StreamStats {
	st := s.stats
	st.LostAge, st.LostRecords, st.LostBytes = 0, 0, 0
	for _, b := range s.backlog {
		st.LostAge += b.lostAge
		st.LostRecords += b.lostRecords
		st.LostBytes += b.lostBytes
	}
	st.Unsent = s.backlogLen() + len(live)
	if len(s.lags) > 0 {
		lags := append([]float64(nil), s.lags...)
		sort.Float64s(lags)
		st.LagP50S, st.LagP95S, st.LagMaxS = quantileSorted(lags, 0.5), quantileSorted(lags, 0.95), lags[len(lags)-1]
	}
	st.ElapsedS = s.cfg.Clock.Now().Sub(s.wallStart).Seconds()
	if st.ElapsedS > 0 {
		st.PointsPerS = float64(st.Sent) / st.ElapsedS
	}
	return st
}

// finish возвращает итог отправки с остатком live.
func (s *streamer) finish(live []outgoing) StreamStats { return s.snapshot(live) }

// quantileSorted возвращает квантиль q упорядоченных значений с линейной
// интерполяцией.
func quantileSorted(sorted []float64, q float64) float64 {
	pos := q * float64(len(sorted)-1)
	lo := int(pos)
	hi := min(lo+1, len(sorted)-1)
	return sorted[lo] + (pos-float64(lo))*(sorted[hi]-sorted[lo])
}

// minTime возвращает более ранний момент.
func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

// WaitReady опрашивает GET /readyz сервиса baseURL раз в секунду по часам
// clock (nil - системные), пока сервис не ответит 200 или не истечёт
// timeout. Ошибка - сервис не готов в срок или контекст отменён.
func WaitReady(ctx context.Context, baseURL string, client *http.Client, clock Clock, timeout time.Duration) error {
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Second}
	}
	if clock == nil {
		clock = wallClock{}
	}
	deadline := clock.Now().Add(timeout)
	endpoint := strings.TrimRight(baseURL, "/") + ReadyPath
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return err
		}
		if resp, err := client.Do(req); err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return nil
			}
		}
		if !clock.Now().Before(deadline) {
			return fmt.Errorf("sim: %s not ready within %v", endpoint, timeout)
		}
		if err := clock.Sleep(ctx, time.Second); err != nil {
			return err
		}
	}
}
