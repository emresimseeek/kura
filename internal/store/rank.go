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
			mid := (lo + hi) / 2
			// Appending is the common case; small steps keep ranks short.
			if b == "" && i < len(a) {
				mid = lo + 1
			}
			out.WriteByte(rankDigits[mid])
			return out.String(), nil
		}
		// Neighbours: keep the low digit and look for room after it.
		out.WriteByte(rankDigits[lo])
		bounded = false
	}
}
