package app

import (
	"runtime/debug"
	"testing"
	"time"
)

// A process with more live data than its memory limit has room for collects without a
// break. The limit must follow what is live.
func TestMemoryLimitLeavesRoomForWhatIsLive(t *testing.T) {
	for _, live := range []uint64{0, 100 << 20, 500 << 20, 768 << 20, 5 << 30} {
		limit := memoryLimitFor(live)
		if limit < MemoryTarget || uint64(limit) < live+live/3 {
			t.Errorf("%d MiB live: a limit of %d MiB", live>>20, limit>>20)
		}
	}
	runs := make(chan struct{}, 100)
	afterEachCollection(func() {
		select {
		case runs <- struct{}{}:
		default:
		}
	})
	for i := range 3 {
		debug.FreeOSMemory() // collects
		select {
		case <-runs:
		case <-time.After(5 * time.Second):
			t.Fatalf("nothing ran after collection %d", i+1)
		}
	}
}
