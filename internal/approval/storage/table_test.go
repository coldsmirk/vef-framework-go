package storage

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/coldsmirk/vef-framework-go/approval"
	"github.com/coldsmirk/vef-framework-go/config"
	"github.com/coldsmirk/vef-framework-go/internal/testx"
	"github.com/coldsmirk/vef-framework-go/orm"
)

func columnsFixture() []approval.FormTableColumn {
	return []approval.FormTableColumn{
		{ColumnName: "id", SortOrder: 0},
		{ColumnName: "instance_id", SortOrder: 1},
		{ColumnName: "reason", SourceFieldKey: new("reason"), SortOrder: 2},
		{ColumnName: "amount", SourceFieldKey: new("amount"), SortOrder: 3},
		{ColumnName: "tags", SourceFieldKey: new("tags"), SortOrder: 4},
		{ColumnName: "created_at", SortOrder: 5},
	}
}

func TestBuildInsertBindsValuesAndSkipsCreatedAt(t *testing.T) {
	formData := map[string]any{
		"reason": "needs review",
		"amount": 42.5,
		"tags":   []any{"a", "b"},
	}

	sql, args, err := buildInsert("apv_form_demo_v1", "inst-123", columnsFixture(), []map[string]any{formData})
	require.NoError(t, err)

	// created_at is omitted (database default); every other column is present
	// with a single positional placeholder.
	assert.Equal(t,
		"INSERT INTO apv_form_demo_v1 (id, instance_id, reason, amount, tags) VALUES (?, ?, ?, ?, ?)",
		sql,
	)
	require.Len(t, args, 5)

	// id is a generated identifier (non-empty), instance_id is bound verbatim.
	assert.NotEmpty(t, args[0])
	assert.Equal(t, "inst-123", args[1])
	assert.Equal(t, "needs review", args[2])
	assert.Equal(t, 42.5, args[3])
	// Composite values are JSON-encoded to a string for the TEXT column.
	assert.Equal(t, `["a","b"]`, args[4])
}

func TestBuildInsertMissingFieldBindsNil(t *testing.T) {
	// "amount" and "tags" absent from form data -> NULL binds, not skipped
	// columns, so the row shape matches the column metadata.
	sql, args, err := buildInsert("apv_form_demo_v1", "inst-9", columnsFixture(), []map[string]any{{"reason": "x"}})
	require.NoError(t, err)

	assert.Equal(t,
		"INSERT INTO apv_form_demo_v1 (id, instance_id, reason, amount, tags) VALUES (?, ?, ?, ?, ?)",
		sql,
	)
	require.Len(t, args, 5)
	assert.Nil(t, args[3], "missing amount binds NULL")
	assert.Nil(t, args[4], "missing tags binds NULL")
}

func TestBuildInsertEmptyStringNullsNonTextColumns(t *testing.T) {
	cols := []approval.FormTableColumn{
		{ColumnName: "id", SortOrder: 0},
		{ColumnName: "instance_id", SortOrder: 1},
		{ColumnName: "when", ColumnType: "DATE", SourceFieldKey: new("when"), SortOrder: 2},
		{ColumnName: "note", ColumnType: "TEXT", SourceFieldKey: new("note"), SortOrder: 3},
	}

	// Both present but empty: the DATE column nulls out (a real DATE rejects ""),
	// the TEXT column keeps "" as a value distinct from NULL.
	_, args, err := buildInsert("apv_form_demo_v1", "inst-1", cols, []map[string]any{{"when": "", "note": ""}})
	require.NoError(t, err)
	require.Len(t, args, 4)
	assert.Nil(t, args[2], "empty date binds NULL, not empty string")
	assert.Equal(t, "", args[3], "empty text keeps empty string")
}

func TestBuildInsertRejectsUnsafeTableName(t *testing.T) {
	_, _, err := buildInsert("apv_form_demo; DROP TABLE x", "inst-1", columnsFixture(), nil)
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrInvalidGeneratedIdentifier))
}

func TestBuildInsertRejectsUnsafeColumnName(t *testing.T) {
	cols := []approval.FormTableColumn{
		{ColumnName: "id", SortOrder: 0},
		{ColumnName: "instance_id", SortOrder: 1},
		{ColumnName: "bad name; --", SourceFieldKey: new("x"), SortOrder: 2},
	}

	_, _, err := buildInsert("apv_form_demo_v1", "inst-1", cols, []map[string]any{{"x": "y"}})
	require.Error(t, err, "a column smuggled in from metadata must still be validated at render")
	assert.True(t, errors.Is(err, ErrInvalidGeneratedIdentifier))
}

func TestBuildDelete(t *testing.T) {
	sql, err := buildDelete("apv_form_demo_v1")
	require.NoError(t, err)
	assert.Equal(t, "DELETE FROM apv_form_demo_v1 WHERE instance_id = ?", sql)
}

func TestBuildDeleteRejectsUnsafeTableName(t *testing.T) {
	_, err := buildDelete("apv_form_demo; DROP TABLE x")
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrInvalidGeneratedIdentifier))
}

func TestCoerceValue(t *testing.T) {
	cases := []struct {
		name string
		in   any
		want any
	}{
		{"string", "hi", "hi"},
		{"int", 7, 7},
		{"float", 1.5, 1.5},
		{"bool", true, true},
		{"nil", nil, nil},
		{"string slice", []string{"a", "b"}, `["a","b"]`},
		{"any slice", []any{"a", 1.0}, `["a",1]`},
		{"map", map[string]any{"k": "v"}, `{"k":"v"}`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := coerceValue(tc.in)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestCoerceTextColumnValue(t *testing.T) {
	cases := []struct {
		name       string
		value      any
		columnType string
		want       any
	}{
		{"float into VARCHAR is stringified", 1.0, "VARCHAR(255)", "1"},
		{"fractional float into TEXT is stringified", 42.5, "TEXT", "42.5"},
		{"bool into TEXT is stringified", true, "TEXT", "true"},
		{"string into TEXT passes through", "hi", "TEXT", "hi"},
		{"nil passes through", nil, "TEXT", nil},
		{"float into BIGINT passes through", 1.0, "BIGINT", 1.0},
		{"float into untyped column passes through", 1.0, "", 1.0},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, coerceTextColumnValue(tc.value, tc.columnType),
				"text-column coercion must match the fmt.Sprint form the option check validated")
		})
	}
}

func TestBuildInsertStringifiesNumericValueForTextColumn(t *testing.T) {
	// A numeric select option value decodes to float64; bound as-is, Postgres
	// rejects a numeric expression on a TEXT/VARCHAR column (42804).
	columns := []approval.FormTableColumn{
		{ColumnName: "id", SortOrder: 0},
		{ColumnName: "instance_id", SortOrder: 1},
		{ColumnName: "grade", SourceFieldKey: new("grade"), ColumnType: "VARCHAR(64)", SortOrder: 2},
	}

	_, args, err := buildInsert("apv_form_demo_v1", "inst-123", columns, []map[string]any{{"grade": 2.0}})
	require.NoError(t, err, "insert build should succeed for a numeric option value")
	require.Len(t, args, 3, "id, instance_id, and grade should be bound")
	assert.Equal(t, "2", args[2], "numeric option value must bind as its fmt.Sprint text form")
}

func TestBuildInsertExtractsFixedRowHeaderCell(t *testing.T) {
	columns := []approval.FormTableColumn{
		{ColumnName: "id", SortOrder: 0},
		{ColumnName: "instance_id", SortOrder: 1},
		{ColumnName: "row_index", SortOrder: 2},
		{ColumnName: "item_value", SourceFieldKey: new("item.value"), ColumnType: "TEXT", SortOrder: 3},
		{ColumnName: "item_label", SourceFieldKey: new("item.label"), ColumnType: "TEXT", SortOrder: 4},
		{ColumnName: "has_issue", SourceFieldKey: new("has_issue"), ColumnType: "TEXT", SortOrder: 5},
		{ColumnName: "created_at", SortOrder: 6},
	}

	rows := []map[string]any{
		{
			"item":      map[string]any{"value": "c1", "label": "虚构手术收费（8分）"},
			"has_issue": "yes",
		},
		{
			"item":      map[string]any{"value": float64(2), "label": ""},
			"has_issue": "no",
		},
	}

	sql, args, err := buildInsert("apv_form_v1__checks", "inst-99", columns, rows)
	require.NoError(t, err, "fixed-row child insert should build cleanly")
	assert.Equal(t,
		"INSERT INTO apv_form_v1__checks (id, instance_id, row_index, item_value, item_label, has_issue) VALUES (?, ?, ?, ?, ?, ?), (?, ?, ?, ?, ?, ?)",
		sql,
	)
	require.Len(t, args, 12, "two rows of six columns each")

	// Row 0
	assert.Equal(t, "inst-99", args[1])
	assert.Equal(t, 0, args[2])
	assert.Equal(t, "c1", args[3])
	assert.Equal(t, "虚构手术收费（8分）", args[4])
	assert.Equal(t, "yes", args[5])

	// Row 1 — numeric item value stringifies for TEXT; empty string label stays ""
	assert.Equal(t, "inst-99", args[7], "row 1 instance id should bind")
	assert.Equal(t, 1, args[8], "row 1 index should bind")
	assert.Equal(t, "2", args[9], "row 1 numeric item value should stringify")
	assert.Equal(t, "", args[10], "row 1 empty item label should stay empty string")
	assert.Equal(t, "no", args[11], "row 1 has_issue should bind")
}

func TestBuildInsertExtractsGroupedFixedRowCells(t *testing.T) {
	columns := []approval.FormTableColumn{
		{ColumnName: "id", SortOrder: 0},
		{ColumnName: "instance_id", SortOrder: 1},
		{ColumnName: "row_index", SortOrder: 2},
		{ColumnName: "group_value", SourceFieldKey: new("group.value"), ColumnType: "TEXT", SortOrder: 3},
		{ColumnName: "group_label", SourceFieldKey: new("group.label"), ColumnType: "TEXT", SortOrder: 4},
		{ColumnName: "item_value", SourceFieldKey: new("item.value"), ColumnType: "TEXT", SortOrder: 5},
		{ColumnName: "item_label", SourceFieldKey: new("item.label"), ColumnType: "TEXT", SortOrder: 6},
		{ColumnName: "has_issue", SourceFieldKey: new("has_issue"), ColumnType: "TEXT", SortOrder: 7},
		{ColumnName: "created_at", SortOrder: 8},
	}

	rows := []map[string]any{
		{
			"group":     map[string]any{"value": "qual", "label": "资质核查"},
			"item":      map[string]any{"value": "c1", "label": "执业许可证"},
			"has_issue": "no",
		},
		{
			"group":     map[string]any{"value": "fee", "label": "收费核查"},
			"item":      map[string]any{"value": float64(2), "label": "手术收费"},
			"has_issue": "yes",
		},
	}

	sql, args, err := buildInsert("apv_form_v1__checks", "inst-42", columns, rows)
	require.NoError(t, err, "grouped fixed-row child insert should build cleanly")
	assert.Equal(t,
		"INSERT INTO apv_form_v1__checks (id, instance_id, row_index, group_value, group_label, item_value, item_label, has_issue) VALUES (?, ?, ?, ?, ?, ?, ?, ?), (?, ?, ?, ?, ?, ?, ?, ?)",
		sql,
		"insert SQL should list group columns before item columns",
	)
	require.Len(t, args, 16, "two rows of eight columns each")

	assert.Equal(t, "qual", args[3], "row 0 group value should bind")
	assert.Equal(t, "资质核查", args[4], "row 0 group label should bind")
	assert.Equal(t, "c1", args[5], "row 0 item value should bind")
	assert.Equal(t, "执业许可证", args[6], "row 0 item label should bind")
	assert.Equal(t, "no", args[7], "row 0 has_issue should bind")

	assert.Equal(t, "fee", args[11], "row 1 group value should bind")
	assert.Equal(t, "收费核查", args[12], "row 1 group label should bind")
	assert.Equal(t, "2", args[13], "row 1 numeric item value should stringify")
	assert.Equal(t, "手术收费", args[14], "row 1 item label should bind")
	assert.Equal(t, "yes", args[15], "row 1 has_issue should bind")
}

func TestTableStorageGroupedFixedRowsRoundTrip(t *testing.T) {
	ctx := t.Context()
	db := testx.NewTestDB(t)

	_, err := db.NewCreateTable().Model((*approval.FormTable)(nil)).Exec(ctx)
	require.NoError(t, err, "create apv_form_table metadata table")
	_, err = db.NewCreateTable().Model((*approval.FormTableColumn)(nil)).Exec(ctx)
	require.NoError(t, err, "create apv_form_table_column metadata table")

	flow := &approval.Flow{Code: "self_check"}
	version := &approval.FlowVersion{
		ID:          "d95k65k5cmcbd4737ag0",
		FlowID:      "flow-1",
		StorageMode: approval.StorageTable,
		FormFields: []approval.FormFieldDefinition{
			{Key: "dept", Kind: approval.FieldInput, ColumnType: approval.ColumnText, IsRequired: true},
			{
				Key: "checks", Kind: approval.FieldTable, IsRequired: true,
				FixedRows: &approval.TableFixedRows{
					ItemKey:   "checkItem",
					ItemTitle: "检查项",
					Grouped: &approval.FixedRowGrouping{
						Key: "checkGroup",
						Groups: []approval.FixedRowGroup{
							{
								Value: "qual",
								Label: "资质核查",
								Items: []approval.FieldOption{{Value: "c1", Label: "执业许可证"}},
							},
							{
								Value: "fee",
								Label: "收费核查",
								Items: []approval.FieldOption{
									{Value: "c1", Label: "同编码跨组项"},
									{Value: 2, Label: "数值编码项"},
								},
							},
						},
					},
				},
				Columns: []approval.FormFieldDefinition{
					{Key: "hasIssue", Kind: approval.FieldSelect, ColumnType: approval.ColumnText, IsRequired: true},
					{Key: "owner", Kind: approval.FieldInput, ColumnType: approval.ColumnText},
				},
			},
		},
	}

	store := NewTableStorage(config.SQLite)
	require.NoError(t, store.ProvisionTable(ctx, db, flow, version), "provision physical tables for grouped fixed-row form")
	require.NoError(t, store.RecordMetadata(ctx, db, flow, version), "record metadata for grouped fixed-row form")

	var childTable approval.FormTable
	require.NoError(t, db.NewSelect().
		Model(&childTable).
		Where(func(cb orm.ConditionBuilder) {
			cb.Equals("version_id", version.ID).Equals("source_field_key", "checks")
		}).
		Scan(ctx), "child table metadata must be recorded")

	formData := map[string]any{
		"dept": "外科",
		"checks": []any{
			map[string]any{
				"checkGroup": map[string]any{"value": "qual", "label": "资质核查"},
				"checkItem":  map[string]any{"value": "c1", "label": "执业许可证"},
				"hasIssue":   "no",
				"owner":      "张三",
			},
			map[string]any{
				"checkGroup": map[string]any{"value": "fee", "label": "收费核查"},
				"checkItem":  map[string]any{"value": "c1", "label": "同编码跨组项"},
				"hasIssue":   "yes",
				"owner":      "李四",
			},
			map[string]any{
				"checkGroup": map[string]any{"value": "fee", "label": "收费核查"},
				"checkItem":  map[string]any{"value": float64(2), "label": "数值编码项"},
				"hasIssue":   "no",
				"owner":      "王五",
			},
		},
	}

	require.NoError(t, store.Write(ctx, db, flow, version, "inst-grouped-1", formData),
		"write grouped fixed-row instance projection")

	type projectedChildRow struct {
		RowIndex   int    `bun:"row_index"`
		GroupValue string `bun:"checkgroup_value"`
		GroupLabel string `bun:"checkgroup_label"`
		ItemValue  string `bun:"checkitem_value"`
		ItemLabel  string `bun:"checkitem_label"`
		HasIssue   string `bun:"hasissue"`
		Owner      string `bun:"owner"`
	}

	var got []projectedChildRow
	require.NoError(t, db.NewRaw(
		"SELECT row_index, checkgroup_value, checkgroup_label, checkitem_value, checkitem_label, hasissue, owner FROM "+
			childTable.PhysicalTableName+" WHERE instance_id = ? ORDER BY row_index",
		"inst-grouped-1",
	).Scan(ctx, &got), "query projected grouped rows from physical child table")

	assert.Equal(t, []projectedChildRow{
		{RowIndex: 0, GroupValue: "qual", GroupLabel: "资质核查", ItemValue: "c1", ItemLabel: "执业许可证", HasIssue: "no", Owner: "张三"},
		{RowIndex: 1, GroupValue: "fee", GroupLabel: "收费核查", ItemValue: "c1", ItemLabel: "同编码跨组项", HasIssue: "yes", Owner: "李四"},
		{RowIndex: 2, GroupValue: "fee", GroupLabel: "收费核查", ItemValue: "2", ItemLabel: "数值编码项", HasIssue: "no", Owner: "王五"},
	}, got, "every grouped fixed row must round-trip into its group and item columns")

	// Resubmit rewrite replaces prior rows cleanly.
	updatedData := map[string]any{
		"dept": "内科",
		"checks": []any{
			map[string]any{
				"checkGroup": map[string]any{"value": "qual", "label": "资质核查"},
				"checkItem":  map[string]any{"value": "c1", "label": "执业许可证"},
				"hasIssue":   "yes",
				"owner":      "赵六",
			},
		},
	}
	require.NoError(t, store.Write(ctx, db, flow, version, "inst-grouped-1", updatedData),
		"rewrite grouped fixed-row projection on resubmit")

	got = nil
	require.NoError(t, db.NewRaw(
		"SELECT row_index, checkgroup_value, checkgroup_label, checkitem_value, checkitem_label, hasissue, owner FROM "+
			childTable.PhysicalTableName+" WHERE instance_id = ? ORDER BY row_index",
		"inst-grouped-1",
	).Scan(ctx, &got), "query rewritten grouped rows")

	assert.Equal(t, []projectedChildRow{
		{RowIndex: 0, GroupValue: "qual", GroupLabel: "资质核查", ItemValue: "c1", ItemLabel: "执业许可证", HasIssue: "yes", Owner: "赵六"},
	}, got, "resubmit must replace previous grouped child rows")
}
