CREATE TABLE IF NOT EXISTS sys_form_api (
    id VARCHAR(32) NOT NULL CONSTRAINT pk_sys_form_api PRIMARY KEY,
    created_at TIMESTAMP NOT NULL DEFAULT LOCALTIMESTAMP,
    updated_at TIMESTAMP NOT NULL DEFAULT LOCALTIMESTAMP,
    created_by VARCHAR(32) NOT NULL DEFAULT 'system',
    updated_by VARCHAR(32) NOT NULL DEFAULT 'system',
    resource VARCHAR(128) NOT NULL,
    action VARCHAR(128) NOT NULL,
    version VARCHAR(32) NOT NULL DEFAULT 'v1',
    label VARCHAR(128) NOT NULL,
    description VARCHAR(512) NOT NULL DEFAULT '',
    group_name VARCHAR(64) NOT NULL DEFAULT '',
    sort_order INTEGER NOT NULL DEFAULT 0,
    mapping JSONB,
    params JSONB,
    is_enabled BOOLEAN NOT NULL DEFAULT true,
    CONSTRAINT uk_sys_form_api__resource_action_version UNIQUE (resource, action, version)
);

CREATE INDEX IF NOT EXISTS idx_sys_form_api__group_name_sort_order ON sys_form_api (group_name, sort_order);

COMMENT ON TABLE sys_form_api IS 'Form API Catalog';
COMMENT ON COLUMN sys_form_api.id IS 'ID';
COMMENT ON COLUMN sys_form_api.created_at IS 'Created';
COMMENT ON COLUMN sys_form_api.updated_at IS 'Updated';
COMMENT ON COLUMN sys_form_api.created_by IS 'Creator';
COMMENT ON COLUMN sys_form_api.updated_by IS 'Updater';
COMMENT ON COLUMN sys_form_api.resource IS 'API Resource';
COMMENT ON COLUMN sys_form_api.action IS 'API Action';
COMMENT ON COLUMN sys_form_api.version IS 'API Version';
COMMENT ON COLUMN sys_form_api.label IS 'Display Label';
COMMENT ON COLUMN sys_form_api.description IS 'Description';
COMMENT ON COLUMN sys_form_api.group_name IS 'Group Name';
COMMENT ON COLUMN sys_form_api.sort_order IS 'Sort Order';
COMMENT ON COLUMN sys_form_api.mapping IS 'Option Mapping';
COMMENT ON COLUMN sys_form_api.params IS 'Exposed Parameters';
COMMENT ON COLUMN sys_form_api.is_enabled IS 'Enabled';
