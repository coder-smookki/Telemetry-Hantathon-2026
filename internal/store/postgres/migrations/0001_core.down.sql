DROP TABLE IF EXISTS outbox;
DROP TABLE IF EXISTS verdict_revisions;
DROP TABLE IF EXISTS observations;
DROP TABLE IF EXISTS ledger_conflicts;
DROP TABLE IF EXISTS dedup_ledger;
DROP TABLE IF EXISTS raw_telemetry;
DROP SEQUENCE IF EXISTS ingest_offset_seq;
DROP FUNCTION IF EXISTS transitlab_forbid_change();
