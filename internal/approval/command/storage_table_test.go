package command_test

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/stretchr/testify/suite"

	"github.com/coldsmirk/vef-framework-go/approval"
	"github.com/coldsmirk/vef-framework-go/config"
	"github.com/coldsmirk/vef-framework-go/i18n"
	"github.com/coldsmirk/vef-framework-go/internal/approval/binding"
	"github.com/coldsmirk/vef-framework-go/internal/approval/command"
	"github.com/coldsmirk/vef-framework-go/internal/approval/formeditor"
	"github.com/coldsmirk/vef-framework-go/internal/approval/service"
	"github.com/coldsmirk/vef-framework-go/internal/approval/storage"
	"github.com/coldsmirk/vef-framework-go/internal/eventtest"
	"github.com/coldsmirk/vef-framework-go/internal/expression/exprlang"
	ischema "github.com/coldsmirk/vef-framework-go/internal/schema"
	"github.com/coldsmirk/vef-framework-go/internal/sqlmigration"
	"github.com/coldsmirk/vef-framework-go/internal/testx"
	"github.com/coldsmirk/vef-framework-go/lock"
	"github.com/coldsmirk/vef-framework-go/orm"
	"github.com/coldsmirk/vef-framework-go/timex"
)

func init() {
	registry.Add(func(env *testx.DBEnv) suite.TestingSuite {
		// env.DS is dereferenced lazily in SetupSuite — the registry calls this
		// factory once with a zero DBEnv (nil DS) purely to read the type name.
		return &StorageTableTestSuite{env: env, ctx: env.Ctx, db: env.DB}
	})
}

// StorageTableTestSuite exercises table storage end to end on every dialect:
// turning it on and off for a flow, and the flow's single set of projection
// tables, aligned in place as versions are published, with conversion rules
// carrying existing data across.
type StorageTableTestSuite struct {
	suite.Suite

	env       *testx.DBEnv
	ctx       context.Context
	db        orm.DB
	kind      config.DBKind
	projector *storage.Projector
	numbers   *MockInstanceNoGenerator
}

func (s *StorageTableTestSuite) SetupSuite() {
	s.kind = s.env.DS.Kind
	s.projector = storage.NewProjector(s.db, s.kind, exprlang.New(), lock.NewMemoryLocker())
	s.numbers = new(MockInstanceNoGenerator)
}

func (s *StorageTableTestSuite) TearDownTest() {
	s.dropProjectionTables()
	cleanAllApprovalData(s.ctx, s.db)
}

// dropProjectionTables drops the tables of every flow's storage: the child
// table of a detail field any version had may still stand.
func (s *StorageTableTestSuite) dropProjectionTables() {
	var storages []approval.FormStorage
	s.Require().NoError(s.db.NewSelect().Model(&storages).
		Where(func(cb orm.ConditionBuilder) { cb.IsNotNull("version_id") }).
		Scan(s.ctx), "Should load form storages")

	for _, st := range storages {
		var versions []approval.FlowVersion
		s.Require().NoError(s.db.NewSelect().Model(&versions).
			Where(func(cb orm.ConditionBuilder) { cb.Equals("flow_id", st.FlowID) }).
			Scan(s.ctx), "Should load the flow's versions")

		names := []string{storage.MainTableName(st.TableName)}

		for _, version := range versions {
			for _, field := range version.FormFields {
				if field.Kind == approval.FieldTable {
					names = append(names, storage.MainTableName(st.TableName)+"__"+field.Key)
				}
			}
		}

		for _, name := range names {
			_, err := s.db.NewRaw("DROP TABLE IF EXISTS " + name).Exec(s.ctx)
			s.Require().NoError(err, "Should drop %s", name)
		}
	}
}

// createFlow creates a form flow through the create command, with table
// storage on when a table name is given.
func (s *StorageTableTestSuite) createFlow(code, tableName string) (*approval.Flow, error) {
	category := &approval.FlowCategory{TenantID: "default", Code: code + "-cat", Name: code}
	_, err := s.db.NewInsert().Model(category).Exec(s.ctx)
	s.Require().NoError(err, "Should insert category")

	create := command.NewCreateFlowHandler(s.db, mustInitiatorComposite(nil), testRegistry(StubBusinessHandler{}), s.projector)

	return create.Handle(s.ctx, command.CreateFlowCmd{
		TenantID:               "default",
		Code:                   code,
		Name:                   code + " Flow",
		CategoryID:             category.ID,
		IsAllInitiationAllowed: true,
		InstanceTitleTemplate:  code + " {{.instanceNo}}",
		FormTableName:          tableName,
	})
}

func (s *StorageTableTestSuite) mustCreateFlow(code, tableName string) *approval.Flow {
	flow, err := s.createFlow(code, tableName)
	s.Require().NoError(err, "Should create flow %s", code)

	return flow
}

func (s *StorageTableTestSuite) deploy(
	flowID string,
	schema json.RawMessage,
	rules ...approval.FieldMigration,
) (*approval.FlowVersion, error) {
	return s.deployWith(flowID, schema, storage.MigrationRules{Fields: rules})
}

func (s *StorageTableTestSuite) deployWith(
	flowID string,
	schema json.RawMessage,
	rules storage.MigrationRules,
) (*approval.FlowVersion, error) {
	deploy := command.NewDeployFlowHandler(s.db, service.NewFlowDefinitionService(), formeditor.NewParser(), nil, s.projector, newTestBindingValidator())

	return deploy.Handle(s.ctx, command.DeployFlowCmd{
		FlowID:         flowID,
		FlowDefinition: simpleFlowDef(),
		FormSchema:     schema,
		FormMigration:  rules,
	})
}

// publish publishes a version the way the flow resource does: alignment
// under the flow's storage lock, then the publish command.
func (s *StorageTableTestSuite) publish(versionID string) error {
	handler := wrapWithBusAndDB(s.db, eventtest.NewFakeBus(), command.NewPublishVersionHandler(s.db, nil))

	return s.projector.Publish(s.ctx, versionID, func(ctx context.Context) error {
		_, err := handler.Handle(ctx, command.PublishVersionCmd{VersionID: versionID, OperatorID: "admin"})

		return err
	})
}

// release deploys and publishes a version.
func (s *StorageTableTestSuite) release(flowID string, schema json.RawMessage, rules ...approval.FieldMigration) string {
	version, err := s.deploy(flowID, schema, rules...)
	s.Require().NoError(err, "Should deploy")
	s.Require().NoError(s.publish(version.ID), "Should publish")

	return version.ID
}

func (s *StorageTableTestSuite) start(code string, formData map[string]any) *approval.Instance {
	start := wrapWithBusAndDB(s.db, eventtest.NewFakeBus(),
		command.NewStartInstanceHandler(
			s.db, buildTestEngine(s.db), s.numbers, service.NewValidationService(nil),
			nil, binding.NewProjector(binding.NewIdentityResolver(), binding.NewWriter(), nil), s.projector,
		))

	instance, err := start.Handle(s.ctx, command.StartInstanceCmd{
		FlowCode:  code,
		Applicant: approval.UserInfo{ID: "user-1", Name: "User One"},
		FormData:  formData,
		Caller:    approval.SystemCaller,
	})
	s.Require().NoError(err, "Should start instance")

	return instance
}

// tamper rewrites an instance's form data without projecting it, so a test
// can tell whether a later step reprojected the instance.
func (s *StorageTableTestSuite) tamper(instance *approval.Instance, formData map[string]any) {
	instance.FormData = formData
	_, err := s.db.NewUpdate().Model(instance).Select("form_data").WherePK().Exec(s.ctx)
	s.Require().NoError(err, "Should rewrite form data")
}

func (s *StorageTableTestSuite) formStorage(flowID string) *approval.FormStorage {
	st, err := storage.LoadStorage(s.ctx, s.db, flowID)
	s.Require().NoError(err, "Should load form storage")

	return st
}

func (s *StorageTableTestSuite) exists(table string) bool {
	exists, err := sqlmigration.TableExists(s.ctx, s.db, s.kind, table)
	s.Require().NoError(err, "Should check %s", table)

	return exists
}

func (s *StorageTableTestSuite) columns(table string) []string {
	columns, err := sqlmigration.LoadTableColumns(s.ctx, s.db, s.kind, table)
	s.Require().NoError(err, "Should load columns of %s", table)

	names := make([]string, 0, len(columns))
	for name := range columns {
		names = append(names, name)
	}

	slices.Sort(names)

	return names
}

// comments reads a table's comment and its columns' comments back from the
// catalog.
func (s *StorageTableTestSuite) comments(table string) (string, map[string]string) {
	inspector, err := ischema.NewService(s.env.RawDB, &config.DataSourcesConfig{
		Map: map[string]config.DataSourceConfig{"primary": *s.env.DS},
	})
	s.Require().NoError(err, "Should open the schema service")

	inspected, err := inspector.GetTableSchema(s.ctx, table)
	s.Require().NoError(err, "Should inspect %s", table)

	columns := make(map[string]string, len(inspected.Columns))
	for _, column := range inspected.Columns {
		columns[column.Name] = column.Comment
	}

	return inspected.Comment, columns
}

// text reads one text column of an instance's main-table row.
func (s *StorageTableTestSuite) text(table, column, instanceID string) *string {
	var value *string
	s.Require().NoError(s.db.NewRaw("SELECT "+column+" FROM "+table+" WHERE instance_id = ?", instanceID).Scan(s.ctx, &value),
		"Should read %s.%s", table, column)

	return value
}

func (s *StorageTableTestSuite) count(table, instanceID string) int {
	var n int
	s.Require().NoError(s.db.NewRaw("SELECT COUNT(*) FROM "+table+" WHERE instance_id = ?", instanceID).Scan(s.ctx, &n),
		"Should count rows of %s", table)

	return n
}

func (s *StorageTableTestSuite) fields(schema json.RawMessage) []approval.FormFieldDefinition {
	fields, err := service.DeriveFormFields(s.ctx, formeditor.NewParser(), schema)
	s.Require().NoError(err, "Should derive form fields")

	return fields
}

// reasonSchema is the two-field form most tests deploy.
func (s *StorageTableTestSuite) reasonSchema() json.RawMessage {
	return formEditorSchemaJSON(s.T(),
		formEditorWidget{Type: "textarea", Key: "reason", Label: "Reason"},
		formEditorWidget{Type: "textfield", Key: "amount", Label: "Amount", ColumnType: "text"},
	)
}

func (s *StorageTableTestSuite) TestCreateFlowRecordsTableName() {
	flow := s.mustCreateFlow("tbl-name", "leave")

	st := s.formStorage(flow.ID)
	s.Require().NotNil(st, "The table name is recorded")
	s.Equal("leave", st.TableName, "The name is stored as given")
	s.Nil(st.VersionID, "No table exists before a version is published")

	s.Run("Invalid", func() {
		_, err := s.createFlow("tbl-name-invalid", "Leave__Request")
		s.ErrorIs(err, approval.ErrFormTableNameInvalid, "A malformed name is refused")
	})

	s.Run("TakenByAnotherFlow", func() {
		_, err := s.createFlow("tbl-name-taken", "leave")
		s.ErrorIs(err, approval.ErrFormTableNameTaken, "Two flows cannot share a table name")
	})

	s.Run("TakenByExistingTable", func() {
		_, err := s.createFlow("tbl-name-snapshot", "snapshot")
		s.ErrorIs(err, approval.ErrFormTableNameTaken, "A name whose table already exists (apv_form_snapshot) is refused")
	})

	s.Run("Optional", func() {
		flow := s.mustCreateFlow("tbl-name-none", "")
		s.Nil(s.formStorage(flow.ID), "A flow without a table name has no table storage")
	})
}

func (s *StorageTableTestSuite) TestFirstPublishCreatesTables() {
	schema := formEditorSchemaJSON(s.T(),
		formEditorWidget{Type: "textarea", Key: "reason", Label: "Reason"},
		formEditorWidget{Type: "subform", Key: "items", Label: "Items", Columns: []formEditorWidget{
			{Type: "textfield", Key: "name", Label: "Name", ColumnType: "text"},
		}},
	)
	flow := s.mustCreateFlow("tbl-first", "first")
	versionID := s.release(flow.ID, schema)

	st := s.formStorage(flow.ID)
	s.Require().NotNil(st.VersionID, "The tables mirror the published version")
	s.Equal(versionID, *st.VersionID, "The storage records the mirrored version")
	s.False(st.IsStale, "A finished publish leaves nothing to reproject")

	s.Equal([]string{"flow_version_id", "id", "instance_id", "projected_at", "reason"}, s.columns("apv_form_first"),
		"The main table holds the built-in columns and one per scalar field")
	s.Equal([]string{"id", "instance_id", "name", "projected_at", "row_index"}, s.columns("apv_form_first__items"),
		"The child table holds one column per detail column")

	instance := s.start("tbl-first", map[string]any{
		"reason": "trip",
		"items":  []any{map[string]any{"name": "hotel"}, map[string]any{"name": "taxi"}},
	})

	s.Equal(new("trip"), s.text("apv_form_first", "reason", instance.ID), "Starting projects the main row")
	s.Equal(new(versionID), s.text("apv_form_first", "flow_version_id", instance.ID), "The row records the instance's version")
	s.Equal(2, s.count("apv_form_first__items", instance.ID), "Each detail line projects a child row")
}

// TestBooleanFieldsProjectAsBooleanColumns pins that a switch and a checkbox —
// at the top level and as detail columns — land in boolean columns, with an
// untouched one stored as false rather than NULL.
func (s *StorageTableTestSuite) TestBooleanFieldsProjectAsBooleanColumns() {
	schema := formEditorSchemaJSON(s.T(),
		formEditorWidget{Type: "switch", Key: "urgent", Label: "Urgent"},
		formEditorWidget{Type: "checkbox", Key: "consent", Label: "Consent"},
		formEditorWidget{Type: "subform", Key: "checks", Label: "Checks", Columns: []formEditorWidget{
			{Type: "textfield", Key: "item", Label: "Item", ColumnType: "text"},
			{Type: "switch", Key: "passed", Label: "Passed"},
		}},
	)
	flow := s.mustCreateFlow("tbl-bool", "bool")
	s.release(flow.ID, schema)

	instance := s.start("tbl-bool", map[string]any{
		"urgent": true,
		"checks": []any{map[string]any{"item": "a", "passed": true}, map[string]any{"item": "b"}},
	})

	var urgent, consent *bool
	s.Require().NoError(s.db.NewRaw("SELECT urgent, consent FROM apv_form_bool WHERE instance_id = ?", instance.ID).
		Scan(s.ctx, &urgent, &consent), "Should read the boolean columns")
	s.Equal(new(true), urgent, "A checked switch projects as true")
	s.Equal(new(false), consent, "An untouched checkbox projects as false, not NULL")

	var passed []bool
	s.Require().NoError(s.db.NewRaw("SELECT passed FROM apv_form_bool__checks WHERE instance_id = ? ORDER BY row_index", instance.ID).
		Scan(s.ctx, &passed), "Should read the boolean detail column")
	s.Equal([]bool{true, false}, passed, "Detail rows project their boolean cells, untouched ones as false")
}

func (s *StorageTableTestSuite) TestTablesCarryComments() {
	if s.kind == config.SQLite {
		s.T().Skip("SQLite keeps no table or column comments")
	}

	schema := formEditorSchemaJSON(s.T(),
		formEditorWidget{Type: "textarea", Key: "reason", Label: "Reason"},
		formEditorWidget{Type: "subform", Key: "items", Label: "Items", Columns: []formEditorWidget{
			{Type: "textfield", Key: "name", Label: "Name", ColumnType: "text"},
		}},
	)
	flow := s.mustCreateFlow("tbl-comment", "commented")
	s.release(flow.ID, schema)

	table, columns := s.comments("apv_form_commented")
	s.Equal(flow.Name, table, "The main table is commented with the flow name")
	s.Equal(map[string]string{
		"id":              i18n.T("approval_form_table_column_id"),
		"instance_id":     i18n.T("approval_form_table_column_instance_id"),
		"flow_version_id": i18n.T("approval_form_table_column_flow_version_id"),
		"reason":          "Reason",
		"projected_at":    i18n.T("approval_form_table_column_projected_at"),
	}, columns, "Every main-table column carries a comment: built-in ones in the configured language, data ones their field's label")

	table, columns = s.comments("apv_form_commented__items")
	s.Equal(flow.Name+" - Items", table, "A child table is commented with the flow and its field")
	s.Equal(i18n.T("approval_form_table_column_row_index"), columns["row_index"], "The row index is commented")
	s.Equal("Name", columns["name"], "A detail column carries its label")

	s.release(flow.ID, formEditorSchemaJSON(s.T(),
		formEditorWidget{Type: "textarea", Key: "reason", Label: "Cause"},
		formEditorWidget{Type: "subform", Key: "items", Label: "Items", Columns: []formEditorWidget{
			{Type: "textfield", Key: "name", Label: "Name", ColumnType: "text"},
		}},
	))

	_, columns = s.comments("apv_form_commented")
	s.Equal("Cause", columns["reason"], "Relabeling a field updates its column comment in place")
}

func (s *StorageTableTestSuite) TestAddFieldAltersInPlace() {
	flow := s.mustCreateFlow("tbl-add", "add")
	s.release(flow.ID, s.reasonSchema())

	instance := s.start("tbl-add", map[string]any{"reason": "before", "amount": "1"})
	s.tamper(instance, map[string]any{"reason": "unprojected", "amount": "1"})

	s.release(flow.ID, formEditorSchemaJSON(s.T(),
		formEditorWidget{Type: "textarea", Key: "reason", Label: "Reason"},
		formEditorWidget{Type: "textfield", Key: "amount", Label: "Amount", ColumnType: "text"},
		formEditorWidget{Type: "textarea", Key: "note", Label: "Note"},
	))

	s.Contains(s.columns("apv_form_add"), "note", "The new field adds its column to the same table")
	s.Equal(new("before"), s.text("apv_form_add", "reason", instance.ID), "Adding a field reprojects nothing")
	s.Nil(s.text("apv_form_add", "note", instance.ID), "Existing rows hold NULL in the new column")
}

// expenseSchema is reasonSchema with a detail table of names and sizes.
func (s *StorageTableTestSuite) expenseSchema() json.RawMessage {
	return formEditorSchemaJSON(s.T(),
		formEditorWidget{Type: "textarea", Key: "reason", Label: "Reason"},
		formEditorWidget{Type: "textfield", Key: "amount", Label: "Amount", ColumnType: "text"},
		formEditorWidget{Type: "subform", Key: "items", Label: "Items", Columns: []formEditorWidget{
			{Type: "textfield", Key: "name", Label: "Name", ColumnType: "text"},
			{Type: "textfield", Key: "size", Label: "Size", ColumnType: "text"},
		}},
	)
}

// reprojectAlone writes one instance's projection the way an approval action
// on it does.
func (s *StorageTableTestSuite) reprojectAlone(instance *approval.Instance) {
	s.Require().NoError(s.db.RunInTx(s.ctx, func(ctx context.Context, tx orm.DB) error {
		return s.projector.SyncInstanceProjection(ctx, tx, instance)
	}), "Should project the instance")
}

func (s *StorageTableTestSuite) TestRemovedFieldKeepsColumn() {
	flow := s.mustCreateFlow("tbl-retire", "retired")
	s.release(flow.ID, s.expenseSchema())

	formData := map[string]any{
		"reason": "before", "amount": "1", "items": []any{map[string]any{"name": "taxi", "size": "L"}},
	}
	instance := s.start("tbl-retire", formData)
	s.tamper(instance, map[string]any{"reason": "unprojected", "amount": "1", "items": formData["items"]})

	onlyName := formEditorSchemaJSON(s.T(),
		formEditorWidget{Type: "textarea", Key: "reason", Label: "Reason"},
		formEditorWidget{Type: "subform", Key: "items", Label: "Items", Columns: []formEditorWidget{
			{Type: "textfield", Key: "name", Label: "Name", ColumnType: "text"},
		}},
	)
	s.release(flow.ID, onlyName)

	s.Equal(new("1"), s.text("apv_form_retired", "amount", instance.ID), "The removed field's column keeps its value")
	s.Equal(new("L"), s.text("apv_form_retired__items", "size", instance.ID), "So does a removed detail column's")
	s.Equal(new("before"), s.text("apv_form_retired", "reason", instance.ID), "Retiring a field reprojects nothing")

	if s.kind != config.SQLite {
		_, columns := s.comments("apv_form_retired")
		s.Equal(i18n.T("approval_form_table_column_retired", map[string]any{"label": "Amount"}), columns["amount"], "The column's comment says so")
	}

	later := s.start("tbl-retire", map[string]any{"reason": "later", "items": []any{map[string]any{"name": "bus"}}})
	s.Nil(s.text("apv_form_retired", "amount", later.ID), "A later instance leaves the column NULL")

	s.tamper(instance, formData)
	s.reprojectAlone(instance)
	s.Equal(new("1"), s.text("apv_form_retired", "amount", instance.ID), "Writing the old instance again keeps its value")
	s.Equal(new("L"), s.text("apv_form_retired__items", "size", instance.ID), "Its detail column's too")

	s.Run("WholeDetailTable", func() {
		s.release(flow.ID, formEditorSchemaJSON(s.T(), formEditorWidget{Type: "textarea", Key: "reason", Label: "Reason"}))

		s.Equal(1, s.count("apv_form_retired__items", instance.ID), "A removed detail table keeps its child table and rows")

		s.reprojectAlone(instance)
		s.Equal(new("L"), s.text("apv_form_retired__items", "size", instance.ID), "Writing the old instance again keeps its rows")
	})

	s.Run("Rebuild", func() {
		_, err := s.projector.Rebuild(s.ctx, flow.ID)
		s.Require().NoError(err, "Should rebuild")

		s.Equal(new("1"), s.text("apv_form_retired", "amount", instance.ID), "A rebuild derives the retired column again, with its value")
		s.Equal(new("L"), s.text("apv_form_retired__items", "size", instance.ID), "And the retired detail table with its rows")
	})

	s.Run("Restored", func() {
		s.release(flow.ID, s.expenseSchema())

		s.Equal(new("1"), s.text("apv_form_retired", "amount", instance.ID), "A field added back continues its column")
		s.Equal(new("L"), s.text("apv_form_retired__items", "size", instance.ID), "So does a detail table")
	})

	s.Run("RestoredInAnotherType", func() {
		s.release(flow.ID, onlyName)

		number := formEditorSchemaJSON(s.T(),
			formEditorWidget{Type: "textarea", Key: "reason", Label: "Reason"},
			formEditorWidget{Type: "number", Key: "amount", Label: "Amount", ColumnType: "integer"},
		)
		_, err := s.deploy(flow.ID, number)
		s.Require().ErrorIs(err, approval.ErrFormMigrationRuleRequired, "The kept values need a conversion")

		s.release(flow.ID, number, approval.FieldMigration{Key: "amount", Expr: "value == nil ? nil : int(value) * 10"})

		var amount int
		s.Require().NoError(s.db.NewRaw("SELECT amount FROM apv_form_retired WHERE instance_id = ?", instance.ID).Scan(s.ctx, &amount),
			"Should read the converted amount")
		s.Equal(10, amount, "The kept value is converted")
	})
}

func (s *StorageTableTestSuite) TestDroppedFieldRemovesColumn() {
	flow := s.mustCreateFlow("tbl-drop", "dropped")
	s.release(flow.ID, s.expenseSchema())

	instance := s.start("tbl-drop", map[string]any{"reason": "before", "amount": "1", "items": []any{map[string]any{"name": "taxi", "size": "L"}}})
	s.tamper(instance, map[string]any{"reason": "unprojected", "amount": "1", "items": []any{map[string]any{"name": "taxi", "size": "L"}}})

	reasonOnly := formEditorSchemaJSON(s.T(), formEditorWidget{Type: "textarea", Key: "reason", Label: "Reason"})
	releaseDropping := func(schema json.RawMessage, keys ...string) {
		version, err := s.deployWith(flow.ID, schema, storage.MigrationRules{Dropped: keys})
		s.Require().NoError(err, "Should deploy dropping %v", keys)
		s.Require().NoError(s.publish(version.ID), "Should publish")
	}

	releaseDropping(reasonOnly, "amount")
	s.NotContains(s.columns("apv_form_dropped"), "amount", "The dropped field's column is gone")
	s.True(s.exists("apv_form_dropped__items"), "The detail table nothing was said about stays")
	s.Equal(new("before"), s.text("apv_form_dropped", "reason", instance.ID), "Dropping a field reprojects nothing")

	releaseDropping(reasonOnly, "items")
	s.False(s.exists("apv_form_dropped__items"), "A detail table retired before can be dropped later")

	s.release(flow.ID, s.reasonSchema())
	_, err := s.projector.Rebuild(s.ctx, flow.ID)
	s.Require().NoError(err, "Should rebuild")
	s.Nil(s.text("apv_form_dropped", "amount", instance.ID), "A field added back after its column was dropped starts empty")
	s.False(s.exists("apv_form_dropped__items"), "A rebuild does not bring a dropped table back")

	s.Run("NeedsTableStorage", func() {
		plain := s.mustCreateFlow("tbl-drop-plain", "")
		s.release(plain.ID, s.reasonSchema())

		_, err := s.deployWith(plain.ID, reasonOnly, storage.MigrationRules{Dropped: []string{"amount"}})
		s.ErrorIs(err, approval.ErrFormMigrationInvalid, "A flow without table storage has no column to drop")
	})
}

// TestTablesOfEarlierRelease covers tables an earlier release built, which
// dropped the columns of removed fields: they are written as they are until
// the next publish or rebuild brings those columns back.
func (s *StorageTableTestSuite) TestTablesOfEarlierRelease() {
	flow := s.mustCreateFlow("tbl-earlier", "earlier")
	s.release(flow.ID, s.expenseSchema())

	instance := s.start("tbl-earlier", map[string]any{"reason": "before", "amount": "1", "items": []any{map[string]any{"name": "taxi", "size": "L"}}})
	reasonOnly := formEditorSchemaJSON(s.T(), formEditorWidget{Type: "textarea", Key: "reason", Label: "Reason"})
	s.release(flow.ID, reasonOnly)

	age := func() {
		for _, statement := range []string{
			"ALTER TABLE apv_form_earlier DROP COLUMN amount",
			"DROP TABLE apv_form_earlier__items",
		} {
			_, err := s.db.NewRaw(statement).Exec(s.ctx)
			s.Require().NoError(err, "Should run %s", statement)
		}

		_, err := s.db.NewUpdate().Model((*approval.FormStorage)(nil)).Set("layout_revision", 1).
			Where(func(cb orm.ConditionBuilder) { cb.Equals("flow_id", flow.ID) }).Exec(s.ctx)
		s.Require().NoError(err, "Should record the earlier revision")
	}

	age()
	s.reprojectAlone(instance)
	s.Equal(new("before"), s.text("apv_form_earlier", "reason", instance.ID), "The tables are written as they stand")

	s.release(flow.ID, reasonOnly)
	s.Equal(new("1"), s.text("apv_form_earlier", "amount", instance.ID), "The next publish restores the column with its values")
	s.Equal(new("L"), s.text("apv_form_earlier__items", "size", instance.ID), "And the detail table with its rows")

	age()

	_, err := s.projector.Rebuild(s.ctx, flow.ID)
	s.Require().NoError(err, "Should rebuild")
	s.Equal(new("1"), s.text("apv_form_earlier", "amount", instance.ID), "A rebuild restores them too")
}

func (s *StorageTableTestSuite) TestRenameCarriesValues() {
	flow := s.mustCreateFlow("tbl-rename", "renamed")
	s.release(flow.ID, s.reasonSchema())

	instance := s.start("tbl-rename", map[string]any{"reason": "trip", "amount": "1"})

	s.release(flow.ID, formEditorSchemaJSON(s.T(),
		formEditorWidget{Type: "textarea", Key: "purpose", Label: "Purpose"},
		formEditorWidget{Type: "textfield", Key: "amount", Label: "Amount", ColumnType: "text"},
	), approval.FieldMigration{Key: "purpose", From: "reason"})

	columns := s.columns("apv_form_renamed")
	s.NotContains(columns, "reason", "The old column is dropped")
	s.Contains(columns, "purpose", "The new column is added")
	s.Equal(new("trip"), s.text("apv_form_renamed", "purpose", instance.ID), "The renamed field carries its values")
	s.Equal(new("1"), s.text("apv_form_renamed", "amount", instance.ID), "Untouched fields keep their values")
}

func (s *StorageTableTestSuite) TestRetypeConvertsExistingAndInFlightData() {
	flow := s.mustCreateFlow("tbl-retype", "retype")
	textVersion := s.release(flow.ID, formEditorSchemaJSON(s.T(),
		formEditorWidget{Type: "textfield", Key: "due", Label: "Due", ColumnType: "text"},
	))

	parsable := s.start("tbl-retype", map[string]any{"due": "2026/06/22"})
	garbage := s.start("tbl-retype", map[string]any{"due": "soon"})

	dateSchema := formEditorSchemaJSON(s.T(), formEditorWidget{Type: "date", Key: "due", Label: "Due"})

	_, err := s.deploy(flow.ID, dateSchema)
	s.ErrorIs(err, approval.ErrFormMigrationRuleRequired, "Text to date needs a conversion rule")

	rule := approval.FieldMigration{Key: "due", Expr: `value == nil || value == "" ? nil : date(value, "2006/01/02")`, Default: "2000-01-01"}

	preview, err := s.projector.Preview(s.ctx, flow.ID, s.fields(dateSchema), storage.MigrationRules{Fields: []approval.FieldMigration{rule}})
	s.Require().NoError(err, "Should preview the conversion")
	s.Equal(textVersion, preview.BaseVersionID, "The preview is against the published version")
	s.Equal(2, preview.InstanceCount, "Every instance is converted")
	s.Require().Len(preview.Failures, 1, "One field fails to convert")
	s.Equal("due", preview.Failures[0].Key, "The failing field is named")
	s.Equal(1, preview.Failures[0].Count, "Only the unparsable value fails")
	s.Equal("soon", preview.Failures[0].Samples[0].Value, "The failing value is sampled")

	s.release(flow.ID, dateSchema, rule)

	s.Equal("2026-06-22", s.date("apv_form_retype", "due", parsable.ID), "A parsable value converts")
	s.Equal("2000-01-01", s.date("apv_form_retype", "due", garbage.ID), "A failing value takes the default")
	s.False(s.formStorage(flow.ID).IsStale, "The reprojection finished")

	// An instance of the old version written after the publish converts the
	// same way the reprojection did.
	parsable.FormData = map[string]any{"due": "2026/07/01"}
	s.Require().NoError(s.projector.SyncInstanceProjection(s.ctx, s.db, parsable), "An old version's write projects")
	s.Equal("2026-07-01", s.date("apv_form_retype", "due", parsable.ID), "An in-flight write converts through the chain")
}

// TestLongestTableName runs a flow with a detail table under the longest name:
// the child table's name is cut to what fits, the same way by the build, the
// writes of an approval action and the drop.
func (s *StorageTableTestSuite) TestLongestTableName() {
	const (
		name  = "technical_application_restart_v2"
		child = "apv_form_" + name + "__participating_staff"
	)

	s.Require().Len(name, 32, "The name should be as long as one can be")

	form := func(keys ...string) json.RawMessage {
		widgets := make([]formEditorWidget, len(keys))
		for i, key := range keys {
			widgets[i] = formEditorWidget{Type: "subform", Key: key, Label: key, Columns: []formEditorWidget{
				{Type: "textfield", Key: "name", Label: "Name", ColumnType: "text"},
			}}
		}

		return formEditorSchemaJSON(s.T(), widgets...)
	}

	flow := s.mustCreateFlow("tbl-longest", name)
	s.release(flow.ID, form("participating_staff_members"))

	instance := s.start("tbl-longest", map[string]any{"participating_staff_members": []any{map[string]any{"name": "Li"}}})
	s.Equal(1, s.count("apv_form_"+name, instance.ID), "The main table holds the instance")
	s.Equal(new("Li"), s.text(child, "name", instance.ID), "The child table, its name cut to 63 characters, holds the row")

	_, err := s.deploy(flow.ID, form("participating_staff_members", "participating_staff_guests"))
	s.ErrorIs(err, approval.ErrInvalidFormDesign, "Two detail tables cannot share the cut name")

	s.Require().NoError(s.projector.Disable(s.ctx, flow.ID), "Should turn table storage off")
	s.False(s.exists(child), "The child table is dropped")
}

// date reads one date column of an instance's main-table row.
func (s *StorageTableTestSuite) date(table, column, instanceID string) string {
	var value timex.Date
	s.Require().NoError(s.db.NewRaw("SELECT "+column+" FROM "+table+" WHERE instance_id = ?", instanceID).Scan(s.ctx, &value),
		"Should read %s.%s", table, column)

	return value.String()
}

func (s *StorageTableTestSuite) TestDetailTableRename() {
	flow := s.mustCreateFlow("tbl-detail", "detail")
	s.release(flow.ID, formEditorSchemaJSON(s.T(),
		formEditorWidget{Type: "subform", Key: "items", Label: "Items", Columns: []formEditorWidget{
			{Type: "textfield", Key: "name", Label: "Name", ColumnType: "text"},
		}},
	))

	instance := s.start("tbl-detail", map[string]any{
		"items": []any{map[string]any{"name": "hotel"}, map[string]any{"name": "taxi"}},
	})

	s.release(flow.ID, formEditorSchemaJSON(s.T(),
		formEditorWidget{Type: "subform", Key: "lines", Label: "Lines", Columns: []formEditorWidget{
			{Type: "textfield", Key: "title", Label: "Title", ColumnType: "text"},
		}},
	), approval.FieldMigration{Key: "lines", From: "items"}, approval.FieldMigration{Key: "lines.title", From: "name"})

	s.False(s.exists("apv_form_detail__items"), "The old child table is dropped")

	var titles []string
	s.Require().NoError(s.db.NewRaw(
		"SELECT title FROM apv_form_detail__lines WHERE instance_id = ? ORDER BY row_index", instance.ID,
	).Scan(s.ctx, &titles), "Should read the renamed child rows")
	s.Equal([]string{"hotel", "taxi"}, titles, "Rows carry over in order with the renamed column")
}

// TestEnable turns table storage on for a flow that already ran: its instances
// of both versions land in the new tables, and the values that do not fit are
// reported beforehand by the preview exactly as by the build.
func (s *StorageTableTestSuite) TestEnable() {
	flow := s.mustCreateFlow("tbl-enable", "")
	s.release(flow.ID, formEditorSchemaJSON(s.T(),
		formEditorWidget{Type: "textfield", Key: "due", Label: "Due", ColumnType: "text"},
	))

	dated := s.start("tbl-enable", map[string]any{"due": "2026-06-22"})
	garbage := s.start("tbl-enable", map[string]any{"due": "soon"})

	versionID := s.release(flow.ID, formEditorSchemaJSON(s.T(),
		formEditorWidget{Type: "date", Key: "due", Label: "Due"},
	))
	current := s.start("tbl-enable", map[string]any{"due": "2026-07-01"})
	broken := s.start("tbl-enable", map[string]any{"due": "2026-07-02"})
	s.tamper(broken, map[string]any{"due": "never"})

	preview, err := s.projector.PreviewEnable(s.ctx, flow.ID)
	s.Require().NoError(err, "Should preview")
	s.Equal(4, preview.InstanceCount, "Every instance would be written")
	s.Require().Len(preview.Failures, 1, "One field holds values that do not fit")
	s.Equal("due", preview.Failures[0].Key, "The field is named")
	s.Equal(2, preview.Failures[0].Count, "A misfit counts whether it needs converting or already has the published structure")
	s.Nil(s.formStorage(flow.ID), "A preview turns nothing on")

	report, err := s.projector.Enable(s.ctx, flow.ID, "enabled")
	s.Require().NoError(err, "Should turn table storage on")
	s.Equal(preview, report, "The build does what the preview said")
	s.Equal(&versionID, s.formStorage(flow.ID).VersionID, "The tables mirror the published version, not a new one")
	s.False(s.formStorage(flow.ID).IsStale, "Nothing is left to project")

	s.Equal("2026-06-22", s.date("apv_form_enabled", "due", dated.ID), "An older version's instance is converted")
	s.Equal("2026-07-01", s.date("apv_form_enabled", "due", current.ID), "The published version's instance is written")
	s.Equal(1, s.count("apv_form_enabled", garbage.ID), "An instance whose value does not fit still has its row")

	next := s.start("tbl-enable", map[string]any{"due": "2026-08-01"})
	s.Equal("2026-08-01", s.date("apv_form_enabled", "due", next.ID), "Instances started afterwards are written too")

	s.Run("Twice", func() {
		_, err := s.projector.Enable(s.ctx, flow.ID, "enabled_again")
		s.ErrorIs(err, approval.ErrFormTableEnabled, "A flow has one set of tables")
	})
}

func (s *StorageTableTestSuite) TestEnableBeforeFirstPublish() {
	flow := s.mustCreateFlow("tbl-enable-draft", "")
	empty := &storage.Report{Failures: []storage.ConversionFailure{}}

	preview, err := s.projector.PreviewEnable(s.ctx, flow.ID)
	s.Require().NoError(err, "Should preview")
	s.Equal(empty, preview, "There is nothing to write yet")

	report, err := s.projector.Enable(s.ctx, flow.ID, "draft_first")
	s.Require().NoError(err, "Should turn table storage on")
	s.Equal(empty, report, "Nothing was written")
	s.Nil(s.formStorage(flow.ID).VersionID, "No table is built without a published structure")

	versionID := s.release(flow.ID, s.reasonSchema())
	s.Equal(&versionID, s.formStorage(flow.ID).VersionID, "The first publish builds the tables")
}

func (s *StorageTableTestSuite) TestEnableRefusals() {
	s.Run("FieldsThatCannotBecomeColumns", func() {
		flow := s.mustCreateFlow("tbl-enable-reserved", "")
		s.release(flow.ID, formEditorSchemaJSON(s.T(), formEditorWidget{Type: "textarea", Key: "instance_id", Label: "Instance"}))

		_, err := s.projector.PreviewEnable(s.ctx, flow.ID)
		s.ErrorIs(err, approval.ErrInvalidFormDesign, "The preview already refuses a field key that collides with a built-in column")

		_, err = s.projector.Enable(s.ctx, flow.ID, "reserved")
		s.ErrorIs(err, approval.ErrInvalidFormDesign, "A field key that collides with a built-in column is refused")
		s.Nil(s.formStorage(flow.ID), "A refusal leaves table storage off")
	})

	s.Run("TableNameTooLong", func() {
		flow := s.mustCreateFlow("tbl-enable-long", "")
		s.release(flow.ID, formEditorSchemaJSON(s.T(), formEditorWidget{Type: "subform", Key: "items", Label: "Items", Columns: []formEditorWidget{
			{Type: "textfield", Key: "name", Label: "Name"},
		}}))

		_, err := s.projector.Enable(s.ctx, flow.ID, strings.Repeat("n", 100))
		s.ErrorIs(err, approval.ErrFormTableNameInvalid, "A name no detail table could stand beside is refused as such")
		s.Nil(s.formStorage(flow.ID), "A refusal leaves table storage off")
	})

	s.Run("BusinessFlow", func() {
		flow := s.mustCreateFlow("tbl-enable-business", "")
		_, err := s.db.NewUpdate().Model(flow).Set("business_kind", "order").WherePK().Exec(s.ctx)
		s.Require().NoError(err, "Should make it a business flow")

		_, err = s.projector.PreviewEnable(s.ctx, flow.ID)
		s.ErrorIs(err, approval.ErrFormTableNotApplicable, "The preview already refuses a business flow")

		_, err = s.projector.Enable(s.ctx, flow.ID, "business")
		s.ErrorIs(err, approval.ErrFormTableNotApplicable, "The business tables hold a business flow's data")
	})

	s.Run("BusinessKindOverTables", func() {
		flow := s.mustCreateFlow("tbl-enable-kind", "kind")
		assign := command.NewAssignFlowBusinessKindHandler(s.db, testRegistry(StubBusinessHandler{}))

		_, err := assign.Handle(s.ctx, command.AssignFlowBusinessKindCmd{FlowID: flow.ID, BusinessKind: "order"})
		s.ErrorIs(err, approval.ErrFormTableNotApplicable, "Becoming a business flow must not silently drop the tables")
	})

	s.Run("MissingFlow", func() {
		_, err := s.projector.Enable(s.ctx, "missing", "missing")
		s.ErrorIs(err, approval.ErrFlowNotFound, "A missing flow should be reported as such")
	})
}

func (s *StorageTableTestSuite) TestDisable() {
	flow := s.mustCreateFlow("tbl-disable", "disabled")
	s.release(flow.ID, formEditorSchemaJSON(s.T(),
		formEditorWidget{Type: "textarea", Key: "reason", Label: "Reason"},
		formEditorWidget{Type: "subform", Key: "items", Label: "Items", Columns: []formEditorWidget{
			{Type: "textfield", Key: "name", Label: "Name", ColumnType: "text"},
		}},
	))

	before := s.start("tbl-disable", map[string]any{"reason": "before", "items": []any{map[string]any{"name": "taxi"}}})

	s.Require().NoError(s.projector.Disable(s.ctx, flow.ID), "Should turn table storage off")
	s.False(s.exists("apv_form_disabled"), "The main table is dropped")
	s.False(s.exists("apv_form_disabled__items"), "The child table is dropped")
	s.Nil(s.formStorage(flow.ID), "The flow has no table storage left")
	s.ErrorIs(s.projector.Disable(s.ctx, flow.ID), approval.ErrFormTableNotEnabled, "There is nothing left to turn off")

	during := s.start("tbl-disable", map[string]any{"reason": "during", "items": []any{}})
	s.Equal("during", during.FormData["reason"], "Instances keep working without tables")

	report, err := s.projector.Enable(s.ctx, flow.ID, "disabled")
	s.Require().NoError(err, "The name is free again")
	s.Equal(2, report.InstanceCount, "Every instance is written, those started without tables included")
	s.Equal(new("before"), s.text("apv_form_disabled", "reason", before.ID), "Form data outlives the tables")
	s.Equal(1, s.count("apv_form_disabled__items", before.ID), "Detail lines are restored too")

	s.Run("AfterInterruptedBuild", func() {
		// MySQL commits each DDL statement on its own, so a build can stop with
		// the tables created and no version recorded.
		_, err := s.db.NewUpdate().Model((*approval.FormStorage)(nil)).Set("version_id", nil).
			Where(func(cb orm.ConditionBuilder) { cb.Equals("flow_id", flow.ID) }).Exec(s.ctx)
		s.Require().NoError(err, "Should forget the mirrored version")

		s.Require().NoError(s.projector.Disable(s.ctx, flow.ID), "Should turn table storage off")
		s.False(s.exists("apv_form_disabled"), "The tables an interrupted build left are dropped")
		s.False(s.exists("apv_form_disabled__items"), "Its child tables are too")
	})
}

func (s *StorageTableTestSuite) TestStaleFlagResumesReprojection() {
	flow := s.mustCreateFlow("tbl-stale", "stale")
	s.release(flow.ID, s.reasonSchema())

	instance := s.start("tbl-stale", map[string]any{"reason": "before", "amount": "1"})

	// Simulate a reprojection that stopped part way: the flag stays set and
	// the row does not match form_data.
	_, err := s.db.NewUpdate().Model((*approval.FormStorage)(nil)).Set("is_stale", true).
		Where(func(cb orm.ConditionBuilder) { cb.Equals("flow_id", flow.ID) }).Exec(s.ctx)
	s.Require().NoError(err, "Should mark the storage stale")
	s.tamper(instance, map[string]any{"reason": "after", "amount": "1"})

	s.release(flow.ID, formEditorSchemaJSON(s.T(),
		formEditorWidget{Type: "textarea", Key: "reason", Label: "Reason"},
		formEditorWidget{Type: "textfield", Key: "amount", Label: "Amount", ColumnType: "text"},
		formEditorWidget{Type: "textarea", Key: "note", Label: "Note"},
	))

	s.Equal(new("after"), s.text("apv_form_stale", "reason", instance.ID), "A stale storage is reprojected even by an add-only publish")
	s.False(s.formStorage(flow.ID).IsStale, "The finished reprojection clears the flag")
}

func (s *StorageTableTestSuite) TestRebuild() {
	flow := s.mustCreateFlow("tbl-rebuild", "rebuild")
	s.release(flow.ID, formEditorSchemaJSON(s.T(),
		formEditorWidget{Type: "date", Key: "due", Label: "Due"},
	))

	instance := s.start("tbl-rebuild", map[string]any{"due": "2026-06-22"})
	s.tamper(instance, map[string]any{"due": "not a date"})

	report, err := s.projector.Rebuild(s.ctx, flow.ID)
	s.Require().NoError(err, "Should rebuild")
	s.Equal(1, report.InstanceCount, "Every instance is reprojected")
	s.Require().Len(report.Failures, 1, "The value that does not fit is reported")
	s.Equal("due", report.Failures[0].Key, "The failing field is named")

	var nulls int
	s.Require().NoError(s.db.NewRaw("SELECT COUNT(*) FROM apv_form_rebuild WHERE due IS NULL AND instance_id = ?", instance.ID).
		Scan(s.ctx, &nulls), "Should count NULL dates")
	s.Equal(1, nulls, "A value that does not fit is written as NULL")

	s.Run("NotEnabled", func() {
		plain := s.mustCreateFlow("tbl-rebuild-plain", "")
		s.release(plain.ID, s.reasonSchema())

		_, err := s.projector.Rebuild(s.ctx, plain.ID)
		s.ErrorIs(err, approval.ErrFormTableNotEnabled, "A flow without table storage has no tables to rebuild")
	})

	s.Run("NothingPublished", func() {
		draft := s.mustCreateFlow("tbl-rebuild-draft", "rebuild_draft")

		_, err := s.projector.Rebuild(s.ctx, draft.ID)
		s.ErrorIs(err, approval.ErrNoPublishedVersion, "There is no structure to build before the first publish")
	})
}

func (s *StorageTableTestSuite) TestPublishRefusesStaleBase() {
	flow := s.mustCreateFlow("tbl-base", "base")
	s.release(flow.ID, s.reasonSchema())

	second, err := s.deploy(flow.ID, s.reasonSchema())
	s.Require().NoError(err, "Should deploy the second version")
	third, err := s.deploy(flow.ID, s.reasonSchema())
	s.Require().NoError(err, "Should deploy the third version")

	s.Require().NoError(s.publish(second.ID), "The second version's base is still published")
	s.ErrorIs(s.publish(third.ID), approval.ErrFormMigrationStale,
		"A version whose rules were written against an older base must be saved again")
}

// TestDraftSavedBeforeEnable pins that a draft saved while its flow had no
// table storage was never checked against the tables, so it must be saved
// again before it can be published into them.
func (s *StorageTableTestSuite) TestDraftSavedBeforeEnable() {
	flow := s.mustCreateFlow("tbl-early-draft", "")
	s.release(flow.ID, s.reasonSchema())

	draft, err := s.deploy(flow.ID, s.reasonSchema())
	s.Require().NoError(err, "Should save a draft")

	_, err = s.projector.Enable(s.ctx, flow.ID, "early_draft")
	s.Require().NoError(err, "Should turn table storage on")

	s.ErrorIs(s.publish(draft.ID), approval.ErrFormMigrationStale, "The draft was saved without a check against the tables")
	s.release(flow.ID, s.reasonSchema())
}

// TestRulesReadTheirBaseWithoutTables pins that a version's rules always read
// the version published before it, even where they were written while the flow
// still had table storage: turned on again, it converts through them.
func (s *StorageTableTestSuite) TestRulesReadTheirBaseWithoutTables() {
	flow := s.mustCreateFlow("tbl-off-base", "off_base")
	s.release(flow.ID, s.reasonSchema())

	second, err := s.deploy(flow.ID, s.reasonSchema())
	s.Require().NoError(err, "Should save the second version")
	third, err := s.deploy(flow.ID, s.reasonSchema())
	s.Require().NoError(err, "Should save the third version")

	s.Require().NoError(s.projector.Disable(s.ctx, flow.ID), "Should turn table storage off")
	s.Require().NoError(s.publish(second.ID), "The second version's base is still published")
	s.ErrorIs(s.publish(third.ID), approval.ErrFormMigrationStale, "The third version's rules read a version that is no longer published")
}

func (s *StorageTableTestSuite) TestRulesNeedTableStorage() {
	flow := s.mustCreateFlow("tbl-off-rules", "")
	s.release(flow.ID, s.reasonSchema())

	_, err := s.deploy(flow.ID, s.reasonSchema(), approval.FieldMigration{Key: "reason", Expr: "value"})
	s.ErrorIs(err, approval.ErrFormMigrationInvalid, "A flow without tables has nothing to convert into")
}

// TestResubmitReplacesProjectionRow pins the one-row-per-instance contract: a
// second projection write for the same instance refreshes its row.
func (s *StorageTableTestSuite) TestResubmitReplacesProjectionRow() {
	flow := s.mustCreateFlow("tbl-replace", "replace")
	s.release(flow.ID, s.reasonSchema())

	instance := s.start("tbl-replace", map[string]any{"reason": "first", "amount": "1"})
	instance.FormData = map[string]any{"reason": "second", "amount": "2"}
	s.Require().NoError(s.projector.SyncInstanceProjection(s.ctx, s.db, instance), "A second projection should succeed")

	s.Equal(1, s.count("apv_form_replace", instance.ID), "The row is replaced, never appended")
	s.Equal(new("second"), s.text("apv_form_replace", "reason", instance.ID), "The row reflects the latest write")
}

// TestApproveSyncsProjection pins the edit path: an approver's form edit
// refreshes the projection too. A PassAll node with a still-pending peer keeps
// the node running, so no traversal is needed.
func (s *StorageTableTestSuite) TestApproveSyncsProjection() {
	flow := s.mustCreateFlow("tbl-approve", "approve")
	versionID := s.release(flow.ID, s.reasonSchema())

	node := &approval.FlowNode{
		FlowVersionID:    versionID,
		Key:              "approve-projection-node",
		Kind:             approval.NodeApproval,
		Name:             "Approve",
		ApprovalMethod:   approval.ApprovalParallel,
		PassRule:         approval.PassAll,
		FieldPermissions: map[string]approval.Permission{"reason": approval.PermissionEditable},
	}
	_, err := s.db.NewInsert().Model(node).Exec(s.ctx)
	s.Require().NoError(err, "Should create approval node")

	inst := &approval.Instance{
		TenantID:      "default",
		FlowID:        flow.ID,
		FlowVersionID: versionID,
		Title:         "Approve Projection",
		InstanceNo:    "APV-TBL-APPROVE-1",
		ApplicantID:   "applicant-1",
		Status:        approval.InstanceRunning,
		CurrentNodeID: &node.ID,
		FormData:      map[string]any{"reason": "before", "amount": "1"},
	}
	_, err = s.db.NewInsert().Model(inst).Exec(s.ctx)
	s.Require().NoError(err, "Should create running instance")
	s.Require().NoError(s.projector.SyncInstanceProjection(s.ctx, s.db, inst), "Should seed the projection")

	// The peer's pending task keeps the PassAll node running after approval.
	tasks := make([]*approval.Task, 0, 2)
	for i, assignee := range []string{"approver-1", "approver-1-peer"} {
		task := &approval.Task{
			TenantID:   "default",
			InstanceID: inst.ID,
			NodeID:     node.ID,
			VisitID:    ensureActiveVisit(s.T(), s.ctx, s.db, "default", inst.ID, node.ID).ID,
			AssigneeID: assignee,
			SortOrder:  i + 1,
			Status:     approval.TaskPending,
		}
		_, err = s.db.NewInsert().Model(task).Exec(s.ctx)
		s.Require().NoError(err, "Should create task for %s", assignee)

		tasks = append(tasks, task)
	}

	taskSvc, nodeSvc, validSvc := buildTestServices(buildTestEngine(s.db))
	approve := wrapWithBusAndDB(s.db, eventtest.NewFakeBus(),
		command.NewApproveTaskHandler(s.db, taskSvc, nodeSvc, validSvc, s.projector))

	_, err = approve.Handle(s.ctx, command.ApproveTaskCmd{
		TaskID:   tasks[0].ID,
		Operator: approval.UserInfo{ID: "approver-1", Name: "Approver"},
		Opinion:  "ok",
		FormData: map[string]any{"reason": "edited-by-approver"},
		Caller:   approval.SystemCaller,
	})
	s.Require().NoError(err, "Should approve with a form edit")

	s.Equal(new("edited-by-approver"), s.text("apv_form_approve", "reason", inst.ID),
		"Approving refreshes the projection, not only apv_instance.form_data")
}
