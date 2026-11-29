package engine

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/geo"
	"transitlab/internal/policy"
	"transitlab/internal/ports"
	"transitlab/internal/routecontrol"
)

// Пределы операций ролей: наибольший интервал пересчёта по запросу
// инженера и наибольшая длительность зоны помех; радиус зоны помех в
// метрах; наибольшее число действующих зон помех одного арендатора
// (каждая зона проверяется при каждом пересчёте рейса, поэтому их число
// ограничено, как и любой ресурс, который создаёт клиент API).
const (
	maxRecomputeSpan = 31 * 24 * time.Hour
	maxZoneSpan      = 31 * 24 * time.Hour
	minZoneRadiusM   = 10.0
	maxZoneRadiusM   = 100_000.0
	maxActiveZones   = 500
)

// auditTimeout - срок записи аудита после изменения состояния. Запись идёт
// с контекстом, который не отменяется вместе с запросом: изменение уже в
// силе, и закрытая вкладка или истёкший срок запроса не должны оставить
// его без записи о том, кто и когда его сделал.
const auditTimeout = 5 * time.Second

// suggestionTTL - срок, в течение которого предложения зон групповой
// подмены берутся из кэша, а не считаются заново: обнаружение читает
// историю всех рейсов за spoofLookback, и частые обновления экрана «Зоны»
// не должны повторять этот расчёт.
const suggestionTTL = 30 * time.Second

// Decide реализует ports.Engine. Ревизия ручного решения строится из
// последней ревизии рейса, а не из нового расчёта: автоматическое
// содержание не меняется, итог заменяется решением диспетчера.
//
// Правила волны 5 (решение заказчика 3, бэклог 2): вид решения (пусто - по
// итогу; TRIP_CANCELLED требует итога FAIL, TRIP_CREDIT - PASS, TRIP_FAIL -
// FAIL); d.BaseRevision > 0 - ревизия, которую видел диспетчер: если
// последняя ревизия другая, решение не принимается (ErrRevisionChanged, без
// автоматического повтора), а без неё базой становится последняя ревизия;
// охват d.Scope - нарушения базовой ревизии, которые рассмотрел диспетчер
// (идентификаторы событий; пусто - все нарушения; событие не из нарушений
// базовой ревизии - ErrInvalid); в решение записываются базовая ревизия и
// её автоматический итог. Новое решение снимает состояние «нужно повторное
// решение». Повтор того же решения (тот же исполнитель, вид, итог, причина
// и охват на ту же базу) новой ревизии не создаёт и возвращает ревизию
// решения; повтор с тем же d.IdempotencyKey и тем же содержанием
// возвращает первую ревизию, с другим содержанием - ErrIdempotencyConflict.
// Оба повтора дописывают запись decision.set, если первая попытка
// сохранила ревизию, но не записала аудит (повтор после сбоя: веб-клиент
// всегда передаёт ключ, R5-05).
// Запись идёт через compare-and-swap цепочки ревизий, поэтому решение,
// принятое в одном процессе, не теряется при пересчёте в другом: пересчёт
// читает последнюю ревизию и сохраняет её ручное решение.
func (e *Engine) Decide(ctx context.Context, d domain.ManualDecision, actor ports.Actor) (domain.Verdict, error) {
	if err := e.ownTrip(d.TenantID, d.TripID); err != nil {
		return domain.Verdict{}, err
	}
	if err := policy.ValidateManual(d); err != nil {
		return domain.Verdict{}, fmt.Errorf("%w: итог ручного решения - PASS или FAIL с непустой причиной", ports.ErrInvalid)
	}
	if err := validKind(d); err != nil {
		return domain.Verdict{}, err
	}
	reason, ok := cleanReason(d.Reason)
	if !ok {
		return domain.Verdict{}, fmt.Errorf("%w: причина - от 1 до %d печатных символов (переводы строк и табуляция допустимы)", ports.ErrInvalid, maxReasonRunes)
	}
	if actor.ID == "" {
		return domain.Verdict{}, fmt.Errorf("%w: не указан исполнитель", ports.ErrInvalid)
	}
	d.Reason, d.DecidedBy, d.DecidedAt = reason, actor.ID, e.clock().UTC()
	lk := e.tripLock(d.TripID)
	lk.Lock()
	defer lk.Unlock()
	latest, had, err := e.revs.Latest(ctx, e.tenant, d.TripID)
	if err != nil {
		return domain.Verdict{}, err
	}
	if !had {
		return domain.Verdict{}, fmt.Errorf("%w: trip %s", ports.ErrNotEvaluated, d.TripID)
	}
	rec := ports.AuditRecord{
		TenantID: e.tenant, Actor: actor.ID, Role: actor.Role, Action: ports.AuditDecisionSet,
		TripID: d.TripID, Result: string(d.Result), Reason: reason,
	}
	if d.IdempotencyKey != "" {
		v, found, err := e.idempotentDecision(ctx, d)
		if err != nil {
			return domain.Verdict{}, err
		}
		if found {
			rec.Revision = v.Revision
			rec.Detail = decisionDetail(*v.Manual)
			return v, e.repairRevisionAudit(ctx, rec)
		}
	}
	if repeatsDecision(latest, d) {
		rec.Revision = latest.Revision
		return e.stamp(latest), e.repairDecisionAudit(ctx, rec)
	}
	if d.BaseRevision > 0 && d.BaseRevision != latest.Revision {
		return domain.Verdict{}, fmt.Errorf("%w: trip %s: latest revision %d, decision taken on %d", ports.ErrRevisionChanged, d.TripID, latest.Revision, d.BaseRevision)
	}
	base := automatic(latest)
	scope, err := decisionScope(base, d.Scope)
	if err != nil {
		return domain.Verdict{}, err
	}
	d.Scope, d.BaseRevision, d.BaseAutoResult = scope, latest.Revision, base.Result
	w := withManual(base, d)
	w.EvaluatedAt = d.DecidedAt
	w.Actor = actor.ID
	w.ChangeReason = manualTrigger(d) + ": " + reason
	saved, err := e.revs.Commit(ctx, w, latest.Revision)
	if retryable(err) {
		return domain.Verdict{}, fmt.Errorf("%w: trip %s changed while the decision was recorded: %v", ports.ErrRevisionChanged, d.TripID, err)
	}
	if err != nil {
		return domain.Verdict{}, err
	}
	notes := append([]ports.Notification{revisedNote(saved, ports.SignificanceMajor)}, e.resolveDecisionAlert(d.TripID, d.DecidedAt)...)
	e.publish(notes)
	rec.Revision = saved.Revision
	rec.Detail = decisionDetail(d)
	_, err = e.recordChange(ctx, rec)
	return e.stamp(saved), err
}

// validKind проверяет вид ручного решения d: пустой (по итогу),
// TRIP_CREDIT с итогом PASS, TRIP_FAIL или TRIP_CANCELLED с итогом FAIL.
func validKind(d domain.ManualDecision) error {
	switch d.Kind {
	case "":
		return nil
	case domain.DecisionCredit:
		if d.Result == domain.TriPass {
			return nil
		}
	case domain.DecisionFail, domain.DecisionCancel:
		if d.Result == domain.TriFail {
			return nil
		}
	default:
		return fmt.Errorf("%w: вид решения - %s, %s или %s", ports.ErrInvalid, domain.DecisionCredit, domain.DecisionFail, domain.DecisionCancel)
	}
	return fmt.Errorf("%w: вид решения %s не совпадает с итогом %s", ports.ErrInvalid, d.Kind, d.Result)
}

// decisionScope возвращает охват решения по нарушениям вердикта base:
// пустой запрос - все нарушения, иначе запрошенные события с их типами;
// событие не из нарушений base - ErrInvalid.
func decisionScope(base domain.Verdict, req domain.EventScope) (domain.EventScope, error) {
	all := domain.EventScope{}
	for _, ev := range base.Violations {
		all[ev.ID] = ev.Type
	}
	if len(req) == 0 {
		if len(all) == 0 {
			return nil, nil
		}
		return all, nil
	}
	out := domain.EventScope{}
	for _, id := range scopeIDs(req) {
		typ, ok := all[id]
		if !ok {
			return nil, fmt.Errorf("%w: событие %s не входит в нарушения ревизии %d", ports.ErrInvalid, id, base.Revision)
		}
		out[id] = typ
	}
	return out, nil
}

// repeatsDecision сообщает, что решение d повторяет действующее решение
// последней ревизии latest: тот же исполнитель, вид, итог, причина и охват
// (охват запроса пуст или совпадает), база не задана или равна базе
// действующего решения, и повторное решение не требуется.
func repeatsDecision(latest domain.Verdict, d domain.ManualDecision) bool {
	m := latest.Manual
	if m == nil || !latest.NeedsDecision.Since.IsZero() {
		return false
	}
	if d.BaseRevision != 0 && d.BaseRevision != m.BaseRevision {
		return false
	}
	if len(d.Scope) > 0 && !slices.Equal(scopeIDs(d.Scope), scopeIDs(m.Scope)) {
		return false
	}
	return m.EffectiveKind() == d.EffectiveKind() && m.Result == d.Result && m.Reason == d.Reason && m.DecidedBy == d.DecidedBy
}

// idempotentDecision ищет в цепочке ревизий рейса решение с ключом
// d.IdempotencyKey того же исполнителя: то же содержание (вид, итог,
// причина, охват, база) - первая ревизия этого решения (found); другое -
// ErrIdempotencyConflict; не найдено - found = false.
func (e *Engine) idempotentDecision(ctx context.Context, d domain.ManualDecision) (domain.Verdict, bool, error) {
	hist, err := e.revs.History(ctx, e.tenant, d.TripID)
	if err != nil {
		return domain.Verdict{}, false, err
	}
	for _, v := range hist {
		m := v.Manual
		if m == nil || m.IdempotencyKey != d.IdempotencyKey || m.DecidedBy != d.DecidedBy {
			continue
		}
		same := m.EffectiveKind() == d.EffectiveKind() && m.Result == d.Result && m.Reason == d.Reason &&
			(d.BaseRevision == 0 || d.BaseRevision == m.BaseRevision) &&
			(len(d.Scope) == 0 || slices.Equal(scopeIDs(d.Scope), scopeIDs(m.Scope)))
		if !same {
			return domain.Verdict{}, true, fmt.Errorf("%w: key %s", ports.ErrIdempotencyConflict, d.IdempotencyKey)
		}
		return e.stamp(v), true, nil
	}
	return domain.Verdict{}, false, nil
}

// decisionDetail - пояснение записи аудита ручного решения: вид, база и
// охват.
func decisionDetail(d domain.ManualDecision) string {
	return fmt.Sprintf("kind=%s base_revision=%d scope=%s", d.EffectiveKind(), d.BaseRevision, strings.Join(scopeIDs(d.Scope), ","))
}

// RevokeDecision реализует ports.Engine: новая ревизия строится из
// последней снятием ручного решения, итог возвращается к автоматическому,
// состояние «нужно повторное решение» снимается (RevokeDecisionAt без
// проверки ревизии).
func (e *Engine) RevokeDecision(ctx context.Context, tenantID, tripID string, actor ports.Actor) (domain.Verdict, error) {
	return e.RevokeDecisionAt(ctx, tenantID, tripID, 0, actor)
}

// RevokeDecisionAt реализует ports.DecisionRevoker: отмена ручного решения,
// если последняя ревизия рейса - expected (0 - без проверки), иначе
// ErrRevisionChanged (product-03, R5-09). Повтор отмены тем же исполнителем
// (последняя ревизия - его отмена, заменившая ревизию expected) новой
// ревизии не создаёт и дописывает пропавшую запись аудита decision.revoke.
func (e *Engine) RevokeDecisionAt(ctx context.Context, tenantID, tripID string, expected int, actor ports.Actor) (domain.Verdict, error) {
	if err := e.ownTrip(tenantID, tripID); err != nil {
		return domain.Verdict{}, err
	}
	if actor.ID == "" {
		return domain.Verdict{}, fmt.Errorf("%w: не указан исполнитель", ports.ErrInvalid)
	}
	if expected < 0 {
		return domain.Verdict{}, fmt.Errorf("%w: номер ревизии не меньше 1", ports.ErrInvalid)
	}
	lk := e.tripLock(tripID)
	lk.Lock()
	defer lk.Unlock()
	for attempt := 0; ; attempt++ {
		latest, had, err := e.revs.Latest(ctx, e.tenant, tripID)
		if err != nil {
			return domain.Verdict{}, err
		}
		repeat := expected == 0 || (latest.Supersedes != nil && *latest.Supersedes == expected)
		if had && latest.Manual == nil && strings.HasPrefix(latest.ChangeReason, triggerManualRevoke) && latest.Actor == actor.ID && repeat {
			missing, err := e.decisionAuditMissing(ctx, ports.AuditRecord{TenantID: e.tenant, Actor: actor.ID, Action: ports.AuditDecisionRevoke, TripID: tripID})
			if err != nil {
				return domain.Verdict{}, err
			}
			if missing {
				_, err := e.recordChange(ctx, ports.AuditRecord{
					TenantID: e.tenant, Actor: actor.ID, Role: actor.Role, Action: ports.AuditDecisionRevoke,
					TripID: tripID, Revision: latest.Revision, Detail: auditRepairNote,
				})
				return e.stamp(latest), err
			}
			if expected > 0 {
				return e.stamp(latest), nil
			}
		}
		if had && expected > 0 && latest.Revision != expected {
			return domain.Verdict{}, fmt.Errorf("%w: trip %s: latest revision %d, revocation requested on %d", ports.ErrRevisionChanged, tripID, latest.Revision, expected)
		}
		if !had || latest.Manual == nil {
			return domain.Verdict{}, fmt.Errorf("%w: trip %s", ports.ErrNoDecision, tripID)
		}
		prev := *latest.Manual
		w := automatic(latest)
		w.EvaluatedAt = e.clock().UTC()
		w.Actor = actor.ID
		w.ChangeReason = triggerManualRevoke + ": " + strings.Join(changeList(latest, w), "; ")
		saved, err := e.revs.Commit(ctx, w, latest.Revision)
		if retryable(err) && expected > 0 {
			return domain.Verdict{}, fmt.Errorf("%w: trip %s changed while the revocation was recorded: %v", ports.ErrRevisionChanged, tripID, err)
		}
		if retryable(err) && attempt+1 < commitAttempts {
			continue
		}
		if err != nil {
			return domain.Verdict{}, err
		}
		e.publish(append([]ports.Notification{revisedNote(saved, ports.SignificanceMajor)}, e.resolveDecisionAlert(tripID, w.EvaluatedAt)...))
		_, err = e.recordChange(ctx, ports.AuditRecord{
			TenantID: e.tenant, Actor: actor.ID, Role: actor.Role, Action: ports.AuditDecisionRevoke,
			TripID: tripID, Result: string(prev.Result), Reason: prev.Reason, Revision: saved.Revision,
		})
		return e.stamp(saved), err
	}
}

// RecomputeTrip реализует ports.Engine: пересчёт рейса по запросу человека
// по полной сохранённой истории с правилами окон пересчёта
// (RecomputeTripAs без причины); ревизия создаётся, только если изменилось
// каноническое содержание решения или применены ожидающие данные. Рейс без
// ревизий и без наблюдений, ещё не завершённый, остаётся без ревизии:
// пересчёт не начинает рейс, который не выполнялся.
func (e *Engine) RecomputeTrip(ctx context.Context, tenantID, tripID string, actor ports.Actor) (domain.Verdict, bool, error) {
	out, err := e.RecomputeTripAs(ctx, ports.TripRecomputeRequest{TenantID: tenantID, TripID: tripID}, actor)
	if err != nil {
		return domain.Verdict{}, false, err
	}
	return out.Verdict, out.Revised, nil
}

// RecomputeRange реализует ports.Engine: пересчитываются рейсы плана, окна
// назначения которых пересекают [from, to] (RecomputeRangeAs без причины:
// рейсы после горизонта исправлений пропускаются). Интервал должен быть
// непустым и не длиннее maxRecomputeSpan.
func (e *Engine) RecomputeRange(ctx context.Context, tenantID string, from, to time.Time, actor ports.Actor) (ports.RecomputeResult, error) {
	return e.RecomputeRangeAs(ctx, tenantID, from, to, "", actor)
}

// recomputeMarked отмечает рейсы ids причиной m, пересчитывает все
// отмеченные рейсы и ждёт окончания пересчёта именно этих рейсов (settle),
// затем публикует уведомления. Возвращает рейсы с новой ревизией по
// возрастанию идентификатора.
func (e *Engine) recomputeMarked(ctx context.Context, ids []string, m dirtyMark) ([]string, error) {
	marked := map[string]bool{}
	e.mu.Lock()
	for _, id := range ids {
		if _, ok := e.trips[id]; ok {
			e.dirty[id] = e.dirty[id].merge(m)
			marked[id] = true
		}
	}
	e.mu.Unlock()
	revised, notes, err := e.recomputeDirty(ctx)
	if err == nil {
		more, moreNotes, serr := e.settle(ctx, marked)
		revised, notes, err = append(revised, more...), append(notes, moreNotes...), serr
	}
	e.publish(notes)
	sort.Strings(revised)
	return slices.Compact(revised), err
}

// ownTrip проверяет, что рейс tripID есть в плане арендатора tenantID;
// иначе возвращает ErrNotFound (рейсы других арендаторов не раскрываются).
func (e *Engine) ownTrip(tenantID, tripID string) error {
	if _, ok := e.trips[tripID]; !ok || tenantID != e.tenant {
		return fmt.Errorf("%w: trip %s", ports.ErrNotFound, tripID)
	}
	return nil
}

// Summary реализует ports.Engine: рейсы даты обслуживания (дата
// обслуживания рейса в поясе плана) считаются по последним ревизиям;
// сходы - подтверждённые нарушения OFF_ROUTE, объезды по одометру
// ODOMETER_DETOUR и пропуски участка SECTION_SKIPPED (недоезд до конечной
// ROUTE_NOT_COMPLETED - не сход и не считается), ручные решения - ревизии с
// действующим решением диспетчера. Каждый рейс попадает ровно в одну
// корзину сводки (ports.SummaryBucket, product-06 и product-07); отдельно
// считаются рейсы с ожидающими данными и рейсы, где нужно повторное
// решение. Арендатор без плана получает пустую сводку.
func (e *Engine) Summary(ctx context.Context, tenantID, date string) (ports.DaySummary, error) {
	now := e.clock().UTC()
	if date == "" {
		date = domain.ServiceDateOf(now, e.loc, e.plan.ServiceDayStartS)
	}
	if _, err := time.Parse(time.DateOnly, date); err != nil {
		return ports.DaySummary{}, fmt.Errorf("%w: дата сводки должна быть в формате ГГГГ-ММ-ДД", ports.ErrInvalid)
	}
	out := ports.DaySummary{TenantID: tenantID, Date: date, Routes: []ports.RouteSummary{}, GeneratedAt: now}
	if tenantID != e.tenant {
		return out, nil
	}
	routes := map[string]*ports.RouteSummary{}
	for _, id := range e.order {
		t := e.trips[id]
		if e.dates[id] != date {
			continue
		}
		v, had, err := e.revs.Latest(ctx, e.tenant, id)
		if err != nil {
			return ports.DaySummary{}, err
		}
		route := e.patterns[t.PatternID].RouteNumber
		if route == "" {
			route = t.PatternID
		}
		r := routes[route]
		if r == nil {
			r = &ports.RouteSummary{RouteNumber: route}
			routes[route] = r
		}
		ts := tripStatus{v: v, had: had, bucket: e.bucket(t, v, had, now), pending: e.livePending(id, now).Count > 0}
		countTrip(&out.SummaryCounts, ts)
		countTrip(&r.SummaryCounts, ts)
	}
	for _, r := range routes {
		out.Routes = append(out.Routes, *r)
	}
	sort.Slice(out.Routes, func(i, j int) bool { return out.Routes[i].RouteNumber < out.Routes[j].RouteNumber })
	return out, nil
}

// tripStatus - состояние рейса для счётчиков сводки: последняя ревизия (had
// = false - ревизий нет), корзина и признак ожидающих данных.
type tripStatus struct {
	v       domain.Verdict
	had     bool
	bucket  ports.SummaryBucket
	pending bool
}

// bucket возвращает корзину сводки рейса t с последней ревизией v (had =
// false - ревизий нет) на момент now: без ревизии - не начат вовремя или
// не начат по плановому началу, с ревизией - ports.BucketOf.
func (e *Engine) bucket(t domain.TripInstance, v domain.Verdict, had bool, now time.Time) ports.SummaryBucket {
	switch {
	case !had && !now.Before(t.PlannedStart.Add(e.noShow)):
		return ports.BucketNoShow
	case !had:
		return ports.BucketNotStarted
	}
	return ports.BucketOf(v)
}

// countTrip добавляет к счётчикам c рейс в состоянии s.
func countTrip(c *ports.SummaryCounts, s tripStatus) {
	c.Trips++
	switch s.bucket {
	case ports.BucketCancelled:
		c.Cancelled++
	case ports.BucketCreditedManual:
		c.CreditedManual++
	case ports.BucketFailedManual:
		c.FailedManual++
	case ports.BucketCreditedAuto:
		c.CreditedAuto++
	case ports.BucketFailedProven:
		c.FailedProven++
	case ports.BucketFailedConfig:
		c.FailedConfig++
	case ports.BucketFailedData:
		c.FailedData++
	case ports.BucketInProgress:
		c.InProgress++
	case ports.BucketNoShow:
		c.NoShow++
	case ports.BucketNotStarted:
		c.NotStarted++
	}
	if s.pending {
		c.PendingData++
	}
	if !s.had {
		c.Scheduled++
		c.Unknown++
		return
	}
	v := s.v
	switch v.Result {
	case domain.TriPass:
		c.Passed++
	case domain.TriFail:
		c.Failed++
	default:
		c.Unknown++
	}
	if v.Status == domain.StatusFinal {
		c.Final++
	} else {
		c.Provisional++
	}
	for _, ev := range v.Violations {
		if ev.Confirmed && (ev.Type == domain.EventOffRoute || ev.Type == domain.EventOdometerDetour || ev.Type == domain.EventSectionSkipped) {
			c.Deviations++
		}
	}
	if v.Manual != nil {
		c.ManualDecisions++
	}
	if !v.NeedsDecision.Since.IsZero() {
		c.NeedsDecision++
	}
}

// Zones реализует ports.Engine.
func (e *Engine) Zones(ctx context.Context, tenantID string) ([]domain.InterferenceZone, error) {
	return e.zones.Zones(ctx, tenantID)
}

// AddZone реализует ports.Engine. Идентификатор зоны - "zone-" и 16
// случайных шестнадцатеричных знаков; автор - исполнитель, время создания -
// часы ядра; пустой вид зоны - помехи. После сохранения пересчитываются
// рейсы плана, окна которых пересекают интервал зоны: точки внутри зоны в
// её интервал не считаются доказательством положения. Это действие
// человека: рейсы после горизонта исправлений пересчитываются, только если
// зону задал инженер (с причиной зоны). Повтор того же запроса тем же
// исполнителем (действующая зона с теми же видом, центром, радиусом,
// интервалом и причиной) не создаёт вторую зону: возвращается сохранённая,
// а пропавшая запись аудита о ней дописывается. Ошибка пересчёта не
// отменяет сохранённую зону: она попадает в запись аудита, а рейсы
// остаются отмеченными для пересчёта (его повторит следующий проход
// Advance). Ошибка ErrInvalid - неверная зона или у арендатора уже
// maxActiveZones неистёкших зон (истёкшие хранятся для разбора и в предел
// не входят).
func (e *Engine) AddZone(ctx context.Context, z domain.InterferenceZone, actor ports.Actor) (domain.InterferenceZone, []string, error) {
	if err := validZone(&z); err != nil {
		return domain.InterferenceZone{}, nil, err
	}
	if z.TenantID == "" || actor.ID == "" {
		return domain.InterferenceZone{}, nil, fmt.Errorf("%w: зоне нужны арендатор и исполнитель", ports.ErrInvalid)
	}
	z.CreatedBy = actor.ID
	stored, err := e.zones.Zones(ctx, z.TenantID)
	if err != nil {
		return domain.InterferenceZone{}, nil, err
	}
	now := e.clock().UTC()
	open := 0
	for _, x := range stored {
		if sameZone(x, z) {
			return x, []string{}, e.repairZoneAudit(ctx, x, actor)
		}
		if x.To.IsZero() || x.To.After(now) {
			open++
		}
	}
	if open >= maxActiveZones {
		return domain.InterferenceZone{}, nil, fmt.Errorf("%w: у арендатора уже %d действующих зон помех; сначала снимите одну", ports.ErrInvalid, maxActiveZones)
	}
	id, err := newZoneID()
	if err != nil {
		return domain.InterferenceZone{}, nil, err
	}
	z.ID, z.CreatedAt = id, now
	if err := e.zones.AddZone(ctx, z); err != nil {
		return domain.InterferenceZone{}, nil, err
	}
	e.forgetZones()
	revised, rerr := e.recomputeZone(ctx, z, actor)
	_, err = e.recordChange(ctx, zoneAudit(ports.AuditZoneAdd, z, actor, revised, rerr))
	return z, revised, err
}

// RemoveZone реализует ports.Engine: зона снимается, рейсы её интервала
// пересчитываются; ошибка пересчёта, как в AddZone, попадает в запись
// аудита и не отменяет снятие.
func (e *Engine) RemoveZone(ctx context.Context, tenantID, zoneID string, actor ports.Actor) (domain.InterferenceZone, []string, error) {
	if actor.ID == "" {
		return domain.InterferenceZone{}, nil, fmt.Errorf("%w: не указан исполнитель", ports.ErrInvalid)
	}
	z, ok, err := e.zones.RemoveZone(ctx, tenantID, zoneID, actor.ID, e.clock().UTC())
	if err != nil {
		return domain.InterferenceZone{}, nil, err
	}
	if !ok {
		return domain.InterferenceZone{}, nil, fmt.Errorf("%w: zone %s", ports.ErrNotFound, zoneID)
	}
	e.forgetZones()
	revised, rerr := e.recomputeZone(ctx, z, actor)
	_, err = e.recordChange(ctx, zoneAudit(ports.AuditZoneRemove, z, actor, revised, rerr))
	return z, revised, err
}

// zoneAudit строит запись аудита действия action над зоной z: интервал,
// причина, вид, центр и радиус, рейсы с новой ревизией и, если пересчёт не
// завершился, его ошибка.
func zoneAudit(action string, z domain.InterferenceZone, actor ports.Actor, revised []string, rerr error) ports.AuditRecord {
	f, t := z.From, z.To
	detail := fmt.Sprintf("kind=%s center=%.6f,%.6f radius_m=%.0f", z.Kind, z.Center.Lat, z.Center.Lon, z.RadiusM)
	if rerr != nil {
		detail += "; " + failureDetail(rerr)
	}
	return ports.AuditRecord{
		TenantID: z.TenantID, Actor: actor.ID, Role: actor.Role, Action: action, ZoneID: z.ID,
		From: &f, To: &t, Reason: z.Reason, Revised: slices.Clone(revised), Detail: detail,
	}
}

// sameZone сообщает, что сохранённая зона x - повтор запроса z того же
// исполнителя: совпадают вид, центр, радиус, интервал и причина.
func sameZone(x, z domain.InterferenceZone) bool {
	return x.CreatedBy == z.CreatedBy && x.Kind == z.Kind && x.Center == z.Center && x.RadiusM == z.RadiusM &&
		x.From.Equal(z.From) && x.To.Equal(z.To) && x.Reason == z.Reason
}

// repairZoneAudit дописывает запись zone.add о зоне z, если её нет в
// журнале (повтор запроса после сбоя записи аудита).
func (e *Engine) repairZoneAudit(ctx context.Context, z domain.InterferenceZone, actor ports.Actor) error {
	got, err := e.audit.Audit(ctx, z.TenantID, ports.AuditQuery{Action: ports.AuditZoneAdd, ZoneID: z.ID, Limit: 1})
	if err != nil || len(got) > 0 {
		return err
	}
	rec := zoneAudit(ports.AuditZoneAdd, z, actor, []string{}, nil)
	rec.Detail += "; " + auditRepairNote
	_, err = e.recordChange(ctx, rec)
	return err
}

// auditRepairNote - пометка записи аудита, дописанной при повторе запроса,
// первая попытка которого изменила состояние, но не записала аудит.
const auditRepairNote = "запись дописана при повторе запроса"

// repairDecisionAudit дописывает запись ручного решения rec, если в журнале
// рейса после последней отмены нет записи decision.set с тем же итогом,
// причиной и исполнителем (повтор того же решения после сбоя записи
// аудита).
func (e *Engine) repairDecisionAudit(ctx context.Context, rec ports.AuditRecord) error {
	missing, err := e.decisionAuditMissing(ctx, rec)
	if err != nil || !missing {
		return err
	}
	rec.Detail = auditRepairNote
	_, err = e.recordChange(ctx, rec)
	return err
}

// repairRevisionAudit дописывает запись аудита rec (действие rec.Action по
// ревизии rec.Revision рейса rec.TripID), если в журнале рейса нет записи
// этого действия с этим номером ревизии: повтор запроса с ключом
// идемпотентности после сбоя записи аудита. Поиск по номеру ревизии, а не
// по последней записи решения, поэтому повтор после чужого более позднего
// решения не создаёт второй записи.
func (e *Engine) repairRevisionAudit(ctx context.Context, rec ports.AuditRecord) error {
	got, err := e.audit.Audit(ctx, rec.TenantID, ports.AuditQuery{TripID: rec.TripID, Action: rec.Action})
	if err != nil {
		return err
	}
	for _, r := range got {
		if r.Revision == rec.Revision {
			return nil
		}
	}
	rec.Detail = joinDetail(rec.Detail, auditRepairNote)
	_, err = e.recordChange(ctx, rec)
	return err
}

// joinDetail объединяет непустые части пояснения записи аудита через "; ".
func joinDetail(parts ...string) string {
	var keep []string
	for _, p := range parts {
		if p != "" {
			keep = append(keep, p)
		}
	}
	return strings.Join(keep, "; ")
}

// decisionAuditMissing сообщает, что последняя запись ручного решения рейса
// rec.TripID в журнале - не запись действия rec.Action исполнителя
// rec.Actor (для decision.set - ещё и с тем же итогом и причиной).
func (e *Engine) decisionAuditMissing(ctx context.Context, rec ports.AuditRecord) (bool, error) {
	got, err := e.audit.Audit(ctx, rec.TenantID, ports.AuditQuery{TripID: rec.TripID})
	if err != nil {
		return false, err
	}
	for i := len(got) - 1; i >= 0; i-- {
		r := got[i]
		if r.Action != ports.AuditDecisionSet && r.Action != ports.AuditDecisionRevoke {
			continue
		}
		same := r.Action == rec.Action && r.Actor == rec.Actor
		if rec.Action == ports.AuditDecisionSet {
			same = same && r.Result == rec.Result && r.Reason == rec.Reason
		}
		return !same, nil
	}
	return true, nil
}

// recordChange сохраняет запись аудита об уже совершённом изменении с
// контекстом без отмены и сроком auditTimeout.
func (e *Engine) recordChange(ctx context.Context, rec ports.AuditRecord) (ports.AuditRecord, error) {
	actx, cancel := context.WithTimeout(context.WithoutCancel(ctx), auditTimeout)
	defer cancel()
	return e.appendAudit(actx, rec)
}

// failureDetail возвращает пояснение записи аудита о незавершённом
// пересчёте: пусто без ошибки.
func failureDetail(err error) string {
	if err == nil {
		return ""
	}
	return "recompute not finished, trips stay marked for recompute: " + err.Error()
}

// recomputeZone пересчитывает рейсы плана, окна которых пересекают
// интервал зоны z, если зона принадлежит арендатору плана: это действие
// человека actor по тем же данным, что автоматический пересчёт (ожидающие
// данные остаются ожидающими), рейсы после горизонта исправлений
// пересчитываются только для инженера (причина - причина зоны).
func (e *Engine) recomputeZone(ctx context.Context, z domain.InterferenceZone, actor ports.Actor) ([]string, error) {
	if z.TenantID != e.tenant {
		return []string{}, nil
	}
	now := e.clock().UTC()
	var ids []string
	for _, id := range e.tripsOverlapping(z.From, z.To) {
		if personMay(e.stageAt(id, now), actor, z.Reason) == nil {
			ids = append(ids, id)
		}
	}
	revised, err := e.recomputeMarked(ctx, ids, dirtyMark{zone: true, person: actor.ID})
	out := []string{}
	for _, id := range revised {
		if slices.Contains(ids, id) {
			out = append(out, id)
		}
	}
	return out, err
}

// activeZones возвращает зоны помех арендатора плана, интервалы которых
// пересекают [from, to]. Зоны читаются из хранилища один раз и
// перечитываются после AddZone и RemoveZone этого ядра. Кэш версионирован
// поколением zoneGen: прочитанный набор кэшируется, только если за время
// чтения поколение не сменилось, иначе используется без кэширования,
// поэтому чтение, начатое до изменения зон, не может вернуть в кэш старый
// набор после сброса.
func (e *Engine) activeZones(ctx context.Context, from, to time.Time) ([]domain.InterferenceZone, error) {
	e.mu.Lock()
	cached, ok, gen := e.zoneCache, e.zoneLoaded, e.zoneGen
	e.mu.Unlock()
	if !ok {
		zs, err := e.zones.Zones(ctx, e.tenant)
		if err != nil {
			return nil, err
		}
		e.mu.Lock()
		if e.zoneGen == gen {
			e.zoneCache, e.zoneLoaded = zs, true
		}
		e.mu.Unlock()
		cached = zs
	}
	out := []domain.InterferenceZone{}
	for _, z := range cached {
		if !z.To.Before(from) && !z.From.After(to) {
			out = append(out, z)
		}
	}
	return out, nil
}

// forgetZones сбрасывает кэш зон помех и предложений и увеличивает
// поколение зон: следующий пересчёт перечитает зоны из хранилища, а уже
// идущее чтение не попадёт в кэш.
func (e *Engine) forgetZones() {
	e.mu.Lock()
	e.zoneCache, e.zoneLoaded = nil, false
	e.zoneGen++
	e.mu.Unlock()
}

// validZone проверяет и нормализует зону: центр - допустимая координата не
// в точке (0, 0), радиус в [minZoneRadiusM, maxZoneRadiusM], From раньше
// To не больше чем на maxZoneSpan, причина непустая, вид - помехи или
// групповая подмена (пустой вид - помехи). Времена переводятся в UTC.
func validZone(z *domain.InterferenceZone) error {
	reason, ok := cleanReason(z.Reason)
	c := z.Center
	switch {
	case math.IsNaN(c.Lat) || math.IsNaN(c.Lon) || c.Lat < -90 || c.Lat > 90 || c.Lon < -180 || c.Lon > 180 || (c.Lat == 0 && c.Lon == 0):
		return fmt.Errorf("%w: центр зоны должен быть допустимой точкой WGS84", ports.ErrInvalid)
	case math.IsNaN(z.RadiusM) || z.RadiusM < minZoneRadiusM || z.RadiusM > maxZoneRadiusM:
		return fmt.Errorf("%w: радиус зоны должен быть от %.0f до %.0f м", ports.ErrInvalid, minZoneRadiusM, maxZoneRadiusM)
	case z.From.IsZero() || z.To.IsZero() || !z.From.Before(z.To) || z.To.Sub(z.From) > maxZoneSpan:
		return fmt.Errorf("%w: зоне нужен интервал from < to длиной не больше 31 суток", ports.ErrInvalid)
	case !ok:
		return fmt.Errorf("%w: причина зоны - от 1 до %d печатных символов (переводы строк и табуляция допустимы)", ports.ErrInvalid, maxReasonRunes)
	case !domain.ValidZoneKind(z.Kind):
		return fmt.Errorf("%w: вид зоны - %s или %s", ports.ErrInvalid, domain.ZoneKindInterference, domain.ZoneKindGroupSpoof)
	}
	if z.Kind == "" {
		z.Kind = domain.ZoneKindInterference
	}
	z.Reason, z.From, z.To = reason, z.From.UTC(), z.To.UTC()
	return nil
}

// newZoneID возвращает новый идентификатор зоны помех.
func newZoneID() (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("engine: zone id: %w", err)
	}
	return "zone-" + hex.EncodeToString(b[:]), nil
}

// Audit реализует ports.Engine.
func (e *Engine) Audit(ctx context.Context, tenantID string, q ports.AuditQuery) ([]ports.AuditRecord, error) {
	return e.audit.Audit(ctx, tenantID, q)
}

// RecordAudit реализует ports.Engine: нулевое время записи заменяется
// часами ядра.
func (e *Engine) RecordAudit(ctx context.Context, rec ports.AuditRecord) (ports.AuditRecord, error) {
	return e.appendAudit(ctx, rec)
}

// appendAudit сохраняет запись аудита с временем часов ядра, если время не
// задано.
func (e *Engine) appendAudit(ctx context.Context, rec ports.AuditRecord) (ports.AuditRecord, error) {
	if rec.At.IsZero() {
		rec.At = e.clock().UTC()
	}
	saved, err := e.audit.AppendAudit(ctx, rec)
	if err != nil {
		return ports.AuditRecord{}, fmt.Errorf("engine: audit: %w", err)
	}
	return saved, nil
}

// revisedNote возвращает уведомление trip.revised о сохранённой ревизии v
// со значимостью significance.
func revisedNote(v domain.Verdict, significance string) ports.Notification {
	return ports.Notification{Kind: NotifyTripRevised, TenantID: v.TenantID, TripID: v.TripID, Version: int64(v.Revision), Payload: v, Significance: significance}
}

// planLocation возвращает часовой пояс расписания плана tz: смещение вида
// +05:00, IANA-имя или UTC; нераспознанное значение - UTC.
func planLocation(tz string) *time.Location {
	tz = strings.TrimSpace(tz)
	switch {
	case tz == "" || tz == "UTC" || tz == "Z":
		return time.UTC
	case strings.HasPrefix(tz, "+") || strings.HasPrefix(tz, "-"):
		t, err := time.Parse("-07:00", tz)
		if err != nil {
			return time.UTC
		}
		_, off := t.Zone()
		return time.FixedZone(tz, off)
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return time.UTC
	}
	return loc
}

// spoofLookback - глубина истории, в которой ищется групповая подмена
// ГЛОНАСС/GPS для предложений зон: последние два часа по часам ядра.
const spoofLookback = 2 * time.Hour

// spoofNote - пояснение предложенной зоны для диспетчера.
const spoofNote = "Несколько ТС одновременно в одной точке вдали от своих маршрутов: вероятна подмена ГЛОНАСС/GPS. Проверьте и создайте зону помех."

// ZoneSuggestions реализует ports.Engine: наблюдения рейсов арендатора
// плана за последние spoofLookback (с признаками кинематического фильтра)
// передаются в routecontrol.DetectGroupSpoof. Результат обнаружения
// кэшируется на suggestionTTL, одновременные запросы ждут один расчёт.
// Предложение, центр которого уже лежит в действующей зоне помех того же
// времени, не возвращается. Отмена ctx прерывает чтение истории и поиск.
func (e *Engine) ZoneSuggestions(ctx context.Context, tenantID string) ([]ports.ZoneSuggestion, error) {
	out := []ports.ZoneSuggestion{}
	if err := ctx.Err(); err != nil || tenantID != e.tenant {
		return out, err
	}
	found, from, now, err := e.groupSpoof(ctx)
	if err != nil {
		return nil, err
	}
	zones, err := e.activeZones(ctx, from, now)
	if err != nil {
		return nil, err
	}
	for _, sg := range found {
		if coveredByZone(sg.Zone, zones) {
			continue
		}
		note := spoofNote
		if sg.Truncated {
			note += spoofTruncatedNote
		}
		out = append(out, ports.ZoneSuggestion{Zone: sg.Zone, Devices: sg.Devices, TripIDs: sg.TripIDs, Points: len(sg.Evidence), Note: note})
	}
	return out, nil
}

// spoofTruncatedNote - дополнение пояснения, если точек вдали от трасс было
// больше предела обнаружения и рассмотрены только самые поздние.
const spoofTruncatedNote = " Точек вдали от трасс слишком много: рассмотрены только самые поздние."

// groupSpoof возвращает найденные группы подмены за spoofLookback до
// текущего момента (из кэша, если расчёт моложе suggestionTTL), начало
// интервала поиска и момент расчёта.
func (e *Engine) groupSpoof(ctx context.Context) ([]routecontrol.SpoofSuggestion, time.Time, time.Time, error) {
	e.suggestMu.Lock()
	defer e.suggestMu.Unlock()
	now := e.clock().UTC()
	if e.suggestAt.IsZero() || now.Before(e.suggestAt) || now.Sub(e.suggestAt) >= suggestionTTL {
		found, err := e.detectGroupSpoof(ctx, now)
		if err != nil {
			return nil, time.Time{}, time.Time{}, err
		}
		e.suggestFound, e.suggestAt = found, now
	}
	return e.suggestFound, e.suggestAt.Add(-spoofLookback), e.suggestAt, nil
}

// detectGroupSpoof собирает наблюдения рейсов, окна которых пересекают
// последние spoofLookback до now, и ищет в них групповую подмену.
func (e *Engine) detectGroupSpoof(ctx context.Context, now time.Time) ([]routecontrol.SpoofSuggestion, error) {
	from := now.Add(-spoofLookback)
	var points []routecontrol.SpoofPoint
	for _, id := range e.tripsOverlapping(from, now) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		t := e.trips[id]
		in, err := e.inputs(ctx, id, domain.Verdict{}, false, true)
		if err != nil {
			return nil, err
		}
		for _, o := range in.obs {
			if !o.EventTime.Before(from) && !o.EventTime.After(now) {
				points = append(points, routecontrol.SpoofPoint{Obs: o, TripID: id, Line: e.lines[t.PatternID], PlannedStart: t.PlannedStart, PlannedEnd: t.PlannedEnd})
			}
		}
	}
	return routecontrol.DetectGroupSpoof(ctx, e.tenant, points, e.pol, now)
}

// coveredByZone сообщает, что центр предложенной зоны s лежит в одной из
// зон zones, действующей в начале интервала s.
func coveredByZone(s domain.InterferenceZone, zones []domain.InterferenceZone) bool {
	for _, z := range zones {
		if z.ActiveAt(s.From) && geo.DistanceM(z.Center, s.Center) <= z.RadiusM {
			return true
		}
	}
	return false
}
