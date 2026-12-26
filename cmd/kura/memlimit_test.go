package main

import (
	"math"
	"runtime/debug"
	"testing"
)

func TestCalculateMemoryLimit(t *testing.T) {
	const mib = uint64(1 << 20)
	cases := []struct {
		name     string
		sample   memorySample
		minLimit int64
		factor   float64
		want     int64
	}{
		{
			name:     "empty stays at floor",
			sample:   memorySample{},
			minLimit: minMemoryLimit,
			factor:   liveHeapFactor,
			want:     minMemoryLimit,
		},
		{
			name:     "exact floor boundary",
			sample:   memorySample{live: 15 * mib, overhead: 6 * mib},
			minLimit: minMemoryLimit,
			factor:   liveHeapFactor,
			want:     minMemoryLimit,
		},
		{
			name:     "grows above floor with live heap",
			sample:   memorySample{live: 20 * mib, overhead: 8 * mib},
			minLimit: minMemoryLimit,
			factor:   liveHeapFactor,
			want:     40 << 20,
		},
		{
			name:     "rounds fractional byte",
			sample:   memorySample{live: 1001, overhead: 100},
			minLimit: 0,
			factor:   1.6,
			want:     1702,
		},
		{
			name:     "overhead alone above floor",
			sample:   memorySample{live: 0, overhead: 40 * mib},
			minLimit: minMemoryLimit,
			factor:   liveHeapFactor,
			want:     40 << 20,
		},
		{
			name:     "clamps overflow to MaxInt64",
			sample:   memorySample{live: math.MaxUint64, overhead: 1},
			minLimit: minMemoryLimit,
			factor:   liveHeapFactor,
			want:     math.MaxInt64,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := calculateMemoryLimit(tc.sample, tc.minLimit, tc.factor); got != tc.want {
				t.Fatalf("calculateMemoryLimit(%+v, %d, %v) = %d, want %d",
					tc.sample, tc.minLimit, tc.factor, got, tc.want)
			}
		})
	}
}

func TestStartMemoryLimitRespectsEnv(t *testing.T) {
	cases := []struct {
		name  string
		key   string
		value string
	}{
		{name: "GOMEMLIMIT set", key: "GOMEMLIMIT", value: "128MiB"},
		{name: "GOGC set", key: "GOGC", value: "50"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(tc.key, tc.value)
			before := debug.SetMemoryLimit(-1)
			stop := startMemoryLimit()
			defer stop()
			if after := debug.SetMemoryLimit(-1); after != before {
				t.Fatalf("memory limit changed from %d to %d with %s=%s", before, after, tc.key, tc.value)
			}
		})
	}
}
