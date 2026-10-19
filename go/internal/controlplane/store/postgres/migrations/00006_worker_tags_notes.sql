-- A worker's tags and notes as its owner sets them in the dashboard (D-034,
-- approved in docs/architecture/state-model.md). Like name and icon, a
-- hello never writes them. No tags is the empty array; no notes is null.
-- The API normalises and validates both; the checks only keep out what
-- could never be valid.

-- +goose Up

ALTER TABLE workers
    ADD COLUMN tags text[] NOT NULL DEFAULT '{}' CHECK (cardinality(tags) <= 12),
    ADD COLUMN notes text CHECK (notes <> '' AND char_length(notes) <= 4000);

-- +goose Down

ALTER TABLE workers DROP COLUMN notes, DROP COLUMN tags;
