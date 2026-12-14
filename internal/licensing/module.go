package licensing

import (
	"go.uber.org/fx"

	"github.com/coldsmirk/vef-framework-go/cron"
	"github.com/coldsmirk/vef-framework-go/licensing"
)

// Module wires the runtime half of licensing around the decision boot took
// before the graph was built: the injectable licensing.Service, the API check,
// the sys/license resource and the periodic refresh.
func Module(boot *Boot) fx.Option {
	return fx.Module(
		"vef:license",
		fx.Supply(boot),
		fx.Provide(newService, fx.Private),
		fx.Provide(
			func(svc *service) licensing.Service { return svc },
			fx.Annotate(
				newMiddleware,
				fx.ResultTags(`group:"vef:api:middlewares"`),
			),
			fx.Annotate(
				newResource,
				fx.ResultTags(`group:"vef:api:resources"`),
			),
		),
		fx.Invoke(registerRefresh),
	)
}

func registerRefresh(scheduler cron.Scheduler, svc *service) error {
	_, err := scheduler.NewJob(cron.NewDurationJob(
		refreshInterval,
		cron.WithName("license:refresh"),
		cron.WithTags("license"),
		cron.WithTask(svc.refreshTask),
	))

	return err
}
