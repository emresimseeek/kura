package service

import (
	"slices"
	"testing"

	"github.com/emresimseeek/kura/internal/github"
	"github.com/emresimseeek/kura/internal/github/githubtest"
	"github.com/emresimseeek/kura/internal/store"
)

// known puts an issue of GitHub into the database as the reader would, and returns its
// ID. What gi leaves empty is filled in.
func (e *env) known(projectRepoID string, gi gitIssue) string {
	e.t.Helper()
	now := e.clock().UnixMilli()
	gi.ID = store.NewID()
	gi.Title, gi.Place = firstNonEmpty(gi.Title, "The window stays dark"), firstNonEmpty(gi.Place, "taken")
	gi.Author, gi.State = firstNonEmpty(gi.Author, "ada"), firstNonEmpty(gi.State, "open")
	gi.Revision = max(gi.Revision, 1)
	if gi.Place == "taken" && gi.AcceptedRevision == nil {
		gi.AcceptedRevision = ptr(int64(1))
	}
	e.ok(e.DB.Q().Insert(e.t.Context(), "git_issues", "id, project_repo_id, external_id, number, url, place, issue_id, title, body, revision, accepted_revision, author, outside, state, changed_at, created_at",
		gi.ID, projectRepoID, 1000+gi.Number, gi.Number, github.IssueURL("nova-works/rocket", gi.Number), gi.Place, gi.IssueID, gi.Title, gi.Body, gi.Revision, gi.AcceptedRevision, gi.Author, gi.Outside, gi.State, now, now))
	return gi.ID
}

func TestIssueOfGitHub(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx, fake := t.Context(), e.withGitHub()
		repo, app := fake.NewRepo("nova-works/rocket", false), fake.NewApp("nova-works")
		account, _, link := e.connected(app, app.Install(repo), repo)
		is := e.issue("The window stays dark", IssueInput{})
		if is.GitHub != nil {
			t.Fatal("an issue that was made here is from GitHub")
		}
		id := e.known(link, gitIssue{Number: 7, IssueID: &is.ID, Outside: true, Revision: 2})
		e.ok(e.DB.Q().Insert(ctx, "git_comments", "id, git_issue_id, external_id, url, place, waiting_body, outside, changed_at, created_at", store.NewID(), id, 1, "https://github.com", "waiting", "Me too", true, 1, 1))

		seen := func(a Actor) IssueGitHub {
			t.Helper()
			d := must(e.Issue(ctx, a, is.ID))(t)
			if d.GitHub == nil {
				t.Fatal("the issue does not know where it is from")
			}
			return *d.GitHub
		}
		if g := seen(e.owner); g.Repo != "nova-works/rocket" || g.Number != 7 || g.Waiting != 2 || g.Differs || g.Follows || g.TitleFrom != "github" {
			t.Errorf("a person sees %+v", g)
		}
		if g := seen(e.key(e.owner, "", []string{ScopeRead, ScopeWrite})); g.Waiting != 0 || g.Number != 7 {
			t.Errorf("a key sees %+v", g)
		}
		e.sql(`UPDATE project_repos SET follows_issues = TRUE WHERE id = ?`, link)
		e.sql(`UPDATE git_issues SET outside = FALSE WHERE id = ?`, id)
		if g := seen(e.owner); !g.Follows || !g.Differs || g.Waiting != 1 {
			t.Errorf("a later text of somebody who may write: %+v", g)
		}

		// Only what somebody changes here stays.
		must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{Priority: ptr("high")}))(t)
		if g := seen(e.owner); g.TitleFrom != "github" || g.TextFrom != "github" {
			t.Errorf("after another field: %+v", g)
		}
		must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{Description: ptr("It is dark from noon on."), FromGitHub: true}))(t)
		if g := seen(e.owner); g.TextFrom != "github" {
			t.Errorf("after the reader: %+v", g)
		}
		must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{Description: ptr("It is dark at night.")}))(t)
		if g := seen(e.owner); g.TitleFrom != "github" || g.TextFrom != "own" {
			t.Errorf("after a text: %+v", g)
		}

		// A message about something that is gone asks for that one.
		number := repo.OpenIssue(githubtest.Issue{Author: "ada", Title: "Gone soon"})
		e.known(link, gitIssue{Number: number})
		fake.Messages()
		repo.DeleteIssue(number)
		for _, m := range fake.Messages() {
			if _, err := e.ReceiveGitMessage(ctx, "192.0.2.7", account, m.Event, m.Signature, m.Body); err != nil {
				t.Fatal(err)
			}
		}
		if n := e.count(`SELECT COUNT(*) FROM git_issues WHERE look`); n != 1 {
			t.Errorf("%d issues are looked at again", n)
		}
	})
}

// TestGitHubBoxIsForPeople: no key and nobody else reads what strangers wrote, whatever
// becomes of the request.
func TestGitHubBoxIsForPeople(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx, fake := t.Context(), e.withGitHub()
		repo, app := fake.NewRepo("nova-works/rocket", false), fake.NewApp("nova-works")
		_, _, link := e.connected(app, app.Install(repo), repo)
		is := e.issue("The window stays dark", IssueInput{})
		id := e.known(link, gitIssue{Number: 7, Place: "waiting", Outside: true})
		taken := e.known(link, gitIssue{Number: 8, IssueID: &is.ID})
		comment := store.NewID()
		e.ok(e.DB.Q().Insert(ctx, "git_comments", "id, git_issue_id, external_id, url, place, waiting_body, outside, changed_at, created_at", comment, taken, 1, "https://github.com", "waiting", "Me too", true, 1, 1))

		for _, x := range []struct {
			who  Actor
			want string
		}{
			{e.key(e.owner, "", []string{ScopeRead, ScopeWrite}), "session_required"},
			{Actor{}, "unauthenticated"},
			{e.person("Otto Other"), "not_found"},
		} {
			for name, err := range map[string]error{
				"list":              skip(e.GitHubBox(ctx, x.who, e.p.ID, "waiting", 50, 0)),
				"accept":            skip(e.AcceptGitIssue(ctx, x.who, id, GitAcceptInput{Revision: 1})),
				"decline":           e.DeclineGitIssue(ctx, x.who, id),
				"duplicate":         e.DuplicateGitIssue(ctx, x.who, id, GitDuplicateInput{Issue: is.ID}),
				"accept a comment":  e.AcceptGitComment(ctx, x.who, comment, 1),
				"decline a comment": e.DeclineGitComment(ctx, x.who, comment),
				"text":              skip(e.IssueGitHubText(ctx, x.who, is.ID)),
				"use the text":      skip(e.UseGitHubText(ctx, x.who, is.ID, GitHubTextInput{Title: true, Revision: 1})),
				"stop following":    e.UnfollowGitHub(ctx, x.who, is.ID),
			} {
				if codeOf(err) != x.want {
					t.Errorf("%s: %v, want %s", name, err, x.want)
				}
			}
		}
	})
}

func TestDoneRules(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx, typeID := t.Context(), e.p.Types[1].ID
		set := func(in StandardInput) ProjectStandard {
			t.Helper()
			return must(e.SetProjectStandard(ctx, e.owner, e.p.ID, typeID, in))(t)
		}
		if st := set(StandardInput{Done: &[]string{"code", "boxes", "code"}, NewOnly: ptr(true)}); !slices.Equal(st.Done, []string{"boxes", "code"}) || st.AsksFrom == nil {
			t.Errorf("stored %+v", st)
		}
		for _, st := range must(e.ProjectStandards(ctx, e.owner, e.p.ID))(t) {
			if want := st.TypeID == typeID; (len(st.Done) == 2) != want || st.Done == nil || len(st.Holding(false).Done) != 0 {
				t.Errorf("listed %+v", st)
			}
		}
		e.refused(skip(e.SetProjectStandard(ctx, e.owner, e.p.ID, typeID, StandardInput{Done: &[]string{"signed"}})), "invalid")
		if st := set(StandardInput{}); len(st.Done) != 0 {
			t.Errorf("emptied %+v", st)
		}
	})
}
