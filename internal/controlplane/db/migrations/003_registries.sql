CREATE TABLE IF NOT EXISTS registries (
    id TEXT PRIMARY KEY,
    org_id TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    provider TEXT NOT NULL DEFAULT 'custom',
    url TEXT NOT NULL,
    username TEXT NOT NULL DEFAULT '',
    secret_id TEXT NOT NULL DEFAULT '',
    tls_skip_verify INTEGER NOT NULL DEFAULT 0,
    created_at BIGINT NOT NULL,
    updated_at BIGINT NOT NULL,
    UNIQUE(org_id, name)
);
CREATE INDEX IF NOT EXISTS idx_registries_org ON registries(org_id);
