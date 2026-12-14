CREATE TABLE IF NOT EXISTS sys_license (
    id VARCHAR(64) NOT NULL CONSTRAINT pk_sys_license PRIMARY KEY,
    created_at TIMESTAMP NOT NULL DEFAULT (datetime('now', 'localtime')),
    deployment_id VARCHAR(64) NOT NULL,
    content TEXT,
    imported_at TIMESTAMP,
    imported_by VARCHAR(32),
    observed_at_unix_ms BIGINT NOT NULL DEFAULT 0
);
