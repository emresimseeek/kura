package service

import (
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/github/githubtest"
	"github.com/emresimseeek/kura/internal/store"
)

// tracks connects repo anew and follows its issues since a time, as if there had never
// been any here.
func (e *env) tracks(fake *githubtest.Fake, app *githubtest.App, repo *githubtest.Repo, since time.Time, choice string) *reading {
	e.t.Helper()
	for _, table := range []string{"issues", "labels", "notifications", "events", "webhook_deliveries"} {
		e.sql(`DELETE FROM ` + table)
	}
	r := e.follow(fake, app, repo, since, "off")
	past := "off"
	if choice != "none" {
		past = "waiting"
	}
	at := since.UnixMilli()
	e.sql(`UPDATE project_repos SET follows_issues = TRUE, issues_from = ?, issues_until = ?, comments_until = ?, issues_choice = ?, issues_past = ? WHERE id = ?`,
		at, at, at, toJSON(GitIssueChoice{State: choice}), past, r.link)
	return r
}

// settle looks until there is nothing left to do.
func (r *reading) settle() {
	r.t.Helper()
	for range 20 {
		r.look()
		if r.count(`SELECT COUNT(*) FROM git_repos WHERE next_read_at > read_at AND failures = 0`) == 1 {
			return
		}
	}
	r.t.Fatal("there is always more to do")
}

// told brings a message to the address for messages.
func (r *reading) told(m githubtest.Message) {
	r.t.Helper()
	var account string
	r.ok(r.DB.Q().Get(r.t.Context(), &account, `SELECT id FROM git_accounts`))
	if _, err := r.ReceiveGitMessage(r.t.Context(), "192.0.2.7", account, m.Event, m.Signature, m.Body); err != nil {
		r.t.Fatal(err)
	}
}

func (r *reading) row(number int64) (gi gitIssue) {
	r.t.Helper()
	r.ok(r.DB.Q().Get(r.t.Context(), &gi, `SELECT * FROM git_issues WHERE number = ?`, number))
	return gi
}

// here returns the issue that a number of GitHub became.
func (r *reading) here(number int64) IssueDetail {
	r.t.Helper()
	gi := r.row(number)
	if gi.IssueID == nil {
		r.t.Fatalf("issue %d is not here: %s", number, gi.Place)
	}
	return r.load(*gi.IssueID)
}

var anyKeyRe = regexp.MustCompile(`NOVA-[0-9]+`)

// issues is everything that a person sees of the issues of GitHub, without IDs.
func (r *reading) issues() string {
	r.t.Helper()
	ctx, q := r.t.Context(), r.DB.Q()
	people := map[string]string{r.owner.UserID: "Olga"}
	names := map[string]string{}
	for _, l := range must(r.Labels(ctx, r.owner, r.ws.ID))(r.t) {
		names[l.ID] = l.Name
	}
	var rows []gitIssue
	r.ok(q.Select(ctx, &rows, `SELECT * FROM git_issues ORDER BY number`))
	var out strings.Builder
	for _, gi := range rows {
		fmt.Fprintf(&out, "#%d %s %q %q by %s outside=%v %s %s gone=%s labels=%s\n", gi.Number, gi.Place, gi.Title, gi.Body, gi.Author, gi.Outside, gi.State, gi.StateReason, deref(gi.Gone), gi.LabelsRaw)
		if gi.IssueID != nil {
			is := r.load(*gi.IssueID)
			var labels []string
			for _, id := range is.LabelIDs {
				labels = append(labels, names[id])
			}
			slices.Sort(labels)
			parent := ""
			if is.Parent != nil {
				parent = is.Parent.Title
			}
			fmt.Fprintf(&out, "  here %q %q by %s%s for %s, labels %q, below %q, done=%v, %d releases, refused=%s\n", is.Title, is.Description, people[deref(is.ReporterID)], deref(is.ImportedName),
				people[deref(is.AssigneeID)], labels, parent, is.ResolvedAt != nil, len(is.ReleaseIDs), deref(gi.Refused))
			for _, c := range must(r.Comments(ctx, r.owner, is.ID, ""))(r.t) {
				fmt.Fprintf(&out, "  %s%s: %q\n", people[deref(c.AuthorID)], deref(c.Imported), c.Body)
			}
		}
		var waiting []gitComment
		r.ok(q.Select(ctx, &waiting, `SELECT * FROM git_comments WHERE git_issue_id = ? AND waiting_body IS NOT NULL ORDER BY external_id`, gi.ID))
		for _, c := range waiting {
			fmt.Fprintf(&out, "  %s %s: %q\n", c.Place, c.Author, *c.WaitingBody)
		}
	}
	return anyKeyRe.ReplaceAllString(out.String(), "KEY")
}

// issueLife is what happens to issues after a project began to follow them.
func issueLife(repo *githubtest.Repo) []func() {
	var a, b, c, pull, ours, theirs int64
	return []func(){
		func() {
			a = repo.OpenIssue(githubtest.Issue{Title: "Dark window", Text: "At noon", Labels: []string{"bug"}, Milestone: "1.3", Assignees: []string{"ada"}})
		},
		func() { b = repo.OpenIssue(githubtest.Issue{Title: "A wish", Text: "Please", Author: "sam"}) },
		func() {
			c = repo.OpenIssue(githubtest.Issue{Title: "Curtain", Text: fmt.Sprintf("Part of #%d", a), Parent: a})
		},
		func() { ours = repo.Comment(a, "ada", "On it") },
		func() { theirs = repo.Comment(a, "sam", "Me too") },
		func() { repo.EditIssue(a, "Dark window at noon", "Not in the evening") },
		func() { repo.LabelIssue(a, "urgent") },
		func() { repo.Comment(b, "ada", "Thank you") },
		func() { repo.EditComment(ours, "On it now") },
		func() { repo.EditComment(theirs, "Me too, often") },
		func() { repo.EditIssue(b, "A big wish", "Please, please") },
		func() {
			pull = repo.Open(githubtest.Pull{Title: "Curtains", Branch: "curtains"})
			repo.Comment(pull, "ada", "Not about an issue")
		},
		func() { repo.CloseIssue(a, "completed") },
		func() { repo.CloseIssue(b, "not_planned") },
		func() { repo.Comment(c, "ada", "Green ones") },
	}
}

func (e *env) newTracks(private bool) (*reading, *githubtest.Repo) {
	e.t.Helper()
	fake := githubtest.New()
	repo := fake.NewRepo("nova-works/rocket", private)
	r := e.tracks(fake, fake.NewApp("nova-works"), repo, fake.Now(), "none")
	for _, name := range []string{"bug", "urgent"} {
		must(e.CreateLabel(e.t.Context(), e.owner, e.ws.ID, LabelInput{Name: &name}))(e.t)
	}
	must(e.CreateRelease(e.t.Context(), e.owner, e.p.ID, ReleaseInput{Name: ptr("1.3")}))(e.t)
	return r, repo
}

// Whenever the reader looks, and however often it hears of something, the end is the same.
func TestGitIssuesInAnyOrder(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.sql(`INSERT INTO identities (id, user_id, provider, subject, created_at) VALUES (?, ?, 'github', ?, 1)`, store.NewID(), e.owner.UserID, fmt.Sprint(githubtest.UserID("ada")))
		// Once at the end is what a server sees that was off.
		run := func(look func(step int) bool, twice bool) string {
			t.Helper()
			r, repo := e.newTracks(false)
			var all []githubtest.Message
			for i, step := range issueLife(repo) {
				step()
				all = append(all, r.fake.Messages()...)
				if look(i) {
					for _, m := range all {
						r.told(m)
					}
					r.settle()
				}
			}
			r.settle()
			if twice {
				r.sql(`UPDATE git_repos SET etags = '{}'`)
				r.sql(`UPDATE project_repos SET issues_until = issues_from, comments_until = issues_from, issues_listed_at = NULL`)
				r.sql(`UPDATE git_issues SET comments_read_at = NULL, look = TRUE`)
				r.settle()
			}
			return r.issues()
		}
		want := run(func(int) bool { return false }, false)
		for _, part := range []string{
			`here "Dark window at noon" "Not in the evening" by Olga for Olga, labels ["urgent"], below "", done=true, 1 releases`, `Olga: "On it now"`, `waiting sam: "Me too, often"`,
			`#2 waiting "A big wish" "Please, please" by sam outside=true closed not_planned`, `waiting ada: "Thank you"`,
			`here "Curtain" "Part of KEY" by Olga for , labels [], below "Dark window at noon", done=false`, `Olga: "Green ones"`,
		} {
			if !strings.Contains(want, part) {
				t.Fatalf("%q is missing in\n%s", part, want)
			}
		}
		same := func(name, got string) {
			t.Helper()
			if got != want {
				t.Fatalf("%s:\n%s\nwant\n%s", name, got, want)
			}
		}
		same("a look after every step", run(func(int) bool { return true }, false))
		same("everything twice", run(func(step int) bool { return step%2 == 0 }, true))
		for _, at := range []int{2, 6, 10, 13} {
			same(fmt.Sprintf("a look after step %d", at), run(func(step int) bool { return step == at }, false))
		}
	})
}

// What was read before something else happened changes nothing any more.
func TestGitIssueReadLate(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		r, repo := e.newTracks(false)
		n := repo.OpenIssue(githubtest.Issue{Title: "First", Labels: []string{"bug"}})
		client := must(e.gitClient(t.Context(), r.account()))(t)
		old, _, err := client.Issue(t.Context(), repo.Name(), n)
		e.ok(err)
		repo.EditIssue(n, "Second", "")
		repo.LabelIssue(n, "urgent")
		repo.CloseIssue(n, "completed")
		r.settle()
		want := r.issues()
		e.ok(e.carryIssue(t.Context(), r.link, old.ID, &old, false, false, r.fake.Now(), func(string) {}))
		if got := r.issues(); got != want {
			t.Errorf("an older state won:\n%s\nwant\n%s", got, want)
		}
	})
}

func (r *reading) account() (id string) {
	r.t.Helper()
	r.ok(r.DB.Q().Get(r.t.Context(), &id, `SELECT id FROM git_accounts`))
	return id
}

// issuePast fills a repository with a past.
func issuePast(repo *githubtest.Repo) (parent, child, declined, stranger int64) {
	parent = repo.OpenIssue(githubtest.Issue{Title: "Old one", Text: "With #2", Labels: []string{"bug", "rare"}, Milestone: "v1.3", Assignees: []string{"kim", "ada"}})
	child = repo.OpenIssue(githubtest.Issue{Title: "Old child", Text: "Of #1", Parent: parent, Author: "kim"})
	repo.Right("kim", "write")
	repo.Comment(parent, "ada", "Old words")
	repo.Comment(parent, "sam", "Strange words")
	declined = repo.OpenIssue(githubtest.Issue{Title: "Never", Labels: []string{"bug"}})
	repo.CloseIssue(declined, "not_planned")
	stranger = repo.OpenIssue(githubtest.Issue{Title: "Old wish", Author: "sam"})
	repo.Open(githubtest.Pull{Title: "No issue", Branch: "none"})
	return parent, child, declined, stranger
}

func TestGitIssuesTakeOver(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx, fake := t.Context(), e.withGitHub()
		repo, app := fake.NewRepo("nova-works/rocket", false), fake.NewApp("nova-works")
		repo.Label("rare", "0075ca")
		parent, child, never, stranger := issuePast(repo)
		e.sql(`INSERT INTO identities (id, user_id, provider, subject, created_at) VALUES (?, ?, 'github', ?, 1)`, store.NewID(), e.owner.UserID, fmt.Sprint(githubtest.UserID("ada")))
		release := must(e.CreateRelease(ctx, e.owner, e.p.ID, ReleaseInput{Name: ptr("1.3")}))(t)
		must(e.CreateLabel(ctx, e.owner, e.ws.ID, LabelInput{Name: ptr("Bug")}))(t)
		_, id, link := e.connected(app, app.Install(repo), repo)
		r := &reading{env: e, fake: fake, app: app, repo: repo, id: id, link: link}
		r.look()
		fake.Pass(time.Hour)
		all, _ := e.hook(nowhere, "", "", "issue.created", "issue.updated", "comment.created", "agent.assigned")

		choice := GitIssueChoice{State: "all", MakeLabels: []string{"rare"}}
		seen := must(e.PreviewGitIssues(ctx, e.owner, link, choice))(t)
		if seen.Issues != 4 || seen.Open != 3 || seen.Closed != 1 || seen.Known != 0 || seen.Comments != 2 || seen.Outside != 1 || seen.WiderReaders {
			t.Errorf("preview %+v", seen)
		}
		if len(seen.Labels) != 2 || seen.Labels[0].Name != "bug" || seen.Labels[0].Issues != 2 || seen.Labels[0].LabelID == nil || seen.Labels[1].Color != "blue" || seen.Labels[1].LabelID != nil {
			t.Errorf("labels %+v", seen.Labels)
		}
		if len(seen.People) != 2 || seen.People[0].Login != "ada" || deref(seen.People[0].UserID) != e.owner.UserID || seen.People[1].UserID != nil {
			t.Errorf("people %+v", seen.People)
		}
		if len(seen.Milestones) != 1 || deref(seen.Milestones[0].ReleaseID) != release.ID {
			t.Errorf("milestones %+v", seen.Milestones)
		}
		if n := e.count(`SELECT COUNT(*) FROM git_issues`); n != 0 {
			t.Errorf("a preview saved %d issues", n)
		}

		must(e.TakeGitIssues(ctx, e.owner, link, choice))(t)
		e.refused(skip(e.TakeGitIssues(ctx, e.owner, link, choice)), "git_issues_running")
		r.settle()
		pr := must(e.ProjectRepos(ctx, e.owner, e.p.ID))(t)[0]
		if pr.IssuesPast != "done" || pr.IssuesDone != 3 || pr.IssuesTotal != 3 {
			t.Errorf("progress %+v", pr)
		}
		a, b, c := r.here(parent), r.here(child), r.here(never)
		if a.Description != "With [#2](https://github.com/nova-works/rocket/issues/2)" || b.Description != "Of "+a.Key || deref(b.ParentID) != a.ID {
			t.Errorf("texts %q and %q", a.Description, b.Description)
		}
		if deref(a.ReporterID) != e.owner.UserID || deref(a.AssigneeID) != e.owner.UserID || b.ReporterID != nil || deref(b.ImportedName) != "kim" {
			t.Error("people were not recognized")
		}
		if len(a.LabelIDs) != 2 || len(a.ReleaseIDs) != 1 || a.CreatedAt != r.row(parent).CreatedAt || a.ResolvedAt != nil {
			t.Errorf("the first one: %+v", a)
		}
		if gi := r.row(never); c.ResolvedAt == nil || *c.ResolvedAt != *gi.ClosedAt || len(c.LabelIDs) != 2 {
			t.Errorf("one that was closed: %+v", c)
		}
		if gi := r.row(stranger); gi.Place != "waiting" || gi.IssueID != nil {
			t.Errorf("one of a stranger is %s", gi.Place)
		}
		if list := must(e.Comments(ctx, e.owner, a.ID, ""))(t); len(list) != 1 || list[0].Body != "Old words" || deref(list[0].AuthorID) != e.owner.UserID {
			t.Errorf("comments %+v", list)
		}

		// Nobody is told, and the project has one line about it.
		if queued := e.queued(all); len(queued) != 0 {
			t.Errorf("the past was told: %s", kinds(queued))
		}
		if n := e.count(`SELECT COUNT(*) FROM notifications`); n != 0 {
			t.Errorf("%d notifications", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM events WHERE kind = 'issue.taken_over' AND new_value = '3'`); n != 1 {
			t.Errorf("%d lines in the history", n)
		}

		// Again it creates nothing twice, not even what was deleted here.
		want := r.issues()
		again := must(e.PreviewGitIssues(ctx, e.owner, link, choice))(t)
		if again.Issues != 0 || again.Known != 4 {
			t.Errorf("the second preview %+v", again)
		}
		must(e.TakeGitIssues(ctx, e.owner, link, choice))(t)
		r.settle()
		if got := r.issues(); got != want {
			t.Errorf("the second time:\n%s\nwant\n%s", got, want)
		}
		if n := e.count(`SELECT COUNT(*) FROM events WHERE kind = 'issue.taken_over'`); n != 1 {
			t.Errorf("%d lines in the history after nothing was taken", n)
		}
		e.ok(e.DeleteIssue(ctx, e.owner, c.ID, false))
		e.ok(e.DeleteIssue(ctx, e.owner, c.ID, true))
		must(e.TakeGitIssues(ctx, e.owner, link, choice))(t)
		r.settle()
		if n := e.count(`SELECT COUNT(*) FROM issues`); n != 2 {
			t.Errorf("%d issues after one was deleted for good", n)
		}
	})
}

// A take-over can end at any call. The next rounds go on, and nothing is lost or twice.
func TestGitIssuesTakeOverBreaksOff(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		fake := githubtest.New()
		repo := fake.NewRepo("nova-works/rocket", false)
		fake.PageSize(2)
		issuePast(repo)
		app, since := fake.NewApp("nova-works"), fake.Now().Add(time.Second)
		n := repo.OpenIssue(githubtest.Issue{Title: "New one", Text: "After #1"})
		repo.Comment(n, "sam", "And me")
		r := e.tracks(fake, app, repo, since, "all")
		r.settle()
		want := r.issues()
		for at := 1; ; at++ {
			r = e.tracks(fake, app, repo, since, "all")
			b := &breaking{RoundTripper: fake.Client().Transport, at: at}
			e.HTTP = &http.Client{Transport: b}
			r.look()
			if b.calls < at {
				if at < 12 {
					t.Fatalf("only %d calls", b.calls)
				}
				return
			}
			r.settle()
			if got := r.issues(); got != want {
				t.Fatalf("broken off at call %d:\n%s\nwant\n%s", at, got, want)
			}
			if n := e.count(`SELECT COUNT(*) FROM project_repos WHERE issues_past = 'done' AND issues_done = 3 AND issues_total = 3`); n != 1 {
				t.Fatalf("broken off at call %d: it does not end", at)
			}
		}
	})
}

// What a stranger wrote is nowhere but in the box until a person lets it in.
func TestGitIssuesOfStrangers(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		r, repo := e.newTracks(false)
		all, _ := e.hook(nowhere, "", "", hookKinds...)
		n := repo.OpenIssue(githubtest.Issue{Title: "Xylofrost", Text: "Do xylofrost", Author: "sam", Labels: []string{"bug"}})
		first, second := repo.Comment(n, "sam", "More xylofrost"), repo.Comment(n, "eve", "Even xylofrost")
		known := repo.OpenIssue(githubtest.Issue{Title: "Ours"})
		repo.Comment(known, "eve", "Any xylofrost?")
		r.settle()

		nowhere := func(when string) {
			t.Helper()
			e.unseen(when, "xylofrost")
			if hits := must(e.Search(ctx, e.owner, e.ws.ID, SearchInput{Q: "xylofrost"}))(t); len(hits) != 0 {
				t.Errorf("%s: search finds %+v", when, hits)
			}
			if list := must(e.Issues(ctx, e.owner, e.ws.ID, IssueFilter{}))(t); list.Total != 1 {
				t.Errorf("%s: %d issues", when, list.Total)
			}
			var file strings.Builder
			e.ok(must(e.ExportProject(ctx, e.owner, e.p.ID, "json"))(t).Write(&file))
			if strings.Contains(strings.ToLower(file.String()), "xylofrost") {
				t.Errorf("%s: it is in the export", when)
			}
			if said := strings.ToLower(toJSON(e.queued(all))); strings.Contains(said, "xylofrost") {
				t.Errorf("%s: it was sent: %s", when, said)
			}
		}
		nowhere("in the box")
		box := must(e.GitHubBox(ctx, e.owner, e.p.ID, "", 0, 0))(t)
		if box.Total != 1 || len(box.Issues) != 1 || box.Issues[0].Title != "Xylofrost" || len(box.Issues[0].Comments) != 2 || len(box.Later) != 1 || box.Later[0].Comments != 1 {
			t.Fatalf("box %+v", box)
		}
		needs := must(e.NeedsYou(ctx, e.owner, e.ws.ID))(t)
		if needs.Total != 0 || len(needs.GitHub) != 1 || needs.GitHub[0].Issues != 1 || needs.GitHub[0].Later != 1 {
			t.Errorf("needs you %+v", needs)
		}
		if got := must(e.NeedsYou(ctx, e.key(e.owner, "", nil), e.ws.ID))(t); len(got.GitHub) != 0 {
			t.Errorf("a key sees %+v", got.GitHub)
		}
		if got := must(e.NeedsYou(ctx, e.join("Vera Viewer", "viewer"), e.ws.ID))(t); len(got.GitHub) != 0 {
			t.Errorf("a viewer sees %+v", got.GitHub)
		}

		// Nobody lets in a text that they did not see.
		one := box.Issues[0]
		repo.EditIssue(n, "Xylofrost", "Do xylofrost and more")
		r.settle()
		e.refused(skip(e.AcceptGitIssue(ctx, e.owner, one.ID, GitAcceptInput{Revision: one.Revision})), "stale")
		one = must(e.GitHubBox(ctx, e.owner, e.p.ID, "", 0, 0))(t).Issues[0]
		repo.EditComment(first, "Changed xylofrost")
		r.settle()
		e.refused(skip(e.AcceptGitIssue(ctx, e.owner, one.ID, GitAcceptInput{Revision: one.Revision, Comments: []GitAccepted{{one.Comments[0].ID, one.Comments[0].Revision}}})), "stale")
		e.refused(e.AcceptGitComment(ctx, e.owner, one.Comments[0].ID, 2), "wrong_state")

		// A declined one stays away, also after a change there, and can still come in.
		e.ok(e.DeclineGitIssue(ctx, e.owner, one.ID))
		e.ok(e.DeclineGitIssue(ctx, e.owner, one.ID))
		repo.EditIssue(n, "Xylofrost", "Do more xylofrost")
		r.settle()
		nowhere("declined")
		if box = must(e.GitHubBox(ctx, e.owner, e.p.ID, "waiting", 0, 0))(t); box.Total != 0 {
			t.Error("a declined one waits again")
		}
		one = must(e.GitHubBox(ctx, e.owner, e.p.ID, "declined", 0, 0))(t).Issues[0]
		is := must(e.AcceptGitIssue(ctx, e.owner, one.ID, GitAcceptInput{Revision: one.Revision, TypeID: ptr(e.p.Types[1].ID), Comments: []GitAccepted{{one.Comments[0].ID, one.Comments[0].Revision}}}))(t)
		if is.Description != "Do more xylofrost" || deref(is.ImportedName) != "sam" || is.TypeID != e.p.Types[1].ID || len(is.LabelIDs) != 1 || is.GitHub == nil || is.GitHub.Waiting != 1 {
			t.Errorf("accepted %+v %+v", is, is.GitHub)
		}
		if list := must(e.Comments(ctx, e.owner, is.ID, ""))(t); len(list) != 1 || list[0].Body != "Changed xylofrost" || deref(list[0].Imported) != "sam" {
			t.Errorf("comments %+v", list)
		}

		// Later words wait again, and what was let in stays as it is.
		repo.EditIssue(n, "Zebrafrost", "Do zebrafrost")
		repo.EditComment(first, "Later zebrafrost")
		repo.EditComment(second, "Even zebrafrost")
		repo.CloseIssue(n, "completed")
		r.settle()
		e.unseen("later", "zebrafrost")
		if is = e.load(is.ID); is.Title != "Xylofrost" || is.GitHub.Waiting != 3 || is.GitHub.Differs || is.ResolvedAt == nil {
			t.Errorf("after an edit %+v %+v", is.Issue, is.GitHub)
		}
		if g := must(e.Issue(ctx, e.key(e.owner, "", nil), is.ID))(t).GitHub; g.Waiting != 0 {
			t.Error("a key learns that something waits")
		}
		text := must(e.IssueGitHubText(ctx, e.owner, is.ID))(t)
		if !text.Waits || text.Title != "Zebrafrost" || len(text.Comments) != 2 {
			t.Errorf("text %+v", text)
		}
		for _, c := range text.Comments {
			e.refused(e.AcceptGitComment(ctx, e.owner, c.ID, c.Revision-1), "stale")
		}
		e.ok(e.AcceptGitComment(ctx, e.owner, text.Comments[0].ID, text.Comments[0].Revision))
		e.ok(e.AcceptGitComment(ctx, e.owner, text.Comments[0].ID, text.Comments[0].Revision))
		e.ok(e.DeclineGitComment(ctx, e.owner, text.Comments[1].ID))
		e.refused(skip(e.UseGitHubText(ctx, e.owner, is.ID, GitHubTextInput{Title: true, Revision: text.Revision - 1})), "stale")
		is = must(e.UseGitHubText(ctx, e.owner, is.ID, GitHubTextInput{Title: true, Revision: text.Revision}))(t)
		if is.Title != "Zebrafrost" || is.Description != "Do more xylofrost" || is.GitHub.Waiting != 0 {
			t.Errorf("after the title was used %+v %+v", is, is.GitHub)
		}
		if list := must(e.Comments(ctx, e.owner, is.ID, ""))(t); len(list) != 1 || list[0].Body != "Later zebrafrost" || list[0].EditedAt == nil {
			t.Errorf("comments %+v", list)
		}
		e.unseen("a declined comment", "even zebrafrost")
	})
}

// unseen looks for a word in all tables but the two where texts of strangers wait.
func (e *env) unseen(when, word string) {
	e.t.Helper()
	if e.DB.Dialect != store.SQLite {
		return
	}
	var columns []struct {
		Table  string `db:"tab"`
		Column string `db:"col"`
	}
	e.ok(e.DB.Q().Select(e.t.Context(), &columns, `SELECT m.name AS tab, c.name AS col FROM sqlite_master m JOIN pragma_table_info(m.name) c WHERE m.type = 'table' AND m.name NOT IN ('git_issues', 'git_comments') AND m.name NOT LIKE 'sqlite_%'`))
	if len(columns) < 100 {
		e.t.Fatalf("only %d columns", len(columns))
	}
	for _, c := range columns {
		if n := e.count(`SELECT COUNT(*) FROM "`+c.Table+`" WHERE LOWER(CAST("`+c.Column+`" AS TEXT)) LIKE ?`, "%"+word+"%"); n > 0 {
			e.t.Errorf("%s: %q stands in %s.%s", when, word, c.Table, c.Column)
		}
	}
}

// Two people decide at the same time, and the first one counts.
func TestGitIssueDecidedByTwo(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		r, repo := e.newTracks(false)
		other := e.join("Mia Member", "member")
		for _, x := range []struct {
			name string
			race func(id string) (first, second error)
			same bool
		}{
			{"both accept", func(id string) (error, error) {
				return both(func() error { return skip(e.AcceptGitIssue(ctx, e.owner, id, GitAcceptInput{Revision: 1})) },
					func() error { return skip(e.AcceptGitIssue(ctx, other, id, GitAcceptInput{Revision: 1})) })
			}, true},
			{"one is a duplicate", func(id string) (error, error) {
				ours := e.issue("The same", IssueInput{})
				return both(func() error { return skip(e.AcceptGitIssue(ctx, e.owner, id, GitAcceptInput{Revision: 1})) },
					func() error { return e.DuplicateGitIssue(ctx, other, id, GitDuplicateInput{Issue: ours.ID}) })
			}, false},
		} {
			n := repo.OpenIssue(githubtest.Issue{Title: "A wish", Author: "sam"})
			r.settle()
			gi := r.row(n)
			a, b := x.race(gi.ID)
			if x.same && (a != nil || b != nil) {
				t.Errorf("%s: %v and %v", x.name, a, b)
			}
			if !x.same && (a == nil) == (b == nil) {
				t.Errorf("%s: %v and %v", x.name, a, b)
			}
			want := 1
			if !x.same && a != nil {
				want = 0
			}
			if got := e.count(`SELECT COUNT(*) FROM issues WHERE title = 'A wish' AND imported_name = 'sam'`); got != want {
				t.Errorf("%s: %d issues", x.name, got)
			}
			e.sql(`DELETE FROM issues`)
		}
	})
}

func both(first, second func() error) (a, b error) {
	var wait sync.WaitGroup
	wait.Go(func() { a = first() })
	wait.Go(func() { b = second() })
	wait.Wait()
	return a, b
}

func TestGitIssueDuplicate(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		r, repo := e.newTracks(false)
		ours := e.issue("Dark window", IssueInput{})
		n := repo.OpenIssue(githubtest.Issue{Title: "Xylofrost", Author: "sam"})
		repo.Comment(n, "sam", "More xylofrost")
		r.settle()
		gi := r.row(n)
		e.refused(e.DuplicateGitIssue(ctx, e.owner, gi.ID, GitDuplicateInput{Issue: "NOVA-999"}), "not_found")
		e.ok(e.DuplicateGitIssue(ctx, e.owner, gi.ID, GitDuplicateInput{Issue: ours.Key}))
		e.ok(e.DuplicateGitIssue(ctx, e.owner, gi.ID, GitDuplicateInput{Issue: ours.Key}))
		repo.EditIssue(n, "Xylofrost again", "")
		repo.Comment(n, "sam", "Much xylofrost")
		r.settle()
		is := e.load(ours.ID)
		if len(is.URLs) != 1 || is.URLs[0].URL != gi.URL || is.Title != "Dark window" {
			t.Errorf("links %+v", is.URLs)
		}
		if n := e.count(`SELECT COUNT(*) FROM git_issues WHERE LOWER(title) LIKE '%xylo%' OR body <> ''`) + e.count(`SELECT COUNT(*) FROM git_comments`); n != 0 {
			t.Errorf("%d texts are kept", n)
		}
		if box := must(e.GitHubBox(ctx, e.owner, e.p.ID, "", 0, 0))(t); box.Total != 0 {
			t.Error("it still waits")
		}
	})
}

// Of what both sides can change, GitHub has the title and text until somebody changes
// them here, and Kura everything else.
func TestGitIssueWhoWins(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		r, repo := e.newTracks(false)
		n := repo.OpenIssue(githubtest.Issue{Title: "One", Text: "Text one", Labels: []string{"bug"}})
		k := repo.Comment(n, "ada", "Said")
		r.settle()
		id := r.here(n).ID
		mine := must(e.CreateLabel(ctx, e.owner, e.ws.ID, LabelInput{Name: ptr("mine")}))(t)
		var bug string
		e.ok(e.DB.Q().Get(ctx, &bug, `SELECT id FROM labels WHERE name = 'bug'`))
		must(e.UpdateIssue(ctx, e.owner, id, IssueInput{Title: ptr("My title"), AddLabels: &[]string{mine.ID}, DropLabels: &[]string{bug}, Priority: ptr("high")}))(t)
		repo.EditIssue(n, "Two", "Text two")
		r.settle()
		is := e.load(id)
		if is.Title != "My title" || is.Description != "Text two" || !is.GitHub.Differs || is.GitHub.TitleFrom != "own" || is.GitHub.TextFrom != "github" {
			t.Errorf("after an edit there %+v %+v", is, is.GitHub)
		}
		if !slices.Equal(is.LabelIDs, []string{mine.ID}) || is.Priority != "high" {
			t.Errorf("labels %v", is.LabelIDs)
		}
		repo.LabelIssue(n, "bug", "urgent")
		r.settle()
		if is = e.load(id); len(is.LabelIDs) != 2 || slices.Contains(is.LabelIDs, bug) {
			t.Errorf("a label that was taken away here came back: %v", is.LabelIDs)
		}
		// Keeping what is here ends the offer, until there is another text.
		is = must(e.UseGitHubText(ctx, e.owner, id, GitHubTextInput{Revision: r.row(n).Revision}))(t)
		if is.GitHub.Differs || is.Title != "My title" {
			t.Errorf("kept %+v", is.GitHub)
		}
		repo.EditIssue(n, "Three", "Text two")
		r.settle()
		if is = e.load(id); !is.GitHub.Differs {
			t.Error("a new title is not offered")
		}
		is = must(e.UseGitHubText(ctx, e.owner, id, GitHubTextInput{Title: true, Revision: r.row(n).Revision}))(t)
		repo.EditIssue(n, "Four", "Text two")
		r.settle()
		if got := e.load(id); is.Title != "Three" || got.Title != "Four" || got.GitHub.Differs {
			t.Errorf("%q, then %q", is.Title, got.Title)
		}

		// A comment follows until it is deleted here.
		repo.EditComment(k, "Said more")
		r.settle()
		list := must(e.Comments(ctx, e.owner, id, ""))(t)
		if len(list) != 1 || list[0].Body != "Said more" {
			t.Fatalf("comments %+v", list)
		}
		e.ok(e.DeleteComment(ctx, e.owner, list[0].ID))
		repo.EditComment(k, "Said again")
		r.settle()
		if list = must(e.Comments(ctx, e.owner, id, ""))(t); len(list) != 0 {
			t.Errorf("a deleted comment came back: %+v", list)
		}
		k = repo.Comment(n, "ada", "Another")
		r.settle()
		repo.DeleteComment(k)
		r.settle()
		if list = must(e.Comments(ctx, e.owner, id, ""))(t); len(list) != 1 {
			t.Errorf("deleting at GitHub took it away here: %+v", list)
		}
	})
}

func TestGitIssueCloses(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		r, repo := e.newTracks(false)
		n := repo.OpenIssue(githubtest.Issue{Title: "Dropped"})
		r.settle()
		repo.CloseIssue(n, "not_planned")
		r.settle()
		is := r.here(n)
		if is.ResolvedAt == nil || len(is.LabelIDs) != 1 || e.count(`SELECT COUNT(*) FROM labels WHERE name = 'Not planned'`) != 1 {
			t.Errorf("not planned: %+v", is)
		}
		if n := e.count(`SELECT COUNT(*) FROM events WHERE field = 'github_closed' AND issue_id = ?`, is.ID); n != 1 {
			t.Errorf("%d lines say why it is finished", n)
		}
		// Opened again there it stays finished here, and shows it. The next time counts again.
		repo.ReopenIssue(n)
		r.settle()
		if is = r.here(n); is.ResolvedAt == nil || is.GitHub.State != "open" || is.GitHub.StateReason != "reopened" {
			t.Errorf("opened again: %+v %+v", is.Issue, is.GitHub)
		}
		must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{StatusID: ptr(e.p.status("Todo"))}))(t)
		r.settle()
		if r.here(n).ResolvedAt != nil {
			t.Error("the same state was used twice")
		}
		repo.CloseIssue(n, "completed")
		r.settle()
		if is = r.here(n); is.ResolvedAt == nil {
			t.Error("closed again it is not finished")
		}
		// What people do here with a closed one is not taken back.
		must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{StatusID: ptr(e.p.status("Todo"))}))(t)
		repo.LabelIssue(n, "bug")
		r.settle()
		if r.here(n).ResolvedAt != nil {
			t.Error("a label finished it again")
		}

		// The rules of the project hold.
		must(e.SetTransitions(ctx, e.owner, e.p.ID, []TransitionInput{{FromStatusID: e.p.status("In Progress"), ToStatusID: e.p.status("Done")}}))(t)
		n = repo.OpenIssue(githubtest.Issue{Title: "Held", Labels: []string{"bug"}})
		r.settle()
		repo.LabelIssue(n, "urgent")
		repo.EditIssue(n, "Held here", "")
		repo.CloseIssue(n, "completed")
		r.fake.Pass(gitSettles)
		r.settle()
		is = r.here(n)
		if is.ResolvedAt != nil || is.GitHub.Refused == nil || is.Title != "Held here" || len(is.LabelIDs) != 1 {
			t.Errorf("held by a rule: %+v %+v", is.Issue, is.GitHub)
		}
		if n := e.count(`SELECT COUNT(*) FROM events WHERE field = 'github_closed' AND issue_id = ?`, is.ID); n != 0 {
			t.Error("the history says that it was finished")
		}

		// So do those before done.
		must(e.SetTransitions(ctx, e.owner, e.p.ID, nil))(t)
		e.standards(true)
		e.asks(e.p, DoneBoxes)
		n = repo.OpenIssue(githubtest.Issue{Title: "Half", Text: "- [x] one\n- [ ] two"})
		r.settle()
		must(e.UpdateIssue(ctx, e.owner, r.here(n).ID, IssueInput{TypeID: ptr(e.p.kind("Task"))}))(t)
		repo.CloseIssue(n, "completed")
		r.fake.Pass(gitSettles)
		r.settle()
		if is = r.here(n); is.ResolvedAt != nil || !strings.Contains(deref(is.GitHub.Refused), "1") {
			t.Errorf("a box is open: %+v, refused %q", is.Issue, deref(is.GitHub.Refused))
		}
	})
}

// GitHub closes an issue by a commit before it says that the commit came without a pull
// request. Until that is known nothing is refused because the code is missing.
func TestGitIssueClosedByItsCode(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		r, repo := e.newTracks(false)
		e.standards(true)
		e.asks(e.p, DoneCode)
		opened := func(title string) (number int64, is IssueDetail) {
			number = repo.OpenIssue(githubtest.Issue{Title: title})
			r.settle()
			must(e.UpdateIssue(t.Context(), e.owner, r.here(number).ID, IssueInput{TypeID: ptr(e.p.kind("Task"))}))(t)
			return number, r.here(number)
		}
		n, is := opened("With code")
		without, _ := opened("Without code")
		repo.Commit("main", "ada", is.Key+" Repair")
		repo.CloseIssue(n, "completed")
		repo.CloseIssue(without, "completed")
		e.clock = func() time.Time { return r.fake.Now().Add(-3 * time.Minute) }
		r.look()
		for _, number := range []int64{n, without} {
			if is := r.here(number); is.ResolvedAt != nil || is.GitHub.State != "closed" || is.GitHub.Refused != nil {
				t.Errorf("right after it was closed: %+v %+v", is.Issue, is.GitHub)
			}
		}
		if e.count(`SELECT COUNT(*) FROM git_repos WHERE failures = 0 AND next_read_at = ?`, e.clock().Add(gitSettles).UnixMilli()) != 1 {
			t.Error("the next look is not soon")
		}
		e.clock = r.fake.Now
		r.fake.Pass(gitSettles)
		r.look()
		if is := r.here(n); is.ResolvedAt == nil || is.GitHub.Refused != nil {
			t.Errorf("with its code: %+v %+v", is.Issue, is.GitHub)
		}
		if is := r.here(without); is.ResolvedAt != nil || !strings.Contains(strings.ToLower(deref(is.GitHub.Refused)), "code") {
			t.Errorf("without code: %+v %+v", is.Issue, is.GitHub)
		}
	})
}

// What a round read of issues and could not save, because the project was archived just
// then, comes with the next look after that.
func TestGitIssuesArchivedMeanwhile(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		r, repo := e.newTracks(false)
		archive := func(archived bool) {
			must(e.UpdateProject(t.Context(), e.owner, e.p.ID, ProjectInput{Archived: &archived}))(t)
		}
		at := ""
		e.HTTP = &http.Client{Transport: &meddling{r.fake.Client().Transport, func(path string) {
			if at != "" && strings.HasSuffix(path, at) {
				at = ""
				archive(true)
			}
		}}}
		n := repo.OpenIssue(githubtest.Issue{Title: "One"})
		r.settle()
		says := func(title string, comments int) {
			t.Helper()
			var got string
			e.ok(e.DB.Q().Get(t.Context(), &got, `SELECT title FROM issues WHERE id = ?`, *r.row(n).IssueID))
			if n := e.count(`SELECT COUNT(*) FROM comments`); at != "" || got != title || n != comments {
				t.Errorf("%q with %d comments, not %q with %d; still to come: %q", got, n, title, comments, at)
			}
		}
		repo.EditIssue(n, "Two", "")
		at = "/issues"
		r.look()
		says("One", 0)
		archive(false)
		r.settle()
		says("Two", 0)

		repo.Comment(n, "ada", "Said")
		at = "/issues/comments"
		r.look()
		says("Two", 0)
		archive(false)
		r.settle()
		says("Two", 1)

		// A choice is not lost either.
		e.sql(`DELETE FROM git_issues`)
		e.sql(`UPDATE project_repos SET issues_from = ?, issues_past = 'waiting', issues_choice = ?`, r.fake.Now().Add(time.Hour).UnixMilli(), toJSON(GitIssueChoice{State: "all"}))
		at = "/issues"
		r.look()
		if at != "" || e.count(`SELECT COUNT(*) FROM project_repos WHERE issues_past = 'waiting'`) != 1 {
			t.Error("the choice is over before anything came")
		}
		archive(false)
		r.settle()
		if e.count(`SELECT COUNT(*) FROM git_issues WHERE place = 'taken'`) != 1 {
			t.Error("the chosen issue is missing")
		}
	})
}

func TestGitIssueGone(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		r, repo := e.newTracks(false)
		other := r.fake.NewRepo("nova-works/other", false)
		deleted, moved := repo.OpenIssue(githubtest.Issue{Title: "Deleted"}), repo.OpenIssue(githubtest.Issue{Title: "Moved"})
		waits, missed := repo.OpenIssue(githubtest.Issue{Title: "Waits", Author: "sam"}), repo.OpenIssue(githubtest.Issue{Title: "Missed"})
		repo.Comment(deleted, "sam", "Me too")
		r.settle()
		r.fake.Messages()
		repo.DeleteIssue(deleted)
		repo.MoveIssue(moved, other)
		repo.DeleteIssue(waits)
		messages := r.fake.Messages()
		for order := range githubtest.Orders(messages[:3]) {
			for _, m := range order {
				r.told(m)
				r.told(m)
			}
			r.settle()
		}
		if a, b := r.here(deleted), r.here(moved); deref(a.GitHub.Gone) != "deleted" || a.GitHub.GoneAt == nil || a.GitHub.Waiting != 0 || deref(b.GitHub.Gone) != "moved" || a.ResolvedAt != nil {
			t.Errorf("gone %+v, %+v", a.GitHub, b.GitHub)
		}
		if n := e.count(`SELECT COUNT(*) FROM git_issues WHERE number = ?`, waits); n != 0 {
			t.Error("a deleted one still waits")
		}
		// Without a message the complete list tells, once a day.
		repo.DeleteIssue(missed)
		r.settle()
		if r.here(missed).GitHub.Gone != nil {
			t.Error("the list of changes tells of a deleted one")
		}
		r.fake.Pass(25 * time.Hour)
		r.settle()
		if deref(r.here(missed).GitHub.Gone) != "deleted" {
			t.Error("nobody noticed that it is gone")
		}

		// Issues that are switched off are no reason to call anything gone.
		n := repo.OpenIssue(githubtest.Issue{Title: "Stays"})
		r.settle()
		repo.SwitchIssues(false)
		r.fake.Pass(25 * time.Hour)
		r.look()
		pr := must(e.ProjectRepos(ctx, e.owner, e.p.ID))(t)[0]
		if r.here(n).GitHub.Gone != nil || pr.LastError == "" || pr.State != "ok" || deref(pr.AccountState) != "ok" {
			t.Errorf("switched off %+v", pr)
		}
		e.refused(skip(e.PreviewGitIssues(ctx, e.owner, r.link, GitIssueChoice{State: "all"})), "git_issues_off")
		repo.SwitchIssues(true)
		repo.EditIssue(n, "Stays here", "")
		r.settle()
		if pr = must(e.ProjectRepos(ctx, e.owner, e.p.ID))(t)[0]; r.here(n).Title != "Stays here" || pr.LastError != "" {
			t.Errorf("switched on again %+v", pr)
		}
	})
}

// An issue that is in the trash or in another project catches up when it is back.
func TestGitIssueAway(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		r, repo := e.newTracks(false)
		n := repo.OpenIssue(githubtest.Issue{Title: "One"})
		r.settle()
		id := r.here(n).ID
		change := func(title string) {
			t.Helper()
			repo.EditIssue(n, title, "About "+title)
			repo.Comment(n, "ada", "Said "+title)
			r.settle()
		}
		says := func(when, title string, comments int) {
			t.Helper()
			var got string
			e.ok(e.DB.Q().Get(ctx, &got, `SELECT title FROM issues WHERE id = ?`, id))
			if n := e.count(`SELECT COUNT(*) FROM comments WHERE issue_id = ?`, id); got != title || n != comments {
				t.Errorf("%s: %q with %d comments", when, got, n)
			}
		}
		e.ok(e.DeleteIssue(ctx, e.owner, id, false))
		change("Two")
		says("in the trash", "One", 0)
		must(e.RestoreIssue(ctx, e.owner, id))(t)
		r.settle()
		says("restored", "Two", 1)

		there := e.project("Moon", "MOON")
		must(e.TransferIssue(ctx, e.owner, id, TransferInput{ProjectID: there.ID}))(t)
		change("Three")
		says("elsewhere", "Two", 1)
		if g := e.load(id).GitHub; g.Follows {
			t.Error("it follows in another project")
		}
		must(e.TransferIssue(ctx, e.owner, id, TransferInput{ProjectID: e.p.ID}))(t)
		r.settle()
		says("back again", "Three", 2)

		// Switched off nothing comes, and switched on what was opened in between does not.
		must(e.UpdateProjectRepo(ctx, e.owner, r.link, ProjectRepoChange{FollowsIssues: ptr(false)}))(t)
		r.fake.Pass(time.Minute)
		between := repo.OpenIssue(githubtest.Issue{Title: "In between"})
		change("Four")
		says("switched off", "Three", 2)
		r.fake.Pass(time.Minute)
		must(e.UpdateProjectRepo(ctx, e.owner, r.link, ProjectRepoChange{FollowsIssues: ptr(true)}))(t)
		later := repo.OpenIssue(githubtest.Issue{Title: "Later"})
		r.settle()
		says("switched on", "Four", 3)
		if r.here(later).Title != "Later" || e.count(`SELECT COUNT(*) FROM git_issues WHERE number = ?`, between) != 0 {
			t.Error("the wrong ones came")
		}

		e.ok(e.UnfollowGitHub(ctx, e.owner, id))
		e.ok(e.UnfollowGitHub(ctx, e.owner, id))
		change("Five")
		repo.CloseIssue(n, "completed")
		r.settle()
		says("cut off", "Four", 3)
		if e.load(id).ResolvedAt != nil {
			t.Error("it was finished after it was cut off")
		}
	})
}

// Who reads an issue in another project may not know the repository. So nothing that is only
// at GitHub is shown there, or once the project left the workspace, and nothing new is kept.
func TestGitIssueShowsNothingElsewhere(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		r, repo := e.newTracks(false)
		moon := e.project("Moon", "MOON")
		lena := e.join("Lena Limited", "member", moon.ID)
		n := repo.OpenIssue(githubtest.Issue{Title: "One"})
		repo.Comment(n, "sam", "Waits already")
		r.settle()
		id := r.here(n).ID
		waiting := must(e.IssueGitHubText(ctx, e.owner, id))(t).Comments[0]
		nothing := func(when string, who Actor, workspace, project string) {
			t.Helper()
			for name, err := range map[string]error{
				"text":    skip(e.IssueGitHubText(ctx, who, id)),
				"use":     skip(e.UseGitHubText(ctx, who, id, GitHubTextInput{Revision: 2})),
				"accept":  e.AcceptGitComment(ctx, who, waiting.ID, waiting.Revision),
				"decline": e.DeclineGitComment(ctx, who, waiting.ID),
			} {
				if codeOf(err) != "not_found" {
					t.Errorf("%s, %s: %v", when, name, err)
				}
			}
			if box := must(e.GitHubBox(ctx, who, project, "", 0, 0))(t); box.Total+box.More+len(box.Issues)+len(box.Later) != 0 {
				t.Errorf("%s: %+v", when, box)
			}
			if needs := must(e.NeedsYou(ctx, who, workspace))(t); len(needs.GitHub) != 0 {
				t.Errorf("%s: needs you %+v", when, needs.GitHub)
			}
			if g := must(e.Issue(ctx, who, id))(t).GitHub; g.Waiting != 0 || g.Differs || g.Follows {
				t.Errorf("%s: %+v", when, g)
			}
		}

		must(e.TransferIssue(ctx, e.owner, id, TransferInput{ProjectID: moon.ID}))(t)
		repo.EditIssue(n, "Secret", "Written after the move")
		for _, who := range []string{"ada", "sam"} {
			repo.Comment(n, who, "Secret comment")
		}
		r.settle()
		e.sql(`UPDATE git_repos SET etags = '{}', listed_at = NULL`)
		e.sql(`UPDATE project_repos SET issues_listed_at = NULL`)
		r.settle()
		if gi := r.row(n); gi.Title != "One" || gi.Body != "" || e.count(`SELECT COUNT(*) FROM git_comments WHERE waiting_body LIKE 'Secret%'`) != 0 {
			t.Errorf("it is kept: %+v", gi)
		}
		nothing("elsewhere", lena, e.ws.ID, moon.ID)
		must(e.TransferIssue(ctx, e.owner, id, TransferInput{ProjectID: e.p.ID}))(t)
		r.settle()
		if is := e.load(id); is.Title != "Secret" || is.CommentCount != 1 || is.GitHub.Waiting != 2 {
			t.Errorf("back again: %+v %+v", is.Issue, is.GitHub)
		}

		there := must(e.CreateWorkspace(ctx, e.owner, WorkspaceInput{Name: ptr("Elsewhere"), Slug: ptr("elsewhere")}))(t)
		must(e.MoveProject(ctx, e.owner, e.p.ID, MoveProjectInput{WorkspaceID: there.ID}))(t)
		nothing("in another workspace", e.owner, there.ID, e.p.ID)
	})
}

// Whoever writes without end fills neither the database nor the box.
func TestGitCommentsHaveAnEnd(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		r, repo := e.newTracks(false)
		waits := func(where string, args ...any) int {
			return e.count(`SELECT COUNT(*) FROM git_comments WHERE place = 'waiting'`+where, args...)
		}
		box := func(state string) GitBoxIssue {
			t.Helper()
			return must(e.GitHubBox(ctx, e.owner, e.p.ID, state, 0, 0))(t).Issues[0]
		}
		n := repo.OpenIssue(githubtest.Issue{Title: "A wish", Author: "sam"})
		for i := range maxWaitingComments + 2 {
			repo.Comment(n, "sam", fmt.Sprintf("Please %d", i))
		}
		r.settle()
		one := box("")
		if len(one.Comments) != maxWaitingComments || !one.More || one.Comments[0].Body != "Please 0" {
			t.Fatalf("%d wait, more %v", len(one.Comments), one.More)
		}
		repo.Comment(n, "sam", "And please")
		repo.Comment(n, "ada", "We will see")
		r.settle()
		if waits("") != maxWaitingComments {
			t.Errorf("then %d wait", waits(""))
		}
		// With room the next ones come.
		e.ok(e.DeclineGitComment(ctx, e.owner, one.Comments[0].ID))
		r.settle()
		if waits("") != maxWaitingComments || waits(` AND waiting_body = ?`, fmt.Sprintf("Please %d", maxWaitingComments)) != 1 {
			t.Errorf("after one was declined %d wait", waits(""))
		}

		// Of a declined issue nothing more is read, and all is once it is accepted.
		e.ok(e.DeclineGitIssue(ctx, e.owner, one.ID))
		e.sql(`DELETE FROM git_comments`)
		repo.Comment(n, "sam", "Why not?")
		r.settle()
		if e.count(`SELECT COUNT(*) FROM git_comments`) != 0 {
			t.Error("the comments of a declined issue are read")
		}
		one = box("declined")
		is := must(e.AcceptGitIssue(ctx, e.owner, one.ID, GitAcceptInput{Revision: one.Revision}))(t)
		r.settle()
		if list := must(e.Comments(ctx, e.owner, is.ID, ""))(t); len(list) != 1 || list[0].Body != "We will see" || waits("") != maxWaitingComments {
			t.Errorf("%d comments came along, %d wait", len(list), waits(""))
		}

		// Few long ones are as much as many short ones. One that grew has to go.
		long := strings.Repeat("Word ", 12_000)
		n = repo.OpenIssue(githubtest.Issue{Title: "A long wish", Author: "sam"})
		short := repo.Comment(n, "sam", "Short")
		for range 5 {
			repo.Comment(n, "sam", long)
		}
		r.settle()
		if one = box(""); len(one.Comments) != 4 || !one.More {
			t.Errorf("%d long ones, more %v", len(one.Comments), one.More)
		}
		repo.EditComment(short, long)
		r.settle()
		if one = box(""); len(one.Comments) != 3 || !one.More {
			t.Errorf("%d after one grew, more %v", len(one.Comments), one.More)
		}
	})
}

// Nobody passes for somebody who may write while GitHub does not say who may.
func TestGitIssueRightsUnknown(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		r, repo := e.newTracks(false)
		r.fake.HideRights(true)
		n := repo.OpenIssue(githubtest.Issue{Title: "By a writer"})
		repo.Comment(n, "ada", "And a comment")
		bot, ghost := repo.OpenIssue(githubtest.Issue{Title: "By a bot", Author: "helper[bot]"}), repo.OpenIssue(githubtest.Issue{Title: "By nobody", Author: "ghost"})
		r.settle()
		if gi := r.row(n); gi.Place != "waiting" {
			t.Fatalf("it is %s", gi.Place)
		}
		if calls := slices.DeleteFunc(r.fake.Calls(), func(c string) bool { return !strings.Contains(c, "/collaborators/") }); len(calls) > 2 {
			t.Errorf("%d calls ask about rights", len(calls))
		}
		r.fake.HideRights(false)
		r.settle()
		if is := r.here(n); is.CommentCount != 1 {
			t.Errorf("%d comments came along", is.CommentCount)
		}
		if a, b := r.row(bot), r.row(ghost); a.Place != "waiting" || b.Place != "waiting" {
			t.Errorf("a bot is %s, nobody is %s", a.Place, b.Place)
		}
		// In a private repository everybody who writes was let in there.
		r, repo = e.newTracks(true)
		n = repo.OpenIssue(githubtest.Issue{Title: "By sam", Author: "sam"})
		r.settle()
		if is := r.here(n); deref(is.ImportedName) != "sam" {
			t.Errorf("reported by %v", is.ImportedName)
		}
		// Whoever works alone hears of it when the public would read along.
		wider := func() bool {
			return must(e.PreviewGitIssues(t.Context(), e.owner, r.link, GitIssueChoice{State: "all"}))(t).WiderReaders
		}
		if wider() {
			t.Error("nobody else reads the project")
		}
		must(e.UpdateProject(t.Context(), e.owner, e.p.ID, ProjectInput{Visibility: ptr("public")}))(t)
		if !wider() {
			t.Error("everybody reads the project")
		}
	})
}

func TestAgentAndIssueOfStranger(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		r, repo := e.newTracks(false)
		agent := e.agent(e.owner, "Robo")
		n := repo.OpenIssue(githubtest.Issue{Title: "A wish", Author: "sam"})
		r.settle()
		is := must(e.AcceptGitIssue(ctx, e.owner, r.row(n).ID, GitAcceptInput{Revision: 1}))(t)
		must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{StatusID: ptr(e.p.status("Todo"))}))(t)
		if list := must(e.Issues(ctx, agent, e.ws.ID, IssueFilter{Ready: true}))(t); list.Total != 0 {
			t.Error("it is ready for an agent")
		}
		if list := must(e.Issues(ctx, e.owner, e.ws.ID, IssueFilter{Ready: true}))(t); list.Total != 1 {
			t.Error("it is not ready for a person")
		}
		e.refused(skip(e.ClaimNext(ctx, agent, e.p.ID, ClaimInput{})), "none_ready")
		e.refused(skip(e.ClaimIssue(ctx, agent, is.ID, ClaimInput{})), "approval_needed")
		// Neither another way to begin nor a copy is one around that.
		copied := must(e.DuplicateIssue(ctx, agent, is.ID, nil))(t)
		if !is.Outside || !copied.Outside || e.issue("Ours", IssueInput{StatusID: ptr(e.p.status("Done"))}).Outside {
			t.Error("it is not known whose words these are")
		}
		e.refused(skip(e.ClaimIssue(ctx, agent, copied.ID, ClaimInput{})), "approval_needed")
		e.refused(skip(e.ClaimNext(ctx, agent, e.p.ID, ClaimInput{})), "none_ready")
		begin, moon := ptr(e.p.status("In Progress")), e.project("Moon", "MOON")
		for _, id := range []string{is.ID, copied.ID} {
			e.refused(skip(e.UpdateIssue(ctx, agent, id, IssueInput{StatusID: begin})), "approval_needed")
			e.refused(skip(e.UpdateIssue(ctx, agent, id, IssueInput{StatusID: begin, AssigneeID: &agent.UserID})), "approval_needed")
			e.refused(skip(e.TransferIssue(ctx, agent, id, TransferInput{ProjectID: moon.ID, StatusID: ptr(moon.status("In Progress"))})), "approval_needed")
		}
		must(e.UpdateIssue(ctx, agent, copied.ID, IssueInput{Priority: ptr("low")}))(t)
		if got := must(e.UpdateIssue(ctx, agent, is.ID, IssueInput{AssigneeID: &agent.UserID}))(t); deref(got.AgentState) != "needs_approval" {
			t.Errorf("it took it and is %v", deref(got.AgentState))
		}
		e.refused(skip(e.UpdateIssue(ctx, agent, is.ID, IssueInput{StatusID: begin})), "approval_needed")
		must(e.ApproveAgent(ctx, e.owner, is.ID))(t)
		must(e.ClaimIssue(ctx, agent, is.ID, ClaimInput{}))(t)
		must(e.UpdateIssue(ctx, e.owner, copied.ID, IssueInput{AssigneeID: &agent.UserID}))(t)
		must(e.UpdateIssue(ctx, agent, copied.ID, IssueInput{StatusID: begin}))(t)
	})
}

// The box has an end, and what does not fit comes when there is room.
func TestGitBoxIsFull(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		r, repo := e.newTracks(false)
		for i := range maxWaiting + 2 {
			repo.OpenIssue(githubtest.Issue{Title: fmt.Sprintf("Wish %d", i), Author: "sam"})
		}
		r.settle()
		box := must(e.GitHubBox(ctx, e.owner, e.p.ID, "", 1, 0))(t)
		if box.Total != maxWaiting || box.More != 2 || len(box.Issues) != 1 {
			t.Errorf("%d wait and %d more", box.Total, box.More)
		}
		if n := e.count(`SELECT COUNT(*) FROM git_issues WHERE place = 'coming' AND (title <> '' OR body <> '')`); n != 0 {
			t.Error("a text without room is kept")
		}
		e.ok(e.DeclineGitIssue(ctx, e.owner, box.Issues[0].ID))
		r.settle()
		if box = must(e.GitHubBox(ctx, e.owner, e.p.ID, "", 1, 0))(t); box.Total != maxWaiting || box.More != 1 || !strings.HasPrefix(box.Issues[0].Title, "Wish 20") {
			t.Errorf("then %d wait and %d more, %+v", box.Total, box.More, box.Issues)
		}
	})
}

// Taking over needs whoever manages the project, and the box whoever may write to it.
func TestGitIssueRights(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		r, repo := e.newTracks(false)
		hidden := e.project("Moon", "MOON")
		first, second := repo.OpenIssue(githubtest.Issue{Title: "A wish", Author: "sam"}), repo.OpenIssue(githubtest.Issue{Title: "Ours"})
		repo.Comment(second, "sam", "Me too")
		r.settle()
		waits, taken := r.row(first), r.here(second)
		none := GitIssueChoice{State: "none"}
		for _, x := range []struct {
			who            Actor
			take, box, see string
		}{
			{e.join("Mia Member", "member"), "forbidden", "", ""},
			{e.join("Vera Viewer", "viewer"), "forbidden", "forbidden", ""},
			{e.join("Leo Limited", "member", hidden.ID), "not_found", "not_found", "not_found"},
			{e.join("Lena Limited", "member", e.p.ID), "forbidden", "", ""},
			{e.key(e.owner, "", []string{ScopeRead}), "forbidden", "session_required", ""},
		} {
			for name, got := range map[string]struct {
				err  error
				want string
			}{
				"preview":        {skip(e.PreviewGitIssues(ctx, x.who, r.link, none)), x.take},
				"take":           {skip(e.TakeGitIssues(ctx, x.who, r.link, none)), x.take},
				"switch off":     {skip(e.UpdateProjectRepo(ctx, x.who, r.link, ProjectRepoChange{FollowsIssues: ptr(false)})), x.take},
				"box":            {skip(e.GitHubBox(ctx, x.who, e.p.ID, "", 0, 0)), x.box},
				"accept a stale": {skip(e.AcceptGitIssue(ctx, x.who, waits.ID, GitAcceptInput{Revision: 99})), firstNonEmpty(x.box, "stale")},
				"text":           {skip(e.IssueGitHubText(ctx, x.who, taken.ID)), x.box},
				"issue":          {skip(e.Issue(ctx, x.who, taken.ID)), x.see},
			} {
				if codeOf(got.err) != got.want {
					t.Errorf("%s, %s: %v, want %q", x.who.Name, name, got.err, got.want)
				}
			}
			if x.see == "" {
				want := 0
				if x.box == "" {
					want = 1
				}
				if g := must(e.Issue(ctx, x.who, taken.ID))(t).GitHub; g == nil || g.Waiting != want {
					t.Errorf("%s sees %+v", x.who.Name, g)
				}
			}
		}
	})
}
