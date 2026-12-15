package service

import "github.com/coldsmirk/vef-framework-go/approval"

// NormalizeFormData stores false for every boolean field, and every boolean
// column of every detail-table row, that holds no value, and returns the form
// data, allocated when it was nil and a boolean needed a value. A switch or
// checkbox nobody touched means "no"; storing it as such keeps field and
// expression conditions, form views and table storage from seeing a third,
// unanswered state. It runs wherever input becomes the instance's form data:
// start, resubmit and a decision that edits the form.
func NormalizeFormData(fields []approval.FormFieldDefinition, formData map[string]any) map[string]any {
	for _, field := range fields {
		if field.Kind == approval.FieldTable {
			normalizeTableRows(field, formData[field.Key])

			continue
		}

		if field.Kind != approval.FieldBoolean || formData[field.Key] != nil {
			continue
		}

		if formData == nil {
			formData = make(map[string]any, len(fields))
		}

		formData[field.Key] = false
	}

	return formData
}

// normalizeTableRows fills the boolean cells of a detail table's rows in
// place. A value that is not a list of row objects is left for validation to
// reject.
func normalizeTableRows(field approval.FormFieldDefinition, value any) {
	rows, ok := value.([]any)
	if !ok {
		return
	}

	for _, item := range rows {
		row, ok := item.(map[string]any)
		if !ok {
			continue
		}

		for _, column := range field.Columns {
			if column.Kind == approval.FieldBoolean && row[column.Key] == nil {
				row[column.Key] = false
			}
		}
	}
}
