package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"transitlab/internal/ports"
)

// ErrorBody - тело ответа об ошибке: машинный код из констант Code* и
// описание для человека без внутренних подробностей.
type ErrorBody struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// Коды ошибок API. Соответствие HTTP-статусам описано в api/openapi.yaml.
const (
	CodeUnauthenticated   = "UNAUTHENTICATED"
	CodeForbidden         = "FORBIDDEN"
	CodeSourceForbidden   = "SOURCE_FORBIDDEN"
	CodeDeviceForbidden   = "DEVICE_FORBIDDEN"
	CodeOriginForbidden   = "ORIGIN_FORBIDDEN"
	CodeRateLimited       = "RATE_LIMITED"
	CodeNotFound          = "NOT_FOUND"
	CodeTripNotFound      = "TRIP_NOT_FOUND"
	CodeTripNotEvaluated  = "TRIP_NOT_EVALUATED"
	CodeDecisionNotFound  = "DECISION_NOT_FOUND"
	CodeZoneNotFound      = "ZONE_NOT_FOUND"
	CodeVehicleNotFound   = "VEHICLE_NOT_FOUND"
	CodeMethodNotAllowed  = "METHOD_NOT_ALLOWED"
	CodeInvalidJSON       = "INVALID_JSON"
	CodeInvalidCSV        = "INVALID_CSV"
	CodeMissingColumn     = "CSV_MISSING_COLUMN"
	CodeEmptyBatch        = "EMPTY_BATCH"
	CodeMissingSource     = "MISSING_SOURCE_ID"
	CodeInvalidParameter  = "INVALID_PARAMETER"
	CodeInvalidCursor     = "INVALID_CURSOR"
	CodePayloadTooLarge   = "PAYLOAD_TOO_LARGE"
	CodeTooManyRecords    = "TOO_MANY_RECORDS"
	CodeRecordTooLarge    = "RECORD_TOO_LARGE"
	CodeUnsupportedMedia  = "UNSUPPORTED_MEDIA_TYPE"
	CodeTimeout           = "TIMEOUT"
	CodeIngestUnavailable = "INGEST_UNAVAILABLE"
	CodeStreamUnavailable = "STREAM_UNAVAILABLE"
	CodeNotSupported      = "NOT_SUPPORTED"
	CodeNotReady          = "NOT_READY"
	CodeInternal          = "INTERNAL"
)

// Коды ошибок волны 5: решение принято по устаревшей ревизии (409, тело
// RevisionConflict с current_revision), ключ Idempotency-Key повторён с
// другим телом (422), окно пересчёта закрыто для роли (403), действие
// требует причины (400), неизвестные вариант маршрута, оповещение, выход и
// предложение ТС (404).
const (
	CodeRevisionChanged      = "REVISION_CHANGED"
	CodeIdempotencyReused    = "IDEMPOTENCY_KEY_REUSED"
	CodeRecomputeWindowClose = "RECOMPUTE_WINDOW_CLOSED"
	CodeReasonRequired       = "REASON_REQUIRED"
	CodePatternNotFound      = "PATTERN_NOT_FOUND"
	CodeAlertNotFound        = "ALERT_NOT_FOUND"
	CodeBlockNotFound        = "BLOCK_NOT_FOUND"
	CodeSuggestionNotFound   = "SUGGESTION_NOT_FOUND"
)

// RevisionConflictBody - тело ответа 409 на ручное решение: код, описание и
// номер последней ревизии рейса (только с REVISION_CHANGED), чтобы клиент
// перечитал карточку и показал диспетчеру изменившийся рейс.
type RevisionConflictBody struct {
	Code            string `json:"code"`
	Message         string `json:"message"`
	CurrentRevision int    `json:"current_revision,omitempty"`
}

// requestError - ошибка разбора запроса с HTTP-статусом и кодом ответа.
type requestError struct {
	status  int
	code    string
	message string
}

// Error возвращает описание ошибки запроса.
func (e *requestError) Error() string { return e.message }

// badRequest возвращает ошибку запроса со статусом 400 и кодом code.
func badRequest(code, message string) *requestError {
	return &requestError{status: http.StatusBadRequest, code: code, message: message}
}

// writeJSON сериализует v и пишет ответ со статусом status. Если значение
// не сериализуется (например, NaN), отвечает 500 с кодом INTERNAL. Ошибка
// записи в соединение не обрабатывается: клиент уже недоступен.
func writeJSON(w http.ResponseWriter, status int, v any) {
	body, err := json.Marshal(v)
	if err != nil {
		status = http.StatusInternalServerError
		body, _ = json.Marshal(ErrorBody{Code: CodeInternal, Message: "не удалось сформировать ответ"})
	}
	h := w.Header()
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_, _ = w.Write(append(body, '\n'))
}

// writeError пишет ответ об ошибке {code, message} со статусом status.
func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, ErrorBody{Code: code, Message: message})
}

// writeRequestError пишет ответ по ошибке разбора запроса.
func writeRequestError(w http.ResponseWriter, e *requestError) {
	writeError(w, e.status, e.code, e.message)
}

// engineError отвечает на ошибку вызова ядра в операции op: истечение срока
// или отмена запроса - 503 TIMEOUT; операция, не выполняемая ядром в его
// режиме (ports.ErrNotSupported), - 409 NOT_SUPPORTED без записи ошибки в
// журнал; прочие ошибки - 500 INTERNAL с записью в журнал без передачи
// подробностей клиенту.
func (s *server) engineError(w http.ResponseWriter, op string, err error) {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		writeError(w, http.StatusServiceUnavailable, CodeTimeout, "срок обработки запроса истёк")
		return
	}
	if errors.Is(err, ports.ErrNotSupported) {
		s.log.Info("api: operation not supported in this mode", "op", op)
		writeNotSupported(w, op)
		return
	}
	s.log.Error("api: engine call failed", "op", op, "error", err)
	writeError(w, http.StatusInternalServerError, CodeInternal, "внутренняя ошибка сервера")
}

// writeNotSupported отвечает 409 NOT_SUPPORTED: операция op не выполняется
// сервером в его режиме приёма или ядро этой сборки её не поддерживает.
func writeNotSupported(w http.ResponseWriter, op string) {
	writeError(w, http.StatusConflict, CodeNotSupported, "операция «"+op+"» не выполняется сервером в этом режиме")
}

// opError отвечает на ошибку операции роли op (ручное решение, пересчёт,
// зоны, сводка, аудит, назначение ТС, переоценка, оповещения):
// ports.ErrNotFound - 404 с кодом notFound, ports.ErrNoDecision - 404
// DECISION_NOT_FOUND, ports.ErrInvalid - 400 INVALID_PARAMETER с описанием
// нарушения, ports.ErrNotEvaluated - 409 TRIP_NOT_EVALUATED,
// ports.ErrReasonRequired - 400 REASON_REQUIRED,
// ports.ErrRecomputeWindowClosed - 403 RECOMPUTE_WINDOW_CLOSED,
// ports.ErrIdempotencyConflict - 422 IDEMPOTENCY_KEY_REUSED; прочие ошибки
// - как engineError.
func (s *server) opError(w http.ResponseWriter, op string, err error, notFound string) {
	switch {
	case errors.Is(err, ports.ErrNotFound):
		writeError(w, http.StatusNotFound, notFound, "объект не найден")
	case errors.Is(err, ports.ErrNoDecision):
		writeError(w, http.StatusNotFound, CodeDecisionNotFound, "у рейса нет действующего ручного решения")
	case errors.Is(err, ports.ErrInvalid):
		writeError(w, http.StatusBadRequest, CodeInvalidParameter, strings.TrimPrefix(err.Error(), ports.ErrInvalid.Error()+": "))
	case errors.Is(err, ports.ErrNotEvaluated):
		writeError(w, http.StatusConflict, CodeTripNotEvaluated, "у рейса ещё нет рассчитанной ревизии")
	case errors.Is(err, ports.ErrReasonRequired):
		writeError(w, http.StatusBadRequest, CodeReasonRequired, "укажите причину действия")
	case errors.Is(err, ports.ErrRecomputeWindowClosed):
		writeError(w, http.StatusForbidden, CodeRecomputeWindowClose, "горизонт исправлений рейса закончился: пересчитать рейс может только инженер данных с причиной")
	case errors.Is(err, ports.ErrIdempotencyConflict):
		writeError(w, http.StatusUnprocessableEntity, CodeIdempotencyReused, "ключ Idempotency-Key уже использован для запроса с другим содержанием")
	default:
		s.engineError(w, op, err)
	}
}
