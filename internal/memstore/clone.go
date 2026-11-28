package memstore

import (
	"time"

	"transitlab/internal/domain"
)

// CloneObservation возвращает глубокую копию наблюдения: указатели и список
// признаков не разделяются с исходным значением.
func CloneObservation(o domain.Observation) domain.Observation {
	o.SourceSeq = clonePtr(o.SourceSeq)
	o.Pos = clonePtr(o.Pos)
	o.SpeedMps = clonePtr(o.SpeedMps)
	o.BearingDeg = clonePtr(o.BearingDeg)
	o.AltitudeM = clonePtr(o.AltitudeM)
	o.AccuracyM = clonePtr(o.AccuracyM)
	if o.Flags != nil {
		o.Flags = append([]domain.QualityFlag(nil), o.Flags...)
	}
	return o
}

// CloneVerdict возвращает глубокую копию вердикта, включая причины
// критериев, посещения остановок и нарушения.
func CloneVerdict(v domain.Verdict) domain.Verdict {
	v.Supersedes = clonePtr(v.Supersedes)
	v.ReasonCodes = cloneStrings(v.ReasonCodes)
	v.A.Reasons = cloneStrings(v.A.Reasons)
	v.B.Reasons = cloneStrings(v.B.Reasons)
	v.C.Reasons = cloneStrings(v.C.Reasons)
	if v.Stops != nil {
		stops := make([]domain.StopVisit, len(v.Stops))
		for i, s := range v.Stops {
			stops[i] = CloneStopVisit(s)
		}
		v.Stops = stops
	}
	if v.Violations != nil {
		ev := make([]domain.Event, len(v.Violations))
		for i, e := range v.Violations {
			ev[i] = CloneEvent(e)
		}
		v.Violations = ev
	}
	return v
}

// CloneStopVisit возвращает глубокую копию результата посещения остановки.
func CloneStopVisit(s domain.StopVisit) domain.StopVisit {
	s.PlannedTime = clonePtr(s.PlannedTime)
	s.ActualTime = clonePtr(s.ActualTime)
	s.DeltaS = clonePtr(s.DeltaS)
	s.MinDistanceM = clonePtr(s.MinDistanceM)
	s.Evidence = cloneStrings(s.Evidence)
	return s
}

// CloneEvent возвращает глубокую копию события контроля.
func CloneEvent(e domain.Event) domain.Event {
	e.RouteFromM = clonePtr(e.RouteFromM)
	e.RouteToM = clonePtr(e.RouteToM)
	e.StopSeq = clonePtr(e.StopSeq)
	e.Evidence = cloneStrings(e.Evidence)
	return e
}

func clonePtr[T int | int64 | float64 | time.Time | domain.LatLon](p *T) *T {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func cloneStrings(s []string) []string {
	if s == nil {
		return nil
	}
	return append([]string(nil), s...)
}
