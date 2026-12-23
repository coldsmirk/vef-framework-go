package storage

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/coldsmirk/vef-framework-go/approval"
	"github.com/coldsmirk/vef-framework-go/expression"
	"github.com/coldsmirk/vef-framework-go/orm"
)

// ChangeKind classifies one difference a design makes to the projected
// structure.
type ChangeKind string

const (
	ChangeAdded    ChangeKind = "added"
	ChangeRemoved  ChangeKind = "removed"
	ChangeRestored ChangeKind = "restored"
	ChangeRenamed  ChangeKind = "renamed"
	ChangeRetyped  ChangeKind = "retyped"
)

// Change is one difference between the published version's fields and a new
// design's. Key names the field, or "<table>.<column>" for a detail-table
// column; a relabeled field is no change.
type Change struct {
	Key string `json:"key"`
	// Kind is restored for a field back under the key of a retired one, whose
	// column it continues.
	Kind ChangeKind `json:"change"`
	// From is the source a renamed field reads.
	From string `json:"from,omitempty"`
	// Before is the source column's shape, set when the shape moved.
	Before *ColumnShape `json:"before,omitempty"`
	// After is the target column's shape, set for every scalar field and
	// column the design keeps or adds; a detail table has none.
	After *ColumnShape `json:"after,omitempty"`
	// IsRuleRequired reports that the column type changed incompatibly, so
	// the design must say how existing values convert.
	IsRuleRequired bool `json:"isRuleRequired"`
	// IsRetained reports that a removed field's column stays, with its
	// values. It goes when the rules drop it, or when a field of the design
	// takes its key or column name.
	IsRetained bool `json:"isRetained,omitempty"`
}

// RetiredField is a field an earlier version had whose column is still kept,
// or would be but for the rules dropping it. Key is as in Change; Label is the
// field's or the column's own; IsTable tells a detail table, kept as a child
// table.
type RetiredField struct {
	Key     string `json:"key"`
	Label   string `json:"label"`
	IsTable bool   `json:"isTable"`
}

// Preview is what saving a design would do to the projection tables of a flow
// that has them: the structural changes against the published version, the
// fields retired before it, and the existing values the given rules fail to
// convert.
type Preview struct {
	Report

	BaseVersionID string         `json:"baseVersionId,omitempty"`
	Changes       []Change       `json:"changes"`
	Retired       []RetiredField `json:"retired"`
}

// MigrationRules is what a design says about a flow's existing data; see
// approval.FormMigration.
type MigrationRules struct {
	Fields  []approval.FieldMigration
	Dropped []string
}

// IsEmpty reports whether the design says nothing.
func (r MigrationRules) IsEmpty() bool { return len(r.Fields) == 0 && len(r.Dropped) == 0 }

func (r MigrationRules) against(baseVersionID string) *approval.FormMigration {
	return &approval.FormMigration{BaseVersionID: baseVersionID, Fields: r.Fields, Dropped: r.Dropped}
}

// migrationPlan is a design checked against the published version.
type migrationPlan struct {
	// base is the chain into the published version, nil when none is.
	base    *chain
	changes []Change
	retired []RetiredField
	step    *step
	// missing lists the keys whose required rule is absent.
	missing []string
}

// baseVersionID is empty when no version is published.
func (p *migrationPlan) baseVersionID() string {
	if p.base == nil {
		return ""
	}

	return p.base.targetID
}

// ValidateMigration checks a design's conversion rules against the published
// version of the flow that has the storage — every rule well formed, every
// incompatible type change covered — and returns what the new version records.
func (p *Projector) ValidateMigration(
	ctx context.Context,
	db orm.DB,
	storage *approval.FormStorage,
	fields []approval.FormFieldDefinition,
	rules MigrationRules,
) (*approval.FormMigration, error) {
	plan, err := p.planMigration(ctx, db, storage.FlowID, storage.TableName, fields, rules)
	if err != nil {
		return nil, err
	}

	if len(plan.missing) > 0 {
		return nil, fmt.Errorf("%w: %s", approval.ErrFormMigrationRuleRequired, strings.Join(plan.missing, ", "))
	}

	return rules.against(plan.baseVersionID()), nil
}

// Preview reports what saving a design would do, converting every existing
// instance with the given rules without writing anything.
func (p *Projector) Preview(
	ctx context.Context,
	flowID string,
	fields []approval.FormFieldDefinition,
	rules MigrationRules,
) (*Preview, error) {
	storage, err := LoadStorage(ctx, p.db, flowID)
	if err != nil {
		return nil, err
	}

	var tableName string
	if storage != nil {
		tableName = storage.TableName
	}

	plan, err := p.planMigration(ctx, p.db, flowID, tableName, fields, rules)
	if err != nil {
		return nil, err
	}

	preview := &Preview{
		Report:        *newReport(),
		BaseVersionID: plan.baseVersionID(),
		Changes:       plan.changes,
		Retired:       plan.retired,
	}
	if plan.base == nil {
		return preview, nil
	}

	failures := newTally()
	ignore := func(string, any) {}

	if err := p.scanInstances(ctx, flowID, func(instances []approval.Instance) {
		for _, instance := range instances {
			if data, ok := plan.base.project(ctx, instance.FlowVersionID, instance.FormData, ignore); ok {
				plan.step.apply(ctx, data, failures.recorder(instance.InstanceNo))
			}
		}

		preview.InstanceCount += len(instances)
	}); err != nil {
		return nil, err
	}

	preview.Failures = failures.list()

	return preview, nil
}

// planMigration plans a design against the flow's published version.
func (p *Projector) planMigration(
	ctx context.Context,
	db orm.DB,
	flowID string,
	tableName string,
	fields []approval.FormFieldDefinition,
	rules MigrationRules,
) (*migrationPlan, error) {
	published, err := loadPublishedVersion(ctx, db, flowID)
	if err != nil {
		return nil, err
	}

	if published == nil {
		return planDesign(p.engine, tableName, nil, fields, rules)
	}

	base, err := p.buildChain(ctx, db, tableName, published)
	if err != nil {
		return nil, err
	}

	plan, err := planDesign(p.engine, tableName, base.fields(), fields, rules)
	if err != nil {
		return nil, err
	}

	plan.base = base

	return plan, nil
}

// planDesign diffs a design's fields against the published version's
// structure — nil when none is published — and checks the rules: one per key,
// each naming a target the design has and a source of the same class in the
// structure, with an expression that compiles and a default the target column
// holds. A detail-table field takes only a source. A dropped key must name a
// field the design does not have.
func planDesign(
	engine expression.Engine,
	tableName string,
	base []projectedField,
	fields []approval.FormFieldDefinition,
	rules MigrationRules,
) (*migrationPlan, error) {
	byKey := make(map[string]approval.FieldMigration, len(rules.Fields))
	for _, r := range rules.Fields {
		if _, dup := byKey[r.Key]; dup || r.Key == "" {
			return nil, fmt.Errorf("%w: duplicate or empty key %q", approval.ErrFormMigrationInvalid, r.Key)
		}

		byKey[r.Key] = r
	}

	migration := rules.against("")
	structure := succeed(tableName, base, fields, migration)
	d := newDiffer(base, structure, byKey, rules.Dropped)

	for _, field := range activeFields(structure) {
		if err := d.field(field); err != nil {
			return nil, err
		}
	}

	d.leftOver(base, d.consumed, "")

	if err := d.checkRules(engine); err != nil {
		return nil, err
	}

	s, err := compileStep(engine, structure, migration)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", approval.ErrFormMigrationInvalid, err)
	}

	return &migrationPlan{changes: d.changes, retired: d.retired, step: s, missing: d.missing}, nil
}

// differ walks a design's fields against the published version's structure.
type differ struct {
	base     map[string]projectedField
	rules    map[string]approval.FieldMigration
	dropped  []string
	kept     map[string]struct{}
	targets  map[string]ColumnShape
	consumed map[string]struct{}
	gone     map[string]struct{}
	changes  []Change
	retired  []RetiredField
	missing  []string
}

// newDiffer starts a diff against base of a design with the given structure.
// Its lists start empty rather than nil: the preview endpoint sends them as
// they are, and clients iterate them.
func newDiffer(base, structure []projectedField, rules map[string]approval.FieldMigration, dropped []string) *differ {
	d := &differ{
		base:     indexFields(base),
		rules:    rules,
		dropped:  dropped,
		kept:     map[string]struct{}{},
		targets:  map[string]ColumnShape{},
		consumed: map[string]struct{}{},
		gone:     map[string]struct{}{},
		changes:  []Change{},
		retired:  []RetiredField{},
	}

	for _, field := range structure {
		if field.IsRetired {
			d.kept[field.Key] = struct{}{}

			continue
		}

		for _, column := range field.Columns {
			if column.IsRetired {
				d.kept[field.Key+"."+column.Key] = struct{}{}
			}
		}
	}

	return d
}

func (d *differ) field(field projectedField) error {
	r, hasRule := d.rules[field.Key]
	isTable := field.Class == classTable

	src, ok := d.base[cmp.Or(r.From, field.Key)]
	ok = ok && (src.Class == classTable) == isTable

	if r.From != "" && !ok {
		return fmt.Errorf("%w: %q reads %q, which the published version has no matching field for",
			approval.ErrFormMigrationInvalid, field.Key, r.From)
	}

	if isTable && hasRule && (r.Expr != "" || r.Default != nil) {
		return fmt.Errorf("%w: detail table %q takes only a source", approval.ErrFormMigrationInvalid, field.Key)
	}

	d.targets[field.Key] = field.Shape

	if ok {
		d.consumed[src.Key] = struct{}{}
	}

	if isTable {
		return d.table(field, src, ok)
	}

	if !ok {
		d.changes = append(d.changes, Change{Key: field.Key, Kind: ChangeAdded, After: &field.Shape})

		return nil
	}

	d.compare(field.Key, src, field)

	return nil
}

func (d *differ) table(field, src projectedField, hasSource bool) error {
	switch {
	case !hasSource:
		d.changes = append(d.changes, Change{Key: field.Key, Kind: ChangeAdded})
	case src.Key != field.Key:
		d.changes = append(d.changes, Change{Key: field.Key, Kind: ChangeRenamed, From: src.Key})
	case src.IsRetired:
		d.changes = append(d.changes, Change{Key: field.Key, Kind: ChangeRestored})
	}

	sources := indexFields(src.Columns)
	used := map[string]struct{}{}

	for _, column := range field.Columns {
		key := field.Key + "." + column.Key
		d.targets[key] = column.Shape

		from := d.rules[key].From

		before, ok := sources[cmp.Or(from, column.Key)]
		if from != "" && !ok {
			return fmt.Errorf("%w: %q reads column %q, which the source table does not have",
				approval.ErrFormMigrationInvalid, key, from)
		}

		if !hasSource {
			continue
		}

		if !ok {
			d.changes = append(d.changes, Change{Key: key, Kind: ChangeAdded, After: &column.Shape})

			continue
		}

		used[before.Key] = struct{}{}
		d.compare(key, before, column)
	}

	d.leftOver(src.Columns, used, field.Key+".")

	return nil
}

// compare records how a target reading a source changed: renamed when it
// reads another key, restored when it continues a retired column, retyped
// when only its shape moved, and whether the move needs a conversion rule.
func (d *differ) compare(key string, src, field projectedField) {
	required := !field.Shape.accepts(src.Shape)
	change := Change{Key: key, After: &field.Shape, IsRuleRequired: required}

	switch {
	case src.Key != field.Key:
		change.Kind = ChangeRenamed
		change.From = src.Key
	case src.IsRetired:
		change.Kind = ChangeRestored
	case src.Shape != field.Shape:
		change.Kind = ChangeRetyped
	default:
		return
	}

	if src.Shape != field.Shape {
		change.Before = &src.Shape
	}

	d.changes = append(d.changes, change)

	if required && d.rules[key].Expr == "" {
		d.missing = append(d.missing, key)
	}
}

// leftOver records the sources no target reads: a field of the published
// version is removed, and one retired before it stays retired. A retired one
// that can no longer be kept, since the design takes its key or column name,
// is removed too.
func (d *differ) leftOver(sources []projectedField, used map[string]struct{}, prefix string) {
	for _, src := range sources {
		if _, ok := used[src.Key]; ok {
			continue
		}

		key := prefix + src.Key
		d.gone[key] = struct{}{}

		_, isKept := d.kept[key]

		if src.IsRetired && (isKept || slices.Contains(d.dropped, key)) {
			d.retired = append(d.retired, RetiredField{Key: key, Label: src.Label, IsTable: src.Class == classTable})

			continue
		}

		d.changes = append(d.changes, Change{Key: key, Kind: ChangeRemoved, IsRetained: isKept})
	}
}

// checkRules rejects rules for targets the design lacks, expressions that do
// not compile, defaults the target column cannot hold, and drops of a field
// that is not gone.
func (d *differ) checkRules(engine expression.Engine) error {
	for key, r := range d.rules {
		shape, ok := d.targets[key]
		if !ok {
			return fmt.Errorf("%w: the design has no field %q", approval.ErrFormMigrationInvalid, key)
		}

		if r.Expr != "" {
			if _, err := engine.Compile(r.Expr); err != nil {
				return fmt.Errorf("%w: expression of %q: %w", approval.ErrFormMigrationInvalid, key, err)
			}
		}

		if r.Default != nil {
			if _, fits := fit(shape, r.Default); !fits {
				return fmt.Errorf("%w: default of %q does not fit its column", approval.ErrFormMigrationInvalid, key)
			}
		}
	}

	for _, key := range d.dropped {
		if _, ok := d.gone[key]; !ok {
			return fmt.Errorf("%w: %q names no removed field to drop", approval.ErrFormMigrationInvalid, key)
		}
	}

	return nil
}
