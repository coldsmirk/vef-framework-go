package storage

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/coldsmirk/vef-framework-go/approval"
)

func TestTally(t *testing.T) {
	failures := newTally()

	for i := range maxFailureSamples + 2 {
		failures.recorder(fmt.Sprintf("NO-%d", i))("due", i)
	}

	failures.recorder("NO-X")("amount", "x")

	list := failures.list()
	assert.Len(t, list, 2, "Failures are grouped by key")
	assert.Equal(t, "amount", list[0].Key, "Keys are sorted")
	assert.Equal(t, []FailureSample{{InstanceNo: "NO-X", Value: "x"}}, list[0].Samples, "A sample names its instance")
	assert.Equal(t, maxFailureSamples+2, list[1].Count, "Every failure is counted")
	assert.Len(t, list[1].Samples, maxFailureSamples, "Samples are bounded")
}

func TestNeedsReprojection(t *testing.T) {
	version := func(migration *approval.FormMigration) *approval.FlowVersion {
		v := &approval.FlowVersion{FormMigration: migration}
		v.ID = "v2"

		return v
	}
	mirroring := func(id string) *approval.FormStorage {
		return &approval.FormStorage{VersionID: &id, LayoutRevision: currentLayout}
	}
	againstV1 := &approval.FormMigration{BaseVersionID: "v1"}
	builtEarlier := mirroring("v2")
	builtEarlier.LayoutRevision = layoutActiveFields

	cases := []struct {
		name    string
		storage *approval.FormStorage
		version *approval.FlowVersion
		plan    layoutPlan
		want    bool
	}{
		{"NoTablesYet", &approval.FormStorage{}, version(againstV1), layoutPlan{}, true},
		{"BuiltByEarlierRules", builtEarlier, version(againstV1), layoutPlan{}, true},
		{"AlreadyMirrored", mirroring("v2"), version(againstV1), layoutPlan{recreated: true}, false},
		{"NoRecordedMigration", mirroring("v1"), version(nil), layoutPlan{}, true},
		{"AddRetireOrDropOnly", mirroring("v1"), version(againstV1), layoutPlan{}, false},
		{"RecreatedColumn", mirroring("v1"), version(againstV1), layoutPlan{recreated: true}, true},
		{"WithRules", mirroring("v1"), version(&approval.FormMigration{BaseVersionID: "v1", Fields: []approval.FieldMigration{{Key: "a"}}}), layoutPlan{}, true},
		{"TablesMirrorAnotherVersion", mirroring("v0"), version(againstV1), layoutPlan{}, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, needsReprojection(tc.storage, tc.version, tc.plan), "Whether %s reprojects", tc.name)
		})
	}
}
