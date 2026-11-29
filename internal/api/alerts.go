package api

import (
	"cmp"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"time"

	"transitlab/internal/ports"
)

// AlertPage - страница оповещений арендатора ключа по убыванию момента
// первого срабатывания, затем по идентификатору; NextCursor пуст на
// последней странице.
type AlertPage struct {
	Items      []ports.Alert `json:"items"`
	NextCursor string        `json:"next_cursor,omitempty"`
}

// alertCursor - позиция в списке оповещений: последнее выданное оповещение
// по ключу сортировки (момент срабатывания, идентификатор) и фильтр, с
// которым оно выдано.
type alertCursor struct {
	RaisedAt time.Time `json:"r"`
	ID       string    `json:"i"`
	State    string    `json:"s,omitempty"`
	Audience string    `json:"a,omitempty"`
	Code     string    `json:"c,omitempty"`
	TripID   string    `json:"t,omitempty"`
}

// maxAlertIDBytes - наибольшая длина идентификатора оповещения в пути.
const maxAlertIDBytes = 256

// Допустимые значения фильтров оповещений.
var (
	alertStates    = []string{ports.AlertNew, ports.AlertAcked, ports.AlertResolved}
	alertAudiences = []string{ports.AudienceDispatcher, ports.AudienceEngineer}
)

// alertSource возвращает источник оповещений ядра; false - ядро его не
// даёт, и ответ 409 NOT_SUPPORTED уже отправлен.
func (s *server) alertSource(w http.ResponseWriter) (ports.AlertSource, bool) {
	a, ok := s.engine.(ports.AlertSource)
	if !ok {
		writeNotSupported(w, "оповещения")
	}
	return a, ok
}

// alertAudience выбирает адресата оповещений для ключа k по параметру
// requested: диспетчер видит только оповещения диспетчера (другой адресат
// - отказ, ok = false), инженер по умолчанию видит свои, а с параметром -
// оповещения указанного адресата.
func alertAudience(k Key, requested string) (string, bool) {
	if k.Role.canonical() == RoleDispatcher {
		return ports.AudienceDispatcher, requested == "" || requested == ports.AudienceDispatcher
	}
	return cmp.Or(requested, ports.AudienceEngineer), true
}

// compareAlerts упорядочивает оповещения по убыванию момента первого
// срабатывания, затем по идентификатору.
func compareAlerts(a, b ports.Alert) int {
	if c := b.RaisedAt.Compare(a.RaisedAt); c != 0 {
		return c
	}
	return cmp.Compare(a.ID, b.ID)
}

// handleAlerts отдаёт страницу оповещений арендатора ключа (ports.AlertSource).
// Параметры: state (NEW, ACK, RESOLVED), audience (dispatcher или engineer;
// диспетчер видит только оповещения диспетчера, инженер по умолчанию -
// свои), code, trip_id, limit (1..MaxPageSize) и cursor из next_cursor
// предыдущей страницы (действует только с тем же фильтром). Некорректные
// параметры - 400 INVALID_PARAMETER, курсор - 400 INVALID_CURSOR, адресат,
// закрытый роли, - 403 FORBIDDEN.
func (s *server) handleAlerts(w http.ResponseWriter, r *http.Request) {
	k, _ := keyFrom(r.Context())
	q := r.URL.Query()
	filter := alertCursor{State: strings.TrimSpace(q.Get("state")), Code: strings.TrimSpace(q.Get("code")), TripID: q.Get("trip_id")}
	requested := strings.TrimSpace(q.Get("audience"))
	switch {
	case filter.State != "" && !slices.Contains(alertStates, filter.State):
		writeError(w, http.StatusBadRequest, CodeInvalidParameter, "state: одно из "+strings.Join(alertStates, ", "))
		return
	case requested != "" && !slices.Contains(alertAudiences, requested):
		writeError(w, http.StatusBadRequest, CodeInvalidParameter, "audience: одно из "+strings.Join(alertAudiences, ", "))
		return
	case filter.Code != "" && !validID(filter.Code):
		writeError(w, http.StatusBadRequest, CodeInvalidParameter, "code: от 1 до 128 символов из [A-Za-z0-9._:-]")
		return
	case filter.TripID != "" && !validRef(filter.TripID):
		writeError(w, http.StatusBadRequest, CodeInvalidParameter, "trip_id: от 1 до 512 байт без служебных символов")
		return
	}
	audience, allowed := alertAudience(k, requested)
	if !allowed {
		s.denied(r, k, "dispatcher requested alerts of audience "+requested)
		writeError(w, http.StatusForbidden, CodeForbidden, "диспетчер видит только оповещения диспетчера")
		return
	}
	filter.Audience = audience
	limit, rerr := parseLimit(q.Get("limit"), s.opts.DefaultPageSize, s.opts.MaxPageSize)
	if rerr != nil {
		writeRequestError(w, rerr)
		return
	}
	after, rerr := decodeAlertCursor(q.Get("cursor"), filter)
	if rerr != nil {
		writeRequestError(w, rerr)
		return
	}
	src, ok := s.alertSource(w)
	if !ok {
		return
	}
	aq := ports.AlertQuery{State: filter.State, Audience: filter.Audience, Code: filter.Code, TripID: filter.TripID}
	if after == nil {
		aq.Limit = limit + 1
	}
	items, err := src.Alerts(r.Context(), k.TenantID, aq)
	if err != nil {
		s.opError(w, "alerts", err, CodeNotFound)
		return
	}
	items = slices.DeleteFunc(slices.Clone(items), func(a ports.Alert) bool { return a.TenantID != k.TenantID })
	slices.SortStableFunc(items, compareAlerts)
	if after != nil {
		key := ports.Alert{RaisedAt: after.RaisedAt, ID: after.ID}
		items = slices.DeleteFunc(items, func(a ports.Alert) bool { return compareAlerts(a, key) <= 0 })
	}
	page := AlertPage{Items: []ports.Alert{}}
	if len(items) > limit {
		page.Items = append(page.Items, items[:limit]...)
		last := page.Items[limit-1]
		c := filter
		c.RaisedAt, c.ID = last.RaisedAt.UTC(), last.ID
		page.NextCursor = encodeAlertCursor(c)
	} else {
		page.Items = append(page.Items, items...)
	}
	writeJSON(w, http.StatusOK, page)
}

// handleAckAlert переводит оповещение арендатора ключа в ACK от имени
// ключа (взято в работу), чтобы второй человек не разбирал его повторно;
// повтор возвращает прежнее состояние. Адресат проверяется тем же
// правилом, что у чтения (alertAudience): диспетчер не подтверждает
// оповещения инженера - 403 FORBIDDEN и запись access.denied, содержание
// оповещения не отдаётся (R5-07). Идентификатор с неверным экранированием
// или длиннее 256 байт - 400 INVALID_PARAMETER, оповещение не найдено у
// арендатора - 404 ALERT_NOT_FOUND.
func (s *server) handleAckAlert(w http.ResponseWriter, r *http.Request) {
	k, _ := keyFrom(r.Context())
	id, valid := unescapedParam(r, "alertID")
	if !valid || len(id) > maxAlertIDBytes || !validRef(id) {
		writeError(w, http.StatusBadRequest, CodeInvalidParameter, "идентификатор оповещения: от 1 до 256 байт без служебных символов")
		return
	}
	src, ok := s.alertSource(w)
	if !ok {
		return
	}
	found, err := src.Alerts(r.Context(), k.TenantID, ports.AlertQuery{ID: id, Limit: 1})
	if err != nil {
		s.opError(w, "ack alert", err, CodeAlertNotFound)
		return
	}
	found = slices.DeleteFunc(found, func(a ports.Alert) bool { return a.TenantID != k.TenantID || a.ID != id })
	if len(found) == 0 {
		writeError(w, http.StatusNotFound, CodeAlertNotFound, "оповещение не найдено")
		return
	}
	if _, allowed := alertAudience(k, found[0].Audience); !allowed {
		s.denied(r, k, "dispatcher acknowledged an alert of audience "+found[0].Audience)
		writeError(w, http.StatusForbidden, CodeForbidden, "диспетчер подтверждает только оповещения диспетчера")
		return
	}
	a, err := src.AckAlert(r.Context(), k.TenantID, id, actor(k))
	if err != nil {
		s.opError(w, "ack alert", err, CodeAlertNotFound)
		return
	}
	if a.TenantID != k.TenantID {
		writeError(w, http.StatusNotFound, CodeAlertNotFound, "оповещение не найдено")
		return
	}
	writeJSON(w, http.StatusOK, a)
}

// encodeAlertCursor кодирует позицию списка оповещений в непрозрачную
// строку.
func encodeAlertCursor(c alertCursor) string {
	b, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(b)
}

// decodeAlertCursor разбирает курсор списка оповещений; пустая строка -
// начало списка (nil). Курсор с другим фильтром или некорректная строка -
// 400 INVALID_CURSOR.
func decodeAlertCursor(raw string, filter alertCursor) (*alertCursor, *requestError) {
	if raw == "" {
		return nil, nil
	}
	b, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return nil, badRequest(CodeInvalidCursor, "курсор повреждён")
	}
	var c alertCursor
	if err := json.Unmarshal(b, &c); err != nil || c.ID == "" {
		return nil, badRequest(CodeInvalidCursor, "курсор повреждён")
	}
	f := c
	f.RaisedAt, f.ID = time.Time{}, ""
	if f != filter {
		return nil, badRequest(CodeInvalidCursor, "курсор выдан для другого фильтра")
	}
	return &c, nil
}
