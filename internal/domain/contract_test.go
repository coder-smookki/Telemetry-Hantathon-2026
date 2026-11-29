package domain

import (
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"pgregory.net/rapid"
)

// utc5 - синтетический пояс плана UTC+5 без перехода на летнее время.
var utc5 = time.FixedZone("UTC+5", 5*3600)

// TestWave5FlagSemantics проверяет смысл признаков качества волны 5
// (telemetry-01, -02, -03, -07, -08, -09, -10, -14, -15, -16, -21,
// route-08): какие исключают координату, какие делают время
// неподтверждённым, а какие оставляют наблюдение доказательством.
func TestWave5FlagSemantics(t *testing.T) {
	p := LatLon{Lat: 10, Lon: 20}
	at := time.Date(2026, 11, 24, 5, 0, 0, 0, time.UTC)
	tests := []struct {
		scenario string
		flag     QualityFlag
		geometry bool
		time     bool
	}{
		{"telemetry-09", FlagFrozenPosition, false, true},
		{"telemetry-15", FlagBufferReplay, false, true},
		{"telemetry-16 axes", FlagAxisSwapped, false, true},
		{"telemetry-16 ddmm", FlagCoordFormatSuspect, false, true},
		{"telemetry-10", FlagGNSSSpoofSuspected, false, true},
		{"route-08", FlagWarmup, false, true},
		{"telemetry-08", FlagTimeConflict, false, true},
		{"telemetry-03 rollover", FlagGPSWeekRollover, false, false},
		{"telemetry-02", FlagTZSuspect, false, false},
		{"telemetry-03 implausible", FlagTimeImplausible, false, false},
		{"telemetry-01", FlagClockSkew, true, true},
		{"telemetry-21", FlagSpeedUnitsSuspect, true, true},
		{"telemetry-07", FlagIDReused, true, true},
		{"wave 4 spike", FlagPositionSpike, false, true},
		{"wave 4 future", FlagTimeFuture, false, false},
		{"wave 4 speed", FlagSpeedSuspect, true, true},
	}
	for _, tc := range tests {
		o := Observation{EventTime: at, Pos: &p, Flags: []QualityFlag{tc.flag}}
		if o.UsableForGeometry() != tc.geometry || o.TimeTrusted() != tc.time {
			t.Errorf("%s %s: usable %v trusted %v, want %v %v", tc.scenario, tc.flag, o.UsableForGeometry(), o.TimeTrusted(), tc.geometry, tc.time)
		}
	}
}

// TestRecomputeWindowCustomerDecision2 проверяет окна пересчёта по
// решению заказчика 2: автоматика до конца даты суточного наряда в поясе
// плана, затем диспетчер или инженер до конца горизонта (7 суток), затем
// только инженер; ночной рейс завершается автоматически после полуночи;
// граница суток 03:00 сдвигает конец наряда; горизонт вне 1..31 - ошибка.
func TestRecomputeWindowCustomerDecision2(t *testing.T) {
	end := time.Date(2026, 11, 24, 10, 0, 0, 0, utc5)
	w, err := NewRecomputeWindow("2026-11-24", utc5, 0, end, 900, DefaultCorrectionHorizonDays)
	if err != nil {
		t.Fatal(err)
	}
	wantAuto := time.Date(2026, 11, 24, 19, 0, 0, 0, time.UTC)
	wantHorizon := time.Date(2026, 12, 1, 19, 0, 0, 0, time.UTC)
	if !w.AutoUntil.Equal(wantAuto) || !w.HorizonUntil.Equal(wantHorizon) {
		t.Fatalf("window %+v, want auto %v horizon %v", w, wantAuto, wantHorizon)
	}
	stages := []struct {
		at   time.Time
		want RecomputeStage
	}{
		{end, RecomputeAuto},
		{wantAuto.Add(-time.Second), RecomputeAuto},
		{wantAuto, RecomputeManual},
		{wantHorizon.Add(-time.Second), RecomputeManual},
		{wantHorizon, RecomputeEngineer},
		{wantHorizon.Add(240 * time.Hour), RecomputeEngineer},
	}
	for _, s := range stages {
		if got := w.Stage(s.at); got != s.want {
			t.Errorf("stage at %v = %s, want %s", s.at, got, s.want)
		}
	}
	night := time.Date(2026, 11, 25, 0, 20, 0, 0, utc5)
	nw, err := NewRecomputeWindow("2026-11-24", utc5, 0, night, 900, 1)
	if err != nil {
		t.Fatal(err)
	}
	if want := night.Add(900 * time.Second).UTC(); !nw.AutoUntil.Equal(want) || !nw.HorizonUntil.Equal(time.Date(2026, 11, 25, 19, 0, 0, 0, time.UTC)) {
		t.Fatalf("night trip window %+v, auto want %v", nw, want)
	}
	bw, err := NewRecomputeWindow("2026-11-24", utc5, 3*3600, end, 900, 7)
	if err != nil {
		t.Fatal(err)
	}
	if want := time.Date(2026, 11, 24, 22, 0, 0, 0, time.UTC); !bw.AutoUntil.Equal(want) {
		t.Fatalf("service day boundary 03:00: auto %v, want %v", bw.AutoUntil, want)
	}
	for _, days := range []int{0, 32, -1} {
		if _, err := NewRecomputeWindow("2026-11-24", utc5, 0, end, 900, days); !errors.Is(err, ErrServiceDay) {
			t.Errorf("horizon %d: error %v", days, err)
		}
	}
	if _, err := NewRecomputeWindow("24.11.2026", utc5, 0, end, 900, 7); !errors.Is(err, ErrServiceDay) {
		t.Errorf("bad date: error %v", err)
	}
	if _, err := NewRecomputeWindow("2026-11-24", utc5, 86400, end, 900, 7); !errors.Is(err, ErrServiceDay) {
		t.Errorf("bad day start: error %v", err)
	}
}

// TestServiceDayInstantStops14 проверяет время расписания в секундах суток
// обслуживания (stops-14): на 24.11 в поясе +05:00 времена 23:40, 24:05 и
// 24:20 дают 18:40Z, 19:05Z и 19:20Z того же числа, а рейс после полуночи
// остаётся рейсом суток 24.11; дата суток для момента учитывает границу
// суток обслуживания.
func TestServiceDayInstantStops14(t *testing.T) {
	cases := []struct {
		offsetS int
		want    time.Time
	}{
		{23*3600 + 40*60, time.Date(2026, 11, 24, 18, 40, 0, 0, time.UTC)},
		{24*3600 + 5*60, time.Date(2026, 11, 24, 19, 5, 0, 0, time.UTC)},
		{24*3600 + 20*60, time.Date(2026, 11, 24, 19, 20, 0, 0, time.UTC)},
		{0, time.Date(2026, 11, 23, 19, 0, 0, 0, time.UTC)},
	}
	for _, c := range cases {
		got, err := ServiceDayInstant("2026-11-24", utc5, c.offsetS)
		if err != nil || !got.Equal(c.want) || got.Location() != time.UTC {
			t.Errorf("offset %d: %v %v, want %v UTC", c.offsetS, got, err, c.want)
		}
	}
	if _, err := ServiceDayInstant("2026-11-24", utc5, -1); !errors.Is(err, ErrServiceDay) {
		t.Errorf("negative offset: %v", err)
	}
	if got, _ := ServiceDayInstant("2026-11-24", nil, 3600); !got.Equal(time.Date(2026, 11, 24, 1, 0, 0, 0, time.UTC)) {
		t.Errorf("nil location: %v", got)
	}
	dates := []struct {
		at        time.Time
		dayStartS int
		want      string
	}{
		{time.Date(2026, 11, 25, 1, 30, 0, 0, utc5), 3 * 3600, "2026-11-24"},
		{time.Date(2026, 11, 25, 3, 0, 0, 0, utc5), 3 * 3600, "2026-11-25"},
		{time.Date(2026, 11, 25, 1, 30, 0, 0, utc5), 0, "2026-11-25"},
		{time.Date(2026, 11, 24, 19, 30, 0, 0, time.UTC), 0, "2026-11-25"},
	}
	for _, d := range dates {
		if got := ServiceDateOf(d.at, utc5, d.dayStartS); got != d.want {
			t.Errorf("service date of %v (start %d) = %s, want %s", d.at, d.dayStartS, got, d.want)
		}
	}
}

// TestCalendarDayTypeStops15 проверяет выбор типа дня календаря
// (stops-15): будни Пн-Пт, исключение 04.11 - выходной, поэтому на 03 и
// 05.11 действует расписание будней, а на 04.11 - выходных; праздник
// получает тип праздничного дня; вне срока действия движения нет;
// исключение без типа дня - день без движения; неверная маска - ошибка.
func TestCalendarDayTypeStops15(t *testing.T) {
	c := ServiceCalendar{
		CalendarID: "syn-1", ValidFrom: "2026-11-01", ValidTo: "2026-11-30",
		DayTypes:       []DayType{{ID: "weekday", Weekdays: "1111100"}, {ID: "weekend", Weekdays: "0000011"}},
		Holidays:       []CalendarHoliday{{Date: "2026-11-02", Name: "синтетический праздник"}},
		Exceptions:     []CalendarException{{Date: "2026-11-04", DayType: "weekend", Reason: "перенос"}, {Date: "2026-11-05", DayType: "weekday"}, {Date: "2026-11-27"}},
		HolidayDayType: "weekend",
	}
	cases := []struct {
		date    string
		dayType string
		service bool
	}{
		{"2026-11-03", "weekday", true},
		{"2026-11-04", "weekend", true},
		{"2026-11-05", "weekday", true},
		{"2026-11-07", "weekend", true},
		{"2026-11-02", "weekend", true},
		{"2026-11-27", "", false},
		{"2026-12-01", "", false},
		{"2026-10-31", "", false},
	}
	for _, tc := range cases {
		got, ok, err := c.DayTypeOn(tc.date)
		if err != nil || got != tc.dayType || ok != tc.service {
			t.Errorf("%s: %q %v %v, want %q %v", tc.date, got, ok, err, tc.dayType, tc.service)
		}
	}
	if _, _, err := c.DayTypeOn("03.11.2026"); err == nil {
		t.Error("malformed date accepted")
	}
	bad := ServiceCalendar{CalendarID: "syn-2", DayTypes: []DayType{{ID: "x", Weekdays: "11111"}}}
	if _, _, err := bad.DayTypeOn("2026-11-03"); err == nil {
		t.Error("short weekday mask accepted")
	}
	bad.DayTypes[0].Weekdays = "1111x00"
	if _, _, err := bad.DayTypeOn("2026-11-03"); err == nil {
		t.Error("weekday mask with other characters accepted")
	}
}

// TestPolicyContentSHA256Stream05 проверяет хеш содержания политики
// (stream-05): идентификатор и версия в хеш не входят, любое изменение
// настройки меняет хеш, порядок видов автоматического зачёта по
// альтернативным доказательствам не важен, NaN - ошибка.
func TestPolicyContentSHA256Stream05(t *testing.T) {
	base := DefaultPolicy("p", 100)
	h, err := base.ContentSHA256()
	if err != nil || len(h) != 64 {
		t.Fatalf("hash %q %v", h, err)
	}
	renamed := base
	renamed.PolicyID, renamed.Version = "other", 9
	if got, _ := renamed.ContentSHA256(); got != h {
		t.Fatal("policy id and version changed the content hash")
	}
	changed := DefaultPolicy("p", 150)
	if got, _ := changed.ContentSHA256(); got == h {
		t.Fatal("threshold change kept the content hash")
	}
	horizon := base
	horizon.CorrectionHorizonDays = 1
	if got, _ := horizon.ContentSHA256(); got == h {
		t.Fatal("correction horizon change kept the content hash")
	}
	a, b := base, base
	a.AltAutoPassKinds = []string{SourceKindWiFi, string(VisitByBeacon)}
	b.AltAutoPassKinds = []string{string(VisitByBeacon), SourceKindWiFi}
	ha, _ := a.ContentSHA256()
	hb, _ := b.ContentSHA256()
	if ha != hb || ha == h || a.AltAutoPassKinds[0] != SourceKindWiFi {
		t.Fatalf("kinds order: %s %s (base %s); input changed: %v", ha, hb, h, a.AltAutoPassKinds)
	}
	nan := base
	nan.StopMinPct = math.NaN()
	if _, err := nan.ContentSHA256(); err == nil {
		t.Fatal("NaN policy hashed")
	}
}

// sampleVerdict возвращает синтетическую ревизию с ручным решением,
// охватом, ожидающими данными и полями хеш-цепочки.
func sampleVerdict() Verdict {
	at := time.Date(2026, 11, 24, 5, 0, 0, 123456789, time.UTC)
	from, to := 120.5, 980.25
	return Verdict{
		TripID: "SYN/2026-11-24/1F", TenantID: "t1", PatternID: "SYN-F", PlanVersion: "v1",
		PolicyID: "p", PolicyVersion: 2, AlgorithmVersion: "trace-3", Revision: 3,
		Lifecycle: LifecycleFinished, Status: StatusFinal, Result: TriPass, AutoResult: TriFail,
		ReasonCodes: []string{ReasonManualCredit, ReasonOffRoute},
		C:           Criterion{Enabled: true, State: TriFail, Reasons: []string{ReasonOffRoute}},
		Violations:  []Event{{ID: "SYN/off/1", Type: EventOffRoute, RouteFromM: &from, RouteToM: &to, Confirmed: true, Subtype: SubtypeOutOfSequence}},
		Manual: &ManualDecision{TripID: "SYN/2026-11-24/1F", TenantID: "t1", Result: TriPass, Reason: "объезд по указанию", DecidedBy: "disp", DecidedAt: at,
			Kind: DecisionCredit, Scope: EventScope{"SYN/off/1": EventOffRoute}, BaseRevision: 2, BaseAutoResult: TriFail},
		ServiceDate: "2026-11-24", PolicySHA256: "ab", InputDigest: "cd", InputMaxOffset: 42, PrevSHA256: "ef", ContentSHA256: "00",
		CommittedAt: at, Actor: "disp", FinishTrigger: FinishPlannedEnd, FinishedAt: at,
		Pending:       PendingData{Count: 3, Since: at, NewestEventTime: at, Reason: ReasonLateDataPending},
		NeedsDecision: NeedsDecision{Since: at, Events: EventScope{"SYN/off/2": EventOffRoute, "SYN/skip/1": EventSectionSkipped}},
		EvaluatedAt:   at, InputWatermark: at,
	}
}

// TestRevisionDigestProduct19 проверяет хеш ревизии для хеш-цепочки
// (product-19): ContentSHA256 в хеш не входит, изменение любого поля
// решения меняет хеш, хеш переживает кодирование в JSON и обратно (как
// при чтении ревизии из хранилища), а ревизия без полей волны 5 кодируется
// без новых ключей.
func TestRevisionDigestProduct19(t *testing.T) {
	v := sampleVerdict()
	h, err := RevisionDigest(v)
	if err != nil || len(h) != 64 {
		t.Fatalf("digest %q %v", h, err)
	}
	other := v
	other.ContentSHA256 = h
	if got, _ := RevisionDigest(other); got != h {
		t.Fatal("content hash field changed the digest")
	}
	other.PrevSHA256 = "ff"
	if got, _ := RevisionDigest(other); got == h {
		t.Fatal("previous hash change kept the digest")
	}
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var back Verdict
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	if got, _ := RevisionDigest(back); got != h {
		t.Fatalf("digest changed after a JSON round trip: %s != %s", got, h)
	}
	old, err := json.Marshal(Verdict{TripID: "T", TenantID: "t", Stops: []StopVisit{{Seq: 1, Status: VisitOnTime}}, Violations: []Event{{ID: "e", Type: EventOffRoute}}})
	if err != nil {
		t.Fatal(err)
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(old, &keys); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"service_date", "policy_sha256", "input_digest", "input_max_offset", "prev_sha256", "content_sha256", "committed_at", "actor", "finish_trigger", "finished_at", "assignment_id", "pending", "needs_decision"} {
		if _, ok := keys[k]; ok {
			t.Errorf("zero wave 5 field %s is encoded", k)
		}
	}
	for _, s := range []string{`"miss_proof"`, `"pass_bounds"`, `"subtype"`} {
		if strings.Contains(string(old), s) {
			t.Errorf("zero wave 5 field %s is encoded", s)
		}
	}
}

// genObservation порождает синтетическое наблюдение с уникальным
// идентификатором события i.
func genObservation(t *rapid.T, i int) Observation {
	lat := rapid.Float64Range(-80, 80).Draw(t, "lat")
	lon := rapid.Float64Range(-170, 170).Draw(t, "lon")
	sec := rapid.IntRange(0, 86400).Draw(t, "sec")
	o := Observation{
		TenantID: "t1", SourceID: rapid.SampledFrom([]string{"s1", "s2"}).Draw(t, "source"), DeviceID: "SYN-1",
		EventID: "e" + string(rune('a'+i%26)) + string(rune('a'+i/26)), EventIDKind: EventIDSource,
		EventTime:  time.Date(2026, 11, 24, 0, 0, sec, 0, time.UTC),
		ReceivedAt: time.Date(2026, 11, 24, 0, 0, sec+rapid.IntRange(0, 600).Draw(t, "delay"), 0, time.UTC),
		Pos:        &LatLon{Lat: lat, Lon: lon}, QualityVersion: "q3",
		IngestOffset: rapid.Int64Range(0, 1000).Draw(t, "offset"),
	}
	if rapid.Bool().Draw(t, "flags") {
		o.Flags = []QualityFlag{FlagSpeedSuspect, FlagClockSkew}
	}
	return o
}

// TestObservationDigestProperty проверяет свойства отпечатка множества
// наблюдений (product-19): порядок входа, время приёма, смещение в потоке
// и порядок признаков не меняют отпечаток, а другая координата или время
// одной точки меняют.
func TestObservationDigestProperty(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		n := rapid.IntRange(1, 40).Draw(t, "n")
		obs := make([]Observation, n)
		for i := range obs {
			obs[i] = genObservation(t, i)
		}
		h, err := ObservationDigest(obs)
		if err != nil {
			t.Fatal(err)
		}
		perm := rapid.Permutation(obs).Draw(t, "perm")
		for i := range perm {
			perm[i].ReceivedAt = perm[i].ReceivedAt.Add(time.Hour)
			perm[i].IngestOffset += 7
			perm[i].RawRef = "raw/other"
			if len(perm[i].Flags) == 2 {
				perm[i].Flags = []QualityFlag{perm[i].Flags[1], perm[i].Flags[0]}
			}
		}
		if got, _ := ObservationDigest(perm); got != h {
			t.Fatalf("digest depends on order or store fields: %s != %s", got, h)
		}
		k := rapid.IntRange(0, n-1).Draw(t, "k")
		moved := append([]Observation(nil), obs...)
		p := *moved[k].Pos
		p.Lat += 1e-6
		moved[k].Pos = &p
		if got, _ := ObservationDigest(moved); got == h {
			t.Fatal("moved point kept the digest")
		}
		late := append([]Observation(nil), obs...)
		late[k].EventTime = late[k].EventTime.Add(time.Second)
		if got, _ := ObservationDigest(late); got == h {
			t.Fatal("shifted point time kept the digest")
		}
	})
	empty, err := ObservationDigest(nil)
	if err != nil || len(empty) != 64 {
		t.Fatalf("empty set digest %q %v", empty, err)
	}
}

// TestReasonClassesProduct06 проверяет классы причин для сводки
// (product-06): каждый код причины domain классифицирован, доказанные
// сходы и пропуски - Proven, недостаток данных и ожидающее назначение -
// Data, ошибки плана и настройки - Config, неизвестный код - пустой класс.
func TestReasonClassesProduct06(t *testing.T) {
	all := []string{
		ReasonOffRoute, ReasonCheckpointMissed, ReasonCheckpointOutOfWindow, ReasonStopShareBelowMin, ReasonStopOutOfWindow,
		ReasonInsufficientEvidence, ReasonObservationGap, ReasonPolicyInvalid, ReasonNoCheckpoints, ReasonNoSchedule,
		ReasonManualCredit, ReasonManualFail, ReasonGNSSInterference, ReasonGNSSGroupSpoof, ReasonOdometerDetour, ReasonRouteNotCompleted,
		ReasonNoRouteMovement, ReasonSectionSkipped, ReasonUnconfirmedDeviation, ReasonAltEvidenceOnly, ReasonAssignmentPending, ReasonAssignmentUnresolved,
		ReasonSubstitutionSuspected, ReasonDeviceIDCollision, ReasonAssignmentAfterTrip, ReasonPlanMissing, ReasonTripCancelled,
		ReasonLateDataPending, ReasonLateDataAfterHorizon,
	}
	for _, code := range all {
		if ReasonClassOf(code) == "" {
			t.Errorf("reason %s has no class", code)
		}
	}
	want := map[string]ReasonClass{
		ReasonOffRoute: ReasonClassProven, ReasonSectionSkipped: ReasonClassProven, ReasonStopShareBelowMin: ReasonClassProven,
		ReasonInsufficientEvidence: ReasonClassData, ReasonNoRouteMovement: ReasonClassData, ReasonAssignmentPending: ReasonClassData,
		ReasonNoCheckpoints: ReasonClassConfig, ReasonPlanMissing: ReasonClassConfig, ReasonAssignmentUnresolved: ReasonClassConfig,
		ReasonManualCredit: ReasonClassManual, ReasonTripCancelled: ReasonClassCancelled, "SOMETHING_NEW": "",
	}
	for code, class := range want {
		if got := ReasonClassOf(code); got != class {
			t.Errorf("%s: class %q, want %q", code, got, class)
		}
	}
}

// TestDecisionKindAndBinding проверяет вид ручного решения по итогу у
// ревизий без вида, явный вид снятия рейса, период действия привязки
// устройства (telemetry-17) и длительность 1024 недель GPS
// (telemetry-03).
func TestDecisionKindAndBinding(t *testing.T) {
	if (ManualDecision{Result: TriPass}).EffectiveKind() != DecisionCredit || (ManualDecision{Result: TriFail}).EffectiveKind() != DecisionFail ||
		(ManualDecision{Result: TriFail, Kind: DecisionCancel}).EffectiveKind() != DecisionCancel {
		t.Fatal("effective decision kind")
	}
	from := time.Date(2026, 11, 24, 6, 0, 0, 0, time.UTC)
	b := DeviceBinding{DeviceID: "SYN-D1", VehicleID: "SYN-V1", Role: DevicePrimary, ValidFrom: from, ValidTo: from.Add(2 * time.Hour)}
	for at, want := range map[time.Time]bool{from: true, from.Add(-time.Second): false, from.Add(2*time.Hour - time.Second): true, from.Add(2 * time.Hour): false} {
		if b.ActiveAt(at) != want {
			t.Errorf("binding active at %v: want %v", at, want)
		}
	}
	b.ValidTo = time.Time{}
	if !b.ActiveAt(from.Add(1000 * time.Hour)) {
		t.Error("open binding expired")
	}
	if GPSWeekRolloverS != 619315200 {
		t.Errorf("GPS week rollover %d s", GPSWeekRolloverS)
	}
}

// TestMeasurementOf проверяет ключ измерения: доли секунды отбрасываются,
// координаты округляются до 1e-5 градуса, точка без координат или времени
// ключа не имеет.
func TestMeasurementOf(t *testing.T) {
	o := Observation{TenantID: "t", DeviceID: "d", EventTime: time.Date(2026, 1, 1, 0, 0, 1, 999_000_000, time.UTC),
		Pos: &LatLon{Lat: 61.000004, Lon: -69.000006}}
	k, ok := MeasurementOf(o)
	want := MeasurementKey{TenantID: "t", DeviceID: "d", UnixS: o.EventTime.Unix(), LatE5: 6100000, LonE5: -6900001}
	if !ok || k != want {
		t.Fatalf("MeasurementOf = %+v %v, want %+v", k, ok, want)
	}
	if _, ok := MeasurementOf(Observation{EventTime: o.EventTime}); ok {
		t.Fatal("point without coordinates has a measurement key")
	}
	if _, ok := MeasurementOf(Observation{Pos: o.Pos}); ok {
		t.Fatal("point without event time has a measurement key")
	}
}
