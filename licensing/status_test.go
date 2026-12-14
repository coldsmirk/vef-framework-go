package licensing

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestStateUsable(t *testing.T) {
	usable := map[State]bool{
		StateActive: true, StateExpiring: true, StateGrace: true,
		StateExpired: false, StateMissing: false, StateInvalid: false,
		StateProductMismatch: false, StateDeploymentMismatch: false,
		StateMaintenanceExpired: false, StateClockRollback: false,
	}

	for state, want := range usable {
		assert.Equalf(t, want, state.Usable(), "Usable for %s", state)
	}
}
