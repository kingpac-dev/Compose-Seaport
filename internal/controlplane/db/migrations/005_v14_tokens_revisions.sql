-- Compose Seaport v1.4: Scoped Personal Access Tokens (PAT) & Stack Revision History

CREATE TABLE IF NOT EXISTS api_tokens (
    id TEXT PRIMARY KEY,
    user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    token_prefix TEXT NOT NULL,
    token_hash TEXT NOT NULL UNIQUE,
    scope TEXT NOT NULL DEFAULT 'full',
    expires_at BIGINT NOT NULL DEFAULT 0,
    last_used_at BIGINT NOT NULL DEFAULT 0,
    created_at BIGINT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_api_tokens_user ON api_tokens(user_id);

CREATE TABLE IF NOT EXISTS stack_revisions (
    id TEXT PRIMARY KEY,
    stack_id TEXT NOT NULL REFERENCES stacks(id) ON DELETE CASCADE,
    revision_num INTEGER NOT NULL,
    actor_email TEXT NOT NULL DEFAULT '',
    message TEXT NOT NULL DEFAULT '',
    compose_filename TEXT NOT NULL DEFAULT 'compose.yaml',
    compose_yaml TEXT NOT NULL,
    dot_env_sealed TEXT NOT NULL DEFAULT '',
    created_at BIGINT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_stack_revisions_stack ON stack_revisions(stack_id, revision_num);
