ALTER TABLE observations ADD COLUMN source_kind text NOT NULL DEFAULT '';
ALTER TABLE observations ADD COLUMN odometer_m double precision;

COMMENT ON COLUMN observations.source_kind IS
    'Вид источника координаты: пусто - ГЛОНАСС/GPS, dead_reckoning - счисление пути по колёсам и инерциальным датчикам, wifi - база точек Wi-Fi.';
COMMENT ON COLUMN observations.odometer_m IS
    'Накопленный пробег ТС по одометру в метрах; NULL - не передан.';

ALTER TABLE verdict_revisions ADD COLUMN manual_result text CHECK (manual_result IN ('PASS', 'FAIL'));
ALTER TABLE verdict_revisions ADD COLUMN auto_result text CHECK (auto_result IN ('PASS', 'FAIL', 'UNKNOWN'));
ALTER TABLE verdict_revisions ADD COLUMN decided_by text;
ALTER TABLE verdict_revisions ADD CONSTRAINT verdict_revisions_manual CHECK (
    (manual_result IS NULL) = (decided_by IS NULL)
    AND (manual_result IS NULL) = (auto_result IS NULL)
    AND (manual_result IS NULL OR manual_result = result)
);

CREATE INDEX verdict_revisions_manual_idx ON verdict_revisions (tenant_id, trip_id, revision) WHERE manual_result IS NOT NULL;

COMMENT ON COLUMN verdict_revisions.manual_result IS
    'Ручное решение диспетчера, действующее в этой ревизии (ручной зачёт PASS или незачёт FAIL); NULL - решения нет. Решение живёт в цепочке ревизий: пересчёт читает последнюю ревизию и сохраняет его.';
COMMENT ON COLUMN verdict_revisions.auto_result IS
    'Автоматический итог при действующем ручном решении.';
COMMENT ON COLUMN verdict_revisions.decided_by IS
    'Имя ключа диспетчера, принявшего ручное решение.';

CREATE TABLE interference_zones (
    tenant_id  text COLLATE "C" NOT NULL,
    zone_id    text COLLATE "C" NOT NULL,
    center     geometry(Point, 4326) NOT NULL,
    radius_m   double precision NOT NULL CHECK (radius_m > 0),
    from_time  timestamptz,
    to_time    timestamptz,
    reason     text NOT NULL,
    kind       text NOT NULL DEFAULT 'interference' CHECK (kind IN ('interference', 'group_spoof')),
    created_by text NOT NULL,
    created_at timestamptz NOT NULL,
    removed_by text,
    removed_at timestamptz,
    PRIMARY KEY (tenant_id, zone_id),
    CONSTRAINT interference_zones_interval CHECK (from_time IS NULL OR to_time IS NULL OR from_time < to_time),
    CONSTRAINT interference_zones_removed CHECK ((removed_at IS NULL) = (removed_by IS NULL))
);

CREATE INDEX interference_zones_active_idx ON interference_zones (tenant_id, created_at, zone_id) WHERE removed_at IS NULL;

COMMENT ON TABLE interference_zones IS
    'Зоны помех ГЛОНАСС/GPS, заданные диспетчером: спутниковые точки внутри круга в интервал зоны не являются доказательством положения. Снятая зона остаётся с отметкой removed_at.';
COMMENT ON COLUMN interference_zones.kind IS
    'Вид зоны: interference - помехи (причина GNSS_INTERFERENCE), group_spoof - подтверждённая групповая подмена (причина GNSS_GROUP_SPOOF); reason - текст диспетчера.';

CREATE TABLE beacon_visits (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id   text COLLATE "C" NOT NULL,
    source_id   text COLLATE "C" NOT NULL,
    device_id   text COLLATE "C" NOT NULL,
    beacon_id   text COLLATE "C" NOT NULL,
    stop_id     text COLLATE "C" NOT NULL DEFAULT '',
    event_time  timestamptz NOT NULL,
    received_at timestamptz NOT NULL,
    CONSTRAINT beacon_visits_key UNIQUE (tenant_id, source_id, device_id, beacon_id, event_time)
);

CREATE INDEX beacon_visits_device_time_idx ON beacon_visits (tenant_id, device_id, event_time);

CREATE TRIGGER beacon_visits_append_only
    BEFORE UPDATE OR DELETE ON beacon_visits
    FOR EACH ROW EXECUTE FUNCTION transitlab_forbid_change();

COMMENT ON TABLE beacon_visits IS
    'Посещения остановок по Bluetooth-маякам: факт и время связи бортового устройства с маяком; повтор ключа не сохраняется.';

CREATE TABLE audit_log (
    seq       bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id text COLLATE "C" NOT NULL,
    at        timestamptz NOT NULL,
    actor     text NOT NULL,
    role      text NOT NULL DEFAULT '',
    action    text NOT NULL,
    trip_id   text COLLATE "C" NOT NULL DEFAULT '',
    zone_id   text COLLATE "C" NOT NULL DEFAULT '',
    record    jsonb NOT NULL
);

CREATE INDEX audit_log_tenant_idx ON audit_log (tenant_id, seq);

CREATE TRIGGER audit_log_append_only
    BEFORE UPDATE OR DELETE ON audit_log
    FOR EACH ROW EXECUTE FUNCTION transitlab_forbid_change();

COMMENT ON TABLE audit_log IS
    'Неизменяемый журнал аудита: кто, когда и что сделал (ручные решения, зоны помех, пересчёты, загрузка истории); record - полная запись ports.AuditRecord.';
