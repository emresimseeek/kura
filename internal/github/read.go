package github

import (
	"context"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Repo is a repository. Its ID stays when it is renamed or moved to another owner.
type Repo struct {
	ID int64 `json:"id"`
	// Name has the owner in front, such as nova-works/rocket.
	Name          string `json:"full_name"`
	Private       bool   `json:"private"`
	Archived      bool   `json:"archived"`
	DefaultBranch string `json:"default_branch"`
	URL           string `json:"html_url"`
	// HasIssues is false when its issues are switched off.
	HasIssues bool `json:"has_issues"`
}

// Release is a release or a draft.
type Release struct {
	ID    int64  `json:"id"`
	Tag   string `json:"tag_name"`
	Title string `json:"name"`
	Notes string `json:"body"`
	URL   string `json:"html_url"`
	// Target is the branch or commit that a draft will be made of.
	Target      string    `json:"target_commitish"`
	Draft       bool      `json:"draft"`
	Prerelease  bool      `json:"prerelease"`
	CreatedAt   time.Time `json:"created_at"`
	PublishedAt time.Time `json:"published_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// TagLost tells whether the tag of a draft is one that GitHub made up. It does that when
// a program changes a draft without naming the tag, and also forgets the one that it had.
func (r Release) TagLost() bool { return r.Draft && lostTag.MatchString(r.Tag) }

// Changed is when the release was changed last, as far as GitHub tells.
func (r Release) Changed() time.Time {
	out := r.CreatedAt
	for _, at := range []time.Time{r.PublishedAt, r.UpdatedAt} {
		if at.After(out) {
			out = at
		}
	}
	return out
}

// Tag is a tag with the commit it stands at.
type Tag struct {
	Name string
	SHA  string
}

// States of a pull request.
const (
	Open   = "open"
	Draft  = "draft"
	Merged = "merged"
	Closed = "closed"
)

// Pull is a pull request.
type Pull struct {
	Number int64
	Title  string
	// Text can be long and written by strangers. Look for keys in it and drop it.
	Text   string
	URL    string
	Author string
	Bot    bool
	State  string
	// Branch is where the work is, Base where it goes, and Head its newest commit.
	Branch, Base, Head string
	// Fork says that the branch is in another repository. Nobody needs rights for that.
	Fork bool
	// Association is what the author is to the repository, such as MEMBER.
	Association string
	CreatedAt   time.Time
	UpdatedAt   time.Time
	MergedAt    time.Time
	// Build is that of Head. Only Pulls fills it in, and only for apps.
	Build Build
}

// Outside tells whether the pull request comes from somebody without the right to
// write. A branch in the repository itself proves that right. For a fork only the
// word of GitHub about the author is left.
func (p Pull) Outside() bool {
	if !p.Fork {
		return false
	}
	switch p.Association {
	case "OWNER", "MEMBER", "COLLABORATOR":
		return false
	}
	return true
}

func stateOf(open, draft, merged bool) string {
	switch {
	case merged:
		return Merged
	case !open:
		return Closed
	case draft:
		return Draft
	}
	return Open
}

type restPull struct {
	Number int64  `json:"number"`
	Title  string `json:"title"`
	Body   string `json:"body"`
	URL    string `json:"html_url"`
	State  string `json:"state"`
	Draft  bool   `json:"draft"`
	User   *struct {
		Login string `json:"login"`
		Type  string `json:"type"`
	} `json:"user"`
	Head        restSide  `json:"head"`
	Base        restSide  `json:"base"`
	Association string    `json:"author_association"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
	MergedAt    time.Time `json:"merged_at"`
}

type restSide struct {
	Ref string `json:"ref"`
	SHA string `json:"sha"`
	// Repo is null when a fork was deleted.
	Repo *struct {
		ID int64 `json:"id"`
	} `json:"repo"`
}

func (p restPull) pull() Pull {
	out := Pull{
		Number: p.Number, Title: p.Title, Text: p.Body, URL: p.URL, State: stateOf(p.State == Open, p.Draft, !p.MergedAt.IsZero()),
		Branch: p.Head.Ref, Base: p.Base.Ref, Head: p.Head.SHA, Association: p.Association,
		Fork:      p.Head.Repo == nil || p.Base.Repo == nil || p.Head.Repo.ID != p.Base.Repo.ID,
		CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt, MergedAt: p.MergedAt,
	}
	if p.User != nil {
		// GraphQL names bots without this ending.
		out.Author, out.Bot = strings.TrimSuffix(p.User.Login, "[bot]"), p.User.Type == "Bot"
	}
	return out
}

// path is the address of a part of a repository. Names are checked before.
func path(repo, rest string) (string, error) {
	owner, name, ok := SplitName(repo)
	if !ok {
		return "", &Error{Kind: Refused, Message: "this is not the name of a repository"}
	}
	return "/repos/" + url.PathEscape(owner) + "/" + url.PathEscape(name) + rest, nil
}

// Me is whom the token of a person belongs to. An app has nobody.
func (c *Client) Me(ctx context.Context) (Owner, error) {
	var out Owner
	_, err := c.get(ctx, "/user", "", &out)
	return out, err
}

// User reads the public profile of a user or bot account (such as "<slug>[bot]").
func (c *Client) User(ctx context.Context, username string) (Owner, error) {
	var out Owner
	if username == "" {
		return out, &Error{Kind: Refused, Message: "username is required"}
	}
	_, err := c.get(ctx, "/users/"+url.PathEscape(username), "", &out)
	if err == nil && out.ID == 0 {
		err = down("the answer lacks the user")
	}
	return out, err
}

// Repos lists the repositories that the sign-in may read, by name for a token.
func (c *Client) Repos(ctx context.Context) ([]Repo, error) {
	out := []Repo{}
	if !c.builds {
		_, err := each(ctx, c, "/user/repos?per_page="+strconv.Itoa(perPage), "", func(page []Repo) bool {
			out = append(out, page...)
			return true
		})
		return out, err
	}
	type repos struct {
		Repositories []Repo `json:"repositories"`
	}
	_, err := each(ctx, c, "/installation/repositories?per_page="+strconv.Itoa(perPage), "", func(page repos) bool {
		out = append(out, page.Repositories...)
		return true
	})
	return out, err
}

// Repo reads a repository by its name. After a renaming GitHub leads on from the
// old one, until somebody else takes it: compare the ID, and look into Repos when
// it is another one.
func (c *Client) Repo(ctx context.Context, repo, etag string) (Repo, string, error) {
	var out Repo
	target, err := path(repo, "")
	if err != nil {
		return out, "", err
	}
	h, err := c.get(ctx, target, etag, &out)
	return out, h.Get("Etag"), err
}

// Head is the newest commit of a branch.
func (c *Client) Head(ctx context.Context, repo, branch, etag string) (sha, newEtag string, err error) {
	target, err := path(repo, "/branches/"+url.PathEscape(branch))
	if err != nil {
		return "", "", err
	}
	var out struct {
		Commit struct {
			SHA string `json:"sha"`
		} `json:"commit"`
	}
	h, err := c.get(ctx, target, etag, &out)
	if err == nil && out.Commit.SHA == "" {
		err = down("the answer lacks the commit")
	}
	return out.Commit.SHA, h.Get("Etag"), err
}

// Releases reads the newest 100 releases, or with all every one of them. Drafts
// are in it only when GitHub shows them to this sign-in. What is missing in a
// list is gone only if the list is complete.
func (c *Client) Releases(ctx context.Context, repo, etag string, all bool) (list []Release, newEtag string, complete bool, err error) {
	target, err := path(repo, "/releases?per_page="+strconv.Itoa(perPage))
	if err != nil {
		return nil, "", false, err
	}
	seen := map[int64]bool{}
	got, err := each(ctx, c, target, etag, func(page []Release) bool {
		for _, r := range page {
			// One that is published meanwhile pushes others to the next page.
			if !seen[r.ID] {
				seen[r.ID] = true
				list = append(list, r)
			}
		}
		return all
	})
	return list, got.etag, got.complete, err
}

// Tags reads all tags. The etag is empty when there is more than one page, because
// it says nothing about the others.
func (c *Client) Tags(ctx context.Context, repo, etag string) (list []Tag, newEtag string, complete bool, err error) {
	target, err := path(repo, "/tags?per_page="+strconv.Itoa(perPage))
	if err != nil {
		return nil, "", false, err
	}
	type tag struct {
		Name   string `json:"name"`
		Commit struct {
			SHA string `json:"sha"`
		} `json:"commit"`
	}
	seen := map[string]bool{}
	got, err := each(ctx, c, target, etag, func(page []tag) bool {
		for _, t := range page {
			if !seen[t.Name] {
				seen[t.Name] = true
				list = append(list, Tag{t.Name, t.Commit.SHA})
			}
		}
		return true
	})
	if got.pages > 1 {
		got.etag = ""
	}
	return list, got.etag, got.complete, err
}

// ChangedPulls reads the pull requests that changed at or after since, the last
// one first. Take the time of the first one as the next since. A pull request that
// changes while the list is read is in the next one.
func (c *Client) ChangedPulls(ctx context.Context, repo string, since time.Time, etag string) (list []Pull, newEtag string, complete bool, err error) {
	return c.pulls(ctx, repo, "state=all&sort=updated&direction=desc", etag, func(p Pull) bool { return !p.UpdatedAt.Before(since) })
}

// OpenPulls reads all pull requests that are open, the oldest first.
func (c *Client) OpenPulls(ctx context.Context, repo string) (list []Pull, complete bool, err error) {
	list, _, complete, err = c.pulls(ctx, repo, "state=open&sort=created&direction=asc", "", func(Pull) bool { return true })
	return list, complete, err
}

func (c *Client) pulls(ctx context.Context, repo, query, etag string, wanted func(Pull) bool) (list []Pull, newEtag string, complete bool, err error) {
	target, err := path(repo, "/pulls?"+query+"&per_page="+strconv.Itoa(perPage))
	if err != nil {
		return nil, "", false, err
	}
	seen, ended := map[int64]bool{}, false
	got, err := each(ctx, c, target, etag, func(page []restPull) bool {
		for _, raw := range page {
			p := raw.pull()
			if !wanted(p) {
				ended = true
				return false
			}
			if !seen[p.Number] {
				seen[p.Number] = true
				list = append(list, p)
			}
		}
		return true
	})
	return list, got.etag, got.complete || ended, err
}
