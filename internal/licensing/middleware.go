package licensing

import (
	"github.com/gofiber/fiber/v3"

	"github.com/coldsmirk/vef-framework-go/api"
	"github.com/coldsmirk/vef-framework-go/internal/api/shared"
	"github.com/coldsmirk/vef-framework-go/licensing"
)

// middleware refuses operations whose permission token belongs to a feature
// the license does not grant now. It is the runtime half of enforcement: gates
// leave unlicensed modules out at boot, and this catches what changes while the
// process runs — an expiry, an import — plus features finer than a module.
// Operations without a permission token are governed by gates alone.
type middleware struct {
	svc *service
}

func newMiddleware(svc *service) api.Middleware {
	return &middleware{svc: svc}
}

func (*middleware) Name() string {
	return "license"
}

// Order places the check right after authentication (-100), so an anonymous
// caller is still told to sign in first.
func (*middleware) Order() int {
	return -95
}

func (m *middleware) Process(ctx fiber.Ctx) error {
	op := shared.Operation(ctx)
	// The license resource stays reachable whatever its token, or a deployment
	// without a usable license could never import one.
	if op == nil || op.Resource == resourceName {
		return ctx.Next()
	}

	token := shared.RequiredPermission(op)
	if token == "" || m.svc.AllowsPermission(token) {
		return ctx.Next()
	}

	if !m.svc.usable() {
		return licensing.ErrLicenseNotAvailable
	}

	return licensing.ErrNotLicensed
}
