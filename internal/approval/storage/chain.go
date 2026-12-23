package storage

import (
	"context"
	"fmt"
	"time"

	"github.com/coldsmirk/vef-framework-go/approval"
	"github.com/coldsmirk/vef-framework-go/expression"
)

// misfitFunc receives a value that could not be carried into its column,
// under the key of the field (or "<table>.<column>") it was meant for.
type misfitFunc func(key string, value any)

// rule is a compiled approval.FieldMigration.
type rule struct {
	from    string
	program expression.Program
	def     any
}

// step converts form data shaped by the version before it in a chain into
// the shape of one version: each of the version's fields takes its rule's
// source (by default the same key), evaluated through the rule's expression
// and checked against the field's column shape. A retired field carries its
// value on as it was; anything else is dropped.
type step struct {
	fields []projectedField
	rules  map[string]*rule
}

// compileStep compiles one version's conversion step from its structure and
// the rules recorded at deploy; a version without rules converts by key.
func compileStep(engine expression.Engine, fields []projectedField, migration *approval.FormMigration) (*step, error) {
	s := &step{fields: fields, rules: map[string]*rule{}}
	if migration == nil {
		return s, nil
	}

	for _, fm := range migration.Fields {
		r := &rule{from: fm.From, def: fm.Default}

		if fm.Expr != "" {
			program, err := engine.Compile(fm.Expr)
			if err != nil {
				return nil, fmt.Errorf("compile conversion of %q: %w", fm.Key, err)
			}

			r.program = program
		}

		s.rules[fm.Key] = r
	}

	return s, nil
}

func (s *step) apply(ctx context.Context, data map[string]any, misfit misfitFunc) map[string]any {
	out := make(map[string]any, len(s.fields))

	for _, field := range s.fields {
		if field.IsRetired {
			carry(out, data, field.Key)

			continue
		}

		r := s.rules[field.Key]
		value, present := data[sourceKey(field.Key, r)]

		if field.Class == classTable {
			if present {
				out[field.Key] = s.applyRows(ctx, field, value, misfit)
			}

			continue
		}

		if converted, ok := convert(ctx, field.Key, field.Shape, r, value, present, data, misfit); ok {
			out[field.Key] = converted
		}
	}

	return out
}

func (s *step) applyRows(ctx context.Context, field projectedField, value any, misfit misfitFunc) []any {
	rows := asRows(field.Key, value, misfit)
	out := make([]any, 0, len(rows))

	for _, row := range rows {
		converted := make(map[string]any, len(field.Columns))

		for _, column := range field.Columns {
			if column.IsRetired {
				carry(converted, row, column.Key)

				continue
			}

			key := field.Key + "." + column.Key
			r := s.rules[key]
			v, present := row[sourceKey(column.Key, r)]

			if c, ok := convert(ctx, key, column.Shape, r, v, present, row, misfit); ok {
				converted[column.Key] = c
			}
		}

		out = append(out, converted)
	}

	return out
}

// carry copies a retired value as it is.
func carry(to, from map[string]any, key string) {
	if value, ok := from[key]; ok {
		to[key] = value
	}
}

func sourceKey(key string, r *rule) string {
	if r != nil && r.from != "" {
		return r.from
	}

	return key
}

// convert derives one value. ok is false when there is nothing to carry: no
// source value and no expression to compute one.
func convert(
	ctx context.Context,
	key string,
	shape ColumnShape,
	r *rule,
	value any,
	present bool,
	row map[string]any,
	misfit misfitFunc,
) (any, bool) {
	if r != nil && r.program != nil {
		result, err := r.program.Run(ctx, map[string]any{"value": value, "row": row})
		if err != nil {
			misfit(key, value)

			return r.def, true
		}

		value, present = formValue(shape, result.Interface()), true
	}

	if !present {
		return nil, false
	}

	if _, ok := fit(shape, value); !ok {
		misfit(key, value)

		if r != nil {
			return r.def, true
		}

		return nil, true
	}

	return value, true
}

// formValue renders an expression result the way form data holds it, so a
// converted value reads the same to later steps as the value an instance of
// the version holds: a time, which form data never holds, becomes the string
// of a date or datetime field. A JSON column keeps the result's structure.
func formValue(shape ColumnShape, value any) any {
	t, ok := value.(time.Time)
	if !ok || shape.Type == approval.ColumnJSON {
		return value
	}

	if shape.Type == approval.ColumnDate {
		return t.Format(time.DateOnly)
	}

	return t.Format(time.DateTime)
}

// asRows reads a detail-table value as its rows. Anything that is not a row
// list is reported and holds no rows; submit validation rules it out.
func asRows(key string, value any, misfit misfitFunc) []map[string]any {
	if value == nil {
		return nil
	}

	list, ok := value.([]any)
	if !ok {
		misfit(key, value)

		return nil
	}

	rows := make([]map[string]any, 0, len(list))

	for _, item := range list {
		row, ok := item.(map[string]any)
		if !ok {
			misfit(key, item)

			continue
		}

		rows = append(rows, row)
	}

	return rows
}

// chain carries any instance's form data into the structure of its target
// version. Versions are ordered as they were published, the target last; each
// holds the step from its predecessor.
type chain struct {
	// tableName is the flow's storage table name, which the versions'
	// structures depend on (see succeed) and the tables are named after.
	tableName string
	targetID  string
	// formFields are the target's own fields, as its form declares them.
	formFields []approval.FormFieldDefinition
	position   map[string]int
	steps      []*step
}

// fields is the target's structure.
func (c *chain) fields() []projectedField {
	return c.steps[len(c.steps)-1].fields
}

// Revisions of the rules deriving a flow's tables from its versions, which
// apv_form_storage records: tables stay as they were built until a publish or
// a rebuild aligns them, so writes must follow the rules they were built by.
const (
	// layoutActiveFields gives the mirrored version's own fields a column.
	layoutActiveFields = 1
	// layoutRetiredFields also keeps the columns of the fields earlier
	// versions had.
	layoutRetiredFields = 2

	currentLayout = layoutRetiredFields
)

// layout derives the tables mirroring the target. The target's own fields are
// checked here, since their keys become identifiers in DDL.
func (c *chain) layout(flowName string, revision int) ([]tableSpec, error) {
	if err := ValidateTableFormSchema(c.tableName, c.formFields); err != nil {
		return nil, err
	}

	fields := c.fields()
	if revision == layoutActiveFields {
		fields = activeFields(fields)
	}

	return buildTables(c.tableName, flowName, fields), nil
}

// mirror is the chain into the version a flow's tables mirror, with those
// tables as they were built.
type mirror struct {
	*chain

	revision int
	tables   []tableSpec
}

// isOf reports whether the mirror describes a flow's tables as they stand.
func (m *mirror) isOf(storage *approval.FormStorage) bool {
	return m.targetID == *storage.VersionID && m.tableName == storage.TableName && m.revision == storage.LayoutRevision
}

// projectAll converts instances into the target structure, counting the values
// that do not fit in failures.
func (c *chain) projectAll(ctx context.Context, instances []approval.Instance, failures *tally) []projected {
	items := make([]projected, 0, len(instances))

	for _, instance := range instances {
		misfit := failures.recorder(instance.InstanceNo)

		data, ok := c.project(ctx, instance.FlowVersionID, instance.FormData, misfit)
		if !ok {
			logger.Warnf("Form projection skipped instance %s: version %s is outside the projection chain", instance.ID, instance.FlowVersionID)

			continue
		}

		items = append(items, projected{instanceID: instance.ID, versionID: instance.FlowVersionID, data: data, misfit: misfit})
	}

	return items
}

// project converts data of the given version into the target structure. ok
// is false for a version outside the chain.
func (c *chain) project(ctx context.Context, versionID string, data map[string]any, misfit misfitFunc) (map[string]any, bool) {
	start, ok := c.position[versionID]
	if !ok {
		return nil, false
	}

	for _, s := range c.steps[start+1:] {
		data = s.apply(ctx, data, misfit)
	}

	return data, true
}
