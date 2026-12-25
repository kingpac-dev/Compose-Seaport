CREATE TABLE IF NOT EXISTS stack_previews (
    stack_id TEXT PRIMARY KEY REFERENCES stacks(id) ON DELETE CASCADE,
    parent_stack_id TEXT NOT NULL REFERENCES stacks(id) ON DELETE CASCADE,
    pr_number INTEGER NOT NULL,
    branch TEXT NOT NULL DEFAULT '',
    created_at BIGINT NOT NULL,
    UNIQUE (parent_stack_id, pr_number)
);

CREATE INDEX IF NOT EXISTS idx_stack_previews_parent ON stack_previews(parent_stack_id);

CREATE TABLE IF NOT EXISTS git_preview_envs (
    stack_id TEXT PRIMARY KEY REFERENCES stacks(id) ON DELETE CASCADE,
    env_enc TEXT NOT NULL DEFAULT '',
    updated_at BIGINT NOT NULL
);
