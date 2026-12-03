-- +goose Up
CREATE TABLE posts (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    root_post_id UUID NOT NULL REFERENCES posts (id),
    author_id UUID NOT NULL REFERENCES accounts (id),
    parent_post_id UUID,
    body TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    deleted_at TIMESTAMPTZ,
    locked_at TIMESTAMPTZ,

    CONSTRAINT posts_id_root_unique UNIQUE (id, root_post_id),
    CONSTRAINT posts_parent_fk
        FOREIGN KEY (parent_post_id, root_post_id) REFERENCES posts (id, root_post_id),
    CONSTRAINT posts_root_check CHECK (
        (parent_post_id IS NULL AND root_post_id = id)
        OR (parent_post_id IS NOT NULL AND root_post_id <> id AND parent_post_id <> id)
    ),
    CONSTRAINT posts_body_check
        CHECK (char_length(body) BETWEEN 1 AND 10000 AND btrim(body) <> ''),
    CONSTRAINT posts_lock_check
        CHECK (locked_at IS NULL OR parent_post_id IS NULL)
);

CREATE INDEX posts_roots_page_idx
    ON posts (created_at DESC, id DESC)
    WHERE parent_post_id IS NULL AND deleted_at IS NULL;
CREATE INDEX posts_conversation_page_idx ON posts (root_post_id, created_at, id);
CREATE INDEX posts_replies_page_idx
    ON posts (parent_post_id, created_at, id) WHERE parent_post_id IS NOT NULL;
CREATE INDEX posts_author_id_idx ON posts (author_id);

CREATE TABLE mentions (
    post_id UUID NOT NULL REFERENCES posts (id) ON DELETE CASCADE,
    mentioned_account_id UUID NOT NULL REFERENCES accounts (id),

    PRIMARY KEY (post_id, mentioned_account_id)
);

CREATE INDEX mentions_account_id_idx ON mentions (mentioned_account_id);

CREATE TABLE reactions (
    post_id UUID NOT NULL REFERENCES posts (id) ON DELETE CASCADE,
    account_id UUID NOT NULL REFERENCES accounts (id),
    reaction_type VARCHAR(32) NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),

    PRIMARY KEY (post_id, account_id, reaction_type),
    CONSTRAINT reactions_type_check
        CHECK (char_length(reaction_type) BETWEEN 1 AND 32 AND btrim(reaction_type) <> '')
);

CREATE INDEX reactions_account_id_idx ON reactions (account_id);

-- +goose Down
DROP TABLE reactions;
DROP TABLE mentions;
DROP TABLE posts;
