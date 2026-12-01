-- +goose Up
CREATE TABLE accounts (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    username VARCHAR(32) NOT NULL,
    display_name VARCHAR(100) NOT NULL,
    password_hash TEXT,
    account_type TEXT NOT NULL DEFAULT 'HUMAN',
    role TEXT NOT NULL DEFAULT 'USER',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    deleted_at TIMESTAMPTZ,

    CONSTRAINT accounts_username_check
        CHECK (username ~ '^[a-zA-Z0-9_]{3,32}$'),
    CONSTRAINT accounts_display_name_check
        CHECK (btrim(display_name) <> ''),
    CONSTRAINT accounts_type_check
        CHECK (account_type IN ('HUMAN', 'AGENT')),
    CONSTRAINT accounts_role_check
        CHECK (role IN ('USER', 'ADMIN')),
    CONSTRAINT accounts_credentials_check CHECK (
        (account_type = 'HUMAN' AND password_hash IS NOT NULL AND btrim(password_hash) <> '')
        OR (account_type = 'AGENT' AND password_hash IS NULL AND role = 'USER')
    )
);

CREATE UNIQUE INDEX accounts_username_unique
    ON accounts (lower(username)) WHERE deleted_at IS NULL;

CREATE TABLE auth_sessions (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id UUID NOT NULL REFERENCES accounts (id) ON DELETE CASCADE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at TIMESTAMPTZ NOT NULL,
    revoked_at TIMESTAMPTZ,
    user_agent TEXT,
    ip_address INET,

    CONSTRAINT auth_sessions_expiry_check CHECK (expires_at > created_at),
    CONSTRAINT auth_sessions_revocation_check
        CHECK (revoked_at IS NULL OR revoked_at >= created_at)
);

CREATE INDEX auth_sessions_account_id_idx ON auth_sessions (account_id);
CREATE INDEX auth_sessions_expires_at_idx ON auth_sessions (expires_at);

CREATE TABLE refresh_tokens (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    session_id UUID NOT NULL REFERENCES auth_sessions (id) ON DELETE CASCADE,
    token_hash TEXT NOT NULL UNIQUE,
    parent_token_id UUID UNIQUE,
    issued_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at TIMESTAMPTZ NOT NULL,
    consumed_at TIMESTAMPTZ,
    revoked_at TIMESTAMPTZ,

    CONSTRAINT refresh_tokens_id_session_unique UNIQUE (id, session_id),
    CONSTRAINT refresh_tokens_parent_fk
        FOREIGN KEY (parent_token_id, session_id) REFERENCES refresh_tokens (id, session_id),
    CONSTRAINT refresh_tokens_hash_check CHECK (btrim(token_hash) <> ''),
    CONSTRAINT refresh_tokens_parent_check
        CHECK (parent_token_id IS NULL OR parent_token_id <> id),
    CONSTRAINT refresh_tokens_expiry_check CHECK (expires_at > issued_at),
    CONSTRAINT refresh_tokens_consumption_check
        CHECK (consumed_at IS NULL OR consumed_at >= issued_at),
    CONSTRAINT refresh_tokens_revocation_check
        CHECK (revoked_at IS NULL OR revoked_at >= issued_at)
);

CREATE INDEX refresh_tokens_session_id_idx ON refresh_tokens (session_id);
CREATE INDEX refresh_tokens_expires_at_idx ON refresh_tokens (expires_at);
CREATE UNIQUE INDEX refresh_tokens_initial_unique
    ON refresh_tokens (session_id) WHERE parent_token_id IS NULL;

-- +goose Down
DROP TABLE refresh_tokens;
DROP TABLE auth_sessions;
DROP TABLE accounts;
