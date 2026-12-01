package crud

import (
	"encoding"
	"encoding/json"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/coldsmirk/go-collections"

	"github.com/coldsmirk/vef-framework-go/api"
	"github.com/coldsmirk/vef-framework-go/copier"
	"github.com/coldsmirk/vef-framework-go/reflectx"
)

var (
	apiPType          = reflect.TypeFor[api.P]()
	apiMType          = reflect.TypeFor[api.M]()
	jsonMarshalerType = reflect.TypeFor[json.Marshaler]()
	textMarshalerType = reflect.TypeFor[encoding.TextMarshaler]()
)

type modelField struct {
	name  string
	index []int
	typ   reflect.Type
}

type paramFieldMapping struct {
	// keys holds the mapstructure Metadata key(s) emitted for the source TParams
	// field: a single key for normal fields, or the squashed leaf keys when a
	// struct field is flattened via `json:",inline"` / anonymous embedding.
	keys            []string
	inlined         bool
	modelFieldIndex int
}

type copierTagNames struct {
	fieldToTag map[string]string
	tagToField map[string]string
	ignored    collections.Set[string]
}

// updateMerger implements top-level JSON Merge Patch semantics for crud.Update
// and crud.UpdateMany: fields decoded from the request params (as reported by
// api.Params.DecodeWithMetadata) or mutated on model by a pre-update hook
// overwrite oldModel wholesale, while absent and untouched fields keep their
// persisted values.
type updateMerger[TModel, TParams any] struct {
	modelFields   []modelField
	paramMappings []paramFieldMapping
}

func newUpdateMerger[TModel, TParams any]() (*updateMerger[TModel, TParams], error) {
	modelType := reflect.TypeFor[TModel]()
	paramsType := reflect.TypeFor[TParams]()

	// Decoding an empty request reports every field the decoder reads as
	// unset, which bounds the keys a mapping may name.
	var probe TParams

	metadata, err := api.Params{}.DecodeWithMetadata(&probe)
	if err != nil {
		return nil, err
	}

	modelFields, modelByName := collectModelFields(modelType)
	paramMappings := collectParamMappings(paramsType, modelType, modelByName, collections.NewHashSetFrom(metadata.Unset...))

	return &updateMerger[TModel, TParams]{
		modelFields:   modelFields,
		paramMappings: paramMappings,
	}, nil
}

// prepareModel asks the parameter decoder itself which TParams fields were
// supplied in rawParams (distinguishing non-null values, explicit JSON null,
// and omitted/unrecognized keys via mapx.Metadata) and zeroes mapped model
// fields that were absent or explicitly null. Zeroing absent and null fields
// guarantees that value-to-pointer copier converters never synthesize a non-nil
// pointer (e.g., &"" instead of nil) when a client sends null or omits a field.
// Every mapping key is a field the decoder reads (see newUpdateMerger), so a key
// absent from both Keys and Unset can only be one the request set to null.
func (m *updateMerger[TModel, TParams]) prepareModel(rawParams api.Params, model *TModel) ([]bool, error) {
	var probe TParams

	metadata, err := rawParams.DecodeWithMetadata(&probe)
	if err != nil {
		return nil, err
	}

	present := make([]bool, len(m.modelFields))
	hasValue := make([]bool, len(m.modelFields))
	mapped := make([]bool, len(m.modelFields))

	inKeys := func(key string) bool {
		_, ok := slices.BinarySearch(metadata.Keys, key)

		return ok
	}
	inUnset := func(key string) bool {
		_, ok := slices.BinarySearch(metadata.Unset, key)

		return ok
	}

	for _, pm := range m.paramMappings {
		mapped[pm.modelFieldIndex] = true

		if !pm.inlined {
			key := pm.keys[0]
			if inKeys(key) {
				present[pm.modelFieldIndex] = true
				hasValue[pm.modelFieldIndex] = true
			} else if !inUnset(key) {
				// Absent from both Keys and Unset means mapstructure matched the
				// key in rawParams with an explicit nil (JSON null) value.
				present[pm.modelFieldIndex] = true
			}

			continue
		}

		for _, key := range pm.keys {
			if inKeys(key) || !inUnset(key) {
				present[pm.modelFieldIndex] = true
				hasValue[pm.modelFieldIndex] = true

				break
			}
		}
	}

	modelVal := reflect.ValueOf(model).Elem()
	for i, field := range m.modelFields {
		if mapped[i] && !hasValue[i] {
			zeroModelField(modelVal, field)
		}
	}

	return present, nil
}

// merge copies every top-level TModel field that was present in the decoded
// request params or mutated on model relative to beforeHook onto oldModel
// wholesale.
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

// snapshotBeforeHook deep-copies src into dst using the framework's copier so
// that in-place hook mutations to pointers, slices, or maps on model are
// detected when merging. Nil slices and maps inside containers are restored to
// nil so untouched fields remain reflect.DeepEqual to their pre-hook snapshot.
func snapshotBeforeHook[TModel any](src, dst *TModel) error {
	if err := copier.Copy(src, dst, copier.WithDeepCopy(), copier.WithIgnoreEmpty()); err != nil {
		return err
	}

	restoreNilContainers(reflect.ValueOf(src).Elem(), reflect.ValueOf(dst).Elem(), make(map[uintptr]struct{}))

	return nil
}

func restoreNilContainers(src, dst reflect.Value, visited map[uintptr]struct{}) {
	if !src.IsValid() || !dst.IsValid() || src.Type() != dst.Type() {
		return
	}

	switch src.Kind() {
	case reflect.Pointer:
		if src.IsNil() {
			if !dst.IsNil() && dst.CanSet() {
				dst.Set(reflect.Zero(dst.Type()))
			}

			return
		}

		if dst.IsNil() {
			return
		}

		ptr := src.Pointer()
		if _, seen := visited[ptr]; seen {
			return
		}

		visited[ptr] = struct{}{}
		restoreNilContainers(src.Elem(), dst.Elem(), visited)

	case reflect.Struct:
		for i := range src.NumField() {
			if !src.Type().Field(i).IsExported() {
				continue
			}

			restoreNilContainers(src.Field(i), dst.Field(i), visited)
		}

	case reflect.Slice:
		if src.IsNil() {
			if !dst.IsNil() && dst.CanSet() {
				dst.Set(reflect.Zero(dst.Type()))
			}

			return
		}

		for i := range min(src.Len(), dst.Len()) {
			restoreNilContainers(src.Index(i), dst.Index(i), visited)
		}

	case reflect.Map:
		if src.IsNil() {
			if !dst.IsNil() && dst.CanSet() {
				dst.Set(reflect.Zero(dst.Type()))
			}

			return
		}

		if dst.IsNil() {
			return
		}

		for iter := src.MapRange(); iter.Next(); {
			k := iter.Key()
			sv := iter.Value()
			dv := dst.MapIndex(k)

			if dv.IsValid() {
				restoreNilMapEntry(dst, k, sv, dv, visited)
			}
		}

	case reflect.Interface:
		if src.IsNil() || dst.IsNil() {
			return
		}

		se, de := src.Elem(), dst.Elem()
		if se.Type() != de.Type() {
			return
		}

		if isNilContainerPair(se, de) && dst.CanSet() {
			dst.Set(src)

			return
		}

		restoreNilContainers(se, de, visited)
	}
}

func restoreNilMapEntry(dst, k, sv, dv reflect.Value, visited map[uintptr]struct{}) {
	switch sv.Kind() {
	case reflect.Slice, reflect.Map:
		if sv.IsNil() && !dv.IsNil() {
			dst.SetMapIndex(k, reflect.Zero(dv.Type()))
		} else if !sv.IsNil() && !dv.IsNil() {
			restoreNilContainers(sv, dv, visited)
		}

	case reflect.Pointer:
		restoreNilContainers(sv, dv, visited)

	case reflect.Interface:
		if sv.IsNil() || dv.IsNil() || sv.Elem().Type() != dv.Elem().Type() {
			return
		}

		if isNilContainerPair(sv.Elem(), dv.Elem()) {
			dst.SetMapIndex(k, sv)
		} else {
			restoreNilContainers(sv.Elem(), dv.Elem(), visited)
		}

	case reflect.Struct:
		tmp := reflect.New(dv.Type()).Elem()
		tmp.Set(dv)
		restoreNilContainers(sv, tmp, visited)
		dst.SetMapIndex(k, tmp)
	}
}

func isNilContainerPair(src, dst reflect.Value) bool {
	return (src.Kind() == reflect.Slice || src.Kind() == reflect.Map) && src.IsNil() && !dst.IsNil()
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
				if embedded != nil && embedded.Kind() == reflect.Struct && !isLeafStruct(embedded) {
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

			byName[field.Name] = len(fields)
			fields = append(fields, modelField{
				name:  field.Name,
				index: absIndex,
				typ:   field.Type,
			})
		}
	}

	return fields, byName
}

// collectParamMappings resolves which TParams fields copy into which TModel
// fields (matching jinzhu/copier's deepFields, copier tag renames, and dest "-"
// ignores) and binds each mapped TParams field to the key(s) mapstructure emits
// in mapx.Metadata. Keys outside decoderKeys name fields the decoder never
// reads (an anonymous pointer embedding it does not squash, for one) and are
// dropped, so such a field is never mistaken for one the request set to null.
func collectParamMappings(
	paramsType, modelType reflect.Type,
	modelByName map[string]int,
	decoderKeys collections.Set[string],
) []paramFieldMapping {
	paramsType = reflectx.Indirect(paramsType)
	modelType = reflectx.Indirect(modelType)

	if paramsType == nil || paramsType.Kind() != reflect.Struct || len(modelByName) == 0 {
		return nil
	}

	srcFields := copierDeepFields(paramsType)
	destFields := copierDeepFields(modelType)
	srcTags := collectCopierTagNames(srcFields, false)
	destTags := collectCopierTagNames(destFields, true)

	type mappingIdentity struct {
		srcPath  string
		modelIdx int
	}

	var (
		mappings []paramFieldMapping
		seen     = collections.NewHashSet[mappingIdentity]()
	)

	for _, field := range srcFields {
		if field.Anonymous && isSentinelType(field.Type) {
			continue
		}

		if destTags.ignored.Contains(field.Name) {
			continue
		}

		srcName, destName := resolveCopierFieldName(field.Name, srcTags, destTags)

		actualSrc, ok := paramsType.FieldByName(srcName)
		if !ok || !actualSrc.IsExported() {
			continue
		}

		modelIdx, ok := modelByName[destName]
		if !ok {
			continue
		}

		id := mappingIdentity{srcPath: indexKey(actualSrc.Index), modelIdx: modelIdx}
		if seen.Contains(id) {
			continue
		}

		seen.Add(id)

		inlined := isMapstructureSquashed(actualSrc)

		var keys []string
		if inlined {
			keys = collectSquashedMapstructureKeys(actualSrc.Type)
		} else {
			keys = []string{mapstructureFieldName(actualSrc)}
		}

		keys = slices.DeleteFunc(keys, func(key string) bool { return !decoderKeys.Contains(key) })
		if len(keys) == 0 {
			continue
		}

		mappings = append(mappings, paramFieldMapping{
			keys:            keys,
			inlined:         inlined,
			modelFieldIndex: modelIdx,
		})
	}

	return mappings
}

func copierDeepFields(root reflect.Type) []reflect.StructField {
	root = reflectx.Indirect(root)
	if root == nil || root.Kind() != reflect.Struct {
		return nil
	}

	var walk func(cur reflect.Type, ancestors collections.Set[reflect.Type]) []reflect.StructField

	walk = func(cur reflect.Type, ancestors collections.Set[reflect.Type]) []reflect.StructField {
		var out []reflect.StructField

		for field := range cur.Fields() {
			if !field.IsExported() {
				continue
			}

			out = append(out, field)

			if field.Anonymous {
				embedded := reflectx.Indirect(field.Type)
				if embedded != nil && embedded.Kind() == reflect.Struct && !ancestors.Contains(embedded) {
					next := ancestors.Clone()
					next.Add(embedded)
					out = append(out, walk(embedded, next)...)
				}
			}
		}

		return out
	}

	return walk(root, collections.NewHashSetFrom(root))
}

func collectCopierTagNames(fields []reflect.StructField, trackIgnore bool) copierTagNames {
	tags := copierTagNames{
		fieldToTag: make(map[string]string),
		tagToField: make(map[string]string),
		ignored:    collections.NewHashSet[string](),
	}

	for _, field := range fields {
		tagName, ignored := parseCopierTag(field)
		if ignored {
			if trackIgnore {
				tags.ignored.Add(field.Name)
			}

			continue
		}

		if tagName != "" {
			tags.fieldToTag[field.Name] = tagName
			tags.tagToField[tagName] = field.Name
		}
	}

	return tags
}

// resolveCopierFieldName mirrors jinzhu/copier's getFieldName resolution for
// source/destination `copier` rename tags.
func resolveCopierFieldName(fieldName string, srcTags, destTags copierTagNames) (srcFieldName, destFieldName string) {
	if srcTag, ok := srcTags.fieldToTag[fieldName]; ok {
		destFieldName = srcTag
		if destField, ok := destTags.tagToField[srcTag]; ok {
			destFieldName = destField
		}
	} else if destField, ok := destTags.tagToField[fieldName]; ok {
		destFieldName = destField
	}

	if destFieldName == "" {
		destFieldName = fieldName
	}

	if destTag, ok := destTags.fieldToTag[fieldName]; ok {
		srcFieldName = destTag
		if srcField, ok := srcTags.tagToField[destTag]; ok {
			srcFieldName = srcField
		}
	} else if srcField, ok := srcTags.tagToField[fieldName]; ok {
		srcFieldName = srcField
	}

	if srcFieldName == "" {
		srcFieldName = fieldName
	}

	return srcFieldName, destFieldName
}

// parseCopierTag mirrors jinzhu/copier's parseTags: "-" sets ignored, and an
// uppercase token renames the matched field on the opposite struct.
func parseCopierTag(field reflect.StructField) (tagName string, ignored bool) {
	tag := field.Tag.Get("copier")
	if tag == "" {
		return "", false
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
				tagName = trimmed
			}
		}
	}

	return tagName, false
}

// mapstructureFieldName returns the field key mapstructure records in
// Metadata.Keys and Metadata.Unset: the `json` tag name before any comma, or
// the Go struct field name when no tag name is set.
func mapstructureFieldName(field reflect.StructField) string {
	if tagName, _, _ := strings.Cut(field.Tag.Get("json"), ","); tagName != "" {
		return tagName
	}

	return field.Name
}

func isMapstructureSquashed(field reflect.StructField) bool {
	if field.Anonymous && field.Type.Kind() == reflect.Struct {
		return true
	}

	if hasInlineOption(field) {
		elem := reflectx.Indirect(field.Type)

		return elem != nil && elem.Kind() == reflect.Struct
	}

	return false
}

func hasInlineOption(field reflect.StructField) bool {
	tag := field.Tag.Get("json")
	if tag == "" {
		return false
	}

	_, rest, found := strings.Cut(tag, ",")
	if !found {
		return false
	}

	for opt := range strings.SplitSeq(rest, ",") {
		if opt == "inline" {
			return true
		}
	}

	return false
}

func collectSquashedMapstructureKeys(root reflect.Type) []string {
	root = reflectx.Indirect(root)
	if root == nil || root.Kind() != reflect.Struct {
		return nil
	}

	type structNode struct {
		typ       reflect.Type
		ancestors collections.Set[reflect.Type]
	}

	var (
		keys  []string
		seen  = collections.NewHashSet[string]()
		queue = []structNode{{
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

			if isMapstructureSquashed(field) {
				embedded := reflectx.Indirect(field.Type)
				if embedded != nil && embedded.Kind() == reflect.Struct && !node.ancestors.Contains(embedded) {
					next := node.ancestors.Clone()
					next.Add(embedded)
					queue = append(queue, structNode{
						typ:       embedded,
						ancestors: next,
					})
				}

				continue
			}

			if !field.IsExported() {
				continue
			}

			key := mapstructureFieldName(field)
			if !seen.Contains(key) {
				seen.Add(key)
				keys = append(keys, key)
			}
		}
	}

	return keys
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

func extractRawParamList(rawParams api.Params, length int) []api.Params {
	items := make([]api.Params, length)
	if len(rawParams) == 0 {
		return items
	}

	rawList, ok := rawParams["list"]
	if !ok || rawList == nil {
		return items
	}

	switch typed := rawList.(type) {
	case []any:
		for i := range min(len(typed), length) {
			switch elem := typed[i].(type) {
			case map[string]any:
				items[i] = api.Params(elem)
			case api.Params:
				items[i] = elem
			}
		}

	case []map[string]any:
		for i := range min(len(typed), length) {
			items[i] = api.Params(typed[i])
		}

	case []api.Params:
		copy(items, typed)
	}

	return items
}

func indexKey(index []int) string {
	var b strings.Builder
	for i, idx := range index {
		if i > 0 {
			b.WriteByte('.')
		}

		b.WriteString(strconv.Itoa(idx))
	}

	return b.String()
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
