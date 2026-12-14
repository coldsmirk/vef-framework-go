package config

import (
	"fmt"
	"path/filepath"

	"github.com/go-viper/mapstructure/v2"
	"github.com/spf13/viper"

	"github.com/coldsmirk/vef-framework-go/config"
	ilogx "github.com/coldsmirk/vef-framework-go/internal/logx"
	"github.com/coldsmirk/vef-framework-go/logx"
	"github.com/coldsmirk/vef-framework-go/mapx"
)

var decodeUsingConfigTagOption viper.DecoderConfigOption = func(c *mapstructure.DecoderConfig) {
	c.TagName = "config"
	c.IgnoreUntaggedFields = true
	c.DecodeHook = mapx.DecoderHook
}

type ViperConfig struct {
	v *viper.Viper
}

func (v *ViperConfig) Unmarshal(key string, target any) error {
	return v.v.UnmarshalKey(key, target, decodeUsingConfigTagOption)
}

// Dir returns the directory the configuration file was read from, so files
// that belong beside it are found wherever the search path found it.
func (v *ViperConfig) Dir() string {
	return filepath.Dir(v.v.ConfigFileUsed())
}

// Load reads application.toml from the framework's search path for the fx
// module.
func Load() (config.Config, error) {
	return Read()
}

// Read reads application.toml from the framework's search path: ./configs,
// $VEF_CONFIG_PATH, the working directory, then ../configs. vef.LoadLicense
// calls it directly because the license is decided before the application
// graph is built.
func Read() (*ViperConfig, error) {
	v := viper.NewWithOptions(
		viper.KeyDelimiter("."),
		viper.WithLogger(ilogx.NewSLogger("config", 3, logx.LevelWarn)),
	)

	v.SetConfigName("application")
	v.SetConfigType("toml")
	v.AddConfigPath("./configs")
	v.AddConfigPath("$" + config.EnvConfigPath)
	v.AddConfigPath(".")
	v.AddConfigPath("../configs")

	if err := v.ReadInConfig(); err != nil {
		return nil, fmt.Errorf("failed to read config file: %w", err)
	}

	return &ViperConfig{v: v}, nil
}
