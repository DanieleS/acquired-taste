-- +goose Up
-- Acquired Taste: what the receiver keeps. Runs as the acquired_taste role, in its own database on
-- the homelab Postgres (one role and one database per service; pg_dumpall puts it in the nightly
-- backup with nothing to configure).

-- Every export the Playnite extension sends, whole and untouched. Raw on purpose: the catalogue and
-- the model are rebuilt from here, so a parsing mistake downstream never loses data, and the series
-- of snapshots is itself a signal (how playtime, scores and hidden games move over time).
create table if not exists library_exports (
    id             bigserial primary key,
    received_at    timestamptz not null default now(),
    exported_at    timestamptz,
    reason         text,
    machine        text,
    schema_version int,
    game_count     int,
    payload        jsonb not null
);

create index if not exists library_exports_exported_at on library_exports (exported_at desc);
