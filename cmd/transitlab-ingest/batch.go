package main

import (
	"context"
	"sync"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/ports"
	"transitlab/internal/store/postgres"
)

// ledgerKey - ключ журнала дедупликации (арендатор, источник, событие).
type ledgerKey struct {
	tenant, source, event string
}

// prerecordedResult - итог записи сообщения пачки в журнал: хеш payload,
// результат и запись журнала.
type prerecordedResult struct {
	sha     string
	outcome ports.LedgerOutcome
	entry   ports.LedgerEntry
}

// prerecorded - итоги RecordBatch одной пачки, которые ядро получает через
// batchLedger вместо повторной записи: очереди итогов по ключу в порядке
// пачки и множество ключей, чьи наблюдения уже сохранены в той же
// транзакции. Безопасен для конкурентного использования.
type prerecorded struct {
	mu      sync.Mutex
	results map[ledgerKey][]prerecordedResult
	stored  map[ledgerKey]bool
	total   int
	claimed int
}

type prerecordedCtxKey struct{}

// newPrerecorded собирает итоги results пачки items (в порядке items).
func newPrerecorded(items []postgres.LedgerItem, results []postgres.LedgerResult) *prerecorded {
	p := &prerecorded{results: map[ledgerKey][]prerecordedResult{}, stored: map[ledgerKey]bool{}, total: len(items)}
	for i, it := range items {
		k := keyOf(it.Observation)
		p.results[k] = append(p.results[k], prerecordedResult{sha: it.PayloadSHA256, outcome: results[i].Outcome, entry: results[i].Entry})
		if results[i].Outcome == ports.LedgerNew {
			p.stored[k] = true
		}
	}
	return p
}

// withPrerecorded возвращает контекст с итогами пачки p.
func withPrerecorded(ctx context.Context, p *prerecorded) context.Context {
	return context.WithValue(ctx, prerecordedCtxKey{}, p)
}

// prerecordedFrom возвращает итоги пачки из ctx или nil.
func prerecordedFrom(ctx context.Context) *prerecorded {
	p, _ := ctx.Value(prerecordedCtxKey{}).(*prerecorded)
	return p
}

// take выдаёт первый невыданный итог ключа k с хешем sha; false, если такого
// нет (ядро разобрало сообщение иначе, чем рабочий процесс).
func (p *prerecorded) take(k ledgerKey, sha string) (prerecordedResult, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	q := p.results[k]
	for i, r := range q {
		if r.sha == sha {
			p.results[k] = append(q[:i:i], q[i+1:]...)
			p.claimed++
			return r, true
		}
	}
	return prerecordedResult{}, false
}

// isStored сообщает, сохранено ли наблюдение ключа k в транзакции пачки.
func (p *prerecorded) isStored(k ledgerKey) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.stored[k]
}

// unclaimed возвращает число итогов пачки, которые ядро не забрало.
func (p *prerecorded) unclaimed() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.total - p.claimed
}

// keyOf возвращает ключ журнала наблюдения o.
func keyOf(o domain.Observation) ledgerKey {
	return ledgerKey{o.TenantID, o.SourceID, o.EventID}
}

// batchLedger - ports.Ledger ядра в рабочем процессе: для сообщения пачки,
// уже записанной RecordBatch (итоги в контексте), возвращает её итог без
// новой транзакции; иначе пишет через Store.Record.
type batchLedger struct {
	st *postgres.Store
}

// Record реализует ports.Ledger.
func (l batchLedger) Record(ctx context.Context, obs domain.Observation, payloadSHA256 string, raw []byte) (ports.LedgerOutcome, ports.LedgerEntry, error) {
	if p := prerecordedFrom(ctx); p != nil {
		if r, ok := p.take(keyOf(obs), payloadSHA256); ok {
			return r.outcome, r.entry, nil
		}
	}
	return l.st.Record(ctx, obs, payloadSHA256, raw)
}

// batchObservations - ports.ObservationStore ядра в рабочем процессе:
// Append пропускает наблюдения, уже сохранённые в транзакции пачки, и
// передаёт остальные в Store.Append; Range читает из Store.
type batchObservations struct {
	st *postgres.Store
}

// Append реализует ports.ObservationStore.
func (o batchObservations) Append(ctx context.Context, obs []domain.Observation) error {
	p := prerecordedFrom(ctx)
	rest := make([]domain.Observation, 0, len(obs))
	for _, x := range obs {
		if p != nil && p.isStored(keyOf(x)) {
			continue
		}
		rest = append(rest, x)
	}
	if len(rest) == 0 {
		return nil
	}
	return o.st.Append(ctx, rest)
}

// Range реализует ports.ObservationStore.
func (o batchObservations) Range(ctx context.Context, tenantID, deviceID string, from, to time.Time) ([]domain.Observation, error) {
	return o.st.Range(ctx, tenantID, deviceID, from, to)
}
