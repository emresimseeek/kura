package service

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/github/githubtest"
	"github.com/emresimseeek/kura/internal/store"
)

// meanwhile runs mine in a transaction on which the reader then has to wait, and during
// while it does.
func (r *reading) meanwhile(mine, during func(q *store.Q) error) {
	r.t.Helper()
	ctx := r.t.Context()
	r.sql(`UPDATE git_repos SET next_read_at = 0`)
	result := make(chan error, 1)
	r.ok(r.DB.Tx(ctx, func(q *store.Q) error {
		if err := mine(q); err != nil {
			return err
		}
		go func() { result <- r.ReadGitRepos(ctx) }()
		if err := r.someoneWaits(ctx, result); err != nil {
			return err
		}
		return during(q)
	}))
	r.ok(<-result)
	if n := r.count(`SELECT COUNT(*) FROM git_repos WHERE failures > 0`); n != 0 {
		r.t.Error("the round failed")
	}
}

// What others do while the reader carries over a change of the same issue is not undone
// by it.
func TestGitIssueChangedMeanwhile(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		if e.DB.Dialect != store.Postgres {
			t.Skip("SQLite has one writer at a time")
		}
		ctx := t.Context()
		r, repo := e.newTracks(false)
		nothing := func(*store.Q) error { return nil }
		n := repo.OpenIssue(githubtest.Issue{Title: "One", Text: "Text"})
		cut := repo.OpenIssue(githubtest.Issue{Title: "One"})
		r.settle()
		id := r.here(n).ID

		repo.EditIssue(n, "Two", "Text two")
		r.meanwhile(func(q *store.Q) error {
			in := IssueInput{Title: ptr("Mine"), Description: ptr("My long text")}
			is, acc, err := e.issueToChange(ctx, q, e.owner, id, in)
			if err != nil {
				return err
			}
			return e.changeIssue(ctx, q, e.owner, acc, &is, in)
		}, nothing)
		if is := e.load(id); is.Title != "Mine" || is.Description != "My long text" || is.GitHub.TitleFrom != "own" || is.GitHub.TextFrom != "own" || !is.GitHub.Differs {
			t.Errorf("after an edit here %q %q %+v", is.Title, is.Description, is.GitHub)
		}

		repo.EditIssue(cut, "Two", "")
		r.meanwhile(func(q *store.Q) error {
			is, _, err := e.Service.issue(ctx, q, e.owner, r.here(cut).ID, canWrite)
			if err != nil {
				return err
			}
			return q.Exec(ctx, `UPDATE git_issues SET follows = FALSE WHERE issue_id = ?`, is.ID)
		}, nothing)
		if is := r.here(cut); is.Title != "One" || r.row(cut).Follows {
			t.Errorf("after it was cut off %q %+v", is.Title, is.GitHub)
		}

		// A message says that it is gone while an edit from before that is carried over.
		repo.EditIssue(n, "Three", "Text two")
		r.fake.Messages()
		r.meanwhile(func(q *store.Q) error { return q.Lock(ctx, "issues", id) }, func(*store.Q) error {
			repo.DeleteIssue(n)
			for _, m := range r.fake.Messages() {
				r.told(m)
			}
			return nil
		})
		r.settle()
		if got := deref(e.load(id).GitHub.Gone); got != "deleted" {
			t.Errorf("gone is %q", got)
		}
	})
}

// Once a day many rows change. Whoever has several of them does not wait in a circle with
// that.
func TestGitIssuesTidiedMeanwhile(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		if e.DB.Dialect != store.Postgres {
			t.Skip("SQLite has one writer at a time")
		}
		ctx := t.Context()
		r, repo := e.newTracks(false)
		var ids []string
		for _, title := range []string{"One", "Two", "Three"} {
			n := repo.OpenIssue(githubtest.Issue{Title: title})
			repo.Comment(n, "sam", "Waits")
			r.settle()
			ids = append(ids, r.here(n).ID)
		}
		for _, order := range [][]string{{ids[1], ids[0], ids[2]}, {ids[1], ids[2], ids[0]}} {
			r.fake.Pass(25 * time.Hour)
			r.meanwhile(func(q *store.Q) error { return lookAtGitHub(ctx, q, order[0]) }, func(q *store.Q) error {
				for _, id := range order[1:] {
					if err := lookAtGitHub(ctx, q, id); err != nil {
						return err
					}
				}
				return nil
			})
			r.settle()
		}
	})
}

// A later text from GitHub is offered until somebody decides, whatever else happens to the
// issue there.
func TestGitIssueOfferStays(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		r, repo := e.newTracks(false)
		for _, x := range []struct {
			name        string
			mine        IssueInput
			title, text string
		}{
			{"the text", IssueInput{Description: ptr("- [x] box")}, "One", "New text"},
			{"both, the text is ours", IssueInput{Description: ptr("- [x] box")}, "Two", "New text"},
			{"both, the title is ours", IssueInput{Title: ptr("Mine")}, "Two", "New text"},
		} {
			n := repo.OpenIssue(githubtest.Issue{Title: "One", Text: "- [ ] box"})
			r.settle()
			id := r.here(n).ID
			must(e.UpdateIssue(ctx, e.owner, id, x.mine))(t)
			repo.EditIssue(n, x.title, x.text)
			r.settle()
			repo.LabelIssue(n, "bug")
			r.settle()
			repo.Comment(n, "ada", "Said")
			r.settle()
			is := e.load(id)
			if !is.GitHub.Differs {
				t.Errorf("%s: the offer is gone", x.name)
			}
			if want := firstNonEmpty(deref(x.mine.Title), x.title); is.Title != want {
				t.Errorf("%s: the title is %q", x.name, is.Title)
			}
			if is = must(e.UseGitHubText(ctx, e.owner, id, GitHubTextInput{Revision: r.row(n).Revision}))(t); is.GitHub.Differs {
				t.Errorf("%s: it is still offered", x.name)
			}
		}
	})
}

// GitHub counts in seconds, so what changes right after it was read has the same time.
func TestGitIssueChangedInTheSameSecond(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		r, repo := e.newTracks(false)
		n := repo.OpenIssue(githubtest.Issue{Title: "One", Text: "Text"})
		r.settle()
		was := r.row(n).ChangedAt
		again := func(change func()) {
			t.Helper()
			// Every change takes a minute there.
			r.fake.Pass(-time.Minute)
			change()
			r.settle()
			if r.row(n).ChangedAt != was {
				t.Fatal("it has another time")
			}
		}
		again(func() { repo.LabelIssue(n, "bug") })
		if is := r.here(n); len(is.LabelIDs) != 1 {
			t.Errorf("%d labels", len(is.LabelIDs))
		}
		again(func() { repo.EditIssue(n, "Two", "Text two") })
		if is := r.here(n); is.Title != "Two" || is.Description != "Text two" {
			t.Errorf("%q %q", is.Title, is.Description)
		}
	})
}

// The complete list has an end. What it lacks is still read when it changes.
func TestGitIssuesBeyondTheList(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		fake := githubtest.New()
		repo := fake.NewRepo("nova-works/rocket", false)
		fake.PageSize(1)
		first := repo.OpenIssue(githubtest.Issue{Title: "The first"})
		for range 100 {
			repo.OpenIssue(githubtest.Issue{Title: "Old"})
		}
		r := e.tracks(fake, fake.NewApp("nova-works"), repo, fake.Now().Add(time.Second), "none")
		n := repo.OpenIssue(githubtest.Issue{Title: "One"})
		r.settle()
		fake.Pass(25 * time.Hour)
		repo.EditIssue(n, "Two", "")
		later := repo.OpenIssue(githubtest.Issue{Title: "Later"})
		repo.EditIssue(first, "Still the first", "")
		r.settle()
		if a, b := r.here(n), r.here(later); a.Title != "Two" || b.Title != "Later" {
			t.Errorf("%q and %q", a.Title, b.Title)
		}
	})
}

// Somebody makes another choice while the list for the first one is read.
func TestGitIssueChoiceChangesMeanwhile(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		repo := fake.NewRepo("nova-works/rocket", false)
		for range 3 {
			repo.CloseIssue(repo.OpenIssue(githubtest.Issue{Title: "Finished"}), "completed")
		}
		repo.OpenIssue(githubtest.Issue{Title: "Open"})
		fake.Pass(time.Hour)
		r := e.tracks(fake, fake.NewApp("nova-works"), repo, fake.Now().Add(time.Second), "all")
		meddled := false
		e.HTTP = &http.Client{Transport: &meddling{fake.Client().Transport, func(path string) {
			if meddled || !strings.HasSuffix(path, "/issues") {
				return
			}
			meddled = true
			must(e.UpdateProjectRepo(ctx, e.owner, r.link, ProjectRepoChange{FollowsIssues: ptr(false)}))(t)
			e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
				pr, _, err := e.managedRepo(ctx, q, e.owner, r.link, true)
				if err != nil {
					return err
				}
				return e.followIssues(ctx, q, &pr, GitIssueChoice{State: "open"})
			}))
		}}}
		// The new choice is read a moment later.
		r.look()
		r.settle()
		pr := must(e.ProjectRepos(ctx, e.owner, e.p.ID))(t)[0]
		if n := e.count(`SELECT COUNT(*) FROM issues`); !meddled || n != 1 || pr.IssuesPast != "done" || pr.IssuesTotal != 1 {
			t.Errorf("%d issues came, %d of %d, %s", n, pr.IssuesDone, pr.IssuesTotal, pr.IssuesPast)
		}
	})
}

// What somebody with write rights did while an issue was in the trash comes in when it is
// back, and nobody has to decide about it.
func TestGitIssueBackFromTheTrash(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		r, repo := e.newTracks(false)
		for _, author := range []string{"ada", "sam"} {
			n := repo.OpenIssue(githubtest.Issue{Title: "One", Author: author})
			first := repo.Comment(n, "ada", "First")
			r.settle()
			if author == "sam" {
				// What people left out when they let the issue in stays out.
				must(e.AcceptGitIssue(ctx, e.owner, r.row(n).ID, GitAcceptInput{Revision: 1}))(t)
				repo.Comment(n, "ada", "Since then")
				r.settle()
			}
			is := r.here(n)
			e.ok(e.DeleteIssue(ctx, e.owner, is.ID, false))
			repo.EditComment(first, "Second")
			repo.Comment(n, "ada", "Another")
			r.settle()
			must(e.RestoreIssue(ctx, e.owner, is.ID))(t)
			r.settle()
			var said []string
			for _, c := range must(e.Comments(ctx, e.owner, is.ID, ""))(t) {
				said = append(said, c.Body)
			}
			want, waits := "[Second Another]", 0
			if author == "sam" {
				want, waits = "[Since then Another]", 1
			}
			if got := fmt.Sprint(said); got != want || e.load(is.ID).GitHub.Waiting != waits {
				t.Errorf("by %s: %s, %d wait", author, got, e.load(is.ID).GitHub.Waiting)
			}
		}
	})
}

// While GitHub does not say who may write, also the later words of those who may wait, and
// come in by themselves when it does.
func TestGitIssueRightsUnknownForAWhile(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		r, repo := e.newTracks(false)
		n := repo.OpenIssue(githubtest.Issue{Title: "One"})
		c := repo.Comment(n, "ada", "First")
		theirs := repo.OpenIssue(githubtest.Issue{Title: "Theirs", Author: "sam"})
		r.settle()
		must(e.AcceptGitIssue(t.Context(), e.owner, r.row(theirs).ID, GitAcceptInput{Revision: 1}))(t)
		r.fake.Pass(2 * time.Hour)
		r.fake.HideRights(true)
		repo.EditIssue(n, "Two", "")
		repo.EditComment(c, "Second")
		repo.EditIssue(theirs, "Theirs again", "")
		r.settle()
		if is := r.here(n); is.Title != "One" || is.GitHub.Waiting != 2 {
			t.Errorf("not known: %q, %d wait", is.Title, is.GitHub.Waiting)
		}
		r.fake.HideRights(false)
		r.settle()
		if is := r.here(n); is.Title != "Two" || is.GitHub.Waiting != 0 || is.GitHub.Differs || is.Outside {
			t.Errorf("known: %q, outside %v, %+v", is.Title, is.Outside, is.GitHub)
		}
		if list := must(e.Comments(t.Context(), e.owner, r.here(n).ID, ""))(t); len(list) != 1 || list[0].Body != "Second" {
			t.Errorf("comments %+v", list)
		}
		if is := r.here(theirs); is.Title != "Theirs" || is.GitHub.Waiting != 1 || !is.Outside {
			t.Errorf("of a stranger: %q, %+v", is.Title, is.GitHub)
		}
	})
}

// A repository that is connected again from another workspace has comments from the time
// between.
func TestGitCommentsOfAnEarlierConnection(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		r, repo := e.newTracks(false)
		n := repo.OpenIssue(githubtest.Issue{Title: "One"})
		repo.Comment(n, "ada", "First")
		r.settle()
		id := r.here(n).ID
		e.ws = must(e.CreateWorkspace(ctx, e.owner, WorkspaceInput{Name: ptr("Elsewhere"), Slug: ptr("elsewhere")}))(t)
		must(e.MoveProject(ctx, e.owner, e.p.ID, MoveProjectInput{WorkspaceID: e.ws.ID}))(t)
		repo.Comment(n, "ada", "In between")
		repo.EditIssue(n, "Two", "")
		r.fake.Pass(time.Hour)
		_, _, link := e.connected(r.app, r.app.Install(repo), repo)
		must(e.UpdateProjectRepo(ctx, e.owner, link, ProjectRepoChange{FollowsIssues: ptr(true)}))(t)
		r.look()
		r.look()
		if is := e.load(id); is.Title != "Two" || is.CommentCount != 2 {
			t.Errorf("%q with %d comments", is.Title, is.CommentCount)
		}
	})
}

// An issue that is let in after all has the labels of now.
func TestGitIssueDeclinedKeepsUp(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		r, repo := e.newTracks(false)
		n := repo.OpenIssue(githubtest.Issue{Title: "A wish", Author: "sam"})
		r.settle()
		e.ok(e.DeclineGitIssue(ctx, e.owner, r.row(n).ID))
		repo.LabelIssue(n, "bug")
		r.settle()
		is := must(e.AcceptGitIssue(ctx, e.owner, r.row(n).ID, GitAcceptInput{Revision: r.row(n).Revision}))(t)
		if len(is.LabelIDs) != 1 {
			t.Errorf("%d labels", len(is.LabelIDs))
		}
	})
}

// A parent that is in the trash when its child comes gets it later.
func TestGitIssueParentIsAway(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		r, repo := e.newTracks(false)
		parent := repo.OpenIssue(githubtest.Issue{Title: "Above"})
		r.settle()
		above := r.here(parent).ID
		must(e.UpdateIssue(ctx, e.owner, above, IssueInput{TypeID: ptr(e.p.kind("Epic"))}))(t)
		e.ok(e.DeleteIssue(ctx, e.owner, above, false))
		n := repo.OpenIssue(githubtest.Issue{Title: "Below", Parent: parent})
		r.settle()
		if r.here(n).ParentID != nil {
			t.Error("it is below an issue in the trash")
		}
		must(e.RestoreIssue(ctx, e.owner, above))(t)
		r.settle()
		if got := deref(r.here(n).ParentID); got != above {
			t.Errorf("the parent is %q", got)
		}
		// It counts once.
		must(e.UpdateIssue(ctx, e.owner, r.here(n).ID, IssueInput{ParentID: ptr("")}))(t)
		r.settle()
		if r.here(n).ParentID != nil {
			t.Error("it went back below its parent")
		}
	})
}

// GitHub gives an issue no new date when it is put below another one, so only the complete
// list shows it.
func TestGitIssueParentHasNoDate(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		r, repo := e.newTracks(false)
		parent, n := repo.OpenIssue(githubtest.Issue{Title: "Above"}), repo.OpenIssue(githubtest.Issue{Title: "Below"})
		r.settle()
		above := r.here(parent).ID
		must(e.UpdateIssue(t.Context(), e.owner, above, IssueInput{TypeID: ptr(e.p.kind("Epic"))}))(t)
		repo.PutBelow(n, parent)
		e.sql(`UPDATE project_repos SET issues_listed_at = NULL`)
		r.settle()
		if got := deref(r.here(n).ParentID); got != above {
			t.Errorf("the parent is %q", got)
		}
	})
}
