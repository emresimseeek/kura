package ics

import (
	"errors"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestWrite(t *testing.T) {
	updated := time.Date(2026, 3, 4, 5, 6, 7, 0, time.FixedZone("x", 3*3600))
	long := strings.Repeat("ş€😀a", 60)
	tests := []struct {
		name  string
		event Event
		want  []string
	}{
		{"basic", Event{UID: "1@kura", Title: "Plan", Date: "2026-12-31", Updated: updated},
			[]string{"UID:1@kura", "DTSTAMP:20260304T020607Z", "DTSTART;VALUE=DATE:20261231", "DTEND;VALUE=DATE:20270101", "SUMMARY:Plan"}},
		{"escaping", Event{UID: "2", Title: `a,b;c\d`, Description: "x\r\ny\nz\x00", Date: "2026-01-01"},
			[]string{`SUMMARY:a\,b\;c\\d`, `DESCRIPTION:x\ny\nz`}},
		{"url and done", Event{UID: "3", Title: "t", URL: "https://e.org/?a=1,2;3\r\nX:y", Date: "2026-01-01", Done: true},
			[]string{"SUMMARY:\u2713 t", "URL:https://e.org/?a=1,2;3X:y"}},
		{"folding", Event{UID: "4", Title: long, Date: "2026-01-01"}, []string{"SUMMARY:" + long}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var b strings.Builder
			if err := Write(&b, "Kura, work", []Event{tt.event}); err != nil {
				t.Fatal(err)
			}
			out := b.String()
			if strings.Count(out, "\n") != strings.Count(out, "\r\n") || !strings.HasSuffix(out, "END:VCALENDAR\r\n") {
				t.Fatalf("bad line endings: %q", out)
			}
			for _, l := range strings.Split(out, "\r\n") {
				if len(l) > 75 || !utf8.ValidString(l) {
					t.Errorf("bad line (%d octets): %q", len(l), l)
				}
			}
			unfolded := "\r\n" + strings.ReplaceAll(out, "\r\n ", "")
			for _, w := range append(tt.want, `X-WR-CALNAME:Kura\, work`, "BEGIN:VEVENT", "END:VEVENT") {
				if !strings.Contains(unfolded, "\r\n"+w+"\r\n") {
					t.Errorf("missing %q in %q", w, unfolded)
				}
			}
		})
	}
}

type failing struct{}

func (failing) Write([]byte) (int, error) { return 0, errors.New("broken") }

func TestWriteErrors(t *testing.T) {
	for _, date := range []string{"", "2026-02-30", "20260101"} {
		var b strings.Builder
		if err := Write(&b, "n", []Event{{UID: "1", Date: date}}); err == nil || b.Len() != 0 {
			t.Errorf("date %q: err = %v, wrote %d", date, err, b.Len())
		}
	}
	if err := Write(failing{}, "n", nil); err == nil {
		t.Error("write error lost")
	}
}
