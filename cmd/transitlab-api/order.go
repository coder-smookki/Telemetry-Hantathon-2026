package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"transitlab/internal/domain"
	"transitlab/internal/ports"
)

// orderReason - причина записи наряда, если в файле она не задана.
const orderReason = "суточный наряд"

// orderActor - исполнитель загрузки файла наряда в журнале аудита: файл
// загружает администратор (роль инженера), а не ключ API.
var orderActor = ports.Actor{ID: "order-file", Role: "engineer"}

// orderFile - файл суточного наряда (решение заказчика 4, бэклог 3): дата
// обслуживания по умолчанию, назначения ТС рейсам или выходам и привязки
// бортовых устройств к ТС в схеме domain (идентификаторы, авторы и время
// записи назначает ядро).
type orderFile struct {
	ServiceDate string                     `json:"service_date"`
	Assignments []domain.VehicleAssignment `json:"assignments"`
	Bindings    []domain.DeviceBinding     `json:"bindings"`
}

// orderResult - итог загрузки наряда: записанные и пропущенные (уже
// действующие) назначения и привязки, рейсы с новой ревизией и рейсы,
// получившие ожидающие данные ASSIGNMENT_AFTER_TRIP (подмена после
// окончания рейса применяется только пересчётом по действию человека).
type orderResult struct {
	Assigned, SkippedAssignments int
	Bound, SkippedBindings       int
	Revised, Pending             []string
}

// readOrder читает файл наряда path. Ошибка errConfig - JSON не
// разбирается или в файле нет ни назначений, ни привязок.
func readOrder(path string) (orderFile, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return orderFile{}, err
	}
	var o orderFile
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&o); err != nil {
		return orderFile{}, fmt.Errorf("%w: %s: %v", errConfig, path, err)
	}
	if len(o.Assignments) == 0 && len(o.Bindings) == 0 {
		return orderFile{}, fmt.Errorf("%w: %s: the order has no assignments and no bindings", errConfig, path)
	}
	return o, nil
}

// loadOrder загружает наряд o арендатора tenant через назначение ТС ядра
// (ports.Assigner) от имени orderActor: так записи попадают в журнал
// аудита, а правила решения заказчика 4 (подмена до окончания рейса -
// автоматический пересчёт, после - ожидающие данные) действуют так же, как
// для диспетчера. Запись, которая уже действует в хранилище наряда store
// (привязка с теми же устройством, ТС, ролью и периодом; последнее
// назначение цели с тем же ТС и началом действия), пропускается, поэтому
// повторная загрузка того же файла при перезапуске ничего не меняет.
// Пустая причина - orderReason, пустой источник назначения - ORDER, пустая
// дата назначения - дата файла. Ошибка errConfig - ядро не поддерживает
// назначение ТС; ошибки ядра (неизвестный рейс, неверные поля)
// возвращаются с номером записи.
func loadOrder(ctx context.Context, eng ports.Engine, store ports.AssignmentStore, tenant string, o orderFile) (orderResult, error) {
	res := orderResult{Revised: []string{}, Pending: []string{}}
	asg, ok := eng.(ports.Assigner)
	if !ok || store == nil {
		return res, fmt.Errorf("%w: the engine does not support vehicle assignments", errConfig)
	}
	for i, b := range o.Bindings {
		if strings.TrimSpace(b.Reason) == "" {
			b.Reason = orderReason
		}
		b.TenantID = tenant
		known, err := bindingKnown(ctx, store, tenant, b)
		if err != nil {
			return res, err
		}
		if known {
			res.SkippedBindings++
			continue
		}
		ch, err := asg.Bind(ctx, b, orderActor)
		if err != nil {
			return res, fmt.Errorf("order binding %d (%s -> %s): %w", i+1, b.DeviceID, b.VehicleID, err)
		}
		res.Bound++
		res.Revised = append(res.Revised, ch.Revised...)
	}
	for i, a := range o.Assignments {
		if a.ServiceDate == "" {
			a.ServiceDate = o.ServiceDate
		}
		if strings.TrimSpace(a.Reason) == "" {
			a.Reason = orderReason
		}
		if a.Source == "" {
			a.Source = domain.AssignmentOrder
		}
		a.TenantID = tenant
		current, err := assignmentCurrent(ctx, store, tenant, a)
		if err != nil {
			return res, err
		}
		if current {
			res.SkippedAssignments++
			continue
		}
		ch, err := asg.Assign(ctx, a, orderActor)
		if err != nil {
			return res, fmt.Errorf("order assignment %d (%s%s -> %s): %w", i+1, a.TripID, a.BlockID, a.VehicleID, err)
		}
		res.Assigned++
		res.Revised = append(res.Revised, ch.Revised...)
		res.Pending = append(res.Pending, ch.Pending...)
	}
	return res, nil
}

// bindingKnown сообщает, есть ли в хранилище store привязка арендатора с
// теми же устройством, ТС, ролью (пустая - primary) и периодом действия,
// что у b.
func bindingKnown(ctx context.Context, store ports.AssignmentStore, tenant string, b domain.DeviceBinding) (bool, error) {
	role := b.Role
	if role == "" {
		role = domain.DevicePrimary
	}
	list, err := store.Bindings(ctx, tenant, ports.AssignmentQuery{DeviceID: strings.TrimSpace(b.DeviceID)})
	if err != nil {
		return false, err
	}
	for _, x := range list {
		if x.VehicleID == strings.TrimSpace(b.VehicleID) && x.Role == role && x.ValidFrom.Equal(b.ValidFrom) && x.ValidTo.Equal(b.ValidTo) {
			return true, nil
		}
	}
	return false, nil
}

// assignmentCurrent сообщает, что последнее назначение цели a (рейс или
// выход на дату) в хранилище store уже задаёт то же ТС с тем же началом
// действия.
func assignmentCurrent(ctx context.Context, store ports.AssignmentStore, tenant string, a domain.VehicleAssignment) (bool, error) {
	list, err := store.Assignments(ctx, tenant, ports.AssignmentQuery{
		ServiceDate: a.ServiceDate, TripID: strings.TrimSpace(a.TripID), BlockID: strings.TrimSpace(a.BlockID)})
	if err != nil || len(list) == 0 {
		return false, err
	}
	last := list[len(list)-1]
	return last.VehicleID == strings.TrimSpace(a.VehicleID) && last.EffectiveFrom.Equal(a.EffectiveFrom), nil
}
