package formapi

import (
	"github.com/coldsmirk/vef-framework-go/formapi"
	"github.com/coldsmirk/vef-framework-go/orm"
)

const (
	channelParams = "params"
	channelMeta   = "meta"
)

// EntryStatus describes how a stored sys_form_api row aligns with the live
// API descriptor catalog.
type EntryStatus string

const (
	// StatusOK means the referenced RPC operation exists, is declared read-only,
	// and every configured parameter still exists in its channel schema.
	StatusOK EntryStatus = "ok"
	// StatusOperationMissing means the referenced operation is no longer registered.
	StatusOperationMissing EntryStatus = "operation_missing"
	// StatusNotReadOnly means the operation is no longer an RPC read-only endpoint.
	StatusNotReadOnly EntryStatus = "not_read_only"
	// StatusParamsStale means at least one configured parameter no longer exists
	// in the operation's described channel schema.
	StatusParamsStale EntryStatus = "params_stale"
)

// ParamConfig stores one administrator-selected parameter exposed to the form
// designer on a sys_form_api entry.
type ParamConfig struct {
	In           string                `json:"in"`
	Name         string                `json:"name"`
	Label        string                `json:"label,omitempty"`
	Description  string                `json:"description,omitempty"`
	DefaultValue *formapi.DynamicValue `json:"defaultValue,omitempty"`
}

// Entry is the persisted sys_form_api record storing deployment-specific
// selections for an exposed read-only RPC operation.
type Entry struct {
	orm.BaseModel `bun:"table:sys_form_api,alias:sfa"`
	orm.FullAuditedModel

	Resource    string                 `json:"resource" bun:"resource"`
	Action      string                 `json:"action" bun:"action"`
	Version     string                 `json:"version" bun:"version"`
	Label       string                 `json:"label" bun:"label"`
	Description string                 `json:"description,omitempty" bun:"description"`
	GroupName   string                 `json:"groupName,omitempty" bun:"group_name"`
	SortOrder   int                    `json:"sortOrder" bun:"sort_order"`
	Mapping     *formapi.OptionMapping `json:"mapping,omitempty" bun:"mapping,type:jsonb,nullzero"`
	Params      []ParamConfig          `json:"params,omitempty" bun:"params,type:jsonb,nullzero"`
	IsEnabled   bool                   `json:"isEnabled" bun:"is_enabled"`
}

// EntryListItem is one row returned by sys/form_api.find_page, pairing the
// stored entry with its live drift status and operation permission.
type EntryListItem struct {
	Entry

	Status     EntryStatus `json:"status"`
	Permission string      `json:"permission,omitempty"`
}

// CandidateOperation is an uncataloged read-only RPC operation returned by
// sys/form_api.find_candidates.
type CandidateOperation struct {
	Resource       string `json:"resource"`
	Action         string `json:"action"`
	Version        string `json:"version"`
	Permission     string `json:"permission,omitempty"`
	ResultDeclared bool   `json:"resultDeclared"`
}

// OperationParam describes one parameter property derived from an operation's
// params or meta JSON Schema.
type OperationParam struct {
	In       string `json:"in"`
	Name     string `json:"name"`
	Title    string `json:"title,omitempty"`
	Required bool   `json:"required"`
	Type     string `json:"type"`
}

// RecordField describes one scalar or array field path derived from an
// operation's declared result record schema.
type RecordField struct {
	Path  string `json:"path"`
	Label string `json:"label"`
}

// OperationDescription is the live descriptor view returned by
// sys/form_api.describe_operation.
type OperationDescription struct {
	Resource       string           `json:"resource"`
	Action         string           `json:"action"`
	Version        string           `json:"version"`
	Kind           string           `json:"kind"`
	ReadOnly       bool             `json:"readOnly"`
	Permission     string           `json:"permission,omitempty"`
	Params         []OperationParam `json:"params"`
	Meta           []OperationParam `json:"meta"`
	ParamsOpen     bool             `json:"paramsOpen,omitempty"`
	MetaOpen       bool             `json:"metaOpen,omitempty"`
	Fields         []RecordField    `json:"fields"`
	ArrayFields    []RecordField    `json:"arrayFields"`
	ResultDeclared bool             `json:"resultDeclared"`
}

// CatalogParam matches React DataSourceApiParam for designer consumption.
type CatalogParam struct {
	In           string                `json:"in"`
	Name         string                `json:"name"`
	Label        string                `json:"label,omitempty"`
	Description  string                `json:"description,omitempty"`
	Required     bool                  `json:"required,omitempty"`
	DefaultValue *formapi.DynamicValue `json:"defaultValue,omitempty"`
}

// CatalogAPI matches React DataSourceApi for designer consumption.
type CatalogAPI struct {
	Label       string                 `json:"label"`
	Description string                 `json:"description,omitempty"`
	Group       string                 `json:"group,omitempty"`
	Resource    string                 `json:"resource"`
	Action      string                 `json:"action"`
	Version     string                 `json:"version,omitempty"`
	Mapping     *formapi.OptionMapping `json:"mapping,omitempty"`
	Params      []CatalogParam         `json:"params,omitempty"`
	Fields      []RecordField          `json:"fields,omitempty"`
}
