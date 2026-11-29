package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"pgregory.net/rapid"

	"transitlab/internal/domain"
	"transitlab/internal/ports"
)

// alertIDs возвращает идентификаторы оповещений страницы.
func alertIDs(items []ports.Alert) []string {
	out := make([]string, len(items))
	for i, a := range items {
		out[i] = a.ID
	}
	return out
}

// TestAlertsEndpoint проверяет оповещения (product-07, product-08,
// решение заказчика 3): диспетчер видит только оповещения диспетчера
// (рейс не начат через 5 минут, нужно повторное решение), запрос чужого
// адресата - 403; инженер по умолчанию видит свои (смещение часов) и по
// параметру - диспетчера; фильтры состояния, кода и рейса; чужой
// арендатор не виден; неверные параметры - 400; ядро без оповещений - 409.
func TestAlertsEndpoint(t *testing.T) {
	eng := newFakeEngine()
	noShow := alertAt("trip-not-started/T1", ports.AlertTripNotStarted, ports.AudienceDispatcher, 5)
	noShow.TripID, noShow.Note = "T1", "Рейс не начат: нет данных от ТС с 09:00"
	needs := alertAt("needs-decision/T2", ports.AlertNeedsDecision, ports.AudienceDispatcher, 7)
	needs.TripID = "T2"
	clock := alertAt("clock/D1", string(domain.FlagClockSkew), ports.AudienceEngineer, 9)
	foreign := alertAt("trip-not-started/X1", ports.AlertTripNotStarted, ports.AudienceDispatcher, 8)
	foreign.TenantID = "t2"
	eng.state5().alerts = []ports.Alert{noShow, needs, clock, foreign}
	h := newTestAPI(t, eng, nil)

	page := func(path, key string) AlertPage {
		t.Helper()
		rec := do(t, h, http.MethodGet, path, key, "", "")
		var p AlertPage
		if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil || rec.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", path, rec.Code, rec.Body)
		}
		return p
	}
	if got := alertIDs(page("/api/v1/alerts", keyDispatcher).Items); !slices.Equal(got, []string{needs.ID, noShow.ID}) {
		t.Fatalf("dispatcher alerts = %v", got)
	}
	if got := alertIDs(page("/api/v1/alerts?trip_id=T1&code=TRIP_NOT_STARTED&state=NEW", keyDispatcher).Items); !slices.Equal(got, []string{noShow.ID}) {
		t.Fatalf("filtered = %v", got)
	}
	if got := alertIDs(page("/api/v1/alerts", keyEngineer).Items); !slices.Equal(got, []string{clock.ID}) {
		t.Fatalf("engineer alerts = %v", got)
	}
	if got := alertIDs(page("/api/v1/alerts?audience=dispatcher", keyEngineer).Items); !slices.Equal(got, []string{needs.ID, noShow.ID}) {
		t.Fatalf("engineer reading dispatcher alerts = %v", got)
	}
	if rec := do(t, h, http.MethodGet, "/api/v1/alerts?audience=engineer", keyDispatcher, "", ""); rec.Code != http.StatusForbidden || decodeError(t, rec.Body.Bytes()).Code != CodeForbidden {
		t.Fatalf("dispatcher asking for engineer alerts: %d %s", rec.Code, rec.Body)
	}
	if len(eng.audit) != 1 || eng.audit[0].Action != ports.AuditAccessDenied {
		t.Fatalf("refused audience must be audited: %+v", eng.audit)
	}
	for _, q := range []string{"state=OPEN", "audience=all", "code=bad%20code", "limit=0", "cursor=not!base64"} {
		if rec := do(t, h, http.MethodGet, "/api/v1/alerts?"+q, keyDispatcher, "", ""); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", q, rec.Code, rec.Body)
		}
	}
	if rec := do(t, newTestAPI(t, plainEngine{newFakeEngine()}, nil), http.MethodGet, "/api/v1/alerts", keyDispatcher, "", ""); rec.Code != http.StatusConflict {
		t.Fatalf("without alert source: %d", rec.Code)
	}
}

// TestAlertAck проверяет подтверждение оповещения (product-08): NEW -> ACK
// с именем ключа и временем, повтор возвращает то же состояние, чужое и
// неизвестное оповещение - 404 ALERT_NOT_FOUND, идентификатор со «/»
// передаётся экранированным.
func TestAlertAck(t *testing.T) {
	eng := newFakeEngine()
	a := alertAt("trip-not-started/T1", ports.AlertTripNotStarted, ports.AudienceDispatcher, 5)
	b := alertAt("trip-not-started/X1", ports.AlertTripNotStarted, ports.AudienceDispatcher, 5)
	b.TenantID = "t2"
	eng.state5().alerts = []ports.Alert{a, b}
	h := newTestAPI(t, eng, nil)
	rec := do(t, h, http.MethodPost, "/api/v1/alerts/trip-not-started%2FT1/ack", keyDispatcher, "", "")
	var got ports.Alert
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK || got.State != ports.AlertAcked || got.AckedBy != "disp-1" || got.AckedAt.IsZero() {
		t.Fatalf("ack: %d %s", rec.Code, rec.Body)
	}
	again := do(t, h, http.MethodPost, "/api/v1/alerts/trip-not-started%2FT1/ack", keyEngineer, "", "")
	if err := json.Unmarshal(again.Body.Bytes(), &got); err != nil || again.Code != http.StatusOK || got.AckedBy != "disp-1" {
		t.Fatalf("repeated ack must keep the first person: %d %s", again.Code, again.Body)
	}
	for _, path := range []string{"/api/v1/alerts/trip-not-started%2FX1/ack", "/api/v1/alerts/none/ack"} {
		if rec := do(t, h, http.MethodPost, path, keyDispatcher, "", ""); rec.Code != http.StatusNotFound || decodeError(t, rec.Body.Bytes()).Code != CodeAlertNotFound {
			t.Errorf("%s: %d %s", path, rec.Code, rec.Body)
		}
	}
	if rec := do(t, h, http.MethodPost, "/api/v1/alerts/"+strings.Repeat("a", 300)+"/ack", keyDispatcher, "", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("long id: %d", rec.Code)
	}
}

// TestAlertAckRespectsAudience проверяет правило адресата при
// подтверждении (product-08, находка R5-07): диспетчер, которому чтение
// оповещений инженера закрыто, не может и подтвердить оповещение инженера
// по предсказуемому идентификатору - 403 FORBIDDEN без содержания
// оповещения, запись access.denied, оповещение остаётся NEW; инженер
// подтверждает его; оповещение диспетчера диспетчер подтверждает как раньше.
func TestAlertAckRespectsAudience(t *testing.T) {
	eng := newFakeEngine()
	plan := alertAt("PLAN_MISSING:2026-11-25", domain.ReasonPlanMissing, ports.AudienceEngineer, 3)
	plan.Note, plan.ServiceDate = "Пришли точки ГЛОНАСС/GPS за дату 2026-11-25", "2026-11-25"
	own := alertAt("TRIP_NOT_STARTED:T1", ports.AlertTripNotStarted, ports.AudienceDispatcher, 4)
	eng.state5().alerts = []ports.Alert{plan, own}
	h := newTestAPI(t, eng, nil)
	rec := do(t, h, http.MethodPost, "/api/v1/alerts/PLAN_MISSING:2026-11-25/ack", keyDispatcher, "", "")
	if rec.Code != http.StatusForbidden || decodeError(t, rec.Body.Bytes()).Code != CodeForbidden || strings.Contains(rec.Body.String(), "2026-11-25") {
		t.Fatalf("dispatcher ACK of an engineer alert: %d %s", rec.Code, rec.Body)
	}
	if st := eng.state5().alerts[0]; st.State != ports.AlertNew || st.AckedBy != "" {
		t.Fatalf("engineer alert changed by the dispatcher: %+v", st)
	}
	if len(eng.audit) != 1 || eng.audit[0].Action != ports.AuditAccessDenied || eng.audit[0].Actor != "disp-1" {
		t.Fatalf("refused ACK must be audited: %+v", eng.audit)
	}
	var got ports.Alert
	rec = do(t, h, http.MethodPost, "/api/v1/alerts/PLAN_MISSING:2026-11-25/ack", keyEngineer, "", "")
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK || got.State != ports.AlertAcked || got.AckedBy != "eng-1" {
		t.Fatalf("engineer ACK: %d %s", rec.Code, rec.Body)
	}
	rec = do(t, h, http.MethodPost, "/api/v1/alerts/TRIP_NOT_STARTED:T1/ack", keyDispatcher, "", "")
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK || got.State != ports.AlertAcked {
		t.Fatalf("dispatcher ACK of a dispatcher alert: %d %s", rec.Code, rec.Body)
	}
}

// TestAlertPagesProperty проверяет курсор оповещений свойством: при любом
// наборе оповещений (в том числе с одинаковым моментом срабатывания) и
// любом размере страницы страницы по курсору выдают каждое оповещение
// адресата ровно один раз в порядке убывания момента, затем по
// идентификатору; курсор с другим фильтром отклоняется.
func TestAlertPagesProperty(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		eng := newFakeEngine()
		n := rapid.IntRange(0, 40).Draw(rt, "n")
		var want []ports.Alert
		for i := range n {
			a := alertAt(fmt.Sprintf("a-%03d", i), ports.AlertTripNotStarted, ports.AudienceDispatcher, rapid.IntRange(0, 5).Draw(rt, "minute"))
			eng.state5().alerts = append(eng.state5().alerts, a)
			want = append(want, a)
		}
		slices.SortFunc(want, compareAlerts)
		limit := rapid.IntRange(1, 7).Draw(rt, "limit")
		h := newTestAPI(t, eng, nil)
		var got []string
		cursor := ""
		for range n + 2 {
			rec := do(t, h, http.MethodGet, fmt.Sprintf("/api/v1/alerts?limit=%d&cursor=%s", limit, cursor), keyDispatcher, "", "")
			var p AlertPage
			if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil || rec.Code != http.StatusOK || len(p.Items) > limit {
				rt.Fatalf("page: %d %s", rec.Code, rec.Body)
			}
			got = append(got, alertIDs(p.Items)...)
			if p.NextCursor == "" {
				break
			}
			if rec := do(t, h, http.MethodGet, "/api/v1/alerts?state=NEW&cursor="+p.NextCursor, keyDispatcher, "", ""); rec.Code != http.StatusBadRequest {
				rt.Fatalf("cursor with another filter: %d", rec.Code)
			}
			cursor = p.NextCursor
		}
		if !slices.Equal(got, alertIDs(want)) {
			rt.Fatalf("pages %v, want %v", got, alertIDs(want))
		}
	})
}

// TestReEvaluationEndpoint проверяет переоценку окончательных вердиктов
// инженером (stream-05, бэклог 1): без dry_run - пробный прогон, явный
// false - запись; даты не длиннее 31 суток и заданы вместе, рейсы без
// повторов, обязательная причина; повтор с тем же Idempotency-Key - тот же
// отчёт без второго вызова ядра; ядро без переоценки - 409.
func TestReEvaluationEndpoint(t *testing.T) {
	eng := newFakeEngine()
	h := newTestAPI(t, eng, nil)
	rec := do(t, h, http.MethodPost, "/api/v1/re-evaluations", keyEngineer, MediaJSON, `{"from":"2026-11-01","to":"2026-11-27","reason":"алгоритм trace-4"}`)
	var res ports.ReEvaluationResult
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil || rec.Code != http.StatusOK || !res.DryRun || len(res.Changed) != 1 || res.Changed[0].ToRevision != 0 {
		t.Fatalf("dry run by default: %d %s", rec.Code, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), `"to_reasons":[]`) {
		t.Errorf("to_reasons must be an empty list: %s", rec.Body)
	}
	st := eng.state5()
	if r := st.reevals[0]; !r.DryRun || r.TenantID != "t1" || r.From != "2026-11-01" || r.To != "2026-11-27" || r.Reason != "алгоритм trace-4" {
		t.Fatalf("request = %+v", r)
	}
	rec = do(t, h, http.MethodPost, "/api/v1/re-evaluations", keyEngineer, MediaJSON, `{"trip_ids":["T1","T1","R/2"],"dry_run":false,"reason":"после утверждения"}`)
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil || rec.Code != http.StatusOK || res.DryRun || res.Changed[0].ToRevision != 5 {
		t.Fatalf("run: %d %s", rec.Code, rec.Body)
	}
	if r := st.reevals[1]; r.DryRun || !slices.Equal(r.TripIDs, []string{"T1", "R/2"}) {
		t.Fatalf("request = %+v", r)
	}
	bad := []struct{ name, body, code string }{
		{"no reason", `{"from":"2026-11-01","to":"2026-11-02","reason":""}`, CodeReasonRequired},
		{"no selection", `{"reason":"x"}`, CodeInvalidParameter},
		{"only from", `{"from":"2026-11-01","reason":"x"}`, CodeInvalidParameter},
		{"to before from", `{"from":"2026-11-05","to":"2026-11-01","reason":"x"}`, CodeInvalidParameter},
		{"32 days", `{"from":"2026-11-01","to":"2026-12-02","reason":"x"}`, CodeInvalidParameter},
		{"bad trip id", `{"trip_ids":[""],"reason":"x"}`, CodeInvalidParameter},
		{"too many trips", `{"trip_ids":[` + strings.TrimSuffix(strings.Repeat(`"T",`, maxReEvaluationTrips+1), ",") + `],"reason":"x"}`, CodeInvalidParameter},
	}
	for _, c := range bad {
		if rec := do(t, h, http.MethodPost, "/api/v1/re-evaluations", keyEngineer, MediaJSON, c.body); rec.Code != http.StatusBadRequest || decodeError(t, rec.Body.Bytes()).Code != c.code {
			t.Errorf("%s: %d %s", c.name, rec.Code, rec.Body)
		}
	}
	if rec := do(t, h, http.MethodPost, "/api/v1/re-evaluations", keyEngineer, MediaJSON, `{"from":"2026-11-01","to":"2026-12-01","reason":"31 сутки"}`); rec.Code != http.StatusOK {
		t.Fatalf("31 days inclusive must be allowed: %d %s", rec.Code, rec.Body)
	}
	calls := len(st.reevals)
	body := `{"from":"2026-11-20","to":"2026-11-21","dry_run":false,"reason":"повтор"}`
	first := doIdem(t, h, http.MethodPost, "/api/v1/re-evaluations", keyEngineer, "reeval-20261121", body)
	second := doIdem(t, h, http.MethodPost, "/api/v1/re-evaluations", keyEngineer, "reeval-20261121", body)
	if first.Code != http.StatusOK || first.Body.String() != second.Body.String() || len(st.reevals) != calls+1 {
		t.Fatalf("idempotent repeat: %d %d, calls %d", first.Code, second.Code, len(st.reevals)-calls)
	}
	if rec := do(t, newTestAPI(t, plainEngine{newFakeEngine()}, nil), http.MethodPost, "/api/v1/re-evaluations", keyEngineer, MediaJSON, `{"from":"2026-11-01","to":"2026-11-02","reason":"x"}`); rec.Code != http.StatusConflict {
		t.Fatalf("without re-evaluator: %d", rec.Code)
	}
}
