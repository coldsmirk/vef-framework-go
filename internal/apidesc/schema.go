package apidesc

import (
	"encoding"
	"encoding/json"
	"mime/multipart"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/coldsmirk/go-collections"
	"github.com/google/jsonschema-go/jsonschema"

	"github.com/coldsmirk/vef-framework-go/api"
	"github.com/coldsmirk/vef-framework-go/sortx"
	"github.com/coldsmirk/vef-framework-go/timex"
)

const (
	schemaRefPrefix = "#/schemas/"
	validateExtKey  = "x-validate"
)

var (
	jsonPointerEscaper   = strings.NewReplacer("~", "~0", "/", "~1")
	jsonPointerUnescaper = strings.NewReplacer("~1", "/", "~0", "~")

	jsonMarshalerType  = reflect.TypeFor[json.Marshaler]()
	textMarshalerType  = reflect.TypeFor[encoding.TextMarshaler]()
	paramsSentinelType = reflect.TypeFor[api.P]()
	metaSentinelType   = reflect.TypeFor[api.M]()

	// builtinTypeSchemas maps well-known stdlib and framework types to exact
	// JSON Schema 2020-12 representations.
	//
	// timex.Date serializes as RFC 3339 full-date ("2006-01-02"), so it carries
	// format "date". timex.DateTime ("2006-01-02 15:04:05") and timex.Time
	// ("15:04:05") omit the RFC 3339 T separator and timezone offset, so they
	// use pattern instead of format to avoid mislabeling non-RFC-3339 values.
	builtinTypeSchemas = map[reflect.Type]*jsonschema.Schema{
		reflect.TypeFor[time.Time](): {
			Type:   "string",
			Format: "date-time",
		},
		reflect.TypeFor[timex.Date](): {
			Type:   "string",
			Format: "date",
		},
		reflect.TypeFor[timex.DateTime](): {
			Type:    "string",
			Pattern: `^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}$`,
		},
		reflect.TypeFor[timex.Time](): {
			Type:    "string",
			Pattern: `^\d{2}:\d{2}:\d{2}$`,
		},
		reflect.TypeFor[sortx.OrderDirection](): {
			Type: "string",
			Enum: []any{"asc", "desc"},
		},
		reflect.TypeFor[multipart.FileHeader](): {
			Type:             "string",
			ContentMediaType: "application/octet-stream",
		},
		reflect.TypeFor[json.RawMessage](): {},
		reflect.TypeFor[json.Number](): {
			Type: "number",
		},
	}
)

// SchemaRef formats a schema table key as a local RFC 6901 JSON Pointer reference.
func SchemaRef(key string) string {
	return schemaRefPrefix + jsonPointerEscaper.Replace(key)
}

// SchemaKeyFromRef extracts and unescapes the schema table key from a local
// "#/schemas/..." JSON Pointer reference.
func SchemaKeyFromRef(ref string) (string, bool) {
	escaped, ok := strings.CutPrefix(ref, schemaRefPrefix)
	if !ok || escaped == "" {
		return "", false
	}

	return jsonPointerUnescaper.Replace(escaped), true
}

// schemaMode distinguishes request payload structs from response result structs
// when deciding which properties belong in "required".
type schemaMode int

const (
	modeRequest schemaMode = iota
	modeResult
)

// openObjectSchema describes an untyped key-value object (api.Params / api.Meta).
func openObjectSchema() *jsonschema.Schema {
	return &jsonschema.Schema{
		Type:                 "object",
		AdditionalProperties: new(jsonschema.Schema),
	}
}

// schemaWalker converts Go reflect.Types into JSON Schema 2020-12 definitions,
// recording named structs in a shared schemas map referenced by JSON Pointer.
type schemaWalker struct {
	schemas map[string]*jsonschema.Schema
	// visiting names the structs currently open in anonymous embedding flattening.
	//
	// Embedding is flattened into the outer schema rather than recorded via $ref,
	// so the schemas map alone cannot guard cycles — and a struct anonymously
	// embedding a pointer to itself is legal Go that would otherwise overflow
	// the stack. The outer struct itself belongs in this set too, or it would
	// flatten one copy of itself into itself.
	visiting collections.Set[string]
}

func newSchemaWalker() *schemaWalker {
	return &schemaWalker{
		schemas:  make(map[string]*jsonschema.Schema),
		visiting: collections.NewHashSet[string](),
	}
}

func (w *schemaWalker) describe(target reflect.Type, mode schemaMode) *jsonschema.Schema {
	if target == nil {
		return nil
	}

	target = deref(target)

	if builtin, ok := builtinTypeSchemas[target]; ok {
		return builtin.CloneSchemas()
	}

	if implementsInterface(target, textMarshalerType) {
		return &jsonschema.Schema{Type: "string"}
	}

	if implementsInterface(target, jsonMarshalerType) {
		return new(jsonschema.Schema)
	}

	switch target.Kind() {
	case reflect.Bool:
		return &jsonschema.Schema{Type: "boolean"}

	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return &jsonschema.Schema{Type: "integer"}

	case reflect.Float32, reflect.Float64:
		return &jsonschema.Schema{Type: "number"}

	case reflect.String:
		return &jsonschema.Schema{Type: "string"}

	case reflect.Slice:
		if target.Elem().Kind() == reflect.Uint8 {
			return &jsonschema.Schema{
				Type:            "string",
				ContentEncoding: "base64",
			}
		}

		return &jsonschema.Schema{
			Type:  "array",
			Items: w.describe(target.Elem(), mode),
		}

	case reflect.Array:
		length := target.Len()

		return &jsonschema.Schema{
			Type:     "array",
			Items:    w.describe(target.Elem(), mode),
			MinItems: new(length),
			MaxItems: new(length),
		}

	case reflect.Map:
		return &jsonschema.Schema{
			Type:                 "object",
			AdditionalProperties: w.describe(target.Elem(), mode),
		}

	case reflect.Struct:
		if key := typeKey(target); key != "" {
			w.recordStruct(target, key, mode)

			return &jsonschema.Schema{Ref: SchemaRef(key)}
		}

		return w.buildStructSchema(target, "", mode)

	default:
		// Includes reflect.Interface (any) and any non-JSON Go kinds.
		return new(jsonschema.Schema)
	}
}

func (w *schemaWalker) recordStruct(target reflect.Type, key string, mode schemaMode) {
	if _, recorded := w.schemas[key]; recorded {
		return
	}

	// Reserve the key before walking so self-referential fields terminate.
	w.schemas[key] = new(jsonschema.Schema)
	w.schemas[key] = w.buildStructSchema(target, key, mode)
}

func (w *schemaWalker) buildStructSchema(target reflect.Type, key string, mode schemaMode) *jsonschema.Schema {
	if key != "" {
		w.visiting.Add(key)
		defer w.visiting.Remove(key)
	}

	acc := structFieldAccumulator{
		properties: make(map[string]*jsonschema.Schema),
		seen:       collections.NewHashSet[string](),
	}

	w.collectFields(target, mode, &acc, collections.NewHashSet[string]())

	return &jsonschema.Schema{
		Type:          "object",
		Properties:    acc.properties,
		PropertyOrder: acc.order,
		Required:      acc.required,
	}
}

type structFieldAccumulator struct {
	properties map[string]*jsonschema.Schema
	order      []string
	required   []string
	seen       collections.Set[string]
}

// collectFields populates acc with the wire fields of target, flattening
// anonymous struct embeddings while honoring Go's field-shadowing precedence
// (direct fields override promoted embedded fields).
func (w *schemaWalker) collectFields(
	target reflect.Type,
	mode schemaMode,
	acc *structFieldAccumulator,
	shadowed collections.Set[string],
) {
	// Direct fields on target shadow identically named promoted fields from any
	// anonymous embed, matching encoding/json's shallowest-field rule and
	// guaranteeing PropertyOrder never carries duplicates.
	directShadowed := collections.NewHashSetFrom(shadowed.ToSlice()...)
	for field := range target.Fields() {
		if field.Anonymous || !field.IsExported() || isSentinel(field) {
			continue
		}

		name, _, skip := parseJSONTag(field)
		if skip {
			continue
		}

		if name == "" {
			name = field.Name
		}

		directShadowed.Add(name)
	}

	for field := range target.Fields() {
		if isSentinel(field) {
			continue
		}

		name, omitempty, skip := parseJSONTag(field)
		if skip {
			continue
		}

		if field.Anonymous && name == "" {
			embedded := deref(field.Type)
			if embedded.Kind() == reflect.Struct && !isLeafType(embedded) {
				w.flattenEmbedded(embedded, mode, acc, directShadowed)

				continue
			}
		}

		if !field.IsExported() {
			continue
		}

		if name == "" {
			name = field.Name
		}

		if acc.seen.Contains(name) || shadowed.Contains(name) {
			continue
		}

		acc.seen.Add(name)

		prop := w.describeField(field, mode)
		acc.properties[name] = prop
		acc.order = append(acc.order, name)

		if isFieldRequired(field, omitempty, mode) {
			acc.required = append(acc.required, name)
		}
	}
}

func (w *schemaWalker) flattenEmbedded(
	embedded reflect.Type,
	mode schemaMode,
	acc *structFieldAccumulator,
	shadowed collections.Set[string],
) {
	key := typeKey(embedded)
	if key != "" {
		if w.visiting.Contains(key) {
			return
		}

		w.visiting.Add(key)
		defer w.visiting.Remove(key)
	}

	w.collectFields(embedded, mode, acc, shadowed)
}

func (w *schemaWalker) describeField(field reflect.StructField, mode schemaMode) *jsonschema.Schema {
	prop := w.describe(field.Type, mode)

	if label := field.Tag.Get("label"); label != "" {
		prop.Title = label
	}

	if rawValidate := field.Tag.Get("validate"); rawValidate != "" {
		applyValidateTag(prop, rawValidate)
	}

	return prop
}

func isFieldRequired(field reflect.StructField, omitempty bool, mode schemaMode) bool {
	if mode == modeRequest {
		return hasRequiredValidateRule(field.Tag.Get("validate"))
	}

	return !omitempty && field.Type.Kind() != reflect.Pointer
}

func hasRequiredValidateRule(validateTag string) bool {
	if validateTag == "" {
		return false
	}

	for rule := range strings.SplitSeq(validateTag, ",") {
		rule = strings.TrimSpace(rule)
		if rule == "dive" || rule == "keys" || rule == "endkeys" {
			break
		}

		if rule == "required" {
			return true
		}
	}

	return false
}

// applyValidateTag maps common go-playground/validator rules to standard JSON
// Schema 2020-12 keywords and preserves the raw rule string under x-validate.
func applyValidateTag(prop *jsonschema.Schema, rawValidate string) {
	if prop.Extra == nil {
		prop.Extra = make(map[string]any, 1)
	}

	prop.Extra[validateExtKey] = rawValidate

	for rule := range strings.SplitSeq(rawValidate, ",") {
		rule = strings.TrimSpace(rule)
		if rule == "" {
			continue
		}

		// Rules after dive/keys constrain collection elements rather than the
		// collection property itself.
		if rule == "dive" || rule == "keys" || rule == "endkeys" {
			break
		}

		key, arg, hasArg := strings.Cut(rule, "=")
		applyValidateRule(prop, key, arg, hasArg)
	}
}

func applyValidateRule(prop *jsonschema.Schema, key, arg string, hasArg bool) {
	switch key {
	case "min":
		if hasArg {
			applyMinRule(prop, arg)
		}

	case "max":
		if hasArg {
			applyMaxRule(prop, arg)
		}

	case "len":
		if hasArg {
			applyLenRule(prop, arg)
		}

	case "gte", "lte", "gt", "lt":
		if hasArg {
			applyNumericBound(prop, key, arg)
		}

	case "oneof":
		if hasArg {
			applyOneOfRule(prop, arg)
		}

	case "email":
		applyStringFormat(prop, "email")

	case "uuid", "uuid4":
		applyStringFormat(prop, "uuid")

	case "uri", "url":
		applyStringFormat(prop, "uri")
	}
}

func applyNumericBound(prop *jsonschema.Schema, key, arg string) {
	if !isNumericType(prop.Type) {
		return
	}

	value, err := strconv.ParseFloat(arg, 64)
	if err != nil {
		return
	}

	switch key {
	case "gte":
		prop.Minimum = new(value)
	case "lte":
		prop.Maximum = new(value)
	case "gt":
		prop.ExclusiveMinimum = new(value)
	case "lt":
		prop.ExclusiveMaximum = new(value)
	}
}

func applyStringFormat(prop *jsonschema.Schema, format string) {
	if prop.Type == "string" && prop.Format == "" {
		prop.Format = format
	}
}

func applyMinRule(prop *jsonschema.Schema, arg string) {
	switch prop.Type {
	case "string":
		if n, err := strconv.Atoi(arg); err == nil && n >= 0 {
			prop.MinLength = new(n)
		}

	case "integer", "number":
		if value, err := strconv.ParseFloat(arg, 64); err == nil {
			prop.Minimum = new(value)
		}

	case "array":
		if n, err := strconv.Atoi(arg); err == nil && n >= 0 {
			prop.MinItems = new(n)
		}
	}
}

func applyMaxRule(prop *jsonschema.Schema, arg string) {
	switch prop.Type {
	case "string":
		if n, err := strconv.Atoi(arg); err == nil && n >= 0 {
			prop.MaxLength = new(n)
		}

	case "integer", "number":
		if value, err := strconv.ParseFloat(arg, 64); err == nil {
			prop.Maximum = new(value)
		}

	case "array":
		if n, err := strconv.Atoi(arg); err == nil && n >= 0 {
			prop.MaxItems = new(n)
		}
	}
}

func applyLenRule(prop *jsonschema.Schema, arg string) {
	n, err := strconv.Atoi(arg)
	if err != nil || n < 0 {
		return
	}

	switch prop.Type {
	case "string":
		prop.MinLength = new(n)
		prop.MaxLength = new(n)

	case "array":
		prop.MinItems = new(n)
		prop.MaxItems = new(n)
	}
}

func applyOneOfRule(prop *jsonschema.Schema, arg string) {
	tokens := splitOneOfValues(arg)
	if len(tokens) == 0 {
		return
	}

	switch prop.Type {
	case "string":
		enum := make([]any, len(tokens))
		for i, token := range tokens {
			enum[i] = token
		}

		prop.Enum = enum

	case "integer":
		enum := make([]any, len(tokens))
		for i, token := range tokens {
			value, err := strconv.ParseInt(token, 10, 64)
			if err != nil {
				return
			}

			enum[i] = value
		}

		prop.Enum = enum

	case "number":
		enum := make([]any, len(tokens))
		for i, token := range tokens {
			value, err := strconv.ParseFloat(token, 64)
			if err != nil {
				return
			}

			enum[i] = value
		}

		prop.Enum = enum
	}
}

// splitOneOfValues splits a go-playground/validator oneof argument into values,
// supporting both space-separated tokens and single-quoted values containing spaces.
func splitOneOfValues(raw string) []string {
	var (
		values []string
		buf    strings.Builder
		quoted bool
		hasVal bool
	)

	flush := func() {
		if hasVal {
			values = append(values, buf.String())
			buf.Reset()

			hasVal = false
		}
	}

	for _, r := range raw {
		switch {
		case r == '\'':
			quoted = !quoted
			hasVal = true
		case !quoted && (r == ' ' || r == '\t'):
			flush()
		default:
			buf.WriteRune(r)

			hasVal = true
		}
	}

	flush()

	return values
}

func isNumericType(schemaType string) bool {
	return schemaType == "integer" || schemaType == "number"
}

func isLeafType(target reflect.Type) bool {
	if _, ok := builtinTypeSchemas[target]; ok {
		return true
	}

	return implementsInterface(target, textMarshalerType) || implementsInterface(target, jsonMarshalerType)
}

func implementsInterface(target, iface reflect.Type) bool {
	return target.Implements(iface) || reflect.PointerTo(target).Implements(iface)
}

func isSentinel(field reflect.StructField) bool {
	return field.Anonymous && (field.Type == paramsSentinelType || field.Type == metaSentinelType)
}

func parseJSONTag(field reflect.StructField) (name string, omitempty, skip bool) {
	tag := field.Tag.Get("json")
	if tag == "" {
		return "", false, false
	}

	if tag == "-" {
		return "", false, true
	}

	name, options, _ := strings.Cut(tag, ",")
	for opt := range strings.SplitSeq(options, ",") {
		if opt == "omitempty" || opt == "omitzero" {
			omitempty = true

			break
		}
	}

	return name, omitempty, false
}

// typeKey returns a named struct's fully qualified Go name for use as a key in
// the shared schemas table, or "" for unnamed types.
func typeKey(target reflect.Type) string {
	if target.Name() == "" || target.PkgPath() == "" {
		return ""
	}

	return target.PkgPath() + "." + target.Name()
}

func deref(target reflect.Type) reflect.Type {
	for target.Kind() == reflect.Pointer {
		target = target.Elem()
	}

	return target
}
