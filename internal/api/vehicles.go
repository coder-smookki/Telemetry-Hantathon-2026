package api

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"time"

	"transitlab/internal/ports"
)

// VehicleList - live-положения ТС арендатора ключа, упорядоченные по
// device_id, и время сервера, относительно которого оценивается свежесть.
type VehicleList struct {
	Items      []ports.LivePosition `json:"items"`
	ServerTime time.Time            `json:"server_time"`
}

// AdvanceRequest - запрос перевода рейсов в FINISHED по плановому окончанию.
// AsOf - момент проверки; отсутствие - текущее время сервера; момент в
// будущем отклоняется, чтобы не завершать идущие рейсы.
type AdvanceRequest struct {
	AsOf *time.Time `json:"as_of,omitempty"`
}

// AdvanceResult - фактический момент проверки и рейсы с новой ревизией.
type AdvanceResult struct {
	AsOf    time.Time `json:"as_of"`
	Revised []string  `json:"revised"`
}

// StatusBody - ответ проверок здоровья и готовности.
type StatusBody struct {
	Status string `json:"status"`
}

// maxAdvanceBody - предельный размер тела запроса завершения рейсов в байтах.
const maxAdvanceBody = 4 << 10

// readyTimeout - срок проверки готовности Options.Ready.
const readyTimeout = 5 * time.Second

// handleVehicles отдаёт live-положения всех ТС арендатора ключа.
func (s *server) handleVehicles(w http.ResponseWriter, r *http.Request) {
	k, _ := keyFrom(r.Context())
	fleet, err := s.engine.Fleet(r.Context())
	if err != nil {
		s.engineError(w, "fleet", err)
		return
	}
	writeJSON(w, http.StatusOK, VehicleList{Items: tenantFleet(fleet, k.TenantID), ServerTime: s.opts.Now().UTC()})
}

// tenantFleet возвращает положения арендатора tenantID, упорядоченные по
// device_id; результат не равен nil.
func tenantFleet(fleet []ports.LivePosition, tenantID string) []ports.LivePosition {
	out := make([]ports.LivePosition, 0, len(fleet))
	for _, p := range fleet {
		if p.TenantID == tenantID {
			out = append(out, p)
		}
	}
	slices.SortFunc(out, func(a, b ports.LivePosition) int { return cmp.Compare(a.DeviceID, b.DeviceID) })
	return out
}

// handleLive отдаёт live-положение ТС арендатора ключа; неизвестное ТС или
// ТС другого арендатора - 404 VEHICLE_NOT_FOUND, некорректное экранирование
// идентификатора - 400 INVALID_PARAMETER.
func (s *server) handleLive(w http.ResponseWriter, r *http.Request) {
	k, _ := keyFrom(r.Context())
	id, valid := unescapedParam(r, "deviceID")
	if !valid {
		writeError(w, http.StatusBadRequest, CodeInvalidParameter, "device id is not valid percent-encoding")
		return
	}
	pos, ok, err := s.engine.Live(r.Context(), k.TenantID, id)
	if err != nil {
		s.engineError(w, "live", err)
		return
	}
	if !ok || (pos.TenantID != "" && pos.TenantID != k.TenantID) {
		writeError(w, http.StatusNotFound, CodeVehicleNotFound, "vehicle not found")
		return
	}
	writeJSON(w, http.StatusOK, pos)
}

// handleAdvance переводит рейсы в FINISHED по плановому окончанию на момент
// as_of (по умолчанию - текущее время сервера) через ports.Engine.Advance.
// Пустое тело допускается; неизвестные поля, некорректный JSON и момент в
// будущем - 400.
func (s *server) handleAdvance(w http.ResponseWriter, r *http.Request) {
	var req AdvanceRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxAdvanceBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		writeRequestError(w, bodyError(err, CodeInvalidJSON, "body must be {\"as_of\": RFC 3339 time} or empty"))
		return
	}
	now := s.opts.Now().UTC()
	asOf := now
	if req.AsOf != nil {
		if req.AsOf.After(now) {
			writeError(w, http.StatusBadRequest, CodeInvalidParameter, "as_of must not be in the future")
			return
		}
		asOf = req.AsOf.UTC()
	}
	revised, err := s.engine.Advance(r.Context(), asOf)
	if err != nil {
		s.engineError(w, "advance", err)
		return
	}
	if revised == nil {
		revised = []string{}
	}
	writeJSON(w, http.StatusOK, AdvanceResult{AsOf: asOf, Revised: revised})
}

// handleHealthz отвечает 200, пока процесс обслуживает запросы.
func (s *server) handleHealthz(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, StatusBody{Status: "ok"})
}

// handleReadyz отвечает 200, если Options.Ready не задана или вернула nil
// за readyTimeout, иначе 503 NOT_READY.
func (s *server) handleReadyz(w http.ResponseWriter, r *http.Request) {
	if s.opts.Ready != nil {
		ctx, cancel := context.WithTimeout(r.Context(), readyTimeout)
		defer cancel()
		if err := s.opts.Ready(ctx); err != nil {
			s.log.Warn("api: not ready", "error", err)
			writeError(w, http.StatusServiceUnavailable, CodeNotReady, "service is not ready")
			return
		}
	}
	writeJSON(w, http.StatusOK, StatusBody{Status: "ready"})
}
