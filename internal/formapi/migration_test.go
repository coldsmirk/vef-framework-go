package formapi

import (
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/fx/fxtest"

	"github.com/coldsmirk/vef-framework-go/config"
	"github.com/coldsmirk/vef-framework-go/internal/sqlmigration"
	"github.com/coldsmirk/vef-framework-go/internal/testx"
)

func TestMigrationScripts(t *testing.T) {
	for _, kind := range []config.DBKind{config.Postgres, config.MySQL, config.SQLite} {
		t.Run(string(kind), func(t *testing.T) {
			sql, err := sqlmigration.LoadScript(scripts, kind)
			require.NoErrorf(t, err, "Should load %s migration SQL", kind)

			pattern := regexp.MustCompile(`CREATE TABLE IF NOT EXISTS\s+sys_form_api\b`)
			assert.Regexpf(t, pattern, sql, "%s script must create sys_form_api idempotently", kind)
		})
	}

	t.Run("UnsupportedKind", func(t *testing.T) {
		_, err := sqlmigration.LoadScript(scripts, "unknown")
		require.Error(t, err, "Unsupported DB kind must fail script load")
	})
}

func TestMigrateAndVerify(t *testing.T) {
	testx.ForEachDB(t, func(t *testing.T, env *testx.DBEnv) {
		dropTable := func(t *testing.T) {
			t.Helper()

			_, err := env.DB.NewRaw("DROP TABLE IF EXISTS sys_form_api").Exec(env.Ctx)
			require.NoError(t, err, "Should drop sys_form_api fixture on %s", env.DS.Kind)
		}

		t.Run("ReplayableAndVerifiesFreshSchema", func(t *testing.T) {
			dropTable(t)

			for range 2 {
				require.NoError(t, Migrate(env.Ctx, env.DB, env.DS.Kind), "Migrate must be replayable on %s", env.DS.Kind)
			}

			require.NoError(t, Verify(env.Ctx, env.DB, env.DS.Kind), "Freshly migrated schema must verify on %s", env.DS.Kind)
		})

		t.Run("FailsWhenTableMissing", func(t *testing.T) {
			dropTable(t)

			err := Verify(env.Ctx, env.DB, env.DS.Kind)
			require.ErrorIs(t, err, ErrSchemaOutdated, "Missing table must fail with ErrSchemaOutdated on %s", env.DS.Kind)
			assert.ErrorContains(t, err, "sys_form_api", "Error must name the missing table")
		})

		t.Run("FailsWithoutPrimaryKey", func(t *testing.T) {
			dropTable(t)

			_, err := env.DB.NewRaw(`CREATE TABLE sys_form_api (
				id VARCHAR(32) NOT NULL,
				resource VARCHAR(128) NOT NULL,
				action VARCHAR(128) NOT NULL,
				version VARCHAR(32) NOT NULL,
				UNIQUE (resource, action, version)
			)`).Exec(env.Ctx)
			require.NoError(t, err, "Should create keyless table fixture on %s", env.DS.Kind)

			err = Verify(env.Ctx, env.DB, env.DS.Kind)
			require.ErrorIs(t, err, ErrSchemaOutdated, "Table without primary key must fail verification on %s", env.DS.Kind)
			assert.ErrorContains(t, err, "primary key", "Error must explain missing primary key")
		})

		t.Run("FailsWithoutUniqueResourceActionVersion", func(t *testing.T) {
			dropTable(t)

			_, err := env.DB.NewRaw(`CREATE TABLE sys_form_api (
				id VARCHAR(32) NOT NULL PRIMARY KEY,
				resource VARCHAR(128) NOT NULL,
				action VARCHAR(128) NOT NULL,
				version VARCHAR(32) NOT NULL
			)`).Exec(env.Ctx)
			require.NoError(t, err, "Should create table without unique constraint on %s", env.DS.Kind)

			err = Verify(env.Ctx, env.DB, env.DS.Kind)
			require.ErrorIs(t, err, ErrSchemaOutdated, "Table without unique (resource, action, version) must fail verification on %s", env.DS.Kind)
			assert.ErrorContains(t, err, "unique index", "Error must explain missing unique index")
		})

		t.Run("FailsWhenRequiredColumnMissing", func(t *testing.T) {
			dropTable(t)

			_, err := env.DB.NewRaw(`CREATE TABLE sys_form_api (
				id VARCHAR(32) NOT NULL PRIMARY KEY,
				resource VARCHAR(128) NOT NULL,
				action VARCHAR(128) NOT NULL,
				version VARCHAR(32) NOT NULL,
				CONSTRAINT uk_sys_form_api__resource_action_version UNIQUE (resource, action, version)
			)`).Exec(env.Ctx)
			require.NoError(t, err, "Should create incomplete table fixture on %s", env.DS.Kind)

			err = Verify(env.Ctx, env.DB, env.DS.Kind)
			require.ErrorIs(t, err, ErrSchemaOutdated, "Table missing required columns must fail verification on %s", env.DS.Kind)
			assert.ErrorContains(t, err, "missing column", "Error must report the missing column")
		})
	})
}

func TestRegisterMigration(t *testing.T) {
	testx.ForEachDB(t, func(t *testing.T, env *testx.DBEnv) {
		sources := &config.DataSourcesConfig{
			Map: map[string]config.DataSourceConfig{config.PrimaryDataSourceName: *env.DS},
		}

		start := func(t *testing.T, autoMigrate bool) error {
			t.Helper()

			lc := fxtest.NewLifecycle(t)
			registerMigration(lc, &config.FormAPIConfig{AutoMigrate: autoMigrate}, env.DB, sources)

			return lc.Start(env.Ctx)
		}

		t.Run("ProvisionsAndVerifiesWhenAutoMigrateIsOn", func(t *testing.T) {
			_, err := env.DB.NewRaw("DROP TABLE IF EXISTS sys_form_api").Exec(env.Ctx)
			require.NoError(t, err, "Should reset sys_form_api on %s", env.DS.Kind)

			require.NoError(t, start(t, true), "Startup with auto_migrate=true must provision and verify on %s", env.DS.Kind)
		})

		t.Run("VerifiesExistingSchemaWhenAutoMigrateIsOff", func(t *testing.T) {
			require.NoError(t, start(t, true), "Fixture schema must provision on %s", env.DS.Kind)
			require.NoError(t, start(t, false), "Startup with auto_migrate=false must verify existing schema on %s", env.DS.Kind)
		})

		t.Run("FailsOnMissingTableWhenAutoMigrateIsOff", func(t *testing.T) {
			_, err := env.DB.NewRaw("DROP TABLE IF EXISTS sys_form_api").Exec(env.Ctx)
			require.NoError(t, err, "Should drop sys_form_api on %s", env.DS.Kind)

			err = start(t, false)
			require.ErrorIs(t, err, ErrSchemaOutdated, "Startup with auto_migrate=false must still run Verify and reject missing table on %s", env.DS.Kind)
		})
	})
}
