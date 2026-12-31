package jira

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"math/rand/v2"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/emresimseeek/kura/internal/outbound"
)

// Options configures a read-only Jira client.
type Options struct {
	Kind    Kind
	BaseURL string
	// Email is required for KindCloud Basic auth and must be empty for KindServer.
	Email string
	Token string
	// Policy enforces HTTPS, public addresses, KURA_IMPORT_PRIVATE_HOSTS, and metadata blocking.
	Policy outbound.Policy
	// HTTP overrides the transport client (for example jiratest.Client()).
	// Redirects and cookies are always disabled regardless of HTTP settings.
	HTTP *http.Client
	// Now, Sleep, and Jitter replace clock, backoff sleep, and 0.7..1.3 jitter in tests.
	Now    func() time.Time
	Sleep  func(ctx context.Context, d time.Duration) error
	Jitter func() float64
	// MaxAnswerBytes overrides MaxJSONBytes when > 0.
	MaxAnswerBytes int64
	// MaxItems overrides MaxItems for page-collecting helpers when > 0.
	MaxItems int
	// MaxInlineWait overrides MaxInlineWait when > 0.
	MaxInlineWait time.Duration
}

// Client talks to one Jira Cloud or self-hosted instance. It only performs
// read operations, serializes requests, and never follows redirects.
type Client struct {
	kind           Kind
	base           *url.URL
	baseURL        string
	baseHost       string
	basePort       string
	basePath       string
	authHeader     string
	http           *http.Client
	now            func() time.Time
	sleep          func(ctx context.Context, d time.Duration) error
	jitter         func() float64
	maxAnswerBytes int64
	maxItems       int
	maxInlineWait  time.Duration

	calls          sync.Mutex
	nearLimitUntil time.Time
}

// New validates opts and returns a read-only Jira client.
func New(opts Options) (*Client, error) {
	if opts.Kind != KindCloud && opts.Kind != KindServer {
		return nil, &Error{Kind: ErrBadResponse, Message: "Jira kind must be cloud or server"}
	}
	rawBase := strings.TrimSpace(opts.BaseURL)
	if rawBase == "" {
		return nil, blockedErr()
	}
	if err := opts.Policy.CheckURL(rawBase); err != nil {
		if errors.Is(err, outbound.ErrBlockedAddress) || strings.Contains(err.Error(), "https") {
			return nil, blockedErr()
		}
		return nil, &Error{Kind: ErrBadResponse, Message: "invalid Jira URL"}
	}
	u, err := url.Parse(rawBase)
	if err != nil || u.RawQuery != "" || strings.ContainsAny(rawBase, "?#") || u.User != nil {
		return nil, &Error{Kind: ErrBadResponse, Message: "invalid Jira URL"}
	}
	host, port, _, ok := outbound.NormalizeHostPort(u)
	if !ok {
		return nil, blockedErr()
	}
	basePath := strings.TrimRight(u.Path, "/")
	if hasDotSegment(basePath) {
		return nil, &Error{Kind: ErrBadResponse, Message: "invalid Jira URL"}
	}
	if opts.Kind == KindCloud && host == "api.atlassian.com" {
		rest, found := strings.CutPrefix(basePath, "/ex/jira/")
		if !found || rest == "" || strings.Contains(rest, "/") {
			return nil, &Error{Kind: ErrBadResponse, Message: "invalid Jira Cloud gateway URL"}
		}
	}
	if opts.Token == "" || hasControl(opts.Token) {
		return nil, &Error{Kind: ErrAuth, Message: "a Jira token is required"}
	}
	var authHeader string
	switch opts.Kind {
	case KindCloud:
		if opts.Email == "" || hasControl(opts.Email) || strings.ContainsRune(opts.Email, ':') {
			return nil, &Error{Kind: ErrAuth, Message: "Jira Cloud requires an email address and API token"}
		}
		authHeader = "Basic " + base64.StdEncoding.EncodeToString([]byte(opts.Email+":"+opts.Token))
	case KindServer:
		if opts.Email != "" {
			return nil, &Error{Kind: ErrAuth, Message: "self-hosted Jira uses a personal access token, not an email and password"}
		}
		authHeader = "Bearer " + opts.Token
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
		maxAnswer = MaxJSONBytes
	}
	maxItems := opts.MaxItems
	if maxItems <= 0 {
		maxItems = MaxItems
	}
	maxInline := opts.MaxInlineWait
	if maxInline <= 0 {
		maxInline = MaxInlineWait
	}
	canon := *u
	canon.Path = basePath
	canon.RawPath = ""
	canon.RawQuery = ""
	canon.Fragment = ""

	return &Client{
		kind:           opts.Kind,
		base:           &canon,
		baseURL:        strings.TrimRight(canon.String(), "/"),
		baseHost:       host,
		basePort:       port,
		basePath:       basePath,
		authHeader:     authHeader,
		http:           hc,
		now:            nowFn,
		sleep:          sleepFn,
		jitter:         jitterFn,
		maxAnswerBytes: maxAnswer,
		maxItems:       maxItems,
		maxInlineWait:  maxInline,
	}, nil
}

// Kind returns KindCloud or KindServer.
func (c *Client) Kind() Kind { return c.kind }

// BaseURL returns the normalized Jira base URL without a trailing slash.
func (c *Client) BaseURL() string { return c.baseURL }

func (c *Client) apiPrefix() string {
	if c.kind == KindCloud {
		return "/rest/api/3"
	}
	return "/rest/api/2"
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

func hasControl(s string) bool {
	for i := range len(s) {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}

func hasDotSegment(p string) bool {
	for seg := range strings.SplitSeq(p, "/") {
		if seg == "." || seg == ".." {
			return true
		}
	}
	return false
}

func (c *Client) allowedPostPath(p string) bool {
	switch p {
	case "/rest/api/3/search/jql",
		"/rest/api/3/search/approximate-count",
		"/rest/api/3/changelog/bulkfetch":
		return c.kind == KindCloud
	case "/rest/api/2/search":
		return c.kind == KindServer
	}
	return false
}

// sameOriginAndPrefix reports whether raw shares scheme, host, port, and base
// path prefix with the configured Jira connection.
func (c *Client) sameOriginAndPrefix(raw string) (*url.URL, bool) {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Fragment != "" || strings.ContainsRune(raw, '#') {
		return nil, false
	}
	if !strings.EqualFold(u.Scheme, c.base.Scheme) {
		return nil, false
	}
	host, port, _, ok := outbound.NormalizeHostPort(u)
	if !ok || host != c.baseHost || port != c.basePort {
		return nil, false
	}
	// Reject traversal segments before checking prefix.
	rawPath := u.EscapedPath()
	if hasDotSegment(u.Path) || hasDotSegment(rawPath) {
		return nil, false
	}
	cleaned := path.Clean(u.Path)
	if c.basePath == "" {
		if !strings.HasPrefix(cleaned, "/") {
			return nil, false
		}
		return u, true
	}
	if !strings.HasPrefix(cleaned, c.basePath+"/") {
		return nil, false
	}
	return u, true
}

func pathSegment(s string) (string, error) {
	if s == "" || s == "." || s == ".." || strings.ContainsAny(s, "/\\?#") {
		return "", &Error{Kind: ErrBadResponse, Message: "invalid Jira identifier"}
	}
	return url.PathEscape(s), nil
}

var (
	projectKeyRe     = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*$`)
	cursorIssueKeyRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*-[0-9]+$`)
)

func quoteJQL(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	return `"` + s + `"`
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

func (c *Client) waitNearLimit(ctx context.Context) error {
	if !c.nearLimitUntil.IsZero() {
		if wait := c.nearLimitUntil.Sub(c.now()); wait > 0 {
			if err := c.sleep(ctx, wait); err != nil {
				return err
			}
		}
		c.nearLimitUntil = time.Time{}
	}
	return nil
}

func (c *Client) noteNearLimit(h http.Header) {
	if strings.EqualFold(strings.TrimSpace(h.Get("X-RateLimit-NearLimit")), "true") {
		c.nearLimitUntil = c.now().Add(NearLimitPause)
	}
}

func (c *Client) backoffDuration(attempt int) time.Duration {
	base := BackoffBase * (1 << min(attempt, 10))
	factor := c.jitter()
	if factor < 0.7 {
		factor = 0.7
	}
	if factor > 1.3 {
		factor = 1.3
	}
	return time.Duration(float64(base) * factor)
}

func (c *Client) handleRateWait(ctx context.Context, status int, h http.Header, attempt int) error {
	now := c.now()
	if wait, ok := parseRetryAfter(h.Get("Retry-After"), now); ok {
		if wait > c.maxInlineWait {
			return &Error{
				Kind:      ErrWait,
				Status:    status,
				Wait:      wait,
				WaitUntil: now.Add(wait),
				Message:   "Jira asked to wait before continuing",
			}
		}
		if attempt >= MaxRetries {
			fw := wait
			if fw < FallbackWait {
				fw = FallbackWait
			}
			return &Error{
				Kind:      ErrWait,
				Status:    status,
				Wait:      fw,
				WaitUntil: now.Add(fw),
				Message:   "Jira asked to wait before continuing",
			}
		}
		return c.sleep(ctx, wait)
	}
	if attempt >= MaxRetries {
		return &Error{
			Kind:      ErrWait,
			Status:    status,
			Wait:      FallbackWait,
			WaitUntil: now.Add(FallbackWait),
			Message:   "Jira rate limit reached; try again later",
		}
	}
	return c.sleep(ctx, c.backoffDuration(attempt))
}

func (c *Client) doOnce(ctx context.Context, method, target string, body []byte, timeout time.Duration, accept string) (*http.Response, error) {
	if _, ok := c.sameOriginAndPrefix(target); !ok {
		return nil, blockedErr()
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	var bodyReader io.Reader
	if body != nil {
		bodyReader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(reqCtx, method, target, bodyReader)
	if err != nil {
		cancel()
		return nil, &Error{Kind: ErrBadResponse, Message: "invalid Jira request"}
	}
	req.Header.Set("Authorization", c.authHeader)
	req.Header.Set("User-Agent", "Kura")
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.http.Do(req)
	if err != nil {
		cancel()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if errors.Is(err, outbound.ErrBlockedAddress) {
			return nil, blockedErr()
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, &Error{Kind: ErrUnreachable, Message: "request timed out"}
		}
		return nil, &Error{Kind: ErrUnreachable, Message: "request failed"}
	}
	res.Body = &cancelOnClose{ReadCloser: res.Body, cancel: cancel}
	return res, nil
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

func (c *Client) doJSON(ctx context.Context, method, relPath string, in, out any) error {
	_, err := c.doJSONSized(ctx, method, relPath, in, out)
	return err
}

func (c *Client) doJSONSized(ctx context.Context, method, relPath string, in, out any) (int64, error) {
	if method != http.MethodGet {
		pathOnly, _, _ := strings.Cut(relPath, "?")
		if method != http.MethodPost || !c.allowedPostPath(pathOnly) {
			return 0, &Error{Kind: ErrBadResponse, Message: "operation not allowed"}
		}
	}
	var payload []byte
	if in != nil {
		var err error
		payload, err = json.Marshal(in)
		if err != nil {
			return 0, &Error{Kind: ErrBadResponse, Message: "request could not be encoded"}
		}
	}
	target := c.baseURL + relPath

	c.calls.Lock()
	defer c.calls.Unlock()

	for attempt := 0; ; attempt++ {
		if err := c.waitNearLimit(ctx); err != nil {
			return 0, err
		}
		res, err := c.doOnce(ctx, method, target, payload, RequestTimeout, "application/json")
		if err != nil {
			return 0, err
		}
		c.noteNearLimit(res.Header)
		if res.StatusCode == http.StatusTooManyRequests || res.StatusCode == http.StatusServiceUnavailable {
			_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4<<10))
			_ = res.Body.Close()
			if err := c.handleRateWait(ctx, res.StatusCode, res.Header, attempt); err != nil {
				return 0, err
			}
			continue
		}
		if res.StatusCode >= 300 && res.StatusCode < 400 {
			_ = res.Body.Close()
			return 0, &Error{Kind: ErrRedirect, Status: res.StatusCode, Message: "redirects are not followed"}
		}
		if res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden {
			_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4<<10))
			_ = res.Body.Close()
			return 0, &Error{Kind: ErrAuth, Status: res.StatusCode, Message: "token was refused; provide a new token"}
		}
		if res.StatusCode == http.StatusNotFound || res.StatusCode == http.StatusGone {
			_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4<<10))
			_ = res.Body.Close()
			return 0, &Error{Kind: ErrNotFound, Status: res.StatusCode, Message: "resource not found"}
		}
		if res.StatusCode < 200 || res.StatusCode > 299 {
			_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4<<10))
			_ = res.Body.Close()
			return 0, &Error{Kind: ErrBadResponse, Status: res.StatusCode, Message: "unexpected status from Jira"}
		}
		if out == nil || res.StatusCode == http.StatusNoContent {
			_ = res.Body.Close()
			return 0, nil
		}
		lim := &limited{r: res.Body, left: c.maxAnswerBytes + 1}
		decErr := json.NewDecoder(lim).Decode(out)
		_ = res.Body.Close()
		if decErr != nil {
			if errors.Is(decErr, errBodyTooLarge) {
				return lim.read, &Error{Kind: ErrTooLarge, Status: res.StatusCode, Message: "response exceeded size limit"}
			}
			if ctx.Err() != nil {
				return lim.read, ctx.Err()
			}
			if lim.readErr != nil {
				if errors.Is(lim.readErr, context.DeadlineExceeded) {
					return lim.read, &Error{Kind: ErrUnreachable, Status: res.StatusCode, Message: "request timed out"}
				}
				return lim.read, &Error{Kind: ErrUnreachable, Status: res.StatusCode, Message: "response connection lost"}
			}
			return lim.read, &Error{Kind: ErrBadResponse, Status: res.StatusCode, Message: "response could not be read"}
		}
		return lim.read, nil
	}
}

func isStatus400(err error) bool {
	e, ok := errors.AsType[*Error](err)
	return ok && e.Kind == ErrBadResponse && e.Status == http.StatusBadRequest
}

// ServerInfo reads GET /rest/api/{2,3}/serverInfo.
func (c *Client) ServerInfo(ctx context.Context) (ServerInfo, error) {
	var out ServerInfo
	return out, c.doJSON(ctx, http.MethodGet, c.apiPrefix()+"/serverInfo", nil, &out)
}

// Myself reads GET /rest/api/{2,3}/myself to verify credentials.
func (c *Client) Myself(ctx context.Context) (User, error) {
	var out User
	return out, c.doJSON(ctx, http.MethodGet, c.apiPrefix()+"/myself", nil, &out)
}

// Projects lists projects visible to the token, bounded by MaxItems and MaxAnswerBytes.
func (c *Client) Projects(ctx context.Context) ([]Project, error) {
	if c.kind == KindServer {
		var out []Project
		err := c.doJSON(ctx, http.MethodGet, "/rest/api/2/project?expand=description,lead", nil, &out)
		return out, err
	}
	var all []Project
	seen := map[string]bool{}
	var totalBytes int64
	startAt := 0
	for {
		var page struct {
			StartAt    int       `json:"startAt"`
			MaxResults int       `json:"maxResults"`
			Total      int       `json:"total"`
			IsLast     bool      `json:"isLast"`
			Values     []Project `json:"values"`
		}
		q := url.Values{
			"startAt":    {strconv.Itoa(startAt)},
			"maxResults": {strconv.Itoa(DefaultPageSize)},
			"expand":     {"description,lead,issueTypes"},
		}
		n, err := c.doJSONSized(ctx, http.MethodGet, "/rest/api/3/project/search?"+q.Encode(), nil, &page)
		if err != nil {
			return nil, err
		}
		totalBytes += n
		if totalBytes > c.maxAnswerBytes {
			return nil, &Error{Kind: ErrTooLarge, Message: "project list exceeded size limit"}
		}
		added := 0
		for _, p := range page.Values {
			id := p.ID
			if id == "" {
				id = p.Key
			}
			if id != "" && seen[id] {
				continue
			}
			if len(all) >= c.maxItems {
				return nil, &Error{Kind: ErrTooLarge, Message: "project list exceeded item limit"}
			}
			if id != "" {
				seen[id] = true
			}
			all = append(all, p)
			added++
		}
		if page.IsLast || len(page.Values) == 0 || added == 0 || (page.Total > 0 && startAt+len(page.Values) >= page.Total) {
			return all, nil
		}
		startAt += len(page.Values)
	}
}

// Project reads one project's details.
func (c *Client) Project(ctx context.Context, keyOrID string) (Project, error) {
	seg, err := pathSegment(keyOrID)
	if err != nil {
		return Project{}, err
	}
	var out Project
	return out, c.doJSON(ctx, http.MethodGet, c.apiPrefix()+"/project/"+seg+"?expand=description,lead,issueTypes", nil, &out)
}

// Fields lists system and custom fields.
func (c *Client) Fields(ctx context.Context) ([]Field, error) {
	var out []Field
	return out, c.doJSON(ctx, http.MethodGet, c.apiPrefix()+"/field", nil, &out)
}

// ProjectStatuses lists issue types and their valid statuses for one project.
func (c *Client) ProjectStatuses(ctx context.Context, keyOrID string) ([]IssueTypeWithStatuses, error) {
	seg, err := pathSegment(keyOrID)
	if err != nil {
		return nil, err
	}
	var out []IssueTypeWithStatuses
	return out, c.doJSON(ctx, http.MethodGet, c.apiPrefix()+"/project/"+seg+"/statuses", nil, &out)
}

// IssueTypes lists issue types. On Cloud, passing projectID fetches project-scoped
// types including hierarchyLevel.
func (c *Client) IssueTypes(ctx context.Context, projectID string) ([]IssueType, error) {
	var out []IssueType
	rel := c.apiPrefix() + "/issuetype"
	if c.kind == KindCloud && projectID != "" {
		rel = "/rest/api/3/issuetype/project?projectId=" + url.QueryEscape(projectID)
	}
	return out, c.doJSON(ctx, http.MethodGet, rel, nil, &out)
}

// Priorities lists all issue priorities.
func (c *Client) Priorities(ctx context.Context) ([]Priority, error) {
	var out []Priority
	return out, c.doJSON(ctx, http.MethodGet, c.apiPrefix()+"/priority", nil, &out)
}

// Resolutions lists all issue resolutions.
func (c *Client) Resolutions(ctx context.Context) ([]Resolution, error) {
	var out []Resolution
	return out, c.doJSON(ctx, http.MethodGet, c.apiPrefix()+"/resolution", nil, &out)
}

// Components lists all components for a project, bounded by MaxItems and MaxAnswerBytes.
func (c *Client) Components(ctx context.Context, keyOrID string) ([]Component, error) {
	seg, err := pathSegment(keyOrID)
	if err != nil {
		return nil, err
	}
	if c.kind == KindServer {
		var out []Component
		return out, c.doJSON(ctx, http.MethodGet, "/rest/api/2/project/"+seg+"/components", nil, &out)
	}
	var all []Component
	seen := map[string]bool{}
	var totalBytes int64
	startAt := 0
	for {
		var page struct {
			StartAt int         `json:"startAt"`
			Total   int         `json:"total"`
			IsLast  bool        `json:"isLast"`
			Values  []Component `json:"values"`
		}
		q := url.Values{"startAt": {strconv.Itoa(startAt)}, "maxResults": {strconv.Itoa(DefaultPageSize)}}
		n, err := c.doJSONSized(ctx, http.MethodGet, "/rest/api/3/project/"+seg+"/component?"+q.Encode(), nil, &page)
		if err != nil {
			return nil, err
		}
		totalBytes += n
		if totalBytes > c.maxAnswerBytes {
			return nil, &Error{Kind: ErrTooLarge, Message: "component list exceeded size limit"}
		}
		added := 0
		for _, comp := range page.Values {
			id := comp.ID
			if id == "" {
				id = comp.Name
			}
			if id != "" && seen[id] {
				continue
			}
			if len(all) >= c.maxItems {
				return nil, &Error{Kind: ErrTooLarge, Message: "component list exceeded item limit"}
			}
			if id != "" {
				seen[id] = true
			}
			all = append(all, comp)
			added++
		}
		if page.IsLast || len(page.Values) == 0 || added == 0 || (page.Total > 0 && startAt+len(page.Values) >= page.Total) {
			return all, nil
		}
		startAt += len(page.Values)
	}
}

// Versions lists all versions (releases) for a project, bounded by MaxItems and MaxAnswerBytes.
func (c *Client) Versions(ctx context.Context, keyOrID string) ([]Version, error) {
	seg, err := pathSegment(keyOrID)
	if err != nil {
		return nil, err
	}
	if c.kind == KindServer {
		var out []Version
		return out, c.doJSON(ctx, http.MethodGet, "/rest/api/2/project/"+seg+"/versions", nil, &out)
	}
	var all []Version
	seen := map[string]bool{}
	var totalBytes int64
	startAt := 0
	for {
		var page struct {
			StartAt int       `json:"startAt"`
			Total   int       `json:"total"`
			IsLast  bool      `json:"isLast"`
			Values  []Version `json:"values"`
		}
		q := url.Values{"startAt": {strconv.Itoa(startAt)}, "maxResults": {strconv.Itoa(DefaultPageSize)}}
		n, err := c.doJSONSized(ctx, http.MethodGet, "/rest/api/3/project/"+seg+"/version?"+q.Encode(), nil, &page)
		if err != nil {
			return nil, err
		}
		totalBytes += n
		if totalBytes > c.maxAnswerBytes {
			return nil, &Error{Kind: ErrTooLarge, Message: "version list exceeded size limit"}
		}
		added := 0
		for _, ver := range page.Values {
			id := ver.ID
			if id == "" {
				id = ver.Name
			}
			if id != "" && seen[id] {
				continue
			}
			if len(all) >= c.maxItems {
				return nil, &Error{Kind: ErrTooLarge, Message: "version list exceeded item limit"}
			}
			if id != "" {
				seen[id] = true
			}
			all = append(all, ver)
			added++
		}
		if page.IsLast || len(page.Values) == 0 || added == 0 || (page.Total > 0 && startAt+len(page.Values) >= page.Total) {
			return all, nil
		}
		startAt += len(page.Values)
	}
}

// Sprint reads a single sprint from GET /rest/agile/1.0/sprint/{id}.
func (c *Client) Sprint(ctx context.Context, id int64) (Sprint, error) {
	if id <= 0 {
		return Sprint{}, &Error{Kind: ErrBadResponse, Message: "invalid sprint identifier"}
	}
	var out Sprint
	if err := c.doJSON(ctx, http.MethodGet, "/rest/agile/1.0/sprint/"+strconv.FormatInt(id, 10), nil, &out); err != nil {
		return Sprint{}, err
	}
	if out.BoardID == 0 && out.OriginBoardID != 0 {
		out.BoardID = out.OriginBoardID
	}
	if out.OriginBoardID == 0 && out.BoardID != 0 {
		out.OriginBoardID = out.BoardID
	}
	return out, nil
}

// ApproximateCount returns an estimated (Cloud) or exact (Server) issue count for projectKey.
func (c *Client) ApproximateCount(ctx context.Context, projectKey string) (int64, error) {
	if !projectKeyRe.MatchString(projectKey) {
		return 0, &Error{Kind: ErrBadResponse, Message: "invalid project key"}
	}
	jql := "project = " + quoteJQL(projectKey)
	if c.kind == KindCloud {
		var out struct {
			Count int64 `json:"count"`
		}
		err := c.doJSON(ctx, http.MethodPost, "/rest/api/3/search/approximate-count", map[string]any{"jql": jql}, &out)
		return out.Count, err
	}
	var out struct {
		Total int64 `json:"total"`
	}
	err := c.doJSON(ctx, http.MethodPost, "/rest/api/2/search", map[string]any{
		"jql":        jql,
		"maxResults": 0,
		"fields":     []string{"id"},
	}, &out)
	return out.Total, err
}

// SearchPage reads one page of issues. If the JSON response exceeds MaxJSONBytes,
// it halves the page size down to 1. If a single issue still exceeds the limit,
// it re-reads that position with only the key field and returns the issue key and
// next cursor alongside ErrTooLarge so the caller can report it and continue.
func (c *Client) SearchPage(ctx context.Context, req SearchRequest) (SearchPage, error) {
	if req.JQL == "" && !projectKeyRe.MatchString(req.ProjectKey) {
		return SearchPage{}, &Error{Kind: ErrBadResponse, Message: "invalid project key"}
	}
	pageSize := req.PageSize
	if pageSize <= 0 {
		pageSize = DefaultPageSize
	}
	if c.kind == KindCloud {
		return c.searchCloud(ctx, req, pageSize)
	}
	return c.searchServer(ctx, req, pageSize)
}

func (c *Client) searchCloud(ctx context.Context, req SearchRequest, pageSize int) (SearchPage, error) {
	jql := req.JQL
	if jql == "" {
		jql = "project = " + quoteJQL(req.ProjectKey) + " ORDER BY key ASC"
	}
	halved := 0
	for {
		body := map[string]any{
			"jql":        jql,
			"maxResults": pageSize,
		}
		if len(req.Fields) > 0 {
			body["fields"] = req.Fields
		}
		if len(req.Expand) > 0 {
			body["expand"] = strings.Join(req.Expand, ",")
		}
		if req.Cursor.NextPageToken != "" {
			body["nextPageToken"] = req.Cursor.NextPageToken
		}
		var raw struct {
			Issues        []Issue                `json:"issues"`
			Names         map[string]string      `json:"names"`
			Schema        map[string]FieldSchema `json:"schema"`
			NextPageToken string                 `json:"nextPageToken"`
			IsLast        bool                   `json:"isLast"`
		}
		reqBody := body
		tooLargeStub := false
		err := c.doJSON(ctx, http.MethodPost, "/rest/api/3/search/jql", body, &raw)
		if err != nil && KindOf(err) == ErrTooLarge {
			if pageSize > 1 {
				pageSize = max(pageSize/2, 1)
				halved = pageSize
				continue
			}
			// Re-read just this issue's key so the caller can report it and advance past it.
			stubBody := maps.Clone(body)
			stubBody["fields"] = []string{"key"}
			delete(stubBody, "expand")
			reqBody = stubBody
			raw.Issues, raw.Names, raw.Schema, raw.NextPageToken, raw.IsLast = nil, nil, nil, "", false
			stubErr := c.doJSON(ctx, http.MethodPost, "/rest/api/3/search/jql", stubBody, &raw)
			if stubErr == nil {
				tooLargeStub = true
				err = nil
			} else {
				err = stubErr
			}
		}
		if err != nil {
			if req.Cursor.NextPageToken != "" && isStatus400(err) {
				probe := maps.Clone(reqBody)
				delete(probe, "nextPageToken")
				if perr := c.doJSON(ctx, http.MethodPost, "/rest/api/3/search/jql", probe, nil); perr != nil {
					return SearchPage{}, perr
				}
				return SearchPage{}, &Error{Kind: ErrTokenExpired, Status: http.StatusBadRequest, Message: "next page token expired or invalid"}
			}
			return SearchPage{}, err
		}
		isLast := raw.IsLast || raw.NextPageToken == ""
		var next Cursor
		if !isLast {
			next.NextPageToken = raw.NextPageToken
		}
		page := SearchPage{
			Issues:   raw.Issues,
			Names:    raw.Names,
			Schema:   raw.Schema,
			IsLast:   isLast,
			Next:     next,
			HalvedTo: halved,
		}
		if tooLargeStub && len(raw.Issues) > 0 {
			return page, &Error{Kind: ErrTooLarge, Status: http.StatusOK, Message: "issue exceeded size limit"}
		}
		return page, nil
	}
}

func (c *Client) searchServer(ctx context.Context, req SearchRequest, pageSize int) (SearchPage, error) {
	useKeyCursor := req.JQL == "" && req.ProjectKey != ""
	candidates := []string{req.Cursor.AfterKey}
	// If AfterKey fails (e.g. deleted or moved), step back through earlier known keys.
	if useKeyCursor && req.Cursor.AfterKey != "" {
		for i := len(req.Cursor.PrevKeys) - 1; i >= 0; i-- {
			k := req.Cursor.PrevKeys[i]
			if k != "" && k != req.Cursor.AfterKey && cursorIssueKeyRe.MatchString(k) {
				candidates = append(candidates, k)
			}
		}
	}
	seenPrev := make(map[string]bool, len(req.Cursor.PrevKeys))
	for _, k := range req.Cursor.PrevKeys {
		seenPrev[k] = true
	}

	halved := 0
	baseChecked := false
	for ci, afterKey := range candidates {
		if afterKey != "" && !cursorIssueKeyRe.MatchString(afterKey) {
			return SearchPage{}, &Error{Kind: ErrBadResponse, Message: "invalid issue key cursor"}
		}
		startAt := req.Cursor.StartAt
		if afterKey != "" {
			startAt = 0
		}
		jql := req.JQL
		if jql == "" {
			if afterKey != "" {
				jql = "project = " + quoteJQL(req.ProjectKey) + " AND key > " + quoteJQL(afterKey) + " ORDER BY key ASC"
			} else {
				jql = "project = " + quoteJQL(req.ProjectKey) + " ORDER BY key ASC"
			}
		}
		curSize := pageSize
		stepBack := false
		for {
			body := map[string]any{
				"jql":        jql,
				"startAt":    startAt,
				"maxResults": curSize,
			}
			if len(req.Fields) > 0 {
				body["fields"] = req.Fields
			}
			if len(req.Expand) > 0 {
				body["expand"] = req.Expand
			}
			var raw struct {
				StartAt         int                    `json:"startAt"`
				MaxResults      int                    `json:"maxResults"`
				Total           int                    `json:"total"`
				MaxResultWindow int                    `json:"maxResultWindow"`
				Issues          []Issue                `json:"issues"`
				Names           map[string]string      `json:"names"`
				Schema          map[string]FieldSchema `json:"schema"`
			}
			reqBody := body
			tooLargeStub := false
			err := c.doJSON(ctx, http.MethodPost, "/rest/api/2/search", body, &raw)
			if err != nil && KindOf(err) == ErrTooLarge {
				if curSize > 1 {
					curSize = max(curSize/2, 1)
					halved = curSize
					continue
				}
				// Re-read just this issue's key so the caller can report it and advance past it.
				stubBody := maps.Clone(body)
				stubBody["fields"] = []string{"key"}
				delete(stubBody, "expand")
				reqBody = stubBody
				raw.StartAt, raw.MaxResults, raw.Total, raw.MaxResultWindow = 0, 0, 0, 0
				raw.Issues, raw.Names, raw.Schema = nil, nil, nil
				stubErr := c.doJSON(ctx, http.MethodPost, "/rest/api/2/search", stubBody, &raw)
				if stubErr == nil {
					tooLargeStub = true
					err = nil
				} else {
					err = stubErr
				}
			}
			if err != nil {
				if useKeyCursor && afterKey != "" && isStatus400(err) {
					if !baseChecked {
						probe := maps.Clone(reqBody)
						probe["jql"] = "project = " + quoteJQL(req.ProjectKey) + " ORDER BY key ASC"
						probe["startAt"] = 0
						if perr := c.doJSON(ctx, http.MethodPost, "/rest/api/2/search", probe, nil); perr != nil {
							return SearchPage{}, perr
						}
						baseChecked = true
					}
					if ci < len(candidates)-1 {
						stepBack = true
						break
					}
					return SearchPage{}, &Error{Kind: ErrInvalidKeyCursor, Status: http.StatusBadRequest, Message: "issue key cursor is no longer valid"}
				}
				return SearchPage{}, err
			}
			rawCount := len(raw.Issues)
			issues := raw.Issues
			if ci > 0 {
				// Filter out already-seen keys returned because we stepped back.
				issues = make([]Issue, 0, rawCount)
				for _, iss := range raw.Issues {
					if !seenPrev[iss.Key] {
						issues = append(issues, iss)
					}
				}
			}
			isLast := rawCount == 0 || (raw.Total > 0 && startAt+rawCount >= raw.Total)
			var next Cursor
			if !isLast {
				if useKeyCursor {
					lastKey := raw.Issues[rawCount-1].Key
					// Keep the newest MaxPrevKeys distinct keys in order.
					merged := slices.Clone(req.Cursor.PrevKeys)
					for _, iss := range raw.Issues {
						if iss.Key != "" && !slices.Contains(merged, iss.Key) {
							merged = append(merged, iss.Key)
						}
					}
					if len(merged) > MaxPrevKeys {
						merged = merged[len(merged)-MaxPrevKeys:]
					}
					next = Cursor{AfterKey: lastKey, PrevKeys: merged}
				} else {
					next = Cursor{StartAt: startAt + rawCount}
				}
			}
			page := SearchPage{
				Issues:          issues,
				Names:           raw.Names,
				Schema:          raw.Schema,
				Total:           raw.Total,
				MaxResultWindow: raw.MaxResultWindow,
				IsLast:          isLast,
				Next:            next,
				HalvedTo:        halved,
			}
			if tooLargeStub && len(issues) > 0 {
				return page, &Error{Kind: ErrTooLarge, Status: http.StatusOK, Message: "issue exceeded size limit"}
			}
			return page, nil
		}
		if stepBack {
			continue
		}
	}
	return SearchPage{}, &Error{Kind: ErrInvalidKeyCursor, Status: http.StatusBadRequest, Message: "issue key cursor is no longer valid"}
}

// Issue reads a single issue.
func (c *Client) Issue(ctx context.Context, keyOrID string, fields, expand []string) (Issue, error) {
	seg, err := pathSegment(keyOrID)
	if err != nil {
		return Issue{}, err
	}
	q := url.Values{}
	if len(fields) > 0 {
		q.Set("fields", strings.Join(fields, ","))
	}
	if len(expand) > 0 {
		q.Set("expand", strings.Join(expand, ","))
	}
	rel := c.apiPrefix() + "/issue/" + seg
	if len(q) > 0 {
		rel += "?" + q.Encode()
	}
	var out Issue
	return out, c.doJSON(ctx, http.MethodGet, rel, nil, &out)
}

// Comments reads one page of comments for an issue.
func (c *Client) Comments(ctx context.Context, keyOrID string, startAt, maxResults int) (CommentPage, error) {
	page, _, err := c.commentsSized(ctx, keyOrID, startAt, maxResults)
	return page, err
}

func (c *Client) commentsSized(ctx context.Context, keyOrID string, startAt, maxResults int) (CommentPage, int64, error) {
	seg, err := pathSegment(keyOrID)
	if err != nil {
		return CommentPage{}, 0, err
	}
	if maxResults <= 0 {
		maxResults = DefaultPageSize
	}
	q := url.Values{
		"startAt":    {strconv.Itoa(startAt)},
		"maxResults": {strconv.Itoa(maxResults)},
		"orderBy":    {"created"},
	}
	var out CommentPage
	n, err := c.doJSONSized(ctx, http.MethodGet, c.apiPrefix()+"/issue/"+seg+"/comment?"+q.Encode(), nil, &out)
	return out, n, err
}

// RemainingComments returns all comments for an issue. When embedded.Total exceeds
// len(embedded.Comments) or embedded.StartAt is non-zero, it reads the full list
// from offset 0 and drops repeated IDs, bounded by MaxItems and MaxAnswerBytes.
func (c *Client) RemainingComments(ctx context.Context, keyOrID string, embedded CommentPage) ([]Comment, error) {
	if embedded.StartAt == 0 && embedded.Total <= len(embedded.Comments) {
		return slices.Clone(embedded.Comments), nil
	}
	var out []Comment
	seen := map[string]bool{}
	var totalBytes int64
	startAt := 0
	for {
		page, n, err := c.commentsSized(ctx, keyOrID, startAt, DefaultPageSize)
		if err != nil {
			return nil, err
		}
		totalBytes += n
		if totalBytes > c.maxAnswerBytes {
			return nil, &Error{Kind: ErrTooLarge, Message: "comment list exceeded size limit"}
		}
		if len(page.Comments) == 0 {
			break
		}
		added := 0
		for _, cm := range page.Comments {
			if cm.ID != "" && seen[cm.ID] {
				continue
			}
			if len(out) >= c.maxItems {
				return nil, &Error{Kind: ErrTooLarge, Message: "comment list exceeded item limit"}
			}
			if cm.ID != "" {
				seen[cm.ID] = true
			}
			out = append(out, cm)
			added++
		}
		if added == 0 {
			break
		}
		startAt += len(page.Comments)
		if page.Total > 0 && startAt >= page.Total {
			break
		}
	}
	return out, nil
}

// Worklogs reads one page of work logs for an issue.
func (c *Client) Worklogs(ctx context.Context, keyOrID string, startAt, maxResults int) (WorklogPage, error) {
	page, _, err := c.worklogsSized(ctx, keyOrID, startAt, maxResults)
	return page, err
}

func (c *Client) worklogsSized(ctx context.Context, keyOrID string, startAt, maxResults int) (WorklogPage, int64, error) {
	seg, err := pathSegment(keyOrID)
	if err != nil {
		return WorklogPage{}, 0, err
	}
	if maxResults <= 0 {
		maxResults = DefaultPageSize
	}
	q := url.Values{
		"startAt":    {strconv.Itoa(startAt)},
		"maxResults": {strconv.Itoa(maxResults)},
	}
	var out WorklogPage
	n, err := c.doJSONSized(ctx, http.MethodGet, c.apiPrefix()+"/issue/"+seg+"/worklog?"+q.Encode(), nil, &out)
	return out, n, err
}

// RemainingWorklogs returns all work logs for an issue. When embedded.Total exceeds
// len(embedded.Worklogs) or embedded.StartAt is non-zero, it reads the full list
// from offset 0 and drops repeated IDs, bounded by MaxItems and MaxAnswerBytes.
func (c *Client) RemainingWorklogs(ctx context.Context, keyOrID string, embedded WorklogPage) ([]Worklog, error) {
	if embedded.StartAt == 0 && embedded.Total <= len(embedded.Worklogs) {
		return slices.Clone(embedded.Worklogs), nil
	}
	var out []Worklog
	seen := map[string]bool{}
	var totalBytes int64
	startAt := 0
	for {
		page, n, err := c.worklogsSized(ctx, keyOrID, startAt, DefaultPageSize)
		if err != nil {
			return nil, err
		}
		totalBytes += n
		if totalBytes > c.maxAnswerBytes {
			return nil, &Error{Kind: ErrTooLarge, Message: "worklog list exceeded size limit"}
		}
		if len(page.Worklogs) == 0 {
			break
		}
		added := 0
		for _, wl := range page.Worklogs {
			if wl.ID != "" && seen[wl.ID] {
				continue
			}
			if len(out) >= c.maxItems {
				return nil, &Error{Kind: ErrTooLarge, Message: "worklog list exceeded item limit"}
			}
			if wl.ID != "" {
				seen[wl.ID] = true
			}
			out = append(out, wl)
			added++
		}
		if added == 0 {
			break
		}
		startAt += len(page.Worklogs)
		if page.Total > 0 && startAt >= page.Total {
			break
		}
	}
	return out, nil
}

// RemoteLinks lists remote (web) links attached to an issue.
func (c *Client) RemoteLinks(ctx context.Context, keyOrID string) ([]RemoteLink, error) {
	seg, err := pathSegment(keyOrID)
	if err != nil {
		return nil, err
	}
	var out []RemoteLink
	return out, c.doJSON(ctx, http.MethodGet, c.apiPrefix()+"/issue/"+seg+"/remotelink", nil, &out)
}

// IssueChangelog reads change history for one issue. On Cloud it pages
// GET /rest/api/3/issue/{key}/changelog; on self-hosted Jira it reads
// GET /rest/api/2/issue/{key}?fields=key&expand=changelog and slices by startAt,
// setting IsLast when all entries have been returned or startAt is past the end.
func (c *Client) IssueChangelog(ctx context.Context, keyOrID string, startAt, maxResults int) (ChangelogPage, error) {
	if c.kind == KindServer {
		iss, err := c.Issue(ctx, keyOrID, []string{"key"}, []string{"changelog"})
		if err != nil {
			return ChangelogPage{}, err
		}
		if iss.Changelog == nil {
			return ChangelogPage{IsLast: true}, nil
		}
		cl := *iss.Changelog
		if startAt < 0 {
			startAt = 0
		}
		if startAt >= len(cl.Histories) {
			return ChangelogPage{
				StartAt:    startAt,
				MaxResults: cl.MaxResults,
				Total:      cl.Total,
				IsLast:     true,
			}, nil
		}
		if startAt > 0 {
			cl.Histories = cl.Histories[startAt:]
		}
		cl.StartAt = startAt
		if cl.Total <= 0 || startAt+len(cl.Histories) >= cl.Total {
			cl.IsLast = true
		}
		return cl, nil
	}
	seg, err := pathSegment(keyOrID)
	if err != nil {
		return ChangelogPage{}, err
	}
	if maxResults <= 0 {
		maxResults = 100
	}
	q := url.Values{
		"startAt":    {strconv.Itoa(startAt)},
		"maxResults": {strconv.Itoa(maxResults)},
	}
	var out ChangelogPage
	return out, c.doJSON(ctx, http.MethodGet, "/rest/api/3/issue/"+seg+"/changelog?"+q.Encode(), nil, &out)
}

// BulkChangelogs fetches changelogs for up to 1,000 issues via Cloud POST /rest/api/3/changelog/bulkfetch.
func (c *Client) BulkChangelogs(ctx context.Context, issueIDsOrKeys []string, maxResults int, nextPageToken string) (BulkChangelogPage, error) {
	if c.kind != KindCloud {
		return BulkChangelogPage{}, &Error{Kind: ErrBadResponse, Message: "bulk changelog fetch is only available on Jira Cloud"}
	}
	if len(issueIDsOrKeys) == 0 || len(issueIDsOrKeys) > MaxBulkIssues {
		return BulkChangelogPage{}, &Error{Kind: ErrBadResponse, Message: "bulk changelog fetch expects 1 to 1000 issues"}
	}
	body := map[string]any{
		"issueIdsOrKeys": issueIDsOrKeys,
	}
	if maxResults > 0 {
		body["maxResults"] = maxResults
	}
	if nextPageToken != "" {
		body["nextPageToken"] = nextPageToken
	}
	var out BulkChangelogPage
	return out, c.doJSON(ctx, http.MethodPost, "/rest/api/3/changelog/bulkfetch", body, &out)
}

// DownloadAttachment streams an attachment into dst up to maxBytes (no limit if maxBytes <= 0).
// Cloud requests /rest/api/3/attachment/content/{id}?redirect=false.
// Self-hosted requests att.Content only when scheme, host, port, and path prefix match the Jira base URL.
// Redirects are never followed. Write errors from dst are returned directly rather than as ErrUnreachable.
func (c *Client) DownloadAttachment(ctx context.Context, att Attachment, maxBytes int64, dst io.Writer) (int64, error) {
	if maxBytes > 0 && att.Size > maxBytes {
		return 0, &Error{Kind: ErrTooLarge, Message: "attachment exceeded size limit"}
	}
	var target string
	if c.kind == KindCloud {
		seg, err := pathSegment(string(att.ID))
		if err != nil {
			return 0, err
		}
		target = c.baseURL + "/rest/api/3/attachment/content/" + seg + "?redirect=false"
	} else {
		if att.Content == "" {
			return 0, &Error{Kind: ErrBadResponse, Message: "attachment has no download address"}
		}
		if _, ok := c.sameOriginAndPrefix(att.Content); !ok {
			return 0, blockedErr()
		}
		target = att.Content
	}

	c.calls.Lock()
	defer c.calls.Unlock()

	for attempt := 0; ; attempt++ {
		if err := c.waitNearLimit(ctx); err != nil {
			return 0, err
		}
		res, err := c.doOnce(ctx, http.MethodGet, target, nil, FileTimeout, "")
		if err != nil {
			return 0, err
		}
		c.noteNearLimit(res.Header)
		if res.StatusCode == http.StatusTooManyRequests || res.StatusCode == http.StatusServiceUnavailable {
			_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4<<10))
			_ = res.Body.Close()
			if err := c.handleRateWait(ctx, res.StatusCode, res.Header, attempt); err != nil {
				return 0, err
			}
			continue
		}
		if res.StatusCode >= 300 && res.StatusCode < 400 {
			_ = res.Body.Close()
			return 0, &Error{Kind: ErrRedirect, Status: res.StatusCode, Message: "redirects are not followed"}
		}
		if res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden {
			_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4<<10))
			_ = res.Body.Close()
			return 0, &Error{Kind: ErrAuth, Status: res.StatusCode, Message: "token was refused; provide a new token"}
		}
		if res.StatusCode == http.StatusNotFound || res.StatusCode == http.StatusGone {
			_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4<<10))
			_ = res.Body.Close()
			return 0, &Error{Kind: ErrNotFound, Status: res.StatusCode, Message: "attachment not found"}
		}
		if res.StatusCode < 200 || res.StatusCode > 299 {
			_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4<<10))
			_ = res.Body.Close()
			return 0, &Error{Kind: ErrBadResponse, Status: res.StatusCode, Message: "unexpected status from Jira"}
		}
		defer res.Body.Close()
		var r io.Reader = res.Body
		if maxBytes > 0 {
			r = io.LimitReader(res.Body, maxBytes+1)
		}
		buf := make([]byte, 32<<10)
		var total int64
		for {
			nr, rerr := r.Read(buf)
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
					return total, &Error{Kind: ErrUnreachable, Status: res.StatusCode, Message: "attachment download timed out"}
				}
				return total, &Error{Kind: ErrUnreachable, Status: res.StatusCode, Message: "attachment download failed"}
			}
		}
		if maxBytes > 0 && total > maxBytes {
			return total, &Error{Kind: ErrTooLarge, Message: "attachment exceeded size limit"}
		}
		return total, nil
	}
}
