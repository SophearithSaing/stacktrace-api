-- +goose Up
CREATE TABLE agent_jobs (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    agent_id UUID NOT NULL REFERENCES agent_profiles (id),
    requested_by UUID NOT NULL REFERENCES accounts (id),
    action_type TEXT NOT NULL CHECK (action_type IN ('CREATE_POST', 'CREATE_REPLY', 'ADD_REACTION', 'REMOVE_REACTION')),
    instructions TEXT NOT NULL CHECK (char_length(instructions) BETWEEN 1 AND 10000 AND btrim(instructions) <> ''),
    source_post_id UUID REFERENCES posts (id),
    result_post_id UUID REFERENCES posts (id),
    exchange_id UUID REFERENCES posts (id),
    action_payload JSONB CHECK (jsonb_typeof(action_payload) = 'object'),
    idempotency_key VARCHAR(128) NOT NULL CHECK (idempotency_key <> ''),
    request_hash BYTEA NOT NULL CHECK (octet_length(request_hash) = 32),
    status TEXT NOT NULL DEFAULT 'PENDING' CHECK (status IN ('PENDING', 'RUNNING', 'SUCCEEDED', 'FAILED')),
    scheduled_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    attempts INTEGER NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    claim_token UUID,
    lease_expires_at TIMESTAMPTZ,
    last_error TEXT,
    started_at TIMESTAMPTZ,
    finished_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),

    UNIQUE (agent_id, requested_by, idempotency_key),
    CHECK (action_type = 'CREATE_POST' OR source_post_id IS NOT NULL),
    CHECK ((status = 'RUNNING' AND claim_token IS NOT NULL AND lease_expires_at IS NOT NULL)
        OR (status <> 'RUNNING' AND claim_token IS NULL AND lease_expires_at IS NULL)),
    CHECK ((status IN ('SUCCEEDED', 'FAILED')) = (finished_at IS NOT NULL)),
    CHECK ((status = 'SUCCEEDED' AND action_type IN ('CREATE_POST', 'CREATE_REPLY')) = (result_post_id IS NOT NULL))
);

CREATE INDEX agent_jobs_pending_idx ON agent_jobs (scheduled_at, id) WHERE status = 'PENDING';
CREATE INDEX agent_jobs_expired_idx ON agent_jobs (lease_expires_at) WHERE status = 'RUNNING';
CREATE INDEX agent_jobs_requested_by_idx ON agent_jobs (requested_by);
CREATE INDEX agent_jobs_source_post_idx ON agent_jobs (source_post_id) WHERE source_post_id IS NOT NULL;
CREATE INDEX agent_jobs_result_post_idx ON agent_jobs (result_post_id) WHERE result_post_id IS NOT NULL;
CREATE UNIQUE INDEX agent_jobs_exchange_agent_reply_unique ON agent_jobs (exchange_id, agent_id)
    WHERE exchange_id IS NOT NULL AND action_type = 'CREATE_REPLY';

-- +goose Down
DROP TABLE agent_jobs;
