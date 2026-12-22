package recurrence

import (
	"strings"
	"testing"
)

func TestValid(t *testing.T) {
	for rule, want := range map[string]bool{
		"1d": true, "2w": true, "1m": true, "1y": true, "999d": true,
		"": false, "d": false, "0d": false, "01d": false, "1000d": false, "-1d": false,
		"+1d": false, "1h": false, "1D": false, "1.5d": false, "1 d": false, "1": false,
	} {
		if got := Valid(rule); got != want {
			t.Errorf("Valid(%q) = %v", rule, got)
		}
	}
}

func TestNext(t *testing.T) {
	tests := []struct{ rule, from, today, want string }{
		{"1d", "2026-01-01", "2026-01-01", "2026-01-02"},
		{"1d", "2026-01-10", "2026-01-01", "2026-01-11"},
		{"3d", "2026-01-01", "2026-01-07", "2026-01-10"},
		{"2w", "2026-01-01", "2026-01-14", "2026-01-15"},
		{"2w", "2026-01-01", "2026-01-15", "2026-01-29"},
		{"1m", "2026-01-31", "2026-01-31", "2026-02-28"},
		{"1m", "2026-01-31", "2026-02-28", "2026-03-31"},
		{"1m", "2026-01-31", "2026-04-15", "2026-04-30"},
		{"1m", "2028-01-31", "2028-01-31", "2028-02-29"},
		{"3m", "2025-11-30", "2026-01-01", "2026-02-28"},
		{"1y", "2028-02-29", "2028-02-29", "2029-02-28"},
		{"1y", "2028-02-29", "2031-03-01", "2032-02-29"},
		{"1d", "1000-01-01", "2026-12-22", "2026-12-23"},
		{"1w:mon,thu", "2026-01-01", "2026-01-01", "2026-01-05"},
	}
	for _, tt := range tests {
		got, _, err := Next(tt.rule, tt.from, 0, tt.today)
		if err != nil || got != tt.want {
			t.Errorf("Next(%s, %s, %s) = %q, %v, want %s", tt.rule, tt.from, tt.today, got, err, tt.want)
		}
	}
	for _, bad := range [][3]string{
		{"x", "2026-01-01", "2026-01-01"},
		{"1d", "2026-13-01", "2026-01-01"},
		{"1d", "2026-01-01", ""},
		{"999y", "9999-01-01", "2026-01-01"},
	} {
		if got, _, err := Next(bad[0], bad[1], 0, bad[2]); err == nil {
			t.Errorf("Next(%v) = %q", bad, got)
		}
	}
}

// A series keeps its day, although each date is computed from the one before.
func TestShortMonths(t *testing.T) {
	for _, tt := range []struct{ rule, from, want string }{
		{"1m", "2027-12-31", "2028-01-31 2028-02-29 2028-03-31 2028-04-30 2028-05-31"},
		{"1m", "2026-01-30", "2026-02-28 2026-03-30 2026-04-30 2026-05-30"},
		{"3m", "2026-08-31", "2026-11-30 2027-02-28 2027-05-31"},
		{"1y", "2024-02-29", "2025-02-28 2026-02-28 2027-02-28 2028-02-29 2029-02-28"},
		{"1m", "2026-02-28", "2026-03-28 2026-04-28"},
	} {
		from, day, got := tt.from, 0, []string{}
		for range strings.Fields(tt.want) {
			next, short, err := Next(tt.rule, from, day, from)
			if err != nil {
				t.Fatal(err)
			}
			from, day, got = next, short, append(got, next)
		}
		if strings.Join(got, " ") != tt.want {
			t.Errorf("%s from %s: %v, want %s", tt.rule, tt.from, got, tt.want)
		}
	}
}
