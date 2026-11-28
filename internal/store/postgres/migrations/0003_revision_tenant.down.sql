ALTER TABLE verdict_revisions DROP CONSTRAINT verdict_revisions_previous;
ALTER TABLE verdict_revisions DROP CONSTRAINT verdict_revisions_pkey;
ALTER TABLE verdict_revisions ADD CONSTRAINT verdict_revisions_pkey PRIMARY KEY (trip_id, revision);
ALTER TABLE verdict_revisions ADD CONSTRAINT verdict_revisions_previous FOREIGN KEY (trip_id, supersedes)
    REFERENCES verdict_revisions (trip_id, revision);
ALTER TABLE verdict_revisions DROP COLUMN tenant_id;
