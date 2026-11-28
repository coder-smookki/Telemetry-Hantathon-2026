package e2e

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"transitlab/internal/sim"
)

// Batch - один запрос доставки телематики: время приёма по модели
// транспорта (нулевое - время сервера), устройство (пусто - пачка
// нескольких устройств) и объекты формата point-json.
type Batch struct {
	ReceivedAt time.Time
	VehicleID  string
	Points     [][]byte
}

// Body возвращает тело запроса application/json - массив точек пачки.
func (b Batch) Body() []byte {
	var buf bytes.Buffer
	buf.WriteByte('[')
	for i, p := range b.Points {
		if i > 0 {
			buf.WriteByte(',')
		}
		buf.Write(p)
	}
	buf.WriteByte(']')
	return buf.Bytes()
}

// delivered - точка терминала с временем приёма.
type delivered struct {
	point      sim.DevicePoint
	receivedAt time.Time
}

// DefaultBatchWindow - окно объединения доставок одного ТС в одну пачку:
// симулятор передаёт пачку истории точками с шагом 1 мс, а штатные точки
// идут с интервалом 5-30 с.
const DefaultBatchWindow = time.Second

// FromDeliveries группирует доставки симулятора (в порядке приёма) в
// пачки: подряд идущие доставки одного ТС, принятые не позже window после
// первой доставки пачки, образуют одну пачку не больше maxPoints точек (0 -
// без ограничения). Время приёма пачки - время приёма её последней точки.
// В тело точки попадают только поля терминала, время приёма не передаётся.
func FromDeliveries(ds []sim.Delivery, window time.Duration, maxPoints int) ([]Batch, error) {
	in := make([]delivered, len(ds))
	for i, d := range ds {
		in[i] = delivered{point: d.Row.DevicePoint, receivedAt: d.ReceivedAt}
	}
	return group(in, window, maxPoints)
}

// FromObserved группирует строки observed.jsonl так же, как FromDeliveries.
// Ошибка возвращается, если время приёма строки не в формате RFC 3339.
func FromObserved(rows []sim.ObservedRow, window time.Duration, maxPoints int) ([]Batch, error) {
	in := make([]delivered, len(rows))
	for i, r := range rows {
		t, err := time.Parse(time.RFC3339Nano, r.ReceivedAt)
		if err != nil {
			return nil, fmt.Errorf("e2e: observed row %d: received_at %q: %w", i+1, r.ReceivedAt, err)
		}
		in[i] = delivered{point: r.DevicePoint, receivedAt: t}
	}
	return group(in, window, maxPoints)
}

// group объединяет подряд идущие точки одного ТС, принятые не позже window
// после первой точки пачки, в пачки не больше maxPoints точек.
func group(in []delivered, window time.Duration, maxPoints int) ([]Batch, error) {
	var out []Batch
	var first time.Time
	for _, d := range in {
		b, err := json.Marshal(d.point)
		if err != nil {
			return nil, err
		}
		n := len(out)
		if n > 0 && out[n-1].VehicleID == d.point.VehicleID && d.receivedAt.Sub(first) <= window &&
			(maxPoints <= 0 || len(out[n-1].Points) < maxPoints) {
			out[n-1].Points = append(out[n-1].Points, b)
			out[n-1].ReceivedAt = d.receivedAt
			continue
		}
		first = d.receivedAt
		out = append(out, Batch{ReceivedAt: d.receivedAt, VehicleID: d.point.VehicleID, Points: [][]byte{b}})
	}
	return out, nil
}

// SortedByEventTime возвращает точки доставок ds без повторов event_id,
// упорядоченные по времени измерения, затем по ТС и номеру точки, - эталонный
// порядок «вся история сразу» для сравнения с доставкой в порядке приёма.
func SortedByEventTime(ds []sim.Delivery) []sim.DevicePoint {
	seen := map[string]bool{}
	var out []sim.DevicePoint
	for _, d := range ds {
		key := d.Row.VehicleID + "\x1f" + d.Row.EventID
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, d.Row.DevicePoint)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Timestamp != out[j].Timestamp {
			return out[i].Timestamp < out[j].Timestamp
		}
		if out[i].VehicleID != out[j].VehicleID {
			return out[i].VehicleID < out[j].VehicleID
		}
		return out[i].SourceSeq < out[j].SourceSeq
	})
	return out
}

// SplitCSV делит CSV профиля CTRL-RZV (заголовок и строки данных) на части
// не больше rows строк данных, каждая со своей строкой заголовка. Пустые
// строки пропускаются. Ошибка возвращается, если в файле нет заголовка или
// rows не положительно.
func SplitCSV(raw []byte, rows int) ([][]byte, error) {
	if rows <= 0 {
		return nil, fmt.Errorf("e2e: rows per batch must be positive")
	}
	sc := bufio.NewScanner(bytes.NewReader(raw))
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	var header []byte
	var out [][]byte
	var cur bytes.Buffer
	n := 0
	for sc.Scan() {
		line := bytes.TrimRight(sc.Bytes(), "\r")
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		if header == nil {
			header = append([]byte(nil), line...)
			continue
		}
		if n == 0 {
			cur.Reset()
			cur.Write(header)
			cur.WriteByte('\n')
		}
		cur.Write(line)
		cur.WriteByte('\n')
		n++
		if n == rows {
			out = append(out, append([]byte(nil), cur.Bytes()...))
			n = 0
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if header == nil {
		return nil, fmt.Errorf("e2e: CSV has no header")
	}
	if n > 0 {
		out = append(out, append([]byte(nil), cur.Bytes()...))
	}
	return out, nil
}
