package apidesc

import (
	"cmp"
	"slices"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"

	"github.com/coldsmirk/vef-framework-go/api"
	"github.com/coldsmirk/vef-framework-go/version"
)

// JSONSchemaDialect is the JSON Schema dialect URI declared at the top level of
// every exported API manifest (matching OpenAPI 3.1's jsonSchemaDialect).
const JSONSchemaDialect = "https://json-schema.org/draft/2020-12/schema"

// Manifest is the application's API surface, rendered as JSON Schema data.
//
// It carries no timestamp and everything in it is sorted, so the file is
// byte-stable for an unchanged API. That is the point: the manifest is meant
// to be committed, and a reviewer reading its diff is reading the change to
// the contract.
type Manifest struct {
	// Framework is the version of the framework that produced the manifest.
	Framework string `json:"framework"`
	// JSONSchemaDialect identifies the JSON Schema draft used by all schemas in the manifest.
	JSONSchemaDialect string `json:"jsonSchemaDialect"`
	// Resources are the registered API resources, ordered by name and version.
	Resources []ManifestResource `json:"resources"`
	// Schemas is the shared JSON Schema 2020-12 table of named Go structs
	// referenced via "#/schemas/<escaped-key>".
	Schemas map[string]*jsonschema.Schema `json:"schemas,omitempty"`
}

// ManifestResource is one registered API resource in a manifest.
type ManifestResource struct {
	// Name is the resource name operations are addressed under.
	Name string `json:"name"`
	// Kind is "rpc" or "rest".
	Kind string `json:"kind"`
	// Version is the resource's API version.
	Version string `json:"version"`
	// Operations are the resource's operations, ordered by action.
	Operations []ManifestOperation `json:"operations"`
}

// ManifestOperation is one callable endpoint in a manifest.
type ManifestOperation struct {
	// Action is the operation name.
	Action string `json:"action"`
	// Auth is the authentication strategy this operation is served under. It
	// belongs to the operation rather than the resource because an operation
	// may override it — security/auth mixes a public login with authenticated
	// reads on one resource.
	Auth string `json:"auth"`
	// Permission is the token a caller must hold, empty when unrestricted.
	Permission string `json:"permission,omitempty"`
	// Audit reports whether the operation writes an audit record.
	Audit bool `json:"audit,omitempty"`
	// ReadOnly reports whether the operation declared itself a side-effect-free query.
	ReadOnly bool `json:"readOnly,omitempty"`
	// TimeoutMs is the request timeout in milliseconds.
	TimeoutMs int64 `json:"timeoutMs,omitempty"`
	// RateLimit is the operation's effective rate limit.
	RateLimit *RateLimit `json:"rateLimit,omitempty"`
	// Params is the JSON Schema of Request.Params, omitted when none.
	Params *jsonschema.Schema `json:"params,omitempty"`
	// Meta is the JSON Schema of Request.Meta, omitted when none.
	Meta *jsonschema.Schema `json:"meta,omitempty"`
	// Result is the JSON Schema of the result envelope's data payload, omitted when undeclared.
	Result *jsonschema.Schema `json:"result,omitempty"`
}

type resourceKey struct {
	name    string
	version string
}

// Build renders an engine's registered operations into a manifest.
func Build(operations []*api.Operation) Manifest {
	return Describe(operations).Manifest()
}

// Manifest renders the catalog as a byte-stable export manifest.
func (c *Catalog) Manifest() Manifest {
	byResource := make(map[resourceKey]*ManifestResource)

	for _, op := range c.operations {
		key := resourceKey{name: op.Resource, version: op.Version}

		resource, ok := byResource[key]
		if !ok {
			resource = &ManifestResource{
				Name:    op.Resource,
				Kind:    op.Kind,
				Version: op.Version,
			}
			byResource[key] = resource
		}

		resource.Operations = append(resource.Operations, ManifestOperation{
			Action:     op.Action,
			Auth:       op.Auth,
			Permission: op.Permission,
			Audit:      op.Audit,
			ReadOnly:   op.ReadOnly,
			TimeoutMs:  op.TimeoutMs,
			RateLimit:  op.RateLimit,
			Params:     op.Params,
			Meta:       op.Meta,
			Result:     op.Result,
		})
	}

	resources := make([]ManifestResource, 0, len(byResource))
	for _, resource := range byResource {
		slices.SortFunc(resource.Operations, func(a, b ManifestOperation) int {
			return strings.Compare(a.Action, b.Action)
		})

		resources = append(resources, *resource)
	}

	slices.SortFunc(resources, func(a, b ManifestResource) int {
		return cmp.Or(
			strings.Compare(a.Name, b.Name),
			strings.Compare(a.Version, b.Version),
		)
	})

	return Manifest{
		Framework:         version.VEFVersion,
		JSONSchemaDialect: JSONSchemaDialect,
		Resources:         resources,
		Schemas:           c.Schemas(),
	}
}
