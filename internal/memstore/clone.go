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
	o.OdometerM = clonePtr(o.OdometerM)
	if o.Flags != nil {
		o.Flags = append([]domain.QualityFlag(nil), o.Flags...)
	}
	return o
}

// CloneVerdict возвращает глубокую копию вердикта, включая причины
// критериев, посещения остановок, нарушения, доказательные события
// (разрывы наблюдений, стоянки, события качества ГЛОНАСС/GPS), ручное
// решение диспетчера с его охватом и события состояния «нужно повторное
// решение» (карты копируются, а не разделяются).
func CloneVerdict(v domain.Verdict) domain.Verdict {
	v.Supersedes = clonePtr(v.Supersedes)
	if v.Manual != nil {
		m := CloneDecision(*v.Manual)
		v.Manual = &m
	}
	v.NeedsDecision.Events = CloneScope(v.NeedsDecision.Events)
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
	v.Violations = CloneEvents(v.Violations)
	v.Gaps = CloneEvents(v.Gaps)
	v.Dwells = CloneEvents(v.Dwells)
	v.QualityEvents = CloneEvents(v.QualityEvents)
	return v
}

// CloneDecision возвращает копию ручного решения, охват которой не
// разделяется с исходным значением.
func CloneDecision(m domain.ManualDecision) domain.ManualDecision {
	m.Scope = CloneScope(m.Scope)
	return m
}

// CloneScope возвращает копию множества событий; nil остаётся nil, пустое
// множество - пустым.
func CloneScope(s domain.EventScope) domain.EventScope {
	if s == nil {
		return nil
	}
	out := make(domain.EventScope, len(s))
	for k, v := range s {
		out[k] = v
	}
	return out
}

// CloneEvents возвращает глубокую копию списка событий; nil остаётся nil,
// пустой список - пустым.
func CloneEvents(evs []domain.Event) []domain.Event {
	if evs == nil {
		return nil
	}
	out := make([]domain.Event, len(evs))
	for i, e := range evs {
		out[i] = CloneEvent(e)
	}
	return out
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
