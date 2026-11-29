package e2e

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"transitlab/internal/api"
	"transitlab/internal/domain"
	"transitlab/internal/ports"
)

// Ожидание завершения рейсов рабочим процессом в режиме брокера по
// умолчанию: период опроса, тишина (сколько состояние рейсов не должно
// меняться) и предельное время.
const (
	DefaultSettlePoll    = time.Second
	DefaultSettleQuiet   = 5 * time.Second
	DefaultSettleTimeout = 3 * time.Minute
)

// ErrNotSettled возвращается AdvanceOrSettle, если в режиме брокера рейсы
// не завершены рабочим процессом или их ревизии продолжают меняться к
// концу предельного времени ожидания.
var ErrNotSettled = errors.New("e2e: trips are not settled by the ingest worker")

// Settle - настройки ожидания в режиме брокера: Poll - период опроса
// списка рейсов, Quiet - сколько времени состояние всех рейсов (жизненный
// цикл, статус, номер ревизии) не должно меняться, Timeout - предельное
// время ожидания (нулевые значения - значения по умолчанию).
type Settle struct {
	Poll    time.Duration
	Quiet   time.Duration
	Timeout time.Duration
}

// AdvanceOutcome - итог перевода рейсов в FINISHED: ответ Advance (в
// режиме брокера пустой), признак режима брокера (рейсы завершает рабочий
// процесс приёма) и время ожидания их завершения.
type AdvanceOutcome struct {
	Result   api.AdvanceResult
	BusMode  bool
	SettledS float64
}

// AdvanceOrSettle переводит рейсы в FINISHED на момент asOf (Advance).
// Если сервис отвечает 409 (режим брокера: рейсы завершает рабочий процесс
// transitlab-ingest, а Advance в API не выполняется), клиент ждёт, пока все
// рейсы списка не станут FINISHED с окончательной ревизией и их состояние
// не перестанет меняться в течение s.Quiet: так обработаны и поздние
// сообщения потока сырья. ErrNotSettled - условие не выполнено за
// s.Timeout; другие ошибки Advance и чтения списка возвращаются как есть.
func (c *Client) AdvanceOrSettle(ctx context.Context, asOf time.Time, s Settle) (AdvanceOutcome, error) {
	res, err := c.Advance(ctx, asOf)
	var se *StatusError
	if err == nil || !errors.As(err, &se) || se.Status != http.StatusConflict {
		return AdvanceOutcome{Result: res}, err
	}
	started := time.Now()
	if err := c.settle(ctx, s); err != nil {
		return AdvanceOutcome{BusMode: true}, err
	}
	return AdvanceOutcome{Result: api.AdvanceResult{Revised: []string{}}, BusMode: true, SettledS: time.Since(started).Seconds()}, nil
}

// settle опрашивает список рейсов до выполнения условия AdvanceOrSettle.
func (c *Client) settle(ctx context.Context, s Settle) error {
	if s.Poll <= 0 {
		s.Poll = DefaultSettlePoll
	}
	if s.Quiet <= 0 {
		s.Quiet = DefaultSettleQuiet
	}
	if s.Timeout <= 0 {
		s.Timeout = DefaultSettleTimeout
	}
	deadline := time.Now().Add(s.Timeout)
	var last map[string]string
	var stableSince time.Time
	for {
		trips, err := c.Trips(ctx)
		if err != nil {
			return err
		}
		state, done := tripsState(trips)
		now := time.Now()
		switch {
		case !done:
			last, stableSince = nil, time.Time{}
		case last == nil || !sameState(last, state):
			last, stableSince = state, now
		case now.Sub(stableSince) >= s.Quiet:
			return nil
		}
		if now.After(deadline) {
			return fmt.Errorf("%w after %v: %d trips, finished %v", ErrNotSettled, s.Timeout, len(trips), done)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(s.Poll):
		}
	}
}

// tripsState возвращает состояние каждого рейса (жизненный цикл, статус,
// ревизия) и признак, что все рейсы завершены с окончательной ревизией и
// список не пуст.
func tripsState(trips []ports.TripSummary) (map[string]string, bool) {
	state := make(map[string]string, len(trips))
	done := len(trips) > 0
	for _, t := range trips {
		state[t.TripID] = fmt.Sprintf("%s/%s/%d", t.Lifecycle, t.Status, t.Revision)
		if t.Lifecycle != domain.LifecycleFinished || t.Status != domain.StatusFinal {
			done = false
		}
	}
	return state, done
}

// sameState сообщает, совпадают ли состояния рейсов a и b.
func sameState(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}
