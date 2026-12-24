package service

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/coldsmirk/vef-framework-go/approval"
	"github.com/coldsmirk/vef-framework-go/formapi"
)

func TestValidateFormFields(t *testing.T) {
	svc := NewFlowDefinitionService()

	field := func(key string, kind approval.FieldKind) approval.FormFieldDefinition {
		return approval.FormFieldDefinition{Key: key, Kind: kind, Label: key}
	}

	t.Run("AcceptsNilFields", func(t *testing.T) {
		assert.NoError(t, svc.ValidateFormFields(nil), "A flow without a form is valid")
	})

	t.Run("AcceptsValidFields", func(t *testing.T) {
		minLen, maxLen := 1, 100
		minVal, maxVal := 0.0, 10.0
		fields := []approval.FormFieldDefinition{
			{
				Key: "title", Kind: approval.FieldInput, Label: "标题",
				Validation: &approval.ValidationRule{MinLength: &minLen, MaxLength: &maxLen, Pattern: `^\w+$`},
			},
			{
				Key: "amount", Kind: approval.FieldNumber, Label: "金额",
				Validation: &approval.ValidationRule{Min: &minVal, Max: &maxVal},
			},
		}

		assert.NoError(t, svc.ValidateFormFields(fields), "A well-formed field list should pass")
	})

	t.Run("RejectsEmptyKey", func(t *testing.T) {
		fields := []approval.FormFieldDefinition{field("", approval.FieldInput)}
		assert.ErrorIs(t, svc.ValidateFormFields(fields), errFormFieldKeyEmpty, "A blank field key should be rejected")
	})

	t.Run("RejectsWhitespaceKey", func(t *testing.T) {
		fields := []approval.FormFieldDefinition{field("   ", approval.FieldInput)}
		assert.ErrorIs(t, svc.ValidateFormFields(fields), errFormFieldKeyEmpty,
			"a whitespace-only key sanitizes to an empty identifier at publish and must be rejected at deploy")
	})

	t.Run("RejectsDuplicateKey", func(t *testing.T) {
		fields := []approval.FormFieldDefinition{
			field("amount", approval.FieldNumber),
			field("amount", approval.FieldInput),
		}
		assert.ErrorIs(t, svc.ValidateFormFields(fields), errDuplicateFormFieldKey, "Duplicate field keys should be rejected")
	})

	t.Run("RejectsUnknownKind", func(t *testing.T) {
		fields := []approval.FormFieldDefinition{field("x", approval.FieldKind("matrix"))}
		assert.ErrorIs(t, svc.ValidateFormFields(fields), errInvalidFormFieldKind, "An unknown field kind should be rejected")
	})

	t.Run("RejectsUncompilablePattern", func(t *testing.T) {
		f := field("title", approval.FieldInput)
		f.Validation = &approval.ValidationRule{Pattern: "(unclosed"}

		assert.ErrorIs(t, svc.ValidateFormFields([]approval.FormFieldDefinition{f}), errInvalidFormPattern,
			"A pattern that does not compile must fail at deploy, not at submission")
	})

	t.Run("RejectsInvertedLengthBounds", func(t *testing.T) {
		minLen, maxLen := 10, 2
		f := field("title", approval.FieldInput)
		f.Validation = &approval.ValidationRule{MinLength: &minLen, MaxLength: &maxLen}

		assert.ErrorIs(t, svc.ValidateFormFields([]approval.FormFieldDefinition{f}), errInvalidFormLengthRange,
			"minLength > maxLength is unsatisfiable")
	})

	t.Run("RejectsInvertedValueBounds", func(t *testing.T) {
		minVal, maxVal := 10.0, 2.0
		f := field("amount", approval.FieldNumber)
		f.Validation = &approval.ValidationRule{Min: &minVal, Max: &maxVal}

		assert.ErrorIs(t, svc.ValidateFormFields([]approval.FormFieldDefinition{f}), errInvalidFormValueRange,
			"min > max is unsatisfiable")
	})
}

func TestValidateFormFieldsDevice(t *testing.T) {
	svc := NewFlowDefinitionService()
	field := func(device approval.FormDevice) []approval.FormFieldDefinition {
		return []approval.FormFieldDefinition{{Key: "reason", Kind: approval.FieldInput, Label: "Reason", Device: device}}
	}

	for _, device := range []approval.FormDevice{"", approval.FormDevicePC, approval.FormDeviceMobile} {
		assert.NoError(t, svc.ValidateFormFields(field(device)), "Device %q should be accepted", device)
	}

	assert.ErrorIs(t, svc.ValidateFormFields(field("tablet")), errInvalidFormDevice, "An unknown device would switch the requirement off unnoticed")
}

func TestValidateFormFieldsTableColumns(t *testing.T) {
	svc := new(FlowDefinitionService)

	table := func(columns ...approval.FormFieldDefinition) []approval.FormFieldDefinition {
		return []approval.FormFieldDefinition{
			{Key: "items", Kind: approval.FieldTable, Label: "Items", Columns: columns},
		}
	}

	t.Run("AcceptsValidTable", func(t *testing.T) {
		fields := table(
			approval.FormFieldDefinition{Key: "name", Kind: approval.FieldInput},
			approval.FormFieldDefinition{Key: "qty", Kind: approval.FieldNumber},
		)
		assert.NoError(t, svc.ValidateFormFields(fields), "a table with valid columns should deploy")
	})

	t.Run("RejectsTableWithoutColumns", func(t *testing.T) {
		assert.ErrorIs(t, svc.ValidateFormFields(table()), errTableColumnsRequired,
			"a table field with no columns has no row shape and must be rejected")
	})

	t.Run("RejectsNestedTable", func(t *testing.T) {
		fields := table(approval.FormFieldDefinition{Key: "sub", Kind: approval.FieldTable})
		assert.ErrorIs(t, svc.ValidateFormFields(fields), errNestedTableColumn,
			"detail tables are single-level by design")
	})

	t.Run("RejectsDuplicateColumnKeys", func(t *testing.T) {
		fields := table(
			approval.FormFieldDefinition{Key: "name", Kind: approval.FieldInput},
			approval.FormFieldDefinition{Key: "name", Kind: approval.FieldInput},
		)
		assert.ErrorIs(t, svc.ValidateFormFields(fields), errDuplicateFormFieldKey,
			"column keys must be unique within their table")
	})

	t.Run("RejectsColumnsOnScalarField", func(t *testing.T) {
		fields := []approval.FormFieldDefinition{
			{Key: "reason", Kind: approval.FieldInput, Columns: []approval.FormFieldDefinition{{Key: "x", Kind: approval.FieldInput}}},
		}
		assert.ErrorIs(t, svc.ValidateFormFields(fields), errColumnsOnScalarField,
			"columns on a scalar field hide a designer bug and must be rejected")
	})

	t.Run("RejectsWhitespaceColumnKey", func(t *testing.T) {
		fields := table(approval.FormFieldDefinition{Key: "  ", Kind: approval.FieldInput})
		assert.ErrorIs(t, svc.ValidateFormFields(fields), errFormFieldKeyEmpty,
			"a whitespace-only column key sanitizes to an empty identifier at publish and must be rejected at deploy")
	})
}

func TestValidateFormFieldsOptionSource(t *testing.T) {
	svc := new(FlowDefinitionService)

	selectField := func(source *approval.FieldOptionSource) []approval.FormFieldDefinition {
		return []approval.FormFieldDefinition{
			{Key: "city", Kind: approval.FieldSelect, Label: "城市", OptionSource: source},
		}
	}

	t.Run("AcceptsAbsentSource", func(t *testing.T) {
		assert.NoError(t, svc.ValidateFormFields(selectField(nil)),
			"a select with no unresolved source is a static or free-form field and must deploy")
	})

	t.Run("AcceptsCompleteRemoteSource", func(t *testing.T) {
		fields := selectField(&approval.FieldOptionSource{
			Kind:    approval.OptionSourceRemote,
			Request: &formapi.Request{Resource: "city", Action: "list"},
		})
		assert.NoError(t, svc.ValidateFormFields(fields), "a remote source naming an operation must deploy")
	})

	t.Run("RejectsUnknownKind", func(t *testing.T) {
		fields := selectField(&approval.FieldOptionSource{
			Kind:    approval.OptionSourceKind("graphql"),
			Request: &formapi.Request{Resource: "city", Action: "list"},
		})
		assert.ErrorIs(t, svc.ValidateFormFields(fields), errInvalidOptionSourceKind,
			"a kind no consumer knows how to resolve must be rejected at deploy")
	})

	t.Run("RejectsMissingRequest", func(t *testing.T) {
		fields := selectField(&approval.FieldOptionSource{Kind: approval.OptionSourceRemote})
		assert.ErrorIs(t, svc.ValidateFormFields(fields), errRemoteOptionRequestIncomplete,
			"a remote source naming no operation resolves nowhere and must be rejected at deploy")
	})

	t.Run("RejectsBlankResource", func(t *testing.T) {
		fields := selectField(&approval.FieldOptionSource{
			Kind:    approval.OptionSourceRemote,
			Request: &formapi.Request{Resource: "  ", Action: "list"},
		})
		assert.ErrorIs(t, svc.ValidateFormFields(fields), errRemoteOptionRequestIncomplete,
			"a whitespace-only resource addresses nothing and must be rejected at deploy")
	})

	t.Run("RejectsBlankAction", func(t *testing.T) {
		fields := selectField(&approval.FieldOptionSource{
			Kind:    approval.OptionSourceRemote,
			Request: &formapi.Request{Resource: "city", Action: ""},
		})
		assert.ErrorIs(t, svc.ValidateFormFields(fields), errRemoteOptionRequestIncomplete,
			"a remote source without an action addresses nothing and must be rejected at deploy")
	})

	t.Run("AcceptsCodeSetSource", func(t *testing.T) {
		fields := selectField(&approval.FieldOptionSource{Kind: approval.OptionSourceCodeSet, CodeSet: "sys.city"})
		assert.NoError(t, svc.ValidateFormFields(fields), "a code set source naming a dictionary must deploy")
	})

	t.Run("RejectsBlankCodeSet", func(t *testing.T) {
		fields := selectField(&approval.FieldOptionSource{Kind: approval.OptionSourceCodeSet, CodeSet: "  "})
		assert.ErrorIs(t, svc.ValidateFormFields(fields), errCodeSetOptionSourceIncomplete,
			"a code set source naming no dictionary has no options and must be rejected at deploy")
	})

	t.Run("RejectsBrokenSourceOnTableColumn", func(t *testing.T) {
		fields := []approval.FormFieldDefinition{{
			Key: "items", Kind: approval.FieldTable, Label: "明细",
			Columns: []approval.FormFieldDefinition{{
				Key: "unit", Kind: approval.FieldSelect,
				OptionSource: &approval.FieldOptionSource{Kind: approval.OptionSourceRemote},
			}},
		}}

		err := svc.ValidateFormFields(fields)

		assert.ErrorIs(t, err, errRemoteOptionRequestIncomplete,
			"a column's option source is validated exactly like a root field's")
		assert.Contains(t, err.Error(), "items.unit",
			"the message must name the table-qualified column path so the designer can find it")
	})
}

func TestValidateFormFieldsDateGranularity(t *testing.T) {
	svc := new(FlowDefinitionService)

	t.Run("AcceptsValidGranularitiesOnDateAndDateRange", func(t *testing.T) {
		for _, kind := range []approval.FieldKind{approval.FieldDate, approval.FieldDateRange} {
			for _, gran := range []approval.DateGranularity{
				"",
				approval.DateGranularityYear,
				approval.DateGranularityQuarter,
				approval.DateGranularityMonth,
				approval.DateGranularityDay,
			} {
				fields := []approval.FormFieldDefinition{{Key: "d", Kind: kind, Granularity: gran}}
				assert.NoError(t, svc.ValidateFormFields(fields), "kind=%q granularity=%q should deploy", kind, gran)
			}
		}
	})

	t.Run("AcceptsDatetimeAndDateRangeAsTableColumns", func(t *testing.T) {
		fields := []approval.FormFieldDefinition{{
			Key: "items", Kind: approval.FieldTable,
			Columns: []approval.FormFieldDefinition{
				{Key: "at", Kind: approval.FieldDatetime},
				{Key: "span", Kind: approval.FieldDateRange, Granularity: approval.DateGranularityQuarter},
			},
		}}
		assert.NoError(t, svc.ValidateFormFields(fields), "datetime and daterange columns must deploy consistently with projector")
	})

	t.Run("RejectsUnknownGranularity", func(t *testing.T) {
		fields := []approval.FormFieldDefinition{{Key: "d", Kind: approval.FieldDate, Granularity: approval.DateGranularity("week")}}
		assert.ErrorIs(t, svc.ValidateFormFields(fields), errInvalidDateGranularity)
	})

	t.Run("RejectsGranularityOnNonDateKinds", func(t *testing.T) {
		for _, kind := range []approval.FieldKind{
			approval.FieldInput,
			approval.FieldDatetime,
			approval.FieldNumber,
			approval.FieldSelect,
		} {
			fields := []approval.FormFieldDefinition{{Key: "f", Kind: kind, Granularity: approval.DateGranularityMonth}}
			assert.ErrorIs(t, svc.ValidateFormFields(fields), errGranularityNotAllowed,
				"granularity must be rejected on %q", kind)
		}
	})

	t.Run("RejectsInvalidGranularityOnTableColumn", func(t *testing.T) {
		fields := []approval.FormFieldDefinition{{
			Key: "items", Kind: approval.FieldTable,
			Columns: []approval.FormFieldDefinition{
				{Key: "period", Kind: approval.FieldDate, Granularity: approval.DateGranularity("hour")},
			},
		}}
		err := svc.ValidateFormFields(fields)
		assert.ErrorIs(t, err, errInvalidDateGranularity)
		assert.Contains(t, err.Error(), "items.period")
	})
}

func TestValidateFormFieldsTableFixedRows(t *testing.T) {
	svc := new(FlowDefinitionService)

	columns := []approval.FormFieldDefinition{
		{Key: "result", Kind: approval.FieldSelect, Label: "结果"},
		{Key: "owner", Kind: approval.FieldInput, Label: "责任人"},
	}

	tableWithFixed := func(fixed *approval.TableFixedRows) []approval.FormFieldDefinition {
		return []approval.FormFieldDefinition{{
			Key: "checks", Kind: approval.FieldTable, Label: "自查表",
			Columns:   columns,
			FixedRows: fixed,
		}}
	}

	t.Run("AcceptsStaticCodeSetAndRemoteSingleFixedRows", func(t *testing.T) {
		assert.NoError(t, svc.ValidateFormFields(tableWithFixed(&approval.TableFixedRows{
			ItemKey:   "item",
			ItemTitle: "自查内容",
			Single: &approval.FixedRowItems{
				Items: []approval.FieldOption{
					{Value: "c1", Label: "项1"},
					{Value: 2, Label: "项2"},
				},
			},
		})), "static fixed rows with unique non-empty values must deploy")

		assert.NoError(t, svc.ValidateFormFields(tableWithFixed(&approval.TableFixedRows{
			ItemKey: "item",
			Single: &approval.FixedRowItems{
				Source: &approval.FieldOptionSource{Kind: approval.OptionSourceCodeSet, CodeSet: "hosp.check"},
			},
		})), "codeSet fixed rows must deploy")

		assert.NoError(t, svc.ValidateFormFields(tableWithFixed(&approval.TableFixedRows{
			ItemKey: "item",
			Single: &approval.FixedRowItems{
				Source: &approval.FieldOptionSource{
					Kind:    approval.OptionSourceRemote,
					Request: &formapi.Request{Resource: "hosp/check", Action: "list"},
				},
			},
		})), "remote fixed rows with complete request must deploy")
	})

	t.Run("AcceptsGroupedFixedRowsWithMixedSourcesAndCrossGroupDuplicateItems", func(t *testing.T) {
		assert.NoError(t, svc.ValidateFormFields(tableWithFixed(&approval.TableFixedRows{
			ItemKey:   "item",
			ItemTitle: "自查内容",
			Grouped: &approval.FixedRowGrouping{
				Key: "group",
				Groups: []approval.FixedRowGroup{
					{
						Value: "g1",
						Label: "分组一",
						Items: []approval.FieldOption{{Value: "shared", Label: "项一"}},
					},
					{
						Value: "g2",
						Label: "分组二",
						Items: []approval.FieldOption{{Value: "shared", Label: "项一（同值跨组）"}},
					},
					{
						Value:  "g3",
						Label:  "字典组",
						Source: &approval.FieldOptionSource{Kind: approval.OptionSourceCodeSet, CodeSet: "hosp.check"},
					},
					{
						Value: "g4",
						Label: "接口组",
						Source: &approval.FieldOptionSource{
							Kind:    approval.OptionSourceRemote,
							Request: &formapi.Request{Resource: "hosp/check", Action: "list"},
						},
					},
				},
			},
		})), "grouped fixed rows with mixed valid sources and shared item values across groups must deploy")
	})

	t.Run("RejectsFixedRowsOnScalarField", func(t *testing.T) {
		fields := []approval.FormFieldDefinition{{
			Key: "title", Kind: approval.FieldInput,
			FixedRows: &approval.TableFixedRows{
				ItemKey: "item",
				Single:  &approval.FixedRowItems{Items: []approval.FieldOption{{Value: "a", Label: "A"}}},
			},
		}}
		assert.ErrorIs(t, svc.ValidateFormFields(fields), errFixedRowsOnScalarField,
			"only table fields may declare fixed rows")
	})

	t.Run("RejectsEmptyItemKey", func(t *testing.T) {
		err := svc.ValidateFormFields(tableWithFixed(&approval.TableFixedRows{
			ItemKey: "   ",
			Single:  &approval.FixedRowItems{Items: []approval.FieldOption{{Value: "a", Label: "A"}}},
		}))
		assert.ErrorIs(t, err, errFixedRowsItemKeyEmpty, "whitespace itemKey must be rejected")
	})

	t.Run("RejectsItemKeyCollidingWithColumn", func(t *testing.T) {
		err := svc.ValidateFormFields(tableWithFixed(&approval.TableFixedRows{
			ItemKey: "owner",
			Single:  &approval.FixedRowItems{Items: []approval.FieldOption{{Value: "a", Label: "A"}}},
		}))
		assert.ErrorIs(t, err, errFixedRowsItemKeyConflict, "itemKey must not collide with any template column key")
	})

	t.Run("RejectsMissingOrAmbiguousMode", func(t *testing.T) {
		assert.ErrorIs(t, svc.ValidateFormFields(tableWithFixed(&approval.TableFixedRows{
			ItemKey: "item",
		})), errFixedRowsModeRequired, "fixed rows without single or grouped must be rejected")

		assert.ErrorIs(t, svc.ValidateFormFields(tableWithFixed(&approval.TableFixedRows{
			ItemKey: "item",
			Single:  &approval.FixedRowItems{Items: []approval.FieldOption{{Value: "a", Label: "A"}}},
			Grouped: &approval.FixedRowGrouping{
				Key:    "group",
				Groups: []approval.FixedRowGroup{{Value: "g1", Label: "G1", Items: []approval.FieldOption{{Value: "a", Label: "A"}}}},
			},
		})), errFixedRowsModeAmbiguous, "fixed rows cannot declare both single and grouped")
	})

	t.Run("RejectsMissingOrAmbiguousSource", func(t *testing.T) {
		assert.ErrorIs(t, svc.ValidateFormFields(tableWithFixed(&approval.TableFixedRows{
			ItemKey: "item",
			Single:  &approval.FixedRowItems{},
		})), errFixedRowsSourceRequired, "single fixed rows without items or source must be rejected")

		assert.ErrorIs(t, svc.ValidateFormFields(tableWithFixed(&approval.TableFixedRows{
			ItemKey: "item",
			Single: &approval.FixedRowItems{
				Items:  []approval.FieldOption{{Value: "a", Label: "A"}},
				Source: &approval.FieldOptionSource{Kind: approval.OptionSourceCodeSet, CodeSet: "hosp.check"},
			},
		})), errFixedRowsSourceAmbiguous, "single fixed rows cannot declare both static items and a dynamic source")

		assert.ErrorIs(t, svc.ValidateFormFields(tableWithFixed(&approval.TableFixedRows{
			ItemKey: "item",
			Grouped: &approval.FixedRowGrouping{
				Key:    "group",
				Groups: []approval.FixedRowGroup{{Value: "g1", Label: "G1"}},
			},
		})), errFixedRowsSourceRequired, "grouped item set without items or source must be rejected")

		assert.ErrorIs(t, svc.ValidateFormFields(tableWithFixed(&approval.TableFixedRows{
			ItemKey: "item",
			Grouped: &approval.FixedRowGrouping{
				Key: "group",
				Groups: []approval.FixedRowGroup{{
					Value:  "g1",
					Label:  "G1",
					Items:  []approval.FieldOption{{Value: "a", Label: "A"}},
					Source: &approval.FieldOptionSource{Kind: approval.OptionSourceCodeSet, CodeSet: "hosp.check"},
				}},
			},
		})), errFixedRowsSourceAmbiguous, "grouped item set cannot declare both static items and a dynamic source")
	})

	t.Run("RejectsInvalidGroupConfiguration", func(t *testing.T) {
		assert.ErrorIs(t, svc.ValidateFormFields(tableWithFixed(&approval.TableFixedRows{
			ItemKey: "item",
			Grouped: &approval.FixedRowGrouping{
				Key:    "  ",
				Groups: []approval.FixedRowGroup{{Value: "g1", Label: "G1", Items: []approval.FieldOption{{Value: "a", Label: "A"}}}},
			},
		})), errFixedRowsGroupKeyEmpty, "whitespace group key must be rejected")

		assert.ErrorIs(t, svc.ValidateFormFields(tableWithFixed(&approval.TableFixedRows{
			ItemKey: "item",
			Grouped: &approval.FixedRowGrouping{
				Key:    "item",
				Groups: []approval.FixedRowGroup{{Value: "g1", Label: "G1", Items: []approval.FieldOption{{Value: "a", Label: "A"}}}},
			},
		})), errFixedRowsGroupKeyConflict, "group key colliding with itemKey must be rejected")

		assert.ErrorIs(t, svc.ValidateFormFields(tableWithFixed(&approval.TableFixedRows{
			ItemKey: "item",
			Grouped: &approval.FixedRowGrouping{
				Key:    "owner",
				Groups: []approval.FixedRowGroup{{Value: "g1", Label: "G1", Items: []approval.FieldOption{{Value: "a", Label: "A"}}}},
			},
		})), errFixedRowsGroupKeyConflict, "group key colliding with template column must be rejected")

		assert.ErrorIs(t, svc.ValidateFormFields(tableWithFixed(&approval.TableFixedRows{
			ItemKey: "item",
			Grouped: &approval.FixedRowGrouping{Key: "group"},
		})), errFixedRowsGroupsRequired, "grouped fixed rows with no groups must be rejected")

		assert.ErrorIs(t, svc.ValidateFormFields(tableWithFixed(&approval.TableFixedRows{
			ItemKey: "item",
			Grouped: &approval.FixedRowGrouping{
				Key:    "group",
				Groups: []approval.FixedRowGroup{{Value: "  ", Label: "G1", Items: []approval.FieldOption{{Value: "a", Label: "A"}}}},
			},
		})), errFixedRowsGroupValueEmpty, "blank group value must be rejected")

		assert.ErrorIs(t, svc.ValidateFormFields(tableWithFixed(&approval.TableFixedRows{
			ItemKey: "item",
			Grouped: &approval.FixedRowGrouping{
				Key: "group",
				Groups: []approval.FixedRowGroup{
					{Value: "g1", Label: "G1", Items: []approval.FieldOption{{Value: "a", Label: "A"}}},
					{Value: " g1 ", Label: "G1 dup", Items: []approval.FieldOption{{Value: "b", Label: "B"}}},
				},
			},
		})), errFixedRowsDuplicateGroup, "duplicate trimmed group values must be rejected")

		assert.ErrorIs(t, svc.ValidateFormFields(tableWithFixed(&approval.TableFixedRows{
			ItemKey: "item",
			Grouped: &approval.FixedRowGrouping{
				Key:    "group",
				Groups: []approval.FixedRowGroup{{Value: "g1", Label: "   ", Items: []approval.FieldOption{{Value: "a", Label: "A"}}}},
			},
		})), errFixedRowsGroupLabelEmpty, "blank group label must be rejected")
	})

	t.Run("RejectsBlankOrDuplicateStaticItemValues", func(t *testing.T) {
		assert.ErrorIs(t, svc.ValidateFormFields(tableWithFixed(&approval.TableFixedRows{
			ItemKey: "item",
			Single:  &approval.FixedRowItems{Items: []approval.FieldOption{{Value: "  ", Label: "空值"}}},
		})), errFixedRowsInvalidItem, "blank static item value must be rejected")

		assert.ErrorIs(t, svc.ValidateFormFields(tableWithFixed(&approval.TableFixedRows{
			ItemKey: "item",
			Single: &approval.FixedRowItems{
				Items: []approval.FieldOption{
					{Value: "dup", Label: "项1"},
					{Value: "dup", Label: "项2"},
				},
			},
		})), errFixedRowsDuplicateItem, "duplicate static item values must be rejected")

		assert.ErrorIs(t, svc.ValidateFormFields(tableWithFixed(&approval.TableFixedRows{
			ItemKey: "item",
			Grouped: &approval.FixedRowGrouping{
				Key: "group",
				Groups: []approval.FixedRowGroup{{
					Value: "g1",
					Label: "G1",
					Items: []approval.FieldOption{
						{Value: "dup", Label: "项1"},
						{Value: "dup", Label: "项2"},
					},
				}},
			},
		})), errFixedRowsDuplicateItem, "duplicate static item values within one group must be rejected")
	})

	t.Run("RejectsIncompleteDynamicSource", func(t *testing.T) {
		assert.ErrorIs(t, svc.ValidateFormFields(tableWithFixed(&approval.TableFixedRows{
			ItemKey: "item",
			Single: &approval.FixedRowItems{
				Source: &approval.FieldOptionSource{Kind: approval.OptionSourceCodeSet, CodeSet: " "},
			},
		})), errCodeSetOptionSourceIncomplete, "blank codeSet must be rejected")

		assert.ErrorIs(t, svc.ValidateFormFields(tableWithFixed(&approval.TableFixedRows{
			ItemKey: "item",
			Single: &approval.FixedRowItems{
				Source: &approval.FieldOptionSource{Kind: approval.OptionSourceRemote},
			},
		})), errRemoteOptionRequestIncomplete, "remote source without request must be rejected")

		assert.ErrorIs(t, svc.ValidateFormFields(tableWithFixed(&approval.TableFixedRows{
			ItemKey: "item",
			Grouped: &approval.FixedRowGrouping{
				Key: "group",
				Groups: []approval.FixedRowGroup{{
					Value:  "g1",
					Label:  "G1",
					Source: &approval.FieldOptionSource{Kind: approval.OptionSourceRemote, Request: &formapi.Request{Resource: "hosp/check"}},
				}},
			},
		})), errRemoteOptionRequestIncomplete, "grouped remote source without action must be rejected")
	})
}
