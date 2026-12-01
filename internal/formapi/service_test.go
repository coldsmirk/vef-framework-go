package formapi

import (
	"reflect"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/coldsmirk/vef-framework-go/api"
	"github.com/coldsmirk/vef-framework-go/internal/apidesc"
)

type CountingInspector struct {
	calls atomic.Int32
	ops   []*api.Operation
}

func (c *CountingInspector) Operations() []*api.Operation {
	c.calls.Add(1)

	return c.ops
}

type NonInspectorEngine struct{}

func (*NonInspectorEngine) Register(...api.Resource) error       { return nil }
func (*NonInspectorEngine) Mount(fiber.Router) error             { return nil }
func (*NonInspectorEngine) Lookup(api.Identifier) *api.Operation { return nil }

func TestServiceDescriptorCatalogCaching(t *testing.T) {
	t.Run("ErrorsBeforeInspectorBound", func(t *testing.T) {
		svc := newService()
		_, err := svc.descriptorCatalog()
		require.ErrorIs(t, err, ErrInspectorNotBound, "Querying catalog before bindInspector must return ErrInspectorNotBound")
	})

	t.Run("BindEngineRejectsNonInspector", func(t *testing.T) {
		err := bindEngine(newService(), new(NonInspectorEngine))
		require.ErrorIs(t, err, ErrEngineInspectorUnsupported, "Engine without EngineInspector must be rejected")
	})

	t.Run("BuildsOnceConcurrently", func(t *testing.T) {
		inspector := &CountingInspector{
			ops: []*api.Operation{
				makeTestOp("demo/employee", "find_page", api.KindRPC, true, reflect.TypeFor[TestOwner](), func(fiber.Ctx) error { return nil }, ""),
			},
		}
		svc := newService()
		svc.bindInspector(inspector)

		const workers = 32

		results := make([]*apidesc.Catalog, workers)
		start := make(chan struct{})

		var wg sync.WaitGroup
		for i := range workers {
			wg.Go(func() {
				<-start

				catalog, err := svc.descriptorCatalog()
				require.NoError(t, err, "Concurrent descriptorCatalog call must succeed")

				results[i] = catalog
			})
		}

		close(start)
		wg.Wait()

		assert.Equal(t, int32(1), inspector.calls.Load(), "Operations() must be invoked exactly once across concurrent callers")

		for i := 1; i < workers; i++ {
			assert.Same(t, results[0], results[i], "All concurrent callers must receive the exact same cached Catalog instance")
		}
	})
}
