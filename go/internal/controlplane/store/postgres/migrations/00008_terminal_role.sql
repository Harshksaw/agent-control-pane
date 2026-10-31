-- The role of a terminal session (D-046, D-059, approved in
-- docs/architecture/state-model.md): 'home' for the Home slot, '' for a
-- main or extra slot, which the tmux name tells apart. Set once when the
-- row is inserted, from the worker's announce, never updated; '' for every
-- row from before this migration. No index: it is read with the worker's
-- sessions, never looked up on its own. The tmux name already allows one
-- live ro-home per worker.

-- +goose Up

ALTER TABLE terminal_sessions
    ADD COLUMN role text NOT NULL DEFAULT ''
        CHECK (role IN ('', 'home'));

-- +goose Down

ALTER TABLE terminal_sessions DROP COLUMN role;
