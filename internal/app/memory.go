package app

import (
	"os"
	"runtime"
	"runtime/debug"
	"runtime/metrics"
)

// MemoryTarget is what a hopsesh that stays running (the app, hopsesh serve) keeps its
// memory near: Go's collector otherwise lets the heap grow to twice the live data before
// collecting, so one large session read left hundreds of megabytes resident. It costs
// nothing while idle.
const MemoryTarget = 768 << 20

// memoryRoom is how much more than the live data the limit always leaves room for, in
// percent of it: enough that collecting costs a small part of the work, and no more.
const memoryRoom = 40

// LimitMemory keeps this process near MemoryTarget unless GOMEMLIMIT sets a limit. With
// more live data than a limit has room for, the collector runs without a break (up to half
// of every core, for as long as the process lives): so after each collection the limit is
// raised to leave room for what is live, and lowered again when that is gone.
func LimitMemory() {
	if os.Getenv("GOMEMLIMIT") != "" {
		return
	}
	debug.SetMemoryLimit(MemoryTarget)
	afterEachCollection(func() {
		want := memoryLimitFor(liveHeap())
		if have := debug.SetMemoryLimit(-1); want > have+have/16 || want < have-have/16 {
			debug.SetMemoryLimit(want)
		}
	})
}

func memoryLimitFor(live uint64) int64 {
	return max(MemoryTarget, int64(live)+int64(live)/100*memoryRoom)
}

// liveHeap is what the last collection found in use.
func liveHeap() uint64 {
	s := []metrics.Sample{{Name: "/gc/heap/live:bytes"}}
	metrics.Read(s)
	if s[0].Value.Kind() != metrics.KindUint64 {
		return 0
	}
	return s[0].Value.Uint64()
}

// afterEachCollection runs f after every garbage collection, and never otherwise: a
// finalizer that sets the next one, so it costs no timer.
func afterEachCollection(f func()) {
	type marker struct{ _ *int }
	var arm func()
	arm = func() {
		runtime.SetFinalizer(&marker{new(int)}, func(*marker) {
			f()
			arm()
		})
	}
	arm()
}
