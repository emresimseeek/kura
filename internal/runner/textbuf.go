package runner

import (
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	textFlushBytes        = 4000
	defaultTextFlushDelay = 2 * time.Second
	maxLastMessagesBytes  = 4096
)

// textChunk is a scrubbed piece of text ready to be recorded as one step.
type textChunk struct {
	title string
	body  string
	at    time.Time
}

// textJoiner joins consecutive Part=true Text events belonging to one message,
// scrubs secrets after joining while holding back (maxSecretLen - 1) bytes so
// secrets split across pieces are still redacted, and splits messages longer
// than maxStepBodyBytes into multiple steps instead of cutting them.
type textJoiner struct {
	redactor   *redactor
	flushDelay time.Duration
	now        func() time.Time

	buf            string
	title          string
	startedAt      time.Time
	hasMsg         bool
	msgScrub       strings.Builder // accumulates scrubbed text for the current whole message
	timer          *time.Timer
	timerCh        <-chan time.Time
	turnText       string
	mu             sync.Mutex
	lastAnswer     string
	recentMessages string
	beforeTool     string
	afterTool      string
	workMessages   []string
	closingTurn    bool
}

func newTextJoiner(red *redactor, flushDelay time.Duration, now func() time.Time) *textJoiner {
	if flushDelay <= 0 {
		flushDelay = defaultTextFlushDelay
	}
	if now == nil {
		now = time.Now
	}
	return &textJoiner{
		redactor:   red,
		flushDelay: flushDelay,
		now:        now,
	}
}

func (tj *textJoiner) TimerC() <-chan time.Time {
	return tj.timerCh
}

func (tj *textJoiner) stopTimer() {
	if tj.timer != nil {
		tj.timer.Stop()
		tj.timer = nil
	}
	tj.timerCh = nil
}

func (tj *textJoiner) ensureTimer() {
	if tj.timer != nil || tj.buf == "" {
		return
	}
	tj.timer = time.NewTimer(tj.flushDelay)
	tj.timerCh = tj.timer.C
}

// Add consumes one Text event. It returns any steps ready to emit now.
func (tj *textJoiner) Add(title, body string, at time.Time, part bool) []textChunk {
	if at.IsZero() {
		at = tj.now()
	}
	if !tj.hasMsg {
		tj.title = title
		tj.startedAt = at
		tj.hasMsg = true
	}
	tj.buf += body

	if !part {
		return tj.FlushAll()
	}
	if len(tj.buf) >= textFlushBytes {
		out := tj.flushReady()
		if tj.buf != "" {
			tj.ensureTimer()
		}
		return out
	}
	tj.ensureTimer()
	return nil
}

// FlushTimer flushes buffered text while holding back the secret tail so a secret
// split across a pause is still redacted once the next piece arrives.
func (tj *textJoiner) FlushTimer() []textChunk {
	tj.stopTimer()
	out := tj.flushReady()
	if tj.buf != "" {
		tj.ensureTimer()
	}
	return out
}

// FlushAll flushes the entire buffered message (called at end of message, non-Text event,
// Turn, or stream close).
func (tj *textJoiner) FlushAll() []textChunk {
	tj.stopTimer()
	if !tj.hasMsg {
		return nil
	}
	var out []textChunk
	if tj.buf != "" {
		scrubbed := tj.redactor.Scrub(tj.buf)
		tj.buf = ""
		tj.msgScrub.WriteString(scrubbed)
		out = splitTextChunks(tj.title, scrubbed, tj.startedAt)
	}
	msg := tj.msgScrub.String()
	tj.msgScrub.Reset()
	tj.hasMsg = false
	tj.title = ""
	tj.startedAt = time.Time{}

	if strings.TrimSpace(msg) != "" {
		if tj.turnText != "" {
			tj.turnText += "\n\n"
		}
		tj.turnText = tailUTF8(tj.turnText+msg, 16<<10)
		ans := tailUTF8(tj.turnText, 16<<10)
		tj.mu.Lock()
		tj.lastAnswer = ans
		if tj.recentMessages != "" {
			tj.recentMessages += "\n\n"
		}
		tj.recentMessages = tailUTF8(tj.recentMessages+msg, maxLastMessagesBytes)
		if !tj.closingTurn {
			if tj.afterTool != "" {
				tj.afterTool += "\n\n"
			}
			tj.afterTool = tailUTF8(tj.afterTool+msg, 16<<10)
			if len(tj.workMessages) < 64 {
				tj.workMessages = append(tj.workMessages, tailUTF8(msg, 32<<10))
			}
		}
		tj.mu.Unlock()
	}
	return out
}

// flushReady scrubs buf and emits up to the safe prefix before the trailing
// (maxSecretLen - 1) byte holdback window.
func (tj *textJoiner) flushReady() []textChunk {
	if tj.buf == "" {
		return nil
	}
	scrubbed := tj.redactor.Scrub(tj.buf)
	tail := tj.redactor.MaxLen() - 1
	if tail < 0 {
		tail = 0
	}
	if len(scrubbed) <= tail {
		return nil
	}
	cut := len(scrubbed) - tail
	for cut > 0 && !utf8.RuneStart(scrubbed[cut]) {
		cut--
	}
	if cut == 0 {
		return nil
	}
	// If the redactor shortened a secret, emit from scrubbed and keep only the
	// unscrubbed trailing bytes in buf so no already-redacted token is kept twice.
	emit := scrubbed[:cut]
	keep := scrubbed[cut:]
	tj.buf = keep
	tj.msgScrub.WriteString(emit)
	return splitTextChunks(tj.title, emit, tj.startedAt)
}

func (tj *textJoiner) TakeTurnText() string {
	txt := tj.turnText
	tj.turnText = ""
	return txt
}

func (tj *textJoiner) LastAnswer() string {
	tj.mu.Lock()
	defer tj.mu.Unlock()
	return tj.lastAnswer
}

// RecentMessages returns the trailing scrubbed messages from the current job, bounded to 4 KB.
func (tj *textJoiner) RecentMessages() string {
	tj.mu.Lock()
	defer tj.mu.Unlock()
	return tj.recentMessages
}

// MarkTool remembers non-empty text written before this tool call and starts a
// fresh slot for text written after the last tool call of the work turn.
func (tj *textJoiner) MarkTool() {
	tj.mu.Lock()
	defer tj.mu.Unlock()
	if tj.closingTurn {
		return
	}
	if strings.TrimSpace(tj.afterTool) != "" {
		tj.beforeTool = tj.afterTool
		tj.afterTool = ""
	}
}

// SetClosingTurn freezes work-turn PR answer tracking during closing turns.
func (tj *textJoiner) SetClosingTurn(v bool) {
	tj.mu.Lock()
	tj.closingTurn = v
	tj.mu.Unlock()
}

// PRMessages returns text written after the last work-turn tool call and the
// last non-empty text before it.
func (tj *textJoiner) PRMessages() (after, before string) {
	tj.mu.Lock()
	defer tj.mu.Unlock()
	return tj.afterTool, tj.beforeTool
}

// DrainWorkMessages returns and clears completed non-closing-turn messages so
// explicit PR-Title and PR-Body blocks can be captured before tool calls move on.
func (tj *textJoiner) DrainWorkMessages() []string {
	tj.mu.Lock()
	defer tj.mu.Unlock()
	if len(tj.workMessages) == 0 {
		return nil
	}
	out := tj.workMessages
	tj.workMessages = nil
	return out
}

func splitTextChunks(title, s string, at time.Time) []textChunk {
	if s == "" {
		return nil
	}
	var out []textChunk
	for len(s) > 0 {
		cut := min(len(s), maxStepBodyBytes)
		if cut < len(s) {
			for cut > 0 && !utf8.RuneStart(s[cut]) {
				cut--
			}
			if cut == 0 {
				_, size := utf8.DecodeRuneInString(s)
				cut = size
			}
		}
		out = append(out, textChunk{title: title, body: s[:cut], at: at})
		s = s[cut:]
	}
	return out
}
