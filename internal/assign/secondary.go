package assign

import (
	"sort"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/geo"
)

// Правила запасного устройства (telemetry-18).
const (
	// DisagreementM - одновременные точки основного и запасного устройств
	// расходятся, если запасная точка дальше этого от положения основного
	// устройства в тот же момент.
	DisagreementM = 50.0
	// DisagreementS - расхождение дольше этого (с) делает запасное
	// устройство недостоверным на этом отрезке и в соседних разрывах.
	DisagreementS = 60.0
)

// Interval - интервал времени [From, To] включительно.
type Interval struct {
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
}

// Merge - история рейса из точек основного и запасного устройств: Obs -
// все точки основного устройства и пригодные точки запасного внутри
// разрывов основного (по времени измерения), Secondary - идентификаторы
// использованных точек запасного устройства (признак точки для карточки),
// Disagreements - отрезки, на которых одновременные точки устройств
// расходятся больше DisagreementM дольше DisagreementS (DEVICE_DISAGREEMENT:
// на них и в соседних разрывах запасные точки не используются).
type Merge struct {
	Obs           []domain.Observation `json:"obs"`
	Secondary     []string             `json:"secondary,omitempty"`
	Disagreements []Interval           `json:"disagreements,omitempty"`
}

// MergeSecondary объединяет точки основного устройства primary и
// запасного устройства secondary рейса с окном [from, to] (telemetry-18):
// разрыв основного - интервал между соседними пригодными точками (а также
// от from до первой и от последней до to) длиннее gapS секунд (0 - 60 с);
// пригодные точки запасного устройства строго внутри такого разрыва
// добавляются, если запасное устройство не расходится с основным на
// отрезке, который касается разрыва с запасом gapS. Расхождение -
// подряд идущие сравнимые точки запасного устройства (основное устройство
// наблюдалось не дальше шага gapS до и после них) дальше DisagreementM от
// положения основного, интерполированного на их время, на протяжении
// больше DisagreementS. Точки запасного устройства вне разрывов не
// используются. Входные срезы не меняются; результат упорядочен по
// времени измерения (при равенстве - основное устройство раньше).
func MergeSecondary(primary, secondary []domain.Observation, from, to time.Time, gapS int) Merge {
	if gapS <= 0 {
		gapS = 60
	}
	gap := time.Duration(gapS) * time.Second
	prim := usableSorted(primary)
	sec := usableSorted(secondary)
	m := Merge{Disagreements: disagreements(prim, sec, gap)}
	var gaps []gapSpan
	prevT, prevIncl := from, true
	for _, p := range prim {
		if p.EventTime.Before(from) || p.EventTime.After(to) {
			continue
		}
		if p.EventTime.Sub(prevT) > gap {
			gaps = append(gaps, gapSpan{from: prevT, to: p.EventTime, fromIncl: prevIncl})
		}
		prevT, prevIncl = p.EventTime, false
	}
	if to.Sub(prevT) > gap {
		gaps = append(gaps, gapSpan{from: prevT, to: to, fromIncl: prevIncl, toIncl: true})
	}
	out := append([]domain.Observation(nil), primary...)
	for _, g := range gaps {
		if touches(m.Disagreements, Interval{From: g.from.Add(-gap), To: g.to.Add(gap)}) {
			continue
		}
		for _, s := range sec {
			if g.contains(s.EventTime) {
				out = append(out, s)
				m.Secondary = append(m.Secondary, s.EventID)
			}
		}
	}
	isSecondary := map[string]bool{}
	for _, id := range m.Secondary {
		isSecondary[id] = true
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].EventTime.Equal(out[j].EventTime) {
			return out[i].EventTime.Before(out[j].EventTime)
		}
		return !isSecondary[out[i].EventID] && isSecondary[out[j].EventID]
	})
	m.Obs = out
	return m
}

// usableSorted возвращает пригодные для геометрии точки obs по времени
// измерения.
func usableSorted(obs []domain.Observation) []domain.Observation {
	out := make([]domain.Observation, 0, len(obs))
	for _, o := range obs {
		if o.UsableForGeometry() {
			out = append(out, o)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].EventTime.Before(out[j].EventTime) })
	return out
}

// gapSpan - разрыв основного устройства: интервал между его точками (оба
// конца не входят), от начала окна до первой точки (начало окна входит)
// или от последней точки до конца окна (конец окна входит).
type gapSpan struct {
	from, to         time.Time
	fromIncl, toIncl bool
}

// contains сообщает, лежит ли момент t внутри разрыва.
func (g gapSpan) contains(t time.Time) bool {
	afterFrom := t.After(g.from) || (g.fromIncl && t.Equal(g.from))
	beforeTo := t.Before(g.to) || (g.toIncl && t.Equal(g.to))
	return afterFrom && beforeTo
}

// touches сообщает, пересекается ли интервал x с одним из интервалов set.
func touches(set []Interval, x Interval) bool {
	for _, s := range set {
		if !s.To.Before(x.From) && !x.To.Before(s.From) {
			return true
		}
	}
	return false
}

// disagreements возвращает отрезки расхождения запасного устройства sec с
// основным prim (оба пригодны и упорядочены): подряд идущие сравнимые
// точки запасного дальше DisagreementM от интерполированного положения
// основного на протяжении больше DisagreementS. Сравнима точка, у которой
// есть точки основного не раньше чем за gap до неё и не позже чем через gap
// после неё; несравнимая точка прерывает отрезок.
func disagreements(prim, sec []domain.Observation, gap time.Duration) []Interval {
	var out []Interval
	var run Interval
	inRun := false
	flush := func() {
		if inRun && run.To.Sub(run.From).Seconds() > DisagreementS {
			out = append(out, run)
		}
		inRun = false
	}
	j := 0
	for _, s := range sec {
		for j < len(prim) && !prim[j].EventTime.After(s.EventTime) {
			j++
		}
		if j == 0 || j > len(prim) {
			flush()
			continue
		}
		before := prim[j-1]
		var after domain.Observation
		switch {
		case before.EventTime.Equal(s.EventTime):
			after = before
		case j < len(prim):
			after = prim[j]
		default:
			flush()
			continue
		}
		if s.EventTime.Sub(before.EventTime) > gap || after.EventTime.Sub(s.EventTime) > gap {
			flush()
			continue
		}
		at := interpolate(before, after, s.EventTime)
		if geo.DistanceM(at, *s.Pos) <= DisagreementM {
			flush()
			continue
		}
		if !inRun {
			run, inRun = Interval{From: s.EventTime, To: s.EventTime}, true
		}
		run.To = s.EventTime
	}
	flush()
	return out
}

// interpolate возвращает положение между точками a и b в момент t
// (линейно по координатам; при совпадающих временах - положение a).
func interpolate(a, b domain.Observation, t time.Time) domain.LatLon {
	span := b.EventTime.Sub(a.EventTime)
	if span <= 0 {
		return *a.Pos
	}
	f := float64(t.Sub(a.EventTime)) / float64(span)
	return domain.LatLon{Lat: a.Pos.Lat + f*(b.Pos.Lat-a.Pos.Lat), Lon: a.Pos.Lon + f*(b.Pos.Lon-a.Pos.Lon)}
}
