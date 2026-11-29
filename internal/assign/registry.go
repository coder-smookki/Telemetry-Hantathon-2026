package assign

import (
	"sort"
	"time"

	"transitlab/internal/domain"
)

// span - интервал времени [from, to], конец которого не входит в интервал
// при toExclusive.
type span struct {
	from, to    time.Time
	toExclusive bool
}

// contains сообщает, лежит ли момент t в интервале.
func (s span) contains(t time.Time) bool {
	if t.Before(s.from) || t.After(s.to) {
		return false
	}
	return !(s.toExclusive && t.Equal(s.to))
}

// empty сообщает, что интервал не содержит ни одного момента.
func (s span) empty() bool {
	return s.to.Before(s.from) || (s.toExclusive && !s.from.Before(s.to))
}

// intersect возвращает пересечение интервалов.
func (s span) intersect(o span) span {
	out := s
	if o.from.After(out.from) {
		out.from = o.from
	}
	switch {
	case o.to.Before(out.to):
		out.to, out.toExclusive = o.to, o.toExclusive
	case o.to.Equal(out.to):
		out.toExclusive = out.toExclusive || o.toExclusive
	}
	return out
}

// split делит интервал s в моментах cuts (строго внутри интервала) на
// подряд идущие части; каждая часть, кроме последней, не включает конец.
func (s span) split(cuts []time.Time) []span {
	var inner []time.Time
	for _, c := range cuts {
		if c.After(s.from) && c.Before(s.to) {
			inner = append(inner, c)
		}
	}
	sort.Slice(inner, func(i, j int) bool { return inner[i].Before(inner[j]) })
	var out []span
	from := s.from
	for _, c := range inner {
		if !c.After(from) {
			continue
		}
		out = append(out, span{from: from, to: c, toExclusive: true})
		from = c
	}
	last := span{from: from, to: s.to, toExclusive: s.toExclusive}
	if !last.empty() {
		out = append(out, last)
	}
	return out
}

// vehicleSegment - часть окна рейса, на которой рейс выполняет ТС vehicle
// по записи наряда assignmentID (пусто - ТС из плана).
type vehicleSegment struct {
	span
	vehicle      string
	assignmentID string
}

// newer сообщает, что запись наряда a создана позже записи b (при равном
// CreatedAt - больший идентификатор).
func newer(a, b domain.VehicleAssignment) bool {
	if !a.CreatedAt.Equal(b.CreatedAt) {
		return a.CreatedAt.After(b.CreatedAt)
	}
	return a.ID > b.ID
}

// tripRecords возвращает записи наряда рейса t: на дату рейса, для его
// TripID или его выхода BlockID; записи, в которых не задано ровно одно из
// TripID и BlockID, пропускаются.
func tripRecords(t domain.TripInstance, all []domain.VehicleAssignment) []domain.VehicleAssignment {
	var out []domain.VehicleAssignment
	for _, a := range all {
		if a.ServiceDate != t.ServiceDate || a.VehicleID == "" || (a.TripID == "") == (a.BlockID == "") {
			continue
		}
		if a.TripID == t.TripID || (t.BlockID != "" && a.BlockID == t.BlockID) {
			out = append(out, a)
		}
	}
	return out
}

// vehicleSegments делит окно w рейса t на части по ТС (решение заказчика
// 4): в момент x рейс выполняет ТС записи наряда с наибольшим CreatedAt
// среди записей рейса и его выхода, у которых EffectiveFrom не позже x
// (нулевой EffectiveFrom - с начала суток); без такой записи - VehicleID
// плана. Части без ТС не возвращаются; соседние части с одним ТС и одной
// записью объединяются.
func vehicleSegments(t domain.TripInstance, recs []domain.VehicleAssignment, w span) []vehicleSegment {
	var cuts []time.Time
	for _, r := range recs {
		if !r.EffectiveFrom.IsZero() {
			cuts = append(cuts, r.EffectiveFrom)
		}
	}
	var out []vehicleSegment
	for _, part := range w.split(cuts) {
		vehicle, id := t.VehicleID, ""
		var best *domain.VehicleAssignment
		for i := range recs {
			r := recs[i]
			if !r.EffectiveFrom.IsZero() && r.EffectiveFrom.After(part.from) {
				continue
			}
			if best == nil || newer(r, *best) {
				best = &recs[i]
			}
		}
		if best != nil {
			vehicle, id = best.VehicleID, best.ID
		}
		if vehicle == "" {
			continue
		}
		if n := len(out); n > 0 && out[n-1].vehicle == vehicle && out[n-1].assignmentID == id && out[n-1].to.Equal(part.from) {
			out[n-1].to, out[n-1].toExclusive = part.to, part.toExclusive
			continue
		}
		out = append(out, vehicleSegment{span: part, vehicle: vehicle, assignmentID: id})
	}
	return out
}

// deviceSegment - часть интервала, на которой устройство device с ролью
// role передаёт точки ТС.
type deviceSegment struct {
	span
	device string
	role   domain.DeviceRole
}

// registry - реестр привязок устройств к ТС: привязки каждого устройства
// и множество кодов, упомянутых в привязках как ТС или как устройство.
type registry struct {
	byDevice   map[string][]domain.DeviceBinding
	byVehicle  map[string][]string
	registered map[string]bool
}

// newRegistry строит реестр по привязкам bindings; привязки с пустым
// устройством или ТС, неизвестной ролью или пустым интервалом
// пропускаются.
func newRegistry(bindings []domain.DeviceBinding) registry {
	r := registry{byDevice: map[string][]domain.DeviceBinding{}, byVehicle: map[string][]string{}, registered: map[string]bool{}}
	seen := map[[2]string]bool{}
	for _, b := range bindings {
		if b.DeviceID == "" || b.VehicleID == "" || (b.Role != domain.DevicePrimary && b.Role != domain.DeviceSecondary) {
			continue
		}
		if !b.ValidTo.IsZero() && !b.ValidTo.After(b.ValidFrom) {
			continue
		}
		r.byDevice[b.DeviceID] = append(r.byDevice[b.DeviceID], b)
		r.registered[b.DeviceID], r.registered[b.VehicleID] = true, true
		if key := [2]string{b.VehicleID, b.DeviceID}; !seen[key] {
			seen[key] = true
			r.byVehicle[b.VehicleID] = append(r.byVehicle[b.VehicleID], b.DeviceID)
		}
	}
	for v := range r.byVehicle {
		sort.Strings(r.byVehicle[v])
	}
	return r
}

// bindingNewer сообщает, что привязка a создана позже привязки b (при
// равном CreatedAt - больший идентификатор).
func bindingNewer(a, b domain.DeviceBinding) bool {
	if !a.CreatedAt.Equal(b.CreatedAt) {
		return a.CreatedAt.After(b.CreatedAt)
	}
	return a.ID > b.ID
}

// winner возвращает привязку устройства device, действующую в момент t:
// из привязок, активных в t, - созданную последней (новая привязка
// закрывает прежнюю, записи только добавляются).
func (r registry) winner(device string, t time.Time) (domain.DeviceBinding, bool) {
	var best domain.DeviceBinding
	found := false
	for _, b := range r.byDevice[device] {
		if !b.ActiveAt(t) {
			continue
		}
		if !found || bindingNewer(b, best) {
			best, found = b, true
		}
	}
	return best, found
}

// devices делит интервал w на части по устройствам ТС vehicle
// (telemetry-17, telemetry-18). ТС, не упомянутое в привязках ни как ТС,
// ни как устройство, обслуживает устройство с тем же кодом (планы до волны
// 5: VehicleID - код устройства). Иначе в момент t устройство передаёт
// точки ТС vehicle, если его действующая привязка (winner) - к этому ТС;
// из нескольких основных устройств ТС основным остаётся привязанное
// последним, остальные работают как запасные.
func (r registry) devices(vehicle string, w span) []deviceSegment {
	if !r.registered[vehicle] {
		return []deviceSegment{{span: w, device: vehicle, role: domain.DevicePrimary}}
	}
	devs := r.byVehicle[vehicle]
	var cuts []time.Time
	for _, d := range devs {
		for _, b := range r.byDevice[d] {
			cuts = append(cuts, b.ValidFrom)
			if !b.ValidTo.IsZero() {
				cuts = append(cuts, b.ValidTo)
			}
		}
	}
	var out []deviceSegment
	for _, part := range w.split(cuts) {
		var primary domain.DeviceBinding
		hasPrimary := false
		var on []domain.DeviceBinding
		for _, d := range devs {
			b, ok := r.winner(d, part.from)
			if !ok || b.VehicleID != vehicle {
				continue
			}
			on = append(on, b)
			if b.Role == domain.DevicePrimary && (!hasPrimary || bindingNewer(b, primary)) {
				primary, hasPrimary = b, true
			}
		}
		for _, b := range on {
			role := domain.DeviceSecondary
			if hasPrimary && b.ID == primary.ID && b.DeviceID == primary.DeviceID {
				role = domain.DevicePrimary
			}
			out = appendDeviceSegment(out, deviceSegment{span: part, device: b.DeviceID, role: role})
		}
	}
	return out
}

// appendDeviceSegment добавляет часть seg к частям out, продлевая
// последнюю часть того же устройства и роли, если она кончается там, где
// начинается seg.
func appendDeviceSegment(out []deviceSegment, seg deviceSegment) []deviceSegment {
	for i := len(out) - 1; i >= 0; i-- {
		p := &out[i]
		if p.device == seg.device && p.role == seg.role && p.toExclusive && p.to.Equal(seg.from) {
			p.to, p.toExclusive = seg.to, seg.toExclusive
			return out
		}
	}
	return append(out, seg)
}
