package main

import (
	"encoding/binary"
	"fmt"
	mrand "math/rand/v2"
	"sync"
	"time"
)

// detIDGen produces monotonic RFC 9562 UUIDv7 strings from a simulated clock and
// a seeded PRNG so identical runs generate identical IDs and SQL sort order.
type detIDGen struct {
	mu     sync.Mutex
	clock  func() time.Time
	rng    *mrand.Rand
	lastMS int64
	seq    uint32
}

func newDetIDGen(seed int64, clock func() time.Time) *detIDGen {
	s := uint64(seed)
	return &detIDGen{
		clock: clock,
		rng:   mrand.New(mrand.NewPCG(s^0x9e3779b97f4a7c15, s*0xbf58476d1ce4e5b9+1)),
	}
}

func (g *detIDGen) Next() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	ms := g.clock().UnixMilli()
	if ms < 0 {
		ms = 0
	}
	if ms > g.lastMS {
		g.lastMS = ms
		g.seq = 0
	} else {
		ms = g.lastMS
		g.seq++
	}
	var u [16]byte
	u[0] = byte(ms >> 40)
	u[1] = byte(ms >> 32)
	u[2] = byte(ms >> 24)
	u[3] = byte(ms >> 16)
	u[4] = byte(ms >> 8)
	u[5] = byte(ms)
	// Version 7 (0111) + top 12 bits of monotonic sequence (26 bits total).
	seq := g.seq
	u[6] = 0x70 | byte((seq>>22)&0x0f)
	u[7] = byte(seq >> 14)
	// Variant 10 + next 14 bits of monotonic sequence.
	u[8] = 0x80 | byte((seq>>8)&0x3f)
	u[9] = byte(seq)
	var tail [8]byte
	binary.LittleEndian.PutUint64(tail[:], g.rng.Uint64())
	copy(u[10:], tail[:6])
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		binary.BigEndian.Uint32(u[0:4]),
		binary.BigEndian.Uint16(u[4:6]),
		binary.BigEndian.Uint16(u[6:8]),
		binary.BigEndian.Uint16(u[8:10]),
		u[10:16],
	)
}

// detRand is a mutex-protected io.Reader backed by a seeded PCG stream.
type detRand struct {
	mu  sync.Mutex
	rng *mrand.Rand
	buf [8]byte
	off int
}

func newDetRand(seed int64) *detRand {
	s := uint64(seed)
	return &detRand{
		rng: mrand.New(mrand.NewPCG(s^0xd1b54a32d192ed03, s*0x94d049bb133111eb+7)),
		off: 8,
	}
}

func (r *detRand) Read(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := range p {
		if r.off >= len(r.buf) {
			binary.LittleEndian.PutUint64(r.buf[:], r.rng.Uint64())
			r.off = 0
		}
		p[i] = r.buf[r.off]
		r.off++
	}
	return len(p), nil
}

// simSecretKey derives a deterministic 32-byte service secret key from seed.
func simSecretKey(seed int64) []byte {
	key := make([]byte, 32)
	r := newDetRand(seed ^ 0x517cc1b727220a95)
	_, _ = r.Read(key)
	return key
}
