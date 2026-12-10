package service

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/coldsmirk/vef-framework-go/approval"
	"github.com/coldsmirk/vef-framework-go/result"
)

// DeriveFormFields runs the parser over a host form schema and normalizes its
// failure into a form-design outcome. The built-in parser's faults already
// carry a result.Error (with approval.ErrCodeInvalidFormDesign), so a plain
// context wrap keeps that specific message first for the API caller. A host
// parser may return a bare error with no result.Error; wrap it in the
// form-design sentinel so it still surfaces as an invalid-form-design
// outcome, not a raw 500.
func DeriveFormFields(ctx context.Context, parser approval.FormSchemaParser, schema json.RawMessage) ([]approval.FormFieldDefinition, error) {
	fields, err := parser.ParseFormFields(ctx, schema)
	if err != nil {
		if _, ok := result.AsErr(err); ok {
			return nil, fmt.Errorf("parse form schema: %w", err)
		}

		return nil, fmt.Errorf("%w: %w", approval.ErrInvalidFormDesign, err)
	}

	return fields, nil
}
