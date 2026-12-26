package app

import (
	"testing"
	"time"
)

// A watch rests after each read in proportion to what the read took, so it never reads
// this machine without a break.
func TestWatchPause(t *testing.T) {
	for took, want := range map[time.Duration]time.Duration{
		0:                      watchLocalEvery,
		100 * time.Millisecond: watchLocalEvery,
		3 * time.Second:        12 * time.Second,
		10 * time.Minute:       watchRemoteEvery,
	} {
		if got := watchPause(took); got != want {
			t.Errorf("after a read of %v: %v, want %v", took, got, want)
		}
	}
}
