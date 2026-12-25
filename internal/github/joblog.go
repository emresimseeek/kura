package github

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	// maxLogMemory caps total log bytes held in memory while streaming a job log.
	maxLogMemory = 512 << 10
	// maxLogLineBytes caps a single line read from a job log stream.
	maxLogLineBytes = 16 << 10
	// maxTailFallback caps the fallback tail retained in case no failed step matches.
	maxTailFallback = 64 << 10
	// contextBeforeErr and contextAfterErr bound lines kept around each error marker.
	contextBeforeErr = 3
	contextAfterErr  = 5
)

var (
	logANSIOSC = regexp.MustCompile(`\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)`)
	logANSICSI = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]`)
	logANSIEsc = regexp.MustCompile(`\x1b[@-Z\\-_]`)
)

// cleanLogLine strips ANSI escape sequences, control characters, and bidi/format
// characters from one line without trimming trailing meaning beyond CR/LF.
func cleanLogLine(raw string) string {
	s := strings.ToValidUTF8(raw, "")
	if strings.IndexByte(s, '\x1b') >= 0 {
		s = logANSIOSC.ReplaceAllString(s, "")
		s = logANSICSI.ReplaceAllString(s, "")
		s = logANSIEsc.ReplaceAllString(s, "")
	}
	s = strings.TrimRight(s, "\r\n")
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case r == '\t':
			b.WriteRune(r)
		case unicode.IsControl(r), r == 0x200b, r == 0x200c, r == 0x200d, r == 0x200e, r == 0x200f,
			r >= 0x202a && r <= 0x202e, r >= 0x2066 && r <= 0x2069, r == 0xfeff:
			continue
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

type stepWindow struct {
	name      string
	start     time.Time
	end       time.Time
	hasStart  bool
	hasEnd    bool
	errCap    int
	tailCap   int
	lineNo    int
	ring      []indexedLine
	afterLeft int
	errLines  []indexedLine
	errBytes  int
	errFull   bool
	lastErrNo int
	tailLines []indexedLine
	tailBytes int
	matched   bool
}

type indexedLine struct {
	no   int
	text string
}

func isFailureStepConclusion(c string) bool {
	switch strings.ToLower(strings.TrimSpace(c)) {
	case "failure", "timed_out", "startup_failure", "action_required":
		return true
	default:
		return false
	}
}

func buildStepWindows(steps []WorkflowJobStep, totalBudget int) []*stepWindow {
	type parsedStep struct {
		step     WorkflowJobStep
		start    time.Time
		end      time.Time
		hasStart bool
		hasEnd   bool
	}
	parsed := make([]parsedStep, len(steps))
	failedIdx := make([]int, 0, len(steps))
	for i, st := range steps {
		p := parsedStep{step: st}
		if t, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(st.StartedAt)); err == nil {
			p.start = t
			p.hasStart = true
		}
		if t, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(st.CompletedAt)); err == nil {
			// API step times often truncate fractional seconds while log lines keep them.
			if t.Nanosecond() == 0 {
				t = t.Add(time.Second - time.Nanosecond)
			}
			p.end = t
			p.hasEnd = true
		}
		parsed[i] = p
		if isFailureStepConclusion(st.Conclusion) && p.hasStart {
			failedIdx = append(failedIdx, i)
		}
	}
	if len(failedIdx) == 0 || totalBudget <= 0 {
		return nil
	}
	perStep := max(totalBudget/len(failedIdx), 1)
	windows := make([]*stepWindow, 0, len(failedIdx))
	for _, idx := range failedIdx {
		p := parsed[idx]
		end := p.end
		hasEnd := p.hasEnd
		// If a subsequent step has a precise start time before our expanded second, cap there.
		if idx+1 < len(parsed) && parsed[idx+1].hasStart && parsed[idx+1].start.Nanosecond() != 0 {
			nextStart := parsed[idx+1].start
			if !hasEnd || nextStart.Before(end) {
				end = nextStart.Add(-time.Nanosecond)
				hasEnd = true
			}
		}
		name := strings.Join(strings.Fields(cleanLogLine(p.step.Name)), " ")
		if name == "" {
			name = "step " + strconv.Itoa(p.step.Number)
		}
		errCap := perStep / 2
		tailCap := perStep - errCap
		windows = append(windows, &stepWindow{
			name:     name,
			start:    p.start,
			end:      end,
			hasStart: p.hasStart,
			hasEnd:   hasEnd,
			errCap:   errCap,
			tailCap:  tailCap,
		})
	}
	return windows
}

func (w *stepWindow) contains(ts time.Time) bool {
	if !w.hasStart || ts.Before(w.start) {
		return false
	}
	if w.hasEnd && ts.After(w.end) {
		return false
	}
	return true
}

func (w *stepWindow) addLine(clean string) {
	w.matched = true
	w.lineNo++
	item := indexedLine{no: w.lineNo, text: clean}
	body := stripTimestamp(clean)

	// Maintain tail buffer bounded by tailCap.
	lineCost := len(clean) + 1
	if w.tailCap > 0 {
		if lineCost >= w.tailCap {
			w.tailLines = []indexedLine{{no: item.no, text: cutTailUTF8(clean, w.tailCap-1)}}
			w.tailBytes = len(w.tailLines[0].text) + 1
		} else {
			w.tailLines = append(w.tailLines, item)
			w.tailBytes += lineCost
			for w.tailBytes > w.tailCap && len(w.tailLines) > 0 {
				w.tailBytes -= len(w.tailLines[0].text) + 1
				w.tailLines = w.tailLines[1:]
			}
		}
	}

	isErr := isErrorLogLine(body)
	if isErr {
		// Flush context lines before this error if not already saved.
		for _, prev := range w.ring {
			w.appendErr(prev)
		}
		w.appendErr(item)
		w.afterLeft = contextAfterErr
	} else if w.afterLeft > 0 {
		w.appendErr(item)
		w.afterLeft--
	}

	// Keep recent lines ring for context before a future error.
	if contextBeforeErr > 0 {
		w.ring = append(w.ring, item)
		if len(w.ring) > contextBeforeErr {
			w.ring = w.ring[len(w.ring)-contextBeforeErr:]
		}
	}
}

func (w *stepWindow) appendErr(item indexedLine) {
	if w.errFull || w.errCap <= 0 || item.no <= w.lastErrNo {
		return
	}
	cost := len(item.text) + 1
	if w.errBytes+cost > w.errCap {
		if len(w.errLines) == 0 && w.errCap > 1 {
			clipped := cutHeadUTF8(item.text, w.errCap-1)
			w.errLines = append(w.errLines, indexedLine{no: item.no, text: clipped})
			w.errBytes += len(clipped) + 1
			w.lastErrNo = item.no
		}
		w.errFull = true
		return
	}
	w.errLines = append(w.errLines, item)
	w.errBytes += cost
	w.lastErrNo = item.no
}

func (w *stepWindow) render(maxBytes int) string {
	if maxBytes <= 0 || !w.matched {
		return ""
	}
	header := fmt.Sprintf("=== Failed step: %s ===\n", w.name)
	if len(header) >= maxBytes {
		return cutHeadUTF8(header, maxBytes)
	}
	budget := maxBytes - len(header)

	// Merge error lines first, then non-overlapping tail lines until budget is full.
	selected := make(map[int]string, len(w.errLines)+len(w.tailLines))
	order := make([]int, 0, len(w.errLines)+len(w.tailLines))
	used := 0
	var errPart []indexedLine
	for _, it := range w.errLines {
		cost := len(it.text) + 1
		if used+cost > budget {
			if len(errPart) == 0 {
				clipped := cutHeadUTF8(it.text, budget)
				return header + clipped
			}
			break
		}
		errPart = append(errPart, it)
		selected[it.no] = it.text
		order = append(order, it.no)
		used += cost
	}

	// Fill remaining space from the end of the step (newest tail lines first).
	var tailKeep []int
	for i := len(w.tailLines) - 1; i >= 0; i-- {
		it := w.tailLines[i]
		if _, exists := selected[it.no]; exists {
			continue
		}
		cost := len(it.text) + 1
		if used+cost > budget {
			if len(errPart) == 0 && len(tailKeep) == 0 {
				return header + cutTailUTF8(it.text, budget)
			}
			break
		}
		selected[it.no] = it.text
		tailKeep = append(tailKeep, it.no)
		used += cost
	}
	for i := len(tailKeep) - 1; i >= 0; i-- {
		order = append(order, tailKeep[i])
	}
	if len(order) == 0 {
		return ""
	}

	// Sort line numbers by insertion/merge (err lines are ascending, tailKeep reversed is ascending).
	// Simple merge keeps chronological order.
	sorted := make([]int, 0, len(order))
	ei, ti := 0, len(tailKeep)-1
	for ei < len(errPart) || ti >= 0 {
		switch {
		case ti < 0:
			sorted = append(sorted, errPart[ei].no)
			ei++
		case ei >= len(errPart):
			sorted = append(sorted, tailKeep[ti])
			ti--
		case errPart[ei].no < tailKeep[ti]:
			sorted = append(sorted, errPart[ei].no)
			ei++
		default:
			sorted = append(sorted, tailKeep[ti])
			ti--
		}
	}

	var b strings.Builder
	b.WriteString(header)
	prevNo := 0
	for i, no := range sorted {
		if i > 0 {
			if prevNo > 0 && no > prevNo+1 && b.Len()+4 <= maxBytes {
				b.WriteString("...\n")
			}
		}
		line := selected[no]
		if b.Len()+len(line) > maxBytes {
			break
		}
		b.WriteString(line)
		if b.Len() < maxBytes && i < len(sorted)-1 {
			b.WriteByte('\n')
		}
		prevNo = no
	}
	return strings.TrimRight(b.String(), "\n")
}

func parseLogTimestamp(raw string) (time.Time, bool) {
	// GitHub Actions log timestamps start each line as RFC3339Nano followed by a space.
	sp := strings.IndexByte(raw, ' ')
	if sp < 19 || sp > 40 {
		return time.Time{}, false
	}
	tok := raw[:sp]
	if tok[4] != '-' || tok[7] != '-' || (tok[10] != 'T' && tok[10] != 't') {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339Nano, tok)
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}

func stripTimestamp(clean string) string {
	if _, ok := parseLogTimestamp(clean); !ok {
		return clean
	}
	sp := strings.IndexByte(clean, ' ')
	return clean[sp+1:]
}

func isErrorLogLine(body string) bool {
	trimmed := strings.TrimSpace(body)
	if trimmed == "" {
		return false
	}
	if strings.HasPrefix(trimmed, "##[error]") || strings.Contains(trimmed, "##[error]") {
		return true
	}
	if strings.HasPrefix(trimmed, "--- FAIL") || strings.Contains(trimmed, "--- FAIL:") {
		return true
	}
	if trimmed == "FAIL" || strings.HasPrefix(trimmed, "FAIL\t") || strings.HasPrefix(trimmed, "FAIL ") || strings.HasPrefix(trimmed, "FAIL:") {
		return true
	}
	lower := strings.ToLower(trimmed)
	for _, marker := range []string{"panic:", "fatal:", "error:", "assertionerror:", "traceback (most recent call last)"} {
		if strings.HasPrefix(lower, marker) || strings.Contains(lower, " "+marker) || strings.Contains(lower, "\t"+marker) {
			return true
		}
	}
	return false
}

func cutHeadUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	n := maxBytes
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

func cutTailUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	start := len(s) - maxBytes
	for start < len(s) && !utf8.RuneStart(s[start]) {
		start++
	}
	return s[start:]
}

// ExtractFailureLog extracts the relevant lines from failed workflow steps
// within maxBytes on a valid UTF-8 boundary, prioritizing error lines and then
// each failed step's end. When no timestamped lines match a failed step, it
// returns the sanitized tail of raw up to maxBytes.
func ExtractFailureLog(raw string, steps []WorkflowJobStep, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	out, err := extractFailureLogStream(strings.NewReader(raw), steps, maxBytes)
	if err != nil {
		return ""
	}
	return out
}

func readBoundedLine(br *bufio.Reader, limit int) (string, bool, error) {
	var buf []byte
	for {
		chunk, err := br.ReadSlice('\n')
		if err == nil {
			if len(buf)+len(chunk) > limit {
				remain := limit - len(buf)
				if remain > 0 {
					buf = append(buf, chunk[:remain]...)
				}
				return string(buf), true, nil
			}
			buf = append(buf, chunk...)
			return string(buf), true, nil
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			if len(buf)+len(chunk) >= limit {
				remain := limit - len(buf)
				if remain > 0 {
					buf = append(buf, chunk[:remain]...)
				}
				// Drain the rest of the oversized line without keeping it in memory.
				for errors.Is(err, bufio.ErrBufferFull) {
					_, err = br.ReadSlice('\n')
				}
				return string(buf), true, nil
			}
			buf = append(buf, chunk...)
			continue
		}
		if errors.Is(err, io.EOF) {
			if len(buf)+len(chunk) == 0 {
				return "", false, nil
			}
			if len(buf)+len(chunk) > limit {
				remain := limit - len(buf)
				if remain > 0 {
					buf = append(buf, chunk[:remain]...)
				}
				return string(buf), true, nil
			}
			buf = append(buf, chunk...)
			return string(buf), true, nil
		}
		return "", false, err
	}
}

func extractFailureLogStream(r io.Reader, steps []WorkflowJobStep, maxBytes int) (string, error) {
	if maxBytes <= 0 {
		return "", nil
	}
	tailCap := min(max(maxBytes*2, 1), maxTailFallback)
	stepBudget := max(maxLogMemory-tailCap, 1)
	windows := buildStepWindows(steps, stepBudget)
	tail := &tailBuffer{cap: tailCap}

	br := bufio.NewReaderSize(r, maxLogLineBytes)
	var active []*stepWindow
	for {
		rawLine, ok, err := readBoundedLine(br, maxLogLineBytes)
		if err != nil {
			return "", err
		}
		if !ok {
			break
		}
		// Keep a bounded raw tail fallback while scanning once.
		_, _ = tail.Write([]byte(rawLine))
		if len(windows) == 0 {
			continue
		}
		clean := cleanLogLine(rawLine)
		if ts, hasTS := parseLogTimestamp(clean); hasTS {
			active = active[:0]
			for _, w := range windows {
				if w.contains(ts) {
					active = append(active, w)
				}
			}
		} else if strings.HasPrefix(strings.TrimSpace(clean), "##[group]") {
			// An untimestamped group boundary may start a new step; stop inheriting.
			active = active[:0]
		}
		for _, w := range active {
			w.addLine(clean)
		}
	}

	var matched []*stepWindow
	for _, w := range windows {
		if w.matched {
			matched = append(matched, w)
		}
	}
	if len(matched) == 0 {
		return cleanTailFallback(tail.buf, maxBytes), nil
	}

	sepBudget := max(len(matched)-1, 0) * 2
	avail := max(maxBytes-sepBudget, 1)
	parts := make([]string, len(matched))
	remaining := len(matched)
	leftover := avail
	for i, w := range matched {
		share := max(leftover/remaining, 1)
		rendered := w.render(share)
		parts[i] = rendered
		leftover -= len(rendered)
		remaining--
	}
	var out strings.Builder
	for _, p := range parts {
		if p == "" {
			continue
		}
		if out.Len() > 0 {
			out.WriteString("\n\n")
		}
		out.WriteString(p)
	}
	result := strings.TrimSpace(out.String())
	if len(result) > maxBytes {
		return cutHeadUTF8(result, maxBytes), nil
	}
	return result, nil
}

func cleanTailFallback(raw []byte, maxBytes int) string {
	// Drop any leading partial UTF-8 bytes left by tailBuffer slicing.
	raw = bytes.ToValidUTF8(raw, nil)
	lines := strings.Split(string(raw), "\n")
	var b strings.Builder
	for i, l := range lines {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(cleanLogLine(l))
	}
	cleaned := strings.TrimSpace(b.String())
	return cutTailUTF8(cleaned, maxBytes)
}

// JobFailureLog downloads a GitHub Actions job log in a single streaming pass,
// keeping at most 512 KB in memory, and extracts the failed steps' error lines
// and trailing context up to maxBytes.
func (c *Client) JobFailureLog(ctx context.Context, repo string, jobID int64, steps []WorkflowJobStep, maxBytes int) (string, error) {
	if maxBytes <= 0 {
		return "", nil
	}
	var out string
	err := c.fetchJobLog(ctx, repo, jobID, func(r io.Reader) error {
		var err error
		out, err = extractFailureLogStream(r, steps, maxBytes)
		return err
	})
	return out, err
}
