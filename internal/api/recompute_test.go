package api

import (
	"encoding/json"
	"net/http"
	"testing"

	"transitlab/internal/domain"
	"transitlab/internal/ports"
)

// TestRecomputeWindows проверяет пересчёт рейса по окнам пересчёта
// (решения заказчика 2 и 4, stream-22) таблицей этапов: в окне
// автоматического пересчёта и до конца горизонта рейс пересчитывают
// диспетчер и инженер, пересчёт применяет ожидающие данные; после
// горизонта диспетчер получает 403 RECOMPUTE_WINDOW_CLOSED, инженер без
// причины - 400 REASON_REQUIRED, с причиной - пересчёт; причина передаётся
// ядру без пробелов по краям.
func TestRecomputeWindows(t *testing.T) {
	cases := []struct {
		name    string
		stage   domain.RecomputeStage
		pending int
		key     string
		body    string
		status  int
		code    string
		applied int
	}{
		{"auto, dispatcher", domain.RecomputeAuto, 0, keyDispatcher, ``, 200, "", 0},
		{"manual, dispatcher applies pending", domain.RecomputeManual, 3, keyDispatcher, `{"reason":"досылка после конца наряда"}`, 200, "", 3},
		{"manual, engineer", domain.RecomputeManual, 2, keyEngineer, `{}`, 200, "", 2},
		{"after horizon, dispatcher", domain.RecomputeEngineer, 1, keyDispatcher, `{"reason":"досылка"}`, 403, CodeRecomputeWindowClose, 0},
		{"after horizon, engineer without reason", domain.RecomputeEngineer, 1, keyEngineer, `{"reason":"   "}`, 400, CodeReasonRequired, 0},
		{"after horizon, engineer with reason", domain.RecomputeEngineer, 1, keyEngineer, `{"reason":"  история за 20.11 после сбоя SIM  "}`, 200, "", 1},
		{"reason with control characters", domain.RecomputeAuto, 0, keyEngineer, `{"reason":"a\u0000b"}`, 400, CodeInvalidParameter, 0},
		{"unknown field", domain.RecomputeAuto, 0, keyEngineer, `{"why":"x"}`, 400, CodeInvalidJSON, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			eng := newFakeEngine()
			eng.addVerdict(domain.Verdict{TripID: "R/1", TenantID: "t1", Revision: 2, Lifecycle: domain.LifecycleFinished, Result: domain.TriFail})
			st := eng.state5()
			st.stages["R/1"], st.pending["R/1"] = c.stage, c.pending
			h := newTestAPI(t, eng, nil)
			rec := do(t, h, http.MethodPost, "/api/v1/trips/R%2F1/recompute", c.key, MediaJSON, c.body)
			if rec.Code != c.status {
				t.Fatalf("status %d, want %d: %s", rec.Code, c.status, rec.Body)
			}
			if c.code != "" {
				if got := decodeError(t, rec.Body.Bytes()).Code; got != c.code {
					t.Fatalf("code %s, want %s", got, c.code)
				}
				return
			}
			var res TripRecomputeResult
			if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil || res.TripID != "R/1" || res.Stage != c.stage || res.AppliedPending != c.applied || res.Revised != (c.applied > 0) || res.Trip == nil {
				t.Fatalf("result %s", rec.Body)
			}
			if c.name == "after horizon, engineer with reason" && st.recomputes[0].Reason != "история за 20.11 после сбоя SIM" {
				t.Fatalf("reason passed to the engine: %q", st.recomputes[0].Reason)
			}
		})
	}
}

// TestRecomputeWithoutWindows проверяет ядро без окон пересчёта
// (ports.TripRecomputer нет): инженер пересчитывает по прежнему правилу,
// диспетчер получает 409 NOT_SUPPORTED, потому что этап пересчёта
// проверить нельзя; интервал доступен только инженеру и принимает причину.
func TestRecomputeWithoutWindows(t *testing.T) {
	eng := newFakeEngine()
	eng.addVerdict(domain.Verdict{TripID: "T1", TenantID: "t1", Revision: 3, Result: domain.TriPass})
	eng.trips = []ports.TripSummary{{TripID: "T1", TenantID: "t1"}}
	h := newTestAPI(t, plainEngine{eng}, nil)
	if rec := do(t, h, http.MethodPost, "/api/v1/trips/T1/recompute", keyEngineer, "", ""); rec.Code != http.StatusOK {
		t.Fatalf("engineer: %d %s", rec.Code, rec.Body)
	}
	if rec := do(t, h, http.MethodPost, "/api/v1/trips/T1/recompute", keyDispatcher, "", ""); rec.Code != http.StatusConflict || decodeError(t, rec.Body.Bytes()).Code != CodeNotSupported {
		t.Fatalf("dispatcher: %d %s", rec.Code, rec.Body)
	}
	if rec := do(t, h, http.MethodPost, "/api/v1/recompute", keyEngineer, MediaJSON, `{"from":"2026-11-27T00:00:00Z","to":"2026-11-28T00:00:00Z","reason":"после загрузки истории"}`); rec.Code != http.StatusOK {
		t.Fatalf("range with reason: %d %s", rec.Code, rec.Body)
	}
	if rec := do(t, h, http.MethodPost, "/api/v1/recompute", keyEngineer, MediaJSON, `{"from":"2026-11-27T00:00:00Z","to":"2026-11-28T00:00:00Z","reason":"\u0007"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("range with a control character in the reason: %d %s", rec.Code, rec.Body)
	}
	if rec := do(t, h, http.MethodPost, "/api/v1/recompute", keyDispatcher, MediaJSON, `{"from":"2026-11-27T00:00:00Z","to":"2026-11-28T00:00:00Z"}`); rec.Code != http.StatusForbidden {
		t.Fatalf("dispatcher range: %d %s", rec.Code, rec.Body)
	}
}

// TestRangeRecomputeReason проверяет, что пересчёт интервала инженером
// передаёт ядру с ports.RangeRecomputer причину без пробелов по краям
// (решение заказчика 2: рейсы после горизонта исправлений пересчитываются
// только с причиной), а диспетчер интервал не пересчитывает (403).
func TestRangeRecomputeReason(t *testing.T) {
	eng := newFakeEngine()
	h := newTestAPI(t, eng, nil)
	body := `{"from":"2026-11-20T00:00:00Z","to":"2026-11-21T00:00:00Z","reason":"  досылка истории после сбоя SIM  "}`
	rec := do(t, h, http.MethodPost, "/api/v1/recompute", keyEngineer, MediaJSON, body)
	if rec.Code != http.StatusOK {
		t.Fatalf("engineer: status %d: %s", rec.Code, rec.Body)
	}
	var res RangeRecomputeResult
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil || len(res.Revised) != 1 || res.Revised[0] != "T1" {
		t.Fatalf("result %s", rec.Body)
	}
	if got := eng.state5().ranges; len(got) != 1 || got[0] != "досылка истории после сбоя SIM" {
		t.Fatalf("reasons passed to the engine: %q", got)
	}
	if rec := do(t, h, http.MethodPost, "/api/v1/recompute", keyDispatcher, MediaJSON, body); rec.Code != http.StatusForbidden {
		t.Fatalf("dispatcher: status %d, want 403", rec.Code)
	}
}
