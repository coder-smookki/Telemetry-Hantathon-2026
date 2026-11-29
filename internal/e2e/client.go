// Package e2e выполняет сквозные проверки Transit Lab через HTTP API:
// доставляет поток симулятора или строки CSV заказчика в работающий сервис
// в порядке приёма, переводит рейсы в FINISHED, читает вердикты и ревизии и
// сравнивает их с эталонами (истина симулятора, воспроизведение ядра в
// порядке времени измерения, отчёт transitlab-eval). Пакет - испытательный
// стенд: бизнес-ядро от него не зависит.
package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"transitlab/internal/api"
	"transitlab/internal/domain"
	"transitlab/internal/ports"
)

// ErrNotFound возвращается методами Client, если API ответил 404.
var ErrNotFound = errors.New("e2e: not found")

// maxRetries - число повторов запроса приёма телематики после ответа 503
// INGEST_UNAVAILABLE.
const maxRetries = 5

// Повторы после ответа 429 (предел частоты запросов ключа): наибольшее
// число повторов одного запроса и наибольшая пауза между ними; пауза
// берётся из Retry-After ответа (без заголовка - 1 с).
const (
	maxRateRetries = 120
	maxRateWait    = 10 * time.Second
)

// StatusError - ответ API с неуспешным HTTP-статусом: код статуса, тело
// ответа (JSON {code, message}) и пауза Retry-After (0 - заголовка нет).
type StatusError struct {
	Status     int
	Body       string
	RetryAfter time.Duration
}

// Error возвращает статус и тело ответа.
func (e *StatusError) Error() string {
	return fmt.Sprintf("e2e: HTTP %d: %s", e.Status, e.Body)
}

// Client - клиент HTTP API Transit Lab: базовый адрес сервиса, ключ доступа
// (заголовок X-API-Key), ключ приёма телематики IngestKey (роль ingest или
// engineer; пусто - Key), ключ операций инженера EngineerKey (пересчёт;
// пусто - IngestKey, без него Key) и HTTP-клиент. Роль диспетчера не
// передаёт телематику, поэтому сценарий с приёмом и завершением рейсов
// задаёт оба ключа. Телематика ключа инженера - загрузка истории (канал
// HISTORY: не двигает live-позицию и не закрывает потерю связи), поэтому
// живой поток передаётся ключом ingest.
type Client struct {
	BaseURL     string
	Key         string
	IngestKey   string
	EngineerKey string
	HTTP        *http.Client
}

// NewClient возвращает клиент сервиса baseURL с ключом key и HTTP-клиентом
// со сроком запроса 60 с.
func NewClient(baseURL, key string) *Client {
	return &Client{BaseURL: baseURL, Key: key, HTTP: &http.Client{Timeout: 60 * time.Second}}
}

// Ingest передаёт пачку телематики body с типом содержимого contentType
// (application/json, application/x-ndjson или text/csv) источника sourceID
// и возвращает итог приёма. Ответ 503 повторяется до maxRetries раз с
// паузой Retry-After. Ошибка *StatusError - пачка отклонена API.
func (c *Client) Ingest(ctx context.Context, sourceID, contentType string, body []byte) (ports.IngestResult, error) {
	var res ports.IngestResult
	path := "/api/v1/telemetry?source_id=" + url.QueryEscape(sourceID)
	key := c.IngestKey
	if key == "" {
		key = c.Key
	}
	for attempt := 0; ; attempt++ {
		err := c.doKey(ctx, key, http.MethodPost, path, contentType, body, &res)
		var se *StatusError
		if errors.As(err, &se) && se.Status == http.StatusServiceUnavailable && attempt < maxRetries {
			select {
			case <-ctx.Done():
				return res, ctx.Err()
			case <-time.After(time.Second):
			}
			continue
		}
		return res, err
	}
}

// Advance переводит рейсы в FINISHED по плановому окончанию на момент asOf
// (нулевое значение - время сервера) и возвращает итог.
func (c *Client) Advance(ctx context.Context, asOf time.Time) (api.AdvanceResult, error) {
	body := []byte("{}")
	if !asOf.IsZero() {
		b, err := json.Marshal(api.AdvanceRequest{AsOf: &asOf})
		if err != nil {
			return api.AdvanceResult{}, err
		}
		body = b
	}
	var res api.AdvanceResult
	err := c.do(ctx, http.MethodPost, "/api/v1/lifecycle/advance", api.MediaJSON, body, &res)
	return res, err
}

// Trips возвращает сводки всех рейсов, проходя страницы списка по курсору.
func (c *Client) Trips(ctx context.Context) ([]ports.TripSummary, error) {
	var out []ports.TripSummary
	cursor := ""
	for {
		path := "/api/v1/trips?limit=1000"
		if cursor != "" {
			path += "&cursor=" + url.QueryEscape(cursor)
		}
		var page api.TripPage
		if err := c.do(ctx, http.MethodGet, path, "", nil, &page); err != nil {
			return nil, err
		}
		out = append(out, page.Items...)
		if page.NextCursor == "" {
			return out, nil
		}
		cursor = page.NextCursor
	}
}

// Trip возвращает карточку рейса tripID; ErrNotFound - у рейса нет ревизий.
func (c *Client) Trip(ctx context.Context, tripID string) (api.TripView, error) {
	var v api.TripView
	err := c.do(ctx, http.MethodGet, "/api/v1/trips/"+url.PathEscape(tripID), "", nil, &v)
	return v, err
}

// Revisions возвращает все ревизии вердикта рейса tripID по возрастанию
// номера; ErrNotFound - у рейса нет ревизий.
func (c *Client) Revisions(ctx context.Context, tripID string) ([]domain.Verdict, error) {
	var list api.RevisionList
	if err := c.do(ctx, http.MethodGet, "/api/v1/trips/"+url.PathEscape(tripID)+"/revisions", "", nil, &list); err != nil {
		return nil, err
	}
	return list.Items, nil
}

// Decide принимает ручное решение по рейсу tripID (ключ диспетчера) и
// возвращает карточку новой ревизии.
func (c *Client) Decide(ctx context.Context, tripID string, result domain.Tri, reason string) (api.TripView, error) {
	body, err := json.Marshal(api.DecisionRequest{Result: result, Reason: reason})
	if err != nil {
		return api.TripView{}, err
	}
	var v api.TripView
	err = c.do(ctx, http.MethodPost, "/api/v1/trips/"+url.PathEscape(tripID)+"/decision", api.MediaJSON, body, &v)
	return v, err
}

// RevokeDecision снимает ручное решение рейса tripID и возвращает карточку
// новой ревизии.
func (c *Client) RevokeDecision(ctx context.Context, tripID string) (api.TripView, error) {
	var v api.TripView
	err := c.do(ctx, http.MethodDelete, "/api/v1/trips/"+url.PathEscape(tripID)+"/decision", "", nil, &v)
	return v, err
}

// RecomputeTrip пересчитывает рейс tripID по сохранённой истории (ключ
// инженера, см. engineerKey).
func (c *Client) RecomputeTrip(ctx context.Context, tripID string) (api.TripRecomputeResult, error) {
	var res api.TripRecomputeResult
	err := c.doKey(ctx, c.engineerKey(), http.MethodPost, "/api/v1/trips/"+url.PathEscape(tripID)+"/recompute", "", nil, &res)
	return res, err
}

// RecomputeRange пересчитывает рейсы, окна которых пересекают [from, to],
// с причиной reason (пусто - без причины; рейсы после горизонта
// исправлений пересчитываются только с ней) ключом инженера (см.
// engineerKey). Пересчёт человеком применяет ожидающие данные (решение
// заказчика 2).
func (c *Client) RecomputeRange(ctx context.Context, from, to time.Time, reason string) (api.RangeRecomputeResult, error) {
	body, err := json.Marshal(api.RecomputeRequest{From: from, To: to, Reason: reason})
	if err != nil {
		return api.RangeRecomputeResult{}, err
	}
	var res api.RangeRecomputeResult
	err = c.doKey(ctx, c.engineerKey(), http.MethodPost, "/api/v1/recompute", api.MediaJSON, body, &res)
	return res, err
}

// Audit возвращает первую страницу журнала аудита (до 1000 записей).
func (c *Client) Audit(ctx context.Context) ([]ports.AuditRecord, error) {
	var page api.AuditPage
	err := c.do(ctx, http.MethodGet, "/api/v1/audit?limit=1000", "", nil, &page)
	return page.Items, err
}

// Summary возвращает сводку рейсов за дату date (пусто - текущая).
func (c *Client) Summary(ctx context.Context, date string) (ports.DaySummary, error) {
	var sum ports.DaySummary
	err := c.do(ctx, http.MethodGet, "/api/v1/summary?date="+url.QueryEscape(date), "", nil, &sum)
	return sum, err
}

// engineerKey возвращает ключ для операций инженера: EngineerKey, если он
// задан, иначе IngestKey, иначе Key.
func (c *Client) engineerKey() string {
	if c.EngineerKey != "" {
		return c.EngineerKey
	}
	if c.IngestKey != "" {
		return c.IngestKey
	}
	return c.Key
}

// do выполняет запрос method к path с телом body ключом Key и декодирует
// JSON-ответ в out (см. doKey).
func (c *Client) do(ctx context.Context, method, path, contentType string, body []byte, out any) error {
	return c.doKey(ctx, c.Key, method, path, contentType, body, out)
}

// doKey выполняет запрос method к path с телом body и ключом key и
// декодирует JSON-ответ в out. Ответ 429 RATE_LIMITED повторяется до
// maxRateRetries раз с паузой Retry-After (не больше maxRateWait), как
// должен вести себя любой клиент API. Ошибка ErrNotFound - ответ 404;
// *StatusError - другой неуспешный статус.
func (c *Client) doKey(ctx context.Context, key, method, path, contentType string, body []byte, out any) error {
	for attempt := 0; ; attempt++ {
		err := c.once(ctx, key, method, path, contentType, body, out)
		var se *StatusError
		if !errors.As(err, &se) || se.Status != http.StatusTooManyRequests || attempt >= maxRateRetries {
			return err
		}
		wait := min(max(se.RetryAfter, time.Second), maxRateWait)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
	}
}

// once выполняет один запрос doKey без повторов.
func (c *Client) once(ctx context.Context, key, method, path, contentType string, body []byte, out any) error {
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set(api.HeaderAPIKey, key)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return fmt.Errorf("%w: %s %s", ErrNotFound, method, path)
	case resp.StatusCode < 200 || resp.StatusCode > 299:
		se := &StatusError{Status: resp.StatusCode, Body: string(raw)}
		if sec, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && sec > 0 {
			se.RetryAfter = time.Duration(sec) * time.Second
		}
		return se
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("e2e: decode %s %s: %w (status %s)", method, path, err, strconv.Itoa(resp.StatusCode))
	}
	return nil
}
