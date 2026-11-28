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

// Виды уведомлений ядра, передаваемые в поток WebSocket (ports.Notification.Kind).
const (
	KindPositionDelta = "position.delta"
	KindTripRevised   = "trip.revised"
)

// hubEvent - уведомление ядра с порядковым номером в потоке текущей эпохи.
type hubEvent struct {
	seq uint64
	n   ports.Notification
}

// ringEntry - запись журнала уведомлений: вид, арендатор и затронутая
// сущность. Журнал хранит только ключи, а не данные, потому что при
// продолжении по курсору клиенту отправляется текущее состояние сущностей.
type ringEntry struct {
	kind     string
	tenantID string
	deviceID string
	tripID   string
}

// subscriber - очередь уведомлений одного соединения WebSocket. signal
// будит соединение при переполнении очереди, пропуске уведомлений ядра или
// остановке потока; поля overflow и closed защищены мьютексом
// концентратора.
type subscriber struct {
	epoch    string
	queue    chan hubEvent
	signal   chan struct{}
	overflow bool
	closed   bool
}

// attachment - результат подключения подписчика. cursor - позиция потока
// на момент подключения. resumed - курсор клиента from известен, devices и
// trips - сущности арендатора соединения, изменённые после него, в порядке
// первого изменения. resync - курсор клиента задан, но неизвестен или
// устарел.
type attachment struct {
	cursor  string
	from    string
	resumed bool
	resync  bool
	devices []string
	trips   []string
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

// hub - концентратор уведомлений: одна подписка на ядро, нумерация
// уведомлений в пределах эпохи, кольцевой журнал последних уведомлений и
// раздача по очередям подписчиков без блокировки. Эпоха меняется при каждом
// перезапуске подписки, поэтому курсоры прежней эпохи считаются
// неизвестными. По номеру Seq уведомлений ядра концентратор обнаруживает
// уведомления, которые ядро не доставило ему из-за переполнения канала:
// после пропуска журнал до него недействителен, а все подписчики получают
// новый снимок.
type hub struct {
	ctx       context.Context
	engine    ports.Engine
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
}

// newHub создаёт концентратор поверх engine. ctx ограничивает жизнь
// подписки, now задаёт часы для имени эпохи, replaySize - глубину журнала
// уведомлений, queueSize - размер очереди одного подписчика, log - журнал
// предупреждений о потерянных уведомлениях.
func newHub(ctx context.Context, engine ports.Engine, now func() time.Time, replaySize, queueSize int, log *slog.Logger) *hub {
	return &hub{
		ctx:       ctx,
		engine:    engine,
		now:       now,
		queueSize: queueSize,
		log:       log,
		ring:      make([]ringEntry, replaySize),
		subs:      map[*subscriber]struct{}{},
	}
}

// startLocked подписывается на ядро, если подписки нет, и начинает новую
// эпоху с пустым журналом. Вызывается под мьютексом. Ошибка подписки или
// отменённый контекст возвращаются без изменения состояния.
func (h *hub) startLocked() error {
	if h.running {
		return nil
	}
	if err := h.ctx.Err(); err != nil {
		return err
	}
	ch, err := h.engine.Subscribe(h.ctx)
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
func (h *hub) run(ch <-chan ports.Notification, epoch string) {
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
func (h *hub) publish(n ports.Notification) {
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
	h.ring[h.head] = ringEntry{kind: n.Kind, tenantID: n.TenantID, deviceID: n.DeviceID, tripID: n.TripID}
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
// подписчик помечается переполненным и получает новый снимок. Вызывается
// под мьютексом.
func (h *hub) gapLocked(lost uint64) {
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
	if h.log != nil {
		h.log.Warn("api: engine notifications lost, forcing resync", "lost", lost, "after_seq", h.engineSeq, "subscribers", len(h.subs))
	}
}

// stop завершает эпоху epoch: подписка считается остановленной, все
// подписчики помечаются закрытыми и будятся. Устаревшая эпоха игнорируется.
func (h *hub) stop(epoch string) {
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

// attach регистрирует нового подписчика арендатора tenantID и атомарно с
// регистрацией определяет, можно ли продолжить поток с курсора клиента
// from: курсор должен принадлежать текущей эпохе и не выходить за журнал.
// Ошибка - подписка на ядро недоступна.
func (h *hub) attach(from, tenantID string) (*subscriber, attachment, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := h.startLocked(); err != nil {
		return nil, attachment{}, err
	}
	sub := &subscriber{
		epoch:  h.epoch,
		queue:  make(chan hubEvent, h.queueSize),
		signal: make(chan struct{}, 1),
	}
	h.subs[sub] = struct{}{}
	att := attachment{cursor: h.cursorLocked(), from: from}
	if from == "" {
		return sub, att, nil
	}
	devices, trips, ok := h.changesSinceLocked(from, tenantID)
	if !ok {
		att.resync = true
		return sub, att, nil
	}
	att.resumed = true
	att.devices = devices
	att.trips = trips
	return sub, att, nil
}

// detach удаляет подписчика.
func (h *hub) detach(sub *subscriber) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.subs, sub)
}

// state возвращает признаки переполнения и закрытия подписчика.
func (h *hub) state(sub *subscriber) (overflow, closed bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return sub.overflow, sub.closed
}

// snapshotStats возвращает копию счётчиков концентратора.
func (h *hub) snapshotStats() hubStats {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.stats
}

// resync очищает очередь переполненного подписчика, снимает признак
// переполнения и возвращает текущую позицию потока для нового снимка;
// второе значение false, если подписчик закрыт.
func (h *hub) resync(sub *subscriber) (string, bool) {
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
func (h *hub) cursorLocked() string {
	return formatCursor(h.epoch, h.seq)
}

// changesSinceLocked возвращает устройства и рейсы арендатора tenantID
// (и записи без арендатора, которые соединение проверяет по ядру) из
// уведомлений после курсора cursor; ok = false, если курсор не
// разбирается, относится к другой эпохе, опережает поток или старше
// журнала.
func (h *hub) changesSinceLocked(cursor, tenantID string) (devices, trips []string, ok bool) {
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
