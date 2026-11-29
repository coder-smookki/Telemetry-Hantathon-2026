package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"transitlab/internal/domain"
)

const insertObservationSQL = `
INSERT INTO observations (tenant_id, source_id, device_id, event_id, event_id_kind, source_seq,
    device_time_raw, event_time, received_at, ingest_offset, geom, speed_mps, bearing_deg, altitude_m,
    accuracy_m, flags, quality_version, raw_ref, source_kind, odometer_m, source_event_id)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9,
    CASE WHEN $10::bigint > 0 THEN $10::bigint ELSE nextval('ingest_offset_seq') END,
    CASE WHEN $11::float8 IS NULL OR $12::float8 IS NULL THEN NULL
         ELSE ST_SetSRID(ST_MakePoint($12::float8, $11::float8), 4326) END,
    $13, $14, $15, $16, $17, $18, $19, $20, $21, $22)
ON CONFLICT (tenant_id, source_id, event_id) DO NOTHING`

const selectObservationsSQL = `
SELECT tenant_id, source_id, device_id, event_id, event_id_kind, source_seq, device_time_raw, event_time,
    received_at, ingest_offset, ST_Y(geom), ST_X(geom), speed_mps, bearing_deg, altitude_m, accuracy_m,
    flags, quality_version, raw_ref, source_kind, odometer_m, source_event_id
FROM observations
WHERE tenant_id = $1 AND device_id = $2 AND event_time >= $3 AND event_time <= $4
ORDER BY event_time, source_seq NULLS LAST, event_id, source_id`

// Append реализует ports.ObservationStore: сохраняет наблюдения obs одной
// транзакцией; наблюдение с уже сохранённым ключом (TenantID, SourceID,
// EventID), в том числе повтор внутри obs, игнорируется без изменения
// сохранённых полей. IngestOffset <= 0 заменяется значением
// ingest_offset_seq. Нулевой EventTime сохраняется как NULL и не попадает
// в Range. При ошибке не сохраняется ни одно наблюдение пачки;
// ErrInvalidInput - при пустом ключе, устройстве или нулевом ReceivedAt.
func (s *Store) Append(ctx context.Context, obs []domain.Observation) error {
	if len(obs) == 0 {
		return nil
	}
	for _, o := range obs {
		if err := validateObservationKey(o); err != nil {
			return err
		}
	}
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		batch := &pgx.Batch{}
		for _, o := range obs {
			batch.Queue(insertObservationSQL, observationArgs(o)...)
		}
		br := tx.SendBatch(ctx, batch)
		for i := range obs {
			if _, err := br.Exec(); err != nil {
				_ = br.Close()
				return fmt.Errorf("insert observation %q: %w", obs[i].EventID, err)
			}
		}
		return br.Close()
	})
	if err != nil {
		return fmt.Errorf("postgres: append %d observations: %w", len(obs), err)
	}
	return nil
}

// Range реализует ports.ObservationStore: возвращает наблюдения устройства
// deviceID арендатора tenantID с EventTime в [from, to] (границы
// включительно, точность микросекунда) в полном порядке (EventTime,
// SourceSeq с отсутствующими в конце, EventID, SourceID; строки сравниваются
// побайтово). Наблюдения без подтверждённого времени не возвращаются. При
// from > to возвращает пустой список.
func (s *Store) Range(ctx context.Context, tenantID, deviceID string, from, to time.Time) ([]domain.Observation, error) {
	if from.After(to) {
		return []domain.Observation{}, nil
	}
	rows, err := s.pool.Query(ctx, selectObservationsSQL, tenantID, deviceID, from.UTC(), to.UTC())
	if err != nil {
		return nil, fmt.Errorf("postgres: range %s/%s: %w", tenantID, deviceID, err)
	}
	out, err := pgx.CollectRows(rows, scanObservation)
	if err != nil {
		return nil, fmt.Errorf("postgres: range %s/%s: %w", tenantID, deviceID, err)
	}
	return out, nil
}

// observationArgs возвращает параметры insertObservationSQL для наблюдения
// o: необязательные поля (в том числе пробег по одометру) передаются как
// NULL, координата - как широта и долгота в градусах, признаки качества -
// как text[] (пустой массив без признаков), вид источника и исходный
// event_id источника - как есть (пусто - ГЛОНАСС/GPS и идентификатор
// источника).
func observationArgs(o domain.Observation) []any {
	var lat, lon *float64
	if o.Pos != nil {
		la, lo := o.Pos.Lat, o.Pos.Lon
		lat, lon = &la, &lo
	}
	flags := make([]string, 0, len(o.Flags))
	for _, f := range o.Flags {
		flags = append(flags, string(f))
	}
	return []any{
		o.TenantID, o.SourceID, o.DeviceID, o.EventID, string(o.EventIDKind), o.SourceSeq,
		o.DeviceTimeRaw, nullTime(o.EventTime), o.ReceivedAt.UTC(), o.IngestOffset, lat, lon,
		o.SpeedMps, o.BearingDeg, o.AltitudeM, o.AccuracyM, flags, o.QualityVersion, o.RawRef,
		o.SourceKind, o.OdometerM, o.SourceEventID,
	}
}

// scanObservation читает строку selectObservationsSQL в domain.Observation:
// времена переводятся в UTC, NULL-геометрия даёт Pos = nil, пустой массив
// признаков - Flags = nil.
func scanObservation(row pgx.CollectableRow) (domain.Observation, error) {
	var (
		o          domain.Observation
		kind       string
		eventTime  *time.Time
		receivedAt time.Time
		lat, lon   *float64
		flags      []string
	)
	if err := row.Scan(&o.TenantID, &o.SourceID, &o.DeviceID, &o.EventID, &kind, &o.SourceSeq,
		&o.DeviceTimeRaw, &eventTime, &receivedAt, &o.IngestOffset, &lat, &lon, &o.SpeedMps,
		&o.BearingDeg, &o.AltitudeM, &o.AccuracyM, &flags, &o.QualityVersion, &o.RawRef, &o.SourceKind, &o.OdometerM,
		&o.SourceEventID); err != nil {
		return domain.Observation{}, err
	}
	o.EventIDKind = domain.EventIDKind(kind)
	o.EventTime = fromNullTime(eventTime)
	o.ReceivedAt = receivedAt.UTC()
	if lat != nil && lon != nil {
		o.Pos = &domain.LatLon{Lat: *lat, Lon: *lon}
	}
	for _, f := range flags {
		o.Flags = append(o.Flags, domain.QualityFlag(f))
	}
	return o, nil
}
