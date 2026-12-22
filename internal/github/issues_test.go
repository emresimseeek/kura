package github_test

import (
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/github"
	"github.com/emresimseeek/kura/internal/github/githubtest"
)

func numbers(list []github.Issue) (out []int64) {
	for _, i := range list {
		out = append(out, i.Number)
	}
	return out
}

func same[T comparable](t *testing.T, what string, got, want []T) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s: got %v, want %v", what, got, want)
	}
}

func TestIssues(t *testing.T) {
	f := githubtest.New()
	r := f.NewRepo("nova-works/rocket", false)
	c := installed(t, f, f.NewApp("nova-works"))
	f.PageSize(2)

	parent := r.OpenIssue(githubtest.Issue{Title: "Engine", Labels: []string{"big"}, Milestone: "v1.5"})
	r.Open(githubtest.Pull{Title: "A pull request", Branch: "x"})
	child := r.OpenIssue(githubtest.Issue{Title: "Pump", Text: "It leaks", Author: "grace", Assignees: []string{"ada"}, Type: "Bug", Parent: parent})
	third := r.OpenIssue(githubtest.Issue{Title: "Valve", Author: "ghost"})
	r.CloseIssue(third, github.NotPlanned)

	var all []github.Issue
	if complete := must(c.Issues(t.Context(), r.Name(), func(i github.Issue) { all = append(all, i) }))(t); !complete {
		t.Error("the list is not complete")
	}
	same(t, "all", numbers(all), []int64{parent, child, third})
	if i := all[0]; i.Milestone != "v1.5" || i.Children != 1 || !slices.Equal(i.Labels, []string{"big"}) || i.State != github.Open || i.Parent != 0 {
		t.Errorf("the parent is %+v", i)
	}
	if i := all[1]; i.Parent != parent || i.Text != "It leaks" || i.Type != "Bug" || i.Author.Login != "grace" || i.Author.ID == 0 || i.Assignees[0].Login != "ada" {
		t.Errorf("the child is %+v", i)
	}
	if i := all[2]; i.State != github.Closed || i.Reason != github.NotPlanned || i.ClosedAt.IsZero() || i.Author != (github.User{}) {
		t.Errorf("the closed one is %+v", i)
	}
	same(t, "children", must(c.Children(t.Context(), r.Name(), parent))(t), []int64{child})

	// One that changes at the very time of since is in the list again, and nothing older.
	since := all[2].UpdatedAt
	list, etag, complete, err := c.ChangedIssues(t.Context(), r.Name(), since, "")
	if err != nil || !complete {
		t.Fatal(complete, err)
	}
	same(t, "changed", numbers(list), []int64{third})
	_, _, _, err = c.ChangedIssues(t.Context(), r.Name(), since, etag)
	kind(t, err, github.NotChanged)
	r.ReopenIssue(third)
	r.EditIssue(parent, "Engine 2", "")
	list, _, _, err = c.ChangedIssues(t.Context(), r.Name(), since, etag)
	if err != nil {
		t.Fatal(err)
	}
	same(t, "changed later", numbers(list), []int64{parent, third})
	if list[1].Reason != github.Reopened {
		t.Errorf("one that was opened again has the reason %q", list[1].Reason)
	}

	if labels := must(c.Labels(t.Context(), r.Name()))(t); len(labels) != 1 || labels[0].Name != "big" {
		t.Errorf("labels are %+v", labels)
	}
	r.Milestone("v1.4", true)
	if stones := must(c.Milestones(t.Context(), r.Name()))(t); len(stones) != 2 || stones[1].State != github.Closed {
		t.Errorf("milestones are %+v", stones)
	}
	r.SwitchIssues(false)
	_, err = c.Issues(t.Context(), r.Name(), func(github.Issue) {})
	kind(t, err, github.Gone)
	if repo, _, err := c.Repo(t.Context(), r.Name(), ""); err != nil || repo.HasIssues {
		t.Errorf("issues are off, but %+v, %v", repo, err)
	}
}

func TestIssueFate(t *testing.T) {
	f := githubtest.New()
	r, other, secret := f.NewRepo("nova-works/rocket", false), f.NewRepo("nova-works/pump", false), f.NewRepo("moon-labs/secret", true)
	c := installed(t, f, f.NewApp("nova-works"))
	open := func() int64 { return r.OpenIssue(githubtest.Issue{Title: "Pump"}) }
	stays, goes, leaves, vanishes := open(), open(), open(), open()
	r.DeleteIssue(goes)
	if there := other.OpenIssue(githubtest.Issue{Title: "First"}); r.MoveIssue(leaves, other) != there+1 {
		t.Error("the moved issue has another number")
	}
	r.MoveIssue(vanishes, secret)
	pull := r.Open(githubtest.Pull{Title: "A pull request", Branch: "x"})
	for number, want := range map[int64]github.Fate{stays: github.Here, goes: github.Deleted, leaves: github.Moved, vanishes: github.Hidden, pull: github.Hidden, 99: github.Hidden} {
		got, fate, err := c.Issue(t.Context(), r.Name(), number)
		if err != nil || fate != want || (got.Number == number) != (want == github.Here) {
			t.Errorf("issue %d is %q (%+v, %v), want %q", number, fate, got, err, want)
		}
	}
	f.Fail(http.StatusBadGateway)
	_, fate, err := c.Issue(t.Context(), r.Name(), goes)
	if kind(t, err, github.Down); fate != "" {
		t.Errorf("without an answer the fate is %q", fate)
	}
}

func TestIssueComments(t *testing.T) {
	f := githubtest.New()
	// The name must not pass for a part of the address.
	r := f.NewRepo("nova-works/issues", false)
	c := installed(t, f, f.NewApp("nova-works"))
	f.PageSize(1)
	number := r.OpenIssue(githubtest.Issue{Title: "Pump"})
	pull := r.Open(githubtest.Pull{Title: "A pull request", Branch: "x"})
	first := r.Comment(number, "grace", "Me too")
	r.Comment(pull, "ada", "On the pull request")
	second := r.Comment(number, "helper[bot]", "Thanks")
	since := f.Now()
	ids := func(list []github.IssueComment) (out []int64) {
		for _, one := range list {
			out = append(out, one.ID)
		}
		return out
	}
	list, complete, err := c.IssueComments(t.Context(), r.Name(), number)
	if err != nil || !complete {
		t.Fatal(complete, err)
	}
	same(t, "of the issue", ids(list), []int64{first, second})
	if one := list[1]; one.Issue != number || !one.Author.Bot || one.Author.Login != "helper" || one.Text != "Thanks" {
		t.Errorf("the comment is %+v", one)
	}
	list, _, _, err = c.ChangedComments(t.Context(), r.Name(), time.Time{}, "")
	if err != nil {
		t.Fatal(err)
	}
	same(t, "of all", ids(list), []int64{second, first})
	r.EditComment(first, "Me too, since yesterday")
	list, _, _, err = c.ChangedComments(t.Context(), r.Name(), since.Add(time.Second), "")
	if err != nil {
		t.Fatal(err)
	}
	same(t, "changed", ids(list), []int64{first})
}

func TestMayWrite(t *testing.T) {
	f := githubtest.New()
	r := f.NewRepo("nova-works/rocket", false)
	c := installed(t, f, f.NewApp("nova-works"))
	r.Right("lead", "admin")
	r.Right("reader", "read")
	who := func(login string) github.User {
		number := r.OpenIssue(githubtest.Issue{Title: "By " + login, Author: login})
		i, _, err := c.Issue(t.Context(), r.Name(), number)
		if err != nil {
			t.Fatal(err)
		}
		return i.Author
	}
	for login, want := range map[string]bool{"ada": true, "lead": true, "reader": false, "stranger": false, "helper[bot]": false, "ghost": false} {
		if got := must(c.MayWrite(t.Context(), r.Name(), who(login)))(t); got != want {
			t.Errorf("%s may write: %v", login, got)
		}
	}
	// The name went to somebody else since the text was written.
	taken := who("ada")
	taken.ID++
	if must(c.MayWrite(t.Context(), r.Name(), taken))(t) {
		t.Error("another account with the same name may write")
	}
	ada := who("ada")
	f.Fail(http.StatusInternalServerError)
	_, err := c.MayWrite(t.Context(), r.Name(), ada)
	kind(t, err, github.Down)
}

func TestIssueMessages(t *testing.T) {
	f := githubtest.New()
	r, other := f.NewRepo("nova-works/rocket", false), f.NewRepo("nova-works/pump", false)
	f.NewApp("nova-works")
	pull := r.Open(githubtest.Pull{Title: "A pull request", Branch: "x"})
	number, second := r.OpenIssue(githubtest.Issue{Title: "Pump"}), r.OpenIssue(githubtest.Issue{Title: "Valve"})
	f.Messages()
	r.Comment(pull, "ada", "Not about an issue")
	r.Comment(number, "ada", "About one")
	r.DeleteIssue(number)
	r.MoveIssue(second, other)
	want := []github.Message{{Event: "issue_comment", Action: "created"}, {Event: "issue_comment", Action: "created", Issue: number},
		{Event: "issues", Action: "deleted", Issue: number}, {Event: "issues", Action: "transferred", Issue: second}}
	var got []github.Message
	for _, m := range f.Messages() {
		if !github.Wanted(m.Event) {
			t.Errorf("%s is not wanted", m.Event)
		}
		read := must(github.ParseMessage(m.Event, m.Body))(t)
		got = append(got, github.Message{Event: read.Event, Action: read.Action, Issue: read.Issue})
	}
	same(t, "messages", got, want)
}
