package licensing

import (
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/coldsmirk/vef-framework-go/config"
	"github.com/coldsmirk/vef-framework-go/internal/sqlmigration"
	"github.com/coldsmirk/vef-framework-go/internal/testx"
)

func TestMigrationScripts(t *testing.T) {
	for _, kind := range []config.DBKind{config.Postgres, config.MySQL, config.SQLite} {
		t.Run(string(kind), func(t *testing.T) {
			sql, err := sqlmigration.LoadScript(scripts, kind)
			require.NoErrorf(t, err, "Should load the %s migration", kind)
			assert.Regexpf(t, regexp.MustCompile(`CREATE TABLE IF NOT EXISTS\s+sys_license\b`), sql, "The %s script must create sys_license idempotently", kind)
		})
	}
}

func TestMigrateAndVerify(t *testing.T) {
	testx.ForEachDB(t, func(t *testing.T, env *testx.DBEnv) {
		dropTable := func(t *testing.T) {
			t.Helper()

			_, err := env.DB.NewRaw("DROP TABLE IF EXISTS sys_license").Exec(env.Ctx)
			require.NoError(t, err, "Should drop sys_license on %s", env.DS.Kind)
		}

		t.Run("ReplayableAndVerifiesFreshSchema", func(t *testing.T) {
			dropTable(t)

			for range 2 {
				require.NoError(t, Migrate(env.Ctx, env.DB, env.DS.Kind), "Migrate must be replayable on %s", env.DS.Kind)
			}

			require.NoError(t, Verify(env.Ctx, env.DB, env.DS.Kind), "A freshly migrated schema must verify on %s", env.DS.Kind)
		})

		t.Run("FailsWhenTableMissing", func(t *testing.T) {
			dropTable(t)

			err := Verify(env.Ctx, env.DB, env.DS.Kind)
			require.ErrorIs(t, err, ErrSchemaOutdated, "A missing table must fail verification on %s", env.DS.Kind)
			assert.ErrorContains(t, err, "auto_migrate", "The error should name the remedy")
		})

		t.Run("FailsWhenColumnMissing", func(t *testing.T) {
			dropTable(t)

			_, err := env.DB.NewRaw(`CREATE TABLE sys_license (
				id VARCHAR(64) NOT NULL PRIMARY KEY,
				created_at TIMESTAMP NOT NULL,
				deployment_id VARCHAR(64) NOT NULL
			)`).Exec(env.Ctx)
			require.NoError(t, err, "Should create the truncated table on %s", env.DS.Kind)

			err = Verify(env.Ctx, env.DB, env.DS.Kind)
			require.ErrorIs(t, err, ErrSchemaOutdated, "A table missing columns must fail verification on %s", env.DS.Kind)
			assert.ErrorContains(t, err, "content", "The error should name the missing column")
		})
	})
}
