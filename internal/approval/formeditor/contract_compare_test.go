package formeditor

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/coldsmirk/vef-framework-go/approval"
	"github.com/coldsmirk/vef-framework-go/formapi"
)

func TestCompareFieldContracts(t *testing.T) {
	t.Run("IgnoresDisplayOnlyDifferences", func(t *testing.T) {
		pc := &approval.FormFieldDefinition{
			Key:         "title",
			Kind:        approval.FieldInput,
			Label:       "PC Title",
			Placeholder: "PC placeholder",
			IsRequired:  true,
			Validation:  &approval.ValidationRule{MaxLength: new(50), Message: "PC message"},
			ColumnType:  approval.ColumnString,
			SortOrder:   0,
		}
		mobile := &approval.FormFieldDefinition{
			Key:         "title",
			Kind:        approval.FieldInput,
			Label:       "Mobile Title",
			Placeholder: "Mobile placeholder",
			IsRequired:  true,
			Validation:  &approval.ValidationRule{MaxLength: new(50), Message: "Mobile message"},
			ColumnType:  approval.ColumnString,
			SortOrder:   4,
		}

		require.NoError(t, compareFieldContracts("title", pc, mobile), "display-only differences should not conflict")
	})

	t.Run("RemoteOptionsNormalizeEmptyParamsMetaAndMapping", func(t *testing.T) {
		pc := &approval.FormFieldDefinition{
			Key:  "dept",
			Kind: approval.FieldSelect,
			OptionSource: &approval.FieldOptionSource{
				Kind: approval.OptionSourceRemote,
				Request: &formapi.Request{
					Resource: "org/dept",
					Action:   "list",
					Params:   map[string]formapi.DynamicValue{},
					Meta:     map[string]formapi.DynamicValue{},
				},
				Mapping: &formapi.OptionMapping{},
			},
		}
		mobile := &approval.FormFieldDefinition{
			Key:  "dept",
			Kind: approval.FieldSelect,
			OptionSource: &approval.FieldOptionSource{
				Kind: approval.OptionSourceRemote,
				Request: &formapi.Request{
					Resource: "org/dept",
					Action:   "list",
				},
			},
		}

		require.NoError(t, compareFieldContracts("dept", pc, mobile), "empty params, empty meta, and empty mapping should match nil")
	})

	t.Run("RemoteOptionsDetectParamDivergence", func(t *testing.T) {
		pc := &approval.FormFieldDefinition{
			Key:  "dept",
			Kind: approval.FieldSelect,
			OptionSource: &approval.FieldOptionSource{
				Kind: approval.OptionSourceRemote,
				Request: &formapi.Request{
					Resource: "org/dept",
					Action:   "list",
					Params: map[string]formapi.DynamicValue{
						"orgId": {Kind: formapi.DynamicValueExpression, Source: "formData.org"},
					},
				},
			},
		}
		mobile := &approval.FormFieldDefinition{
			Key:  "dept",
			Kind: approval.FieldSelect,
			OptionSource: &approval.FieldOptionSource{
				Kind: approval.OptionSourceRemote,
				Request: &formapi.Request{
					Resource: "org/dept",
					Action:   "list",
					Params: map[string]formapi.DynamicValue{
						"orgId": {Kind: formapi.DynamicValueExpression, Source: "formData.otherOrg"},
					},
				},
			},
		}

		err := compareFieldContracts("dept", pc, mobile)
		require.ErrorIs(t, err, approval.ErrInvalidFormDesign, "divergent remote params must fail")
		require.Contains(t, err.Error(), "dept", "error should name field key")
	})

	t.Run("RemoteOptionsCompareMetaChannelAndSeparateFromParams", func(t *testing.T) {
		withRequest := func(req *formapi.Request) *approval.FormFieldDefinition {
			return &approval.FormFieldDefinition{
				Key:  "ward",
				Kind: approval.FieldSelect,
				OptionSource: &approval.FieldOptionSource{
					Kind:    approval.OptionSourceRemote,
					Request: req,
				},
			}
		}

		metaRefA := withRequest(&formapi.Request{
			Resource: "org/ward",
			Action:   "find_options",
			Meta: map[string]formapi.DynamicValue{
				"deptId": {Kind: formapi.DynamicValueReference, Path: "$form.deptId"},
			},
		})
		metaRefASame := withRequest(&formapi.Request{
			Resource: "org/ward",
			Action:   "find_options",
			Meta: map[string]formapi.DynamicValue{
				"deptId": {Kind: formapi.DynamicValueReference, Path: "$form.deptId"},
			},
		})
		metaRefB := withRequest(&formapi.Request{
			Resource: "org/ward",
			Action:   "find_options",
			Meta: map[string]formapi.DynamicValue{
				"deptId": {Kind: formapi.DynamicValueReference, Path: "$form.otherDeptId"},
			},
		})
		paramsRefA := withRequest(&formapi.Request{
			Resource: "org/ward",
			Action:   "find_options",
			Params: map[string]formapi.DynamicValue{
				"deptId": {Kind: formapi.DynamicValueReference, Path: "$form.deptId"},
			},
		})

		require.NoError(t, compareFieldContracts("ward", metaRefA, metaRefASame), "identical meta channels must match")
		require.ErrorIs(t, compareFieldContracts("ward", metaRefA, metaRefB), approval.ErrInvalidFormDesign,
			"divergent meta channels must fail")
		require.ErrorIs(t, compareFieldContracts("ward", metaRefA, paramsRefA), approval.ErrInvalidFormDesign,
			"same key in meta vs params must fail")
	})

	t.Run("RemoteOptionsCompareReferenceParamsByPath", func(t *testing.T) {
		withReference := func(path string) *approval.FormFieldDefinition {
			return &approval.FormFieldDefinition{
				Key:  "dept",
				Kind: approval.FieldSelect,
				OptionSource: &approval.FieldOptionSource{
					Kind: approval.OptionSourceRemote,
					Request: &formapi.Request{
						Resource: "org/dept",
						Action:   "list",
						Params: map[string]formapi.DynamicValue{
							"orgId": {Kind: formapi.DynamicValueReference, Path: path},
						},
					},
				},
			}
		}

		require.NoError(t, compareFieldContracts("dept", withReference("org"), withReference("org")), "one path is one contract")
		require.ErrorIs(t, compareFieldContracts("dept", withReference("org"), withReference("$applicant.orgId")), approval.ErrInvalidFormDesign,
			"references reading different paths must fail")
	})

	t.Run("NumericOptionValuesCompareEqualAcrossNumericTypesButNotStrings", func(t *testing.T) {
		pc := &approval.FormFieldDefinition{
			Key:  "grade",
			Kind: approval.FieldSelect,
			Options: []approval.FieldOption{
				{Label: "One", Value: json.Number("1")},
			},
		}
		sameNum := &approval.FormFieldDefinition{
			Key:  "grade",
			Kind: approval.FieldSelect,
			Options: []approval.FieldOption{
				{Label: "One", Value: float64(1)},
			},
		}
		stringVal := &approval.FormFieldDefinition{
			Key:  "grade",
			Kind: approval.FieldSelect,
			Options: []approval.FieldOption{
				{Label: "One", Value: "1"},
			},
		}

		require.NoError(t, compareFieldContracts("grade", pc, sameNum), "equivalent numeric option values should match")
		require.ErrorIs(t, compareFieldContracts("grade", pc, stringVal), approval.ErrInvalidFormDesign, "number and string option values must not match")
	})

	t.Run("ValidationMessageOnlyDiffersFromNilRule", func(t *testing.T) {
		pc := &approval.FormFieldDefinition{
			Key:        "score",
			Kind:       approval.FieldNumber,
			Validation: &approval.ValidationRule{Message: "custom hint"},
		}
		mobile := &approval.FormFieldDefinition{
			Key:  "score",
			Kind: approval.FieldNumber,
		}
		bounded := &approval.FormFieldDefinition{
			Key:        "score",
			Kind:       approval.FieldNumber,
			Validation: &approval.ValidationRule{Min: new(float64(0))},
		}

		require.NoError(t, compareFieldContracts("score", pc, mobile), "message-only rule should equal nil rule")
		require.ErrorIs(t, compareFieldContracts("score", pc, bounded), approval.ErrInvalidFormDesign, "min bound divergence must fail")
	})

	t.Run("FixedTableIgnoresItemTitleAndColumnOrder", func(t *testing.T) {
		pc := &approval.FormFieldDefinition{
			Key:        "checks",
			Kind:       approval.FieldTable,
			IsRequired: true,
			FixedRows: &approval.TableFixedRows{
				ItemKey:   "item",
				ItemTitle: "PC Header",
				Single: &approval.FixedRowItems{
					Items: []approval.FieldOption{{Label: "Row 1", Value: "1"}},
				},
			},
			Columns: []approval.FormFieldDefinition{
				{Key: "a", Kind: approval.FieldInput, ColumnType: approval.ColumnText},
				{Key: "b", Kind: approval.FieldNumber, ColumnType: approval.ColumnDecimal, Scale: new(2)},
			},
		}
		mobile := &approval.FormFieldDefinition{
			Key:        "checks",
			Kind:       approval.FieldTable,
			IsRequired: true,
			FixedRows: &approval.TableFixedRows{
				ItemKey:   "item",
				ItemTitle: "Mobile Header",
				Single: &approval.FixedRowItems{
					Items: []approval.FieldOption{{Label: "Row 1", Value: "1"}},
				},
			},
			Columns: []approval.FormFieldDefinition{
				{Key: "b", Kind: approval.FieldNumber, ColumnType: approval.ColumnDecimal, Scale: new(2)},
				{Key: "a", Kind: approval.FieldInput, ColumnType: approval.ColumnText},
			},
		}

		require.NoError(t, compareFieldContracts("checks", pc, mobile), "different itemTitle and column order should match")
	})

	t.Run("GroupedFixedTableComparison", func(t *testing.T) {
		baseGrouped := func(itemTitle string, grouping *approval.FixedRowGrouping) *approval.FormFieldDefinition {
			return &approval.FormFieldDefinition{
				Key:        "checks",
				Kind:       approval.FieldTable,
				IsRequired: true,
				FixedRows: &approval.TableFixedRows{
					ItemKey:   "item",
					ItemTitle: itemTitle,
					Grouped:   grouping,
				},
				Columns: []approval.FormFieldDefinition{
					{Key: "note", Kind: approval.FieldInput, ColumnType: approval.ColumnText},
				},
			}
		}

		groups := []approval.FixedRowGroup{
			{Value: "g1", Label: "Group 1", Items: []approval.FieldOption{{Label: "Item A", Value: "a"}}},
			{Value: "g2", Label: "Group 2", Source: &approval.FieldOptionSource{Kind: approval.OptionSourceCodeSet, CodeSet: "hr.skill"}},
		}

		pc := baseGrouped("PC Title", &approval.FixedRowGrouping{Key: "group", Groups: groups})
		mobileSame := baseGrouped("Mobile Title", &approval.FixedRowGrouping{Key: "group", Groups: groups})
		require.NoError(t, compareFieldContracts("checks", pc, mobileSame),
			"grouped fixed tables differing only in itemTitle should match")

		singleTable := &approval.FormFieldDefinition{
			Key:        "checks",
			Kind:       approval.FieldTable,
			IsRequired: true,
			FixedRows: &approval.TableFixedRows{
				ItemKey: "item",
				Single:  &approval.FixedRowItems{Items: []approval.FieldOption{{Label: "Item A", Value: "a"}}},
			},
			Columns: []approval.FormFieldDefinition{
				{Key: "note", Kind: approval.FieldInput, ColumnType: approval.ColumnText},
			},
		}
		require.ErrorIs(t, compareFieldContracts("checks", pc, singleTable), approval.ErrInvalidFormDesign,
			"grouped vs single fixed rows must conflict")

		diffGroupKey := baseGrouped("Mobile Title", &approval.FixedRowGrouping{Key: "cat", Groups: groups})
		require.ErrorIs(t, compareFieldContracts("checks", pc, diffGroupKey), approval.ErrInvalidFormDesign,
			"different group key must conflict")

		swappedOrder := baseGrouped("Mobile Title", &approval.FixedRowGrouping{
			Key:    "group",
			Groups: []approval.FixedRowGroup{groups[1], groups[0]},
		})
		require.ErrorIs(t, compareFieldContracts("checks", pc, swappedOrder), approval.ErrInvalidFormDesign,
			"different group order must conflict")

		diffGroupValue := baseGrouped("Mobile Title", &approval.FixedRowGrouping{
			Key: "group",
			Groups: []approval.FixedRowGroup{
				{Value: "g1_alt", Label: "Group 1", Items: []approval.FieldOption{{Label: "Item A", Value: "a"}}},
				groups[1],
			},
		})
		require.ErrorIs(t, compareFieldContracts("checks", pc, diffGroupValue), approval.ErrInvalidFormDesign,
			"different group value must conflict")

		diffGroupLabel := baseGrouped("Mobile Title", &approval.FixedRowGrouping{
			Key: "group",
			Groups: []approval.FixedRowGroup{
				{Value: "g1", Label: "Group One", Items: []approval.FieldOption{{Label: "Item A", Value: "a"}}},
				groups[1],
			},
		})
		require.ErrorIs(t, compareFieldContracts("checks", pc, diffGroupLabel), approval.ErrInvalidFormDesign,
			"different group label must conflict")

		diffGroupSource := baseGrouped("Mobile Title", &approval.FixedRowGrouping{
			Key: "group",
			Groups: []approval.FixedRowGroup{
				groups[0],
				{Value: "g2", Label: "Group 2", Source: &approval.FieldOptionSource{Kind: approval.OptionSourceCodeSet, CodeSet: "sys.gender"}},
			},
		})
		require.ErrorIs(t, compareFieldContracts("checks", pc, diffGroupSource), approval.ErrInvalidFormDesign,
			"different group source must conflict")
	})

	t.Run("StorageMismatchReportsColumnAndScale", func(t *testing.T) {
		pc := &approval.FormFieldDefinition{
			Key:        "files",
			Kind:       approval.FieldUpload,
			ColumnType: approval.ColumnJSON,
		}
		mobile := &approval.FormFieldDefinition{
			Key:        "files",
			Kind:       approval.FieldUpload,
			ColumnType: approval.ColumnText,
		}

		err := compareFieldContracts("files", pc, mobile)
		require.ErrorIs(t, err, approval.ErrInvalidFormDesign, "storage column mismatch must fail")
		require.Contains(t, err.Error(), "files", "error should name field key")
		require.Contains(t, err.Error(), "json", "error should name pc column type")
		require.Contains(t, err.Error(), "text", "error should name mobile column type")
	})

	t.Run("RemoteOptionsCompareTreeMappingKeys", func(t *testing.T) {
		withMapping := func(mapping *formapi.OptionMapping) *approval.FormFieldDefinition {
			return &approval.FormFieldDefinition{
				Key:  "dept",
				Kind: approval.FieldSelect,
				OptionSource: &approval.FieldOptionSource{
					Kind: approval.OptionSourceRemote,
					Request: &formapi.Request{
						Resource: "md/department",
						Action:   "find_flat_options",
					},
					Mapping: mapping,
				},
			}
		}

		sameA := withMapping(&formapi.OptionMapping{LabelKey: "name", ValueKey: "id", ParentKey: "parentId"})
		sameB := withMapping(&formapi.OptionMapping{LabelKey: "name", ValueKey: "id", ParentKey: "parentId"})
		diffParent := withMapping(&formapi.OptionMapping{LabelKey: "name", ValueKey: "id", ParentKey: "pid"})
		diffChildren := withMapping(&formapi.OptionMapping{LabelKey: "name", ValueKey: "id", ChildrenKey: "sub"})

		require.NoError(t, compareFieldContracts("dept", sameA, sameB), "identical parentKey mappings should match")
		require.ErrorIs(t, compareFieldContracts("dept", sameA, diffParent), approval.ErrInvalidFormDesign, "different parentKey must fail")
		require.ErrorIs(t, compareFieldContracts("dept", sameA, diffChildren), approval.ErrInvalidFormDesign, "parentKey vs childrenKey must fail")
	})

	t.Run("TreeSelectMultiplicityDivergenceFailsKindCompare", func(t *testing.T) {
		pc := &approval.FormFieldDefinition{
			Key:        "region",
			Kind:       approval.FieldSelect,
			IsMultiple: false,
			ColumnType: approval.ColumnText,
		}
		mobile := &approval.FormFieldDefinition{
			Key:        "region",
			Kind:       approval.FieldSelect,
			IsMultiple: true,
			ColumnType: approval.ColumnJSON,
		}

		err := compareFieldContracts("region", pc, mobile)
		require.ErrorIs(t, err, approval.ErrInvalidFormDesign, "single vs multi tree select must fail")
		require.Contains(t, err.Error(), "region", "error should name field key")
	})
}
