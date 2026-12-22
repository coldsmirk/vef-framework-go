package storage

import (
	"context"
	"fmt"
	"strings"

	"github.com/coldsmirk/vef-framework-go/approval"
	"github.com/coldsmirk/vef-framework-go/expression"
	"github.com/coldsmirk/vef-framework-go/orm"
)

// previewBatchSize is how many instances a preview reads at a time.
const previewBatchSize = 500

// ChangeKind classifies one difference a design makes to the projected
// structure.
type ChangeKind string

const (
	ChangeAdded   ChangeKind = "added"
	ChangeRemoved ChangeKind = "removed"
	ChangeRenamed ChangeKind = "renamed"
	ChangeRetyped ChangeKind = "retyped"
)

// Change is one difference between the published version's fields and a new
// design's. Key names the field, or "<table>.<column>" for a detail-table
// column; a relabeled field is no change.
type Change struct {
	Key  string     `json:"key"`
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
}

// Preview is what saving a table-storage design would do: the structural
// changes against the published version, and the existing values the given
// rules fail to convert.
type Preview struct {
	Report

	BaseVersionID string   `json:"baseVersionId,omitempty"`
	Changes       []Change `json:"changes"`
}

// migrationPlan is a design checked against the published version.
type migrationPlan struct {
	base    *approval.FlowVersion
	changes []Change
	step    *step
	// missing lists the keys whose required rule is absent.
	missing []string
}

// ValidateMigration checks a table-storage design's conversion rules against
// the published version — every rule well formed, every incompatible type
// change covered — and returns what the new version records.
func (p *Projector) ValidateMigration(
	ctx context.Context,
	db orm.DB,
	flowID string,
	fields []approval.FormFieldDefinition,
	rules []approval.FieldMigration,
) (*approval.FormMigration, error) {
	plan, err := p.planMigration(ctx, db, flowID, fields, rules)
	if err != nil {
		return nil, err
	}

	if len(plan.missing) > 0 {
		return nil, fmt.Errorf("%w: %s", approval.ErrFormMigrationRuleRequired, strings.Join(plan.missing, ", "))
	}

	migration := &approval.FormMigration{Fields: rules}
	if plan.base != nil {
		migration.BaseVersionID = plan.base.ID
	}

	return migration, nil
}

// Preview reports what saving a design would do, converting every existing
// instance with the given rules without writing anything.
func (p *Projector) Preview(
	ctx context.Context,
	flowID string,
	fields []approval.FormFieldDefinition,
	rules []approval.FieldMigration,
) (*Preview, error) {
	plan, err := p.planMigration(ctx, p.db, flowID, fields, rules)
	if err != nil {
		return nil, err
	}

	preview := &Preview{Changes: plan.changes, Failures: []ConversionFailure{}}
	if plan.base == nil {
		return preview, nil
	}

	preview.BaseVersionID = plan.base.ID

	c, err := p.buildChain(ctx, p.db, plan.base)
	if err != nil {
		return nil, err
	}

	failures := newTally()
	ignore := func(string, any) {}
	cursor := ""

	for {
		var instances []approval.Instance
		if err := p.db.NewSelect().
			Model(&instances).
			Select("id", "instance_no", "flow_version_id", "form_data").
			Where(func(cb orm.ConditionBuilder) {
				cb.Equals("flow_id", flowID)

				if cursor != "" {
					cb.GreaterThan("id", cursor)
				}
			}).
			OrderBy("id").
			Limit(previewBatchSize).
			Scan(ctx); err != nil {
			return nil, fmt.Errorf("load instances to preview: %w", err)
		}

		if len(instances) == 0 {
			break
		}

		for _, instance := range instances {
			if data, ok := c.project(ctx, instance.FlowVersionID, instance.FormData, ignore); ok {
				plan.step.apply(ctx, data, failures.recorder(instance.InstanceNo))
			}
		}

		preview.InstanceCount += len(instances)
		cursor = instances[len(instances)-1].ID
	}

	preview.Failures = failures.list()

	return preview, nil
}

// planMigration plans a design against the flow's published version.
func (p *Projector) planMigration(
	ctx context.Context,
	db orm.DB,
	flowID string,
	fields []approval.FormFieldDefinition,
	rules []approval.FieldMigration,
) (*migrationPlan, error) {
	base, err := loadPublishedVersion(ctx, db, flowID)
	if err != nil {
		return nil, err
	}

	return planDesign(p.engine, base, fields, rules)
}

// planDesign diffs a design's fields against the base version's — nil when
// none is published — and checks the rules: one per key, each naming a
// target the design has and a source of the same shape in the base version,
// with an expression that compiles and a default the target column holds. A
// detail-table field takes only a source.
func planDesign(
	engine expression.Engine,
	base *approval.FlowVersion,
	fields []approval.FormFieldDefinition,
	rules []approval.FieldMigration,
) (*migrationPlan, error) {
	byKey := make(map[string]approval.FieldMigration, len(rules))
	for _, r := range rules {
		if _, dup := byKey[r.Key]; dup || r.Key == "" {
			return nil, fmt.Errorf("%w: duplicate or empty key %q", approval.ErrFormMigrationInvalid, r.Key)
		}

		byKey[r.Key] = r
	}

	// An unchanged design reports an empty list: the preview endpoint sends
	// the changes as they are, and a nil slice would reach clients as null.
	d := differ{rules: byKey, targets: map[string]ColumnShape{}, consumed: map[string]struct{}{}, changes: []Change{}}
	if base != nil {
		d.base = indexFields(base.FormFields)
	}

	for _, field := range fields {
		if err := d.field(field); err != nil {
			return nil, err
		}
	}

	if base != nil {
		for _, field := range base.FormFields {
			if _, ok := d.consumed[field.Key]; !ok {
				d.changes = append(d.changes, Change{Key: field.Key, Kind: ChangeRemoved})
			}
		}
	}

	if err := d.checkRules(engine); err != nil {
		return nil, err
	}

	s, err := compileStep(engine, fields, &approval.FormMigration{Fields: rules})
	if err != nil {
		return nil, fmt.Errorf("%w: %w", approval.ErrFormMigrationInvalid, err)
	}

	return &migrationPlan{base: base, changes: d.changes, step: s, missing: d.missing}, nil
}

// differ walks a design's fields against the published version's.
type differ struct {
	base     map[string]approval.FormFieldDefinition
	rules    map[string]approval.FieldMigration
	targets  map[string]ColumnShape
	consumed map[string]struct{}
	changes  []Change
	missing  []string
}

func indexFields(fields []approval.FormFieldDefinition) map[string]approval.FormFieldDefinition {
	index := make(map[string]approval.FormFieldDefinition, len(fields))
	for _, field := range fields {
		index[field.Key] = field
	}

	return index
}

func (d *differ) field(field approval.FormFieldDefinition) error {
	r, hasRule := d.rules[field.Key]
	source := field.Key

	if hasRule && r.From != "" {
		source = r.From
	}

	isTable := field.Kind == approval.FieldTable
	src, ok := d.base[source]
	ok = ok && (src.Kind == approval.FieldTable) == isTable

	if hasRule && r.From != "" && !ok {
		return fmt.Errorf("%w: %q reads %q, which the published version has no matching field for",
			approval.ErrFormMigrationInvalid, field.Key, r.From)
	}

	if isTable {
		if hasRule && (r.Expr != "" || r.Default != nil) {
			return fmt.Errorf("%w: detail table %q takes only a source", approval.ErrFormMigrationInvalid, field.Key)
		}

		d.targets[field.Key] = ColumnShape{}

		return d.table(field, src, ok)
	}

	shape := shapeOf(field)
	d.targets[field.Key] = shape

	if !ok {
		d.changes = append(d.changes, Change{Key: field.Key, Kind: ChangeAdded, After: &shape})

		return nil
	}

	d.consumed[source] = struct{}{}
	d.compare(field.Key, source, field.Key, shapeOf(src), shape)

	return nil
}

func (d *differ) table(field, src approval.FormFieldDefinition, hasSource bool) error {
	sourceKeys := map[string]ColumnShape{}

	if hasSource {
		d.consumed[src.Key] = struct{}{}

		for _, k := range rowKeys(src) {
			sourceKeys[k.Key] = k.Shape
		}

		if src.Key != field.Key {
			d.changes = append(d.changes, Change{Key: field.Key, Kind: ChangeRenamed, From: src.Key})
		}
	} else {
		d.changes = append(d.changes, Change{Key: field.Key, Kind: ChangeAdded})
	}

	usedColumns := map[string]struct{}{}

	for _, k := range rowKeys(field) {
		key := field.Key + "." + k.Key
		d.targets[key] = k.Shape

		r, hasRule := d.rules[key]
		source := k.Key

		if hasRule && r.From != "" {
			source = r.From
		}

		before, ok := sourceKeys[source]
		if hasRule && r.From != "" && !ok {
			return fmt.Errorf("%w: %q reads column %q, which the source table does not have",
				approval.ErrFormMigrationInvalid, key, r.From)
		}

		if !hasSource {
			continue
		}

		if !ok {
			after := k.Shape
			d.changes = append(d.changes, Change{Key: key, Kind: ChangeAdded, After: &after})

			continue
		}

		usedColumns[source] = struct{}{}
		d.compare(key, source, k.Key, before, k.Shape)
	}

	for _, k := range rowKeys(src) {
		if _, used := usedColumns[k.Key]; hasSource && !used {
			d.changes = append(d.changes, Change{Key: field.Key + "." + k.Key, Kind: ChangeRemoved})
		}
	}

	return nil
}

// compare records how a target reading a source changed: renamed when it
// reads another key, retyped when only its shape moved, and whether the move
// needs a conversion rule.
func (d *differ) compare(key, source, targetKey string, before, after ColumnShape) {
	required := !after.accepts(before)
	change := Change{Key: key, After: &after, IsRuleRequired: required}

	switch {
	case source != targetKey:
		change.Kind = ChangeRenamed
		change.From = source
	case before != after:
		change.Kind = ChangeRetyped
	default:
		return
	}

	if before != after {
		change.Before = &before
	}

	d.changes = append(d.changes, change)

	if required {
		if r, ok := d.rules[key]; !ok || r.Expr == "" {
			d.missing = append(d.missing, key)
		}
	}
}

// checkRules rejects rules for targets the design lacks, expressions that do
// not compile, and defaults the target column cannot hold.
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

	return nil
}
