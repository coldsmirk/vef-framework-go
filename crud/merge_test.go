package crud

import (
	"encoding/json"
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
	LiteralKey string            `json:"literalKey"`
	Untagged   string
	CopiedSkip string `copier:"-"`
}

type unexportedEmbeddedParams struct {
	Region string `json:"region"`
	Hidden string `json:"hidden"`
}

type EmbeddedExtraParams struct {
	Tags []string `json:"tags"`
}

type MergeTestParams struct {
	api.P
	unexportedEmbeddedParams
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
	LiteralKey string            `json:"-,"` //nolint:staticcheck // intentionally tests encoding/json literal "-" field key
	Untagged   string
	CopiedSkip string `json:"copiedSkip" copier:"-"`
}

func runMerge(
	t *testing.T,
	oldModel MergeTestModel,
	rawParams api.Params,
	hook func(oldM, newM *MergeTestModel),
) MergeTestModel {
	t.Helper()

	var (
		params MergeTestParams
		model  MergeTestModel
	)

	require.NoError(t, rawParams.Decode(&params), "rawParams should decode into MergeTestParams")
	require.NoError(t, copier.Copy(&params, &model), "params should copy into MergeTestModel")

	merger := newUpdateMerger[MergeTestModel, MergeTestParams]()
	present := merger.prepareModel(rawParams, &model)
	beforeHook := model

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
		LiteralKey: "old-literal",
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
		"-":          "",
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
	assert.Nil(t, result.Tags, "Present null on inline slice should clear to nil")
	assert.Nil(t, result.RawSchema, "Present null on json.RawMessage should clear to nil")
	assert.Empty(t, result.Renamed, "Copier-renamed param field should overwrite target model field")
	assert.Empty(t, result.Region, "Unexported anonymous embedded param field should flatten and overwrite")
	assert.Empty(t, result.LiteralKey, `Tag json:"-," should match literal "-" key`)
	assert.Empty(t, result.Untagged, "Untagged field should match camelCase key")
	assert.Equal(t, "keep-hidden", result.Hidden, `Outer json:"-" should skip and shadow embedded Hidden field`)
	assert.Equal(t, "keep-copied-skip", result.CopiedSkip, `copier:"-" should skip field`)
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

	merger := newUpdateMerger[PtrModel, PtrParams]()
	oldModel := PtrModel{ID: "1"}
	model := PtrModel{ID: "1", EmbeddedPtr: &EmbeddedPtr{Label: "hello"}}
	present := merger.prepareModel(api.Params{"id": "1", "label": "hello"}, &model)
	beforeHook := model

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
		assert.Equal(t, map[string]any{"id": "1", "enabled": false}, items[0], "First map[string]any item should extract")
		assert.Equal(t, map[string]any{"id": "2"}, items[1], "Second api.Params item should extract")
		assert.Nil(t, items[2], "Short list should leave trailing entries nil")
	})

	t.Run("TypedSlicesAndEmpty", func(t *testing.T) {
		items := extractRawParamList(api.Params{"list": []map[string]any{{"id": "1"}}}, 1)
		assert.Equal(t, []map[string]any{{"id": "1"}}, items, "[]map[string]any should extract")

		paramItems := extractRawParamList(api.Params{"list": []api.Params{{"id": "2"}}}, 1)
		assert.Equal(t, []map[string]any{{"id": "2"}}, paramItems, "[]api.Params should extract")

		empty := extractRawParamList(nil, 2)
		assert.Equal(t, []map[string]any{nil, nil}, empty, "Nil rawParams should return nil entries")
	})
}
