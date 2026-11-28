package routecontrol

import (
	"sort"
	"time"

	"transitlab/internal/domain"
)

// defaultStayGapS - пауза между связями с маяком, после которой пребывание
// у остановки считается законченным, если Policy.TraceMaxGapS не задан.
const defaultStayGapS = 300.0

// defaultStayStepS - наибольшая пауза между связями с маяком промежуточной
// остановки в одном пребывании, если Policy.ObservationGapS не задан.
const defaultStayStepS = 60.0

// beaconMatcher сопоставляет посещения по Bluetooth-маякам вхождениям
// остановок в порядке следования: visits - посещения в окне рейса по
// времени, used - уже засчитанные, cursor - момент последнего засчитанного
// посещения любого способа, slack - допуск, в пределах которого посещение по
// маяку и вход в радиус - одно посещение (TraceMaxGapS); он же - наибольшая
// пауза между связями начальной остановки в одном пребывании. step -
// наибольшая пауза между связями промежуточной остановки в одном
// пребывании (ObservationGapS).
type beaconMatcher struct {
	stops  []domain.StopOccurrence
	visits []domain.StopBeaconVisit
	used   []bool
	cursor time.Time
	slack  time.Duration
	step   time.Duration
}

func newBeaconMatcher(in StopInput) *beaconMatcher {
	var vs []domain.StopBeaconVisit
	for _, v := range in.Beacons {
		if v.EventTime.IsZero() || v.EventTime.Before(in.WindowStart) || v.EventTime.After(in.WindowEnd) {
			continue
		}
		vs = append(vs, v)
	}
	sort.SliceStable(vs, func(i, j int) bool {
		if !vs[i].EventTime.Equal(vs[j].EventTime) {
			return vs[i].EventTime.Before(vs[j].EventTime)
		}
		return vs[i].BeaconID < vs[j].BeaconID
	})
	gap := float64(in.Policy.TraceMaxGapS)
	if gap <= 0 {
		gap = defaultStayGapS
	}
	step := float64(in.Policy.ObservationGapS)
	if step <= 0 {
		step = defaultStayStepS
	}
	return &beaconMatcher{stops: in.Stops, visits: vs, used: make([]bool, len(vs)), cursor: in.WindowStart, slack: time.Duration(gap * float64(time.Second)), step: time.Duration(step * float64(time.Second))}
}

// beaconOf сообщает, что посещение v относится к вхождению s: маяк
// вхождения совпадает с маяком посещения или посещению при приёме
// назначена остановка вхождения.
func beaconOf(v domain.StopBeaconVisit, s domain.StopOccurrence) bool {
	return (s.BeaconID != "" && v.BeaconID == s.BeaconID) || (v.StopID != "" && v.StopID == s.StopID)
}

// peek возвращает первое незасчитанное посещение по маяку вхождения k не
// раньше курсора: индекс и момент; false - такого нет.
func (b *beaconMatcher) peek(k int) (int, time.Time, bool) {
	s := b.stops[k]
	for i, v := range b.visits {
		if !b.used[i] && !v.EventTime.Before(b.cursor) && beaconOf(v, s) {
			return i, v.EventTime, true
		}
	}
	return -1, time.Time{}, false
}

// take засчитывает вхождению k посещение first вместе с остальными связями
// того же пребывания и возвращает момент посещения и ссылку-доказательство
// "beacon/<маяк>/<момент>". Пребывание - связи с маяком вхождения, паузы
// между которыми не длиннее step (для начальной остановки - slack), до
// связи с маяком другой остановки варианта; все они отмечаются
// засчитанными, поэтому не достаются следующему проходу той же остановки
// (петля), а курсор переносится на конец пребывания. Момент посещения -
// первая связь пребывания (прибытие), для начальной остановки - последняя
// (отправление).
func (b *beaconMatcher) take(k, first int) (time.Time, string) {
	s := b.stops[k]
	gap := b.step
	if k == 0 {
		gap = b.slack
	}
	last := first
	b.used[first] = true
	for i := first + 1; i < len(b.visits); i++ {
		v := b.visits[i]
		if beaconOf(v, s) {
			if b.used[i] {
				continue
			}
			if v.EventTime.Sub(b.visits[last].EventTime) > gap {
				break
			}
			b.used[i] = true
			last = i
			continue
		}
		if b.otherStop(v, s) {
			break
		}
	}
	at := first
	if k == 0 {
		at = last
	}
	t := b.visits[at].EventTime
	b.advance(b.visits[last].EventTime)
	return t, "beacon/" + b.visits[at].BeaconID + "/" + idStamp(t)
}

// otherStop сообщает, что посещение v относится к другой остановке
// варианта, чем s.
func (b *beaconMatcher) otherStop(v domain.StopBeaconVisit, s domain.StopOccurrence) bool {
	for _, o := range b.stops {
		if o.StopID == s.StopID && o.BeaconID == s.BeaconID {
			continue
		}
		if beaconOf(v, o) {
			return true
		}
	}
	return false
}

// advance переносит курсор на момент t засчитанного посещения.
func (b *beaconMatcher) advance(t time.Time) {
	if t.After(b.cursor) {
		b.cursor = t
	}
}
