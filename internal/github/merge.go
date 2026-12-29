package github

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
)

// RepoMergeSettings reports which merge methods a repository allows.
type RepoMergeSettings struct {
	AllowSquashMerge bool `json:"allow_squash_merge"`
	AllowMergeCommit bool `json:"allow_merge_commit"`
	AllowRebaseMerge bool `json:"allow_rebase_merge"`
}

// PreferredMergeMethod picks squash, then merge, then rebase among allowed methods.
func (s RepoMergeSettings) PreferredMergeMethod() string {
	switch {
	case s.AllowSquashMerge:
		return "squash"
	case s.AllowMergeCommit:
		return "merge"
	case s.AllowRebaseMerge:
		return "rebase"
	}
	return ""
}

// RepoMergeSettings reads the allowed merge methods for repo.
func (c *Client) RepoMergeSettings(ctx context.Context, repo string) (RepoMergeSettings, error) {
	target, err := path(repo, "")
	if err != nil {
		return RepoMergeSettings{}, err
	}
	var out RepoMergeSettings
	_, err = c.get(ctx, target, "", &out)
	return out, err
}

// MergePullInput describes a conditional pull request merge.
type MergePullInput struct {
	SHA           string  `json:"sha"`
	MergeMethod   string  `json:"merge_method,omitempty"`
	CommitTitle   *string `json:"commit_title,omitempty"`
	CommitMessage *string `json:"commit_message,omitempty"`
}

// MergePullResult is returned by GitHub when merging a pull request succeeds.
type MergePullResult struct {
	SHA     string `json:"sha"`
	Merged  bool   `json:"merged"`
	Message string `json:"message"`
}

// MergePull merges pull request number only when its head matches in.SHA.
func (c *Client) MergePull(ctx context.Context, repo string, number int64, in MergePullInput) (MergePullResult, error) {
	if !CommitID.MatchString(in.SHA) {
		return MergePullResult{}, &Error{Kind: Refused, Message: "head sha is required"}
	}
	if in.MergeMethod != "" && in.MergeMethod != "squash" && in.MergeMethod != "merge" && in.MergeMethod != "rebase" {
		return MergePullResult{}, &Error{Kind: Refused, Message: "unsupported merge method"}
	}
	target, err := path(repo, "/pulls/"+strconv.FormatInt(number, 10)+"/merge")
	if err != nil {
		return MergePullResult{}, err
	}
	var out MergePullResult
	_, err = c.do(ctx, http.MethodPut, target, "", in, &out)
	return out, err
}

// PullCommit identifies one commit on a pull request branch.
type PullCommit struct {
	SHA string `json:"sha"`
}

// PullCommits lists up to limit commits on a pull request (GitHub returns at most 250).
// truncated is true when more commits exist or the list reached limit with another page.
func (c *Client) PullCommits(ctx context.Context, repo string, number int64, limit int) (commits []PullCommit, truncated bool, err error) {
	if limit <= 0 {
		limit = 250
	}
	target, err := path(repo, "/pulls/"+strconv.FormatInt(number, 10)+"/commits?per_page="+strconv.Itoa(perPage))
	if err != nil {
		return nil, false, err
	}
	got, err := each(ctx, c, target, "", func(page []PullCommit) bool {
		for _, cm := range page {
			if len(commits) >= limit {
				truncated = true
				return false
			}
			commits = append(commits, cm)
		}
		return true
	})
	if err != nil {
		return nil, false, err
	}
	if !got.complete {
		truncated = true
	}
	return commits, truncated, nil
}

// CommitStatus reports the combined legacy commit status for a commit ref.
type CommitStatus struct {
	State      string `json:"state"`
	TotalCount int    `json:"total_count"`
}

// CommitStatus reads GET /repos/{owner}/{repo}/commits/{ref}/status.
func (c *Client) CommitStatus(ctx context.Context, repo, ref string) (CommitStatus, error) {
	target, err := path(repo, "/commits/"+url.PathEscape(ref)+"/status")
	if err != nil {
		return CommitStatus{}, err
	}
	var out CommitStatus
	_, err = c.get(ctx, target, "", &out)
	return out, err
}

const markPullReadyMutation = `mutation MarkPullReady($id: ID!) {
	markPullRequestReadyForReview(input: { pullRequestId: $id }) {
		pullRequest { id isDraft }
	}
}`

// MarkPullReady marks a draft pull request as ready for review using its GraphQL node ID.
func (c *Client) MarkPullReady(ctx context.Context, nodeID string) error {
	if nodeID == "" {
		return &Error{Kind: Refused, Message: "pull request node id is required"}
	}
	var answer struct {
		Mark struct {
			PullRequest *struct {
				ID      string `json:"id"`
				IsDraft bool   `json:"isDraft"`
			} `json:"pullRequest"`
		} `json:"markPullRequestReadyForReview"`
	}
	return c.graph(ctx, markPullReadyMutation, map[string]any{"id": nodeID}, func(graphError) bool { return false }, &answer)
}
