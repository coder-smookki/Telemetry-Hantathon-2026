package ports

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"transitlab/internal/domain"
)

// Ошибки операций ролей (ручное решение, пересчёт, зоны помех). Реализации
// оборачивают их подробностями; API переводит их в ответы 400, 404 и 409.
var (
	// ErrNotFound - рейс, зона или другой объект не найден у арендатора:
	// объекты других арендаторов не раскрываются.
	ErrNotFound = errors.New("ports: not found")
	// ErrInvalid - аргументы операции нарушают контракт (пустая причина,
	// итог не PASS и не FAIL, неверные границы времени или зоны).
	ErrInvalid = errors.New("ports: invalid argument")
	// ErrNotEvaluated - у рейса ещё нет ревизии вердикта: ручное решение
	// принимается только по рассчитанному рейсу.
	ErrNotEvaluated = errors.New("ports: trip has no evaluated revision")
	// ErrNoDecision - у рейса нет действующего ручного решения.
	ErrNoDecision = errors.New("ports: trip has no manual decision")
)

// Actor - исполнитель действия: идентификатор ключа доступа (имя ключа или
// отпечаток его значения, но не само значение) и роль ключа.
type Actor struct {
	ID   string `json:"id"`
	Role string `json:"role"`
}

// Действия журнала аудита: ручное решение и его отмена, добавление и
// снятие зоны помех, пересчёт рейса и интервала, загрузка истории и отказ
// в доступе ключу арендатора (роль не разрешает действие, ключ закреплён
// за другим источником или устройство не зарегистрировано за источником
// ключа; значение ключа в запись не попадает).
const (
	AuditDecisionSet    = "decision.set"
	AuditDecisionRevoke = "decision.revoke"
	AuditZoneAdd        = "zone.add"
	AuditZoneRemove     = "zone.remove"
	AuditRecomputeTrip  = "recompute.trip"
	AuditRecomputeRange = "recompute.range"
	AuditHistoryReload  = "history.reload"
	AuditAccessDenied   = "access.denied"
)

// AuditRecord - запись журнала аудита: кто (Actor, Role), что (Action) и
// когда (At) сделал с рейсом, зоной помех или историей арендатора. Seq -
// номер записи в хранилище (растёт с каждой записью). Для ручного решения
// Result - принятый итог, Reason - причина, Revision - созданная ревизия;
// для пересчёта From и To - границы интервала, Revised - рейсы с новой
// ревизией; для загрузки истории SourceID - источник, Detail - итог приёма.
type AuditRecord struct {
	Seq      int64      `json:"seq"`
	TenantID string     `json:"tenant_id"`
	At       time.Time  `json:"at"`
	Actor    string     `json:"actor"`
	Role     string     `json:"role"`
	Action   string     `json:"action"`
	TripID   string     `json:"trip_id,omitempty"`
	ZoneID   string     `json:"zone_id,omitempty"`
	SourceID string     `json:"source_id,omitempty"`
	From     *time.Time `json:"from,omitempty"`
	To       *time.Time `json:"to,omitempty"`
	Result   string     `json:"result,omitempty"`
	Reason   string     `json:"reason,omitempty"`
	Revision int        `json:"revision,omitempty"`
	Revised  []string   `json:"revised,omitempty"`
	Detail   string     `json:"detail,omitempty"`
}

// Clean возвращает копию записи, в строковых полях которой управляющие
// символы, кроме перевода строки и табуляции (в том числе NUL из пути
// запроса вида %00), и недопустимые байты UTF-8 заменены на U+FFFD: NUL не
// принимает PostgreSQL (text и jsonb), а запись аудита не должна теряться
// из-за содержимого запроса.
func (r AuditRecord) Clean() AuditRecord {
	for _, f := range []*string{&r.TenantID, &r.Actor, &r.Role, &r.Action, &r.TripID, &r.ZoneID, &r.SourceID, &r.Result, &r.Reason, &r.Detail} {
		*f = cleanText(*f)
	}
	if r.Revised != nil {
		out := make([]string, len(r.Revised))
		for i, v := range r.Revised {
			out[i] = cleanText(v)
		}
		r.Revised = out
	}
	return r
}

// cleanText заменяет управляющие символы, кроме перевода строки и
// табуляции, и недопустимые байты UTF-8 строки на U+FFFD.
func cleanText(s string) string {
	bad := func(c rune) bool { return unicode.IsControl(c) && c != '\n' && c != '\t' }
	ok := utf8.ValidString(s)
	for _, c := range s {
		if !ok || bad(c) {
			ok = false
			break
		}
	}
	if ok {
		return s
	}
	var b strings.Builder
	for _, c := range strings.ToValidUTF8(s, "\uFFFD") {
		if bad(c) {
			c = utf8.RuneError
		}
		b.WriteRune(c)
	}
	return b.String()
}

// AuditQuery - отбор записей журнала аудита: At в [From, To] (нулевая
// граница не ограничивает), действие Action, рейс TripID и зона ZoneID
// (пусто - любые), записи с Seq больше AfterSeq и (если BeforeSeq больше
// нуля) меньше BeforeSeq, не больше Limit записей (0 - без предела).
// Newest - порядок от новых записей к старым: тогда Limit отбирает самые
// новые записи, а продолжение - BeforeSeq последней полученной.
type AuditQuery struct {
	From      time.Time
	To        time.Time
	Action    string
	TripID    string
	ZoneID    string
	AfterSeq  int64
	BeforeSeq int64
	Limit     int
	Newest    bool
}

// Match сообщает, удовлетворяет ли запись r условиям отбора, кроме Limit и
// порядка.
func (q AuditQuery) Match(r AuditRecord) bool {
	switch {
	case r.Seq <= q.AfterSeq:
		return false
	case q.BeforeSeq > 0 && r.Seq >= q.BeforeSeq:
		return false
	case q.ZoneID != "" && r.ZoneID != q.ZoneID:
		return false
	case !q.From.IsZero() && r.At.Before(q.From):
		return false
	case !q.To.IsZero() && r.At.After(q.To):
		return false
	case q.Action != "" && r.Action != q.Action:
		return false
	case q.TripID != "" && r.TripID != q.TripID:
		return false
	}
	return true
}

// AuditLog - неизменяемый журнал аудита действий ролей.
type AuditLog interface {
	// AppendAudit сохраняет запись (с управляющими символами строк,
	// заменёнными по AuditRecord.Clean) и возвращает её с присвоенным Seq.
	// Пустые TenantID, Actor или Action - ошибка.
	AppendAudit(ctx context.Context, rec AuditRecord) (AuditRecord, error)
	// Audit возвращает записи арендатора tenantID, удовлетворяющие q, по
	// возрастанию Seq или, при q.Newest, по убыванию.
	Audit(ctx context.Context, tenantID string, q AuditQuery) ([]AuditRecord, error)
}

// ZoneStore - хранилище зон помех ГЛОНАСС/GPS, заданных диспетчером.
// Удалённая зона не возвращается Zones, но остаётся в хранилище для
// разбора (кто и когда её снял). Истёкшая зона (To в прошлом) остаётся
// действующей записью для истории: в предел числа зон она не входит.
type ZoneStore interface {
	// AddZone сохраняет зону z. Повтор идентификатора у арендатора - ошибка.
	AddZone(ctx context.Context, z domain.InterferenceZone) error
	// RemoveZone снимает действующую зону zoneID арендатора tenantID от
	// имени by в момент at и возвращает её; второе значение false, если
	// действующей зоны с таким идентификатором нет.
	RemoveZone(ctx context.Context, tenantID, zoneID, by string, at time.Time) (domain.InterferenceZone, bool, error)
	// Zones возвращает действующие зоны арендатора по возрастанию
	// (CreatedAt, ID).
	Zones(ctx context.Context, tenantID string) ([]domain.InterferenceZone, error)
}

// BeaconStore - история посещений остановок по Bluetooth-маякам.
type BeaconStore interface {
	// AddVisit сохраняет посещение v, если его ключ (TenantID, SourceID,
	// DeviceID, BeaconID, EventTime) новый, и возвращает true; повтор ключа
	// ничего не меняет и возвращает false.
	AddVisit(ctx context.Context, v domain.StopBeaconVisit) (bool, error)
	// Visits возвращает посещения устройства арендатора с EventTime в
	// [from, to] по возрастанию (EventTime, BeaconID, SourceID).
	Visits(ctx context.Context, tenantID, deviceID string, from, to time.Time) ([]domain.StopBeaconVisit, error)
}

// RecomputeResult - итог пересчёта по запросу инженера: рейсы, которые
// пересчитаны по сохранённой истории (Trips), и рейсы, получившие новую
// ревизию (Revised), по возрастанию идентификатора.
type RecomputeResult struct {
	Trips   []string `json:"trips"`
	Revised []string `json:"revised"`
}

// SummaryCounts - счётчики сводки рейсов: всего, зачтено (PASS), не
// зачтено (FAIL), без итога (UNKNOWN, в том числе ещё не начатые),
// запланировано без ревизий, предварительных и окончательных решений,
// подтверждённых сходов с маршрута и действующих ручных решений.
type SummaryCounts struct {
	Trips           int `json:"trips"`
	Passed          int `json:"passed"`
	Failed          int `json:"failed"`
	Unknown         int `json:"unknown"`
	Scheduled       int `json:"scheduled"`
	Provisional     int `json:"provisional"`
	Final           int `json:"final"`
	Deviations      int `json:"deviations"`
	ManualDecisions int `json:"manual_decisions"`
}

// RouteSummary - сводка рейсов одного маршрута (номер маршрута плана).
type RouteSummary struct {
	RouteNumber string `json:"route_number"`
	SummaryCounts
}

// DaySummary - сводка рейсов арендатора за дату обслуживания Date
// (YYYY-MM-DD в часовом поясе плана) по последним ревизиям: общие
// счётчики и счётчики по маршрутам по возрастанию номера. Сводка только
// для просмотра (руководитель, представитель администрации).
type DaySummary struct {
	TenantID string `json:"tenant_id"`
	Date     string `json:"date"`
	SummaryCounts
	Routes      []RouteSummary `json:"routes"`
	GeneratedAt time.Time      `json:"generated_at"`
}

// ZoneSuggestion - предложенная ядром зона помех (групповая подмена
// ГЛОНАСС/GPS: несколько ТС одновременно в одном месте вдали от своих
// маршрутов). Предложение не влияет на вердикты, пока диспетчер не
// подтвердит его как зону (вид group_spoof). Devices - устройства с такими
// точками, TripIDs - их рейсы, Points - число точек, Note - пояснение для
// диспетчера.
type ZoneSuggestion struct {
	Zone    domain.InterferenceZone `json:"zone"`
	Devices []string                `json:"devices"`
	TripIDs []string                `json:"trip_ids"`
	Points  int                     `json:"points"`
	Note    string                  `json:"note,omitempty"`
}
