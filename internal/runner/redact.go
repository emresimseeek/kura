package runner

import (
	"strings"
	"sync"
	"unicode/utf8"
)

type redactor struct {
	mu      sync.RWMutex
	secrets []string
}

func newRedactor(initial ...string) *redactor {
	r := &redactor{}
	for _, s := range initial {
		r.Add(s)
	}
	return r
}

func (r *redactor) Add(secret string) {
	if len(secret) < 8 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, existing := range r.secrets {
		if existing == secret {
			return
		}
	}
	r.secrets = append(r.secrets, secret)
}

func (r *redactor) Scrub(s string) string {
	if s == "" {
		return ""
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, secret := range r.secrets {
		s = strings.ReplaceAll(s, secret, "[redacted]")
	}
	return s
}

func (r *redactor) MaxLen() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	m := 0
	for _, s := range r.secrets {
		if len(s) > m {
			m = len(s)
		}
	}
	return m
}

func (r *redactor) Clear() {
	r.mu.Lock()
	defer r.mu.Unlock()
	clear(r.secrets)
	r.secrets = nil
}

// truncateUTF8 cuts s to at most maxBytes without splitting a UTF-8 rune.
func truncateUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

// tailUTF8 keeps at most the last maxBytes bytes of s without splitting a UTF-8 rune.
func tailUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	start := len(s) - maxBytes
	for start < len(s) && !utf8.RuneStart(s[start]) {
		start++
	}
	return s[start:]
}

// singleLine collapses whitespace and strips control characters for titles and details.
func singleLine(s string, maxBytes int) string {
	var b strings.Builder
	b.Grow(min(len(s), maxBytes))
	space := false
	for _, r := range s {
		if r < 0x20 || r == 0x7f || r == ' ' || r == '\t' {
			space = b.Len() > 0
			continue
		}
		if space {
			if b.Len()+1 > maxBytes {
				break
			}
			b.WriteByte(' ')
			space = false
		}
		if b.Len()+utf8.RuneLen(r) > maxBytes {
			break
		}
		b.WriteRune(r)
	}
	return b.String()
}
