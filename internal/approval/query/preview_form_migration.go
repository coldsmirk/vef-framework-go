package query

import (
	"context"
	"encoding/json"

	"github.com/coldsmirk/vef-framework-go/approval"
	"github.com/coldsmirk/vef-framework-go/internal/approval/service"
	"github.com/coldsmirk/vef-framework-go/internal/approval/storage"
	"github.com/coldsmirk/vef-framework-go/internal/cqrs"
)

// PreviewFormMigrationQuery previews what deploying a design would do to the
// projection tables of a flow with table storage: the structural changes
// against the published version, and the existing values the given conversion
// rules fail to convert. Nothing is written.
type PreviewFormMigrationQuery struct {
	cqrs.BaseQuery

	FlowID        string
	FormSchema    json.RawMessage
	FormMigration []approval.FieldMigration
}

// PreviewFormMigrationHandler handles the PreviewFormMigrationQuery.
type PreviewFormMigrationHandler struct {
	formParser approval.FormSchemaParser
	projector  *storage.Projector
}

// NewPreviewFormMigrationHandler creates a new PreviewFormMigrationHandler.
func NewPreviewFormMigrationHandler(formParser approval.FormSchemaParser, projector *storage.Projector) *PreviewFormMigrationHandler {
	return &PreviewFormMigrationHandler{formParser: formParser, projector: projector}
}

func (h *PreviewFormMigrationHandler) Handle(ctx context.Context, query PreviewFormMigrationQuery) (*storage.Preview, error) {
	fields, err := service.DeriveFormFields(ctx, h.formParser, query.FormSchema)
	if err != nil {
		return nil, err
	}

	return h.projector.Preview(ctx, query.FlowID, fields, query.FormMigration)
}
