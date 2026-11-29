package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/ports"
)

// doIdem выполняет запрос как do с заголовком Idempotency-Key = idem.
func doIdem(t *testing.T, h http.Handler, method, target, key, idem, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.Header.Set(HeaderAPIKey, key)
	req.Header.Set("Content-Type", MediaJSON)
	if idem != "" {
		req.Header.Set(HeaderIdempotencyKey, idem)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// TestAssignmentValidation проверяет тело назначения ТС таблицей случаев:
// ровно одно из trip_id и block_id, дата, ТС, обязательная причина (400
// REASON_REQUIRED) и неизвестные поля.
func TestAssignmentValidation(t *testing.T) {
	eng := newFakeEngine()
	eng.addVerdict(domain.Verdict{TripID: "T1", TenantID: "t1", Revision: 1})
	h := newTestAPI(t, eng, nil)
	cases := []struct {
		name, body, code string
	}{
		{"both trip and block", `{"service_date":"2026-11-28","trip_id":"T1","block_id":"B1","vehicle_id":"BUS2","reason":"подмена"}`, CodeInvalidParameter},
		{"neither trip nor block", `{"service_date":"2026-11-28","vehicle_id":"BUS2","reason":"подмена"}`, CodeInvalidParameter},
		{"bad date", `{"service_date":"28.11.2026","trip_id":"T1","vehicle_id":"BUS2","reason":"подмена"}`, CodeInvalidParameter},
		{"no date", `{"trip_id":"T1","vehicle_id":"BUS2","reason":"подмена"}`, CodeInvalidParameter},
		{"blank reason", `{"service_date":"2026-11-28","trip_id":"T1","vehicle_id":"BUS2","reason":"  "}`, CodeReasonRequired},
		{"control char in reason", `{"service_date":"2026-11-28","trip_id":"T1","vehicle_id":"BUS2","reason":"a\u0007b"}`, CodeInvalidParameter},
		{"vehicle with star", `{"service_date":"2026-11-28","trip_id":"T1","vehicle_id":"BUS*","reason":"подмена"}`, CodeInvalidParameter},
		{"vehicle with spaces", `{"service_date":"2026-11-28","trip_id":"T1","vehicle_id":" BUS2","reason":"подмена"}`, CodeInvalidParameter},
		{"bad block", `{"service_date":"2026-11-28","block_id":"B 1","vehicle_id":"BUS2","reason":"подмена"}`, CodeInvalidParameter},
		{"unknown field", `{"service_date":"2026-11-28","trip_id":"T1","vehicle_id":"BUS2","reason":"подмена","by":"me"}`, CodeInvalidJSON},
	}
	for _, c := range cases {
		rec := do(t, h, http.MethodPost, "/api/v1/assignments", keyDispatcher, MediaJSON, c.body)
		if rec.Code != http.StatusBadRequest || decodeError(t, rec.Body.Bytes()).Code != c.code {
			t.Errorf("%s: %d %s", c.name, rec.Code, rec.Body)
		}
	}
	if n := len(eng.state5().assignments); n != 0 {
		t.Fatalf("invalid requests stored %d assignments", n)
	}
}

// TestAssignmentFlow проверяет назначение ТС (решение заказчика 4, stops-03,
// telemetry-17): подмена до окончания рейса пересчитывает рейс сразу
// (revised), после окончания - помечает рейс ожидающим пересчёта человеком
// (pending); источник - роль ключа или SUGGESTION для принятого
// предложения; неизвестные рейс, выход и предложение - 404; предложение
// другого ТС - 400; повтор с тем же Idempotency-Key - тот же ответ без
// второй записи, с другим телом - 422.
func TestAssignmentFlow(t *testing.T) {
	eng := newFakeEngine()
	eng.addVerdict(domain.Verdict{TripID: "T1", TenantID: "t1", Revision: 1})
	eng.addVerdict(domain.Verdict{TripID: "T2", TenantID: "t1", Revision: 4, Lifecycle: domain.LifecycleFinished})
	st := eng.state5()
	st.finished["T2"] = true
	st.suggestions = []domain.AssignmentSuggestion{
		{ID: "sug-1", TenantID: "t1", ServiceDate: "2026-11-28", TripID: "T1", VehicleID: "BUS1", DeviceID: "D1", Code: domain.ReasonAssignmentPending, Score: 1, Margin: 1},
		{ID: "sug-b", TenantID: "t2", ServiceDate: "2026-11-28", TripID: "X1", VehicleID: "BUS9", Code: domain.ReasonAssignmentPending},
	}
	h := newTestAPI(t, eng, nil)

	rec := do(t, h, http.MethodPost, "/api/v1/assignments", keyDispatcher, MediaJSON, `{"service_date":"2026-11-28","trip_id":"T1","vehicle_id":"BUS2","reason":"подмена ТС до выхода"}`)
	var ch ports.AssignmentChange
	if err := json.Unmarshal(rec.Body.Bytes(), &ch); err != nil || rec.Code != http.StatusCreated {
		t.Fatalf("assign before trip end: %d %s", rec.Code, rec.Body)
	}
	if ch.Assignment.Source != domain.AssignmentDispatcher || ch.Assignment.CreatedBy != "disp-1" || ch.Assignment.TenantID != "t1" || len(ch.Revised) != 1 || len(ch.Pending) != 0 {
		t.Fatalf("change = %+v", ch)
	}
	if !strings.Contains(rec.Body.String(), `"pending":[]`) {
		t.Errorf("pending must be an empty list: %s", rec.Body)
	}
	rec = do(t, h, http.MethodPost, "/api/v1/assignments", keyEngineer, MediaJSON, `{"service_date":"2026-11-28","trip_id":"T2","vehicle_id":"BUS3","reason":"подмена после рейса","effective_from":"2026-11-28T09:00:00+05:00"}`)
	if err := json.Unmarshal(rec.Body.Bytes(), &ch); err != nil || rec.Code != http.StatusCreated {
		t.Fatalf("assign after trip end: %d %s", rec.Code, rec.Body)
	}
	if ch.Assignment.Source != domain.AssignmentEngineer || len(ch.Pending) != 1 || ch.Pending[0] != "T2" || len(ch.Revised) != 0 || !ch.Assignment.EffectiveFrom.Equal(testNow.Add(-5*time.Hour)) {
		t.Fatalf("substitution after the trip must wait for a person: %+v", ch)
	}
	rec = do(t, h, http.MethodPost, "/api/v1/assignments", keyDispatcher, MediaJSON, `{"service_date":"2026-11-28","trip_id":"T1","vehicle_id":"BUS1","reason":"принято предложение по треку","suggestion_id":"sug-1"}`)
	if err := json.Unmarshal(rec.Body.Bytes(), &ch); err != nil || rec.Code != http.StatusCreated || ch.Assignment.Source != domain.AssignmentSuggested {
		t.Fatalf("accept suggestion: %d %s", rec.Code, rec.Body)
	}
	if rec := do(t, h, http.MethodPost, "/api/v1/assignments", keyDispatcher, MediaJSON, `{"service_date":"2026-11-28","block_id":"B1","vehicle_id":"BUS4","reason":"наряд выхода"}`); rec.Code != http.StatusCreated {
		t.Fatalf("block: %d %s", rec.Code, rec.Body)
	}
	errs := []struct {
		name, body, code string
		status           int
	}{
		{"unknown trip", `{"service_date":"2026-11-28","trip_id":"T9","vehicle_id":"BUS2","reason":"подмена"}`, CodeTripNotFound, 404},
		{"unknown block", `{"service_date":"2026-11-28","block_id":"B9","vehicle_id":"BUS2","reason":"подмена"}`, CodeBlockNotFound, 404},
		{"unknown suggestion", `{"service_date":"2026-11-28","trip_id":"T1","vehicle_id":"BUS1","reason":"принято","suggestion_id":"sug-9"}`, CodeSuggestionNotFound, 404},
		{"foreign suggestion", `{"service_date":"2026-11-28","trip_id":"X1","vehicle_id":"BUS9","reason":"принято","suggestion_id":"sug-b"}`, CodeSuggestionNotFound, 404},
		{"suggestion of another vehicle", `{"service_date":"2026-11-28","trip_id":"T1","vehicle_id":"BUS7","reason":"принято","suggestion_id":"sug-1"}`, CodeInvalidParameter, 400},
		{"suggestion of another date", `{"service_date":"2026-11-27","trip_id":"T1","vehicle_id":"BUS1","reason":"принято","suggestion_id":"sug-1"}`, CodeSuggestionNotFound, 404},
	}
	for _, c := range errs {
		rec := do(t, h, http.MethodPost, "/api/v1/assignments", keyDispatcher, MediaJSON, c.body)
		if rec.Code != c.status || decodeError(t, rec.Body.Bytes()).Code != c.code {
			t.Errorf("%s: %d %s", c.name, rec.Code, rec.Body)
		}
	}
	before := len(st.assignments)
	body := `{"service_date":"2026-11-28","trip_id":"T1","vehicle_id":"BUS5","reason":"подмена: поломка"}`
	first := doIdem(t, h, http.MethodPost, "/api/v1/assignments", keyDispatcher, "assign-0001", body)
	second := doIdem(t, h, http.MethodPost, "/api/v1/assignments", keyDispatcher, "assign-0001", body)
	if first.Code != http.StatusCreated || second.Code != http.StatusCreated || first.Body.String() != second.Body.String() || len(st.assignments) != before+1 {
		t.Fatalf("idempotent repeat: %d %d, stored %d new: %s / %s", first.Code, second.Code, len(st.assignments)-before, first.Body, second.Body)
	}
	if rec := doIdem(t, h, http.MethodPost, "/api/v1/assignments", keyDispatcher, "assign-0001", strings.Replace(body, "BUS5", "BUS6", 1)); rec.Code != http.StatusUnprocessableEntity || decodeError(t, rec.Body.Bytes()).Code != CodeIdempotencyReused {
		t.Fatalf("same key, other body: %d %s", rec.Code, rec.Body)
	}
	if rec := doIdem(t, h, http.MethodPost, "/api/v1/assignments", keyEngineer, "assign-0001", strings.Replace(body, "BUS5", "BUS6", 1)); rec.Code != http.StatusCreated {
		t.Fatalf("the same value of another key is another action: %d %s", rec.Code, rec.Body)
	}

	rec = do(t, h, http.MethodGet, "/api/v1/assignments?service_date=2026-11-28", keyManager, "", "")
	var list ports.AssignmentList
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || rec.Code != http.StatusOK || list.ServiceDate != "2026-11-28" || len(list.Items) != len(st.assignments) {
		t.Fatalf("list: %d %s", rec.Code, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), `"bindings":[]`) {
		t.Errorf("bindings must be an empty list: %s", rec.Body)
	}
	if rec := do(t, h, http.MethodGet, "/api/v1/assignments?service_date=2026-11-28", keyViewerB, "", ""); rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), `"t1"`) {
		t.Fatalf("tenant b sees tenant a: %s", rec.Body)
	}
	if rec := do(t, h, http.MethodGet, "/api/v1/assignments?service_date=yesterday", keyManager, "", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad date: %d", rec.Code)
	}
}

// TestBindingAndSuggestions проверяет привязку устройства инженером
// (telemetry-17, telemetry-18: роль основного или запасного устройства,
// интервал действия, причина) и предложения по совпадению трека: дата по
// умолчанию берётся из наряда, чужие предложения не отдаются; ядро без
// наряда - 409 NOT_SUPPORTED.
func TestBindingAndSuggestions(t *testing.T) {
	eng := newFakeEngine()
	eng.state5().suggestions = []domain.AssignmentSuggestion{
		{ID: "sug-1", TenantID: "t1", ServiceDate: "2026-11-28", TripID: "T1", VehicleID: "BUS1", Code: domain.ReasonSubstitutionSuspected, CurrentVehicleID: "BUS2", Score: 0.92, Margin: 0.4},
		{ID: "sug-2", TenantID: "t2", ServiceDate: "2026-11-28", TripID: "X1", VehicleID: "BUS9"},
	}
	h := newTestAPI(t, eng, nil)
	bad := []struct{ name, body, code string }{
		{"role", `{"device_id":"D9","vehicle_id":"BUS2","role":"backup","valid_from":"2026-11-28T00:00:00Z","reason":"перенос"}`, CodeInvalidParameter},
		{"no valid_from", `{"device_id":"D9","vehicle_id":"BUS2","role":"primary","reason":"перенос"}`, CodeInvalidParameter},
		{"valid_to before valid_from", `{"device_id":"D9","vehicle_id":"BUS2","role":"primary","valid_from":"2026-11-28T10:00:00Z","valid_to":"2026-11-28T09:00:00Z","reason":"перенос"}`, CodeInvalidParameter},
		{"no reason", `{"device_id":"D9","vehicle_id":"BUS2","role":"secondary","valid_from":"2026-11-28T00:00:00Z","reason":""}`, CodeReasonRequired},
		{"device pattern", `{"device_id":"D*","vehicle_id":"BUS2","role":"primary","valid_from":"2026-11-28T00:00:00Z","reason":"перенос"}`, CodeInvalidParameter},
	}
	for _, c := range bad {
		if rec := do(t, h, http.MethodPost, "/api/v1/assignments/bindings", keyEngineer, MediaJSON, c.body); rec.Code != http.StatusBadRequest || decodeError(t, rec.Body.Bytes()).Code != c.code {
			t.Errorf("%s: %d %s", c.name, rec.Code, rec.Body)
		}
	}
	rec := do(t, h, http.MethodPost, "/api/v1/assignments/bindings", keyEngineer, MediaJSON, `{"device_id":"D9","vehicle_id":"BUS2","role":"secondary","valid_from":"2026-11-28T05:00:00+05:00","valid_to":"2026-11-29T00:00:00Z","reason":"второй трекер на ТС"}`)
	var bc ports.BindingChange
	if err := json.Unmarshal(rec.Body.Bytes(), &bc); err != nil || rec.Code != http.StatusCreated {
		t.Fatalf("bind: %d %s", rec.Code, rec.Body)
	}
	if bc.Binding.Role != domain.DeviceSecondary || bc.Binding.TenantID != "t1" || bc.Binding.CreatedBy != "eng-1" || !bc.Binding.ValidFrom.Equal(testNow.Add(-9*time.Hour)) || bc.Binding.ValidFrom.Location().String() != "UTC" {
		t.Fatalf("binding = %+v", bc.Binding)
	}
	if !strings.Contains(rec.Body.String(), `"revised":[]`) {
		t.Errorf("revised must be an empty list: %s", rec.Body)
	}

	rec = do(t, h, http.MethodGet, "/api/v1/assignments/suggestions", keyDispatcher, "", "")
	var sl AssignmentSuggestionList
	if err := json.Unmarshal(rec.Body.Bytes(), &sl); err != nil || rec.Code != http.StatusOK || sl.ServiceDate != "2026-11-28" || len(sl.Items) != 1 || sl.Items[0].ID != "sug-1" {
		t.Fatalf("suggestions: %d %s", rec.Code, rec.Body)
	}
	if rec := do(t, h, http.MethodGet, "/api/v1/assignments/suggestions?service_date=2026-11-27", keyEngineer, "", ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"items":[]`) {
		t.Fatalf("other date: %d %s", rec.Code, rec.Body)
	}

	plain := newTestAPI(t, plainEngine{newFakeEngine()}, nil)
	for _, c := range []struct{ method, path, body string }{
		{http.MethodGet, "/api/v1/assignments", ""},
		{http.MethodPost, "/api/v1/assignments", `{"service_date":"2026-11-28","trip_id":"T1","vehicle_id":"BUS2","reason":"подмена"}`},
		{http.MethodPost, "/api/v1/assignments/bindings", `{"device_id":"D9","vehicle_id":"BUS2","role":"primary","valid_from":"2026-11-28T00:00:00Z","reason":"перенос"}`},
		{http.MethodGet, "/api/v1/assignments/suggestions", ""},
	} {
		if rec := do(t, plain, c.method, c.path, keyEngineer, MediaJSON, c.body); rec.Code != http.StatusConflict || decodeError(t, rec.Body.Bytes()).Code != CodeNotSupported {
			t.Errorf("%s %s without assigner: %d %s", c.method, c.path, rec.Code, rec.Body)
		}
	}
}
