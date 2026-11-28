package engine

import (
	"context"

	"transitlab/internal/ports"
)

// subscription - подписчик уведомлений одного арендатора: арендатор и
// буферизованный канал.
type subscription struct {
	tenant string
	ch     chan ports.Notification
}

// Subscribe реализует ports.Engine: регистрирует подписчика уведомлений
// арендатора tenantID и возвращает буферизованный канал, который
// закрывается после отмены ctx. Уведомления других арендаторов в канал не
// попадают. Медленный подписчик не блокирует ядро: при переполнении канала
// уведомление не доставляется и учитывается в DroppedNotifications, а
// подписчик видит пропуск в Seq следующего уведомления своего арендатора и
// восстанавливает состояние по снимку (Trips, Fleet).
func (e *Engine) Subscribe(ctx context.Context, tenantID string) (<-chan ports.Notification, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ch := make(chan ports.Notification, e.notifyBuf)
	e.subMu.Lock()
	id := e.nextSub
	e.nextSub++
	e.subs[id] = subscription{tenant: tenantID, ch: ch}
	e.subMu.Unlock()
	go func() {
		<-ctx.Done()
		e.subMu.Lock()
		delete(e.subs, id)
		close(ch)
		e.subMu.Unlock()
	}()
	return ch, nil
}

// publish присваивает уведомлениям следующие номера Seq их арендатора
// (уведомление без арендатора относится к арендатору плана) и рассылает
// их подписчикам этого арендатора в переданном порядке без блокировки.
// Номер растёт на 1 с каждым уведомлением арендатора независимо от числа
// подписчиков, поэтому подписчик, которому не доставлено уведомление,
// видит пропуск номера, а уведомления других арендаторов номеров не
// сдвигают.
func (e *Engine) publish(notes []ports.Notification) {
	if len(notes) == 0 {
		return
	}
	e.subMu.Lock()
	defer e.subMu.Unlock()
	for _, n := range notes {
		if n.TenantID == "" {
			n.TenantID = e.tenant
		}
		e.seqs[n.TenantID]++
		n.Seq = e.seqs[n.TenantID]
		for _, sub := range e.subs {
			if sub.tenant != n.TenantID {
				continue
			}
			select {
			case sub.ch <- n:
			default:
				e.dropped++
			}
		}
	}
}

// LastSeq возвращает номер последнего опубликованного уведомления
// арендатора tenantID (0 - уведомлений не было).
func (e *Engine) LastSeq(tenantID string) uint64 {
	e.subMu.Lock()
	defer e.subMu.Unlock()
	return e.seqs[tenantID]
}
