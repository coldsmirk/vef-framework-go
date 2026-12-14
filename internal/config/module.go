package config

import (
	"go.uber.org/fx"
)

var Module = fx.Module(
	"vef:config",
	fx.Provide(
		Load,
		newAppConfig,
		newAPIConfig,
		NewDataSourcesConfig,
		newCORSConfig,
		newSecurityConfig,
		newRedisConfig,
		newStorageConfig,
		newMonitorConfig,
		newMCPConfig,
		newPushConfig,
		newApprovalConfig,
		newEventConfig,
		newIntegrationConfig,
		newCronConfig,
		newCalendarConfig,
		newFormAPIConfig,
	),
)
