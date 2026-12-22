package github

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Why an issue was closed. An old one has no reason. Reopened is for an open one.
const (
	Completed  = "completed"
	NotPlanned = "not_planned"
	Duplicate  = "duplicate"
	Reopened   = "reopened"
)

// User is a person or bot. The ID stays when the name changes. An account that was
// deleted has neither.
type User struct {
	ID    int64
	Login string
	Bot   bool
}

type restUser struct {
	ID    int64  `json:"id"`
	Login string `json:"login"`
	Type  string `json:"type"`
}

func (u *restUser) user() User {
	if u == nil {
		return User{}
	}
	return User{ID: u.ID, Login: strings.TrimSuffix(u.Login, "[bot]"), Bot: u.Type == "Bot"}
}

// Issue is an issue, never a pull request. Title and Text can be written by strangers.
type Issue struct {
	ID        int64
	Number    int64
	Title     string
	Text      string
	URL       string
	Author    User
	Assignees []User
	Labels    []string
	// Type is the name of the type that an organization gave it.
	Type string
	// Milestone is its title.
	Milestone string
	// Parent is the number of the issue above it, when that is in the same repository.
	Parent int64
	// Children and Comments count what Children and IssueComments read.
	Children, Comments int
	// State is Open or Closed, and Reason why it was closed, or that it was opened again.
	State, Reason string
	CreatedAt     time.Time
	UpdatedAt     time.Time
	ClosedAt      time.Time
}

type restIssue struct {
	ID        int64      `json:"id"`
	Number    int64      `json:"number"`
	Title     string     `json:"title"`
	Body      string     `json:"body"`
	URL       string     `json:"html_url"`
	Repo      string     `json:"repository_url"`
	User      *restUser  `json:"user"`
	Assignees []restUser `json:"assignees"`
	Labels    []struct {
		Name string `json:"name"`
	} `json:"labels"`
	Type *struct {
		Name string `json:"name"`
	} `json:"type"`
	Milestone *struct {
		Title string `json:"title"`
	} `json:"milestone"`
	Parent   string `json:"parent_issue_url"`
	Children struct {
		Total int `json:"total"`
	} `json:"sub_issues_summary"`
	Comments  int       `json:"comments"`
	State     string    `json:"state"`
	Reason    string    `json:"state_reason"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	ClosedAt  time.Time `json:"closed_at"`
	// Pull is there for a pull request, which these lists have as well.
	Pull *struct{} `json:"pull_request"`
}

// at takes the address of an issue in the API apart.
func at(address string) (repo string, number int64) {
	parts := strings.Split(strings.TrimPrefix(address, Host+"/repos/"), "/")
	if len(parts) != 4 || parts[2] != "issues" {
		return "", 0
	}
	number, err := strconv.ParseInt(parts[3], 10, 64)
	if err != nil {
		return "", 0
	}
	return parts[0] + "/" + parts[1], number
}

func (r restIssue) issue() Issue {
	out := Issue{ID: r.ID, Number: r.Number, Title: r.Title, Text: r.Body, URL: r.URL, Author: r.User.user(), Labels: []string{},
		Children: r.Children.Total, Comments: r.Comments, State: r.State, Reason: r.Reason, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt, ClosedAt: r.ClosedAt}
	if r.State == Open && r.Reason != Reopened {
		out.Reason = ""
	}
	for i := range r.Assignees {
		out.Assignees = append(out.Assignees, r.Assignees[i].user())
	}
	for _, l := range r.Labels {
		out.Labels = append(out.Labels, l.Name)
	}
	if r.Type != nil {
		out.Type = r.Type.Name
	}
	if r.Milestone != nil {
		out.Milestone = r.Milestone.Title
	}
	if repo, number := at(r.Parent); strings.EqualFold(repo, strings.TrimPrefix(r.Repo, Host+"/repos/")) {
		out.Parent = number
	}
	return out
}

// Issues hands every issue of a repository to use, open and closed, the oldest first.
// What was missing is gone only if the list is complete, and even then ask Issue: one
// that is deleted meanwhile hides another one.
func (c *Client) Issues(ctx context.Context, repo string, use func(Issue)) (complete bool, err error) {
	seen := map[int64]bool{}
	got, err := c.issues(ctx, repo, "state=all&sort=created&direction=asc", "", func(i Issue) {
		if !seen[i.Number] {
			seen[i.Number] = true
			use(i)
		}
	})
	return got.complete, err
}

// ChangedIssues reads the issues that changed at or after since, the last one first. Take
// the time of the first one as the next since. A deleted one is in no list, and one that
// changes while the list is read is in the next. The etag is for the same since.
func (c *Client) ChangedIssues(ctx context.Context, repo string, since time.Time, etag string) (list []Issue, newEtag string, complete bool, err error) {
	seen := map[int64]bool{}
	got, err := c.issues(ctx, repo, "state=all&sort=updated&direction=desc"+sinceQuery(since), etag, func(i Issue) {
		if !seen[i.Number] {
			seen[i.Number] = true
			list = append(list, i)
		}
	})
	return list, got.etag, got.complete, err
}

// sinceQuery asks from a second earlier, because the documentation says after and not at.
func sinceQuery(since time.Time) string {
	if since.IsZero() {
		return ""
	}
	return "&since=" + url.QueryEscape(since.Add(-time.Second).UTC().Format(time.RFC3339))
}

func (c *Client) issues(ctx context.Context, repo, query, etag string, use func(Issue)) (read, error) {
	target, err := path(repo, "/issues?"+query+"&per_page="+strconv.Itoa(perPage))
	if err != nil {
		return read{}, err
	}
	return each(ctx, c, target, etag, func(page []restIssue) bool {
		for _, raw := range page {
			if raw.Pull == nil {
				use(raw.issue())
			}
		}
		return true
	})
}

// Fate says where an issue is that was asked for by its number.
type Fate string

const (
	Here Fate = "here"
	// Deleted is certain. Only somebody who can read the repository learns it.
	Deleted Fate = "deleted"
	// Moved is in another repository now.
	Moved Fate = "moved"
	// Hidden is not there: deleted, moved out of sight, or never seen.
	Hidden Fate = "hidden"
)

// Issue reads one issue. When it is not Here the rest is empty, also for one that was
// moved, because the people here may not know the other repository.
func (c *Client) Issue(ctx context.Context, repo string, number int64) (Issue, Fate, error) {
	target, err := path(repo, "/issues/"+strconv.FormatInt(number, 10))
	if err != nil {
		return Issue{}, "", err
	}
	var raw restIssue
	_, err = c.get(ctx, target, "", &raw)
	if e, ok := errors.AsType[*Error](err); ok && e.Kind == Gone {
		if e.Status == http.StatusGone {
			return Issue{}, Deleted, nil
		}
		return Issue{}, Hidden, nil
	}
	if err != nil {
		return Issue{}, "", err
	}
	if raw.Number != number || !strings.EqualFold(raw.Repo, Host+"/repos/"+repo) {
		return Issue{}, Moved, nil
	}
	if raw.Pull != nil {
		return Issue{}, Hidden, nil
	}
	return raw.issue(), Here, nil
}

// Children reads the numbers of the issues below one, without those of other
// repositories. Issue.Parent says the same from below.
func (c *Client) Children(ctx context.Context, repo string, number int64) ([]int64, error) {
	target, err := path(repo, "/issues/"+strconv.FormatInt(number, 10)+"/sub_issues?per_page="+strconv.Itoa(perPage))
	if err != nil {
		return nil, err
	}
	out := []int64{}
	_, err = each(ctx, c, target, "", func(page []restIssue) bool {
		for _, raw := range page {
			if strings.EqualFold(raw.Repo, Host+"/repos/"+repo) {
				out = append(out, raw.Number)
			}
		}
		return true
	})
	return out, err
}

// IssueComment is a comment on an issue.
type IssueComment struct {
	ID int64
	// Issue is the number of its issue.
	Issue     int64
	Text      string
	URL       string
	Author    User
	CreatedAt time.Time
	UpdatedAt time.Time
}

type restComment struct {
	ID        int64     `json:"id"`
	Body      string    `json:"body"`
	URL       string    `json:"html_url"`
	Issue     string    `json:"issue_url"`
	User      *restUser `json:"user"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// onPull tells it from one on an issue. Only the address for people says that.
func (r restComment) onPull() bool {
	parts := strings.Split(strings.TrimPrefix(r.URL, Web+"/"), "/")
	return len(parts) > 2 && parts[2] == "pull"
}

func (r restComment) comment() IssueComment {
	_, number := at(r.Issue)
	return IssueComment{ID: r.ID, Issue: number, Text: r.Body, URL: r.URL, Author: r.User.user(), CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt}
}

// IssueComments reads the comments of one issue, the oldest first.
func (c *Client) IssueComments(ctx context.Context, repo string, number int64) (list []IssueComment, complete bool, err error) {
	list, _, complete, err = c.comments(ctx, repo, "/issues/"+strconv.FormatInt(number, 10)+"/comments?", "")
	return list, complete, err
}

// ChangedComments reads the comments of all issues that changed at or after since, the
// last one first, as ChangedIssues does. Those on pull requests are left out.
func (c *Client) ChangedComments(ctx context.Context, repo string, since time.Time, etag string) (list []IssueComment, newEtag string, complete bool, err error) {
	return c.comments(ctx, repo, "/issues/comments?sort=updated&direction=desc"+sinceQuery(since)+"&", etag)
}

func (c *Client) comments(ctx context.Context, repo, rest, etag string) (list []IssueComment, newEtag string, complete bool, err error) {
	target, err := path(repo, rest+"per_page="+strconv.Itoa(perPage))
	if err != nil {
		return nil, "", false, err
	}
	seen := map[int64]bool{}
	got, err := each(ctx, c, target, etag, func(page []restComment) bool {
		for _, raw := range page {
			if !seen[raw.ID] && !raw.onPull() {
				seen[raw.ID] = true
				list = append(list, raw.comment())
			}
		}
		return true
	})
	return list, got.etag, got.complete, err
}

// Label is a label of a repository.
type Label struct {
	Name string `json:"name"`
	// Color has six digits and no # in front.
	Color string `json:"color"`
}

// Labels reads all labels of a repository.
func (c *Client) Labels(ctx context.Context, repo string) ([]Label, error) {
	return whole[Label](ctx, c, repo, "/labels?")
}

// Milestone is a milestone of a repository.
type Milestone struct {
	Number int64     `json:"number"`
	Title  string    `json:"title"`
	State  string    `json:"state"`
	DueOn  time.Time `json:"due_on"`
}

// Milestones reads all milestones of a repository, also closed ones.
func (c *Client) Milestones(ctx context.Context, repo string) ([]Milestone, error) {
	return whole[Milestone](ctx, c, repo, "/milestones?state=all&")
}

func whole[T any](ctx context.Context, c *Client, repo, rest string) ([]T, error) {
	target, err := path(repo, rest+"per_page="+strconv.Itoa(perPage))
	if err != nil {
		return nil, err
	}
	out := []T{}
	_, err = each(ctx, c, target, "", func(page []T) bool {
		out = append(out, page...)
		return true
	})
	return out, err
}

var loginName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,99}$`)

// MayWrite tells whether somebody may write to a repository. What GitHub says beside a
// text, such as MEMBER, does not tell that: a member of an organization may only read,
// and one who hides the membership looks like a stranger. Whoever GitHub does not know
// may not, and a bot is never asked about.
func (c *Client) MayWrite(ctx context.Context, repo string, who User) (bool, error) {
	if who.Bot || !loginName.MatchString(who.Login) {
		return false, nil
	}
	target, err := path(repo, "/collaborators/"+url.PathEscape(who.Login)+"/permission")
	if err != nil {
		return false, err
	}
	var out struct {
		Permission string    `json:"permission"`
		User       *restUser `json:"user"`
	}
	if _, err := c.get(ctx, target, "", &out); KindOf(err) == Gone {
		return false, nil
	} else if err != nil {
		return false, err
	}
	// Somebody else can have the name by now.
	same := out.User != nil && out.User.ID == who.ID
	return same && (out.Permission == "admin" || out.Permission == "write"), nil
}

// IssueURL is the page of an issue.
func IssueURL(repo string, number int64) string {
	return RepoURL(repo) + "/issues/" + strconv.FormatInt(number, 10)
}
