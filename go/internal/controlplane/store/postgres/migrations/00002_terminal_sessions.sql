-- One long-lived interactive terminal per worker and tmux name. Approved in
-- docs/architecture/state-model.md. Terminal output is not stored here or
-- anywhere: tmux owns the scrollback. Ownership flows through workers, so
-- this table has no owner column (D-009).

-- +goose Up

CREATE TABLE terminal_sessions (
    id            text PRIMARY KEY CHECK (id ~ '^tsess_[0-9a-z]{26}$'),
    worker_id     text        NOT NULL REFERENCES workers (id),
    tmux_name     text        NOT NULL CHECK (tmux_name <> ''),
    -- Adapter name, the same value as RO_AGENT. Fixed when the row is created.
    agent_type    text        NOT NULL CHECK (agent_type <> ''),
    workspace_dir text        NOT NULL,
    status        text        NOT NULL,
    started_at    timestamptz NOT NULL,
    ended_at      timestamptz
);

-- Mirrors worker_sessions_one_open_per_worker: one live session per name.
CREATE UNIQUE INDEX terminal_sessions_one_live_per_name
    ON terminal_sessions (worker_id, tmux_name) WHERE ended_at IS NULL;

CREATE INDEX terminal_sessions_by_worker
    ON terminal_sessions (worker_id, started_at DESC);

-- +goose Down

DROP TABLE terminal_sessions;
