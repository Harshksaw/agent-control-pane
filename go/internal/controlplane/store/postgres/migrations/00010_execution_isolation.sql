-- The isolation an execution was dispatched with (credential boundary
-- spec, CB4; approved in docs/architecture/state-model.md). The control
-- plane chooses it once, when it dispatches (execution.ChooseIsolation),
-- and re-sends the same dispatch on every hello, so it is stored rather
-- than chosen again: a worker whose run user stopped working must not be
-- sent a weaker isolation for an execution it may already run. Null only
-- for rows from before this migration, which no service wrote. Never
-- updated.

-- +goose Up

ALTER TABLE executions ADD COLUMN isolation text CHECK (isolation <> '');

-- +goose Down

ALTER TABLE executions DROP COLUMN isolation;
