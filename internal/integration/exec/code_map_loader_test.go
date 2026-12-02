package exec

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/coldsmirk/vef-framework-go/config"
	"github.com/coldsmirk/vef-framework-go/integration"
	"github.com/coldsmirk/vef-framework-go/internal/integration/migration"
	"github.com/coldsmirk/vef-framework-go/internal/testx"
)

func TestTableCodeMapLoader(t *testing.T) {
	db := testx.NewTestDB(t)
	ctx := t.Context()

	require.NoError(t, migration.Migrate(ctx, db, config.SQLite), "integration tables should migrate")

	systemA := &integration.System{Code: "his-a", Name: "HIS A", IsEnabled: true}
	_, err := db.NewInsert().Model(systemA).Exec(ctx)
	require.NoError(t, err, "system A seed should insert")

	systemB := &integration.System{Code: "his-b", Name: "HIS B", IsEnabled: true}
	_, err = db.NewInsert().Model(systemB).Exec(ctx)
	require.NoError(t, err, "system B seed should insert")

	enabled := &integration.CodeMap{
		SystemID:          systemA.ID,
		CodeSet:           "gender",
		Name:              "Gender",
		Entries:           []integration.CodeMapEntry{{Canonical: "1", External: "M", ExternalAliases: []any{"Male"}}},
		OnUnmapped:        integration.UnmappedPolicyFallback,
		FallbackCanonical: "0",
		FallbackExternal:  "U",
		IsEnabled:         true,
	}
	_, err = db.NewInsert().Model(enabled).Exec(ctx)
	require.NoError(t, err, "enabled code map seed should insert")

	disabled := &integration.CodeMap{
		SystemID:  systemA.ID,
		CodeSet:   "marital",
		Name:      "Marital",
		Entries:   []integration.CodeMapEntry{{Canonical: "10", External: "MARRIED"}},
		IsEnabled: false,
	}
	_, err = db.NewInsert().Model(disabled).Exec(ctx)
	require.NoError(t, err, "disabled code map seed should insert")

	loader := NewTableCodeMapLoader(db)

	t.Run("EnabledMapLoadsForBothDirections", func(t *testing.T) {
		for _, direction := range []integration.CodeMapDirection{
			integration.CodeMapToExternal,
			integration.CodeMapToCanonical,
		} {
			got, err := loader.Load(ctx, systemA, "gender", direction)
			require.NoError(t, err, "an enabled map should load for %s", direction)
			assert.Equal(t, enabled.ID, got.ID, "the stored row should be returned for %s", direction)
			assert.Equal(t, enabled.Entries, got.Entries, "entries should round-trip intact")
			assert.Equal(t, integration.UnmappedPolicyFallback, got.OnUnmapped, "policy should round-trip intact")
			assert.Equal(t, "0", got.FallbackCanonical, "canonical fallback should round-trip intact")
			assert.Equal(t, "U", got.FallbackExternal, "external fallback should round-trip intact")
		}
	})

	t.Run("DisabledMapFailsAsMissing", func(t *testing.T) {
		_, err := loader.Load(ctx, systemA, "marital", integration.CodeMapToExternal)
		require.ErrorIs(t, err, integration.ErrMissingCodeMap("marital"), "a disabled map must fail with ErrMissingCodeMap")
	})

	t.Run("AbsentMapFailsAsMissing", func(t *testing.T) {
		_, err := loader.Load(ctx, systemA, "unknown", integration.CodeMapToCanonical)
		require.ErrorIs(t, err, integration.ErrMissingCodeMap("unknown"), "an absent code set must fail with ErrMissingCodeMap")
	})

	t.Run("OtherSystemMapIsIsolated", func(t *testing.T) {
		_, err := loader.Load(ctx, systemB, "gender", integration.CodeMapToExternal)
		require.ErrorIs(t, err, integration.ErrMissingCodeMap("gender"), "code maps must be scoped to the requested system")
	})

	t.Run("NilSystemFailsAsMissing", func(t *testing.T) {
		_, err := loader.Load(ctx, nil, "gender", integration.CodeMapToCanonical)
		require.ErrorIs(t, err, integration.ErrMissingCodeMap("gender"), "a nil system must fail with ErrMissingCodeMap")
	})
}
