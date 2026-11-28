CREATE EXTENSION IF NOT EXISTS postgis WITH SCHEMA public;

CREATE FUNCTION transitlab_forbid_change() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'table % is append-only: % is not allowed', TG_TABLE_NAME, TG_OP
        USING ERRCODE = 'integrity_constraint_violation';
END;
$$;

COMMENT ON FUNCTION transitlab_forbid_change() IS
    'Триггерная функция, запрещающая изменение и удаление строк неизменяемых таблиц.';

CREATE SEQUENCE ingest_offset_seq AS bigint;

COMMENT ON SEQUENCE ingest_offset_seq IS
    'Позиции приёма для сообщений без позиции брокера (ingest_offset <= 0 у вызывающего).';

CREATE TABLE raw_telemetry (
    id             bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id      text COLLATE "C" NOT NULL,
    source_id      text COLLATE "C" NOT NULL,
    device_id      text COLLATE "C" NOT NULL,
    event_id       text COLLATE "C" NOT NULL,
    received_at    timestamptz NOT NULL,
    ingest_offset  bigint NOT NULL,
    payload_sha256 text NOT NULL,
    raw_sha256     text NOT NULL,
    payload        bytea NOT NULL,
    stored_at      timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX raw_telemetry_key_idx ON raw_telemetry (tenant_id, source_id, event_id);
CREATE INDEX raw_telemetry_received_idx ON raw_telemetry (received_at);

CREATE TRIGGER raw_telemetry_append_only
    BEFORE UPDATE OR DELETE ON raw_telemetry
    FOR EACH ROW EXECUTE FUNCTION transitlab_forbid_change();

COMMENT ON TABLE raw_telemetry IS
    'Неизменяемые сырые сообщения источников: каждая доставка, включая повторы и конфликты.';
COMMENT ON COLUMN raw_telemetry.payload_sha256 IS
    'Хеш канонического payload, переданный при приёме; основа сравнения в журнале дедупликации.';
COMMENT ON COLUMN raw_telemetry.raw_sha256 IS
    'SHA-256 байтов payload для проверки целостности сырья.';

CREATE TABLE dedup_ledger (
    tenant_id         text COLLATE "C" NOT NULL,
    source_id         text COLLATE "C" NOT NULL,
    event_id          text COLLATE "C" NOT NULL,
    device_id         text COLLATE "C" NOT NULL,
    payload_sha256    text NOT NULL,
    first_received_at timestamptz NOT NULL,
    ingest_offset     bigint NOT NULL,
    raw_id            bigint NOT NULL REFERENCES raw_telemetry (id),
    PRIMARY KEY (tenant_id, source_id, event_id)
);

CREATE TRIGGER dedup_ledger_append_only
    BEFORE UPDATE OR DELETE ON dedup_ledger
    FOR EACH ROW EXECUTE FUNCTION transitlab_forbid_change();

COMMENT ON TABLE dedup_ledger IS
    'Долговременный журнал дедупликации по ключу (tenant, source, event_id), независимый от окна брокера.';

CREATE TABLE ledger_conflicts (
    id                      bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id               text COLLATE "C" NOT NULL,
    source_id               text COLLATE "C" NOT NULL,
    event_id                text COLLATE "C" NOT NULL,
    payload_sha256          text NOT NULL,
    original_payload_sha256 text NOT NULL,
    raw_id                  bigint NOT NULL REFERENCES raw_telemetry (id),
    received_at             timestamptz NOT NULL,
    ingest_offset           bigint NOT NULL,
    status                  text NOT NULL DEFAULT 'OPEN' CHECK (status IN ('OPEN', 'RESOLVED')),
    detected_at             timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (tenant_id, source_id, event_id) REFERENCES dedup_ledger (tenant_id, source_id, event_id),
    UNIQUE (tenant_id, source_id, event_id, payload_sha256)
);

CREATE INDEX ledger_conflicts_open_idx ON ledger_conflicts (id) WHERE status = 'OPEN';

COMMENT ON TABLE ledger_conflicts IS
    'Карантин: тот же ключ журнала с другим payload; исходная запись не заменяется, конфликт ждёт разбора.';

CREATE TABLE observations (
    id              bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id       text COLLATE "C" NOT NULL,
    source_id       text COLLATE "C" NOT NULL,
    device_id       text COLLATE "C" NOT NULL,
    event_id        text COLLATE "C" NOT NULL,
    event_id_kind   text NOT NULL,
    source_seq      bigint,
    device_time_raw text NOT NULL DEFAULT '',
    event_time      timestamptz,
    received_at     timestamptz NOT NULL,
    ingest_offset   bigint NOT NULL,
    geom            geometry(Point, 4326),
    speed_mps       double precision,
    bearing_deg     double precision,
    altitude_m      double precision,
    accuracy_m      double precision,
    flags           text[] NOT NULL DEFAULT '{}',
    quality_version text NOT NULL DEFAULT '',
    raw_ref         text NOT NULL DEFAULT '',
    CONSTRAINT observations_event_key UNIQUE (tenant_id, source_id, event_id)
);

CREATE INDEX observations_device_time_idx ON observations (tenant_id, device_id, event_time, event_id);
CREATE INDEX observations_geom_idx ON observations USING gist (geom);

COMMENT ON TABLE observations IS
    'История принятых уникальных наблюдений в канонической схеме; event_time NULL - пояс источника не подтверждён.';
COMMENT ON COLUMN observations.geom IS
    'Координата WGS84 (SRID 4326); NULL, если координаты невалидны.';

CREATE TABLE verdict_revisions (
    trip_id        text COLLATE "C" NOT NULL,
    revision       integer NOT NULL CHECK (revision >= 1),
    supersedes     integer,
    lifecycle      text NOT NULL CHECK (lifecycle IN ('SCHEDULED', 'IN_PROGRESS', 'FINISHED')),
    status         text NOT NULL CHECK (status IN ('PROVISIONAL', 'FINAL')),
    result         text NOT NULL CHECK (result IN ('PASS', 'FAIL', 'UNKNOWN')),
    input_revision bigint NOT NULL,
    evaluated_at   timestamptz NOT NULL,
    change_reason  text NOT NULL DEFAULT '',
    payload        jsonb NOT NULL,
    committed_at   timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (trip_id, revision),
    CONSTRAINT verdict_revisions_chain CHECK (
        (revision = 1 AND supersedes IS NULL) OR (revision > 1 AND supersedes = revision - 1)
    ),
    CONSTRAINT verdict_revisions_final_decided CHECK (status <> 'FINAL' OR result <> 'UNKNOWN'),
    CONSTRAINT verdict_revisions_previous FOREIGN KEY (trip_id, supersedes)
        REFERENCES verdict_revisions (trip_id, revision)
);

CREATE TRIGGER verdict_revisions_append_only
    BEFORE UPDATE OR DELETE ON verdict_revisions
    FOR EACH ROW EXECUTE FUNCTION transitlab_forbid_change();

COMMENT ON TABLE verdict_revisions IS
    'Неизменяемые ревизии вердиктов рейса без пропусков номеров; payload - полный domain.Verdict.';

CREATE TABLE outbox (
    id           bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    topic        text NOT NULL,
    payload      jsonb NOT NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    published_at timestamptz
);

CREATE INDEX outbox_pending_idx ON outbox (id) WHERE published_at IS NULL;

COMMENT ON TABLE outbox IS
    'Уведомления, записанные в одной транзакции с изменением; публикуются в брокер после фиксации.';
