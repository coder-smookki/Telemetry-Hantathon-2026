package assign

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/geo"
	"transitlab/internal/plan"
	"transitlab/internal/ports"
)

// Правила оценки совпадения трека с рейсом (решение заказчика 4,
// stops-03, telemetry-17).
const (
	// FitMinCorridorShare - доля пригодных точек трека между первым и
	// последним посещением остановок, которая должна лежать в коридоре
	// трассы (не дальше порога схода), иначе оценка 0. Значение 0,75, а не
	// 0,9 из предложения контракта: ТС, которое выполнило рейс со сходом на
	// несколько минут, держит в коридоре заметно меньше 90 % точек, а
	// оценка служит выбору ТС, а не вердикту (сход остаётся сходом).
	FitMinCorridorShare = 0.75
	// SubstitutionMinCorridorShare - доля точек в коридоре трассы, которую
	// должно держать устройство без своего рейса, чтобы считаться
	// выполнившим чужой рейс (telemetry-17).
	SubstitutionMinCorridorShare = 0.9
	// fitGrossM - точка дальше этого от линии - грубая ошибка положения (как
	// в контроле трассы) и не учитывается в доле коридора.
	fitGrossM = 5000.0
	// SubstitutionAwayM - назначенное ТС «стоит»: ни одной его пригодной
	// точки в окне рейса ближе этого к линии (или точек нет).
	SubstitutionAwayM = 200.0
	// SubstitutionMinStopShare - доля остановок, которую должно пройти
	// устройство без своего рейса, чтобы считаться выполнившим рейс.
	SubstitutionMinStopShare = 0.5
	// scoreEpsilon - допуск сравнения оценок с порогами.
	scoreEpsilon = 1e-9
)

// Track - точки устройства-кандидата DeviceID (ТС VehicleID; пусто -
// совпадает с кодом устройства) для оценки совпадения с рейсом; порядок
// точек любой.
type Track struct {
	DeviceID  string
	VehicleID string
	Obs       []domain.Observation
}

// FitInput - рейс, его вариант (с учётом временной схемы), линия варианта
// и политика оценки совпадения трека.
type FitInput struct {
	Trip    domain.TripInstance
	Pattern domain.RoutePattern
	Line    *geo.Polyline
	Policy  domain.Policy
}

// Fit - совпадение трека устройства с рейсом (формула закреплена здесь, см.
// TripFit): Points - пригодных точек в окне допуска рейса, Stops и
// Visited - вхождений остановок и посещённых в окне допуска по порядку,
// CorridorShare - доля точек в коридоре трассы между первым и последним
// посещением, NearestLineM - наименьшее расстояние точки до линии (+Inf
// без точек), Score - оценка в [0, 1].
type Fit struct {
	DeviceID      string  `json:"device_id"`
	VehicleID     string  `json:"vehicle_id"`
	Points        int     `json:"points"`
	Stops         int     `json:"stops"`
	Visited       int     `json:"visited"`
	CorridorShare float64 `json:"corridor_share"`
	NearestLineM  float64 `json:"nearest_line_m"`
	Score         float64 `json:"score"`
}

// TripFit оценивает совпадение трека tr с рейсом in.Trip. Окно -
// окно допуска рейса [PlannedStart - EarlyToleranceS, PlannedEnd +
// LateToleranceS]; точки - пригодные для геометрии. Вхождения остановок
// обходятся по порядку следования: вхождение посещено первой точкой после
// точки предыдущего посещения, лежащей в радиусе остановки (StopRadiusM) и,
// если у вхождения есть плановое время, в окне допуска планового времени.
// Коридор - доля точек между первым и последним посещением (при меньше чем
// двух посещениях - всех точек окна) не дальше TraceThresholdM от линии;
// точки дальше 5 км от линии (грубые ошибки положения, подмена ГЛОНАСС/GPS)
// в доле не учитываются. Score = Visited / Stops, если доля в коридоре не
// меньше FitMinCorridorShare, иначе 0; округляется до тысячных. Чужой
// маршрут, стоящее ТС и трек вне расписания получают низкую оценку.
func TripFit(in FitInput, tr Track) Fit {
	f := Fit{DeviceID: tr.DeviceID, VehicleID: tr.VehicleID, Stops: len(in.Pattern.Stops), NearestLineM: math.Inf(1)}
	if f.VehicleID == "" {
		f.VehicleID = tr.DeviceID
	}
	pol := in.Policy
	early := time.Duration(pol.EarlyToleranceS) * time.Second
	late := time.Duration(pol.LateToleranceS) * time.Second
	from, to := in.Trip.PlannedStart.Add(-early), in.Trip.PlannedEnd.Add(late)
	radius := pol.StopRadiusM
	if radius <= 0 {
		radius = defaultRadiusM
	}
	thr := pol.TraceThresholdM
	if thr <= 0 {
		thr = 100
	}
	var pts []domain.Observation
	for _, o := range usablePoints(tr.Obs, radius) {
		if !o.EventTime.Before(from) && !o.EventTime.After(to) {
			pts = append(pts, o)
		}
	}
	f.Points = len(pts)
	if len(pts) == 0 || in.Line == nil {
		return f
	}
	dists := make([]float64, len(pts))
	for i, p := range pts {
		dists[i] = in.Line.Locate(*p.Pos).DistanceM
		f.NearestLineM = math.Min(f.NearestLineM, dists[i])
	}
	planned := plan.PlannedStopTimes(in.Trip, in.Pattern)
	next, first, last := 0, -1, -1
	for k, s := range in.Pattern.Stops {
		for i := next; i < len(pts); i++ {
			if geo.DistanceM(*pts[i].Pos, s.Pos) > radius {
				continue
			}
			if p := planned[k]; !p.IsZero() && (pts[i].EventTime.Before(p.Add(-early)) || pts[i].EventTime.After(p.Add(late))) {
				continue
			}
			f.Visited++
			if first < 0 {
				first = i
			}
			last, next = i, i+1
			break
		}
	}
	lo, hi := 0, len(pts)-1
	if f.Visited >= 2 {
		lo, hi = first, last
	}
	inside, counted := 0, 0
	for i := lo; i <= hi; i++ {
		if dists[i] > fitGrossM {
			continue
		}
		counted++
		if dists[i] <= thr {
			inside++
		}
	}
	if counted > 0 {
		f.CorridorShare = round3(float64(inside) / float64(counted))
	}
	if f.Stops > 0 && f.CorridorShare+scoreEpsilon >= FitMinCorridorShare {
		f.Score = round3(float64(f.Visited) / float64(f.Stops))
	}
	return f
}

// round3 округляет до тысячных.
func round3(x float64) float64 {
	return math.Round(x*1000) / 1000
}

// SuggestInput - запрос предложения ТС для рейса: рейс и политика (FitInput),
// арендатор, повод (domain.ReasonAssignmentPending или
// domain.ReasonSubstitutionSuspected), назначенное сейчас ТС (для подмены),
// треки кандидатов и время предложения.
type SuggestInput struct {
	FitInput
	TenantID         string
	Code             string
	CurrentVehicleID string
	Candidates       []Track
	Now              time.Time
}

// SuggestionID возвращает устойчивый идентификатор предложения: одно и то
// же предложение (арендатор, дата, рейс, устройство, повод) при пересчёте
// сохраняет идентификатор, поэтому диспетчер может принять его позже.
func SuggestionID(tenantID, serviceDate, tripID, deviceID, code string) string {
	sum := sha256.Sum256([]byte(strings.Join([]string{tenantID, serviceDate, tripID, deviceID, code}, "\x00")))
	return "sg-" + hex.EncodeToString(sum[:12])
}

// Suggest оценивает треки кандидатов (TripFit) и возвращает оценки по
// убыванию Score (при равенстве - по устройству) и предложение лучшего
// кандидата, если его Score не ниже Policy.AssignSuggestMinScore (0 -
// 0,8), а отрыв Margin = Score лучшего минус Score следующего (1 у
// единственного кандидата) не ниже Policy.AssignSuggestMinMargin (0 -
// 0,2). Предложение - пункт разбора диспетчеру: ТС не назначается, пока
// человек не примет предложение (AcceptSuggestion) или не включён
// Policy.AssignAutoAccept (AutoAccept). Третье значение false -
// предложения нет.
func Suggest(in SuggestInput) ([]Fit, domain.AssignmentSuggestion, bool) {
	fits := make([]Fit, 0, len(in.Candidates))
	for _, c := range in.Candidates {
		fits = append(fits, TripFit(in.FitInput, c))
	}
	sort.SliceStable(fits, func(i, j int) bool {
		if fits[i].Score != fits[j].Score {
			return fits[i].Score > fits[j].Score
		}
		return fits[i].DeviceID < fits[j].DeviceID
	})
	if len(fits) == 0 {
		return fits, domain.AssignmentSuggestion{}, false
	}
	best := fits[0]
	margin := 1.0
	if len(fits) > 1 {
		margin = round3(best.Score - fits[1].Score)
	}
	minScore, minMargin := in.Policy.AssignSuggestMinScore, in.Policy.AssignSuggestMinMargin
	if minScore <= 0 {
		minScore = domain.DefaultAssignSuggestMinScore
	}
	if minMargin <= 0 {
		minMargin = domain.DefaultAssignSuggestMinMargin
	}
	if best.Score+scoreEpsilon < minScore || margin+scoreEpsilon < minMargin {
		return fits, domain.AssignmentSuggestion{}, false
	}
	t := in.Trip
	s := domain.AssignmentSuggestion{
		ID: SuggestionID(in.TenantID, t.ServiceDate, t.TripID, best.DeviceID, in.Code), TenantID: in.TenantID, ServiceDate: t.ServiceDate,
		TripID: t.TripID, BlockID: t.BlockID, VehicleID: best.VehicleID, DeviceID: best.DeviceID, Code: in.Code,
		Score: best.Score, Margin: margin, CurrentVehicleID: in.CurrentVehicleID, CreatedAt: in.Now.UTC(),
		Note: fmt.Sprintf("трек устройства %s: посещено %d из %d остановок в окне допуска, точек в коридоре трассы %.0f %%, отрыв от следующего кандидата %.2f",
			best.DeviceID, best.Visited, best.Stops, best.CorridorShare*100, margin),
	}
	return fits, s, true
}

// SubstitutionInput - проверка подмены ТС на рейсе: рейс и политика
// (FitInput), арендатор, трек назначенного ТС (его основного устройства) в
// окне рейса, треки устройств без своего рейса в этом окне и время
// проверки.
type SubstitutionInput struct {
	FitInput
	TenantID string
	Assigned Track
	Free     []Track
	Now      time.Time
}

// DetectSubstitution проверяет, не выполнило ли рейс другое ТС
// (SUBSTITUTION_SUSPECTED, telemetry-17, stops-04): у назначенного ТС нет
// ни одной пригодной точки в окне допуска ближе SubstitutionAwayM к линии
// (или точек нет вовсе), а устройство без своего рейса проходит не меньше
// SubstitutionMinStopShare остановок с долей точек в коридоре трассы не
// меньше SubstitutionMinCorridorShare. Предложение лучшего такого устройства
// проходит те же пороги оценки и отрыва, что Suggest; CurrentVehicleID -
// назначенное ТС. Это только пункт разбора: подтверждение диспетчером -
// новая запись наряда (AcceptSuggestion), отклонение ничего не меняет.
// Автоматическое принятие к подмене не применяется (решение заказчика 4).
func DetectSubstitution(in SubstitutionInput) (domain.AssignmentSuggestion, bool) {
	assigned := TripFit(in.FitInput, in.Assigned)
	if assigned.NearestLineM <= SubstitutionAwayM {
		return domain.AssignmentSuggestion{}, false
	}
	var cands []Track
	for _, tr := range in.Free {
		f := TripFit(in.FitInput, tr)
		if f.Stops > 0 && float64(f.Visited)/float64(f.Stops)+scoreEpsilon >= SubstitutionMinStopShare && f.CorridorShare+scoreEpsilon >= SubstitutionMinCorridorShare {
			cands = append(cands, tr)
		}
	}
	if len(cands) == 0 {
		return domain.AssignmentSuggestion{}, false
	}
	current := in.Assigned.VehicleID
	if current == "" {
		current = in.Assigned.DeviceID
	}
	_, s, ok := Suggest(SuggestInput{FitInput: in.FitInput, TenantID: in.TenantID, Code: domain.ReasonSubstitutionSuspected, CurrentVehicleID: current, Candidates: cands, Now: in.Now})
	if !ok {
		return s, false
	}
	away := "не передавало точек в окне рейса"
	if assigned.Points > 0 {
		away = fmt.Sprintf("не подходило к трассе ближе %.0f м", assigned.NearestLineM)
	}
	s.Note = fmt.Sprintf("назначенное ТС %s %s; %s", current, away, s.Note)
	return s, true
}

// CollisionSuggestion возвращает пункт разбора инженеру DEVICE_ID_COLLISION
// для рейса t устройства с общим кодом c: Score и Margin равны 1 (выбор
// трека не делается), Note перечисляет размеры треков и расстояние между
// ними. Такое предложение не принимается как назначение.
func CollisionSuggestion(tenantID string, t domain.TripInstance, vehicleID string, c Collision, now time.Time) domain.AssignmentSuggestion {
	if vehicleID == "" {
		vehicleID = c.DeviceID
	}
	return domain.AssignmentSuggestion{
		ID: SuggestionID(tenantID, t.ServiceDate, t.TripID, c.DeviceID, domain.ReasonDeviceIDCollision), TenantID: tenantID, ServiceDate: t.ServiceDate,
		TripID: t.TripID, BlockID: t.BlockID, VehicleID: vehicleID, DeviceID: c.DeviceID, Code: domain.ReasonDeviceIDCollision,
		Score: 1, Margin: 1, CurrentVehicleID: vehicleID, CreatedAt: now.UTC(),
		Note: fmt.Sprintf("под кодом устройства %s с %s по %s UTC чередуются два трека (%d и %d точек, медиана расстояния %.0f м): проверьте привязку устройств",
			c.DeviceID, c.From.UTC().Format("15:04:05"), c.To.UTC().Format("15:04:05"), c.Major, c.Minor, c.MedianSeparationM),
	}
}

// AutoAccept сообщает, принимается ли предложение s без диспетчера: только
// при включённом Policy.AssignAutoAccept и только для рейса без наряда
// (ASSIGNMENT_PENDING); подмена и общий код всегда требуют человека.
func AutoAccept(pol domain.Policy, s domain.AssignmentSuggestion) bool {
	return pol.AssignAutoAccept && s.Code == domain.ReasonAssignmentPending
}

// AcceptSuggestion возвращает запись наряда для принятого предложения s:
// назначение ТС s.VehicleID рейсу s.TripID на дату s.ServiceDate с
// источником SUGGESTION, автором actor (имя ключа или domain.ActorEngine
// при автоматическом принятии) и причиной reason (пусто - текст
// предложения); ID, CreatedAt и Supersedes ставит хранилище. Ошибка
// ports.ErrInvalid - предложение общего кода или без рейса, ТС или даты.
func AcceptSuggestion(s domain.AssignmentSuggestion, actor, reason string) (domain.VehicleAssignment, error) {
	if s.Code == domain.ReasonDeviceIDCollision || s.TripID == "" || s.VehicleID == "" || s.ServiceDate == "" {
		return domain.VehicleAssignment{}, fmt.Errorf("%w: suggestion %s cannot be accepted as an assignment", ports.ErrInvalid, s.ID)
	}
	if strings.TrimSpace(reason) == "" {
		reason = fmt.Sprintf("принято предложение %s по совпадению трека (оценка %.2f, отрыв %.2f)", s.ID, s.Score, s.Margin)
	}
	return domain.VehicleAssignment{
		TenantID: s.TenantID, ServiceDate: s.ServiceDate, TripID: s.TripID, VehicleID: s.VehicleID,
		Source: domain.AssignmentSuggested, Reason: reason, CreatedBy: actor,
	}, nil
}
