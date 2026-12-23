package storage

import (
	"context"
	"fmt"

	"github.com/coldsmirk/vef-framework-go/config"
	"github.com/coldsmirk/vef-framework-go/internal/sqlmigration"
	"github.com/coldsmirk/vef-framework-go/orm"
)

type opKind int

const (
	opCreateTable opKind = iota
	opDropTable
	opAddColumn
	opDropColumn
	opTableComment
	opColumnComment
)

// ddlOp is one structural change to the projection tables. Only four DDL
// verbs are used — create and drop a table, add and drop a column — so a
// renamed or retyped column is dropped and added again and refilled from
// the instances' form data.
type ddlOp struct {
	kind   opKind
	table  tableSpec
	column columnSpec
}

// layoutPlan is what moving the tables from one layout to another takes.
type layoutPlan struct {
	ops []ddlOp
	// recreated reports that an existing column or child table was dropped and
	// added again for other values — another shape or another field — so
	// existing rows must be refilled.
	recreated bool
}

// planLayout plans the DDL turning the current tables into the desired ones.
// A nil current layout means no table exists yet.
func planLayout(current, desired []tableSpec) layoutPlan {
	var plan layoutPlan

	existing := make(map[string]tableSpec, len(current))
	for _, table := range current {
		existing[table.Name] = table
	}

	wanted := make(map[string]struct{}, len(desired))

	for _, table := range desired {
		wanted[table.Name] = struct{}{}

		old, ok := existing[table.Name]
		if ok && old.FieldKey != table.FieldKey {
			// Two detail-table keys may share a physical name; the rows of one
			// are not the other's.
			plan.ops = append(plan.ops, ddlOp{kind: opDropTable, table: old})
			plan.recreated = true
			ok = false
		}

		if !ok {
			plan.ops = append(plan.ops, ddlOp{kind: opCreateTable, table: table})

			continue
		}

		plan.planColumns(old, table)
		plan.ops = append(plan.ops, ddlOp{kind: opTableComment, table: table})
	}

	for _, table := range current {
		if _, ok := wanted[table.Name]; !ok {
			plan.ops = append(plan.ops, ddlOp{kind: opDropTable, table: table})
		}
	}

	return plan
}

func (p *layoutPlan) planColumns(old, table tableSpec) {
	for _, column := range old.Columns {
		if column.Role != roleData {
			continue
		}

		next, ok := table.column(column.Name)
		if !ok || !column.continues(next) {
			p.ops = append(p.ops, ddlOp{kind: opDropColumn, table: table, column: column})
			p.recreated = p.recreated || ok
		}
	}

	for _, column := range table.Columns {
		if column.Role != roleData {
			continue
		}

		prev, ok := old.column(column.Name)

		switch {
		case !ok || !prev.continues(column):
			p.ops = append(p.ops, ddlOp{kind: opAddColumn, table: table, column: column})
		case prev.Label != column.Label:
			p.ops = append(p.ops, ddlOp{kind: opColumnComment, table: table, column: column})
		}
	}
}

// execute applies the plan. Each step checks the catalog first, so a plan
// interrupted part way — MySQL commits every DDL statement on its own — is
// resumed by running it again.
func (p layoutPlan) execute(ctx context.Context, db orm.DB, kind config.DBKind) error {
	for _, op := range p.ops {
		statements, err := op.statements(ctx, db, kind)
		if err != nil {
			return err
		}

		for _, statement := range statements {
			if _, err := db.NewRaw(statement).Exec(ctx); err != nil {
				return fmt.Errorf("alter projection table %q: %w", op.table.Name, err)
			}
		}
	}

	return nil
}

func (op ddlOp) statements(ctx context.Context, db orm.DB, kind config.DBKind) ([]string, error) {
	switch op.kind {
	case opCreateTable:
		exists, err := sqlmigration.TableExists(ctx, db, kind, op.table.Name)
		if err != nil || exists {
			return nil, err
		}

		return createTableStatements(kind, op.table), nil

	case opDropTable:
		return []string{dropTableStatement(op.table.Name)}, nil

	case opAddColumn, opDropColumn:
		columns, err := sqlmigration.LoadTableColumns(ctx, db, kind, op.table.Name)
		if err != nil {
			return nil, err
		}

		_, exists := columns[op.column.Name]

		if op.kind == opAddColumn && !exists {
			return addColumnStatements(kind, op.table, op.column), nil
		}

		if op.kind == opDropColumn && exists {
			return []string{dropColumnStatement(op.table.Name, op.column.Name)}, nil
		}

		return nil, nil

	case opTableComment:
		if stmt, ok := tableCommentStatement(kind, op.table); ok {
			return []string{stmt}, nil
		}

		return nil, nil

	default:
		if stmt, ok := columnCommentStatement(kind, op.table, op.column); ok {
			return []string{stmt}, nil
		}

		return nil, nil
	}
}
