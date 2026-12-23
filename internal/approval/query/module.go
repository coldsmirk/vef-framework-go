package query

import (
	"go.uber.org/fx"

	"github.com/coldsmirk/vef-framework-go/internal/cqrs"
)

// Module provides all query handlers and registers them with the Bus.
var Module = fx.Module(
	"vef:approval:query",

	fx.Provide(
		fx.Private,
		NewGetFlowGraphHandler,
		NewFindMyInitiatedHandler,
		NewFindMyPendingTasksHandler,
		NewFindMyCompletedTasksHandler,
		NewFindMyCCRecordsHandler,
		NewGetMyPendingCountsHandler,
		NewGetMyInstanceDetailHandler,
		NewGetInstanceProgressHandler,
		NewFindAvailableFlowsHandler,
		NewGetStartFormHandler,
		NewFindAdminInstancesHandler,
		NewFindAdminTasksHandler,
		NewGetAdminInstanceDetailHandler,
		NewFindAdminActionLogsHandler,
		NewFindAdminBusinessProjectionsHandler,
		NewFindFlowsHandler,
		NewFindFlowVersionsHandler,
		NewFindFlowInitiatorsHandler,
		NewListBusinessKindsHandler,
		NewListKindOptionsHandler,
		NewPlanVoidHandler,
		NewGetMetricsHandler,
		NewPreviewFormMigrationHandler,
	),

	fx.Invoke(registerHandlers),
)

//nolint:revive // FX dependency injection requires all handlers as parameters
func registerHandlers(
	bus cqrs.Bus,
	getFlowGraph *GetFlowGraphHandler,
	findMyInitiated *FindMyInitiatedHandler,
	findMyPendingTasks *FindMyPendingTasksHandler,
	findMyCompletedTasks *FindMyCompletedTasksHandler,
	findMyCCRecords *FindMyCCRecordsHandler,
	getMyPendingCounts *GetMyPendingCountsHandler,
	getMyInstanceDetail *GetMyInstanceDetailHandler,
	getInstanceProgress *GetInstanceProgressHandler,
	findAvailableFlows *FindAvailableFlowsHandler,
	getStartForm *GetStartFormHandler,
	findAdminInstances *FindAdminInstancesHandler,
	findAdminTasks *FindAdminTasksHandler,
	getAdminInstanceDetail *GetAdminInstanceDetailHandler,
	findAdminActionLogs *FindAdminActionLogsHandler,
	findAdminBusinessProjections *FindAdminBusinessProjectionsHandler,
	findFlows *FindFlowsHandler,
	findFlowVersions *FindFlowVersionsHandler,
	findFlowInitiators *FindFlowInitiatorsHandler,
	businessKinds *ListBusinessKindsHandler,
	listKindOptions *ListKindOptionsHandler,
	planVoid *PlanVoidHandler,
	getMetrics *GetMetricsHandler,
	previewFormMigration *PreviewFormMigrationHandler,
) {
	cqrs.Register(bus, getFlowGraph)
	cqrs.Register(bus, findMyInitiated)
	cqrs.Register(bus, findMyPendingTasks)
	cqrs.Register(bus, findMyCompletedTasks)
	cqrs.Register(bus, findMyCCRecords)
	cqrs.Register(bus, getMyPendingCounts)
	cqrs.Register(bus, getMyInstanceDetail)
	cqrs.Register(bus, getInstanceProgress)
	cqrs.Register(bus, findAvailableFlows)
	cqrs.Register(bus, getStartForm)
	cqrs.Register(bus, findAdminInstances)
	cqrs.Register(bus, findAdminTasks)
	cqrs.Register(bus, getAdminInstanceDetail)
	cqrs.Register(bus, findAdminActionLogs)
	cqrs.Register(bus, findAdminBusinessProjections)
	cqrs.Register(bus, findFlows)
	cqrs.Register(bus, findFlowVersions)
	cqrs.Register(bus, findFlowInitiators)
	cqrs.Register(bus, businessKinds)
	cqrs.Register(bus, listKindOptions)
	cqrs.Register(bus, planVoid)
	cqrs.Register(bus, getMetrics)
	cqrs.Register(bus, previewFormMigration)
}
