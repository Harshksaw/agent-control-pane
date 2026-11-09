-- Workspace memory (D-078, approved in docs/architecture/state-model.md).
-- Three owner columns, never written by the worker: the tab and panel last
-- selected on a worker's page, and a terminal session's name. Null means
-- "not set". No index: each is read with its row, never looked up.

-- +goose Up

ALTER TABLE workers ADD COLUMN view_tab text
	CHECK (view_tab IS NULL OR view_tab ~ '^[A-Za-z0-9_.-]{1,64}$');
ALTER TABLE workers ADD COLUMN view_panel text
	CHECK (view_panel IS NULL OR view_panel IN ('terminal', 'activity', 'sessions', 'details'));
ALTER TABLE terminal_sessions ADD COLUMN title text
	CHECK (title IS NULL OR char_length(title) BETWEEN 1 AND 60);

-- +goose Down

ALTER TABLE terminal_sessions DROP COLUMN title;
ALTER TABLE workers DROP COLUMN view_panel;
ALTER TABLE workers DROP COLUMN view_tab;
