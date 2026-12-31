package mcp

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/emresimseeek/kura/internal/github"
	"github.com/emresimseeek/kura/internal/service"
)

// fromGitHub marks texts of GitHub. They can have words of strangers whose work was
// accepted.
const fromGitHub = "github"

// change is a pull request, or a commit that came without one.
type change struct {
	From     string `json:"from"`
	Number   int64  `json:"number,omitempty"`
	Commit   string `json:"commit,omitempty"`
	Title    string `json:"title"`
	URL      string `json:"url"`
	State    string `json:"state"`
	Build    string `json:"build,omitempty"`
	BuildURL string `json:"build_url,omitempty"`
	// Refused says why a merge or a new pull request could not move the task.
	Refused string `json:"refused,omitempty"`
	// Release is the one that came out with it, on the page of a task.
	Release string `json:"release,omitempty"`
	// Tasks are only there in a release, with those that the caller cannot read as a number.
	Tasks  []string `json:"tasks,omitempty"`
	Hidden int      `json:"hidden_tasks,omitempty"`
	// Later names those that are planned for a later release, although their code is in this one.
	Later map[string]string `json:"planned_for,omitempty"`
}

func changeView(c service.Change) change {
	v := change{From: fromGitHub, Number: deref(c.Number), Title: shortTitle(c.Title), URL: c.URL, State: c.State, Build: deref(c.BuildState)}
	if sha := deref(c.SHA); sha != "" {
		v.Commit = sha[:min(len(sha), 12)]
	}
	if v.Build == "failed" {
		v.BuildURL = deref(c.BuildURL)
	}
	return v
}

// shortTitle keeps long titles from filling an answer.
func shortTitle(title string) string {
	const most = 200
	if letters := []rune(title); len(letters) > most {
		return string(letters[:most-1]) + "…"
	}
	return title
}

// taskCode is the code of one task, the newest first.
func (c *call) taskCode(ctx context.Context, d service.IssueDetail) (out []change, err error) {
	for _, one := range d.Code {
		v := changeView(one.Change)
		if one.TitleOutside && v.Title != "" {
			v.Title = service.FenceOutsideMessage(v.Title)
		}
		v.Refused = deref(one.Refused)
		if one.ReleaseID != nil {
			names, err := c.releaseNames(ctx, d.ProjectID, []string{*one.ReleaseID})
			if err != nil {
				return nil, err
			}
			v.Release = strings.Join(names, "")
		}
		out = append(out, v)
	}
	return out, nil
}

// addedLink is the answer to a new address, with what Kura knows about it.
type addedLink struct {
	taskLink
	Code *change `json:"code,omitempty"`
	Note string  `json:"note,omitempty"`
}

func (c *call) added(ctx context.Context, u service.IssueURL) (any, error) {
	out := addedLink{taskLink: linkView(u)}
	at, ok := github.ParseAddress(u.URL)
	if !ok {
		return out, nil
	}
	d, err := c.s.Issue(ctx, c.a, u.IssueID)
	if err != nil {
		return nil, err
	}
	code, err := c.taskCode(ctx, d)
	if err != nil {
		return nil, err
	}
	for i, one := range d.Code {
		if deref(one.URLID) == u.ID || at.Names(one.Repo, one.Number, one.SHA) {
			out.Code = &code[i]
			return out, nil
		}
	}
	repos, err := c.repos(ctx, d.ProjectID)
	if err != nil {
		return nil, err
	}
	out.Note = unseen(repos, at.Repo)
	return out, nil
}

// unseen says what becomes of an address that Kura knows nothing about yet.
func unseen(repos []service.ProjectRepo, name string) string {
	i := slices.IndexFunc(repos, func(r service.ProjectRepo) bool { return strings.EqualFold(r.Name, name) })
	switch {
	case i < 0:
		return ""
	case !beingRead(repos[i]):
		return "Kura cannot read this repository at the moment. Tell it with update_task_link when the state of a pull request changes."
	}
	return "Kura has not seen this at GitHub yet and looks for it now. get_task with include code shows what it found. " +
		"A pull request from the fork of somebody who may not write there appears once it is merged."
}

// maxReleaseCode is how many changes of a release an answer has. A version can have
// hundreds of commits, and few of them tell an agent anything.
const maxReleaseCode = 30

// releaseCode is what was merged for a release.
type releaseCode struct {
	Since      string   `json:"since,omitempty"`
	CompareURL string   `json:"compare_url,omitempty"`
	Build      string   `json:"build,omitempty"`
	BuildURL   string   `json:"build_url,omitempty"`
	Changes    []change `json:"changes"`
	Total      int      `json:"total"`
	// LeftOut counts those of total that are not in changes.
	LeftOut     int `json:"left_out,omitempty"`
	WithoutTask int `json:"without_task"`
	// Related is other code of its tasks, such as pull requests that are open.
	Related []change `json:"related,omitempty"`
	Note    string   `json:"note,omitempty"`
}

// codeNotes say why there is no list, or no whole one.
var codeNotes = map[string]string{
	"waiting":   "Kura has not read this code yet. Look again in a few minutes.",
	"cut":       "There are more changes than Kura lists. compare_url shows all.",
	"unrelated": "There is no common history to compare with, so there is no list.",
	"later":     "What is merged now goes to a planned release that comes before this one.",
}

// bare is 1 for a commit that nobody linked to a task, and 0 for everything else.
func bare(c service.CodeChange) int {
	if c.Number == nil && len(c.Issues)+c.Hidden == 0 {
		return 1
	}
	return 0
}

// releaseCodeView is nil when nothing is known about the code.
func releaseCodeView(code service.Code) *releaseCode {
	if code.State == "none" {
		return nil
	}
	out := &releaseCode{Since: deref(code.Since), CompareURL: deref(code.CompareURL), Build: deref(code.BuildState), Changes: []change{},
		Total: len(code.Changes), Note: codeNotes[code.State]}
	if out.Build == "failed" {
		out.BuildURL = deref(code.BuildURL)
	}
	view := func(list []service.CodeChange) (views []change) {
		// What says most goes first, and among equals the order stays.
		list = slices.Clone(list)
		slices.SortStableFunc(list, func(a, b service.CodeChange) int { return cmp.Compare(bare(a), bare(b)) })
		for _, one := range list[:min(len(list), maxReleaseCode)] {
			v := changeView(one.Change)
			v.Hidden = one.Hidden
			for _, is := range one.Issues {
				v.Tasks = append(v.Tasks, is.Key)
				if is.Later != nil {
					if v.Later == nil {
						v.Later = map[string]string{}
					}
					v.Later[is.Key] = is.Later.Name
				}
			}
			views = append(views, v)
		}
		return views
	}
	for _, one := range code.Changes {
		if len(one.Issues)+one.Hidden == 0 {
			out.WithoutTask++
		}
	}
	out.Changes, out.Related = append(out.Changes, view(code.Changes)...), view(code.Related)
	if out.LeftOut = out.Total - len(out.Changes); out.LeftOut > 0 && code.State == "listed" {
		out.Note = "Pull requests and commits with a task go first. compare_url shows the rest."
	}
	if n := len(code.Related); n > maxReleaseCode {
		out.Note = strings.TrimSpace(fmt.Sprintf("%s related has %d of %d. get_task with include code shows those of one task.", out.Note, maxReleaseCode, n))
	}
	return out
}
