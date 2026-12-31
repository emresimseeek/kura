package runner

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"github.com/emresimseeek/kura/internal/runner/program"
	"github.com/emresimseeek/kura/internal/runner/repo"
)

const (
	maxResponseBytes = 4 << 20
	callTimeout      = 30 * time.Second
	pollTimeout      = 45 * time.Second
)

var (
	// ErrReplaced means another runner process connected with the same token.
	ErrReplaced = errors.New("runner was replaced by another process")
	// ErrStopped means the job or attempt is no longer active on the server.
	ErrStopped = errors.New("job stopped on server")
	// ErrBranchMerged means the pull request for this job's branch was already merged.
	ErrBranchMerged = errors.New("pull request for this branch was already merged")
	// ErrUnauthorized means the runner token was rejected.
	ErrUnauthorized = errors.New("runner token was rejected")
	// ErrUnsupported is returned on platforms where kura runner does not run yet.
	ErrUnsupported = errors.New("kura runner is not supported on Windows yet")
	// errProxyBlocked is returned once the runner stops sending requests after repeated
	// 401/403 answers from something in front of Kura.
	errProxyBlocked = errors.New("runner stopped sending requests after repeated 401/403 answers from something in front of Kura")
)

// APIError is an error returned by the Kura runner HTTP API.
type APIError struct {
	Status int
	Code   string
	Detail string
	// notKura means that the body was not an error of Kura, so something in front of it answered.
	notKura bool
}

func (e *APIError) Error() string {
	if e.notKura {
		return fmt.Sprintf("something in front of Kura answered %d, not Kura itself: a proxy, CDN or firewall may refuse the address of this machine", e.Status)
	}
	if e.Detail != "" {
		return fmt.Sprintf("server answered %d %s: %s", e.Status, e.Code, e.Detail)
	}
	if e.Code != "" {
		return fmt.Sprintf("server answered %d %s", e.Status, e.Code)
	}
	return fmt.Sprintf("server answered %d", e.Status)
}

func (e *APIError) Unwrap() error {
	switch {
	case e.Status == http.StatusConflict && e.Code == "replaced":
		return ErrReplaced
	case e.Status == http.StatusConflict && e.Code == "branch_merged":
		return ErrBranchMerged
	case e.Status == http.StatusConflict:
		return ErrStopped
	case (e.Status == http.StatusUnauthorized || e.Status == http.StatusForbidden) && !e.notKura:
		return ErrUnauthorized
	default:
		return nil
	}
}

func isProxyAuthError(err error) bool {
	var ae *APIError
	return errors.As(err, &ae) && ae.notKura && (ae.Status == http.StatusUnauthorized || ae.Status == http.StatusForbidden)
}

func isUnexpectedFinishingError(err error) bool {
	return isUnexpectedProperty(err, "finishing")
}

// isUnexpectedProperty tells whether an older server refused a field that it does not know.
func isUnexpectedProperty(err error, name string) bool {
	var ae *APIError
	if !errors.As(err, &ae) || ae.Status != http.StatusUnprocessableEntity || ae.Code != "invalid" {
		return false
	}
	d := strings.ToLower(ae.Detail)
	return strings.Contains(d, "unexpected property") && strings.Contains(d, name)
}

func isTransient(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrReplaced) || errors.Is(err, ErrBranchMerged) || errors.Is(err, ErrStopped) || errors.Is(err, ErrUnauthorized) || errors.Is(err, errProxyBlocked) {
		return false
	}
	if errors.Is(err, context.Canceled) {
		return false
	}
	if isProxyAuthError(err) {
		return true
	}
	var ae *APIError
	if errors.As(err, &ae) {
		return ae.Status == http.StatusTooManyRequests || ae.Status == http.StatusRequestTimeout || ae.Status >= 500
	}
	return true
}

// isPermanentClientError reports 4xx responses that must not be repeated unchanged
// (all 4xx except 401, 403, 408, 409, and 429).
func isPermanentClientError(err error) bool {
	var ae *APIError
	if !errors.As(err, &ae) {
		return false
	}
	if ae.Status < 400 || ae.Status >= 500 {
		return false
	}
	switch ae.Status {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusRequestTimeout, http.StatusConflict, http.StatusTooManyRequests:
		return false
	default:
		return true
	}
}

// Client calls the server's /api/v1/runner endpoints.
type Client struct {
	baseURL string
	token   string
	version string
	http    *http.Client
	halted  atomic.Bool
}

func (c *Client) halt() {
	c.halted.Store(true)
}

func (c *Client) unhalt() {
	c.halted.Store(false)
}

func (c *Client) apiError(status int, raw []byte) *APIError {
	var p struct {
		Code   string `json:"code"`
		Error  string `json:"error"`
		Detail string `json:"detail"`
	}
	_ = json.Unmarshal(raw, &p)
	code := p.Code
	if code == "" {
		code = p.Error
	}
	if code == "" {
		// Every error of Kura has a code. Nothing of a foreign body is shown.
		return &APIError{Status: status, notKura: true}
	}
	detail := singleLine(p.Detail, 300)
	if c.token != "" {
		detail = strings.ReplaceAll(detail, c.token, "[redacted]")
	}
	return &APIError{Status: status, Code: code, Detail: detail}
}

// NewClient creates a Client targeting baseURL (validated HTTPS or loopback HTTP).
func NewClient(baseURL, token, version string) (*Client, error) {
	norm, err := ValidateServerURL(baseURL)
	if err != nil {
		return nil, err
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.IdleConnTimeout = 90 * time.Second
	if tr.TLSClientConfig == nil {
		tr.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	} else if tr.TLSClientConfig.MinVersion < tls.VersionTLS12 {
		tr.TLSClientConfig.MinVersion = tls.VersionTLS12
	}
	return &Client{
		baseURL: norm,
		token:   token,
		version: version,
		http: &http.Client{
			Transport: tr,
			// Never follow redirects when sending bearer tokens.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

func (c *Client) endpoint(path string) (string, error) {
	u, err := url.Parse(c.baseURL)
	if err != nil {
		return "", err
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/api/v1/runner" + path
	u.RawPath = ""
	return u.String(), nil
}

func (c *Client) post(ctx context.Context, path string, auth bool, timeout time.Duration, reqBody, out any) error {
	if c.halted.Load() {
		return errProxyBlocked
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	target, err := c.endpoint(path)
	if err != nil {
		return err
	}
	var bodyReader io.Reader
	if reqBody != nil {
		raw, err := json.Marshal(reqBody)
		if err != nil {
			return err
		}
		bodyReader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bodyReader)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if c.version != "" {
		req.Header.Set("User-Agent", "kura-runner/"+c.version)
	}
	if auth {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}

	res, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(res.Body, maxResponseBytes))
	if err != nil {
		return err
	}
	if res.StatusCode >= 300 && res.StatusCode < 400 {
		return &APIError{Status: res.StatusCode, Code: "redirect", Detail: "unexpected redirect from server"}
	}
	if res.StatusCode >= 400 {
		return c.apiError(res.StatusCode, raw)
	}
	if out == nil || len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("invalid response from %s: %w", path, err)
	}
	return nil
}

// Pair exchanges a one-time pairing code for a runner token.
func (c *Client) Pair(ctx context.Context, req PairRequest) (PairResponse, error) {
	var out PairResponse
	err := c.post(ctx, "/pair", false, callTimeout, req, &out)
	return out, err
}

// Poll reports runner state and waits for jobs, inputs, and stop commands.
func (c *Client) Poll(ctx context.Context, req PollRequest) (PollResponse, error) {
	var out PollResponse
	if req.Running == nil {
		req.Running = []RunningJob{}
	}
	err := c.post(ctx, "/poll", true, pollTimeout, req, &out)
	return out, err
}

// AckInputs confirms delivery of input items for a job.
func (c *Client) AckInputs(ctx context.Context, jobID string, req InputsAckRequest) error {
	return c.post(ctx, "/jobs/"+url.PathEscape(jobID)+"/inputs", true, callTimeout, req, nil)
}

// SetSession records the program session ID for a job attempt.
func (c *Client) SetSession(ctx context.Context, jobID string, req SessionRequest) error {
	return c.post(ctx, "/jobs/"+url.PathEscape(jobID)+"/session", true, callTimeout, req, nil)
}

// SendSteps uploads a batch of timeline steps for a job attempt.
func (c *Client) SendSteps(ctx context.Context, jobID string, req StepsRequest) error {
	return c.post(ctx, "/jobs/"+url.PathEscape(jobID)+"/steps", true, callTimeout, req, nil)
}

// EndJob reports job completion for an attempt.
func (c *Client) EndJob(ctx context.Context, jobID string, req EndRequest) error {
	if req.Usage == nil {
		req.Usage = []program.Usage{}
	}
	return c.post(ctx, "/jobs/"+url.PathEscape(jobID)+"/end", true, callTimeout, req, nil)
}

// GitToken requests a short-lived repository token for one job attempt.
func (c *Client) GitToken(ctx context.Context, jobID string, req GitTokenRequest) (GitTokenResponse, error) {
	var out GitTokenResponse
	path := "/jobs/" + url.PathEscape(jobID) + "/git"
	req.ThroughServer = req.For == "push"
	err := c.post(ctx, path, true, callTimeout, req, &out)
	if req.ThroughServer && isUnexpectedProperty(err, "through_server") {
		req.ThroughServer = false
		err = c.post(ctx, path, true, callTimeout, req, &out)
	}
	return out, err
}

// pushAccess says where a push goes: to the server, which the runner token opens, or at
// an older server to the repository itself with the token that it answered.
func (c *Client) pushAccess(resp GitTokenResponse) (repo.PushAccess, error) {
	if resp.PushPath == "" {
		return repo.PushAccess{Token: resp.Token}, nil
	}
	// The server names a path below its own address only, so the runner token goes nowhere else.
	target, err := c.endpoint(resp.PushPath)
	if err != nil {
		return repo.PushAccess{}, err
	}
	return repo.PushAccess{URL: target, Token: c.token}, nil
}

// PullRequest opens or finds the pull request for the pushed branch.
func (c *Client) PullRequest(ctx context.Context, jobID string, req PullRequestRequest) (PullRequestResponse, error) {
	var out PullRequestResponse
	err := c.post(ctx, "/jobs/"+url.PathEscape(jobID)+"/pull-request", true, callTimeout, req, &out)
	return out, err
}

// ReportPaths sends the git-derived changed paths of the job branch after a turn.
func (c *Client) ReportPaths(ctx context.Context, jobID string, req PathsRequest) error {
	return c.post(ctx, "/jobs/"+url.PathEscape(jobID)+"/paths", true, callTimeout, req, nil)
}

// WorktreeGitToken asks for the access to push for a worktree action of repoName.
func (c *Client) WorktreeGitToken(ctx context.Context, actionID, repoName string) (GitTokenResponse, error) {
	var out GitTokenResponse
	// An older server reads no body here and answers with a token that writes.
	err := c.post(ctx, "/worktrees/"+url.PathEscape(actionID)+"/git", true, callTimeout, map[string]any{"through_server": true, "repo": repoName}, &out)
	return out, err
}

// ReportWorktreeAction sends the result of a worktree discard or push action.
func (c *Client) ReportWorktreeAction(ctx context.Context, actionID string, req WorktreeActionResult) error {
	return c.post(ctx, "/worktrees/"+url.PathEscape(actionID)+"/result", true, callTimeout, req, nil)
}

// GitActionToken requests a short-lived repository token for a program-free git action.
func (c *Client) GitActionToken(ctx context.Context, actionID, purpose string) (GitTokenResponse, error) {
	var out GitTokenResponse
	path := "/git-actions/" + url.PathEscape(actionID) + "/git"
	req := GitTokenRequest{For: purpose, ThroughServer: purpose == "push"}
	body := func() map[string]any {
		b := map[string]any{"for": req.For}
		if req.ThroughServer {
			b["through_server"] = true
		}
		return b
	}
	err := c.post(ctx, path, true, callTimeout, body(), &out)
	if req.ThroughServer && isUnexpectedProperty(err, "through_server") {
		req.ThroughServer = false
		err = c.post(ctx, path, true, callTimeout, body(), &out)
	}
	return out, err
}

// ReportGitAction sends the result of a program-free git action.
func (c *Client) ReportGitAction(ctx context.Context, actionID string, req GitActionResult) error {
	return c.post(ctx, "/git-actions/"+url.PathEscape(actionID)+"/result", true, callTimeout, req, nil)
}

// HasOpenQuestion reports whether the issue for this job attempt currently has an open question.
func (c *Client) HasOpenQuestion(ctx context.Context, jobID string, attempt int) (bool, error) {
	if c.halted.Load() {
		return false, errProxyBlocked
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	target, err := c.endpoint(fmt.Sprintf("/jobs/%s/open-question?attempt=%d", url.PathEscape(jobID), attempt))
	if err != nil {
		return false, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return false, err
	}
	req.Header.Set("Accept", "application/json")
	if c.version != "" {
		req.Header.Set("User-Agent", "kura-runner/"+c.version)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	res, err := c.http.Do(req)
	if err != nil {
		return false, err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxResponseBytes))
	if err != nil {
		return false, err
	}
	if res.StatusCode >= 400 {
		return false, c.apiError(res.StatusCode, raw)
	}
	var out struct {
		Open bool `json:"open"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return false, err
	}
	return out.Open, nil
}
