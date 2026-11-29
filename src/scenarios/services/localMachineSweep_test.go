package services

import (
	"testing"
	"time"

	terminalModels "soli/formations/src/terminalTrainer/models"

	"github.com/stretchr/testify/assert"
)

// A tab is away from when it was last seen: its socket's end, its holder's
// last heartbeat, or the terminal's creation when it never connected.
func TestAwayFor_CountsFromWhenTheTabWasLastSeen(t *testing.T) {
	now := time.Now()
	grace := 15 * time.Minute
	longAgo, recently := now.Add(-grace), now.Add(-grace/2)
	neverSeen := func(createdAt time.Time) (row terminalModels.Terminal) {
		row.CreatedAt = createdAt
		return row
	}
	cases := map[string]struct {
		terminal terminalModels.Terminal
		away     bool
	}{
		"held by a live replica": {terminalModels.Terminal{LocalAgentAddr: "pod-a", LocalAgentSeenAt: &now}, false},
		"left recently":          {terminalModels.Terminal{LocalAgentSeenAt: &recently}, false},
		"left grace ago":         {terminalModels.Terminal{LocalAgentSeenAt: &longAgo}, true},
		"holder dead grace ago":  {terminalModels.Terminal{LocalAgentAddr: "pod-a", LocalAgentSeenAt: &longAgo}, true},
		"never connected, new":   {neverSeen(recently), false},
		"never connected, old":   {neverSeen(longAgo), true},
	}
	for name, c := range cases {
		assert.Equal(t, c.away, awayFor(&c.terminal, grace, now), name)
	}
}
