package memstore

import (
	"context"
	"reflect"
	"testing"
	"time"

	"transitlab/internal/domain"
)

// fullEvent возвращает событие, у которого заданы все указатели и списки.
func fullEvent(id string, typ domain.EventType) domain.Event {
	from, to, seq := 10.0, 20.0, 3
	return domain.Event{
		ID: id, Type: typ, TripID: "T1",
		Start:      domain.TimeBound{Earliest: t0, Latest: t0.Add(time.Second)},
		End:        domain.TimeBound{Earliest: t0.Add(time.Minute), Latest: t0.Add(time.Minute + time.Second)},
		RouteFromM: &from, RouteToM: &to, StopSeq: &seq, Confirmed: true,
		Evidence: []string{id + "-a", id + "-b"},
	}
}

// fullVerdict возвращает вердикт, у которого заданы все указатели, списки и
// карты, включая доказательные события и поля волны 5 (охват ручного
// решения, состояние «нужно повторное решение», ожидающие данные).
func fullVerdict() domain.Verdict {
	planned, actual := t0, t0.Add(30*time.Second)
	delta, dist, prev := 30, 12.5, 1
	return domain.Verdict{
		TripID: "T1", TenantID: "t", VehicleID: "d", Revision: 2, Supersedes: &prev,
		ReasonCodes: []string{domain.ReasonOffRoute},
		A:           domain.Criterion{Enabled: true, State: domain.TriPass, Reasons: []string{"a"}},
		B:           domain.Criterion{Enabled: true, State: domain.TriPass, Reasons: []string{"b"}},
		C:           domain.Criterion{Enabled: true, State: domain.TriFail, Reasons: []string{domain.ReasonOffRoute}},
		Stops: []domain.StopVisit{{
			Seq: 1, StopID: "S1", Status: domain.VisitOnTime, PlannedTime: &planned, ActualTime: &actual,
			DeltaS: &delta, MinDistanceM: &dist, Evidence: []string{"e1"},
		}},
		Violations:    []domain.Event{fullEvent("T1/off/1", domain.EventOffRoute)},
		Gaps:          []domain.Event{fullEvent("T1/gap/1", domain.EventObservationGap)},
		Dwells:        []domain.Event{fullEvent("T1/dwell/1", domain.EventLongDwell)},
		QualityEvents: []domain.Event{fullEvent("T1/spike/1", domain.EventPositionSpike)},
		Manual: &domain.ManualDecision{TripID: "T1", TenantID: "t", Result: domain.TriPass, Reason: "r", DecidedBy: "disp", DecidedAt: t0,
			Kind: domain.DecisionCredit, Scope: domain.EventScope{"T1/off/1": domain.EventOffRoute}, BaseRevision: 1,
			BaseAutoResult: domain.TriFail, IdempotencyKey: "key-1"},
		AutoResult:    domain.TriFail,
		ServiceDate:   "2026-11-24",
		PolicySHA256:  "p",
		InputDigest:   "i",
		CommittedAt:   t0,
		Actor:         "disp",
		FinishTrigger: domain.FinishPlannedEnd,
		FinishedAt:    t0,
		Pending:       domain.PendingData{Count: 1, Since: t0, NewestEventTime: t0, Reason: domain.ReasonLateDataPending},
		NeedsDecision: domain.NeedsDecision{Since: t0, Events: domain.EventScope{"T1/off/2": domain.EventOffRoute}},
	}
}

// timeType - тип time.Time: его внутренний указатель на часовой пояс
// разделяется по замыслу и не считается общим состоянием.
var timeType = reflect.TypeOf(time.Time{})

// requireFilled проверяет, что у значения v заданы все указатели и непустые
// списки, чтобы проверка копирования покрывала каждое поле вердикта.
func requireFilled(t *testing.T, path string, v reflect.Value) {
	t.Helper()
	if v.Type() == timeType {
		return
	}
	switch v.Kind() {
	case reflect.Pointer:
		if v.IsNil() {
			t.Errorf("%s is nil in the fixture", path)
			return
		}
		requireFilled(t, path, v.Elem())
	case reflect.Slice:
		if v.Len() == 0 {
			t.Errorf("%s is empty in the fixture", path)
		}
		for i := 0; i < v.Len(); i++ {
			requireFilled(t, path+"[]", v.Index(i))
		}
	case reflect.Map:
		if v.Len() == 0 {
			t.Errorf("%s is an empty map in the fixture", path)
		}
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			requireFilled(t, path+"."+v.Type().Field(i).Name, v.Field(i))
		}
	}
}

// requireNoAlias проверяет, что a и b равны по содержимому и не разделяют
// ни одного указателя, массива списка или карты.
func requireNoAlias(t *testing.T, path string, a, b reflect.Value) {
	t.Helper()
	if a.Type() == timeType {
		return
	}
	switch a.Kind() {
	case reflect.Pointer:
		if a.IsNil() || b.IsNil() {
			if a.IsNil() != b.IsNil() {
				t.Errorf("%s: nil mismatch", path)
			}
			return
		}
		if a.Pointer() == b.Pointer() {
			t.Errorf("%s: pointer shared with the original", path)
		}
		requireNoAlias(t, path, a.Elem(), b.Elem())
	case reflect.Slice:
		if a.Len() != b.Len() {
			t.Errorf("%s: length %d != %d", path, a.Len(), b.Len())
			return
		}
		if a.Len() > 0 && a.Pointer() == b.Pointer() {
			t.Errorf("%s: backing array shared with the original", path)
		}
		for i := 0; i < a.Len(); i++ {
			requireNoAlias(t, path+"[]", a.Index(i), b.Index(i))
		}
	case reflect.Map:
		if a.Len() > 0 && a.Pointer() == b.Pointer() {
			t.Errorf("%s: map shared with the original", path)
		}
	case reflect.Struct:
		for i := 0; i < a.NumField(); i++ {
			requireNoAlias(t, path+"."+a.Type().Field(i).Name, a.Field(i), b.Field(i))
		}
	}
}

// TestCloneVerdictDeep проверяет, что CloneVerdict копирует каждый
// указатель, список и карту вердикта, включая Gaps, Dwells, QualityEvents,
// охват ручного решения и события NeedsDecision (правило 1.1 контракта
// волны 5), и сохраняет содержимое; фикстура заполняет все поля, поэтому
// новое поле вердикта без копирования обнаруживается этим тестом.
func TestCloneVerdictDeep(t *testing.T) {
	v := fullVerdict()
	requireFilled(t, "Verdict", reflect.ValueOf(v))
	c := CloneVerdict(v)
	if !reflect.DeepEqual(v, c) {
		t.Fatal("clone differs from the original")
	}
	requireNoAlias(t, "Verdict", reflect.ValueOf(v), reflect.ValueOf(c))
	c.Manual.Scope["T1/off/9"] = domain.EventOffRoute
	c.NeedsDecision.Events["T1/off/9"] = domain.EventOffRoute
	if len(v.Manual.Scope) != 1 || len(v.NeedsDecision.Events) != 1 {
		t.Fatalf("maps shared through the clone: scope %v events %v", v.Manual.Scope, v.NeedsDecision.Events)
	}
	empty := CloneVerdict(domain.Verdict{Gaps: []domain.Event{}})
	if empty.Gaps == nil || len(empty.Gaps) != 0 || empty.Dwells != nil || empty.QualityEvents != nil {
		t.Fatalf("nil and empty lists must keep their form: %+v", empty)
	}
}

// TestRevisionsKeepEvidence проверяет, что хранилище ревизий не разделяет
// доказательные события с вызывающим: изменение переданного и полученного
// вердикта не меняет сохранённую ревизию.
func TestRevisionsKeepEvidence(t *testing.T) {
	ctx := context.Background()
	s := NewRevisions()
	v := fullVerdict()
	saved, err := s.Commit(ctx, v, 0)
	if err != nil {
		t.Fatal(err)
	}
	v.Gaps[0].Evidence[0] = "MUTATED"
	*v.Dwells[0].StopSeq = 99
	saved.QualityEvents[0].ID = "MUTATED"
	got, ok, err := s.Latest(ctx, v.TenantID, "T1")
	if err != nil || !ok {
		t.Fatalf("latest: %v %v", ok, err)
	}
	if got.Gaps[0].Evidence[0] != "T1/gap/1-a" || *got.Dwells[0].StopSeq != 3 || got.QualityEvents[0].ID != "T1/spike/1" {
		t.Fatalf("stored evidence changed through a caller copy: %+v %+v %+v", got.Gaps, got.Dwells, got.QualityEvents)
	}
}
