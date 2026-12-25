package service

import (
	"cmp"
	"context"
	"fmt"
	"maps"

	"github.com/coldsmirk/vef-framework-go/approval"
	"github.com/coldsmirk/vef-framework-go/orm"
)

// LoadStartFieldPermissions returns what the start node of a version lets the
// applicant do with each top-level field of its form, every field named. It is
// nil for a version without form fields. The version needs its id and
// form_fields loaded.
func LoadStartFieldPermissions(ctx context.Context, db orm.DB, version *approval.FlowVersion) (map[string]approval.Permission, error) {
	if len(version.FormFields) == 0 {
		return nil, nil
	}

	var start approval.FlowNode
	if err := db.NewSelect().
		Model(&start).
		Select("field_permissions").
		Where(func(cb orm.ConditionBuilder) {
			cb.Equals("flow_version_id", version.ID).
				Equals("kind", approval.NodeStart)
		}).
		Scan(ctx); err != nil {
		return nil, fmt.Errorf("load start node field permissions: %w", err)
	}

	permissions := make(map[string]approval.Permission, len(version.FormFields))
	for _, field := range version.FormFields {
		permissions[field.Key] = cmp.Or(start.FieldPermissions[field.Key], approval.DefaultStartFieldPermission)
	}

	return permissions, nil
}

// MergeSubmission returns the form data an instance holds once its applicant
// submits: current (nil on a start) with every submitted field the applicant
// may write. A submitted value of any other field is dropped, so a
// resubmission keeps what the approvers filled in, and one that holds no value
// yet takes the default its design declares. A key naming no field passes
// through for ValidateFormData to refuse.
func MergeSubmission(
	fields []approval.FormFieldDefinition,
	permissions map[string]approval.Permission,
	current, submitted map[string]any,
) map[string]any {
	merged := make(map[string]any, len(current)+len(submitted))
	maps.Copy(merged, current)

	for key, value := range submitted {
		if permission, named := permissions[key]; !named || permission.IsWritable() {
			merged[key] = value
		}
	}

	for _, field := range fields {
		if field.DefaultValue == nil || permissions[field.Key].IsWritable() {
			continue
		}

		if _, held := merged[field.Key]; !held {
			merged[field.Key] = field.DefaultValue
		}
	}

	return merged
}
