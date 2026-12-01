package config

import (
	"go.uber.org/fx"
)

var Module = fx.Module(
	"vef:config",
	fx.Provide(
		newConfig,
		newAppConfig,
		newAPIConfig,
		newDataSourcesConfig,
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
