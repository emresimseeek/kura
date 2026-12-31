package outbound

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Shared reading and safety limits for external import clients.
const (
	DefaultMaxJSONBytes   = 32 << 20
	DefaultMaxItems       = 1_000_000
	DefaultRequestTimeout = 60 * time.Second
	DefaultFileTimeout    = 10 * time.Minute
	DefaultNearLimitPause = time.Second
	DefaultMaxInlineWait  = 60 * time.Second
	DefaultBackoffBase    = 2 * time.Second
	DefaultMaxRetries     = 4
	DefaultFallbackWait   = 5 * time.Minute
	MaxRetryAfter         = 24 * time.Hour
)

// AuthMode selects the Authorization header format used by Reader.
type AuthMode int

const (
	// AuthBasic sends HTTP Basic auth with Email and Token (Atlassian Cloud).
	AuthBasic AuthMode = iota + 1
	// AuthBearer sends a Bearer personal access token with empty Email (self-hosted).
	AuthBearer
)

// ReadErrorKind classifies a failure returned by Reader without exposing
// tokens, addresses, or remote response text.
type ReadErrorKind int

const (
	// ReadErrBlocked means the URL or resolved IP is forbidden by policy or is a metadata address.
	ReadErrBlocked ReadErrorKind = iota + 1
	// ReadErrAuth means HTTP 401 or 403; stop at once and ask for a new token.
	ReadErrAuth
	// ReadErrNotFound means HTTP 404 or 410.
	ReadErrNotFound
	// ReadErrWait means HTTP 429 or 503 requires waiting longer than the inline limit.
	ReadErrWait
	// ReadErrTooLarge means a JSON response or downloaded file exceeded its size bound.
	ReadErrTooLarge
	// ReadErrRedirect means the server answered with a 3xx redirect, which is never followed.
	ReadErrRedirect
	// ReadErrBadResponse means invalid JSON, an invalid request, or an unexpected HTTP status.
	ReadErrBadResponse
	// ReadErrUnreachable means the request could not complete due to network, TLS, or timeout.
	ReadErrUnreachable
)

func (k ReadErrorKind) String() string {
	switch k {
	case ReadErrBlocked:
		return "blocked address"
	case ReadErrAuth:
		return "authentication refused"
	case ReadErrNotFound:
		return "not found"
	case ReadErrWait:
		return "wait requested"
	case ReadErrTooLarge:
		return "too large"
	case ReadErrRedirect:
		return "redirect refused"
	case ReadErrBadResponse:
		return "bad response"
	case ReadErrUnreachable:
		return "unreachable"
	}
	return "unknown"
}

// ReadError is returned for failed Reader operations. Its text never contains
// tokens, email addresses, target URLs, or response body text from the server.
type ReadError struct {
	Kind      ReadErrorKind
	Status    int
	Wait      time.Duration
	WaitUntil time.Time
	Message   string
	err       error
}

func (e *ReadError) Error() string {
	out := e.Kind.String()
	if e.Status != 0 {
		out += " (" + strconv.Itoa(e.Status) + ")"
	}
	if e.Message != "" {
		out += ": " + e.Message
	}
	return out
}

func (e *ReadError) Unwrap() error { return e.err }

// ReaderOptions configures a shared read-only HTTP client.
type ReaderOptions struct {
	// Product names the remote service in error messages (for example "Jira" or "Confluence").
	Product  string
	BaseURL  string
	AuthMode AuthMode
	// Email is required for AuthBasic and must be empty for AuthBearer.
	Email string
	Token string
	// AllowedPostPaths lists exact relative paths (without query string) permitted
	// for read-only POST calls. Empty allows GET only.
	AllowedPostPaths []string
	// Policy enforces HTTPS, public addresses, KURA_IMPORT_PRIVATE_HOSTS, and metadata blocking.
	Policy Policy
	// HTTP overrides the transport client in tests.
	// Redirects, cookies, and client-level timeouts are always disabled.
	HTTP *http.Client
	// RedirectHTTP overrides the transport client used when following a single
	// redirect in DownloadWithOneRedirect (tests only). The strict public-only
	// HTTPS URL check still runs, and redirects, cookies, and timeouts are disabled.
	RedirectHTTP *http.Client
	// Now, Sleep, and Jitter replace clock, backoff sleep, and 0.7..1.3 jitter in tests.
	Now    func() time.Time
	Sleep  func(ctx context.Context, d time.Duration) error
	Jitter func() float64
	// MaxAnswerBytes overrides DefaultMaxJSONBytes when > 0.
	MaxAnswerBytes int64
	// MaxItems overrides DefaultMaxItems when > 0.
	MaxItems int
	// MaxInlineWait overrides DefaultMaxInlineWait when > 0.
	MaxInlineWait time.Duration
}

// ResponseMeta carries byte size, HTTP status, and headers from a JSON read.
type ResponseMeta struct {
	Bytes  int64
	Status int
	Header http.Header
}

// Reader performs serialized, bounded, read-only HTTP requests against a single
// origin and base path without following redirects or leaking credentials.
type Reader struct {
	product          string
	base             *url.URL
	origin           string
	baseURL          string
	baseHost         string
	basePort         string
	basePath         string
	authHeader       string
	allowedPostPaths []string
	http             *http.Client
	strictPolicy     Policy
	redirectHTTP     *http.Client
	now              func() time.Time
	sleep            func(ctx context.Context, d time.Duration) error
	jitter           func() float64
	maxAnswerBytes   int64
	maxItems         int
	maxInlineWait    time.Duration

	calls          sync.Mutex
	nearLimitUntil time.Time
}

// NewReader validates opts and constructs a shared read-only HTTP client.
func NewReader(opts ReaderOptions) (*Reader, error) {
	product := strings.TrimSpace(opts.Product)
	if product == "" {
		product = "remote"
	}
	rawBase := strings.TrimSpace(opts.BaseURL)
	if rawBase == "" {
		return nil, BlockedReadError(product)
	}
	if err := opts.Policy.CheckURL(rawBase); err != nil {
		if errors.Is(err, ErrBlockedAddress) || strings.Contains(err.Error(), "https") {
			return nil, BlockedReadError(product)
		}
		return nil, &ReadError{Kind: ReadErrBadResponse, Message: "invalid " + product + " URL"}
	}
	u, err := url.Parse(rawBase)
	if err != nil || u.RawQuery != "" || strings.ContainsAny(rawBase, "?#") || u.User != nil {
		return nil, &ReadError{Kind: ReadErrBadResponse, Message: "invalid " + product + " URL"}
	}
	host, port, _, ok := NormalizeHostPort(u)
	if !ok {
		return nil, BlockedReadError(product)
	}
	basePath := strings.TrimRight(u.Path, "/")
	if HasDotSegment(basePath) {
		return nil, &ReadError{Kind: ReadErrBadResponse, Message: "invalid " + product + " URL"}
	}
	if opts.Token == "" || HasControl(opts.Token) {
		return nil, &ReadError{Kind: ReadErrAuth, Message: "a " + product + " token is required"}
	}
	var authHeader string
	switch opts.AuthMode {
	case AuthBasic:
		if opts.Email == "" || HasControl(opts.Email) || strings.ContainsRune(opts.Email, ':') {
			return nil, &ReadError{Kind: ReadErrAuth, Message: product + " Cloud requires an email address and API token"}
		}
		authHeader = "Basic " + base64.StdEncoding.EncodeToString([]byte(opts.Email+":"+opts.Token))
	case AuthBearer:
		if opts.Email != "" {
			return nil, &ReadError{Kind: ReadErrAuth, Message: "self-hosted " + product + " uses a personal access token, not an email and password"}
		}
		authHeader = "Bearer " + opts.Token
	default:
		return nil, &ReadError{Kind: ReadErrBadResponse, Message: "invalid authentication mode"}
	}

	var hc *http.Client
	if opts.HTTP != nil {
		copied := *opts.HTTP
		copied.Jar = nil
		copied.Timeout = 0
		copied.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		hc = &copied
	} else {
		hc = opts.Policy.NewClient(0)
	}
	strictPolicy := Policy{Resolver: opts.Policy.Resolver}
	var redirectHC *http.Client
	if opts.RedirectHTTP != nil {
		copied := *opts.RedirectHTTP
		copied.Jar = nil
		copied.Timeout = 0
		copied.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		redirectHC = &copied
	} else {
		redirectHC = strictPolicy.NewClient(0)
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	sleepFn := opts.Sleep
	if sleepFn == nil {
		sleepFn = defaultSleep
	}
	jitterFn := opts.Jitter
	if jitterFn == nil {
		jitterFn = func() float64 { return 0.7 + rand.Float64()*0.6 }
	}
	maxAnswer := opts.MaxAnswerBytes
	if maxAnswer <= 0 {
		maxAnswer = DefaultMaxJSONBytes
	}
	maxItems := opts.MaxItems
	if maxItems <= 0 {
		maxItems = DefaultMaxItems
	}
	maxInline := opts.MaxInlineWait
	if maxInline <= 0 {
		maxInline = DefaultMaxInlineWait
	}
	canon := *u
	canon.Path = basePath
	canon.RawPath = ""
	canon.RawQuery = ""
	canon.Fragment = ""

	originURL := &url.URL{Scheme: canon.Scheme, Host: canon.Host}

	return &Reader{
		product:          product,
		base:             &canon,
		origin:           originURL.String(),
		baseURL:          strings.TrimRight(canon.String(), "/"),
		baseHost:         host,
		basePort:         port,
		basePath:         basePath,
		authHeader:       authHeader,
		allowedPostPaths: slices.Clone(opts.AllowedPostPaths),
		http:             hc,
		strictPolicy:     strictPolicy,
		redirectHTTP:     redirectHC,
		now:              nowFn,
		sleep:            sleepFn,
		jitter:           jitterFn,
		maxAnswerBytes:   maxAnswer,
		maxItems:         maxItems,
		maxInlineWait:    maxInline,
	}, nil
}

// BlockedReadError returns the uniform refusal message regardless of whether
// anything answered at the target or whether the refusal came from URL rules,
// private IP rules, or metadata blocking.
func BlockedReadError(product string) *ReadError {
	if strings.TrimSpace(product) == "" {
		product = "remote"
	}
	return &ReadError{
		Kind:    ReadErrBlocked,
		Message: "address is not allowed; list exact host:port values in KURA_IMPORT_PRIVATE_HOSTS to allow a private " + product + " host (cloud metadata addresses stay refused)",
		err:     ErrBlockedAddress,
	}
}

// BaseURL returns the normalized base URL without a trailing slash.
func (r *Reader) BaseURL() string { return r.baseURL }

// Origin returns the scheme and host (with explicit port if configured).
func (r *Reader) Origin() string { return r.origin }

// BasePath returns the normalized base path without a trailing slash.
func (r *Reader) BasePath() string { return r.basePath }

// MaxAnswerBytes returns the configured JSON response size bound.
func (r *Reader) MaxAnswerBytes() int64 { return r.maxAnswerBytes }

// MaxItems returns the configured collection item limit.
func (r *Reader) MaxItems() int { return r.maxItems }

// SameOriginAndPrefix reports whether raw shares scheme, host, port, and base
// path prefix with r's configured base URL.
func (r *Reader) SameOriginAndPrefix(raw string) (*url.URL, bool) {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Fragment != "" || strings.ContainsRune(raw, '#') {
		return nil, false
	}
	if !strings.EqualFold(u.Scheme, r.base.Scheme) {
		return nil, false
	}
	host, port, _, ok := NormalizeHostPort(u)
	if !ok || host != r.baseHost || port != r.basePort {
		return nil, false
	}
	// Reject traversal segments before checking prefix.
	rawPath := u.EscapedPath()
	if HasDotSegment(u.Path) || HasDotSegment(rawPath) {
		return nil, false
	}
	cleaned := path.Clean(u.Path)
	if r.basePath == "" {
		if !strings.HasPrefix(cleaned, "/") {
			return nil, false
		}
		return u, true
	}
	if !strings.HasPrefix(cleaned, r.basePath+"/") {
		return nil, false
	}
	return u, true
}

// PathSegment validates and escapes a single URL path segment.
func PathSegment(s string) (string, bool) {
	if s == "" || s == "." || s == ".." || strings.ContainsAny(s, "/\\?#") {
		return "", false
	}
	return url.PathEscape(s), true
}

// HasControl reports whether s contains ASCII control characters.
func HasControl(s string) bool {
	for i := range len(s) {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}

// HasDotSegment reports whether p contains "." or ".." path segments.
func HasDotSegment(p string) bool {
	for seg := range strings.SplitSeq(p, "/") {
		if seg == "." || seg == ".." {
			return true
		}
	}
	return false
}

// ParseRetryAfter parses Retry-After as non-negative integer seconds or an HTTP-date.
func ParseRetryAfter(raw string, now time.Time) (time.Duration, bool) {
	val := strings.TrimSpace(raw)
	if val == "" {
		return 0, false
	}
	if secs, err := strconv.ParseInt(val, 10, 64); err == nil && secs >= 0 {
		maxSecs := int64(MaxRetryAfter / time.Second)
		if secs > maxSecs {
			secs = maxSecs
		}
		return time.Duration(secs) * time.Second, true
	}
	if at, err := http.ParseTime(val); err == nil {
		d := at.Sub(now)
		if d < 0 {
			d = 0
		}
		if d > MaxRetryAfter {
			d = MaxRetryAfter
		}
		return d, true
	}
	return 0, false
}

func defaultSleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

var errBodyTooLarge = errors.New("response body too large")

// limited fails only when more than left bytes are available and records read errors.
type limited struct {
	r       io.Reader
	left    int64
	read    int64
	readErr error
}

func (l *limited) Read(p []byte) (int, error) {
	if l.left <= 0 {
		return 0, errBodyTooLarge
	}
	n, err := l.r.Read(p[:min(int64(len(p)), l.left)])
	l.left -= int64(n)
	l.read += int64(n)
	if err != nil && !errors.Is(err, io.EOF) {
		l.readErr = err
	}
	if l.left <= 0 && (err == nil || errors.Is(err, io.EOF)) {
		return n, errBodyTooLarge
	}
	return n, err
}

type cancelOnClose struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (c *cancelOnClose) Close() error {
	err := c.ReadCloser.Close()
	c.cancel()
	return err
}

func (r *Reader) waitNearLimit(ctx context.Context) error {
	if !r.nearLimitUntil.IsZero() {
		if wait := r.nearLimitUntil.Sub(r.now()); wait > 0 {
			if err := r.sleep(ctx, wait); err != nil {
				return err
			}
		}
		r.nearLimitUntil = time.Time{}
	}
	return nil
}

func (r *Reader) noteNearLimit(h http.Header) {
	if strings.EqualFold(strings.TrimSpace(h.Get("X-RateLimit-NearLimit")), "true") {
		r.nearLimitUntil = r.now().Add(DefaultNearLimitPause)
	}
}

func (r *Reader) backoffDuration(attempt int) time.Duration {
	base := DefaultBackoffBase * (1 << min(attempt, 10))
	factor := r.jitter()
	if factor < 0.7 {
		factor = 0.7
	}
	if factor > 1.3 {
		factor = 1.3
	}
	return time.Duration(float64(base) * factor)
}

func (r *Reader) handleRateWait(ctx context.Context, status int, h http.Header, attempt int) error {
	now := r.now()
	if wait, ok := ParseRetryAfter(h.Get("Retry-After"), now); ok {
		if wait > r.maxInlineWait {
			return &ReadError{
				Kind:      ReadErrWait,
				Status:    status,
				Wait:      wait,
				WaitUntil: now.Add(wait),
				Message:   r.product + " asked to wait before continuing",
			}
		}
		if attempt >= DefaultMaxRetries {
			fw := wait
			if fw < DefaultFallbackWait {
				fw = DefaultFallbackWait
			}
			return &ReadError{
				Kind:      ReadErrWait,
				Status:    status,
				Wait:      fw,
				WaitUntil: now.Add(fw),
				Message:   r.product + " asked to wait before continuing",
			}
		}
		return r.sleep(ctx, wait)
	}
	if attempt >= DefaultMaxRetries {
		return &ReadError{
			Kind:      ReadErrWait,
			Status:    status,
			Wait:      DefaultFallbackWait,
			WaitUntil: now.Add(DefaultFallbackWait),
			Message:   r.product + " rate limit reached; try again later",
		}
	}
	return r.sleep(ctx, r.backoffDuration(attempt))
}

func (r *Reader) doOnce(ctx context.Context, method, target string, body []byte, timeout time.Duration, accept string) (*http.Response, error) {
	if _, ok := r.SameOriginAndPrefix(target); !ok {
		return nil, BlockedReadError(r.product)
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	var bodyReader io.Reader
	if body != nil {
		bodyReader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(reqCtx, method, target, bodyReader)
	if err != nil {
		cancel()
		return nil, &ReadError{Kind: ReadErrBadResponse, Message: "invalid " + r.product + " request"}
	}
	req.Header.Set("Authorization", r.authHeader)
	req.Header.Set("User-Agent", "Kura")
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := r.http.Do(req)
	if err != nil {
		cancel()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if errors.Is(err, ErrBlockedAddress) {
			return nil, BlockedReadError(r.product)
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, &ReadError{Kind: ReadErrUnreachable, Message: "request timed out"}
		}
		return nil, &ReadError{Kind: ReadErrUnreachable, Message: "request failed"}
	}
	res.Body = &cancelOnClose{ReadCloser: res.Body, cancel: cancel}
	return res, nil
}

func blockedRedirectError() *ReadError {
	return &ReadError{
		Kind:    ReadErrBlocked,
		Message: "attachment redirect target is not allowed; only public https addresses are permitted",
		err:     ErrBlockedAddress,
	}
}

func (r *Reader) checkRedirectTarget(raw string) error {
	if raw == "" || HasControl(raw) {
		return blockedRedirectError()
	}
	u, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.Hostname() == "" || u.User != nil || u.Fragment != "" || strings.ContainsRune(raw, '#') {
		return blockedRedirectError()
	}
	if err := r.strictPolicy.CheckURL(raw); err != nil {
		return blockedRedirectError()
	}
	return nil
}

func (r *Reader) doOnceRedirect(ctx, parentCtx context.Context, target string, timeout time.Duration) (*http.Response, error) {
	if err := r.checkRedirectTarget(target); err != nil {
		return nil, err
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, target, nil)
	if err != nil {
		cancel()
		return nil, &ReadError{Kind: ReadErrBadResponse, Message: "invalid attachment redirect request"}
	}
	req.Header.Set("User-Agent", "Kura")
	res, err := r.redirectHTTP.Do(req)
	if err != nil {
		cancel()
		if parentCtx.Err() != nil {
			return nil, parentCtx.Err()
		}
		if errors.Is(err, ErrBlockedAddress) {
			return nil, blockedRedirectError()
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, &ReadError{Kind: ReadErrUnreachable, Message: "attachment download timed out"}
		}
		return nil, &ReadError{Kind: ReadErrUnreachable, Message: "attachment download failed"}
	}
	res.Body = &cancelOnClose{ReadCloser: res.Body, cancel: cancel}
	return res, nil
}

func (r *Reader) doWithRetry(ctx context.Context, method, target string, payload []byte, timeout time.Duration, accept, notFoundMsg string) (*http.Response, error) {
	return r.doWithRetryOpts(ctx, ctx, func(reqCtx context.Context) (*http.Response, error) {
		return r.doOnce(reqCtx, method, target, payload, timeout, accept)
	}, false, true, notFoundMsg, "token was refused; provide a new token")
}

func (r *Reader) doWithRetryOpts(ctx, parentCtx context.Context, doReq func(context.Context) (*http.Response, error), allowRedirect, trackNearLimit bool, notFoundMsg, authMsg string) (*http.Response, error) {
	for attempt := 0; ; attempt++ {
		if trackNearLimit {
			if err := r.waitNearLimit(ctx); err != nil {
				if parentCtx.Err() != nil {
					return nil, parentCtx.Err()
				}
				if errors.Is(err, context.DeadlineExceeded) {
					return nil, &ReadError{Kind: ReadErrUnreachable, Message: "request timed out"}
				}
				return nil, err
			}
		}
		res, err := doReq(ctx)
		if err != nil {
			return nil, err
		}
		if trackNearLimit {
			r.noteNearLimit(res.Header)
		}
		if res.StatusCode == http.StatusTooManyRequests || res.StatusCode == http.StatusServiceUnavailable {
			_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4<<10))
			_ = res.Body.Close()
			if err := r.handleRateWait(ctx, res.StatusCode, res.Header, attempt); err != nil {
				if parentCtx.Err() != nil {
					return nil, parentCtx.Err()
				}
				if errors.Is(err, context.DeadlineExceeded) {
					return nil, &ReadError{Kind: ReadErrUnreachable, Message: "request timed out"}
				}
				return nil, err
			}
			continue
		}
		if res.StatusCode >= 300 && res.StatusCode < 400 {
			if allowRedirect {
				return res, nil
			}
			_ = res.Body.Close()
			return nil, &ReadError{Kind: ReadErrRedirect, Status: res.StatusCode, Message: "redirects are not followed"}
		}
		if res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden {
			_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4<<10))
			_ = res.Body.Close()
			return nil, &ReadError{Kind: ReadErrAuth, Status: res.StatusCode, Message: authMsg}
		}
		if res.StatusCode == http.StatusNotFound || res.StatusCode == http.StatusGone {
			_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4<<10))
			_ = res.Body.Close()
			return nil, &ReadError{Kind: ReadErrNotFound, Status: res.StatusCode, Message: notFoundMsg}
		}
		if res.StatusCode < 200 || res.StatusCode > 299 {
			_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4<<10))
			_ = res.Body.Close()
			return nil, &ReadError{Kind: ReadErrBadResponse, Status: res.StatusCode, Message: "unexpected status from " + r.product}
		}
		return res, nil
	}
}

// DoJSON performs a serialized read-only JSON request relative to BaseURL.
// Only GET and explicitly allowlisted POST paths are permitted.
func (r *Reader) DoJSON(ctx context.Context, method, relPath string, in, out any) (ResponseMeta, error) {
	if method != http.MethodGet {
		pathOnly, _, _ := strings.Cut(relPath, "?")
		if method != http.MethodPost || !slices.Contains(r.allowedPostPaths, pathOnly) {
			return ResponseMeta{}, &ReadError{Kind: ReadErrBadResponse, Message: "operation not allowed"}
		}
	}
	var payload []byte
	if in != nil {
		var err error
		payload, err = json.Marshal(in)
		if err != nil {
			return ResponseMeta{}, &ReadError{Kind: ReadErrBadResponse, Message: "request could not be encoded"}
		}
	}
	target := r.baseURL + relPath

	r.calls.Lock()
	defer r.calls.Unlock()

	res, err := r.doWithRetry(ctx, method, target, payload, DefaultRequestTimeout, "application/json", "resource not found")
	if err != nil {
		return ResponseMeta{}, err
	}
	meta := ResponseMeta{Status: res.StatusCode, Header: res.Header.Clone()}
	if out == nil || res.StatusCode == http.StatusNoContent {
		_ = res.Body.Close()
		return meta, nil
	}
	lim := &limited{r: res.Body, left: r.maxAnswerBytes + 1}
	decErr := json.NewDecoder(lim).Decode(out)
	_ = res.Body.Close()
	meta.Bytes = lim.read
	if decErr != nil {
		if errors.Is(decErr, errBodyTooLarge) {
			return meta, &ReadError{Kind: ReadErrTooLarge, Status: res.StatusCode, Message: "response exceeded size limit"}
		}
		if ctx.Err() != nil {
			return meta, ctx.Err()
		}
		if lim.readErr != nil {
			if errors.Is(lim.readErr, context.DeadlineExceeded) {
				return meta, &ReadError{Kind: ReadErrUnreachable, Status: res.StatusCode, Message: "request timed out"}
			}
			return meta, &ReadError{Kind: ReadErrUnreachable, Status: res.StatusCode, Message: "response connection lost"}
		}
		return meta, &ReadError{Kind: ReadErrBadResponse, Status: res.StatusCode, Message: "response could not be read"}
	}
	return meta, nil
}

// Download streams target into dst up to maxBytes (no limit if maxBytes <= 0).
// target must share scheme, host, port, and base path prefix with BaseURL.
// Redirects are never followed. Write errors from dst are returned directly.
func (r *Reader) Download(ctx context.Context, target string, maxBytes int64, dst io.Writer) (int64, error) {
	if _, ok := r.SameOriginAndPrefix(target); !ok {
		return 0, BlockedReadError(r.product)
	}

	r.calls.Lock()
	defer r.calls.Unlock()

	res, err := r.doWithRetry(ctx, http.MethodGet, target, nil, DefaultFileTimeout, "", "attachment not found")
	if err != nil {
		return 0, err
	}
	return streamBody(ctx, res, maxBytes, dst)
}

// DownloadWithOneRedirect streams target into dst up to maxBytes, allowing at
// most one redirect on the initial response. The redirect target must use https
// and resolve to a public non-metadata address checked at connection time
// (AllowedPrivateHosts never applies), is requested without Authorization,
// cookies, or Referer, and its URL never appears in any error.
func (r *Reader) DownloadWithOneRedirect(ctx context.Context, target string, maxBytes int64, dst io.Writer) (int64, error) {
	if _, ok := r.SameOriginAndPrefix(target); !ok {
		return 0, BlockedReadError(r.product)
	}

	r.calls.Lock()
	defer r.calls.Unlock()

	dlCtx, cancel := context.WithTimeout(ctx, DefaultFileTimeout)
	defer cancel()

	res, err := r.doWithRetryOpts(dlCtx, ctx, func(reqCtx context.Context) (*http.Response, error) {
		return r.doOnce(reqCtx, http.MethodGet, target, nil, DefaultFileTimeout, "")
	}, true, true, "attachment not found", "token was refused; provide a new token")
	if err != nil {
		return 0, err
	}
	if res.StatusCode >= 300 && res.StatusCode < 400 {
		loc := strings.TrimSpace(res.Header.Get("Location"))
		status := res.StatusCode
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4<<10))
		_ = res.Body.Close()
		if loc == "" {
			return 0, &ReadError{Kind: ReadErrRedirect, Status: status, Message: "redirect response had no target"}
		}
		if err := r.checkRedirectTarget(loc); err != nil {
			return 0, err
		}
		res, err = r.doWithRetryOpts(dlCtx, ctx, func(reqCtx context.Context) (*http.Response, error) {
			return r.doOnceRedirect(reqCtx, ctx, loc, DefaultFileTimeout)
		}, false, false, "attachment not found", "attachment download was refused")
		if err != nil {
			return 0, err
		}
	}
	return streamBody(ctx, res, maxBytes, dst)
}

func streamBody(ctx context.Context, res *http.Response, maxBytes int64, dst io.Writer) (int64, error) {
	defer res.Body.Close()
	var src io.Reader = res.Body
	if maxBytes > 0 {
		src = io.LimitReader(res.Body, maxBytes+1)
	}
	buf := make([]byte, 32<<10)
	var total int64
	for {
		nr, rerr := src.Read(buf)
		if nr > 0 {
			nw, werr := dst.Write(buf[:nr])
			if nw > 0 {
				total += int64(nw)
			}
			if werr != nil {
				return total, werr
			}
			if nr != nw {
				return total, io.ErrShortWrite
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			if ctx.Err() != nil {
				return total, ctx.Err()
			}
			if errors.Is(rerr, context.DeadlineExceeded) {
				return total, &ReadError{Kind: ReadErrUnreachable, Status: res.StatusCode, Message: "attachment download timed out"}
			}
			return total, &ReadError{Kind: ReadErrUnreachable, Status: res.StatusCode, Message: "attachment download failed"}
		}
	}
	if maxBytes > 0 && total > maxBytes {
		return total, &ReadError{Kind: ReadErrTooLarge, Message: "attachment exceeded size limit"}
	}
	return total, nil
}
