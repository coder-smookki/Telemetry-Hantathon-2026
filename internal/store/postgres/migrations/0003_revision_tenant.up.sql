ALTER TABLE verdict_revisions ADD COLUMN tenant_id text COLLATE "C";

ALTER TABLE verdict_revisions DISABLE TRIGGER verdict_revisions_append_only;
UPDATE verdict_revisions SET tenant_id = COALESCE(NULLIF(payload->>'tenant_id', ''), 'default');
ALTER TABLE verdict_revisions ENABLE TRIGGER verdict_revisions_append_only;

ALTER TABLE verdict_revisions ALTER COLUMN tenant_id SET NOT NULL;
ALTER TABLE verdict_revisions DROP CONSTRAINT verdict_revisions_previous;
ALTER TABLE verdict_revisions DROP CONSTRAINT verdict_revisions_pkey;
ALTER TABLE verdict_revisions ADD CONSTRAINT verdict_revisions_pkey PRIMARY KEY (tenant_id, trip_id, revision);
ALTER TABLE verdict_revisions ADD CONSTRAINT verdict_revisions_previous FOREIGN KEY (tenant_id, trip_id, supersedes)
    REFERENCES verdict_revisions (tenant_id, trip_id, revision);

COMMENT ON COLUMN verdict_revisions.tenant_id IS
    'Арендатор рейса: цепочка ревизий принадлежит паре (tenant_id, trip_id); ревизии до этой миграции получили арендатора из payload, а при его отсутствии - default.';
