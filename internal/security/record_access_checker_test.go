package security

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/coldsmirk/vef-framework-go/internal/testx"
	"github.com/coldsmirk/vef-framework-go/orm"
	"github.com/coldsmirk/vef-framework-go/security"
)

// AccessRecord is a business record whose creator the self scope reads.
type AccessRecord struct {
	orm.BaseModel `bun:"table:test_access_record,alias:tar"`

	ID        string `bun:"id,pk"`
	CreatedBy string `bun:"created_by"`
}

func TestRecordAccessCheckerCanRead(t *testing.T) {
	const permission = "record.query"

	ctx := context.Background()
	db := testx.NewTestDB(t)

	_, err := db.NewCreateTable().Model((*AccessRecord)(nil)).Exec(ctx)
	require.NoError(t, err, "Should create the record table")
	_, err = db.NewInsert().Model(&[]AccessRecord{{ID: "mine", CreatedBy: "alice"}, {ID: "theirs", CreatedBy: "bob"}}).Exec(ctx)
	require.NoError(t, err, "Should insert the records")

	record := func(id string) orm.SelectQuery {
		return db.NewSelect().Model((*AccessRecord)(nil)).Where(func(cb orm.ConditionBuilder) { cb.PKEquals(id) })
	}
	checkerFor := func(permissions map[string]security.DataScope, err error) security.RecordAccessChecker {
		loader := new(MockRolePermissionsLoader)
		loader.On("LoadPermissions", mock.Anything, "clerk").Return(permissions, err)

		return NewRecordAccessChecker(NewRBACPermissionChecker(loader), NewRBACDataPermissionResolver(loader))
	}
	alice := security.NewUser("alice", "Alice", "clerk")

	cases := []struct {
		name      string
		principal *security.Principal
		granted   map[string]security.DataScope
		id        string
		want      bool
	}{
		{"UnrestrictedScopeReadsAnyRecord", alice, map[string]security.DataScope{permission: security.NewAllDataScope()}, "theirs", true},
		{"PermissionWithoutScopeReadsAnyRecord", alice, map[string]security.DataScope{permission: nil}, "theirs", true},
		{"SelfScopeReadsOwnRecord", alice, map[string]security.DataScope{permission: security.NewSelfDataScope("")}, "mine", true},
		{"SelfScopeHidesOthersRecord", alice, map[string]security.DataScope{permission: security.NewSelfDataScope("")}, "theirs", false},
		{"MissingRecord", alice, map[string]security.DataScope{permission: security.NewAllDataScope()}, "absent", false},
		{"OtherPermissionOnly", alice, map[string]security.DataScope{"record.create": security.NewAllDataScope()}, "mine", false},
		{"NoPrincipal", nil, map[string]security.DataScope{permission: security.NewAllDataScope()}, "mine", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := checkerFor(tc.granted, nil).CanRead(ctx, tc.principal, permission, record(tc.id))
			require.NoError(t, err, "The check should run")
			assert.Equal(t, tc.want, got, "The record should be readable exactly where its list shows it")
		})
	}

	t.Run("LoaderFailure", func(t *testing.T) {
		failure := errors.New("roles unavailable")
		got, err := checkerFor(nil, failure).CanRead(ctx, alice, permission, record("mine"))
		require.ErrorIs(t, err, failure, "A failed check should surface")
		assert.False(t, got, "A failed check admits nobody")
	})

	t.Run("QueryWithoutModel", func(t *testing.T) {
		granted := map[string]security.DataScope{permission: security.NewSelfDataScope("")}
		got, err := checkerFor(granted, nil).CanRead(ctx, alice, permission, db.NewSelect().Table("test_access_record"))
		require.ErrorIs(t, err, security.ErrQueryModelNotSet, "A scope cannot narrow a query without a model")
		assert.False(t, got, "A query the scope cannot narrow admits nobody")
	})
}
