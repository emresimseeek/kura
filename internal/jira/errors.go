package jira

import (
	"errors"
	"strconv"
	"time"

	"github.com/emresimseeek/kura/internal/outbound"
)

// ErrorKind classifies a failure returned by Client without exposing tokens,
// addresses, or response text from Jira.
type ErrorKind int

const (
	// ErrBlocked means the URL or resolved IP is forbidden by policy or is a metadata address.
	ErrBlocked ErrorKind = iota + 1
	// ErrAuth means HTTP 401 or 403; stop at once and ask for a new token.
	ErrAuth
	// ErrNotFound means HTTP 404 or 410.
	ErrNotFound
	// ErrWait means HTTP 429 or 503 requires waiting longer than the inline limit.
	ErrWait
	// ErrTooLarge means a JSON response or file exceeded its size bound.
	ErrTooLarge
	// ErrTokenExpired means Cloud rejected nextPageToken as expired or invalid (HTTP 400).
	ErrTokenExpired
	// ErrInvalidKeyCursor means self-hosted Jira rejected a `key > ...` cursor (HTTP 400).
	ErrInvalidKeyCursor
	// ErrRedirect means Jira answered with a 3xx redirect, which is never followed.
	ErrRedirect
	// ErrBadResponse means Jira returned invalid JSON or an unexpected HTTP status.
	ErrBadResponse
	// ErrUnreachable means the request could not complete due to network, TLS, or timeout.
	ErrUnreachable
)

func (k ErrorKind) String() string {
	switch k {
	case ErrBlocked:
		return "blocked address"
	case ErrAuth:
		return "authentication refused"
	case ErrNotFound:
		return "not found"
	case ErrWait:
		return "wait requested"
	case ErrTooLarge:
		return "too large"
	case ErrTokenExpired:
		return "page token expired"
	case ErrInvalidKeyCursor:
		return "key cursor invalid"
	case ErrRedirect:
		return "redirect refused"
	case ErrBadResponse:
		return "bad response"
	case ErrUnreachable:
		return "unreachable"
	}
	return "unknown"
}

// Error is returned for every failed Jira client operation. Its text never
// contains tokens, email addresses, target URLs, or response body text from Jira.
type Error struct {
	Kind      ErrorKind
	Status    int
	Wait      time.Duration
	WaitUntil time.Time
	Message   string
	err       error
}

func (e *Error) Error() string {
	out := "jira: " + e.Kind.String()
	if e.Status != 0 {
		out += " (" + strconv.Itoa(e.Status) + ")"
	}
	if e.Message != "" {
		out += ": " + e.Message
	}
	return out
}

func (e *Error) Unwrap() error { return e.err }

// KindOf returns the ErrorKind of err, or 0 if err is not a *Error.
func KindOf(err error) ErrorKind {
	if e, ok := errors.AsType[*Error](err); ok {
		return e.Kind
	}
	return 0
}

// WaitUntilOf returns when a caller should retry after ErrWait, or the zero time.
func WaitUntilOf(err error) time.Time {
	if e, ok := errors.AsType[*Error](err); ok {
		return e.WaitUntil
	}
	return time.Time{}
}

func blockedErr() *Error {
	return mapReadErr(outbound.BlockedReadError("Jira"))
}

func mapReadErr(re *outbound.ReadError) *Error {
	if re == nil {
		return nil
	}
	var kind ErrorKind
	switch re.Kind {
	case outbound.ReadErrBlocked:
		kind = ErrBlocked
	case outbound.ReadErrAuth:
		kind = ErrAuth
	case outbound.ReadErrNotFound:
		kind = ErrNotFound
	case outbound.ReadErrWait:
		kind = ErrWait
	case outbound.ReadErrTooLarge:
		kind = ErrTooLarge
	case outbound.ReadErrRedirect:
		kind = ErrRedirect
	case outbound.ReadErrBadResponse:
		kind = ErrBadResponse
	case outbound.ReadErrUnreachable:
		kind = ErrUnreachable
	default:
		kind = ErrBadResponse
	}
	return &Error{
		Kind:      kind,
		Status:    re.Status,
		Wait:      re.Wait,
		WaitUntil: re.WaitUntil,
		Message:   re.Message,
		err:       re.Unwrap(),
	}
}

func mapErr(err error) error {
	if err == nil {
		return nil
	}
	if re, ok := errors.AsType[*outbound.ReadError](err); ok {
		return mapReadErr(re)
	}
	return err
}
