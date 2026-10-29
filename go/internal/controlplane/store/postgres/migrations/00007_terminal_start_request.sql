-- The start or restart request (treq_...) whose announce created a
-- terminal session (D-051, approved in docs/architecture/state-model.md).
-- Set once when the row is inserted, never updated. Empty for a main
-- session, a session found on reconnect, and every row from before this
-- migration. No index: it is read with the worker's sessions, never looked
-- up on its own. The check matches the API's pattern for the field.

-- +goose Up

ALTER TABLE terminal_sessions
    ADD COLUMN start_request_id text NOT NULL DEFAULT ''
        CHECK (start_request_id = '' OR start_request_id ~ '^treq_[0-9a-z]{26}$');

-- +goose Down

ALTER TABLE terminal_sessions DROP COLUMN start_request_id;
