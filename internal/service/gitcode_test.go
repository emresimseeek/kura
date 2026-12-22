package service

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/emresimseeek/kura/internal/github"
	"github.com/emresimseeek/kura/internal/github/githubtest"
	"github.com/emresimseeek/kura/internal/store"
)

func TestLinkOf(t *testing.T) {
	open := Change{ID: "c", Number: new(int64(7)), State: github.Open, Base: "main", CreatedAt: 110}
	merged := open
	merged.State, merged.MergedAt = github.Merged, new(int64(120))
	commit := Change{ID: "c", SHA: new("a"), State: github.Merged, MergedAt: new(int64(120)), CreatedAt: 120}
	link := func(foundIn string, moves bool, moved string) *codeLink {
		return &codeLink{FoundIn: foundIn, Moves: moves, Moved: optional(moved)}
	}
	for _, x := range []struct {
		name  string
		old   *codeLink
		c     Change
		in    string
		moves bool
		was   string
		// what the link is then
		foundIn, due string
	}{
		{"opened", nil, open, "title", true, "", "title", moveOpened},
		{"named later", nil, open, "title", true, github.Open, "title", moveOpened},
		{"only referred to", nil, open, "text", false, "", "text", ""},
		{"no longer only referred to", link("text", false, ""), open, "title", true, github.Open, "title", moveOpened},
		{"seen again", link("title", true, moveOpened), open, "title", true, "", "title", ""},
		{"merged", link("title", true, moveOpened), merged, "title", true, github.Open, "title", moveMerged},
		{"merged, seen again", link("title", true, moveMerged), merged, "title", true, "", "title", ""},
		{"by hand, then named with refs", link("hand", true, moveOpened), open, "text", false, github.Open, "hand", ""},
		{"by hand before the merge", link("hand", true, moveOpened), merged, "hand", true, github.Open, "hand", moveMerged},
		{"a commit moves nothing", nil, commit, "title", true, "", "title", ""},
	} {
		got := linkOf(x.old, "i", x.c, x.in, x.moves, x.was, "main", 100)
		if got.FoundIn != x.foundIn || deref(got.Due) != x.due {
			t.Errorf("%s: %+v, due %q", x.name, got, deref(got.Due))
		}
	}
}

// change finds a stored change by its title.
func (r *reading) change(title string) string {
	r.t.Helper()
	var id string
	r.ok(r.DB.Q().Get(r.t.Context(), &id, `SELECT id FROM git_changes WHERE title = ?`, title))
	return id
}

func TestLinksByHand(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake, app, repo := newLife()
		r := e.follow(fake, app, repo, fake.Now(), "off").moving()
		is := e.issue("One", IssueInput{})
		other := e.project("Star", "STAR")
		foreign := must(e.CreateIssue(ctx, e.owner, other.ID, IssueInput{Title: ptr("Elsewhere")}))(t)
		n := repo.Open(githubtest.Pull{Title: "Faster lists", Branch: "lists"})
		r.look()
		id := r.change("Faster lists")

		stranger := e.person("Sam Stranger")
		e.refused(skip(e.LinkChange(ctx, stranger, id, is.ID)), "not_found")
		e.refused(skip(e.LinkChange(ctx, e.owner, id, foreign.ID)), "not_connected")
		e.refused(skip(e.LinkChange(ctx, e.owner, store.NewID(), is.ID)), "not_found")
		for range 2 {
			got := must(e.LinkChange(ctx, e.owner, id, is.Key))(t)
			if len(got.Issues) != 1 || got.Issues[0].Key != is.Key || got.Issues[0].FoundIn != "hand" {
				t.Fatalf("linked by hand: %+v", got)
			}
		}
		r.look()
		if d := r.load(is.ID); r.status(is.ID) != "Todo" || len(d.Code) != 1 || len(d.URLs) != 1 || deref(d.Code[0].URLID) != d.URLs[0].ID {
			t.Errorf("what had happened moved it, or the entry is wrong: %+v", d)
		}
		repo.Merge(n, "squash")
		r.look()
		if got := r.status(is.ID); got != "Done" {
			t.Errorf("merged after the link, it is %s", got)
		}

		// Removed, it stays away whatever the code says.
		e.ok(e.UnlinkChange(ctx, e.owner, id, is.ID))
		e.refused(e.UnlinkChange(ctx, e.owner, id, is.ID), "not_found")
		repo.EditPull(n, is.Key+" Faster lists", "Closes "+is.Key, false)
		r.look()
		if d := r.load(is.ID); len(d.Code)+len(d.URLs) != 0 {
			t.Errorf("a removed link came back: %+v", d.Code)
		}
		must(e.LinkChange(ctx, e.owner, id, is.ID))(t)
		if d := r.load(is.ID); len(d.Code) != 1 || len(d.URLs) != 1 {
			t.Error("by hand it does not come back")
		}
	})
}

func TestAddressesFindTheirCode(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake, app, repo := newLife()
		r := e.follow(fake, app, repo, fake.Now(), "off").moving()
		is := e.issue("One", IssueInput{})
		repo.Open(githubtest.Pull{Title: "Faster lists", Branch: "lists"})
		web := github.RepoURL(repo.Name())
		// Kura has not read it yet.
		added := must(e.AddIssueURL(ctx, e.owner, is.ID, IssueURLInput{URL: web + "/pull/1", Title: "My work", Kind: "pull_request"}))(t)
		r.look()
		d := r.load(is.ID)
		if len(d.Code) != 1 || d.Code[0].FoundIn != "address" || len(d.URLs) != 1 || d.URLs[0].ID != added.ID || d.URLs[0].Title != "Faster lists" || r.status(is.ID) != "In Progress" {
			t.Fatalf("an address from before: %+v %+v", d.Code, d.URLs)
		}
		if again := must(e.AddIssueURL(ctx, e.owner, is.ID, IssueURLInput{URL: web + "/pull/1/files", Kind: "pull_request"}))(t); again.ID != added.ID {
			t.Error("the same pull request has two entries")
		}
		// GitHub has the last word.
		must(e.UpdateIssueURL(ctx, e.owner, added.ID, IssueURLChange{State: ptr(github.Merged)}))(t)
		r.look()
		if got := deref(r.load(is.ID).URLs[0].State); got != github.Open {
			t.Errorf("the state is %s", got)
		}

		// A commit that is known already.
		sha := repo.Commit("main", "ada", "Quick repair")
		r.look()
		link := must(e.AddIssueURL(ctx, e.owner, is.ID, IssueURLInput{URL: web + "/commit/" + sha[:10]}))(t)
		if d = r.load(is.ID); len(d.Code) != 2 || link.Kind != "link" || link.Title != "Quick repair" {
			t.Errorf("a commit: %+v %+v", link, d.Code)
		}
		e.ok(e.DeleteIssueURL(ctx, e.owner, added.ID))
		r.look()
		if d = r.load(is.ID); len(d.Code) != 1 || len(d.URLs) != 1 {
			t.Errorf("a removed address left its link: %+v %+v", d.Code, d.URLs)
		}
		// Another repository is none of ours.
		plain := must(e.AddIssueURL(ctx, e.owner, is.ID, IssueURLInput{URL: "https://github.com/nova-works/other/pull/1"}))(t)
		r.look()
		if d = r.load(is.ID); plain.Kind != "link" || len(d.Code) != 1 {
			t.Errorf("another repository: %+v", d.Code)
		}
	})
}

// A clone keeps the name that the repository had, and GitHub leads on from that.
func TestAddressesWithAFormerName(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake, app, repo := newLife()
		r := e.follow(fake, app, repo, fake.Now(), "off").moving()
		known, fresh, foreign := e.issue("Known", IssueInput{}), e.issue("Fresh", IssueInput{}), e.issue("Foreign", IssueInput{})
		add := func(is IssueDetail, number int) {
			t.Helper()
			must(e.AddIssueURL(ctx, e.owner, is.ID, IssueURLInput{URL: fmt.Sprintf("https://github.com/Nova-Works/rocket/pull/%d", number), Kind: "pull_request"}))(t)
		}
		first := repo.Open(githubtest.Pull{Title: "Lists", Branch: "lists"})
		r.look()
		repo.Rename("nova-works/shuttle")
		r.look()
		add(known, 1)
		if d := r.load(known.ID); len(d.Code) != 1 || d.URLs[0].Title != "Lists" {
			t.Errorf("a pull request that was read: %+v %+v", d.Code, d.URLs)
		}
		second := repo.Open(githubtest.Pull{Title: "More", Branch: "more"})
		add(fresh, 2)
		repo.Merge(first, "squash")
		repo.Merge(second, "squash")
		r.look()
		for _, id := range []string{known.ID, fresh.ID} {
			if d := r.load(id); r.status(id) != "Done" || len(d.URLs) != 1 || deref(d.URLs[0].State) != github.Merged {
				t.Errorf("%s is %s: %+v", d.Title, r.status(id), d.URLs)
			}
		}
		// Another repository gets the name, and then it leads there.
		e.ok(e.DB.Tx(ctx, func(q *store.Q) error { return takeRepoName(ctx, q, e.ws.ID, "Nova-Works/rocket") }))
		add(foreign, 1)
		r.look()
		if d := r.load(foreign.ID); len(d.Code) != 0 {
			t.Errorf("the code of another repository: %+v", d.Code)
		}
	})
}

func TestHiddenIssuesAreOnlyCounted(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake, app, repo := newLife()
		r := e.follow(fake, app, repo, fake.Now(), "off")
		secret := e.project("Star", "STAR")
		e.sql(`INSERT INTO project_repos (id, project_id, repo_id, follows_releases, enabled_at, created_at) VALUES (?, ?, ?, FALSE, ?, ?)`, store.NewID(), secret.ID, r.id, r.at, r.at)
		guest := e.join("Mia Member", "member", e.p.ID)
		is := e.issue("One", IssueInput{})
		hidden := must(e.CreateIssue(ctx, e.owner, secret.ID, IssueInput{Title: ptr("Secret")}))(t)
		n := repo.Open(githubtest.Pull{Title: is.Key + " and " + hidden.Key, Branch: "both"})
		repo.Merge(n, "squash")
		r.look()
		for _, x := range []struct {
			a              Actor
			issues, hidden int
		}{{e.owner, 2, 0}, {guest, 1, 1}} {
			got := must(e.ProjectCode(ctx, x.a, e.p.ID))(t)
			if len(got.Changes) != 1 || len(got.Changes[0].Issues) != x.issues || got.Changes[0].Hidden != x.hidden {
				t.Errorf("%s sees %+v", x.a.Name, got.Changes)
			}
		}
		if got := must(e.LinkChange(ctx, guest, got1(must(e.ProjectCode(ctx, guest, e.p.ID))(t)), is.ID))(t); got.Hidden != 1 || strings.Contains(toJSON(got.Issues), "Secret") {
			t.Errorf("a link tells %+v", got)
		}
		e.refused(skip(e.ProjectCode(ctx, guest, secret.ID)), "not_found")
	})
}

// got1 is the ID of the only change.
// Another project goes on reading the repository. What happens there after a project was
// disconnected or moved away, or an issue went to another project, is not for them.
func TestCodeAfterTheConnection(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		stays, apart := e.project("Star", "STAR"), e.project("Apart", "APART")
		away := must(e.CreateWorkspace(ctx, e.owner, WorkspaceInput{Name: ptr("Elsewhere")}))(t)
		for _, end := range []func(r *reading){
			func(r *reading) { e.ok(e.DisconnectProjectRepo(ctx, e.owner, r.link)) },
			func(r *reading) { must(e.MoveProject(ctx, e.owner, e.p.ID, MoveProjectInput{WorkspaceID: away.ID}))(t) },
		} {
			fake, app, repo := newLife()
			r := e.follow(fake, app, repo, fake.Now(), "off")
			e.sql(`INSERT INTO project_repos (id, project_id, repo_id, follows_releases, enabled_at, created_at) VALUES (?, ?, ?, FALSE, ?, ?)`, store.NewID(), stays.ID, r.id, r.at, r.at)
			is, gone := e.issue("Stays", IssueInput{}), e.issue("Goes", IssueInput{})
			merged := repo.Open(githubtest.Pull{Title: is.Key + " Merged", Branch: "merged"})
			repo.Merge(merged, "squash")
			open := repo.Open(githubtest.Pull{Title: is.Key + " Open", Branch: "open", Text: "Closes " + gone.Key})
			repo.Release(githubtest.Release{Tag: "v1.1.0"})
			repo.Build("open", "SUCCESS")
			r.look()
			var release string
			e.ok(e.DB.Q().Get(ctx, &release, `SELECT id FROM releases WHERE project_id = ? AND name = 'v1.1.0'`, e.p.ID))
			listed := func() string {
				t.Helper()
				return strings.Join(titles(must(e.ReleaseCode(ctx, e.owner, release))(t).Changes), ", ")
			}
			if d := r.load(is.ID); deref(d.BuildState) != "passed" || len(d.Code) != 2 || listed() != is.Key+" Merged" {
				t.Fatalf("while it is connected: build %s, %+v, %s", deref(d.BuildState), d.Code, listed())
			}

			must(e.TransferIssue(ctx, e.owner, gone.ID, TransferInput{ProjectID: apart.ID}))(t)
			end(r)
			before := r.load(is.ID).URLs
			if d := r.load(is.ID); d.BuildState != nil || len(d.Code) != 2 || d.Code[0].BuildState != nil || d.Code[1].BuildState != nil || listed() != is.Key+" Merged" {
				t.Errorf("what was read stays, without builds: %+v, %s", d.Code, listed())
			}
			repo.EditPull(open, is.Key+" Secret", "Closes "+gone.Key, false)
			repo.EditPull(merged, is.Key+" Secret too", "", false)
			repo.Build("open", "FAILURE")
			r.look()
			if n := e.count(`SELECT COUNT(*) FROM git_changes WHERE title LIKE '%Secret%'`); n != 2 {
				t.Fatalf("the project that stays has read %d changes", n)
			}
			d := r.load(is.ID)
			if d.BuildState != nil || len(d.Code) != 0 || toJSON(d.URLs) != toJSON(before) {
				t.Errorf("after the end: build %s, %+v, %+v", deref(d.BuildState), d.Code, d.URLs)
			}
			if got := listed(); got != "#1" {
				t.Errorf("the release lists %s", got)
			}
			if d = r.load(gone.ID); d.BuildState != nil || len(d.Code) != 0 || len(d.URLs) != 1 || d.URLs[0].Title != is.Key+" Open" {
				t.Errorf("the issue that went away: build %s, %+v, %+v", deref(d.BuildState), d.Code, d.URLs)
			}
		}
	})
}

func got1(c Code) string { return c.Changes[0].ID }

func titles(changes []CodeChange) (out []string) {
	for _, c := range changes {
		out = append(out, c.Title)
	}
	slices.Sort(out)
	return out
}

func TestCodeOfReleases(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		if got := must(e.ProjectCode(ctx, e.owner, e.p.ID))(t); got.State != "none" || got.Changes == nil || got.Related == nil || got.NoCode == nil || got.ComesWith == nil {
			t.Errorf("without a repository: %+v", got)
		}
		fake, app, repo := newLife()
		r := e.follow(fake, app, repo, fake.Now(), "off")
		if got := must(e.ProjectCode(ctx, e.owner, e.p.ID))(t); got.State != "waiting" || got.ReleaseID != nil {
			t.Errorf("before the first look: %+v", got)
		}
		next, after := must(e.CreateRelease(ctx, e.owner, e.p.ID, ReleaseInput{Name: ptr("1.1")}))(t), must(e.CreateRelease(ctx, e.owner, e.p.ID, ReleaseInput{Name: ptr("1.2")}))(t)
		done := e.p.status("Done")
		coded := e.issue("Coded", IssueInput{StatusID: &done, ReleaseIDs: &[]string{next.ID}})
		bare := e.issue("Bare", IssueInput{StatusID: &done, ReleaseIDs: &[]string{next.ID}})
		early := e.issue("Early", IssueInput{ReleaseIDs: &[]string{after.ID}})
		open := e.issue("Open", IssueInput{ReleaseIDs: &[]string{next.ID}})
		for _, title := range []string{coded.Key + " Lists", early.Key + " Dark mode"} {
			repo.Merge(repo.Open(githubtest.Pull{Title: title, Branch: strings.ToLower(title[len(title)-4:])}), "squash")
		}
		repo.Open(githubtest.Pull{Title: open.Key + " Not yet", Branch: "open"})
		repo.Commit("main", "helper[bot]", "Update things")
		r.look()

		check := func(got Code) {
			t.Helper()
			if got.State != "listed" || deref(got.Since) != "v1.0.0" || got.CompareURL == nil || !slices.Equal(titles(got.Changes), []string{coded.Key + " Lists", early.Key + " Dark mode", "Update things"}) {
				t.Errorf("the list: %+v", got)
			}
			if !slices.Equal(titles(got.Related), []string{open.Key + " Not yet"}) || !slices.Equal(got.NoCode, []string{bare.ID}) || len(got.ComesWith) != 0 {
				t.Errorf("related %v, without code %v, with %v", titles(got.Related), got.NoCode, got.ComesWith)
			}
			for _, c := range got.Changes {
				if c.Bot != (c.Title == "Update things") {
					t.Errorf("%s: bot %v", c.Title, c.Bot)
				}
				for _, is := range c.Issues {
					if (is.Later != nil) != (is.ID == early.ID) || is.Later != nil && is.Later.Name != "1.2" {
						t.Errorf("%s waits for %+v", is.Title, is.Later)
					}
				}
			}
		}
		got := must(e.ProjectCode(ctx, e.owner, e.p.ID))(t)
		if check(got); deref(got.ReleaseID) != next.ID || deref(got.Until) != "main" {
			t.Errorf("the next release: %+v", got)
		}
		check(must(e.ReleaseCode(ctx, e.owner, next.ID))(t))
		waits := func(state string) {
			t.Helper()
			got := must(e.ReleaseCode(ctx, e.owner, after.ID))(t)
			if got.State != state || len(got.Changes) != 0 || len(got.ComesWith) != 1 || got.ComesWith[0].IssueID != early.ID || got.ComesWith[0].Release.Name != "1.1" {
				t.Errorf("the one after it: %+v", got)
			}
		}
		waits("later")

		// Out, the list stays, whatever comes later.
		repo.Release(githubtest.Release{Tag: "v1.1.0"})
		r.look()
		repo.Commit("main", "ada", "Afterwards")
		check(must(e.ReleaseCode(ctx, e.owner, next.ID))(t))
		waits("listed")
		if got := must(e.ReleaseCode(ctx, e.owner, next.ID))(t); deref(got.Until) != "v1.1.0" {
			t.Errorf("until %v", got.Until)
		}
	})
}

// A finished issue that joined the next release by itself goes with its code instead. A
// pre-release takes none.
func TestIssuesFollowTheirCode(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{ReleaseAuto: ptr(true)}))(t)
		fake, app, repo := newLife()
		r := e.follow(fake, app, repo, fake.Now(), "off").moving()
		big := must(e.CreateRelease(ctx, e.owner, e.p.ID, ReleaseInput{Name: ptr("2.0")}))(t)
		is, chosen := e.issue("One", IssueInput{}), e.issue("Two", IssueInput{ReleaseIDs: &[]string{big.ID}})
		for i, key := range []string{is.Key, chosen.Key} {
			repo.Merge(repo.Open(githubtest.Pull{Title: key + " Work", Branch: []string{"a", "b"}[i]}), "squash")
		}
		r.look()
		repo.Release(githubtest.Release{Tag: "v1.1.0-rc.1", Prerelease: true})
		r.look()
		for _, id := range []string{is.ID, chosen.ID} {
			if d := r.load(id); !slices.Equal(d.ReleaseIDs, []string{big.ID}) {
				t.Errorf("%s is in %v before the release", d.Title, d.ReleaseIDs)
			}
		}
		repo.Release(githubtest.Release{Tag: "v1.1.0"})
		r.look()
		list := must(e.Releases(ctx, e.owner, e.p.ID))(t)
		out := list[slices.IndexFunc(list, func(r Release) bool { return r.Name == "v1.1.0" })]
		if d := r.load(is.ID); !slices.Equal(d.ReleaseIDs, []string{out.ID}) || deref(d.Code[0].ReleaseID) != out.ID {
			t.Errorf("One is in %v, not in %s", d.ReleaseIDs, out.ID)
		}
		if d := r.load(chosen.ID); !slices.Equal(d.ReleaseIDs, []string{big.ID}) {
			t.Errorf("where a person put it, it does not stay: %v", d.ReleaseIDs)
		}
		if out.IssueCount != 1 || out.ChangeCount != 2 {
			t.Errorf("%d issues and %d changes", out.IssueCount, out.ChangeCount)
		}
	})
}

// A version that repairs an older one comes out while other work waits on the branch. It
// takes what was finished since the last one, but not what has its code there.
func TestRepairOfAnOlderVersion(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{ReleaseAuto: ptr(true)}))(t)
		fake, app, repo := newLife()
		r := e.follow(fake, app, repo, fake.Now(), "off").moving()
		repo.Release(githubtest.Release{Tag: "v1.1.0"})
		r.look()
		coded, plain := e.issue("With code", IssueInput{}), e.issue("Without", IssueInput{})
		repo.Merge(repo.Open(githubtest.Pull{Title: coded.Key + " Work", Branch: "work"}), "squash")
		r.look()
		must(e.UpdateIssue(ctx, e.owner, plain.ID, IssueInput{StatusID: ptr(e.p.status("Done"))}))(t)
		// They were finished on the clock of this test, and what comes out next is later.
		e.sql(`UPDATE issues SET resolved_at = ? WHERE resolved_at IS NOT NULL`, fake.Now().UnixMilli())
		in := func(id string) (names []string) {
			for _, one := range must(e.Releases(ctx, e.owner, e.p.ID))(t) {
				if slices.Contains(r.load(id).ReleaseIDs, one.ID) {
					names = append(names, one.Name)
				}
			}
			return names
		}
		repo.Release(githubtest.Release{Tag: "v1.0.1", Target: "v1.0.0"})
		r.look()
		if got := in(plain.ID); !slices.Equal(got, []string{"v1.0.1"}) {
			t.Errorf("without code it is in %v", got)
		}
		if got := in(coded.ID); got != nil {
			t.Errorf("its code is not in v1.0.1, but it is in %v", got)
		}
		repo.Release(githubtest.Release{Tag: "v1.2.0"})
		r.look()
		if got := in(coded.ID); !slices.Equal(got, []string{"v1.2.0"}) {
			t.Errorf("where its code came out, it is in %v", got)
		}
	})
}

// Two projects can follow one repository by different sources. What is not yet released
// is another thing for each.
func TestUnreleasedByReleasesAndTags(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake, app, repo := newLife()
		r := e.follow(fake, app, repo, fake.Now(), "off")
		other := e.project("Star", "STAR")
		e.sql(`INSERT INTO project_repos (id, project_id, repo_id, release_source, enabled_at, created_at) VALUES (?, ?, ?, 'tags', ?, ?)`, store.NewID(), other.ID, r.id, r.at, r.at)
		repo.Commit("main", "ada", "In the tag")
		repo.Tag("v1.1.0", "main")
		repo.Commit("main", "ada", "After the tag")
		check := func(projectID, since string, want ...string) {
			t.Helper()
			if got := must(e.ProjectCode(ctx, e.owner, projectID))(t); got.State != "listed" || deref(got.Since) != since || !slices.Equal(titles(got.Changes), want) {
				t.Errorf("since %s: %s, %v", deref(got.Since), got.State, titles(got.Changes))
			}
		}
		r.look()
		check(e.p.ID, "v1.0.0", "After the tag", "In the tag")
		check(other.ID, "v1.1.0", "After the tag")
		repo.Tag("v1.2.0", "main")
		r.look()
		check(e.p.ID, "v1.0.0", "After the tag", "In the tag")
		check(other.ID, "v1.2.0")
	})
}

func TestCodeWithoutCommonGround(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake, app, repo := newLife()
		r := e.follow(fake, app, repo, fake.Now(), "off")
		repo.Commit("main", "ada", "Taken back")
		r.look()
		if got := must(e.ProjectCode(ctx, e.owner, e.p.ID))(t); len(got.Changes) != 1 {
			t.Fatalf("on the branch: %+v", got)
		}
		// A force push goes back.
		repo.Branch("main", "v1.0.0")
		r.look()
		if got := must(e.ProjectCode(ctx, e.owner, e.p.ID))(t); got.State != "listed" || len(got.Changes) != 0 {
			t.Errorf("after a force push: %+v", got)
		}
		repo.Orphan("anew")
		repo.Release(githubtest.Release{Tag: "v2.0.0", Target: "anew"})
		r.look()
		list := must(e.Releases(ctx, e.owner, e.p.ID))(t)
		if got := must(e.ReleaseCode(ctx, e.owner, list[0].ID))(t); got.State != "unrelated" || len(got.Changes) != 0 || got.CompareURL == nil {
			t.Errorf("a release without common ground: %+v", got)
		}
		if got := must(e.ProjectCode(ctx, e.owner, e.p.ID))(t); got.State != "unrelated" || deref(got.Since) != "v2.0.0" {
			t.Errorf("since then: %+v", got)
		}
	})
}
