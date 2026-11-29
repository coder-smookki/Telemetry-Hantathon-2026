// Package telemetry приводит входную телематику к канонической схеме
// domain.Observation: разбирает форматы источников, присваивает стабильный
// идентификатор, проверяет поля и помечает кинематические выбросы.
package telemetry

import (
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"time"

	"transitlab/internal/domain"
)

// QualityVersion - версия правил проверки качества, записываемая в наблюдения.
// q2 (относительно q1): координаты (0, 0) получают COORD_INVALID и не
// используются как положение; скорость выше Policy.VehicleMaxKmh (но не выше
// жёсткого предела SpeedHardMaxKmh) получает SPEED_SUSPECT, координаты при
// этом используются. q3 (относительно q2): point-json читает accuracy_m,
// odometer_m и source_kind (gnss, dead_reckoning, wifi); отрицательная или
// нечисловая точность получает ACCURACY_INVALID, такой же пробег -
// ODOMETER_INVALID; эти поля входят в канонический вид точки, поэтому у
// точки с ними другие fingerprint и SHA-256 содержимого, чем у той же точки
// по правилам q2 (точка без новых полей сохраняет прежние). q4 (относительно
// q3, telemetry-03): точка, время приёма которой позже времени измерения на
// кратное 1024 неделям GPS с точностью до суток, получает GPS_WEEK_ROLLOVER,
// прочее время измерения раньше 2010-01-01 - TIME_IMPLAUSIBLE; время такой
// точки не подтверждено до поправки инженером. Fingerprint и SHA-256
// содержимого точек не меняются: признаки в них не входят.
const QualityVersion = "q4"

// ErrMissingColumn возвращается, если в заголовке CSV нет обязательной колонки.
var ErrMissingColumn = errors.New("telemetry: missing required CSV column")

// CSVOptions задаёт параметры разбора CSV профиля CTRL-RZV.
// Location - часовой пояс поля DeviceTime; nil означает, что пояс не
// подтверждён: время измерения не назначается. ReceivedAt - время приёма
// файла сервером. Policy задаёт пороги физической валидности.
type CSVOptions struct {
	TenantID   string
	SourceID   string
	Location   *time.Location
	ReceivedAt time.Time
	Policy     domain.Policy
}

// ParseCtrlCSV читает CSV с колонками DeviceCode, Longitude, Latitude, Speed
// (км/ч), Course (градусы) и DeviceTime ("2006-01-02 15:04:05" без пояса) и
// возвращает наблюдения в порядке строк файла. Каждое наблюдение получает
// fingerprint-идентификатор, ссылку на строку источника и признаки качества.
// Ошибка возвращается при нарушении структуры CSV или отсутствии колонки.
func ParseCtrlCSV(r io.Reader, opt CSVOptions) ([]domain.Observation, error) {
	cr := csv.NewReader(r)
	cr.TrimLeadingSpace = true
	header, err := cr.Read()
	if err != nil {
		return nil, fmt.Errorf("telemetry: read header: %w", err)
	}
	idx := map[string]int{}
	for i, h := range header {
		idx[strings.TrimSpace(strings.TrimPrefix(h, "\ufeff"))] = i
	}
	cols := []string{"DeviceCode", "Longitude", "Latitude", "Speed", "Course", "DeviceTime"}
	for _, c := range cols {
		if _, ok := idx[c]; !ok {
			return nil, fmt.Errorf("%w: %s", ErrMissingColumn, c)
		}
	}
	var out []domain.Observation
	for line := 2; ; line++ {
		rec, err := cr.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("telemetry: line %d: %w", line, err)
		}
		f := func(c string) string { return strings.TrimSpace(rec[idx[c]]) }
		raw := RawPoint{
			DeviceID:  f("DeviceCode"),
			Lat:       f("Latitude"),
			Lon:       f("Longitude"),
			SpeedKmh:  f("Speed"),
			Course:    f("Course"),
			TimeRaw:   f("DeviceTime"),
			TimeIsUTC: false,
		}
		obs := Normalize(raw, opt.TenantID, opt.SourceID, opt.Location, opt.ReceivedAt, opt.Policy)
		obs.IngestOffset = int64(line - 1)
		obs.RawRef = fmt.Sprintf("%s:%d", opt.SourceID, line)
		out = append(out, obs)
	}
	return out, nil
}

// RawPoint - поля исходной точки в строковом виде до проверки.
// TimeIsUTC указывает, что TimeRaw содержит явный пояс (ISO 8601).
type RawPoint struct {
	DeviceID  string
	Lat       string
	Lon       string
	SpeedKmh  string
	Course    string
	TimeRaw   string
	TimeIsUTC bool
}

// Fingerprint возвращает детерминированный идентификатор наблюдения без
// собственного ID источника: SHA-256 от пространства имён и исходных полей
// точки без времени приёма. Идентичные повторы получают одинаковый
// идентификатор; различимость идентичных измерений без ID не гарантируется.
func Fingerprint(tenantID, sourceID string, p RawPoint) string {
	h := sha256.Sum256([]byte(strings.Join([]string{tenantID, sourceID, p.DeviceID, p.TimeRaw, p.Lat, p.Lon, p.SpeedKmh, p.Course}, "\x1f")))
	return "fp:" + hex.EncodeToString(h[:16])
}

// Normalize приводит исходную точку к domain.Observation: разбирает время в
// поясе loc (или ISO 8601 с поясом при TimeIsUTC), координаты, скорость в
// км/ч и курс; невалидные поля помечаются признаками качества и не
// заполняются, исходные значения остаются в ссылке на источник. Координаты
// (0, 0) - типичное значение приёмника без решения, а не положение, - и
// координаты вне диапазона получают COORD_INVALID. Допустимая скорость выше
// VehicleMaxKmh (но не выше SpeedHardMaxKmh) сохраняется с признаком
// SPEED_SUSPECT. Время измерения, отстающее от времени приёма на кратное
// 1024 неделям GPS, получает GPS_WEEK_ROLLOVER, иное время раньше
// 2010-01-01 - TIME_IMPLAUSIBLE (см. FlagImplausibleTime).
func Normalize(p RawPoint, tenantID, sourceID string, loc *time.Location, receivedAt time.Time, pol domain.Policy) domain.Observation {
	o := domain.Observation{
		TenantID:       tenantID,
		SourceID:       sourceID,
		DeviceID:       p.DeviceID,
		EventID:        Fingerprint(tenantID, sourceID, p),
		EventIDKind:    domain.EventIDFingerprint,
		DeviceTimeRaw:  p.TimeRaw,
		ReceivedAt:     receivedAt.UTC(),
		QualityVersion: QualityVersion,
	}
	switch {
	case p.TimeIsUTC:
		if t, err := time.Parse(time.RFC3339, p.TimeRaw); err == nil {
			o.EventTime = t.UTC()
		} else {
			o.AddFlag(domain.FlagTimeInvalid)
		}
	case loc == nil:
		o.AddFlag(domain.FlagTimeUnconfirmedTZ)
	default:
		if t, err := time.ParseInLocation("2006-01-02 15:04:05", p.TimeRaw, loc); err == nil {
			o.EventTime = t.UTC()
		} else {
			o.AddFlag(domain.FlagTimeInvalid)
		}
	}
	FlagImplausibleTime(&o)
	lat, errLat := strconv.ParseFloat(p.Lat, 64)
	lon, errLon := strconv.ParseFloat(p.Lon, 64)
	if errLat != nil || errLon != nil || !finite(lat) || !finite(lon) || lat < -90 || lat > 90 || lon < -180 || lon > 180 || (lat == 0 && lon == 0) {
		o.AddFlag(domain.FlagCoordInvalid)
	} else {
		o.Pos = &domain.LatLon{Lat: lat, Lon: lon}
	}
	if p.SpeedKmh == "" {
		o.AddFlag(domain.FlagSpeedMissing)
	} else if v, err := strconv.ParseFloat(p.SpeedKmh, 64); err != nil || !finite(v) || v < 0 || (pol.SpeedHardMaxKmh > 0 && v > pol.SpeedHardMaxKmh) {
		o.AddFlag(domain.FlagSpeedInvalid)
	} else {
		mps := v / 3.6
		o.SpeedMps = &mps
		if pol.VehicleMaxKmh > 0 && v > pol.VehicleMaxKmh {
			o.AddFlag(domain.FlagSpeedSuspect)
		}
	}
	if c, err := strconv.ParseFloat(p.Course, 64); p.Course != "" && (err != nil || !finite(c) || c < 0 || c >= 360) {
		o.AddFlag(domain.FlagCourseInvalid)
	} else if err == nil {
		o.BearingDeg = &c
	}
	o.AddFlag(domain.FlagAltitudeUnavailable)
	return o
}

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }
