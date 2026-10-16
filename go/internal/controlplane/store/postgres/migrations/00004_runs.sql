-- Supervised runs: AgentRun, Execution and ApprovalRequest, and a
-- per-subject sequence on the event ledger. Proposed in
-- docs/architecture/state-model.md ("Proposed: supervised runs"); this
-- migration must not merge before the owner approves that section. Design:
-- docs/superpowers/specs/2026-10-15-supervised-runs-design.md.
--
-- No tool output, intermediate agent message or diff is stored: the diff is
-- summarised on the execution, and its bytes stay on the worker. State
-- names are not copied into CHECK constraints; domain/execution owns them.

-- +goose Up

-- What the owner asked for. The task text is the owner's own instruction.
CREATE TABLE agent_runs (
    id                  text PRIMARY KEY CHECK (id ~ '^arun_[0-9a-z]{26}$'),
    account_id          text        NOT NULL REFERENCES accounts (id),
    worker_id           text        NOT NULL REFERENCES workers (id),
    -- Adapter name, as in terminal_sessions.agent_type.
    agent_type          text        NOT NULL CHECK (agent_type <> ''),
    repo_path           text        NOT NULL CHECK (repo_path <> ''),
    base_ref            text        NOT NULL,
    task                text        NOT NULL CHECK (task <> ''),
    wall_clock_ms       bigint      NOT NULL CHECK (wall_clock_ms > 0),
    -- Best effort; null for none.
    token_limit         bigint      CHECK (token_limit > 0),
    policy              text        NOT NULL,
    state               text        NOT NULL,
    created_at          timestamptz NOT NULL,
    -- The cancel intent, set once.
    cancel_requested_at timestamptz,
    ended_at            timestamptz,
    outcome             text,
    stop_reason         text,
    CHECK ((ended_at IS NULL) = (outcome IS NULL)),
    CHECK ((outcome IS NULL) = (stop_reason IS NULL))
);

CREATE INDEX agent_runs_by_account ON agent_runs (account_id, created_at DESC);

-- One physical attempt at a run on its worker. One possible writer: the
-- worker instance that accepted it, plus at most one recovery end report
-- from a restarted instance (failure model F12).
CREATE TABLE executions (
    id                     text PRIMARY KEY CHECK (id ~ '^exec_[0-9a-z]{26}$'),
    run_id                 text        NOT NULL REFERENCES agent_runs (id),
    attempt                integer     NOT NULL CHECK (attempt >= 1),
    worker_id              text        NOT NULL REFERENCES workers (id),
    -- The ro-worker process that accepted it, from its hello. Null until then.
    instance_id            text CHECK (instance_id <> ''),
    -- The restarted process that sent the recovery end report, if any.
    recovering_instance_id text CHECK (recovering_instance_id <> ''),
    state                  text        NOT NULL,
    last_contiguous_seq    bigint      NOT NULL DEFAULT 0 CHECK (last_contiguous_seq >= 0),
    worktree_path          text        NOT NULL DEFAULT '',
    branch                 text        NOT NULL DEFAULT '',
    dispatched_at          timestamptz NOT NULL,
    accepted_at            timestamptz,
    ended_at               timestamptz,
    outcome                text,
    stop_reason            text,
    termination            text,
    leftover_pids          integer[]   NOT NULL DEFAULT '{}',
    -- Usage as reported; zero when not reported.
    input_tokens           bigint      NOT NULL DEFAULT 0 CHECK (input_tokens >= 0),
    output_tokens          bigint      NOT NULL DEFAULT 0 CHECK (output_tokens >= 0),
    -- Base and head commits, files, lines, bytes and the diff's sha256.
    diff_summary           jsonb,
    -- A report arrived after the execution was recorded lost.
    received_late          boolean     NOT NULL DEFAULT false,
    -- Seqs reported again with different content.
    integrity_errors       integer     NOT NULL DEFAULT 0 CHECK (integrity_errors >= 0),
    UNIQUE (run_id, attempt),
    CHECK ((instance_id IS NULL) = (accepted_at IS NULL)),
    CHECK (recovering_instance_id IS NULL OR (instance_id IS NOT NULL AND recovering_instance_id <> instance_id)),
    CHECK ((ended_at IS NULL) = (outcome IS NULL)),
    CHECK ((outcome IS NULL) = (stop_reason IS NULL)),
    CHECK ((outcome IS NULL) = (termination IS NULL))
);

-- What a reconnecting worker still holds.
CREATE INDEX executions_unended_by_worker ON executions (worker_id) WHERE ended_at IS NULL;

-- One time the agent asked before acting. Kept after the run, as the
-- "what it asked permission for" part of the review page.
CREATE TABLE approval_requests (
    id                    text PRIMARY KEY CHECK (id ~ '^appr_[0-9a-z]{26}$'),
    execution_id          text        NOT NULL REFERENCES executions (id),
    tool_title            text        NOT NULL,
    -- As the adapter reported it, known or not.
    tool_kind             text        NOT NULL,
    paths                 text[]      NOT NULL DEFAULT '{}',
    asked_at              timestamptz NOT NULL,
    expires_at            timestamptz NOT NULL CHECK (expires_at > asked_at),
    -- Null while pending. "This once" only: no row grants anything later.
    outcome               text,
    -- 'policy' or 'account' for an allowed or denied request; null for an
    -- expired or cancelled one.
    decided_by            text,
    decided_by_account_id text REFERENCES accounts (id),
    decided_at            timestamptz,
    CHECK ((outcome IS NULL) = (decided_at IS NULL)),
    CHECK (decided_by IS NULL OR outcome IS NOT NULL),
    CHECK ((decided_by_account_id IS NOT NULL) = (decided_by IS NOT DISTINCT FROM 'account'))
);

CREATE INDEX approval_requests_by_execution ON approval_requests (execution_id, asked_at);

-- The worker's per-execution seq. Null for events nobody numbers, which
-- is every event before this migration.
ALTER TABLE events ADD COLUMN subject_seq bigint CHECK (subject_seq > 0);

CREATE UNIQUE INDEX events_subject_seq
    ON events (subject_kind, subject_id, subject_seq) WHERE subject_seq IS NOT NULL;

-- +goose Down

DROP INDEX events_subject_seq;
ALTER TABLE events DROP COLUMN subject_seq;
DROP TABLE approval_requests;
DROP TABLE executions;
DROP TABLE agent_runs;
