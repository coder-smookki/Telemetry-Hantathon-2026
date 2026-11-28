package telemetry

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"transitlab/internal/domain"
)

// Форматы входящих сообщений источников (поле ports.RawMessage.Format).
// beacon-json - посещение остановки по Bluetooth-маяку (ParseBeaconJSON).
const (
	FormatPointJSON  = "point-json"
	FormatCtrlCSVRow = "ctrl-csv-row"
	FormatBeaconJSON = "beacon-json"
)

// ErrPointFormat возвращается, если сообщение нельзя разобрать как точку:
// повреждённый JSON или CSV, отсутствует идентификатор устройства, неверный
// тип служебного поля.
var ErrPointFormat = errors.New("telemetry: malformed point message")

// ctrlColumns - порядок колонок строки CTRL-RZV без заголовка.
var ctrlColumns = []string{"DeviceCode", "Longitude", "Latitude", "Speed", "Course", "DeviceTime"}

// PointOptions задаёт параметры разбора одного сообщения. Location - пояс
// поля DeviceTime для строк CTRL-RZV (nil - пояс не подтверждён, время
// измерения не назначается); для point-json пояс берётся из самой метки
// времени. ReceivedAt - время приёма сообщения сервером. Policy задаёт пороги
// физической валидности и допуск будущей метки FutureToleranceS в секундах.
type PointOptions struct {
	TenantID   string
	SourceID   string
	Location   *time.Location
	ReceivedAt time.Time
	Policy     domain.Policy
}

// ParsedPoint - результат разбора сообщения: нормализованное наблюдение и
// SHA-256 канонического содержимого точки (без времени приёма и без
// идентификатора события), по которому журнал отличает повтор от конфликта.
type ParsedPoint struct {
	Observation   domain.Observation
	PayloadSHA256 string
}

type pointWire struct {
	VehicleID  string          `json:"vehicle_id"`
	Timestamp  string          `json:"timestamp"`
	Latitude   json.RawMessage `json:"latitude"`
	Longitude  json.RawMessage `json:"longitude"`
	SpeedKmh   json.RawMessage `json:"speed_kmh"`
	Course     json.RawMessage `json:"course"`
	AltitudeM  json.RawMessage `json:"altitude_m"`
	EventID    *string         `json:"event_id"`
	SourceSeq  *int64          `json:"source_seq"`
	SourceKind *string         `json:"source_kind"`
	AccuracyM  json.RawMessage `json:"accuracy_m"`
	OdometerM  json.RawMessage `json:"odometer_m"`
}

// ParsePointJSON разбирает объект формата точки {vehicle_id, timestamp
// (ISO 8601 со смещением), latitude, longitude, speed_kmh, course и
// необязательные event_id, source_seq, altitude_m, source_kind, accuracy_m,
// odometer_m} с семантикой Normalize (путь TimeIsUTC). Числовые поля
// принимаются числом или строкой; невалидное поле помечается признаком
// качества и не отменяет остальные поля. Если event_id задан, он становится
// идентификатором (EventIDSource), иначе присваивается fingerprint
// канонического содержимого. Высота без datum получает
// ALTITUDE_NOT_EVALUATED, отсутствие высоты - ALTITUDE_NOT_AVAILABLE.
// source_kind - вид источника координаты: gnss (по умолчанию),
// dead_reckoning или wifi; другое значение - ошибка. accuracy_m -
// заявленная погрешность в метрах, odometer_m - накопленный пробег по
// одометру в метрах: отрицательное или нечисловое значение не сохраняется и
// получает ACCURACY_INVALID или ODOMETER_INVALID. Новые поля входят в
// каноническое содержимое только когда заданы (gnss равен отсутствию поля),
// поэтому точки без них сохраняют прежние fingerprint и SHA-256. Метка позже
// ReceivedAt более чем на FutureToleranceS секунд получает TIME_FUTURE.
// Ошибка ErrPointFormat - сообщение не принимается.
func ParsePointJSON(payload []byte, opt PointOptions) (ParsedPoint, error) {
	var w pointWire
	if err := json.Unmarshal(payload, &w); err != nil {
		return ParsedPoint{}, fmt.Errorf("%w: %v", ErrPointFormat, err)
	}
	device := strings.TrimSpace(w.VehicleID)
	if !validIdent(device) {
		return ParsedPoint{}, fmt.Errorf("%w: vehicle_id must be 1-%d bytes of UTF-8 without control characters", ErrPointFormat, MaxIdentBytes)
	}
	if w.EventID != nil && strings.TrimSpace(*w.EventID) != "" && !validIdent(strings.TrimSpace(*w.EventID)) {
		return ParsedPoint{}, fmt.Errorf("%w: event_id must be 1-%d bytes of UTF-8 without control characters", ErrPointFormat, MaxIdentBytes)
	}
	kind, err := sourceKind(w.SourceKind)
	if err != nil {
		return ParsedPoint{}, err
	}
	raw := RawPoint{
		DeviceID:  device,
		Lat:       numberText(w.Latitude),
		Lon:       numberText(w.Longitude),
		SpeedKmh:  numberText(w.SpeedKmh),
		Course:    numberText(w.Course),
		TimeRaw:   strings.TrimSpace(w.Timestamp),
		TimeIsUTC: true,
	}
	obs := Normalize(raw, opt.TenantID, opt.SourceID, nil, opt.ReceivedAt, opt.Policy)
	obs.SourceSeq = w.SourceSeq
	alt := numberText(w.AltitudeM)
	if alt != "" {
		if v, err := strconv.ParseFloat(alt, 64); err == nil && finite(v) {
			obs.AltitudeM = &v
			obs.Flags = withoutFlag(obs.Flags, domain.FlagAltitudeUnavailable)
			obs.AddFlag(domain.FlagAltitudeNotEvaluated)
		}
	}
	canonTime := raw.TimeRaw
	if !obs.EventTime.IsZero() {
		canonTime = obs.EventTime.Format(time.RFC3339Nano)
	}
	seq := ""
	if w.SourceSeq != nil {
		seq = strconv.FormatInt(*w.SourceSeq, 10)
	}
	fields := []string{device, canonTime, raw.Lat, raw.Lon, raw.SpeedKmh, raw.Course, alt, seq}
	if kind != domain.SourceKindGNSS {
		obs.SourceKind = kind
		fields = append(fields, "kind="+kind)
	}
	if acc := numberText(w.AccuracyM); acc != "" {
		fields = append(fields, "acc="+acc)
		obs.AccuracyM = nonNegative(acc, &obs, domain.FlagAccuracyInvalid)
	}
	if odo := numberText(w.OdometerM); odo != "" {
		fields = append(fields, "odo="+odo)
		obs.OdometerM = nonNegative(odo, &obs, domain.FlagOdometerInvalid)
	}
	canonical := strings.Join(fields, "\x1f")
	digest := sha256.Sum256([]byte(canonical))
	if w.EventID != nil && strings.TrimSpace(*w.EventID) != "" {
		obs.EventID = strings.TrimSpace(*w.EventID)
		obs.EventIDKind = domain.EventIDSource
	} else {
		fp := sha256.Sum256([]byte(strings.Join([]string{opt.TenantID, opt.SourceID, canonical}, "\x1f")))
		obs.EventID = "fp:" + hex.EncodeToString(fp[:16])
		obs.EventIDKind = domain.EventIDFingerprint
	}
	flagFuture(&obs, opt.ReceivedAt, opt.Policy.FutureToleranceS)
	return ParsedPoint{Observation: obs, PayloadSHA256: hex.EncodeToString(digest[:])}, nil
}

// ParseCtrlRow разбирает одну строку данных CTRL-RZV в порядке колонок
// DeviceCode, Longitude, Latitude, Speed (км/ч), Course, DeviceTime либо пару
// "заголовок источника + строка данных". Время DeviceTime трактуется в поясе
// opt.Location; идентификатор - fingerprint исходных полей, тот же, что даёт
// ParseCtrlCSV для этой строки. Ошибка ErrPointFormat - строка не принимается.
func ParseCtrlRow(payload []byte, opt PointOptions) (ParsedPoint, error) {
	cr := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(payload, []byte("\ufeff"))))
	cr.TrimLeadingSpace = true
	cr.FieldsPerRecord = -1
	recs, err := cr.ReadAll()
	if err != nil {
		return ParsedPoint{}, fmt.Errorf("%w: %v", ErrPointFormat, err)
	}
	idx := map[string]int{}
	for i, c := range ctrlColumns {
		idx[c] = i
	}
	if len(recs) == 2 {
		idx = map[string]int{}
		for i, h := range recs[0] {
			idx[strings.TrimSpace(h)] = i
		}
		recs = recs[1:]
	}
	if len(recs) != 1 {
		return ParsedPoint{}, fmt.Errorf("%w: expected one data row, got %d", ErrPointFormat, len(recs))
	}
	rec := recs[0]
	field := func(c string) (string, bool) {
		i, ok := idx[c]
		if !ok || i >= len(rec) {
			return "", false
		}
		return strings.TrimSpace(rec[i]), true
	}
	vals := make(map[string]string, len(ctrlColumns))
	for _, c := range ctrlColumns {
		v, ok := field(c)
		if !ok {
			return ParsedPoint{}, fmt.Errorf("%w: missing column %s", ErrPointFormat, c)
		}
		vals[c] = v
	}
	if vals["DeviceCode"] == "" || vals["DeviceCode"] == "DeviceCode" {
		return ParsedPoint{}, fmt.Errorf("%w: empty DeviceCode", ErrPointFormat)
	}
	if !validIdent(vals["DeviceCode"]) {
		return ParsedPoint{}, fmt.Errorf("%w: DeviceCode must be 1-%d bytes of UTF-8 without control characters", ErrPointFormat, MaxIdentBytes)
	}
	raw := RawPoint{
		DeviceID: vals["DeviceCode"],
		Lat:      vals["Latitude"],
		Lon:      vals["Longitude"],
		SpeedKmh: vals["Speed"],
		Course:   vals["Course"],
		TimeRaw:  vals["DeviceTime"],
	}
	obs := Normalize(raw, opt.TenantID, opt.SourceID, opt.Location, opt.ReceivedAt, opt.Policy)
	flagFuture(&obs, opt.ReceivedAt, opt.Policy.FutureToleranceS)
	digest := sha256.Sum256([]byte(strings.Join([]string{raw.DeviceID, raw.TimeRaw, raw.Lat, raw.Lon, raw.SpeedKmh, raw.Course}, "\x1f")))
	return ParsedPoint{Observation: obs, PayloadSHA256: hex.EncodeToString(digest[:])}, nil
}

// MaxIdentBytes - наибольшая длина идентификатора устройства и события
// источника в байтах: длиннее не помещается в индексы хранилища и в
// заголовки брокера.
const MaxIdentBytes = 128

// validIdent сообщает, пригоден ли s как идентификатор устройства или
// события: от 1 до MaxIdentBytes байт корректного UTF-8 без управляющих
// символов (нулевой байт PostgreSQL не принимает в тексте).
func validIdent(s string) bool {
	if s == "" || len(s) > MaxIdentBytes || !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// numberText приводит числовое поле JSON к канонической строке: число или
// строку с числом - к кратчайшей десятичной записи, прочую строку - к
// обрезанному тексту, null и отсутствие поля - к пустой строке.
func numberText(raw json.RawMessage) string {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" {
		return ""
	}
	if strings.HasPrefix(s, `"`) {
		var str string
		if err := json.Unmarshal(raw, &str); err != nil {
			return s
		}
		s = strings.TrimSpace(str)
	}
	if v, err := strconv.ParseFloat(s, 64); err == nil {
		return strconv.FormatFloat(v, 'f', -1, 64)
	}
	return s
}

// sourceKind проверяет поле source_kind точки: пусто и gnss - спутниковая
// навигация, dead_reckoning и wifi - альтернативные источники; другое
// значение - ErrPointFormat.
func sourceKind(v *string) (string, error) {
	if v == nil {
		return domain.SourceKindGNSS, nil
	}
	switch k := strings.TrimSpace(*v); k {
	case "", domain.SourceKindGNSS:
		return domain.SourceKindGNSS, nil
	case domain.SourceKindDeadReckoning, domain.SourceKindWiFi:
		return k, nil
	}
	return "", fmt.Errorf("%w: source_kind must be gnss, dead_reckoning or wifi", ErrPointFormat)
}

// nonNegative разбирает конечное неотрицательное число text; иначе
// помечает наблюдение признаком flag и возвращает nil.
func nonNegative(text string, o *domain.Observation, flag domain.QualityFlag) *float64 {
	v, err := strconv.ParseFloat(text, 64)
	if err != nil || !finite(v) || v < 0 {
		o.AddFlag(flag)
		return nil
	}
	return &v
}

// flagFuture помечает наблюдение признаком TIME_FUTURE, если время измерения
// позже времени приёма receivedAt строго больше чем на toleranceS секунд.
func flagFuture(o *domain.Observation, receivedAt time.Time, toleranceS int) {
	if o.EventTime.IsZero() || receivedAt.IsZero() {
		return
	}
	if o.EventTime.Sub(receivedAt) > time.Duration(toleranceS)*time.Second {
		o.AddFlag(domain.FlagTimeFuture)
	}
}

// withoutFlag возвращает копию списка признаков без признака f.
func withoutFlag(flags []domain.QualityFlag, f domain.QualityFlag) []domain.QualityFlag {
	out := make([]domain.QualityFlag, 0, len(flags))
	for _, x := range flags {
		if x != f {
			out = append(out, x)
		}
	}
	return out
}
