package postgres

import (
	"errors"
	"testing"
	"time"

	"transitlab/internal/domain"
)

func validObservation() domain.Observation {
	return domain.Observation{
		TenantID:    "t1",
		SourceID:    "ctrl-rzv",
		DeviceID:    "bus-1",
		EventID:     "fp:0001",
		EventIDKind: domain.EventIDFingerprint,
		ReceivedAt:  time.Date(2026, 11, 28, 8, 0, 0, 0, time.UTC),
	}
}

// TestValidateObservationKey проверяет обязательные поля ключа наблюдения и
// допустимость нулевого времени измерения.
func TestValidateObservationKey(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*domain.Observation)
		ok     bool
	}{
		{"valid", func(*domain.Observation) {}, true},
		{"empty tenant", func(o *domain.Observation) { o.TenantID = "" }, false},
		{"empty source", func(o *domain.Observation) { o.SourceID = "" }, false},
		{"empty event", func(o *domain.Observation) { o.EventID = "" }, false},
		{"empty device", func(o *domain.Observation) { o.DeviceID = "" }, false},
		{"zero received_at", func(o *domain.Observation) { o.ReceivedAt = time.Time{} }, false},
		{"zero event_time allowed", func(o *domain.Observation) { o.EventTime = time.Time{} }, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			o := validObservation()
			tc.mutate(&o)
			err := validateObservationKey(o)
			if tc.ok != (err == nil) {
				t.Fatalf("validateObservationKey = %v, want ok %v", err, tc.ok)
			}
			if err != nil && !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("error %v does not wrap ErrInvalidInput", err)
			}
		})
	}
}

// TestValidateVerdict проверяет допустимые значения вердикта, запрет FINAL с
// UNKNOWN и отрицательной ожидаемой ревизии.
func TestValidateVerdict(t *testing.T) {
	base := domain.Verdict{
		TripID:    "trip-1",
		TenantID:  "t1",
		Lifecycle: domain.LifecycleInProgress,
		Status:    domain.StatusProvisional,
		Result:    domain.TriUnknown,
	}
	tests := []struct {
		name     string
		mutate   func(*domain.Verdict)
		expected int
		ok       bool
	}{
		{"provisional unknown", func(*domain.Verdict) {}, 0, true},
		{"final fail", func(v *domain.Verdict) {
			v.Lifecycle, v.Status, v.Result = domain.LifecycleFinished, domain.StatusFinal, domain.TriFail
		}, 3, true},
		{"final pass", func(v *domain.Verdict) {
			v.Lifecycle, v.Status, v.Result = domain.LifecycleFinished, domain.StatusFinal, domain.TriPass
		}, 1, true},
		{"final unknown", func(v *domain.Verdict) {
			v.Lifecycle, v.Status, v.Result = domain.LifecycleFinished, domain.StatusFinal, domain.TriUnknown
		}, 0, false},
		{"empty trip", func(v *domain.Verdict) { v.TripID = "" }, 0, false},
		{"empty tenant", func(v *domain.Verdict) { v.TenantID = "" }, 0, false},
		{"negative expected", func(*domain.Verdict) {}, -1, false},
		{"unknown lifecycle", func(v *domain.Verdict) { v.Lifecycle = "" }, 0, false},
		{"unknown status", func(v *domain.Verdict) { v.Status = "DONE" }, 0, false},
		{"unknown result", func(v *domain.Verdict) { v.Result = "MAYBE" }, 0, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			v := base
			tc.mutate(&v)
			err := validateVerdict(v, tc.expected)
			if tc.ok != (err == nil) {
				t.Fatalf("validateVerdict = %v, want ok %v", err, tc.ok)
			}
			if err != nil && !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("error %v does not wrap ErrInvalidInput", err)
			}
		})
	}
}

// TestObservationArgsNullsAndFlags проверяет передачу необязательных полей как
// NULL, времени в UTC и признаков качества как text[].
func TestObservationArgsNullsAndFlags(t *testing.T) {
	o := validObservation()
	args := observationArgs(o)
	if len(args) != 22 {
		t.Fatalf("got %d args, want 22", len(args))
	}
	if src, ok := args[21].(string); !ok || src != "" {
		t.Errorf("empty source event id must map to an empty string, got %#v", args[21])
	}
	if kind, ok := args[19].(string); !ok || kind != "" {
		t.Errorf("empty source kind must map to an empty string, got %#v", args[19])
	}
	if odo, ok := args[20].(*float64); !ok || odo != nil {
		t.Errorf("nil odometer must map to nil, got %#v", args[20])
	}
	if et, ok := args[7].(*time.Time); !ok || et != nil {
		t.Errorf("zero event_time must map to a nil *time.Time, got %#v", args[7])
	}
	if lat, ok := args[10].(*float64); !ok || lat != nil {
		t.Errorf("nil Pos must map to nil latitude, got %#v", args[10])
	}
	flags, ok := args[16].([]string)
	if !ok || flags == nil || len(flags) != 0 {
		t.Errorf("no flags must map to an empty non-nil slice, got %#v", args[16])
	}

	local := time.FixedZone("UTC+5", 5*3600)
	o.EventTime = time.Date(2026, 11, 28, 13, 0, 0, 0, local)
	o.Pos = &domain.LatLon{Lat: 60.99, Lon: 68.99}
	o.Flags = []domain.QualityFlag{domain.FlagSpeedInvalid, domain.FlagAltitudeUnavailable}
	args = observationArgs(o)
	et := args[7].(*time.Time)
	if et == nil || et.Location() != time.UTC || !et.Equal(o.EventTime) {
		t.Errorf("event_time = %v, want %v in UTC", et, o.EventTime)
	}
	if lat, lon := args[10].(*float64), args[11].(*float64); *lat != 60.99 || *lon != 68.99 {
		t.Errorf("lat/lon = %v/%v, want 60.99/68.99", *lat, *lon)
	}
	if got := args[16].([]string); len(got) != 2 || got[0] != "SPEED_INVALID" || got[1] != "ALTITUDE_NOT_AVAILABLE" {
		t.Errorf("flags = %v", got)
	}
}

// TestNullTimeRoundTrip проверяет преобразование нулевого и ненулевого времени
// для необязательных столбцов.
func TestNullTimeRoundTrip(t *testing.T) {
	if nullTime(time.Time{}) != nil {
		t.Error("nullTime(zero) != nil")
	}
	if !fromNullTime(nil).IsZero() {
		t.Error("fromNullTime(nil) is not zero")
	}
	in := time.Date(2026, 11, 28, 10, 0, 0, 0, time.FixedZone("x", 3*3600))
	out := fromNullTime(nullTime(in))
	if !out.Equal(in) || out.Location() != time.UTC {
		t.Errorf("round trip = %v, want %v in UTC", out, in)
	}
}
