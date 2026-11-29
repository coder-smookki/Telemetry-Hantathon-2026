CREATE SEQUENCE device_binding_seq AS bigint;
CREATE SEQUENCE vehicle_assignment_seq AS bigint;

COMMENT ON SEQUENCE device_binding_seq IS
    'Номера идентификаторов привязок устройств, назначаемых хранилищем (bind-<номер>).';
COMMENT ON SEQUENCE vehicle_assignment_seq IS
    'Номера идентификаторов назначений ТС, назначаемых хранилищем (asg-<номер>).';

CREATE TABLE device_bindings (
    seq        bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id  text COLLATE "C" NOT NULL CHECK (tenant_id <> ''),
    binding_id text COLLATE "C" NOT NULL CHECK (binding_id <> ''),
    device_id  text COLLATE "C" NOT NULL CHECK (device_id <> ''),
    vehicle_id text COLLATE "C" NOT NULL CHECK (vehicle_id <> ''),
    role       text NOT NULL CHECK (role IN ('primary', 'secondary')),
    valid_from timestamptz,
    valid_to   timestamptz,
    reason     text NOT NULL DEFAULT '',
    created_by text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL,
    CONSTRAINT device_bindings_key UNIQUE (tenant_id, binding_id),
    CONSTRAINT device_bindings_interval CHECK (valid_from IS NULL OR valid_to IS NULL OR valid_from < valid_to)
);

CREATE INDEX device_bindings_device_idx ON device_bindings (tenant_id, device_id, valid_from);
CREATE INDEX device_bindings_vehicle_idx ON device_bindings (tenant_id, vehicle_id, valid_from);

CREATE TRIGGER device_bindings_append_only
    BEFORE UPDATE OR DELETE ON device_bindings
    FOR EACH ROW EXECUTE FUNCTION transitlab_forbid_change();
CREATE TRIGGER device_bindings_no_truncate
    BEFORE TRUNCATE ON device_bindings
    FOR EACH STATEMENT EXECUTE FUNCTION transitlab_forbid_change();

COMMENT ON TABLE device_bindings IS
    'Привязки бортовых устройств к ТС с периодом действия [valid_from, valid_to) (NULL - без границы): только добавление, перенос трекера - новая привязка.';

CREATE TABLE vehicle_assignments (
    seq            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id      text COLLATE "C" NOT NULL CHECK (tenant_id <> ''),
    assignment_id  text COLLATE "C" NOT NULL CHECK (assignment_id <> ''),
    service_date   date NOT NULL,
    trip_id        text COLLATE "C" NOT NULL DEFAULT '',
    block_id       text COLLATE "C" NOT NULL DEFAULT '',
    vehicle_id     text COLLATE "C" NOT NULL CHECK (vehicle_id <> ''),
    effective_from timestamptz,
    source         text NOT NULL DEFAULT '' CHECK (source IN ('', 'ORDER', 'DISPATCHER', 'ENGINEER', 'SUGGESTION')),
    reason         text NOT NULL CHECK (reason <> ''),
    created_by     text NOT NULL DEFAULT '',
    created_at     timestamptz NOT NULL,
    supersedes     text COLLATE "C",
    CONSTRAINT vehicle_assignments_key UNIQUE (tenant_id, assignment_id),
    CONSTRAINT vehicle_assignments_target CHECK ((trip_id = '') <> (block_id = '')),
    CONSTRAINT vehicle_assignments_previous FOREIGN KEY (tenant_id, supersedes)
        REFERENCES vehicle_assignments (tenant_id, assignment_id)
);

CREATE INDEX vehicle_assignments_date_idx ON vehicle_assignments (tenant_id, service_date, created_at, assignment_id);
CREATE INDEX vehicle_assignments_vehicle_idx ON vehicle_assignments (tenant_id, vehicle_id, service_date);

CREATE TRIGGER vehicle_assignments_append_only
    BEFORE UPDATE OR DELETE ON vehicle_assignments
    FOR EACH ROW EXECUTE FUNCTION transitlab_forbid_change();
CREATE TRIGGER vehicle_assignments_no_truncate
    BEFORE TRUNCATE ON vehicle_assignments
    FOR EACH STATEMENT EXECUTE FUNCTION transitlab_forbid_change();

COMMENT ON TABLE vehicle_assignments IS
    'Назначения ТС рейсу или выходу на дату обслуживания (суточный наряд и решения людей): только добавление, последнее по created_at назначение того же рейса или выхода заменяет прежнее (supersedes).';
