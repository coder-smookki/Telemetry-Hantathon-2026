package api

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/ports"
)

// ptr возвращает указатель на значение v.
func ptr[T any](v T) *T { return &v }

// TestMapEndpoints проверяет карту доказательств (запрос веб-клиента волн 3
// и 4): вариант маршрута с линией и остановками, трек рейса с признаками
// пригодности, источником координат, точностью, одометром и признаками
// помех и групповой подмены ГЛОНАСС/GPS; чужой вариант и рейс не
// раскрываются (404), неверный идентификатор - 400, ядро без карты - 409.
func TestMapEndpoints(t *testing.T) {
	eng := newFakeEngine()
	st := eng.state5()
	st.patterns["t1/P1"] = domain.RoutePattern{PatternID: "P1", RouteNumber: "1", Direction: domain.DirectionForward,
		Shape: []domain.LatLon{{Lat: 61, Lon: 69}, {Lat: 61, Lon: 69.05}},
		Stops: []domain.StopOccurrence{{Seq: 1, StopID: "S1", Name: "Начало", Pos: domain.LatLon{Lat: 61, Lon: 69}, IsCheckpoint: true}}}
	st.patterns["t2/P2"] = domain.RoutePattern{PatternID: "P2"}
	at := testNow.Add(time.Hour)
	st.tracks["R/1"] = ports.TripTrack{TripID: "R/1", TenantID: "t1", DeviceID: "BUS1", WindowStart: at, WindowEnd: at.Add(10 * time.Minute), Revision: 3, Items: []ports.TrackPoint{
		{EventID: "e1", SourceID: "s", EventTime: at, ReceivedAt: at, Pos: &domain.LatLon{Lat: 61, Lon: 69}, Usable: true, SourceKind: "gnss", DistanceM: ptr(4.0), ProgressM: ptr(0.0)},
		{EventID: "e2", SourceID: "s", EventTime: at.Add(10 * time.Second), ReceivedAt: at, Pos: &domain.LatLon{Lat: 61.3, Lon: 69.4}, Excluded: domain.ReasonGNSSInterference, Flags: []domain.QualityFlag{domain.FlagGNSSSpoofSuspected}},
		{EventID: "e3", SourceID: "s", EventTime: at.Add(20 * time.Second), ReceivedAt: at, Pos: &domain.LatLon{Lat: 61, Lon: 69.01}, Usable: true, SourceKind: "dead_reckoning", AccuracyM: ptr(25.0), OdometerM: ptr(1200.0)},
		{EventID: "e4", SourceID: "s", EventTime: at.Add(30 * time.Second), ReceivedAt: at, Pos: nil, Excluded: string(domain.EventCoordInvalid)},
	}}
	st.tracks["B1"] = ports.TripTrack{TripID: "B1", TenantID: "t2"}
	h := newTestAPI(t, eng, nil)

	rec := do(t, h, http.MethodGet, "/api/v1/patterns/P1", keyManager, "", "")
	var p domain.RoutePattern
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil || rec.Code != http.StatusOK || len(p.Shape) != 2 || len(p.Stops) != 1 || !p.Stops[0].IsCheckpoint {
		t.Fatalf("pattern: %d %s", rec.Code, rec.Body)
	}
	for _, c := range []struct {
		path, code string
		status     int
	}{
		{"/api/v1/patterns/P2", CodePatternNotFound, http.StatusNotFound},
		{"/api/v1/patterns/nope", CodePatternNotFound, http.StatusNotFound},
		{"/api/v1/patterns/bad%20id", CodeInvalidParameter, http.StatusBadRequest},
		{"/api/v1/trips/B1/track", CodeTripNotFound, http.StatusNotFound},
		{"/api/v1/trips/none/track", CodeTripNotFound, http.StatusNotFound},
	} {
		if rec := do(t, h, http.MethodGet, c.path, keyDispatcher, "", ""); rec.Code != c.status || decodeError(t, rec.Body.Bytes()).Code != c.code {
			t.Errorf("%s: %d %s", c.path, rec.Code, rec.Body)
		}
	}

	rec = do(t, h, http.MethodGet, "/api/v1/trips/R%2F1/track", keyEngineer, "", "")
	var tr ports.TripTrack
	if err := json.Unmarshal(rec.Body.Bytes(), &tr); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("track: %d %s", rec.Code, rec.Body)
	}
	if tr.TripID != "R/1" || tr.TenantID != "t1" || tr.Revision != 3 || len(tr.Items) != 4 {
		t.Fatalf("track = %+v", tr)
	}
	spoof := tr.Items[1]
	if spoof.Usable || spoof.Excluded != domain.ReasonGNSSInterference || len(spoof.Flags) != 1 || spoof.Flags[0] != domain.FlagGNSSSpoofSuspected {
		t.Errorf("interference point = %+v", spoof)
	}
	dr := tr.Items[2]
	if !dr.Usable || dr.SourceKind != "dead_reckoning" || dr.AccuracyM == nil || *dr.AccuracyM != 25 || dr.OdometerM == nil || *dr.OdometerM != 1200 {
		t.Errorf("dead reckoning point = %+v", dr)
	}
	var raw struct {
		Items []map[string]json.RawMessage `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil || string(raw.Items[3]["pos"]) != "null" {
		t.Errorf("invalid coordinate must be pos null: %s", rec.Body)
	}

	empty := newFakeEngine()
	empty.state5().tracks["T0"] = ports.TripTrack{TenantID: "t1"}
	if rec := do(t, newTestAPI(t, empty, nil), http.MethodGet, "/api/v1/trips/T0/track", keyViewer, "", ""); rec.Code != http.StatusOK || string(mustField(t, rec.Body.Bytes(), "items")) != "[]" {
		t.Errorf("empty track: %d %s", rec.Code, rec.Body)
	}

	plain := newTestAPI(t, plainEngine{newFakeEngine()}, nil)
	for _, path := range []string{"/api/v1/patterns/P1", "/api/v1/trips/T1/track"} {
		if rec := do(t, plain, http.MethodGet, path, keyDispatcher, "", ""); rec.Code != http.StatusConflict || decodeError(t, rec.Body.Bytes()).Code != CodeNotSupported {
			t.Errorf("%s without map reader: %d %s", path, rec.Code, rec.Body)
		}
	}
}

// mustField возвращает сырое значение поля name JSON-объекта body.
func mustField(t *testing.T, body []byte, name string) json.RawMessage {
	t.Helper()
	var m map[string]json.RawMessage
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatalf("not a JSON object: %s", body)
	}
	return m[name]
}
