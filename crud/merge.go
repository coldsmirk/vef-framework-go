package crud

import (
	"encoding"
	"encoding/json"
	"reflect"
	"strings"
	"unicode"

	"github.com/coldsmirk/go-collections"
	"github.com/samber/lo"

	"github.com/coldsmirk/vef-framework-go/api"
	"github.com/coldsmirk/vef-framework-go/reflectx"
)

var (
	apiPType          = reflect.TypeFor[api.P]()
	apiMType          = reflect.TypeFor[api.M]()
	jsonMarshalerType = reflect.TypeFor[json.Marshaler]()
	textMarshalerType = reflect.TypeFor[encoding.TextMarshaler]()
)

type modelField struct {
	name          string
	index         []int
	typ           reflect.Type
	copierIgnored bool
}

type paramFieldMapping struct {
	jsonKey         string
	camelKey        string
	modelFieldIndex int
}

// updateMerger implements top-level JSON Merge Patch semantics for crud.Update
// and crud.UpdateMany: fields present in the raw request params or mutated on
// model by a pre-update hook overwrite oldModel wholesale, while absent and
// untouched fields keep their persisted values.
type updateMerger[TModel, TParams any] struct {
	modelFields   []modelField
	paramMappings []paramFieldMapping
}

func newUpdateMerger[TModel, TParams any]() *updateMerger[TModel, TParams] {
	modelFields, modelByName := collectModelFields(reflect.TypeFor[TModel]())
	paramMappings := collectParamMappings(reflect.TypeFor[TParams](), modelByName, modelFields)

	return &updateMerger[TModel, TParams]{
		modelFields:   modelFields,
		paramMappings: paramMappings,
	}
}

// prepareModel resolves which TModel fields were supplied in rawParams and
// zeroes mapped model fields that were either absent or explicitly null.
// Zeroing null and absent fields guarantees that value-to-pointer copier
// converters never synthesize a non-nil pointer (e.g., &"" instead of nil)
// when a client sends null or omits an optional field.
func (m *updateMerger[TModel, TParams]) prepareModel(rawParams map[string]any, model *TModel) []bool {
	present := make([]bool, len(m.modelFields))
	rawNil := make([]bool, len(m.modelFields))
	mapped := make([]bool, len(m.modelFields))

	for _, pm := range m.paramMappings {
		mapped[pm.modelFieldIndex] = true

		rawVal, ok := lookupRawKey(rawParams, pm.jsonKey, pm.camelKey)
		if !ok {
			continue
		}

		present[pm.modelFieldIndex] = true
		if rawVal == nil {
			rawNil[pm.modelFieldIndex] = true
		}
	}

	modelVal := reflect.ValueOf(model).Elem()
	for i, field := range m.modelFields {
		if mapped[i] && (!present[i] || rawNil[i]) {
			zeroModelField(modelVal, field)
		}
	}

	return present
}

// merge copies every top-level TModel field that was present in rawParams or
// mutated on model relative to beforeHook onto oldModel wholesale.
func (m *updateMerger[TModel, TParams]) merge(oldModel, model, beforeHook *TModel, present []bool) {
	oldVal := reflect.ValueOf(oldModel).Elem()
	newVal := reflect.ValueOf(model).Elem()
	beforeVal := reflect.ValueOf(beforeHook).Elem()

	for i, field := range m.modelFields {
		newField, newExists := fieldValueRead(newVal, field.index)

		shouldApply := present[i]
		if !shouldApply {
			beforeField, beforeExists := fieldValueRead(beforeVal, field.index)
			shouldApply = !fieldsEqual(beforeField, beforeExists, newField, newExists, field.typ)
		}

		if !shouldApply {
			continue
		}

		oldField := fieldValueWrite(oldVal, field.index)
		if !oldField.CanSet() {
			continue
		}

		if !newExists {
			oldField.Set(reflect.Zero(field.typ))
		} else {
			oldField.Set(newField)
		}
	}
}

func collectModelFields(root reflect.Type) ([]modelField, map[string]int) {
	root = reflectx.Indirect(root)
	if root == nil || root.Kind() != reflect.Struct {
		return nil, nil
	}

	type structNode struct {
		typ       reflect.Type
		indexPath []int
		ancestors collections.Set[reflect.Type]
	}

	var (
		fields []modelField
		byName = make(map[string]int)
		queue  = []structNode{{
			typ:       root,
			ancestors: collections.NewHashSetFrom(root),
		}}
	)

	for len(queue) > 0 {
		node := queue[0]
		queue = queue[1:]

		for field := range node.typ.Fields() {
			absIndex := appendIndex(node.indexPath, field.Index)

			if field.Anonymous {
				if isSentinelType(field.Type) {
					continue
				}

				embedded := reflectx.Indirect(field.Type)
				if embedded.Kind() == reflect.Struct && !isLeafStruct(embedded) {
					if !node.ancestors.Contains(embedded) {
						nextAncestors := node.ancestors.Clone()
						nextAncestors.Add(embedded)
						queue = append(queue, structNode{
							typ:       embedded,
							indexPath: absIndex,
							ancestors: nextAncestors,
						})
					}

					continue
				}
			}

			if !field.IsExported() {
				continue
			}

			if _, shadowed := byName[field.Name]; shadowed {
				continue
			}

			_, copierIgnored := parseCopierTag(field)
			byName[field.Name] = len(fields)
			fields = append(fields, modelField{
				name:          field.Name,
				index:         absIndex,
				typ:           field.Type,
				copierIgnored: copierIgnored,
			})
		}
	}

	return fields, byName
}

func collectParamMappings(root reflect.Type, modelByName map[string]int, modelFields []modelField) []paramFieldMapping {
	root = reflectx.Indirect(root)
	if root == nil || root.Kind() != reflect.Struct || len(modelByName) == 0 {
		return nil
	}

	type structNode struct {
		typ       reflect.Type
		ancestors collections.Set[reflect.Type]
	}

	var (
		mappings       []paramFieldMapping
		seenJSONKeys   = collections.NewHashSet[string]()
		seenFieldNames = collections.NewHashSet[string]()
		queue          = []structNode{{
			typ:       root,
			ancestors: collections.NewHashSetFrom(root),
		}}
	)

	for len(queue) > 0 {
		node := queue[0]
		queue = queue[1:]

		for field := range node.typ.Fields() {
			if field.Anonymous && isSentinelType(field.Type) {
				continue
			}

			jsonName, skip := parseJSONFieldTag(field)
			if skip {
				if !field.Anonymous && field.IsExported() {
					seenFieldNames.Add(field.Name)
				}

				continue
			}

			if field.Anonymous && jsonName == "" {
				embedded := reflectx.Indirect(field.Type)
				if embedded.Kind() == reflect.Struct && !isLeafStruct(embedded) {
					if !node.ancestors.Contains(embedded) {
						nextAncestors := node.ancestors.Clone()
						nextAncestors.Add(embedded)
						queue = append(queue, structNode{
							typ:       embedded,
							ancestors: nextAncestors,
						})
					}

					continue
				}
			}

			if !field.IsExported() {
				continue
			}

			key := jsonName
			if key == "" {
				key = field.Name
			}

			if seenJSONKeys.Contains(key) || seenFieldNames.Contains(field.Name) {
				continue
			}

			seenJSONKeys.Add(key)
			seenFieldNames.Add(field.Name)

			targetName, copierIgnored := parseCopierTag(field)
			if copierIgnored {
				continue
			}

			modelIdx, ok := modelByName[targetName]
			if !ok || modelFields[modelIdx].copierIgnored {
				continue
			}

			camel := lo.CamelCase(key)
			if camel == key {
				camel = ""
			}

			mappings = append(mappings, paramFieldMapping{
				jsonKey:         key,
				camelKey:        camel,
				modelFieldIndex: modelIdx,
			})
		}
	}

	return mappings
}

func isSentinelType(t reflect.Type) bool {
	return t == apiPType || t == apiMType
}

func isLeafStruct(t reflect.Type) bool {
	return t.Implements(jsonMarshalerType) ||
		reflect.PointerTo(t).Implements(jsonMarshalerType) ||
		t.Implements(textMarshalerType) ||
		reflect.PointerTo(t).Implements(textMarshalerType)
}

func parseJSONFieldTag(field reflect.StructField) (name string, skip bool) {
	tag := field.Tag.Get("json")
	if tag == "-" {
		return "", true
	}

	name, _, _ = strings.Cut(tag, ",")

	return name, false
}

// parseCopierTag follows jinzhu/copier's struct tag syntax: "-" skips the field,
// and an uppercase token renames the matched field on the opposite struct.
func parseCopierTag(field reflect.StructField) (targetName string, ignored bool) {
	targetName = field.Name

	tag := field.Tag.Get("copier")
	if tag == "" {
		return targetName, false
	}

	for part := range strings.SplitSeq(tag, ",") {
		switch part {
		case "-":
			return "", true
		case "", "must", "nopanic", "override":
			continue
		default:
			trimmed := strings.TrimSpace(part)
			if trimmed != "" && unicode.IsUpper([]rune(trimmed)[0]) {
				targetName = trimmed
			}
		}
	}

	return targetName, false
}

func lookupRawKey(raw map[string]any, key, camelKey string) (any, bool) {
	if len(raw) == 0 {
		return nil, false
	}

	if val, ok := raw[key]; ok {
		return val, true
	}

	if camelKey != "" {
		if val, ok := raw[camelKey]; ok {
			return val, true
		}
	}

	return nil, false
}

func extractRawParamList(rawParams api.Params, length int) []map[string]any {
	items := make([]map[string]any, length)
	if len(rawParams) == 0 {
		return items
	}

	rawList, ok := lookupRawKey(rawParams, "list", "")
	if !ok || rawList == nil {
		return items
	}

	switch typed := rawList.(type) {
	case []any:
		for i := range min(len(typed), length) {
			switch elem := typed[i].(type) {
			case map[string]any:
				items[i] = elem
			case api.Params:
				items[i] = map[string]any(elem)
			}
		}

	case []map[string]any:
		copy(items, typed)
	case []api.Params:
		for i := range min(len(typed), length) {
			items[i] = map[string]any(typed[i])
		}
	}

	return items
}

func appendIndex(base, next []int) []int {
	out := make([]int, len(base)+len(next))
	copy(out, base)
	copy(out[len(base):], next)

	return out
}

func fieldValueRead(root reflect.Value, index []int) (reflect.Value, bool) {
	v := root
	for _, idx := range index {
		if v.Kind() == reflect.Pointer {
			if v.IsNil() {
				return reflect.Value{}, false
			}

			v = v.Elem()
		}

		v = v.Field(idx)
	}

	return v, true
}

func fieldValueWrite(root reflect.Value, index []int) reflect.Value {
	v := root
	for _, idx := range index {
		if v.Kind() == reflect.Pointer {
			if v.IsNil() {
				if !v.CanSet() {
					return reflect.Value{}
				}

				v.Set(reflect.New(v.Type().Elem()))
			}

			v = v.Elem()
		}

		v = v.Field(idx)
	}

	return v
}

func zeroModelField(modelVal reflect.Value, field modelField) {
	fieldVal, exists := fieldValueRead(modelVal, field.index)
	if !exists || !fieldVal.CanSet() {
		return
	}

	fieldVal.Set(reflect.Zero(field.typ))
}

func fieldsEqual(a reflect.Value, aExists bool, b reflect.Value, bExists bool, typ reflect.Type) bool {
	var av, bv any
	if aExists {
		av = a.Interface()
	} else {
		av = reflect.Zero(typ).Interface()
	}

	if bExists {
		bv = b.Interface()
	} else {
		bv = reflect.Zero(typ).Interface()
	}

	return reflect.DeepEqual(av, bv)
}
