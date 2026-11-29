package api

import (
	"cmp"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"transitlab/internal/domain"
	"transitlab/internal/ports"
)

// TripPage - страница списка рейсов, упорядоченного по плановому началу и
// идентификатору. NextCursor пуст, если следующей страницы нет.
type TripPage struct {
	Items      []ports.TripSummary `json:"items"`
	NextCursor string              `json:"next_cursor,omitempty"`
}

// TripView - карточка рейса по последней ревизии вердикта (спецификация
// 4.3, стр. 107): ТС рейса, жизненный цикл, статус и итог, номер ревизии и
// предыдущая ревизия, время расчёта, номер и водяной знак входных данных,
// полнота, коды причин, время последнего наблюдения по времени измерения и
// по времени приёма. Verdict - полная ревизия с критериями, остановками,
// нарушениями и доказательными событиями (разрывы наблюдений, критические
// стоянки, события качества ГЛОНАСС/GPS). Неизвестные моменты времени передаются
// как null, а не как нулевая дата.
//
// Поля волны 5 (отсутствуют, пока ядро их не заполняет): ServiceDate -
// дата обслуживания, Timezone - пояс плана (IANA) для показа времени рейса
// в местном времени маршрута, BlockID - выход наряда, Bucket - корзина
// сводки, Pending - данные после окна автоматического пересчёта, ждущие
// человека (живое состояние сводки рейса, иначе состояние ревизии),
// NeedsDecision - нужно повторное решение при действующем ручном решении,
// Window - окна пересчёта рейса.
type TripView struct {
	TripID         string               `json:"trip_id"`
	PatternID      string               `json:"pattern_id"`
	VehicleID      string               `json:"vehicle_id"`
	Lifecycle      domain.Lifecycle     `json:"lifecycle"`
	Status         domain.VerdictStatus `json:"status"`
	Result         domain.Tri           `json:"result"`
	Revision       int                  `json:"revision"`
	Supersedes     *int                 `json:"supersedes"`
	ChangeReason   string               `json:"change_reason,omitempty"`
	EvaluatedAt    *time.Time           `json:"evaluated_at"`
	InputRevision  int64                `json:"input_revision"`
	InputWatermark *time.Time           `json:"input_watermark"`
	Coverage       domain.Coverage      `json:"coverage"`
	ReasonCodes    []string             `json:"reason_codes"`
	LastEventTime  *time.Time           `json:"last_event_time"`
	LastReceivedAt *time.Time           `json:"last_received_at"`
	Verdict        domain.Verdict       `json:"verdict"`

	ServiceDate   string                 `json:"service_date,omitempty"`
	Timezone      string                 `json:"timezone,omitempty"`
	BlockID       string                 `json:"block_id,omitempty"`
	Bucket        ports.SummaryBucket    `json:"bucket,omitempty"`
	Pending       domain.PendingData     `json:"pending,omitzero"`
	NeedsDecision domain.NeedsDecision   `json:"needs_decision,omitzero"`
	Window        domain.RecomputeWindow `json:"recompute_window,omitzero"`
}

// RevisionList - все ревизии вердикта рейса по возрастанию номера.
type RevisionList struct {
	TripID string           `json:"trip_id"`
	Items  []domain.Verdict `json:"items"`
}

// tripCursor - позиция в списке рейсов: последний выданный рейс по ключу
// сортировки (плановое начало, идентификатор).
type tripCursor struct {
	PlannedStart time.Time `json:"s"`
	TripID       string    `json:"i"`
}

// tripFilter - условия отбора рейсов; пустое множество не ограничивает.
type tripFilter struct {
	lifecycle map[string]bool
	result    map[string]bool
	status    map[string]bool
	reason    map[string]bool
}

// Допустимые значения фильтров списка рейсов.
var (
	lifecycleValues = []string{string(domain.LifecycleScheduled), string(domain.LifecycleInProgress), string(domain.LifecycleFinished)}
	resultValues    = []string{string(domain.TriPass), string(domain.TriFail), string(domain.TriUnknown)}
	statusValues    = []string{string(domain.StatusProvisional), string(domain.StatusFinal)}
)

// handleTrips отдаёт страницу сводок рейсов арендатора ключа. Параметры:
// lifecycle, result, status (значения через запятую или повтором
// параметра), reason_code (рейс содержит хотя бы один из кодов), limit
// (1..MaxPageSize, больше - усекается) и cursor из next_cursor предыдущей
// страницы. Некорректные параметры - 400 INVALID_PARAMETER, курсор - 400
// INVALID_CURSOR.
func (s *server) handleTrips(w http.ResponseWriter, r *http.Request) {
	k, _ := keyFrom(r.Context())
	q := r.URL.Query()
	f, rerr := parseTripFilter(q)
	if rerr != nil {
		writeRequestError(w, rerr)
		return
	}
	limit, rerr := parseLimit(q.Get("limit"), s.opts.DefaultPageSize, s.opts.MaxPageSize)
	if rerr != nil {
		writeRequestError(w, rerr)
		return
	}
	after, rerr := decodeTripCursor(q.Get("cursor"))
	if rerr != nil {
		writeRequestError(w, rerr)
		return
	}
	trips, err := s.engine.Trips(r.Context())
	if err != nil {
		s.engineError(w, "trips", err)
		return
	}
	writeJSON(w, http.StatusOK, paginateTrips(tenantTrips(trips, k.TenantID), f, after, limit))
}

// tenantTrips возвращает копии сводок рейсов арендатора tenantID в исходном
// порядке; сводка без арендатора не принадлежит никому и не передаётся.
// Результат не равен nil.
func tenantTrips(trips []ports.TripSummary, tenantID string) []ports.TripSummary {
	out := make([]ports.TripSummary, 0, len(trips))
	for _, t := range trips {
		if t.TenantID != "" && t.TenantID == tenantID {
			out = append(out, t)
		}
	}
	return out
}

// paginateTrips отбирает рейсы по фильтру f, сортирует по (плановое начало,
// идентификатор) и возвращает не более limit рейсов строго после after.
func paginateTrips(trips []ports.TripSummary, f tripFilter, after *tripCursor, limit int) TripPage {
	items := make([]ports.TripSummary, 0, len(trips))
	for _, t := range trips {
		if f.match(t) {
			items = append(items, t)
		}
	}
	slices.SortFunc(items, compareTrips)
	start := 0
	if after != nil {
		key := ports.TripSummary{TripID: after.TripID, PlannedStart: after.PlannedStart}
		start, _ = slices.BinarySearchFunc(items, key, compareTrips)
		if start < len(items) && compareTrips(items[start], key) == 0 {
			start++
		}
	}
	end := min(start+limit, len(items))
	page := TripPage{Items: slices.Clone(items[start:end])}
	for i := range page.Items {
		if page.Items[i].ReasonCodes == nil {
			page.Items[i].ReasonCodes = []string{}
		}
	}
	if end < len(items) {
		page.NextCursor = encodeTripCursor(items[end-1])
	}
	return page
}

// compareTrips упорядочивает рейсы по плановому началу, затем по
// идентификатору.
func compareTrips(a, b ports.TripSummary) int {
	if c := a.PlannedStart.Compare(b.PlannedStart); c != 0 {
		return c
	}
	return cmp.Compare(a.TripID, b.TripID)
}

// match сообщает, удовлетворяет ли рейс t всем условиям фильтра.
func (f tripFilter) match(t ports.TripSummary) bool {
	if len(f.lifecycle) > 0 && !f.lifecycle[string(t.Lifecycle)] {
		return false
	}
	if len(f.result) > 0 && !f.result[string(t.Result)] {
		return false
	}
	if len(f.status) > 0 && !f.status[string(t.Status)] {
		return false
	}
	if len(f.reason) > 0 && !slices.ContainsFunc(t.ReasonCodes, func(c string) bool { return f.reason[c] }) {
		return false
	}
	return true
}

// parseTripFilter разбирает фильтры списка рейсов из параметров q.
func parseTripFilter(q url.Values) (tripFilter, *requestError) {
	var f tripFilter
	var rerr *requestError
	if f.lifecycle, rerr = parseEnumSet(q, "lifecycle", lifecycleValues); rerr != nil {
		return f, rerr
	}
	if f.result, rerr = parseEnumSet(q, "result", resultValues); rerr != nil {
		return f, rerr
	}
	if f.status, rerr = parseEnumSet(q, "status", statusValues); rerr != nil {
		return f, rerr
	}
	if f.reason, rerr = parseEnumSet(q, "reason_code", nil); rerr != nil {
		return f, rerr
	}
	return f, nil
}

// parseEnumSet собирает значения параметра name (через запятую или
// повтором) в множество. Если allowed не nil, каждое значение должно
// входить в allowed; иначе значение должно быть допустимым идентификатором.
func parseEnumSet(q url.Values, name string, allowed []string) (map[string]bool, *requestError) {
	var set map[string]bool
	for _, raw := range q[name] {
		for _, v := range strings.Split(raw, ",") {
			v = strings.TrimSpace(v)
			if v == "" {
				continue
			}
			ok := validID(v)
			if allowed != nil {
				ok = slices.Contains(allowed, v)
			}
			if !ok {
				msg := fmt.Sprintf("%s: недопустимое значение %q", name, v)
				if allowed != nil {
					msg += "; допустимы: " + strings.Join(allowed, ", ")
				}
				return nil, badRequest(CodeInvalidParameter, msg)
			}
			if set == nil {
				set = map[string]bool{}
			}
			set[v] = true
		}
	}
	return set, nil
}

// parseLimit разбирает размер страницы: пусто - def, целое меньше 1 или не
// число - 400 INVALID_PARAMETER, больше maxLimit - усекается до maxLimit.
func parseLimit(raw string, def, maxLimit int) (int, *requestError) {
	if raw == "" {
		return def, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 {
		return 0, badRequest(CodeInvalidParameter, "limit: целое число больше 0")
	}
	return min(n, maxLimit), nil
}

// encodeTripCursor кодирует позицию после рейса t в непрозрачную строку.
func encodeTripCursor(t ports.TripSummary) string {
	b, _ := json.Marshal(tripCursor{PlannedStart: t.PlannedStart.UTC(), TripID: t.TripID})
	return base64.RawURLEncoding.EncodeToString(b)
}

// decodeTripCursor разбирает курсор списка рейсов; пустая строка - начало
// списка. Некорректный курсор - 400 INVALID_CURSOR.
func decodeTripCursor(raw string) (*tripCursor, *requestError) {
	if raw == "" {
		return nil, nil
	}
	b, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return nil, badRequest(CodeInvalidCursor, "курсор повреждён")
	}
	var c tripCursor
	if err := json.Unmarshal(b, &c); err != nil || c.TripID == "" {
		return nil, badRequest(CodeInvalidCursor, "курсор повреждён")
	}
	return &c, nil
}

// unescapedParam возвращает параметр пути name после декодирования
// процентных последовательностей: маршрутизатор сопоставляет экранированный
// путь, поэтому идентификатор со знаком "/" передаётся как %2F. Второе
// значение false, если последовательность некорректна.
func unescapedParam(r *http.Request, name string) (string, bool) {
	v, err := url.PathUnescape(chi.URLParam(r, name))
	return v, err == nil
}

// handleTrip отдаёт карточку рейса по последней ревизии вердикта с живым
// состоянием сводки рейса (дата обслуживания, пояс плана, выход, корзина,
// ожидающие данные, окна пересчёта); рейс без ревизий или рейс другого
// арендатора - 404 TRIP_NOT_FOUND (существование чужого рейса не
// раскрывается), некорректное экранирование идентификатора - 400
// INVALID_PARAMETER.
func (s *server) handleTrip(w http.ResponseWriter, r *http.Request) {
	k, _ := keyFrom(r.Context())
	id, valid := tripParam(w, r)
	if !valid {
		return
	}
	v, ok, err := s.engine.Trip(r.Context(), id)
	if err != nil {
		s.engineError(w, "trip", err)
		return
	}
	if !ok || v.TenantID == "" || v.TenantID != k.TenantID {
		writeError(w, http.StatusNotFound, CodeTripNotFound, "рейс не найден")
		return
	}
	view := newTripView(v)
	trips, err := s.engine.Trips(r.Context())
	if err != nil {
		s.engineError(w, "trips", err)
		return
	}
	for _, t := range tenantTrips(trips, k.TenantID) {
		if t.TripID == id {
			view = view.withSummary(t)
			break
		}
	}
	writeJSON(w, http.StatusOK, view)
}

// withSummary дополняет карточку живым состоянием сводки рейса t: пояс
// плана, выход и окна пересчёта берутся из сводки; дата обслуживания и
// корзина - из сводки, а без них остаются по ревизии; ожидающие данные -
// из сводки, а если там их нет, остаются из ревизии (состояние на момент
// записи).
func (tv TripView) withSummary(t ports.TripSummary) TripView {
	tv.ServiceDate = cmp.Or(t.ServiceDate, tv.ServiceDate)
	tv.Timezone = cmp.Or(t.Timezone, tv.Timezone)
	tv.BlockID = cmp.Or(t.BlockID, tv.BlockID)
	tv.Bucket = cmp.Or(t.Bucket, tv.Bucket)
	if !t.Window.AutoUntil.IsZero() || !t.Window.HorizonUntil.IsZero() {
		tv.Window = t.Window
	}
	if t.Pending.Count > 0 {
		tv.Pending = t.Pending
	}
	return tv
}

// handleRevisions отдаёт все ревизии вердикта рейса по возрастанию номера;
// передаются только ревизии арендатора ключа. Рейс без таких ревизий - 404
// TRIP_NOT_FOUND, некорректное экранирование идентификатора - 400
// INVALID_PARAMETER.
func (s *server) handleRevisions(w http.ResponseWriter, r *http.Request) {
	k, _ := keyFrom(r.Context())
	id, valid := tripParam(w, r)
	if !valid {
		return
	}
	items, err := s.engine.Revisions(r.Context(), id)
	if err != nil {
		s.engineError(w, "revisions", err)
		return
	}
	items = slices.DeleteFunc(slices.Clone(items), func(v domain.Verdict) bool {
		return v.TenantID == "" || v.TenantID != k.TenantID
	})
	if len(items) == 0 {
		writeError(w, http.StatusNotFound, CodeTripNotFound, "рейс не найден")
		return
	}
	slices.SortStableFunc(items, func(a, b domain.Verdict) int { return cmp.Compare(a.Revision, b.Revision) })
	writeJSON(w, http.StatusOK, RevisionList{TripID: id, Items: items})
}

// newTripView строит карточку рейса по ревизии вердикта v: поля волны 5,
// которые есть в ревизии (дата обслуживания, ожидающие данные на момент
// записи, повторное решение), переносятся из неё, корзина считается по
// ревизии (bucketOf).
func newTripView(v domain.Verdict) TripView {
	reasons := v.ReasonCodes
	if reasons == nil {
		reasons = []string{}
	}
	return TripView{
		TripID:         v.TripID,
		PatternID:      v.PatternID,
		VehicleID:      v.VehicleID,
		Lifecycle:      v.Lifecycle,
		Status:         v.Status,
		Result:         v.Result,
		Revision:       v.Revision,
		Supersedes:     v.Supersedes,
		ChangeReason:   v.ChangeReason,
		EvaluatedAt:    optTime(v.EvaluatedAt),
		InputRevision:  v.InputRevision,
		InputWatermark: optTime(v.InputWatermark),
		Coverage:       v.Coverage,
		ReasonCodes:    reasons,
		LastEventTime:  optTime(v.Coverage.LastEventTime),
		LastReceivedAt: optTime(v.Coverage.LastReceivedAt),
		Verdict:        v,
		ServiceDate:    v.ServiceDate,
		Bucket:         ports.BucketOf(v),
		Pending:        v.Pending,
		NeedsDecision:  v.NeedsDecision,
	}
}

// optTime возвращает указатель на t в UTC или nil для нулевого момента.
func optTime(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	u := t.UTC()
	return &u
}
