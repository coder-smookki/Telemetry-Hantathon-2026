CREATE TABLE policy_versions (
    policy_id     text COLLATE "C" NOT NULL CHECK (policy_id <> ''),
    version       integer NOT NULL,
    sha256        text NOT NULL CHECK (sha256 ~ '^[0-9a-f]{64}$'),
    policy        jsonb NOT NULL,
    registered_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (policy_id, version)
);

CREATE TRIGGER policy_versions_append_only
    BEFORE UPDATE OR DELETE ON policy_versions
    FOR EACH ROW EXECUTE FUNCTION transitlab_forbid_change();
CREATE TRIGGER policy_versions_no_truncate
    BEFORE TRUNCATE ON policy_versions
    FOR EACH STATEMENT EXECUTE FUNCTION transitlab_forbid_change();

COMMENT ON TABLE policy_versions IS
    'Реестр неизменяемых версий политики зачёта: пара (policy_id, version) навсегда закреплена за содержанием sha256 (domain.Policy.ContentSHA256); запуск с другим содержанием под той же парой отклоняется.';

CREATE TABLE plan_versions (
    id             bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id      text COLLATE "C" NOT NULL CHECK (tenant_id <> ''),
    plan_version   text COLLATE "C" NOT NULL CHECK (plan_version <> ''),
    service_date   date NOT NULL,
    status         text NOT NULL CHECK (status IN ('DRAFT', 'PUBLISHED')),
    effective_from timestamptz NOT NULL,
    published_at   timestamptz NOT NULL,
    published_by   text NOT NULL DEFAULT '',
    content_sha256 text NOT NULL CHECK (content_sha256 ~ '^[0-9a-f]{64}$'),
    trips          integer NOT NULL CHECK (trips >= 0),
    warnings       integer NOT NULL CHECK (warnings >= 0),
    plan           jsonb NOT NULL,
    CONSTRAINT plan_versions_key UNIQUE (tenant_id, plan_version)
);

CREATE INDEX plan_versions_date_idx ON plan_versions (tenant_id, service_date, effective_from, id);

CREATE TRIGGER plan_versions_append_only
    BEFORE UPDATE OR DELETE ON plan_versions
    FOR EACH ROW EXECUTE FUNCTION transitlab_forbid_change();
CREATE TRIGGER plan_versions_no_truncate
    BEFORE TRUNCATE ON plan_versions
    FOR EACH STATEMENT EXECUTE FUNCTION transitlab_forbid_change();

COMMENT ON TABLE plan_versions IS
    'Реестр версий плана арендатора по дате обслуживания: версии только добавляются; на дату действует опубликованная версия с наибольшим effective_from, уже наступившим по часам базы; повтор plan_version с тем же содержанием возвращает сохранённую версию, с другим - отказ.';
COMMENT ON COLUMN plan_versions.content_sha256 IS
    'SHA-256 JSON версии в том виде, в каком её передали на публикацию (до значений по умолчанию): по нему повтор публикации отличается от другого содержания.';
