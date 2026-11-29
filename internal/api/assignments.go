package api

import (
	"context"
	"net/http"
	"slices"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/ports"
)

// AssignmentRequest - тело назначения ТС рейсу или выходу на дату
// обслуживания (решение заказчика 4): ровно одно из TripID и BlockID,
// ТС, необязательный момент начала действия (подмена во время выхода),
// обязательная причина и необязательный идентификатор принятого
// предложения по совпадению трека (тогда источник назначения -
// SUGGESTION). Автора и время записи ставит сервер.
type AssignmentRequest struct {
	ServiceDate   string     `json:"service_date"`
	TripID        string     `json:"trip_id,omitempty"`
	BlockID       string     `json:"block_id,omitempty"`
	VehicleID     string     `json:"vehicle_id"`
	EffectiveFrom *time.Time `json:"effective_from,omitempty"`
	Reason        string     `json:"reason"`
	SuggestionID  string     `json:"suggestion_id,omitempty"`
}

// BindingRequest - тело привязки устройства к ТС на интервал действия
// [ValidFrom, ValidTo) (ValidTo не задан - без конца) с ролью устройства
// (основное или запасное) и обязательной причиной.
type BindingRequest struct {
	DeviceID  string            `json:"device_id"`
	VehicleID string            `json:"vehicle_id"`
	Role      domain.DeviceRole `json:"role"`
	ValidFrom *time.Time        `json:"valid_from"`
	ValidTo   *time.Time        `json:"valid_to,omitempty"`
	Reason    string            `json:"reason"`
}

// AssignmentSuggestionList - предложения ТС по совпадению трека на дату
// обслуживания (пункты разбора; на вердикты не влияют, пока человек не
// примет предложение).
type AssignmentSuggestionList struct {
	ServiceDate string                        `json:"service_date"`
	Items       []domain.AssignmentSuggestion `json:"items"`
}

// assigner возвращает реализацию назначения ТС ядра; false - ядро её не
// даёт, и ответ 409 NOT_SUPPORTED уже отправлен.
func (s *server) assigner(w http.ResponseWriter, op string) (ports.Assigner, bool) {
	a, ok := s.engine.(ports.Assigner)
	if !ok {
		writeNotSupported(w, op)
	}
	return a, ok
}

// handleAssignments отдаёт назначения ТС и действующие привязки устройств
// арендатора ключа на дату service_date (пусто - текущая дата
// обслуживания плана). Неверная дата - 400 INVALID_PARAMETER.
func (s *server) handleAssignments(w http.ResponseWriter, r *http.Request) {
	k, _ := keyFrom(r.Context())
	date, rerr := parseServiceDate("service_date", r.URL.Query().Get("service_date"), true)
	if rerr != nil {
		writeRequestError(w, rerr)
		return
	}
	a, ok := s.assigner(w, "наряд")
	if !ok {
		return
	}
	list, err := a.Assignments(r.Context(), k.TenantID, date)
	if err != nil {
		s.opError(w, "assignments", err, CodeNotFound)
		return
	}
	list.Items = slices.DeleteFunc(slices.Clone(list.Items), func(x domain.VehicleAssignment) bool { return x.TenantID != "" && x.TenantID != k.TenantID })
	list.Bindings = slices.DeleteFunc(slices.Clone(list.Bindings), func(x domain.DeviceBinding) bool { return x.TenantID != "" && x.TenantID != k.TenantID })
	if list.Items == nil {
		list.Items = []domain.VehicleAssignment{}
	}
	if list.Bindings == nil {
		list.Bindings = []domain.DeviceBinding{}
	}
	if list.ServiceDate == "" {
		list.ServiceDate = date
	}
	writeJSON(w, http.StatusOK, list)
}

// checkAssignment проверяет тело назначения ТС и возвращает его с
// нормализованными датой, причиной и моментом начала действия в UTC.
func checkAssignment(req AssignmentRequest) (AssignmentRequest, *requestError) {
	date, rerr := parseServiceDate("service_date", req.ServiceDate, false)
	if rerr != nil {
		return req, rerr
	}
	req.ServiceDate = date
	switch {
	case (req.TripID == "") == (req.BlockID == ""):
		return req, badRequest(CodeInvalidParameter, "укажите ровно одно из полей trip_id и block_id")
	case req.TripID != "" && !validRef(req.TripID):
		return req, badRequest(CodeInvalidParameter, "trip_id: от 1 до 512 байт без служебных символов")
	case req.BlockID != "" && !validID(req.BlockID):
		return req, badRequest(CodeInvalidParameter, "block_id: от 1 до 128 символов из [A-Za-z0-9._:-]")
	case !validVehicle(req.VehicleID):
		return req, badRequest(CodeInvalidParameter, "vehicle_id: от 1 до 128 байт без служебных символов, звёздочки и пробелов по краям")
	case req.SuggestionID != "" && !validRef(req.SuggestionID):
		return req, badRequest(CodeInvalidParameter, "suggestion_id: от 1 до 512 байт без служебных символов")
	}
	if req.EffectiveFrom != nil {
		t := req.EffectiveFrom.UTC()
		req.EffectiveFrom = &t
	}
	reason, rerr := cleanReason(req.Reason, true)
	if rerr != nil {
		return req, rerr
	}
	req.Reason = reason
	return req, nil
}

// handleAssign записывает назначение ТС рейсу или выходу от имени ключа
// (диспетчер или инженер) и отвечает 201 с назначением, рейсами,
// пересчитанными автоматически (подмена до окончания рейса), и рейсами,
// ждущими пересчёта человеком (подмена после окончания рейса, решение
// заказчика 4). Источник назначения - роль ключа или SUGGESTION для
// принятого предложения (suggestion_id; предложение должно относиться к
// тем же рейсу, выходу и ТС). Повтор с тем же Idempotency-Key возвращает
// первый ответ. Ошибки: неверное тело - 400 INVALID_JSON,
// INVALID_PARAMETER или REASON_REQUIRED; нет рейса, выхода или предложения
// на дату - 404 TRIP_NOT_FOUND, BLOCK_NOT_FOUND или SUGGESTION_NOT_FOUND;
// ключ идемпотентности с другим телом - 422 IDEMPOTENCY_KEY_REUSED.
func (s *server) handleAssign(w http.ResponseWriter, r *http.Request) {
	k, _ := keyFrom(r.Context())
	var req AssignmentRequest
	if rerr := decodeBody(w, r, &req, false); rerr != nil {
		writeRequestError(w, rerr)
		return
	}
	req, rerr := checkAssignment(req)
	if rerr != nil {
		writeRequestError(w, rerr)
		return
	}
	value, rerr := idempotencyKey(r)
	if rerr != nil {
		writeRequestError(w, rerr)
		return
	}
	a, ok := s.assigner(w, "назначение ТС")
	if !ok {
		return
	}
	s.idempotent(w, r, k, value, "assign", req, func(w http.ResponseWriter) {
		source := domain.AssignmentDispatcher
		if k.Role.canonical() == RoleEngineer {
			source = domain.AssignmentEngineer
		}
		if req.SuggestionID != "" {
			rerr, err := findSuggestion(r.Context(), a, k.TenantID, req)
			if err != nil {
				s.opError(w, "assignment suggestions", err, CodeSuggestionNotFound)
				return
			}
			if rerr != nil {
				writeRequestError(w, rerr)
				return
			}
			source = domain.AssignmentSuggested
		}
		va := domain.VehicleAssignment{TenantID: k.TenantID, ServiceDate: req.ServiceDate, TripID: req.TripID, BlockID: req.BlockID, VehicleID: req.VehicleID, Source: source, Reason: req.Reason}
		if req.EffectiveFrom != nil {
			va.EffectiveFrom = *req.EffectiveFrom
		}
		ch, err := a.Assign(r.Context(), va, actor(k))
		if err != nil {
			notFound := CodeTripNotFound
			if req.BlockID != "" {
				notFound = CodeBlockNotFound
			}
			s.opError(w, "assign", err, notFound)
			return
		}
		ch.Revised, ch.Pending = nonNil(ch.Revised), nonNil(ch.Pending)
		writeJSON(w, http.StatusCreated, ch)
	})
}

// findSuggestion проверяет, что у арендатора tenantID на дату назначения
// есть предложение req.SuggestionID и что оно относится к рейсу (или
// выходу) и ТС назначения. Нет предложения - ошибка запроса 404
// SUGGESTION_NOT_FOUND, другое ТС, рейс или выход - 400 INVALID_PARAMETER;
// второе значение - ошибка ядра.
func findSuggestion(ctx context.Context, a ports.Assigner, tenantID string, req AssignmentRequest) (*requestError, error) {
	list, err := a.AssignmentSuggestions(ctx, tenantID, req.ServiceDate)
	if err != nil {
		return nil, err
	}
	for _, sug := range list {
		if sug.ID != req.SuggestionID || (sug.TenantID != "" && sug.TenantID != tenantID) {
			continue
		}
		if sug.VehicleID != req.VehicleID || (req.TripID != "" && sug.TripID != req.TripID) || (req.BlockID != "" && sug.BlockID != req.BlockID) {
			return badRequest(CodeInvalidParameter, "предложение относится к другому рейсу, выходу или ТС"), nil
		}
		return nil, nil
	}
	return &requestError{status: http.StatusNotFound, code: CodeSuggestionNotFound, message: "предложение не найдено на эту дату обслуживания"}, nil
}

// checkBinding проверяет тело привязки устройства и возвращает привязку
// арендатора tenantID с моментами в UTC.
func checkBinding(req BindingRequest, tenantID string) (domain.DeviceBinding, *requestError) {
	switch {
	case !validVehicle(req.DeviceID):
		return domain.DeviceBinding{}, badRequest(CodeInvalidParameter, "device_id: от 1 до 128 байт без служебных символов, звёздочки и пробелов по краям")
	case !validVehicle(req.VehicleID):
		return domain.DeviceBinding{}, badRequest(CodeInvalidParameter, "vehicle_id: от 1 до 128 байт без служебных символов, звёздочки и пробелов по краям")
	case req.Role != domain.DevicePrimary && req.Role != domain.DeviceSecondary:
		return domain.DeviceBinding{}, badRequest(CodeInvalidParameter, "role: primary или secondary")
	case req.ValidFrom == nil || req.ValidFrom.IsZero():
		return domain.DeviceBinding{}, badRequest(CodeInvalidParameter, "valid_from: обязательное время RFC 3339")
	case req.ValidTo != nil && !req.ValidTo.After(*req.ValidFrom):
		return domain.DeviceBinding{}, badRequest(CodeInvalidParameter, "valid_to должно быть позже valid_from")
	}
	reason, rerr := cleanReason(req.Reason, true)
	if rerr != nil {
		return domain.DeviceBinding{}, rerr
	}
	b := domain.DeviceBinding{TenantID: tenantID, DeviceID: req.DeviceID, VehicleID: req.VehicleID, Role: req.Role, ValidFrom: req.ValidFrom.UTC(), Reason: reason}
	if req.ValidTo != nil {
		b.ValidTo = req.ValidTo.UTC()
	}
	return b, nil
}

// handleBind записывает привязку устройства к ТС от имени инженера и
// отвечает 201 с привязкой и рейсами, получившими новую ревизию. Неверное
// тело - 400 INVALID_JSON, INVALID_PARAMETER или REASON_REQUIRED.
func (s *server) handleBind(w http.ResponseWriter, r *http.Request) {
	k, _ := keyFrom(r.Context())
	var req BindingRequest
	if rerr := decodeBody(w, r, &req, false); rerr != nil {
		writeRequestError(w, rerr)
		return
	}
	b, rerr := checkBinding(req, k.TenantID)
	if rerr != nil {
		writeRequestError(w, rerr)
		return
	}
	a, ok := s.assigner(w, "привязка устройства")
	if !ok {
		return
	}
	ch, err := a.Bind(r.Context(), b, actor(k))
	if err != nil {
		s.opError(w, "bind", err, CodeNotFound)
		return
	}
	ch.Revised = nonNil(ch.Revised)
	writeJSON(w, http.StatusCreated, ch)
}

// handleSuggestions отдаёт предложения ТС по совпадению трека арендатора
// ключа на дату service_date (пусто - текущая дата обслуживания плана,
// которую называет список наряда). Неверная дата - 400 INVALID_PARAMETER.
func (s *server) handleSuggestions(w http.ResponseWriter, r *http.Request) {
	k, _ := keyFrom(r.Context())
	date, rerr := parseServiceDate("service_date", r.URL.Query().Get("service_date"), true)
	if rerr != nil {
		writeRequestError(w, rerr)
		return
	}
	a, ok := s.assigner(w, "предложения ТС")
	if !ok {
		return
	}
	if date == "" {
		list, err := a.Assignments(r.Context(), k.TenantID, "")
		if err != nil {
			s.opError(w, "assignments", err, CodeNotFound)
			return
		}
		date = list.ServiceDate
	}
	items, err := a.AssignmentSuggestions(r.Context(), k.TenantID, date)
	if err != nil {
		s.opError(w, "assignment suggestions", err, CodeNotFound)
		return
	}
	items = slices.DeleteFunc(slices.Clone(items), func(x domain.AssignmentSuggestion) bool { return x.TenantID != "" && x.TenantID != k.TenantID })
	if items == nil {
		items = []domain.AssignmentSuggestion{}
	}
	writeJSON(w, http.StatusOK, AssignmentSuggestionList{ServiceDate: date, Items: items})
}
