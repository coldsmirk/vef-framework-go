CREATE TABLE IF NOT EXISTS sys_license (
    id VARCHAR(64) NOT NULL CONSTRAINT pk_sys_license PRIMARY KEY,
    created_at TIMESTAMP NOT NULL DEFAULT LOCALTIMESTAMP,
    deployment_id VARCHAR(64) NOT NULL,
    content TEXT,
    imported_at TIMESTAMP,
    imported_by VARCHAR(32),
    observed_at_unix_ms BIGINT NOT NULL DEFAULT 0
);

COMMENT ON TABLE sys_license IS 'Product License';
COMMENT ON COLUMN sys_license.id IS 'Product Code';
COMMENT ON COLUMN sys_license.created_at IS 'Created';
COMMENT ON COLUMN sys_license.deployment_id IS 'Deployment ID';
COMMENT ON COLUMN sys_license.content IS 'License File';
COMMENT ON COLUMN sys_license.imported_at IS 'Imported';
COMMENT ON COLUMN sys_license.imported_by IS 'Importer';
COMMENT ON COLUMN sys_license.observed_at_unix_ms IS 'Latest Observed Time (Unix ms)';
