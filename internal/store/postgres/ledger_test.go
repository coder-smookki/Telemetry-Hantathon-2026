package postgres

import (
	"errors"
	"strings"
	"testing"

	"transitlab/internal/domain"
	"transitlab/internal/ports"
)

// TestChainHeadAdmit проверяет порядок правил Commit по последней ревизии
// (stream-09, stream-08), тот же, что у memstore.Revisions: номер,
// устаревший вход, возврат из FINAL.
func TestChainHeadAdmit(t *testing.T) {
	head := chainHead{revision: 3, status: domain.StatusProvisional, inputMax: 119}
	final := head
	final.status = domain.StatusFinal
	verdict := func(status domain.VerdictStatus, offset int64) domain.Verdict {
		return domain.Verdict{Status: status, InputMaxOffset: offset}
	}
	tests := []struct {
		name     string
		head     chainHead
		v        domain.Verdict
		expected int
		want     error
	}{
		{"first revision", chainHead{}, verdict(domain.StatusProvisional, 0), 0, nil},
		{"stale expectation", head, verdict(domain.StatusProvisional, 200), 2, ports.ErrRevisionConflict},
		{"running ahead", head, verdict(domain.StatusProvisional, 200), 4, ports.ErrRevisionConflict},
		{"newer input", head, verdict(domain.StatusProvisional, 120), 3, nil},
		{"same input", head, verdict(domain.StatusFinal, 119), 3, nil},
		{"older input stream-09", head, verdict(domain.StatusProvisional, 44), 3, ports.ErrStaleInput},
		{"provisional after final stream-08", final, verdict(domain.StatusProvisional, 500), 3, ports.ErrLifecycleRegression},
		{"final after final", final, verdict(domain.StatusFinal, 500), 3, nil},
		{"stale before regression", final, verdict(domain.StatusProvisional, 1), 3, ports.ErrStaleInput},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.head.admit(tc.v, tc.expected)
			if (tc.want == nil) != (err == nil) || (tc.want != nil && !errors.Is(err, tc.want)) {
				t.Fatalf("admit = %v, want %v", err, tc.want)
			}
		})
	}
}

// TestValidateWave5Fields проверяет поля вердикта волны 5 до записи: дата
// обслуживания, хеши политики и входа, повод завершения.
func TestValidateWave5Fields(t *testing.T) {
	ok := domain.Verdict{TripID: "t", ServiceDate: "2026-11-28", PolicySHA256: strings.Repeat("0", 64), InputDigest: strings.Repeat("f", 64),
		FinishTrigger: domain.FinishArrival}
	if err := validateWave5Fields(ok); err != nil {
		t.Fatalf("valid fields: %v", err)
	}
	for name, mutate := range map[string]func(*domain.Verdict){
		"date":    func(v *domain.Verdict) { v.ServiceDate = "2026-13-01" },
		"policy":  func(v *domain.Verdict) { v.PolicySHA256 = strings.Repeat("A", 64) },
		"input":   func(v *domain.Verdict) { v.InputDigest = "abc" },
		"trigger": func(v *domain.Verdict) { v.FinishTrigger = "TIMEOUT" },
	} {
		v := ok
		mutate(&v)
		if err := validateWave5Fields(v); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("%s: %v, want ErrInvalidInput", name, err)
		}
	}
}
