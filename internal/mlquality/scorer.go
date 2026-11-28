package mlquality

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"sync"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/geo"
)

// Mode - режим оценки точек.
type Mode string

// Режимы оценки. ModeLive - каждая точка оценена по наблюдениям, доступным в
// момент её решения; ModeRetrospective - по всей истории, причинно по
// времени измерения.
const (
	ModeLive          Mode = "LIVE"
	ModeRetrospective Mode = "RETROSPECTIVE"
)

// Причины, по которым наблюдение не оценивается моделью.
const (
	SkipNoPosition    = "NO_POSITION"
	SkipTimeInvalid   = "TIME_INVALID"
	SkipDuplicateTime = "DUPLICATE_EVENT_TIME"
	SkipDuplicateID   = "DUPLICATE_EVENT_ID"
)

// timeEpoch - общее начало отсчёта времени точек. Оно не зависит от данных,
// поэтому одно и то же наблюдение в любом срезе as-of и в любом режиме даёт
// одинаковые числа; целые секунды после него представимы точно.
var timeEpoch = time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)

// invalidSpeedImputeMps - значение входа spd_meas_mps для наблюдения с
// признаком SPEED_INVALID, у которого приём не сохранил измеренную скорость
// (500 км/ч, пример заказчика и половина таких точек обучающей синтетики).
// Это только вход модели, а не измерение: доказательством он не служит.
var invalidSpeedImputeMps = kmhToMps(500)

// ErrOperatingPoint возвращается NewAdvisor для неизвестной или
// небезопасной рабочей точки модели.
var ErrOperatingPoint = errors.New("mlquality: unknown or unsafe operating point")

// unsafeOperatingPoint - рабочая точка без ограничения на отметки реального
// объезда (на тесте отмечает 6,6 % точек объезда); для рекомендаций не
// используется.
const unsafeOperatingPoint = "op2_max_f1"

// Score - оценка одного наблюдения: вероятность артефакта координат,
// момент решения (для live - max(ReceivedAt, EventTime) или более поздний
// момент вызова Stream.Advance; для retrospective - нулевой) и признаки.
type Score struct {
	EventID     string    `json:"event_id"`
	SourceID    string    `json:"source_id"`
	EventTime   time.Time `json:"event_time"`
	ReceivedAt  time.Time `json:"received_at"`
	DecidedAt   time.Time `json:"decided_at,omitzero"`
	Probability float64   `json:"probability"`
	Features    Row       `json:"-"`
}

// Result - оценки наблюдений в порядке решения (live) или времени измерения
// (retrospective) и число пропущенных наблюдений по причинам Skip*.
type Result struct {
	Mode    Mode           `json:"mode"`
	Scores  []Score        `json:"scores"`
	Skipped map[string]int `json:"skipped,omitempty"`
}

// Scorer - оценщик точек одного варианта маршрута: модель и плановая линия
// в локальной проекции вокруг центра охватывающего прямоугольника линии
// (как wkt_to_local в gpsqa). Безопасен для конкурентного использования.
type Scorer struct {
	model *Model
	route *Route
	proj  geo.LocalProjection
}

// NewScorer создаёт оценщик для линии shape (WGS84). Возвращает ErrShortRoute,
// если у линии меньше двух различных вершин.
func NewScorer(m *Model, shape []domain.LatLon) (*Scorer, error) {
	if len(shape) < 2 {
		return nil, ErrShortRoute
	}
	minLat, maxLat, minLon, maxLon := shape[0].Lat, shape[0].Lat, shape[0].Lon, shape[0].Lon
	for _, p := range shape[1:] {
		minLat, maxLat = math.Min(minLat, p.Lat), math.Max(maxLat, p.Lat)
		minLon, maxLon = math.Min(minLon, p.Lon), math.Max(maxLon, p.Lon)
	}
	proj := geo.NewLocalProjection(domain.LatLon{Lat: (minLat + maxLat) / 2, Lon: (minLon + maxLon) / 2})
	xy := make([][2]float64, len(shape))
	for i, p := range shape {
		xy[i][0], xy[i][1] = proj.Forward(p)
	}
	route, err := NewRoute(xy)
	if err != nil {
		return nil, err
	}
	return &Scorer{model: m, route: route, proj: proj}, nil
}

// timedPoint - точка с моментом решения decide = max(ReceivedAt,
// EventTime); key - индекс исходного наблюдения.
type timedPoint struct {
	p      Point
	decide time.Time
	key    int
}

// result - строка признаков и вероятность точки key с моментом решения.
type result struct {
	key     int
	decided time.Time
	row     Row
	prob    float64
}

// decisionTime - момент, когда наблюдение становится доступным для live:
// позднее из времени приёма и времени измерения.
func decisionTime(o *domain.Observation) time.Time {
	if o.EventTime.After(o.ReceivedAt) {
		return o.EventTime
	}
	return o.ReceivedAt
}

// seconds переводит момент в секунды от timeEpoch: целая часть точно,
// дробная - отдельно.
func seconds(t time.Time) float64 {
	d := t.Sub(timeEpoch)
	return float64(d/time.Second) + float64(d%time.Second)/1e9
}

// canonicalLess - канонический порядок наблюдений, как memstore.Less:
// время измерения, наличие и номер SourceSeq, EventID, SourceID.
func canonicalLess(a, b *domain.Observation) bool {
	if !a.EventTime.Equal(b.EventTime) {
		return a.EventTime.Before(b.EventTime)
	}
	as, bs := a.SourceSeq != nil, b.SourceSeq != nil
	if as != bs {
		return !as
	}
	if as && *a.SourceSeq != *b.SourceSeq {
		return *a.SourceSeq < *b.SourceSeq
	}
	if a.EventID != b.EventID {
		return a.EventID < b.EventID
	}
	return a.SourceID < b.SourceID
}

// eligibility возвращает пустую строку, если наблюдение оценивается: есть
// валидные конечные координаты, подтверждённые время измерения и время
// приёма; иначе - причину пропуска. Признаки POSITION_SPIKE и
// POSITION_SUSPECT не исключают точку: модель оценивает именно такие точки.
func eligibility(o *domain.Observation) string {
	if o.Pos == nil || math.IsNaN(o.Pos.Lat) || math.IsNaN(o.Pos.Lon) || math.IsInf(o.Pos.Lat, 0) || math.IsInf(o.Pos.Lon, 0) {
		return SkipNoPosition
	}
	if o.EventTime.IsZero() || o.ReceivedAt.IsZero() {
		return SkipTimeInvalid
	}
	for _, f := range o.Flags {
		switch f {
		case domain.FlagCoordInvalid:
			return SkipNoPosition
		case domain.FlagTimeInvalid, domain.FlagTimeUnconfirmedTZ, domain.FlagTimeFuture:
			return SkipTimeInvalid
		}
	}
	return ""
}

// point переводит наблюдение в точку локальной проекции. Отсутствующие
// скорость и курс - NaN; скорость с признаком SPEED_INVALID без значения
// заменяется на invalidSpeedImputeMps.
func (s *Scorer) point(o *domain.Observation) Point {
	x, y := s.proj.Forward(*o.Pos)
	p := Point{T: seconds(o.EventTime), X: x, Y: y, Speed: math.NaN(), Course: math.NaN()}
	switch {
	case o.SpeedMps != nil:
		p.Speed = *o.SpeedMps
	case o.HasFlag(domain.FlagSpeedInvalid):
		p.Speed = invalidSpeedImputeMps
	}
	if o.BearingDeg != nil {
		p.Course = *o.BearingDeg
	}
	return p
}

// prepare отбирает оцениваемые наблюдения без повторов ключа (SourceID,
// EventID; остаётся самое раннее по приёму, затем первое в каноническом
// порядке) и упорядочивает их канонически. Пропуски считаются в skipped.
func (s *Scorer) prepare(obs []domain.Observation, skipped map[string]int) []timedPoint {
	idx := make([]int, 0, len(obs))
	for i := range obs {
		if reason := eligibility(&obs[i]); reason != "" {
			skipped[reason]++
			continue
		}
		idx = append(idx, i)
	}
	sort.SliceStable(idx, func(a, b int) bool {
		oa, ob := &obs[idx[a]], &obs[idx[b]]
		if oa.SourceID != ob.SourceID {
			return oa.SourceID < ob.SourceID
		}
		if oa.EventID != ob.EventID {
			return oa.EventID < ob.EventID
		}
		if !oa.ReceivedAt.Equal(ob.ReceivedAt) {
			return oa.ReceivedAt.Before(ob.ReceivedAt)
		}
		return canonicalLess(oa, ob)
	})
	uniq := idx[:0]
	for k, i := range idx {
		if k > 0 {
			prev := &obs[idx[k-1]]
			if prev.SourceID == obs[i].SourceID && prev.EventID == obs[i].EventID {
				skipped[SkipDuplicateID]++
				continue
			}
		}
		uniq = append(uniq, i)
	}
	sort.SliceStable(uniq, func(a, b int) bool { return canonicalLess(&obs[uniq[a]], &obs[uniq[b]]) })
	pts := make([]timedPoint, len(uniq))
	for k, i := range uniq {
		pts[k] = timedPoint{p: s.point(&obs[i]), decide: decisionTime(&obs[i]), key: i}
	}
	return pts
}

// scores переводит результаты в оценки наблюдений obs.
func scores(obs []domain.Observation, res []result, mode Mode) []Score {
	out := make([]Score, len(res))
	for k, r := range res {
		o := &obs[r.key]
		out[k] = Score{EventID: o.EventID, SourceID: o.SourceID, EventTime: o.EventTime, ReceivedAt: o.ReceivedAt, Probability: r.prob, Features: r.row}
		if mode == ModeLive {
			out[k].DecidedAt = r.decided
		}
	}
	return out
}

// Live оценивает в режиме live наблюдения obs, доступные на момент asOf:
// время измерения и время приёма не позже asOf. Каждое такое наблюдение
// оценивается по состоянию на момент своего решения max(ReceivedAt,
// EventTime): признаки строятся только по наблюдениям, доступным к этому
// моменту и предшествующим ему по времени измерения. Наблюдения одного
// момента решения (одна пачка) видят друг друга. Наблюдения, полученные
// после asOf, на результат (включая счётчики пропусков) не влияют. Входной
// срез не изменяется.
func (s *Scorer) Live(obs []domain.Observation, asOf time.Time) Result {
	received := make([]domain.Observation, 0, len(obs))
	for i := range obs {
		if !obs[i].ReceivedAt.After(asOf) {
			received = append(received, obs[i])
		}
	}
	skipped := map[string]int{}
	st := s.newStream()
	st.obs = received
	st.pending = s.prepare(received, skipped)
	res := st.advance(asOf, skipped)
	return Result{Mode: ModeLive, Scores: scores(received, res, ModeLive), Skipped: skipped}
}

// Retrospective оценивает все оцениваемые наблюдения obs по всей истории:
// признаки точки строятся по всем наблюдениям, предшествующим ей по времени
// измерения, независимо от времени приёма (досланные пачки учитываются).
// Результат не зависит от порядка доставки. Входной срез не изменяется.
func (s *Scorer) Retrospective(obs []domain.Observation) Result {
	skipped := map[string]int{}
	pts := s.prepare(obs, skipped)
	res := retrospective(s.model, s.route, pts, skipped)
	return Result{Mode: ModeRetrospective, Scores: scores(obs, res, ModeRetrospective), Skipped: skipped}
}

// retrospective - ядро режима retrospective: все точки в каноническом
// порядке, одна последовательность, строки всех вставленных точек.
func retrospective(m *Model, route *Route, pts []timedPoint, skipped map[string]int) []result {
	seq := sequence{route: route, pts: make([]seqPoint, 0, len(pts))}
	for _, tp := range pts {
		if _, ok := seq.insert(tp.p, tp.key); !ok {
			skipped[SkipDuplicateTime]++
		}
	}
	seq.recomputeFrom(0)
	out := make([]result, len(seq.pts))
	for i := range seq.pts {
		row := seq.row(i)
		out[i] = result{key: seq.pts[i].ref, row: row, prob: m.Probability(&row)}
	}
	return out
}

// Stream - инкрементальная оценка одного рейса в режиме live: наблюдения
// добавляются по мере приёма (Push), Advance оценивает ставшие доступными.
// Оценка точки фиксируется в момент её обработки и потом не меняется.
// Не безопасен для конкурентного использования.
type Stream struct {
	scorer  *Scorer
	seq     sequence
	pending []timedPoint
	last    time.Time
	obs     []domain.Observation
	seen    map[[2]string]bool
	skipped map[string]int
}

// newStream создаёт пустой поток без истории.
func (s *Scorer) newStream() *Stream {
	return &Stream{scorer: s, seq: sequence{route: s.route}, seen: map[[2]string]bool{}, skipped: map[string]int{}}
}

// NewStream создаёт поток live-оценки для рейса этого варианта маршрута.
func (s *Scorer) NewStream() *Stream {
	return s.newStream()
}

// Push добавляет принятые наблюдения. Повтор ключа (SourceID, EventID) и
// неоцениваемые наблюдения пропускаются и учитываются в Skipped.
func (st *Stream) Push(obs ...domain.Observation) {
	for i := range obs {
		o := obs[i]
		if reason := eligibility(&o); reason != "" {
			st.skipped[reason]++
			continue
		}
		k := [2]string{o.SourceID, o.EventID}
		if st.seen[k] {
			st.skipped[SkipDuplicateID]++
			continue
		}
		st.seen[k] = true
		st.pending = append(st.pending, timedPoint{p: st.scorer.point(&o), decide: decisionTime(&o), key: len(st.obs)})
		st.obs = append(st.obs, o)
	}
}

// Advance оценивает наблюдения, ставшие доступными к моменту asOf (время
// приёма и время измерения не позже asOf), в порядке момента решения;
// наблюдение, добавленное после предыдущего вызова Advance с более ранним
// моментом решения, оценивается как решённое в момент того вызова.
// Возвращает новые оценки.
func (st *Stream) Advance(asOf time.Time) []Score {
	res := st.advance(asOf, st.skipped)
	return scores(st.obs, res, ModeLive)
}

// Skipped возвращает число пропущенных наблюдений по причинам.
func (st *Stream) Skipped() map[string]int {
	out := make(map[string]int, len(st.skipped))
	for k, v := range st.skipped {
		out[k] = v
	}
	return out
}

// advance - ядро режима live: доступные к asOf точки группируются по
// моменту решения (не раньше предыдущего вызова), группы обрабатываются по
// возрастанию момента, внутри группы - в каноническом порядке; каждая
// группа вставляется в последовательность, зависимые величины
// пересчитываются с места первой вставки, строки считаются только для
// точек группы.
func (st *Stream) advance(asOf time.Time, skipped map[string]int) []result {
	var ready, rest []timedPoint
	for _, tp := range st.pending {
		if tp.decide.After(asOf) {
			rest = append(rest, tp)
			continue
		}
		if tp.decide.Before(st.last) {
			tp.decide = st.last
		}
		ready = append(ready, tp)
	}
	st.pending = rest
	sort.SliceStable(ready, func(a, b int) bool {
		if !ready[a].decide.Equal(ready[b].decide) {
			return ready[a].decide.Before(ready[b].decide)
		}
		return canonicalLess(&st.obs[ready[a].key], &st.obs[ready[b].key])
	})
	var out []result
	for g := 0; g < len(ready); {
		end := g
		for end < len(ready) && ready[end].decide.Equal(ready[g].decide) {
			end++
		}
		first := len(st.seq.pts)
		var inserted []timedPoint
		for _, tp := range ready[g:end] {
			i, ok := st.seq.insert(tp.p, tp.key)
			if !ok {
				skipped[SkipDuplicateTime]++
				continue
			}
			if i < first {
				first = i
			}
			inserted = append(inserted, tp)
		}
		st.seq.recomputeFrom(first)
		for _, tp := range inserted {
			i := st.seq.find(tp.p.T)
			row := st.seq.row(i)
			out = append(out, result{key: tp.key, decided: tp.decide, row: row, prob: st.scorer.model.Probability(&row)})
		}
		g = end
	}
	if asOf.After(st.last) {
		st.last = asOf
	}
	return out
}

// Advisory - рекомендательная оценка точек рейса моделью A для карточки
// рейса. Она не меняет наблюдения, UsableForGeometry, критерии и вердикт и
// не является причиной незачёта. Suspect - EventID точек с вероятностью не
// ниже порога рабочей точки.
type Advisory struct {
	Mode           Mode           `json:"mode"`
	ModelID        string         `json:"model_id"`
	FeatureVersion string         `json:"feature_version"`
	OperatingPoint string         `json:"operating_point"`
	Threshold      float64        `json:"threshold"`
	AsOf           time.Time      `json:"as_of,omitzero"`
	Scores         []Score        `json:"scores"`
	Suspect        []string       `json:"suspect_event_ids"`
	Skipped        map[string]int `json:"skipped,omitempty"`
}

// Advisor - рекомендательная оценка для вариантов маршрутов плана на
// выбранной рабочей точке модели. Безопасен для конкурентного использования.
type Advisor struct {
	model     *Model
	op        string
	threshold float64
	scorers   map[string]*Scorer
}

// NewAdvisor создаёт рекомендательный оценщик для вариантов patterns на
// рабочей точке operatingPoint из манифеста модели. Возвращает
// ErrOperatingPoint для рабочей точки, которой нет в манифесте, и для
// op2_max_f1 (без ограничения на отметки реального объезда); ошибку
// NewScorer - для варианта с некорректной линией.
func NewAdvisor(m *Model, operatingPoint string, patterns []domain.RoutePattern) (*Advisor, error) {
	thr, ok := m.Manifest().OperatingPoints[operatingPoint]
	if !ok || operatingPoint == unsafeOperatingPoint {
		return nil, fmt.Errorf("%w: %q", ErrOperatingPoint, operatingPoint)
	}
	a := &Advisor{model: m, op: operatingPoint, threshold: thr, scorers: map[string]*Scorer{}}
	for _, p := range patterns {
		sc, err := NewScorer(m, p.Shape)
		if err != nil {
			return nil, fmt.Errorf("mlquality: pattern %s: %w", p.PatternID, err)
		}
		a.scorers[p.PatternID] = sc
	}
	return a, nil
}

// Scorer возвращает оценщик варианта patternID.
func (a *Advisor) Scorer(patternID string) (*Scorer, bool) {
	sc, ok := a.scorers[patternID]
	return sc, ok
}

// Live - рекомендательная оценка рейса варианта patternID в режиме live на
// момент asOf (см. Scorer.Live). Ошибка - для неизвестного варианта.
func (a *Advisor) Live(patternID string, obs []domain.Observation, asOf time.Time) (Advisory, error) {
	sc, ok := a.scorers[patternID]
	if !ok {
		return Advisory{}, fmt.Errorf("mlquality: unknown pattern %s", patternID)
	}
	adv := a.advisory(sc.Live(obs, asOf))
	adv.AsOf = asOf
	return adv, nil
}

// Retrospective - рекомендательная оценка рейса варианта patternID в режиме
// retrospective (см. Scorer.Retrospective). Ошибка - для неизвестного
// варианта.
func (a *Advisor) Retrospective(patternID string, obs []domain.Observation) (Advisory, error) {
	sc, ok := a.scorers[patternID]
	if !ok {
		return Advisory{}, fmt.Errorf("mlquality: unknown pattern %s", patternID)
	}
	return a.advisory(sc.Retrospective(obs)), nil
}

// advisory оформляет результат оценщика на рабочей точке советника.
func (a *Advisor) advisory(r Result) Advisory {
	man := a.model.Manifest()
	adv := Advisory{
		Mode: r.Mode, ModelID: man.ModelID, FeatureVersion: man.FeatureVersion,
		OperatingPoint: a.op, Threshold: a.threshold, Scores: r.Scores, Suspect: []string{}, Skipped: r.Skipped,
	}
	for _, s := range r.Scores {
		if s.Probability >= a.threshold {
			adv.Suspect = append(adv.Suspect, s.EventID)
		}
	}
	return adv
}

// Tracker - live-оценка рейсов по мере приёма: по одному потоку Stream на
// рейс, поэтому новая точка стоит одной вставки и одной строки признаков, а
// не пересчёта всего рейса. Безопасен для конкурентного использования;
// потоки разных рейсов обрабатываются независимо.
type Tracker struct {
	advisor *Advisor
	mu      sync.Mutex
	streams map[string]*trackedStream
}

// trackedStream - поток рейса с собственным мьютексом и вариантом маршрута.
type trackedStream struct {
	mu        sync.Mutex
	patternID string
	stream    *Stream
}

// NewTracker создаёт пустой реестр потоков live-оценки.
func (a *Advisor) NewTracker() *Tracker {
	return &Tracker{advisor: a, streams: map[string]*trackedStream{}}
}

// Observe добавляет принятые наблюдения рейса tripID варианта patternID и
// возвращает новые live-оценки на момент asOf (см. Stream.Advance) с
// отметкой Suspect по порогу рабочей точки советника. Ошибка - для
// неизвестного варианта или смены варианта у уже начатого рейса.
func (tr *Tracker) Observe(tripID, patternID string, obs []domain.Observation, asOf time.Time) (Advisory, error) {
	sc, ok := tr.advisor.scorers[patternID]
	if !ok {
		return Advisory{}, fmt.Errorf("mlquality: unknown pattern %s", patternID)
	}
	tr.mu.Lock()
	ts, ok := tr.streams[tripID]
	if !ok {
		ts = &trackedStream{patternID: patternID, stream: sc.NewStream()}
		tr.streams[tripID] = ts
	}
	tr.mu.Unlock()
	if ts.patternID != patternID {
		return Advisory{}, fmt.Errorf("mlquality: trip %s is tracked on pattern %s, not %s", tripID, ts.patternID, patternID)
	}
	ts.mu.Lock()
	defer ts.mu.Unlock()
	ts.stream.Push(obs...)
	adv := tr.advisor.advisory(Result{Mode: ModeLive, Scores: ts.stream.Advance(asOf), Skipped: ts.stream.Skipped()})
	adv.AsOf = asOf
	return adv, nil
}

// Forget удаляет поток рейса tripID (например, после окончательного
// вердикта); следующий Observe начнёт поток заново.
func (tr *Tracker) Forget(tripID string) {
	tr.mu.Lock()
	delete(tr.streams, tripID)
	tr.mu.Unlock()
}

// Tracked возвращает число рейсов с потоком live-оценки.
func (tr *Tracker) Tracked() int {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	return len(tr.streams)
}
