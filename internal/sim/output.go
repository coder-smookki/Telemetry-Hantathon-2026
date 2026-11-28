package sim

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"transitlab/internal/domain"
)

// Имена выходных файлов прогона.
const (
	FileObserved = "observed.jsonl"
	FileTruth    = "truth_trajectory.csv"
	FileEvents   = "truth_events.json"
	FileStops    = "truth_stops.json"
	FileManifest = "manifest.json"
	FilePlan     = "plan.json"
)

// Форматы времени: время измерения - RFC 3339 UTC с точностью до секунды,
// время приёма - RFC 3339 UTC с миллисекундами.
const (
	TimestampLayout  = time.RFC3339
	ReceivedAtLayout = "2006-01-02T15:04:05.000Z07:00"
)

// Типы истинных событий в truth_events.json.
const (
	TruthLateral       = "LATERAL_DEVIATION"
	TruthShortcut      = "SHORTCUT"
	TruthSpike         = "GPS_SPIKE"
	TruthDrift         = "GPS_DRIFT"
	TruthInvalidSpeed  = "INVALID_SPEED"
	TruthInvalidCoords = "INVALID_COORDS"
	TruthLongDwell     = "LONG_DWELL"
	TruthBreakdown     = "BREAKDOWN"
	TruthOutage        = "LINK_OUTAGE"
	TruthTrip          = "TRIP_EXECUTION"
	TruthStopVisit     = "STOP_VISIT"
)

// Виды доставки наблюдаемой точки: штатная, текущая точка после
// восстановления связи, досылка истории, повтор пачки истории и дубль.
const (
	DeliveryLive      = "live"
	DeliveryCurrent   = "current"
	DeliveryHistory   = "history"
	DeliveryResend    = "resend"
	DeliveryDuplicate = "duplicate"
)

// DevicePoint - точка в том виде, в каком её передаёт терминал: формат
// point-json (vehicle_id, timestamp, latitude, longitude, speed_kmh, course,
// event_id, source_seq). Повторная передача несёт тот же EventID.
type DevicePoint struct {
	VehicleID string  `json:"vehicle_id"`
	Timestamp string  `json:"timestamp"`
	Latitude  float64 `json:"latitude"`
	Longitude float64 `json:"longitude"`
	SpeedKmh  float64 `json:"speed_kmh"`
	Course    float64 `json:"course"`
	EventID   string  `json:"event_id"`
	SourceSeq int64   `json:"source_seq"`
}

// ObservedRow - строка observed.jsonl: точка терминала и время приёма по
// модели транспорта. Истинные поля сюда не попадают.
type ObservedRow struct {
	DevicePoint
	ReceivedAt string `json:"received_at"`
}

// Delivery - доставка точки с видом доставки Kind и временем приёма. Вид
// доставки - знание симулятора, в observed.jsonl не записывается.
type Delivery struct {
	Row        ObservedRow
	Kind       string
	ReceivedAt time.Time
	EventTime  time.Time
}

// TruthSample - точка истинной траектории с шагом 1 с: координата, скорость
// (км/ч), курс (градусы), положение вдоль трассы рейса (м), расстояние до
// трассы рейса (м) и состояние ТС. TripID пуст вне рейса.
type TruthSample struct {
	VehicleID string
	TripID    string
	Time      time.Time
	Pos       domain.LatLon
	SpeedKmh  float64
	CourseDeg float64
	AlongM    float64
	DistM     float64
	State     string
	trip      int
	rel       float64
}

// TruthEvent - истинное событие прогона. Deviation = true означает сход с
// трассы, который контроль обязан обнаружить при достаточном наблюдении:
// Start и End - первый и последний момент (шаг 1 с), когда истинное
// расстояние до трассы строго больше TruthThresholdM, MaxDistanceM -
// наибольшее истинное расстояние. Для искажений измерений (выброс, дрейф,
// невалидные поля) Start и End - время первой и последней искажённой точки,
// MaxDistanceM - величина искажения координат.
type TruthEvent struct {
	ID           string    `json:"id"`
	Type         string    `json:"type"`
	VehicleID    string    `json:"vehicle_id"`
	TripID       string    `json:"trip_id,omitempty"`
	Start        time.Time `json:"start"`
	End          time.Time `json:"end"`
	MaxDistanceM float64   `json:"max_distance_m"`
	Deviation    bool      `json:"deviation"`
	Notes        string    `json:"notes,omitempty"`
}

// VehicleManifest - счётчики одного ТС: выполненные и отменённые рейсы,
// созданные терминалом точки, доставки, буферизованные точки и потери
// буфера по сроку хранения, числу записей и объёму.
type VehicleManifest struct {
	VehicleID      string `json:"vehicle_id"`
	Trips          int    `json:"trips"`
	TripsCancelled int    `json:"trips_cancelled"`
	Emitted        int    `json:"emitted"`
	Delivered      int    `json:"delivered"`
	Duplicates     int    `json:"duplicates"`
	Resent         int    `json:"resent"`
	Buffered       int    `json:"buffered"`
	LostAge        int    `json:"lost_age"`
	LostRecords    int    `json:"lost_records"`
	LostBytes      int    `json:"lost_bytes"`
	Lost           int    `json:"lost"`
}

// Counts - итоговые счётчики прогона.
type Counts struct {
	Vehicles        int `json:"vehicles"`
	Trips           int `json:"trips"`
	TripsCompleted  int `json:"trips_completed"`
	TripsCancelled  int `json:"trips_cancelled"`
	TruthSamples    int `json:"truth_samples"`
	Emitted         int `json:"emitted"`
	ObservedRows    int `json:"observed_rows"`
	UniqueDelivered int `json:"unique_delivered"`
	Duplicates      int `json:"duplicates"`
	Resent          int `json:"resent"`
	Buffered        int `json:"buffered"`
	Lost            int `json:"lost"`
	InvalidSpeed    int `json:"invalid_speed_points"`
	InvalidCoords   int `json:"invalid_coord_points"`
	SpikePoints     int `json:"spike_points"`
	DriftPoints     int `json:"drift_points"`
	TruthEvents     int `json:"truth_events"`
	TruthDeviations int `json:"truth_deviations"`
	TruthStops      int `json:"truth_stops"`
	TruthStopVisits int `json:"truth_stop_visits"`
}

// FileDigest - имя, размер и SHA-256 выходного файла.
type FileDigest struct {
	Name   string `json:"name"`
	Bytes  int    `json:"bytes"`
	SHA256 string `json:"sha256"`
}

// Manifest - описание прогона: генератор, зерно, хэши сценария и плана,
// счётчики, потери буфера по ТС и дайджесты файлов. Не содержит времени
// запуска, поэтому одинаковый вход даёт одинаковый манифест.
type Manifest struct {
	Generator      string            `json:"generator"`
	RunID          string            `json:"run_id"`
	Seed           uint64            `json:"seed"`
	ScenarioSHA256 string            `json:"scenario_sha256"`
	PlanSHA256     string            `json:"plan_sha256"`
	PlanVersion    string            `json:"plan_version"`
	PlanSource     string            `json:"plan_source"`
	TruthThreshold float64           `json:"truth_threshold_m"`
	EmissionMode   string            `json:"emission_mode"`
	Counts         Counts            `json:"counts"`
	Vehicles       []VehicleManifest `json:"vehicles"`
	Files          []FileDigest      `json:"files,omitempty"`
}

// Output - результат прогона в памяти: доставки в порядке приёма,
// истинная траектория, истинные события, истинные вхождения остановок,
// манифест и использованный план.
type Output struct {
	Deliveries []Delivery
	Truth      []TruthSample
	Events     []TruthEvent
	Stops      []TruthStop
	Manifest   Manifest
	Plan       domain.Plan
}

// WriteObserved записывает observed.jsonl: одна строка JSON на доставку в
// порядке приёма.
func (o *Output) WriteObserved(w io.Writer) error {
	bw := bufio.NewWriter(w)
	for _, d := range o.Deliveries {
		b, err := json.Marshal(d.Row)
		if err != nil {
			return err
		}
		bw.Write(b)
		bw.WriteByte('\n')
	}
	return bw.Flush()
}

// WriteTruth записывает truth_trajectory.csv с шагом 1 с.
func (o *Output) WriteTruth(w io.Writer) error {
	bw := bufio.NewWriter(w)
	bw.WriteString("vehicle_id,trip_id,timestamp,latitude,longitude,speed_kmh,course_deg,along_m,dist_to_route_m,state\n")
	f := func(v float64, prec int) string { return strconv.FormatFloat(v, 'f', prec, 64) }
	for _, s := range o.Truth {
		bw.WriteString(s.VehicleID + "," + s.TripID + "," + s.Time.UTC().Format(TimestampLayout) + "," +
			f(s.Pos.Lat, 7) + "," + f(s.Pos.Lon, 7) + "," + f(s.SpeedKmh, 2) + "," + f(s.CourseDeg, 1) + "," +
			f(s.AlongM, 1) + "," + f(s.DistM, 1) + "," + s.State + "\n")
	}
	return bw.Flush()
}

// WriteEvents записывает truth_events.json.
func (o *Output) WriteEvents(w io.Writer) error {
	b, err := json.MarshalIndent(o.Events, "", "  ")
	if err != nil {
		return err
	}
	_, err = w.Write(append(b, '\n'))
	return err
}

// WriteStops записывает truth_stops.json.
func (o *Output) WriteStops(w io.Writer) error {
	stops := o.Stops
	if stops == nil {
		stops = []TruthStop{}
	}
	b, err := json.MarshalIndent(stops, "", "  ")
	if err != nil {
		return err
	}
	_, err = w.Write(append(b, '\n'))
	return err
}

// WriteManifest записывает manifest.json.
func (o *Output) WriteManifest(w io.Writer) error {
	b, err := json.MarshalIndent(o.Manifest, "", "  ")
	if err != nil {
		return err
	}
	_, err = w.Write(append(b, '\n'))
	return err
}

// WriteDir записывает выходные файлы в каталог dir (создаётся при
// отсутствии): observed.jsonl, truth_trajectory.csv, truth_events.json,
// truth_stops.json, plan.json при writePlan и manifest.json с дайджестами
// остальных файлов.
func (o *Output) WriteDir(dir string, writePlan bool) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	type file struct {
		name  string
		write func(io.Writer) error
	}
	files := []file{{FileObserved, o.WriteObserved}, {FileTruth, o.WriteTruth}, {FileEvents, o.WriteEvents}, {FileStops, o.WriteStops}}
	if writePlan {
		files = append(files, file{FilePlan, func(w io.Writer) error {
			b, err := json.MarshalIndent(o.Plan, "", "  ")
			if err != nil {
				return err
			}
			_, err = w.Write(append(b, '\n'))
			return err
		}})
	}
	o.Manifest.Files = nil
	for _, f := range files {
		var buf bytes.Buffer
		if err := f.write(&buf); err != nil {
			return fmt.Errorf("sim: render %s: %w", f.name, err)
		}
		sum := sha256.Sum256(buf.Bytes())
		o.Manifest.Files = append(o.Manifest.Files, FileDigest{Name: f.name, Bytes: buf.Len(), SHA256: hex.EncodeToString(sum[:])})
		if err := os.WriteFile(filepath.Join(dir, f.name), buf.Bytes(), 0o644); err != nil {
			return err
		}
	}
	var buf bytes.Buffer
	if err := o.WriteManifest(&buf); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, FileManifest), buf.Bytes(), 0o644)
}
