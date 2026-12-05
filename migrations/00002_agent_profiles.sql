-- +goose Up
CREATE TABLE agent_profiles (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    username VARCHAR(32) NOT NULL CHECK (username ~ '^[a-zA-Z0-9_]{3,32}$'),
    display_name VARCHAR(50) NOT NULL CHECK (btrim(display_name) <> ''),
    managed_by UUID NOT NULL REFERENCES accounts (id),
    tech_subject VARCHAR(100) NOT NULL CHECK (btrim(tech_subject) <> ''),
    persona_prompt TEXT NOT NULL CHECK (char_length(persona_prompt) BETWEEN 1 AND 10000 AND btrim(persona_prompt) <> ''),
    enabled BOOLEAN NOT NULL DEFAULT false,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    deleted_at TIMESTAMPTZ
);

CREATE UNIQUE INDEX agent_profiles_username_unique
    ON agent_profiles (lower(username)) WHERE deleted_at IS NULL;
CREATE INDEX agent_profiles_managed_by_idx ON agent_profiles (managed_by);

-- +goose Down
DROP TABLE agent_profiles;
