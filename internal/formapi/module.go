package formapi

import (
	"go.uber.org/fx"

	"github.com/coldsmirk/vef-framework-go/api"
)

// Module provides the optional form API catalog feature: the sys_form_api table
// migration and boot-time schema verification, lazy API descriptor indexing,
// and the sys/form_api RPC resource.
var Module = fx.Module(
	"vef:formapi",
	fx.Provide(newService, fx.Private),
	fx.Provide(
		fx.Annotate(
			newResource,
			fx.ResultTags(`group:"vef:api:resources"`),
		),
	),
	fx.Invoke(bindEngine, registerMigration),
)

func bindEngine(svc *service, engine api.Engine) error {
	inspector, ok := engine.(api.EngineInspector)
	if !ok {
		return ErrEngineInspectorUnsupported
	}

	svc.bindInspector(inspector)

	return nil
}
