package postgres

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"transitlab/internal/domain"
	"transitlab/internal/ports"
)

var _ ports.AssignmentStore = (*Store)(nil)

const insertBindingSQL = `
INSERT INTO device_bindings (tenant_id, binding_id, device_id, vehicle_id, role, valid_from, valid_to, reason, created_by, created_at)
VALUES ($1, 'bind-' || lpad(nextval('device_binding_seq')::text, 12, '0'), $2, $3, $4, $5, $6, $7, $8,
    COALESCE($9::timestamptz, clock_timestamp()))
RETURNING binding_id, created_at`

const bindingColumns = `tenant_id, binding_id, device_id, vehicle_id, role, valid_from, valid_to, reason, created_by, created_at`

const selectBindingsSQL = `
SELECT ` + bindingColumns + `
FROM device_bindings
WHERE tenant_id = $1
    AND ($2::text = '' OR device_id = $2::text)
    AND ($3::text = '' OR vehicle_id = $3::text)
    AND ($4::timestamptz IS NULL OR ((valid_from IS NULL OR valid_from <= $4::timestamptz)
        AND (valid_to IS NULL OR $4::timestamptz < valid_to)))
ORDER BY valid_from NULLS FIRST, binding_id`

const lockAssignmentTargetSQL = `SELECT pg_advisory_xact_lock(hashtextextended($1, 7411))`

const selectLatestAssignmentSQL = `
SELECT assignment_id FROM vehicle_assignments
WHERE tenant_id = $1 AND service_date = $2::text::date AND trip_id = $3 AND block_id = $4
ORDER BY seq DESC
LIMIT 1`

const insertAssignmentSQL = `
INSERT INTO vehicle_assignments (tenant_id, assignment_id, service_date, trip_id, block_id, vehicle_id, effective_from,
    source, reason, created_by, created_at, supersedes)
VALUES ($1, 'asg-' || lpad(nextval('vehicle_assignment_seq')::text, 12, '0'), $2::text::date, $3, $4, $5, $6, $7, $8, $9,
    COALESCE($10::timestamptz, clock_timestamp()), $11)
RETURNING assignment_id, created_at`

const assignmentColumns = `tenant_id, assignment_id, to_char(service_date, 'YYYY-MM-DD'), trip_id, block_id, vehicle_id,
    effective_from, source, reason, created_by, created_at, supersedes`

const selectAssignmentsSQL = `
SELECT ` + assignmentColumns + `
FROM vehicle_assignments
WHERE tenant_id = $1
    AND ($2::text = '' OR service_date = NULLIF($2::text, '')::date)
    AND ($3::text = '' OR trip_id = $3::text)
    AND ($4::text = '' OR block_id = $4::text)
    AND ($5::text = '' OR vehicle_id = $5::text)
ORDER BY created_at, assignment_id`

// AddBinding реализует ports.AssignmentStore по тем же правилам, что
// хранилище памяти (memstore.Assignments): пробелы по краям устройства и
// ТС отбрасываются, пустая роль - primary; хранилище назначает
// идентификатор bind-<номер> (номера растут с каждой записью) и время
// записи, если CreatedAt нулевой (время базы); нулевой ValidTo - без
// конца действия. ports.ErrInvalid (и ErrInvalidInput) - пустые
// арендатор, устройство или ТС, роль не primary и не secondary, нулевой
// ValidFrom, ValidTo не позже ValidFrom.
func (s *Store) AddBinding(ctx context.Context, b domain.DeviceBinding) (domain.DeviceBinding, error) {
	b.DeviceID, b.VehicleID = strings.TrimSpace(b.DeviceID), strings.TrimSpace(b.VehicleID)
	if b.Role == "" {
		b.Role = domain.DevicePrimary
	}
	switch {
	case b.TenantID == "" || b.DeviceID == "" || b.VehicleID == "":
		return domain.DeviceBinding{}, contractInvalid("binding needs tenant, device and vehicle")
	case b.Role != domain.DevicePrimary && b.Role != domain.DeviceSecondary:
		return domain.DeviceBinding{}, contractInvalid("binding %s/%s: unknown role %q", b.DeviceID, b.VehicleID, b.Role)
	case b.ValidFrom.IsZero():
		return domain.DeviceBinding{}, contractInvalid("binding %s/%s: valid_from is required", b.DeviceID, b.VehicleID)
	case !b.ValidTo.IsZero() && !b.ValidTo.After(b.ValidFrom):
		return domain.DeviceBinding{}, contractInvalid("binding %s/%s: valid_to must be after valid_from", b.DeviceID, b.VehicleID)
	}
	var at time.Time
	if err := s.pool.QueryRow(ctx, insertBindingSQL, b.TenantID, b.DeviceID, b.VehicleID, string(b.Role),
		nullTime(b.ValidFrom), nullTime(b.ValidTo), b.Reason, b.CreatedBy, nullTime(b.CreatedAt)).Scan(&b.ID, &at); err != nil {
		return domain.DeviceBinding{}, fmt.Errorf("postgres: add binding %s/%s: %w", b.DeviceID, b.VehicleID, err)
	}
	b.CreatedAt, b.ValidFrom, b.ValidTo = at.UTC(), utcOrZero(b.ValidFrom), utcOrZero(b.ValidTo)
	return b, nil
}

// Bindings реализует ports.AssignmentStore: привязки арендатора tenantID с
// отбором по устройству q.DeviceID, ТС q.VehicleID и моменту q.At (нулевой
// - все привязки, иначе действующие в этот момент: ValidFrom не позже At и
// At раньше ValidTo) по возрастанию (ValidFrom, ID). Поля отбора дата,
// рейс и выход к привязкам не относятся и не применяются.
func (s *Store) Bindings(ctx context.Context, tenantID string, q ports.AssignmentQuery) ([]domain.DeviceBinding, error) {
	rows, err := s.pool.Query(ctx, selectBindingsSQL, tenantID, q.DeviceID, q.VehicleID, nullTime(q.At))
	if err != nil {
		return nil, fmt.Errorf("postgres: bindings %s: %w", tenantID, err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (domain.DeviceBinding, error) { return scanBinding(row) })
	if err != nil {
		return nil, fmt.Errorf("postgres: bindings %s: %w", tenantID, err)
	}
	return out, nil
}

// AddAssignment реализует ports.AssignmentStore по тем же правилам, что
// хранилище памяти: пробелы по краям рейса, выхода и ТС отбрасываются;
// хранилище назначает идентификатор asg-<номер>, время записи, если
// CreatedAt нулевой (время базы после блокировки цели), и Supersedes -
// идентификатор последнего записанного назначения того же рейса или выхода
// на ту же дату. Записи одной цели сериализуются рекомендательной
// блокировкой транзакции, поэтому конкурентные назначения образуют цепочку
// без ветвлений. ports.ErrInvalid (и ErrInvalidInput) - дата не в формате
// YYYY-MM-DD, пустые арендатор или ТС, не задано ровно одно из TripID и
// BlockID, пустая причина; неизвестный непустой источник (Source) тоже
// отклоняется, чтобы в журнале наряда не было значений вне перечня.
func (s *Store) AddAssignment(ctx context.Context, a domain.VehicleAssignment) (domain.VehicleAssignment, error) {
	a.TripID, a.BlockID, a.VehicleID = strings.TrimSpace(a.TripID), strings.TrimSpace(a.BlockID), strings.TrimSpace(a.VehicleID)
	if err := validateAssignment(a); err != nil {
		return domain.VehicleAssignment{}, err
	}
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		target := a.TenantID + "\x1f" + a.ServiceDate + "\x1f" + a.TripID + "\x1f" + a.BlockID
		if _, err := tx.Exec(ctx, lockAssignmentTargetSQL, target); err != nil {
			return fmt.Errorf("lock assignment target: %w", err)
		}
		var supersedes *string
		var prevID string
		err := tx.QueryRow(ctx, selectLatestAssignmentSQL, a.TenantID, a.ServiceDate, a.TripID, a.BlockID).Scan(&prevID)
		switch {
		case err == nil:
			supersedes = &prevID
		case !errors.Is(err, pgx.ErrNoRows):
			return fmt.Errorf("read previous assignment: %w", err)
		}
		var at time.Time
		if err := tx.QueryRow(ctx, insertAssignmentSQL, a.TenantID, a.ServiceDate, a.TripID, a.BlockID, a.VehicleID,
			nullTime(a.EffectiveFrom), string(a.Source), a.Reason, a.CreatedBy, nullTime(a.CreatedAt), supersedes).Scan(&a.ID, &at); err != nil {
			return fmt.Errorf("insert assignment: %w", err)
		}
		a.CreatedAt, a.Supersedes, a.EffectiveFrom = at.UTC(), deref(supersedes), utcOrZero(a.EffectiveFrom)
		return nil
	})
	if err != nil {
		return domain.VehicleAssignment{}, fmt.Errorf("postgres: add assignment %s/%s: %w", a.TenantID, a.ServiceDate, err)
	}
	return a, nil
}

// Assignments реализует ports.AssignmentStore: назначения арендатора
// tenantID с отбором по дате q.ServiceDate, рейсу q.TripID, выходу
// q.BlockID и ТС q.VehicleID (пусто - любые; поля DeviceID и At к
// назначениям не относятся) по возрастанию (CreatedAt, ID), включая
// заменённые. ports.ErrInvalid - непустая дата не в формате YYYY-MM-DD.
func (s *Store) Assignments(ctx context.Context, tenantID string, q ports.AssignmentQuery) ([]domain.VehicleAssignment, error) {
	if q.ServiceDate != "" {
		if _, err := time.Parse(time.DateOnly, q.ServiceDate); err != nil {
			return nil, contractInvalid("service date %q is not YYYY-MM-DD", q.ServiceDate)
		}
	}
	rows, err := s.pool.Query(ctx, selectAssignmentsSQL, tenantID, q.ServiceDate, q.TripID, q.BlockID, q.VehicleID)
	if err != nil {
		return nil, fmt.Errorf("postgres: assignments %s: %w", tenantID, err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (domain.VehicleAssignment, error) { return scanAssignment(row) })
	if err != nil {
		return nil, fmt.Errorf("postgres: assignments %s: %w", tenantID, err)
	}
	return out, nil
}

// validateAssignment проверяет назначение a по правилам AddAssignment.
func validateAssignment(a domain.VehicleAssignment) error {
	if _, err := time.Parse(time.DateOnly, a.ServiceDate); err != nil {
		return contractInvalid("assignment: service date %q is not YYYY-MM-DD", a.ServiceDate)
	}
	switch {
	case a.TenantID == "" || a.VehicleID == "":
		return contractInvalid("assignment %s needs a tenant and a vehicle", a.ServiceDate)
	case (a.TripID == "") == (a.BlockID == ""):
		return contractInvalid("assignment %s: exactly one of trip_id and block_id must be set", a.ServiceDate)
	case strings.TrimSpace(a.Reason) == "":
		return contractInvalid("assignment %s needs a reason", a.ServiceDate)
	}
	switch a.Source {
	case "", domain.AssignmentOrder, domain.AssignmentDispatcher, domain.AssignmentEngineer, domain.AssignmentSuggested:
	default:
		return contractInvalid("assignment %s: unknown source %q", a.ServiceDate, a.Source)
	}
	return nil
}

// scanBinding читает строку привязки (bindingColumns).
func scanBinding(row pgx.Row) (domain.DeviceBinding, error) {
	var (
		b        domain.DeviceBinding
		role     string
		from, to *time.Time
		created  time.Time
	)
	if err := row.Scan(&b.TenantID, &b.ID, &b.DeviceID, &b.VehicleID, &role, &from, &to, &b.Reason, &b.CreatedBy, &created); err != nil {
		return domain.DeviceBinding{}, err
	}
	b.Role, b.ValidFrom, b.ValidTo, b.CreatedAt = domain.DeviceRole(role), fromNullTime(from), fromNullTime(to), created.UTC()
	return b, nil
}

// scanAssignment читает строку назначения (assignmentColumns).
func scanAssignment(row pgx.Row) (domain.VehicleAssignment, error) {
	var (
		a          domain.VehicleAssignment
		effective  *time.Time
		source     string
		created    time.Time
		supersedes *string
	)
	if err := row.Scan(&a.TenantID, &a.ID, &a.ServiceDate, &a.TripID, &a.BlockID, &a.VehicleID, &effective, &source,
		&a.Reason, &a.CreatedBy, &created, &supersedes); err != nil {
		return domain.VehicleAssignment{}, err
	}
	a.EffectiveFrom, a.Source, a.CreatedAt, a.Supersedes = fromNullTime(effective), domain.AssignmentSource(source), created.UTC(), deref(supersedes)
	return a, nil
}

// utcOrZero возвращает t в UTC с точностью до микросекунды (как хранит
// timestamptz) или нулевое время для нулевого t.
func utcOrZero(t time.Time) time.Time {
	if t.IsZero() {
		return time.Time{}
	}
	return t.UTC().Truncate(time.Microsecond)
}
