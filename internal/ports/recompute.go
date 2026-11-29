package ports

import (
	"context"
	"time"

	"transitlab/internal/domain"
)

// TripRecomputeRequest - запрос пересчёта одного рейса человеком (волна 5,
// решение заказчика 2): арендатор, рейс и причина (обязательна на этапе
// domain.RecomputeEngineer, на других этапах необязательна и пишется в
// журнал аудита и в причину ревизии).
type TripRecomputeRequest struct {
	TenantID string `json:"tenant_id"`
	TripID   string `json:"trip_id"`
	Reason   string `json:"reason,omitempty"`
}

// TripRecomputeOutcome - итог пересчёта рейса человеком: последняя ревизия
// (нулевая, если ревизий нет), создана ли новая, этап пересчёта на момент
// запроса и сколько ожидающих данных (PendingData.Count) применено.
type TripRecomputeOutcome struct {
	Verdict        domain.Verdict        `json:"verdict"`
	Revised        bool                  `json:"revised"`
	Stage          domain.RecomputeStage `json:"stage"`
	AppliedPending int                   `json:"applied_pending"`
}

// TripRecomputer - пересчёт одного рейса по запросу человека с правилами
// окон пересчёта (волна 5): реализует ядро, API вызывает его вместо
// Engine.RecomputeTrip, если ядро его реализует. На этапах AUTO и MANUAL
// пересчитать рейс могут диспетчер и инженер, на этапе ENGINEER - только
// инженер с причиной; иначе ErrRecomputeWindowClosed или
// ErrReasonRequired. Пересчёт применяет ожидающие данные и снимает
// PendingData. Ручное решение остаётся в силе. Пересчёт интервала
// (Engine.RecomputeRange) остаётся только у инженера.
type TripRecomputer interface {
	// RecomputeTripAs пересчитывает рейс по сохранённой истории от имени
	// actor. Ошибки: ErrNotFound, ErrRecomputeWindowClosed,
	// ErrReasonRequired, ErrNotSupported (режим шины).
	RecomputeTripAs(ctx context.Context, req TripRecomputeRequest, actor Actor) (TripRecomputeOutcome, error)
}

// DecisionRevoker - отмена ручного решения с проверкой ревизии (волна 5,
// product-03, бэклог 2): реализует ядро, API вызывает его для DELETE
// решения с expected_revision. Проверка идёт под блокировкой рейса, поэтому
// диспетчер с устаревшей карточкой не снимает более новое решение
// другого диспетчера.
type DecisionRevoker interface {
	// RevokeDecisionAt снимает ручное решение рейса tripID арендатора
	// tenantID, как Engine.RevokeDecision, если последняя ревизия рейса -
	// expectedRevision (0 - без проверки). Другая последняя ревизия -
	// ErrRevisionChanged (без автоматического повтора); повтор отмены тем
	// же исполнителем по той же ревизии возвращает ревизию отмены.
	RevokeDecisionAt(ctx context.Context, tenantID, tripID string, expectedRevision int, actor Actor) (domain.Verdict, error)
}

// RangeRecomputer - пересчёт интервала инженером с причиной (волна 5,
// решение заказчика 2): реализует ядро, API вызывает его вместо
// Engine.RecomputeRange, если ядро его реализует. Рейсы после горизонта
// исправлений пересчитываются только с причиной, без неё пропускаются и
// остаются с ожидающими данными; причина пишется в журнал аудита и в
// причину новых ревизий.
type RangeRecomputer interface {
	// RecomputeRangeAs пересчитывает рейсы арендатора, окна которых
	// пересекают [from, to] (не длиннее 31 суток), от имени actor с
	// причиной reason (может быть пустой). Ошибки: ErrInvalid (границы,
	// непечатная причина), ErrRecomputeWindowClosed (не инженер).
	RecomputeRangeAs(ctx context.Context, tenantID string, from, to time.Time, reason string, actor Actor) (RecomputeResult, error)
}

// ReEvaluationRequest - переоценка окончательных вердиктов по действующей
// политике и алгоритму (волна 5, бэклог 1): рейсы арендатора с датой
// обслуживания в [From, To] (YYYY-MM-DD включительно, не больше 31 суток)
// или перечисленные в TripIDs (тогда даты не обязательны), у которых
// последняя ревизия FINAL посчитана по другой политике (PolicySHA256) или
// другому алгоритму (AlgorithmVersion). DryRun - только отчёт, без записи
// ревизий. Reason обязателен и попадает в журнал аудита и в причину новых
// ревизий.
type ReEvaluationRequest struct {
	TenantID string   `json:"tenant_id"`
	From     string   `json:"from,omitempty"`
	To       string   `json:"to,omitempty"`
	TripIDs  []string `json:"trip_ids,omitempty"`
	DryRun   bool     `json:"dry_run"`
	Reason   string   `json:"reason"`
}

// ReEvaluationChange - рейс, решение которого меняется при переоценке:
// ревизия до переоценки и новая ревизия (0 при пробном прогоне), итог и
// причины до и после, политика и алгоритм, по которым была посчитана
// прежняя ревизия, и признак действующего ручного решения (тогда итог
// остаётся ручным, меняется только автоматический итог, и поднимается
// NeedsDecision).
type ReEvaluationChange struct {
	TripID               string     `json:"trip_id"`
	ServiceDate          string     `json:"service_date"`
	FromRevision         int        `json:"from_revision"`
	ToRevision           int        `json:"to_revision,omitempty"`
	FromResult           domain.Tri `json:"from_result"`
	ToResult             domain.Tri `json:"to_result"`
	FromReasons          []string   `json:"from_reasons"`
	ToReasons            []string   `json:"to_reasons"`
	FromPolicySHA256     string     `json:"from_policy_sha256"`
	FromAlgorithmVersion string     `json:"from_algorithm_version"`
	Manual               bool       `json:"manual"`
}

// ReEvaluationResult - отчёт переоценки: пробный ли прогон, границы дат,
// действующие политика и алгоритм, число рассмотренных рейсов (Trips),
// рейсов без изменения решения (Unchanged) и изменения по рейсам
// (Changed) по возрастанию идентификатора рейса.
type ReEvaluationResult struct {
	DryRun           bool                 `json:"dry_run"`
	From             string               `json:"from,omitempty"`
	To               string               `json:"to,omitempty"`
	PolicyID         string               `json:"policy_id"`
	PolicyVersion    int                  `json:"policy_version"`
	PolicySHA256     string               `json:"policy_sha256"`
	AlgorithmVersion string               `json:"algorithm_version"`
	Trips            int                  `json:"trips"`
	Unchanged        int                  `json:"unchanged"`
	Changed          []ReEvaluationChange `json:"changed"`
}

// ReEvaluator - переоценка окончательных вердиктов (волна 5, бэклог 1):
// реализует ядро, вызывает только инженер. Без этой команды перезапуск с
// новой политикой или алгоритмом окончательных вердиктов не меняет.
type ReEvaluator interface {
	// ReEvaluate выполняет переоценку (или пробный прогон) от имени actor
	// и пишет запись аудита reevaluate.run или reevaluate.dry_run. Ошибки:
	// ErrInvalid (границы дат, пустой отбор), ErrReasonRequired,
	// ErrNotSupported.
	ReEvaluate(ctx context.Context, req ReEvaluationRequest, actor Actor) (ReEvaluationResult, error)
}

// PolicyRecord - запись реестра политик: идентификатор, версия, хеш
// содержания (domain.Policy.ContentSHA256), момент регистрации и сама
// политика.
type PolicyRecord struct {
	PolicyID     string        `json:"policy_id"`
	Version      int           `json:"version"`
	SHA256       string        `json:"sha256"`
	RegisteredAt time.Time     `json:"registered_at"`
	Policy       domain.Policy `json:"policy"`
}

// PolicyRegistry - реестр неизменяемых версий политики (волна 5,
// бэклог 1): реализует область эксплуатации (PostgreSQL; без базы - память
// процесса), вызывают cmd/transitlab-api и transitlab-ingest при запуске.
type PolicyRegistry interface {
	// RegisterPolicy записывает политику p под (p.PolicyID, p.Version) и
	// возвращает запись и признак новой записи. Та же пара с тем же
	// хешем - прежняя запись и false; с другим хешем - ErrPolicyConflict.
	RegisterPolicy(ctx context.Context, p domain.Policy) (PolicyRecord, bool, error)
	// Policy возвращает запись версии политики; false - нет такой версии.
	Policy(ctx context.Context, policyID string, version int) (PolicyRecord, bool, error)
}
