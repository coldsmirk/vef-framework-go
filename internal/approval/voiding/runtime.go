package voiding

import (
	"go.uber.org/fx"

	"github.com/coldsmirk/vef-framework-go/approval"
	"github.com/coldsmirk/vef-framework-go/event"
	"github.com/coldsmirk/vef-framework-go/internal/approval/binding"
	"github.com/coldsmirk/vef-framework-go/internal/approval/business"
	"github.com/coldsmirk/vef-framework-go/internal/approval/engine"
	"github.com/coldsmirk/vef-framework-go/internal/approval/service"
)

type Runtime struct {
	fx.Out

	Registry  *business.Registry
	Hooks     *engine.LifecycleHookRunner
	Instances *service.InstanceService
	Core      *Core
}

// NewRuntime wires the request handler to the same lifecycle runner that invokes
// it. An approved request can then reverse its target inside the decision transaction.
func NewRuntime(hosts []approval.BusinessHandler, defs *service.FlowDefinitionService, projector engine.InstanceProjector, hooks []approval.InstanceLifecycleHook, bus event.Bus) (Runtime, error) {
	request := &RequestHandler{}

	registry, err := business.NewRegistry(hosts, func(d approval.BusinessKindDescriptor) error {
		if err := defs.ValidateFormFields(d.FormFields); err != nil {
			return err
		}

		_, err := binding.NormalizeConfig(d.Binding)

		return err
	}, request)
	if err != nil {
		return Runtime{}, err
	}

	runner := engine.NewLifecycleHookRunner(projector, hooks, registry)
	instances := service.NewInstanceService(runner)
	request.core = NewCore(instances, registry, bus)

	return Runtime{Registry: registry, Hooks: runner, Instances: instances, Core: request.core}, nil
}
