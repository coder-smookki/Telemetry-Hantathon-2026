package api

import (
	"net/http"

	"transitlab/internal/ports"
)

// maxReEvaluationTrips - наибольшее число рейсов, перечисленных в одном
// запросе переоценки.
const maxReEvaluationTrips = 1000

// ReEvaluationRequest - тело переоценки окончательных вердиктов по
// действующей политике и алгоритму (бэклог 1): даты обслуживания [From, To]
// (не больше 31 суток) или список рейсов TripIDs, пробный прогон DryRun
// (не задан - true: только отчёт без записи ревизий) и обязательная
// причина.
type ReEvaluationRequest struct {
	From    string   `json:"from,omitempty"`
	To      string   `json:"to,omitempty"`
	TripIDs []string `json:"trip_ids,omitempty"`
	DryRun  *bool    `json:"dry_run,omitempty"`
	Reason  string   `json:"reason"`
}

// checkReEvaluation проверяет тело переоценки и возвращает запрос ядра
// арендатора tenantID: причина обязательна; даты заданы вместе и образуют
// интервал не длиннее 31 суток; рейсов не больше maxReEvaluationTrips,
// повторы удалены; задан хотя бы один отбор. Отсутствующий dry_run
// означает пробный прогон.
func checkReEvaluation(req ReEvaluationRequest, tenantID string) (ports.ReEvaluationRequest, *requestError) {
	reason, rerr := cleanReason(req.Reason, true)
	if rerr != nil {
		return ports.ReEvaluationRequest{}, rerr
	}
	out := ports.ReEvaluationRequest{TenantID: tenantID, Reason: reason, DryRun: req.DryRun == nil || *req.DryRun}
	if req.From != "" || req.To != "" {
		if rerr := checkDateRange(req.From, req.To); rerr != nil {
			return ports.ReEvaluationRequest{}, rerr
		}
		out.From, out.To = req.From, req.To
	}
	if len(req.TripIDs) > maxReEvaluationTrips {
		return ports.ReEvaluationRequest{}, badRequest(CodeInvalidParameter, "trip_ids: не больше 1000 рейсов в одном запросе")
	}
	seen := map[string]bool{}
	for _, id := range req.TripIDs {
		if !validRef(id) {
			return ports.ReEvaluationRequest{}, badRequest(CodeInvalidParameter, "trip_ids: идентификатор рейса от 1 до 512 байт без служебных символов")
		}
		if !seen[id] {
			seen[id] = true
			out.TripIDs = append(out.TripIDs, id)
		}
	}
	if out.From == "" && len(out.TripIDs) == 0 {
		return ports.ReEvaluationRequest{}, badRequest(CodeInvalidParameter, "укажите даты from и to или список trip_ids")
	}
	return out, nil
}

// handleReEvaluate выполняет переоценку окончательных вердиктов арендатора
// ключа от имени инженера (ports.ReEvaluator): по умолчанию пробный прогон
// с отчётом без записи; с dry_run = false - новые окончательные ревизии у
// рейсов, решение которых меняется (ручное решение остаётся в силе, меняется
// только автоматический итог). Повтор с тем же Idempotency-Key возвращает
// первый ответ. Ошибки: неверное тело - 400 INVALID_JSON, INVALID_PARAMETER
// или REASON_REQUIRED; ядро без переоценки - 409 NOT_SUPPORTED; ключ
// идемпотентности с другим телом - 422 IDEMPOTENCY_KEY_REUSED.
func (s *server) handleReEvaluate(w http.ResponseWriter, r *http.Request) {
	k, _ := keyFrom(r.Context())
	var body ReEvaluationRequest
	if rerr := decodeBodyLimit(w, r, &body, false, maxReEvaluationBody); rerr != nil {
		writeRequestError(w, rerr)
		return
	}
	req, rerr := checkReEvaluation(body, k.TenantID)
	if rerr != nil {
		writeRequestError(w, rerr)
		return
	}
	value, rerr := idempotencyKey(r)
	if rerr != nil {
		writeRequestError(w, rerr)
		return
	}
	ev, ok := s.engine.(ports.ReEvaluator)
	if !ok {
		writeNotSupported(w, "переоценка вердиктов")
		return
	}
	s.idempotent(w, r, k, value, "reevaluate", req, func(w http.ResponseWriter) {
		res, err := ev.ReEvaluate(r.Context(), req, actor(k))
		if err != nil {
			s.opError(w, "re-evaluate", err, CodeTripNotFound)
			return
		}
		if res.Changed == nil {
			res.Changed = []ports.ReEvaluationChange{}
		}
		for i := range res.Changed {
			res.Changed[i].FromReasons = nonNil(res.Changed[i].FromReasons)
			res.Changed[i].ToReasons = nonNil(res.Changed[i].ToReasons)
		}
		writeJSON(w, http.StatusOK, res)
	})
}
