// Package ics writes iCalendar (RFC 5545) feeds of all-day events.
package ics

import (
	"bufio"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode/utf8"
)

// Event is one all-day entry. Date is YYYY-MM-DD.
type Event struct {
	UID, Title, URL, Description, Date string
	Updated                            time.Time
	Done                               bool
}

var escaper = strings.NewReplacer(`\`, `\\`, ";", `\;`, ",", `\,`, "\r\n", `\n`, "\r", `\n`, "\n", `\n`)

// clean drops control characters, which content lines must not contain.
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if (r < 0x20 && r != '\t') || r == 0x7f {
			return -1
		}
		return r
	}, s)
}

func text(s string) string {
	s = escaper.Replace(strings.ToValidUTF8(s, "\uFFFD"))
	return clean(s)
}

// Write writes a calendar called name. A done event gets a check mark in front
// of its title, because VEVENT has no completed status.
func Write(w io.Writer, name string, events []Event) error {
	// Validate first so that a bad date does not leave a partial calendar.
	dates := make([]time.Time, len(events))
	for i, e := range events {
		d, err := time.Parse(time.DateOnly, e.Date)
		if err != nil {
			return fmt.Errorf("event %q: invalid date %q", e.UID, e.Date)
		}
		dates[i] = d
	}

	b := bufio.NewWriter(w)
	line(b, "BEGIN:VCALENDAR")
	line(b, "VERSION:2.0")
	line(b, "PRODID:-//Kura//Kura//EN")
	line(b, "CALSCALE:GREGORIAN")
	line(b, "X-WR-CALNAME:"+text(name))
	for i, e := range events {
		title := e.Title
		if e.Done {
			title = "\u2713 " + title
		}
		stamp := e.Updated.UTC().Format("20060102T150405Z")
		line(b, "BEGIN:VEVENT")
		line(b, "UID:"+text(e.UID))
		line(b, "DTSTAMP:"+stamp)
		line(b, "LAST-MODIFIED:"+stamp)
		line(b, "DTSTART;VALUE=DATE:"+dates[i].Format("20060102"))
		// Without an end the event lasts one day. A year has only four digits.
		if end := dates[i].AddDate(0, 0, 1); end.Year() <= 9999 {
			line(b, "DTEND;VALUE=DATE:"+end.Format("20060102"))
		}
		line(b, "SUMMARY:"+text(title))
		if e.Description != "" {
			line(b, "DESCRIPTION:"+text(e.Description))
		}
		if e.URL != "" {
			// A URI value is not escaped like text.
			line(b, "URL:"+clean(e.URL))
		}
		line(b, "TRANSP:TRANSPARENT")
		line(b, "END:VEVENT")
	}
	line(b, "END:VCALENDAR")
	return b.Flush()
}

// line folds s at 75 octets per physical line without splitting characters.
// Write errors are kept by the buffered writer and returned by Flush.
func line(w *bufio.Writer, s string) {
	limit := 75
	for len(s) > limit {
		n := limit
		for n > 0 && !utf8.RuneStart(s[n]) {
			n--
		}
		_, _ = w.WriteString(s[:n])
		_, _ = w.WriteString("\r\n ")
		s = s[n:]
		limit = 74 // the leading space counts
	}
	_, _ = w.WriteString(s)
	_, _ = w.WriteString("\r\n")
}
