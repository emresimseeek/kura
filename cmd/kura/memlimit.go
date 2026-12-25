package main

import (
	"math"
	"os"
	"runtime"
	"runtime/debug"
	"runtime/metrics"
	"sync/atomic"
)

const (
	minMemoryLimit = 30 << 20 // 30 MiB
	liveHeapFactor = 1.6
)

type memorySample struct {
	live     uint64
	overhead uint64 // runtime memory outside the Go heap (stacks, metadata, other)
}

// calculateMemoryLimit returns max(minLimit, overhead + factor*live), clamped to math.MaxInt64.
func calculateMemoryLimit(s memorySample, minLimit int64, factor float64) int64 {
	total := float64(s.overhead) + float64(s.live)*factor
	if math.IsNaN(total) || total >= float64(math.MaxInt64) {
		return math.MaxInt64
	}
	limit := int64(math.Round(total))
	if limit < minLimit {
		return minLimit
	}
	return limit
}

// readMemorySample reads the live heap and non-heap runtime overhead from runtime/metrics.
func readMemorySample() memorySample {
	samples := [6]metrics.Sample{
		{Name: "/gc/heap/live:bytes"},
		{Name: "/memory/classes/total:bytes"},
		{Name: "/memory/classes/heap/objects:bytes"},
		{Name: "/memory/classes/heap/unused:bytes"},
		{Name: "/memory/classes/heap/free:bytes"},
		{Name: "/memory/classes/heap/released:bytes"},
	}
	metrics.Read(samples[:])
	val := func(i int) uint64 {
		if samples[i].Value.Kind() != metrics.KindUint64 {
			return 0
		}
		return samples[i].Value.Uint64()
	}
	overhead := val(1)
	for i := 2; i < len(samples); i++ {
		v := val(i)
		if v >= overhead {
			overhead = 0
			break
		}
		overhead -= v
	}
	return memorySample{live: val(0), overhead: overhead}
}

func envSetsMemoryTuning(getenv func(string) string) bool {
	return getenv("GOMEMLIMIT") != "" || getenv("GOGC") != ""
}

// Non-tiny sentinel so runtime.AddCleanup does not batch it with unrelated allocations.
type gcSentinel [32]byte

// startMemoryLimit adjusts Go's soft memory limit after each collection.
// It does nothing when GOMEMLIMIT or GOGC is set in the environment.
func startMemoryLimit() func() {
	if envSetsMemoryTuning(os.Getenv) {
		return func() {}
	}
	var stopped atomic.Bool
	apply := func() {
		debug.SetMemoryLimit(calculateMemoryLimit(readMemorySample(), minMemoryLimit, liveHeapFactor))
	}
	apply()
	var arm func()
	arm = func() {
		p := new(gcSentinel)
		runtime.AddCleanup(p, func(_ struct{}) {
			if stopped.Load() {
				return
			}
			apply()
			arm()
		}, struct{}{})
	}
	arm()
	return func() { stopped.Store(true) }
}
