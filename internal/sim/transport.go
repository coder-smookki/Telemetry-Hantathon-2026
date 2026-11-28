package sim

import (
	"encoding/json"
	"fmt"
	"sort"
	"time"
)

// window - интервал разрыва связи [start, end) по времени транспорта и
// индекс события сценария (-1 - случайный разрыв).
type window struct {
	start, end time.Time
	inj        int
}

// pointSize возвращает размер точки терминала в байтах в формате передачи.
func pointSize(p DevicePoint) int {
	b, _ := json.Marshal(p)
	return len(b)
}

// offlineBuffer - офлайн-буфер на время разрыва связи (терминала или
// отправителя потока). Записи упорядочены по времени измерения и хранятся
// не дольше MaxAgeS секунд; при превышении числа записей или объёма
// удаляются самые старые записи. Каждая потеря учитывается в счётчике
// своей причины.
type offlineBuffer struct {
	cfg         Buffer
	items       []emitted
	bytes       int
	buffered    int
	lostAge     int
	lostRecords int
	lostBytes   int
}

// lost возвращает общее число потерянных записей.
func (b *offlineBuffer) lost() int { return b.lostAge + b.lostRecords + b.lostBytes }

// dropOldest удаляет самую старую запись и увеличивает счётчик counter.
func (b *offlineBuffer) dropOldest(counter *int) {
	b.bytes -= b.items[0].size
	b.items = b.items[1:]
	*counter++
}

// expire удаляет записи старше срока хранения на момент now.
func (b *offlineBuffer) expire(now time.Time) {
	maxAge := time.Duration(b.cfg.MaxAgeS) * time.Second
	for len(b.items) > 0 && now.Sub(b.items[0].t) > maxAge {
		b.dropOldest(&b.lostAge)
	}
}

// push помещает запись p в буфер по времени измерения, затем применяет
// срок хранения на момент now и ограничения числа записей и объёма с
// удалением самых старых записей.
func (b *offlineBuffer) push(p emitted, now time.Time) {
	b.buffered++
	i := sort.Search(len(b.items), func(i int) bool { return b.items[i].t.After(p.t) })
	b.items = append(b.items, emitted{})
	copy(b.items[i+1:], b.items[i:])
	b.items[i] = p
	b.bytes += p.size
	b.expire(now)
	for b.cfg.MaxRecords > 0 && len(b.items) > b.cfg.MaxRecords {
		b.dropOldest(&b.lostRecords)
	}
	for b.cfg.MaxBytes > 0 && b.bytes > b.cfg.MaxBytes && len(b.items) > 0 {
		b.dropOldest(&b.lostBytes)
	}
}

// drain извлекает все записи буфера в порядке времени измерения.
func (b *offlineBuffer) drain() []emitted {
	out := b.items
	b.items, b.bytes = nil, 0
	return out
}

// popNewest извлекает самую новую запись; второе значение false, если
// буфер пуст.
func (b *offlineBuffer) popNewest() (emitted, bool) {
	if len(b.items) == 0 {
		return emitted{}, false
	}
	p := b.items[len(b.items)-1]
	b.items = b.items[:len(b.items)-1]
	b.bytes -= p.size
	return p, true
}

// outageWindows возвращает разрывы связи ТС: из событий link_outage (от
// фактического отправления рейса) и случайные разрывы, объединённые и
// упорядоченные по началу.
func (vr *vehicleRun) outageWindows(sc *Scenario, rt *rng) []window {
	var ws []window
	for _, tp := range vr.trips {
		for j, in := range sc.Injections {
			if in.Type == InjectOutage && in.appliesTo(tp.trip.TripID) {
				st := tp.departure.Add(time.Duration(in.AtS) * time.Second)
				ws = append(ws, window{start: st, end: st.Add(time.Duration(in.DurationS) * time.Second), inj: j})
			}
		}
	}
	span := int(vr.end.Sub(vr.start) / time.Second)
	for i := 0; i < sc.Transport.RandomOutages; i++ {
		dur := rt.intRange(sc.Transport.RandomOutageMinS, sc.Transport.RandomOutageMaxS)
		st := vr.start.Add(time.Duration(rt.intn(max(span-dur, 1))) * time.Second)
		ws = append(ws, window{start: st, end: st.Add(time.Duration(dur) * time.Second), inj: -1})
	}
	sort.SliceStable(ws, func(i, j int) bool { return ws[i].start.Before(ws[j].start) })
	var merged []window
	for _, w := range ws {
		if n := len(merged); n > 0 && !w.start.After(merged[n-1].end) {
			if w.end.After(merged[n-1].end) {
				merged[n-1].end = w.end
			}
			continue
		}
		merged = append(merged, w)
	}
	return merged
}

// transmit моделирует доставку точек ТС. Вне разрыва точка доставляется
// с задержкой транспорта. Во время разрыва точки накапливаются в офлайн-
// буфере; при восстановлении связи первой отправляется текущая (самая новая)
// точка, затем история перемешанными пачками; пачка может быть отправлена
// повторно, каждая доставка может получить дубль с тем же event_id.
// received_at берётся из модели транспорта. Формирует события LINK_OUTAGE
// и счётчики ТС.
func (vr *vehicleRun) transmit(sc *Scenario) {
	tr := sc.Transport
	rt := newRNG(sc.Seed, vr.id, streamTransport)
	vr.outages = vr.outageWindows(sc, rt)
	buf := &offlineBuffer{cfg: sc.Buffer}
	latency := func() time.Duration {
		return time.Duration(rt.intRange(tr.LatencyMinMs, tr.LatencyMaxMs)) * time.Millisecond
	}
	var out []Delivery
	deliver := func(p emitted, at time.Time, kind string) {
		out = append(out, Delivery{Row: ObservedRow{DevicePoint: p.point, ReceivedAt: at.UTC().Format(ReceivedAtLayout)}, Kind: kind, ReceivedAt: at.UTC().Truncate(time.Millisecond), EventTime: p.t})
	}
	flush := func(w window, bufferedBefore, lostBefore int) {
		buf.expire(w.end)
		items := buf.drain()
		notes := fmt.Sprintf("buffered=%d lost=%d", buf.buffered-bufferedBefore, buf.lost()-lostBefore)
		if w.inj >= 0 {
			notes = fmt.Sprintf("injection=%d %s", w.inj, notes)
		}
		vr.addEvent(TruthEvent{Type: TruthOutage, Start: w.start, End: w.end, Notes: notes})
		if len(items) == 0 {
			return
		}
		deliver(items[len(items)-1], w.end.Add(latency()), DeliveryCurrent)
		hist := append([]emitted(nil), items[:len(items)-1]...)
		for i := len(hist) - 1; i > 0; i-- {
			j := rt.intn(i + 1)
			hist[i], hist[j] = hist[j], hist[i]
		}
		size := tr.HistoryBatchSize
		for b := 0; b*size < len(hist); b++ {
			batch := hist[b*size : min((b+1)*size, len(hist))]
			base := w.end.Add(time.Duration((b+1)*tr.HistoryBatchGapS)*time.Second + latency())
			for i, p := range batch {
				deliver(p, base.Add(time.Duration(i)*time.Millisecond), DeliveryHistory)
			}
			if rt.chance(tr.ResendBatchProb) {
				again := base.Add(time.Duration(max(tr.HistoryBatchGapS, 1)) * time.Second / 2)
				for i, p := range batch {
					deliver(p, again.Add(time.Duration(i)*time.Millisecond), DeliveryResend)
				}
			}
		}
	}
	oi, bufferedBefore, lostBefore := 0, 0, 0
	for _, p := range vr.points {
		for oi < len(vr.outages) && !vr.outages[oi].end.After(p.t) {
			flush(vr.outages[oi], bufferedBefore, lostBefore)
			bufferedBefore, lostBefore = buf.buffered, buf.lost()
			oi++
		}
		if oi < len(vr.outages) && !p.t.Before(vr.outages[oi].start) {
			buf.push(p, p.t)
			continue
		}
		deliver(p, p.t.Add(latency()), DeliveryLive)
	}
	for ; oi < len(vr.outages); oi++ {
		flush(vr.outages[oi], bufferedBefore, lostBefore)
		bufferedBefore, lostBefore = buf.buffered, buf.lost()
	}
	n := len(out)
	for i := 0; i < n; i++ {
		if rt.chance(tr.DuplicateProb) && out[i].Kind != DeliveryResend {
			d := out[i]
			at := d.ReceivedAt.Add(time.Duration(rt.intRange(1, tr.DuplicateDelayMaxS)) * time.Second)
			deliver(emitted{point: d.Row.DevicePoint, t: d.EventTime}, at, DeliveryDuplicate)
		}
	}
	vr.deliveries = out
	m := &vr.man
	m.VehicleID, m.Trips, m.TripsCancelled = vr.id, len(vr.trips), vr.cancelled
	m.Buffered, m.LostAge, m.LostRecords, m.LostBytes, m.Lost = buf.buffered, buf.lostAge, buf.lostRecords, buf.lostBytes, buf.lost()
	unique := map[string]bool{}
	for _, d := range out {
		switch d.Kind {
		case DeliveryDuplicate:
			m.Duplicates++
		case DeliveryResend:
			m.Resent++
		}
		unique[d.Row.EventID] = true
	}
	m.Delivered = len(unique)
}
