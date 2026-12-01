package formapi

import "errors"

var (
	// ErrSchemaOutdated indicates the sys_form_api table is missing or lacks
	// required columns, primary key, or unique constraints.
	ErrSchemaOutdated = errors.New("formapi schema is outdated")
	// ErrInspectorNotBound indicates the service was queried before the API
	// engine inspector was bound during startup.
	ErrInspectorNotBound = errors.New("formapi: api engine inspector is not bound")
	// ErrEngineInspectorUnsupported indicates the registered api.Engine does
	// not implement api.EngineInspector.
	ErrEngineInspectorUnsupported = errors.New("formapi: api.Engine does not implement api.EngineInspector")
)
