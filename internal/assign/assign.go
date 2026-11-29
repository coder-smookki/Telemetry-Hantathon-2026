// Package assign назначает наблюдения плановым рейсам опубликованного плана
// по времени измерения. Окно рейса - [PlannedStart - EarlyToleranceS,
// PlannedEnd + LateToleranceS], разделённое посередине перерыва между
// соседними рейсами одного ТС. Неоднозначные и неназначенные наблюдения не
// отбрасываются: результат назначения сообщает их кандидатов для разбора.
//
// Волна 5 (бэклог 3, 6, решение заказчика 4): ТС рейса задаёт суточный
// наряд (VehicleAssignment, последняя запись рейса или его выхода на
// момент измерения), устройство ТС - реестр привязок (DeviceBinding на
// момент измерения, основное и запасное устройства). Рейс без наряда,
// заявленный несколькими устройствами, ждёт назначения (StatePending):
// ТС не назначается автоматически, пакет предлагает его по совпадению
// трека (Suggest). Границы соседних рейсов одного ТС на общей конечной
// задаются наблюдённым прибытием и отправлением (ObservedBounds), а не
// серединой планового перерыва; TripEvidence собирает доказательства рейса
// из всех его источников. Без наряда и привязок назначение совпадает с
// правилами волны 4.
package assign

import (
	"sort"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/geo"
	"transitlab/internal/plan"
)

// Outcome - результат назначения наблюдения рейсу.
type Outcome string

// Результаты назначения. Ambiguous - наблюдение попадает в окна нескольких
// рейсов или рейс заявлен несколькими устройствами; такое наблюдение
// направляется на разбор и не используется как доказательство ни одного
// рейса.
const (
	Assigned   Outcome = "ASSIGNED"
	Unassigned Outcome = "UNASSIGNED"
	Ambiguous  Outcome = "AMBIGUOUS"
)

// DepartureLookbackS - насколько раньше планового начала ищется
// отправление рейса с начальной остановки (stops-02): отправление раньше
// допуска даёт EARLY с фактическим временем, а не пропуск начальной
// остановки. Этот же запас входит в интервалы источников рейса (Source).
const DepartureLookbackS = 1200

// Window - окно назначения рейса. Start входит в окно всегда; End входит,
// если EndExclusive = false (граница допуска), и не входит, если окно
// обрезано серединой перерыва до следующего рейса того же ТС.
type Window struct {
	TripID       string    `json:"trip_id"`
	DeviceID     string    `json:"device_id,omitempty"`
	Start        time.Time `json:"start"`
	End          time.Time `json:"end"`
	EndExclusive bool      `json:"end_exclusive"`
}

// Contains сообщает, лежит ли момент t в окне.
func (w Window) Contains(t time.Time) bool {
	if t.Before(w.Start) || t.After(w.End) {
		return false
	}
	return !(w.EndExclusive && t.Equal(w.End))
}

// span возвращает окно как интервал.
func (w Window) span() span {
	return span{from: w.Start, to: w.End, toExclusive: w.EndExclusive}
}

// Assignment - результат назначения: рейс при Assigned, кандидаты при
// Ambiguous (по возрастанию идентификатора).
type Assignment struct {
	Outcome    Outcome  `json:"outcome"`
	TripID     string   `json:"trip_id,omitempty"`
	Candidates []string `json:"candidates,omitempty"`
}

// Config - параметры назначения. EarlyToleranceS и LateToleranceS - допуски
// окна в секундах. DevicePatterns сопоставляет устройству варианты маршрута,
// рейсы которых без VehicleID обслуживает это устройство. Assignments -
// суточный наряд (записи VehicleAssignment всех дат; ТС рейса в момент x -
// ТС записи рейса или его выхода с наибольшим CreatedAt среди записей с
// EffectiveFrom не позже x, без записи - VehicleID плана). Bindings -
// реестр привязок устройств к ТС (точка устройства принадлежит ТС
// привязки, действующей в момент измерения; ТС, не упомянутое в
// привязках, обслуживает устройство с тем же кодом). Рейс без ТС по наряду
// и плану получает устройства по DevicePatterns: одно устройство
// назначается, несколько дают ожидание назначения. Applies - отбор записей
// наряда для рейса (nil - все записи рейса и его выхода): ядро передаёт
// правило решения заказчика 4 (запись, сделанная после окончания рейса,
// применяется только пересчётом по действию человека).
type Config struct {
	EarlyToleranceS int
	LateToleranceS  int
	DevicePatterns  map[string][]string
	Assignments     []domain.VehicleAssignment
	Bindings        []domain.DeviceBinding
	Applies         func(trip domain.TripInstance, a domain.VehicleAssignment) bool
}

// State - состояние назначения ТС рейсу.
type State string

// Состояния назначения. StateAssigned - у рейса есть ТС (наряд, план или
// единственное устройство по вариантам); источники наблюдений - Sources
// (могут быть пусты, если у ТС нет привязанного устройства). StatePending
// - ТС не назначено, а рейс заявлен несколькими устройствами по вариантам:
// наблюдения не используются, пока человек не назначит ТС (причина
// ASSIGNMENT_PENDING, предложение по совпадению трека; решение заказчика
// 4). StateNone - ТС не назначено и кандидатов нет (в пути
// ASSIGNMENT_PENDING, после завершения ASSIGNMENT_UNRESOLVED).
const (
	StateAssigned State = "ASSIGNED"
	StatePending  State = "PENDING"
	StateNone     State = "NONE"
)

// Source - источник наблюдений рейса: точки устройства Window.DeviceID с
// временем измерения в окне Window назначаются рейсу Window.TripID. Окно
// - интервал кандидатов рейса [PlannedStart - max(EarlyToleranceS,
// DepartureLookbackS), PlannedEnd + LateToleranceS], ограниченный частью
// наряда с этим ТС и частью привязки устройства к нему; середина перерыва
// не применяется (границу задаёт ObservedBounds). VehicleID - ТС, Role -
// роль устройства (точки запасного устройства закрывают только разрывы
// основного, MergeSecondary), AssignmentID - запись наряда, выбравшая ТС
// (пусто - ТС из плана или по вариантам).
type Source struct {
	Window
	VehicleID    string            `json:"vehicle_id"`
	Role         domain.DeviceRole `json:"role"`
	AssignmentID string            `json:"assignment_id,omitempty"`
}

// Resolution - назначение ТС рейсу: состояние, ТС и запись наряда на
// плановое начало (или на начало первой части, если на плановое начало ТС
// нет), источники наблюдений по времени и устройства-кандидаты ожидающего
// рейса (по возрастанию).
type Resolution struct {
	TripID       string   `json:"trip_id"`
	State        State    `json:"state"`
	VehicleID    string   `json:"vehicle_id,omitempty"`
	AssignmentID string   `json:"assignment_id,omitempty"`
	Sources      []Source `json:"sources,omitempty"`
	Candidates   []string `json:"candidates,omitempty"`
}

// primaryDevices возвращает различные основные устройства источников по
// возрастанию.
func (r Resolution) primaryDevices() []string {
	set := map[string]bool{}
	for _, s := range r.Sources {
		if s.Role == domain.DevicePrimary {
			set[s.DeviceID] = true
		}
	}
	return sortedKeys(set)
}

// sortedKeys возвращает ключи множества по возрастанию.
func sortedKeys(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Assigner - неизменяемая после создания таблица окон рейсов по устройствам;
// безопасна для конкурентного чтения. При изменении наряда или привязок
// вызывающий строит новый Assigner. Последовательность рейсов для середины
// перерыва и наблюдённых границ - рейсы одного ТС (vehSeqs; у рейсов по
// вариантам устройств ТС - само устройство), а не одного устройства:
// трекер, перенесённый на другое ТС, обслуживает рейсы двух ТС, которые
// могут пересекаться по времени.
type Assigner struct {
	early, late time.Duration
	byDevice    map[string][]Window
	claims      map[string][]string
	windows     map[string]Window
	res         map[string]Resolution
	trips       map[string]domain.TripInstance
	devTrips    map[string][]string
	vehSeqs     map[string][]string
	patterns    map[string]domain.RoutePattern
	lines       map[string]*geo.Polyline
}

// New строит окна назначения для всех рейсов плана p. Кандидаты устройства -
// рейсы с VehicleID, равным устройству, и рейсы без VehicleID с вариантом из
// cfg.DevicePatterns этого устройства. Рейс без устройства или заявленный
// несколькими устройствами получает окно допуска без разделения и не
// принимает наблюдений. С нарядом и привязками (cfg.Assignments,
// cfg.Bindings) кандидаты устройства - рейсы, источником которых оно
// является (Source), а окно устройства дополнительно ограничено интервалом
// источника. Вариант рейса для границ на конечной - действующая временная
// схема (plan.PatternFor).
func New(p domain.Plan, cfg Config) *Assigner {
	a := &Assigner{
		early: time.Duration(cfg.EarlyToleranceS) * time.Second, late: time.Duration(cfg.LateToleranceS) * time.Second,
		byDevice: map[string][]Window{}, claims: map[string][]string{}, windows: map[string]Window{}, res: map[string]Resolution{},
		trips: map[string]domain.TripInstance{}, devTrips: map[string][]string{}, vehSeqs: map[string][]string{},
		patterns: map[string]domain.RoutePattern{}, lines: map[string]*geo.Polyline{},
	}
	for _, t := range p.Trips {
		a.trips[t.TripID] = t
		if pat, ok := plan.PatternFor(p, t); ok {
			a.patterns[t.TripID] = pat
			if _, built := a.lines[pat.PatternID]; !built {
				if line, err := geo.NewPolyline(pat.Shape); err == nil {
					a.lines[pat.PatternID] = line
				}
			}
		}
	}
	reg := newRegistry(cfg.Bindings)
	byVehicle := map[string][]domain.TripInstance{}
	for d := range cfg.DevicePatterns {
		a.byDevice[d] = []Window{}
	}
	for _, t := range p.Trips {
		r := a.resolve(t, cfg, reg)
		a.res[t.TripID] = r
		devs := map[string]bool{}
		vehicles := map[string]bool{}
		for _, s := range r.Sources {
			devs[s.DeviceID], vehicles[s.VehicleID] = true, true
		}
		for _, c := range r.Candidates {
			devs[c], vehicles[c] = true, true
		}
		for v := range vehicles {
			byVehicle[v] = append(byVehicle[v], t)
		}
		a.claims[t.TripID] = sortedKeys(devs)
	}
	cuts := map[[2]string]Window{}
	for v, cand := range byVehicle {
		sort.Slice(cand, func(i, j int) bool {
			if !cand[i].PlannedStart.Equal(cand[j].PlannedStart) {
				return cand[i].PlannedStart.Before(cand[j].PlannedStart)
			}
			return cand[i].TripID < cand[j].TripID
		})
		seq := make([]string, 0, len(cand))
		for i, t := range cand {
			seq = append(seq, t.TripID)
			cuts[[2]string{t.TripID, v}] = a.cutWindow(cand, i, v)
		}
		a.vehSeqs[v] = seq
	}
	for _, t := range p.Trips {
		r := a.res[t.TripID]
		if r.State == StatePending {
			for _, d := range r.Candidates {
				w := cuts[[2]string{t.TripID, d}]
				w.DeviceID = d
				a.addDeviceWindow(d, w)
			}
			continue
		}
		for _, s := range r.Sources {
			w := cuts[[2]string{t.TripID, s.VehicleID}]
			part := w.span().intersect(s.Window.span())
			if part.empty() && !w.span().empty() {
				continue
			}
			a.addDeviceWindow(s.DeviceID, Window{TripID: t.TripID, DeviceID: s.DeviceID, Start: part.from, End: part.to, EndExclusive: part.toExclusive})
		}
	}
	for d := range a.devTrips {
		a.devTrips[d] = dedupSorted(a.devTrips[d])
	}
	for _, t := range p.Trips {
		a.windows[t.TripID] = a.tripWindow(t)
	}
	return a
}

// addDeviceWindow добавляет окно w устройству d и рейс окна в список рейсов
// устройства.
func (a *Assigner) addDeviceWindow(d string, w Window) {
	a.byDevice[d] = append(a.byDevice[d], w)
	a.devTrips[d] = append(a.devTrips[d], w.TripID)
}

// dedupSorted возвращает различные значения ids по возрастанию.
func dedupSorted(ids []string) []string {
	set := map[string]bool{}
	for _, id := range ids {
		set[id] = true
	}
	return sortedKeys(set)
}

// vehicleKey возвращает ТС, по последовательности рейсов которого считаются
// середина перерыва и наблюдённые границы рейса tripID для устройства
// deviceID: ТС первого источника устройства, а у рейса в ожидании
// назначения - само устройство; false - устройство не связано с рейсом.
func (a *Assigner) vehicleKey(tripID, deviceID string) (string, bool) {
	r, ok := a.res[tripID]
	if !ok {
		return "", false
	}
	if r.State == StatePending {
		for _, c := range r.Candidates {
			if c == deviceID {
				return c, true
			}
		}
		return "", false
	}
	for _, s := range r.Sources {
		if s.DeviceID == deviceID {
			return s.VehicleID, true
		}
	}
	return "", false
}

// resolve находит ТС и источники наблюдений рейса t по наряду, плану,
// реестру привязок reg и вариантам устройств cfg.DevicePatterns.
func (a *Assigner) resolve(t domain.TripInstance, cfg Config, reg registry) Resolution {
	r := Resolution{TripID: t.TripID}
	full := a.sourceSpan(t)
	recs := tripRecords(t, cfg.Assignments)
	if cfg.Applies != nil {
		kept := recs[:0:0]
		for _, rec := range recs {
			if cfg.Applies(t, rec) {
				kept = append(kept, rec)
			}
		}
		recs = kept
	}
	segs := vehicleSegments(t, recs, full)
	if len(segs) == 0 {
		var devs []string
		for d, pats := range cfg.DevicePatterns {
			for _, id := range pats {
				if id == t.PatternID {
					devs = append(devs, d)
					break
				}
			}
		}
		sort.Strings(devs)
		switch len(devs) {
		case 0:
			r.State = StateNone
		case 1:
			r.State, r.VehicleID = StateAssigned, devs[0]
			r.Sources = []Source{{Window: Window{TripID: t.TripID, DeviceID: devs[0], Start: full.from, End: full.to}, VehicleID: devs[0], Role: domain.DevicePrimary}}
		default:
			r.State, r.Candidates = StatePending, devs
		}
		return r
	}
	r.State = StateAssigned
	r.VehicleID, r.AssignmentID = segs[0].vehicle, segs[0].assignmentID
	for _, s := range segs {
		if s.contains(t.PlannedStart) {
			r.VehicleID, r.AssignmentID = s.vehicle, s.assignmentID
		}
		for _, d := range reg.devices(s.vehicle, s.span) {
			r.Sources = append(r.Sources, Source{
				Window:    Window{TripID: t.TripID, DeviceID: d.device, Start: d.from, End: d.to, EndExclusive: d.toExclusive},
				VehicleID: s.vehicle, Role: d.role, AssignmentID: s.assignmentID,
			})
		}
	}
	sort.SliceStable(r.Sources, func(i, j int) bool { return r.Sources[i].Start.Before(r.Sources[j].Start) })
	return r
}

// toleranceSpan возвращает окно допуска рейса t [PlannedStart -
// EarlyToleranceS, PlannedEnd + LateToleranceS].
func (a *Assigner) toleranceSpan(t domain.TripInstance) span {
	return span{from: t.PlannedStart.Add(-a.early), to: t.PlannedEnd.Add(a.late)}
}

// sourceSpan возвращает интервал кандидатов рейса t: окно допуска с
// началом не позже PlannedStart - DepartureLookbackS.
func (a *Assigner) sourceSpan(t domain.TripInstance) span {
	s := a.toleranceSpan(t)
	if back := t.PlannedStart.Add(-DepartureLookbackS * time.Second); back.Before(s.from) {
		s.from = back
	}
	return s
}

// cutWindow возвращает окно допуска рейса cand[i] устройства d,
// разделённое серединами перерывов с соседними рейсами устройства (граница
// принадлежит более позднему рейсу).
func (a *Assigner) cutWindow(cand []domain.TripInstance, i int, d string) Window {
	t := cand[i]
	w := Window{TripID: t.TripID, DeviceID: d, Start: t.PlannedStart.Add(-a.early), End: t.PlannedEnd.Add(a.late)}
	if i > 0 {
		prev := cand[i-1].PlannedEnd
		if mid := prev.Add(t.PlannedStart.Sub(prev) / 2); mid.After(w.Start) {
			w.Start = mid
		}
	}
	if i+1 < len(cand) {
		next := cand[i+1].PlannedStart
		if mid := t.PlannedEnd.Add(next.Sub(t.PlannedEnd) / 2); !mid.After(w.End) {
			w.End, w.EndExclusive = mid, true
		}
	}
	return w
}

// tripWindow возвращает окно рейса t для Window: окно единственного
// устройства рейса; объединение окон устройств рейса при нескольких
// источниках; окно допуска без разделения у рейса без ТС, без устройства
// или в ожидании назначения.
func (a *Assigner) tripWindow(t domain.TripInstance) Window {
	r := a.res[t.TripID]
	tol := Window{TripID: t.TripID, Start: t.PlannedStart.Add(-a.early), End: t.PlannedEnd.Add(a.late)}
	if r.State != StateAssigned {
		return tol
	}
	var out Window
	found := false
	for _, d := range a.claims[t.TripID] {
		for _, w := range a.byDevice[d] {
			if w.TripID != t.TripID {
				continue
			}
			if !found {
				out, found = w, true
				continue
			}
			if w.Start.Before(out.Start) {
				out.Start = w.Start
			}
			if w.End.After(out.End) || (w.End.Equal(out.End) && !w.EndExclusive) {
				out.End, out.EndExclusive = w.End, w.EndExclusive
			}
		}
	}
	if !found {
		return tol
	}
	if len(a.claims[t.TripID]) != 1 {
		out.DeviceID = ""
	}
	return out
}

// Assign назначает наблюдение устройства deviceID с временем измерения t.
// Нулевое время (пояс не подтверждён) и время вне окон дают Unassigned.
func (a *Assigner) Assign(deviceID string, t time.Time) Assignment {
	if t.IsZero() {
		return Assignment{Outcome: Unassigned}
	}
	var hits []string
	for _, w := range a.byDevice[deviceID] {
		if w.Contains(t) {
			hits = appendUnique(hits, w.TripID)
		}
	}
	switch {
	case len(hits) == 0:
		return Assignment{Outcome: Unassigned}
	case len(hits) > 1:
		sort.Strings(hits)
		return Assignment{Outcome: Ambiguous, Candidates: hits}
	case a.res[hits[0]].State == StatePending:
		return Assignment{Outcome: Ambiguous, Candidates: hits}
	}
	return Assignment{Outcome: Assigned, TripID: hits[0]}
}

// appendUnique добавляет id в ids, если его там ещё нет (списки рейсов
// точки короткие, поэтому линейный поиск дешевле карты).
func appendUnique(ids []string, id string) []string {
	for _, x := range ids {
		if x == id {
			return ids
		}
	}
	return append(ids, id)
}

// Window возвращает окно рейса; второе значение false, если рейс неизвестен.
func (a *Assigner) Window(tripID string) (Window, bool) {
	w, ok := a.windows[tripID]
	return w, ok
}

// Device возвращает единственное основное устройство, наблюдения которого
// назначаются рейсу (запасные устройства не мешают); второе значение
// false, если ТС не назначено, основного устройства нет или их несколько
// (подмена ТС во время рейса: тогда источники - Resolution.Sources).
func (a *Assigner) Device(tripID string) (string, bool) {
	r, ok := a.res[tripID]
	if !ok || r.State != StateAssigned {
		return "", false
	}
	p := r.primaryDevices()
	if len(p) != 1 {
		return "", false
	}
	return p[0], true
}

// Claims возвращает устройства, заявляющие рейс, по возрастанию: устройства
// источников назначенного рейса или кандидатов ожидающего.
func (a *Assigner) Claims(tripID string) []string {
	return append([]string(nil), a.claims[tripID]...)
}

// Resolution возвращает назначение ТС рейсу; второе значение false, если
// рейс неизвестен.
func (a *Assigner) Resolution(tripID string) (Resolution, bool) {
	r, ok := a.res[tripID]
	if !ok {
		return Resolution{}, false
	}
	r.Sources = append([]Source(nil), r.Sources...)
	r.Candidates = append([]string(nil), r.Candidates...)
	return r, true
}

// Unresolved возвращает назначения рейсов, наблюдения которых не
// собираются (предупреждение при запуске о рейсах без единственного
// устройства): рейсы без ТС, ожидающие назначения и рейсы, у ТС которых нет
// ни одного основного устройства. Порядок - по идентификатору рейса.
func (a *Assigner) Unresolved() []Resolution {
	var out []Resolution
	for id, r := range a.res {
		if r.State != StateAssigned || len(r.primaryDevices()) == 0 {
			res, _ := a.Resolution(id)
			out = append(out, res)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].TripID < out[j].TripID })
	return out
}

// Candidates возвращает рейсы устройства deviceID, интервал кандидатов
// которых (Source, без середины перерыва) содержит момент t, по
// возрастанию идентификатора; для рейса в ожидании назначения - его окно
// допуска. Точка в пересечении окон двух рейсов одного ТС - кандидат обоих:
// границу между ними задают наблюдённые прибытие и отправление
// (ObservedBounds), поэтому новая точка там должна отмечать для пересчёта
// оба рейса, а в разбор попадает только точка без единого кандидата.
func (a *Assigner) Candidates(deviceID string, t time.Time) []string {
	if t.IsZero() {
		return nil
	}
	set := map[string]bool{}
	for _, id := range a.devTrips[deviceID] {
		r := a.res[id]
		switch r.State {
		case StateAssigned:
			for _, s := range r.Sources {
				if s.DeviceID == deviceID && s.Contains(t) {
					set[id] = true
				}
			}
		case StatePending:
			if w := a.toleranceSpan(a.trips[id]); w.contains(t) {
				set[id] = true
			}
		}
	}
	return sortedKeys(set)
}

// Near возвращает рейсы устройства deviceID с единственным устройством,
// окно которых, расширенное на margin в обе стороны, содержит момент t, по
// возрастанию идентификатора. Наблюдение в такой окрестности влияет на
// контекст кинематического фильтра рейса, даже если назначено другому рейсу
// или не назначено никому. Нулевое время даёт пустой результат.
func (a *Assigner) Near(deviceID string, t time.Time, margin time.Duration) []string {
	if t.IsZero() {
		return nil
	}
	var out []string
	for _, w := range a.byDevice[deviceID] {
		if a.res[w.TripID].State != StateAssigned {
			continue
		}
		if !t.Before(w.Start.Add(-margin)) && !t.After(w.End.Add(margin)) {
			out = appendUnique(out, w.TripID)
		}
	}
	sort.Strings(out)
	return out
}
