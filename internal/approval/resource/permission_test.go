package resource_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/coldsmirk/vef-framework-go/api"
	"github.com/coldsmirk/vef-framework-go/internal/api/collector"
	iresource "github.com/coldsmirk/vef-framework-go/internal/approval/resource"
)

func TestManagementResourceRequiredPermissions(t *testing.T) {
	collectors := []api.OperationsCollector{
		collector.NewResourceProviderCollector(),
		collector.NewEmbeddedProviderCollector(),
	}

	t.Run("FlowResource", func(t *testing.T) {
		resource := iresource.NewFlowResource(nil, nil)
		specs := collectSpecs(resource, collectors...)

		expected := map[string]string{
			"create":                 "approval.flow.create",
			"deploy":                 "approval.flow.deploy",
			"publish_version":        "approval.flow.publish",
			"enable_form_table":      "approval.flow.publish",
			"preview_form_table":     "approval.flow.publish",
			"disable_form_table":     "approval.flow.publish",
			"rebuild_form_table":     "approval.flow.publish",
			"preview_form_migration": "approval.flow.deploy",
			"get_graph":              "approval.flow.query",
			"find_flows":             "approval.flow.query",
			"update":                 "approval.flow.update",
			"toggle_active":          "approval.flow.update",
			"assign_business_kind":   "approval.flow.update",
			"find_versions":          "approval.flow.query",
			"find_initiators":        "approval.flow.query",
			"list_business_kinds":    "approval.flow.query",
			"list_kind_options":      "approval.flow.query",
		}

		assertRequiredPermissions(t, specs, expected)
	})

	t.Run("CategoryResource", func(t *testing.T) {
		resource := iresource.NewCategoryResource()
		specs := collectSpecs(resource, collectors...)

		expected := map[string]string{
			"find_tree": "approval.category.query",
			"create":    "approval.category.create",
			"update":    "approval.category.update",
			"delete":    "approval.category.delete",
		}

		assertRequiredPermissions(t, specs, expected)
	})

	t.Run("DelegationResource", func(t *testing.T) {
		resource := iresource.NewDelegationResource()
		specs := collectSpecs(resource, collectors...)

		expected := map[string]string{
			"find_page": "approval.delegation.query",
			"create":    "approval.delegation.create",
			"update":    "approval.delegation.update",
			"delete":    "approval.delegation.delete",
		}

		assertRequiredPermissions(t, specs, expected)
	})

	t.Run("AdminResource", func(t *testing.T) {
		resource := iresource.NewAdminResource(nil, nil, nil, nil)
		specs := collectSpecs(resource, collectors...)

		expected := map[string]string{
			"find_instances":            "approval.instance.query",
			"find_tasks":                "approval.task.query",
			"get_instance_detail":       "approval.instance.detail",
			"find_action_logs":          "approval.action_log.query",
			"get_metrics":               "approval.metrics.query",
			"find_business_projections": "approval.binding.query",
			"void_instance":             "approval.instance.void", "plan_void": "approval.instance.void",
			"terminate_instance":        "approval.instance.terminate",
			"apply_handovers":           "approval.handover.apply",
			"reassign_task":             "approval.task.reassign",
			"retry_business_projection": "approval.binding.retry",
		}

		assertRequiredPermissions(t, specs, expected)
	})
}

func collectSpecs(resource api.Resource, collectors ...api.OperationsCollector) []api.OperationSpec {
	var specs []api.OperationSpec
	for _, item := range collectors {
		specs = append(specs, item.Collect(resource)...)
	}

	return specs
}

func assertRequiredPermissions(t *testing.T, specs []api.OperationSpec, expected map[string]string) {
	t.Helper()

	require.NotEmpty(t, specs, "Should collect operations from resource")

	permByAction := make(map[string]string, len(specs))
	for _, spec := range specs {
		permByAction[spec.Action] = spec.RequiredPermission
	}

	for action, permission := range expected {
		actual, exists := permByAction[action]
		require.True(t, exists, "Should expose %s action", action)
		assert.Equal(t, permission, actual, "Action %s should declare the expected RequiredPermission", action)
	}

	// Reverse direction: every exposed action must be covered by the expected
	// map, so a newly-added operation cannot ship without a permission assertion
	// (the gap that let find_initiators slip through unchecked).
	for action := range permByAction {
		_, covered := expected[action]
		assert.Truef(t, covered, "Action %q is exposed but missing from the expected permission map", action)
	}
}
