package licensing

import (
	"reflect"
	"time"

	"github.com/gofiber/fiber/v3"

	"github.com/coldsmirk/vef-framework-go/api"
	"github.com/coldsmirk/vef-framework-go/licensing"
	"github.com/coldsmirk/vef-framework-go/result"
	"github.com/coldsmirk/vef-framework-go/security"
)

const resourceName = "sys/license"

// Resource serves the license page: a public summary for the login page and
// the footer, the granted items for every signed-in client, the full status
// for administrators, and the import.
type Resource struct {
	api.Resource

	svc *service
}

func newResource(svc *service) api.Resource {
	return &Resource{
		Resource: api.NewRPCResource(resourceName, api.WithOperations(
			api.OperationSpec{Action: "get_summary", Public: true, ReadOnly: true, Result: reflect.TypeFor[Summary]()},
			api.OperationSpec{Action: "find_granted", ReadOnly: true, Result: reflect.TypeFor[[]string]()},
			api.OperationSpec{
				Action:             "get_status",
				RequiredPermission: "sys.license.query",
				ReadOnly:           true,
				Result:             reflect.TypeFor[licensing.Status](),
			},
			api.OperationSpec{
				Action:             "import",
				RequiredPermission: "sys.license.import",
				EnableAudit:        true,
				Result:             reflect.TypeFor[licensing.Status](),
			},
		)),
		svc: svc,
	}
}

// Summary is what anyone may see before signing in: whose deployment this is
// and whether its license works, which is what makes a copied installation
// recognizable at a glance.
type Summary struct {
	State       licensing.State `json:"state"`
	ProductName string          `json:"productName"`
	Licensee    string          `json:"licensee,omitempty"`
	ExpiresAt   *time.Time      `json:"expiresAt,omitempty"`
	GraceEndsAt *time.Time      `json:"graceEndsAt,omitempty"`
}

func (r *Resource) GetSummary(ctx fiber.Ctx) error {
	status := r.svc.Status()
	summary := Summary{State: status.State, ProductName: status.ProductName, GraceEndsAt: status.GraceEndsAt}

	if status.License != nil {
		summary.Licensee, summary.ExpiresAt = status.License.Licensee, status.License.ExpiresAt
	}

	return result.Ok(summary).Response(ctx)
}

// FindGranted lists the catalog items usable now, the descendants of a granted
// item included, for clients adapting what they show to the license: a page
// that features sold separately share hides the parts of one not granted.
// Signing in is enough, since every user's screens depend on it.
func (r *Resource) FindGranted(ctx fiber.Ctx) error {
	return result.Ok(r.svc.granted()).Response(ctx)
}

func (r *Resource) GetStatus(ctx fiber.Ctx) error {
	return result.Ok(r.svc.Status()).Response(ctx)
}

// ImportParams carries a license file's text; a real one is a few kilobytes.
type ImportParams struct {
	api.P

	Content string `json:"content" validate:"required,max=65536" label_i18n:"license_content"`
}

func (r *Resource) Import(ctx fiber.Ctx, principal *security.Principal, params ImportParams) error {
	status, err := r.svc.importLicense(ctx.Context(), params.Content, principal.ID)
	if err != nil {
		return err
	}

	return result.Ok(status).Response(ctx)
}
