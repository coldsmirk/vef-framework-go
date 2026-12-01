package formapi

import (
	"slices"
	"strings"

	"github.com/coldsmirk/go-collections"
	"github.com/google/jsonschema-go/jsonschema"

	"github.com/coldsmirk/vef-framework-go/api"
	"github.com/coldsmirk/vef-framework-go/internal/apidesc"
)

type channelInfo struct {
	params []OperationParam
	byName map[string]OperationParam
	open   bool
}

type recordFieldSets struct {
	fields      []RecordField
	arrayFields []RecordField
	scalarKeys  collections.Set[string]
	arrayKeys   collections.Set[string]
	open        bool
}

func normalizeVersion(version string) string {
	if trimmed := strings.TrimSpace(version); trimmed != "" {
		return trimmed
	}

	return api.VersionV1
}

// resolveChannelInfo flattens $ref and allOf members of one request channel
// schema (params or meta) into an ordered parameter list, lookup map, and
// open-object flag.
func resolveChannelInfo(catalog *apidesc.Catalog, channel string, root *jsonschema.Schema) channelInfo {
	info := channelInfo{
		params: make([]OperationParam, 0),
		byName: make(map[string]OperationParam),
	}
	if root == nil {
		return info
	}

	indexByName := make(map[string]int)
	visiting := collections.NewHashSet[*jsonschema.Schema]()

	var collect func(schema *jsonschema.Schema)

	collect = func(schema *jsonschema.Schema) {
		resolved := resolveSchema(catalog, schema)
		if resolved == nil || visiting.Contains(resolved) {
			return
		}

		visiting.Add(resolved)
		defer visiting.Remove(resolved)

		if isPermissiveAdditionalProperties(resolved.AdditionalProperties) {
			info.open = true
		}

		for _, member := range resolved.AllOf {
			collect(member)
		}

		requiredSet := collections.NewHashSetFrom(resolved.Required...)
		for _, name := range orderedPropertyNames(resolved) {
			prop := resolved.Properties[name]
			isReq := requiredSet.Contains(name)

			if idx, exists := indexByName[name]; exists {
				if isReq && !info.params[idx].Required {
					info.params[idx].Required = true
					info.byName[name] = info.params[idx]
				}

				continue
			}

			resolvedProp := resolveSchema(catalog, prop)

			title := ""
			if prop != nil {
				title = prop.Title
			}

			if title == "" && resolvedProp != nil {
				title = resolvedProp.Title
			}

			param := OperationParam{
				In:       channel,
				Name:     name,
				Title:    title,
				Required: isReq,
				Type:     describeSchemaType(catalog, prop),
			}
			indexByName[name] = len(info.params)
			info.params = append(info.params, param)
			info.byName[name] = param
		}
	}

	collect(root)

	return info
}

// deriveRecordFields returns the scalar field paths (dot-joined across nested
// objects, excluding arrays and truncating cycles) of the record described by
// resultSchema, or nil when resultSchema is nil or describes no object fields.
func deriveRecordFields(catalog *apidesc.Catalog, resultSchema *jsonschema.Schema) []RecordField {
	return deriveRecordFieldSets(catalog, resultSchema).fields
}

func deriveRecordFieldSets(catalog *apidesc.Catalog, resultSchema *jsonschema.Schema) recordFieldSets {
	sets := recordFieldSets{
		scalarKeys: collections.NewHashSet[string](),
		arrayKeys:  collections.NewHashSet[string](),
	}
	if resultSchema == nil {
		return sets
	}

	record := resolveRecordSchema(catalog, resultSchema)
	if record == nil {
		return sets
	}

	if isUnconstrainedSchema(record) {
		sets.open = true

		return sets
	}

	if !isObjectSchema(record) {
		return sets
	}

	if len(record.Properties) == 0 && len(record.AllOf) == 0 && isPermissiveAdditionalProperties(record.AdditionalProperties) {
		sets.open = true

		return sets
	}

	visiting := collections.NewHashSetFrom(record)
	seenPaths := collections.NewHashSet[string]()
	collectRecordFields(catalog, record, "", visiting, seenPaths, &sets)

	return sets
}

func resolveRecordSchema(catalog *apidesc.Catalog, resultSchema *jsonschema.Schema) *jsonschema.Schema {
	resolved := resolveSchema(catalog, resultSchema)
	if resolved == nil {
		return nil
	}

	if resolved.Type == "array" {
		return resolveSchema(catalog, resolved.Items)
	}

	if isObjectSchema(resolved) {
		if itemsProp := findObjectProperty(catalog, resolved, "items", collections.NewHashSet[*jsonschema.Schema]()); itemsProp != nil {
			resolvedItems := resolveSchema(catalog, itemsProp)
			if resolvedItems != nil && resolvedItems.Type == "array" && resolvedItems.Items != nil {
				return resolveSchema(catalog, resolvedItems.Items)
			}
		}
	}

	return resolved
}

func findObjectProperty(
	catalog *apidesc.Catalog,
	schema *jsonschema.Schema,
	name string,
	visiting collections.Set[*jsonschema.Schema],
) *jsonschema.Schema {
	resolved := resolveSchema(catalog, schema)
	if resolved == nil || visiting.Contains(resolved) {
		return nil
	}

	visiting.Add(resolved)
	defer visiting.Remove(resolved)

	if prop, ok := resolved.Properties[name]; ok {
		return prop
	}

	for _, member := range resolved.AllOf {
		if prop := findObjectProperty(catalog, member, name, visiting); prop != nil {
			return prop
		}
	}

	return nil
}

func collectRecordFields(
	catalog *apidesc.Catalog,
	schema *jsonschema.Schema,
	prefix string,
	visiting collections.Set[*jsonschema.Schema],
	seenPaths collections.Set[string],
	out *recordFieldSets,
) {
	for _, member := range schema.AllOf {
		resolvedMember := resolveSchema(catalog, member)
		if resolvedMember == nil || visiting.Contains(resolvedMember) {
			continue
		}

		visiting.Add(resolvedMember)
		collectRecordFields(catalog, resolvedMember, prefix, visiting, seenPaths, out)
		visiting.Remove(resolvedMember)
	}

	for _, name := range orderedPropertyNames(schema) {
		path := name
		if prefix != "" {
			path = prefix + "." + name
		}

		if seenPaths.Contains(path) {
			continue
		}

		prop := schema.Properties[name]

		resolved := resolveSchema(catalog, prop)
		if resolved == nil {
			continue
		}

		switch {
		case isScalarSchema(resolved):
			seenPaths.Add(path)
			out.scalarKeys.Add(path)

			label := firstNonEmpty(prop.Title, resolved.Title, name)
			out.fields = append(out.fields, RecordField{
				Path:  path,
				Label: label,
			})

		case isArraySchema(resolved):
			seenPaths.Add(path)
			out.arrayKeys.Add(path)

			label := firstNonEmpty(prop.Title, resolved.Title, name)
			out.arrayFields = append(out.arrayFields, RecordField{
				Path:  path,
				Label: label,
			})

		case isObjectSchema(resolved):
			if visiting.Contains(resolved) {
				continue
			}

			if len(resolved.Properties) == 0 && len(resolved.AllOf) == 0 {
				continue
			}

			visiting.Add(resolved)
			collectRecordFields(catalog, resolved, path, visiting, seenPaths, out)
			visiting.Remove(resolved)
		}
	}
}

// describeOperation projects a single apidesc.Operation into the live facts
// consumed by sys/form_api.describe_operation.
func describeOperation(catalog *apidesc.Catalog, op *apidesc.Operation) OperationDescription {
	paramsInfo := resolveChannelInfo(catalog, channelParams, op.Params)
	metaInfo := resolveChannelInfo(catalog, channelMeta, op.Meta)

	fields := make([]RecordField, 0)
	arrayFields := make([]RecordField, 0)

	if op.Result != nil {
		sets := deriveRecordFieldSets(catalog, op.Result)
		if len(sets.fields) > 0 {
			fields = sets.fields
		}

		if len(sets.arrayFields) > 0 {
			arrayFields = sets.arrayFields
		}
	}

	return OperationDescription{
		Resource:       op.Resource,
		Action:         op.Action,
		Version:        op.Version,
		Kind:           op.Kind,
		ReadOnly:       op.ReadOnly,
		Permission:     op.Permission,
		Params:         paramsInfo.params,
		Meta:           metaInfo.params,
		ParamsOpen:     paramsInfo.open,
		MetaOpen:       metaInfo.open,
		Fields:         fields,
		ArrayFields:    arrayFields,
		ResultDeclared: op.Result != nil,
	}
}

// catalogEligibilityError reports why op cannot enter the form API catalog,
// or nil when op satisfies the single eligibility rule (an RPC operation
// declared read-only).
func catalogEligibilityError(op *apidesc.Operation) error {
	if op == nil {
		return ErrOperationNotFound
	}

	if op.Kind != api.KindRPC.String() {
		return ErrOperationNotRPC
	}

	if !op.ReadOnly {
		return ErrOperationNotReadOnly
	}

	return nil
}

// isCatalogableOperation reports whether op meets the catalog eligibility rule.
func isCatalogableOperation(op *apidesc.Operation) bool {
	return catalogEligibilityError(op) == nil
}

type paramResolutionStatus uint8

const (
	paramMatched paramResolutionStatus = iota
	paramChannelInvalid
	paramNameEmpty
	paramNotFound
)

type resolvedParam struct {
	config ParamConfig
	status paramResolutionStatus
	schema OperationParam
}

type entryResolution struct {
	op     *apidesc.Operation
	status EntryStatus
	params []resolvedParam
}

// resolveEntry matches a catalog entry against the live API descriptor catalog,
// returning the referenced operation, overall drift status, and per-parameter
// channel resolution in entry order.
func resolveEntry(catalog *apidesc.Catalog, entry Entry) entryResolution {
	op := lookupOperation(catalog, entry.Resource, entry.Action, entry.Version)
	if op == nil {
		return entryResolution{status: StatusOperationMissing}
	}

	if !isCatalogableOperation(op) {
		return entryResolution{op: op, status: StatusNotReadOnly}
	}

	res := entryResolution{
		op:     op,
		status: StatusOK,
	}
	if len(entry.Params) == 0 {
		return res
	}

	paramsInfo := resolveChannelInfo(catalog, channelParams, op.Params)
	metaInfo := resolveChannelInfo(catalog, channelMeta, op.Meta)
	res.params = make([]resolvedParam, len(entry.Params))

	for i, cfg := range entry.Params {
		channel, ok := selectChannel(cfg.In, paramsInfo, metaInfo)
		if !ok {
			res.params[i] = resolvedParam{config: cfg, status: paramChannelInvalid}
			res.status = StatusParamsStale

			continue
		}

		if strings.TrimSpace(cfg.Name) == "" {
			res.params[i] = resolvedParam{config: cfg, status: paramNameEmpty}
			res.status = StatusParamsStale

			continue
		}

		schemaParam, exists := channel.byName[cfg.Name]
		if !exists && !channel.open {
			res.params[i] = resolvedParam{config: cfg, status: paramNotFound}
			res.status = StatusParamsStale

			continue
		}

		res.params[i] = resolvedParam{
			config: cfg,
			status: paramMatched,
			schema: schemaParam,
		}
	}

	return res
}

// deriveCatalogAPI builds a React DataSourceApi-shaped catalog entry from a
// persisted row and live operation description. It returns false when the
// referenced operation is missing, non-RPC, or no longer read-only.
func deriveCatalogAPI(catalog *apidesc.Catalog, entry Entry) (CatalogAPI, bool) {
	res := resolveEntry(catalog, entry)
	if !isCatalogableOperation(res.op) {
		return CatalogAPI{}, false
	}

	var params []CatalogParam
	for _, param := range res.params {
		if param.status != paramMatched {
			continue
		}

		params = append(params, CatalogParam{
			In:           param.config.In,
			Name:         param.config.Name,
			Label:        firstNonEmpty(strings.TrimSpace(param.config.Label), param.schema.Title, param.config.Name),
			Description:  param.config.Description,
			Required:     param.schema.Required,
			DefaultValue: param.config.DefaultValue,
		})
	}

	var fields []RecordField
	if res.op.Result != nil {
		fields = deriveRecordFields(catalog, res.op.Result)
	}

	return CatalogAPI{
		Label:       entry.Label,
		Description: entry.Description,
		Group:       entry.GroupName,
		Resource:    entry.Resource,
		Action:      entry.Action,
		Version:     normalizeVersion(entry.Version),
		Mapping:     entry.Mapping.Normalize(),
		Params:      params,
		Fields:      fields,
	}, true
}

func lookupOperation(catalog *apidesc.Catalog, resource, action, version string) *apidesc.Operation {
	if catalog == nil {
		return nil
	}

	return catalog.Lookup(api.Identifier{
		Resource: strings.TrimSpace(resource),
		Action:   strings.TrimSpace(action),
		Version:  normalizeVersion(version),
	})
}

func selectChannel(in string, paramsInfo, metaInfo channelInfo) (channelInfo, bool) {
	switch in {
	case channelParams:
		return paramsInfo, true
	case channelMeta:
		return metaInfo, true
	default:
		return channelInfo{}, false
	}
}

func resolveSchema(catalog *apidesc.Catalog, schema *jsonschema.Schema) *jsonschema.Schema {
	if schema == nil {
		return nil
	}

	if catalog == nil {
		return schema
	}

	current := schema
	visited := collections.NewHashSet[string]()

	for current != nil && current.Ref != "" {
		if visited.Contains(current.Ref) {
			return nil
		}

		visited.Add(current.Ref)
		current = catalog.Resolve(current)
	}

	return current
}

func describeSchemaType(catalog *apidesc.Catalog, schema *jsonschema.Schema) string {
	resolved := resolveSchema(catalog, schema)
	if resolved == nil {
		return "any"
	}

	if resolved.Type != "" {
		return resolved.Type
	}

	if len(resolved.Types) > 0 {
		return strings.Join(resolved.Types, "|")
	}

	if len(resolved.AllOf) > 0 || len(resolved.Properties) > 0 {
		return "object"
	}

	return "any"
}

func isScalarSchema(schema *jsonschema.Schema) bool {
	return schemaTypeMatches(schema, isScalarSchemaType)
}

func isArraySchema(schema *jsonschema.Schema) bool {
	return schemaTypeMatches(schema, func(schemaType string) bool { return schemaType == "array" })
}

// schemaTypeMatches reports whether a schema's type satisfies match: its single
// type, or every non-null entry of its type list, with at least one such entry.
func schemaTypeMatches(schema *jsonschema.Schema, match func(string) bool) bool {
	if schema.Type != "" {
		return match(schema.Type)
	}

	matched := false
	for _, t := range schema.Types {
		if t == "null" {
			continue
		}

		if !match(t) {
			return false
		}

		matched = true
	}

	return matched
}

func isScalarSchemaType(schemaType string) bool {
	switch schemaType {
	case "string", "integer", "number", "boolean":
		return true
	default:
		return false
	}
}

func isUnconstrainedSchema(schema *jsonschema.Schema) bool {
	return schema.Type == "" &&
		len(schema.Types) == 0 &&
		len(schema.Properties) == 0 &&
		len(schema.AllOf) == 0 &&
		len(schema.Enum) == 0 &&
		schema.Const == nil &&
		schema.Not == nil
}

func isObjectSchema(schema *jsonschema.Schema) bool {
	return schema.Type == "object" || len(schema.Properties) > 0 || len(schema.AllOf) > 0
}

func isPermissiveAdditionalProperties(additional *jsonschema.Schema) bool {
	return additional != nil && additional.Not == nil
}

func orderedPropertyNames(schema *jsonschema.Schema) []string {
	if len(schema.Properties) == 0 {
		return nil
	}

	names := make([]string, 0, len(schema.Properties))
	seen := collections.NewHashSet[string]()

	for _, name := range schema.PropertyOrder {
		if _, ok := schema.Properties[name]; ok && !seen.Contains(name) {
			seen.Add(name)
			names = append(names, name)
		}
	}

	if len(names) < len(schema.Properties) {
		remaining := make([]string, 0, len(schema.Properties)-len(names))
		for name := range schema.Properties {
			if !seen.Contains(name) {
				remaining = append(remaining, name)
			}
		}

		slices.Sort(remaining)
		names = append(names, remaining...)
	}

	return names
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}

	return ""
}
