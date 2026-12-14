CREATE TABLE IF NOT EXISTS sys_license (
    id VARCHAR(64) NOT NULL COMMENT 'Product Code',
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP COMMENT 'Created',
    deployment_id VARCHAR(64) NOT NULL COMMENT 'Deployment ID',
    content TEXT COMMENT 'License File',
    imported_at DATETIME COMMENT 'Imported',
    imported_by VARCHAR(32) COMMENT 'Importer',
    observed_at_unix_ms BIGINT NOT NULL DEFAULT 0 COMMENT 'Latest Observed Time (Unix ms)',
    CONSTRAINT pk_sys_license PRIMARY KEY (id)
) COMMENT 'Product License';
