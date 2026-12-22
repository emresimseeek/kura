// Package recurrence computes the next date of rules such as 1d, 2w, 1m or 1y.
// Weeks may name days: 1w:mon,thu.
package recurrence

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// rule repeats every n units. days is set for weeks that name days, with
// Monday first.
type rule struct {
	n    int
	unit byte
	days [7]bool
}

var weekdays = []string{"mon", "tue", "wed", "thu", "fri", "sat", "sun"}

func (r rule) named() bool { return r.days != [7]bool{} }

func parse(text string) (r rule, ok bool) {
	every, days, named := strings.Cut(text, ":")
	if len(every) < 2 || len(every) > 4 || every[0] < '1' || every[0] > '9' {
		return rule{}, false
	}
	n, err := strconv.Atoi(every[:len(every)-1])
	if err != nil {
		return rule{}, false
	}
	r = rule{n: n, unit: every[len(every)-1]}
	if !strings.ContainsRune("dwmy", rune(r.unit)) || (named && r.unit != 'w') {
		return rule{}, false
	}
	if named {
		for _, day := range strings.Split(days, ",") {
			i := slices.Index(weekdays, day)
			if i < 0 || r.days[i] {
				return rule{}, false
			}
			r.days[i] = true
		}
	}
	return r, true
}

// Valid reports whether text is 1 to 999 followed by d, w, m or y. Weeks can be
// followed by a colon and different days, such as mon,thu.
func Valid(text string) bool {
	_, ok := parse(text)
	return ok
}

// Next returns the first date of the series starting at from that is strictly
// after both from and today. Dates are YYYY-MM-DD. With named days, weeks start
// on Monday and are counted from the week of from.
//
// The 31st becomes the last day of a shorter month. short is then 31, so that
// the caller can pass it on as day, and the month after has the 31st again.
// Otherwise both are 0.
func Next(text, from string, day int, today string) (next string, short int, err error) {
	r, ok := parse(text)
	if !ok {
		return "", 0, fmt.Errorf("invalid recurrence rule %q", text)
	}
	n, unit := r.n, r.unit
	start, err := time.Parse(time.DateOnly, from)
	if err != nil {
		return "", 0, fmt.Errorf("invalid date %q", from)
	}
	now, err := time.Parse(time.DateOnly, today)
	if err != nil {
		return "", 0, fmt.Errorf("invalid date %q", today)
	}
	day = max(day, start.Day())
	after := start
	if now.After(after) {
		after = now
	}

	if r.named() {
		next, err = nextDay(r, start, after)
		return next, 0, err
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
			return addMonths(start, i*n, day)
		default:
			return addMonths(start, i*n*12, day)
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
	date := at(i)
	if date.Year() > 9999 {
		return "", 0, fmt.Errorf("next date after %q is out of range", from)
	}
	if (unit == 'm' || unit == 'y') && date.Day() < day {
		short = day
	}
	return date.Format(time.DateOnly), short, nil
}

// nextDay returns the first named day after the given date, in a week that is a
// multiple of n weeks away from the week of start.
func nextDay(r rule, start, after time.Time) (string, error) {
	weekday := func(t time.Time) int { return (int(t.Weekday()) + 6) % 7 }
	monday := start.AddDate(0, 0, -weekday(start))
	weeks := int((after.Unix() - monday.Unix()) / 86400 / 7)
	for week := weeks / r.n * r.n; ; week += r.n {
		for i, on := range r.days {
			day := monday.AddDate(0, 0, week*7+i)
			if !on || !day.After(after) {
				continue
			}
			if day.Year() > 9999 {
				return "", fmt.Errorf("next date after %s is out of range", after.Format(time.DateOnly))
			}
			return day.Format(time.DateOnly), nil
		}
	}
}

// addMonths returns a day of a later month, or its last one when it is shorter.
func addMonths(t time.Time, months, day int) time.Time {
	first := time.Date(t.Year(), t.Month()+time.Month(months), 1, 0, 0, 0, 0, time.UTC)
	last := first.AddDate(0, 1, -1).Day()
	return first.AddDate(0, 0, min(day, last)-1)
}
