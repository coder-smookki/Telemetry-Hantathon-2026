package api

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/ports"
)

// maxOperationBody - предельный размер тела запросов ручного решения,
// пересчёта и зоны помех в байтах.
const maxOperationBody = 8 << 10

// DecisionRequest - тело ручного решения диспетчера: итог PASS («ручной
// зачёт») или FAIL («ручной незачёт») и обязательная причина.
type DecisionRequest struct {
	Result domain.Tri `json:"result"`
	Reason string     `json:"reason"`
}

// TripRecomputeResult - итог пересчёта рейса по запросу инженера: создана
// ли новая ревизия и карточка рейса по последней ревизии (null - у рейса
// нет ревизий).
type TripRecomputeResult struct {
	TripID  string    `json:"trip_id"`
	Revised bool      `json:"revised"`
	Trip    *TripView `json:"trip"`
}

// RecomputeRequest - интервал пересчёта рейсов по сохранённой истории.
type RecomputeRequest struct {
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
}

// RangeRecomputeResult - итог пересчёта интервала: рейсы, окна которых
// пересекают интервал, и рейсы с новой ревизией.
type RangeRecomputeResult struct {
	From    time.Time `json:"from"`
	To      time.Time `json:"to"`
	Trips   []string  `json:"trips"`
	Revised []string  `json:"revised"`
}

// ZoneRequest - зона помех ГЛОНАСС/GPS, заданная диспетчером: вид
// (interference - помехи, group_spoof - подтверждённое предложение
// групповой подмены; пусто - помехи), центр, радиус в метрах, интервал
// действия и причина (текст диспетчера).
type ZoneRequest struct {
	Kind    string        `json:"kind,omitempty"`
	Center  domain.LatLon `json:"center"`
	RadiusM float64       `json:"radius_m"`
	From    time.Time     `json:"from"`
	To      time.Time     `json:"to"`
	Reason  string        `json:"reason"`
}

// ZoneList - действующие зоны помех арендатора ключа и предложенные ядром
// зоны групповой подмены, которые ждут подтверждения диспетчером.
type ZoneList struct {
	Items       []domain.InterferenceZone `json:"items"`
	Suggestions []ports.ZoneSuggestion    `json:"suggestions"`
}

// ZoneChange - зона после добавления или снятия и рейсы с новой ревизией.
type ZoneChange struct {
	Zone    domain.InterferenceZone `json:"zone"`
	Revised []string                `json:"revised"`
}

// AuditPage - страница журнала аудита арендатора ключа по возрастанию
// номера записи (order=desc - по убыванию, от новых записей); NextCursor
// пуст на последней странице.
type AuditPage struct {
	Items      []ports.AuditRecord `json:"items"`
	NextCursor string              `json:"next_cursor,omitempty"`
}

// KeyInfo - сведения о ключе запроса: основное имя роли, арендатор,
// закреплённый источник, имя для журнала аудита и разрешённые действия.
type KeyInfo struct {
	Role        Role     `json:"role"`
	TenantID    string   `json:"tenant_id"`
	SourceID    string   `json:"source_id,omitempty"`
	Name        string   `json:"name"`
	Permissions []string `json:"permissions"`
}

// auditCursor - позиция в журнале аудита: номер последней выданной записи
// и фильтр, с которым она выдана.
type auditCursor struct {
	Seq    int64  `json:"s"`
	Action string `json:"a,omitempty"`
	TripID string `json:"t,omitempty"`
	From   string `json:"f,omitempty"`
	To     string `json:"u,omitempty"`
	Order  string `json:"o,omitempty"`
}

// auditActions - допустимые значения фильтра action журнала аудита.
var auditActions = []string{
	ports.AuditDecisionSet, ports.AuditDecisionRevoke, ports.AuditZoneAdd, ports.AuditZoneRemove,
	ports.AuditRecomputeTrip, ports.AuditRecomputeRange, ports.AuditHistoryReload, ports.AuditAccessDenied,
}

// decodeBody разбирает JSON-тело запроса в v: не больше maxOperationBody
// байт, без неизвестных полей и без данных после объекта. Пустое тело
// допустимо, если allowEmpty.
func decodeBody(w http.ResponseWriter, r *http.Request, v any, allowEmpty bool) *requestError {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxOperationBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		if errors.Is(err, io.EOF) && allowEmpty {
			return nil
		}
		return bodyError(err, CodeInvalidJSON, "body is not a valid JSON object of the documented schema")
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return badRequest(CodeInvalidJSON, "unexpected data after the JSON object")
	}
	return nil
}

// tripParam возвращает идентификатор рейса из пути; при некорректном
// экранировании отвечает 400 и возвращает false.
func tripParam(w http.ResponseWriter, r *http.Request) (string, bool) {
	id, valid := unescapedParam(r, "tripID")
	if !valid {
		writeError(w, http.StatusBadRequest, CodeInvalidParameter, "trip id is not valid percent-encoding")
	}
	return id, valid
}

// handleDecide принимает ручное решение диспетчера по рейсу арендатора
// ключа и отвечает карточкой рейса по новой ревизии. Решение действует при
// последующих автоматических пересчётах до DELETE. Ошибки: итог не PASS и
// не FAIL или пустая причина - 400 INVALID_PARAMETER; рейс не найден у
// арендатора - 404 TRIP_NOT_FOUND; у рейса ещё нет ревизии - 409
// TRIP_NOT_EVALUATED.
func (s *server) handleDecide(w http.ResponseWriter, r *http.Request) {
	k, _ := keyFrom(r.Context())
	id, ok := tripParam(w, r)
	if !ok {
		return
	}
	var req DecisionRequest
	if rerr := decodeBody(w, r, &req, false); rerr != nil {
		writeRequestError(w, rerr)
		return
	}
	if req.Result != domain.TriPass && req.Result != domain.TriFail {
		writeError(w, http.StatusBadRequest, CodeInvalidParameter, "result must be PASS or FAIL")
		return
	}
	if strings.TrimSpace(req.Reason) == "" {
		writeError(w, http.StatusBadRequest, CodeInvalidParameter, "reason is required")
		return
	}
	v, err := s.engine.Decide(r.Context(), domain.ManualDecision{TripID: id, TenantID: k.TenantID, Result: req.Result, Reason: req.Reason}, actor(k))
	if err != nil {
		s.opError(w, "decision", err, CodeTripNotFound)
		return
	}
	writeJSON(w, http.StatusOK, newTripView(v))
}

// handleRevoke снимает ручное решение рейса и отвечает карточкой рейса по
// новой ревизии с автоматическим итогом. Рейс не найден - 404
// TRIP_NOT_FOUND, ручного решения нет - 404 DECISION_NOT_FOUND.
func (s *server) handleRevoke(w http.ResponseWriter, r *http.Request) {
	k, _ := keyFrom(r.Context())
	id, ok := tripParam(w, r)
	if !ok {
		return
	}
	v, err := s.engine.RevokeDecision(r.Context(), k.TenantID, id, actor(k))
	if err != nil {
		s.opError(w, "revoke decision", err, CodeTripNotFound)
		return
	}
	writeJSON(w, http.StatusOK, newTripView(v))
}

// handleRecomputeTrip пересчитывает рейс арендатора ключа по сохранённой
// истории. Рейс не найден - 404 TRIP_NOT_FOUND.
func (s *server) handleRecomputeTrip(w http.ResponseWriter, r *http.Request) {
	k, _ := keyFrom(r.Context())
	id, ok := tripParam(w, r)
	if !ok {
		return
	}
	v, revised, err := s.engine.RecomputeTrip(r.Context(), k.TenantID, id, actor(k))
	if err != nil {
		s.opError(w, "recompute trip", err, CodeTripNotFound)
		return
	}
	res := TripRecomputeResult{TripID: id, Revised: revised}
	if v.Revision > 0 {
		view := newTripView(v)
		res.Trip = &view
	}
	writeJSON(w, http.StatusOK, res)
}

// handleRecomputeRange пересчитывает рейсы арендатора ключа, окна которых
// пересекают интервал {from, to}. Нет границ, from не раньше to или
// интервал длиннее 31 суток - 400 INVALID_PARAMETER.
func (s *server) handleRecomputeRange(w http.ResponseWriter, r *http.Request) {
	k, _ := keyFrom(r.Context())
	var req RecomputeRequest
	if rerr := decodeBody(w, r, &req, false); rerr != nil {
		writeRequestError(w, rerr)
		return
	}
	res, err := s.engine.RecomputeRange(r.Context(), k.TenantID, req.From, req.To, actor(k))
	if err != nil {
		s.opError(w, "recompute range", err, CodeNotFound)
		return
	}
	writeJSON(w, http.StatusOK, RangeRecomputeResult{From: req.From.UTC(), To: req.To.UTC(), Trips: nonNil(res.Trips), Revised: nonNil(res.Revised)})
}

// handleSummary отдаёт сводку рейсов арендатора ключа за дату date
// (YYYY-MM-DD; пусто - текущая дата в часовом поясе плана). Неверная дата
// - 400 INVALID_PARAMETER.
func (s *server) handleSummary(w http.ResponseWriter, r *http.Request) {
	k, _ := keyFrom(r.Context())
	date := strings.TrimSpace(r.URL.Query().Get("date"))
	if date != "" {
		if _, err := time.Parse(time.DateOnly, date); err != nil {
			writeError(w, http.StatusBadRequest, CodeInvalidParameter, "date must be YYYY-MM-DD")
			return
		}
	}
	sum, err := s.engine.Summary(r.Context(), k.TenantID, date)
	if err != nil {
		s.opError(w, "summary", err, CodeNotFound)
		return
	}
	if sum.Routes == nil {
		sum.Routes = []ports.RouteSummary{}
	}
	writeJSON(w, http.StatusOK, sum)
}

// handleZones отдаёт действующие зоны помех арендатора ключа и
// предложенные ядром зоны групповой подмены.
func (s *server) handleZones(w http.ResponseWriter, r *http.Request) {
	k, _ := keyFrom(r.Context())
	zones, err := s.engine.Zones(r.Context(), k.TenantID)
	if err != nil {
		s.engineError(w, "zones", err)
		return
	}
	sugg, err := s.engine.ZoneSuggestions(r.Context(), k.TenantID)
	if err != nil {
		s.engineError(w, "zone suggestions", err)
		return
	}
	list := ZoneList{Items: []domain.InterferenceZone{}, Suggestions: []ports.ZoneSuggestion{}}
	for _, z := range zones {
		if z.TenantID == k.TenantID {
			list.Items = append(list.Items, z)
		}
	}
	for _, g := range sugg {
		if g.Zone.TenantID == "" || g.Zone.TenantID == k.TenantID {
			list.Suggestions = append(list.Suggestions, g)
		}
	}
	writeJSON(w, http.StatusOK, list)
}

// handleAddZone сохраняет зону помех арендатора ключа и отвечает 201 с
// зоной и рейсами, получившими новую ревизию. Неверные вид, центр, радиус,
// интервал или пустая причина - 400 INVALID_PARAMETER. Повтор того же
// запроса тем же ключом возвращает уже сохранённую зону (201, рейсов нет).
func (s *server) handleAddZone(w http.ResponseWriter, r *http.Request) {
	k, _ := keyFrom(r.Context())
	var req ZoneRequest
	if rerr := decodeBody(w, r, &req, false); rerr != nil {
		writeRequestError(w, rerr)
		return
	}
	z := domain.InterferenceZone{TenantID: k.TenantID, Kind: req.Kind, Center: req.Center, RadiusM: req.RadiusM, From: req.From, To: req.To, Reason: req.Reason}
	saved, revised, err := s.engine.AddZone(r.Context(), z, actor(k))
	if err != nil {
		s.opError(w, "add zone", err, CodeZoneNotFound)
		return
	}
	writeJSON(w, http.StatusCreated, ZoneChange{Zone: saved, Revised: nonNil(revised)})
}

// handleRemoveZone снимает зону помех арендатора ключа и отвечает зоной и
// рейсами с новой ревизией. Действующей зоны нет - 404 ZONE_NOT_FOUND.
func (s *server) handleRemoveZone(w http.ResponseWriter, r *http.Request) {
	k, _ := keyFrom(r.Context())
	id, valid := unescapedParam(r, "zoneID")
	if !valid || !validID(id) {
		writeError(w, http.StatusBadRequest, CodeInvalidParameter, "zone id must be 1-128 characters of [A-Za-z0-9._:-]")
		return
	}
	z, revised, err := s.engine.RemoveZone(r.Context(), k.TenantID, id, actor(k))
	if err != nil {
		s.opError(w, "remove zone", err, CodeZoneNotFound)
		return
	}
	writeJSON(w, http.StatusOK, ZoneChange{Zone: z, Revised: nonNil(revised)})
}

// handleAudit отдаёт страницу журнала аудита арендатора ключа. Параметры:
// from, to (RFC 3339), action, trip_id, order (asc - от старых записей,
// по умолчанию; desc - от новых: первая страница - последние записи
// журнала), limit (1..MaxPageSize) и cursor из next_cursor предыдущей
// страницы (действует только с тем же фильтром и порядком). Некорректные
// параметры - 400 INVALID_PARAMETER, курсор - 400 INVALID_CURSOR.
func (s *server) handleAudit(w http.ResponseWriter, r *http.Request) {
	k, _ := keyFrom(r.Context())
	q := r.URL.Query()
	var aq ports.AuditQuery
	for _, p := range []struct {
		name string
		dst  *time.Time
	}{{"from", &aq.From}, {"to", &aq.To}} {
		if raw := q.Get(p.name); raw != "" {
			t, err := time.Parse(time.RFC3339Nano, raw)
			if err != nil {
				writeError(w, http.StatusBadRequest, CodeInvalidParameter, p.name+" must be an RFC 3339 time")
				return
			}
			*p.dst = t.UTC()
		}
	}
	aq.Action = strings.TrimSpace(q.Get("action"))
	if aq.Action != "" && !containsString(auditActions, aq.Action) {
		writeError(w, http.StatusBadRequest, CodeInvalidParameter, "action must be one of "+strings.Join(auditActions, ", "))
		return
	}
	aq.TripID = q.Get("trip_id")
	if len(aq.TripID) > 512 {
		writeError(w, http.StatusBadRequest, CodeInvalidParameter, "trip_id is too long")
		return
	}
	limit, rerr := parseLimit(q.Get("limit"), s.opts.DefaultPageSize, s.opts.MaxPageSize)
	if rerr != nil {
		writeRequestError(w, rerr)
		return
	}
	order := q.Get("order")
	if order != "" && order != "asc" && order != "desc" {
		writeError(w, http.StatusBadRequest, CodeInvalidParameter, "order must be asc or desc")
		return
	}
	if order == "asc" {
		order = ""
	}
	filter := auditCursor{Action: aq.Action, TripID: aq.TripID, From: q.Get("from"), To: q.Get("to"), Order: order}
	seq, rerr := decodeAuditCursor(q.Get("cursor"), filter)
	if rerr != nil {
		writeRequestError(w, rerr)
		return
	}
	aq.Limit, aq.Newest = limit+1, order == "desc"
	if aq.Newest {
		aq.BeforeSeq = seq
	} else {
		aq.AfterSeq = seq
	}
	items, err := s.engine.Audit(r.Context(), k.TenantID, aq)
	if err != nil {
		s.engineError(w, "audit", err)
		return
	}
	page := AuditPage{Items: []ports.AuditRecord{}}
	for _, it := range items {
		if it.TenantID == k.TenantID {
			page.Items = append(page.Items, it)
		}
	}
	if len(page.Items) > limit {
		page.Items = page.Items[:limit]
		filter.Seq = page.Items[limit-1].Seq
		page.NextCursor = encodeAuditCursor(filter)
	}
	writeJSON(w, http.StatusOK, page)
}

// handleMe отдаёт сведения о ключе запроса без побочных действий: клиент
// показывает только разрешённые роли действия.
func (s *server) handleMe(w http.ResponseWriter, r *http.Request) {
	k, _ := keyFrom(r.Context())
	writeJSON(w, http.StatusOK, KeyInfo{Role: k.Role.canonical(), TenantID: k.TenantID, SourceID: k.SourceID, Name: k.Name, Permissions: k.Role.permissions()})
}

// encodeAuditCursor кодирует позицию журнала аудита в непрозрачную строку.
func encodeAuditCursor(c auditCursor) string {
	b, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(b)
}

// decodeAuditCursor разбирает курсор журнала аудита и возвращает номер
// последней выданной записи; пустая строка - начало журнала. Курсор с
// другим фильтром, отрицательный номер и некорректная строка - 400
// INVALID_CURSOR.
func decodeAuditCursor(raw string, filter auditCursor) (int64, *requestError) {
	if raw == "" {
		return 0, nil
	}
	b, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return 0, badRequest(CodeInvalidCursor, "cursor is malformed")
	}
	var c auditCursor
	if err := json.Unmarshal(b, &c); err != nil || c.Seq < 0 {
		return 0, badRequest(CodeInvalidCursor, "cursor is malformed")
	}
	seq := c.Seq
	c.Seq = 0
	if c != filter {
		return 0, badRequest(CodeInvalidCursor, "cursor was issued for another filter")
	}
	return seq, nil
}

// reloadDetail описывает итог загрузки истории инженером для журнала
// аудита.
func reloadDetail(format string, records int, res ports.IngestResult) string {
	return fmt.Sprintf("format=%s records=%d accepted=%d duplicates=%d conflicts=%d rejected=%d revised=%s",
		format, records, res.Accepted, res.Duplicates, res.Conflicts, res.Rejected, strconv.Itoa(len(res.Revised)))
}

// nonNil возвращает list или пустой список вместо nil.
func nonNil(list []string) []string {
	if list == nil {
		return []string{}
	}
	return list
}

// containsString сообщает, входит ли s в list.
func containsString(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
