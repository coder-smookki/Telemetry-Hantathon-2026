ALTER TABLE observations ADD COLUMN source_event_id text NOT NULL DEFAULT '';

COMMENT ON COLUMN observations.source_event_id IS
    'Исходный event_id источника, если точка принята под производным идентификатором из-за повтора номера (признак ID_REUSED); пусто - event_id и есть идентификатор источника.';

CREATE TRIGGER observations_append_only
    BEFORE UPDATE OR DELETE ON observations
    FOR EACH ROW EXECUTE FUNCTION transitlab_forbid_change();

CREATE TRIGGER raw_telemetry_no_truncate
    BEFORE TRUNCATE ON raw_telemetry
    FOR EACH STATEMENT EXECUTE FUNCTION transitlab_forbid_change();
CREATE TRIGGER dedup_ledger_no_truncate
    BEFORE TRUNCATE ON dedup_ledger
    FOR EACH STATEMENT EXECUTE FUNCTION transitlab_forbid_change();
CREATE TRIGGER observations_no_truncate
    BEFORE TRUNCATE ON observations
    FOR EACH STATEMENT EXECUTE FUNCTION transitlab_forbid_change();
CREATE TRIGGER verdict_revisions_no_truncate
    BEFORE TRUNCATE ON verdict_revisions
    FOR EACH STATEMENT EXECUTE FUNCTION transitlab_forbid_change();
CREATE TRIGGER beacon_visits_no_truncate
    BEFORE TRUNCATE ON beacon_visits
    FOR EACH STATEMENT EXECUTE FUNCTION transitlab_forbid_change();
CREATE TRIGGER audit_log_no_truncate
    BEFORE TRUNCATE ON audit_log
    FOR EACH STATEMENT EXECUTE FUNCTION transitlab_forbid_change();

COMMENT ON TABLE observations IS
    'История принятых уникальных наблюдений в канонической схеме, только добавление (запрет UPDATE, DELETE и TRUNCATE); event_time NULL - пояс источника не подтверждён.';

ALTER TABLE verdict_revisions ADD COLUMN service_date date;
ALTER TABLE verdict_revisions ADD COLUMN policy_sha256 text CHECK (policy_sha256 ~ '^[0-9a-f]{64}$');
ALTER TABLE verdict_revisions ADD COLUMN input_digest text CHECK (input_digest ~ '^[0-9a-f]{64}$');
ALTER TABLE verdict_revisions ADD COLUMN input_max_offset bigint NOT NULL DEFAULT 0;
ALTER TABLE verdict_revisions ADD COLUMN prev_sha256 text CHECK (prev_sha256 ~ '^[0-9a-f]{64}$');
ALTER TABLE verdict_revisions ADD COLUMN content_sha256 text CHECK (content_sha256 ~ '^[0-9a-f]{64}$');
ALTER TABLE verdict_revisions ADD COLUMN actor text;
ALTER TABLE verdict_revisions ADD COLUMN finish_trigger text
    CHECK (finish_trigger IN ('ARRIVAL', 'PLANNED_END_FALLBACK', 'SOURCE_EVENT', 'MANUAL'));
ALTER TABLE verdict_revisions ADD COLUMN finished_at timestamptz;

CREATE INDEX verdict_revisions_service_date_idx ON verdict_revisions (tenant_id, service_date, trip_id)
    WHERE service_date IS NOT NULL;

COMMENT ON COLUMN verdict_revisions.committed_at IS
    'Момент записи ревизии по часам базы; с волны 5 совпадает с committed_at в payload.';
COMMENT ON COLUMN verdict_revisions.service_date IS
    'Дата обслуживания (суточного наряда) рейса в поясе плана; NULL у ревизий до волны 5.';
COMMENT ON COLUMN verdict_revisions.policy_sha256 IS
    'SHA-256 содержания политики (domain.Policy.ContentSHA256), по которой посчитана ревизия.';
COMMENT ON COLUMN verdict_revisions.input_digest IS
    'SHA-256 множества наблюдений, прочитанных оценкой (domain.ObservationDigest).';
COMMENT ON COLUMN verdict_revisions.input_max_offset IS
    'Наибольшая позиция приёма среди наблюдений оценки; 0 - не задана (ревизии до волны 5).';
COMMENT ON COLUMN verdict_revisions.prev_sha256 IS
    'content_sha256 предыдущей ревизии цепочки; NULL у первой ревизии и после ревизии без хеша.';
COMMENT ON COLUMN verdict_revisions.content_sha256 IS
    'SHA-256 содержания ревизии (domain.RevisionDigest); NULL у ревизий до волны 5.';
COMMENT ON COLUMN verdict_revisions.actor IS
    'Кто вызвал ревизию: имя ключа для ручного решения и пересчёта по запросу, engine для автоматики.';

CREATE FUNCTION transitlab_revision_guard() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    prev_status  text;
    prev_content text;
BEGIN
    IF NEW.revision > 1 THEN
        SELECT status, content_sha256 INTO prev_status, prev_content
        FROM verdict_revisions
        WHERE tenant_id = NEW.tenant_id AND trip_id = NEW.trip_id AND revision = NEW.revision - 1;
        IF NOT FOUND THEN
            RETURN NEW;
        END IF;
        IF prev_status = 'FINAL' AND NEW.status = 'PROVISIONAL' THEN
            RAISE EXCEPTION 'trip %/% revision %: provisional revision after a final one', NEW.tenant_id, NEW.trip_id, NEW.revision
                USING ERRCODE = 'TLR01';
        END IF;
    END IF;
    IF COALESCE(NEW.prev_sha256, '') <> COALESCE(prev_content, '') THEN
        RAISE EXCEPTION 'trip %/% revision %: prev_sha256 does not match the previous revision', NEW.tenant_id, NEW.trip_id, NEW.revision
            USING ERRCODE = 'TLR02';
    END IF;
    RETURN NEW;
END;
$$;

COMMENT ON FUNCTION transitlab_revision_guard() IS
    'Проверка новой ревизии вердикта: нет предварительной ревизии после окончательной, prev_sha256 равен content_sha256 предыдущей ревизии.';

CREATE TRIGGER verdict_revisions_guard
    BEFORE INSERT ON verdict_revisions
    FOR EACH ROW EXECUTE FUNCTION transitlab_revision_guard();
