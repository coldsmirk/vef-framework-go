package licensing

import (
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/coldsmirk/vef-framework-go/api"
	"github.com/coldsmirk/vef-framework-go/internal/api/shared"
	"github.com/coldsmirk/vef-framework-go/licensing"
)

// runMiddleware drives the middleware for one operation, reporting whether the
// request reached the next handler and the middleware's error.
func runMiddleware(t *testing.T, svc *service, op *api.Operation) (bool, error) {
	t.Helper()

	var (
		processErr error
		reached    bool
	)

	app := fiber.New()
	app.Post("/",
		func(c fiber.Ctx) error {
			if op != nil {
				shared.SetOperation(c, op)
			}

			processErr = newMiddleware(svc).Process(c)

			return nil
		},
		func(fiber.Ctx) error {
			reached = true

			return nil
		},
	)

	resp, err := app.Test(httptest.NewRequestWithContext(t.Context(), fiber.MethodPost, "/", nil))
	require.NoError(t, err, "The test request should complete")
	require.NoError(t, resp.Body.Close(), "The response body should close")

	return reached, processErr
}

func operation(resource, permission string) *api.Operation {
	options := map[string]any{}
	if permission != "" {
		options[shared.AuthOptionRequiredPermission] = permission
	}

	return &api.Operation{
		Resource: resource,
		Action:   "act",
		Version:  "v1",
		Auth:     &api.AuthConfig{Options: options},
	}
}

func TestMiddleware(t *testing.T) {
	product, signer := newTestProduct(t)
	cat := newCatalog(product.Catalog)

	serviceFor := func(content string) *service {
		snap := evaluate(product, cat, "dep-1", stored{content: content}, testNow)
		svc := newService(&Boot{product: product, catalog: cat, deploymentCode: "dep-1", snapshot: snap}, nil)
		svc.clock = func() time.Time { return testNow }

		return svc
	}

	licensed := serviceFor(signLicense(t, signer, nil))
	unlicensed := serviceFor("")

	tests := []struct {
		name    string
		svc     *service
		op      *api.Operation
		want    error
		reached bool
	}{
		{"LicensedFeature", licensed, operation("sch/roster", "sch.roster.query"), nil, true},
		{"UngrantedFeature", licensed, operation("scp/doc", "scp.doc.query"), licensing.ErrNotLicensed, false},
		{"UngrantedAddOn", licensed, operation("sch/roster", "sch.roster.export"), licensing.ErrNotLicensed, false},
		{"BaseFeature", licensed, operation("sys/user", "sys.user.query"), nil, true},
		{"NoPermissionToken", licensed, operation("scp/doc", ""), nil, true},
		{"NoUsableLicense", unlicensed, operation("sch/roster", "sch.roster.query"), licensing.ErrLicenseNotAvailable, false},
		{"BaseFeatureWithoutLicense", unlicensed, operation("sys/user", "sys.user.query"), nil, true},
		{"LicensePageAlwaysOpen", unlicensed, operation(resourceName, "sch.roster.import"), nil, true},
		{"NoOperation", unlicensed, nil, nil, true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reached, err := runMiddleware(t, tt.svc, tt.op)
			if tt.want == nil {
				require.NoError(t, err, "The operation should pass the license check")
			} else {
				require.ErrorIs(t, err, tt.want, "The operation should be refused with the expected error")
			}

			assert.Equal(t, tt.reached, reached, "Only a passing operation should reach the handler")
		})
	}

	assert.Equal(t, -95, newMiddleware(licensed).Order(), "The check should run right after authentication")
}
