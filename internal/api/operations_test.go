package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/ports"
)

// TestDecisionFlow проверяет ручное решение через API: проверку тела,
// новую ревизию с Manual и AutoResult, исполнителя (имя ключа и роль),
// отмену и ответы для рейса другого арендатора и рейса без решения.
func TestDecisionFlow(t *testing.T) {
	eng := newFakeEngine()
	eng.addVerdict(domain.Verdict{TripID: "R/1", TenantID: "t1", Revision: 1, Result: domain.TriFail, ReasonCodes: []string{"OFF_ROUTE"}})
	eng.addVerdict(domain.Verdict{TripID: "B1", TenantID: "t2", Revision: 1, Result: domain.TriFail})
	h := newTestAPI(t, eng, nil)
	bad := []struct {
		name, body, code string
		status           int
	}{
		{"empty", ``, CodeInvalidJSON, 400},
		{"unknown field", `{"result":"PASS","reason":"x","by":"me"}`, CodeInvalidJSON, 400},
		{"unknown result", `{"result":"UNKNOWN","reason":"x"}`, CodeInvalidParameter, 400},
		{"blank reason", `{"result":"PASS","reason":"   "}`, CodeInvalidParameter, 400},
		{"trailing data", `{"result":"PASS","reason":"x"} {}`, CodeInvalidJSON, 400},
	}
	for _, c := range bad {
		rec := do(t, h, http.MethodPost, "/api/v1/trips/R%2F1/decision", keyDispatcher, MediaJSON, c.body)
		if rec.Code != c.status || decodeError(t, rec.Body.Bytes()).Code != c.code {
			t.Errorf("%s: %d %s", c.name, rec.Code, rec.Body)
		}
	}
	rec := do(t, h, http.MethodPost, "/api/v1/trips/R%2F1/decision", keyDispatcher, MediaJSON, `{"result":"PASS","reason":"авария на маршруте, объезд согласован"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("decide: %d %s", rec.Code, rec.Body)
	}
	var view TripView
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if view.Result != domain.TriPass || view.Revision != 2 || view.Verdict.Manual == nil || view.Verdict.AutoResult != domain.TriFail || view.Verdict.Manual.DecidedBy != "disp-1" {
		t.Fatalf("view = %+v manual %+v", view, view.Verdict.Manual)
	}
	if got := eng.actors[len(eng.actors)-1]; got != (ports.Actor{ID: "disp-1", Role: "dispatcher"}) {
		t.Fatalf("actor = %+v", got)
	}
	if rec := do(t, h, http.MethodPost, "/api/v1/trips/B1/decision", keyDispatcher, MediaJSON, `{"result":"PASS","reason":"x"}`); rec.Code != 404 || decodeError(t, rec.Body.Bytes()).Code != CodeTripNotFound {
		t.Fatalf("foreign trip: %d %s", rec.Code, rec.Body)
	}
	rec = do(t, h, http.MethodDelete, "/api/v1/trips/R%2F1/decision", keyDispatcher, "", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"result":"FAIL"`) || strings.Contains(rec.Body.String(), `"manual"`) {
		t.Fatalf("revoke: %d %s", rec.Code, rec.Body)
	}
	if rec := do(t, h, http.MethodDelete, "/api/v1/trips/R%2F1/decision", keyDispatcher, "", ""); rec.Code != 404 || decodeError(t, rec.Body.Bytes()).Code != CodeDecisionNotFound {
		t.Fatalf("second revoke: %d %s", rec.Code, rec.Body)
	}
	eng.opErr = ports.ErrNotEvaluated
	if rec := do(t, h, http.MethodPost, "/api/v1/trips/R%2F1/decision", keyDispatcher, MediaJSON, `{"result":"FAIL","reason":"x"}`); rec.Code != 409 || decodeError(t, rec.Body.Bytes()).Code != CodeTripNotEvaluated {
		t.Fatalf("not evaluated: %d %s", rec.Code, rec.Body)
	}
	eng.opErr = fmt.Errorf("%w: reason must be printable", ports.ErrInvalid)
	rec = do(t, h, http.MethodPost, "/api/v1/trips/R%2F1/decision", keyDispatcher, MediaJSON, `{"result":"FAIL","reason":"x"}`)
	if rec.Code != 400 || decodeError(t, rec.Body.Bytes()).Message != "reason must be printable" {
		t.Fatalf("invalid: %d %s", rec.Code, rec.Body)
	}
}

// TestRecomputeEndpoints проверяет пересчёт рейса и интервала инженером:
// ответ с карточкой, проверку интервала и рейс другого арендатора.
func TestRecomputeEndpoints(t *testing.T) {
	eng := newFakeEngine()
	eng.addVerdict(domain.Verdict{TripID: "T1", TenantID: "t1", Revision: 3, Result: domain.TriPass})
	eng.addVerdict(domain.Verdict{TripID: "B1", TenantID: "t2", Revision: 1})
	eng.trips = []ports.TripSummary{{TripID: "T1", TenantID: "t1"}, {TripID: "B1", TenantID: "t2"}}
	h := newTestAPI(t, eng, nil)
	rec := do(t, h, http.MethodPost, "/api/v1/trips/T1/recompute", keyEngineer, "", "")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"revised":false`) || !strings.Contains(rec.Body.String(), `"revision":3`) {
		t.Fatalf("trip: %d %s", rec.Code, rec.Body)
	}
	if rec := do(t, h, http.MethodPost, "/api/v1/trips/B1/recompute", keyEngineer, "", ""); rec.Code != 404 {
		t.Fatalf("foreign: %d %s", rec.Code, rec.Body)
	}
	rec = do(t, h, http.MethodPost, "/api/v1/recompute", keyEngineer, MediaJSON, `{"from":"2026-11-27T00:00:00+05:00","to":"2026-11-28T00:00:00+05:00"}`)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"trips":["T1"]`) || !strings.Contains(rec.Body.String(), `"from":"2026-11-26T19:00:00Z"`) {
		t.Fatalf("range: %d %s", rec.Code, rec.Body)
	}
	for _, body := range []string{`{"from":"2026-11-28T00:00:00Z","to":"2026-11-27T00:00:00Z"}`, `{"from":"x"}`, ``} {
		if rec := do(t, h, http.MethodPost, "/api/v1/recompute", keyEngineer, MediaJSON, body); rec.Code != 400 {
			t.Errorf("body %q: %d %s", body, rec.Code, rec.Body)
		}
	}
}

// TestSummaryEndpoint проверяет сводку: дата передаётся ядру, неверная дата
// - 400, сводка только по арендатору ключа.
func TestSummaryEndpoint(t *testing.T) {
	eng := newFakeEngine()
	eng.trips = []ports.TripSummary{{TripID: "T1", TenantID: "t1"}, {TripID: "T2", TenantID: "t1"}, {TripID: "B1", TenantID: "t2"}}
	h := newTestAPI(t, eng, nil)
	rec := do(t, h, http.MethodGet, "/api/v1/summary?date=2026-11-28", keyManager, "", "")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"trips":2`) || !strings.Contains(rec.Body.String(), `"routes":[]`) {
		t.Fatalf("summary: %d %s", rec.Code, rec.Body)
	}
	if rec := do(t, h, http.MethodGet, "/api/v1/summary?date=28.11.2026", keyManager, "", ""); rec.Code != 400 {
		t.Fatalf("bad date: %d", rec.Code)
	}
	if rec := do(t, h, http.MethodGet, "/api/v1/summary", keyViewerB, "", ""); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"trips":1`) {
		t.Fatalf("tenant b: %d %s", rec.Code, rec.Body)
	}
	if eng.dates[0] != "2026-11-28" || eng.dates[1] != "" {
		t.Fatalf("dates = %v", eng.dates)
	}
}

// TestZoneEndpoints проверяет зоны помех: создание с автором ключа, список
// только своего арендатора с предложениями, снятие и ответы 400 и 404.
func TestZoneEndpoints(t *testing.T) {
	eng := newFakeEngine()
	eng.suggestions = []ports.ZoneSuggestion{
		{Zone: domain.InterferenceZone{TenantID: "t1", Reason: domain.ReasonGNSSGroupSpoof}, Devices: []string{"D1", "D2", "D3"}, Points: 9},
		{Zone: domain.InterferenceZone{TenantID: "t2", Reason: domain.ReasonGNSSGroupSpoof}, Devices: []string{"X"}, Points: 3},
	}
	h := newTestAPI(t, eng, nil)
	body := `{"center":{"lat":61.0,"lon":69.0},"radius_m":800,"from":"2026-11-28T03:00:00Z","to":"2026-11-28T05:00:00Z","reason":"глушение у аэропорта"}`
	rec := do(t, h, http.MethodPost, "/api/v1/zones", keyDispatcher, MediaJSON, body)
	if rec.Code != 201 || !strings.Contains(rec.Body.String(), `"created_by":"disp-1"`) || !strings.Contains(rec.Body.String(), `"tenant_id":"t1"`) {
		t.Fatalf("add: %d %s", rec.Code, rec.Body)
	}
	if rec := do(t, h, http.MethodPost, "/api/v1/zones", keyDispatchB, MediaJSON, body); rec.Code != 201 {
		t.Fatalf("add b: %d", rec.Code)
	}
	rec = do(t, h, http.MethodGet, "/api/v1/zones", keyDispatcher, "", "")
	var list ZoneList
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || len(list.Items) != 1 || len(list.Suggestions) != 1 || list.Suggestions[0].Points != 9 {
		t.Fatalf("list: %v %s", err, rec.Body)
	}
	if rec := do(t, h, http.MethodDelete, "/api/v1/zones/"+list.Items[0].ID, keyDispatchB, "", ""); rec.Code != 404 || decodeError(t, rec.Body.Bytes()).Code != CodeZoneNotFound {
		t.Fatalf("foreign remove: %d %s", rec.Code, rec.Body)
	}
	if rec := do(t, h, http.MethodDelete, "/api/v1/zones/"+list.Items[0].ID, keyDispatcher, "", ""); rec.Code != 200 {
		t.Fatalf("remove: %d %s", rec.Code, rec.Body)
	}
	if rec := do(t, h, http.MethodDelete, "/api/v1/zones/bad%20id", keyDispatcher, "", ""); rec.Code != 400 {
		t.Fatalf("bad id: %d", rec.Code)
	}
	eng.opErr = fmt.Errorf("%w: zone radius must be 10-100000 m", ports.ErrInvalid)
	if rec := do(t, h, http.MethodPost, "/api/v1/zones", keyDispatcher, MediaJSON, body); rec.Code != 400 || decodeError(t, rec.Body.Bytes()).Code != CodeInvalidParameter {
		t.Fatalf("invalid: %d %s", rec.Code, rec.Body)
	}
}

// TestAuditEndpoint проверяет журнал аудита: только записи арендатора
// ключа, фильтр по действию, страницы по курсору и отказ курсору с другим
// фильтром.
func TestAuditEndpoint(t *testing.T) {
	eng := newFakeEngine()
	base := time.Date(2026, 11, 28, 6, 0, 0, 0, time.UTC)
	for i := 0; i < 5; i++ {
		action := ports.AuditDecisionSet
		if i%2 == 1 {
			action = ports.AuditZoneAdd
		}
		eng.audit = append(eng.audit, ports.AuditRecord{Seq: int64(i + 1), TenantID: "t1", At: base.Add(time.Duration(i) * time.Minute), Actor: "disp-1", Role: "dispatcher", Action: action})
	}
	eng.audit = append(eng.audit, ports.AuditRecord{Seq: 6, TenantID: "t2", At: base, Actor: "x", Action: ports.AuditDecisionSet})
	h := newTestAPI(t, eng, nil)
	rec := do(t, h, http.MethodGet, "/api/v1/audit?limit=2", keyEngineer, "", "")
	var page AuditPage
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil || rec.Code != 200 || len(page.Items) != 2 || page.NextCursor == "" {
		t.Fatalf("page 1: %d %s", rec.Code, rec.Body)
	}
	seen := 2
	for page.NextCursor != "" {
		rec = do(t, h, http.MethodGet, "/api/v1/audit?limit=2&cursor="+page.NextCursor, keyEngineer, "", "")
		page = AuditPage{}
		if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil || rec.Code != 200 {
			t.Fatalf("next page: %d %s", rec.Code, rec.Body)
		}
		seen += len(page.Items)
	}
	if seen != 5 {
		t.Fatalf("seen %d records, want 5 of tenant t1", seen)
	}
	rec = do(t, h, http.MethodGet, "/api/v1/audit?action=zone.add", keyDispatcher, "", "")
	if rec.Code != 200 || strings.Count(rec.Body.String(), `"action":"zone.add"`) != 2 || strings.Contains(rec.Body.String(), "decision.set") {
		t.Fatalf("filter: %s", rec.Body)
	}
	first := do(t, h, http.MethodGet, "/api/v1/audit?limit=1", keyEngineer, "", "")
	var p1 AuditPage
	_ = json.Unmarshal(first.Body.Bytes(), &p1)
	if rec := do(t, h, http.MethodGet, "/api/v1/audit?action=zone.add&cursor="+p1.NextCursor, keyEngineer, "", ""); rec.Code != 400 || decodeError(t, rec.Body.Bytes()).Code != CodeInvalidCursor {
		t.Fatalf("cursor with another filter: %d %s", rec.Code, rec.Body)
	}
	for _, q := range []string{"action=nope", "from=yesterday", "limit=0"} {
		if rec := do(t, h, http.MethodGet, "/api/v1/audit?"+q, keyEngineer, "", ""); rec.Code != 400 {
			t.Errorf("%s: %d", q, rec.Code)
		}
	}
}

// TestIngestBeaconAndReloadAudit проверяет формат записей приёма (поле
// beacon_id или параметр format) и запись аудита о загрузке истории
// инженером; приём ключом источника в аудит не пишется.
func TestIngestBeaconAndReloadAudit(t *testing.T) {
	eng := newFakeEngine()
	h := newTestAPI(t, eng, nil)
	body := `[{"device_id":"D1","beacon_id":"B-7","event_time":"2026-11-28T05:00:00Z"},{"vehicle_id":"D1","timestamp":"2026-11-28T05:00:01Z","latitude":61,"longitude":69}]`
	if rec := do(t, h, http.MethodPost, "/api/v1/telemetry?source_id=hist", keyEngineer, MediaJSON, body); rec.Code != http.StatusAccepted {
		t.Fatalf("engineer: %d %s", rec.Code, rec.Body)
	}
	got := eng.ingested[0]
	if got[0].Format != FormatBeaconJSON || got[1].Format != FormatPointJSON || got[0].SourceID != "hist" {
		t.Fatalf("formats = %s %s", got[0].Format, got[1].Format)
	}
	if len(eng.audit) != 1 || eng.audit[0].Action != ports.AuditHistoryReload || eng.audit[0].Actor != "eng-1" || eng.audit[0].SourceID != "hist" || !strings.Contains(eng.audit[0].Detail, "records=2") {
		t.Fatalf("audit = %+v", eng.audit)
	}
	if rec := do(t, h, http.MethodPost, "/api/v1/telemetry?format=beacon-json", keyIngestSrc, MediaNDJSON, `{"device_id":"D1","beacon_id":"B-7","event_time":"2026-11-28T05:00:00Z"}`); rec.Code != http.StatusAccepted {
		t.Fatalf("ingest key: %d %s", rec.Code, rec.Body)
	}
	if eng.ingested[1][0].Format != FormatBeaconJSON || len(eng.audit) != 1 {
		t.Fatalf("format %s, audit %d", eng.ingested[1][0].Format, len(eng.audit))
	}
	for _, q := range []string{"?format=xml", "?format=beacon-json&x=1"} {
		rec := do(t, h, http.MethodPost, "/api/v1/telemetry"+q, keyIngestSrc, MediaCSV, "DeviceCode,Longitude,Latitude,Speed,Course,DeviceTime\nD1,1,2,3,4,5\n")
		if rec.Code != 400 {
			t.Errorf("%s: %d", q, rec.Code)
		}
	}
}
