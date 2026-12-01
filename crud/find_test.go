package crud_test

import (
	"reflect"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/coldsmirk/vef-framework-go/api"
	"github.com/coldsmirk/vef-framework-go/crud"
	"github.com/coldsmirk/vef-framework-go/internal/orm"
	"github.com/coldsmirk/vef-framework-go/internal/testx"
	"github.com/coldsmirk/vef-framework-go/page"
)

func TestFindSetupAuditUserNames(t *testing.T) {
	db := testx.NewTestDB(t)

	tests := []struct {
		name      string
		specs     func() []api.OperationSpec
		expectErr error
	}{
		{
			name: "Model without primary key",
			specs: func() []api.OperationSpec {
				fa := crud.NewFindAll[NoPKModel, struct{}]()
				fa.WithAuditUserNames((*struct{})(nil))

				return fa.Public().Provide()
			},
			expectErr: crud.ErrModelNoPrimaryKey,
		},
		{
			name: "Composite primary key model",
			specs: func() []api.OperationSpec {
				fa := crud.NewFindAll[CompositePKModel, struct{}]()
				fa.WithAuditUserNames((*struct{})(nil))

				return fa.Public().Provide()
			},
			expectErr: crud.ErrAuditUserCompositePK,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			specs := tt.specs()
			require.Len(t, specs, 1, "Find operation should expose exactly one operation spec")

			err := callHandlerFactory(t, specs[0].Handler, db)
			assert.ErrorIs(t, err, tt.expectErr, "Find setup should return the expected audit user configuration error")
		})
	}
}

func TestFindWithOptions(t *testing.T) {
	fa := crud.NewFindAll[orm.FullAuditedModel, struct{}]().
		WithOptions(&crud.FindOperationOption{
			Parts: []crud.QueryPart{crud.QueryRoot},
		}).
		Public()

	specs := fa.Provide()
	assert.Len(t, specs, 1, "Find operation with options should expose exactly one operation spec")
}

func TestFindOperationDeclarations(t *testing.T) {
	type customView struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}

	t.Run("FindBuildersAutoDeclareReadOnlyAndResult", func(t *testing.T) {
		tests := []struct {
			name       string
			provider   api.OperationsProvider
			wantResult reflect.Type
		}{
			{"FindOne", crud.NewFindOne[Employee, EmployeeSearch](), reflect.TypeFor[Employee]()},
			{"FindAll", crud.NewFindAll[Employee, EmployeeSearch](), reflect.TypeFor[[]Employee]()},
			{"FindPage", crud.NewFindPage[Employee, EmployeeSearch](), reflect.TypeFor[page.Page[Employee]]()},
			{"FindOptions", crud.NewFindOptions[Employee, EmployeeSearch](), reflect.TypeFor[[]crud.DataOption]()},
			{"FindTree", crud.NewFindTree[Department, struct{}](func(flat []Department) []Department { return flat }), reflect.TypeFor[[]Department]()},
			{"FindTreeOptions", crud.NewFindTreeOptions[Department, struct{}](), reflect.TypeFor[[]crud.TreeDataOption]()},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				specs := tt.provider.Provide()
				require.Len(t, specs, 1, "Find builder should provide exactly one operation spec")
				assert.True(t, specs[0].ReadOnly, "Find builder must declare ReadOnly")
				assert.Equal(t, tt.wantResult, specs[0].Result, "Find builder must declare its default result type")
			})
		}
	})

	t.Run("WithProcessorClearsDefaultResultUnlessExplicitlyDeclared", func(t *testing.T) {
		passthrough := func(items []Employee, _ EmployeeSearch, _ fiber.Ctx) any { return items }
		customPageType := reflect.TypeFor[page.Page[customView]]()

		withProcessorOnly := crud.NewFindPage[Employee, EmployeeSearch]().WithProcessor(passthrough).Provide()[0]
		assert.True(t, withProcessorOnly.ReadOnly, "FindPage with processor must remain ReadOnly")
		assert.Nil(t, withProcessorOnly.Result, "WithProcessor must clear the inferred Result because processor returns any")

		processorThenResult := crud.NewFindPage[Employee, EmployeeSearch]().
			WithProcessor(passthrough).
			Result(customPageType).
			Provide()[0]
		assert.True(t, processorThenResult.ReadOnly, "FindPage with processor and Result must remain ReadOnly")
		assert.Equal(t, customPageType, processorThenResult.Result, "Explicit Result after WithProcessor must be kept")

		resultThenProcessor := crud.NewFindPage[Employee, EmployeeSearch]().
			Result(customPageType).
			WithProcessor(passthrough).
			Provide()[0]
		assert.True(t, resultThenProcessor.ReadOnly, "FindPage with Result before WithProcessor must remain ReadOnly")
		assert.Equal(t, customPageType, resultThenProcessor.Result, "Explicit Result before WithProcessor must not be cleared")

		explicitNil := crud.NewFindAll[Employee, EmployeeSearch]().Result(nil).Provide()[0]
		assert.True(t, explicitNil.ReadOnly, "Explicit Result(nil) must keep ReadOnly")
		assert.Nil(t, explicitNil.Result, "Explicit Result(nil) must clear the inferred default")
	})

	t.Run("NonQueryBuildersDoNotDeclareReadOnlyOrResult", func(t *testing.T) {
		tests := []struct {
			name     string
			provider api.OperationsProvider
		}{
			{"Create", crud.NewCreate[Employee, EmployeeSearch]()},
			{"Update", crud.NewUpdate[Employee, EmployeeSearch]()},
			{"Delete", crud.NewDelete[Employee]()},
			{"CreateMany", crud.NewCreateMany[Employee, EmployeeSearch]()},
			{"UpdateMany", crud.NewUpdateMany[Employee, EmployeeSearch]()},
			{"DeleteMany", crud.NewDeleteMany[Employee]()},
			{"Export", crud.NewExport[Employee, EmployeeSearch]()},
			{"Import", crud.NewImport[Employee]()},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				specs := tt.provider.Provide()
				require.Len(t, specs, 1, "Builder should provide exactly one operation spec")
				assert.False(t, specs[0].ReadOnly, "Non-query builder must not declare ReadOnly")
				assert.Nil(t, specs[0].Result, "Non-query builder must not declare a default Result")
			})
		}
	})
}
