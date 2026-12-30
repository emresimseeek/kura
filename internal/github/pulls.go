package github

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

const (
	maxLogDownload = 16 << 20
	maxLogRedirect = 2
)

// PullDetail extends Pull with mergeability and draft metadata returned by single-PR endpoints.
type PullDetail struct {
	Pull
	NodeID         string
	Draft          bool
	Mergeable      *bool
	MergeableState string
}

type restPullDetail struct {
	restPull
	NodeID         string `json:"node_id"`
	Mergeable      *bool  `json:"mergeable"`
	MergeableState string `json:"mergeable_state"`
}

func (p restPullDetail) detail() PullDetail {
	return PullDetail{
		Pull:           p.restPull.pull(),
		NodeID:         p.NodeID,
		Draft:          p.Draft,
		Mergeable:      p.Mergeable,
		MergeableState: p.MergeableState,
	}
}

// CreatePullInput describes a pull request to open.
type CreatePullInput struct {
	Title string `json:"title"`
	Body  string `json:"body"`
	Head  string `json:"head"`
	Base  string `json:"base"`
	Draft bool   `json:"draft,omitempty"`
}

// Pull reads one pull request by number, including its mergeability fields.
func (c *Client) Pull(ctx context.Context, repo string, number int64) (PullDetail, error) {
	target, err := path(repo, "/pulls/"+strconv.FormatInt(number, 10))
	if err != nil {
		return PullDetail{}, err
	}
	var out restPullDetail
	_, err = c.get(ctx, target, "", &out)
	return out.detail(), err
}

// FindOpenPull returns the open pull request for head branch targeting base, or nil.
func (c *Client) FindOpenPull(ctx context.Context, repo, head, base string) (*PullDetail, error) {
	owner, _, ok := SplitName(repo)
	if !ok {
		return nil, &Error{Kind: Refused, Message: "this is not the name of a repository"}
	}
	q := url.Values{
		"state":    {"open"},
		"head":     {owner + ":" + head},
		"per_page": {"10"},
	}
	if base != "" {
		q.Set("base", base)
	}
	target, err := path(repo, "/pulls?"+q.Encode())
	if err != nil {
		return nil, err
	}
	var list []restPullDetail
	if _, err := c.get(ctx, target, "", &list); err != nil {
		return nil, err
	}
	for _, raw := range list {
		d := raw.detail()
		if !d.Fork && d.Branch == head && (base == "" || d.Base == base) {
			return &d, nil
		}
	}
	return nil, nil
}

// CreatePull opens a pull request in repo.
func (c *Client) CreatePull(ctx context.Context, repo string, in CreatePullInput) (PullDetail, error) {
	target, err := path(repo, "/pulls")
	if err != nil {
		return PullDetail{}, err
	}
	var out restPullDetail
	_, err = c.do(ctx, http.MethodPost, target, "", in, &out)
	return out.detail(), err
}

// UpdatePullInput describes fields to edit on an open pull request.
type UpdatePullInput struct {
	Title *string `json:"title,omitempty"`
	Body  *string `json:"body,omitempty"`
}

// UpdatePull edits the title and/or body of pull request number.
func (c *Client) UpdatePull(ctx context.Context, repo string, number int64, in UpdatePullInput) (PullDetail, error) {
	target, err := path(repo, "/pulls/"+strconv.FormatInt(number, 10))
	if err != nil {
		return PullDetail{}, err
	}
	var out restPullDetail
	_, err = c.do(ctx, http.MethodPatch, target, "", in, &out)
	return out.detail(), err
}

// UpdatePullBase changes the base branch of pull request number.
func (c *Client) UpdatePullBase(ctx context.Context, repo string, number int64, base string) (PullDetail, error) {
	target, err := path(repo, "/pulls/"+strconv.FormatInt(number, 10))
	if err != nil {
		return PullDetail{}, err
	}
	var out restPullDetail
	_, err = c.do(ctx, http.MethodPatch, target, "", map[string]string{"base": base}, &out)
	return out.detail(), err
}

// DeleteBranch removes refs/heads/{branch} in repo via DELETE /git/refs/heads/{branch}.
func (c *Client) DeleteBranch(ctx context.Context, repo, branch string) error {
	parts := strings.Split(branch, "/")
	for i, part := range parts {
		parts[i] = url.PathEscape(part)
	}
	target, err := path(repo, "/git/refs/heads/"+strings.Join(parts, "/"))
	if err != nil {
		return err
	}
	_, err = c.do(ctx, http.MethodDelete, target, "", nil, nil)
	return err
}

// CommitParent identifies one parent commit.
type CommitParent struct {
	SHA string `json:"sha"`
}

// CommitFile describes one changed file returned by GitHub's commit or compare endpoints.
type CommitFile struct {
	SHA              string `json:"sha"`
	Filename         string `json:"filename"`
	PreviousFilename string `json:"previous_filename"`
	Status           string `json:"status"`
	Additions        int    `json:"additions"`
	Deletions        int    `json:"deletions"`
	Changes          int    `json:"changes"`
	Patch            string `json:"patch"`
}

// CommitDetail holds parent commit SHAs and changed files for one commit.
type CommitDetail struct {
	SHA     string         `json:"sha"`
	Parents []CommitParent `json:"parents"`
	Files   []CommitFile   `json:"files"`
}

// Commit reads a single commit via GET /repos/{owner}/{repo}/commits/{ref}.
func (c *Client) Commit(ctx context.Context, repo, ref string) (CommitDetail, error) {
	target, err := path(repo, "/commits/"+url.PathEscape(ref))
	if err != nil {
		return CommitDetail{}, err
	}
	var out CommitDetail
	_, err = c.get(ctx, target, "", &out)
	return out, err
}

// BranchCompare summarizes how head relates to base via GitHub's REST compare endpoint.
type BranchCompare struct {
	Status          string `json:"status"`
	AheadBy         int    `json:"ahead_by"`
	BehindBy        int    `json:"behind_by"`
	TotalCommits    int    `json:"total_commits"`
	MergeBaseCommit struct {
		SHA string `json:"sha"`
	} `json:"merge_base_commit"`
	Files []CommitFile `json:"files"`
}

// CompareCommits compares two commits or refs (base...head) in repo.
func (c *Client) CompareCommits(ctx context.Context, repo, base, head string) (BranchCompare, error) {
	target, err := path(repo, "/compare/"+url.PathEscape(base)+"..."+url.PathEscape(head))
	if err != nil {
		return BranchCompare{}, err
	}
	var out BranchCompare
	_, err = c.get(ctx, target, "", &out)
	return out, err
}

// PullFile describes one changed file on a pull request.
type PullFile struct {
	Filename         string `json:"filename"`
	PreviousFilename string `json:"previous_filename"`
	Status           string `json:"status"`
}

// PullFiles lists up to limit changed files on a pull request using the client's rate limiter.
func (c *Client) PullFiles(ctx context.Context, repo string, number int64, limit int) (files []PullFile, truncated bool, err error) {
	if limit <= 0 {
		limit = 500
	}
	target, err := path(repo, "/pulls/"+strconv.FormatInt(number, 10)+"/files?per_page="+strconv.Itoa(perPage))
	if err != nil {
		return nil, false, err
	}
	got, err := each(ctx, c, target, "", func(page []PullFile) bool {
		for _, f := range page {
			if len(files) >= limit {
				truncated = true
				return false
			}
			files = append(files, f)
		}
		return true
	})
	if err != nil {
		return nil, false, err
	}
	if !got.complete {
		truncated = true
	}
	return files, truncated, nil
}

// CheckSuite is a GitHub check suite on a commit.
type CheckSuite struct {
	ID                   int64  `json:"id"`
	HeadSHA              string `json:"head_sha"`
	Status               string `json:"status"`
	Conclusion           string `json:"conclusion"`
	LatestCheckRunsCount int    `json:"latest_check_runs_count"`
	App                  *struct {
		Slug string `json:"slug"`
	} `json:"app"`
}

// CheckRun is one check inside a check suite.
type CheckRun struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	HeadSHA    string `json:"head_sha"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	URL        string `json:"html_url"`
	DetailsURL string `json:"details_url"`
	App        *struct {
		Slug string `json:"slug"`
	} `json:"app"`
}

// WorkflowRepo identifies a repository attached to a workflow run.
type WorkflowRepo struct {
	ID       int64  `json:"id"`
	FullName string `json:"full_name"`
}

// WorkflowRun is a GitHub Actions workflow run linked to a check suite.
type WorkflowRun struct {
	ID             int64         `json:"id"`
	WorkflowID     int64         `json:"workflow_id"`
	Name           string        `json:"name"`
	Path           string        `json:"path"`
	Event          string        `json:"event"`
	HeadBranch     string        `json:"head_branch"`
	CheckSuiteID   int64         `json:"check_suite_id"`
	HeadSHA        string        `json:"head_sha"`
	Status         string        `json:"status"`
	Conclusion     string        `json:"conclusion"`
	URL            string        `json:"html_url"`
	RunNumber      int64         `json:"run_number"`
	RunAttempt     int           `json:"run_attempt"`
	CreatedAt      string        `json:"created_at"`
	RunStartedAt   string        `json:"run_started_at"`
	UpdatedAt      string        `json:"updated_at"`
	Repository     *WorkflowRepo `json:"repository"`
	HeadRepository *WorkflowRepo `json:"head_repository"`
}

// WorkflowJobStep is one step inside a GitHub Actions workflow job.
type WorkflowJobStep struct {
	Name        string `json:"name"`
	Status      string `json:"status"`
	Conclusion  string `json:"conclusion"`
	Number      int    `json:"number"`
	StartedAt   string `json:"started_at"`
	CompletedAt string `json:"completed_at"`
}

// WorkflowJob is one job inside a GitHub Actions workflow run.
type WorkflowJob struct {
	ID          int64             `json:"id"`
	RunID       int64             `json:"run_id"`
	RunAttempt  int               `json:"run_attempt"`
	Name        string            `json:"name"`
	HeadSHA     string            `json:"head_sha"`
	Status      string            `json:"status"`
	Conclusion  string            `json:"conclusion"`
	URL         string            `json:"html_url"`
	CreatedAt   string            `json:"created_at"`
	StartedAt   string            `json:"started_at"`
	CompletedAt string            `json:"completed_at"`
	Steps       []WorkflowJobStep `json:"steps"`
}

// CheckSuites lists check suites for ref (a commit SHA, branch, or tag).
func (c *Client) CheckSuites(ctx context.Context, repo, ref string) ([]CheckSuite, error) {
	target, err := path(repo, "/commits/"+url.PathEscape(ref)+"/check-suites?per_page="+strconv.Itoa(perPage))
	if err != nil {
		return nil, err
	}
	type page struct {
		CheckSuites []CheckSuite `json:"check_suites"`
	}
	var out []CheckSuite
	_, err = each(ctx, c, target, "", func(p page) bool {
		out = append(out, p.CheckSuites...)
		return true
	})
	return out, err
}

// CheckRuns lists check runs belonging to a check suite.
func (c *Client) CheckRuns(ctx context.Context, repo string, suiteID int64) ([]CheckRun, error) {
	target, err := path(repo, "/check-suites/"+strconv.FormatInt(suiteID, 10)+"/check-runs?per_page="+strconv.Itoa(perPage))
	if err != nil {
		return nil, err
	}
	type page struct {
		CheckRuns []CheckRun `json:"check_runs"`
	}
	var out []CheckRun
	_, err = each(ctx, c, target, "", func(p page) bool {
		out = append(out, p.CheckRuns...)
		return true
	})
	return out, err
}

// WorkflowRunsForSuite lists GitHub Actions workflow runs for one check suite.
func (c *Client) WorkflowRunsForSuite(ctx context.Context, repo string, suiteID int64) ([]WorkflowRun, error) {
	target, err := path(repo, "/actions/runs?check_suite_id="+strconv.FormatInt(suiteID, 10)+"&per_page="+strconv.Itoa(perPage))
	if err != nil {
		return nil, err
	}
	type page struct {
		WorkflowRuns []WorkflowRun `json:"workflow_runs"`
	}
	var out []WorkflowRun
	_, err = each(ctx, c, target, "", func(p page) bool {
		out = append(out, p.WorkflowRuns...)
		return true
	})
	return out, err
}

// WorkflowJobs lists the latest jobs of a GitHub Actions workflow run.
func (c *Client) WorkflowJobs(ctx context.Context, repo string, runID int64) ([]WorkflowJob, error) {
	target, err := path(repo, "/actions/runs/"+strconv.FormatInt(runID, 10)+"/jobs?filter=latest&per_page="+strconv.Itoa(perPage))
	if err != nil {
		return nil, err
	}
	type page struct {
		Jobs []WorkflowJob `json:"jobs"`
	}
	var out []WorkflowJob
	_, err = each(ctx, c, target, "", func(p page) bool {
		out = append(out, p.Jobs...)
		return true
	})
	return out, err
}

var azureLogHost = regexp.MustCompile(`^(?:production)?resultssa[0-9]+\.blob\.core\.windows\.net$`)

func allowedLogURL(u *url.URL) bool {
	if u == nil || u.Scheme != "https" || u.User != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "api.github.com" ||
		host == "github.com" ||
		strings.HasSuffix(host, ".actions.githubusercontent.com") ||
		azureLogHost.MatchString(host)
}

// tailBuffer keeps only the last cap bytes written to it.
type tailBuffer struct {
	cap     int
	buf     []byte
	dropped bool
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	if t.cap <= 0 {
		if len(p) > 0 {
			t.dropped = true
		}
		return len(p), nil
	}
	if len(p) >= t.cap {
		if len(t.buf) > 0 || len(p) > t.cap {
			t.dropped = true
		}
		t.buf = append(t.buf[:0], p[len(p)-t.cap:]...)
		return len(p), nil
	}
	if overflow := len(t.buf) + len(p) - t.cap; overflow > 0 {
		t.dropped = true
		copy(t.buf, t.buf[overflow:])
		t.buf = t.buf[:len(t.buf)-overflow]
	}
	t.buf = append(t.buf, p...)
	return len(p), nil
}

// JobLog downloads the plain-text log of a GitHub Actions job and keeps at most
// maxTailBytes from the end. Redirects are followed without forwarding the token.
func (c *Client) JobLog(ctx context.Context, repo string, jobID int64, maxTailBytes int) (string, error) {
	if maxTailBytes <= 0 {
		return "", nil
	}
	var out string
	err := c.fetchJobLog(ctx, repo, jobID, func(r io.Reader) error {
		tb := &tailBuffer{cap: maxTailBytes}
		if _, err := io.Copy(tb, r); err != nil {
			return err
		}
		out = string(tb.buf)
		return nil
	})
	return out, err
}

func (c *Client) fetchJobLog(ctx context.Context, repo string, jobID int64, read func(io.Reader) error) error {
	target, err := path(repo, "/actions/jobs/"+strconv.FormatInt(jobID, 10)+"/logs")
	if err != nil {
		return err
	}
	c.calls.Lock()
	defer c.calls.Unlock()
	if err := c.waiting(restLimit); err != nil {
		return err
	}
	token, err := c.signer.token(ctx)
	if err != nil {
		return err
	}
	httpClient := c.api.client()
	httpClient.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	timed, cancel := context.WithTimeout(ctx, callTime)
	defer cancel()

	current := Host + target
	sendToken := true
	for hops := 0; hops <= maxLogRedirect; hops++ {
		req, err := http.NewRequestWithContext(timed, http.MethodGet, current, nil)
		if err != nil {
			return &Error{Kind: Refused, Message: "the address is not valid"}
		}
		req.Header.Set("User-Agent", "Kura")
		if sendToken {
			req.Header.Set("Accept", "application/vnd.github+json")
			req.Header.Set("X-GitHub-Api-Version", apiVersion)
			if token != "" {
				req.Header.Set("Authorization", "Bearer "+token)
			}
		}
		res, err := httpClient.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			// Never surface redirect URLs, query parameters, or tokens from transport errors.
			if sendToken {
				if e, ok := errors.AsType[*url.Error](err); ok {
					err = e.Err
				}
				msg := short(err.Error())
				if token != "" {
					msg = strings.ReplaceAll(msg, token, "[redacted]")
				}
				return down(msg)
			}
			return down("the log could not be fetched")
		}
		if sendToken && res.StatusCode >= 300 && res.StatusCode < 400 {
			loc := res.Header.Get("Location")
			_ = res.Body.Close()
			next, parseErr := url.Parse(loc)
			if parseErr != nil || !allowedLogURL(next) {
				return &Error{Kind: Refused, Message: "the log redirect address is not allowed"}
			}
			current = next.String()
			sendToken = false
			continue
		}
		defer res.Body.Close()
		if res.StatusCode < 200 || res.StatusCode > 299 {
			msg := res.Status
			if token != "" {
				msg = strings.ReplaceAll(msg, token, "[redacted]")
			}
			err := failure(res.StatusCode, res.Header, msg, c.api.now())
			if sendToken {
				c.note(restLimit, res.Header, err)
			}
			return err
		}
		if err := read(io.LimitReader(res.Body, maxLogDownload)); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return down("the log could not be read")
		}
		return nil
	}
	return &Error{Kind: Refused, Message: "too many log redirects"}
}
