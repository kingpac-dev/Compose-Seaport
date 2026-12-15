-- Compose Seaport v1.6: Persistent Node Maintenance / Cordon State
CREATE TABLE IF NOT EXISTS node_maintenance (
    node_id TEXT PRIMARY KEY REFERENCES nodes(id) ON DELETE CASCADE,
    updated_at BIGINT NOT NULL
);
