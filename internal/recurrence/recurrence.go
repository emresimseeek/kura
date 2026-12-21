// Package recurrence computes the next date of rules such as 1d, 2w, 1m or 1y.
package recurrence

import (
	"fmt"
	"strconv"
	"time"
)

func parse(rule string) (n int, unit byte, ok bool) {
	if len(rule) < 2 || len(rule) > 4 || rule[0] < '1' || rule[0] > '9' {
		return 0, 0, false
	}
	n, err := strconv.Atoi(rule[:len(rule)-1])
	if err != nil {
		return 0, 0, false
	}
	switch unit = rule[len(rule)-1]; unit {
	case 'd', 'w', 'm', 'y':
		return n, unit, true
	}
	return 0, 0, false
}

// Valid reports whether rule is 1 to 999 followed by d, w, m or y.
func Valid(rule string) bool {
	_, _, ok := parse(rule)
	return ok
}

// Next returns the first date of the series starting at from that is strictly
// after both from and today. Dates are YYYY-MM-DD.
func Next(rule, from, today string) (string, error) {
	n, unit, ok := parse(rule)
	if !ok {
		return "", fmt.Errorf("invalid recurrence rule %q", rule)
	}
	start, err := time.Parse(time.DateOnly, from)
	if err != nil {
		return "", fmt.Errorf("invalid date %q", from)
	}
	now, err := time.Parse(time.DateOnly, today)
	if err != nil {
		return "", fmt.Errorf("invalid date %q", today)
	}
	after := start
	if now.After(after) {
		after = now
	}

	// at returns the i-th date, always computed from start so that a clamped
	// month end does not shift later steps.
	at := func(i int) time.Time {
		switch unit {
		case 'd':
			return start.AddDate(0, 0, i*n)
		case 'w':
			return start.AddDate(0, 0, i*n*7)
		case 'm':
			return addMonths(start, i*n)
		default:
			return addMonths(start, i*n*12)
		}
	}
	// Estimate the step below the target, then walk forward.
	var i int
	switch unit {
	case 'd', 'w':
		size := int64(n)
		if unit == 'w' {
			size *= 7
		}
		i = int((after.Unix() - start.Unix()) / 86400 / size)
	default:
		size := n
		if unit == 'y' {
			size *= 12
		}
		i = ((after.Year()-start.Year())*12 + int(after.Month()) - int(start.Month())) / size
	}
	i = max(i, 1)
	for !at(i).After(after) {
		i++
	}
	next := at(i)
	if next.Year() > 9999 {
		return "", fmt.Errorf("next date after %q is out of range", from)
	}
	return next.Format(time.DateOnly), nil
}

func addMonths(t time.Time, months int) time.Time {
	first := time.Date(t.Year(), t.Month()+time.Month(months), 1, 0, 0, 0, 0, time.UTC)
	last := first.AddDate(0, 1, -1).Day()
	return first.AddDate(0, 0, min(t.Day(), last)-1)
}
