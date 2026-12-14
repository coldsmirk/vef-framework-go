package licensing

import (
	"github.com/gofiber/fiber/v3"

	"github.com/coldsmirk/vef-framework-go/i18n"
	"github.com/coldsmirk/vef-framework-go/result"
)

// Response codes for license errors (3000-3099).
const (
	ErrCodeFileInvalid         = 3000
	ErrCodeProductMismatch     = 3001
	ErrCodeDeploymentMismatch  = 3002
	ErrCodeExpired             = 3003
	ErrCodeOutdated            = 3004
	ErrCodeMaintenanceExpired  = 3005
	ErrCodeNotLicensed         = 3010
	ErrCodeLicenseNotAvailable = 3011
)

var (
	// ErrFileInvalid rejects an import that is not a license file, or whose
	// signature does not verify against this product's key.
	ErrFileInvalid = result.Err(
		i18n.T("license_file_invalid"),
		result.WithCode(ErrCodeFileInvalid),
		result.WithStatus(fiber.StatusBadRequest),
	)
	// ErrProductMismatch rejects an import issued for another product.
	ErrProductMismatch = result.Err(
		i18n.T("license_product_mismatch"),
		result.WithCode(ErrCodeProductMismatch),
		result.WithStatus(fiber.StatusBadRequest),
	)
	// ErrDeploymentMismatch rejects an import bound to another deployment.
	ErrDeploymentMismatch = result.Err(
		i18n.T("license_deployment_mismatch"),
		result.WithCode(ErrCodeDeploymentMismatch),
		result.WithStatus(fiber.StatusBadRequest),
	)
	// ErrExpired rejects an import already past its grace period.
	ErrExpired = result.Err(
		i18n.T("license_expired"),
		result.WithCode(ErrCodeExpired),
		result.WithStatus(fiber.StatusBadRequest),
	)
	// ErrOutdated rejects an import issued before the license it would replace.
	ErrOutdated = result.Err(
		i18n.T("license_outdated"),
		result.WithCode(ErrCodeOutdated),
		result.WithStatus(fiber.StatusBadRequest),
	)
	// ErrMaintenanceExpired rejects an import whose maintenance ended before
	// this build was made.
	ErrMaintenanceExpired = result.Err(
		i18n.T("license_maintenance_expired"),
		result.WithCode(ErrCodeMaintenanceExpired),
		result.WithStatus(fiber.StatusBadRequest),
	)
	// ErrNotLicensed refuses an operation whose feature the license does not
	// grant, or whose grant has expired.
	ErrNotLicensed = result.Err(
		i18n.T("license_not_licensed"),
		result.WithCode(ErrCodeNotLicensed),
		result.WithStatus(fiber.StatusForbidden),
	)
	// ErrLicenseNotAvailable refuses a license-controlled operation while the
	// deployment has no usable license at all.
	ErrLicenseNotAvailable = result.Err(
		i18n.T("license_not_available"),
		result.WithCode(ErrCodeLicenseNotAvailable),
		result.WithStatus(fiber.StatusForbidden),
	)
)
