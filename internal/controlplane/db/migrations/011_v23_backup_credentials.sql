CREATE TABLE IF NOT EXISTS backup_config_secrets (
    config_id TEXT PRIMARY KEY REFERENCES backup_configs(id) ON DELETE CASCADE,
    s3_access_key_enc TEXT NOT NULL DEFAULT '',
    s3_secret_key_enc TEXT NOT NULL DEFAULT '',
    restic_password_enc TEXT NOT NULL DEFAULT '',
    updated_at BIGINT NOT NULL
);

CREATE TABLE IF NOT EXISTS backup_run_details (
    run_id TEXT PRIMARY KEY REFERENCES backup_runs(id) ON DELETE CASCADE,
    details_json TEXT NOT NULL DEFAULT '{}',
    created_at BIGINT NOT NULL
);
