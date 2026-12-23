package githubtest

import (
	"cmp"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/emresimseeek/kura/internal/github"
)

type issue struct {
	id, number, parent         int64
	title, text, author        string
	kind, milestone            string
	labels, assignees          []string
	state, reason              string
	created, updated, closedAt time.Time
	// movedTo is the address of an issue that is in another repository now.
	movedTo string
	deleted bool
}

type comment struct {
	id, on           int64
	author, text     string
	created, updated time.Time
}

type milestone struct {
	number int64
	title  string
	state  string
}

// Issue describes an issue. Only Title is needed.
type Issue struct {
	// Author is ada when empty, who may write. A name that ends with [bot] is a bot, and
	// ghost an account that was deleted.
	Title, Text, Author string
	// Labels and a Milestone are made when they are not there.
	Labels    []string
	Milestone string
	Assignees []string
	Type      string
	// Parent is the number of the issue above it.
	Parent int64
}

// Right gives somebody a right: admin, write, read or none. Without one everybody can
// read a public repository, and ada can write to all.
func (r *Repo) Right(login, permission string) {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	r.rights[login] = permission
}

// HideRights decides whether GitHub refuses to say what somebody may do, as it does for
// an app that may not ask.
func (f *Fake) HideRights(hide bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hidesRights = hide
}

func (r *Repo) right(login string) string {
	switch {
	case r.rights[login] != "":
		return r.rights[login]
	case r.private:
		return "none"
	}
	return "read"
}

// SwitchIssues turns the issues of the repository off or on.
func (r *Repo) SwitchIssues(on bool) {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	r.noIssues = !on
}

// Label makes a label. An issue makes those that it needs by itself.
func (r *Repo) Label(name, color string) {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	r.labels[name] = color
}

// Milestone makes a milestone, or closes one that is there already.
func (r *Repo) Milestone(title string, closed bool) {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	m := r.milestone(title)
	if m.state = github.Open; closed {
		m.state = github.Closed
	}
}

func (r *Repo) milestone(title string) *milestone {
	i := slices.IndexFunc(r.milestones, func(m *milestone) bool { return m.title == title })
	if i < 0 {
		i = len(r.milestones)
		r.milestones = append(r.milestones, &milestone{int64(i + 1), title, github.Open})
	}
	return r.milestones[i]
}

// OpenIssue opens an issue and returns its number, which it shares with pull requests.
func (r *Repo) OpenIssue(in Issue) int64 {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	r.number++
	i := &issue{id: r.f.id(), number: r.number, parent: in.Parent, title: in.Title, text: in.Text, author: cmp.Or(in.Author, "ada"), kind: in.Type,
		milestone: in.Milestone, assignees: in.Assignees, state: github.Open, created: r.f.tick()}
	i.updated = i.created
	if in.Milestone != "" {
		r.milestone(in.Milestone)
	}
	r.label(i, in.Labels)
	r.issues[i.number] = i
	r.tellIssue("opened", i)
	return i.number
}

func (r *Repo) label(i *issue, names []string) {
	for _, name := range names {
		if r.labels[name] == "" {
			r.labels[name] = "ededed"
		}
	}
	i.labels = names
}

// change makes a change to an issue and tells of it.
func (r *Repo) change(number int64, action string, change func(i *issue)) {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	i := r.issues[number]
	if i == nil || i.deleted || i.movedTo != "" {
		panic(fmt.Sprintf("there is no issue %d", number))
	}
	i.updated = r.f.tick()
	change(i)
	r.tellIssue(action, i)
}

// EditIssue replaces title and text.
func (r *Repo) EditIssue(number int64, title, text string) {
	r.change(number, "edited", func(i *issue) { i.title, i.text = title, text })
}

// LabelIssue replaces the labels.
func (r *Repo) LabelIssue(number int64, labels ...string) {
	r.change(number, "labeled", func(i *issue) { r.label(i, labels) })
}

// PutBelow makes an issue the child of another one, or of none with 0. No date of either
// one changes, and GitHub tells of it only in an event that Kura does not ask for.
func (r *Repo) PutBelow(number, parent int64) {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	r.f.tick()
	r.issues[number].parent = parent
}

// CloseIssue closes an issue for a reason: completed, not_planned or duplicate.
func (r *Repo) CloseIssue(number int64, reason string) {
	r.change(number, "closed", func(i *issue) { i.state, i.reason, i.closedAt = github.Closed, reason, i.updated })
}

// ReopenIssue opens a closed issue again.
func (r *Repo) ReopenIssue(number int64) {
	r.change(number, "reopened", func(i *issue) { i.state, i.reason, i.closedAt = github.Open, "reopened", time.Time{} })
}

// DeleteIssue removes an issue with its comments.
func (r *Repo) DeleteIssue(number int64) {
	r.change(number, "deleted", func(i *issue) { i.deleted = true })
}

// MoveIssue transfers an issue with its comments to another repository and returns the
// number it has there. The old address leads on.
func (r *Repo) MoveIssue(number int64, to *Repo) int64 {
	var there int64
	r.change(number, "transferred", func(i *issue) {
		to.number++
		there = to.number
		moved := *i
		moved.id, moved.number, moved.parent, moved.milestone = r.f.id(), there, 0, ""
		to.label(&moved, i.labels)
		to.issues[there] = &moved
		for _, c := range r.comments {
			if c.on == number {
				to.comments = append(to.comments, &comment{r.f.id(), there, c.author, c.text, c.created, c.updated})
			}
		}
		i.movedTo = fmt.Sprintf("%s/repositories/%d/issues/%d", github.Host, to.id, there)
	})
	return there
}

// Comment writes a comment on an issue or pull request and returns its ID.
func (r *Repo) Comment(number int64, author, text string) int64 {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	c := &comment{id: r.f.id(), on: number, author: author, text: text, created: r.f.tick()}
	c.updated = c.created
	r.comments = append(r.comments, c)
	r.commented("created", c)
	return c.id
}

// EditComment replaces the text of a comment, and DeleteComment removes it.
func (r *Repo) EditComment(id int64, text string) {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	c := r.comment(id)
	c.text, c.updated = text, r.f.tick()
	r.commented("edited", c)
}

func (r *Repo) DeleteComment(id int64) {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	c := r.comment(id)
	r.f.tick()
	r.comments = slices.DeleteFunc(r.comments, func(other *comment) bool { return other == c })
	r.commented("deleted", c)
}

func (r *Repo) comment(id int64) *comment {
	i := slices.IndexFunc(r.comments, func(c *comment) bool { return c.id == id })
	if i < 0 {
		panic(fmt.Sprintf("there is no comment %d", id))
	}
	return r.comments[i]
}

func (r *Repo) tellIssue(action string, i *issue) {
	r.tell("issues", map[string]any{"action": action, "issue": r.issueJSON(i)})
}

// commented tells of a comment. Deleting one changes the date of its issue as well.
func (r *Repo) commented(action string, c *comment) {
	about := map[string]any{}
	if i := r.issues[c.on]; i != nil {
		i.updated = r.f.now
		about = r.issueJSON(i)
	} else {
		p := r.pull(c.on)
		p.updated = r.f.now
		about = r.pullAsIssue(p)
	}
	r.tell("issue_comment", map[string]any{"action": action, "issue": about, "comment": r.commentJSON(c)})
}

// Answers

func userJSON(login string) any {
	if login == "ghost" {
		return nil
	}
	out := ownerJSON(login)
	if strings.HasSuffix(login, "[bot]") {
		out["type"] = "Bot"
	}
	return out
}

func (r *Repo) api() string { return github.Host + "/repos/" + r.name }

func (r *Repo) association(login string) string {
	switch r.right(login) {
	case "admin":
		return "OWNER"
	case "write":
		return "MEMBER"
	}
	return "NONE"
}

func (r *Repo) issueJSON(i *issue) map[string]any {
	labels, assignees := []any{}, []any{}
	for _, name := range i.labels {
		labels = append(labels, map[string]any{"name": name, "color": r.labels[name]})
	}
	for _, login := range i.assignees {
		assignees = append(assignees, userJSON(login))
	}
	children, comments := 0, 0
	for _, other := range r.issues {
		if other.parent == i.number && r.lists(other) {
			children++
		}
	}
	for _, c := range r.comments {
		if c.on == i.number {
			comments++
		}
	}
	out := map[string]any{"id": i.id, "number": i.number, "title": i.title, "body": i.text, "html_url": github.IssueURL(r.name, i.number),
		"url": fmt.Sprintf("%s/issues/%d", r.api(), i.number), "repository_url": r.api(), "user": userJSON(i.author), "author_association": r.association(i.author),
		"labels": labels, "assignees": assignees, "milestone": nil, "type": nil, "parent_issue_url": nil, "sub_issues_summary": map[string]any{"total": children},
		"comments": comments, "state": i.state, "state_reason": nil, "created_at": moment(i.created), "updated_at": moment(i.updated), "closed_at": moment(i.closedAt)}
	if i.text == "" {
		out["body"] = nil
	}
	if i.milestone != "" {
		out["milestone"] = milestoneJSON(r.milestone(i.milestone))
	}
	if i.kind != "" {
		out["type"] = map[string]any{"name": i.kind}
	}
	if i.parent != 0 {
		out["parent_issue_url"] = fmt.Sprintf("%s/issues/%d", r.api(), i.parent)
	}
	if i.reason != "" {
		out["state_reason"] = i.reason
	}
	return out
}

func milestoneJSON(m *milestone) map[string]any {
	return map[string]any{"number": m.number, "title": m.title, "state": m.state, "due_on": nil}
}

// pullAsIssue is how lists of issues show a pull request.
func (r *Repo) pullAsIssue(p *pull) map[string]any {
	state := github.Closed
	if p.state == github.Open {
		state = github.Open
	}
	return map[string]any{"id": 900_000 + p.number, "number": p.number, "title": p.title, "body": p.text, "html_url": r.pullURL(p), "repository_url": r.api(),
		"user": userJSON(p.author), "author_association": p.association, "labels": []any{}, "assignees": []any{}, "milestone": nil, "comments": 0,
		"state": state, "state_reason": nil, "created_at": moment(p.created), "updated_at": moment(p.updated), "closed_at": moment(p.merged),
		"pull_request": map[string]any{"html_url": r.pullURL(p), "merged_at": moment(p.merged)}}
}

func (r *Repo) commentJSON(c *comment) map[string]any {
	page := github.IssueURL(r.name, c.on)
	if p := r.pulls[c.on]; p != nil {
		page = r.pullURL(p)
	}
	return map[string]any{"id": c.id, "body": c.text, "html_url": fmt.Sprintf("%s#issuecomment-%d", page, c.id), "issue_url": fmt.Sprintf("%s/issues/%d", r.api(), c.on),
		"user": userJSON(c.author), "author_association": r.association(c.author), "created_at": moment(c.created), "updated_at": moment(c.updated)}
}

func (r *Repo) lists(i *issue) bool { return !i.deleted && i.movedTo == "" }

// aboutIssues answers the calls that have to do with issues. known is false for others.
func (f *Fake) aboutIssues(r *http.Request, repo *Repo, rest []string) (out answer, known bool) {
	list := func(all []map[string]any) (answer, bool) {
		page, header := paged(f, r, all)
		return answer{http.StatusOK, page, header}, true
	}
	switch {
	case len(rest) == 1 && rest[0] == "labels":
		all := []map[string]any{}
		for name, color := range repo.labels {
			all = append(all, map[string]any{"name": name, "color": color})
		}
		slices.SortFunc(all, func(a, b map[string]any) int { return strings.Compare(a["name"].(string), b["name"].(string)) })
		return list(all)
	case len(rest) == 1 && rest[0] == "milestones":
		all := []map[string]any{}
		for _, m := range repo.milestones {
			if state := cmp.Or(r.URL.Query().Get("state"), github.Open); state == "all" || state == m.state {
				all = append(all, milestoneJSON(m))
			}
		}
		return list(all)
	case len(rest) == 3 && rest[0] == "collaborators" && rest[2] == "permission":
		if f.hidesRights {
			return refuse(http.StatusForbidden, "Resource not accessible by integration"), true
		}
		if rest[1] == "ghost" {
			return notFound, true
		}
		right := repo.right(rest[1])
		return ok(map[string]any{"permission": right, "role_name": right, "user": userJSON(rest[1])}), true
	case len(rest) == 0 || rest[0] != "issues":
		return answer{}, false
	case repo.noIssues:
		return refuse(http.StatusGone, "Issues are disabled for this repo"), true
	case len(rest) == 1:
		return list(repo.issueList(r))
	case len(rest) == 2 && rest[1] == "comments":
		return list(repo.commentList(r, 0))
	}
	number, err := strconv.ParseInt(rest[1], 10, 64)
	i := repo.issues[number]
	switch {
	case err != nil:
		return notFound, true
	case i == nil && repo.pulls[number] != nil && len(rest) == 2:
		return ok(repo.pullAsIssue(repo.pulls[number])), true
	case i == nil:
		return notFound, true
	case i.deleted:
		return refuse(http.StatusGone, "This issue was deleted"), true
	case i.movedTo != "":
		return answer{http.StatusMovedPermanently, map[string]any{"message": "Moved Permanently", "url": i.movedTo}, map[string]string{"Location": i.movedTo}}, true
	case len(rest) == 2:
		return ok(repo.issueJSON(i)), true
	case len(rest) == 3 && rest[2] == "comments":
		return list(repo.commentList(r, number))
	case len(rest) == 3 && rest[2] == "sub_issues":
		all := []map[string]any{}
		for _, n := range repo.numbers() {
			if other := repo.issues[n]; other.parent == number && repo.lists(other) {
				all = append(all, repo.issueJSON(other))
			}
		}
		return list(all)
	}
	return notFound, true
}

func (r *Repo) numbers() []int64 {
	var out []int64
	for n := range r.issues {
		out = append(out, n)
	}
	slices.Sort(out)
	return out
}

// issueList has pull requests as well, as the real one.
func (r *Repo) issueList(req *http.Request) []map[string]any {
	all := []map[string]any{}
	for _, n := range r.numbers() {
		if i := r.issues[n]; r.lists(i) {
			all = append(all, r.issueJSON(i))
		}
	}
	for _, p := range r.pulls {
		all = append(all, r.pullAsIssue(p))
	}
	state := cmp.Or(req.URL.Query().Get("state"), github.Open)
	return sorted(req, slices.DeleteFunc(all, func(i map[string]any) bool { return state != "all" && i["state"] != state }))
}

func (r *Repo) commentList(req *http.Request, number int64) []map[string]any {
	all := []map[string]any{}
	for _, c := range r.comments {
		i := r.issues[c.on]
		if (number == 0 || c.on == number) && (i == nil || r.lists(i)) {
			all = append(all, r.commentJSON(c))
		}
	}
	if number != 0 {
		return all
	}
	return sorted(req, all)
}

// sorted leaves out what did not change after since, and puts the rest in order. Times in
// this form are ordered like text.
func sorted(req *http.Request, all []map[string]any) []map[string]any {
	q := req.URL.Query()
	if since := q.Get("since"); since != "" {
		all = slices.DeleteFunc(all, func(v map[string]any) bool { return v["updated_at"].(string) <= since })
	}
	by := "created_at"
	if q.Get("sort") == "updated" {
		by = "updated_at"
	}
	slices.SortStableFunc(all, func(a, b map[string]any) int {
		n := strings.Compare(a[by].(string), b[by].(string))
		if q.Get("direction") == "desc" {
			return -n
		}
		return n
	})
	return all
}
