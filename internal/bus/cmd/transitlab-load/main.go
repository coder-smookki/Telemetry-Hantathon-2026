// Команда transitlab-load - генератор нагрузки сценария L13 для
// долговременного конвейера: синтетический парк (internal/bus/busload)
// проводит offline минут без связи, затем в момент восстановления связи
// досылает накопленную историю с заданной суммарной скоростью и
// одновременно продолжает слать текущие точки. Публикация идёт через
// bus.Publisher, как из API; полосу выбирает тот же классификатор.
//
// Использование:
//
//	transitlab-load plan  -vehicles 1000 -reconnect 2026-11-28T12:00:00Z -out plan.json
//	transitlab-load run   -nats-url URL -vehicles 1000 -reconnect ... -step uniform -burst-rate 857 -out run.json
//	transitlab-load wait  -nats-url URL -timeout 30m
//	transitlab-load reset -nats-url URL
//
// plan пишет план парка, run публикует историю и текущие точки и пишет
// итог публикации, wait ждёт, пока у потребителей полос не останется
// необработанных и неподтверждённых сообщений, reset удаляет потоки
// конвейера. Код выхода: 0 - успех, 1 - ошибка, 2 - ошибка аргументов.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"

	"transitlab/internal/bus"
	"transitlab/internal/bus/busload"
	"transitlab/internal/ports"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// scenario - общие параметры парка и времени: число ТС, момент
// восстановления связи, длительность офлайна и рейса, модель шага, зерно.
type scenario struct {
	vehicles  int
	reconnect time.Time
	offline   time.Duration
	trip      time.Duration
	step      string
	seed      uint64
}

// fleet возвращает парк сценария: рейс начинается за offline+5 минут до
// восстановления связи.
func (s scenario) fleet() busload.Fleet {
	return busload.Fleet{Vehicles: s.vehicles, TripStart: s.reconnect.Add(-s.offline - 5*time.Minute), TripDuration: s.trip}
}

// stepModel возвращает модель шага: uniform - равномерный 5-30 с, fixed5 -
// фиксированный 5 с (синхронный худший случай).
func (s scenario) stepModel() (busload.Step, error) {
	switch s.step {
	case "uniform":
		return busload.Step{MinS: 5, MaxS: 30}, nil
	case "fixed5":
		return busload.Step{MinS: 5, MaxS: 5}, nil
	}
	return busload.Step{}, fmt.Errorf("unknown step model %q (uniform or fixed5)", s.step)
}

// run разбирает подкоманду и её флаги и выполняет её. Возвращает код выхода.
func run(args []string, stdout, stderr io.Writer) int {
	if len(args) < 1 {
		fmt.Fprintln(stderr, "usage: transitlab-load plan|run|wait|reset [flags]")
		return 2
	}
	fs := flag.NewFlagSet("transitlab-load "+args[0], flag.ContinueOnError)
	fs.SetOutput(stderr)
	var sc scenario
	var reconnect, out, natsURL, tenant, source string
	var rate, chunk, senders int
	var liveFor, timeout, quiet time.Duration
	fs.IntVar(&sc.vehicles, "vehicles", 1000, "число ТС")
	fs.StringVar(&reconnect, "reconnect", "", "момент восстановления связи, RFC 3339")
	fs.DurationVar(&sc.offline, "offline", 30*time.Minute, "длительность офлайна")
	fs.DurationVar(&sc.trip, "trip", 50*time.Minute, "длительность рейса")
	fs.StringVar(&sc.step, "step", "uniform", "модель шага: uniform (5-30 с) или fixed5")
	fs.Uint64Var(&sc.seed, "seed", 1, "зерно генератора")
	fs.StringVar(&out, "out", "", "файл результата")
	fs.StringVar(&natsURL, "nats-url", os.Getenv("NATS_URL"), "адрес NATS")
	fs.StringVar(&tenant, "tenant", "default", "арендатор")
	fs.StringVar(&source, "source", "sim", "источник")
	fs.IntVar(&rate, "burst-rate", 857, "суммарная скорость досылки, точек/с")
	fs.IntVar(&chunk, "chunk", 60, "точек в одной досылке ТС")
	fs.IntVar(&senders, "senders", 16, "параллельных отправителей досылки")
	fs.DurationVar(&liveFor, "live-for", 0, "сколько слать текущие точки после восстановления связи; 0 - до конца досылки плюс 30 с")
	fs.DurationVar(&timeout, "timeout", 30*time.Minute, "предельное ожидание для wait")
	fs.DurationVar(&quiet, "quiet", 3*time.Second, "сколько очередь должна оставаться пустой для wait")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	if reconnect != "" {
		t, err := time.Parse(time.RFC3339, reconnect)
		if err != nil {
			fmt.Fprintln(stderr, "transitlab-load: -reconnect:", err)
			return 2
		}
		sc.reconnect = t.UTC()
	}
	ctx := context.Background()
	var err error
	switch args[0] {
	case "plan":
		err = writePlan(sc, out)
	case "run":
		err = publishLoad(ctx, sc, natsURL, tenant, source, rate, chunk, senders, liveFor, out, stdout)
	case "wait":
		err = waitIdle(ctx, natsURL, timeout, quiet, stdout)
	case "reset":
		err = resetStreams(ctx, natsURL)
	default:
		fmt.Fprintf(stderr, "transitlab-load: unknown command %q\n", args[0])
		return 2
	}
	if err != nil {
		fmt.Fprintln(stderr, "transitlab-load:", err)
		return 1
	}
	return 0
}

// writePlan пишет план парка сценария sc в out.
func writePlan(sc scenario, out string) error {
	if sc.reconnect.IsZero() || out == "" {
		return errors.New("plan needs -reconnect and -out")
	}
	raw, err := json.MarshalIndent(sc.fleet().Plan(), "", " ")
	if err != nil {
		return err
	}
	return os.WriteFile(out, raw, 0o644)
}

// connect подключается к NATS с учётными данными из окружения
// (AuthOptions: NATS_USER и NATS_PASSWORD или NATS_CREDS; инструменту
// нагрузки нужен пользователь администратора, потому что он пересоздаёт
// потоки) и возвращает соединение и JetStream.
func connect(natsURL string) (*nats.Conn, jetstream.JetStream, error) {
	if natsURL == "" {
		return nil, nil, errors.New("set -nats-url or NATS_URL")
	}
	auth, err := bus.AuthOptions(natsURL, os.Getenv)
	if err != nil {
		return nil, nil, err
	}
	nc, err := nats.Connect(natsURL, append([]nats.Option{nats.Name("transitlab-load")}, auth...)...)
	if err != nil {
		return nil, nil, err
	}
	js, err := jetstream.New(nc, jetstream.WithPublishAsyncMaxPending(8192))
	if err != nil {
		nc.Close()
		return nil, nil, err
	}
	return nc, js, nil
}

// runResult - итог публикации: число точек истории и текущих, сохранённых
// брокером и повторов, время начала и конца досылки и достигнутая скорость.
type runResult struct {
	Vehicles         int       `json:"vehicles"`
	Step             string    `json:"step"`
	Reconnect        time.Time `json:"reconnect"`
	BacklogPoints    int       `json:"backlog_points"`
	LivePoints       int64     `json:"live_points"`
	Published        int64     `json:"published"`
	BrokerDuplicates int64     `json:"broker_duplicates"`
	BacklogStart     time.Time `json:"backlog_start"`
	BacklogEnd       time.Time `json:"backlog_end"`
	BacklogRate      float64   `json:"backlog_points_per_s"`
	TargetRate       int       `json:"target_backlog_points_per_s"`
	LiveEnd          time.Time `json:"live_end"`
}

// publishLoad ждёт момента восстановления связи и публикует историю
// [reconnect-offline, reconnect) кусками по chunk точек ТС со скоростью rate
// (senders отправителей) и одновременно текущие точки по мере наступления их
// времени измерения до конца досылки плюс 30 с (или liveFor).
func publishLoad(ctx context.Context, sc scenario, natsURL, tenant, source string, rate, chunk, senders int, liveFor time.Duration, out string, stdout io.Writer) error {
	if sc.reconnect.IsZero() || rate <= 0 || chunk <= 0 || senders <= 0 {
		return errors.New("run needs -reconnect and positive -burst-rate, -chunk, -senders")
	}
	step, err := sc.stepModel()
	if err != nil {
		return err
	}
	nc, js, err := connect(natsURL)
	if err != nil {
		return err
	}
	defer nc.Close()
	pub := bus.NewPublisher(js, nil)
	f := sc.fleet()
	var chunks [][]busload.Point
	perVehicle := make([][][]busload.Point, sc.vehicles)
	backlog := 0
	for i := 0; i < sc.vehicles; i++ {
		pts := f.Track(i, sc.reconnect.Add(-sc.offline), sc.reconnect, step, sc.seed)
		backlog += len(pts)
		for s := 0; s < len(pts); s += chunk {
			perVehicle[i] = append(perVehicle[i], pts[s:min(s+chunk, len(pts))])
		}
	}
	for round := 0; ; round++ {
		added := false
		for i := range perVehicle {
			if round < len(perVehicle[i]) {
				chunks = append(chunks, perVehicle[i][round])
				added = true
			}
		}
		if !added {
			break
		}
	}
	res := runResult{Vehicles: sc.vehicles, Step: sc.step, Reconnect: sc.reconnect, BacklogPoints: backlog, TargetRate: rate}
	if d := time.Until(sc.reconnect); d > 0 {
		time.Sleep(d)
	}
	var published, dups, live atomic.Int64
	toMsgs := func(pts []busload.Point) []ports.RawMessage {
		msgs := make([]ports.RawMessage, len(pts))
		for i, p := range pts {
			msgs[i] = ports.RawMessage{TenantID: tenant, SourceID: source, Format: "point-json", Payload: p.Payload}
		}
		return msgs
	}
	send := func(pts []busload.Point) error {
		r, err := pub.Publish(ctx, toMsgs(pts), time.Now().UTC())
		published.Add(int64(r.Published))
		dups.Add(int64(r.Duplicates))
		return err
	}
	backlogDone := make(chan struct{})
	liveErr := make(chan error, 1)
	go func() { liveErr <- publishLive(f, sc, step, liveFor, backlogDone, send, &live) }()
	res.BacklogStart = time.Now().UTC()
	jobs := make(chan []busload.Point)
	var wg sync.WaitGroup
	var sendErr atomic.Value
	start := time.Now()
	var sent atomic.Int64
	for s := 0; s < senders; s++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for c := range jobs {
				if err := send(c); err != nil {
					sendErr.Store(err)
				}
			}
		}()
	}
	for _, c := range chunks {
		due := start.Add(time.Duration(float64(sent.Load()) / float64(rate) * float64(time.Second)))
		if d := time.Until(due); d > 0 {
			time.Sleep(d)
		}
		sent.Add(int64(len(c)))
		jobs <- c
	}
	close(jobs)
	wg.Wait()
	res.BacklogEnd = time.Now().UTC()
	close(backlogDone)
	if err := <-liveErr; err != nil {
		return err
	}
	if err, ok := sendErr.Load().(error); ok && err != nil {
		return err
	}
	res.LiveEnd = time.Now().UTC()
	res.LivePoints, res.Published, res.BrokerDuplicates = live.Load(), published.Load(), dups.Load()
	if span := res.BacklogEnd.Sub(res.BacklogStart).Seconds(); span > 0 {
		res.BacklogRate = float64(int(float64(backlog)/span*10)) / 10
	}
	raw, err := json.MarshalIndent(res, "", "  ")
	if err != nil {
		return err
	}
	fmt.Fprintln(stdout, string(raw))
	if out != "" {
		return os.WriteFile(out, append(raw, '\n'), 0o644)
	}
	return nil
}

// publishLive публикует текущие точки парка с момента восстановления связи:
// каждые 100 мс одной пачкой все точки, время измерения которых наступило.
// Заканчивает через liveFor после восстановления связи или, при нулевом
// liveFor, через 30 с после закрытия backlogDone.
func publishLive(f busload.Fleet, sc scenario, step busload.Step, liveFor time.Duration, backlogDone <-chan struct{}, send func([]busload.Point) error, count *atomic.Int64) error {
	horizon := sc.reconnect.Add(f.TripDuration)
	var pts []busload.Point
	for i := 0; i < sc.vehicles; i++ {
		pts = append(pts, f.Track(i, sc.reconnect, horizon, step, sc.seed)...)
	}
	sort.SliceStable(pts, func(a, b int) bool { return pts[a].EventTime.Before(pts[b].EventTime) })
	var stopAt time.Time
	if liveFor > 0 {
		stopAt = sc.reconnect.Add(liveFor)
	}
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	next := 0
	for range tick.C {
		now := time.Now()
		if stopAt.IsZero() {
			select {
			case <-backlogDone:
				stopAt = now.Add(30 * time.Second)
			default:
			}
		}
		if !stopAt.IsZero() && now.After(stopAt) {
			return nil
		}
		end := next
		for end < len(pts) && !pts[end].EventTime.After(now) {
			end++
		}
		if end > next {
			if err := send(pts[next:end]); err != nil {
				return err
			}
			count.Add(int64(end - next))
			next = end
		}
		if next == len(pts) {
			return nil
		}
	}
	return nil
}

// waitIdle ждёт, пока у потребителей обеих полос не будет необработанных и
// неподтверждённых сообщений в течение quiet, и печатает момент простоя.
func waitIdle(ctx context.Context, natsURL string, timeout, quiet time.Duration, stdout io.Writer) error {
	nc, js, err := connect(natsURL)
	if err != nil {
		return err
	}
	defer nc.Close()
	topo := bus.DefaultTopology()
	deadline := time.Now().Add(timeout)
	var idleSince time.Time
	for time.Now().Before(deadline) {
		busy := uint64(0)
		for _, lane := range bus.Lanes {
			c, err := js.Consumer(ctx, topo.RawStream, topo.ConsumerName(lane))
			if err != nil {
				return fmt.Errorf("consumer %s: %w", lane, err)
			}
			info, err := c.Info(ctx)
			if err != nil {
				return err
			}
			busy += info.NumPending + uint64(info.NumAckPending)
		}
		switch {
		case busy > 0:
			idleSince = time.Time{}
		case idleSince.IsZero():
			idleSince = time.Now()
		case time.Since(idleSince) >= quiet:
			fmt.Fprintf(stdout, "{\"idle_since\": %q}\n", idleSince.UTC().Format(time.RFC3339Nano))
			return nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return fmt.Errorf("consumers not idle after %v", timeout)
}

// resetStreams удаляет потоки конвейера (сырьё, мёртвые письма, события).
func resetStreams(ctx context.Context, natsURL string) error {
	nc, js, err := connect(natsURL)
	if err != nil {
		return err
	}
	defer nc.Close()
	topo := bus.DefaultTopology()
	for _, s := range []string{topo.RawStream, topo.DeadStream, topo.EventStream} {
		if err := js.DeleteStream(ctx, s); err != nil && !errors.Is(err, jetstream.ErrStreamNotFound) {
			return fmt.Errorf("delete stream %s: %w", s, err)
		}
	}
	return nil
}
