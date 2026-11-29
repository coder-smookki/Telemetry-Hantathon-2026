package engine

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/ports"
	"transitlab/internal/routecontrol"
	"transitlab/internal/telemetry"
)

// maxReEvaluationDays - наибольший интервал дат обслуживания одной
// переоценки, сутки.
const maxReEvaluationDays = 31

// reEvaluateTimeout - срок применения переоценки (не пробного прогона).
// Применение идёт с контекстом, который не отменяется вместе с запросом:
// срок запроса API (30 с) или закрытая вкладка не должны оборвать запись
// окончательных вердиктов на середине отбора (R5-04).
const reEvaluateTimeout = 10 * time.Minute

// triggerReEvaluate - повод ревизии переоценки (по-русски: клиент
// показывает его как есть).
const triggerReEvaluate = "переоценка"

// initRules вычисляет правила расчёта ядра: хеш содержания политики
// (domain.Policy.ContentSHA256), версию алгоритма вердиктов, допуск
// завершения и срок «рейс не начат». Ошибка ErrConfig - политику нельзя
// закодировать для хеша.
func (e *Engine) initRules() error {
	sum, err := e.pol.ContentSHA256()
	if err != nil {
		return fmt.Errorf("%w: policy hash: %v", ErrConfig, err)
	}
	e.polSHA = sum
	e.algorithm = Version + "/" + routecontrol.AlgorithmVersion + "/" + telemetry.QualityVersion
	e.grace = time.Duration(e.pol.FinalizeGraceS) * time.Second
	noShow := e.pol.NoShowAfterS
	if noShow <= 0 {
		noShow = domain.DefaultNoShowAfterS
	}
	e.noShow = time.Duration(noShow) * time.Second
	return nil
}

// PolicySHA256 возвращает хеш содержания политики ядра, который получают
// его вердикты (Verdict.PolicySHA256).
func (e *Engine) PolicySHA256() string { return e.polSHA }

// AlgorithmVersion возвращает версию алгоритма вердиктов ядра
// (Verdict.AlgorithmVersion).
func (e *Engine) AlgorithmVersion() string { return e.algorithm }

// RegisterPolicy записывает политику ядра в реестр reg при запуске
// процесса (бэклог 1, stream-05) и возвращает запись реестра. Та же пара
// (PolicyID, Version) с другим содержанием - ports.ErrPolicyConflict:
// процесс с такой политикой запускать нельзя, иначе перезапуск с другими
// настройками под прежней версией переписал бы окончательные вердикты.
func (e *Engine) RegisterPolicy(ctx context.Context, reg ports.PolicyRegistry) (ports.PolicyRecord, error) {
	rec, _, err := reg.RegisterPolicy(ctx, e.pol)
	if err != nil {
		return ports.PolicyRecord{}, err
	}
	if rec.SHA256 != e.polSHA {
		return ports.PolicyRecord{}, fmt.Errorf("%w: registry hash %s, engine hash %s", ports.ErrPolicyConflict, rec.SHA256, e.polSHA)
	}
	return rec, nil
}

// rulesDiffer сообщает, посчитана ли ревизия v по другим правилам, чем
// действующие в ядре: другой хеш политики (ревизии до волны 5 хеша не
// имеют) или другая версия алгоритма.
func (e *Engine) rulesDiffer(v domain.Verdict) bool {
	return v.PolicySHA256 != e.polSHA || v.AlgorithmVersion != e.algorithm
}

// rulesNote описывает смену правил расчёта относительно ревизии v для
// причины пересмотра, например "правила: test-policy v1 engine-3/... ->
// test-policy v2 engine-4/...".
func (e *Engine) rulesNote(v domain.Verdict) string {
	return fmt.Sprintf("правила: %s -> %s", rulesLabel(v.PolicyID, v.PolicyVersion, v.PolicySHA256, v.AlgorithmVersion),
		rulesLabel(e.pol.PolicyID, e.pol.Version, e.polSHA, e.algorithm))
}

// rulesLabel - подпись правил расчёта: политика, версия, начало хеша
// содержания (без хеша - ревизия до волны 5) и алгоритм.
func rulesLabel(id string, version int, sha, algorithm string) string {
	h := "без хеша"
	if len(sha) >= 12 {
		h = sha[:12]
	}
	return fmt.Sprintf("%s v%d (%s) %s", id, version, h, algorithm)
}

// ReEvaluate реализует ports.ReEvaluator: переоценка окончательных
// вердиктов по действующим политике и алгоритму (бэклог 1). Отбираются
// рейсы плана арендатора с датой обслуживания в [From, To] (не больше 31
// суток) или из TripIDs, последняя ревизия которых окончательная и
// посчитана по другим правилам (хеш политики или версия алгоритма).
// Переоценка читает те же данные, что автоматический пересчёт: ожидающие
// данные остаются ожидающими. Пробный прогон (DryRun) только сообщает
// изменения; иначе рейс с изменившимся решением получает ревизию с поводом
// «переоценка», причиной инженера и описанием смены правил, а действующее
// ручное решение сохраняет итог, меняется только автоматический итог, и
// поднимается NeedsDecision. Рейс без изменения решения ревизию не
// получает. Применение (не пробный прогон) идёт с контекстом, который не
// отменяется вместе с запросом, со сроком reEvaluateTimeout. Запись аудита
// reevaluate.run или reevaluate.dry_run пишется и тогда, когда отбор
// оборвался ошибкой хранилища или сроком: в ней рейсы, ревизии которых уже
// записаны, и пояснение ошибки, поэтому изменения оплачиваемых итогов не
// остаются без записи (R5-04). Арендатор без плана в этом ядре получает
// пустой итог без правил ядра и запись в собственный журнал (R5-06).
// Ошибки: ErrReasonRequired (пустая причина), ErrInvalid (неверные даты,
// пустой отбор, непечатная причина), ErrNotFound (рейса из TripIDs нет у
// арендатора).
func (e *Engine) ReEvaluate(ctx context.Context, req ports.ReEvaluationRequest, actor ports.Actor) (res ports.ReEvaluationResult, err error) {
	res = ports.ReEvaluationResult{DryRun: req.DryRun, From: req.From, To: req.To, Changed: []ports.ReEvaluationChange{}}
	own := req.TenantID == e.tenant
	if own {
		res.PolicyID, res.PolicyVersion, res.PolicySHA256, res.AlgorithmVersion = e.pol.PolicyID, e.pol.Version, e.polSHA, e.algorithm
	}
	if strings.TrimSpace(req.Reason) == "" {
		return res, fmt.Errorf("%w: переоценке нужна причина, например «переоценка v1->v2»", ports.ErrReasonRequired)
	}
	reason, ok := cleanReason(req.Reason)
	if !ok {
		return res, fmt.Errorf("%w: причина - от 1 до %d печатных символов (переводы строк и табуляция допустимы)", ports.ErrInvalid, maxReasonRunes)
	}
	if actor.ID == "" {
		return res, fmt.Errorf("%w: не указан исполнитель", ports.ErrInvalid)
	}
	ids, err := e.reEvaluationTrips(req)
	if err != nil {
		return res, err
	}
	run := ctx
	if !req.DryRun {
		var cancel context.CancelFunc
		run, cancel = context.WithTimeout(context.WithoutCancel(ctx), reEvaluateTimeout)
		defer cancel()
	}
	defer func() {
		if aerr := e.recordReEvaluation(ctx, req, reason, actor, own, res, err); aerr != nil && err == nil {
			err = aerr
		}
	}()
	mark := dirtyMark{person: actor.ID, reason: reason}
	for _, id := range ids {
		ch, considered, err := e.reEvaluateTrip(run, id, mark, req.DryRun)
		if err != nil {
			return res, err
		}
		if !considered {
			continue
		}
		res.Trips++
		if ch == nil {
			res.Unchanged++
			continue
		}
		res.Changed = append(res.Changed, *ch)
	}
	return res, nil
}

// recordReEvaluation пишет запись аудита переоценки req с причиной reason
// по итогу res: reevaluate.run (рейсы с записанной ревизией) или
// reevaluate.dry_run, правила ядра (для арендатора плана, own) и, если
// отбор оборвался ошибкой runErr, её пояснение. Запись идёт в журнал
// арендатора запроса.
func (e *Engine) recordReEvaluation(ctx context.Context, req ports.ReEvaluationRequest, reason string, actor ports.Actor, own bool, res ports.ReEvaluationResult, runErr error) error {
	action := ports.AuditReEvaluate
	if req.DryRun {
		action = ports.AuditReEvaluateDryRun
	}
	detail := fmt.Sprintf("trips=%d changed=%d unchanged=%d", res.Trips, len(res.Changed), res.Unchanged)
	if own {
		detail += " rules=" + rulesLabel(e.pol.PolicyID, e.pol.Version, e.polSHA, e.algorithm)
	}
	if runErr != nil {
		detail += "; re-evaluation not finished: " + runErr.Error()
	}
	rec := ports.AuditRecord{TenantID: req.TenantID, Actor: actor.ID, Role: actor.Role, Action: action, Reason: reason, Revised: []string{}, Detail: detail}
	if f, t, ok := dateBounds(req.From, req.To, e.loc); ok {
		rec.From, rec.To = &f, &t
	}
	for _, c := range res.Changed {
		if !req.DryRun && c.ToRevision > 0 {
			rec.Revised = append(rec.Revised, c.TripID)
		}
	}
	_, err := e.recordChange(ctx, rec)
	return err
}

// reEvaluationTrips возвращает рейсы отбора переоценки req по возрастанию
// идентификатора.
func (e *Engine) reEvaluationTrips(req ports.ReEvaluationRequest) ([]string, error) {
	if req.TenantID != e.tenant {
		if len(req.TripIDs) > 0 {
			return nil, fmt.Errorf("%w: рейс %s", ports.ErrNotFound, req.TripIDs[0])
		}
		return []string{}, nil
	}
	if len(req.TripIDs) > 0 {
		out := make([]string, 0, len(req.TripIDs))
		for _, id := range req.TripIDs {
			if _, ok := e.trips[id]; !ok {
				return nil, fmt.Errorf("%w: рейс %s", ports.ErrNotFound, id)
			}
			out = append(out, id)
		}
		return slices.Compact(slices.Sorted(slices.Values(out))), nil
	}
	if req.From == "" || req.To == "" {
		return nil, fmt.Errorf("%w: укажите рейсы или даты обслуживания from и to", ports.ErrInvalid)
	}
	from, ferr := time.Parse(time.DateOnly, req.From)
	to, terr := time.Parse(time.DateOnly, req.To)
	if ferr != nil || terr != nil || to.Before(from) || to.Sub(from) > (maxReEvaluationDays-1)*24*time.Hour {
		return nil, fmt.Errorf("%w: даты обслуживания from <= to в формате ГГГГ-ММ-ДД, не больше %d суток", ports.ErrInvalid, maxReEvaluationDays)
	}
	out := []string{}
	for _, id := range e.order {
		if d := e.dates[id]; d >= req.From && d <= req.To {
			out = append(out, id)
		}
	}
	slices.Sort(out)
	return out, nil
}

// reEvaluateTrip переоценивает рейс id: рейс рассматривается (considered),
// если его последняя ревизия окончательная и посчитана по другим правилам.
// Возвращает изменение решения (nil - решение то же) или ошибку.
func (e *Engine) reEvaluateTrip(ctx context.Context, id string, mark dirtyMark, dry bool) (*ports.ReEvaluationChange, bool, error) {
	lk := e.tripLock(id)
	lk.Lock()
	defer lk.Unlock()
	trip := e.trips[id]
	for attempt := 0; ; attempt++ {
		latest, had, err := e.revs.Latest(ctx, e.tenant, id)
		if err != nil {
			return nil, false, err
		}
		if !had || latest.Status != domain.StatusFinal || !e.rulesDiffer(latest) {
			return nil, false, nil
		}
		in, err := e.inputs(ctx, id, latest, true, false)
		if err != nil {
			return nil, false, err
		}
		now := e.clock().UTC()
		v := e.evaluate(trip, in, true, now)
		v.InputMaxOffset = max(in.maxOffset, latest.InputMaxOffset)
		v.BeaconMaxOffset = max(in.beaconMax, latest.BeaconMaxOffset)
		v.Actor = mark.person
		if latest.FinishTrigger != "" {
			v.FinishTrigger, v.FinishedAt = latest.FinishTrigger, latest.FinishedAt
		}
		if latest.Manual != nil {
			v = withManual(v, *latest.Manual)
			v.NeedsDecision = reEvaluationNeeds(latest, v, now)
		}
		if Canonical(latest).Equal(Canonical(v)) {
			return nil, true, nil
		}
		ch := &ports.ReEvaluationChange{
			TripID: id, ServiceDate: e.dates[id], FromRevision: latest.Revision,
			FromResult: latest.Result, ToResult: v.Result,
			FromReasons: append([]string{}, latest.ReasonCodes...), ToReasons: append([]string{}, v.ReasonCodes...),
			FromPolicySHA256: latest.PolicySHA256, FromAlgorithmVersion: latest.AlgorithmVersion, Manual: latest.Manual != nil,
		}
		if dry {
			return ch, true, nil
		}
		v.ChangeReason = triggerReEvaluate + ": " + strings.Join(append(changeList(latest, v), e.rulesNote(latest), "причина: "+mark.reason), "; ")
		saved, err := e.revs.Commit(ctx, v, latest.Revision)
		if retryable(err) && attempt+1 < commitAttempts {
			continue
		}
		if err != nil {
			return nil, false, err
		}
		ch.ToRevision = saved.Revision
		e.publish(append([]ports.Notification{revisedNote(saved, significance(latest, true, saved))}, e.revisionAlerts(latest, true, saved)...))
		return ch, true, nil
	}
}

// reEvaluationNeeds возвращает состояние «нужно повторное решение» ревизии
// переоценки v с ручным решением ревизии latest: поднимается, если
// автоматический итог изменился или появились нарушения вне охвата.
func reEvaluationNeeds(latest, v domain.Verdict, now time.Time) domain.NeedsDecision {
	nd := needsDecision(latest, v, now)
	if nd.Since.IsZero() && v.AutoResult != latest.AutoResult {
		nd.Since = now
	}
	return nd
}

// dateBounds возвращает начало суток from и конец суток to (YYYY-MM-DD) в
// поясе loc для записи аудита; false - даты не заданы или неверны.
func dateBounds(from, to string, loc *time.Location) (time.Time, time.Time, bool) {
	f, ferr := time.ParseInLocation(time.DateOnly, from, loc)
	t, terr := time.ParseInLocation(time.DateOnly, to, loc)
	if ferr != nil || terr != nil {
		return time.Time{}, time.Time{}, false
	}
	return f.UTC(), t.AddDate(0, 0, 1).Add(-time.Second).UTC(), true
}
