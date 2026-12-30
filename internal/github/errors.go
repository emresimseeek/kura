package github

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Kind says what a failed call means for whoever made it.
type Kind int

const (
	// Down is no answer, a broken one or one that took too long. A later try can work.
	Down Kind = iota + 1
	// NotChanged is the answer to an etag that is still right.
	NotChanged
	// SignIn is a key or token that is not accepted: expired, revoked, or its app is gone.
	SignIn
	// NoAccess is a right that is missing, or an app that was paused.
	NoAccess
	// Limited is too many calls. Until says when to go on.
	Limited
	// Gone is not there, or hidden: GitHub gives the same answer when rights are
	// missing. It never proves that something was deleted. Only a complete list does.
	Gone
	// Refused is a call that will not work the same way again.
	Refused
)

func (k Kind) String() string {
	switch k {
	case Down:
		return "down"
	case NotChanged:
		return "not changed"
	case SignIn:
		return "not signed in"
	case NoAccess:
		return "no access"
	case Limited:
		return "limited"
	case Gone:
		return "gone"
	case Refused:
		return "refused"
	}
	return "unknown"
}

// Error is every failure of a call. Its text never has an address, a token or a
// name of a repository from the request.
type Error struct {
	Kind Kind
	// Status is that of the answer, or 0 when there was none.
	Status int
	// Until is when a limited caller may go on.
	Until   time.Time
	Message string
}

func (e *Error) Error() string {
	out := "github: " + e.Kind.String()
	if e.Status != 0 {
		out += " (" + strconv.Itoa(e.Status) + ")"
	}
	if e.Message != "" {
		out += ": " + e.Message
	}
	return out
}

// KindOf returns the kind of err, or 0 when it is nil or not about GitHub.
func KindOf(err error) Kind {
	if e, ok := errors.AsType[*Error](err); ok {
		return e.Kind
	}
	return 0
}

// UntilOf returns when to go on after a limit, or the zero time.
func UntilOf(err error) time.Time {
	if e, ok := errors.AsType[*Error](err); ok {
		return e.Until
	}
	return time.Time{}
}

func down(message string) error { return &Error{Kind: Down, Message: message} }

// limitOf tells whether an answer says that there were too many calls, and until
// when to wait. The order is that of the documentation: the header Retry-After,
// then the reset of a used up limit, and otherwise a minute.
func limitOf(status int, h http.Header, message string, now time.Time) (time.Time, bool) {
	after, err := strconv.ParseInt(h.Get("Retry-After"), 10, 64)
	wait := err == nil && after >= 0
	used := h.Get("X-Ratelimit-Remaining") == "0"
	if status != http.StatusTooManyRequests && !wait && !used && !strings.Contains(strings.ToLower(message), "rate limit") {
		return time.Time{}, false
	}
	if wait {
		return now.Add(time.Duration(min(after, 24*60*60)) * time.Second), true
	}
	if reset, err := strconv.ParseInt(h.Get("X-Ratelimit-Reset"), 10, 64); used && err == nil {
		if at := time.Unix(reset, 0); at.After(now) && at.Before(now.Add(24*time.Hour)) {
			return at, true
		}
	}
	return now.Add(time.Minute), true
}

// failure turns an answer that is no success into an error.
func failure(status int, h http.Header, message string, now time.Time) *Error {
	e := &Error{Kind: Refused, Status: status, Message: short(message)}
	switch {
	case status == http.StatusNotModified:
		e.Kind = NotChanged
	case status == http.StatusUnauthorized:
		e.Kind = SignIn
	case status == http.StatusForbidden || status == http.StatusTooManyRequests:
		e.Kind = NoAccess
		if until, limited := limitOf(status, h, message, now); limited {
			e.Kind, e.Until = Limited, until
		}
	case status == http.StatusUnavailableForLegalReasons:
		e.Kind = NoAccess
	case status == http.StatusNotFound || status == http.StatusGone:
		e.Kind = Gone
	case status == http.StatusRequestTimeout || status >= 500:
		e.Kind = Down
	}
	return e
}

var (
	errorURLRe    = regexp.MustCompile(`(?i)\b(?:https?|file|git|ssh)://[^\s"'<>()]*[^\s"'<>().,;:]`)
	errorTokenRe  = regexp.MustCompile(`\b(?:gh[pousr]_[A-Za-z0-9_]+|github_pat_[A-Za-z0-9_]+)\b`)
	errorBearerRe = regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9._~+/=-]{8,}`)
)

type apiErrorItem struct {
	Resource string `json:"resource"`
	Field    string `json:"field"`
	Code     string `json:"code"`
	Message  string `json:"message"`
}

func failureMessage(message string, rawErrors json.RawMessage, token string) string {
	var details []string
	add := func(s string) {
		s = strings.Join(strings.Fields(s), " ")
		if s == "" || len(details) >= 3 || slices.Contains(details, s) {
			return
		}
		details = append(details, s)
	}
	if len(rawErrors) > 0 {
		var items []apiErrorItem
		if json.Unmarshal(rawErrors, &items) == nil {
			for _, it := range items {
				if msg := strings.TrimSpace(it.Message); msg != "" {
					add(msg)
					continue
				}
				target := strings.TrimSpace(it.Resource)
				if field := strings.TrimSpace(it.Field); field != "" {
					if target != "" {
						target += "." + field
					} else {
						target = field
					}
				}
				code := strings.TrimSpace(it.Code)
				switch {
				case target != "" && code != "":
					add(target + " " + code)
				case target != "":
					add(target)
				default:
					add(code)
				}
			}
		} else {
			var texts []string
			if json.Unmarshal(rawErrors, &texts) == nil {
				for _, s := range texts {
					add(s)
				}
			}
		}
	}
	out := strings.Join(strings.Fields(message), " ")
	if len(details) > 0 {
		lowerOut := strings.ToLower(out)
		var extra []string
		for _, d := range details {
			if out == "" || !strings.Contains(lowerOut, strings.ToLower(d)) {
				extra = append(extra, d)
			}
		}
		if len(extra) > 0 {
			joined := strings.Join(extra, "; ")
			if out == "" {
				out = joined
			} else {
				out += ": " + joined
			}
		}
	}
	return scrubErrorText(out, token)
}

func scrubErrorText(s, token string) string {
	if token != "" {
		s = strings.ReplaceAll(s, token, "[redacted]")
		if esc := url.QueryEscape(token); esc != token {
			s = strings.ReplaceAll(s, esc, "[redacted]")
		}
	}
	s = errorURLRe.ReplaceAllString(s, "[url]")
	s = errorTokenRe.ReplaceAllString(s, "[redacted]")
	s = errorBearerRe.ReplaceAllString(s, "Bearer [redacted]")
	return s
}

// short keeps a message on one line and of a readable length.
func short(message string) string {
	r := []rune(strings.Join(strings.Fields(message), " "))
	return string(r[:min(len(r), 200)])
}
