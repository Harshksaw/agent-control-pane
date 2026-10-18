-- A worker's name and icon as its owner sets them in the dashboard (D-032,
-- approved in docs/architecture/state-model.md). display_name stays what the
-- machine reports on every connect; these two are never written by a hello.
-- Null means "not set": the dashboard then shows display_name and an icon
-- derived from the id. The API validates both; the checks only keep out
-- what could never be valid.

-- +goose Up

ALTER TABLE workers
    ADD COLUMN name text CHECK (name <> '' AND char_length(name) <= 64),
    ADD COLUMN icon text CHECK (icon ~ '^[a-z-]+:[a-z]+$');

-- +goose Down

ALTER TABLE workers DROP COLUMN icon, DROP COLUMN name;
