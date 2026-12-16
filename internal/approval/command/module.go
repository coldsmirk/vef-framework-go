package command

import (
	"go.uber.org/fx"

	"github.com/coldsmirk/vef-framework-go/internal/cqrs"
)

// Module provides all command handlers and registers them with the Bus.
var Module = fx.Module(
	"vef:approval:command",

	fx.Provide(
		fx.Private,
		// Commands — Flow
		NewCreateFlowHandler,
		NewDeployFlowHandler,
		NewPublishVersionHandler,
		NewUpdateFlowHandler,
		NewToggleFlowActiveHandler,
		NewAssignFlowBusinessKindHandler,
		// Commands — Task processing
		NewApproveTaskHandler,
		NewRejectTaskHandler,
		NewTransferTaskHandler,
		NewRollbackTaskHandler,
		// Commands — Instance lifecycle & runtime operations
		NewStartInstanceHandler,
		NewWithdrawInstanceHandler,
		NewResubmitInstanceHandler,
		NewAddCCHandler,
		NewSaveAnnotationHandler, NewDeleteAnnotationHandler,
		NewMarkCCReadHandler,
		NewAddAssigneeHandler,
		NewRemoveAssigneeHandler,
		NewUrgeTaskHandler,
		NewVoidInstanceHandler,
		NewTerminateInstanceHandler,
		NewReassignTaskHandler,
		NewApplyHandoversHandler,
		NewRetryBusinessProjectionHandler,
	),

	fx.Invoke(registerHandlers),
)

//nolint:revive // FX dependency injection requires all handlers as parameters
func registerHandlers(
	bus cqrs.Bus,
	createFlow *CreateFlowHandler,
	deployFlow *DeployFlowHandler,
	publishVersion *PublishVersionHandler,
	updateFlow *UpdateFlowHandler,
	toggleFlowActive *ToggleFlowActiveHandler,
	assignFlowBusinessKind *AssignFlowBusinessKindHandler,
	approveTask *ApproveTaskHandler,
	rejectTask *RejectTaskHandler,
	transferTask *TransferTaskHandler,
	rollbackTask *RollbackTaskHandler,
	startInstance *StartInstanceHandler,
	withdraw *WithdrawInstanceHandler,
	resubmit *ResubmitInstanceHandler,
	addCC *AddCCHandler,
	saveAnnotation *SaveAnnotationHandler, deleteAnnotation *DeleteAnnotationHandler,
	markCCRead *MarkCCReadHandler,
	addAssignee *AddAssigneeHandler,
	removeAssignee *RemoveAssigneeHandler,
	urgeTask *UrgeTaskHandler,
	voidInstance *VoidInstanceHandler,
	terminateInstance *TerminateInstanceHandler,
	reassignTask *ReassignTaskHandler,
	applyHandovers *ApplyHandoversHandler,
	retryBusinessProjection *RetryBusinessProjectionHandler,
) {
	// Commands — Flow
	cqrs.Register(bus, createFlow)
	cqrs.Register(bus, deployFlow)
	cqrs.Register(bus, publishVersion)
	cqrs.Register(bus, updateFlow)
	cqrs.Register(bus, toggleFlowActive)
	cqrs.Register(bus, assignFlowBusinessKind)

	// Commands — Task processing
	cqrs.Register(bus, approveTask)
	cqrs.Register(bus, rejectTask)
	cqrs.Register(bus, transferTask)
	cqrs.Register(bus, rollbackTask)

	// Commands — Instance lifecycle & runtime operations
	cqrs.Register(bus, startInstance)
	cqrs.Register(bus, withdraw)
	cqrs.Register(bus, resubmit)
	cqrs.Register(bus, addCC)
	cqrs.Register(bus, saveAnnotation)
	cqrs.Register(bus, deleteAnnotation)
	cqrs.Register(bus, markCCRead)
	cqrs.Register(bus, addAssignee)
	cqrs.Register(bus, removeAssignee)
	cqrs.Register(bus, urgeTask)
	cqrs.Register(bus, voidInstance)
	cqrs.Register(bus, terminateInstance)
	cqrs.Register(bus, reassignTask)
	cqrs.Register(bus, applyHandovers)
	cqrs.Register(bus, retryBusinessProjection)
}
