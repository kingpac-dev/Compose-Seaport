CREATE TABLE IF NOT EXISTS git_stack_configs (
    stack_id TEXT PRIMARY KEY REFERENCES stacks(id) ON DELETE CASCADE,
    build_method TEXT NOT NULL DEFAULT 'web_editor',
    repo_url TEXT NOT NULL DEFAULT '',
    reference TEXT NOT NULL DEFAULT 'refs/heads/main',
    compose_path TEXT NOT NULL DEFAULT 'docker-compose.yml',
    additional_paths_json TEXT NOT NULL DEFAULT '[]',
    auth_enabled INTEGER NOT NULL DEFAULT 0,
    auth_username TEXT NOT NULL DEFAULT '',
    auth_password_enc TEXT NOT NULL DEFAULT '',
    skip_tls_verify INTEGER NOT NULL DEFAULT 0,
    gitops_updates INTEGER NOT NULL DEFAULT 0,
    last_commit_sha TEXT NOT NULL DEFAULT '',
    access_mode TEXT NOT NULL DEFAULT 'restricted',
    updated_at BIGINT NOT NULL
);

CREATE TABLE IF NOT EXISTS git_stack_env_baselines (
    stack_id TEXT PRIMARY KEY REFERENCES stacks(id) ON DELETE CASCADE,
    repo_env_enc TEXT NOT NULL DEFAULT '',
    updated_at BIGINT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_git_stack_configs_method ON git_stack_configs(build_method);
CREATE INDEX IF NOT EXISTS idx_git_stack_configs_gitops ON git_stack_configs(gitops_updates, updated_at);
