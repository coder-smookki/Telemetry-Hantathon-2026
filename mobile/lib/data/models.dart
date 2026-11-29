/// Модели ответов API Transit Lab с терпимым разбором JSON:
/// неизвестные и отсутствующие поля не ломают разбор.
library;

String _s(Object? v, [String d = '']) => v == null ? d : v.toString();
String? _sn(Object? v) => v == null ? null : v.toString();
int _i(Object? v, [int d = 0]) => v is num ? v.toInt() : int.tryParse(_s(v)) ?? d;
double? _dn(Object? v) => v is num ? v.toDouble() : double.tryParse(_s(v));
bool _b(Object? v, [bool d = false]) => v is bool ? v : (v == null ? d : _s(v) == 'true');
DateTime? _t(Object? v) => v == null ? null : DateTime.tryParse(v.toString())?.toLocal();
Map<String, dynamic> _m(Object? v) => v is Map ? v.cast<String, dynamic>() : const {};
List<T> _l<T>(Object? v, T Function(Map<String, dynamic>) f) => v is List ? v.whereType<Map>().map((e) => f(e.cast<String, dynamic>())).toList() : <T>[];
List<String> _ls(Object? v) => v is List ? v.map((e) => e.toString()).toList() : const [];

/// Трёхзначная оценка: зачёт, незачёт, не определено.
enum Tri {
  pass,
  fail,
  unknown;

  static Tri parse(Object? v) => switch (_s(v).toUpperCase()) { 'PASS' => Tri.pass, 'FAIL' => Tri.fail, _ => Tri.unknown };
  String get wire => name.toUpperCase();
}

/// Этап выполнения рейса.
enum Lifecycle {
  scheduled,
  inProgress,
  finished;

  static Lifecycle parse(Object? v) => switch (_s(v).toUpperCase()) { 'IN_PROGRESS' => Lifecycle.inProgress, 'FINISHED' => Lifecycle.finished, _ => Lifecycle.scheduled };
}

/// Статус решения: предварительное во время движения или окончательное.
enum VerdictStatus {
  provisional,
  finalStatus;

  static VerdictStatus parse(Object? v) => _s(v).toUpperCase() == 'FINAL' ? VerdictStatus.finalStatus : VerdictStatus.provisional;
}

/// Координата WGS84.
class LatLon {
  const LatLon(this.lat, this.lon);
  final double lat;
  final double lon;
  static LatLon? fromJson(Object? v) {
    final m = _m(v);
    final lat = _dn(m['lat']);
    final lon = _dn(m['lon']);
    return lat == null || lon == null ? null : LatLon(lat, lon);
  }
}

/// Ответ GET /api/v1/me: роль, арендатор, имя ключа и права.
class Me {
  const Me({required this.role, required this.tenantId, required this.name, required this.permissions});
  final String role;
  final String tenantId;
  final String name;
  final Set<String> permissions;
  factory Me.fromJson(Map<String, dynamic> j) => Me(role: _s(j['role']), tenantId: _s(j['tenant_id']), name: _s(j['name']), permissions: _ls(j['permissions']).toSet());
  bool can(String permission) => permissions.contains(permission);
  bool get canDecide => can('decide');
  bool get canRecompute => can('recompute');
  bool get canSummary => can('summary');
  bool get canAudit => can('audit');
  bool get canZones => can('zones');
}

/// Сводка рейса в списке.
class TripListItem {
  const TripListItem({required this.tripId, required this.patternId, required this.vehicleId, this.plannedStart, this.plannedEnd, required this.lifecycle, required this.status, required this.result, required this.revision, required this.reasonCodes});
  final String tripId;
  final String patternId;
  final String vehicleId;
  final DateTime? plannedStart;
  final DateTime? plannedEnd;
  final Lifecycle lifecycle;
  final VerdictStatus status;
  final Tri result;
  final int revision;
  final List<String> reasonCodes;

  /// Номер маршрута из варианта маршрута ("22-F" -> "22", "HMS-A-F" -> "ХМ-А").
  String get routeNumber => routeOfPattern(patternId);
  factory TripListItem.fromJson(Map<String, dynamic> j) => TripListItem(
        tripId: _s(j['trip_id']),
        patternId: _s(j['pattern_id']),
        vehicleId: _s(j['vehicle_id']),
        plannedStart: _t(j['planned_start']),
        plannedEnd: _t(j['planned_end']),
        lifecycle: Lifecycle.parse(j['lifecycle']),
        status: VerdictStatus.parse(j['status']),
        result: Tri.parse(j['result']),
        revision: _i(j['revision']),
        reasonCodes: _ls(j['reason_codes']),
      );
}

/// Страница списка рейсов.
class TripPage {
  const TripPage(this.items, this.nextCursor);
  final List<TripListItem> items;
  final String? nextCursor;
  factory TripPage.fromJson(Map<String, dynamic> j) => TripPage(_l(j['items'], TripListItem.fromJson), _sn(j['next_cursor']));
}

/// Критерий зачёта A, B или C.
class Criterion {
  const Criterion({required this.enabled, required this.state, required this.reasons});
  final bool enabled;
  final Tri state;
  final List<String> reasons;
  factory Criterion.fromJson(Object? v) {
    final j = _m(v);
    return Criterion(enabled: _b(j['enabled'], true), state: Tri.parse(j['state']), reasons: _ls(j['reasons']));
  }
}

/// Счётчики остановок критерия B.
class StopCounts {
  const StopCounts({required this.total, required this.visited, required this.onTime, required this.required});
  final int total;
  final int visited;
  final int onTime;
  final int required;
  factory StopCounts.fromJson(Object? v) {
    final j = _m(v);
    return StopCounts(total: _i(j['total']), visited: _i(j['visited']), onTime: _i(j['on_time']), required: _i(j['required']));
  }
}

/// Статус вхождения остановки.
enum StopStatus {
  onTime,
  early,
  late,
  visitedNoSchedule,
  missed,
  pending,
  unknown;

  static StopStatus parse(Object? v) => switch (_s(v).toUpperCase()) {
        'ON_TIME' => StopStatus.onTime,
        'EARLY' => StopStatus.early,
        'LATE' => StopStatus.late,
        'VISITED_NO_SCHEDULE' => StopStatus.visitedNoSchedule,
        'MISSED' => StopStatus.missed,
        'PENDING' => StopStatus.pending,
        _ => StopStatus.unknown,
      };
}

/// Вхождение остановки с плановым и фактическим временем.
class StopVisit {
  const StopVisit({required this.seq, required this.stopId, required this.name, required this.isCheckpoint, required this.status, this.plannedTime, this.actualTime, this.deltaS, this.minDistanceM, this.method, required this.evidence});
  final int seq;
  final String stopId;
  final String name;
  final bool isCheckpoint;
  final StopStatus status;
  final DateTime? plannedTime;
  final DateTime? actualTime;
  final int? deltaS;
  final double? minDistanceM;
  final String? method;
  final List<String> evidence;
  factory StopVisit.fromJson(Map<String, dynamic> j) => StopVisit(
        seq: _i(j['seq']),
        stopId: _s(j['stop_id']),
        name: _s(j['name']),
        isCheckpoint: _b(j['is_checkpoint']),
        status: StopStatus.parse(j['status']),
        plannedTime: _t(j['planned_time']),
        actualTime: _t(j['actual_time']),
        deltaS: j['delta_s'] == null ? null : _i(j['delta_s']),
        minDistanceM: _dn(j['min_distance_m']),
        method: _sn(j['method']),
        evidence: _ls(j['evidence']),
      );
}

/// Граница события: самый ранний и самый поздний возможный момент.
class TimeBound {
  const TimeBound(this.earliest, this.latest);
  final DateTime? earliest;
  final DateTime? latest;
  factory TimeBound.fromJson(Object? v) {
    final j = _m(v);
    return TimeBound(_t(j['earliest']), _t(j['latest']));
  }
}

/// Событие контроля: сход, пропуск остановки, разрыв наблюдений, помехи.
class ControlEvent {
  const ControlEvent({required this.id, required this.type, required this.tripId, required this.start, required this.end, required this.observedDurationS, required this.maxDurationS, this.maxDistanceM, this.routeFromM, this.routeToM, this.stopSeq, required this.confirmed, required this.evidence, this.note});
  final String id;
  final String type;
  final String tripId;
  final TimeBound start;
  final TimeBound end;
  final double observedDurationS;
  final double maxDurationS;
  final double? maxDistanceM;
  final double? routeFromM;
  final double? routeToM;
  final int? stopSeq;
  final bool confirmed;
  final List<String> evidence;
  final String? note;
  factory ControlEvent.fromJson(Map<String, dynamic> j) => ControlEvent(
        id: _s(j['id']),
        type: _s(j['type']),
        tripId: _s(j['trip_id']),
        start: TimeBound.fromJson(j['start']),
        end: TimeBound.fromJson(j['end']),
        observedDurationS: _dn(j['observed_duration_s']) ?? 0,
        maxDurationS: _dn(j['max_duration_s']) ?? 0,
        maxDistanceM: _dn(j['max_distance_m']),
        routeFromM: _dn(j['route_from_m']),
        routeToM: _dn(j['route_to_m']),
        stopSeq: j['stop_seq'] == null ? null : _i(j['stop_seq']),
        confirmed: _b(j['confirmed']),
        evidence: _ls(j['evidence']),
        note: _sn(j['note']),
      );
}

/// Полнота наблюдений рейса.
class Coverage {
  const Coverage({required this.totalPoints, required this.usablePoints, required this.observedS, required this.unknownS, required this.gapCount, this.lastEventTime, this.lastReceivedAt});
  final int totalPoints;
  final int usablePoints;
  final double observedS;
  final double unknownS;
  final int gapCount;
  final DateTime? lastEventTime;
  final DateTime? lastReceivedAt;
  factory Coverage.fromJson(Object? v) {
    final j = _m(v);
    return Coverage(totalPoints: _i(j['total_points']), usablePoints: _i(j['usable_points']), observedS: _dn(j['observed_s']) ?? 0, unknownS: _dn(j['unknown_s']) ?? 0, gapCount: _i(j['gap_count']), lastEventTime: _t(j['last_event_time']), lastReceivedAt: _t(j['last_received_at']));
  }
}

/// Ручное решение диспетчера.
class ManualDecision {
  const ManualDecision({required this.result, required this.reason, required this.decidedBy, this.decidedAt});
  final Tri result;
  final String reason;
  final String decidedBy;
  final DateTime? decidedAt;
  static ManualDecision? fromJson(Object? v) {
    if (v is! Map) return null;
    final j = v.cast<String, dynamic>();
    return ManualDecision(result: Tri.parse(j['result']), reason: _s(j['reason']), decidedBy: _s(j['decided_by']), decidedAt: _t(j['decided_at']));
  }
}

/// Ревизия вердикта: (A ИЛИ B) И C, остановки, события и доказательства.
class Verdict {
  const Verdict({required this.tripId, required this.vehicleId, required this.patternId, required this.revision, this.supersedes, required this.changeReason, required this.lifecycle, required this.status, required this.result, this.autoResult, required this.reasonCodes, required this.criterionA, required this.criterionB, required this.criterionC, required this.stopCounts, required this.stops, required this.violations, required this.gaps, required this.dwells, required this.qualityEvents, required this.coverage, this.manual, required this.evidenceComplete, this.evaluatedAt, required this.policyVersion, required this.algorithmVersion, required this.planVersion});
  final String tripId;
  final String vehicleId;
  final String patternId;
  final int revision;
  final int? supersedes;
  final String changeReason;
  final Lifecycle lifecycle;
  final VerdictStatus status;
  final Tri result;
  final Tri? autoResult;
  final List<String> reasonCodes;
  final Criterion criterionA;
  final Criterion criterionB;
  final Criterion criterionC;
  final StopCounts stopCounts;
  final List<StopVisit> stops;
  final List<ControlEvent> violations;
  final List<ControlEvent> gaps;
  final List<ControlEvent> dwells;
  final List<ControlEvent> qualityEvents;
  final Coverage coverage;
  final ManualDecision? manual;
  final bool evidenceComplete;
  final DateTime? evaluatedAt;
  final int policyVersion;
  final String algorithmVersion;
  final String planVersion;
  factory Verdict.fromJson(Map<String, dynamic> j) => Verdict(
        tripId: _s(j['trip_id']),
        vehicleId: _s(j['vehicle_id']),
        patternId: _s(j['pattern_id']),
        revision: _i(j['revision']),
        supersedes: j['supersedes'] == null ? null : _i(j['supersedes']),
        changeReason: _s(j['change_reason']),
        lifecycle: Lifecycle.parse(j['lifecycle']),
        status: VerdictStatus.parse(j['status']),
        result: Tri.parse(j['result']),
        autoResult: j['auto_result'] == null ? null : Tri.parse(j['auto_result']),
        reasonCodes: _ls(j['reason_codes']),
        criterionA: Criterion.fromJson(j['criterion_a']),
        criterionB: Criterion.fromJson(j['criterion_b']),
        criterionC: Criterion.fromJson(j['criterion_c']),
        stopCounts: StopCounts.fromJson(j['stop_counts']),
        stops: _l(j['stops'], StopVisit.fromJson),
        violations: _l(j['violations'], ControlEvent.fromJson),
        gaps: _l(j['gaps'], ControlEvent.fromJson),
        dwells: _l(j['dwells'], ControlEvent.fromJson),
        qualityEvents: _l(j['quality_events'], ControlEvent.fromJson),
        coverage: Coverage.fromJson(j['coverage']),
        manual: ManualDecision.fromJson(j['manual']),
        evidenceComplete: _b(j['evidence_complete']),
        evaluatedAt: _t(j['evaluated_at']),
        policyVersion: _i(j['policy_version']),
        algorithmVersion: _s(j['algorithm_version']),
        planVersion: _s(j['plan_version']),
      );
}

/// Контакт водителя рейса.
class DriverContact {
  const DriverContact(this.name, this.phone);
  final String? name;
  final String? phone;
  static DriverContact? fromJson(Object? v) => v is Map ? DriverContact(_sn(v['name']), _sn(v['phone'])) : null;
}

/// Карточка рейса по последней ревизии.
class TripDetail {
  const TripDetail({required this.summary, required this.verdict, required this.coverage, this.lastReceivedAt, this.driver});
  final TripListItem summary;
  final Verdict verdict;
  final Coverage coverage;
  final DateTime? lastReceivedAt;
  final DriverContact? driver;
  String get tripId => summary.tripId;
  factory TripDetail.fromJson(Map<String, dynamic> j) => TripDetail(
        summary: TripListItem.fromJson(j),
        verdict: Verdict.fromJson(_m(j['verdict'])),
        coverage: Coverage.fromJson(j['coverage']),
        lastReceivedAt: _t(j['last_received_at']),
        driver: DriverContact.fromJson(j['driver']),
      );
}

/// Live-положение ТС.
class Vehicle {
  const Vehicle({required this.deviceId, this.pos, this.eventTime, this.receivedAt, this.speedMps, this.bearingDeg, required this.stale});
  final String deviceId;
  final LatLon? pos;
  final DateTime? eventTime;
  final DateTime? receivedAt;
  final double? speedMps;
  final double? bearingDeg;
  final bool stale;
  factory Vehicle.fromJson(Map<String, dynamic> j) => Vehicle(deviceId: _s(j['device_id']), pos: LatLon.fromJson(j['pos']), eventTime: _t(j['event_time']), receivedAt: _t(j['received_at']), speedMps: _dn(j['speed_mps']), bearingDeg: _dn(j['bearing_deg']), stale: _b(j['stale']));
}

/// Список live-положений и время сервера.
class VehicleList {
  const VehicleList(this.items, this.serverTime);
  final List<Vehicle> items;
  final DateTime? serverTime;
  factory VehicleList.fromJson(Map<String, dynamic> j) => VehicleList(_l(j['items'], Vehicle.fromJson), _t(j['server_time']));
}

/// Строка сводки по маршруту.
class RouteSummary {
  const RouteSummary({required this.routeNumber, required this.trips, required this.passed, required this.failed, required this.unknown, required this.scheduled, required this.provisional, required this.deviations, required this.manualDecisions});
  final String routeNumber;
  final int trips, passed, failed, unknown, scheduled, provisional, deviations, manualDecisions;
  factory RouteSummary.fromJson(Map<String, dynamic> j) => RouteSummary(routeNumber: _s(j['route_number'] ?? j['route']), trips: _i(j['trips'] ?? j['trips_total']), passed: _i(j['passed']), failed: _i(j['failed']), unknown: _i(j['unknown']), scheduled: _i(j['scheduled']), provisional: _i(j['provisional']), deviations: _i(j['deviations']), manualDecisions: _i(j['manual_decisions']));
}

/// Сводка за дату.
class DaySummary {
  const DaySummary({required this.date, required this.trips, required this.passed, required this.failed, required this.unknown, required this.scheduled, required this.provisional, required this.finalCount, required this.deviations, required this.manualDecisions, required this.routes});
  final String date;
  final int trips, passed, failed, unknown, scheduled, provisional, finalCount, deviations, manualDecisions;
  final List<RouteSummary> routes;
  factory DaySummary.fromJson(Map<String, dynamic> j) => DaySummary(date: _s(j['date']), trips: _i(j['trips'] ?? j['trips_total']), passed: _i(j['passed']), failed: _i(j['failed']), unknown: _i(j['unknown']), scheduled: _i(j['scheduled']), provisional: _i(j['provisional']), finalCount: _i(j['final']), deviations: _i(j['deviations']), manualDecisions: _i(j['manual_decisions']), routes: _l(j['routes'], RouteSummary.fromJson));
}

/// Зона помех ГЛОНАСС/GPS.
class InterferenceZone {
  const InterferenceZone({required this.id, this.center, required this.radiusM, this.from, this.to, required this.reason, required this.createdBy});
  final String id;
  final LatLon? center;
  final double radiusM;
  final DateTime? from;
  final DateTime? to;
  final String reason;
  final String createdBy;
  factory InterferenceZone.fromJson(Map<String, dynamic> j) => InterferenceZone(id: _s(j['id'] ?? j['zone_id']), center: LatLon.fromJson(j['center']), radiusM: _dn(j['radius_m']) ?? 0, from: _t(j['from']), to: _t(j['to']), reason: _s(j['reason']), createdBy: _s(j['created_by']));
}

/// Зоны арендатора и число предложений системы.
class ZoneList {
  const ZoneList(this.items, this.suggestionCount);
  final List<InterferenceZone> items;
  final int suggestionCount;
  factory ZoneList.fromJson(Map<String, dynamic> j) => ZoneList(_l(j['items'], InterferenceZone.fromJson), (j['suggestions'] is List) ? (j['suggestions'] as List).length : 0);
}

/// Запись журнала действий.
class AuditEntry {
  const AuditEntry({required this.seq, this.at, required this.actor, required this.role, required this.action, required this.tripId, required this.zoneId, required this.result, required this.reason, required this.detail});
  final int seq;
  final DateTime? at;
  final String actor, role, action, tripId, zoneId, result, reason, detail;
  factory AuditEntry.fromJson(Map<String, dynamic> j) => AuditEntry(seq: _i(j['seq']), at: _t(j['at']), actor: _s(j['actor']), role: _s(j['role']), action: _s(j['action']), tripId: _s(j['trip_id']), zoneId: _s(j['zone_id']), result: _s(j['result']), reason: _s(j['reason']), detail: _s(j['detail']));
}

/// Страница журнала действий.
class AuditPage {
  const AuditPage(this.items, this.nextCursor);
  final List<AuditEntry> items;
  final String? nextCursor;
  factory AuditPage.fromJson(Map<String, dynamic> j) => AuditPage(_l(j['items'], AuditEntry.fromJson), _sn(j['next_cursor']));
}

/// Остановка варианта маршрута.
class PatternStop {
  const PatternStop({required this.seq, required this.stopId, required this.name, this.pos, required this.isCheckpoint, this.distAlongM});
  final int seq;
  final String stopId;
  final String name;
  final LatLon? pos;
  final bool isCheckpoint;
  final double? distAlongM;
  factory PatternStop.fromJson(Map<String, dynamic> j) => PatternStop(seq: _i(j['seq']), stopId: _s(j['stop_id']), name: _s(j['name']), pos: LatLon.fromJson(j['pos']), isCheckpoint: _b(j['is_checkpoint']), distAlongM: _dn(j['dist_along_m']));
}

/// Вариант маршрута с геометрией трассы.
class RoutePattern {
  const RoutePattern({required this.patternId, required this.routeNumber, required this.direction, required this.shape, required this.stops});
  final String patternId;
  final String routeNumber;
  final String direction;
  final List<LatLon> shape;
  final List<PatternStop> stops;
  factory RoutePattern.fromJson(Map<String, dynamic> j) => RoutePattern(
        patternId: _s(j['pattern_id']),
        routeNumber: _s(j['route_number']),
        direction: _s(j['direction']),
        shape: j['shape'] is List ? (j['shape'] as List).map(LatLon.fromJson).whereType<LatLon>().toList() : const [],
        stops: _l(j['stops'], PatternStop.fromJson),
      );
}

/// Ревизии вердикта рейса по возрастанию номера.
class RevisionList {
  const RevisionList(this.tripId, this.items);
  final String tripId;
  final List<Verdict> items;
  factory RevisionList.fromJson(Map<String, dynamic> j) => RevisionList(_s(j['trip_id']), _l(j['items'], Verdict.fromJson));
}

/// Ответ пересчёта рейса.
class RecomputeResult {
  const RecomputeResult(this.revised, this.trip);
  final bool revised;
  final TripDetail? trip;
  factory RecomputeResult.fromJson(Map<String, dynamic> j) => RecomputeResult(_b(j['revised']), j['trip'] is Map ? TripDetail.fromJson(_m(j['trip'])) : null);
}

/// Названия маршрутов сети пяти городов по коду варианта без направления (как route_number в вариантах маршрутов).
const _cityRoutes = {'HMS-1': 'ХМ1', 'HMS-A': 'ХМ-А', 'HMS-B': 'ХМ-Б', 'HMS-RZV': 'RZV', 'MGN-5': '5', 'PRB-2': '2'};

/// Номер маршрута по варианту маршрута: «22-F» -> «22», «HMS-A-F» -> «ХМ-А», «MSK-74-R» -> «М74», «SPB-3-F» -> «СПб3».
String routeOfPattern(String patternId) {
  final parts = patternId.split('-');
  if (parts.length >= 3 && RegExp(r'^[A-Z]{3}$').hasMatch(parts.first)) {
    final base = parts.sublist(0, parts.length - 1).join('-');
    final known = _cityRoutes[base];
    if (known != null) return known;
    final number = parts.sublist(1, parts.length - 1).join('-');
    return switch (parts.first) { 'MSK' => 'М$number', 'SPB' => 'СПб$number', _ => number };
  }
  return parts.first;
}
