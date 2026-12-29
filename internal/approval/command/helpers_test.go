package command_test

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun/dialect"

	"github.com/coldsmirk/vef-framework-go/approval"
	"github.com/coldsmirk/vef-framework-go/cache"
	"github.com/coldsmirk/vef-framework-go/internal/approval/behavior"
	"github.com/coldsmirk/vef-framework-go/internal/approval/binding"
	"github.com/coldsmirk/vef-framework-go/internal/approval/command"
	"github.com/coldsmirk/vef-framework-go/internal/approval/engine"
	"github.com/coldsmirk/vef-framework-go/internal/approval/formeditor"
	"github.com/coldsmirk/vef-framework-go/internal/approval/service"
	"github.com/coldsmirk/vef-framework-go/internal/approval/strategy"
	"github.com/coldsmirk/vef-framework-go/internal/cqrs"
	"github.com/coldsmirk/vef-framework-go/internal/eventtest"
	"github.com/coldsmirk/vef-framework-go/orm"
	"github.com/coldsmirk/vef-framework-go/result"
	"github.com/coldsmirk/vef-framework-go/schema"
)

// mustInitiatorComposite builds the framework's own initiator vocabulary.
// Registration is static, so a failure here is a programming error rather than
// a test condition.
func mustInitiatorComposite(svc approval.AssigneeService) *strategy.CompositeInitiatorResolver {
	composite, err := strategy.NewCompositeInitiatorResolver(strategy.BuiltinInitiatorResolvers(svc), nil)
	if err != nil {
		panic(err)
	}

	return composite
}

// mustAssigneeComposite and mustCCComposite build the framework's own resolver
// vocabularies for a test engine. Registration is static, so a failure here is
// a programming error rather than a test condition.
func mustAssigneeComposite() *strategy.CompositeAssigneeResolver {
	composite, err := strategy.NewCompositeAssigneeResolver(strategy.BuiltinAssigneeResolvers(nil), nil)
	if err != nil {
		panic(err)
	}

	return composite
}

func mustGroupingComposite() *strategy.CompositeGroupingResolver {
	composite, err := strategy.NewCompositeGroupingResolver(strategy.BuiltinGroupingResolvers(mustAssigneeComposite()), nil)
	if err != nil {
		panic(err)
	}

	return composite
}

func mustCCComposite() *strategy.CompositeCCResolver {
	composite, err := strategy.NewCompositeCCResolver(strategy.BuiltinCCResolvers(nil), nil)
	if err != nil {
		panic(err)
	}

	return composite
}

type testBindingSchemaService struct{}

func (*testBindingSchemaService) ListTables(context.Context) ([]schema.Table, error) { return nil, nil }

func (*testBindingSchemaService) ListViews(context.Context) ([]schema.View, error) { return nil, nil }

func (*testBindingSchemaService) GetTableSchema(_ context.Context, name string) (*schema.TableSchema, error) {
	return &schema.TableSchema{
		Name: name,
		Columns: []schema.Column{
			{Name: "id"},
			{Name: "tenant_id"},
			{Name: "order_no"},
			{Name: "approval_status"},
			{Name: "apv_instance_id"},
			{Name: "apv_started_at"},
			{Name: "apv_finished_at"},
		},
		PrimaryKey: &schema.PrimaryKey{Columns: []string{"id"}},
		UniqueKeys: []schema.UniqueKey{{Columns: []string{"tenant_id", "order_no"}}},
	}, nil
}

func newTestBindingValidator() *binding.ConfigValidator {
	return binding.NewConfigValidator(new(testBindingSchemaService))
}

// BusPublishingHandler wraps a cqrs.Handler with ActionLogBehavior and
// EventPublishBehavior so handlers exercise the same context plumbing as
// production: action logs collected via the request-scoped collector get
// flushed to the DB, and events appended to the request-scoped
// EventCollector get flushed to the supplied bus after the handler
// returns. Tests use it to keep their bus.CapturedByType assertions and
// to verify ActionLog persistence after handlers stopped writing directly.
type BusPublishingHandler[TCmd cqrs.Action, TResult any] struct {
	bus      *eventtest.FakeBus
	delegate cqrs.Handler[TCmd, TResult]
	chain    cqrs.Behavior
}

// chainBehaviors composes behaviors outside-in: the first behavior is the
// outermost wrapper and runs first on entry / last on exit.
func chainBehaviors(behaviors ...cqrs.Behavior) cqrs.Behavior {
	return BehaviorChain(behaviors)
}

// BehaviorChain composes test behaviors in a deterministic outer-to-inner order.
type BehaviorChain []cqrs.Behavior

func (c BehaviorChain) Handle(ctx context.Context, action cqrs.Action, next func(context.Context) (any, error)) (any, error) {
	for _, b := range slices.Backward(c) {
		inner := next
		next = func(ctx context.Context) (any, error) {
			return b.Handle(ctx, action, inner)
		}
	}

	return next(ctx)
}

// wrapWithBus returns a Handler that delegates to inner while flushing
// collected action logs to db and events to bus.
func wrapWithBus[TCmd cqrs.Action, TResult any](
	bus *eventtest.FakeBus,
	inner cqrs.Handler[TCmd, TResult],
) *BusPublishingHandler[TCmd, TResult] {
	return wrapWithBusAndDB(nil, bus, inner)
}

// wrapWithBusAndDB additionally installs ActionLogBehavior so the request-
// scoped collector flushes through db. When db is nil the wrapper falls
// back to the EventPublish-only chain used by tests that do not care
// about action logs.
func wrapWithBusAndDB[TCmd cqrs.Action, TResult any](
	db orm.DB,
	bus *eventtest.FakeBus,
	inner cqrs.Handler[TCmd, TResult],
) *BusPublishingHandler[TCmd, TResult] {
	behaviors := []cqrs.Behavior{behavior.NewEventPublishBehavior(db, bus)}
	if db != nil {
		behaviors = append([]cqrs.Behavior{behavior.NewActionLogBehavior(db)}, behaviors...)
	}

	return &BusPublishingHandler[TCmd, TResult]{
		bus:      bus,
		delegate: inner,
		chain:    chainBehaviors(behaviors...),
	}
}

// Handle runs the delegate inside the configured behavior chain so the
// fake bus observes collected events and the DB observes collected
// action logs.
func (h *BusPublishingHandler[TCmd, TResult]) Handle(ctx context.Context, cmd TCmd) (TResult, error) {
	result, err := h.chain.Handle(ctx, cmd, func(innerCtx context.Context) (any, error) {
		return h.delegate.Handle(innerCtx, cmd)
	})

	var zero TResult
	if err != nil {
		return zero, err
	}

	if result == nil {
		return zero, nil
	}

	out, ok := result.(TResult)
	if !ok {
		return zero, fmt.Errorf("unexpected handler result type %T", result)
	}

	return out, nil
}

//nolint:revive // t testing.TB is conventionally the first parameter in test helpers
func setPublishedFormFields(t testing.TB, ctx context.Context, db orm.DB, versionID string, fields []approval.FormFieldDefinition) {
	t.Helper()

	_, err := db.NewUpdate().
		Model((*approval.FlowVersion)(nil)).
		Set("form_fields", fields).
		Where(func(cb orm.ConditionBuilder) { cb.PKEquals(versionID) }).
		Exec(ctx)
	require.NoError(t, err, "Should update published form fields")
}

// setStartFieldPermissions updates what the fixture version's start node lets
// the applicant do with each form field.
//
//nolint:revive // t testing.TB is conventionally the first parameter in test helpers
func setStartFieldPermissions(t testing.TB, ctx context.Context, db orm.DB, versionID string, permissions map[string]approval.Permission) {
	t.Helper()

	_, err := db.NewUpdate().
		Model((*approval.FlowNode)(nil)).
		Set("field_permissions", permissions).
		Where(func(cb orm.ConditionBuilder) {
			cb.Equals("flow_version_id", versionID).Equals("kind", approval.NodeStart)
		}).
		Exec(ctx)
	require.NoError(t, err, "Should update the start node's field permissions")
}

// formEditorWidget is one simplified widget spec consumed by
// formEditorSchemaJSON: the designer widget type, the bound key, and the few
// value-bearing props the command tests exercise. Columns holds a subform's
// template (Type == "subform").
type formEditorWidget struct {
	Type       string
	Key        string
	Label      string
	ColumnType string
	Columns    []formEditorWidget
}

// block renders one widget spec as a form-editor block node.
func (w formEditorWidget) block(id string) map[string]any {
	node := map[string]any{"id": id, "type": w.Type, "key": w.Key}

	if w.Label != "" {
		node["label"] = w.Label
	}

	if w.ColumnType != "" {
		node["columnType"] = w.ColumnType
	}

	if w.Type == "subform" {
		template := make([]map[string]any, len(w.Columns))
		for i, column := range w.Columns {
			template[i] = column.block(fmt.Sprintf("%s_C%d", id, i+1))
		}

		node["template"] = template
	}

	return node
}

// formEditorSchemaJSON assembles a minimal vef-framework-react form-editor
// document — {"version":2,"presentations":{"pc":{"children":[...]}}} — from
// simple widget specs, so deploy-pipeline tests feed the built-in parser the
// rich schema shape instead of hand-building flat field lists.
//
//nolint:revive // t testing.TB is conventionally the first parameter in test helpers
func formEditorSchemaJSON(t testing.TB, widgets ...formEditorWidget) json.RawMessage {
	t.Helper()

	children := make([]map[string]any, len(widgets))
	for i, widget := range widgets {
		children[i] = widget.block(fmt.Sprintf("W%d", i+1))
	}

	raw, err := json.Marshal(map[string]any{
		"version": 2,
		"presentations": map[string]any{
			"pc": map[string]any{"children": children},
		},
	})
	require.NoError(t, err, "Should marshal form-editor schema")

	return raw
}

// LockDialect is the database dialect family used by table-lock test helpers.
type LockDialect string

const (
	lockDialectPostgres LockDialect = "postgres"
	lockDialectMySQL    LockDialect = "mysql"
	lockDialectSQLite   LockDialect = "sqlite"
)

// holdSharedTableLock starts a transaction that holds a table lock until release
// is closed. It centralizes lock orchestration for concurrency tests.
func holdSharedTableLock(ctx context.Context, db orm.DB, tableName string) (ready <-chan struct{}, release chan struct{}, done <-chan error) {
	lockReady := make(chan struct{})
	releaseLock := make(chan struct{})
	lockDone := make(chan error, 1)

	go func() {
		dialect := detectLockDialect(ctx, db)

		var err error
		switch dialect {
		case lockDialectMySQL:
			err = holdMySQLSharedLock(ctx, db, tableName, lockReady, releaseLock)
		case lockDialectSQLite:
			err = holdSQLiteWriteLock(ctx, db, lockReady, releaseLock)
		default:
			err = holdPostgresSharedLock(ctx, db, tableName, lockReady, releaseLock)
		}

		// Avoid deadlock in callers waiting on ready when lock acquisition fails.
		select {
		case <-lockReady:
		default:
			close(lockReady)
		}

		lockDone <- err
	}()

	return lockReady, releaseLock, lockDone
}

func detectLockDialect(_ context.Context, db orm.DB) LockDialect {
	switch db.NewSelect().Dialect().Name() {
	case dialect.MySQL:
		return lockDialectMySQL
	case dialect.SQLite:
		return lockDialectSQLite
	default:
		return lockDialectPostgres
	}
}

func holdPostgresSharedLock(
	ctx context.Context,
	db orm.DB,
	tableName string,
	lockReady chan struct{},
	releaseLock chan struct{},
) error {
	return db.RunInTx(ctx, func(txCtx context.Context, tx orm.DB) error {
		if _, err := tx.NewRaw("LOCK TABLE " + tableName + " IN SHARE MODE").Exec(txCtx); err != nil {
			return err
		}

		close(lockReady)
		<-releaseLock

		return nil
	})
}

func holdMySQLSharedLock(
	ctx context.Context,
	db orm.DB,
	tableName string,
	lockReady chan struct{},
	releaseLock chan struct{},
) (err error) {
	return db.RunOnConnection(ctx, func(ctx context.Context, db orm.DB) (err error) {
		lockSQL := fmt.Sprintf("LOCK TABLES `%s` READ", tableName)
		if _, err = db.NewRaw(lockSQL).Exec(ctx); err != nil {
			return err
		}

		// Ensure lock is released even if caller exits unexpectedly.
		defer func() {
			if _, unlockErr := db.NewRaw("UNLOCK TABLES").Exec(ctx); err == nil {
				err = unlockErr
			}
		}()

		close(lockReady)
		<-releaseLock

		return nil
	})
}

func holdSQLiteWriteLock(
	ctx context.Context,
	db orm.DB,
	lockReady chan struct{},
	releaseLock chan struct{},
) (err error) {
	return db.RunOnConnection(ctx, func(ctx context.Context, db orm.DB) (err error) {
		// BEGIN IMMEDIATE acquires write lock up-front and lets concurrent writers
		// wait until the lock is released.
		if _, err = db.NewRaw("BEGIN IMMEDIATE").Exec(ctx); err != nil {
			return err
		}
		defer func() {
			if _, rollbackErr := db.NewRaw("ROLLBACK").Exec(ctx); err == nil {
				err = rollbackErr
			}
		}()

		close(lockReady)
		<-releaseLock

		return nil
	})
}

//nolint:revive // t testing.TB is conventionally the first parameter in test helpers
func skipSQLiteConcurrencyTest(t testing.TB, ctx context.Context, db orm.DB, reason string) {
	t.Helper()

	if detectLockDialect(ctx, db) == lockDialectSQLite {
		t.Skip(reason)
	}
}

// buildTestEngine constructs a FlowEngine with all built-in processors and
// strategies suitable for integration tests, backed by a memory FlowCache
// over db (the engine resolves node/edge traversal through the cache, the
// production path). AssigneeService is nil since tests insert tasks directly.
// Command suites deploy an immutable flow version once, so a single compiled
// entry per version stays valid for the suite.
func buildTestEngine(db orm.DB) *engine.FlowEngine {
	return buildTestEngineWithHooks(db, nil)
}

// buildTestEngineWithHooks is the production-shaped variant used by tests that
// exercise engine-owned transition hooks such as business projection.
func buildTestEngineWithHooks(db orm.DB, hooks *engine.LifecycleHookRunner) *engine.FlowEngine {
	return buildTestEngineWithUsers(db, hooks, nil)
}

func buildTestEngineWithUsers(db orm.DB, hooks *engine.LifecycleHookRunner, users approval.UserInfoResolver) *engine.FlowEngine {
	passRules := []approval.PassRuleStrategy{
		strategy.NewAllPassStrategy(),
		strategy.NewAnyPassStrategy(),
		strategy.NewRatioPassStrategy(),
		strategy.NewFixedCountPassStrategy(),
	}

	registry := strategy.NewStrategyRegistry(
		passRules,
		[]approval.ConditionEvaluator{strategy.NewFieldConditionEvaluator()},
		mustAssigneeComposite(),
		mustCCComposite(),
		nil,
		mustGroupingComposite(),
	)

	processors := []engine.NodeProcessor{
		engine.NewStartProcessor(),
		engine.NewEndProcessor(),
		engine.NewConditionProcessor(),
		engine.NewApprovalProcessor(nil),
		engine.NewHandleProcessor(nil),
		engine.NewCCProcessor(mustCCComposite()),
	}

	return engine.NewFlowEngine(registry, processors, eventtest.NewFakeBus(), users, hooks,
		engine.NewFlowCache(db, cache.NewMemory[*engine.CompiledFlow]()), nil)
}

// buildTestServices creates the standard service instances for command tests.
func buildTestServices(eng *engine.FlowEngine) (*service.TaskService, *service.NodeService, *service.ValidationService) {
	taskSvc := service.NewTaskService(service.WithGroupings(mustGroupingComposite()))
	nodeSvc := service.NewNodeService(eng, eventtest.NewFakeBus(), taskSvc, nil, mustCCComposite(), nil)
	validSvc := service.NewValidationService(mustInitiatorComposite(nil))

	return taskSvc, nodeSvc, validSvc
}

// FlowFixture holds references to a fully deployed and published flow for testing.
type FlowFixture struct {
	CategoryID string
	FlowID     string
	VersionID  string
	NodeIDs    map[string]string // key -> ID mapping
}

// MinimalFixture holds the minimal set of records (category, flow, version)
// needed to satisfy FK constraints when directly inserting instances and tasks.
type MinimalFixture struct {
	CategoryID string
	FlowID     string
	VersionID  string
}

// setupMinimalFixture creates the minimum chain of records to satisfy FK constraints:
// category -> flow -> version. Tests can then add nodes referencing VersionID.
//
//nolint:revive // t testing.TB is conventionally the first parameter in test helpers
func setupMinimalFixture(t testing.TB, ctx context.Context, db orm.DB, code string) *MinimalFixture {
	category := &approval.FlowCategory{
		TenantID: "default",
		Code:     code + "-cat",
		Name:     code + " Category",
	}
	_, err := db.NewInsert().Model(category).Exec(ctx)
	require.NoError(t, err, "Should insert category")

	flow := &approval.Flow{
		TenantID:               "default",
		CategoryID:             category.ID,
		Code:                   code,
		Name:                   code + " Flow",
		IsAllInitiationAllowed: true,
		InstanceTitleTemplate:  "Test",
		IsActive:               true,
	}
	_, err = db.NewInsert().Model(flow).Exec(ctx)
	require.NoError(t, err, "Should insert flow")

	version := &approval.FlowVersion{
		FlowID:  flow.ID,
		Version: 1,
		Status:  approval.VersionDraft,
	}
	_, err = db.NewInsert().Model(version).Exec(ctx)
	require.NoError(t, err, "Should insert version")

	return &MinimalFixture{
		CategoryID: category.ID,
		FlowID:     flow.ID,
		VersionID:  version.ID,
	}
}

// deployAndPublishFlow creates a category, flow, deploys the given definition, and publishes it.
// The code parameter distinguishes different test suites (e.g., "cmd-test", "apv-cmd-test").
//
//nolint:revive // t testing.TB is conventionally the first parameter in test helpers
func deployAndPublishFlow(t testing.TB, ctx context.Context, db orm.DB, code string, def approval.FlowDefinition) *FlowFixture {
	return deployAndPublishFlowIn(t, ctx, db, approval.DefaultTenantID, false, code, def)
}

// deployAndPublishFlowIn is deployAndPublishFlow for a flow — and its
// category — owned by tenantID, offered to every tenant when isShared.
//
//nolint:revive // t testing.TB is conventionally the first parameter in test helpers
func deployAndPublishFlowIn(
	t testing.TB,
	ctx context.Context,
	db orm.DB,
	tenantID string,
	isShared bool,
	code string,
	def approval.FlowDefinition,
) *FlowFixture {
	category := &approval.FlowCategory{
		TenantID: tenantID,
		Code:     code + "-cat",
		Name:     code + " Category",
	}
	_, err := db.NewInsert().Model(category).Exec(ctx)
	require.NoError(t, err, "Should insert test category")

	flow := &approval.Flow{
		TenantID:               tenantID,
		IsShared:               isShared,
		CategoryID:             category.ID,
		Code:                   code + "-flow",
		Name:                   code + " Flow",
		IsAllInitiationAllowed: true,
		InstanceTitleTemplate:  code + " {{.instanceNo}}",
		IsActive:               true,
	}
	_, err = db.NewInsert().Model(flow).Exec(ctx)
	require.NoError(t, err, "Should insert test flow")

	deployHandler := command.NewDeployFlowHandler(db, service.NewFlowDefinitionService(), formeditor.NewParser(), nil, nil, newTestBindingValidator())
	version, err := deployHandler.Handle(ctx, command.DeployFlowCmd{
		FlowID:         flow.ID,
		FlowDefinition: def,
	})
	require.NoError(t, err, "Should deploy flow")

	publishHandler := command.NewPublishVersionHandler(db, nil)
	_, err = publishHandler.Handle(ctx, command.PublishVersionCmd{
		VersionID:  version.ID,
		OperatorID: "admin",
	})
	require.NoError(t, err, "Should publish version")

	var nodes []approval.FlowNode

	err = db.NewSelect().Model(&nodes).
		Where(func(cb orm.ConditionBuilder) { cb.Equals("flow_version_id", version.ID) }).
		Scan(ctx)
	require.NoError(t, err, "Should load nodes")

	nodeIDs := make(map[string]string, len(nodes))
	for _, n := range nodes {
		nodeIDs[n.Key] = n.ID
	}

	return &FlowFixture{
		CategoryID: category.ID,
		FlowID:     flow.ID,
		VersionID:  version.ID,
		NodeIDs:    nodeIDs,
	}
}

// setupApprovalFlow creates and publishes a Start -> Approval -> End flow.
//
//nolint:revive // t testing.TB is conventionally the first parameter in test helpers
func setupApprovalFlow(t testing.TB, ctx context.Context, db orm.DB) *FlowFixture {
	return deployAndPublishFlow(t, ctx, db, "apv-cmd-test", approvalFlowDef())
}

// deleteAll removes all rows from the given models in order (FK-safe).
func deleteAll(ctx context.Context, db orm.DB, models ...any) {
	for _, model := range models {
		_, _ = db.NewDelete().Model(model).Where(func(cb orm.ConditionBuilder) { cb.IsNotNull("id") }).Exec(ctx)
	}
}

// cleanRuntimeData removes runtime data (instances, tasks, logs, etc.) while preserving flow definitions.
// Used in TearDownTest for suites that operate on runtime data.
func cleanRuntimeData(ctx context.Context, db orm.DB) {
	deleteAll(ctx, db,
		(*approval.VoidRecord)(nil),
		(*approval.ActionLog)(nil),
		(*approval.UrgeRecord)(nil),
		(*approval.CCRecord)(nil),
		(*approval.Task)(nil),
		(*approval.NodeVisit)(nil),
		(*approval.BusinessProjection)(nil),
		(*approval.Instance)(nil),
	)
}

// cleanAllApprovalData removes all approval-related data in FK-safe order.
func cleanAllApprovalData(ctx context.Context, db orm.DB) {
	cleanRuntimeData(ctx, db)
	deleteAll(ctx, db,
		(*approval.FormStorage)(nil),
		(*approval.FlowEdge)(nil),
		(*approval.FlowNodeCC)(nil),
		(*approval.FlowNodeAssignee)(nil),
		(*approval.FlowNode)(nil),
		(*approval.FlowVersion)(nil),
		(*approval.FlowInitiator)(nil),
		(*approval.Flow)(nil),
		(*approval.FlowCategory)(nil),
	)
}

// insertActiveVisit records an open visit of the given node — every inserted
// task must bind to one, mirroring the engine's traversal invariant.
//
//nolint:revive // t testing.TB is conventionally the first parameter in test helpers
func insertActiveVisit(
	t require.TestingT,
	ctx context.Context,
	db orm.DB,
	tenantID, instanceID, nodeID string,
	sequence int,
) *approval.NodeVisit {
	visit := &approval.NodeVisit{
		TenantID:   tenantID,
		InstanceID: instanceID,
		NodeID:     nodeID,
		Sequence:   sequence,
		Status:     approval.NodeVisitActive,
	}
	_, err := db.NewInsert().Model(visit).Exec(ctx)
	require.NoError(t, err, "Should insert node visit")

	return visit
}

// ensureActiveVisit returns the node's open visit, recording one when the
// fixture has not opened it yet (sequence = the instance's next step number).
// Task-insert helpers call it so every fixture task binds to a visit without
// each call site managing visit state.
//
//nolint:revive // t testing.TB is conventionally the first parameter in test helpers
func ensureActiveVisit(
	t require.TestingT,
	ctx context.Context,
	db orm.DB,
	tenantID, instanceID, nodeID string,
) *approval.NodeVisit {
	var visit approval.NodeVisit

	err := db.NewSelect().Model(&visit).
		Where(func(cb orm.ConditionBuilder) {
			cb.Equals("instance_id", instanceID).
				Equals("node_id", nodeID).
				Equals("status", approval.NodeVisitActive)
		}).
		Scan(ctx)
	if err == nil {
		return &visit
	}

	require.True(t, result.IsRecordNotFound(err), "Active-visit lookup should only miss, not fail: %v", err)

	count, err := db.NewSelect().Model((*approval.NodeVisit)(nil)).
		Where(func(cb orm.ConditionBuilder) { cb.Equals("instance_id", instanceID) }).
		Count(ctx)
	require.NoError(t, err, "Should count instance visits")

	return insertActiveVisit(t, ctx, db, tenantID, instanceID, nodeID, int(count)+1)
}

// insertConcludedVisit seeds a finished traversal of the node — the shape a
// legitimate rollback target has (the flow has actually been there).
//
//nolint:revive // t testing.TB is conventionally the first parameter in test helpers
func insertConcludedVisit(
	t require.TestingT,
	ctx context.Context,
	db orm.DB,
	tenantID, instanceID, nodeID string,
) *approval.NodeVisit {
	count, err := db.NewSelect().Model((*approval.NodeVisit)(nil)).
		Where(func(cb orm.ConditionBuilder) { cb.Equals("instance_id", instanceID) }).
		Count(ctx)
	require.NoError(t, err, "Should count instance visits")

	visit := insertActiveVisit(t, ctx, db, tenantID, instanceID, nodeID, int(count)+1)

	_, err = db.NewUpdate().Model((*approval.NodeVisit)(nil)).
		Set("status", approval.NodeVisitPassed).
		Where(func(cb orm.ConditionBuilder) { cb.PKEquals(visit.ID) }).
		Exec(ctx)
	require.NoError(t, err, "Should conclude the seeded visit")

	visit.Status = approval.NodeVisitPassed

	return visit
}

// setupRunningInstance creates a running instance with an open visit and a
// pending task for the given assignee on the fixture's approval node.
//
//nolint:revive // t testing.TB is conventionally the first parameter in test helpers
func setupRunningInstance(
	t require.TestingT,
	ctx context.Context,
	db orm.DB,
	fixture *FlowFixture,
	assigneeID string,
) (*approval.Instance, *approval.Task) {
	approvalNodeID, ok := fixture.NodeIDs["approval-1"]
	require.True(t, ok, "Should find approval node ID")

	inst := &approval.Instance{
		TenantID:      "default",
		FlowID:        fixture.FlowID,
		FlowVersionID: fixture.VersionID,
		Title:         "Test Instance",
		InstanceNo:    "TEST-001",
		ApplicantID:   "applicant-1",
		Status:        approval.InstanceRunning,
		CurrentNodeID: &approvalNodeID,
	}
	_, err := db.NewInsert().Model(inst).Exec(ctx)
	require.NoError(t, err, "Should insert instance")

	visit := insertActiveVisit(t, ctx, db, "default", inst.ID, approvalNodeID, 1)

	task := &approval.Task{
		TenantID:   "default",
		InstanceID: inst.ID,
		NodeID:     approvalNodeID,
		VisitID:    visit.ID,
		AssigneeID: assigneeID,
		SortOrder:  1,
		Status:     approval.TaskPending,
	}
	_, err = db.NewInsert().Model(task).Exec(ctx)
	require.NoError(t, err, "Should insert task")

	return inst, task
}

// setupFormFieldInstance publishes the given form-field schema on the fixture
// version, then creates a running instance whose current node carries the given
// kind and field permissions, plus a pending task for assigneeID. It returns the
// instance and task so the form-validation and required-permission tests share
// one setup. The node uses PassAll, so a lone approval would complete it —
// callers that need it to stay running after one decision add a pending peer.
//
//nolint:revive // t testing.TB is conventionally the first parameter in test helpers
func setupFormFieldInstance(
	t testing.TB,
	ctx context.Context,
	db orm.DB,
	fixture *FlowFixture,
	nodeKind approval.NodeKind,
	permissions map[string]approval.Permission,
	fields []approval.FormFieldDefinition,
	instanceFormData map[string]any,
	assigneeID string,
) (*approval.Instance, *approval.Task) {
	setPublishedFormFields(t, ctx, db, fixture.VersionID, fields)

	node := &approval.FlowNode{
		FlowVersionID:    fixture.VersionID,
		Key:              "form-field-node-" + assigneeID,
		Kind:             nodeKind,
		Name:             "Form Field Node",
		ApprovalMethod:   approval.ApprovalParallel,
		PassRule:         approval.PassAll,
		FieldPermissions: permissions,
	}
	_, err := db.NewInsert().Model(node).Exec(ctx)
	require.NoError(t, err, "Should insert form-field node")

	inst := &approval.Instance{
		TenantID:      "default",
		FlowID:        fixture.FlowID,
		FlowVersionID: fixture.VersionID,
		Title:         "Form Field Test",
		InstanceNo:    "FF-" + assigneeID,
		ApplicantID:   "applicant-1",
		Status:        approval.InstanceRunning,
		CurrentNodeID: &node.ID,
		FormData:      instanceFormData,
	}
	_, err = db.NewInsert().Model(inst).Exec(ctx)
	require.NoError(t, err, "Should insert form-field instance")

	task := &approval.Task{
		TenantID:   "default",
		InstanceID: inst.ID,
		NodeID:     node.ID,
		VisitID:    ensureActiveVisit(t, ctx, db, "default", inst.ID, node.ID).ID,
		AssigneeID: assigneeID,
		SortOrder:  1,
		Status:     approval.TaskPending,
	}
	_, err = db.NewInsert().Model(task).Exec(ctx)
	require.NoError(t, err, "Should insert form-field task")

	return inst, task
}
