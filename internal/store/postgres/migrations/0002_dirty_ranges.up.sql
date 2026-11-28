CREATE TABLE dirty_ranges (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id  text COLLATE "C" NOT NULL,
    device_id  text COLLATE "C" NOT NULL,
    from_time  timestamptz NOT NULL,
    to_time    timestamptz NOT NULL,
    batch_id   text COLLATE "C" NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT dirty_ranges_order CHECK (from_time <= to_time)
);

CREATE INDEX dirty_ranges_batch_idx ON dirty_ranges (batch_id);

COMMENT ON TABLE dirty_ranges IS
    'Долговременная работа пересчёта: интервал времени измерения устройства с новыми наблюдениями; строка пишется в одной транзакции с наблюдениями и удаляется после пересчёта затронутых рейсов.';
COMMENT ON COLUMN dirty_ranges.batch_id IS
    'Идентификатор пачки приёма, в которой записаны наблюдения; пусто - пачка не задана.';
