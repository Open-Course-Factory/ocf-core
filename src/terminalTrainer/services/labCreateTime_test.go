package services

import (
	"testing"
	"time"
)

// tt-backend builds a lab's machines four at a time: each batch past the
// first gives the lab run 30 s more to be created, and its reservations as long.
func TestExtraLabCreateTime_ThirtySecondsPerBatchOfFourPastTheFirst(t *testing.T) {
	for machines, want := range map[int]time.Duration{0: 0, 1: 0, 4: 0, 5: 30 * time.Second, 8: 30 * time.Second, 9: time.Minute, 16: 90 * time.Second} {
		if got := extraLabCreateTime(machines); got != want {
			t.Errorf("%d machines: %s, want %s", machines, got, want)
		}
	}
}
