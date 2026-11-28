package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"pgregory.net/rapid"

	"transitlab/internal/domain"
	"transitlab/internal/ports"
)

// sampleTrips возвращает пять рейсов с разными состояниями; T2 и T3
// начинаются одновременно.
func sampleTrips() []ports.TripSummary {
	at := func(m int) time.Time { return testNow.Add(time.Duration(m) * time.Minute) }
	return []ports.TripSummary{
		{TripID: "T5", TenantID: "t1", PlannedStart: at(40), Lifecycle: domain.LifecycleScheduled, Status: domain.StatusProvisional, Result: domain.TriUnknown},
		{TripID: "T3", TenantID: "t1", PlannedStart: at(10), Lifecycle: domain.LifecycleFinished, Status: domain.StatusFinal, Result: domain.TriFail, ReasonCodes: []string{domain.ReasonInsufficientEvidence}},
		{TripID: "T1", TenantID: "t1", PlannedStart: at(0), Lifecycle: domain.LifecycleFinished, Status: domain.StatusFinal, Result: domain.TriPass},
		{TripID: "T2", TenantID: "t1", PlannedStart: at(10), Lifecycle: domain.LifecycleInProgress, Status: domain.StatusProvisional, Result: domain.TriUnknown},
		{TripID: "T4", TenantID: "t1", PlannedStart: at(20), Lifecycle: domain.LifecycleFinished, Status: domain.StatusFinal, Result: domain.TriFail, ReasonCodes: []string{domain.ReasonOffRoute}},
	}
}

// listTrips читает все страницы списка рейсов с параметрами query.
func listTrips(t *testing.T, h http.Handler, query string) ([]string, int) {
	t.Helper()
	var ids []string
	pages := 0
	cursor := ""
	for {
		target := "/api/v1/trips?" + query
		if cursor != "" {
			target += "&cursor=" + url.QueryEscape(cursor)
		}
		rec := do(t, h, http.MethodGet, target, keyViewer, "", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d: %s", rec.Code, rec.Body)
		}
		var page TripPage
		if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
			t.Fatal(err)
		}
		pages++
		for _, it := range page.Items {
			ids = append(ids, it.TripID)
		}
		if page.NextCursor == "" {
			return ids, pages
		}
		if pages > 100 {
			t.Fatal("pagination does not terminate")
		}
		cursor = page.NextCursor
	}
}

// TestTripsPaginationAndFilters проверяет порядок (плановое начало,
// идентификатор), курсорную пагинацию и фильтры.
func TestTripsPaginationAndFilters(t *testing.T) {
	eng := newFakeEngine()
	eng.trips = sampleTrips()
	h := newTestAPI(t, eng, nil)
	cases := []struct {
		query     string
		wantIDs   []string
		wantPages int
	}{
		{"limit=2", []string{"T1", "T2", "T3", "T4", "T5"}, 3},
		{"limit=5", []string{"T1", "T2", "T3", "T4", "T5"}, 1},
		{"", []string{"T1", "T2", "T3", "T4", "T5"}, 1},
		{"lifecycle=FINISHED&limit=1", []string{"T1", "T3", "T4"}, 3},
		{"result=FAIL", []string{"T3", "T4"}, 1},
		{"lifecycle=IN_PROGRESS,SCHEDULED", []string{"T2", "T5"}, 1},
		{"lifecycle=FINISHED&result=PASS", []string{"T1"}, 1},
		{"status=PROVISIONAL", []string{"T2", "T5"}, 1},
		{"reason_code=INSUFFICIENT_EVIDENCE", []string{"T3"}, 1},
		{"result=PASS&result=UNKNOWN", []string{"T1", "T2", "T5"}, 1},
	}
	for _, c := range cases {
		t.Run(c.query, func(t *testing.T) {
			ids, pages := listTrips(t, h, c.query)
			if diff := cmp.Diff(c.wantIDs, ids); diff != "" {
				t.Fatalf("ids mismatch (-want +got):\n%s", diff)
			}
			if pages != c.wantPages {
				t.Fatalf("pages = %d, want %d", pages, c.wantPages)
			}
		})
	}
}

// TestTripsBadParameters проверяет 400 с кодом для некорректных параметров.
func TestTripsBadParameters(t *testing.T) {
	h := newTestAPI(t, newFakeEngine(), nil)
	cases := map[string]string{
		"lifecycle=DONE":       CodeInvalidParameter,
		"result=pass":          CodeInvalidParameter,
		"status=X":             CodeInvalidParameter,
		"reason_code=a%20b":    CodeInvalidParameter,
		"limit=0":              CodeInvalidParameter,
		"limit=abc":            CodeInvalidParameter,
		"cursor=not-base64!":   CodeInvalidCursor,
		"cursor=e30":           CodeInvalidCursor,
		"cursor=bm90LWpzb24K":  CodeInvalidCursor,
		"lifecycle=FINISHED,x": CodeInvalidParameter,
	}
	for query, code := range cases {
		t.Run(query, func(t *testing.T) {
			req := "/api/v1/trips?" + query
			rec := do(t, h, http.MethodGet, req, keyViewer, "", "")
			if rec.Code != http.StatusBadRequest || decodeError(t, rec.Body.Bytes()).Code != code {
				t.Fatalf("status = %d body = %s, want 400 %s", rec.Code, rec.Body, code)
			}
		})
	}
}

// TestTripsPaginationProperty проверяет свойство: обход всех страниц с
// любым размером страницы и фильтром выдаёт ровно отфильтрованные рейсы в
// порядке (плановое начало, идентификатор) без повторов и пропусков.
func TestTripsPaginationProperty(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		n := rapid.IntRange(0, 30).Draw(rt, "n")
		trips := make([]ports.TripSummary, n)
		lifecycles := []domain.Lifecycle{domain.LifecycleScheduled, domain.LifecycleInProgress, domain.LifecycleFinished}
		for i := range trips {
			trips[i] = ports.TripSummary{
				TripID:       fmt.Sprintf("T%02d", i),
				PlannedStart: testNow.Add(time.Duration(rapid.IntRange(0, 5).Draw(rt, "start")) * time.Minute),
				Lifecycle:    rapid.SampledFrom(lifecycles).Draw(rt, "lifecycle"),
			}
		}
		limit := rapid.IntRange(1, 7).Draw(rt, "limit")
		filter := rapid.SampledFrom([]string{"", "FINISHED", "IN_PROGRESS"}).Draw(rt, "filter")
		var f tripFilter
		if filter != "" {
			f.lifecycle = map[string]bool{filter: true}
		}
		var want []string
		for _, tr := range trips {
			if f.match(tr) {
				want = append(want, tr.TripID)
			}
		}
		var after *tripCursor
		var got []string
		var prev *ports.TripSummary
		for range n + 2 {
			page := paginateTrips(trips, f, after, limit)
			if len(page.Items) > limit {
				rt.Fatalf("page size %d > limit %d", len(page.Items), limit)
			}
			for i := range page.Items {
				it := page.Items[i]
				if prev != nil && compareTrips(*prev, it) >= 0 {
					rt.Fatalf("order violated: %s then %s", prev.TripID, it.TripID)
				}
				prev = &it
				got = append(got, it.TripID)
			}
			if page.NextCursor == "" {
				break
			}
			c, rerr := decodeTripCursor(page.NextCursor)
			if rerr != nil {
				rt.Fatalf("cursor: %v", rerr)
			}
			after = c
		}
		if len(got) != len(want) {
			rt.Fatalf("got %d trips, want %d", len(got), len(want))
		}
		seen := map[string]bool{}
		for _, id := range got {
			if seen[id] {
				rt.Fatalf("duplicate %s", id)
			}
			seen[id] = true
		}
		for _, id := range want {
			if !seen[id] {
				rt.Fatalf("missing %s", id)
			}
		}
	})
}

// TestTripView проверяет карточку рейса по последней ревизии (стр. 107),
// null для неизвестных моментов и 404 для неизвестного рейса.
func TestTripView(t *testing.T) {
	eng := newFakeEngine()
	watermark := testNow.Add(-time.Minute)
	last := testNow.Add(-2 * time.Minute)
	one := 1
	eng.addVerdict(domain.Verdict{TripID: "T1", TenantID: "t1", Revision: 1, Lifecycle: domain.LifecycleInProgress, Status: domain.StatusProvisional, Result: domain.TriUnknown, EvaluatedAt: testNow.Add(-time.Hour)})
	eng.addVerdict(domain.Verdict{
		TripID: "T1", TenantID: "t1", VehicleID: "BUS7", PatternID: "P1", Revision: 2, Supersedes: &one, ChangeReason: "late data",
		Lifecycle: domain.LifecycleFinished, Status: domain.StatusFinal, Result: domain.TriFail,
		ReasonCodes: []string{domain.ReasonInsufficientEvidence}, InputRevision: 42, InputWatermark: watermark,
		EvaluatedAt: testNow, Coverage: domain.Coverage{TotalPoints: 10, LastEventTime: last, LastReceivedAt: testNow},
	})
	eng.addVerdict(domain.Verdict{TripID: "T9", TenantID: "t1", Revision: 1, Lifecycle: domain.LifecycleScheduled})
	h := newTestAPI(t, eng, nil)

	rec := do(t, h, http.MethodGet, "/api/v1/trips/T1", keyViewer, "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	var view map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"trip_id": "T1", "vehicle_id": "BUS7", "lifecycle": "FINISHED", "status": "FINAL", "result": "FAIL", "revision": 2.0, "supersedes": 1.0,
		"evaluated_at": testNow.Format(time.RFC3339), "input_revision": 42.0, "input_watermark": watermark.Format(time.RFC3339),
		"last_event_time": last.Format(time.RFC3339), "last_received_at": testNow.Format(time.RFC3339),
	}
	for k, v := range want {
		if diff := cmp.Diff(v, view[k]); diff != "" {
			t.Errorf("%s mismatch (-want +got):\n%s", k, diff)
		}
	}
	if codes, _ := view["reason_codes"].([]any); len(codes) != 1 || codes[0] != domain.ReasonInsufficientEvidence {
		t.Errorf("reason_codes = %v", view["reason_codes"])
	}
	if _, ok := view["coverage"].(map[string]any); !ok {
		t.Errorf("coverage missing")
	}
	if v, _ := view["verdict"].(map[string]any); v == nil || v["revision"] != 2.0 {
		t.Errorf("verdict = %v", view["verdict"])
	}

	rec = do(t, h, http.MethodGet, "/api/v1/trips/T9", keyViewer, "", "")
	if !strings.Contains(rec.Body.String(), `"last_event_time":null`) || !strings.Contains(rec.Body.String(), `"reason_codes":[]`) {
		t.Fatalf("zero values must be null or empty: %s", rec.Body)
	}

	rec = do(t, h, http.MethodGet, "/api/v1/trips/T404", keyViewer, "", "")
	if rec.Code != http.StatusNotFound || decodeError(t, rec.Body.Bytes()).Code != CodeTripNotFound {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
}

// TestRevisions проверяет историю ревизий по возрастанию и 404.
func TestRevisions(t *testing.T) {
	eng := newFakeEngine()
	eng.addVerdict(domain.Verdict{TripID: "T1", TenantID: "t1", Revision: 2, Result: domain.TriFail})
	eng.addVerdict(domain.Verdict{TripID: "T1", TenantID: "t1", Revision: 1, Result: domain.TriPass})
	h := newTestAPI(t, eng, nil)
	rec := do(t, h, http.MethodGet, "/api/v1/trips/T1/revisions", keyViewer, "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	var list RevisionList
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if list.TripID != "T1" || len(list.Items) != 2 || list.Items[0].Revision != 1 || list.Items[1].Revision != 2 {
		t.Fatalf("list = %+v", list)
	}
	rec = do(t, h, http.MethodGet, "/api/v1/trips/T2/revisions", keyViewer, "", "")
	if rec.Code != http.StatusNotFound || decodeError(t, rec.Body.Bytes()).Code != CodeTripNotFound {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
}

// TestVehiclesTenantScope проверяет, что список и live-положение отдают
// только ТС арендатора ключа.
func TestVehiclesTenantScope(t *testing.T) {
	eng := newFakeEngine()
	eng.setPosition(ports.LivePosition{TenantID: "t1", DeviceID: "D2", Version: 3})
	eng.setPosition(ports.LivePosition{TenantID: "t1", DeviceID: "D1", Version: 5})
	eng.setPosition(ports.LivePosition{TenantID: "t2", DeviceID: "D9", Version: 1})
	h := newTestAPI(t, eng, nil)
	rec := do(t, h, http.MethodGet, "/api/v1/vehicles", keyViewer, "", "")
	var list VehicleList
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, p := range list.Items {
		ids = append(ids, p.DeviceID)
	}
	if diff := cmp.Diff([]string{"D1", "D2"}, ids); diff != "" || !list.ServerTime.Equal(testNow) {
		t.Fatalf("vehicles mismatch (-want +got):\n%s server_time=%v", diff, list.ServerTime)
	}
	if rec := do(t, h, http.MethodGet, "/api/v1/vehicles/D1/live", keyViewer, "", ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"version":5`) {
		t.Fatalf("live = %d %s", rec.Code, rec.Body)
	}
	rec = do(t, h, http.MethodGet, "/api/v1/vehicles/D9/live", keyViewer, "", "")
	if rec.Code != http.StatusNotFound || decodeError(t, rec.Body.Bytes()).Code != CodeVehicleNotFound {
		t.Fatalf("foreign live = %d %s", rec.Code, rec.Body)
	}
	if rec := do(t, h, http.MethodGet, "/api/v1/vehicles/D9/live", keyViewerB, "", ""); rec.Code != http.StatusOK {
		t.Fatalf("own live for t2 = %d %s", rec.Code, rec.Body)
	}
}

// TestAdvance проверяет момент по умолчанию, явный момент и запрет момента
// в будущем.
func TestAdvance(t *testing.T) {
	eng := newFakeEngine()
	h := newTestAPI(t, eng, nil)
	past := testNow.Add(-time.Hour)
	cases := []struct {
		body       string
		wantStatus int
		wantAsOf   time.Time
	}{
		{"", http.StatusOK, testNow},
		{`{"as_of":"` + past.Format(time.RFC3339) + `"}`, http.StatusOK, past},
		{`{"as_of":"` + testNow.Add(time.Minute).Format(time.RFC3339) + `"}`, http.StatusBadRequest, time.Time{}},
		{`{"as_of":"yesterday"}`, http.StatusBadRequest, time.Time{}},
		{`{"extra":1}`, http.StatusBadRequest, time.Time{}},
	}
	for _, c := range cases {
		eng.advanced = nil
		rec := do(t, h, http.MethodPost, "/api/v1/lifecycle/advance", keyDispatcher, MediaJSON, c.body)
		if rec.Code != c.wantStatus {
			t.Fatalf("%s: status = %d: %s", c.body, rec.Code, rec.Body)
		}
		if c.wantStatus != http.StatusOK {
			decodeError(t, rec.Body.Bytes())
			continue
		}
		if len(eng.advanced) != 1 || !eng.advanced[0].Equal(c.wantAsOf) {
			t.Fatalf("%s: advanced = %v", c.body, eng.advanced)
		}
		if !strings.Contains(rec.Body.String(), `"revised":[]`) {
			t.Fatalf("%s: body = %s", c.body, rec.Body)
		}
	}
}

// TestAdvanceNotSupported проверяет ответ на шаг по времени ядра, которое
// его не выполняет в своём режиме (режим брокера): 409 NOT_SUPPORTED, а не
// 500 INTERNAL, и без записи ошибки в журнал.
func TestAdvanceNotSupported(t *testing.T) {
	eng := newFakeEngine()
	eng.advanceErr = fmt.Errorf("%w: bus mode", ports.ErrNotSupported)
	var logs bytes.Buffer
	h := newTestAPI(t, eng, func(o *Options) { o.Logger = slog.New(slog.NewTextHandler(&logs, nil)) })
	rec := do(t, h, http.MethodPost, "/api/v1/lifecycle/advance", keyDispatcher, MediaJSON, "")
	if rec.Code != http.StatusConflict || decodeError(t, rec.Body.Bytes()).Code != CodeNotSupported {
		t.Fatalf("status %d body %s, want 409 NOT_SUPPORTED", rec.Code, rec.Body)
	}
	if strings.Contains(logs.String(), "level=ERROR") {
		t.Fatalf("expected refusal logged as an error: %s", logs.String())
	}
}
