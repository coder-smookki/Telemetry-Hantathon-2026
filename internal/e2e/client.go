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

// StatusError - ответ API с неуспешным HTTP-статусом: код статуса и тело
// ответа (JSON {code, message}).
type StatusError struct {
	Status int
	Body   string
}

// Error возвращает статус и тело ответа.
func (e *StatusError) Error() string {
	return fmt.Sprintf("e2e: HTTP %d: %s", e.Status, e.Body)
}

// Client - клиент HTTP API Transit Lab: базовый адрес сервиса, ключ доступа
// (заголовок X-API-Key) и HTTP-клиент.
type Client struct {
	BaseURL string
	Key     string
	HTTP    *http.Client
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
	for attempt := 0; ; attempt++ {
		err := c.do(ctx, http.MethodPost, path, contentType, body, &res)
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

// do выполняет запрос method к path с телом body и декодирует JSON-ответ в
// out. Ошибка ErrNotFound - ответ 404; *StatusError - другой неуспешный
// статус.
func (c *Client) do(ctx context.Context, method, path, contentType string, body []byte, out any) error {
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set(api.HeaderAPIKey, c.Key)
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
		return &StatusError{Status: resp.StatusCode, Body: string(raw)}
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("e2e: decode %s %s: %w (status %s)", method, path, err, strconv.Itoa(resp.StatusCode))
	}
	return nil
}
