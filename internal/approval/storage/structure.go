package storage

import (
	"cmp"

	"github.com/coldsmirk/vef-framework-go/approval"
	"github.com/coldsmirk/vef-framework-go/i18n"
)

// fieldClass tells what a field becomes in the projection tables.
type fieldClass int

const (
	// classValue is a value in a column of its own.
	classValue fieldClass = iota
	// classCell is a fixed-row group or item cell: two text columns.
	classCell
	// classTable is a detail table: a child table.
	classTable
)

// projectedField is a form field — or a key of a detail table's rows — as the
// projection keeps it. A version's structure is the list of its own fields
// followed by the retired ones, which succeed derives.
type projectedField struct {
	Key   string
	Label string
	Class fieldClass
	// Shape is the shape a conversion carries the value in; a detail table
	// has none.
	Shape ColumnShape
	// Columns are the keys of a detail table's rows: the fixed-row cells
	// first, then the columns, then the retired ones.
	Columns []projectedField
	// IsRetired reports that the version's form no longer has the field. Its
	// column or table stays for the instances that filled it in, and later
	// instances leave it NULL.
	IsRetired bool
}

// cellShape is the shape a fixed-row {value, label} cell carries through a
// conversion; it projects into two text columns.
var cellShape = ColumnShape{Type: approval.ColumnJSON}

// projectFields lists what a form's own fields become in the projection.
func projectFields(fields []approval.FormFieldDefinition) []projectedField {
	projected := make([]projectedField, 0, len(fields))

	for _, field := range fields {
		label := cmp.Or(field.Label, field.Key)

		if field.Kind == approval.FieldTable {
			projected = append(projected, projectedField{Key: field.Key, Label: label, Class: classTable, Columns: rowFields(field)})

			continue
		}

		projected = append(projected, projectedField{Key: field.Key, Label: label, Class: classValue, Shape: shapeOf(field)})
	}

	return projected
}

// rowFields lists the keys of a detail-table field's rows: the fixed-row
// cells first, then the columns.
func rowFields(field approval.FormFieldDefinition) []projectedField {
	var cells []projectedField

	if rows := field.FixedRows; rows != nil {
		if rows.Grouped != nil {
			cells = append(cells, projectedField{
				Key: rows.Grouped.Key, Label: i18n.T("approval_form_table_column_group"), Class: classCell, Shape: cellShape,
			})
		}

		cells = append(cells, projectedField{
			Key: rows.ItemKey, Label: cmp.Or(rows.ItemTitle, rows.ItemKey), Class: classCell, Shape: cellShape,
		})
	}

	return append(cells, projectFields(field.Columns)...)
}

// succeed derives a version's structure from the one before it: the version's
// own fields, then the earlier ones its form no longer has, retired. Three
// kinds of earlier field are not kept: one a rule renamed, whose values moved
// to the new field; one the migration drops; and one whose key or physical
// name — which for a detail table depends on the flow's storage table name — a
// field of the version takes.
func succeed(
	tableName string,
	previous []projectedField,
	fields []approval.FormFieldDefinition,
	migration *approval.FormMigration,
) []projectedField {
	s := newSuccession(tableName, migration)
	current := projectFields(fields)
	earlier := indexFields(previous)

	for i, field := range current {
		if field.Class != classTable {
			continue
		}

		if source, ok := earlier[s.source(field.Key, field.Key)]; ok && source.Class == classTable {
			current[i].Columns = append(field.Columns, s.retire(source.Columns, field.Columns, field.Key+".")...)
		}
	}

	return append(current, s.retire(previous, current, "")...)
}

// succession is what a version's migration says about the earlier fields:
// where its own fields read from, and what it drops.
type succession struct {
	tableName string
	sources   map[string]string
	dropped   map[string]struct{}
}

func newSuccession(tableName string, migration *approval.FormMigration) succession {
	s := succession{tableName: tableName, sources: map[string]string{}, dropped: map[string]struct{}{}}
	if migration == nil {
		return s
	}

	for _, rule := range migration.Fields {
		s.sources[rule.Key] = rule.From
	}

	for _, key := range migration.Dropped {
		s.dropped[key] = struct{}{}
	}

	return s
}

// source is the earlier key the rule of path reads: its own key without one.
func (s succession) source(path, key string) string {
	return cmp.Or(s.sources[path], key)
}

// retire returns the earlier fields to keep beside the current ones, marked
// retired. prefix is "<table>." for the columns of a detail table.
func (s succession) retire(previous, current []projectedField, prefix string) []projectedField {
	pool := newNamePool(s.tableName)
	taken := make(map[string]struct{}, len(current))

	for _, field := range current {
		pool.reserve(field)

		taken[field.Key] = struct{}{}
		taken[s.source(prefix+field.Key, field.Key)] = struct{}{}
	}

	var retired []projectedField

	for _, field := range previous {
		_, isTaken := taken[field.Key]
		_, isDropped := s.dropped[prefix+field.Key]

		if isTaken || isDropped {
			continue
		}

		field.IsRetired = true
		retired = append(retired, field)
	}

	return pool.admit(retired)
}

// indexFields indexes fields by key.
func indexFields(fields []projectedField) map[string]projectedField {
	index := make(map[string]projectedField, len(fields))
	for _, field := range fields {
		index[field.Key] = field
	}

	return index
}

// activeFields leaves out the retired fields and columns.
func activeFields(fields []projectedField) []projectedField {
	active := make([]projectedField, 0, len(fields))

	for _, field := range fields {
		if field.IsRetired {
			continue
		}

		field.Columns = activeFields(field.Columns)
		active = append(active, field)
	}

	return active
}

// namePool holds the physical names in use where fields must not collide: the
// columns of one table and, for a form's own fields, the child tables beside
// the main table named after tableName.
type namePool struct {
	tableName string
	columns   map[string]struct{}
	tables    map[string]struct{}
}

// newNamePool starts a pool holding the built-in columns.
func newNamePool(tableName string) namePool {
	return namePool{tableName: tableName, columns: reservedColumnPool(), tables: map[string]struct{}{}}
}

// names are the names a field takes in the database: its columns, or a detail
// table's segment of its child table name.
func (p namePool) names(field projectedField) []string {
	if field.Class == classTable {
		return []string{childTableSuffix(p.tableName, field.Key)}
	}

	return fieldColumns(field)
}

// of is the side of the pool a field's names belong to.
func (p namePool) of(field projectedField) map[string]struct{} {
	if field.Class == classTable {
		return p.tables
	}

	return p.columns
}

func (p namePool) reserve(field projectedField) {
	names := p.of(field)
	for _, name := range p.names(field) {
		names[name] = struct{}{}
	}
}

// admit keeps the fields whose names are safe identifiers and still free,
// taking each. A version deployed while its flow had no table storage was
// never held to that, so an earlier form may name a field no column can.
func (p namePool) admit(fields []projectedField) []projectedField {
	admitted := make([]projectedField, 0, len(fields))

	for _, field := range fields {
		if !p.isFree(field) {
			continue
		}

		p.reserve(field)

		if field.Class == classTable {
			field.Columns = newNamePool(p.tableName).admit(field.Columns)
		}

		admitted = append(admitted, field)
	}

	return admitted
}

func (p namePool) isFree(field projectedField) bool {
	names := p.of(field)

	for _, name := range p.names(field) {
		if _, taken := names[name]; taken || name == "" || approval.ValidateBusinessIdentifier(name) != nil {
			return false
		}
	}

	return true
}

// fieldColumns are the columns a field other than a detail table takes: its
// own, or a fixed-row cell's code and name.
func fieldColumns(field projectedField) []string {
	if field.Class == classCell {
		value, label := fixedRowColumnNames(field.Key)

		return []string{value, label}
	}

	return []string{sanitizeForIdentifier(field.Key)}
}
