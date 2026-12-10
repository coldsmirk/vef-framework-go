package resource_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"

	"go.uber.org/fx"

	"github.com/coldsmirk/vef-framework-go/approval"
	"github.com/coldsmirk/vef-framework-go/config"
	iapproval "github.com/coldsmirk/vef-framework-go/internal/approval"
	"github.com/coldsmirk/vef-framework-go/internal/apptest"
	"github.com/coldsmirk/vef-framework-go/internal/orm"
	"github.com/coldsmirk/vef-framework-go/internal/testx"
	"github.com/coldsmirk/vef-framework-go/security"
)

// newApprovalConfig builds an ApprovalConfig pre-populated with defaults so
// tests don't have to mirror every interval/retention value.
func newApprovalConfig() *config.ApprovalConfig {
	cfg := &config.ApprovalConfig{AutoMigrate: true}
	cfg.ApplyDefaults()

	return cfg
}

// --- Mock implementations ---

// MockAssigneeService is a no-op implementation of approval.AssigneeService for testing.
type MockAssigneeService struct{}

func (*MockAssigneeService) GetSuperior(context.Context, string) (*approval.UserInfo, error) {
	return nil, errors.New("not implemented")
}

func (*MockAssigneeService) GetDepartmentLeaders(context.Context, string) ([]approval.UserInfo, error) {
	return nil, errors.New("not implemented")
}

func (*MockAssigneeService) GetRoleUsers(context.Context, string) ([]approval.UserInfo, error) {
	return nil, errors.New("not implemented")
}

// unknownUserPrefix marks IDs MockUserInfoResolver does not know as users.
const unknownUserPrefix = "unknown-"

// MockUserInfoResolver names every user after its ID, except IDs carrying
// unknownUserPrefix, which it answers the way a host answers an ID with no
// matching account: present, with an empty name.
type MockUserInfoResolver struct{}

func (*MockUserInfoResolver) ResolveUsers(_ context.Context, userIDs []string) (map[string]approval.UserInfo, error) {
	result := make(map[string]approval.UserInfo, len(userIDs))
	for _, id := range userIDs {
		if strings.HasPrefix(id, unknownUserPrefix) {
			result[id] = approval.UserInfo{ID: id}

			continue
		}

		result[id] = approval.UserInfo{ID: id, Name: id}
	}

	return result, nil
}

// MockPrincipalDepartmentResolver is a test implementation of approval.PrincipalDepartmentResolver.
type MockPrincipalDepartmentResolver struct{}

func (*MockPrincipalDepartmentResolver) Resolve(context.Context, *security.Principal) (departmentID, departmentName *string, err error) {
	return nil, nil, nil
}

// MockPermissionChecker always grants permission in tests.
type MockPermissionChecker struct{}

func (*MockPermissionChecker) HasPermission(context.Context, *security.Principal, string) (bool, error) {
	return true, nil
}

// MockInstanceNoGenerator is a test implementation of approval.InstanceNoGenerator.
type MockInstanceNoGenerator struct {
	counter atomic.Int64
}

func (g *MockInstanceNoGenerator) Generate(_ context.Context, _, flowCode string) (string, error) {
	n := g.counter.Add(1)

	return fmt.Sprintf("%s-%04d", flowCode, n), nil
}

// --- App setup helper ---

// setupResourceApp creates a Postgres container, boots the full app with approval modules,
// and returns the orm.DB and a JWT token for authenticated requests. Extra fx
// options let a suite override a framework binding (e.g. the form-schema parser)
// in the composed graph.
func setupResourceApp(s *apptest.Suite, extra ...fx.Option) (orm.DB, string) {
	ctx := context.Background()
	pgContainer := testx.NewPostgresContainer(ctx, s.T())

	var db orm.DB

	opts := []fx.Option{
		fx.Replace(
			// The primary data source is read from DataSourcesConfig; replacing a
			// lone DataSourceConfig would leave the app on the harness's default
			// in-memory SQLite while the container idled.
			&config.DataSourcesConfig{Map: map[string]config.DataSourceConfig{
				config.PrimaryDataSourceName: *pgContainer.DataSource,
			}},
			&security.JWTConfig{
				Secret:   security.DefaultJWTSecret,
				Audience: "test_app",
			},
			newApprovalConfig(),
		),
		iapproval.Module,
		fx.Provide(
			fx.Annotate(func() approval.AssigneeService { return &MockAssigneeService{} }, fx.As(new(approval.AssigneeService))),
			fx.Annotate(func() approval.UserInfoResolver { return &MockUserInfoResolver{} }, fx.As(new(approval.UserInfoResolver))),
			fx.Annotate(func() approval.PrincipalDepartmentResolver { return &MockPrincipalDepartmentResolver{} }, fx.As(new(approval.PrincipalDepartmentResolver))),
			fx.Annotate(func() approval.InstanceNoGenerator { return &MockInstanceNoGenerator{} }, fx.As(new(approval.InstanceNoGenerator))),
		),
		fx.Decorate(
			fx.Annotate(func() security.PermissionChecker { return &MockPermissionChecker{} }, fx.As(new(security.PermissionChecker))),
		),
		fx.Populate(&db),
	}
	s.SetupApp(append(opts, extra...)...)

	// Test admin carries SuperAdminRole so existing tests (which call admin
	// queries without a TenantID filter) keep working after the G1
	// cross-tenant guard. Tests that need to verify the guard itself can
	// generate a non-super-admin token explicitly.
	token := s.GenerateToken(security.NewUser("test-admin", "admin", "admin", approval.SuperAdminRole))

	return db, token
}

// testTenant is the tenant identifier baked into every test principal so the
// strict CallerContext semantics (introduced in the security re-audit) treat
// requests as belonging to a known tenant. Test fixtures create flows /
// instances under the same tenant so the tenant guard passes naturally.
const testTenant = "default"

// newTenantUser wraps security.NewUser with tenant_id baked into the
// principal's Details map. Resource handlers resolve the tenant via the
// DefaultPrincipalTenantResolver, which probes Details for "tenant_id" —
// without this helper test users would resolve to a zero CallerContext and
// hit the strict deny path before any business logic ran.
func newTenantUser(id, name string, roles ...string) *security.Principal {
	p := security.NewUser(id, name, roles...)
	p.Details = map[string]any{"tenant_id": testTenant}

	return p
}

// --- Cleanup helpers ---

// deleteAll removes all rows from the given models in order (FK-safe).
func deleteAll(ctx context.Context, db orm.DB, models ...any) {
	for _, model := range models {
		_, _ = db.NewDelete().Model(model).Where(func(cb orm.ConditionBuilder) { cb.IsNotNull("id") }).Exec(ctx)
	}
}

// cleanRuntimeData removes runtime data (instances, tasks, etc.) while preserving flow definitions.
func cleanRuntimeData(ctx context.Context, db orm.DB) {
	deleteAll(ctx, db,
		(*approval.VoidRecord)(nil),
		(*approval.ActionLog)(nil),
		(*approval.UrgeRecord)(nil),
		(*approval.CCRecord)(nil),
		(*approval.Task)(nil),
		(*approval.BusinessProjection)(nil),
		(*approval.Instance)(nil),
	)
}

// cleanAllApprovalData removes all approval data in FK-safe order.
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

// --- JSON helper ---

// mustMarshal marshals v to json.RawMessage, panicking on failure so a broken
// fixture surfaces immediately instead of silently becoming "{}".
func mustMarshal(v any) json.RawMessage {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}

	return data
}

// toMap converts a struct to map[string]any via JSON round-trip, matching the
// plain-map shape a JSON client submits in RPC Params.
func toMap(v any) map[string]any {
	data, err := json.Marshal(v)
	if err != nil {
		return map[string]any{}
	}

	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		return map[string]any{}
	}

	return m
}

// --- Flow definition builders ---

// simpleFlowDef returns a minimal valid flow definition: Start → End.
func simpleFlowDef() approval.FlowDefinition {
	return approval.FlowDefinition{
		Nodes: []approval.NodeDefinition{
			{ID: "start-1", Kind: approval.NodeStart, Data: mustMarshal(approval.StartNodeData{Name: "开始"})},
			{ID: "end-1", Kind: approval.NodeEnd, Data: mustMarshal(approval.EndNodeData{Name: "结束"})},
		},
		Edges: []approval.EdgeDefinition{
			{ID: "edge-1", Source: "start-1", Target: "end-1"},
		},
	}
}

// approvalFlowDef returns a flow definition with an approval node: Start → Approval → End.
// The approval node has rollback, add/remove assignee, opinion required, transfer, and manual CC enabled.
func approvalFlowDef() approval.FlowDefinition {
	return approval.FlowDefinition{
		Nodes: []approval.NodeDefinition{
			{ID: "start-1", Kind: approval.NodeStart, Data: mustMarshal(approval.StartNodeData{Name: "开始"})},
			{
				ID:   "approval-1",
				Kind: approval.NodeApproval,
				Data: mustMarshal(approval.ApprovalNodeData{
					Name: "审批",
					Assignees: []approval.AssigneeDefinition{
						{Kind: approval.AssigneeUser, IDs: []string{"test-admin"}, SortOrder: 1},
					},
					CCs: []approval.CCDefinition{
						{Kind: approval.CCUser, IDs: []string{"cc-user-1"}, Timing: approval.CCTimingAlways},
					},
					ExecutionType:           approval.ExecutionManual,
					EmptyAssigneeAction:     approval.EmptyAssigneeAutoPass,
					IsTransferAllowed:       new(true),
					IsOpinionRequired:       true,
					IsManualCCAllowed:       new(true),
					ApprovalMethod:          approval.ApprovalSequential,
					PassRule:                approval.PassAll,
					IsRollbackAllowed:       new(true),
					RollbackType:            approval.RollbackPrevious,
					IsAddAssigneeAllowed:    new(true),
					AddAssigneeTypes:        []approval.AddAssigneeType{approval.AddAssigneeBefore, approval.AddAssigneeAfter},
					IsRemoveAssigneeAllowed: new(true),
				}),
			},
			{ID: "end-1", Kind: approval.NodeEnd, Data: mustMarshal(approval.EndNodeData{Name: "结束"})},
		},
		Edges: []approval.EdgeDefinition{
			{ID: "edge-1", Source: "start-1", Target: "approval-1"},
			{ID: "edge-2", Source: "approval-1", Target: "end-1"},
		},
	}
}

// complexFlowDef returns a flow with a condition node:
// Start → Condition → [branch "amount>1000": Approval → End] / [default: Handle → End].
func complexFlowDef() approval.FlowDefinition {
	branchHighID := "branch-high"
	branchDefaultID := "branch-default"

	return approval.FlowDefinition{
		Nodes: []approval.NodeDefinition{
			{ID: "start-1", Kind: approval.NodeStart, Data: mustMarshal(approval.StartNodeData{Name: "开始"})},
			{
				ID:   "condition-1",
				Kind: approval.NodeCondition,
				Data: mustMarshal(approval.ConditionNodeData{
					Name: "条件分支",
					Branches: []approval.ConditionBranch{
						{
							ID:    branchHighID,
							Label: "大额审批",
							ConditionGroups: []approval.ConditionGroup{
								{Conditions: []approval.Condition{
									{Kind: approval.ConditionField, Subject: "amount", Operator: "gt", Value: 1000},
								}},
							},
							Priority: 1,
						},
						{
							ID:        branchDefaultID,
							Label:     "默认处理",
							IsDefault: true,
							Priority:  2,
						},
					},
				}),
			},
			{
				ID:   "approval-high",
				Kind: approval.NodeApproval,
				Data: mustMarshal(approval.ApprovalNodeData{
					Name: "大额审批",
					Assignees: []approval.AssigneeDefinition{
						{Kind: approval.AssigneeUser, IDs: []string{"manager-1"}, SortOrder: 1},
					},
					ExecutionType:       approval.ExecutionManual,
					EmptyAssigneeAction: approval.EmptyAssigneeAutoPass,
					IsTransferAllowed:   new(true),
					ApprovalMethod:      approval.ApprovalSequential,
					PassRule:            approval.PassAll,
				}),
			},
			{
				ID:   "handle-default",
				Kind: approval.NodeHandle,
				Data: mustMarshal(approval.HandleNodeData{
					Name: "默认办理",
					Assignees: []approval.AssigneeDefinition{
						{Kind: approval.AssigneeUser, IDs: []string{"handler-1"}, SortOrder: 1},
					},
					ExecutionType:       approval.ExecutionManual,
					EmptyAssigneeAction: approval.EmptyAssigneeAutoPass,
				}),
			},
			{ID: "end-1", Kind: approval.NodeEnd, Data: mustMarshal(approval.EndNodeData{Name: "结束"})},
		},
		Edges: []approval.EdgeDefinition{
			{ID: "edge-1", Source: "start-1", Target: "condition-1"},
			{ID: "edge-2", Source: "condition-1", Target: "approval-high", SourceHandle: &branchHighID},
			{ID: "edge-3", Source: "condition-1", Target: "handle-default", SourceHandle: &branchDefaultID},
			{ID: "edge-4", Source: "approval-high", Target: "end-1"},
			{ID: "edge-5", Source: "handle-default", Target: "end-1"},
		},
	}
}

// parallelApprovalFlowDef returns a flow with a parallel approval node:
// Start → Approval(parallel, passAll, 2 assignees: test-admin + approver-2) → End.
func parallelApprovalFlowDef() approval.FlowDefinition {
	return approval.FlowDefinition{
		Nodes: []approval.NodeDefinition{
			{ID: "start-1", Kind: approval.NodeStart, Data: mustMarshal(approval.StartNodeData{Name: "开始"})},
			{
				ID:   "approval-1",
				Kind: approval.NodeApproval,
				Data: mustMarshal(approval.ApprovalNodeData{
					Name: "会签审批",
					Assignees: []approval.AssigneeDefinition{
						{Kind: approval.AssigneeUser, IDs: []string{"test-admin"}, SortOrder: 1},
						{Kind: approval.AssigneeUser, IDs: []string{"approver-2"}, SortOrder: 2},
					},
					ExecutionType:       approval.ExecutionManual,
					EmptyAssigneeAction: approval.EmptyAssigneeAutoPass,
					ApprovalMethod:      approval.ApprovalParallel,
					PassRule:            approval.PassAll,
				}),
			},
			{ID: "end-1", Kind: approval.NodeEnd, Data: mustMarshal(approval.EndNodeData{Name: "结束"})},
		},
		Edges: []approval.EdgeDefinition{
			{ID: "edge-1", Source: "start-1", Target: "approval-1"},
			{ID: "edge-2", Source: "approval-1", Target: "end-1"},
		},
	}
}

// formFieldFlowDef returns a flow whose approver the applicant picks:
// Start → Approval(assignees read from the "approver" form field) → End.
func formFieldFlowDef() approval.FlowDefinition {
	return approval.FlowDefinition{
		Nodes: []approval.NodeDefinition{
			{ID: "start-1", Kind: approval.NodeStart, Data: mustMarshal(approval.StartNodeData{Name: "开始"})},
			{
				ID:   "approval-1",
				Kind: approval.NodeApproval,
				Data: mustMarshal(approval.ApprovalNodeData{
					Name: "审批",
					Assignees: []approval.AssigneeDefinition{
						{Kind: approval.AssigneeFormField, FormField: new("approver"), SortOrder: 1},
					},
					ExecutionType:       approval.ExecutionManual,
					EmptyAssigneeAction: approval.EmptyAssigneeAutoPass,
					ApprovalMethod:      approval.ApprovalSequential,
					PassRule:            approval.PassAll,
				}),
			},
			{ID: "end-1", Kind: approval.NodeEnd, Data: mustMarshal(approval.EndNodeData{Name: "结束"})},
		},
		Edges: []approval.EdgeDefinition{
			{ID: "edge-1", Source: "start-1", Target: "approval-1"},
			{ID: "edge-2", Source: "approval-1", Target: "end-1"},
		},
	}
}

// noManualCCFlowDef returns a flow with an approval node that disallows manual CC:
// Start → Approval(sequential, 1 assignee, IsManualCCAllowed=false) → End.
func noManualCCFlowDef() approval.FlowDefinition {
	return approval.FlowDefinition{
		Nodes: []approval.NodeDefinition{
			{ID: "start-1", Kind: approval.NodeStart, Data: mustMarshal(approval.StartNodeData{Name: "开始"})},
			{
				ID:   "approval-1",
				Kind: approval.NodeApproval,
				Data: mustMarshal(approval.ApprovalNodeData{
					Name: "审批",
					Assignees: []approval.AssigneeDefinition{
						{Kind: approval.AssigneeUser, IDs: []string{"test-admin"}, SortOrder: 1},
					},
					ExecutionType:       approval.ExecutionManual,
					EmptyAssigneeAction: approval.EmptyAssigneeAutoPass,
					IsManualCCAllowed:   new(false),
					ApprovalMethod:      approval.ApprovalSequential,
					PassRule:            approval.PassAll,
				}),
			},
			{ID: "end-1", Kind: approval.NodeEnd, Data: mustMarshal(approval.EndNodeData{Name: "结束"})},
		},
		Edges: []approval.EdgeDefinition{
			{ID: "edge-1", Source: "start-1", Target: "approval-1"},
			{ID: "edge-2", Source: "approval-1", Target: "end-1"},
		},
	}
}
