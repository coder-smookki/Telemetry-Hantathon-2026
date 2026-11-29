package api

import (
	"context"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"transitlab/internal/ports"
)

// Виды уведомлений ядра, передаваемые в поток WebSocket (ports.Notification.Kind):
// новое live-положение, новая ревизия рейса, данные рейса после окна
// автоматического пересчёта (волна 5) и оповещение (волна 5).
const (
	KindPositionDelta = "position.delta"
	KindTripRevised   = "trip.revised"
	KindTripPending   = ports.NotifyTripPending
	KindAlert         = ports.NotifyAlert
)

// hubEvent - уведомление ядра с порядковым номером в потоке текущей эпохи.
type hubEvent struct {
	seq uint64
	n   ports.Notification
}

// ringEntry - запись журнала уведомлений: вид, арендатор и затронутая
// сущность (устройство, рейс или оповещение). Журнал хранит только ключи, а
// не данные, потому что при продолжении по курсору клиенту отправляется
// текущее состояние сущностей.
type ringEntry struct {
	kind     string
	tenantID string
	deviceID string
	tripID   string
	alertID  string
}

// subscriber - очередь уведомлений одного соединения WebSocket. owner -
// концентратор арендатора соединения. signal будит соединение при
// переполнении очереди, пропуске уведомлений ядра или остановке потока;
// поля overflow и closed защищены мьютексом концентратора арендатора.
type subscriber struct {
	owner    *tenantHub
	epoch    string
	queue    chan hubEvent
	signal   chan struct{}
	overflow bool
	closed   bool
}

// attachment - результат подключения подписчика. cursor - позиция потока
// на момент подключения. resumed - курсор клиента from известен, devices и
// trips - сущности арендатора соединения, изменённые после него, в порядке
// первого изменения, pending - рейсы с уведомлением о данных после окна
// автоматического пересчёта, alerts - изменённые оповещения. resync -
// курсор клиента задан, но неизвестен или устарел.
type attachment struct {
	cursor  string
	from    string
	resumed bool
	resync  bool
	devices []string
	trips   []string
	pending []string
	alerts  []string
}

// hubStats - счётчики концентратора: Gaps - сколько раз обнаружен пропуск
// номеров уведомлений ядра, Lost - сколько уведомлений ядра пропущено по
// номерам, Stale - сколько уведомлений отброшено как повтор или
// уведомление старше уже обработанного.
type hubStats struct {
	Gaps  uint64
	Lost  uint64
	Stale uint64
}

// gapWarnEvery - наименьший промежуток между предупреждениями журнала о
// потерянных уведомлениях одного арендатора; пропуски между ними только
// считаются и попадают в следующее предупреждение.
const gapWarnEvery = 10 * time.Second

// hub - концентраторы уведомлений по арендаторам. У каждого арендатора
// своя подписка на ядро (ports.Engine.Subscribe с арендатором), своя эпоха,
// нумерация, журнал и подписчики: всплеск уведомлений, переполнение или
// пропуск номеров у одного арендатора не вызывает пересинхронизации у
// другого, а курсор одного арендатора не раскрывает число уведомлений
// другого. Концентратор арендатора создаётся при первом подключении его
// WebSocket; число концентраторов ограничено числом арендаторов ключей.
type hub struct {
	ctx        context.Context
	engine     ports.Engine
	now        func() time.Time
	replaySize int
	queueSize  int
	log        *slog.Logger

	mu      sync.Mutex
	tenants map[string]*tenantHub
}

// newHub создаёт концентраторы поверх engine. ctx ограничивает жизнь
// подписок, now задаёт часы для имени эпохи, replaySize - глубину журнала
// уведомлений одного арендатора, queueSize - размер очереди одного
// подписчика, log - журнал предупреждений о потерянных уведомлениях.
func newHub(ctx context.Context, engine ports.Engine, now func() time.Time, replaySize, queueSize int, log *slog.Logger) *hub {
	return &hub{ctx: ctx, engine: engine, now: now, replaySize: replaySize, queueSize: queueSize, log: log, tenants: map[string]*tenantHub{}}
}

// forTenant возвращает концентратор арендатора tenantID, создавая его при
// первом обращении.
func (h *hub) forTenant(tenantID string) *tenantHub {
	h.mu.Lock()
	defer h.mu.Unlock()
	th, ok := h.tenants[tenantID]
	if !ok {
		th = newTenantHub(h.ctx, h.engine, tenantID, h.now, h.replaySize, h.queueSize, h.log)
		h.tenants[tenantID] = th
	}
	return th
}

// attach регистрирует подписчика арендатора tenantID в концентраторе
// этого арендатора (см. tenantHub.attach).
func (h *hub) attach(from, tenantID string) (*subscriber, attachment, error) {
	return h.forTenant(tenantID).attach(from)
}

// detach удаляет подписчика из концентратора его арендатора.
func (h *hub) detach(sub *subscriber) { sub.owner.detach(sub) }

// state возвращает признаки переполнения и закрытия подписчика.
func (h *hub) state(sub *subscriber) (overflow, closed bool) { return sub.owner.state(sub) }

// resync готовит новый снимок подписчика (см. tenantHub.resync).
func (h *hub) resync(sub *subscriber) (string, bool) { return sub.owner.resync(sub) }

// snapshotStats возвращает сумму счётчиков концентраторов всех арендаторов.
func (h *hub) snapshotStats() hubStats {
	h.mu.Lock()
	list := make([]*tenantHub, 0, len(h.tenants))
	for _, th := range h.tenants {
		list = append(list, th)
	}
	h.mu.Unlock()
	var out hubStats
	for _, th := range list {
		st := th.snapshotStats()
		out.Gaps += st.Gaps
		out.Lost += st.Lost
		out.Stale += st.Stale
	}
	return out
}

// tenantHub - концентратор уведомлений одного арендатора: одна подписка на
// уведомления арендатора в ядре, нумерация уведомлений в пределах эпохи,
// кольцевой журнал последних уведомлений и раздача по очередям подписчиков
// без блокировки. Эпоха меняется при каждом перезапуске подписки, поэтому
// курсоры прежней эпохи считаются неизвестными. По номеру Seq уведомлений
// ядра концентратор обнаруживает уведомления, которые ядро не доставило
// ему из-за переполнения канала: после пропуска журнал до него
// недействителен, а все подписчики арендатора получают новый снимок.
// Предупреждение о пропуске пишется в журнал не чаще gapWarnEvery.
type tenantHub struct {
	ctx       context.Context
	engine    ports.Engine
	tenant    string
	now       func() time.Time
	queueSize int
	log       *slog.Logger

	mu         sync.Mutex
	running    bool
	generation int
	epoch      string
	seq        uint64
	engineSeq  uint64
	stats      hubStats
	ring       []ringEntry
	head       int
	count      int
	subs       map[*subscriber]struct{}
	lastWarn   time.Time
	quietGaps  uint64
}

// newTenantHub создаёт концентратор арендатора tenant поверх engine с
// параметрами newHub.
func newTenantHub(ctx context.Context, engine ports.Engine, tenant string, now func() time.Time, replaySize, queueSize int, log *slog.Logger) *tenantHub {
	return &tenantHub{
		ctx:       ctx,
		engine:    engine,
		tenant:    tenant,
		now:       now,
		queueSize: queueSize,
		log:       log,
		ring:      make([]ringEntry, replaySize),
		subs:      map[*subscriber]struct{}{},
	}
}

// startLocked подписывается на уведомления арендатора в ядре, если
// подписки нет, и начинает новую эпоху с пустым журналом. Вызывается под
// мьютексом. Ошибка подписки или отменённый контекст возвращаются без
// изменения состояния.
func (h *tenantHub) startLocked() error {
	if h.running {
		return nil
	}
	if err := h.ctx.Err(); err != nil {
		return err
	}
	ch, err := h.engine.Subscribe(h.ctx, h.tenant)
	if err != nil {
		return err
	}
	h.generation++
	h.epoch = strconv.FormatInt(h.now().UnixNano(), 36) + "g" + strconv.Itoa(h.generation)
	h.seq = 0
	h.engineSeq = 0
	h.head = 0
	h.count = 0
	h.running = true
	go h.run(ch, h.epoch)
	return nil
}

// run раздаёт уведомления из канала ядра до его закрытия или отмены
// контекста, после чего останавливает эпоху epoch.
func (h *tenantHub) run(ch <-chan ports.Notification, epoch string) {
	for {
		select {
		case <-h.ctx.Done():
			h.stop(epoch)
			return
		case n, ok := <-ch:
			if !ok {
				h.stop(epoch)
				return
			}
			h.publish(n)
		}
	}
}

// publish проверяет номер уведомления ядра, присваивает уведомлению
// следующий номер потока, записывает его в журнал и кладёт в очереди
// подписчиков. Уведомление с номером не больше уже обработанного
// отбрасывается; пропуск номеров вызывает пересинхронизацию всех
// подписчиков (gapLocked). Уведомления без номера (Seq = 0) не
// проверяются. Подписчик с полной очередью помечается переполненным и до
// пересинхронизации уведомления не получает.
func (h *tenantHub) publish(n ports.Notification) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if n.Seq != 0 {
		switch {
		case h.engineSeq != 0 && n.Seq <= h.engineSeq:
			h.stats.Stale++
			return
		case h.engineSeq != 0 && n.Seq > h.engineSeq+1:
			h.gapLocked(n.Seq - h.engineSeq - 1)
		}
		h.engineSeq = n.Seq
	}
	h.seq++
	h.ring[h.head] = entryOf(n)
	h.head = (h.head + 1) % len(h.ring)
	if h.count < len(h.ring) {
		h.count++
	}
	ev := hubEvent{seq: h.seq, n: n}
	for sub := range h.subs {
		if sub.overflow || sub.closed {
			continue
		}
		select {
		case sub.queue <- ev:
		default:
			sub.overflow = true
			wake(sub.signal)
		}
	}
}

// gapLocked обрабатывает пропуск lost уведомлений ядра: номер потока
// продвигается на одну позицию без записи и журнал очищается, поэтому ни
// один курсор, выданный до пропуска, не считается известным; каждый
// подписчик арендатора помечается переполненным и получает новый снимок.
// Предупреждение пишется не чаще gapWarnEvery и сообщает число пропусков
// без предупреждения после предыдущего. Вызывается под мьютексом.
func (h *tenantHub) gapLocked(lost uint64) {
	h.stats.Gaps++
	h.stats.Lost += lost
	h.seq++
	h.count = 0
	for sub := range h.subs {
		if sub.closed {
			continue
		}
		sub.overflow = true
		wake(sub.signal)
	}
	if h.log == nil {
		return
	}
	now := h.now()
	if !h.lastWarn.IsZero() && now.Sub(h.lastWarn) < gapWarnEvery {
		h.quietGaps++
		return
	}
	h.log.Warn("api: engine notifications lost, forcing resync", "tenant", h.tenant, "lost", lost, "after_seq", h.engineSeq,
		"subscribers", len(h.subs), "gaps_since_last_warning", h.quietGaps)
	h.lastWarn, h.quietGaps = now, 0
}

// stop завершает эпоху epoch: подписка считается остановленной, все
// подписчики помечаются закрытыми и будятся. Устаревшая эпоха игнорируется.
func (h *tenantHub) stop(epoch string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.running || h.epoch != epoch {
		return
	}
	h.running = false
	for sub := range h.subs {
		sub.closed = true
		wake(sub.signal)
	}
}

// attach регистрирует нового подписчика арендатора концентратора и
// атомарно с регистрацией определяет, можно ли продолжить поток с курсора
// клиента from: курсор должен принадлежать текущей эпохе и не выходить за
// журнал. Ошибка - подписка на ядро недоступна.
func (h *tenantHub) attach(from string) (*subscriber, attachment, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := h.startLocked(); err != nil {
		return nil, attachment{}, err
	}
	sub := &subscriber{
		owner:  h,
		epoch:  h.epoch,
		queue:  make(chan hubEvent, h.queueSize),
		signal: make(chan struct{}, 1),
	}
	h.subs[sub] = struct{}{}
	att := attachment{cursor: h.cursorLocked(), from: from}
	if from == "" {
		return sub, att, nil
	}
	devices, trips, ok := h.changesSinceLocked(from, h.tenant)
	if !ok {
		att.resync = true
		return sub, att, nil
	}
	att.resumed = true
	att.devices = devices
	att.trips = trips
	att.pending, att.alerts = h.pendingAndAlertsSinceLocked(from, h.tenant)
	return sub, att, nil
}

// entryOf возвращает запись журнала по уведомлению n: рейс уведомления о
// данных после окна пересчёта и идентификатор оповещения берутся из
// полезной нагрузки, если их нет в самом уведомлении.
func entryOf(n ports.Notification) ringEntry {
	e := ringEntry{kind: n.Kind, tenantID: n.TenantID, deviceID: n.DeviceID, tripID: n.TripID}
	switch n.Kind {
	case KindTripPending:
		if t, ok := summaryPayload(n); ok && e.tripID == "" {
			e.tripID = t.TripID
		}
	case KindAlert:
		if a, ok := alertPayload(n); ok {
			e.alertID = a.ID
		}
	}
	return e
}

// pendingAndAlertsSinceLocked возвращает рейсы арендатора tenantID с
// уведомлением о данных после окна пересчёта и изменённые оповещения из
// уведомлений после курсора cursor, в порядке первого изменения; курсор
// уже проверен changesSinceLocked. Вызывается под мьютексом.
func (h *tenantHub) pendingAndAlertsSinceLocked(cursor, tenantID string) (pending, alerts []string) {
	_, seqText, _ := strings.Cut(cursor, ".")
	from, err := strconv.ParseUint(seqText, 10, 64)
	if err != nil || from > h.seq || h.seq-from > uint64(h.count) {
		return nil, nil
	}
	seenTrip := map[string]bool{}
	seenAlert := map[string]bool{}
	for i := int(h.seq - from); i >= 1; i-- {
		e := h.ring[(h.head-i+len(h.ring))%len(h.ring)]
		if e.tenantID != "" && e.tenantID != tenantID {
			continue
		}
		switch {
		case e.kind == KindTripPending && e.tripID != "" && !seenTrip[e.tripID]:
			seenTrip[e.tripID] = true
			pending = append(pending, e.tripID)
		case e.kind == KindAlert && e.alertID != "" && !seenAlert[e.alertID]:
			seenAlert[e.alertID] = true
			alerts = append(alerts, e.alertID)
		}
	}
	return pending, alerts
}

// detach удаляет подписчика.
func (h *tenantHub) detach(sub *subscriber) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.subs, sub)
}

// state возвращает признаки переполнения и закрытия подписчика.
func (h *tenantHub) state(sub *subscriber) (overflow, closed bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return sub.overflow, sub.closed
}

// snapshotStats возвращает копию счётчиков концентратора.
func (h *tenantHub) snapshotStats() hubStats {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.stats
}

// resync очищает очередь переполненного подписчика, снимает признак
// переполнения и возвращает текущую позицию потока для нового снимка;
// второе значение false, если подписчик закрыт.
func (h *tenantHub) resync(sub *subscriber) (string, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if sub.closed {
		return "", false
	}
	for len(sub.queue) > 0 {
		<-sub.queue
	}
	sub.overflow = false
	return h.cursorLocked(), true
}

// cursorLocked возвращает курсор текущей позиции потока "эпоха.номер".
func (h *tenantHub) cursorLocked() string {
	return formatCursor(h.epoch, h.seq)
}

// changesSinceLocked возвращает устройства и рейсы арендатора tenantID
// (и записи без арендатора, которые соединение проверяет по ядру) из
// уведомлений после курсора cursor; ok = false, если курсор не
// разбирается, относится к другой эпохе, опережает поток или старше
// журнала.
func (h *tenantHub) changesSinceLocked(cursor, tenantID string) (devices, trips []string, ok bool) {
	epoch, seqText, found := strings.Cut(cursor, ".")
	if !found || epoch != h.epoch {
		return nil, nil, false
	}
	from, err := strconv.ParseUint(seqText, 10, 64)
	if err != nil || from > h.seq || h.seq-from > uint64(h.count) {
		return nil, nil, false
	}
	seenDevice := map[string]bool{}
	seenTrip := map[string]bool{}
	for i := int(h.seq - from); i >= 1; i-- {
		e := h.ring[(h.head-i+len(h.ring))%len(h.ring)]
		if e.tenantID != "" && e.tenantID != tenantID {
			continue
		}
		switch {
		case e.kind == KindPositionDelta && e.deviceID != "" && !seenDevice[e.deviceID]:
			seenDevice[e.deviceID] = true
			devices = append(devices, e.deviceID)
		case e.kind == KindTripRevised && e.tripID != "" && !seenTrip[e.tripID]:
			seenTrip[e.tripID] = true
			trips = append(trips, e.tripID)
		}
	}
	return devices, trips, true
}

// formatCursor кодирует позицию потока seq эпохи epoch.
func formatCursor(epoch string, seq uint64) string {
	return epoch + "." + strconv.FormatUint(seq, 10)
}

// wake неблокирующе сигналит в канал ёмкости 1.
func wake(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}
