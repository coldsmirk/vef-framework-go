package crud

import (
	"cmp"
	"encoding/json"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/coldsmirk/vef-framework-go/api"
	"github.com/coldsmirk/vef-framework-go/copier"
	"github.com/coldsmirk/vef-framework-go/orm"
)

type NestedConfig struct {
	Host string `json:"host"`
	Port int    `json:"port"`
}

type DeepHolder struct {
	Ptr   *NestedConfig     `json:"ptr"`
	Items []string          `json:"items"`
	Meta  map[string]string `json:"meta"`
}

type EmbeddedModelMeta struct {
	Region string
}

type MergeTestModel struct {
	orm.BaseModel `bun:"table:merge_test_model"`
	orm.FullAuditedModel
	EmbeddedModelMeta

	Name       string            `json:"name"`
	Count      int               `json:"count"`
	Enabled    bool              `json:"enabled"`
	Note       *string           `json:"note"`
	ValToPtr   *string           `json:"valToPtr"`
	Config     NestedConfig      `json:"config"`
	ConfigPtr  *NestedConfig     `json:"configPtr"`
	Labels     map[string]string `json:"labels"`
	Tags       []string          `json:"tags"`
	RawSchema  json.RawMessage   `json:"rawSchema"`
	Derived    string            `json:"derived"`
	Secret     string            `json:"secret"`
	Renamed    string            `json:"renamed"`
	Hidden     string            `json:"hidden"`
	Untagged   string
	CopiedSkip string `copier:"-"`
}

type EmbeddedRegionParams struct {
	Region string `json:"region"`
	Hidden string `json:"hidden"`
}

type EmbeddedExtraParams struct {
	Tags []string `json:"tags"`
}

type MergeTestParams struct {
	api.P
	EmbeddedRegionParams
	EmbeddedExtraParams

	ID         string            `json:"id"`
	Name       string            `json:"name,omitempty"`
	Count      int               `json:"count"`
	Enabled    bool              `json:"enabled"`
	Note       *string           `json:"note"`
	ValToPtr   string            `json:"valToPtr"`
	Config     NestedConfig      `json:"config"`
	ConfigPtr  *NestedConfig     `json:"configPtr"`
	Labels     map[string]string `json:"labels"`
	RawSchema  json.RawMessage   `json:"rawSchema"`
	Secret     string            `json:"secret"`
	Alias      string            `json:"alias" copier:"Renamed"`
	Hidden     string            `json:"-"`
	Untagged   string
	CopiedSkip string `json:"copiedSkip" copier:"-"`
}

func mustUpdateMerger[TModel, TParams any](t *testing.T) *updateMerger[TModel, TParams] {
	t.Helper()

	merger, err := newUpdateMerger[TModel, TParams]()
	require.NoError(t, err, "newUpdateMerger should succeed")

	return merger
}

func runMerge(
	t *testing.T,
	oldModel MergeTestModel,
	rawParams api.Params,
	hook func(oldM, newM *MergeTestModel),
) MergeTestModel {
	t.Helper()

	var (
		params     MergeTestParams
		model      MergeTestModel
		beforeHook MergeTestModel
	)

	require.NoError(t, rawParams.Decode(&params), "rawParams should decode into MergeTestParams")
	require.NoError(t, copier.Copy(&params, &model), "params should copy into MergeTestModel")

	merger := mustUpdateMerger[MergeTestModel, MergeTestParams](t)
	present, err := merger.prepareModel(rawParams, &model)
	require.NoError(t, err, "prepareModel should succeed")
	require.NoError(t, snapshotBeforeHook(&model, &beforeHook), "snapshotBeforeHook should succeed")

	if hook != nil {
		hook(&oldModel, &model)
	}

	merger.merge(&oldModel, &model, &beforeHook, present)

	return oldModel
}

func seedMergeModel() MergeTestModel {
	return MergeTestModel{
		ID:         "id-1",
		CreatedBy:  "creator-1",
		UpdatedBy:  "updater-1",
		Region:     "ap-east",
		Name:       "Original",
		Count:      42,
		Enabled:    true,
		Note:       new("initial note"),
		ValToPtr:   new("initial ptr"),
		Config:     NestedConfig{Host: "db.local", Port: 5432},
		ConfigPtr:  &NestedConfig{Host: "cache.local", Port: 6379},
		Labels:     map[string]string{"env": "prod", "team": "core"},
		Tags:       []string{"alpha", "beta"},
		RawSchema:  json.RawMessage(`{"type":"object","title":"old"}`),
		Derived:    "original-derived",
		Secret:     "hashed-old-secret",
		Renamed:    "old-renamed",
		Hidden:     "keep-hidden",
		Untagged:   "old-untagged",
		CopiedSkip: "keep-copied-skip",
	}
}

func TestUpdateMergerZeroAndNullOverwrite(t *testing.T) {
	result := runMerge(t, seedMergeModel(), api.Params{
		"id":         "id-1",
		"name":       "",
		"count":      0,
		"enabled":    false,
		"note":       nil,
		"valToPtr":   nil,
		"config":     nil,
		"configPtr":  nil,
		"labels":     nil,
		"tags":       nil,
		"rawSchema":  nil,
		"alias":      "",
		"region":     "",
		"untagged":   "",
		"hidden":     "should-be-ignored",
		"copiedSkip": "should-be-ignored",
	}, nil)

	assert.Equal(t, "id-1", result.ID, "ID should remain set")
	assert.Equal(t, "creator-1", result.CreatedBy, "Embedded audit columns must not be clobbered")
	assert.Equal(t, "updater-1", result.UpdatedBy, "Embedded audit columns must not be clobbered")
	assert.Empty(t, result.Name, "Present empty string should overwrite")
	assert.Zero(t, result.Count, "Present zero int should overwrite")
	assert.False(t, result.Enabled, "Present false bool should overwrite")
	assert.Nil(t, result.Note, "Present null on pointer param/model should clear to nil")
	assert.Nil(t, result.ValToPtr, "Present null on value param targeting pointer model should clear to nil")
	assert.Equal(t, NestedConfig{}, result.Config, "Present null on value struct should clear to zero struct")
	assert.Nil(t, result.ConfigPtr, "Present null on pointer struct should clear to nil")
	assert.Nil(t, result.Labels, "Present null on map should clear to nil")
	assert.Nil(t, result.Tags, "Present null on embedded slice should clear to nil")
	assert.Nil(t, result.RawSchema, "Present null on json.RawMessage should clear to nil")
	assert.Empty(t, result.Renamed, "Copier-renamed param field should overwrite target model field")
	assert.Empty(t, result.Region, "Exported anonymous embedded param field should flatten and overwrite")
	assert.Empty(t, result.Untagged, "Untagged field should match camelCase key")
	assert.Equal(t, "keep-hidden", result.Hidden, `Outer json:"-" should shadow embedded Hidden and ignore "hidden" key`)
	assert.Equal(t, "keep-copied-skip", result.CopiedSkip, `Destination copier:"-" should skip field`)
}

func TestUpdateMergerOmittedPreservesExisting(t *testing.T) {
	initial := seedMergeModel()

	var seenValToPtr *string

	result := runMerge(t, initial, api.Params{
		"id":   "id-1",
		"name": "Updated Only",
	}, func(_, newM *MergeTestModel) {
		seenValToPtr = newM.ValToPtr
	})

	assert.Nil(t, seenValToPtr, "Omitted value-to-pointer field must be nil before PreUpdate hook")
	assert.Equal(t, "Updated Only", result.Name, "Present field should update")
	assert.Equal(t, 42, result.Count, "Omitted int should be preserved")
	assert.True(t, result.Enabled, "Omitted bool should be preserved")
	require.NotNil(t, result.Note, "Omitted pointer should be preserved")
	assert.Equal(t, "initial note", *result.Note, "Omitted pointer value should be preserved")
	require.NotNil(t, result.ValToPtr, "Omitted value-to-pointer field should be preserved")
	assert.Equal(t, "initial ptr", *result.ValToPtr, "Omitted value-to-pointer value should be preserved")
	assert.Equal(t, NestedConfig{Host: "db.local", Port: 5432}, result.Config, "Omitted struct should be preserved")
	assert.Equal(t, &NestedConfig{Host: "cache.local", Port: 6379}, result.ConfigPtr, "Omitted pointer struct should be preserved")
	assert.Equal(t, map[string]string{"env": "prod", "team": "core"}, result.Labels, "Omitted map should be preserved")
	assert.Equal(t, []string{"alpha", "beta"}, result.Tags, "Omitted slice should be preserved")
	assert.JSONEq(t, `{"type":"object","title":"old"}`, string(result.RawSchema), "Omitted json.RawMessage should be preserved")
	assert.Equal(t, "original-derived", result.Derived, "Untouched non-param field should be preserved")
	assert.Equal(t, "hashed-old-secret", result.Secret, "Omitted secret should be preserved")
	assert.Equal(t, "ap-east", result.Region, "Omitted embedded field should be preserved")
	assert.Equal(t, "creator-1", result.CreatedBy, "Audit CreatedBy should be preserved")
}

func TestUpdateMergerWholesaleNestedReplacement(t *testing.T) {
	result := runMerge(t, seedMergeModel(), api.Params{
		"id":        "id-1",
		"config":    map[string]any{"host": "db2.local"},
		"configPtr": map[string]any{"host": "cache2.local"},
		"labels":    map[string]any{"env": "staging"},
		"tags":      []any{"gamma"},
		"rawSchema": map[string]any{"type": "string"},
	}, nil)

	assert.Equal(t, NestedConfig{Host: "db2.local", Port: 0}, result.Config, "Nested value struct must replace wholesale without retaining old Port")
	assert.Equal(t, &NestedConfig{Host: "cache2.local", Port: 0}, result.ConfigPtr, "Nested pointer struct must replace wholesale without retaining old Port")
	assert.Equal(t, map[string]string{"env": "staging"}, result.Labels, "Map must replace wholesale without retaining dropped keys")
	assert.Equal(t, []string{"gamma"}, result.Tags, "Slice must replace wholesale")
	assert.JSONEq(t, `{"type":"string"}`, string(result.RawSchema), "json.RawMessage must replace wholesale")
}

func TestUpdateMergerDecoderDrivenPresence(t *testing.T) {
	t.Run("UntaggedAndTaggedRemarkKeysFollowDecoder", func(t *testing.T) {
		type RemarkModel struct {
			ID           string
			Remark       string
			TaggedRemark string
		}

		type RemarkParams struct {
			api.P

			ID           string `json:"id"`
			Remark       string
			TaggedRemark string `json:"taggedRemark"`
		}

		apply := func(old RemarkModel, raw api.Params) RemarkModel {
			var (
				params     RemarkParams
				model      RemarkModel
				beforeHook RemarkModel
			)

			require.NoError(t, raw.Decode(&params), "raw params should decode")
			require.NoError(t, copier.Copy(&params, &model), "params should copy")

			merger := mustUpdateMerger[RemarkModel, RemarkParams](t)
			present, err := merger.prepareModel(raw, &model)
			require.NoError(t, err, "prepareModel should succeed")
			require.NoError(t, snapshotBeforeHook(&model, &beforeHook), "snapshotBeforeHook should succeed")
			merger.merge(&old, &model, &beforeHook, present)

			return old
		}

		initial := RemarkModel{ID: "1", Remark: "persisted-remark", TaggedRemark: "persisted-tagged"}

		// mapstructure checks exact Go field name before MatchName, so "Remark"
		// decodes into untagged Remark and writes "x" instead of clearing it.
		exactUntagged := apply(initial, api.Params{"id": "1", "Remark": "x"})
		assert.Equal(t, "x", exactUntagged.Remark, "Exact-name key decoded by mapx must apply its decoded value")
		assert.Equal(t, "persisted-tagged", exactUntagged.TaggedRemark, "Omitted field must be preserved")

		// camelCase key decodes into untagged Remark via MatchName.
		camelUntagged := apply(initial, api.Params{"id": "1", "remark": "y"})
		assert.Equal(t, "y", camelUntagged.Remark, "camelCase key decoded by mapx must update untagged Remark")

		// Keys dropped by mapx (wrong casing for tagged or untagged fields) must
		// never be marked present and must never overwrite persisted values.
		dropped := apply(initial, api.Params{
			"id":           "1",
			"REMARK":       "dropped-untagged",
			"TaggedRemark": "dropped-tagged",
		})
		assert.Equal(t, "persisted-remark", dropped.Remark, "Key ignored by mapx must not clear untagged Remark")
		assert.Equal(t, "persisted-tagged", dropped.TaggedRemark, "Key ignored by mapx must not clear tagged field")
	})

	t.Run("AnonymousPointerEmbeddingTheDecoderSkipsNeverClears", func(t *testing.T) {
		type Base struct {
			Name string `json:"name"`
		}

		type Model struct {
			Name   string
			Remark string
		}

		// mapstructure squashes an anonymous pointer only when it is non-nil, so
		// from a zero value it never reads Base's fields and copier copies none.
		type Params struct {
			api.P
			*Base

			Remark string `json:"remark"`
		}

		for _, raw := range []api.Params{{"remark": "new"}, {"remark": "new", "name": "ignored"}} {
			var (
				params     Params
				model      Model
				beforeHook Model
			)

			require.NoError(t, raw.Decode(&params), "raw params should decode")
			require.NoError(t, copier.Copy(&params, &model), "params should copy")

			merger := mustUpdateMerger[Model, Params](t)
			present, err := merger.prepareModel(raw, &model)
			require.NoError(t, err, "prepareModel should succeed")
			require.NoError(t, snapshotBeforeHook(&model, &beforeHook), "snapshotBeforeHook should succeed")

			old := Model{Name: "persisted-name", Remark: "old"}
			merger.merge(&old, &model, &beforeHook, present)

			assert.Equal(t, "persisted-name", old.Name, "A field the decoder never reads must not be treated as an explicit null")
			assert.Equal(t, "new", old.Remark, "A decoded field must still be applied")
		}
	})

	t.Run("AnonymousEmbeddedStructWithJSONTagName", func(t *testing.T) {
		type EmbeddedMeta struct {
			Code  string `json:"code"`
			Label string `json:"label"`
		}

		type Model struct {
			EmbeddedMeta

			ID string
		}

		type Params struct {
			api.P
			EmbeddedMeta `json:"embedded"`

			ID string `json:"id"`
		}

		apply := func(old Model, raw api.Params) Model {
			var (
				params     Params
				model      Model
				beforeHook Model
			)

			require.NoError(t, raw.Decode(&params), "raw params should decode")
			require.NoError(t, copier.Copy(&params, &model), "params should copy")

			merger := mustUpdateMerger[Model, Params](t)
			present, err := merger.prepareModel(raw, &model)
			require.NoError(t, err, "prepareModel should succeed")
			require.NoError(t, snapshotBeforeHook(&model, &beforeHook), "snapshotBeforeHook should succeed")
			merger.merge(&old, &model, &beforeHook, present)

			return old
		}

		initial := Model{
			ID:    "1",
			Code:  "C1",
			Label: "L1",
		}

		// mapx sets Squash: true, so anonymous structs flatten even with a json tag name.
		flatUpdate := apply(initial, api.Params{"id": "1", "code": ""})
		assert.Empty(t, flatUpdate.Code, "Flattened key for embedded struct with json tag name must overwrite")
		assert.Equal(t, "L1", flatUpdate.Label, "Omitted sibling field on embedded struct must be preserved")

		// Nested key under the ignored json tag name is unused by mapx and must not clear fields.
		nestedIgnored := apply(initial, api.Params{
			"id":       "1",
			"embedded": map[string]any{"code": "C2", "label": "L2"},
		})
		assert.Equal(t, "C1", nestedIgnored.Code, "Nested key dropped by mapx must not overwrite flattened embedded field")
		assert.Equal(t, "L1", nestedIgnored.Label, "Nested key dropped by mapx must not overwrite flattened embedded field")
	})

	t.Run("InlineTaggedStructAndPointer", func(t *testing.T) {
		type InlinePayload struct {
			Code  string `json:"code"`
			Title string `json:"title"`
		}

		type InlinePtrPayload struct {
			Tag string `json:"tag"`
		}

		type Model struct {
			ID       string
			Extra    InlinePayload
			ExtraPtr *InlinePtrPayload
		}

		type Params struct {
			api.P

			ID       string            `json:"id"`
			Extra    InlinePayload     `json:",inline"`
			ExtraPtr *InlinePtrPayload `json:"extraPtr,inline"`
		}

		apply := func(old Model, raw api.Params, inspect func(m *Model)) Model {
			var (
				params     Params
				model      Model
				beforeHook Model
			)

			require.NoError(t, raw.Decode(&params), "raw params should decode")
			require.NoError(t, copier.Copy(&params, &model), "params should copy")

			merger := mustUpdateMerger[Model, Params](t)
			present, err := merger.prepareModel(raw, &model)
			require.NoError(t, err, "prepareModel should succeed")
			require.NoError(t, snapshotBeforeHook(&model, &beforeHook), "snapshotBeforeHook should succeed")

			if inspect != nil {
				inspect(&model)
			}

			merger.merge(&old, &model, &beforeHook, present)

			return old
		}

		initial := Model{
			ID:       "1",
			Extra:    InlinePayload{Code: "OLD-C", Title: "OLD-T"},
			ExtraPtr: &InlinePtrPayload{Tag: "old-tag"},
		}

		// Sending top-level inlined keys updates Extra; omitting ExtraPtr's keys preserves ExtraPtr
		// and resets mapstructure's eagerly allocated pointer to nil before the hook.
		var seenExtraPtr *InlinePtrPayload

		inlined := apply(initial, api.Params{"id": "1", "code": "NEW-C"}, func(m *Model) {
			seenExtraPtr = m.ExtraPtr
		})

		assert.Nil(t, seenExtraPtr, "Omitted inline pointer struct must be zeroed to nil before hook")
		assert.Equal(t, InlinePayload{Code: "NEW-C", Title: ""}, inlined.Extra, "Inlined field present in request must update Extra wholesale")
		require.NotNil(t, inlined.ExtraPtr, "Omitted inline pointer struct must preserve persisted value")
		assert.Equal(t, "old-tag", inlined.ExtraPtr.Tag, "Omitted inline pointer struct value must be preserved")

		// Sending nested key under the field name is unused by mapx and preserves persisted values.
		nestedIgnored := apply(initial, api.Params{
			"id":       "1",
			"Extra":    map[string]any{"code": "X"},
			"extraPtr": map[string]any{"tag": "x"},
		}, nil)
		assert.Equal(t, initial.Extra, nestedIgnored.Extra, "Nested key dropped by mapx must preserve inlined value struct")
		assert.Equal(t, initial.ExtraPtr, nestedIgnored.ExtraPtr, "Nested key dropped by mapx must preserve inlined pointer struct")

		// Sending inlined zero value clears pointer field's inner value.
		clearedPtr := apply(initial, api.Params{"id": "1", "tag": ""}, nil)
		require.NotNil(t, clearedPtr.ExtraPtr, "Inlined pointer field with present empty key should decode non-nil struct")
		assert.Empty(t, clearedPtr.ExtraPtr.Tag, "Present empty inlined key should clear field")
	})

	t.Run("UnexportedEmbeddedParamIgnoredByCopierDoesNotWipeModel", func(t *testing.T) {
		type unexportedEmbed struct {
			Region string `json:"region"`
		}

		type Model struct {
			ID     string
			Region string
		}

		type Params struct {
			api.P
			unexportedEmbed

			ID string `json:"id"`
		}

		var (
			params     Params
			model      Model
			beforeHook Model
		)

		raw := api.Params{"id": "1", "region": "us-west"}
		require.NoError(t, raw.Decode(&params), "raw params should decode")
		require.NoError(t, copier.Copy(&params, &model), "params should copy")

		merger := mustUpdateMerger[Model, Params](t)
		present, err := merger.prepareModel(raw, &model)
		require.NoError(t, err, "prepareModel should succeed")
		require.NoError(t, snapshotBeforeHook(&model, &beforeHook), "snapshotBeforeHook should succeed")

		old := Model{ID: "1", Region: "ap-east"}
		merger.merge(&old, &model, &beforeHook, present)

		assert.Equal(t, "ap-east", old.Region, "Field ignored by copier must not be marked present or wiped to empty")
	})
}

// TestParamMappingMatchesCopierCopy empirically probes copier.Copy one source
// field at a time and asserts that collectParamMappings produces the exact same
// (TParams field -> TModel field) correspondence, guarding against drift.
func TestParamMappingMatchesCopierCopy(t *testing.T) {
	type ExportedEmbed struct {
		EmbeddedSame    string `json:"embeddedSame"`
		EmbeddedRenamed string `json:"embeddedRenamed" copier:"TargetFromEmbedded"`
		Shadowed        string `json:"shadowedInner"`
	}

	type unexportedEmbed struct {
		UnexportedEmbedded string `json:"unexportedEmbedded"`
	}

	type ModelEmbed struct {
		EmbeddedSame string
	}

	type ParityModel struct {
		ModelEmbed

		Same               string
		TargetFromSrcTag   string
		TargetFromDestTag  string `copier:"SrcForDestTag"`
		TargetMutual       string `copier:"SharedAlias"`
		TargetFromEmbedded string
		Shadowed           string
		DestIgnored        string `copier:"-"`
		SrcOnlyIgnored     string
		UnexportedEmbedded string
		ModelOnly          string
	}

	type ParityParams struct {
		api.P
		ExportedEmbed
		unexportedEmbed

		Same           string `json:"same"`
		SrcRename      string `json:"srcRename" copier:"TargetFromSrcTag"`
		SrcForDestTag  string `json:"srcForDestTag"`
		SrcMutual      string `json:"srcMutual" copier:"SharedAlias"`
		Shadowed       string `json:"shadowedOuter"`
		DestIgnored    string `json:"destIgnored"`
		SrcOnlyIgnored string `json:"srcOnlyIgnored" copier:"-"`
		ParamOnly      string `json:"paramOnly"`
	}

	type pair struct {
		paramKey   string
		modelField string
	}

	// Empirical truth from copier.Copy: populate each top-level leaf field on
	// ParityParams individually and observe which ParityModel field(s) receive it.
	var actual []pair

	paramsType := reflect.TypeFor[ParityParams]()
	modelType := reflect.TypeFor[ParityModel]()
	modelFields, _ := collectModelFields(modelType)

	// Walk every reachable string leaf field on ParityParams (including embedded structs).
	type leaf struct {
		index []int
		key   string
	}

	var collectLeaves func(t reflect.Type, prefix []int) []leaf

	collectLeaves = func(t reflect.Type, prefix []int) []leaf {
		var out []leaf

		for field := range t.Fields() {
			idx := appendIndex(prefix, field.Index)
			if field.Anonymous && isSentinelType(field.Type) {
				continue
			}

			if field.Anonymous && field.Type.Kind() == reflect.Struct {
				out = append(out, collectLeaves(field.Type, idx)...)

				continue
			}

			if field.Type.Kind() == reflect.String && field.IsExported() {
				out = append(out, leaf{index: idx, key: mapstructureFieldName(field)})
			}
		}

		return out
	}

	for _, lf := range collectLeaves(paramsType, nil) {
		var (
			src ParityParams
			dst ParityModel
		)

		reflect.ValueOf(&src).Elem().FieldByIndex(lf.index).SetString("probe")
		require.NoError(t, copier.Copy(&src, &dst), "copier.Copy should succeed for %s", lf.key)

		dstVal := reflect.ValueOf(&dst).Elem()
		for _, mf := range modelFields {
			fv, ok := fieldValueRead(dstVal, mf.index)
			if ok && fv.String() == "probe" {
				actual = append(actual, pair{paramKey: lf.key, modelField: mf.name})
			}
		}
	}

	merger := mustUpdateMerger[ParityModel, ParityParams](t)

	var mapped []pair
	for _, pm := range merger.paramMappings {
		for _, k := range pm.keys {
			mapped = append(mapped, pair{paramKey: k, modelField: merger.modelFields[pm.modelFieldIndex].name})
		}
	}

	cmpPair := func(a, b pair) int {
		return cmp.Or(cmp.Compare(a.paramKey, b.paramKey), cmp.Compare(a.modelField, b.modelField))
	}

	slices.SortFunc(actual, cmpPair)
	slices.SortFunc(mapped, cmpPair)

	assert.Equal(t, actual, mapped, "collectParamMappings must match copier.Copy field-for-field")
}

func TestUpdateMergerHookMutations(t *testing.T) {
	t.Run("DerivedFieldAndKeepOldWhenBlank", func(t *testing.T) {
		result := runMerge(t, seedMergeModel(), api.Params{
			"id":     "id-1",
			"name":   "New Name",
			"secret": "",
		}, func(oldM, newM *MergeTestModel) {
			newM.Derived = "derived:" + newM.Name
			if newM.Secret == "" {
				newM.Secret = oldM.Secret
			}
		})

		assert.Equal(t, "New Name", result.Name, "Present name should update")
		assert.Equal(t, "derived:New Name", result.Derived, "Hook-computed field absent from TParams should merge")
		assert.Equal(t, "hashed-old-secret", result.Secret, "Hook restoring oldModel.Secret on blank input should preserve old secret")
	})

	t.Run("HookRewritesPresentField", func(t *testing.T) {
		result := runMerge(t, seedMergeModel(), api.Params{
			"id":     "id-1",
			"secret": "plain-new",
		}, func(_, newM *MergeTestModel) {
			newM.Secret = "hashed:" + newM.Secret
		})

		assert.Equal(t, "hashed:plain-new", result.Secret, "Hook-hashed value should overwrite old secret")
	})

	t.Run("HookClearsOmittedFieldViaOldModel", func(t *testing.T) {
		result := runMerge(t, seedMergeModel(), api.Params{
			"id": "id-1",
		}, func(oldM, _ *MergeTestModel) {
			oldM.Note = nil
		})

		assert.Nil(t, result.Note, "Clearing an omitted field on oldModel directly should persist")
	})

	t.Run("HookMutatesOmittedPointerField", func(t *testing.T) {
		result := runMerge(t, seedMergeModel(), api.Params{
			"id": "id-1",
		}, func(_, newM *MergeTestModel) {
			newM.Note = new("hook-note")
		})

		require.NotNil(t, result.Note, "Hook-assigned omitted pointer field should merge")
		assert.Equal(t, "hook-note", *result.Note, "Hook-assigned pointer value should overwrite")
	})

	t.Run("DeepCopySnapshotDetectsInPlacePointerSliceAndMapMutations", func(t *testing.T) {
		type HookModel struct {
			ID         string
			ConfigPtr  *NestedConfig
			Tags       []string
			Labels     map[string]string
			Deep       DeepHolder
			RawSchema  json.RawMessage
			Untouched  []string
			UntouchedM map[string]string
			NestedNil  [][]string
			MapNilVal  map[string][]string
		}

		type HookParams struct {
			api.P

			ID string `json:"id"`
		}

		merger := mustUpdateMerger[HookModel, HookParams](t)

		oldModel := HookModel{
			ID:         "id-1",
			ConfigPtr:  &NestedConfig{Host: "old-host", Port: 80},
			Tags:       []string{"old-a", "old-b"},
			Labels:     map[string]string{"env": "prod"},
			Deep:       DeepHolder{Ptr: &NestedConfig{Host: "deep-old", Port: 1}, Items: []string{"i0"}, Meta: map[string]string{"k": "v0"}},
			RawSchema:  json.RawMessage(`{"v":1}`),
			Untouched:  []string{"keep-slice"},
			UntouchedM: map[string]string{"keep": "map"},
			NestedNil:  [][]string{{"keep-nested"}},
			MapNilVal:  map[string][]string{"k": {"keep-map-slice"}},
		}

		// Simulate pre-populated non-nil containers on model (not present in request
		// params) alongside untouched nil containers to verify both in-place mutation
		// detection and zero false positives for nil slices/maps.
		model := HookModel{
			ID:        "id-1",
			ConfigPtr: &NestedConfig{Host: "seed-host", Port: 8080},
			Tags:      []string{"t0", "t1"},
			Labels:    map[string]string{"env": "dev"},
			Deep: DeepHolder{
				Ptr:   &NestedConfig{Host: "deep-seed", Port: 2},
				Items: []string{"x0"},
				Meta:  map[string]string{"k": "v1"},
			},
			RawSchema: json.RawMessage(`{"v":2}`),
			NestedNil: [][]string{nil},
			MapNilVal: map[string][]string{"k": nil},
		}

		present, err := merger.prepareModel(api.Params{"id": "id-1"}, &model)
		require.NoError(t, err, "prepareModel should succeed")

		var beforeHook HookModel
		require.NoError(t, snapshotBeforeHook(&model, &beforeHook), "snapshotBeforeHook should succeed")

		// Mutate pointer target, slice element, map entry, nested struct containers,
		// and json.RawMessage bytes strictly IN PLACE (no top-level reassignment).
		model.ConfigPtr.Host = "mutated-host"
		model.Tags[0] = "mutated-t0"
		model.Labels["env"] = "mutated-env"
		model.Deep.Ptr.Port = 9999
		model.Deep.Items[0] = "mutated-x0"
		model.Deep.Meta["added"] = "yes"
		model.RawSchema[5] = '9'

		merger.merge(&oldModel, &model, &beforeHook, present)

		require.NotNil(t, oldModel.ConfigPtr, "In-place pointer mutation must merge")
		assert.Equal(t, "mutated-host", oldModel.ConfigPtr.Host, "In-place pointer field mutation must be detected via deep copy")
		assert.Equal(t, []string{"mutated-t0", "t1"}, oldModel.Tags, "In-place slice element mutation must be detected via deep copy")
		assert.Equal(t, map[string]string{"env": "mutated-env"}, oldModel.Labels, "In-place map mutation must be detected via deep copy")
		require.NotNil(t, oldModel.Deep.Ptr, "In-place nested struct pointer mutation must merge")
		assert.Equal(t, 9999, oldModel.Deep.Ptr.Port, "In-place nested struct pointer mutation must be detected")
		assert.Equal(t, []string{"mutated-x0"}, oldModel.Deep.Items, "In-place nested slice mutation must be detected")
		assert.Equal(t, map[string]string{"k": "v1", "added": "yes"}, oldModel.Deep.Meta, "In-place nested map mutation must be detected")
		assert.Equal(t, json.RawMessage(`{"v":9}`), oldModel.RawSchema, "In-place json.RawMessage byte mutation must be detected")

		// Untouched nil containers must not trigger false diffs.
		assert.Equal(t, []string{"keep-slice"}, oldModel.Untouched, "Untouched nil slice must preserve persisted value")
		assert.Equal(t, map[string]string{"keep": "map"}, oldModel.UntouchedM, "Untouched nil map must preserve persisted value")
		assert.Equal(t, [][]string{{"keep-nested"}}, oldModel.NestedNil, "Untouched slice containing nil slice must preserve persisted value")
		assert.Equal(t, map[string][]string{"k": {"keep-map-slice"}}, oldModel.MapNilVal, "Untouched map containing nil slice must preserve persisted value")
	})
}

func TestUpdateMergerEmptyStringOnValueToPtr(t *testing.T) {
	result := runMerge(t, seedMergeModel(), api.Params{
		"id":       "id-1",
		"valToPtr": "",
	}, nil)

	require.NotNil(t, result.ValToPtr, "Explicit empty string (not null) should remain non-nil empty pointer")
	assert.Empty(t, *result.ValToPtr, "Explicit empty string value should overwrite")
}

func TestUpdateMergerEmbeddedPointerModel(t *testing.T) {
	type EmbeddedPtr struct {
		Label string
		Time  time.Time
	}

	type PtrModel struct {
		*EmbeddedPtr

		ID string
	}

	type PtrParams struct {
		api.P

		ID    string `json:"id"`
		Label string `json:"label"`
	}

	merger := mustUpdateMerger[PtrModel, PtrParams](t)
	oldModel := PtrModel{ID: "1"}
	model := PtrModel{ID: "1", EmbeddedPtr: &EmbeddedPtr{Label: "hello"}}
	present, err := merger.prepareModel(api.Params{"id": "1", "label": "hello"}, &model)
	require.NoError(t, err, "prepareModel should succeed")

	var beforeHook PtrModel
	require.NoError(t, snapshotBeforeHook(&model, &beforeHook), "snapshotBeforeHook should succeed")

	merger.merge(&oldModel, &model, &beforeHook, present)

	require.NotNil(t, oldModel.EmbeddedPtr, "Nil embedded struct pointer on oldModel should be allocated on write")
	assert.Equal(t, "hello", oldModel.Label, "Promoted field on embedded pointer should merge")
}

func TestExtractRawParamList(t *testing.T) {
	t.Run("AnySliceWithMixedMaps", func(t *testing.T) {
		raw := api.Params{
			"list": []any{
				map[string]any{"id": "1", "enabled": false},
				api.Params{"id": "2"},
			},
		}

		items := extractRawParamList(raw, 3)
		require.Len(t, items, 3, "Output length should match requested count")
		assert.Equal(t, api.Params{"id": "1", "enabled": false}, items[0], "First map[string]any item should extract")
		assert.Equal(t, api.Params{"id": "2"}, items[1], "Second api.Params item should extract")
		assert.Nil(t, items[2], "Short list should leave trailing entries nil")
	})

	t.Run("TypedSlicesAndEmpty", func(t *testing.T) {
		items := extractRawParamList(api.Params{"list": []map[string]any{{"id": "1"}}}, 1)
		assert.Equal(t, []api.Params{{"id": "1"}}, items, "[]map[string]any should extract")

		paramItems := extractRawParamList(api.Params{"list": []api.Params{{"id": "2"}}}, 1)
		assert.Equal(t, []api.Params{{"id": "2"}}, paramItems, "[]api.Params should extract")

		empty := extractRawParamList(nil, 2)
		assert.Equal(t, []api.Params{nil, nil}, empty, "Nil rawParams should return nil entries")
	})
}
