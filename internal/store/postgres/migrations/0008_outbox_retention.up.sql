ALTER TABLE outbox ADD COLUMN attempts integer NOT NULL DEFAULT 0;
ALTER TABLE outbox ADD COLUMN claimed_by text;
ALTER TABLE outbox ADD COLUMN claimed_until timestamptz;
ALTER TABLE outbox ADD COLUMN next_attempt_at timestamptz;
ALTER TABLE outbox ADD COLUMN last_error text NOT NULL DEFAULT '';
ALTER TABLE outbox ADD COLUMN dead_at timestamptz;

DROP INDEX outbox_pending_idx;
CREATE INDEX outbox_pending_idx ON outbox (id) WHERE published_at IS NULL AND dead_at IS NULL;
CREATE INDEX outbox_dead_idx ON outbox (id) WHERE dead_at IS NOT NULL;

COMMENT ON COLUMN outbox.claimed_until IS
    'Срок аренды строки ретранслятором claimed_by: публикация идёт вне транзакции, после срока строку берёт другой ретранслятор (повтор устраняют получатели по ключу события).';
COMMENT ON COLUMN outbox.next_attempt_at IS
    'Не раньше этого момента строка берётся снова после временной ошибки публикации.';
COMMENT ON COLUMN outbox.dead_at IS
    'Мёртвое письмо outbox: брокер или проверка отклонили именно это сообщение (last_error); строка больше не публикуется и остаётся для разбора.';

CREATE TABLE storage_settings (
    id                   bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    track_retention_days integer NOT NULL CHECK (track_retention_days = 0 OR track_retention_days >= 365),
    set_by               text NOT NULL CHECK (set_by <> ''),
    set_at               timestamptz NOT NULL DEFAULT now()
);

CREATE TRIGGER storage_settings_append_only
    BEFORE UPDATE OR DELETE ON storage_settings
    FOR EACH ROW EXECUTE FUNCTION transitlab_forbid_change();
CREATE TRIGGER storage_settings_no_truncate
    BEFORE TRUNCATE ON storage_settings
    FOR EACH STATEMENT EXECUTE FUNCTION transitlab_forbid_change();

COMMENT ON TABLE storage_settings IS
    'История настроек хранения: действует последняя строка. track_retention_days - срок хранения треков и доказательств в сутках (0 - без срока, иначе не меньше года); задания удаления нет, срок задаёт нижнюю границу для будущей очистки и хранения мёртвых писем.';
