package github

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
)

// MaxChanges is how many commits of one comparison are read at most.
const MaxChanges = 2000

// Build is the combined result of all checks of a commit.
type Build struct {
	// State is running, passed or failed, and empty when there are no checks.
	State string
	URL   string
}

// Commit is a commit with the pull requests that brought it.
type Commit struct {
	SHA string
	// Title is the first line of the message, Text the rest.
	Title, Text string
	URL         string
	Author      string
	Bot         bool
	At          time.Time
	// Merge says that it only joins two branches.
	Merge bool
	Pulls []PullRef
}

// PullRef names a pull request. Pulls reads the rest.
type PullRef struct {
	Number int64
	Merged bool
	Base   string
}

// Range is what Compare and History find.
type Range struct {
	// Head is the commit at the end.
	Head    string
	Commits []Commit
	// Total counts those that were left out as well.
	Total int
	More  bool
	// Unrelated says that both sides have no common ground, or that one of them is
	// not there. Then there are no commits.
	Unrelated bool
}

type graphError struct {
	Type    string `json:"type"`
	Message string `json:"message"`
	Path    []any  `json:"path"`
}

func (e graphError) path() string {
	parts := make([]string, len(e.Path))
	for i, p := range e.Path {
		parts[i] = fmt.Sprint(p)
	}
	return strings.Join(parts, ".")
}

// absent tells whether something is simply not there. Any other error, such as one
// about time that ran out, must not pass for that.
func (e graphError) absent() bool { return e.Type == "NOT_FOUND" || e.Type == "UNPROCESSABLE" }

// hidden is a part that this sign-in may not see.
func (e graphError) hidden() bool { return e.Type == "FORBIDDEN" }

// graph runs a query. Errors that skip accepts are left out, and their part of the
// answer is null.
func (c *Client) graph(ctx context.Context, query string, vars map[string]any, skip func(e graphError) bool, out any) error {
	var answer struct {
		Data   json.RawMessage `json:"data"`
		Errors []graphError    `json:"errors"`
	}
	h, err := c.do(ctx, http.MethodPost, "/graphql", "", map[string]any{"query": query, "variables": vars}, &answer)
	if err != nil {
		return err
	}
	for _, e := range answer.Errors {
		if until, limited := graphLimited(h, e, c.api.now()); limited {
			err := &Error{Kind: Limited, Status: http.StatusOK, Until: until, Message: short(e.Message)}
			c.note(graphLimit, h, err)
			return err
		}
	}
	for _, e := range answer.Errors {
		if skip(e) {
			continue
		}
		kind := Down
		switch {
		case e.absent():
			kind = Gone
		case e.hidden():
			kind = NoAccess
		}
		return &Error{Kind: kind, Status: http.StatusOK, Message: short(e.Message)}
	}
	if err := json.Unmarshal(answer.Data, out); err != nil {
		return down("the answer cannot be read")
	}
	return nil
}

// graphLimited is limitOf for an answer with the status of a success. Another
// error with a name of its own stays that, even if the call used up the limit.
func graphLimited(h http.Header, e graphError, now time.Time) (time.Time, bool) {
	if e.Type == "RATE_LIMITED" {
		return limitOf(http.StatusTooManyRequests, h, e.Message, now)
	}
	if e.Type != "" && h.Get("Retry-After") == "" && !strings.Contains(strings.ToLower(e.Message), "rate limit") {
		return time.Time{}, false
	}
	return limitOf(http.StatusOK, h, e.Message, now)
}

func repoVars(repo string) (map[string]any, error) {
	owner, name, ok := SplitName(repo)
	if !ok {
		return nil, &Error{Kind: Refused, Message: "this is not the name of a repository"}
	}
	return map[string]any{"owner": owner, "name": name}, nil
}

const commitFields = `oid message url committedDate
	parents(first: 1) { totalCount }
	author { name user { login } }
	associatedPullRequests(first: 5) { nodes { number merged baseRefName } }`

type graphCommit struct {
	OID           string    `json:"oid"`
	Message       string    `json:"message"`
	URL           string    `json:"url"`
	CommittedDate time.Time `json:"committedDate"`
	Parents       struct {
		TotalCount int `json:"totalCount"`
	} `json:"parents"`
	Author *struct {
		Name string `json:"name"`
		User *struct {
			Login string `json:"login"`
		} `json:"user"`
	} `json:"author"`
	Pulls *struct {
		Nodes []*struct {
			Number      int64  `json:"number"`
			Merged      bool   `json:"merged"`
			BaseRefName string `json:"baseRefName"`
		} `json:"nodes"`
	} `json:"associatedPullRequests"`
}

func (g graphCommit) commit() Commit {
	out := Commit{SHA: g.OID, URL: g.URL, At: g.CommittedDate, Merge: g.Parents.TotalCount > 1}
	title, text, _ := strings.Cut(strings.TrimLeft(g.Message, "\r\n"), "\n")
	out.Title, out.Text = strings.TrimSpace(title), strings.TrimSpace(text)
	if g.Author != nil {
		out.Author = g.Author.Name
		if g.Author.User != nil {
			out.Author = g.Author.User.Login
		}
		// A bot has no user, only its name as the author.
		if name, bot := strings.CutSuffix(out.Author, "[bot]"); bot {
			out.Author, out.Bot = name, true
		}
	}
	if g.Pulls != nil {
		for _, p := range g.Pulls.Nodes {
			if p != nil {
				out.Pulls = append(out.Pulls, PullRef{p.Number, p.Merged, p.BaseRefName})
			}
		}
	}
	return out
}

type graphPage struct {
	TotalCount int `json:"totalCount"`
	PageInfo   struct {
		HasNextPage bool   `json:"hasNextPage"`
		EndCursor   string `json:"endCursor"`
	} `json:"pageInfo"`
	Nodes []*graphCommit `json:"nodes"`
}

// add takes a page and tells whether to read another one.
func (r *Range) add(page graphPage, limit int) bool {
	r.Total = page.TotalCount
	for _, g := range page.Nodes {
		if g == nil {
			continue
		}
		if len(r.Commits) == limit {
			r.More = true
			return false
		}
		r.Commits = append(r.Commits, g.commit())
	}
	r.More = page.PageInfo.HasNextPage
	return r.More && len(r.Commits) < limit && page.PageInfo.EndCursor != ""
}

const compareQuery = `query Compare($owner: String!, $name: String!, $base: String!, $head: String!, $after: String) {
	repository(owner: $owner, name: $name) { ref(qualifiedName: $base) { compare(headRef: $head) {
		headTarget { oid }
		commits(first: 100, after: $after) { totalCount pageInfo { hasNextPage endCursor } nodes { ` + commitFields + ` } }
	} } }
}`

// Compare reads the commits that head has and the tag base has not, at most limit.
// head is the name of a branch or tag. A head that moves meanwhile is an error of
// the kind Down, so the next round begins anew.
func (c *Client) Compare(ctx context.Context, repo, base, head string, limit int) (Range, error) {
	vars, err := repoVars(repo)
	if err != nil {
		return Range{}, err
	}
	vars["base"], vars["head"] = "refs/tags/"+base, head
	var out Range
	for {
		var answer struct {
			Repository *struct {
				Ref *struct {
					Compare *struct {
						HeadTarget struct {
							OID string `json:"oid"`
						} `json:"headTarget"`
						Commits graphPage `json:"commits"`
					} `json:"compare"`
				} `json:"ref"`
			} `json:"repository"`
		}
		missing := func(e graphError) bool {
			return e.absent() && (e.path() == "repository.ref" || e.path() == "repository.ref.compare")
		}
		if err := c.graph(ctx, compareQuery, vars, missing, &answer); err != nil {
			return Range{}, err
		}
		if answer.Repository == nil {
			return Range{}, &Error{Kind: Gone, Status: http.StatusOK, Message: "no such repository"}
		}
		if answer.Repository.Ref == nil || answer.Repository.Ref.Compare == nil {
			return Range{Unrelated: true}, nil
		}
		found := answer.Repository.Ref.Compare
		if out.Head != "" && out.Head != found.HeadTarget.OID {
			return Range{}, down("the branch moved while it was read")
		}
		out.Head = found.HeadTarget.OID
		if !out.add(found.Commits, limit) {
			return out, nil
		}
		vars["after"] = found.Commits.PageInfo.EndCursor
	}
}

const historyQuery = `query History($owner: String!, $name: String!, $head: String!, $after: String) {
	repository(owner: $owner, name: $name) { object(expression: $head) { ... on Commit {
		oid
		history(first: 100, after: $after) { totalCount pageInfo { hasNextPage endCursor } nodes { ` + commitFields + ` } }
	} } }
}`

// History reads all commits up to head, the last one first and at most limit. It is
// for the first release, which has none before it. head is a branch, a tag or a commit.
func (c *Client) History(ctx context.Context, repo, head string, limit int) (Range, error) {
	vars, err := repoVars(repo)
	if err != nil {
		return Range{}, err
	}
	vars["head"] = commitAt(head)
	var out Range
	for {
		var answer struct {
			Repository *struct {
				Object *struct {
					OID     string    `json:"oid"`
					History graphPage `json:"history"`
				} `json:"object"`
			} `json:"repository"`
		}
		if err := c.graph(ctx, historyQuery, vars, func(e graphError) bool { return e.absent() && e.path() == "repository.object" }, &answer); err != nil {
			return Range{}, err
		}
		if answer.Repository == nil {
			return Range{}, &Error{Kind: Gone, Status: http.StatusOK, Message: "no such repository"}
		}
		if answer.Repository.Object == nil || answer.Repository.Object.OID == "" {
			return Range{Unrelated: true}, nil
		}
		// The next pages are about the same commit, also when the branch has moved.
		out.Head = answer.Repository.Object.OID
		vars["head"] = out.Head
		if !out.add(answer.Repository.Object.History, limit) {
			return out, nil
		}
		vars["after"] = answer.Repository.Object.History.PageInfo.EndCursor
	}
}

// commitAt is the revision of the commit behind a name, also behind a tag that is
// an object of its own.
func commitAt(revision string) string { return revision + "^{commit}" }

// many asks for the same part of a repository several times, each with a value of
// its own. part gets the name of the variable. use gets the answers by index, and
// null for what is not there. Values are never put into the text of a query.
func (c *Client) many(ctx context.Context, operation, repo, kind, part string, values []any, size int, use func(i int, raw json.RawMessage) error) error {
	at := 0
	for chunk := range slices.Chunk(values, size) {
		vars, err := repoVars(repo)
		if err != nil {
			return err
		}
		var head, inner strings.Builder
		for i, v := range chunk {
			fmt.Fprintf(&head, ", $v%d: %s", i, kind)
			fmt.Fprintf(&inner, " a%d: %s", i, strings.ReplaceAll(part, "$v", fmt.Sprintf("$v%d", i)))
			vars[fmt.Sprintf("v%d", i)] = v
		}
		var answer struct {
			Repository map[string]json.RawMessage `json:"repository"`
		}
		query := "query " + operation + "($owner: String!, $name: String!" + head.String() + ") { repository(owner: $owner, name: $name) {" + inner.String() + " } }"
		// One that is missing or hidden does not hold back the others.
		if err := c.graph(ctx, query, vars, func(e graphError) bool {
			return (e.absent() || e.hidden()) && strings.HasPrefix(e.path(), "repository.")
		}, &answer); err != nil {
			return err
		}
		if answer.Repository == nil {
			return &Error{Kind: Gone, Status: http.StatusOK, Message: "no such repository"}
		}
		for i := range chunk {
			raw := answer.Repository[fmt.Sprintf("a%d", i)]
			if len(raw) == 0 || string(raw) == "null" {
				continue
			}
			if err := use(at+i, raw); err != nil {
				return down("the answer cannot be read")
			}
		}
		at += len(chunk)
	}
	return nil
}

const pullFields = `pullRequest(number: $v) {
	number title body url state isDraft headRefName baseRefName headRefOid isCrossRepository authorAssociation
	createdAt updatedAt mergedAt checksUrl author { __typename login }`

// Pulls reads pull requests by their numbers. Those that are not there are missing
// in the answer.
func (c *Client) Pulls(ctx context.Context, repo string, numbers []int64) ([]Pull, error) {
	values := make([]any, len(numbers))
	for i, n := range numbers {
		values[i] = n
	}
	part := pullFields
	if c.builds {
		part += " statusCheckRollup { state }"
	}
	out := []Pull{}
	err := c.many(ctx, "Pulls", repo, "Int!", part+" }", values, 25, func(_ int, raw json.RawMessage) error {
		var p struct {
			Number      int64     `json:"number"`
			Title       string    `json:"title"`
			Body        string    `json:"body"`
			URL         string    `json:"url"`
			State       string    `json:"state"`
			IsDraft     bool      `json:"isDraft"`
			Branch      string    `json:"headRefName"`
			Base        string    `json:"baseRefName"`
			Head        string    `json:"headRefOid"`
			Fork        bool      `json:"isCrossRepository"`
			Association string    `json:"authorAssociation"`
			CreatedAt   time.Time `json:"createdAt"`
			UpdatedAt   time.Time `json:"updatedAt"`
			MergedAt    time.Time `json:"mergedAt"`
			ChecksURL   string    `json:"checksUrl"`
			Author      *struct {
				Type  string `json:"__typename"`
				Login string `json:"login"`
			} `json:"author"`
			Rollup *rollup `json:"statusCheckRollup"`
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			return err
		}
		found := Pull{
			Number: p.Number, Title: p.Title, Text: p.Body, URL: p.URL, State: stateOf(p.State == "OPEN", p.IsDraft, p.State == "MERGED"),
			Branch: p.Branch, Base: p.Base, Head: p.Head, Fork: p.Fork, Association: p.Association,
			CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt, MergedAt: p.MergedAt, Build: p.Rollup.build(p.ChecksURL),
		}
		if p.Author != nil {
			found.Author, found.Bot = p.Author.Login, p.Author.Type == "Bot"
		}
		out = append(out, found)
		return nil
	})
	return out, err
}

type rollup struct {
	State string `json:"state"`
}

func (r *rollup) build(url string) Build {
	if r == nil {
		return Build{}
	}
	switch r.State {
	case "SUCCESS":
		return Build{"passed", url}
	case "FAILURE", "ERROR":
		return Build{"failed", url}
	case "PENDING", "EXPECTED":
		return Build{"running", url}
	}
	return Build{}
}

// Builds reads the results for commits, and for tags or branches by their whole
// names such as refs/tags/v1.0.0. Only apps get any. What has no checks, or is not
// there, is missing in the answer.
func (c *Client) Builds(ctx context.Context, repo string, revisions []string) (map[string]Build, error) {
	out := map[string]Build{}
	if !c.builds {
		return out, nil
	}
	values := make([]any, len(revisions))
	for i, r := range revisions {
		values[i] = commitAt(r)
	}
	err := c.many(ctx, "Builds", repo, "String!", `object(expression: $v) { ... on Commit { url statusCheckRollup { state } } }`, values, 50,
		func(i int, raw json.RawMessage) error {
			var found struct {
				URL    string  `json:"url"`
				Rollup *rollup `json:"statusCheckRollup"`
			}
			if err := json.Unmarshal(raw, &found); err != nil {
				return err
			}
			if b := found.Rollup.build(found.URL); b.State != "" {
				out[revisions[i]] = b
			}
			return nil
		})
	return out, err
}

// Commits reads single commits by their IDs, also shortened ones. Those that are
// not there are missing in the answer.
func (c *Client) Commits(ctx context.Context, repo string, shas []string) ([]Commit, error) {
	values := make([]any, len(shas))
	for i, sha := range shas {
		if !CommitID.MatchString(sha) {
			return nil, &Error{Kind: Refused, Message: "this is not the ID of a commit"}
		}
		values[i] = commitAt(sha)
	}
	out := []Commit{}
	err := c.many(ctx, "Commits", repo, "String!", `object(expression: $v) { ... on Commit { `+commitFields+` } }`, values, 50,
		func(_ int, raw json.RawMessage) error {
			var g graphCommit
			if err := json.Unmarshal(raw, &g); err != nil {
				return err
			}
			if g.OID != "" {
				out = append(out, g.commit())
			}
			return nil
		})
	return out, err
}

// TagTimes tells when tags were made: when somebody signed them, or otherwise when
// their commit was made. It is the date of a version without a release.
func (c *Client) TagTimes(ctx context.Context, repo string, names []string) (map[string]time.Time, error) {
	values := make([]any, len(names))
	for i, name := range names {
		values[i] = "refs/tags/" + name
	}
	out := map[string]time.Time{}
	err := c.many(ctx, "TagTimes", repo, "String!", `ref(qualifiedName: $v) { target {
		... on Commit { committedDate }
		... on Tag { tagger { date } target { ... on Commit { committedDate } } }
	} }`, values, 50, func(i int, raw json.RawMessage) error {
		var ref struct {
			Target *struct {
				CommittedDate time.Time `json:"committedDate"`
				Tagger        *struct {
					Date time.Time `json:"date"`
				} `json:"tagger"`
				Target *struct {
					CommittedDate time.Time `json:"committedDate"`
				} `json:"target"`
			} `json:"target"`
		}
		if err := json.Unmarshal(raw, &ref); err != nil || ref.Target == nil {
			return err
		}
		at := ref.Target.CommittedDate
		if ref.Target.Target != nil {
			at = ref.Target.Target.CommittedDate
		}
		if ref.Target.Tagger != nil && !ref.Target.Tagger.Date.IsZero() {
			at = ref.Target.Tagger.Date
		}
		if !at.IsZero() {
			out[names[i]] = at
		}
		return nil
	})
	return out, err
}
