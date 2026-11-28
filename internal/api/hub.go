package api

import (
	"context"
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

// ringEntry - запись журнала уведомлений: вид и затронутая сущность. Журнал
// хранит только ключи, а не данные, потому что при продолжении по курсору
// клиенту отправляется текущее состояние сущностей.
type ringEntry struct {
	kind     string
	deviceID string
	tripID   string
}

// subscriber - очередь уведомлений одного соединения WebSocket. signal
// будит соединение при переполнении очереди или остановке потока; поля
// overflow и closed защищены мьютексом концентратора.
type subscriber struct {
	epoch    string
	queue    chan hubEvent
	signal   chan struct{}
	overflow bool
	closed   bool
}

// attachment - результат подключения подписчика. cursor - позиция потока
// на момент подключения. resumed - курсор клиента from известен, devices и
// trips - сущности, изменённые после него, в порядке первого изменения.
// resync - курсор клиента задан, но неизвестен или устарел.
type attachment struct {
	cursor  string
	from    string
	resumed bool
	resync  bool
	devices []string
	trips   []string
}

// hub - концентратор уведомлений: одна подписка на ядро, нумерация
// уведомлений в пределах эпохи, кольцевой журнал последних уведомлений и
// раздача по очередям подписчиков без блокировки. Эпоха меняется при каждом
// перезапуске подписки, поэтому курсоры прежней эпохи считаются
// неизвестными.
type hub struct {
	ctx       context.Context
	engine    ports.Engine
	now       func() time.Time
	queueSize int

	mu         sync.Mutex
	running    bool
	generation int
	epoch      string
	seq        uint64
	ring       []ringEntry
	head       int
	count      int
	subs       map[*subscriber]struct{}
}

// newHub создаёт концентратор поверх engine. ctx ограничивает жизнь
// подписки, now задаёт часы для имени эпохи, replaySize - глубину журнала
// уведомлений, queueSize - размер очереди одного подписчика.
func newHub(ctx context.Context, engine ports.Engine, now func() time.Time, replaySize, queueSize int) *hub {
	return &hub{
		ctx:       ctx,
		engine:    engine,
		now:       now,
		queueSize: queueSize,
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

// publish присваивает уведомлению следующий номер, записывает его в журнал
// и кладёт в очереди подписчиков. Подписчик с полной очередью помечается
// переполненным и до пересинхронизации уведомления не получает.
func (h *hub) publish(n ports.Notification) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.seq++
	h.ring[h.head] = ringEntry{kind: n.Kind, deviceID: n.DeviceID, tripID: n.TripID}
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

// attach регистрирует нового подписчика и атомарно с регистрацией
// определяет, можно ли продолжить поток с курсора клиента from: курсор
// должен принадлежать текущей эпохе и не выходить за журнал. Ошибка -
// подписка на ядро недоступна.
func (h *hub) attach(from string) (*subscriber, attachment, error) {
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
	devices, trips, ok := h.changesSinceLocked(from)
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

// changesSinceLocked возвращает устройства и рейсы из уведомлений после
// курсора cursor; ok = false, если курсор не разбирается, относится к
// другой эпохе, опережает поток или старше журнала.
func (h *hub) changesSinceLocked(cursor string) (devices, trips []string, ok bool) {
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
