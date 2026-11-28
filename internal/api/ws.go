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

// PositionMessage - дельта live-положения ТС (type = position.delta).
// Version не убывает для устройства в пределах соединения; повтор той же
// версии не отправляется.
type PositionMessage struct {
	Type     string             `json:"type"`
	Cursor   string             `json:"cursor"`
	DeviceID string             `json:"device_id"`
	Version  int64              `json:"version"`
	Position ports.LivePosition `json:"position"`
}

// TripDelta - поля рейса, меняющиеся при пересмотре вердикта. EvaluatedAt
// равен nil, если ядро передало только сводку рейса.
type TripDelta struct {
	TripID      string               `json:"trip_id"`
	PatternID   string               `json:"pattern_id,omitempty"`
	Revision    int                  `json:"revision"`
	Lifecycle   domain.Lifecycle     `json:"lifecycle"`
	Status      domain.VerdictStatus `json:"status"`
	Result      domain.Tri           `json:"result"`
	ReasonCodes []string             `json:"reason_codes"`
	EvaluatedAt *time.Time           `json:"evaluated_at,omitempty"`
}

// TripMessage - уведомление о новой ревизии рейса (type = trip.revised).
// Version - номер ревизии; он не убывает для рейса в пределах соединения.
// Клиент обновляет строку списка по Trip и перечитывает карточку и историю
// через GET /api/v1/trips/{id}.
type TripMessage struct {
	Type    string    `json:"type"`
	Cursor  string    `json:"cursor"`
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

// session - состояние одного соединения WebSocket: подписчик концентратора,
// арендатор ключа, курсор последнего обработанного уведомления и последние
// отправленные версии положений и рейсов, которые защищают клиента от
// регрессии версий.
type session struct {
	srv       *server
	conn      *websocket.Conn
	sub       *subscriber
	tenantID  string
	cursor    string
	positions map[string]ports.LivePosition
	trips     map[string]TripDelta
}

// handleWS обслуживает поток изменений. Без курсора клиент получает снимок,
// с известным курсором - текущее состояние изменённых после курсора
// сущностей и сообщение resumed, с неизвестным - снимок с resync = true.
// Далее передаются дельты position.delta и trip.revised. Недоступная
// подписка на ядро - 503 STREAM_UNAVAILABLE до установления соединения.
func (s *server) handleWS(w http.ResponseWriter, r *http.Request) {
	k, _ := keyFrom(r.Context())
	sub, att, err := s.hub.attach(r.URL.Query().Get("cursor"))
	if err != nil {
		s.log.Error("api: subscribe failed", "error", err)
		writeError(w, http.StatusServiceUnavailable, CodeStreamUnavailable, "change stream is unavailable")
		return
	}
	defer s.hub.detach(sub)
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{OriginPatterns: s.opts.WSOriginPatterns})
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
		positions: map[string]ports.LivePosition{},
		trips:     map[string]TripDelta{},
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
// При переполнении очереди отправляет новый снимок с resync = true; с
// периодом WSReconcileInterval сверяет отправленное состояние с ядром.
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
	list := slices.Clone(trips)
	for i, t := range list {
		if prev, ok := ss.trips[t.TripID]; ok && prev.Revision > t.Revision {
			list[i] = applyTripDelta(t, prev)
		}
		if list[i].ReasonCodes == nil {
			list[i].ReasonCodes = []string{}
		}
		ss.trips[t.TripID] = deltaFromSummary(list[i])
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
// курсора клиента, с прежним курсором клиента и завершает досылку
// сообщением resumed с текущей позицией потока. Текущее состояние ядра не
// старее любого ранее доставленного, поэтому версии у клиента не убывают.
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
		if err := ss.sendPosition(ctx, att.from, pos); err != nil {
			return err
		}
	}
	for _, id := range att.trips {
		v, ok, err := ss.srv.engine.Trip(ectx, id)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		if err := ss.sendTrip(ctx, att.from, deltaFromVerdict(v)); err != nil {
			return err
		}
	}
	ss.cursor = att.cursor
	return ss.write(ctx, ResumedMessage{Type: MessageResumed, Cursor: att.cursor})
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
		if err := ss.sendPosition(ctx, ss.cursor, p); err != nil {
			return err
		}
	}
	trips = slices.Clone(trips)
	slices.SortFunc(trips, compareTrips)
	for _, t := range trips {
		if err := ss.sendTrip(ctx, ss.cursor, deltaFromSummary(t)); err != nil {
			return err
		}
	}
	return nil
}

// deliver отправляет дельту по уведомлению ev; уведомления неизвестного
// вида, чужого арендатора и с устаревшей версией пропускаются.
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
		return ss.sendPosition(ctx, cursor, pos)
	case KindTripRevised:
		d, ok, err := ss.resolveTrip(ectx, ev.n)
		if err != nil || !ok {
			return err
		}
		return ss.sendTrip(ctx, cursor, d)
	}
	return nil
}

// resolvePosition извлекает положение из уведомления n. Положение с
// арендатором берётся из полезной нагрузки (чужой арендатор - пропуск);
// иначе положение читается у ядра по арендатору соединения.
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
	if have && pos.TenantID != "" {
		if pos.TenantID != ss.tenantID {
			return pos, false, nil
		}
		if pos.DeviceID == "" {
			pos.DeviceID = n.DeviceID
		}
		if pos.Version == 0 {
			pos.Version = n.Version
		}
		return pos, pos.DeviceID != "", nil
	}
	if n.DeviceID == "" {
		return pos, false, nil
	}
	live, ok, err := ss.srv.engine.Live(ctx, ss.tenantID, n.DeviceID)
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
func (ss *session) resolveTrip(ctx context.Context, n ports.Notification) (TripDelta, bool, error) {
	var d TripDelta
	have := false
	switch p := n.Payload.(type) {
	case domain.Verdict:
		d, have = deltaFromVerdict(p), true
	case *domain.Verdict:
		if p != nil {
			d, have = deltaFromVerdict(*p), true
		}
	case ports.TripSummary:
		d, have = deltaFromSummary(p), true
	case *ports.TripSummary:
		if p != nil {
			d, have = deltaFromSummary(*p), true
		}
	}
	if !have {
		if n.TripID == "" {
			return d, false, nil
		}
		v, ok, err := ss.srv.engine.Trip(ctx, n.TripID)
		if err != nil || !ok {
			return d, false, err
		}
		d = deltaFromVerdict(v)
	}
	if d.TripID == "" {
		d.TripID = n.TripID
	}
	if d.Revision == 0 {
		d.Revision = int(n.Version)
	}
	return d, d.TripID != "", nil
}

// sendPosition отправляет положение pos с курсором cursor, если его версия
// больше последней отправленной для устройства.
func (ss *session) sendPosition(ctx context.Context, cursor string, pos ports.LivePosition) error {
	if prev, ok := ss.positions[pos.DeviceID]; ok && pos.Version <= prev.Version {
		return nil
	}
	ss.positions[pos.DeviceID] = pos
	return ss.write(ctx, PositionMessage{Type: KindPositionDelta, Cursor: cursor, DeviceID: pos.DeviceID, Version: pos.Version, Position: pos})
}

// sendTrip отправляет изменения рейса d с курсором cursor, если номер
// ревизии больше последнего отправленного для рейса.
func (ss *session) sendTrip(ctx context.Context, cursor string, d TripDelta) error {
	if prev, ok := ss.trips[d.TripID]; ok && d.Revision <= prev.Revision {
		return nil
	}
	if d.ReasonCodes == nil {
		d.ReasonCodes = []string{}
	}
	ss.trips[d.TripID] = d
	return ss.write(ctx, TripMessage{Type: KindTripRevised, Cursor: cursor, TripID: d.TripID, Version: int64(d.Revision), Trip: d})
}

// write отправляет v как JSON-сообщение со сроком WSWriteTimeout.
func (ss *session) write(ctx context.Context, v any) error {
	wctx, cancel := context.WithTimeout(ctx, ss.srv.opts.WSWriteTimeout)
	defer cancel()
	return wsjson.Write(wctx, ss.conn, v)
}

// deltaFromVerdict возвращает изменяемые поля рейса по ревизии v.
func deltaFromVerdict(v domain.Verdict) TripDelta {
	return TripDelta{
		TripID:      v.TripID,
		PatternID:   v.PatternID,
		Revision:    v.Revision,
		Lifecycle:   v.Lifecycle,
		Status:      v.Status,
		Result:      v.Result,
		ReasonCodes: slices.Clone(v.ReasonCodes),
		EvaluatedAt: optTime(v.EvaluatedAt),
	}
}

// deltaFromSummary возвращает изменяемые поля рейса по сводке t.
func deltaFromSummary(t ports.TripSummary) TripDelta {
	return TripDelta{
		TripID:      t.TripID,
		PatternID:   t.PatternID,
		Revision:    t.Revision,
		Lifecycle:   t.Lifecycle,
		Status:      t.Status,
		Result:      t.Result,
		ReasonCodes: slices.Clone(t.ReasonCodes),
	}
}

// applyTripDelta возвращает сводку t с изменяемыми полями из d; плановые
// поля сводки сохраняются.
func applyTripDelta(t ports.TripSummary, d TripDelta) ports.TripSummary {
	t.Revision = d.Revision
	t.Lifecycle = d.Lifecycle
	t.Status = d.Status
	t.Result = d.Result
	t.ReasonCodes = slices.Clone(d.ReasonCodes)
	t.PatternID = cmp.Or(d.PatternID, t.PatternID)
	return t
}
