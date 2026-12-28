package service

import (
	"cmp"
	"context"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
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

type selfErrors struct {
	ch           chan SelfError
	secrets      []string
	mu           sync.Mutex
	backoffUntil time.Time
}

func newSelfErrors(cfg config.Config) selfErrors {
	return selfErrors{
		ch:      make(chan SelfError, selfErrorQueueSize),
		secrets: collectConfigSecrets(cfg),
	}
}

func collectConfigSecrets(cfg config.Config) []string {
	seen := map[string]bool{}
	var out []string
	add := func(v string) {
		v = strings.TrimSpace(v)
		if len(v) < 8 || seen[v] {
			return
		}
		seen[v] = true
		out = append(out, v)
	}
	addURL := func(raw string) {
		add(raw)
		if u, err := url.Parse(raw); err == nil && u.User != nil {
			if pw, ok := u.User.Password(); ok {
				add(pw)
				if enc := url.QueryEscape(pw); enc != pw {
					add(enc)
				}
			}
		}
	}
	if len(cfg.SecretKey) > 0 {
		add(hex.EncodeToString(cfg.SecretKey))
	}
	addURL(cfg.DatabaseURL)
	addURL(cfg.SMTPURL)
	add(cfg.Google.ClientSecret)
	add(cfg.GitHub.ClientSecret)
	add(cfg.OIDC.ClientSecret)
	add(cfg.S3.AccessKeyID)
	add(cfg.S3.SecretAccessKey)
	add(cfg.BackupS3.AccessKeyID)
	add(cfg.BackupS3.SecretAccessKey)
	if u, err := url.Parse(cfg.BaseURL); err == nil {
		host := strings.ToLower(u.Hostname())
		if len(host) >= 4 && host != "localhost" {
			if _, err := netip.ParseAddr(host); err != nil {
				add(host)
			}
		}
	}
	slices.SortFunc(out, func(a, b string) int { return cmp.Compare(len(b), len(a)) })
	return out
}

var (
	selfBearerRe     = regexp.MustCompile(`(?i)\b(bearer|basic)\s+[A-Za-z0-9._~+/=-]+`)
	selfURLRe        = regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://[^\s"'<>()]+`)
	selfEmailRe      = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)
	selfIPv6BrackRe  = regexp.MustCompile(`\[[0-9a-fA-F:]*:[0-9a-fA-F:]*\](?::\d{1,5})?`)
	selfHomePathRe   = regexp.MustCompile(`(/(?:home|Users)/)[^/\s"':]+`)
	selfKuraTokenRe  = regexp.MustCompile(`\bkura_[A-Za-z0-9_-]{12,}`)
	selfIssueKeyRe   = regexp.MustCompile(`\b([A-Z][A-Z0-9]{1,9})-([0-9]+)\b`)
	selfISOTimeRe    = regexp.MustCompile(`\d{4}-\d{2}-\d{2}[tT ]\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:[zZ]|[+-]\d{2}:?\d{2})?`)
	selfDurationRe   = regexp.MustCompile(`\b\d+(?:\.\d+)?(?:ns|µs|us|ms|s|m|h)\b`)
	selfStackArgsRe  = regexp.MustCompile(`\((?:0x[0-9a-fA-F]+|[^)]{0,80})\)`)
	selfTokenSpanRe  = regexp.MustCompile(`[^\s"'(,)[\];=<>]+`)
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
		"webhook": true,
	}
)

func scrubIPTokens(s string) string {
	return selfTokenSpanRe.ReplaceAllStringFunc(s, func(tok string) string {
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

func scrubSelfErrorText(s string, secrets []string) string {
	if s == "" {
		return ""
	}
	s = selfURLRe.ReplaceAllString(s, "[url]")
	for _, secret := range secrets {
		s = strings.ReplaceAll(s, secret, "[redacted]")
	}
	s = leak.Scrub(s)
	s = selfBearerRe.ReplaceAllString(s, "$1 [redacted]")
	s = selfEmailRe.ReplaceAllString(s, "[email]")
	s = selfIPv6BrackRe.ReplaceAllString(s, "[addr]")
	s = scrubIPTokens(s)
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

func scrubSelfErrorLine(s string, secrets []string, maxBytes int) string {
	s = scrubSelfErrorText(s, secrets)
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

func scrubPanicStack(raw string, secrets []string) (stack, topFrame string) {
	if raw == "" {
		return "", ""
	}
	lines := strings.Split(raw, "\n")
	var kept []string
	size := 0
	prevFunc := ""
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
			if topFrame == "" && prevFunc != "" && !strings.HasPrefix(prevFunc, "runtime.") && !strings.HasPrefix(prevFunc, "panic(") && !strings.HasPrefix(prevFunc, "net/http.") && !strings.Contains(loc, "middleware.go:") && !strings.Contains(loc, "runtime/panic.go:") {
				topFrame = prevFunc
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
		prevFunc = cleanFunc
		if size+len(cleanFunc)+1 > selfErrorStackMax {
			break
		}
		kept = append(kept, cleanFunc)
		size += len(cleanFunc) + 1
	}
	return scrubSelfErrorText(strings.Join(kept, "\n"), secrets), scrubSelfErrorLine(topFrame, secrets, 200)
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

func selfErrorFingerprint(ev SelfError, topFrame string, secrets []string) string {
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
		if topFrame != "" {
			parts = append(parts, "frame:"+topFrame)
		}
		if ev.Detail != "" {
			parts = append(parts, "detail:"+ev.Detail)
		}
	}
	raw := scrubSelfErrorText(strings.Join(parts, "\n"), secrets)
	raw = selfISOTimeRe.ReplaceAllString(raw, "[time]")
	raw = selfDurationRe.ReplaceAllString(raw, "[dur]")
	raw = selfIssueKeyRe.ReplaceAllString(raw, "[key]")
	norm := normalizeErrorTitle(raw)
	return "self:" + sha256Hex(norm)
}

func formatSelfErrorTitle(ev SelfError, secrets []string) string {
	source := firstNonEmpty(strings.TrimSpace(ev.Source), "server")
	msg := scrubSelfErrorLine(ev.Title, secrets, 200)
	if msg == "" {
		msg = "unexpected error"
	}
	var head strings.Builder
	fmt.Fprintf(&head, "Kura %s: %s", source, msg)
	if ev.Task != "" {
		if task := scrubSelfErrorLine(ev.Task, secrets, 60); task != "" {
			fmt.Fprintf(&head, " (%s)", task)
		}
	} else if ev.Tool != "" {
		if tool := scrubSelfErrorLine(ev.Tool, secrets, 60); tool != "" {
			fmt.Fprintf(&head, " (%s)", tool)
		}
	} else if ev.Program != "" {
		if prog := scrubSelfErrorLine(ev.Program, secrets, 60); prog != "" {
			fmt.Fprintf(&head, " (%s)", prog)
		}
	}
	if ev.Detail != "" && source != "update" {
		if detail := scrubSelfErrorLine(ev.Detail, secrets, 140); detail != "" {
			fmt.Fprintf(&head, ": %s", detail)
		}
	}
	return cutRunes(head.String(), maxErrorTitleRunes)
}

func formatSelfErrorBody(ev SelfError, version, stack string, secrets []string) (string, error) {
	source := firstNonEmpty(strings.TrimSpace(ev.Source), "server")
	var b strings.Builder
	if version != "" {
		fmt.Fprintf(&b, "Version: %s\n", scrubSelfErrorLine(version, secrets, 64))
	}
	if ev.RunnerVersion != "" {
		fmt.Fprintf(&b, "Runner version: %s\n", scrubSelfErrorLine(ev.RunnerVersion, secrets, 64))
	}
	if ev.Program != "" {
		fmt.Fprintf(&b, "Program: %s\n", scrubSelfErrorLine(ev.Program, secrets, 64))
	}
	if ev.Task != "" {
		fmt.Fprintf(&b, "Task: %s\n", scrubSelfErrorLine(ev.Task, secrets, 64))
	}
	if ev.Tool != "" {
		fmt.Fprintf(&b, "Tool: %s\n", scrubSelfErrorLine(ev.Tool, secrets, 64))
	}
	if ev.Path != "" {
		fmt.Fprintf(&b, "Path: %s\n", scrubSelfErrorLine(scrubRoutePath(ev.Path), secrets, 200))
	}
	if ev.Ping != nil {
		fmt.Fprintf(&b, "Ping: %t\n", *ev.Ping)
	}
	if ev.Detail != "" {
		detail := cutRunes(scrubSelfErrorText(ev.Detail, secrets), selfErrorDetailMax)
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
	stack, topFrame := scrubPanicStack(ev.Stack, s.selfErr.secrets)
	fp := selfErrorFingerprint(ev, topFrame, s.selfErr.secrets)
	title := formatSelfErrorTitle(ev, s.selfErr.secrets)
	desc, err := formatSelfErrorBody(ev, ver, stack, s.selfErr.secrets)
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
				ev.Detail = err.Error()
			} else {
				ev.Detail = a.Value.String()
			}
		}
	}
	if len(h.groups) == 0 {
		for _, a := range h.attrs {
			apply(a)
		}
		r.Attrs(func(a slog.Attr) bool {
			apply(a)
			return true
		})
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
