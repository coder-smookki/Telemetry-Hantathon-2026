package routecontrol

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/geo"
)

// wave5Rule возвращает вход in с правилом схода волны 5 (без правила из
// исследования точности): тесты механики эпизодов с мгновенными скачками
// трека проверяют подтверждение по наблюдённой длительности.
func wave5Rule(in TraceInput) TraceInput {
	in.Policy = in.Policy.WithoutStudyDeviationRule()
	return in
}

// lateral строит трек по прямой линии straightLine со скоростью 8 м/с и
// шагом stepS секунд от 0 до toS: смещение от линии в метрах задаёт off по
// секундам от t0.
func lateral(prefix string, toS, stepS float64, off func(s float64) float64) []domain.Observation {
	return leg(prefix, 0, toS, stepS, 8, func(s float64) (float64, float64) { return 8 * s, off(s) })
}

// bump - смещение трапецией: подъём от 0 до peak со скоростью rate м/с с
// момента from, удержание до to, спуск с той же скоростью.
func bump(from, to, peak, rate float64) func(s float64) float64 {
	return func(s float64) float64 {
		switch {
		case s <= from:
			return 0
		case s <= to:
			return math.Min(peak, rate*(s-from))
		default:
			return math.Max(0, peak-rate*(s-to))
		}
	}
}

// timeS переводит секунды в time.Duration.
func timeS(s float64) time.Duration { return time.Duration(s * float64(time.Second)) }

// TestDefaultPolicyHasStudyRule проверяет, что политика по умолчанию
// включает правило схода «i15p2|pre|kr20|mz2|br300», а
// WithoutStudyDeviationRule возвращает правило волны 5: нулевые настройки не
// попадают в JSON политики, поэтому её хеш содержания равен хешу волны 5.
func TestDefaultPolicyHasStudyRule(t *testing.T) {
	p := domain.DefaultPolicy("t", 100)
	if p.TraceConfirmMode != domain.ConfirmInterpolatedSpan || p.TraceMinPoints != 2 || p.TraceArtifactMaxMps != 20 ||
		p.TraceArtifactNoiseK != 2 || p.TraceEpisodeMeanZ != 2 || p.TraceMaxGapS != 300 {
		t.Fatalf("default policy: %+v", p)
	}
	w := p.WithoutStudyDeviationRule()
	if w.TraceConfirmMode != domain.ConfirmObservedSpan || w.TraceMinPoints != 0 || w.TraceArtifactMaxMps != 0 || w.TraceEpisodeMeanZ != 0 {
		t.Fatalf("wave 5 rule: %+v", w)
	}
	a, errA := w.WithStudyDeviationRule().ContentSHA256()
	b, errB := p.ContentSHA256()
	if errA != nil || errB != nil || a != b {
		t.Fatalf("study rule round trip differs: %v %v", errA, errB)
	}
	raw, err := json.Marshal(w)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"trace_min_points", "trace_artifact_max_mps", "trace_artifact_noise_k", "trace_episode_mean_z"} {
		if strings.Contains(string(raw), key) {
			t.Fatalf("wave 5 rule must keep the wave 5 policy JSON (and hash), found %s", key)
		}
	}
}

// TestSparseShortDeviationConfirmedByInterpolation проверяет сбой «короткий
// сход при редкой телеметрии не подтверждается»: при шаге 10 с две точки в
// 250 м от трассы (наблюдённая длительность 10 с меньше удержания 15 с), а
// соседние в 60 м - время за порогом по интерполяции около 26 с,
// сход подтверждается; правило волны 5 (наблюдённая длительность) оставляет
// его кандидатом.
func TestSparseShortDeviationConfirmedByInterpolation(t *testing.T) {
	obs := lateral("s", 900, 10, func(s float64) float64 {
		switch {
		case s == 420 || s == 430:
			return 250
		case s == 410 || s == 440:
			return 60
		}
		return 0
	})
	in := finished(obs, straightLine(t), 0, 900)
	res := DetectTrace(in)
	if res.Trace != domain.TriFail || len(res.Deviations) != 1 || len(res.Deviations[0].Evidence) != 2 || res.Deviations[0].ObservedDurationS != 10 {
		t.Fatalf("study rule: trace %s deviations %+v candidates %d", res.Trace, res.Deviations, len(res.Unconfirmed))
	}
	old := DetectTrace(wave5Rule(in))
	if old.Trace != domain.TriPass || len(old.Deviations) != 0 || len(old.Unconfirmed) != 1 {
		t.Fatalf("wave 5 rule: trace %s deviations %d candidates %d", old.Trace, len(old.Deviations), len(old.Unconfirmed))
	}
}

// TestSinglePointConfirmedWithMinPointsOne проверяет настройку TraceMinPoints
// = 1 (правило исследования «i15p1»): при шаге 30 с одна точка в 300 м от
// трассы между точками на трассе даёт по интерполяции больше 15 с за порогом
// и подтверждает сход; правило волны 5 оставляет его кандидатом.
func TestSinglePointConfirmedWithMinPointsOne(t *testing.T) {
	obs := lateral("s", 900, 30, bump(420, 450, 300, 10))
	in := finished(obs, straightLine(t), 0, 900)
	in.Policy.TraceMinPoints = 1
	res := DetectTrace(in)
	if res.Trace != domain.TriFail || len(res.Deviations) != 1 || len(res.Deviations[0].Evidence) != 1 {
		t.Fatalf("study rule: trace %s deviations %+v candidates %d", res.Trace, res.Deviations, len(res.Unconfirmed))
	}
	old := DetectTrace(wave5Rule(in))
	if old.Trace != domain.TriPass || len(old.Deviations) != 0 || len(old.Unconfirmed) != 1 {
		t.Fatalf("wave 5 rule: trace %s deviations %d candidates %d", old.Trace, len(old.Deviations), len(old.Unconfirmed))
	}
}

// TestInterpolatedSpanBelowHoldStaysCandidate проверяет сбой «касание порога
// становится сходом»: одна точка всего на 10 м за порогом между точками на
// линии при шаге 10 с даёт по интерполяции около 2 с за порогом - кандидат,
// а не сход.
func TestInterpolatedSpanBelowHoldStaysCandidate(t *testing.T) {
	obs := lateral("s", 600, 10, func(s float64) float64 {
		if math.Abs(s-320) < 1e-6 {
			return 110
		}
		return 0
	})
	res := DetectTrace(finished(obs, straightLine(t), 0, 600))
	if res.Trace != domain.TriPass || len(res.Deviations) != 0 || len(res.Unconfirmed) != 1 {
		t.Fatalf("trace %s deviations %+v candidates %d", res.Trace, res.Deviations, len(res.Unconfirmed))
	}
}

// TestSinglePointSpikeNotConfirmedByDefault проверяет сбой «одиночный выброс
// при шаге 30 с засчитан сходом» (стенд симулятора, правило «i15p1»): по
// умолчанию (TraceMinPoints = 2) одна точка за порогом остаётся кандидатом,
// даже когда интерполированное время за порогом больше удержания.
func TestSinglePointSpikeNotConfirmedByDefault(t *testing.T) {
	obs := lateral("s", 900, 30, bump(420, 450, 300, 10))
	in := finished(obs, straightLine(t), 0, 900)
	if res := DetectTrace(in); len(res.Deviations) != 0 || len(res.Unconfirmed) != 1 {
		t.Fatalf("deviations %+v candidates %d", res.Deviations, len(res.Unconfirmed))
	}
}

// TestPositionJumpIsArtifactNotDeviation проверяет сбой «выброс положения
// засчитан сходом»: четыре точки в 250 м от трассы со скачком туда и обратно
// за шаг 10 с (25 м/с поперёк линии - медленнее VehicleMaxKmh, поэтому
// фильтр отлёта его не убирает) - выброс, кандидат с пояснением, критерий C
// PASS; по правилу волны 5 это подтверждённый сход.
func TestPositionJumpIsArtifactNotDeviation(t *testing.T) {
	obs := lateral("s", 600, 10, func(s float64) float64 {
		if s >= 300 && s <= 330 {
			return 250
		}
		return 0
	})
	in := finished(obs, straightLine(t), 0, 600)
	res := DetectTrace(in)
	if res.Trace != domain.TriPass || len(res.Deviations) != 0 || len(res.Unconfirmed) != 1 || !strings.Contains(res.Unconfirmed[0].Note, "выброс положения") {
		t.Fatalf("trace %s deviations %+v candidates %+v", res.Trace, res.Deviations, res.Unconfirmed)
	}
	if old := DetectTrace(wave5Rule(in)); old.Trace != domain.TriFail || len(old.Deviations) != 1 {
		t.Fatalf("wave 5 rule: trace %s deviations %d", old.Trace, len(old.Deviations))
	}
}

// TestRealisticDetourNotArtifact проверяет сбой «настоящий объезд отброшен
// как выброс»: автобус уходит от трассы и возвращается со скоростью 12 м/с
// (43 км/ч поперёк линии) при шаге 5 с - это сход.
func TestRealisticDetourNotArtifact(t *testing.T) {
	obs := lateral("s", 900, 5, bump(300, 420, 400, 12))
	res := DetectTrace(finished(obs, straightLine(t), 0, 900))
	if res.Trace != domain.TriFail || len(res.Deviations) != 1 {
		t.Fatalf("trace %s deviations %+v candidates %+v", res.Trace, res.Deviations, res.Unconfirmed)
	}
}

// TestSkippedSpurNotArtifact проверяет сбой «пропуск ответвления отброшен как
// выброс»: расстояние с учётом прогресса скачком падает, когда допустимый
// участок линии проходит ответвление, но точка движется плавно, поэтому
// проверка скорости по расстоянию до всей линии сход не отбрасывает (как в
// TestSkippedSpurIsDeviation).
func TestSkippedSpurNotArtifact(t *testing.T) {
	line := skipLine(t)
	obs := leg("s", 0, 1000, 5, 8, func(s float64) (float64, float64) { return 8 * s, 0 })
	res := DetectTrace(finished(obs, line, 0, 1000))
	if res.Trace != domain.TriFail {
		t.Fatalf("trace %s deviations %+v candidates %+v", res.Trace, res.Deviations, res.Unconfirmed)
	}
	for _, c := range res.Unconfirmed {
		if strings.Contains(c.Note, "выброс положения") {
			t.Fatalf("skipped spur rejected as an artifact: %+v", c)
		}
	}
}

// TestNoiseNearThresholdNotDeviation проверяет сбой «шум у параллельной улицы
// даёт сход»: при шуме около 8 м четыре точки в 101-104 м от линии (20 с за
// порогом, удержание пройдено) - среднее эпизода минус 2σ/√n не дальше
// порога, поэтому кандидат с пояснением, а не сход; правило волны 5 его
// подтверждает.
func TestNoiseNearThresholdNotDeviation(t *testing.T) {
	noise := []float64{0, 6, -5, 8, -7, 4, -6, 5, -4, 7}
	near := []float64{95, 101, 103, 102, 104, 96}
	obs := lateral("s", 900, 5, func(s float64) float64 {
		if k := int((s - 300) / 5); s >= 300 && k < len(near) {
			return near[k]
		}
		return noise[int(s/5)%len(noise)]
	})
	in := finished(obs, straightLine(t), 0, 900)
	res := DetectTrace(in)
	if len(res.Deviations) != 0 || len(res.Unconfirmed) != 1 || !strings.Contains(res.Unconfirmed[0].Note, "среднее расстояние") {
		t.Fatalf("deviations %+v candidates %+v", res.Deviations, res.Unconfirmed)
	}
	if old := DetectTrace(wave5Rule(in)); len(old.Deviations) != 1 {
		t.Fatalf("wave 5 rule: deviations %d", len(old.Deviations))
	}
}

// TestDeviationContinuesAcrossShortGap проверяет сбой «потеря сигнала посреди
// объезда разбивает сход» (условие «br300» исследования = route-12): разрыв
// 120 с внутри схода, после которого точка тоже вне трассы по ту же сторону
// линии, не закрывает сход - одно событие с пояснением о разрыве внутри и при
// правиле исследования, и при правиле волны 5; разрыв длиннее TraceMaxGapS
// сход закрывает.
func TestDeviationContinuesAcrossShortGap(t *testing.T) {
	off := bump(300, 700, 400, 10)
	var obs []domain.Observation
	for _, o := range lateral("s", 1100, 5, off) {
		if s := o.EventTime.Sub(t0).Seconds(); s > 450 && s < 570 {
			continue
		}
		obs = append(obs, o)
	}
	in := finished(obs, straightLine(t), 0, 1100)
	res := DetectTrace(in)
	if len(res.Deviations) != 1 || !strings.Contains(res.Deviations[0].Note, "разрывом внутри") || len(res.Gaps) != 1 {
		t.Fatalf("deviations %+v gaps %d", res.Deviations, len(res.Gaps))
	}
	if old := DetectTrace(wave5Rule(in)); len(old.Deviations) != 1 {
		t.Fatalf("wave 5 rule: deviations %d", len(old.Deviations))
	}
	in.Policy.TraceMaxGapS = 100
	if res := DetectTrace(in); len(res.Deviations) == 1 && strings.Contains(res.Deviations[0].Note, "разрывом внутри") {
		t.Fatalf("gap longer than TraceMaxGapS must close the deviation: %+v", res.Deviations)
	}
}

// TestGapThenReturnClosesDeviation проверяет, что разрыв, после которого точка
// уже на трассе, закрывает сход и при правиле исследования (продолжение
// только через разрыв с точкой вне трассы после него).
func TestGapThenReturnClosesDeviation(t *testing.T) {
	off := bump(300, 400, 400, 10)
	var obs []domain.Observation
	for _, o := range lateral("s", 1100, 5, off) {
		if s := o.EventTime.Sub(t0).Seconds(); s > 420 && s < 520 {
			continue
		}
		obs = append(obs, o)
	}
	res := DetectTrace(finished(obs, straightLine(t), 0, 1100))
	if len(res.Deviations) != 1 || strings.Contains(res.Deviations[0].Note, "разрывом внутри") || !strings.Contains(res.Deviations[0].Note, "закрыт перед разрывом") {
		t.Fatalf("deviations %+v", res.Deviations)
	}
}

// TestTraceNoiseEstimate проверяет оценку шума σ: медиана расстояний точек на
// трассе / 0,6745, не меньше 2 м; меньше 10 точек на трассе - 5 м;
// альтернативные положения не учитываются.
func TestTraceNoiseEstimate(t *testing.T) {
	mk := func(ds ...float64) ([]domain.Observation, []geo.Location) {
		var pts []domain.Observation
		var locs []geo.Location
		for _, d := range ds {
			pts = append(pts, domain.Observation{})
			locs = append(locs, geo.Location{DistanceM: d})
		}
		return pts, locs
	}
	pts, locs := mk(1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 300)
	if got, want := traceNoiseM(pts, locs, 100), 5.5/madToSigma; math.Abs(got-want) > 1e-9 {
		t.Fatalf("sigma %v, want %v", got, want)
	}
	pts, locs = mk(1, 1, 1, 1, 1, 1, 1, 1, 1, 1)
	if got := traceNoiseM(pts, locs, 100); got != domain.TraceNoiseMinM {
		t.Fatalf("sigma floor %v", got)
	}
	pts, locs = mk(1, 2, 3)
	if got := traceNoiseM(pts, locs, 100); got != domain.TraceNoiseDefaultM {
		t.Fatalf("sigma default %v", got)
	}
	pts, locs = mk(1, 2, 3, 4, 5, 6, 7, 8, 9, 10)
	pts[0] = withKind(pts[:1], domain.SourceKindWiFi, 20)[0]
	if got := traceNoiseM(pts, locs, 100); got != domain.TraceNoiseDefaultM {
		t.Fatalf("alternative positions must not count: %v", got)
	}
}

// TestArtifactCheckUsesAccuracy проверяет, что изменение расстояния
// альтернативных положений уменьшается на их точность: скачок, который
// укладывается в круги погрешности, не делает эпизод выбросом.
func TestArtifactCheckUsesAccuracy(t *testing.T) {
	r := episodeRule{artifactMps: 20, artifactK: 2, sigma: 5, gapS: 60}
	at := func(s float64) domain.Observation { return domain.Observation{EventTime: t0.Add(timeS(s))} }
	pts := []domain.Observation{at(0), at(5), at(10)}
	glob := []geo.Location{{DistanceM: 0}, {DistanceM: 200}, {DistanceM: 0}}
	ep := &episode{first: 1, last: 1, lastAbove: 1, prevOn: 0, nextOn: 2}
	if !r.artifact(pts, glob, ep) {
		t.Fatalf("satellite jump of 200 m in 5 s must be an artifact")
	}
	alt := withKind(pts, domain.SourceKindDeadReckoning, 60)
	if r.artifact(alt, glob, ep) {
		t.Fatalf("jump within the accuracy circles must not be an artifact")
	}
}
