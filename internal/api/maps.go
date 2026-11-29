package api

import (
	"net/http"

	"transitlab/internal/domain"
	"transitlab/internal/ports"
)

// handlePattern отдаёт вариант маршрута плана арендатора ключа с линией в
// порядке движения и вхождениями остановок для карты доказательств
// (ports.MapReader). Идентификатор не по шаблону Identifier - 400
// INVALID_PARAMETER, вариант не из планов арендатора - 404
// PATTERN_NOT_FOUND, ядро без карты доказательств - 409 NOT_SUPPORTED.
func (s *server) handlePattern(w http.ResponseWriter, r *http.Request) {
	k, _ := keyFrom(r.Context())
	id, valid := unescapedParam(r, "patternID")
	if !valid || !validID(id) {
		writeError(w, http.StatusBadRequest, CodeInvalidParameter, "идентификатор варианта: от 1 до 128 символов из [A-Za-z0-9._:-]")
		return
	}
	mr, ok := s.engine.(ports.MapReader)
	if !ok {
		writeNotSupported(w, "вариант маршрута")
		return
	}
	p, found, err := mr.Pattern(r.Context(), k.TenantID, id)
	if err != nil {
		s.engineError(w, "pattern", err)
		return
	}
	if !found {
		writeError(w, http.StatusNotFound, CodePatternNotFound, "вариант маршрута не найден в планах арендатора")
		return
	}
	if p.Shape == nil {
		p.Shape = []domain.LatLon{}
	}
	if p.Stops == nil {
		p.Stops = []domain.StopOccurrence{}
	}
	writeJSON(w, http.StatusOK, p)
}

// handleTrack отдаёт трек рейса арендатора ключа для карты доказательств:
// точки устройства рейса в окне оценки с признаками последней ревизии
// (ports.MapReader). Рейс не найден у арендатора (в том числе рейс другого
// арендатора) - 404 TRIP_NOT_FOUND, ядро без карты доказательств - 409
// NOT_SUPPORTED.
func (s *server) handleTrack(w http.ResponseWriter, r *http.Request) {
	k, _ := keyFrom(r.Context())
	id, ok := tripParam(w, r)
	if !ok {
		return
	}
	mr, ok := s.engine.(ports.MapReader)
	if !ok {
		writeNotSupported(w, "трек рейса")
		return
	}
	tr, found, err := mr.Track(r.Context(), k.TenantID, id)
	if err != nil {
		s.engineError(w, "track", err)
		return
	}
	if !found || (tr.TenantID != "" && tr.TenantID != k.TenantID) {
		writeError(w, http.StatusNotFound, CodeTripNotFound, "рейс не найден")
		return
	}
	tr.TenantID = k.TenantID
	if tr.TripID == "" {
		tr.TripID = id
	}
	if tr.Items == nil {
		tr.Items = []ports.TrackPoint{}
	}
	writeJSON(w, http.StatusOK, tr)
}
