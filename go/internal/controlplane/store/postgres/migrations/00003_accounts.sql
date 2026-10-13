-- Accounts and worker joining (D-009, approved in D-015). Approved in
-- docs/architecture/state-model.md. Tokens, codes and secrets are stored only
-- as SHA-256: they carry 32 random bytes (codes 40 bits, single use and
-- short-lived), so a fast hash is enough and lookups stay indexed.

-- +goose Up

CREATE TABLE accounts (
    id            text PRIMARY KEY CHECK (id ~ '^acct_[0-9a-z]{26}$'),
    email         text        NOT NULL CHECK (email <> ''),
    -- argon2id PHC string. Null for an account with no password, so GitHub
    -- or Google sign-in can be added later (design §9).
    password_hash text,
    created_at    timestamptz NOT NULL,
    last_login_at timestamptz
);

CREATE UNIQUE INDEX accounts_email_ci ON accounts (lower(email));

CREATE TABLE login_sessions (
    id           text PRIMARY KEY CHECK (id ~ '^login_[0-9a-z]{26}$'),
    account_id   text        NOT NULL REFERENCES accounts (id),
    token_hash   bytea       NOT NULL UNIQUE CHECK (octet_length(token_hash) = 32),
    created_at   timestamptz NOT NULL,
    last_seen_at timestamptz NOT NULL,
    expires_at   timestamptz NOT NULL,
    revoked_at   timestamptz
);

CREATE INDEX login_sessions_by_account ON login_sessions (account_id);

CREATE TABLE join_codes (
    id                text PRIMARY KEY CHECK (id ~ '^join_[0-9a-z]{26}$'),
    account_id        text        NOT NULL REFERENCES accounts (id),
    code_hash         bytea       NOT NULL UNIQUE CHECK (octet_length(code_hash) = 32),
    created_at        timestamptz NOT NULL,
    expires_at        timestamptz NOT NULL,
    used_at           timestamptz,
    used_by_worker_id text REFERENCES workers (id),
    CHECK ((used_at IS NULL) = (used_by_worker_id IS NULL))
);

CREATE INDEX join_codes_by_account ON join_codes (account_id);

CREATE TABLE worker_credentials (
    id           text PRIMARY KEY CHECK (id ~ '^wcred_[0-9a-z]{26}$'),
    worker_id    text        NOT NULL REFERENCES workers (id),
    secret_hash  bytea       NOT NULL UNIQUE CHECK (octet_length(secret_hash) = 32),
    created_at   timestamptz NOT NULL,
    last_used_at timestamptz,
    revoked_at   timestamptz
);

-- Mirrors worker_sessions_one_open_per_worker: one live secret per worker.
-- Re-joining revokes the old row, so the history of a worker's keys is kept.
CREATE UNIQUE INDEX worker_credentials_one_live_per_worker
    ON worker_credentials (worker_id) WHERE revoked_at IS NULL;

-- The owning account. Null for a worker that has never joined; its first
-- join claims it. Terminal sessions are owned through their worker.
ALTER TABLE workers ADD COLUMN account_id text REFERENCES accounts (id);

CREATE INDEX workers_by_account ON workers (account_id);

-- +goose Down

DROP INDEX workers_by_account;
ALTER TABLE workers DROP COLUMN account_id;
DROP TABLE worker_credentials;
DROP TABLE join_codes;
DROP TABLE login_sessions;
DROP TABLE accounts;
