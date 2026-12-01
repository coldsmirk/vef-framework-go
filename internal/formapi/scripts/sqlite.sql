CREATE TABLE IF NOT EXISTS sys_form_api (
    id VARCHAR(32) NOT NULL CONSTRAINT pk_sys_form_api PRIMARY KEY,
    created_at TIMESTAMP NOT NULL DEFAULT (datetime('now', 'localtime')),
    updated_at TIMESTAMP NOT NULL DEFAULT (datetime('now', 'localtime')),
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
    is_enabled BOOLEAN NOT NULL DEFAULT 1,
    CONSTRAINT uk_sys_form_api__resource_action_version UNIQUE (resource, action, version)
);

CREATE INDEX IF NOT EXISTS idx_sys_form_api__group_name_sort_order ON sys_form_api (group_name, sort_order);
