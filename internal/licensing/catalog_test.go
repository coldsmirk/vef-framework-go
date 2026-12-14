package licensing

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestCatalog(t *testing.T) {
	cat := newCatalog(testCatalog())

	t.Run("Lineage", func(t *testing.T) {
		assert.Equal(t, []string{"sch", "medical_affairs"}, cat.lineage("sch"), "A module's lineage should run up to its sub-application")
		assert.Equal(t, []string{"sch.roster", "sch", "medical_affairs"}, cat.lineage("sch.roster"), "A function point's lineage should include every ancestor")
		assert.Equal(t, []string{"scp"}, cat.lineage("scp"), "A root item's lineage is itself")
	})

	t.Run("Owner", func(t *testing.T) {
		tests := []struct {
			token string
			owner string
			owned bool
		}{
			{"sch.roster.export", "sch.roster.export", true},
			{"sch.roster.query", "sch.roster", true},
			{"sch.shift.query", "sch", true},
			{"sch", "sch", true},
			{"schx.roster.query", "", false},
			{"sys.user.query", "", false},
			{"medical_affairs.report", "medical_affairs", true},
		}

		for _, tt := range tests {
			owner, owned := cat.owner(tt.token)
			assert.Equalf(t, tt.owned, owned, "Ownership of %s", tt.token)
			assert.Equalf(t, tt.owner, owner, "Owner of %s should be the longest segment-wise prefix", tt.token)
		}
	})

	t.Run("Has", func(t *testing.T) {
		assert.True(t, cat.has("sch.roster.export"), "A nested item should be indexed")
		assert.False(t, cat.has("sch.roster.delete"), "An undeclared code should not be")
	})
}
