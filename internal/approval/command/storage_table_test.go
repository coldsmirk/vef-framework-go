package command_test

import (
	"context"
	"encoding/json"
	"slices"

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
// a flow's single set of projection tables, aligned in place as versions are
// published, with conversion rules carrying existing data across.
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

// dropProjectionTables drops the tables every flow's storage mirrors.
func (s *StorageTableTestSuite) dropProjectionTables() {
	var storages []approval.FormStorage
	s.Require().NoError(s.db.NewSelect().Model(&storages).
		Where(func(cb orm.ConditionBuilder) { cb.IsNotNull("version_id") }).
		Scan(s.ctx), "Should load form storages")

	for _, st := range storages {
		var version approval.FlowVersion

		version.ID = *st.VersionID
		s.Require().NoError(s.db.NewSelect().Model(&version).WherePK().Scan(s.ctx), "Should load the mirrored version")

		names := []string{storage.MainTableName(st.TableName)}
		for _, field := range version.FormFields {
			if field.Kind == approval.FieldTable {
				names = append(names, storage.MainTableName(st.TableName)+"__"+field.Key)
			}
		}

		for _, name := range names {
			_, err := s.db.NewRaw("DROP TABLE IF EXISTS " + name).Exec(s.ctx)
			s.Require().NoError(err, "Should drop %s", name)
		}
	}
}

// createFlow creates a form flow through the create command, which records
// its storage table name.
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
	mode approval.StorageMode,
	schema json.RawMessage,
	rules ...approval.FieldMigration,
) (*approval.FlowVersion, error) {
	deploy := command.NewDeployFlowHandler(s.db, service.NewFlowDefinitionService(), formeditor.NewParser(), nil, s.projector, newTestBindingValidator())

	return deploy.Handle(s.ctx, command.DeployFlowCmd{
		FlowID:         flowID,
		StorageMode:    mode,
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
func (s *StorageTableTestSuite) release(flowID string, mode approval.StorageMode, schema json.RawMessage, rules ...approval.FieldMigration) string {
	version, err := s.deploy(flowID, mode, schema, rules...)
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
	s.Nil(st.VersionID, "No table exists before a table version is published")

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
		s.Nil(s.formStorage(flow.ID), "A flow without a table name has no storage record")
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
	versionID := s.release(flow.ID, approval.StorageTable, schema)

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
	s.release(flow.ID, approval.StorageTable, schema)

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
	s.release(flow.ID, approval.StorageTable, schema)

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

	s.release(flow.ID, approval.StorageTable, formEditorSchemaJSON(s.T(),
		formEditorWidget{Type: "textarea", Key: "reason", Label: "Cause"},
		formEditorWidget{Type: "subform", Key: "items", Label: "Items", Columns: []formEditorWidget{
			{Type: "textfield", Key: "name", Label: "Name", ColumnType: "text"},
		}},
	))

	_, columns = s.comments("apv_form_commented")
	s.Equal("Cause", columns["reason"], "Relabeling a field updates its column comment in place")
}

func (s *StorageTableTestSuite) TestTableNameLockedOnceTablesExist() {
	flow := s.mustCreateFlow("tbl-locked", "locked")
	s.release(flow.ID, approval.StorageTable, s.reasonSchema())

	update := command.NewUpdateFlowHandler(s.db, mustInitiatorComposite(nil), testRegistry(StubBusinessHandler{}), s.projector)
	cmd := command.UpdateFlowCmd{
		FlowID:                 flow.ID,
		Name:                   flow.Name,
		IsAllInitiationAllowed: true,
		InstanceTitleTemplate:  flow.InstanceTitleTemplate,
		FormTableName:          "locked",
	}

	_, err := update.Handle(s.ctx, cmd)
	s.Require().NoError(err, "Restating the same name is allowed")

	cmd.FormTableName = "renamed"
	_, err = update.Handle(s.ctx, cmd)
	s.ErrorIs(err, approval.ErrFormTableNameLocked, "The name cannot change while its tables exist")
}

func (s *StorageTableTestSuite) TestAddFieldAltersInPlace() {
	flow := s.mustCreateFlow("tbl-add", "add")
	s.release(flow.ID, approval.StorageTable, s.reasonSchema())

	instance := s.start("tbl-add", map[string]any{"reason": "before", "amount": "1"})
	s.tamper(instance, map[string]any{"reason": "unprojected", "amount": "1"})

	s.release(flow.ID, approval.StorageTable, formEditorSchemaJSON(s.T(),
		formEditorWidget{Type: "textarea", Key: "reason", Label: "Reason"},
		formEditorWidget{Type: "textfield", Key: "amount", Label: "Amount", ColumnType: "text"},
		formEditorWidget{Type: "textarea", Key: "note", Label: "Note"},
	))

	s.Contains(s.columns("apv_form_add"), "note", "The new field adds its column to the same table")
	s.Equal(new("before"), s.text("apv_form_add", "reason", instance.ID), "Adding a field reprojects nothing")
	s.Nil(s.text("apv_form_add", "note", instance.ID), "Existing rows hold NULL in the new column")
}

func (s *StorageTableTestSuite) TestDropFieldRemovesColumn() {
	flow := s.mustCreateFlow("tbl-drop", "dropped")
	s.release(flow.ID, approval.StorageTable, s.reasonSchema())

	instance := s.start("tbl-drop", map[string]any{"reason": "before", "amount": "1"})
	s.tamper(instance, map[string]any{"reason": "unprojected", "amount": "1"})

	s.release(flow.ID, approval.StorageTable, formEditorSchemaJSON(s.T(),
		formEditorWidget{Type: "textarea", Key: "reason", Label: "Reason"},
	))

	s.NotContains(s.columns("apv_form_dropped"), "amount", "The removed field's column is dropped")
	s.Equal(new("before"), s.text("apv_form_dropped", "reason", instance.ID), "Dropping a field reprojects nothing")
}

func (s *StorageTableTestSuite) TestRenameCarriesValues() {
	flow := s.mustCreateFlow("tbl-rename", "renamed")
	s.release(flow.ID, approval.StorageTable, s.reasonSchema())

	instance := s.start("tbl-rename", map[string]any{"reason": "trip", "amount": "1"})

	s.release(flow.ID, approval.StorageTable, formEditorSchemaJSON(s.T(),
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
	textVersion := s.release(flow.ID, approval.StorageTable, formEditorSchemaJSON(s.T(),
		formEditorWidget{Type: "textfield", Key: "due", Label: "Due", ColumnType: "text"},
	))

	parsable := s.start("tbl-retype", map[string]any{"due": "2026/06/22"})
	garbage := s.start("tbl-retype", map[string]any{"due": "soon"})

	dateSchema := formEditorSchemaJSON(s.T(), formEditorWidget{Type: "date", Key: "due", Label: "Due"})

	_, err := s.deploy(flow.ID, approval.StorageTable, dateSchema)
	s.ErrorIs(err, approval.ErrFormMigrationRuleRequired, "Text to date needs a conversion rule")

	rule := approval.FieldMigration{Key: "due", Expr: `value == nil || value == "" ? nil : date(value, "2006/01/02")`, Default: "2000-01-01"}

	preview, err := s.projector.Preview(s.ctx, flow.ID, s.fields(dateSchema), []approval.FieldMigration{rule})
	s.Require().NoError(err, "Should preview the conversion")
	s.Equal(textVersion, preview.BaseVersionID, "The preview is against the published version")
	s.Equal(2, preview.InstanceCount, "Every instance is converted")
	s.Require().Len(preview.Failures, 1, "One field fails to convert")
	s.Equal("due", preview.Failures[0].Key, "The failing field is named")
	s.Equal(1, preview.Failures[0].Count, "Only the unparsable value fails")
	s.Equal("soon", preview.Failures[0].Samples[0].Value, "The failing value is sampled")

	s.release(flow.ID, approval.StorageTable, dateSchema, rule)

	s.Equal("2026-06-22", s.date("apv_form_retype", "due", parsable.ID), "A parsable value converts")
	s.Equal("2000-01-01", s.date("apv_form_retype", "due", garbage.ID), "A failing value takes the default")
	s.False(s.formStorage(flow.ID).IsStale, "The reprojection finished")

	// An instance of the old version written after the publish converts the
	// same way the reprojection did.
	parsable.FormData = map[string]any{"due": "2026/07/01"}
	s.Require().NoError(s.projector.SyncInstanceProjection(s.ctx, s.db, parsable), "An old version's write projects")
	s.Equal("2026-07-01", s.date("apv_form_retype", "due", parsable.ID), "An in-flight write converts through the chain")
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
	s.release(flow.ID, approval.StorageTable, formEditorSchemaJSON(s.T(),
		formEditorWidget{Type: "subform", Key: "items", Label: "Items", Columns: []formEditorWidget{
			{Type: "textfield", Key: "name", Label: "Name", ColumnType: "text"},
		}},
	))

	instance := s.start("tbl-detail", map[string]any{
		"items": []any{map[string]any{"name": "hotel"}, map[string]any{"name": "taxi"}},
	})

	s.release(flow.ID, approval.StorageTable, formEditorSchemaJSON(s.T(),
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

func (s *StorageTableTestSuite) TestSwitchToJSONDropsTables() {
	flow := s.mustCreateFlow("tbl-json", "tojson")
	s.release(flow.ID, approval.StorageTable, s.reasonSchema())
	s.Require().True(s.exists("apv_form_tojson"), "The table exists under table storage")

	_, err := s.deploy(flow.ID, approval.StorageJSON, s.reasonSchema(), approval.FieldMigration{Key: "reason", Expr: "value"})
	s.ErrorIs(err, approval.ErrFormMigrationInvalid, "JSON storage takes no conversion rules")

	s.release(flow.ID, approval.StorageJSON, s.reasonSchema())

	s.False(s.exists("apv_form_tojson"), "Publishing JSON storage drops the tables")
	s.Nil(s.formStorage(flow.ID).VersionID, "No table is mirrored")

	instance := s.start("tbl-json", map[string]any{"reason": "json", "amount": "1"})
	s.Equal("json", instance.FormData["reason"], "Instances keep working without tables")

	s.Require().NoError(s.projector.SaveTableName(s.ctx, s.db, flow.ID, "tojson_again"), "The name is free again once the tables are gone")
}

func (s *StorageTableTestSuite) TestSwitchToTableFillsTables() {
	flow := s.mustCreateFlow("tbl-from-json", "")
	s.release(flow.ID, approval.StorageJSON, s.reasonSchema())

	instance := s.start("tbl-from-json", map[string]any{"reason": "before", "amount": "1"})

	s.Require().NoError(s.projector.SaveTableName(s.ctx, s.db, flow.ID, "fromjson"), "Should name the table of a JSON flow")
	versionID := s.release(flow.ID, approval.StorageTable, s.reasonSchema())

	s.Equal(&versionID, s.formStorage(flow.ID).VersionID, "The new version is mirrored")
	s.Equal(new("before"), s.text("apv_form_fromjson", "reason", instance.ID), "An instance started under JSON storage gets its row")
}

func (s *StorageTableTestSuite) TestStaleFlagResumesReprojection() {
	flow := s.mustCreateFlow("tbl-stale", "stale")
	s.release(flow.ID, approval.StorageTable, s.reasonSchema())

	instance := s.start("tbl-stale", map[string]any{"reason": "before", "amount": "1"})

	// Simulate a reprojection that stopped part way: the flag stays set and
	// the row does not match form_data.
	_, err := s.db.NewUpdate().Model((*approval.FormStorage)(nil)).Set("is_stale", true).
		Where(func(cb orm.ConditionBuilder) { cb.Equals("flow_id", flow.ID) }).Exec(s.ctx)
	s.Require().NoError(err, "Should mark the storage stale")
	s.tamper(instance, map[string]any{"reason": "after", "amount": "1"})

	s.release(flow.ID, approval.StorageTable, formEditorSchemaJSON(s.T(),
		formEditorWidget{Type: "textarea", Key: "reason", Label: "Reason"},
		formEditorWidget{Type: "textfield", Key: "amount", Label: "Amount", ColumnType: "text"},
		formEditorWidget{Type: "textarea", Key: "note", Label: "Note"},
	))

	s.Equal(new("after"), s.text("apv_form_stale", "reason", instance.ID), "A stale storage is reprojected even by an add-only publish")
	s.False(s.formStorage(flow.ID).IsStale, "The finished reprojection clears the flag")
}

func (s *StorageTableTestSuite) TestRebuild() {
	flow := s.mustCreateFlow("tbl-rebuild", "rebuild")
	s.release(flow.ID, approval.StorageTable, formEditorSchemaJSON(s.T(),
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

	s.Run("NotApplicableToJSON", func() {
		jsonFlow := s.mustCreateFlow("tbl-rebuild-json", "")
		s.release(jsonFlow.ID, approval.StorageJSON, s.reasonSchema())

		_, err := s.projector.Rebuild(s.ctx, jsonFlow.ID)
		s.ErrorIs(err, approval.ErrFormTableNotApplicable, "A JSON flow has no tables to rebuild")
	})
}

func (s *StorageTableTestSuite) TestDeployRequiresTableName() {
	flow := s.mustCreateFlow("tbl-noname", "")

	_, err := s.deploy(flow.ID, approval.StorageTable, s.reasonSchema())
	s.ErrorIs(err, approval.ErrFormTableNameRequired, "Table storage needs a table name")
}

func (s *StorageTableTestSuite) TestPublishRefusesStaleBase() {
	flow := s.mustCreateFlow("tbl-base", "base")
	s.release(flow.ID, approval.StorageTable, s.reasonSchema())

	second, err := s.deploy(flow.ID, approval.StorageTable, s.reasonSchema())
	s.Require().NoError(err, "Should deploy the second version")
	third, err := s.deploy(flow.ID, approval.StorageTable, s.reasonSchema())
	s.Require().NoError(err, "Should deploy the third version")

	s.Require().NoError(s.publish(second.ID), "The second version's base is still published")
	s.ErrorIs(s.publish(third.ID), approval.ErrFormMigrationStale,
		"A version whose rules were written against an older base must be saved again")
}

// TestResubmitReplacesProjectionRow pins the one-row-per-instance contract: a
// second projection write for the same instance refreshes its row.
func (s *StorageTableTestSuite) TestResubmitReplacesProjectionRow() {
	flow := s.mustCreateFlow("tbl-replace", "replace")
	s.release(flow.ID, approval.StorageTable, s.reasonSchema())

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
	versionID := s.release(flow.ID, approval.StorageTable, s.reasonSchema())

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
