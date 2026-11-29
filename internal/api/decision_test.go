package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"transitlab/internal/domain"
)

// seedDecision возвращает фальшивое ядро с рейсом T1 арендатора t1 на
// ревизии 5 (FAIL с одним сходом) и рейсом B1 арендатора t2.
func seedDecision() *fakeEngine {
	eng := newFakeEngine()
	for rev := 1; rev <= 5; rev++ {
		eng.addVerdict(domain.Verdict{TripID: "T1", TenantID: "t1", Revision: rev, Lifecycle: domain.LifecycleFinished, Status: domain.StatusFinal, Result: domain.TriFail,
			ReasonCodes: []string{domain.ReasonOffRoute}, Violations: []domain.Event{{ID: "T1/off/20261128T040000Z", Type: domain.EventOffRoute, Confirmed: true}}})
	}
	eng.addVerdict(domain.Verdict{TripID: "B1", TenantID: "t2", Revision: 1})
	return eng
}

// TestDecisionExpectedRevision проверяет решение по устаревшей ревизии
// (product-03, решение заказчика 3): ожидаемая ревизия не равна последней -
// 409 REVISION_CHANGED с номером текущей ревизии, решение не принято;
// совпадает - новая ревизия с базовой ревизией и автоматическим итогом.
func TestDecisionExpectedRevision(t *testing.T) {
	eng := seedDecision()
	h := newTestAPI(t, eng, nil)
	rec := do(t, h, http.MethodPost, "/api/v1/trips/T1/decision", keyDispatcher, MediaJSON, `{"result":"PASS","reason":"объезд ДТП согласован","expected_revision":4}`)
	var conflict RevisionConflictBody
	if err := json.Unmarshal(rec.Body.Bytes(), &conflict); err != nil || rec.Code != http.StatusConflict || conflict.Code != CodeRevisionChanged || conflict.CurrentRevision != 5 || conflict.Message == "" {
		t.Fatalf("stale revision: %d %s", rec.Code, rec.Body)
	}
	if n := len(eng.verdicts["T1"]); n != 5 {
		t.Fatalf("a stale decision created a revision: %d revisions", n)
	}
	rec = do(t, h, http.MethodPost, "/api/v1/trips/T1/decision", keyDispatcher, MediaJSON, `{"result":"PASS","reason":"объезд ДТП согласован","expected_revision":5,"scope":["T1/off/20261128T040000Z","T1/off/20261128T040000Z"]}`)
	var view TripView
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil || rec.Code != http.StatusOK || view.Revision != 6 {
		t.Fatalf("current revision: %d %s", rec.Code, rec.Body)
	}
	m := view.Verdict.Manual
	if m == nil || m.BaseRevision != 5 || m.BaseAutoResult != domain.TriFail || len(m.Scope) != 1 || view.Bucket != "credited_manual" {
		t.Fatalf("decision = %+v bucket %q", m, view.Bucket)
	}
	for _, body := range []string{`{"result":"PASS","reason":"x","expected_revision":0}`, `{"result":"PASS","reason":"x","expected_revision":-2}`} {
		if rec := do(t, h, http.MethodPost, "/api/v1/trips/T1/decision", keyDispatcher, MediaJSON, body); rec.Code != http.StatusBadRequest || decodeError(t, rec.Body.Bytes()).Code != CodeInvalidParameter {
			t.Errorf("%s: %d %s", body, rec.Code, rec.Body)
		}
	}
}

// TestDecisionRace проверяет два одновременных решения по одной ревизии
// (product-03): ровно одно принято (200, новая ревизия 6), второе получает
// 409 REVISION_CHANGED с current_revision 6 и автоматически не повторяется.
func TestDecisionRace(t *testing.T) {
	for range 20 {
		eng := seedDecision()
		h := newTestAPI(t, eng, nil)
		var wg sync.WaitGroup
		recs := make([]*httptest.ResponseRecorder, 2)
		for i := range recs {
			wg.Add(1)
			go func() {
				defer wg.Done()
				recs[i] = do(t, h, http.MethodPost, "/api/v1/trips/T1/decision", keyDispatcher, MediaJSON, `{"result":"PASS","reason":"рейс выполнен, сход - помехи","expected_revision":5}`)
			}()
		}
		wg.Wait()
		ok, conflicts := 0, 0
		for _, rec := range recs {
			switch rec.Code {
			case http.StatusOK:
				ok++
			case http.StatusConflict:
				var c RevisionConflictBody
				if err := json.Unmarshal(rec.Body.Bytes(), &c); err != nil || c.Code != CodeRevisionChanged || c.CurrentRevision != 6 {
					t.Fatalf("conflict body: %s", rec.Body)
				}
				conflicts++
			default:
				t.Fatalf("unexpected answer %d %s", rec.Code, rec.Body)
			}
		}
		if ok != 1 || conflicts != 1 || len(eng.verdicts["T1"]) != 6 {
			t.Fatalf("ok %d conflicts %d revisions %d", ok, conflicts, len(eng.verdicts["T1"]))
		}
	}
}

// TestDecisionIdempotency проверяет Idempotency-Key ручного решения:
// повтор того же запроса - тот же ответ без второго вызова ядра; то же
// значение с другим телом - 422 IDEMPOTENCY_KEY_REUSED; после перезапуска
// API (память ключей пуста) повтор распознаёт ядро по ключу и возвращает
// ту же ревизию, хотя expected_revision уже устарел; ключ не по формату -
// 400; ключи разных диспетчеров не пересекаются.
func TestDecisionIdempotency(t *testing.T) {
	eng := seedDecision()
	h := newTestAPI(t, eng, nil)
	body := `{"result":"PASS","reason":"помехи ГЛОНАСС/GPS, маяки подтвердили остановки","expected_revision":5}`
	first := doIdem(t, h, http.MethodPost, "/api/v1/trips/T1/decision", keyDispatcher, "decide-T1-0001", body)
	second := doIdem(t, h, http.MethodPost, "/api/v1/trips/T1/decision", keyDispatcher, "decide-T1-0001", body)
	if first.Code != http.StatusOK || second.Code != http.StatusOK || first.Body.String() != second.Body.String() {
		t.Fatalf("repeat: %d %d\n%s\n%s", first.Code, second.Code, first.Body, second.Body)
	}
	if got := eng.state5().decideCalls; got != 1 || len(eng.verdicts["T1"]) != 6 {
		t.Fatalf("engine called %d times, %d revisions", got, len(eng.verdicts["T1"]))
	}
	other := strings.Replace(body, "PASS", "FAIL", 1)
	if rec := doIdem(t, h, http.MethodPost, "/api/v1/trips/T1/decision", keyDispatcher, "decide-T1-0001", other); rec.Code != http.StatusUnprocessableEntity || decodeError(t, rec.Body.Bytes()).Code != CodeIdempotencyReused {
		t.Fatalf("same key, other body: %d %s", rec.Code, rec.Body)
	}
	if rec := doIdem(t, h, http.MethodPost, "/api/v1/trips/T1/decision", keyDispatcher, "short", body); rec.Code != http.StatusBadRequest || decodeError(t, rec.Body.Bytes()).Code != CodeInvalidParameter {
		t.Fatalf("bad key: %d %s", rec.Code, rec.Body)
	}
	restarted := newTestAPI(t, eng, nil)
	again := doIdem(t, restarted, http.MethodPost, "/api/v1/trips/T1/decision", keyDispatcher, "decide-T1-0001", body)
	var view TripView
	if err := json.Unmarshal(again.Body.Bytes(), &view); err != nil || again.Code != http.StatusOK || view.Revision != 6 || len(eng.verdicts["T1"]) != 6 {
		t.Fatalf("repeat after restart: %d %s", again.Code, again.Body)
	}
	fresh := newTestAPI(t, eng, nil)
	if rec := doIdem(t, fresh, http.MethodPost, "/api/v1/trips/T1/decision", keyDispatcher, "decide-T1-0001", other); rec.Code != http.StatusUnprocessableEntity || decodeError(t, rec.Body.Bytes()).Code != CodeIdempotencyReused {
		t.Fatalf("engine must refuse the key with another body after restart: %d %s", rec.Code, rec.Body)
	}
	if rec := doIdem(t, h, http.MethodPost, "/api/v1/trips/T1/decision", keyDispatchB, "decide-T1-0001", `{"result":"PASS","reason":"x"}`); rec.Code != http.StatusNotFound {
		t.Fatalf("a key of another tenant must not see the first answer: %d %s", rec.Code, rec.Body)
	}
}

// TestDecisionKinds проверяет вид решения: снятие рейса (TRIP_CANCELLED)
// только с итогом FAIL, вид согласован с итогом, неизвестный вид и
// неверный охват - 400; снятый рейс попадает в корзину cancelled
// (stops-16: вопрос заказчику открыт, автоматического правила нет).
func TestDecisionKinds(t *testing.T) {
	eng := seedDecision()
	h := newTestAPI(t, eng, nil)
	bad := []struct{ name, body string }{
		{"cancel with pass", `{"result":"PASS","reason":"рейс снят","kind":"TRIP_CANCELLED"}`},
		{"credit with fail", `{"result":"FAIL","reason":"x","kind":"TRIP_CREDIT"}`},
		{"fail with pass", `{"result":"PASS","reason":"x","kind":"TRIP_FAIL"}`},
		{"unknown kind", `{"result":"FAIL","reason":"x","kind":"DISMISS"}`},
		{"scope id with control char", `{"result":"PASS","reason":"x","scope":["a\u0001b"]}`},
		{"empty scope id", `{"result":"PASS","reason":"x","scope":[""]}`},
		{"scope over the limit", `{"result":"PASS","reason":"x","scope":[` + strings.TrimSuffix(strings.Repeat(`"e",`, maxDecisionScope+1), ",") + `]}`},
	}
	for _, c := range bad {
		if rec := do(t, h, http.MethodPost, "/api/v1/trips/T1/decision", keyDispatcher, MediaJSON, c.body); rec.Code != http.StatusBadRequest || decodeError(t, rec.Body.Bytes()).Code != CodeInvalidParameter {
			t.Errorf("%s: %d %s", c.name, rec.Code, rec.Body)
		}
	}
	if n := eng.state5().decideCalls; n != 0 {
		t.Fatalf("invalid decisions reached the engine %d times", n)
	}
	rec := do(t, h, http.MethodPost, "/api/v1/trips/T1/decision", keyDispatcher, MediaJSON, `{"result":"FAIL","reason":"рейс снят: поломка ТС без резерва","kind":"TRIP_CANCELLED","scope":[]}`)
	var view TripView
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("cancel: %d %s", rec.Code, rec.Body)
	}
	if view.Verdict.Manual == nil || view.Verdict.Manual.Kind != domain.DecisionCancel || view.Verdict.Manual.Scope != nil || view.Bucket != "cancelled" {
		t.Fatalf("cancelled trip: manual %+v bucket %q", view.Verdict.Manual, view.Bucket)
	}
}
