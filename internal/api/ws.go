package api

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"transitlab/internal/domain"
	"transitlab/internal/ports"
)

// Типы служебных сообщений потока WebSocket; дельты используют виды
// KindPositionDelta и KindTripRevised.
const (
	MessageSnapshot = "snapshot"
	MessageResumed  = "resumed"
)

// errStreamClosed - поток уведомлений ядра остановлен; клиенту следует
// переподключиться и получить новый снимок.
var errStreamClosed = errors.New("api: notification stream closed")

// SnapshotMessage - полное состояние для клиента: live-положения ТС
// арендатора ключа, сводки рейсов и курсор, после которого применяются
// следующие дельты. Resync = true, если снимок отправлен вместо продолжения
// по курсору клиента (курсор неизвестен или очередь клиента переполнилась).
type SnapshotMessage struct {
	Type       string               `json:"type"`
	Cursor     string               `json:"cursor"`
	Resync     bool                 `json:"resync"`
	ServerTime time.Time            `json:"server_time"`
	Fleet      []ports.LivePosition `json:"fleet"`
	Trips      []ports.TripSummary  `json:"trips"`
}

// PositionMessage - дельта live-записи ТС (type = position.delta): новое
// положение или смена признака Stale. Version не убывает для устройства в
// пределах соединения; повтор той же версии не отправляется. Seq - номер
// уведомления ядра (ports.Notification.Seq); у сообщений досылки и сверки
// он не задан.
type PositionMessage struct {
	Type     string             `json:"type"`
	Cursor   string             `json:"cursor"`
	Seq      uint64             `json:"seq,omitempty"`
	DeviceID string             `json:"device_id"`
	Version  int64              `json:"version"`
	Position ports.LivePosition `json:"position"`
}

// TripDelta - поля рейса, меняющиеся при пересмотре вердикта. EvaluatedAt
// равен nil, если ядро передало только сводку рейса. Поля волны 5:
// Significance - значимость пересмотра из уведомления ядра (MAJOR - смена
// итога, статуса, критериев, причин или набора нарушений; MINOR - прогресс
// по остановкам и уточнение границ; пусто - не задана, например при
// досылке), Bucket - корзина сводки, Pending - данные после окна
// автоматического пересчёта, NeedsDecision - нужно повторное решение.
type TripDelta struct {
	TripID      string               `json:"trip_id"`
	PatternID   string               `json:"pattern_id,omitempty"`
	Revision    int                  `json:"revision"`
	Lifecycle   domain.Lifecycle     `json:"lifecycle"`
	Status      domain.VerdictStatus `json:"status"`
	Result      domain.Tri           `json:"result"`
	ReasonCodes []string             `json:"reason_codes"`
	EvaluatedAt *time.Time           `json:"evaluated_at,omitempty"`

	Significance  string              `json:"significance,omitempty"`
	Bucket        ports.SummaryBucket `json:"bucket,omitempty"`
	Pending       domain.PendingData  `json:"pending,omitzero"`
	NeedsDecision bool                `json:"needs_decision,omitempty"`
}

// TripMessage - уведомление о новой ревизии рейса (type = trip.revised).
// Version - номер ревизии; он не убывает для рейса в пределах соединения.
// Seq - номер уведомления ядра, как в PositionMessage. Клиент обновляет
// строку списка по Trip и перечитывает карточку и историю через
// GET /api/v1/trips/{id}.
type TripMessage struct {
	Type    string    `json:"type"`
	Cursor  string    `json:"cursor"`
	Seq     uint64    `json:"seq,omitempty"`
	TripID  string    `json:"trip_id"`
	Version int64     `json:"version"`
	Trip    TripDelta `json:"trip"`
}

// ResumedMessage завершает досылку изменений после переподключения по
// известному курсору; Cursor - позиция потока, с которой продолжаются дельты.
type ResumedMessage struct {
	Type   string `json:"type"`
	Cursor string `json:"cursor"`
}

// PendingMessage - данные рейса пришли после окна автоматического пересчёта
// и ждут пересчёта человеком (type = trip.pending, волна 5): Trip - сводка
// рейса с Pending; сводка с нулевым Pending означает, что ожидающих данных
// больше нет (пересчёт их применил). Seq - номер уведомления ядра, как в
// PositionMessage.
type PendingMessage struct {
	Type   string            `json:"type"`
	Cursor string            `json:"cursor"`
	Seq    uint64            `json:"seq,omitempty"`
	TripID string            `json:"trip_id"`
	Trip   ports.TripSummary `json:"trip"`
}

// AlertMessage - оповещение создано или сменило состояние (type = alert,
// волна 5). Соединение получает оповещения адресата своей роли:
// диспетчер - диспетчера, инженер - инженера; руководитель оповещений не
// получает.
type AlertMessage struct {
	Type   string      `json:"type"`
	Cursor string      `json:"cursor"`
	Seq    uint64      `json:"seq,omitempty"`
	Alert  ports.Alert `json:"alert"`
}

// session - состояние одного соединения WebSocket: подписчик концентратора,
// арендатор и роль ключа, курсор последнего обработанного уведомления,
// последние отправленные версии положений и рейсов, которые защищают
// клиента от регрессии версий, и последнее отправленное состояние
// ожидающих данных рейсов (для сверки).
type session struct {
	srv       *server
	conn      *websocket.Conn
	sub       *subscriber
	tenantID  string
	role      Role
	cursor    string
	positions map[string]ports.LivePosition
	trips     map[string]TripDelta
	pending   map[string]domain.PendingData
}

// handleWS обслуживает поток изменений. Без курсора клиент получает снимок,
// с известным курсором - текущее состояние изменённых после курсора
// сущностей и сообщение resumed, с неизвестным - снимок с resync = true.
// Далее передаются дельты position.delta и trip.revised. Все сообщения
// содержат только данные арендатора ключа. Недоступная подписка на ядро -
// 503 STREAM_UNAVAILABLE до установления соединения. Число открытых потоков
// ограничено на ключ, на арендатора и на сервис (Options.WSMaxPerKey,
// WSMaxPerTenant, WSMax): сверх предела ключа или арендатора - 429
// RATE_LIMITED, сверх предела сервиса - 503 STREAM_UNAVAILABLE, оба с
// Retry-After до установления соединения.
func (s *server) handleWS(w http.ResponseWriter, r *http.Request) {
	k, _ := keyFrom(r.Context())
	release, scope := s.streams.acquire(k.TenantID, keySlot(k))
	if release == nil {
		writeBusy(w, scope, CodeStreamUnavailable, "потоков изменений")
		return
	}
	defer release()
	sub, att, err := s.hub.attach(r.URL.Query().Get("cursor"), k.TenantID)
	if err != nil {
		s.log.Error("api: subscribe failed", "error", err)
		writeError(w, http.StatusServiceUnavailable, CodeStreamUnavailable, "поток изменений недоступен, повторите позже")
		return
	}
	defer s.hub.detach(sub)
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{OriginPatterns: s.opts.AllowedOrigins})
	if err != nil {
		return
	}
	defer conn.CloseNow()
	ctx := conn.CloseRead(s.opts.BaseContext)
	ss := &session{
		srv:       s,
		conn:      conn,
		sub:       sub,
		tenantID:  k.TenantID,
		role:      k.Role.canonical(),
		positions: map[string]ports.LivePosition{},
		trips:     map[string]TripDelta{},
		pending:   map[string]domain.PendingData{},
	}
	err = ss.run(ctx, att)
	switch {
	case errors.Is(err, errStreamClosed):
		_ = conn.Close(websocket.StatusTryAgainLater, "stream restarted, reconnect")
	case ctx.Err() != nil:
		_ = conn.Close(websocket.StatusGoingAway, "closing")
	default:
		s.log.Warn("api: websocket session ended", "error", err)
		_ = conn.Close(websocket.StatusInternalError, "stream error")
	}
}

// run отправляет начальное состояние по att и затем дельты из очереди
// подписчика до закрытия соединения, остановки потока или ошибки записи.
// При переполнении очереди или пропуске уведомлений ядра отправляет новый
// снимок с resync = true; с периодом WSReconcileInterval сверяет
// отправленное состояние с ядром.
func (ss *session) run(ctx context.Context, att attachment) error {
	var err error
	if att.resumed {
		err = ss.resume(ctx, att)
	} else {
		err = ss.snapshot(ctx, att.cursor, att.resync)
	}
	if err != nil {
		return err
	}
	ping := time.NewTicker(ss.srv.opts.WSPingInterval)
	defer ping.Stop()
	reconcile := time.NewTicker(ss.srv.opts.WSReconcileInterval)
	defer reconcile.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case ev := <-ss.sub.queue:
			if err := ss.deliver(ctx, ev); err != nil {
				return err
			}
		case <-ss.sub.signal:
			overflow, closed := ss.srv.hub.state(ss.sub)
			if closed {
				return errStreamClosed
			}
			if !overflow {
				continue
			}
			cursor, ok := ss.srv.hub.resync(ss.sub)
			if !ok {
				return errStreamClosed
			}
			if err := ss.snapshot(ctx, cursor, true); err != nil {
				return err
			}
		case <-reconcile.C:
			if err := ss.reconcile(ctx); err != nil {
				return err
			}
		case <-ping.C:
			pctx, cancel := context.WithTimeout(ctx, ss.srv.opts.WSWriteTimeout)
			err := ss.conn.Ping(pctx)
			cancel()
			if err != nil {
				return err
			}
		}
	}
}

// snapshot читает у ядра положения ТС и сводки рейсов и отправляет снимок с
// курсором cursor. Если соединению уже отправлялась более новая версия
// положения или ревизия рейса, в снимок попадает она, а не устаревшая.
func (ss *session) snapshot(ctx context.Context, cursor string, resync bool) error {
	ectx, cancel := context.WithTimeout(ctx, ss.srv.opts.RequestTimeout)
	defer cancel()
	fleet, err := ss.srv.engine.Fleet(ectx)
	if err != nil {
		return err
	}
	trips, err := ss.srv.engine.Trips(ectx)
	if err != nil {
		return err
	}
	own := tenantFleet(fleet, ss.tenantID)
	for i, p := range own {
		if prev, ok := ss.positions[p.DeviceID]; ok && prev.Version > p.Version {
			own[i] = prev
		}
		ss.positions[own[i].DeviceID] = own[i]
	}
	list := tenantTrips(trips, ss.tenantID)
	for i, t := range list {
		if prev, ok := ss.trips[t.TripID]; ok && prev.Revision > t.Revision {
			list[i] = applyTripDelta(t, prev)
		}
		if list[i].ReasonCodes == nil {
			list[i].ReasonCodes = []string{}
		}
		ss.trips[t.TripID] = deltaFromSummary(list[i])
		ss.pending[t.TripID] = list[i].Pending
	}
	slices.SortFunc(list, compareTrips)
	if list == nil {
		list = []ports.TripSummary{}
	}
	ss.cursor = cursor
	return ss.write(ctx, SnapshotMessage{
		Type:       MessageSnapshot,
		Cursor:     cursor,
		Resync:     resync,
		ServerTime: ss.srv.opts.Now().UTC(),
		Fleet:      own,
		Trips:      list,
	})
}

// resume отправляет текущее состояние устройств и рейсов, изменённых после
// курсора клиента, текущие сводки рейсов с уведомлением о данных после
// окна пересчёта и текущее состояние изменённых оповещений с прежним
// курсором клиента и завершает досылку сообщением resumed с текущей
// позицией потока. Текущее состояние ядра не старее любого ранее
// доставленного, поэтому версии у клиента не убывают.
func (ss *session) resume(ctx context.Context, att attachment) error {
	ectx, cancel := context.WithTimeout(ctx, ss.srv.opts.RequestTimeout)
	defer cancel()
	for _, id := range att.devices {
		pos, ok, err := ss.srv.engine.Live(ectx, ss.tenantID, id)
		if err != nil {
			return err
		}
		if !ok || (pos.TenantID != "" && pos.TenantID != ss.tenantID) {
			continue
		}
		if err := ss.sendPosition(ctx, att.from, 0, pos); err != nil {
			return err
		}
	}
	for _, id := range att.trips {
		v, ok, err := ss.srv.engine.Trip(ectx, id)
		if err != nil {
			return err
		}
		if !ok || v.TenantID != ss.tenantID {
			continue
		}
		if err := ss.sendTrip(ctx, att.from, 0, deltaFromVerdict(v)); err != nil {
			return err
		}
	}
	if err := ss.resumePending(ectx, ctx, att); err != nil {
		return err
	}
	if err := ss.resumeAlerts(ectx, ctx, att); err != nil {
		return err
	}
	ss.cursor = att.cursor
	return ss.write(ctx, ResumedMessage{Type: MessageResumed, Cursor: att.cursor})
}

// resumePending досылает текущие сводки рейсов att.pending арендатора
// соединения одним чтением сводок ядра (ectx - срок чтения, ctx - срок
// соединения).
func (ss *session) resumePending(ectx, ctx context.Context, att attachment) error {
	if len(att.pending) == 0 {
		return nil
	}
	trips, err := ss.srv.engine.Trips(ectx)
	if err != nil {
		return err
	}
	byID := map[string]ports.TripSummary{}
	for _, t := range tenantTrips(trips, ss.tenantID) {
		byID[t.TripID] = t
	}
	for _, id := range att.pending {
		if t, ok := byID[id]; ok {
			if err := ss.sendPending(ctx, att.from, 0, t); err != nil {
				return err
			}
		}
	}
	return nil
}

// resumeAlerts досылает текущее состояние оповещений att.alerts адресата
// роли соединения одним чтением оповещений ядра; ядро без оповещений и
// роль без оповещений пропускаются.
func (ss *session) resumeAlerts(ectx, ctx context.Context, att attachment) error {
	audience := ss.alertAudience()
	src, ok := ss.srv.engine.(ports.AlertSource)
	if len(att.alerts) == 0 || audience == "" || !ok {
		return nil
	}
	items, err := src.Alerts(ectx, ss.tenantID, ports.AlertQuery{Audience: audience})
	if err != nil {
		return err
	}
	byID := map[string]ports.Alert{}
	for _, a := range items {
		byID[a.ID] = a
	}
	for _, id := range att.alerts {
		if a, ok := byID[id]; ok {
			if err := ss.sendAlert(ctx, att.from, 0, a); err != nil {
				return err
			}
		}
	}
	return nil
}

// reconcile сверяет отправленное соединению состояние с ядром и досылает
// положения ТС арендатора и ревизии рейсов новее отправленных: ядро не
// блокируется на медленном подписчике и может не доставить уведомление.
// Сообщения несут курсор последнего обработанного уведомления, поэтому
// позиция потока у клиента не сдвигается. Ошибка ядра записывается в
// журнал и не закрывает соединение; возвращается только ошибка записи.
func (ss *session) reconcile(ctx context.Context) error {
	ectx, cancel := context.WithTimeout(ctx, ss.srv.opts.RequestTimeout)
	defer cancel()
	fleet, err := ss.srv.engine.Fleet(ectx)
	if err != nil {
		ss.srv.log.Warn("api: reconcile fleet failed", "error", err)
		return nil
	}
	trips, err := ss.srv.engine.Trips(ectx)
	if err != nil {
		ss.srv.log.Warn("api: reconcile trips failed", "error", err)
		return nil
	}
	for _, p := range tenantFleet(fleet, ss.tenantID) {
		if err := ss.sendPosition(ctx, ss.cursor, 0, p); err != nil {
			return err
		}
	}
	trips = tenantTrips(trips, ss.tenantID)
	slices.SortFunc(trips, compareTrips)
	for _, t := range trips {
		if err := ss.sendTrip(ctx, ss.cursor, 0, deltaFromSummary(t)); err != nil {
			return err
		}
		if prev, ok := ss.pending[t.TripID]; (ok && !samePending(prev, t.Pending)) || (!ok && t.Pending.Count > 0) {
			if err := ss.sendPending(ctx, ss.cursor, 0, t); err != nil {
				return err
			}
		}
	}
	return nil
}

// samePending сообщает, совпадают ли состояния ожидающих данных a и b.
func samePending(a, b domain.PendingData) bool {
	return a.Count == b.Count && a.Reason == b.Reason && a.Since.Equal(b.Since) && a.NewestEventTime.Equal(b.NewestEventTime)
}

// deliver отправляет дельту по уведомлению ev с номером уведомления ядра;
// уведомления неизвестного вида, чужого арендатора и с устаревшей версией
// пропускаются, оповещения - также если они адресованы не роли соединения.
func (ss *session) deliver(ctx context.Context, ev hubEvent) error {
	cursor := formatCursor(ss.sub.epoch, ev.seq)
	ss.cursor = cursor
	ectx, cancel := context.WithTimeout(ctx, ss.srv.opts.RequestTimeout)
	defer cancel()
	switch ev.n.Kind {
	case KindPositionDelta:
		pos, ok, err := ss.resolvePosition(ectx, ev.n)
		if err != nil || !ok {
			return err
		}
		return ss.sendPosition(ctx, cursor, ev.n.Seq, pos)
	case KindTripRevised:
		d, ok, err := ss.resolveTrip(ectx, ev.n)
		if err != nil || !ok {
			return err
		}
		d.Significance = ev.n.Significance
		return ss.sendTrip(ctx, cursor, ev.n.Seq, d)
	case KindTripPending:
		t, ok, err := ss.resolvePending(ectx, ev.n)
		if err != nil || !ok {
			return err
		}
		return ss.sendPending(ctx, cursor, ev.n.Seq, t)
	case KindAlert:
		a, ok := alertPayload(ev.n)
		if allowed, known := sameTenant(ss.tenantID, ev.n.TenantID, a.TenantID); !ok || !allowed || !known {
			return nil
		}
		return ss.sendAlert(ctx, cursor, ev.n.Seq, a)
	}
	return nil
}

// summaryPayload извлекает сводку рейса из полезной нагрузки уведомления n.
func summaryPayload(n ports.Notification) (ports.TripSummary, bool) {
	switch p := n.Payload.(type) {
	case ports.TripSummary:
		return p, true
	case *ports.TripSummary:
		if p != nil {
			return *p, true
		}
	}
	return ports.TripSummary{}, false
}

// alertPayload извлекает оповещение из полезной нагрузки уведомления n.
func alertPayload(n ports.Notification) (ports.Alert, bool) {
	switch p := n.Payload.(type) {
	case ports.Alert:
		return p, true
	case *ports.Alert:
		if p != nil {
			return *p, true
		}
	}
	return ports.Alert{}, false
}

// resolvePending извлекает сводку рейса из уведомления n о данных после
// окна пересчёта. Уведомление или сводка с другим арендатором
// пропускаются; без сводки или без арендатора в ней сводка и арендатор
// берутся у ядра, поэтому соединение получает только свои рейсы.
func (ss *session) resolvePending(ctx context.Context, n ports.Notification) (ports.TripSummary, bool, error) {
	t, have := summaryPayload(n)
	allowed, known := sameTenant(ss.tenantID, n.TenantID, t.TenantID)
	if !allowed {
		return t, false, nil
	}
	id := cmp.Or(t.TripID, n.TripID)
	if id == "" {
		return t, false, nil
	}
	if have && known && t.TenantID != "" {
		return t, true, nil
	}
	trips, err := ss.srv.engine.Trips(ctx)
	if err != nil {
		return t, false, err
	}
	for _, s := range tenantTrips(trips, ss.tenantID) {
		if s.TripID == id {
			return s, true, nil
		}
	}
	return t, false, nil
}

// alertAudience возвращает адресата оповещений, которые получает
// соединение: диспетчер - оповещения диспетчера, инженер - инженера;
// пусто - роль оповещений не получает.
func (ss *session) alertAudience() string {
	switch ss.role {
	case RoleDispatcher:
		return ports.AudienceDispatcher
	case RoleEngineer:
		return ports.AudienceEngineer
	}
	return ""
}

// sendPending отправляет сводку рейса t с данными после окна пересчёта с
// курсором cursor и номером уведомления ядра seq (0 - не задан) и
// запоминает отправленное состояние ожидающих данных.
func (ss *session) sendPending(ctx context.Context, cursor string, seq uint64, t ports.TripSummary) error {
	if t.ReasonCodes == nil {
		t.ReasonCodes = []string{}
	}
	ss.pending[t.TripID] = t.Pending
	return ss.write(ctx, PendingMessage{Type: KindTripPending, Cursor: cursor, Seq: seq, TripID: t.TripID, Trip: t})
}

// sendAlert отправляет оповещение a с курсором cursor и номером
// уведомления ядра seq, если оно адресовано роли соединения (оповещение
// без адресата считается оповещением диспетчера).
func (ss *session) sendAlert(ctx context.Context, cursor string, seq uint64, a ports.Alert) error {
	if aud := ss.alertAudience(); aud == "" || cmp.Or(a.Audience, ports.AudienceDispatcher) != aud {
		return nil
	}
	return ss.write(ctx, AlertMessage{Type: KindAlert, Cursor: cursor, Seq: seq, Alert: a})
}

// sameTenant сообщает, допускают ли метки арендатора tenants (пустые
// пропускаются) передачу данных арендатору want: каждая непустая метка
// должна совпадать с want. known = false, если непустых меток нет и
// арендатора нужно узнать у ядра.
func sameTenant(want string, tenants ...string) (ok, known bool) {
	for _, t := range tenants {
		if t == "" {
			continue
		}
		if t != want {
			return false, true
		}
		known = true
	}
	return true, known
}

// resolvePosition извлекает положение из уведомления n. Уведомление или
// положение с другим арендатором пропускается; положение без арендатора
// читается у ядра по арендатору соединения, поэтому соединение получает
// только свои данные.
func (ss *session) resolvePosition(ctx context.Context, n ports.Notification) (ports.LivePosition, bool, error) {
	var pos ports.LivePosition
	have := false
	switch p := n.Payload.(type) {
	case ports.LivePosition:
		pos, have = p, true
	case *ports.LivePosition:
		if p != nil {
			pos, have = *p, true
		}
	}
	allowed, known := sameTenant(ss.tenantID, n.TenantID, pos.TenantID)
	if !allowed {
		return pos, false, nil
	}
	if have && known && pos.TenantID != "" {
		if pos.DeviceID == "" {
			pos.DeviceID = n.DeviceID
		}
		if pos.Version == 0 {
			pos.Version = n.Version
		}
		return pos, pos.DeviceID != "", nil
	}
	id := cmp.Or(pos.DeviceID, n.DeviceID)
	if id == "" {
		return pos, false, nil
	}
	live, ok, err := ss.srv.engine.Live(ctx, ss.tenantID, id)
	if err != nil || !ok {
		return live, false, err
	}
	if live.TenantID != "" && live.TenantID != ss.tenantID {
		return live, false, nil
	}
	return live, true, nil
}

// resolveTrip извлекает изменяемые поля рейса из уведомления n: из
// вердикта или сводки в полезной нагрузке, иначе из последней ревизии ядра.
// Уведомление, вердикт или сводка с другим арендатором пропускаются; если
// арендатор нигде не указан, он берётся из ревизии ядра, а рейс без
// арендатора не передаётся.
func (ss *session) resolveTrip(ctx context.Context, n ports.Notification) (TripDelta, bool, error) {
	var d TripDelta
	have := false
	payloadTenant := ""
	switch p := n.Payload.(type) {
	case domain.Verdict:
		d, have, payloadTenant = deltaFromVerdict(p), true, p.TenantID
	case *domain.Verdict:
		if p != nil {
			d, have, payloadTenant = deltaFromVerdict(*p), true, p.TenantID
		}
	case ports.TripSummary:
		d, have, payloadTenant = deltaFromSummary(p), true, p.TenantID
	case *ports.TripSummary:
		if p != nil {
			d, have, payloadTenant = deltaFromSummary(*p), true, p.TenantID
		}
	}
	allowed, known := sameTenant(ss.tenantID, n.TenantID, payloadTenant)
	if !allowed {
		return d, false, nil
	}
	id := cmp.Or(d.TripID, n.TripID)
	if !have || !known {
		if id == "" {
			return d, false, nil
		}
		v, ok, err := ss.srv.engine.Trip(ctx, id)
		if err != nil || !ok {
			return d, false, err
		}
		if v.TenantID != ss.tenantID {
			return d, false, nil
		}
		if !have {
			d = deltaFromVerdict(v)
		}
	}
	d.TripID = id
	if d.Revision == 0 {
		d.Revision = int(n.Version)
	}
	return d, d.TripID != "", nil
}

// sendPosition отправляет положение pos с курсором cursor и номером
// уведомления ядра seq (0 - не задан), если его версия больше последней
// отправленной для устройства.
func (ss *session) sendPosition(ctx context.Context, cursor string, seq uint64, pos ports.LivePosition) error {
	if prev, ok := ss.positions[pos.DeviceID]; ok && pos.Version <= prev.Version {
		return nil
	}
	ss.positions[pos.DeviceID] = pos
	return ss.write(ctx, PositionMessage{Type: KindPositionDelta, Cursor: cursor, Seq: seq, DeviceID: pos.DeviceID, Version: pos.Version, Position: pos})
}

// sendTrip отправляет изменения рейса d с курсором cursor и номером
// уведомления ядра seq (0 - не задан), если номер ревизии больше
// последнего отправленного для рейса.
func (ss *session) sendTrip(ctx context.Context, cursor string, seq uint64, d TripDelta) error {
	if prev, ok := ss.trips[d.TripID]; ok && d.Revision <= prev.Revision {
		return nil
	}
	if d.ReasonCodes == nil {
		d.ReasonCodes = []string{}
	}
	ss.trips[d.TripID] = d
	return ss.write(ctx, TripMessage{Type: KindTripRevised, Cursor: cursor, Seq: seq, TripID: d.TripID, Version: int64(d.Revision), Trip: d})
}

// write отправляет v как JSON-сообщение со сроком WSWriteTimeout.
func (ss *session) write(ctx context.Context, v any) error {
	wctx, cancel := context.WithTimeout(ctx, ss.srv.opts.WSWriteTimeout)
	defer cancel()
	return wsjson.Write(wctx, ss.conn, v)
}

// deltaFromVerdict возвращает изменяемые поля рейса по ревизии v: корзину
// по ревизии (bucketOf), ожидающие данные на момент записи и признак
// повторного решения.
func deltaFromVerdict(v domain.Verdict) TripDelta {
	return TripDelta{
		TripID:        v.TripID,
		PatternID:     v.PatternID,
		Revision:      v.Revision,
		Lifecycle:     v.Lifecycle,
		Status:        v.Status,
		Result:        v.Result,
		ReasonCodes:   slices.Clone(v.ReasonCodes),
		EvaluatedAt:   optTime(v.EvaluatedAt),
		Bucket:        ports.BucketOf(v),
		Pending:       v.Pending,
		NeedsDecision: !v.NeedsDecision.Since.IsZero(),
	}
}

// deltaFromSummary возвращает изменяемые поля рейса по сводке t.
func deltaFromSummary(t ports.TripSummary) TripDelta {
	return TripDelta{
		TripID:        t.TripID,
		PatternID:     t.PatternID,
		Revision:      t.Revision,
		Lifecycle:     t.Lifecycle,
		Status:        t.Status,
		Result:        t.Result,
		ReasonCodes:   slices.Clone(t.ReasonCodes),
		Bucket:        t.Bucket,
		Pending:       t.Pending,
		NeedsDecision: t.NeedsDecision,
	}
}

// applyTripDelta возвращает сводку t с изменяемыми полями из d; плановые
// поля сводки и живое состояние ожидающих данных сохраняются.
func applyTripDelta(t ports.TripSummary, d TripDelta) ports.TripSummary {
	t.Revision = d.Revision
	t.Lifecycle = d.Lifecycle
	t.Status = d.Status
	t.Result = d.Result
	t.ReasonCodes = slices.Clone(d.ReasonCodes)
	t.PatternID = cmp.Or(d.PatternID, t.PatternID)
	t.Bucket = cmp.Or(d.Bucket, t.Bucket)
	t.NeedsDecision = d.NeedsDecision
	return t
}
