package service

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/coldsmirk/go-collections"

	"github.com/coldsmirk/vef-framework-go/approval"
	"github.com/coldsmirk/vef-framework-go/calendar"
	"github.com/coldsmirk/vef-framework-go/config"
	"github.com/coldsmirk/vef-framework-go/i18n"
	"github.com/coldsmirk/vef-framework-go/internal/approval/business"
	"github.com/coldsmirk/vef-framework-go/internal/approval/shared"
	"github.com/coldsmirk/vef-framework-go/internal/approval/strategy"
	"github.com/coldsmirk/vef-framework-go/mold"
	"github.com/coldsmirk/vef-framework-go/orm"
	"github.com/coldsmirk/vef-framework-go/result"
)

// Option configures the policy and dependencies a service uses. Direct callers
// receive the default form policy and can supply a calendar for windowed flows.
type Option func(*options)

type options struct {
	business         *business.Registry
	formDataMaxBytes int
	codeSets         mold.CodeSetLoader
	calendar         calendar.Calendar
	groupings        *strategy.CompositeGroupingResolver
}

// WithBusinessRegistry enables business task actions for registered kinds.
func WithBusinessRegistry(registry *business.Registry) Option {
	return func(o *options) { o.business = registry }
}

// WithFormDataMaxBytes sets the cap on the JSON-encoded form payload. Values
// at or below zero keep config.DefaultFormDataMaxBytes.
func WithFormDataMaxBytes(limit int) Option {
	return func(o *options) { o.formDataMaxBytes = limit }
}

// WithCodeSetLoader sets the host's data-dictionary loader, against which a
// submitted value of a code-set select field is checked. Nil (the default)
// accepts any value for such a field.
func WithCodeSetLoader(loader mold.CodeSetLoader) Option {
	return func(o *options) { o.codeSets = loader }
}

// WithGroupings sets the groupings an approver's groups are resolved by when
// they take over or join a seat of a node with a group quorum.
func WithGroupings(groupings *strategy.CompositeGroupingResolver) Option {
	return func(o *options) { o.groupings = groupings }
}

func resolveOptions(opts []Option) options {
	resolved := options{formDataMaxBytes: config.DefaultFormDataMaxBytes}
	for _, opt := range opts {
		opt(&resolved)
	}

	if resolved.formDataMaxBytes <= 0 {
		resolved.formDataMaxBytes = config.DefaultFormDataMaxBytes
	}

	return resolved
}

// ValidationService provides validation operations.
type ValidationService struct {
	initiators       *strategy.CompositeInitiatorResolver
	formDataMaxBytes int
	codeSets         mold.CodeSetLoader
	calendar         calendar.Calendar
}

// NewValidationService creates a new ValidationService.
func NewValidationService(initiators *strategy.CompositeInitiatorResolver, opts ...Option) *ValidationService {
	resolved := resolveOptions(opts)

	return &ValidationService{
		initiators:       initiators,
		formDataMaxBytes: resolved.formDataMaxBytes,
		codeSets:         resolved.codeSets,
		calendar:         resolved.calendar,
	}
}

// ValidateOpinion checks if an opinion is required but missing.
func (*ValidationService) ValidateOpinion(node *approval.FlowNode, opinion string) error {
	if node.IsOpinionRequired && strings.TrimSpace(opinion) == "" {
		return approval.ErrOpinionRequired
	}

	return nil
}

// ValidateFormData validates submitted form data against the version's parsed
// form fields (nil = a flow without a form), a code-set select's value against
// its dictionary included. permissions are the start node's, which decide what
// the applicant answers for: a field they may not write is neither required of
// them nor checked, since they could not correct it, and one marked required
// must be filled even where the form leaves it optional. Nil — a business
// flow, whose handler produced the data — holds every field to the form alone.
func (s *ValidationService) ValidateFormData(
	ctx context.Context,
	fields []approval.FormFieldDefinition,
	permissions map[string]approval.Permission,
	formData map[string]any,
) error {
	// Size guard runs first — applies even to flows without a form so
	// callers cannot bypass the cap by omitting the field list.
	if err := validateFormDataSize(formData, s.formDataMaxBytes); err != nil {
		return err
	}

	return s.validateFormValues(ctx, fields, permissions, formData)
}

func (s *ValidationService) validateFormValues(
	ctx context.Context,
	fields []approval.FormFieldDefinition,
	permissions map[string]approval.Permission,
	formData map[string]any,
) error {
	if len(fields) == 0 {
		return nil
	}

	if formData == nil {
		formData = map[string]any{}
	}

	fieldByKey := make(map[string]approval.FormFieldDefinition, len(fields))
	for _, field := range fields {
		fieldByKey[field.Key] = field
	}

	for key := range formData {
		if _, ok := fieldByKey[key]; !ok {
			return newFormValidationError(i18n.T(shared.ErrMessageFormFieldNotDefined, map[string]any{"field": key}))
		}
	}

	answered := make([]approval.FormFieldDefinition, 0, len(fields))

	for _, field := range fields {
		permission := cmp.Or(permissions[field.Key], approval.PermissionEditable)
		if !permission.IsWritable() {
			continue
		}

		value := formData[field.Key]
		if !isEmptyFormValue(value) {
			if err := validateFormField(field, value); err != nil {
				return err
			}
		}

		if (field.IsRequired || permission == approval.PermissionRequired) && !meetsRequirement(field, value) {
			return requirementError(field)
		}

		answered = append(answered, field)
	}

	return validateCodeSetValues(ctx, s.codeSets, answered, formData)
}

// ValidateRequiredPermissionFields ensures every field the node marks
// PermissionRequired holds a non-empty value (a checked one for a boolean) by
// the time the task is approved/handled — the decision-completing actions.
// Reject, transfer and rollback stay exempt: a rejection must never be blocked
// by an unfilled field, and transfer/rollback hand the obligation to the next
// actor.
//
// It checks the instance's merged form data, so a value filled by an earlier
// participant satisfies the requirement — the semantic is "filled by the time
// this node passes", not "resubmitted at this node". Permission keys with no
// matching schema field are ignored; deploy validation owns that pairing.
// Fields only one device presents are exempt, as at submission: an approver on
// the other device has no way to fill them.
func (*ValidationService) ValidateRequiredPermissionFields(fields []approval.FormFieldDefinition, permissions map[string]approval.Permission, formData map[string]any) error {
	if len(permissions) == 0 {
		return nil
	}

	for _, field := range fields {
		if permissions[field.Key] != approval.PermissionRequired {
			continue
		}

		if !meetsRequirement(field, formData[field.Key]) {
			return requirementError(field)
		}
	}

	return nil
}

// ValidateRollbackTarget validates the rollback target node based on the node's RollbackType.
func (*ValidationService) ValidateRollbackTarget(ctx context.Context, db orm.DB, instance *approval.Instance, currentNode *approval.FlowNode, targetNodeID string) error {
	if targetNodeID == currentNode.ID {
		return approval.ErrInvalidRollbackTarget
	}

	// RollbackNone denies by configuration; an out-of-enum value (deploy
	// normalization resolves omitted values, so this means corrupt data)
	// must also deny rather than silently behaving like "any".
	if currentNode.RollbackType == approval.RollbackNone || !currentNode.RollbackType.IsValid() {
		return approval.ErrRollbackNotAllowed
	}

	switch currentNode.RollbackType {
	case approval.RollbackPrevious:
		count, err := db.NewSelect().
			Model((*approval.FlowEdge)(nil)).
			Where(func(cb orm.ConditionBuilder) {
				cb.Equals("source_node_id", targetNodeID).
					Equals("target_node_id", currentNode.ID).
					Equals("flow_version_id", instance.FlowVersionID)
			}).
			Count(ctx)
		if err != nil {
			return fmt.Errorf("find previous node: %w", err)
		}

		if count == 0 {
			return approval.ErrInvalidRollbackTarget
		}

	case approval.RollbackStart:
		var startNode approval.FlowNode

		if err := db.NewSelect().
			Model(&startNode).
			Select("id").
			Where(func(cb orm.ConditionBuilder) {
				cb.Equals("flow_version_id", instance.FlowVersionID).
					Equals("kind", string(approval.NodeStart))
			}).
			Scan(ctx); err != nil {
			if result.IsRecordNotFound(err) {
				return approval.ErrInvalidRollbackTarget
			}

			return fmt.Errorf("find start node: %w", err)
		}

		if startNode.ID != targetNodeID {
			return approval.ErrInvalidRollbackTarget
		}

	case approval.RollbackAny:
		// "Any" is bounded by the visit trail, not the whole graph: the
		// target must be a decision point (approval / handle) or the start
		// node, and one this instance actually traversed. "Any node in the
		// version" would let a task holder target the End node and
		// force-complete the instance as approved, or teleport onto a
		// branch that routing never chose.
		var targetNode approval.FlowNode

		if err := db.NewSelect().
			Model(&targetNode).
			Select("kind").
			Where(func(cb orm.ConditionBuilder) {
				cb.Equals("id", targetNodeID).
					Equals("flow_version_id", instance.FlowVersionID)
			}).
			Scan(ctx); err != nil {
			if result.IsRecordNotFound(err) {
				return approval.ErrInvalidRollbackTarget
			}

			return fmt.Errorf("find rollback target node: %w", err)
		}

		switch targetNode.Kind {
		case approval.NodeApproval, approval.NodeHandle, approval.NodeStart:
		default:
			return approval.ErrInvalidRollbackTarget
		}

		if err := requireConcludedVisit(ctx, db, instance.ID, targetNodeID); err != nil {
			return err
		}

	case approval.RollbackSpecified:
		var targetNode approval.FlowNode

		if err := db.NewSelect().
			Model(&targetNode).
			Select("key").
			Where(func(cb orm.ConditionBuilder) {
				cb.Equals("id", targetNodeID).
					Equals("flow_version_id", instance.FlowVersionID)
			}).
			Scan(ctx); err != nil {
			if result.IsRecordNotFound(err) {
				return approval.ErrInvalidRollbackTarget
			}

			return fmt.Errorf("find rollback target: %w", err)
		}

		if !slices.Contains(currentNode.RollbackTargetKeys, targetNode.Key) {
			return approval.ErrInvalidRollbackTarget
		}

		// Deploy validation pins the keys to approval/handle nodes; at
		// runtime the target must additionally have been traversed — a key
		// on a branch that routing never chose is not a valid destination.
		if err := requireConcludedVisit(ctx, db, instance.ID, targetNodeID); err != nil {
			return err
		}
	}

	return nil
}

// requireConcludedVisit checks the instance has finished at least one
// traversal of the node — the visit trail is the source of truth for
// "rollback returns to somewhere the flow has actually been".
func requireConcludedVisit(ctx context.Context, db orm.DB, instanceID, nodeID string) error {
	visited, err := db.NewSelect().
		Model((*approval.NodeVisit)(nil)).
		Where(func(cb orm.ConditionBuilder) {
			cb.Equals("instance_id", instanceID).
				Equals("node_id", nodeID).
				In("status", []approval.NodeVisitStatus{
					approval.NodeVisitPassed,
					approval.NodeVisitRejected,
					approval.NodeVisitReturned,
				})
		}).
		Exists(ctx)
	if err != nil {
		return fmt.Errorf("check rollback target visits: %w", err)
	}

	if !visited {
		return approval.ErrInvalidRollbackTarget
	}

	return nil
}

func validateFormField(field approval.FormFieldDefinition, value any) error {
	switch field.Kind {
	case approval.FieldInput, approval.FieldTextarea:
		text, ok := value.(string)
		if !ok {
			return newFormValidationError(i18n.T(shared.ErrMessageFormFieldMustBeString, map[string]any{"field": fieldLabel(field)}))
		}

		return validateStringRule(field, text)

	case approval.FieldDate:
		return validateDateField(field, value)

	case approval.FieldDatetime:
		return validateDatetimeField(field, value)

	case approval.FieldDateRange:
		return validateDateRangeField(field, value)

	case approval.FieldUpload:
		return validateUploadField(field, value)

	case approval.FieldTable:
		return validateTableField(field, value)

	case approval.FieldNumber:
		number, ok := shared.ToFloat64(value)
		if !ok {
			return newFormValidationError(i18n.T(shared.ErrMessageFormFieldMustBeNumber, map[string]any{"field": fieldLabel(field)}))
		}

		return validateNumberRule(field, number)

	case approval.FieldSelect:
		return validateSelectField(field, value)

	case approval.FieldBoolean:
		if _, ok := value.(bool); !ok {
			return newFormValidationError(i18n.T(shared.ErrMessageFormFieldMustBeBoolean, map[string]any{"field": fieldLabel(field)}))
		}

		return nil

	default:
		return nil
	}
}

// validateTableField checks a detail-table value: a list of row objects,
// each row validated column by column with the same rules scalar fields
// use. For a dynamic table (FixedRows == nil), Validation.MinLength / MaxLength
// bound the row count. For a fixed-row table (FixedRows != nil):
//   - Single mode validates each row's item cell under FixedRows.ItemKey
//     (exact count/order/value/label for static items; valid shape and unique
//     values for codeSet/remote).
//   - Grouped mode validates each row's group cell under FixedRows.Grouped.Key
//     against the declared groups (contiguous segments in declared order, each
//     group at most once; static groups must appear with exact item match;
//     codeSet/remote groups may be absent; item values unique within each group).
//
// CodeSet dictionary membership is checked afterward in validateCodeSetValues.
// "Required = at least one row" is enforced by the caller's shared empty-value
// check.
func validateTableField(field approval.FormFieldDefinition, value any) error {
	rows, ok := value.([]any)
	if !ok {
		return newFormValidationError(i18n.T(shared.ErrMessageFormFieldMustBeRowList, map[string]any{"field": fieldLabel(field)}))
	}

	allowedKeys := allowedTableRowKeys(field)

	// Deploy validation guarantees a fixed-row table sets exactly one of
	// Single and Grouped.
	switch {
	case field.FixedRows == nil:
		return validateDynamicTableRows(field, rows, allowedKeys)
	case field.FixedRows.Grouped != nil:
		return validateGroupedFixedTableRows(field, rows, allowedKeys)
	default:
		return validateSingleFixedTableRows(field, rows, allowedKeys)
	}
}

func validateDynamicTableRows(field approval.FormFieldDefinition, rows []any, allowedKeys collections.Set[string]) error {
	if field.Validation != nil {
		if field.Validation.MinLength != nil && len(rows) < *field.Validation.MinLength {
			return newFormValidationError(i18n.T(shared.ErrMessageFormFieldMinRows, map[string]any{
				"field": fieldLabel(field), "min": *field.Validation.MinLength,
			}))
		}

		if field.Validation.MaxLength != nil && len(rows) > *field.Validation.MaxLength {
			return newFormValidationError(i18n.T(shared.ErrMessageFormFieldMaxRows, map[string]any{
				"field": fieldLabel(field), "max": *field.Validation.MaxLength,
			}))
		}
	}

	return validateTableRows(field, rows, allowedKeys)
}

func validateTableRows(field approval.FormFieldDefinition, rows []any, allowedKeys collections.Set[string]) error {
	for i, raw := range rows {
		row, ok := raw.(map[string]any)
		if !ok {
			return newFormValidationError(i18n.T(shared.ErrMessageFormFieldMustBeRowObject, map[string]any{
				"field": fieldLabel(field), "row": i + 1,
			}))
		}

		if err := validateTableRow(field, row, i+1, allowedKeys); err != nil {
			return err
		}
	}

	return nil
}

func validateSingleFixedTableRows(field approval.FormFieldDefinition, rows []any, allowedKeys collections.Set[string]) error {
	single := *field.FixedRows.Single
	if len(single.Items) > 0 && len(rows) != len(single.Items) {
		return newFormValidationError(i18n.T(shared.ErrMessageFormFieldFixedRowsMismatch, map[string]any{"field": fieldLabel(field)}))
	}

	var seenItemValues collections.Set[string]
	if len(single.Items) == 0 {
		seenItemValues = collections.NewHashSetWithCapacity[string](len(rows))
	}

	for i, raw := range rows {
		rowNumber := i + 1

		row, ok := raw.(map[string]any)
		if !ok {
			return newFormValidationError(i18n.T(shared.ErrMessageFormFieldMustBeRowObject, map[string]any{
				"field": fieldLabel(field), "row": rowNumber,
			}))
		}

		if err := validateFixedRowItemCell(field, single, row, rowNumber, i, seenItemValues); err != nil {
			return err
		}

		if err := validateTableRow(field, row, rowNumber, allowedKeys); err != nil {
			return err
		}
	}

	return nil
}

func validateGroupedFixedTableRows(field approval.FormFieldDefinition, rows []any, allowedKeys collections.Set[string]) error {
	grouping := field.FixedRows.Grouped

	groupIndexByValue := make(map[string]int, len(grouping.Groups))
	for i, group := range grouping.Groups {
		groupIndexByValue[group.Value] = i
	}

	lastGroupIdx := -1
	groupRowCount := 0

	var seenItemValues collections.Set[string]

	for i, raw := range rows {
		rowNumber := i + 1

		row, ok := raw.(map[string]any)
		if !ok {
			return newFormValidationError(i18n.T(shared.ErrMessageFormFieldMustBeRowObject, map[string]any{
				"field": fieldLabel(field), "row": rowNumber,
			}))
		}

		groupValue, groupLabel, ok := extractFixedRowGroup(row, grouping.Key)
		if !ok {
			return newFormValidationError(i18n.T(shared.ErrMessageFormFieldTableCell, map[string]any{
				"field": fieldLabel(field), "row": rowNumber,
				"message": i18n.T(shared.ErrMessageFormFieldInvalidRowGroup),
			}))
		}

		groupIdx, exists := groupIndexByValue[groupValue]
		if !exists || groupLabel != grouping.Groups[groupIdx].Label {
			return newFormValidationError(i18n.T(shared.ErrMessageFormFieldTableCell, map[string]any{
				"field": fieldLabel(field), "row": rowNumber,
				"message": i18n.T(shared.ErrMessageFormFieldFixedRowGroupMismatch),
			}))
		}

		if groupIdx < lastGroupIdx {
			return newFormValidationError(i18n.T(shared.ErrMessageFormFieldTableCell, map[string]any{
				"field": fieldLabel(field), "row": rowNumber,
				"message": i18n.T(shared.ErrMessageFormFieldFixedRowGroupOrder),
			}))
		}

		if groupIdx > lastGroupIdx {
			if err := finishFixedRowGroup(field, grouping.Groups, lastGroupIdx, groupRowCount); err != nil {
				return err
			}

			if err := ensureNoSkippedStaticGroups(field, grouping.Groups, lastGroupIdx+1, groupIdx); err != nil {
				return err
			}

			lastGroupIdx = groupIdx
			groupRowCount = 0

			if len(grouping.Groups[groupIdx].Items) == 0 {
				seenItemValues = collections.NewHashSet[string]()
			} else {
				seenItemValues = nil
			}
		}

		if err := validateFixedRowItemCell(field, grouping.Groups[groupIdx].FixedRowItems, row, rowNumber, groupRowCount, seenItemValues); err != nil {
			return err
		}

		groupRowCount++

		if err := validateTableRow(field, row, rowNumber, allowedKeys); err != nil {
			return err
		}
	}

	if err := finishFixedRowGroup(field, grouping.Groups, lastGroupIdx, groupRowCount); err != nil {
		return err
	}

	return ensureNoSkippedStaticGroups(field, grouping.Groups, lastGroupIdx+1, len(grouping.Groups))
}

func finishFixedRowGroup(field approval.FormFieldDefinition, groups []approval.FixedRowGroup, groupIdx, rowCount int) error {
	if groupIdx < 0 {
		return nil
	}

	if len(groups[groupIdx].Items) > 0 && rowCount != len(groups[groupIdx].Items) {
		return newFormValidationError(i18n.T(shared.ErrMessageFormFieldFixedRowsMismatch, map[string]any{"field": fieldLabel(field)}))
	}

	return nil
}

func ensureNoSkippedStaticGroups(field approval.FormFieldDefinition, groups []approval.FixedRowGroup, from, to int) error {
	for i := from; i < to; i++ {
		if len(groups[i].Items) > 0 {
			return newFormValidationError(i18n.T(shared.ErrMessageFormFieldFixedRowsMismatch, map[string]any{"field": fieldLabel(field)}))
		}
	}

	return nil
}

func validateFixedRowItemCell(
	field approval.FormFieldDefinition,
	items approval.FixedRowItems,
	row map[string]any,
	rowNumber, itemIndex int,
	seenValues collections.Set[string],
) error {
	fixed := field.FixedRows
	itemName := fixedRowsItemTitle(fixed)

	itemValue, itemLabel, ok := extractFixedRowItem(row, fixed.ItemKey)
	if !ok {
		return newFormValidationError(i18n.T(shared.ErrMessageFormFieldTableCell, map[string]any{
			"field": fieldLabel(field), "row": rowNumber,
			"message": i18n.T(shared.ErrMessageFormFieldInvalidRowItem, map[string]any{"field": itemName}),
		}))
	}

	if len(items.Items) > 0 {
		if itemIndex >= len(items.Items) {
			return newFormValidationError(i18n.T(shared.ErrMessageFormFieldFixedRowsMismatch, map[string]any{"field": fieldLabel(field)}))
		}

		expected := items.Items[itemIndex]
		expectedValue, expectedOk := shared.FormatFixedRowItemValue(expected.Value)

		if !expectedOk || itemValue != expectedValue || itemLabel != expected.Label {
			return newFormValidationError(i18n.T(shared.ErrMessageFormFieldTableCell, map[string]any{
				"field": fieldLabel(field), "row": rowNumber,
				"message": i18n.T(shared.ErrMessageFormFieldFixedRowItemMismatch, map[string]any{"field": itemName}),
			}))
		}

		return nil
	}

	if !seenValues.Add(itemValue) {
		return newFormValidationError(i18n.T(shared.ErrMessageFormFieldTableCell, map[string]any{
			"field": fieldLabel(field), "row": rowNumber,
			"message": i18n.T(shared.ErrMessageFormFieldDuplicateRowItem, map[string]any{"field": itemName}),
		}))
	}

	return nil
}

func fixedRowsItemTitle(fixed *approval.TableFixedRows) string {
	if strings.TrimSpace(fixed.ItemTitle) != "" {
		return fixed.ItemTitle
	}

	return fixed.ItemKey
}

func extractFixedRowRawCell(row map[string]any, key string) (rawVal any, label string, ok bool) {
	rawCell, exists := row[key]
	if !exists {
		return nil, "", false
	}

	cellMap, isMap := rawCell.(map[string]any)
	if !isMap {
		return nil, "", false
	}

	rawVal, hasVal := cellMap["value"]
	rawLabel, hasLabel := cellMap["label"]

	if !hasVal || !hasLabel {
		return nil, "", false
	}

	labelStr, labelOk := rawLabel.(string)
	if !labelOk {
		return nil, "", false
	}

	return rawVal, labelStr, true
}

func extractFixedRowItem(row map[string]any, itemKey string) (value, label string, ok bool) {
	rawVal, label, ok := extractFixedRowRawCell(row, itemKey)
	if !ok {
		return "", "", false
	}

	formattedVal, valOk := shared.FormatFixedRowItemValue(rawVal)
	if !valOk {
		return "", "", false
	}

	return formattedVal, label, true
}

func extractFixedRowGroup(row map[string]any, groupKey string) (value, label string, ok bool) {
	rawVal, label, ok := extractFixedRowRawCell(row, groupKey)
	if !ok {
		return "", "", false
	}

	valueStr, valOk := rawVal.(string)
	if !valOk || strings.TrimSpace(valueStr) == "" {
		return "", "", false
	}

	return valueStr, label, true
}

func allowedTableRowKeys(field approval.FormFieldDefinition) collections.Set[string] {
	extra := 0
	if field.FixedRows != nil {
		extra = 1
		if field.FixedRows.Grouped != nil {
			extra = 2
		}
	}

	allowedKeys := collections.NewHashSetWithCapacity[string](len(field.Columns) + extra)
	for _, column := range field.Columns {
		allowedKeys.Add(column.Key)
	}

	if field.FixedRows != nil {
		allowedKeys.Add(field.FixedRows.ItemKey)

		if field.FixedRows.Grouped != nil {
			allowedKeys.Add(field.FixedRows.Grouped.Key)
		}
	}

	return allowedKeys
}

// validateTableRow applies each column definition to one row, mirroring the
// top-level required/empty handling before delegating to the scalar checks.
// Rows are closed like the top-level form: a key with no matching column (or
// FixedRows.ItemKey / FixedRows.Grouped.Key for fixed-row tables) is rejected
// instead of silently accumulating in the stored form data.
func validateTableRow(field approval.FormFieldDefinition, row map[string]any, rowNumber int, allowedKeys collections.Set[string]) error {
	for key := range row {
		if !allowedKeys.Contains(key) {
			return newFormValidationError(i18n.T(shared.ErrMessageFormFieldTableCell, map[string]any{
				"field": fieldLabel(field), "row": rowNumber,
				"message": i18n.T(shared.ErrMessageFormFieldNotDefined, map[string]any{"field": key}),
			}))
		}
	}

	for _, column := range field.Columns {
		cell := row[column.Key]
		if !isEmptyFormValue(cell) {
			if err := validateFormField(column, cell); err != nil {
				return newFormValidationError(i18n.T(shared.ErrMessageFormFieldTableCell, map[string]any{
					"field": fieldLabel(field), "row": rowNumber, "message": err.Error(),
				}))
			}
		}

		if column.IsRequired && !satisfiesRequirement(column, cell) {
			return newFormValidationError(i18n.T(shared.ErrMessageFormFieldTableCell, map[string]any{
				"field": fieldLabel(field), "row": rowNumber, "message": requirementError(column).Error(),
			}))
		}
	}

	return nil
}

func validateStringRule(field approval.FormFieldDefinition, value string) error {
	if field.Validation == nil {
		return nil
	}

	// Length limits count characters, not bytes — the designer and form UI
	// both express limits in characters, and multi-byte text (e.g. CJK) must
	// validate identically on both sides.
	length := utf8.RuneCountInString(value)

	if field.Validation.MinLength != nil && length < *field.Validation.MinLength {
		return newFormValidationError(i18n.T(shared.ErrMessageFormFieldMinLength, map[string]any{
			"field": fieldLabel(field),
			"min":   *field.Validation.MinLength,
		}))
	}

	if field.Validation.MaxLength != nil && length > *field.Validation.MaxLength {
		return newFormValidationError(i18n.T(shared.ErrMessageFormFieldMaxLength, map[string]any{
			"field": fieldLabel(field),
			"max":   *field.Validation.MaxLength,
		}))
	}

	if field.Validation.Pattern != "" {
		matched, err := regexp.MatchString(field.Validation.Pattern, value)
		if err != nil {
			return newFormValidationError(i18n.T(shared.ErrMessageFormFieldInvalidValidation, map[string]any{"field": fieldLabel(field)}))
		}

		if !matched {
			return newFormValidationError(validationMessage(field, i18n.T(shared.ErrMessageFormFieldPatternMismatch, map[string]any{"field": fieldLabel(field)})))
		}
	}

	return nil
}

func validateNumberRule(field approval.FormFieldDefinition, value float64) error {
	// An integer-typed column rejects a fractional value regardless of any
	// min/max rule, so this gate runs before the Validation nil-check. It mirrors
	// the BIGINT/INTEGER projection the storage layer generates for ColumnInteger.
	if field.ColumnType == approval.ColumnInteger && value != math.Trunc(value) {
		return newFormValidationError(i18n.T(shared.ErrMessageFormFieldMustBeInteger, map[string]any{"field": fieldLabel(field)}))
	}

	if field.Validation == nil {
		return nil
	}

	if field.Validation.Min != nil && value < *field.Validation.Min {
		return newFormValidationError(i18n.T(shared.ErrMessageFormFieldMinValue, map[string]any{
			"field": fieldLabel(field),
			"min":   *field.Validation.Min,
		}))
	}

	if field.Validation.Max != nil && value > *field.Validation.Max {
		return newFormValidationError(i18n.T(shared.ErrMessageFormFieldMaxValue, map[string]any{
			"field": fieldLabel(field),
			"max":   *field.Validation.Max,
		}))
	}

	return nil
}

func validateDateField(field approval.FormFieldDefinition, value any) error {
	text, ok := value.(string)
	if !ok {
		return newFormValidationError(i18n.T(shared.ErrMessageFormFieldMustBeString, map[string]any{"field": fieldLabel(field)}))
	}

	if !isValidDateString(text, field.Granularity) {
		return newFormValidationError(i18n.T(shared.ErrMessageFormFieldInvalidDate, map[string]any{
			"field":  fieldLabel(field),
			"format": field.Granularity.FormatLabel(),
		}))
	}

	return validateStringRule(field, text)
}

func validateDatetimeField(field approval.FormFieldDefinition, value any) error {
	text, ok := value.(string)
	if !ok {
		return newFormValidationError(i18n.T(shared.ErrMessageFormFieldMustBeString, map[string]any{"field": fieldLabel(field)}))
	}

	if !isValidDatetimeString(text) {
		return newFormValidationError(i18n.T(shared.ErrMessageFormFieldInvalidDatetime, map[string]any{
			"field": fieldLabel(field),
		}))
	}

	return validateStringRule(field, text)
}

func validateDateRangeField(field approval.FormFieldDefinition, value any) error {
	var start, end string

	switch items := value.(type) {
	case []string:
		if len(items) != 2 {
			return newFormValidationError(i18n.T(shared.ErrMessageFormFieldMustBeDateRange, map[string]any{"field": fieldLabel(field)}))
		}

		start, end = items[0], items[1]

	case []any:
		if len(items) != 2 {
			return newFormValidationError(i18n.T(shared.ErrMessageFormFieldMustBeDateRange, map[string]any{"field": fieldLabel(field)}))
		}

		s0, ok0 := items[0].(string)
		s1, ok1 := items[1].(string)

		if !ok0 || !ok1 {
			return newFormValidationError(i18n.T(shared.ErrMessageFormFieldInvalidDate, map[string]any{
				"field":  fieldLabel(field),
				"format": field.Granularity.FormatLabel(),
			}))
		}

		start, end = s0, s1

	default:
		return newFormValidationError(i18n.T(shared.ErrMessageFormFieldMustBeDateRange, map[string]any{"field": fieldLabel(field)}))
	}

	if !isValidDateString(start, field.Granularity) || !isValidDateString(end, field.Granularity) {
		return newFormValidationError(i18n.T(shared.ErrMessageFormFieldInvalidDate, map[string]any{
			"field":  fieldLabel(field),
			"format": field.Granularity.FormatLabel(),
		}))
	}

	// All four canonical granularity formats are fixed-width big-endian strings,
	// so lexicographical order is chronological order.
	if start > end {
		return newFormValidationError(i18n.T(shared.ErrMessageFormFieldInvalidDateRange, map[string]any{
			"field": fieldLabel(field),
		}))
	}

	return nil
}

func isValidDateString(value string, granularity approval.DateGranularity) bool {
	switch granularity.Effective() {
	case approval.DateGranularityYear:
		return len(value) == 4 && isASCIIDigits(value)

	case approval.DateGranularityQuarter:
		return len(value) == 7 &&
			isASCIIDigits(value[:4]) &&
			value[4] == '-' &&
			value[5] == 'Q' &&
			value[6] >= '1' && value[6] <= '4'

	case approval.DateGranularityMonth:
		if len(value) != 7 || !isASCIIDigits(value[:4]) || value[4] != '-' || !isASCIIDigits(value[5:7]) {
			return false
		}

		_, err := time.Parse("2006-01", value)

		return err == nil

	case approval.DateGranularityDay:
		if len(value) != 10 ||
			!isASCIIDigits(value[:4]) || value[4] != '-' ||
			!isASCIIDigits(value[5:7]) || value[7] != '-' ||
			!isASCIIDigits(value[8:10]) {
			return false
		}

		_, err := time.Parse(time.DateOnly, value)

		return err == nil

	default:
		return false
	}
}

func isValidDatetimeString(value string) bool {
	if len(value) != 19 ||
		!isASCIIDigits(value[:4]) || value[4] != '-' ||
		!isASCIIDigits(value[5:7]) || value[7] != '-' ||
		!isASCIIDigits(value[8:10]) || value[10] != ' ' ||
		!isASCIIDigits(value[11:13]) || value[13] != ':' ||
		!isASCIIDigits(value[14:16]) || value[16] != ':' ||
		!isASCIIDigits(value[17:19]) {
		return false
	}

	_, err := time.Parse(time.DateTime, value)

	return err == nil
}

func isASCIIDigits(s string) bool {
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}

	return len(s) > 0
}

func validateUploadField(field approval.FormFieldDefinition, value any) error {
	switch files := value.(type) {
	case string:
		if strings.TrimSpace(files) == "" {
			return newFormValidationError(i18n.T(shared.ErrMessageFormFieldEmpty, map[string]any{"field": fieldLabel(field)}))
		}

		return nil

	case []string:
		if len(files) == 0 {
			return newFormValidationError(i18n.T(shared.ErrMessageFormFieldEmpty, map[string]any{"field": fieldLabel(field)}))
		}

		return nil

	case []any:
		if len(files) == 0 {
			return newFormValidationError(i18n.T(shared.ErrMessageFormFieldEmpty, map[string]any{"field": fieldLabel(field)}))
		}

		for _, item := range files {
			text, ok := item.(string)
			if !ok || strings.TrimSpace(text) == "" {
				return newFormValidationError(i18n.T(shared.ErrMessageFormFieldInvalidFileItem, map[string]any{"field": fieldLabel(field)}))
			}
		}

		return nil

	default:
		return newFormValidationError(i18n.T(shared.ErrMessageFormFieldMustBeFile, map[string]any{"field": fieldLabel(field)}))
	}
}

func validateSelectField(field approval.FormFieldDefinition, value any) error {
	allowedValues := collections.NewHashSet[string]()
	for _, option := range field.Options {
		allowedValues.Add(fmt.Sprint(option.Value))
	}

	validateValue := func(item any) error {
		if allowedValues.IsEmpty() {
			return nil
		}

		if !allowedValues.Contains(fmt.Sprint(item)) {
			return newFormValidationError(i18n.T(shared.ErrMessageFormFieldInvalidValue, map[string]any{"field": fieldLabel(field)}))
		}

		return nil
	}

	switch items := value.(type) {
	case []any:
		for _, item := range items {
			if err := validateValue(item); err != nil {
				return err
			}
		}

		return nil

	case []string:
		for _, item := range items {
			if err := validateValue(item); err != nil {
				return err
			}
		}

		return nil

	default:
		return validateValue(value)
	}
}

func newFormValidationError(message string) error {
	return result.Err(message, result.WithCode(approval.ErrCodeFormValidationFailed))
}

func fieldLabel(field approval.FormFieldDefinition) string {
	if strings.TrimSpace(field.Label) != "" {
		return field.Label
	}

	return field.Key
}

func validationMessage(field approval.FormFieldDefinition, fallback string) string {
	if field.Validation != nil && strings.TrimSpace(field.Validation.Message) != "" {
		return field.Validation.Message
	}

	return fallback
}

// meetsRequirement reports whether a required field's value may be accepted as
// it stands. A field only one device presents always may: the submission does
// not say which device it came from, and holding the other one to the field
// would refuse it for good. That device's form enforces the requirement.
func meetsRequirement(field approval.FormFieldDefinition, value any) bool {
	return field.Device != "" || satisfiesRequirement(field, value)
}

// satisfiesRequirement reports whether a required field's value meets the
// requirement. A boolean must be true: false is an answer rather than an empty
// value, so the only requirement worth stating on one is "checked" — the
// confirmation checkbox. Every other kind must hold a non-empty value.
func satisfiesRequirement(field approval.FormFieldDefinition, value any) bool {
	if field.Kind == approval.FieldBoolean {
		checked, _ := value.(bool)

		return checked
	}

	return !isEmptyFormValue(value)
}

// requirementError is the error a value failing satisfiesRequirement raises.
func requirementError(field approval.FormFieldDefinition) error {
	message := shared.ErrMessageFormFieldRequired
	if field.Kind == approval.FieldBoolean {
		message = shared.ErrMessageFormFieldMustBeChecked
	}

	return newFormValidationError(i18n.T(message, map[string]any{"field": fieldLabel(field)}))
}

func isEmptyFormValue(value any) bool {
	switch typed := value.(type) {
	case nil:
		return true
	case string:
		return strings.TrimSpace(typed) == ""
	case []string:
		return len(typed) == 0
	case []any:
		return len(typed) == 0
	default:
		return false
	}
}

// encodedFormDataSize returns the byte length of the JSON-encoded form data
// (0 for nil). It is the basis for both the absolute cap at start / resubmit
// and the growth check on task actions.
func encodedFormDataSize(formData map[string]any) (int, error) {
	if formData == nil {
		return 0, nil
	}

	raw, err := json.Marshal(formData)
	if err != nil {
		return 0, fmt.Errorf("encode form data for size check: %w", err)
	}

	return len(raw), nil
}

// validateFormDataSize enforces the resolved form-data cap on the JSON-encoded
// payload. It guards ValidateFormData (start / resubmit), where the applicant
// owns the whole payload, so the absolute cap applies. Task actions instead
// enforce the cap on the growth they introduce (see PrepareDecision) so a
// pre-existing oversize instance is not wedged.
func validateFormDataSize(formData map[string]any, maxBytes int) error {
	size, err := encodedFormDataSize(formData)
	if err != nil {
		return err
	}

	if size > maxBytes {
		return approval.ErrFormDataTooLarge
	}

	return nil
}

// validateEditableFormData validates the submitted editable subset against the
// version's parsed form fields. Only keys the node grants editable / required
// permission are considered — the same subset MergeFormData will persist — so a
// value the node does not expose for editing is never validated (or merged). A
// submitted editable key with no schema field is rejected like an unknown
// field; empty values are left to the required-permission check, since
// emptiness is a fill obligation, not a value error.
func validateEditableFormData(fields []approval.FormFieldDefinition, formData map[string]any, permissions map[string]approval.Permission) error {
	editable := FilterEditableFormData(formData, permissions)
	if len(editable) == 0 {
		return nil
	}

	fieldByKey := make(map[string]approval.FormFieldDefinition, len(fields))
	for _, field := range fields {
		fieldByKey[field.Key] = field
	}

	for key, value := range editable {
		field, ok := fieldByKey[key]
		if !ok {
			return newFormValidationError(i18n.T(shared.ErrMessageFormFieldNotDefined, map[string]any{"field": key}))
		}

		if isEmptyFormValue(value) {
			continue
		}

		if err := validateFormField(field, value); err != nil {
			return err
		}
	}

	return nil
}

// MergeFormData filters editable form data and merges it into the instance.
func MergeFormData(instance *approval.Instance, formData map[string]any, permissions map[string]approval.Permission) bool {
	if len(formData) == 0 {
		return false
	}

	editableData := FilterEditableFormData(formData, permissions)
	if len(editableData) == 0 {
		return false
	}

	if instance.FormData == nil {
		instance.FormData = make(map[string]any, len(editableData))
	}

	maps.Copy(instance.FormData, editableData)

	return true
}

// FilterEditableFormData filters form data to only include fields that are editable or required
// based on the node's field permissions configuration.
func FilterEditableFormData(formData map[string]any, permissions map[string]approval.Permission) map[string]any {
	if len(permissions) == 0 {
		return nil
	}

	filtered := make(map[string]any, len(formData))

	for k, v := range formData {
		if permissions[k].IsWritable() {
			filtered[k] = v
		}
	}

	return filtered
}

// CheckInitiationPermission reports whether the applicant may start the flow
// in tenantID, the tenant the instance would run in. It is InitiableFlowIDs
// for one flow, so a start and the available-flow list can never disagree.
func (s *ValidationService) CheckInitiationPermission(
	ctx context.Context,
	db orm.DB,
	flow *approval.Flow,
	tenantID string,
	applicant approval.UserInfo,
) (bool, error) {
	ids, err := s.InitiableFlowIDs(ctx, db, []approval.Flow{*flow}, tenantID, applicant)
	if err != nil {
		return false, err
	}

	return len(ids) > 0, nil
}

// InitiableFlowIDs returns, in the given order, the IDs of the flows the
// applicant may start in tenantID. A flow open to everyone
// (Flow.IsAllInitiationAllowed) admits anyone. Any other flow admits when one
// of its initiator rules does: rules are evaluated in stored order and the
// first match admits, and an empty rule set admits nobody, which is the
// fail-closed half of the invariant that makes "no rules" mean "open to
// everyone" only via IsAllInitiationAllowed (validateInitiatorRules enforces
// the other half at save time).
//
// Each rule is dispatched to the resolver registered for its kind, so a host
// initiator kind is checked here exactly like a built-in one, and every rule
// sees tenantID — for a shared flow the tenant it is started in, not the
// flow's own. The rules of all restricted flows load in one query, and a role
// membership is asked about once however many flows name the role.
func (s *ValidationService) InitiableFlowIDs(
	ctx context.Context,
	db orm.DB,
	flows []approval.Flow,
	tenantID string,
	applicant approval.UserInfo,
) ([]string, error) {
	restrictedIDs := make([]string, 0, len(flows))
	for _, flow := range flows {
		if !flow.IsAllInitiationAllowed {
			restrictedIDs = append(restrictedIDs, flow.ID)
		}
	}

	rulesByFlow := make(map[string][]approval.FlowInitiator, len(restrictedIDs))

	if len(restrictedIDs) > 0 {
		var initiators []approval.FlowInitiator

		if err := db.NewSelect().
			Model(&initiators).
			Select("flow_id", "kind", "ids").
			Where(func(cb orm.ConditionBuilder) {
				cb.In("flow_id", restrictedIDs)
			}).
			Scan(ctx); err != nil {
			return nil, fmt.Errorf("query flow initiators: %w", err)
		}

		for _, initiator := range initiators {
			rulesByFlow[initiator.FlowID] = append(rulesByFlow[initiator.FlowID], initiator)
		}
	}

	ctx = shared.WithRoleMembershipMemo(ctx)
	permitted := make([]string, 0, len(flows))

	for _, flow := range flows {
		if flow.IsAllInitiationAllowed {
			permitted = append(permitted, flow.ID)

			continue
		}

		rules := rulesByFlow[flow.ID]
		if len(rules) == 0 {
			continue
		}

		admitted, err := s.initiators.PermitsAny(ctx, rules, &approval.InitiatorResolveContext{
			FlowID:    flow.ID,
			TenantID:  tenantID,
			Applicant: applicant,
		})
		if err != nil {
			return nil, err
		}

		if admitted {
			permitted = append(permitted, flow.ID)
		}
	}

	return permitted, nil
}
