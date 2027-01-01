package app

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"testing"
)

// A session someone works in changes every few seconds, for days. What scans remember of
// it must be its newest version only: remembering each version it ever had filled
// gigabytes in a hopsesh serve that ran for four days.
func TestWatchingAGrowingSessionKeepsMemoryFlat(t *testing.T) {
	if testing.Short() {
		t.Skip("reads a large session many times")
	}
	ctx := context.Background()
	a, inv := movedPairSized(t, 3000)
	live := func() uint64 {
		var m runtime.MemStats
		runtime.GC()
		runtime.GC()
		runtime.ReadMemStats(&m)
		return m.HeapAlloc
	}
	last := "t2999"
	write := func(n int) {
		f, err := os.OpenFile(inv.Entries[1].Session.Path, os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		id := fmt.Sprintf("w%d", n)
		if _, err := fmt.Fprintf(f, `{"type":"assistant","uuid":%q,"parentUuid":%q,"sessionId":"session","message":{"role":"assistant","content":[{"type":"text","text":"more work"}]}}`+"\n", id, last); err != nil {
			t.Fatal(err)
		}
		last = id
	}
	for n := range 5 {
		write(n)
		a.EnrichMovement(ctx, inv)
	}
	before := live()
	for n := range 40 {
		write(100 + n)
		a.EnrichMovement(ctx, inv)
	}
	after := live()
	t.Logf("live heap %d KiB, then %d KiB after 40 more writes", before>>10, after>>10)
	if after > before+before/4+(4<<20) {
		t.Fatalf("40 writes to one session grew what scans remember from %d MiB to %d MiB", before>>20, after>>20)
	}
}
