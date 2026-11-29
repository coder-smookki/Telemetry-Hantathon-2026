package api

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/ports"
)

// maxOperationBody - предельный размер тела запросов ручного решения,
// пересчёта, назначения ТС, переоценки и зоны помех в байтах. Список
// рейсов переоценки (до 1000 идентификаторов) требует большего предела -
// maxReEvaluationBody.
const (
	maxOperationBody    = 8 << 10
	maxReEvaluationBody = 256 << 10
)

// maxDecisionScope - наибольшее число событий в охвате ручного решения.
const maxDecisionScope = 500

// DecisionRequest - тело ручного решения диспетчера: итог PASS («ручной
// зачёт») или FAIL («ручной незачёт») и обязательная причина. Поля волны 5
// (решение заказчика 3): Kind - вид решения (пусто - по итогу;
// TRIP_CANCELLED - снятие рейса, только с итогом FAIL); Scope -
// идентификаторы нарушений ревизии, которые рассмотрел диспетчер (пусто -
// все нарушения этой ревизии); ExpectedRevision - ревизия, которую видел
// диспетчер: другая последняя ревизия - 409 REVISION_CHANGED.
type DecisionRequest struct {
	Result           domain.Tri          `json:"result"`
	Reason           string              `json:"reason"`
	Kind             domain.DecisionKind `json:"kind,omitempty"`
	Scope            []string            `json:"scope,omitempty"`
	ExpectedRevision *int                `json:"expected_revision,omitempty"`
}

// decisionContent - содержание ручного решения для отпечатка ключа
// идемпотентности: рейс и нормализованные поля запроса.
type decisionContent struct {
	TripID           string              `json:"trip_id"`
	Result           domain.Tri          `json:"result"`
	Reason           string              `json:"reason"`
	Kind             domain.DecisionKind `json:"kind,omitempty"`
	Scope            []string            `json:"scope,omitempty"`
	ExpectedRevision int                 `json:"expected_revision,omitempty"`
}

// TripRecomputeRequest - необязательное тело пересчёта рейса: причина
// (обязательна после горизонта исправлений, где пересчитывает только
// инженер; до него пишется в журнал аудита и в причину ревизии).
type TripRecomputeRequest struct {
	Reason string `json:"reason,omitempty"`
}

// TripRecomputeResult - итог пересчёта рейса по запросу человека: создана
// ли новая ревизия и карточка рейса по последней ревизии (null - у рейса
// нет ревизий); этап пересчёта на момент запроса и число применённых
// ожидающих данных (поля волны 5; отсутствуют, если ядро их не сообщает).
type TripRecomputeResult struct {
	TripID         string                `json:"trip_id"`
	Revised        bool                  `json:"revised"`
	Trip           *TripView             `json:"trip"`
	Stage          domain.RecomputeStage `json:"stage,omitempty"`
	AppliedPending int                   `json:"applied_pending,omitempty"`
}

// RecomputeRequest - интервал пересчёта рейсов по сохранённой истории и
// необязательная причина (волна 5).
type RecomputeRequest struct {
	From   time.Time `json:"from"`
	To     time.Time `json:"to"`
	Reason string    `json:"reason,omitempty"`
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
	ports.AuditAssignmentSet, ports.AuditBindingSet, ports.AuditReEvaluate, ports.AuditReEvaluateDryRun, ports.AuditAlertAcknowledged,
}

// decodeBody разбирает JSON-тело запроса в v: не больше maxOperationBody
// байт, без неизвестных полей и без данных после объекта. Пустое тело
// допустимо, если allowEmpty.
func decodeBody(w http.ResponseWriter, r *http.Request, v any, allowEmpty bool) *requestError {
	return decodeBodyLimit(w, r, v, allowEmpty, maxOperationBody)
}

// decodeBodyLimit разбирает JSON-тело запроса в v как decodeBody, но с
// пределом размера limit байт.
func decodeBodyLimit(w http.ResponseWriter, r *http.Request, v any, allowEmpty bool, limit int64) *requestError {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		if errors.Is(err, io.EOF) && allowEmpty {
			return nil
		}
		return bodyError(err, CodeInvalidJSON, "тело запроса не является JSON-объектом описанной схемы")
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return badRequest(CodeInvalidJSON, "после JSON-объекта есть лишние данные")
	}
	return nil
}

// tripParam возвращает идентификатор рейса из пути; при некорректном
// экранировании отвечает 400 и возвращает false.
func tripParam(w http.ResponseWriter, r *http.Request) (string, bool) {
	id, valid := unescapedParam(r, "tripID")
	if !valid {
		writeError(w, http.StatusBadRequest, CodeInvalidParameter, "идентификатор рейса экранирован неверно")
	}
	return id, valid
}

// checkDecision проверяет тело ручного решения и возвращает решение рейса
// tripID арендатора tenantID с ключом идемпотентности key, а также
// содержание для отпечатка повтора. Итог - PASS или FAIL, причина не
// пустая (остальное проверяет ядро), вид согласован с итогом (TRIP_CREDIT -
// PASS, TRIP_FAIL и TRIP_CANCELLED - FAIL), охват - не больше
// maxDecisionScope идентификаторов событий (повторы удаляются, пустой
// список равен отсутствующему: все нарушения ревизии), expected_revision -
// не меньше 1.
func checkDecision(req DecisionRequest, tripID, tenantID, key string) (domain.ManualDecision, decisionContent, *requestError) {
	var none domain.ManualDecision
	switch {
	case req.Result != domain.TriPass && req.Result != domain.TriFail:
		return none, decisionContent{}, badRequest(CodeInvalidParameter, "result: PASS (ручной зачёт) или FAIL (ручной незачёт)")
	case strings.TrimSpace(req.Reason) == "":
		return none, decisionContent{}, badRequest(CodeInvalidParameter, "укажите причину решения")
	case req.ExpectedRevision != nil && *req.ExpectedRevision < 1:
		return none, decisionContent{}, badRequest(CodeInvalidParameter, "expected_revision: номер ревизии не меньше 1")
	case len(req.Scope) > maxDecisionScope:
		return none, decisionContent{}, badRequest(CodeInvalidParameter, "scope: не больше 500 событий")
	}
	switch req.Kind {
	case "":
	case domain.DecisionCredit:
		if req.Result != domain.TriPass {
			return none, decisionContent{}, badRequest(CodeInvalidParameter, "вид TRIP_CREDIT (ручной зачёт) требует итога PASS")
		}
	case domain.DecisionFail, domain.DecisionCancel:
		if req.Result != domain.TriFail {
			return none, decisionContent{}, badRequest(CodeInvalidParameter, "виды TRIP_FAIL и TRIP_CANCELLED (снятие рейса) требуют итога FAIL")
		}
	default:
		return none, decisionContent{}, badRequest(CodeInvalidParameter, "kind: одно из TRIP_CREDIT, TRIP_FAIL, TRIP_CANCELLED")
	}
	d := domain.ManualDecision{TripID: tripID, TenantID: tenantID, Result: req.Result, Reason: req.Reason, Kind: req.Kind, IdempotencyKey: key}
	c := decisionContent{TripID: tripID, Result: req.Result, Reason: req.Reason, Kind: req.Kind}
	if req.ExpectedRevision != nil {
		d.BaseRevision, c.ExpectedRevision = *req.ExpectedRevision, *req.ExpectedRevision
	}
	for _, id := range req.Scope {
		if !validRef(id) {
			return none, decisionContent{}, badRequest(CodeInvalidParameter, "scope: идентификатор события от 1 до 512 байт без служебных символов")
		}
		if d.Scope == nil {
			d.Scope = domain.EventScope{}
		}
		d.Scope[id] = ""
	}
	for id := range d.Scope {
		c.Scope = append(c.Scope, id)
	}
	slices.Sort(c.Scope)
	return d, c, nil
}

// handleDecide принимает ручное решение диспетчера по рейсу арендатора
// ключа и отвечает карточкой рейса по новой ревизии. Решение действует при
// последующих автоматических пересчётах до DELETE и никогда не снимается
// автоматикой (решение заказчика 3). Повтор с тем же Idempotency-Key
// возвращает первый ответ. Ошибки: неверное тело - 400 INVALID_JSON или
// INVALID_PARAMETER; рейс не найден у арендатора - 404 TRIP_NOT_FOUND; у
// рейса ещё нет ревизии - 409 TRIP_NOT_EVALUATED; последняя ревизия не
// равна expected_revision - 409 REVISION_CHANGED с номером текущей ревизии
// (решение не принято и автоматически не повторяется); ключ
// идемпотентности с другим телом - 422 IDEMPOTENCY_KEY_REUSED.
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
	value, rerr := idempotencyKey(r)
	if rerr != nil {
		writeRequestError(w, rerr)
		return
	}
	d, content, rerr := checkDecision(req, id, k.TenantID, value)
	if rerr != nil {
		writeRequestError(w, rerr)
		return
	}
	s.idempotent(w, r, k, value, "decision", content, func(w http.ResponseWriter) {
		v, err := s.engine.Decide(r.Context(), d, actor(k))
		if errors.Is(err, ports.ErrRevisionChanged) {
			s.revisionConflict(w, r, k.TenantID, id, "рейс изменился, пока карточка была открыта: решение не принято, перечитайте карточку и примите решение заново")
			return
		}
		if err != nil {
			s.opError(w, "decision", err, CodeTripNotFound)
			return
		}
		writeJSON(w, http.StatusOK, newTripView(v))
	})
}

// revisionConflict отвечает 409 REVISION_CHANGED на ручное решение или его
// отмену по рейсу tripID арендатора tenantID, принятые по устаревшей
// ревизии, с пояснением message: тело RevisionConflict несёт номер
// последней ревизии рейса (0 не передаётся, если ревизию прочитать не
// удалось), чтобы клиент перечитал карточку.
func (s *server) revisionConflict(w http.ResponseWriter, r *http.Request, tenantID, tripID, message string) {
	body := RevisionConflictBody{Code: CodeRevisionChanged, Message: message}
	v, ok, err := s.engine.Trip(r.Context(), tripID)
	switch {
	case err != nil:
		s.log.Warn("api: latest revision after a revision conflict", "trip", tripID, "error", err)
	case ok && v.TenantID == tenantID:
		body.CurrentRevision = v.Revision
	}
	writeJSON(w, http.StatusConflict, body)
}

// handleRevoke снимает ручное решение рейса и отвечает карточкой рейса по
// новой ревизии с автоматическим итогом. Необязательный параметр
// expected_revision - ревизия, которую видит диспетчер (product-03,
// R5-09): если последняя ревизия рейса другая (решение заменил коллега),
// решение не снимается - 409 REVISION_CHANGED с номером текущей ревизии.
// Проверку под блокировкой рейса выполняет ядро с ports.DecisionRevoker;
// ядро без этой возможности проверяется по последней ревизии перед
// отменой. Рейс не найден - 404 TRIP_NOT_FOUND, ручного решения нет - 404
// DECISION_NOT_FOUND, неверный expected_revision - 400 INVALID_PARAMETER.
func (s *server) handleRevoke(w http.ResponseWriter, r *http.Request) {
	k, _ := keyFrom(r.Context())
	id, ok := tripParam(w, r)
	if !ok {
		return
	}
	expected := 0
	if raw := r.URL.Query().Get("expected_revision"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			writeError(w, http.StatusBadRequest, CodeInvalidParameter, "expected_revision: номер ревизии не меньше 1")
			return
		}
		expected = n
	}
	var (
		v   domain.Verdict
		err error
	)
	switch rv, capable := s.engine.(ports.DecisionRevoker); {
	case capable:
		v, err = rv.RevokeDecisionAt(r.Context(), k.TenantID, id, expected, actor(k))
	case expected > 0:
		if cur, ok, terr := s.engine.Trip(r.Context(), id); terr == nil && ok && cur.TenantID == k.TenantID && cur.Revision != expected {
			err = ports.ErrRevisionChanged
			break
		}
		v, err = s.engine.RevokeDecision(r.Context(), k.TenantID, id, actor(k))
	default:
		v, err = s.engine.RevokeDecision(r.Context(), k.TenantID, id, actor(k))
	}
	if errors.Is(err, ports.ErrRevisionChanged) {
		s.revisionConflict(w, r, k.TenantID, id, "рейс изменился, пока карточка была открыта: решение не снято, перечитайте карточку")
		return
	}
	if err != nil {
		s.opError(w, "revoke decision", err, CodeTripNotFound)
		return
	}
	writeJSON(w, http.StatusOK, newTripView(v))
}

// handleRecomputeTrip пересчитывает рейс арендатора ключа по сохранённой
// истории по запросу диспетчера или инженера (решения заказчика 2 и 4).
// Ядро с ports.TripRecomputer проверяет этап пересчёта: в окне
// автоматического пересчёта и до конца горизонта исправлений - диспетчер
// или инженер, после горизонта - только инженер с причиной; пересчёт
// применяет данные, ждущие человека, а ручное решение остаётся в силе.
// Ядро без этой возможности пересчитывает по прежнему правилу только по
// запросу инженера: окна пересчёта оно не проверяет, поэтому диспетчеру
// отвечает 409 NOT_SUPPORTED. Ошибки: тело не JSON-объект с причиной - 400
// INVALID_JSON или INVALID_PARAMETER; рейс не найден - 404 TRIP_NOT_FOUND;
// горизонт закрыт для роли - 403 RECOMPUTE_WINDOW_CLOSED; нужна причина -
// 400 REASON_REQUIRED.
func (s *server) handleRecomputeTrip(w http.ResponseWriter, r *http.Request) {
	k, _ := keyFrom(r.Context())
	id, ok := tripParam(w, r)
	if !ok {
		return
	}
	var req TripRecomputeRequest
	if rerr := decodeBody(w, r, &req, true); rerr != nil {
		writeRequestError(w, rerr)
		return
	}
	reason, rerr := cleanReason(req.Reason, false)
	if rerr != nil {
		writeRequestError(w, rerr)
		return
	}
	var (
		v   domain.Verdict
		res = TripRecomputeResult{TripID: id}
		err error
	)
	if tr, ok := s.engine.(ports.TripRecomputer); ok {
		var out ports.TripRecomputeOutcome
		out, err = tr.RecomputeTripAs(r.Context(), ports.TripRecomputeRequest{TenantID: k.TenantID, TripID: id, Reason: reason}, actor(k))
		v, res.Revised, res.Stage, res.AppliedPending = out.Verdict, out.Revised, out.Stage, out.AppliedPending
	} else {
		if k.Role.canonical() != RoleEngineer {
			writeError(w, http.StatusConflict, CodeNotSupported, "пересчёт рейса диспетчером требует проверки окон пересчёта, а ядро этой сборки её не выполняет: пересчитать рейс может инженер данных")
			return
		}
		v, res.Revised, err = s.engine.RecomputeTrip(r.Context(), k.TenantID, id, actor(k))
	}
	if err != nil {
		s.opError(w, "recompute trip", err, CodeTripNotFound)
		return
	}
	if v.Revision > 0 {
		if v.TenantID != k.TenantID {
			writeError(w, http.StatusNotFound, CodeTripNotFound, "рейс не найден")
			return
		}
		view := newTripView(v)
		res.Trip = &view
	}
	writeJSON(w, http.StatusOK, res)
}

// handleRecomputeRange пересчитывает рейсы арендатора ключа, окна которых
// пересекают интервал {from, to}, по запросу инженера (пересчёт интервала
// остаётся только у инженера). Причина необязательна и проверяется так
// же, как причина пересчёта рейса; ядро с ports.RangeRecomputer получает
// её (рейсы после горизонта исправлений пересчитываются только с ней),
// ядро волны 4 (ports.Engine.RecomputeRange) причину не принимает. Нет
// границ, from не раньше to или интервал длиннее 31 суток - 400
// INVALID_PARAMETER.
func (s *server) handleRecomputeRange(w http.ResponseWriter, r *http.Request) {
	k, _ := keyFrom(r.Context())
	var req RecomputeRequest
	if rerr := decodeBody(w, r, &req, false); rerr != nil {
		writeRequestError(w, rerr)
		return
	}
	reason, rerr := cleanReason(req.Reason, false)
	if rerr != nil {
		writeRequestError(w, rerr)
		return
	}
	var res ports.RecomputeResult
	var err error
	if rr, ok := s.engine.(ports.RangeRecomputer); ok {
		res, err = rr.RecomputeRangeAs(r.Context(), k.TenantID, req.From, req.To, reason, actor(k))
	} else {
		res, err = s.engine.RecomputeRange(r.Context(), k.TenantID, req.From, req.To, actor(k))
	}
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
			writeError(w, http.StatusBadRequest, CodeInvalidParameter, "date: дата в формате ГГГГ-ММ-ДД")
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
		writeError(w, http.StatusBadRequest, CodeInvalidParameter, "идентификатор зоны: от 1 до 128 символов из [A-Za-z0-9._:-]")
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
				writeError(w, http.StatusBadRequest, CodeInvalidParameter, p.name+": время в формате RFC 3339")
				return
			}
			*p.dst = t.UTC()
		}
	}
	aq.Action = strings.TrimSpace(q.Get("action"))
	if aq.Action != "" && !containsString(auditActions, aq.Action) {
		writeError(w, http.StatusBadRequest, CodeInvalidParameter, "action: одно из "+strings.Join(auditActions, ", "))
		return
	}
	aq.TripID = q.Get("trip_id")
	if len(aq.TripID) > 512 {
		writeError(w, http.StatusBadRequest, CodeInvalidParameter, "trip_id: не длиннее 512 байт")
		return
	}
	limit, rerr := parseLimit(q.Get("limit"), s.opts.DefaultPageSize, s.opts.MaxPageSize)
	if rerr != nil {
		writeRequestError(w, rerr)
		return
	}
	order := q.Get("order")
	if order != "" && order != "asc" && order != "desc" {
		writeError(w, http.StatusBadRequest, CodeInvalidParameter, "order: asc или desc")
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
		return 0, badRequest(CodeInvalidCursor, "курсор повреждён")
	}
	var c auditCursor
	if err := json.Unmarshal(b, &c); err != nil || c.Seq < 0 {
		return 0, badRequest(CodeInvalidCursor, "курсор повреждён")
	}
	seq := c.Seq
	c.Seq = 0
	if c != filter {
		return 0, badRequest(CodeInvalidCursor, "курсор выдан для другого фильтра")
	}
	return seq, nil
}

// reloadDetail описывает итог загрузки истории инженером для журнала
// аудита: число рейсов с новой ревизией и рейсов, данные которых пришли
// после окна автоматического пересчёта и ждут пересчёта человеком.
func reloadDetail(format string, records int, res ports.IngestResult) string {
	return fmt.Sprintf("format=%s records=%d accepted=%d duplicates=%d conflicts=%d rejected=%d revised=%s pending=%s",
		format, records, res.Accepted, res.Duplicates, res.Conflicts, res.Rejected, strconv.Itoa(len(res.Revised)), strconv.Itoa(len(res.Pending)))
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
