package apidesc

import (
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"

	"github.com/coldsmirk/vef-framework-go/api"
	"github.com/coldsmirk/vef-framework-go/internal/api/handler"
	"github.com/coldsmirk/vef-framework-go/internal/api/param"
	"github.com/coldsmirk/vef-framework-go/internal/api/shared"
)

// RateLimit is an operation's effective request budget.
type RateLimit struct {
	// Max is the number of requests allowed per period.
	Max int `json:"max"`
	// PeriodMs is the window length in milliseconds.
	PeriodMs int64 `json:"periodMs"`
}

// Operation is the full self-description of one registered API endpoint.
type Operation struct {
	// Identifier uniquely names the operation (resource, action, version).
	api.Identifier

	// Kind is "rpc" or "rest".
	Kind string
	// Auth is the effective authentication strategy.
	Auth string
	// Permission is the required permission token, empty when unrestricted.
	Permission string
	// Audit reports whether audit logging is enabled.
	Audit bool
	// ReadOnly reports whether the endpoint declared itself a side-effect-free query.
	ReadOnly bool
	// TimeoutMs is the effective request timeout in milliseconds.
	TimeoutMs int64
	// RateLimit is the effective rate limit, nil when unbounded.
	RateLimit *RateLimit
	// Params is the JSON Schema of Request.Params, nil when the handler reads none.
	Params *jsonschema.Schema
	// Meta is the JSON Schema of Request.Meta, nil when the handler reads none.
	Meta *jsonschema.Schema
	// Result is the JSON Schema of the result envelope's data payload, nil when undeclared.
	Result *jsonschema.Schema
}

// Catalog holds immutable JSON Schema descriptions for a set of registered API
// operations. Build it once from api.EngineInspector.Operations() and query it
// repeatedly in long-lived services without re-walking reflection metadata.
type Catalog struct {
	operations []*Operation
	byID       map[api.Identifier]*Operation
	schemas    map[string]*jsonschema.Schema
}

// Describe builds a Catalog describing every operation in operations.
// The result is independent of input order and safe for concurrent read-only use.
func Describe(operations []*api.Operation) *Catalog {
	sorted := slices.Clone(operations)
	slices.SortFunc(sorted, func(a, b *api.Operation) int {
		return strings.Compare(a.String(), b.String())
	})

	walker := newSchemaWalker()
	described := make([]*Operation, len(sorted))
	byID := make(map[api.Identifier]*Operation, len(sorted))

	// Pass 1 walks every request channel (params and meta) before Pass 2 walks
	// result types. If a nested struct is shared between a request and a result,
	// recording it in request mode first keeps its required list governed by
	// validate:"required" rather than injecting spurious required fields into
	// request inputs.
	for i, op := range sorted {
		paramsSchema, metaSchema := describeRequestChannels(op.Handler, walker)
		entry := &Operation{
			Identifier: op.Identifier,
			Kind:       resourceKind(op),
			Auth:       authStrategy(op),
			Permission: requiredPermission(op),
			Audit:      op.EnableAudit,
			ReadOnly:   op.ReadOnly,
			TimeoutMs:  op.Timeout.Milliseconds(),
			Params:     paramsSchema,
			Meta:       metaSchema,
		}

		if op.RateLimit != nil {
			entry.RateLimit = &RateLimit{
				Max:      op.RateLimit.Max,
				PeriodMs: op.RateLimit.Period.Milliseconds(),
			}
		}

		described[i] = entry
		byID[op.Identifier] = entry
	}

	for i, op := range sorted {
		if op.Result != nil {
			described[i].Result = walker.describe(op.Result, modeResult)
		}
	}

	return &Catalog{
		operations: described,
		byID:       byID,
		schemas:    walker.schemas,
	}
}

// Operations returns all described operations, ordered by identifier.
func (c *Catalog) Operations() []*Operation {
	return slices.Clone(c.operations)
}

// Lookup returns the description for id, or nil if no such operation is registered.
func (c *Catalog) Lookup(id api.Identifier) *Operation {
	return c.byID[id]
}

// Schema returns the shared schema registered under key, or nil if absent.
func (c *Catalog) Schema(key string) *jsonschema.Schema {
	return c.schemas[key]
}

// ResolveRef resolves a local "#/schemas/<escaped>" JSON Pointer against the
// catalog's shared schema table, returning nil when ref is not a known local ref.
func (c *Catalog) ResolveRef(ref string) *jsonschema.Schema {
	key, ok := SchemaKeyFromRef(ref)
	if !ok {
		return nil
	}

	return c.schemas[key]
}

// Resolve follows s.Ref when present, returning the referenced schema from the
// catalog; otherwise it returns s unchanged.
func (c *Catalog) Resolve(s *jsonschema.Schema) *jsonschema.Schema {
	if s == nil || s.Ref == "" {
		return s
	}

	return c.ResolveRef(s.Ref)
}

// Schemas returns a shallow copy of the shared schema table, or nil when empty.
func (c *Catalog) Schemas() map[string]*jsonschema.Schema {
	if len(c.schemas) == 0 {
		return nil
	}

	return maps.Clone(c.schemas)
}

func describeRequestChannels(operationHandler any, w *schemaWalker) (paramsSchema, metaSchema *jsonschema.Schema) {
	signature := handlerSignature(operationHandler)
	if signature == nil {
		return nil, nil
	}

	var (
		paramsTypes  []reflect.Type
		metaTypes    []reflect.Type
		hasRawParams bool
		hasRawMeta   bool
	)

	for p := range signature.Ins() {
		channel, untyped := param.ClassifyParam(p)
		switch channel {
		case param.ChannelParams:
			if untyped {
				hasRawParams = true
			} else if !slices.Contains(paramsTypes, p) {
				paramsTypes = append(paramsTypes, p)
			}

		case param.ChannelMeta:
			if untyped {
				hasRawMeta = true
			} else if !slices.Contains(metaTypes, p) {
				metaTypes = append(metaTypes, p)
			}

		case param.ChannelNone:
		}
	}

	return buildChannelSchema(paramsTypes, hasRawParams, w),
		buildChannelSchema(metaTypes, hasRawMeta, w)
}

func buildChannelSchema(types []reflect.Type, hasRaw bool, w *schemaWalker) *jsonschema.Schema {
	switch len(types) {
	case 0:
		if hasRaw {
			return openObjectSchema()
		}

		return nil

	case 1:
		return w.describe(types[0], modeRequest)

	default:
		allOf := make([]*jsonschema.Schema, 0, len(types))
		for _, t := range types {
			allOf = append(allOf, w.describe(t, modeRequest))
		}

		return &jsonschema.Schema{AllOf: allOf}
	}
}

// handlerSignature resolves an operation's handler to the function that serves
// a request, following the factory indirection the resolver recorded.
func handlerSignature(operationHandler any) reflect.Type {
	resolved, ok := operationHandler.(handler.Func)
	if !ok {
		return nil
	}

	signature := resolved.H().Type()
	if signature.Kind() != reflect.Func {
		return nil
	}

	if resolved.IsFactory() && signature.NumOut() > 0 && signature.Out(0).Kind() == reflect.Func {
		return signature.Out(0)
	}

	return signature
}

// resourceKind reads the resource kind off the operation's captured resource.
func resourceKind(op *api.Operation) string {
	if resource, ok := op.Meta[shared.MetaKeyResource].(api.Resource); ok {
		return resource.Kind().String()
	}

	return ""
}

func authStrategy(op *api.Operation) string {
	if op.Auth == nil {
		return ""
	}

	return op.Auth.Strategy
}

// requiredPermission reads the permission the engine folded into the auth
// options while building the operation.
func requiredPermission(op *api.Operation) string {
	if op.Auth == nil {
		return ""
	}

	permission, _ := op.Auth.Options[shared.AuthOptionRequiredPermission].(string)

	return permission
}
