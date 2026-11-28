package api

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"slices"
	"strings"

	"transitlab/internal/ports"
)

// ReviewPage - страница очереди разбора арендатора ключа: наблюдения, не
// назначенные рейсу или назначенные неоднозначно, в порядке приёма. Total -
// число наблюдений, удовлетворяющих фильтру; NextCursor пуст на последней
// странице.
type ReviewPage struct {
	Items      []ports.ReviewItem `json:"items"`
	Total      int                `json:"total"`
	NextCursor string             `json:"next_cursor,omitempty"`
}

// reviewCursor - позиция в очереди разбора: число уже выданных записей и
// фильтр, с которым они выданы. Очередь только пополняется в конце, поэтому
// позиция при том же фильтре устойчива.
type reviewCursor struct {
	Offset   int    `json:"o"`
	DeviceID string `json:"d,omitempty"`
	Outcome  string `json:"u,omitempty"`
}

// reviewOutcomes - допустимые значения фильтра outcome очереди разбора.
var reviewOutcomes = []string{ports.ReviewUnassigned, ports.ReviewAmbiguous}

// handleReview отдаёт страницу очереди разбора арендатора ключа. Параметры:
// device_id (только наблюдения устройства), outcome (UNASSIGNED или
// AMBIGUOUS), limit (1..MaxPageSize, больше - усекается) и cursor из
// next_cursor предыдущей страницы; курсор действует только с тем же
// фильтром. Некорректные параметры - 400 INVALID_PARAMETER, курсор - 400
// INVALID_CURSOR.
func (s *server) handleReview(w http.ResponseWriter, r *http.Request) {
	k, _ := keyFrom(r.Context())
	q := r.URL.Query()
	device := q.Get("device_id")
	if device != "" && !validID(device) {
		writeError(w, http.StatusBadRequest, CodeInvalidParameter, "device_id must be 1-128 characters of [A-Za-z0-9._:-]")
		return
	}
	outcome := strings.TrimSpace(q.Get("outcome"))
	if outcome != "" && !slices.Contains(reviewOutcomes, outcome) {
		writeError(w, http.StatusBadRequest, CodeInvalidParameter, "outcome must be one of "+strings.Join(reviewOutcomes, ", "))
		return
	}
	limit, rerr := parseLimit(q.Get("limit"), s.opts.DefaultPageSize, s.opts.MaxPageSize)
	if rerr != nil {
		writeRequestError(w, rerr)
		return
	}
	offset, rerr := decodeReviewCursor(q.Get("cursor"), device, outcome)
	if rerr != nil {
		writeRequestError(w, rerr)
		return
	}
	items, err := s.engine.Review(r.Context(), k.TenantID)
	if err != nil {
		s.engineError(w, "review", err)
		return
	}
	items = slices.DeleteFunc(slices.Clone(items), func(it ports.ReviewItem) bool {
		return it.TenantID != k.TenantID || (device != "" && it.DeviceID != device) || (outcome != "" && it.Outcome != outcome)
	})
	page := ReviewPage{Items: []ports.ReviewItem{}, Total: len(items)}
	if offset < len(items) {
		end := min(offset+limit, len(items))
		page.Items = items[offset:end]
		if end < len(items) {
			page.NextCursor = encodeReviewCursor(reviewCursor{Offset: end, DeviceID: device, Outcome: outcome})
		}
	}
	writeJSON(w, http.StatusOK, page)
}

// encodeReviewCursor кодирует позицию очереди разбора в непрозрачную строку.
func encodeReviewCursor(c reviewCursor) string {
	b, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(b)
}

// decodeReviewCursor разбирает курсор очереди разбора и возвращает позицию;
// пустая строка - начало очереди. Курсор, выданный с другим фильтром
// device или outcome, отрицательная позиция и некорректная строка - 400
// INVALID_CURSOR.
func decodeReviewCursor(raw, device, outcome string) (int, *requestError) {
	if raw == "" {
		return 0, nil
	}
	b, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return 0, badRequest(CodeInvalidCursor, "cursor is malformed")
	}
	var c reviewCursor
	if err := json.Unmarshal(b, &c); err != nil || c.Offset < 0 {
		return 0, badRequest(CodeInvalidCursor, "cursor is malformed")
	}
	if c.DeviceID != device || c.Outcome != outcome {
		return 0, badRequest(CodeInvalidCursor, "cursor was issued for another filter")
	}
	return c.Offset, nil
}
