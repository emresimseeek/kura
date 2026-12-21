package store

import (
	"errors"
	"strings"
)

const rankDigits = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

var ErrRankOrder = errors.New("rank bounds are out of order")

// RankBetween returns a string that sorts between a and b byte by byte. An
// empty a means the start and an empty b means the end. Ranks never end in the
// lowest digit, so there is always room before them.
func RankBetween(a, b string) (string, error) {
	if b != "" && a >= b {
		return "", ErrRankOrder
	}
	// Adding at either end is the common case. Counting keeps those ranks short.
	switch {
	case a != "" && b == "":
		if r, ok := step(a, 1); ok {
			return r, nil
		}
	case a == "" && b != "":
		if r, ok := step(b, -1); ok {
			return r, nil
		}
	}
	var out strings.Builder
	bounded := b != ""
	for i := 0; ; i++ {
		lo := 0
		if i < len(a) {
			lo = strings.IndexByte(rankDigits, a[i])
		}
		hi := len(rankDigits)
		if bounded && i < len(b) {
			hi = strings.IndexByte(rankDigits, b[i])
		}
		if lo < 0 || hi < 0 {
			return "", errors.New("invalid rank")
		}
		if lo == hi {
			out.WriteByte(rankDigits[lo])
			continue
		}
		if hi-lo > 1 {
			out.WriteByte(rankDigits[(lo+hi)/2])
			return out.String(), nil
		}
		// Neighbours: keep the low digit and look for room after it.
		out.WriteByte(rankDigits[lo])
		bounded = false
	}
}

// step counts the first six digits of rank up or down by one. ok is false at
// the end of the range.
func step(rank string, by int) (string, bool) {
	digits := []byte((rank + "000000")[:6])
	for {
		i := len(digits) - 1
		for ; i >= 0; i-- {
			d := strings.IndexByte(rankDigits, digits[i])
			if d < 0 {
				return "", false
			}
			if d += by; d >= 0 && d < len(rankDigits) {
				digits[i] = rankDigits[d]
				break
			}
			digits[i] = rankDigits[(d+len(rankDigits))%len(rankDigits)]
		}
		if i < 0 {
			return "", false
		}
		if digits[len(digits)-1] != '0' {
			return string(digits), true
		}
	}
}
