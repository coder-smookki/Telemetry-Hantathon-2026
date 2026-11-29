package domain

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"time"
)

// ContentSHA256 возвращает SHA-256 (64 шестнадцатеричных символа)
// содержания политики p: JSON-кодирование p без PolicyID и Version, со
// списком AltAutoPassKinds по возрастанию. Одинаковые правила под разными
// идентификаторами или версиями дают один хеш, любое изменение настройки -
// другой. Хешируется политика в том виде, в котором её получило ядро:
// нулевое и явное значение по умолчанию дают разные хеши, поэтому
// процессы собирают политику из DefaultPolicy, где все настройки заданы
// явно. Реестр политик отклоняет ту же пару (PolicyID, Version) с другим
// хешем (ports.ErrPolicyConflict). Ошибка - нечисловые значения (NaN,
// бесконечность), которые JSON не кодирует.
func (p Policy) ContentSHA256() (string, error) {
	p.PolicyID, p.Version = "", 0
	if p.AltAutoPassKinds != nil {
		p.AltAutoPassKinds = slices.Sorted(slices.Values(p.AltAutoPassKinds))
	}
	return digestJSON(p)
}

// RevisionDigest возвращает SHA-256 (hex) содержания ревизии v для
// хеш-цепочки: JSON-кодирование v с пустым ContentSHA256. Хранилище
// ревизий вычисляет его в Commit после того, как назначило Revision,
// Supersedes, CommittedAt и PrevSHA256 (ContentSHA256 предыдущей
// ревизии), и записывает в v.ContentSHA256; проверка цепочки повторяет
// расчёт по прочитанной ревизии. Кодирование детерминировано: поля в
// порядке объявления, ключи карт по возрастанию, моменты времени - как
// хранятся (хранилище записывает их в UTC). Поля Verdict поэтому не
// переименовываются и не удаляются, а новые поля получают omitempty или
// omitzero, чтобы старые ревизии сохраняли свой хеш. Ошибка - значение,
// которое JSON не кодирует.
func RevisionDigest(v Verdict) (string, error) {
	v.ContentSHA256 = ""
	return digestJSON(v)
}

// ObservationDigest возвращает SHA-256 (hex) множества наблюдений obs для
// Verdict.InputDigest: наблюдения упорядочиваются по (SourceID, EventID),
// каждое кодируется в JSON без полей хранилища (IngestOffset, RawRef) и
// без ReceivedAt, с EventTime в UTC и признаками по возрастанию; строки
// разделяются переводом строки. Порядок входа хеш не меняет, а другое
// содержание любой точки (координаты, время, признаки, версия правил
// качества) меняет. Пара (SourceID, EventID) уникальна в истории
// наблюдений (повтор доставки отбрасывает журнал), поэтому функция
// дубликаты не убирает. Пустое множество тоже имеет хеш. Ошибка -
// значение, которое JSON не кодирует.
func ObservationDigest(obs []Observation) (string, error) {
	sorted := slices.Clone(obs)
	slices.SortFunc(sorted, func(a, b Observation) int {
		return cmp.Or(cmp.Compare(a.SourceID, b.SourceID), cmp.Compare(a.EventID, b.EventID))
	})
	h := sha256.New()
	for _, o := range sorted {
		o.IngestOffset, o.RawRef, o.ReceivedAt, o.EventTime = 0, "", time.Time{}, o.EventTime.UTC()
		if o.Flags != nil {
			o.Flags = slices.Sorted(slices.Values(o.Flags))
		}
		b, err := json.Marshal(o)
		if err != nil {
			return "", fmt.Errorf("observation digest %s/%s: %w", o.SourceID, o.EventID, err)
		}
		h.Write(b)
		h.Write([]byte{'\n'})
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// digestJSON возвращает SHA-256 (hex) JSON-кодирования v.
func digestJSON(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

// MeasurementKey - ключ измерения для дедупликации между источниками
// (telemetry-08): арендатор, устройство, время измерения в целых секундах
// Unix (с отбрасыванием долей) и координаты в единицах 1e-5 градуса
// (округление до ближайшего, половина - от нуля). Одно правило для журнала
// в памяти и журнала PostgreSQL: новое наблюдение, ключ измерения которого
// уже принят от другого источника, получает DUPLICATE_CROSS_SOURCE и не
// пополняет историю.
type MeasurementKey struct {
	TenantID string
	DeviceID string
	UnixS    int64
	LatE5    int64
	LonE5    int64
}

// MeasurementOf возвращает ключ измерения наблюдения o; false - у
// наблюдения нет координаты или времени измерения, и дедупликация между
// источниками к нему не применяется.
func MeasurementOf(o Observation) (MeasurementKey, bool) {
	if o.Pos == nil || o.EventTime.IsZero() {
		return MeasurementKey{}, false
	}
	return MeasurementKey{
		TenantID: o.TenantID, DeviceID: o.DeviceID, UnixS: o.EventTime.UTC().Unix(),
		LatE5: int64(math.Round(o.Pos.Lat * 1e5)), LonE5: int64(math.Round(o.Pos.Lon * 1e5)),
	}, true
}
