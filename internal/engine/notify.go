package engine

import (
	"context"

	"transitlab/internal/ports"
)

// Subscribe реализует ports.Engine: регистрирует подписчика и возвращает
// буферизованный канал уведомлений, который закрывается после отмены ctx.
// Медленный подписчик не блокирует ядро: при переполнении канала
// уведомление не доставляется и учитывается в DroppedNotifications, а
// подписчик видит пропуск в Seq следующего уведомления и восстанавливает
// состояние по снимку (Trips, Fleet).
func (e *Engine) Subscribe(ctx context.Context) (<-chan ports.Notification, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ch := make(chan ports.Notification, e.notifyBuf)
	e.subMu.Lock()
	id := e.nextSub
	e.nextSub++
	e.subs[id] = ch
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

// publish присваивает уведомлениям следующие номера Seq ядра и рассылает их
// всем подписчикам в переданном порядке без блокировки. Номер растёт на 1 с
// каждым уведомлением независимо от числа подписчиков, поэтому подписчик,
// которому не доставлено уведомление, видит пропуск номера.
func (e *Engine) publish(notes []ports.Notification) {
	if len(notes) == 0 {
		return
	}
	e.subMu.Lock()
	defer e.subMu.Unlock()
	for _, n := range notes {
		e.seq++
		n.Seq = e.seq
		for _, ch := range e.subs {
			select {
			case ch <- n:
			default:
				e.dropped++
			}
		}
	}
}

// LastSeq возвращает номер последнего опубликованного уведомления (0 -
// уведомлений не было).
func (e *Engine) LastSeq() uint64 {
	e.subMu.Lock()
	defer e.subMu.Unlock()
	return e.seq
}
