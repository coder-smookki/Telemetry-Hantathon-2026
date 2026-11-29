package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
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

// ErrChainLink оборачивает ошибку Commit, если база отклонила ревизию из-за
// несовпадения prev_sha256 с content_sha256 предыдущей ревизии (запись в
// обход хранилища или ревизия другого процесса без хеш-цепочки).
var ErrChainLink = errors.New("postgres: revision chain link does not match the previous revision")

// SQLSTATE ошибок проверки новой ревизии в базе (transitlab_revision_guard,
// миграция 0005): предварительная ревизия после окончательной и разрыв
// хеш-цепочки.
const (
	sqlstateLifecycleRegression = "TLR01"
	sqlstateChainLink           = "TLR02"
)

const insertRevisionSQL = `
INSERT INTO verdict_revisions (tenant_id, trip_id, revision, supersedes, lifecycle, status, result, input_revision,
    evaluated_at, change_reason, payload, manual_result, auto_result, decided_by, committed_at, service_date,
    policy_sha256, input_digest, input_max_offset, prev_sha256, content_sha256, actor, finish_trigger, finished_at)
SELECT $11::text, $1::text, $2::int, $3::int, $4::text, $5::text, $6::text, $7::bigint, $8::timestamptz, $9::text, $10::jsonb,
    $12::text, $13::text, $14::text, $15::timestamptz, NULLIF($16::text, '')::date, $17::text, $18::text, $19::bigint,
    $20::text, $21::text, $22::text, $23::text, $24::timestamptz
WHERE $3::int IS NULL OR EXISTS (
    SELECT 1 FROM verdict_revisions WHERE tenant_id = $11::text AND trip_id = $1::text AND revision = $3::int)
ON CONFLICT (tenant_id, trip_id, revision) DO NOTHING`

const selectChainHeadSQL = `
SELECT now(), l.revision, l.status, l.input_max_offset, l.content_sha256
FROM (SELECT 1) AS d
LEFT JOIN LATERAL (
    SELECT revision, status, input_max_offset, content_sha256
    FROM verdict_revisions
    WHERE tenant_id = $1 AND trip_id = $2
    ORDER BY revision DESC
    LIMIT 1) AS l ON true`

const insertOutboxSQL = `INSERT INTO outbox (topic, payload) VALUES ($1, $2::jsonb)`

const selectLatestRevisionSQL = `
SELECT payload FROM verdict_revisions WHERE tenant_id = $1 AND trip_id = $2 ORDER BY revision DESC LIMIT 1`

const selectRevisionHistorySQL = `
SELECT payload FROM verdict_revisions WHERE tenant_id = $1 AND trip_id = $2 ORDER BY revision`

const selectLatestManySQL = `
SELECT DISTINCT ON (trip_id) payload FROM verdict_revisions
WHERE tenant_id = $1 AND trip_id = ANY($2::text[])
ORDER BY trip_id, revision DESC`

// sha256Hex - шестнадцатеричная запись SHA-256 (64 символа нижнего
// регистра), как у domain.Policy.ContentSHA256 и domain.RevisionDigest.
var sha256Hex = regexp.MustCompile(`^[0-9a-f]{64}$`)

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

// chainHead - последняя ревизия цепочки на момент Commit: номер (0 - ревизий
// нет), статус, наибольшая позиция входа, хеш содержания (пусто у ревизий
// до волны 5) и время транзакции базы.
type chainHead struct {
	now      time.Time
	revision int
	status   domain.VerdictStatus
	inputMax int64
	content  string
}

// Commit реализует ports.RevisionStore: в одной транзакции сохраняет v как
// ревизию expectedLatest+1 цепочки (v.TenantID, v.TripID) с Supersedes =
// expectedLatest (nil для первой) и пишет уведомление TopicTripRevised в
// outbox. Номер принимается, только если последняя сохранённая ревизия
// цепочки равна expectedLatest (0 - ревизий нет); иначе возвращается
// ошибка, оборачивающая ports.ErrRevisionConflict, и ничего не сохраняется.
// Из конкурентных Commit с одним expectedLatest успешен ровно один.
//
// Правила волны 5 проверяются по последней ревизии в том же порядке, что
// у хранилища памяти (memstore.Revisions): v.InputMaxOffset меньше, чем у
// последней ревизии, - ports.ErrStaleInput (stream-09; ядро поднимает
// InputMaxOffset до значения последней ревизии, поэтому после подмены ТС
// меньшая позиция нового набора наблюдений отказа не даёт); предварительная
// ревизия после окончательной - ports.ErrLifecycleRegression (stream-08).
// Затем хранилище ставит CommittedAt (время транзакции базы, UTC),
// PrevSHA256 = ContentSHA256 предыдущей ревизии (пусто для первой и после
// ревизии без хеша) и ContentSHA256 = domain.RevisionDigest(v); хеш
// переживает чтение из базы (Latest и History возвращают ту же ревизию).
// Триггер базы повторяет проверку статуса и связи хешей для записей в
// обход хранилища (ErrChainLink).
//
// Возвращает сохранённую ревизию; прошлые ревизии неизменяемы (запрет
// UPDATE, DELETE и TRUNCATE в базе). Ручное решение диспетчера (Manual)
// хранится в payload и в столбцах manual_result, auto_result и decided_by.
// ErrInvalidInput - при пустых TenantID или TripID, отрицательном
// expectedLatest или InputMaxOffset, недопустимых Lifecycle, Status,
// Result, FinishTrigger, дате обслуживания или хешах, при статусе FINAL с
// результатом UNKNOWN и при ручном решении, не совпадающем с итогом или
// без автора и автоматического итога.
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
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		head, err := readChainHead(ctx, tx, v.TenantID, v.TripID)
		if err != nil {
			return err
		}
		if err := head.admit(v, expectedLatest); err != nil {
			return err
		}
		v.CommittedAt = head.now
		v.PrevSHA256 = head.content
		v.ContentSHA256 = ""
		digest, err := domain.RevisionDigest(v)
		if err != nil {
			return fmt.Errorf("revision digest: %w", err)
		}
		v.ContentSHA256 = digest
		payload, err := json.Marshal(v)
		if err != nil {
			return fmt.Errorf("encode verdict: %w", err)
		}
		notice, err := revisionNotification(v)
		if err != nil {
			return err
		}
		manual, auto, by := manualColumns(v)
		tag, err := tx.Exec(ctx, insertRevisionSQL,
			v.TripID, v.Revision, v.Supersedes, string(v.Lifecycle), string(v.Status), string(v.Result),
			v.InputRevision, v.EvaluatedAt.UTC(), v.ChangeReason, payload, v.TenantID, manual, auto, by,
			v.CommittedAt, v.ServiceDate, nullString(v.PolicySHA256), nullString(v.InputDigest), v.InputMaxOffset,
			nullString(v.PrevSHA256), v.ContentSHA256, nullString(v.Actor), nullString(string(v.FinishTrigger)), nullTime(v.FinishedAt))
		if err != nil {
			return revisionInsertError(err)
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

// readChainHead читает в транзакции tx последнюю ревизию цепочки (tenantID,
// tripID) и время транзакции базы.
func readChainHead(ctx context.Context, tx pgx.Tx, tenantID, tripID string) (chainHead, error) {
	var (
		h               chainHead
		revision        *int
		status, content *string
		inputMax        *int64
	)
	if err := tx.QueryRow(ctx, selectChainHeadSQL, tenantID, tripID).Scan(&h.now, &revision, &status, &inputMax, &content); err != nil {
		return chainHead{}, fmt.Errorf("read chain head: %w", err)
	}
	h.now = h.now.UTC()
	if revision == nil {
		return h, nil
	}
	h.revision = *revision
	h.status = domain.VerdictStatus(deref(status))
	h.content = deref(content)
	if inputMax != nil {
		h.inputMax = *inputMax
	}
	return h, nil
}

// admit проверяет новую ревизию v с ожиданием expectedLatest против
// последней ревизии h: номер (ports.ErrRevisionConflict), устаревший вход
// (ports.ErrStaleInput) и возврат из FINAL (ports.ErrLifecycleRegression).
func (h chainHead) admit(v domain.Verdict, expectedLatest int) error {
	switch {
	case h.revision != expectedLatest:
		return fmt.Errorf("%w: latest revision is %d, expected %d", ports.ErrRevisionConflict, h.revision, expectedLatest)
	case h.revision == 0:
		return nil
	case v.InputMaxOffset < h.inputMax:
		return fmt.Errorf("%w: input max offset %d < %d of revision %d", ports.ErrStaleInput, v.InputMaxOffset, h.inputMax, h.revision)
	case h.status == domain.StatusFinal && v.Status == domain.StatusProvisional:
		return fmt.Errorf("%w: revision %d is FINAL", ports.ErrLifecycleRegression, h.revision)
	}
	return nil
}

// revisionInsertError переводит ошибку вставки ревизии: нарушение внешнего
// ключа цепочки (предыдущей ревизии нет) - ports.ErrRevisionConflict, отказ
// триггера по статусу - ports.ErrLifecycleRegression, по связи хешей -
// ErrChainLink.
func revisionInsertError(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23503":
			return ports.ErrRevisionConflict
		case sqlstateLifecycleRegression:
			return fmt.Errorf("%w: %s", ports.ErrLifecycleRegression, pgErr.Message)
		case sqlstateChainLink:
			return fmt.Errorf("%w: %s", ErrChainLink, pgErr.Message)
		}
	}
	return fmt.Errorf("insert revision: %w", err)
}

// revisionNotification возвращает JSON уведомления trip.revised для outbox.
func revisionNotification(v domain.Verdict) ([]byte, error) {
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
		return nil, fmt.Errorf("encode notification: %w", err)
	}
	return notice, nil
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

// LatestMany возвращает последние ревизии рейсов tripIDs арендатора
// tenantID одним запросом (рейсы без ревизий в ответ не попадают): по ним
// ядро при запуске восстанавливает завершённые рейсы (последняя ревизия
// FINAL) без повторного завершения.
func (s *Store) LatestMany(ctx context.Context, tenantID string, tripIDs []string) (map[string]domain.Verdict, error) {
	out := make(map[string]domain.Verdict, len(tripIDs))
	if len(tripIDs) == 0 {
		return out, nil
	}
	rows, err := s.pool.Query(ctx, selectLatestManySQL, tenantID, tripIDs)
	if err != nil {
		return nil, fmt.Errorf("postgres: latest revisions of %d trips: %w", len(tripIDs), err)
	}
	list, err := pgx.CollectRows(rows, scanVerdictPayload)
	if err != nil {
		return nil, fmt.Errorf("postgres: latest revisions of %d trips: %w", len(tripIDs), err)
	}
	for _, v := range list {
		out[v.TripID] = v
	}
	return out, nil
}

// History реализует ports.RevisionStore: возвращает все ревизии рейса
// tripID арендатора tenantID по возрастанию номера; пустой список, если
// ревизий нет.
func (s *Store) History(ctx context.Context, tenantID, tripID string) ([]domain.Verdict, error) {
	rows, err := s.pool.Query(ctx, selectRevisionHistorySQL, tenantID, tripID)
	if err != nil {
		return nil, fmt.Errorf("postgres: revision history %s: %w", tripID, err)
	}
	out, err := pgx.CollectRows(rows, scanVerdictPayload)
	if err != nil {
		return nil, fmt.Errorf("postgres: revision history %s: %w", tripID, err)
	}
	return out, nil
}

// scanVerdictPayload читает строку с одним столбцом payload ревизии.
func scanVerdictPayload(row pgx.CollectableRow) (domain.Verdict, error) {
	var payload []byte
	if err := row.Scan(&payload); err != nil {
		return domain.Verdict{}, err
	}
	var v domain.Verdict
	err := json.Unmarshal(payload, &v)
	return v, err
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
	case v.InputMaxOffset < 0:
		return invalid("trip %s: negative input max offset %d", v.TripID, v.InputMaxOffset)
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
	if err := validateWave5Fields(v); err != nil {
		return err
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

// validateWave5Fields проверяет поля вердикта волны 5, которые хранятся в
// отдельных столбцах: дату обслуживания, хеши политики и входа, повод
// завершения.
func validateWave5Fields(v domain.Verdict) error {
	if v.ServiceDate != "" {
		if _, err := time.Parse(time.DateOnly, v.ServiceDate); err != nil {
			return invalid("trip %s: service date %q is not YYYY-MM-DD", v.TripID, v.ServiceDate)
		}
	}
	for name, h := range map[string]string{"policy_sha256": v.PolicySHA256, "input_digest": v.InputDigest} {
		if h != "" && !sha256Hex.MatchString(h) {
			return invalid("trip %s: %s is not a SHA-256 hex digest", v.TripID, name)
		}
	}
	switch v.FinishTrigger {
	case "", domain.FinishArrival, domain.FinishPlannedEnd, domain.FinishSourceEvent, domain.FinishManual:
	default:
		return invalid("trip %s: unknown finish trigger %q", v.TripID, v.FinishTrigger)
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

// nullString возвращает nil для пустой строки, иначе указатель на неё;
// используется для необязательных текстовых столбцов.
func nullString(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// deref возвращает значение строки p или пустую строку для nil.
func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
