package service

import (
	"cmp"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/emresimseeek/kura/internal/config"
	"github.com/emresimseeek/kura/internal/leak"
	"github.com/emresimseeek/kura/internal/store"
)

const (
	selfErrorQueueSize = 64
	selfErrorBackoff   = time.Minute
	selfErrorStackMax  = 4 << 10
	selfErrorDetailMax = 2 << 10
)

type selfErrorGuardKey struct{}

func withSelfErrorGuard(ctx context.Context) context.Context {
	return context.WithValue(ctx, selfErrorGuardKey{}, true)
}

func isSelfErrorGuarded(ctx context.Context) bool {
	return ctx != nil && ctx.Value(selfErrorGuardKey{}) != nil
}

// SelfError is a Kura server, runner, or update error candidate for the
// instance's configured receiving project.
type SelfError struct {
	Source        string
	Title         string
	Detail        string
	Task          string
	Tool          string
	Path          string
	Stack         string
	Ping          *bool
	Program       string
	RunnerVersion string
	Version       string
	At            time.Time
}

type selfErrorScrubber struct {
	secrets      []string
	hostSet      map[string]bool
	singleHostRe *regexp.Regexp
	nameRes      []*regexp.Regexp
}

type selfErrors struct {
	ch           chan SelfError
	scrubber     selfErrorScrubber
	mu           sync.Mutex
	backoffUntil time.Time
}

func newSelfErrors(cfg config.Config) selfErrors {
	return selfErrors{
		ch:       make(chan SelfError, selfErrorQueueSize),
		scrubber: collectConfigScrubber(cfg),
	}
}

var selfSafeNames = map[string]bool{
	"kura": true, "server": true, "runner": true, "update": true,
	"error": true, "failed": true, "postgres": true, "postgresql": true,
	"default": true, "admin": true, "public": true, "main": true,
	"root": true, "user": true, "host": true, "database": true,
	"backup": true, "files": true, "data": true, "mail": true,
}

func parseLibpqDSN(raw string) map[string]string {
	if strings.Contains(raw, "://") || !strings.Contains(raw, "=") {
		return nil
	}
	out := map[string]string{}
	i := 0
	for i < len(raw) {
		for i < len(raw) && unicode.IsSpace(rune(raw[i])) {
			i++
		}
		eq := strings.IndexByte(raw[i:], '=')
		if eq <= 0 {
			break
		}
		key := strings.ToLower(strings.TrimSpace(raw[i : i+eq]))
		i += eq + 1
		var val strings.Builder
		if i < len(raw) && raw[i] == '\'' {
			i++
			for i < len(raw) && raw[i] != '\'' {
				if raw[i] == '\\' && i+1 < len(raw) {
					i++
				}
				val.WriteByte(raw[i])
				i++
			}
			if i < len(raw) && raw[i] == '\'' {
				i++
			}
		} else {
			for i < len(raw) && !unicode.IsSpace(rune(raw[i])) {
				val.WriteByte(raw[i])
				i++
			}
		}
		if key != "" && val.Len() > 0 {
			out[key] = val.String()
		}
	}
	return out
}

func collectConfigScrubber(cfg config.Config) selfErrorScrubber {
	return collectConfigScrubberWith(cfg, nil, nil)
}

func collectConfigScrubberWith(cfg config.Config, extraSecrets, extraURLs []string) selfErrorScrubber {
	seenSecrets := map[string]bool{}
	seenHosts := map[string]bool{}
	seenNames := map[string]bool{}
	var secrets, names, singleHosts []string

	addSecret := func(v string) {
		v = strings.TrimSpace(v)
		if len(v) < 8 || seenSecrets[v] {
			return
		}
		seenSecrets[v] = true
		secrets = append(secrets, v)
	}
	addHost := func(raw string) {
		h := strings.TrimSpace(strings.ToLower(raw))
		h = strings.TrimPrefix(h, "[")
		h = strings.TrimSuffix(h, "]")
		h = strings.TrimSuffix(h, ".")
		if h == "" || strings.HasPrefix(h, "/") || h == "localhost" {
			return
		}
		if hp, ok := splitHostPortToken(h); ok {
			h = hp
		}
		if _, err := netip.ParseAddr(h); err == nil {
			return
		}
		if seenHosts[h] {
			return
		}
		seenHosts[h] = true
		if !strings.Contains(h, ".") {
			singleHosts = append(singleHosts, h)
		}
	}
	addName := func(raw string) {
		v := strings.TrimSpace(raw)
		low := strings.ToLower(v)
		if len(v) < 4 || selfSafeNames[low] || seenNames[low] {
			return
		}
		seenNames[low] = true
		names = append(names, v)
	}
	addURL := func(raw string, captureAuthAndPath bool) {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return
		}
		if captureAuthAndPath {
			addSecret(raw)
		}
		if u, err := url.Parse(raw); err == nil && u.Scheme != "" {
			if u.Hostname() != "" {
				for part := range strings.SplitSeq(u.Hostname(), ",") {
					addHost(part)
				}
			}
			for part := range strings.SplitSeq(u.Query().Get("host"), ",") {
				addHost(part)
			}
			if captureAuthAndPath {
				if u.User != nil {
					addName(u.User.Username())
					if pw, ok := u.User.Password(); ok {
						addSecret(pw)
						if enc := url.QueryEscape(pw); enc != pw {
							addSecret(enc)
						}
					}
				}
				if db := strings.TrimPrefix(u.Path, "/"); db != "" && !strings.Contains(db, "/") {
					if dec, err := url.PathUnescape(db); err == nil {
						addName(dec)
					} else {
						addName(db)
					}
				}
			}
			return
		}
		if captureAuthAndPath {
			if kv := parseLibpqDSN(raw); len(kv) > 0 {
				addSecret(kv["password"])
				for part := range strings.SplitSeq(kv["host"], ",") {
					addHost(part)
				}
				addName(kv["user"])
				addName(kv["dbname"])
			}
		}
	}

	if len(cfg.SecretKey) > 0 {
		addSecret(hex.EncodeToString(cfg.SecretKey))
	}
	addURL(cfg.DatabaseURL, true)
	addURL(cfg.SMTPURL, true)
	if _, domain, ok := strings.Cut(cfg.SMTPFrom, "@"); ok {
		addHost(strings.TrimRight(domain, "> "))
	}
	addSecret(cfg.Google.ClientSecret)
	addSecret(cfg.GitHub.ClientSecret)
	addSecret(cfg.OIDC.ClientSecret)
	addURL(cfg.OIDC.Issuer, false)
	addURL(cfg.S3.Endpoint, false)
	addName(cfg.S3.Bucket)
	addSecret(cfg.S3.AccessKeyID)
	addSecret(cfg.S3.SecretAccessKey)
	addURL(cfg.BackupS3.Endpoint, false)
	addName(cfg.BackupS3.Bucket)
	addSecret(cfg.BackupS3.AccessKeyID)
	addSecret(cfg.BackupS3.SecretAccessKey)
	addURL(cfg.BaseURL, false)
	for _, secret := range extraSecrets {
		addSecret(secret)
	}
	for _, rawURL := range extraURLs {
		addURL(rawURL, false)
	}

	slices.SortFunc(secrets, func(a, b string) int { return cmp.Compare(len(b), len(a)) })
	slices.SortFunc(names, func(a, b string) int { return cmp.Compare(len(b), len(a)) })
	slices.SortFunc(singleHosts, func(a, b string) int { return cmp.Compare(len(b), len(a)) })

	nameRes := make([]*regexp.Regexp, 0, len(names))
	for _, n := range names {
		nameRes = append(nameRes, regexp.MustCompile(`(?i)\b`+regexp.QuoteMeta(n)+`\b`))
	}
	var singleHostRe *regexp.Regexp
	if len(singleHosts) > 0 {
		quoted := make([]string, len(singleHosts))
		for i, h := range singleHosts {
			quoted[i] = regexp.QuoteMeta(h)
		}
		singleHostRe = regexp.MustCompile(`(?i)(\()(?:` + strings.Join(quoted, "|") + `)(\))`)
	}
	return selfErrorScrubber{
		secrets:      secrets,
		hostSet:      seenHosts,
		singleHostRe: singleHostRe,
		nameRes:      nameRes,
	}
}

var (
	selfBearerRe    = regexp.MustCompile(`(?i)\b(bearer|basic)\s+[A-Za-z0-9._~+/=-]+`)
	selfURLRe       = regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://[^\s"'<>()]+`)
	selfEmailRe     = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)
	selfConnKVRe    = regexp.MustCompile("(?i)\\b(user|username|database|dbname|host|hostname)=(\"[^\"]*\"|'[^']*'|[^\\s`\"',;)]+)")
	selfSQLNameRe   = regexp.MustCompile(`(?i)\b(database|role|user)\s+("[^"]+"|'[^']+')`)
	selfLookupRe    = regexp.MustCompile("(?i)\\b(lookup\\s+)([^\\s:,\"'()\\[\\]`]+)(:\\d{1,5})?")
	selfIPv6BrackRe = regexp.MustCompile(`\[[0-9a-fA-F:]*:[0-9a-fA-F:]*\](?::\d{1,5})?`)
	selfHomePathRe  = regexp.MustCompile(`(/(?:home|Users)/)[^/\s"':]+`)
	selfKuraTokenRe = regexp.MustCompile(`\bkura_[A-Za-z0-9_-]{12,}`)
	selfIssueKeyRe  = regexp.MustCompile(`\b([A-Z][A-Z0-9]{1,9})-([0-9]+)\b`)
	selfISOTimeRe   = regexp.MustCompile(`\d{4}-\d{2}-\d{2}[tT ]\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:[zZ]|[+-]\d{2}:?\d{2})?`)
	selfDurationRe  = regexp.MustCompile(`\b\d+(?:\.\d+)?(?:ns|µs|us|ms|s|m|h)\b`)
	selfOpaqueIDRe  = regexp.MustCompile(`\b[A-Za-z0-9][A-Za-z0-9_-]{7,}\b`)
	selfStackArgsRe = regexp.MustCompile(`\([^()]*\)$`)
	selfTokenSpanRe = regexp.MustCompile("[^\\s\"'(,)\\[\\];=<>`]+")
	selfNonHostTLDs = map[string]bool{
		"go": true, "sql": true, "ts": true, "tsx": true, "js": true, "jsx": true,
		"mjs": true, "cjs": true, "json": true, "yaml": true, "yml": true, "toml": true,
		"md": true, "txt": true, "sh": true, "css": true, "html": true, "htm": true,
		"xml": true, "gz": true, "tar": true, "zip": true, "png": true, "jpg": true,
		"jpeg": true, "gif": true, "svg": true, "webp": true, "pdf": true, "pem": true,
		"key": true, "crt": true, "cer": true, "db": true, "sqlite": true, "log": true,
		"tmp": true, "bak": true, "env": true, "mod": true, "sum": true, "lock": true,
		"exe": true, "bin": true, "so": true, "wasm": true, "csv": true, "ini": true,
		"cfg": true, "conf": true, "pid": true, "sock": true, "out": true, "err": true,
		"patch": true, "diff": true,
	}
	selfKnownCodePre = map[string]bool{
		"UTF": true, "SHA": true, "ISO": true, "RFC": true,
		"TLS": true, "AES": true, "RSA": true, "MD": true, "EC": true,
	}
	selfDynamicPathSegs = map[string]bool{
		"w": true, "p": true, "i": true, "s": true,
		"issue": true, "issues": true, "projects": true, "workspaces": true,
		"spaces": true, "pages": true, "users": true, "jobs": true,
		"runners": true, "error-sources": true, "invitations": true,
		"calendar": true, "uploads": true, "downloads": true, "errors": true,
		"webhook": true, "env": true,
	}
)

func replaceSelfTokens(s string, fn func(tok string) string) string {
	matches := selfTokenSpanRe.FindAllStringIndex(s, -1)
	if len(matches) == 0 {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	last := 0
	for _, m := range matches {
		start, end := m[0], m[1]
		b.WriteString(s[last:start])
		tok := s[start:end]
		if strings.HasSuffix(tok, "-") && end < len(s) && s[end] == '>' {
			b.WriteString(fn(tok[:len(tok)-1]))
			b.WriteByte('-')
		} else {
			b.WriteString(fn(tok))
		}
		last = end
	}
	b.WriteString(s[last:])
	return b.String()
}

func scrubIPTokens(s string) string {
	return replaceSelfTokens(s, func(tok string) string {
		trimmed := strings.TrimRight(tok, ".:,")
		suffix := tok[len(trimmed):]
		if trimmed == "" || (!strings.Contains(trimmed, ".") && !strings.Contains(trimmed, ":")) {
			return tok
		}
		if _, err := netip.ParseAddr(trimmed); err == nil {
			return "[addr]" + suffix
		}
		if _, err := netip.ParseAddrPort(trimmed); err == nil {
			return "[addr]" + suffix
		}
		return tok
	})
}

func splitHostPortToken(s string) (string, bool) {
	if strings.Count(s, ":") != 1 {
		return s, false
	}
	host, portStr, ok := strings.Cut(s, ":")
	if !ok || host == "" || portStr == "" || len(portStr) > 5 {
		return s, false
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return s, false
	}
	return host, true
}

func isBareHost(host string) bool {
	if !strings.Contains(host, ".") || strings.ContainsAny(host, `/\@_`) {
		return false
	}
	labels := strings.Split(host, ".")
	if len(labels) < 2 {
		return false
	}
	for i, lbl := range labels {
		if lbl == "" || len(lbl) > 63 || lbl[0] == '-' || lbl[len(lbl)-1] == '-' {
			return false
		}
		for _, r := range lbl {
			isLower := r >= 'a' && r <= 'z'
			isDigit := r >= '0' && r <= '9'
			if i == len(labels)-1 {
				if !isLower {
					return false
				}
			} else if !isLower && !isDigit && r != '-' {
				return false
			}
		}
	}
	tld := labels[len(labels)-1]
	return len(tld) >= 2 && len(tld) <= 24 && !selfNonHostTLDs[tld]
}

func scrubHostTokens(s string, sc selfErrorScrubber) string {
	return replaceSelfTokens(s, func(tok string) string {
		trimmed := strings.TrimRight(tok, ".:,")
		suffix := tok[len(trimmed):]
		if trimmed == "" || strings.ContainsAny(trimmed, `/\@`) {
			return tok
		}
		host, hasPort := splitHostPortToken(trimmed)
		host = strings.TrimPrefix(host, "*.")
		if host == "" {
			return tok
		}
		lower := strings.ToLower(host)
		if sc.hostSet[lower] && (strings.Contains(lower, ".") || hasPort) {
			return "[host]" + suffix
		}
		if isBareHost(host) {
			return "[host]" + suffix
		}
		return tok
	})
}

func scrubSelfErrorText(s string, sc selfErrorScrubber) string {
	if s == "" {
		return ""
	}
	s = selfURLRe.ReplaceAllString(s, "[url]")
	for _, secret := range sc.secrets {
		s = strings.ReplaceAll(s, secret, "[redacted]")
	}
	s = leak.Scrub(s)
	s = selfBearerRe.ReplaceAllString(s, "$1 [redacted]")
	s = selfEmailRe.ReplaceAllString(s, "[email]")
	s = selfConnKVRe.ReplaceAllStringFunc(s, func(match string) string {
		key, val, ok := strings.Cut(match, "=")
		if !ok || strings.HasPrefix(val, "[") {
			return match
		}
		lowKey := strings.ToLower(key)
		if lowKey == "host" || lowKey == "hostname" {
			return key + "=[host]"
		}
		return key + "=[redacted]"
	})
	s = selfSQLNameRe.ReplaceAllStringFunc(s, func(match string) string {
		idx := strings.IndexAny(match, `"'`)
		if idx < 0 {
			return match
		}
		q := match[idx : idx+1]
		return match[:idx] + q + "[redacted]" + q
	})
	s = selfLookupRe.ReplaceAllStringFunc(s, func(match string) string {
		parts := selfLookupRe.FindStringSubmatch(match)
		if len(parts) < 3 || strings.HasPrefix(parts[2], "[") {
			return match
		}
		return parts[1] + "[host]"
	})
	s = selfIPv6BrackRe.ReplaceAllString(s, "[addr]")
	s = scrubIPTokens(s)
	s = scrubHostTokens(s, sc)
	if sc.singleHostRe != nil {
		s = sc.singleHostRe.ReplaceAllString(s, "${1}[host]${2}")
	}
	for _, re := range sc.nameRes {
		s = re.ReplaceAllString(s, "[redacted]")
	}
	s = selfHomePathRe.ReplaceAllString(s, "${1}[redacted]")
	s = selfKuraTokenRe.ReplaceAllStringFunc(s, func(tok string) string {
		if strings.ContainsAny(tok, "0123456789") {
			return "[redacted]"
		}
		return tok
	})
	s = selfIssueKeyRe.ReplaceAllStringFunc(s, func(tok string) string {
		prefix, _, _ := strings.Cut(tok, "-")
		if selfKnownCodePre[prefix] {
			return tok
		}
		return "[key]"
	})
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r == '\n' || r == '\t' {
			b.WriteRune(r)
			continue
		}
		if unicode.IsControl(r) || (r >= 0x202A && r <= 0x202E) || (r >= 0x2066 && r <= 0x2069) || r == 0x200E || r == 0x200F || r == 0x061C {
			continue
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}

func scrubSelfErrorLine(s string, sc selfErrorScrubber, maxBytes int) string {
	s = scrubSelfErrorText(s, sc)
	if s == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(min(len(s), maxBytes))
	space := false
	for _, r := range s {
		if r == ' ' || r == '\t' || r == '\n' || r == '\r' {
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
		rl := utf8.RuneLen(r)
		if b.Len()+rl > maxBytes {
			break
		}
		b.WriteRune(r)
	}
	return b.String()
}

func scrubRoutePath(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if i := strings.IndexAny(raw, "?#"); i >= 0 {
		raw = raw[:i]
	}
	parts := strings.Split(raw, "/")
	for i := 1; i < len(parts); i++ {
		seg := parts[i]
		if seg == "" || seg == "..." {
			continue
		}
		prev := strings.ToLower(parts[i-1])
		if selfDynamicPathSegs[prev] || uuidRe.MatchString(seg) || isHexOrDigits(seg) {
			parts[i] = "#"
		}
	}
	return strings.Join(parts, "/")
}

func isHexOrDigits(s string) bool {
	if s == "" {
		return false
	}
	hasDigit := false
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9':
			hasDigit = true
		case (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F'):
		default:
			return false
		}
	}
	return hasDigit && (len(s) >= 7 || digitsOnly(s))
}

func digitsOnly(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return s != ""
}

func scrubPanicStack(raw string, sc selfErrorScrubber) (stack, topFrame string) {
	if raw == "" {
		return "", ""
	}
	lines := strings.Split(raw, "\n")
	var kept []string
	size := 0
	prevFunc := ""
	sawPanic := false
	fallbackFrame := ""
	for _, ln := range lines {
		t := strings.TrimSpace(ln)
		if t == "" || strings.HasPrefix(t, "goroutine ") || strings.HasPrefix(t, "runtime/debug.Stack") {
			continue
		}
		if strings.HasPrefix(t, "/") || strings.Contains(t, ".go:") {
			// Strip build/workspace absolute prefixes and pointer offset suffixes.
			loc := t
			if idx := strings.Index(loc, " "); idx >= 0 {
				loc = loc[:idx]
			}
			if idx := strings.Index(loc, "/kura/"); idx >= 0 {
				loc = loc[idx+len("/kura/"):]
			} else {
				segs := strings.Split(loc, "/")
				if len(segs) > 3 {
					loc = strings.Join(segs[len(segs)-3:], "/")
				}
			}
			isRecoverOrRuntime := strings.HasPrefix(prevFunc, "runtime.") ||
				strings.HasPrefix(prevFunc, "runtime/") ||
				strings.HasPrefix(prevFunc, "panic(") ||
				strings.HasPrefix(prevFunc, "net/http.") ||
				strings.Contains(loc, "middleware.go:") ||
				strings.Contains(loc, "runtime/panic.go:")
			if prevFunc != "" && !isRecoverOrRuntime {
				if sawPanic {
					if topFrame == "" {
						topFrame = prevFunc
					}
				} else if fallbackFrame == "" {
					fallbackFrame = prevFunc
				}
			}
			entry := "\t" + loc
			if size+len(entry)+1 > selfErrorStackMax {
				break
			}
			kept = append(kept, entry)
			size += len(entry) + 1
			continue
		}
		cleanFunc := selfStackArgsRe.ReplaceAllString(t, "(...)")
		if strings.HasPrefix(cleanFunc, "panic(") {
			sawPanic = true
		}
		prevFunc = cleanFunc
		if size+len(cleanFunc)+1 > selfErrorStackMax {
			break
		}
		kept = append(kept, cleanFunc)
		size += len(cleanFunc) + 1
	}
	if !sawPanic {
		topFrame = fallbackFrame
	}
	return scrubSelfErrorText(strings.Join(kept, "\n"), sc), scrubSelfErrorLine(topFrame, sc, 200)
}

func normalizeErrorVersion(raw string) string {
	s := fromSource.ReplaceAllString(strings.TrimSpace(raw), "")
	if s == "" {
		return ""
	}
	trimmed := strings.TrimPrefix(s, "v")
	if isVersionTag(trimmed) {
		return trimmed
	}
	return cutRunes(s, 64)
}

func isNewerErrorVersion(prev, next string) bool {
	p := normalizeErrorVersion(prev)
	n := normalizeErrorVersion(next)
	if n == "" {
		return false
	}
	vp, okP := parseVersion(p)
	vn, okN := parseVersion(n)
	if okP && okN {
		return vp.compare(vn) < 0
	}
	return !okP && okN
}

func shouldAdvanceErrorVersion(prev, next string) bool {
	n := normalizeErrorVersion(next)
	if n == "" {
		return false
	}
	if strings.TrimSpace(prev) == "" {
		return true
	}
	return isNewerErrorVersion(prev, n)
}

func isOpaqueID(tok string) bool {
	hasSep := strings.ContainsAny(tok, "_-")
	for _, seg := range strings.FieldsFunc(tok, func(r rune) bool { return r == '_' || r == '-' }) {
		if len(seg) < 6 {
			continue
		}
		hasLetter, hasDigit := false, false
		digitsAfterLetters := true
		sawDigit := false
		hasUpper := false
		for _, r := range seg {
			switch {
			case r >= '0' && r <= '9':
				hasDigit = true
				sawDigit = true
			case r >= 'A' && r <= 'Z':
				hasLetter = true
				hasUpper = true
				if sawDigit {
					digitsAfterLetters = false
				}
			case r >= 'a' && r <= 'z':
				hasLetter = true
				if sawDigit {
					digitsAfterLetters = false
				}
			}
		}
		if !hasLetter || !hasDigit {
			continue
		}
		if len(seg) >= 8 && (!digitsAfterLetters || hasUpper || hasSep) {
			return true
		}
		if hasSep && !digitsAfterLetters {
			return true
		}
	}
	return false
}

func classifyRunnerRepoDetail(low string) (string, bool) {
	switch {
	case strings.HasPrefix(low, "repository or worktree metadata was altered"):
		return "repository or worktree metadata was altered", true
	case strings.HasPrefix(low, "remote branch moved"):
		return "remote branch moved", true
	case strings.HasPrefix(low, "push rejected"):
		return "push rejected", true
	case strings.HasPrefix(low, "merge conflicts"):
		return "merge conflicts", true
	case strings.HasPrefix(low, "remote unreachable"):
		return "remote unreachable", true
	case strings.HasPrefix(low, "remote branch disappeared before fetch"):
		return "remote branch disappeared before fetch", true
	case strings.HasPrefix(low, "could not fetch review commit"):
		return "could not fetch review commit", true
	case strings.HasPrefix(low, "invalid repository or branch name"):
		return "invalid repository or branch name", true
	case strings.HasPrefix(low, "invalid clone url"):
		return "invalid clone URL", true
	case strings.HasPrefix(low, "invalid git token"):
		return "invalid git token", true
	default:
		return "", false
	}
}

var runnerProgramNames = []string{
	"claude code",
	"codex",
	"antigravity",
	"opencode",
}

var runnerServerErrorCodes = map[string]bool{
	"agent_paused":         true,
	"artifact_invalid":     true,
	"bad_key":              true,
	"branch_merged":        true,
	"busy":                 true,
	"canceled":             true,
	"database_unavailable": true,
	"expired":              true,
	"forbidden":            true,
	"git_account_gone":     true,
	"git_down":             true,
	"git_limited":          true,
	"git_missing":          true,
	"git_no_access":        true,
	"git_permissions":      true,
	"git_refused":          true,
	"git_sign_in":          true,
	"internal":             true,
	"invalid":              true,
	"job_running":          true,
	"limit_reached":        true,
	"no_space":             true,
	"not_connected":        true,
	"not_found":            true,
	"not_ready":            true,
	"rate_limited":         true,
	"redirect":             true,
	"replaced":             true,
	"repo_required":        true,
	"stopped":              true,
	"too_large":            true,
	"unauthenticated":      true,
	"wrong_state":          true,
}

func stripRunnerProgramPrefix(low string) (string, bool) {
	for _, name := range runnerProgramNames {
		if rest, ok := strings.CutPrefix(low, name+" "); ok {
			return rest, true
		}
	}
	return "", false
}

// isRunnerSessionFullDetail mirrors internal/runner/program.isSessionFullText
// on lowercased failure detail text.
func isRunnerSessionFullDetail(low string) bool {
	switch {
	case strings.Contains(low, "prompt is too long"),
		strings.Contains(low, "prompt_too_long"),
		strings.Contains(low, "context_length_exceeded"),
		strings.Contains(low, "context_window_exceeded"),
		strings.Contains(low, "context window exceeded"),
		strings.Contains(low, "contextwindowexceeded"),
		strings.Contains(low, "maximum context length"),
		strings.Contains(low, "input is too long"),
		strings.Contains(low, "input token count exceeds"),
		strings.Contains(low, "exceeds the maximum number of tokens"),
		strings.Contains(low, "exceeds the context window"):
		return true
	default:
		return false
	}
}

func parseExactInt(s string, minVal, maxVal int64, allowNeg bool) (int64, bool) {
	if s == "" {
		return 0, false
	}
	digits := s
	if strings.HasPrefix(s, "-") {
		if !allowNeg {
			return 0, false
		}
		digits = s[1:]
		if digits == "" {
			return 0, false
		}
	}
	for i := range len(digits) {
		if digits[i] < '0' || digits[i] > '9' {
			return 0, false
		}
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n < minVal || n > maxVal || strconv.FormatInt(n, 10) != s {
		return 0, false
	}
	return n, true
}

func classifyRunnerServerAnswer(low string) (string, bool) {
	rest, ok := strings.CutPrefix(low, "server answered ")
	if !ok {
		return "", false
	}
	statusStr, tail, hasSpace := strings.Cut(rest, " ")
	status, ok := parseExactInt(statusStr, 100, 599, false)
	if !ok {
		return "", false
	}
	fixed := "server answered " + strconv.FormatInt(status, 10)
	if !hasSpace {
		return fixed, true
	}
	code, _, _ := strings.Cut(tail, ":")
	if code == "" || strings.ContainsAny(code, " \t") {
		return "", false
	}
	if runnerServerErrorCodes[code] {
		return fixed + " " + code, true
	}
	return fixed, true
}

func classifyRunnerProgramError(low string) (string, bool) {
	if isRunnerSessionFullDetail(low) {
		return "context window exceeded", true
	}
	if rest, ok := stripRunnerProgramPrefix(low); ok {
		switch {
		case strings.HasPrefix(rest, "initialize: "):
			return "program initialize failed", true
		case strings.HasPrefix(rest, "session/new: "):
			return "program session start failed", true
		case strings.HasPrefix(rest, "session/resume: "), strings.HasPrefix(rest, "session/load: "):
			return "program session resume failed", true
		case strings.HasPrefix(rest, "session/prompt: "):
			return "program prompt failed", true
		case strings.HasPrefix(rest, `rejected model "`):
			return "program rejected model", true
		case rest == "does not support resuming sessions":
			return "program does not support resuming sessions", true
		case strings.HasPrefix(rest, "does not support http mcp and "):
			return "program does not support HTTP MCP", true
		case rest == "session/new returned empty session id",
			rest == "session/resume returned empty session id",
			rest == "session/load returned empty session id":
			return "program returned empty session id", true
		}
	}
	if rest, ok := strings.CutPrefix(low, "rpc error "); ok {
		code, _, hasColon := strings.Cut(rest, ":")
		if !hasColon {
			code = rest
		}
		if n, valid := parseExactInt(code, math.MinInt32, math.MaxInt32, true); valid {
			return "program rpc error " + strconv.FormatInt(n, 10), true
		}
	}
	if low == "program output line exceeds maximum length" || strings.HasPrefix(low, "program output line exceeds maximum length (") {
		return "program output line too long", true
	}
	if code, ok := strings.CutPrefix(low, "exit status "); ok {
		if _, valid := parseExactInt(code, 0, math.MaxInt32, false); valid {
			return "program exited with an error", true
		}
	}
	if sig, ok := strings.CutPrefix(low, "signal: "); ok && strings.TrimSpace(sig) != "" {
		return "program exited with an error", true
	}
	return "", false
}

func classifyRunnerJobDetail(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	low := strings.ToLower(s)
	switch {
	case s == "The Kura tools were not reachable.":
		return "The Kura tools were not reachable."
	case strings.HasPrefix(low, "cannot create job directory"):
		return "cannot create job directory"
	case strings.HasPrefix(low, "cannot create work directory"):
		return "cannot create work directory"
	case strings.HasPrefix(low, "cannot lock job resources"):
		return "cannot lock job resources"
	case strings.HasPrefix(low, "program ") && strings.HasSuffix(low, " is not available on this runner"):
		return "program is not available on this runner"
	case strings.HasPrefix(low, "push rejected for workflow files ("):
		return "push rejected for workflow files"
	case low == "job mcp_url is empty":
		return "job mcp_url is empty"
	case low == "invalid job mcp_url":
		return "invalid job mcp_url"
	case low == "job mcp_url origin does not match runner server":
		return "job mcp_url origin does not match runner server"
	case low == "cancelled":
		return "cancelled"
	case low == "interrupted":
		return "interrupted"
	case low == "model refused request":
		return "model refused request"
	case low == "time limit reached":
		return "time limit reached"
	case strings.HasSuffix(low, " acp exited") || low == "codex app-server exited":
		return "program exited"
	}
	if cls, ok := classifyRunnerRepoDetail(low); ok {
		return cls
	}
	if cls, ok := classifyRunnerServerAnswer(low); ok {
		return cls
	}
	if cls, ok := classifyRunnerProgramError(low); ok {
		return cls
	}
	return ""
}

var runnerWorktreeExpectedRefusals = map[string]bool{
	"worktree not found on this runner":                                              true,
	"a job for this issue is running":                                                true,
	"worktree cleanup is already running":                                            true,
	"the worktree has more unpushed commits than were confirmed":                     true,
	"uncommitted changes remain in this worktree; only committed work can be pushed": true,
	"the worktree belongs to another repository than the push would go to":           true,
}

func isExpectedRunnerWorktreeRefusal(raw string) bool {
	return runnerWorktreeExpectedRefusals[strings.ToLower(strings.TrimSpace(raw))]
}

var runnerWorktreeFixedDetails = map[string]string{
	"more than one worktree matches this issue key and branch":                       "More than one worktree matches this issue key and branch",
	"worktree not found on this runner":                                              "Worktree not found on this runner",
	"a job for this issue is running":                                                "A job for this issue is running",
	"worktree cleanup is already running":                                            "Worktree cleanup is already running",
	"the worktree record is incomplete; confirm zero commits to discard":             "The worktree record is incomplete; confirm zero commits to discard",
	"the worktree has more unpushed commits than were confirmed":                     "The worktree has more unpushed commits than were confirmed",
	"worktree record is missing or incomplete; only discard is possible":             "Worktree record is missing or incomplete; only discard is possible",
	"uncommitted changes remain in this worktree; only committed work can be pushed": "Uncommitted changes remain in this worktree; only committed work can be pushed",
	"the worktree belongs to another repository than the push would go to":           "The worktree belongs to another repository than the push would go to",
	"invalid push token":      "Invalid push token",
	"unknown worktree action": "Unknown worktree action",
}

func classifyRunnerWorktreeDetail(raw string) string {
	low := strings.ToLower(strings.TrimSpace(raw))
	if low == "" {
		return ""
	}
	if fixed, ok := runnerWorktreeFixedDetails[low]; ok {
		return fixed
	}
	if cls, ok := classifyRunnerRepoDetail(low); ok {
		return cls
	}
	return ""
}

var runnerGitActionExpectedRefusals = map[string]bool{
	"server answered 409 wrong_state: the issue is not open for automated updates":         true,
	"server answered 409 wrong_state: the pull request is closed or from a fork":           true,
	"server answered 409 wrong_state: the pull request moved since this action was queued": true,
}

func isExpectedRunnerGitActionRefusal(raw string) bool {
	return runnerGitActionExpectedRefusals[strings.ToLower(strings.TrimSpace(raw))]
}

var runnerGitActionFixedDetails = map[string]string{
	"unknown git action":                   "unknown git action",
	"invalid read token":                   "invalid read token",
	"push token callback is required":      "push token callback is required",
	"unexpected merge-tree result":         "unexpected merge-tree result",
	"unexpected merge commit id":           "unexpected merge commit id",
	"remote branch was not found":          "remote branch was not found",
	"remote branch moved since last check": "remote branch moved since last check",
	"remote branch moved before push":      "remote branch moved before push",
	"runner stopped sending requests after repeated 401/403 answers from something in front of kura": "runner stopped sending requests after repeated 401/403 answers from something in front of Kura",
}

var runnerGitActionVerbs = []string{
	"rev-parse",
	"init",
	"merge-base",
	"merge-tree",
	"commit-tree",
	"fetch",
	"push",
}

func classifyRunnerGitVerb(low string) (string, bool) {
	if strings.HasPrefix(low, "git not found:") {
		return "git not found", true
	}
	rest, ok := strings.CutPrefix(low, "git ")
	if !ok {
		return "", false
	}
	for _, verb := range runnerGitActionVerbs {
		after, ok := strings.CutPrefix(rest, verb+":")
		if !ok {
			continue
		}
		after = strings.TrimSpace(after)
		if verb == "merge-tree" {
			if strings.HasPrefix(after, "git not found:") {
				return "git not found", true
			}
			if after == "context deadline exceeded" ||
				after == "git merge-tree: context deadline exceeded" ||
				strings.HasPrefix(after, "git merge-tree: context deadline exceeded:") {
				return "git merge-tree timed out", true
			}
			if after == "context canceled" ||
				after == "git merge-tree: context canceled" ||
				strings.HasPrefix(after, "git merge-tree: context canceled:") {
				return "git merge-tree canceled", true
			}
			return "git merge-tree failed", true
		}
		switch after {
		case "context deadline exceeded":
			return "git " + verb + " timed out", true
		case "context canceled":
			return "git " + verb + " canceled", true
		default:
			return "git " + verb + " failed", true
		}
	}
	return "", false
}

func classifyRunnerProxyAnswer(low string) (string, bool) {
	rest, ok := strings.CutPrefix(low, "something in front of kura answered ")
	if !ok {
		return "", false
	}
	statusStr, tail, hasComma := strings.Cut(rest, ",")
	if hasComma && !strings.HasPrefix(tail, " not kura itself") {
		return "", false
	}
	status, ok := parseExactInt(statusStr, 100, 599, false)
	if !ok {
		return "", false
	}
	return "something in front of Kura answered " + strconv.FormatInt(status, 10), true
}

func cutHTTPPostPrefix(low string) (string, bool) {
	if rest, ok := strings.CutPrefix(low, `post "http://`); ok {
		return rest, true
	}
	return strings.CutPrefix(low, `post "https://`)
}

func classifyRunnerGitActionRequestError(low string) (string, bool) {
	if rest, ok := cutHTTPPostPrefix(low); ok {
		_, tail, hasSep := strings.Cut(rest, `": `)
		if !hasSep {
			return "", false
		}
		if tail == "context deadline exceeded" || strings.HasPrefix(tail, "context deadline exceeded (") {
			return "server request timed out", true
		}
		if tail == "context canceled" {
			return "server request canceled", true
		}
		return "server request failed", true
	}
	if low == "context deadline exceeded" || strings.HasPrefix(low, "context deadline exceeded (") {
		return "server request timed out", true
	}
	if low == "context canceled" {
		return "server request canceled", true
	}
	if low == "unexpected eof" {
		return "server response truncated", true
	}
	if strings.HasPrefix(low, "read tcp ") || strings.HasPrefix(low, "read tcp4 ") || strings.HasPrefix(low, "read tcp6 ") {
		if _, _, ok := strings.Cut(low, ": "); ok {
			if strings.HasSuffix(low, ": i/o timeout") {
				return "server request timed out", true
			}
			return "server response read failed", true
		}
	}
	return "", false
}

var runnerGitActionFSSuffixes = []string{
	"no space left on device",
	"disk quota exceeded",
	"permission denied",
	"read-only file system",
	"too many open files",
	"too many open files in system",
	"input/output error",
	"operation not permitted",
	"directory not empty",
	"invalid cross-device link",
	"file exists",
	"no such file or directory",
	"not a directory",
	"is a directory",
	"file name too long",
}

func classifyRunnerGitActionFSError(low string) (string, bool) {
	for _, suffix := range runnerGitActionFSSuffixes {
		if low == suffix || strings.HasSuffix(low, ": "+suffix) {
			return suffix, true
		}
	}
	return "", false
}

func classifyRunnerGitActionDetail(raw string) string {
	low := strings.ToLower(strings.TrimSpace(raw))
	if low == "" {
		return ""
	}
	if fixed, ok := runnerGitActionFixedDetails[low]; ok {
		return fixed
	}
	if cls, ok := classifyRunnerGitVerb(low); ok {
		return cls
	}
	if strings.HasPrefix(low, "unexpected commit id for ") {
		return "unexpected commit id"
	}
	if strings.HasPrefix(low, `default branch "`) && strings.HasSuffix(low, `" not found on remote`) {
		return "default branch not found on remote"
	}
	if cls, ok := classifyRunnerRepoDetail(low); ok {
		return cls
	}
	if cls, ok := classifyRunnerServerAnswer(low); ok {
		return cls
	}
	if cls, ok := classifyRunnerProxyAnswer(low); ok {
		return cls
	}
	if rest, ok := strings.CutPrefix(low, "invalid response from /git-actions/"); ok {
		if _, _, ok := strings.Cut(rest, "/git: "); ok {
			return "invalid response from server"
		}
	}
	if cls, ok := classifyRunnerGitActionRequestError(low); ok {
		return cls
	}
	if cls, ok := classifyRunnerGitActionFSError(low); ok {
		return cls
	}
	return ""
}

func selfErrorFingerprint(ev SelfError, topFrame string, sc selfErrorScrubber) string {
	source := firstNonEmpty(strings.TrimSpace(ev.Source), "server")
	var parts []string
	parts = append(parts, source, ev.Title)
	if source != "update" {
		if ev.Task != "" {
			parts = append(parts, "task:"+ev.Task)
		}
		if ev.Tool != "" {
			parts = append(parts, "tool:"+ev.Tool)
		}
		if ev.Program != "" {
			parts = append(parts, "program:"+ev.Program)
		}
		if ev.Path != "" {
			parts = append(parts, "path:"+scrubRoutePath(ev.Path))
		}
		if ev.Detail != "" {
			parts = append(parts, "detail:"+ev.Detail)
		}
	}
	raw := scrubSelfErrorText(strings.Join(parts, "\n"), sc)
	raw = selfISOTimeRe.ReplaceAllString(raw, "[time]")
	raw = selfDurationRe.ReplaceAllString(raw, "[dur]")
	raw = selfIssueKeyRe.ReplaceAllString(raw, "[key]")
	raw = selfOpaqueIDRe.ReplaceAllStringFunc(raw, func(tok string) string {
		if isOpaqueID(tok) {
			return "#"
		}
		return tok
	})
	norm := normalizeErrorTitle(raw)
	if source != "update" && topFrame != "" {
		norm += "\nframe:" + strings.ToLower(scrubSelfErrorText(topFrame, sc))
	}
	return "self:" + sha256Hex(norm)
}

func formatSelfErrorTitle(ev SelfError, sc selfErrorScrubber) string {
	source := firstNonEmpty(strings.TrimSpace(ev.Source), "server")
	msg := scrubSelfErrorLine(ev.Title, sc, 200)
	if msg == "" {
		msg = "unexpected error"
	}
	var head strings.Builder
	fmt.Fprintf(&head, "Kura %s: %s", source, msg)
	if ev.Task != "" {
		if task := scrubSelfErrorLine(ev.Task, sc, 60); task != "" {
			fmt.Fprintf(&head, " (%s)", task)
		}
	} else if ev.Tool != "" {
		if tool := scrubSelfErrorLine(ev.Tool, sc, 60); tool != "" {
			fmt.Fprintf(&head, " (%s)", tool)
		}
	} else if ev.Program != "" {
		if prog := scrubSelfErrorLine(ev.Program, sc, 60); prog != "" {
			fmt.Fprintf(&head, " (%s)", prog)
		}
	}
	if ev.Detail != "" && source != "update" {
		if detail := scrubSelfErrorLine(ev.Detail, sc, 140); detail != "" {
			fmt.Fprintf(&head, ": %s", detail)
		}
	}
	return cutRunes(head.String(), maxErrorTitleRunes)
}

func formatSelfErrorBody(ev SelfError, version, stack string, sc selfErrorScrubber) (string, error) {
	source := firstNonEmpty(strings.TrimSpace(ev.Source), "server")
	var b strings.Builder
	if version != "" {
		fmt.Fprintf(&b, "Version: %s\n", scrubSelfErrorLine(version, sc, 64))
	}
	if ev.RunnerVersion != "" {
		fmt.Fprintf(&b, "Runner version: %s\n", scrubSelfErrorLine(ev.RunnerVersion, sc, 64))
	}
	if ev.Program != "" {
		fmt.Fprintf(&b, "Program: %s\n", scrubSelfErrorLine(ev.Program, sc, 64))
	}
	if ev.Task != "" {
		fmt.Fprintf(&b, "Task: %s\n", scrubSelfErrorLine(ev.Task, sc, 64))
	}
	if ev.Tool != "" {
		fmt.Fprintf(&b, "Tool: %s\n", scrubSelfErrorLine(ev.Tool, sc, 64))
	}
	if ev.Path != "" {
		fmt.Fprintf(&b, "Path: %s\n", scrubSelfErrorLine(scrubRoutePath(ev.Path), sc, 200))
	}
	if ev.Ping != nil {
		fmt.Fprintf(&b, "Ping: %t\n", *ev.Ping)
	}
	if ev.Detail != "" {
		detail := cutRunes(scrubSelfErrorText(ev.Detail, sc), selfErrorDetailMax)
		if detail != "" {
			fmt.Fprintf(&b, "Detail: %s\n", detail)
		}
	}
	if stack != "" {
		fmt.Fprintf(&b, "\nStack:\n%s", stack)
	}
	return formatErrorBody(strings.TrimSpace(b.String()), "", "error", selfErrorSourceName+" ("+source+")")
}

// ReportSelfError records one internal server, runner, or update error in the
// instance's configured receiving project when reporting is enabled.
func (s *Service) ReportSelfError(ctx context.Context, ev SelfError) (ErrorIngestResult, error) {
	if s == nil || s.DB == nil {
		return ErrorIngestResult{Status: "ignored"}, nil
	}
	if isSelfErrorGuarded(ctx) {
		return ErrorIngestResult{Status: "ignored"}, nil
	}
	ctx = withoutAction(withoutSubject(withSelfErrorGuard(ctx)))
	now := ev.At
	if now.IsZero() {
		now = s.clock()
	}
	ver := normalizeErrorVersion(firstNonEmpty(ev.Version, s.Version, "dev"))
	scrubber := s.selfErr.scrubber
	if extraSecrets, extraURLs := s.loadDBSSOForScrub(ctx); len(extraSecrets) > 0 || len(extraURLs) > 0 {
		scrubber = collectConfigScrubberWith(s.Cfg, extraSecrets, extraURLs)
	}
	stack, topFrame := scrubPanicStack(ev.Stack, scrubber)
	fp := selfErrorFingerprint(ev, topFrame, scrubber)
	title := formatSelfErrorTitle(ev, scrubber)
	desc, err := formatSelfErrorBody(ev, ver, stack, scrubber)
	if err != nil {
		return ErrorIngestResult{}, err
	}

	// Quick check outside any write lock so servers without reporting enabled do no writes.
	target, err := s.reportTarget(ctx, s.DB.Q())
	if err != nil {
		return ErrorIngestResult{}, err
	}
	if !target.Enabled {
		return ErrorIngestResult{Status: "ignored"}, nil
	}

	var out ErrorIngestResult
	err = s.DB.Tx(ctx, func(q *store.Q) error {
		if err := lockWork(ctx, q, target.Project.WorkspaceID, target.Project.ID); err != nil {
			return err
		}
		liveTarget, err := s.reportTarget(ctx, q)
		if err != nil {
			return err
		}
		if !liveTarget.Enabled || liveTarget.Project.ID != target.Project.ID {
			out = ErrorIngestResult{Status: "ignored"}
			return nil
		}
		sourceID, maxPerHour, err := ensureSelfErrorSource(ctx, q, liveTarget.Project.ID, now.UnixMilli())
		if err != nil {
			return err
		}
		out, err = s.recordErrorInTx(ctx, q, liveTarget.Project, errorTxInput{
			sourceID:    sourceID,
			maxPerHour:  maxPerHour,
			fingerprint: fp,
			title:       title,
			desc:        desc,
			level:       "error",
			version:     ver,
			now:         now.UnixMilli(),
			self:        &liveTarget,
		})
		return err
	})
	return out, err
}

func (s *Service) inSelfErrorBackoff() bool {
	s.selfErr.mu.Lock()
	defer s.selfErr.mu.Unlock()
	return s.clock().Before(s.selfErr.backoffUntil)
}

func (s *Service) tripSelfErrorBackoff() {
	s.selfErr.mu.Lock()
	s.selfErr.backoffUntil = s.clock().Add(selfErrorBackoff)
	s.selfErr.mu.Unlock()
}

func (s *Service) recordSelfErrorSafely(ctx context.Context, ev SelfError) {
	if s == nil || s.DB == nil || isSelfErrorGuarded(ctx) || s.inSelfErrorBackoff() {
		return
	}
	guardCtx := withSelfErrorGuard(ctx)
	defer func() {
		if v := recover(); v != nil {
			s.tripSelfErrorBackoff()
			if s.Log != nil {
				s.Log.WarnContext(guardCtx, "panic while reporting server error", "value", fmt.Sprint(v))
			}
		}
	}()
	if _, err := s.ReportSelfError(ctx, ev); err != nil {
		s.tripSelfErrorBackoff()
		if s.Log != nil {
			s.Log.WarnContext(guardCtx, "could not report server error", "err", err)
		}
	}
}

func (s *Service) enqueueSelfError(ev SelfError) {
	if s == nil || s.selfErr.ch == nil || s.inSelfErrorBackoff() {
		return
	}
	select {
	case s.selfErr.ch <- ev:
	default:
	}
}

// RunSelfErrorReporter drains queued ERROR log events until ctx is canceled.
// It runs in every server process so errors on any node become issues.
func (s *Service) RunSelfErrorReporter(ctx context.Context) {
	if s == nil || s.selfErr.ch == nil {
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case ev := <-s.selfErr.ch:
			if ctx.Err() != nil {
				return
			}
			s.recordSelfErrorSafely(ctx, ev)
		}
	}
}

// SelfErrorHandler wraps base so ERROR-level server log lines are forwarded
// asynchronously to the instance's receiving project without blocking or looping.
func (s *Service) SelfErrorHandler(base slog.Handler) slog.Handler {
	return &selfErrorHandler{s: s, base: base}
}

type selfErrorHandler struct {
	s      *Service
	base   slog.Handler
	attrs  []slog.Attr
	groups []string
}

func (h *selfErrorHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.base.Enabled(ctx, level) || level >= slog.LevelError
}

func (h *selfErrorHandler) Handle(ctx context.Context, r slog.Record) error {
	var baseErr error
	if h.base.Enabled(ctx, r.Level) {
		baseErr = h.base.Handle(ctx, r)
	}
	if r.Level < slog.LevelError || isSelfErrorGuarded(ctx) || strings.TrimSpace(r.Message) == "" {
		return baseErr
	}
	ev := SelfError{
		Source: "server",
		Title:  r.Message,
		At:     r.Time,
	}
	skip := false
	apply := func(a slog.Attr) {
		a.Value = a.Value.Resolve()
		switch a.Key {
		case "task":
			ev.Task = a.Value.String()
		case "tool":
			ev.Tool = a.Value.String()
		case "path":
			ev.Path = a.Value.String()
		case "stack":
			ev.Stack = a.Value.String()
		case "ping":
			if a.Value.Kind() == slog.KindBool {
				v := a.Value.Bool()
				ev.Ping = &v
			}
		case "err":
			if err, ok := a.Value.Any().(error); ok && err != nil {
				if errors.Is(err, context.Canceled) || store.Unreachable(err) {
					skip = true
					return
				}
				ev.Detail = err.Error()
			} else {
				ev.Detail = a.Value.String()
			}
		}
	}
	if len(h.groups) == 0 {
		for _, a := range h.attrs {
			apply(a)
			if skip {
				return baseErr
			}
		}
		r.Attrs(func(a slog.Attr) bool {
			apply(a)
			return !skip
		})
	}
	if skip {
		return baseErr
	}
	h.s.enqueueSelfError(ev)
	return baseErr
}

func (h *selfErrorHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	if len(attrs) == 0 {
		return h
	}
	nextAttrs := h.attrs
	if len(h.groups) == 0 {
		nextAttrs = append(slices.Clone(h.attrs), attrs...)
	}
	return &selfErrorHandler{
		s:      h.s,
		base:   h.base.WithAttrs(attrs),
		attrs:  nextAttrs,
		groups: h.groups,
	}
}

func (h *selfErrorHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	return &selfErrorHandler{
		s:      h.s,
		base:   h.base.WithGroup(name),
		attrs:  h.attrs,
		groups: append(slices.Clone(h.groups), name),
	}
}
