package engine

import (
	"context"

	"transitlab/internal/ports"
)

// Subscribe реализует ports.Engine: регистрирует подписчика и возвращает
// буферизованный канал уведомлений, который закрывается после отмены ctx.
// Медленный подписчик не блокирует ядро: при переполнении канала
// уведомление не доставляется и учитывается в DroppedNotifications; клиент
// восстанавливает состояние по снимку (Trips, Fleet).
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

// publish рассылает уведомления всем подписчикам в переданном порядке без
// блокировки.
func (e *Engine) publish(notes []ports.Notification) {
	if len(notes) == 0 {
		return
	}
	e.subMu.Lock()
	defer e.subMu.Unlock()
	for _, n := range notes {
		for _, ch := range e.subs {
			select {
			case ch <- n:
			default:
				e.dropped++
			}
		}
	}
}
