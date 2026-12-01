package config

import (
	"fmt"

	"github.com/coldsmirk/vef-framework-go/config"
)

// unmarshalConfig is a generic helper that unmarshals configuration from a given key.
func unmarshalConfig[T any](cfg config.Config, key string, target *T) (*T, error) {
	if err := cfg.Unmarshal(key, target); err != nil {
		return nil, fmt.Errorf("failed to unmarshal %s config: %w", key, err)
	}

	return target, nil
}

func newAppConfig(cfg config.Config) (*config.AppConfig, error) {
	return unmarshalConfig(cfg, "vef.app", new(config.AppConfig))
}

func newAPIConfig(cfg config.Config) (*config.APIConfig, error) {
	apiConfig, err := unmarshalConfig(cfg, "vef.api", new(config.APIConfig))
	if err != nil {
		return nil, err
	}

	if err := apiConfig.Validate(); err != nil {
		return nil, err
	}

	return apiConfig, nil
}

func newCORSConfig(cfg config.Config) (*config.CORSConfig, error) {
	return unmarshalConfig(cfg, "vef.cors", new(config.CORSConfig))
}

func newSecurityConfig(cfg config.Config) (*config.SecurityConfig, error) {
	return unmarshalConfig(cfg, "vef.security", new(config.SecurityConfig))
}

func newRedisConfig(cfg config.Config) (*config.RedisConfig, error) {
	return unmarshalConfig(cfg, "vef.redis", new(config.RedisConfig))
}

func newStorageConfig(cfg config.Config) (*config.StorageConfig, error) {
	return unmarshalConfig(cfg, "vef.storage", new(config.StorageConfig))
}

func newMonitorConfig(cfg config.Config) (*config.MonitorConfig, error) {
	return unmarshalConfig(cfg, "vef.monitor", new(config.MonitorConfig))
}

func newMCPConfig(cfg config.Config) (*config.MCPConfig, error) {
	return unmarshalConfig(cfg, "vef.mcp", new(config.MCPConfig))
}

func newPushConfig(cfg config.Config) (*config.PushConfig, error) {
	return unmarshalConfig(cfg, "vef.push", new(config.PushConfig))
}

func newApprovalConfig(cfg config.Config) (*config.ApprovalConfig, error) {
	approvalConfig, err := unmarshalConfig(cfg, "vef.approval", new(config.ApprovalConfig))
	if err != nil {
		return nil, err
	}

	approvalConfig.ApplyDefaults()

	if err := approvalConfig.Validate(); err != nil {
		return nil, err
	}

	return approvalConfig, nil
}

func newEventConfig(cfg config.Config) (*config.EventConfig, error) {
	return unmarshalConfig(cfg, "vef.event", new(config.EventConfig))
}

func newIntegrationConfig(cfg config.Config) (*config.IntegrationConfig, error) {
	integrationConfig, err := unmarshalConfig(cfg, "vef.integration", new(config.IntegrationConfig))
	if err != nil {
		return nil, err
	}

	if err := integrationConfig.Validate(); err != nil {
		return nil, err
	}

	return integrationConfig, nil
}

func newCalendarConfig(cfg config.Config) (*config.CalendarConfig, error) {
	c, err := unmarshalConfig(cfg, "vef.calendar", new(config.CalendarConfig))
	if err != nil {
		return nil, err
	}

	return c, c.Validate()
}

func newCronConfig(cfg config.Config) (*config.CronConfig, error) {
	cronConfig, err := unmarshalConfig(cfg, "vef.cron", new(config.CronConfig))
	if err != nil {
		return nil, err
	}

	if err := cronConfig.Validate(); err != nil {
		return nil, err
	}

	return cronConfig, nil
}

func newFormAPIConfig(cfg config.Config) (*config.FormAPIConfig, error) {
	return unmarshalConfig(cfg, "vef.form_api", new(config.FormAPIConfig))
}
