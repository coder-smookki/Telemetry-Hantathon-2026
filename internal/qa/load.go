package qa

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"time"

	"transitlab/internal/sim"
)

// ErrNoEvents возвращается, если во входном JSON нет ни одного объекта события.
var ErrNoEvents = errors.New("qa: no OFF_ROUTE events or event lists found")

// ParseDetections извлекает подтверждённые события OFF_ROUTE из JSON любого
// поддерживаемого вида: вердикт (violations), результат контроля трассы
// (deviations), отчёт transitlab-eval (trips[].trace.deviations), массив
// таких объектов или массив событий domain.Event. Событием считается объект
// с type = "OFF_ROUTE" и границами start и end; события с confirmed = false
// пропускаются. Пустой trip_id события наследуется от ближайшего внешнего
// объекта. Повторы с теми же trip_id и id учитываются один раз. Ошибка
// возвращается при неразборном JSON или неверном формате времени; ErrNoEvents -
// если в документе нет ни событий, ни списков deviations или violations.
func ParseDetections(r io.Reader) ([]Detection, error) {
	var doc any
	dec := json.NewDecoder(r)
	dec.UseNumber()
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("qa: decode detections: %w", err)
	}
	w := walker{seen: map[string]bool{}}
	if err := w.walk(doc, ""); err != nil {
		return nil, err
	}
	if !w.lists && len(w.out) == 0 {
		return nil, ErrNoEvents
	}
	return w.out, nil
}

// walker обходит JSON-документ и собирает события.
type walker struct {
	out   []Detection
	seen  map[string]bool
	lists bool
}

// walk рекурсивно обходит значение v; trip - рейс внешнего объекта.
func (w *walker) walk(v any, trip string) error {
	switch x := v.(type) {
	case []any:
		for _, e := range x {
			if err := w.walk(e, trip); err != nil {
				return err
			}
		}
	case map[string]any:
		if s, ok := x["trip_id"].(string); ok && s != "" {
			trip = s
		}
		if _, ok := x["deviations"]; ok {
			w.lists = true
		}
		if _, ok := x["violations"]; ok {
			w.lists = true
		}
		if typ, _ := x["type"].(string); typ != "" {
			if _, hasStart := x["start"].(map[string]any); hasStart {
				if typ == "OFF_ROUTE" {
					return w.event(x, trip)
				}
				return nil
			}
		}
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if k == "unconfirmed" {
				continue
			}
			if err := w.walk(x[k], trip); err != nil {
				return err
			}
		}
	}
	return nil
}

// event разбирает объект события OFF_ROUTE и добавляет его, если оно
// подтверждено и ещё не учтено.
func (w *walker) event(x map[string]any, trip string) error {
	if c, ok := x["confirmed"].(bool); ok && !c {
		return nil
	}
	d := Detection{TripID: trip}
	if s, ok := x["id"].(string); ok {
		d.ID = s
	}
	if s, ok := x["vehicle_id"].(string); ok {
		d.VehicleID = s
	}
	if n, ok := x["max_distance_m"].(json.Number); ok {
		f, err := n.Float64()
		if err != nil {
			return fmt.Errorf("qa: event %s max_distance_m: %w", d.ID, err)
		}
		d.MaxDistanceM = f
	}
	bound := func(key string) (time.Time, time.Time, error) {
		m, _ := x[key].(map[string]any)
		e, _ := m["earliest"].(string)
		l, _ := m["latest"].(string)
		te, err := time.Parse(time.RFC3339Nano, e)
		if err != nil {
			return time.Time{}, time.Time{}, fmt.Errorf("qa: event %s %s.earliest: %w", d.ID, key, err)
		}
		tl, err := time.Parse(time.RFC3339Nano, l)
		if err != nil {
			return time.Time{}, time.Time{}, fmt.Errorf("qa: event %s %s.latest: %w", d.ID, key, err)
		}
		return te.UTC(), tl.UTC(), nil
	}
	var err error
	if d.StartEarliest, d.StartLatest, err = bound("start"); err != nil {
		return err
	}
	if d.EndEarliest, d.EndLatest, err = bound("end"); err != nil {
		return err
	}
	if d.ID == "" {
		d.ID = fmt.Sprintf("%s/det/%d", d.TripID, len(w.out)+1)
	}
	key := d.TripID + "\x1f" + d.ID
	if w.seen[key] {
		return nil
	}
	w.seen[key] = true
	w.out = append(w.out, d)
	return nil
}

// ReadTruth читает truth_events.json симулятора.
func ReadTruth(r io.Reader) ([]sim.TruthEvent, error) {
	var evs []sim.TruthEvent
	if err := json.NewDecoder(r).Decode(&evs); err != nil {
		return nil, fmt.Errorf("qa: decode truth events: %w", err)
	}
	return evs, nil
}

// ReadObserved читает observed.jsonl: одна строка JSON на доставку; пустые
// строки пропускаются. Ошибка содержит номер неразборной строки.
func ReadObserved(r io.Reader) ([]sim.ObservedRow, error) {
	var rows []sim.ObservedRow
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for line := 1; sc.Scan(); line++ {
		if len(sc.Bytes()) == 0 {
			continue
		}
		var row sim.ObservedRow
		if err := json.Unmarshal(sc.Bytes(), &row); err != nil {
			return nil, fmt.Errorf("qa: observed line %d: %w", line, err)
		}
		rows = append(rows, row)
	}
	return rows, sc.Err()
}
