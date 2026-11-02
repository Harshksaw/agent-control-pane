-- When the owner removed a worker (D-060, approved in
-- docs/architecture/state-model.md). Null for a worker that was never
-- removed, or that joined again since. A removed worker is hidden from
-- every owner-scoped read and cannot connect; no row is deleted. No index:
-- it is read with the worker's row, never looked up on its own.

-- +goose Up

ALTER TABLE workers ADD COLUMN removed_at timestamptz;

-- +goose Down

ALTER TABLE workers DROP COLUMN removed_at;
