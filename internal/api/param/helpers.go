package param

import (
	"reflect"
	"slices"

	"github.com/coldsmirk/vef-framework-go/api"
	"github.com/coldsmirk/vef-framework-go/page"
	"github.com/coldsmirk/vef-framework-go/reflectx"
)

var (
	apiParamsType    = reflect.TypeFor[api.P]()
	apiMetaType      = reflect.TypeFor[api.M]()
	rawAPIParamsType = reflect.TypeFor[api.Params]()
	rawAPIMetaType   = reflect.TypeFor[api.Meta]()

	builtinMetaTypes = []reflect.Type{
		reflect.TypeFor[page.Pageable](),
	}
)

// Channel identifies which request payload channel a handler parameter reads from.
type Channel int

const (
	// ChannelNone marks parameters resolved from context or dependencies rather
	// than the request's params or meta bags.
	ChannelNone Channel = iota
	// ChannelParams marks parameters decoded from Request.Params.
	ChannelParams
	// ChannelMeta marks parameters decoded from Request.Meta.
	ChannelMeta
)

// IsSentinelField reports whether field is an anonymous api.P or api.M
// channel-marker embedding rather than a wire payload field.
func IsSentinelField(field reflect.StructField) bool {
	return field.Anonymous && (field.Type == apiParamsType || field.Type == apiMetaType)
}

// IsParamsStruct reports whether targetType is a struct (or pointer to struct)
// embedding api.P and therefore decoded from Request.Params.
func IsParamsStruct(targetType reflect.Type) bool {
	return embedsSentinelType(targetType, apiParamsType)
}

// IsMetaStruct reports whether targetType is a struct (or pointer to struct)
// embedding api.M or a built-in meta type (such as page.Pageable) and therefore
// decoded from Request.Meta.
func IsMetaStruct(targetType reflect.Type) bool {
	return embedsSentinelType(targetType, apiMetaType) || isBuiltinMetaType(targetType)
}

// ClassifyParam reports which request channel targetType reads from and whether
// it is the untyped bag (api.Params or api.Meta) rather than a typed struct.
func ClassifyParam(targetType reflect.Type) (channel Channel, untyped bool) {
	if targetType == nil {
		return ChannelNone, false
	}

	switch {
	case targetType == rawAPIParamsType:
		return ChannelParams, true
	case targetType == rawAPIMetaType:
		return ChannelMeta, true
	case IsParamsStruct(targetType):
		return ChannelParams, false
	case IsMetaStruct(targetType):
		return ChannelMeta, false
	default:
		return ChannelNone, false
	}
}

func isBuiltinMetaType(t reflect.Type) bool {
	if t == nil {
		return false
	}

	return slices.Contains(builtinMetaTypes, reflectx.Indirect(t))
}

// findFieldInStruct uses a multi-pass search strategy to balance explicitness with flexibility.
func findFieldInStruct(target reflect.Value, paramType reflect.Type) reflect.Value {
	if found := searchDirectFields(target, paramType); found.IsValid() {
		return found
	}

	if found := searchTaggedFields(target, paramType); found.IsValid() {
		return found
	}

	return searchEmbeddedFields(target, paramType)
}

func searchDirectFields(target reflect.Value, paramType reflect.Type) reflect.Value {
	var foundField reflect.Value

	visitor := reflectx.Visitor{
		VisitField: func(field reflect.StructField, fieldValue reflect.Value, _ int) reflectx.VisitAction {
			if !field.Anonymous && reflectx.IsTypeCompatible(fieldValue.Type(), paramType) {
				foundField = fieldValue

				return reflectx.Stop
			}

			return reflectx.Continue
		},
	}

	reflectx.Visit(target, visitor, reflectx.WithDisableRecursive())

	return foundField
}

func searchTaggedFields(target reflect.Value, paramType reflect.Type) reflect.Value {
	var foundField reflect.Value

	visitor := reflectx.Visitor{
		VisitField: func(field reflect.StructField, fieldValue reflect.Value, _ int) reflectx.VisitAction {
			if field.Anonymous {
				return reflectx.SkipChildren
			}

			if reflectx.IsTypeCompatible(fieldValue.Type(), paramType) {
				foundField = fieldValue

				return reflectx.Stop
			}

			return reflectx.Continue
		},
	}

	reflectx.Visit(target, visitor, reflectx.WithDiveTag("api", "dive"))

	return foundField
}

func searchEmbeddedFields(target reflect.Value, paramType reflect.Type) reflect.Value {
	var foundField reflect.Value

	visitor := reflectx.Visitor{
		VisitField: func(field reflect.StructField, fieldValue reflect.Value, _ int) reflectx.VisitAction {
			if !field.Anonymous {
				return reflectx.SkipChildren
			}

			if reflectx.IsTypeCompatible(fieldValue.Type(), paramType) {
				foundField = fieldValue

				return reflectx.Stop
			}

			return reflectx.Continue
		},
	}

	reflectx.Visit(target, visitor)

	return foundField
}

// embedsSentinelType uses breadth-first search to handle deeply nested embeddings correctly.
func embedsSentinelType(targetType, sentinelType reflect.Type) bool {
	if targetType == nil {
		return false
	}

	targetType = reflectx.Indirect(targetType)
	if targetType.Kind() != reflect.Struct {
		return false
	}

	queue := []reflect.Type{targetType}

	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]

		if current.Kind() != reflect.Struct {
			continue
		}

		if current == sentinelType {
			return true
		}

		for field := range current.Fields() {
			if field.Anonymous {
				queue = append(queue, field.Type)
			}
		}
	}

	return false
}
