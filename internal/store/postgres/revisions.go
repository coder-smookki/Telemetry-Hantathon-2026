package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"transitlab/internal/domain"
	"transitlab/internal/ports"
)

// TopicTripRevised - тема outbox, в которую Commit пишет уведомление о новой
// ревизии вердикта; payload - ports.Notification с Kind "trip.revised",
// TenantID арендатора вердикта, TripID, Version = номер ревизии и сводкой
// ревизии в Payload. Тройка (TenantID, TripID, Version) - ключ устранения
// повторов у получателей.
const TopicTripRevised = "trip.revised"

const insertRevisionSQL = `
INSERT INTO verdict_revisions (tenant_id, trip_id, revision, supersedes, lifecycle, status, result, input_revision,
    evaluated_at, change_reason, payload, manual_result, auto_result, decided_by)
SELECT $11::text, $1::text, $2::int, $3::int, $4::text, $5::text, $6::text, $7::bigint, $8::timestamptz, $9::text, $10::jsonb,
    $12::text, $13::text, $14::text
WHERE $3::int IS NULL OR EXISTS (
    SELECT 1 FROM verdict_revisions WHERE tenant_id = $11::text AND trip_id = $1::text AND revision = $3::int)
ON CONFLICT (tenant_id, trip_id, revision) DO NOTHING`

const insertOutboxSQL = `INSERT INTO outbox (topic, payload) VALUES ($1, $2::jsonb)`

const selectLatestRevisionSQL = `
SELECT payload FROM verdict_revisions WHERE tenant_id = $1 AND trip_id = $2 ORDER BY revision DESC LIMIT 1`

const selectRevisionHistorySQL = `
SELECT payload FROM verdict_revisions WHERE tenant_id = $1 AND trip_id = $2 ORDER BY revision`

// revisionNotice - сводка ревизии в уведомлении trip.revised.
type revisionNotice struct {
	TripID       string               `json:"trip_id"`
	TenantID     string               `json:"tenant_id,omitempty"`
	VehicleID    string               `json:"vehicle_id,omitempty"`
	Revision     int                  `json:"revision"`
	Supersedes   *int                 `json:"supersedes,omitempty"`
	Lifecycle    domain.Lifecycle     `json:"lifecycle"`
	Status       domain.VerdictStatus `json:"status"`
	Result       domain.Tri           `json:"result"`
	ReasonCodes  []string             `json:"reason_codes"`
	ChangeReason string               `json:"change_reason,omitempty"`
	EvaluatedAt  time.Time            `json:"evaluated_at"`
}

// Commit реализует ports.RevisionStore: в одной транзакции сохраняет v как
// ревизию expectedLatest+1 цепочки (v.TenantID, v.TripID) с Supersedes =
// expectedLatest (nil для первой) и пишет уведомление TopicTripRevised в
// outbox. Номер принимается, только если последняя сохранённая ревизия
// цепочки равна expectedLatest (0 - ревизий нет); иначе возвращается
// ошибка, оборачивающая ports.ErrRevisionConflict, и ничего не сохраняется.
// Из конкурентных Commit с одним expectedLatest успешен ровно один.
// Возвращает сохранённую ревизию; прошлые ревизии неизменяемы (запрет
// UPDATE и DELETE в базе). Ручное решение диспетчера (Manual) хранится в
// payload и в столбцах manual_result, auto_result и decided_by.
// ErrInvalidInput - при пустых TenantID или TripID, отрицательном
// expectedLatest, недопустимых Lifecycle, Status или Result, при статусе
// FINAL с результатом UNKNOWN и при ручном решении, не совпадающем с
// итогом или без автора и автоматического итога.
func (s *Store) Commit(ctx context.Context, v domain.Verdict, expectedLatest int) (domain.Verdict, error) {
	if err := validateVerdict(v, expectedLatest); err != nil {
		return domain.Verdict{}, err
	}
	v.Revision = expectedLatest + 1
	v.Supersedes = nil
	if expectedLatest > 0 {
		prev := expectedLatest
		v.Supersedes = &prev
	}
	payload, err := json.Marshal(v)
	if err != nil {
		return domain.Verdict{}, fmt.Errorf("postgres: encode verdict %s: %w", v.TripID, err)
	}
	notice, err := json.Marshal(ports.Notification{
		Kind:     TopicTripRevised,
		TenantID: v.TenantID,
		TripID:   v.TripID,
		Version:  int64(v.Revision),
		Payload: revisionNotice{
			TripID:       v.TripID,
			TenantID:     v.TenantID,
			VehicleID:    v.VehicleID,
			Revision:     v.Revision,
			Supersedes:   v.Supersedes,
			Lifecycle:    v.Lifecycle,
			Status:       v.Status,
			Result:       v.Result,
			ReasonCodes:  v.ReasonCodes,
			ChangeReason: v.ChangeReason,
			EvaluatedAt:  v.EvaluatedAt.UTC(),
		},
	})
	if err != nil {
		return domain.Verdict{}, fmt.Errorf("postgres: encode notification %s: %w", v.TripID, err)
	}
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		manual, auto, by := manualColumns(v)
		tag, err := tx.Exec(ctx, insertRevisionSQL,
			v.TripID, v.Revision, v.Supersedes, string(v.Lifecycle), string(v.Status), string(v.Result),
			v.InputRevision, v.EvaluatedAt.UTC(), v.ChangeReason, payload, v.TenantID, manual, auto, by)
		if err != nil {
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "23503" {
				return ports.ErrRevisionConflict
			}
			return fmt.Errorf("insert revision: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return ports.ErrRevisionConflict
		}
		if _, err := tx.Exec(ctx, insertOutboxSQL, TopicTripRevised, notice); err != nil {
			return fmt.Errorf("insert outbox: %w", err)
		}
		return nil
	})
	if err != nil {
		return domain.Verdict{}, fmt.Errorf("postgres: commit trip %s revision %d: %w", v.TripID, v.Revision, err)
	}
	return v, nil
}

// Latest реализует ports.RevisionStore: возвращает ревизию рейса tripID
// арендатора tenantID с наибольшим номером в том виде, в котором её сохранил
// Commit; второе значение false, если ревизий нет.
func (s *Store) Latest(ctx context.Context, tenantID, tripID string) (domain.Verdict, bool, error) {
	var payload []byte
	err := s.pool.QueryRow(ctx, selectLatestRevisionSQL, tenantID, tripID).Scan(&payload)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Verdict{}, false, nil
	}
	if err != nil {
		return domain.Verdict{}, false, fmt.Errorf("postgres: latest revision %s: %w", tripID, err)
	}
	var v domain.Verdict
	if err := json.Unmarshal(payload, &v); err != nil {
		return domain.Verdict{}, false, fmt.Errorf("postgres: decode revision %s: %w", tripID, err)
	}
	return v, true, nil
}

// History реализует ports.RevisionStore: возвращает все ревизии рейса
// tripID арендатора tenantID по возрастанию номера; пустой список, если
// ревизий нет.
func (s *Store) History(ctx context.Context, tenantID, tripID string) ([]domain.Verdict, error) {
	rows, err := s.pool.Query(ctx, selectRevisionHistorySQL, tenantID, tripID)
	if err != nil {
		return nil, fmt.Errorf("postgres: revision history %s: %w", tripID, err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (domain.Verdict, error) {
		var payload []byte
		if err := row.Scan(&payload); err != nil {
			return domain.Verdict{}, err
		}
		var v domain.Verdict
		err := json.Unmarshal(payload, &v)
		return v, err
	})
	if err != nil {
		return nil, fmt.Errorf("postgres: revision history %s: %w", tripID, err)
	}
	return out, nil
}

// validateVerdict проверяет вердикт v и ожидаемую ревизию expectedLatest до
// обращения к базе; повторяет ограничения схемы verdict_revisions, чтобы
// ошибка содержала понятную причину. Возвращает ErrInvalidInput.
func validateVerdict(v domain.Verdict, expectedLatest int) error {
	switch {
	case v.TripID == "":
		return invalid("empty trip_id")
	case v.TenantID == "":
		return invalid("trip %s: empty tenant_id", v.TripID)
	case expectedLatest < 0:
		return invalid("trip %s: negative expected revision %d", v.TripID, expectedLatest)
	}
	switch v.Lifecycle {
	case domain.LifecycleScheduled, domain.LifecycleInProgress, domain.LifecycleFinished:
	default:
		return invalid("trip %s: unknown lifecycle %q", v.TripID, v.Lifecycle)
	}
	switch v.Status {
	case domain.StatusProvisional, domain.StatusFinal:
	default:
		return invalid("trip %s: unknown status %q", v.TripID, v.Status)
	}
	switch v.Result {
	case domain.TriPass, domain.TriFail, domain.TriUnknown:
	default:
		return invalid("trip %s: unknown result %q", v.TripID, v.Result)
	}
	if v.Status == domain.StatusFinal && v.Result == domain.TriUnknown {
		return invalid("trip %s: FINAL verdict must be PASS or FAIL", v.TripID)
	}
	if m := v.Manual; m != nil {
		switch {
		case m.Result != domain.TriPass && m.Result != domain.TriFail:
			return invalid("trip %s: manual result must be PASS or FAIL", v.TripID)
		case m.Result != v.Result:
			return invalid("trip %s: result %s differs from the manual decision %s", v.TripID, v.Result, m.Result)
		case m.DecidedBy == "" || v.AutoResult == "":
			return invalid("trip %s: manual decision needs decided_by and auto_result", v.TripID)
		}
	}
	return nil
}

// manualColumns возвращает значения столбцов ручного решения ревизии v:
// итог диспетчера, автоматический итог и автора; nil, если решения нет.
func manualColumns(v domain.Verdict) (manual, auto, by *string) {
	if v.Manual == nil {
		return nil, nil, nil
	}
	r, a, d := string(v.Manual.Result), string(v.AutoResult), v.Manual.DecidedBy
	return &r, &a, &d
}
