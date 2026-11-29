package engine

import (
	"context"
	"fmt"
	"math"

	"transitlab/internal/domain"
	"transitlab/internal/ports"
	"transitlab/internal/telemetry"
)

// noteClock запоминает устойчивую оценку часов устройства est (по истории,
// прочитанной для расчёта рейса; неустойчивая оценка прежнее заключение
// не меняет) и при смене заключения разрешает прежнее оповещение инженеру
// и поднимает новое: CLOCK_SKEW - часы спешат на 60-600 с (поправка
// учтена, точки остаются доказательством), TZ_SUSPECT и GPS_WEEK_ROLLOVER
// - время смещено на часы или на циклы номера недели (точки не сдвинуты:
// сдвиг применяется после подтверждения инженером, telemetry-01,
// telemetry-02, telemetry-03).
func (e *Engine) noteClock(est domain.ClockOffsetEstimate) {
	if !telemetry.ClockEstimateStable(est) {
		return
	}
	k := deviceKey{est.TenantID, est.DeviceID}
	e.mu.Lock()
	prev, had := e.clocks[k]
	e.clocks[k] = est
	e.mu.Unlock()
	if had && prev.State == est.State {
		return
	}
	var notes []ports.Notification
	at := est.EstimatedAt
	if code := clockAlertCode(prev.State); had && code != "" {
		if n, ok := e.alerts.resolve(e.tenant, alertID(code, est.DeviceID), at); ok {
			notes = append(notes, alertNote(n))
		}
	}
	if code := clockAlertCode(est.State); code != "" {
		a := ports.Alert{ID: alertID(code, est.DeviceID), TenantID: e.tenant, Code: code, Audience: ports.AudienceEngineer,
			Priority: ports.PriorityNormal, DeviceID: est.DeviceID, RaisedAt: at, UpdatedAt: at, Note: clockNote(est)}
		if n, ok := e.alerts.raise(a); ok {
			notes = append(notes, alertNote(n))
		}
	}
	e.publish(notes)
}

// clockAlertCode возвращает код оповещения инженеру по заключению о часах
// state; пусто - часы в порядке.
func clockAlertCode(state domain.ClockState) string {
	switch state {
	case domain.ClockSkewed:
		return string(domain.FlagClockSkew)
	case domain.ClockTZSuspect:
		return string(domain.FlagTZSuspect)
	case domain.ClockGPSWeekRollover:
		return string(domain.FlagGPSWeekRollover)
	}
	return ""
}

// clockNote - пояснение оповещения о часах устройства по оценке est.
func clockNote(est domain.ClockOffsetEstimate) string {
	switch est.State {
	case domain.ClockSkewed:
		return fmt.Sprintf("Часы устройства %s спешат на %.0f с (медиана по %d точкам): поправка учтена, точки остаются доказательством.",
			est.DeviceID, est.OffsetS, est.Samples)
	case domain.ClockGPSWeekRollover:
		return fmt.Sprintf("Время устройства %s отстаёт на %.0f циклов номера недели ГЛОНАСС/GPS: точки не сдвинуты, сдвиг на %.0f с применяется после подтверждения инженером.",
			est.DeviceID, math.Round(est.SuggestedShiftS/domain.GPSWeekRolloverS), est.SuggestedShiftS)
	}
	return fmt.Sprintf("Время устройства %s смещено на %.0f с (медиана по %d точкам), похоже на ошибку часового пояса: точки не сдвинуты, сдвиг на %.0f с применяется после подтверждения инженером.",
		est.DeviceID, est.OffsetS, est.Samples, est.SuggestedShiftS)
}

// ClockOffset реализует ports.ClockOffsetReader: последняя устойчивая
// оценка часов устройства deviceID арендатора tenantID.
func (e *Engine) ClockOffset(ctx context.Context, tenantID, deviceID string) (domain.ClockOffsetEstimate, bool, error) {
	if err := ctx.Err(); err != nil {
		return domain.ClockOffsetEstimate{}, false, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	est, ok := e.clocks[deviceKey{tenantID, deviceID}]
	return est, ok, nil
}
