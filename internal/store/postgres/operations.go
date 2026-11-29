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

var (
	_ ports.ZoneStore   = (*Store)(nil)
	_ ports.AuditLog    = (*Store)(nil)
	_ ports.BeaconStore = (*Store)(nil)
)

// ErrDuplicateZone возвращается AddZone, если у арендатора уже есть зона с
// тем же идентификатором (в том числе снятая).
var ErrDuplicateZone = errors.New("postgres: duplicate zone id")

const insertZoneSQL = `
INSERT INTO interference_zones (tenant_id, zone_id, center, radius_m, from_time, to_time, reason, created_by, created_at, kind)
VALUES ($1, $2, ST_SetSRID(ST_MakePoint($4::float8, $3::float8), 4326), $5, $6, $7, $8, $9, $10, $11)`

const removeZoneSQL = `
UPDATE interference_zones SET removed_by = $3, removed_at = $4
WHERE tenant_id = $1 AND zone_id = $2 AND removed_at IS NULL
RETURNING tenant_id, zone_id, ST_Y(center), ST_X(center), radius_m, from_time, to_time, reason, created_by, created_at, kind`

const selectZonesSQL = `
SELECT tenant_id, zone_id, ST_Y(center), ST_X(center), radius_m, from_time, to_time, reason, created_by, created_at, kind
FROM interference_zones
WHERE tenant_id = $1 AND removed_at IS NULL
ORDER BY created_at, zone_id`

const insertAuditSQL = `
INSERT INTO audit_log (tenant_id, at, actor, role, action, trip_id, zone_id, record)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8::jsonb)
RETURNING seq`

const selectAuditWhere = `
SELECT seq, record FROM audit_log
WHERE tenant_id = $1 AND seq > $2
    AND ($3::timestamptz IS NULL OR at >= $3::timestamptz)
    AND ($4::timestamptz IS NULL OR at <= $4::timestamptz)
    AND ($5::text = '' OR action = $5::text)
    AND ($6::text = '' OR trip_id = $6::text)
    AND ($8::bigint = 0 OR seq < $8::bigint)
    AND ($9::text = '' OR zone_id = $9::text)`

// Выборки журнала аудита: по возрастанию seq и от новых записей к старым.
const (
	selectAuditSQL       = selectAuditWhere + "\nORDER BY seq\nLIMIT $7"
	selectAuditNewestSQL = selectAuditWhere + "\nORDER BY seq DESC\nLIMIT $7"
)

const insertBeaconSQL = `
INSERT INTO beacon_visits (tenant_id, source_id, device_id, beacon_id, stop_id, event_time, received_at)
VALUES ($1, $2, $3, $4, $5, $6, $7)
ON CONFLICT (tenant_id, source_id, device_id, beacon_id, event_time) DO NOTHING`

const selectBeaconsSQL = `
SELECT tenant_id, source_id, device_id, beacon_id, stop_id, event_time, received_at, id
FROM beacon_visits
WHERE tenant_id = $1 AND device_id = $2 AND event_time >= $3 AND event_time <= $4
ORDER BY event_time, beacon_id, source_id`

// AddZone реализует ports.ZoneStore: сохраняет зону с центром точкой
// PostGIS (SRID 4326); нулевые границы интервала хранятся как NULL.
// ErrDuplicateZone - идентификатор уже занят у арендатора, ErrInvalidInput
// - пустые арендатор, идентификатор, автор или неположительный радиус.
func (s *Store) AddZone(ctx context.Context, z domain.InterferenceZone) error {
	switch {
	case z.TenantID == "" || z.ID == "" || z.CreatedBy == "":
		return invalid("zone needs tenant_id, id and created_by")
	case !(z.RadiusM > 0):
		return invalid("zone %s: radius must be positive", z.ID)
	case !domain.ValidZoneKind(z.Kind):
		return invalid("zone %s: unknown kind", z.ID)
	}
	kind := z.Kind
	if kind == "" {
		kind = domain.ZoneKindInterference
	}
	_, err := s.pool.Exec(ctx, insertZoneSQL, z.TenantID, z.ID, z.Center.Lat, z.Center.Lon, z.RadiusM,
		nullTime(z.From), nullTime(z.To), z.Reason, z.CreatedBy, z.CreatedAt.UTC(), kind)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return fmt.Errorf("%w: %s/%s", ErrDuplicateZone, z.TenantID, z.ID)
	}
	if err != nil {
		return fmt.Errorf("postgres: add zone %s: %w", z.ID, err)
	}
	return nil
}

// RemoveZone реализует ports.ZoneStore: отмечает действующую зону снятой
// автором by в момент at; строка остаётся для разбора.
func (s *Store) RemoveZone(ctx context.Context, tenantID, zoneID, by string, at time.Time) (domain.InterferenceZone, bool, error) {
	if by == "" {
		return domain.InterferenceZone{}, false, invalid("zone %s: empty removed_by", zoneID)
	}
	z, err := scanZone(s.pool.QueryRow(ctx, removeZoneSQL, tenantID, zoneID, by, at.UTC()))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.InterferenceZone{}, false, nil
	}
	if err != nil {
		return domain.InterferenceZone{}, false, fmt.Errorf("postgres: remove zone %s: %w", zoneID, err)
	}
	return z, true, nil
}

// Zones реализует ports.ZoneStore: действующие зоны арендатора по
// возрастанию (CreatedAt, ID).
func (s *Store) Zones(ctx context.Context, tenantID string) ([]domain.InterferenceZone, error) {
	rows, err := s.pool.Query(ctx, selectZonesSQL, tenantID)
	if err != nil {
		return nil, fmt.Errorf("postgres: zones %s: %w", tenantID, err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (domain.InterferenceZone, error) { return scanZone(row) })
	if err != nil {
		return nil, fmt.Errorf("postgres: zones %s: %w", tenantID, err)
	}
	return out, nil
}

// scanZone читает строку зоны помех; NULL-границы дают нулевое время.
func scanZone(row pgx.Row) (domain.InterferenceZone, error) {
	var (
		z        domain.InterferenceZone
		from, to *time.Time
	)
	if err := row.Scan(&z.TenantID, &z.ID, &z.Center.Lat, &z.Center.Lon, &z.RadiusM, &from, &to, &z.Reason, &z.CreatedBy, &z.CreatedAt, &z.Kind); err != nil {
		return domain.InterferenceZone{}, err
	}
	z.From, z.To, z.CreatedAt = fromNullTime(from), fromNullTime(to), z.CreatedAt.UTC()
	return z, nil
}

// AppendAudit реализует ports.AuditLog: сохраняет запись в audit_log
// (строки неизменяемы; управляющие символы строк заменяются по
// ports.AuditRecord.Clean, потому что NUL не принимают text и jsonb) и
// возвращает её с номером seq базы. ErrInvalidInput - пустые арендатор,
// исполнитель, действие или нулевое время.
func (s *Store) AppendAudit(ctx context.Context, rec ports.AuditRecord) (ports.AuditRecord, error) {
	if rec.TenantID == "" || rec.Actor == "" || rec.Action == "" || rec.At.IsZero() {
		return ports.AuditRecord{}, invalid("audit record needs tenant, actor, action and time")
	}
	rec = rec.Clean()
	rec.At = rec.At.UTC()
	rec.Seq = 0
	payload, err := json.Marshal(rec)
	if err != nil {
		return ports.AuditRecord{}, fmt.Errorf("postgres: encode audit record: %w", err)
	}
	if err := s.pool.QueryRow(ctx, insertAuditSQL, rec.TenantID, rec.At, rec.Actor, rec.Role, rec.Action, rec.TripID, rec.ZoneID, payload).Scan(&rec.Seq); err != nil {
		return ports.AuditRecord{}, fmt.Errorf("postgres: append audit: %w", err)
	}
	return rec, nil
}

// Audit реализует ports.AuditLog: записи арендатора по возрастанию seq (при
// q.Newest - по убыванию) с отбором q в базе (Limit 0 - без предела).
func (s *Store) Audit(ctx context.Context, tenantID string, q ports.AuditQuery) ([]ports.AuditRecord, error) {
	var limit *int
	if q.Limit > 0 {
		limit = &q.Limit
	}
	query := selectAuditSQL
	if q.Newest {
		query = selectAuditNewestSQL
	}
	rows, err := s.pool.Query(ctx, query, tenantID, q.AfterSeq, nullTime(q.From), nullTime(q.To), q.Action, q.TripID, limit, q.BeforeSeq, q.ZoneID)
	if err != nil {
		return nil, fmt.Errorf("postgres: audit %s: %w", tenantID, err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (ports.AuditRecord, error) {
		var (
			seq     int64
			payload []byte
			r       ports.AuditRecord
		)
		if err := row.Scan(&seq, &payload); err != nil {
			return r, err
		}
		if err := json.Unmarshal(payload, &r); err != nil {
			return r, err
		}
		r.Seq = seq
		return r, nil
	})
	if err != nil {
		return nil, fmt.Errorf("postgres: audit %s: %w", tenantID, err)
	}
	return out, nil
}

// AddVisit реализует ports.BeaconStore: вставка по ключу (TenantID,
// SourceID, DeviceID, BeaconID, EventTime) без замены; true - строка
// вставлена. ErrInvalidInput - пустые поля ключа или нулевые времена.
func (s *Store) AddVisit(ctx context.Context, v domain.StopBeaconVisit) (bool, error) {
	if v.TenantID == "" || v.SourceID == "" || v.DeviceID == "" || v.BeaconID == "" || v.EventTime.IsZero() || v.ReceivedAt.IsZero() {
		return false, invalid("beacon visit needs tenant, source, device, beacon, event and receive time")
	}
	tag, err := s.pool.Exec(ctx, insertBeaconSQL, v.TenantID, v.SourceID, v.DeviceID, v.BeaconID, v.StopID, v.EventTime.UTC(), v.ReceivedAt.UTC())
	if err != nil {
		return false, fmt.Errorf("postgres: add beacon visit: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

// Visits реализует ports.BeaconStore: посещения устройства арендатора с
// EventTime в [from, to] (границы включительно); IngestOffset - номер строки
// (столбец id, растёт в порядке записи).
func (s *Store) Visits(ctx context.Context, tenantID, deviceID string, from, to time.Time) ([]domain.StopBeaconVisit, error) {
	if from.After(to) {
		return []domain.StopBeaconVisit{}, nil
	}
	rows, err := s.pool.Query(ctx, selectBeaconsSQL, tenantID, deviceID, from.UTC(), to.UTC())
	if err != nil {
		return nil, fmt.Errorf("postgres: beacon visits %s/%s: %w", tenantID, deviceID, err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (domain.StopBeaconVisit, error) {
		var v domain.StopBeaconVisit
		err := row.Scan(&v.TenantID, &v.SourceID, &v.DeviceID, &v.BeaconID, &v.StopID, &v.EventTime, &v.ReceivedAt, &v.IngestOffset)
		v.EventTime, v.ReceivedAt = v.EventTime.UTC(), v.ReceivedAt.UTC()
		return v, err
	})
	if err != nil {
		return nil, fmt.Errorf("postgres: beacon visits %s/%s: %w", tenantID, deviceID, err)
	}
	return out, nil
}
