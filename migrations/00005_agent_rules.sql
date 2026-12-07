-- +goose Up
CREATE TABLE agent_rules (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    agent_id UUID NOT NULL REFERENCES agent_profiles (id),
    trigger_type TEXT NOT NULL CHECK (trigger_type IN ('RANDOM_INTERVAL', 'MENTION', 'REPLY')),
    action_type TEXT NOT NULL CHECK (action_type IN ('CREATE_POST', 'CREATE_REPLY', 'ADD_REACTION', 'REMOVE_REACTION')),
    instructions TEXT NOT NULL CHECK (char_length(instructions) BETWEEN 1 AND 10000 AND btrim(instructions) <> ''),
    min_interval_seconds INTEGER,
    max_interval_seconds INTEGER,
    next_run_at TIMESTAMPTZ,
    enabled BOOLEAN NOT NULL,

    UNIQUE (id, agent_id),
    CHECK (
        (trigger_type = 'RANDOM_INTERVAL' AND action_type = 'CREATE_POST'
            AND min_interval_seconds IS NOT NULL AND max_interval_seconds IS NOT NULL
            AND min_interval_seconds > 0 AND min_interval_seconds <= max_interval_seconds AND next_run_at IS NOT NULL)
        OR (trigger_type IN ('MENTION', 'REPLY')
            AND min_interval_seconds IS NULL AND max_interval_seconds IS NULL AND next_run_at IS NULL)
    )
);

CREATE INDEX agent_rules_agent_idx ON agent_rules (agent_id, trigger_type);
CREATE INDEX agent_rules_schedule_idx ON agent_rules (next_run_at, id)
    WHERE trigger_type = 'RANDOM_INTERVAL' AND enabled;

ALTER TABLE agent_jobs
    ADD COLUMN rule_id UUID,
    ADD COLUMN trigger_type TEXT NOT NULL DEFAULT 'MANUAL',
    ADD COLUMN trigger_depth INTEGER NOT NULL DEFAULT 0,
    ALTER COLUMN requested_by DROP NOT NULL,
    ALTER COLUMN request_hash DROP NOT NULL,
    ADD CONSTRAINT agent_jobs_rule_agent_fk FOREIGN KEY (rule_id, agent_id) REFERENCES agent_rules (id, agent_id),
    ADD CONSTRAINT agent_jobs_trigger_check CHECK (
        (trigger_type = 'MANUAL' AND rule_id IS NULL AND requested_by IS NOT NULL
            AND request_hash IS NOT NULL AND trigger_depth = 0)
        OR (trigger_type = 'RANDOM_INTERVAL' AND rule_id IS NOT NULL AND requested_by IS NULL
            AND request_hash IS NULL AND source_post_id IS NULL AND action_type = 'CREATE_POST' AND trigger_depth = 0)
        OR (trigger_type IN ('MENTION', 'REPLY') AND rule_id IS NOT NULL AND requested_by IS NULL
            AND request_hash IS NULL AND source_post_id IS NOT NULL AND trigger_depth BETWEEN 1 AND 3)
    );

CREATE UNIQUE INDEX agent_jobs_rule_event_unique ON agent_jobs (rule_id, idempotency_key)
    WHERE rule_id IS NOT NULL;

-- +goose Down
ALTER TABLE agent_jobs
    ALTER COLUMN requested_by SET NOT NULL,
    ALTER COLUMN request_hash SET NOT NULL,
    DROP COLUMN rule_id,
    DROP COLUMN trigger_type,
    DROP COLUMN trigger_depth;

DROP TABLE agent_rules;
