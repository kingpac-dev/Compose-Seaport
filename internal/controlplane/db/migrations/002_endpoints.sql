CREATE TABLE IF NOT EXISTS endpoint_groups (
    id TEXT PRIMARY KEY,
    org_id TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    tags_json TEXT NOT NULL DEFAULT '[]',
    portainer_conn_id TEXT NOT NULL DEFAULT '',
    portainer_group_id INTEGER NOT NULL DEFAULT 0,
    created_at BIGINT NOT NULL,
    UNIQUE(org_id, name)
);

CREATE TABLE IF NOT EXISTS endpoint_tags (
    id TEXT PRIMARY KEY,
    org_id TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    portainer_conn_id TEXT NOT NULL DEFAULT '',
    portainer_tag_id INTEGER NOT NULL DEFAULT 0,
    created_at BIGINT NOT NULL,
    UNIQUE(org_id, name)
);

CREATE TABLE IF NOT EXISTS endpoints (
    id TEXT PRIMARY KEY,
    org_id TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    env_type TEXT NOT NULL,
    connect_mode TEXT NOT NULL,
    url TEXT NOT NULL,
    public_url TEXT NOT NULL DEFAULT '',
    group_id TEXT NOT NULL DEFAULT '',
    group_name TEXT NOT NULL DEFAULT 'Unassigned',
    tags_json TEXT NOT NULL DEFAULT '[]',
    status TEXT NOT NULL DEFAULT 'online',
    tls_enabled INTEGER NOT NULL DEFAULT 0,
    tls_skip_verify INTEGER NOT NULL DEFAULT 0,
    tls_secret_id TEXT NOT NULL DEFAULT '',
    node_id TEXT NOT NULL DEFAULT '',
    portainer_conn_id TEXT NOT NULL DEFAULT '',
    portainer_endpoint_id INTEGER NOT NULL DEFAULT 0,
    snapshot_json TEXT NOT NULL DEFAULT '{}',
    last_check_at BIGINT NOT NULL DEFAULT 0,
    created_at BIGINT NOT NULL,
    updated_at BIGINT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_endpoints_org ON endpoints(org_id, group_name, name);

CREATE TABLE IF NOT EXISTS endpoint_access (
    id TEXT PRIMARY KEY,
    endpoint_id TEXT NOT NULL REFERENCES endpoints(id) ON DELETE CASCADE,
    user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    role TEXT NOT NULL,
    created_at BIGINT NOT NULL,
    UNIQUE(endpoint_id, user_id)
);

CREATE TABLE IF NOT EXISTS endpoint_join_links (
    token_id TEXT PRIMARY KEY,
    endpoint_id TEXT NOT NULL REFERENCES endpoints(id) ON DELETE CASCADE,
    created_at BIGINT NOT NULL
);
