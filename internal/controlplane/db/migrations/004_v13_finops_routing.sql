-- Compose Seaport v1.3: FinOps Telemetry History & Multi-Region Geo-Failover Proxy Policies

CREATE TABLE IF NOT EXISTS telemetry_samples (
    id TEXT PRIMARY KEY,
    org_id TEXT NOT NULL,
    node_id TEXT NOT NULL,
    sampled_at BIGINT NOT NULL,
    memory_current BIGINT NOT NULL DEFAULT 0,
    memory_actual BIGINT NOT NULL DEFAULT 0,
    memory_shmem BIGINT NOT NULL DEFAULT 0,
    shmem_ratio_pct DOUBLE PRECISION NOT NULL DEFAULT 0,
    cfs_throttle_pct DOUBLE PRECISION NOT NULL DEFAULT 0,
    disk_free_bytes BIGINT NOT NULL DEFAULT 0,
    disk_total_bytes BIGINT NOT NULL DEFAULT 0
);

CREATE INDEX IF NOT EXISTS idx_telemetry_samples_node_time ON telemetry_samples(node_id, sampled_at);

CREATE TABLE IF NOT EXISTS proxy_route_policies (
    route_id TEXT PRIMARY KEY REFERENCES proxy_routes(id) ON DELETE CASCADE,
    geo_region TEXT NOT NULL DEFAULT 'global',
    lb_policy TEXT NOT NULL DEFAULT 'first',
    health_path TEXT NOT NULL DEFAULT '',
    health_interval_sec INTEGER NOT NULL DEFAULT 15,
    failover_addrs_json TEXT NOT NULL DEFAULT '[]',
    updated_at BIGINT NOT NULL
);
