-- Bootstrap schema: only what worker registration and liveness need, plus the
-- event ledger. Projects, objectives, executions, leases, checkpoints and
-- knowledge tables are added when their state model is approved
-- (docs/architecture/state-model.md), not before.

-- +goose Up

CREATE TABLE workers (
    id                text PRIMARY KEY CHECK (id ~ '^worker_[0-9a-z]{26}$'),
    display_name      text        NOT NULL DEFAULT '',
    os                text        NOT NULL,
    architecture      text        NOT NULL,
    worker_version    text        NOT NULL,
    capabilities      jsonb       NOT NULL DEFAULT '{}'::jsonb,
    first_seen_at     timestamptz NOT NULL,
    last_connected_at timestamptz NOT NULL
);

-- One row per connection. Process state, but its history is worth keeping:
-- it answers "where was this worker, and when" during a handoff.
CREATE TABLE worker_sessions (
    id                text PRIMARY KEY CHECK (id ~ '^wsess_[0-9a-z]{26}$'),
    worker_id         text        NOT NULL REFERENCES workers (id),
    protocol_version  text        NOT NULL,
    worker_version    text        NOT NULL,
    started_at        timestamptz NOT NULL,
    last_heartbeat_at timestamptz NOT NULL,
    last_sequence     bigint      NOT NULL DEFAULT 0 CHECK (last_sequence >= 0),
    ended_at          timestamptz,
    end_reason        text,
    CHECK ((ended_at IS NULL) = (end_reason IS NULL))
);

-- The invariant that makes future session-bound leases safe: a worker has at
-- most one live session.
CREATE UNIQUE INDEX worker_sessions_one_open_per_worker
    ON worker_sessions (worker_id) WHERE ended_at IS NULL;

CREATE INDEX worker_sessions_open_by_heartbeat
    ON worker_sessions (last_heartbeat_at) WHERE ended_at IS NULL;

CREATE INDEX worker_sessions_by_worker
    ON worker_sessions (worker_id, started_at DESC);

-- Append-oriented ledger. Complements current-state tables; not event sourcing.
-- seq orders rows inside this database only and is never exposed; id is the
-- external identifier.
CREATE TABLE events (
    seq            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    id             text        NOT NULL UNIQUE CHECK (id ~ '^evt_[0-9a-z]{26}$'),
    type           text        NOT NULL,
    schema_version integer     NOT NULL CHECK (schema_version > 0),
    subject_kind   text        NOT NULL,
    subject_id     text        NOT NULL,
    occurred_at    timestamptz NOT NULL,
    recorded_at    timestamptz NOT NULL DEFAULT now(),
    payload        jsonb       NOT NULL DEFAULT '{}'::jsonb
);

CREATE INDEX events_by_subject ON events (subject_kind, subject_id, seq);

-- +goose Down

DROP TABLE events;
DROP TABLE worker_sessions;
DROP TABLE workers;
