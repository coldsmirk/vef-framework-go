package integration

import (
	"bytes"
	"context"
	"encoding/base64"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/fx"

	"github.com/coldsmirk/vef-framework-go/api"
	"github.com/coldsmirk/vef-framework-go/config"
	"github.com/coldsmirk/vef-framework-go/integration"
	"github.com/coldsmirk/vef-framework-go/internal/apptest"
	"github.com/coldsmirk/vef-framework-go/orm"
	"github.com/coldsmirk/vef-framework-go/security"
)

type IntegrationPermChecker struct{}

func (IntegrationPermChecker) HasPermission(context.Context, *security.Principal, string) (bool, error) {
	return true, nil
}

func TestIntegrationResourceUpdateMergePatch(t *testing.T) {
	var (
		appSuite apptest.Suite
		db       orm.DB
	)

	appSuite.SetT(t)
	appSuite.SetupApp(
		fx.Replace(&config.IntegrationConfig{
			AutoMigrate: true,
			SecretKey:   base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x42}, 32)),
		}),
		fx.Decorate(func() security.PermissionChecker { return IntegrationPermChecker{} }),
		Module,
		fx.Populate(&db),
	)
	t.Cleanup(appSuite.TearDownApp)

	token := appSuite.GenerateToken(security.NewUser("admin", "Admin"))
	ctx := t.Context()

	callUpdate := func(resource string, params api.Params) {
		t.Helper()

		resp := appSuite.MakeRPCRequestWithToken(api.Request{
			Resource: resource,
			Action:   "update",
			Version:  api.VersionV1,
			Params:   params,
		}, token)
		require.Equal(t, 200, resp.StatusCode, "%s.update should return HTTP 200", resource)
		res := appSuite.ReadResult(resp)
		require.True(t, res.IsOk(), "%s.update should succeed: %s", resource, res.Message)
	}

	system := &integration.System{
		Code:      "sys_mp",
		Name:      "System MP",
		BaseURL:   "https://example.com",
		TimeoutMs: 5000,
		DataSource: &integration.DataSourceConfig{
			Kind: config.SQLite,
			Mode: integration.DataSourceModeReadOnly,
			Path: ":memory:",
		},
		Params:    map[string]string{"a": "1", "b": "2"},
		IsEnabled: true,
	}
	_, err := db.NewInsert().Model(system).Exec(ctx)
	require.NoError(t, err, "Seed system should insert")

	contract := &integration.Contract{
		Code:      "ctr_mp",
		Name:      "Contract MP",
		IsEnabled: true,
	}
	_, err = db.NewInsert().Model(contract).Exec(ctx)
	require.NoError(t, err, "Seed contract should insert")

	t.Run("AdapterPreservesInboundDirectionAndUpdatesZeroValues", func(t *testing.T) {
		adapter := &integration.Adapter{
			SystemID:   system.ID,
			ContractID: contract.ID,
			Direction:  integration.DirectionInbound,
			Script:     "function handle(req) { return req; }",
			TimeoutMs:  3000,
			IsEnabled:  true,
		}
		_, err := db.NewInsert().Model(adapter).Exec(ctx)
		require.NoError(t, err, "Seed adapter should insert")

		callUpdate("integration/adapter", api.Params{
			"id":         adapter.ID,
			"systemId":   system.ID,
			"contractId": contract.ID,
			"script":     "function handle(req) { return req; }",
			"timeoutMs":  0,
			"isEnabled":  false,
		})

		var got integration.Adapter

		got.ID = adapter.ID
		require.NoError(t, db.NewSelect().Model(&got).WherePK().Scan(ctx), "Should reload adapter")
		assert.Equal(t, integration.DirectionInbound, got.Direction, "Omitting direction must keep inbound instead of overwriting with outbound")
		assert.Zero(t, got.TimeoutMs, "Present timeoutMs=0 must overwrite")
		assert.False(t, got.IsEnabled, "Present isEnabled=false must overwrite")
	})

	t.Run("CodeMapPreservesPolicyAndClearsFallbacksWhenSwitching", func(t *testing.T) {
		cm := &integration.CodeMap{
			SystemID:          system.ID,
			CodeSet:           "gender_mp",
			Name:              "Gender",
			OnUnmapped:        integration.UnmappedPolicyFallback,
			FallbackCanonical: "unknown",
			FallbackExternal:  "9",
			IsEnabled:         true,
		}
		_, err := db.NewInsert().Model(cm).Exec(ctx)
		require.NoError(t, err, "Seed code map should insert")

		// Omit onUnmapped and fallbacks while toggling isEnabled=false.
		callUpdate("integration/code_map", api.Params{
			"id":        cm.ID,
			"systemId":  system.ID,
			"codeSet":   "gender_mp",
			"name":      "Gender Updated",
			"isEnabled": false,
		})

		var afterPartial integration.CodeMap

		afterPartial.ID = cm.ID
		require.NoError(t, db.NewSelect().Model(&afterPartial).WherePK().Scan(ctx), "Should reload code map")
		assert.Equal(t, integration.UnmappedPolicyFallback, afterPartial.OnUnmapped, "Omitting onUnmapped must preserve fallback policy")
		assert.Equal(t, "unknown", afterPartial.FallbackCanonical, "Omitting fallbackCanonical must preserve stored value")
		assert.Equal(t, "9", afterPartial.FallbackExternal, "Omitting fallbackExternal must preserve stored value")
		assert.False(t, afterPartial.IsEnabled, "Present isEnabled=false must persist")

		// Switch policy to reject without explicitly sending null fallbacks.
		callUpdate("integration/code_map", api.Params{
			"id":         cm.ID,
			"systemId":   system.ID,
			"codeSet":    "gender_mp",
			"name":       "Gender Reject",
			"onUnmapped": string(integration.UnmappedPolicyReject),
		})

		var afterSwitch integration.CodeMap

		afterSwitch.ID = cm.ID
		require.NoError(t, db.NewSelect().Model(&afterSwitch).WherePK().Scan(ctx), "Should reload code map after switch")
		assert.Equal(t, integration.UnmappedPolicyReject, afterSwitch.OnUnmapped, "Explicit onUnmapped must update")
		assert.Nil(t, afterSwitch.FallbackCanonical, "Switching away from fallback must clear orphan fallbackCanonical")
		assert.Nil(t, afterSwitch.FallbackExternal, "Switching away from fallback must clear orphan fallbackExternal")
	})

	t.Run("SystemClearsDataSourceReplacesParamsAndZeroesScalars", func(t *testing.T) {
		callUpdate("integration/system", api.Params{
			"id":         system.ID,
			"code":       "sys_mp",
			"name":       "System MP Updated",
			"dataSource": nil,
			"params":     map[string]any{"a": "9"},
			"timeoutMs":  0,
			"isEnabled":  false,
		})

		var got integration.System

		got.ID = system.ID
		require.NoError(t, db.NewSelect().Model(&got).WherePK().Scan(ctx), "Should reload system")
		assert.Equal(t, "https://example.com", got.BaseURL, "Omitted baseUrl must be preserved")
		assert.Nil(t, got.DataSource, "Explicit dataSource=null must clear to SQL NULL")
		assert.Equal(t, map[string]string{"a": "9"}, got.Params, "Present params map must replace wholesale")
		assert.Zero(t, got.TimeoutMs, "Present timeoutMs=0 must persist")
		assert.False(t, got.IsEnabled, "Present isEnabled=false must persist")
	})
}
