package service

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/github"
	"github.com/emresimseeek/kura/internal/github/githubtest"
)

// reading is a project that follows a repository of the fake GitHub.
type reading struct {
	*env
	fake *githubtest.Fake
	app  *githubtest.App
	repo *githubtest.Repo
	at   int64
	id   string
	link string
}

// follow connects repo anew, as if nothing had ever been read, right after a time. So
// what happened at that time is from before.
func (e *env) follow(fake *githubtest.Fake, app *githubtest.App, repo *githubtest.Repo, since time.Time, past string) *reading {
	e.t.Helper()
	for _, table := range []string{"git_repos", "git_accounts", "releases"} {
		e.sql(`DELETE FROM ` + table)
	}
	e.HTTP, e.clock = fake.Client(), fake.Now
	r := &reading{env: e, fake: fake, app: app, repo: repo, at: since.UnixMilli() + 1}
	_, r.id, r.link = e.connected(app, app.Install(repo), repo)
	fake.Messages()
	e.sql(`UPDATE project_repos SET enabled_at = ?, past = ? WHERE id = ?`, r.at, past, r.link)
	return r
}

// look reads the repository now.
func (r *reading) look() {
	r.t.Helper()
	r.sql(`UPDATE git_repos SET next_read_at = 0`)
	r.ok(r.ReadGitRepos(r.t.Context()))
}

// hear brings a message, as the receiver does after it has checked the signature.
func (r *reading) hear(m githubtest.Message) {
	r.t.Helper()
	said := must(github.ParseMessage(m.Event, m.Body))(r.t)
	if said.Release != nil {
		r.ok(r.takeDraftMessage(r.t.Context(), r.id, *said.Release, said.Action == "deleted"))
	}
	r.ok(r.askGitRepo(r.t.Context(), r.DB.Q(), r.id, false))
}

// state is everything that a person sees of releases and code, without IDs. A draft
// that was deleted is left out, because without messages nobody hears of it.
func (r *reading) state() string {
	r.t.Helper()
	var out []string
	for _, is := range must(r.Releases(r.t.Context(), r.owner, r.p.ID))(r.t) {
		if is.Git != nil && is.Git.Draft && is.Git.Gone {
			continue
		}
		var changes []string
		r.ok(r.DB.Q().Select(r.t.Context(), &changes, `SELECT c.title FROM release_changes rc JOIN git_changes c ON c.id = rc.change_id WHERE rc.release_id = ? ORDER BY c.title`, is.ID))
		out = append(out, fmt.Sprintf("%s %s %s %d %q from %s, changes %q, git %s", is.Name, is.State, deref(is.ReleaseDate), *orZero(is.ReleasedAt), is.Notes, is.NotesFrom, changes, toJSON(is.Git)))
	}
	slices.Sort(out)
	var open []string
	r.ok(r.DB.Q().Select(r.t.Context(), &open, `SELECT title || ' ' || state FROM git_changes WHERE id IN (SELECT change_id FROM unreleased_changes) OR state <> 'merged' ORDER BY title`))
	return strings.Join(append(out, "not released: "+strings.Join(open, ", ")), "\n")
}

func orZero(p *int64) *int64 {
	if p == nil {
		return new(int64)
	}
	return p
}

// life is what happens in a repository after it was connected. after runs behind
// every step.
func life(repo *githubtest.Repo, after func()) {
	steps := []func(){}
	var draft, pull, dropped int64
	steps = append(steps,
		func() { pull = repo.Open(githubtest.Pull{Title: "Faster lists", Branch: "lists"}) },
		func() { repo.Merge(pull, "squash") },
		func() {
			draft = repo.Release(githubtest.Release{Tag: "v1.1.0", Title: "Spring", Notes: "First", Draft: true})
		},
		func() { repo.Edit(draft, "Spring", "Second", false) },
		func() { repo.Publish(draft) },
		func() { repo.Commit("main", "ada", "Straight to the branch") },
		func() { repo.Release(githubtest.Release{Tag: "v1.2.0-rc.1", Prerelease: true}) },
		func() { pull = repo.Open(githubtest.Pull{Title: "Dark mode", Branch: "dark"}) },
		func() { repo.Merge(pull, "merge") },
		func() { repo.Edit(draft, "Spring", "Third", false) },
		func() { repo.Open(githubtest.Pull{Title: "Not yet", Branch: "open"}) },
		func() {
			dropped = repo.Release(githubtest.Release{Tag: "v3.0.0", Notes: "Never", Draft: true})
			repo.Unrelease(dropped)
		},
	)
	for _, step := range steps {
		step()
		after()
	}
}

func newLife() (fake *githubtest.Fake, app *githubtest.App, repo *githubtest.Repo) {
	fake = githubtest.New()
	repo = fake.NewRepo("nova-works/rocket", true)
	repo.Release(githubtest.Release{Tag: "v1.0.0"})
	return fake, fake.NewApp("nova-works"), repo
}

// The same events in every unlucky order, twice, and not at all end in the same state.
func TestGitMessagesInAnyOrder(t *testing.T) {
	t.Parallel()
	for first := range 5 {
		t.Run(fmt.Sprintf("message %d first", first+1), func(t *testing.T) { gitMessagesInAnyOrder(t, first) })
	}
}

// gitMessagesInAnyOrder plays the orders that begin with one of the five messages.
func gitMessagesInAnyOrder(t *testing.T, first int) {
	each(t, func(t *testing.T, e *env) {
		plan := func() {
			must(e.CreateRelease(t.Context(), e.owner, e.p.ID, ReleaseInput{Name: ptr("1.1")}))(t)
		}
		fake, app, repo := newLife()
		r := e.follow(fake, app, repo, fake.Now(), "off")
		plan()
		r.look()
		var all []githubtest.Message
		life(repo, func() {
			for _, m := range fake.Messages() {
				all = append(all, m)
				r.hear(m)
			}
			r.look()
		})
		want := r.state()
		for _, part := range []string{`1.1 released`, `"Third" from github`, `changes ["Faster lists"]`, `v1.2.0-rc.1 released`, "Dark mode merged", "Not yet open", "Straight to the branch merged"} {
			if !strings.Contains(want, part) {
				t.Fatalf("%q is missing in\n%s", part, want)
			}
		}
		same := func(name string) {
			t.Helper()
			if got := r.state(); got != want {
				t.Fatalf("%s:\n%s\nwant\n%s", name, got, want)
			}
		}
		since := time.UnixMilli(r.at)

		r = e.follow(fake, app, repo, since, "off")
		plan()
		r.look()
		same("a server that was off")
		r.look()
		same("looking twice")

		// Only messages about drafts say more than "look".
		var telling []githubtest.Message
		for _, m := range all {
			if said := must(github.ParseMessage(m.Event, m.Body))(t); said.Release != nil && (said.Release.Tag == "v1.1.0" && said.Action != "published" || said.Release.Tag == "v3.0.0") {
				telling = append(telling, m)
			}
		}
		if len(telling) != 5 {
			t.Fatalf("%d messages", len(telling))
		}
		n := 0
		for order := range githubtest.Orders(telling) {
			n++
			if (n-1)/24 != first { // The 24 orders with the same beginning follow each other.
				continue
			}
			r = e.follow(fake, app, repo, since, "off")
			plan()
			for _, m := range order {
				r.hear(m)
				if n%2 == 0 {
					r.hear(m)
				}
			}
			r.look()
			same(fmt.Sprintf("order %d, before the look", n))
			if e.count(`SELECT COUNT(*) FROM git_releases WHERE draft AND gone_at IS NULL`) != 0 {
				t.Fatalf("order %d: a deleted draft came back", n)
			}
			if n%10 != 0 {
				continue
			}
			r = e.follow(fake, app, repo, since, "off")
			plan()
			r.look()
			for _, m := range order {
				r.hear(m)
			}
			same(fmt.Sprintf("order %d, after the look", n))
		}
		if n != 120 {
			t.Errorf("%d orders", n)
		}
	})
}

// breaking breaks one call off.
type breaking struct {
	http.RoundTripper
	calls, at int
}

func (b *breaking) RoundTrip(r *http.Request) (*http.Response, error) {
	if strings.HasSuffix(r.URL.Path, "/files") {
		return b.RoundTripper.RoundTrip(r)
	}
	if b.calls++; b.calls == b.at {
		return nil, errors.New("broken off")
	}
	return b.RoundTripper.RoundTrip(r)
}

// A round can end at any call. The next one goes on, and nothing is lost or twice.
func TestGitRoundBreaksOff(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		fake, app, repo := newLife()
		since := fake.Now()
		life(repo, func() {})
		r := e.follow(fake, app, repo, since, "waiting")
		r.look()
		want := r.state()
		if n := e.count(`SELECT COUNT(*) FROM git_repos WHERE failures = 0 AND read_at IS NOT NULL AND etags <> '{}' AND locked_until IS NULL`); n != 1 {
			t.Fatal("the round did not work")
		}
		for at := 1; ; at++ {
			r = e.follow(fake, app, repo, since, "waiting")
			b := &breaking{RoundTripper: fake.Client().Transport, at: at}
			e.HTTP = &http.Client{Transport: b}
			r.look()
			if b.calls < at {
				if at < 8 {
					t.Fatalf("only %d calls", b.calls)
				}
				return
			}
			if e.count(`SELECT COUNT(*) FROM git_repos WHERE failures = 1 AND failing_since IS NOT NULL AND read_at IS NULL AND etags = '{}'`) != 1 {
				t.Fatalf("call %d: the failed round saved how far it came", at)
			}
			r.look()
			if got := r.state(); got != want {
				t.Fatalf("broken off at call %d:\n%s\nwant\n%s", at, got, want)
			}
		}
	})
}

func TestGitTakesThePast(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx, fake := t.Context(), githubtest.New()
		repo := fake.NewRepo("nova-works/rocket", true)
		app := fake.NewApp("nova-works")
		for i := range 22 {
			repo.Commit("main", "ada", fmt.Sprintf("Change %d", i))
			repo.Release(githubtest.Release{Tag: fmt.Sprintf("v1.%d.0", i), Notes: "Notes"})
		}
		all, _ := e.hook(nowhere, "", "", "release.released")
		r := e.follow(fake, app, repo, fake.Now().Add(time.Second), "waiting")
		mine := must(e.CreateRelease(ctx, e.owner, e.p.ID, ReleaseInput{Name: ptr("1.3"), Notes: ptr("Mine")}))(t)
		r.look()
		list := must(e.Releases(ctx, e.owner, e.p.ID))(t)
		if len(list) != 22 {
			t.Fatalf("%d releases", len(list))
		}
		got := must(e.Release(ctx, e.owner, mine.ID))(t)
		if got.State != "released" || got.Notes != "Mine" || got.NotesFrom != "own" || got.Git == nil || deref(got.Git.OtherNotes) != "Notes" || got.ChangeCount != 1 {
			t.Errorf("the planned one: %+v %+v", got, got.Git)
		}
		if queued := e.queued(all); len(queued) != 0 {
			t.Errorf("the past was told: %+v", queued)
		}
		if n := e.count(`SELECT COUNT(*) FROM events WHERE kind = 'release.taken_over' AND new_value = '22'`); n != 1 {
			t.Errorf("%d lines in the history", n)
		}
		if listed, none := e.count(`SELECT COUNT(*) FROM git_releases WHERE code = 'listed'`), e.count(`SELECT COUNT(*) FROM git_releases WHERE code = 'none'`); listed != pastCode || none != 2 {
			t.Errorf("%d listed, %d not", listed, none)
		}
		if e.count(`SELECT COUNT(*) FROM project_repos WHERE past = 'done' AND past_done = 22 AND past_total = 22`) != 1 {
			t.Error("the progress is wrong")
		}

		// The date belongs to GitHub, the notes to whom one gives them.
		e.refused(skip(e.UpdateRelease(ctx, e.owner, mine.ID, ReleaseInput{ReleaseDate: ptr("2030-01-01")})), "from_github")
		if got = must(e.UpdateRelease(ctx, e.owner, mine.ID, ReleaseInput{NotesFrom: ptr("github")}))(t); got.Notes != "Notes" || got.NotesFrom != "github" || got.Git.OtherNotes != nil {
			t.Errorf("notes of GitHub: %+v", got)
		}

		// Deleted here it stays away, until the past is wanted again.
		e.ok(e.DeleteRelease(ctx, e.owner, mine.ID))
		e.sql(`UPDATE git_repos SET listed_at = NULL`)
		r.look()
		if n := e.count(`SELECT COUNT(*) FROM releases`); n != 21 {
			t.Errorf("%d releases after one was deleted", n)
		}
		e.sql(`UPDATE project_repos SET past = 'waiting'`)
		r.look()
		if n := e.count(`SELECT COUNT(*) FROM releases WHERE name = 'v1.3.0'`); n != 1 {
			t.Error("the deleted one did not come back")
		}
	})
}

// The date of a release is the day where the person lives who connected the repository.
func TestGitReleaseDay(t *testing.T) {
	for _, x := range []struct {
		zone string
		// wait brings the clock, which begins on 10 March at 12:00 UTC, close to midnight.
		wait                      time.Duration
		first, utc, second, later string
	}{
		{"Europe/Istanbul", 9*time.Hour + 30*time.Minute, "2026-03-11", "2026-03-10", "2026-03-12", "2026-03-12"},
		{"America/New_York", 14 * time.Hour, "2026-03-10", "2026-03-11", "2026-03-11", "2026-03-13"},
	} {
		t.Run(x.zone, func(t *testing.T) {
			each(t, func(t *testing.T, e *env) {
				ctx, fake := t.Context(), githubtest.New()
				repo := fake.NewRepo("nova-works/rocket", true)
				fake.Pass(x.wait)
				first := repo.Release(githubtest.Release{Tag: "v1.0.0"})
				r := e.follow(fake, fake.NewApp("nova-works"), repo, fake.Now(), "waiting")
				dates := func(when string, want ...string) {
					t.Helper()
					var got []string
					e.ok(e.DB.Q().Select(ctx, &got, `SELECT release_date FROM releases ORDER BY name`))
					if !slices.Equal(got, want) {
						t.Errorf("%s: got %v, want %v", when, got, want)
					}
				}
				// An agent lives where its owner does.
				e.sql(`UPDATE users SET time_zone = ? WHERE id = ?`, x.zone, e.owner.UserID)
				e.sql(`UPDATE project_repos SET created_by = ?`, e.agent(e.owner, "Builder").UserID)

				// The right day was given here by hand, and connecting leaves it.
				mine := must(e.CreateRelease(ctx, e.owner, e.p.ID, ReleaseInput{Name: ptr("v1.0.0"), State: ptr("released"), ReleaseDate: &x.first}))(t)
				r.look()
				dates("connected", x.first)
				fake.Pass(24 * time.Hour)
				repo.Release(githubtest.Release{Tag: "v1.1.0"})
				r.look()
				dates("followed", x.first, x.second)

				// Somebody who moves takes no old date along.
				e.sql(`UPDATE users SET time_zone = 'UTC' WHERE id = ?`, e.owner.UserID)
				repo.Edit(first, "", "Better", false)
				fake.Pass(24 * time.Hour)
				repo.Release(githubtest.Release{Tag: "v1.2.0"})
				r.look()
				dates("moved", x.first, x.second, x.later)
				e.refused(skip(e.UpdateRelease(ctx, e.owner, mine.ID, ReleaseInput{ReleaseDate: &x.utc})), "from_github")
				must(e.UpdateRelease(ctx, e.owner, mine.ID, ReleaseInput{State: ptr("planned"), ReleaseDate: ptr("2030-01-01")}))(t)
				must(e.UpdateRelease(ctx, e.owner, mine.ID, ReleaseInput{State: ptr("released")}))(t)
				dates("released again", x.first, x.second, x.later)

				// As 1.4 left it.
				e.sql(`UPDATE users SET time_zone = ? WHERE id = ?`, x.zone, e.owner.UserID)
				e.sql(`DELETE FROM releases WHERE id <> ?`, mine.ID)
				e.sql(`UPDATE git_releases SET published_day = NULL`)
				e.sql(`UPDATE releases SET release_date = ?`, x.utc)
				events := e.count(`SELECT COUNT(*) FROM events`)
				e.ok(e.DateReleases(ctx))
				dates("corrected", x.first)
				if e.count(`SELECT COUNT(*) FROM events`) != events {
					t.Error("the correction was told")
				}
				e.sql(`UPDATE users SET time_zone = 'UTC' WHERE id = ?`, e.owner.UserID)
				e.ok(e.DateReleases(ctx))
				dates("only once", x.first)
				if n := e.count(`SELECT COUNT(*) FROM git_releases WHERE published_day IS NULL`); n != 0 {
					t.Errorf("%d without a day", n)
				}
			})
		})
	}
}

func TestGitReleaseGone(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake, app, repo := newLife()
		r := e.follow(fake, app, repo, fake.Now(), "off")
		repo.Commit("main", "ada", "Botched")
		id := repo.Release(githubtest.Release{Tag: "v1.1.0", Notes: "Oops"})
		r.look()
		only := func() Release {
			t.Helper()
			list := must(e.Releases(ctx, e.owner, e.p.ID))(t)
			if len(list) != 1 {
				t.Fatalf("%d releases", len(list))
			}
			return list[0]
		}
		// A person takes it back. An edit there does not ship it again.
		entry := only()
		must(e.UpdateRelease(ctx, e.owner, entry.ID, ReleaseInput{State: ptr("planned")}))(t)
		repo.Edit(id, "", "Better", false)
		r.look()
		if got := only(); got.State != "planned" || got.Notes != "Better" {
			t.Errorf("after an edit: %+v", got)
		}
		must(e.UpdateRelease(ctx, e.owner, entry.ID, ReleaseInput{State: ptr("released")}))(t)
		if got := only(); *got.ReleasedAt != *got.Git.PublishedAt {
			t.Errorf("released again at another time: %+v", got)
		}

		// GitHub says 404 when rights are missing too, so that proves nothing.
		fake.Fail(404)
		r.look()
		if only().Git.Gone {
			t.Error("a 404 passed for a deletion")
		}
		repo.Unrelease(id)
		r.look()
		if got := only(); !got.Git.Gone || got.State != "released" || got.Notes != "Better" {
			t.Errorf("deleted there: %+v", got)
		}

		// Made anew under the same tag it is the same release here.
		again := repo.Release(githubtest.Release{Tag: "v1.1.0", Notes: "Anew"})
		r.look()
		if got := only(); got.ID != entry.ID || got.Git.Gone || got.Notes != "Anew" {
			t.Errorf("made anew: %+v", got)
		}
		// The tag was moved, so it has other code.
		sha := repo.Commit("main", "ada", "Forgotten")
		repo.Tag("v1.1.0", sha)
		r.look()
		if got := only(); got.ChangeCount != 2 || e.count(`SELECT COUNT(*) FROM events WHERE kind = 'release.updated' AND field = 'commit'`) != 1 {
			t.Errorf("after moving the tag: %+v", got)
		}
		// Somebody deletes the tag first and makes it anew, with a round in between. The
		// release is a draft until it is published again.
		repo.Untag("v1.1.0")
		r.look()
		if got := only(); !got.Git.Gone || got.State != "released" {
			t.Errorf("without its tag: %+v", got)
		}
		repo.Tag("v1.1.0", repo.Commit("main", "ada", "Forgotten too"))
		repo.Publish(again)
		r.look()
		if got := only(); got.ChangeCount != 3 {
			t.Errorf("after making the tag anew: %+v", got)
		}

		// The repository goes on under another name.
		repo.Rename("nova-works/shuttle")
		r.look()
		if e.count(`SELECT COUNT(*) FROM git_repos WHERE name = 'nova-works/shuttle' AND state = 'ok' AND failures = 0`) != 1 {
			t.Error("the new name is not known")
		}
		repo.Delete()
		r.look()
		if e.count(`SELECT COUNT(*) FROM git_repos WHERE state = 'no_access' AND next_read_at >= ?`, fake.Now().Add(gitClosed).UnixMilli()) != 1 || only().Git.Gone {
			t.Error("a repository that is not shown took something along")
		}
	})
}

func TestGitTagsAsReleases(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx, fake := t.Context(), githubtest.New()
		repo := fake.NewRepo("nova-works/rocket", true)
		app := fake.NewApp("nova-works")
		r := e.follow(fake, app, repo, fake.Now(), "off")
		e.sql(`UPDATE project_repos SET release_source = 'tags'`)
		repo.Commit("main", "ada", "One")
		for _, tag := range []string{"v1.0.0", "v1", "nightly"} {
			repo.Tag(tag, "main")
		}
		repo.Commit("main", "ada", "Two")
		repo.Tag("v1.1.0-rc.1", "main")
		r.look()
		list := must(e.Releases(ctx, e.owner, e.p.ID))(t)
		if len(list) != 2 || list[0].Name != "v1.0.0" || list[0].State != "released" || list[0].NotesFrom != "own" || !list[1].Git.Prerelease || list[1].ChangeCount != 1 {
			t.Fatalf("releases: %+v", list)
		}
		repo.Untag("v1.0.0")
		r.look()
		if list = must(e.Releases(ctx, e.owner, e.p.ID))(t); len(list) != 2 || !list[0].Git.Gone || list[1].Git.Gone {
			t.Errorf("after deleting a tag: %+v", list)
		}
	})
}

// The date of a tag is that of its commit. One that is set on an older commit is new
// all the same.
func TestGitTagOnOlderCommit(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		fake := githubtest.New()
		repo := fake.NewRepo("nova-works/rocket", true)
		repo.Commit("main", "ada", "Old")
		repo.Tag("v0.1.0", "main")
		fake.Pass(time.Hour)
		r := e.follow(fake, fake.NewApp("nova-works"), repo, fake.Now(), "off")
		e.sql(`UPDATE project_repos SET release_source = 'tags'`)
		list := func() []Release { return must(e.Releases(t.Context(), e.owner, e.p.ID))(t) }
		if r.look(); len(list()) != 0 {
			t.Fatalf("the past came along: %+v", list())
		}
		repo.Tag("v0.2.0", "main")
		if r.look(); len(list()) != 1 || list()[0].Name != "v0.2.0" || list()[0].State != "released" || list()[0].ChangeCount != 0 {
			t.Fatalf("a new tag: %+v", list())
		}
		repo.Untag("v0.2.0")
		if r.look(); !list()[0].Git.Gone {
			t.Errorf("without the tag: %+v", list()[0].Git)
		}
		repo.Commit("main", "ada", "Repaired")
		repo.Tag("v0.2.0", "main")
		if r.look(); len(list()) != 1 || list()[0].Git.Gone || list()[0].ChangeCount != 1 {
			t.Errorf("the tag at another commit: %+v", list())
		}
	})
}

// meddling does something between two calls of a round.
type meddling struct {
	http.RoundTripper
	before func(path string)
}

func (m *meddling) RoundTrip(r *http.Request) (*http.Response, error) {
	m.before(r.URL.Path)
	return m.RoundTripper.RoundTrip(r)
}

// Somebody changes the connection while a round takes over the past.
func TestGitPastChangesMeanwhile(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		for _, x := range []struct{ name, at, change, then, last string }{
			{"asked for once more", "/tags", `UPDATE project_repos SET past = 'waiting'`, "waiting", "done"},
			{"ended", "/releases", `UPDATE project_repos SET past = 'off', follows_releases = FALSE`, "off", "off"},
		} {
			fake, app, repo := newLife()
			r := e.follow(fake, app, repo, fake.Now().Add(time.Second), "waiting")
			var once bool
			e.HTTP = &http.Client{Transport: &meddling{fake.Client().Transport, func(path string) {
				if !once && strings.HasSuffix(path, x.at) {
					once = true
					e.sql(x.change)
				}
			}}}
			for _, want := range []string{x.then, x.last} {
				r.look()
				if got := e.oneText(`SELECT past FROM project_repos`); got != want {
					t.Errorf("%s: the past is %s, want %s", x.name, got, want)
				}
			}
			if !once {
				t.Errorf("%s: nothing was changed", x.name)
			}
		}
	})
}

// What a round could not save, because the project was archived just then, comes with the
// next look after that.
func TestGitArchivedMeanwhile(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		fake, app, repo := newLife()
		r := e.follow(fake, app, repo, fake.Now(), "off")
		archive := func(archived bool) {
			must(e.UpdateProject(t.Context(), e.owner, e.p.ID, ProjectInput{Archived: &archived}))(t)
		}
		var now bool
		e.HTTP = &http.Client{Transport: &meddling{fake.Client().Transport, func(path string) {
			if now && strings.HasSuffix(path, "/releases") {
				now = false
				archive(true)
			}
		}}}
		r.look()
		repo.Release(githubtest.Release{Tag: "v1.1.0"})
		now = true
		r.look()
		came := func() int { return e.count(`SELECT COUNT(*) FROM releases WHERE name = 'v1.1.0'`) }
		if now || came() != 0 {
			t.Fatal("the project was not archived in time")
		}
		archive(false)
		if r.look(); came() != 1 {
			t.Error("what came out meanwhile is missing")
		}
	})
}

// A message can be quicker than the lists. So the look that it causes is made twice.
func TestGitLooksAgainAfterAMessage(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		fake, app, repo := newLife()
		r := e.follow(fake, app, repo, fake.Now(), "off")
		r.look()
		fake.Pass(time.Hour)
		e.ok(e.askGitRepo(t.Context(), e.DB.Q(), r.id, false))
		for _, next := range []time.Duration{gitPause, gitRound} {
			fake.Pass(gitLag / 2)
			e.ok(e.ReadGitRepos(t.Context()))
			if e.count(`SELECT COUNT(*) FROM git_repos WHERE next_read_at = ?`, fake.Now().Add(next).UnixMilli()) != 1 {
				t.Errorf("the next look is not in %s", next)
			}
			fake.Pass(next)
		}
	})
}

// GitHub names the pull request of a commit much too late, and the round that hears of the
// merge breaks off at the branch. The commit does not stay there alone.
func TestGitMergeIsCountedAnew(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		fake, app, repo := newLife()
		r := e.follow(fake, app, repo, fake.Now(), "off")
		var before func()
		e.HTTP = &http.Client{Transport: &meddling{fake.Client().Transport, func(path string) {
			if do := before; do != nil && strings.Contains(path, "/branches/") {
				before = nil
				do()
			}
		}}}
		n := repo.Open(githubtest.Pull{Title: "Lists", Branch: "lists"})
		r.look()
		e.clock = func() time.Time { return fake.Now().Add(2 * time.Minute) }
		before = func() {
			fake.LatePulls(true)
			repo.Merge(n, "squash")
		}
		r.look()
		if got := r.state(); !strings.HasSuffix(got, "not released: Lists open, Lists (#1) merged") {
			t.Fatalf("GitHub was not late:\n%s", got)
		}
		fake.LatePulls(false)
		before = func() { fake.Fail(500) }
		r.look()
		if e.count(`SELECT COUNT(*) FROM git_repos WHERE failures = 1`) != 1 {
			t.Fatal("the round did not break off")
		}
		r.look()
		if got := r.state(); !strings.HasSuffix(got, "not released: Lists merged") {
			t.Errorf("after another round:\n%s", got)
		}
	})
}

// Some seconds after a merge GitHub says that the pull request is merged, and does not name
// it yet for the commits. A look at that moment does not take them for commits without one,
// neither on the branch nor in a release that came out at once.
func TestGitLooksRightAfterAMerge(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		for _, how := range []string{"squash", "rebase", "merge"} {
			fake, app, repo := newLife()
			r := e.follow(fake, app, repo, fake.Now(), "off")
			is := e.issue("Lists by "+how, IssueInput{})
			r.look()
			n := repo.Open(githubtest.Pull{Title: "Lists", Text: "closes " + is.Key, Branch: "lists", Commits: []string{is.Key + " one", is.Key + " two"}})
			fake.LatePulls(true)
			repo.Merge(n, how)
			repo.Release(githubtest.Release{Tag: "v1.1.0"})
			merged := fake.Now()
			e.clock = func() time.Time { return fake.Now().Add(-5 * time.Minute) }
			r.look()
			if got := e.count(`SELECT COUNT(*) FROM git_changes WHERE sha IS NOT NULL AND (title LIKE '%one' OR title LIKE '%two' OR title LIKE '%#1%')`); got != 0 {
				t.Errorf("%s: %d commits are taken for ones without a pull request", how, got)
			}
			if got := e.count(`SELECT COUNT(*) FROM git_repos WHERE failures = 0 AND next_read_at <= ?`, merged.UnixMilli()); got != 1 {
				t.Errorf("%s: the next look is not soon", how)
			}
			fake.LatePulls(false)
			r.look()
			if got := r.state(); !strings.Contains(got, `changes ["Lists"]`) || !strings.HasSuffix(got, "not released: ") {
				t.Errorf("%s: after the next look:\n%s", how, got)
			}
			if got := e.load(is.ID).Code; len(got) != 1 || got[0].Number == nil {
				t.Errorf("%s: the issue has %s", how, toJSON(got))
			}
		}
	})
}

// While a long list is read, a deletion can hide another release. So one that seems to be
// gone from it has the list read again soon, and not a day later.
func TestGitLongListIsReadAgain(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		fake := githubtest.New()
		repo := fake.NewRepo("nova-works/rocket", true)
		var last int64
		for i := range 102 {
			last = repo.Release(githubtest.Release{Tag: fmt.Sprintf("v1.%d.0", i)})
		}
		r := e.follow(fake, fake.NewApp("nova-works"), repo, fake.Now().Add(time.Second), "off")
		listed := func() int { return e.count(`SELECT COUNT(*) FROM git_repos WHERE listed_at IS NOT NULL`) }
		if r.look(); listed() != 1 {
			t.Fatal("the list was not read")
		}
		repo.Unrelease(last)
		e.sql(`UPDATE git_repos SET listed_at = NULL`)
		if r.look(); listed() != 0 || e.count(`SELECT COUNT(*) FROM git_releases WHERE gone_at IS NOT NULL`) != 1 {
			t.Error("the list counts as complete")
		}
		if r.look(); listed() != 1 {
			t.Error("it is read again and again")
		}
	})
}

// A build that publishes here and GitHub that publishes there make one release, with
// the same in it whoever is first.
func TestGitAndBuildPublish(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		done := e.p.status("Done")
		issue := e.issue("Faster lists", IssueInput{StatusID: &done})
		fake, app, repo := newLife()
		since := fake.Now()
		repo.Release(githubtest.Release{Tag: "v1.1.0"})
		in := PublishInput{Name: "1.1.0", Notes: ptr("From the build")}
		result := func(buildFirst bool, planned string) (Release, []PublishedRelease) {
			r := e.follow(fake, app, repo, since, "off")
			var answers []PublishedRelease
			open := e.issue("Not finished", IssueInput{})
			next := must(e.CreateRelease(ctx, e.owner, e.p.ID, ReleaseInput{Name: ptr("Next")}))(t)
			if planned != "" {
				must(e.CreateRelease(ctx, e.owner, e.p.ID, ReleaseInput{Name: &planned}))(t)
			}
			in.IssueKeys, in.MoveOpenTo = []string{issue.Key, open.Key}, next.ID
			publish := func() { answers = append(answers, must(e.PublishRelease(ctx, e.owner, e.p.ID, in))(t)) }
			if buildFirst {
				publish()
			}
			r.look()
			publish()
			list := must(e.Releases(ctx, e.owner, e.p.ID))(t)
			if len(list) != 2 {
				t.Fatalf("build first %v: %d releases", buildFirst, len(list))
			}
			if got := e.load(open.ID).ReleaseIDs; !slices.Equal(got, []string{next.ID}) {
				t.Errorf("build first %v: the open issue is in %v", buildFirst, got)
			}
			return list[slices.IndexFunc(list, func(r Release) bool { return r.ID != next.ID })], answers
		}
		first, answers := result(true, "")
		if !answers[0].Published || answers[1].Published {
			t.Errorf("answers: %+v", answers)
		}
		second, _ := result(false, "")
		third, _ := result(true, "1.1")
		fourth, _ := result(false, "1.1")
		if third.Name != "1.1" || fourth.Name != "1.1" {
			t.Errorf("the planned one is not it: %s, %s", third.Name, fourth.Name)
		}
		for _, got := range []Release{first, second, third, fourth} {
			if got.State != "released" || got.Notes != "From the build" || got.NotesFrom != "own" || got.IssueCount != 1 || *got.ReleasedAt != *got.Git.PublishedAt {
				t.Errorf("release: %+v", got)
			}
		}
	})
}

func TestGitLease(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake, app, repo := newLife()
		r := e.follow(fake, app, repo, fake.Now(), "off")
		taken := must(e.takeGitRepo(ctx))(t)
		fake.Calls()
		e.ok(e.ReadGitRepos(ctx))
		if calls := fake.Calls(); len(calls) != 0 {
			t.Errorf("two rounds at once: %v", calls)
		}
		// The first one stopped without a word. After its time another one begins, and
		// what the first still wants to write does not count.
		fake.Pass(gitLease)
		e.ok(e.ReadGitRepos(ctx))
		if e.count(`SELECT COUNT(*) FROM git_repos WHERE failures = 0 AND locked_until IS NULL AND read_at IS NOT NULL`) != 1 {
			t.Error("nobody went on")
		}
		e.ok(e.finishGitRound(ctx, &gitVisit{repo: taken}, errors.New("too late")))
		if e.count(`SELECT COUNT(*) FROM git_repos WHERE failures = 0`) != 1 {
			t.Error("a round that lost its lease wrote something")
		}
		// Nothing new costs nothing of the limit, apart from the builds.
		fake.Pass(time.Hour)
		fake.Calls()
		r.look()
		for _, call := range fake.Calls() {
			if !strings.HasSuffix(call, " 304") && call != "Builds" && !strings.Contains(call, "access_tokens") {
				t.Errorf("a call for nothing: %s", call)
			}
		}
	})
}

// With release_auto a pre-release takes the finished issues once it becomes final, whenever
// that is seen.
func TestPromotedReleaseTakesFinishedIssues(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{ReleaseAuto: ptr(true)}))(t)
		is := e.issue("Without code", IssueInput{})
		for _, between := range []bool{true, false} {
			fake, app, repo := newLife()
			r := e.follow(fake, app, repo, fake.Now(), "off")
			repo.Release(githubtest.Release{Tag: "v1.1.0"})
			e.sql(`UPDATE issues SET status_id = ?, resolved_at = ? WHERE id = ?`, e.p.status("Done"), fake.Now().Add(time.Second).UnixMilli(), is.ID)
			id := repo.Release(githubtest.Release{Tag: "v1.2.0", Prerelease: true})
			if between {
				if r.look(); len(r.load(is.ID).ReleaseIDs) != 0 {
					t.Error("the pre-release took it")
				}
			}
			repo.Edit(id, "", "", false)
			r.look()
			if got := r.sees(is.ID); !strings.HasSuffix(got, "in v1.2.0") || !strings.Contains(r.state(), is.Key+" Without code") {
				t.Errorf("seen in between %v: %s\n%s", between, got, r.state())
			}
		}
	})
}

// A release that was only made for a draft gives its issues to the planned one that the
// draft means later, unless somebody made it his own.
func TestDraftMeansAPlannedReleaseLater(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		is := e.issue("One", IssueInput{})
		for _, notes := range []string{"", "Mine"} {
			fake, app, repo := newLife()
			r := e.follow(fake, app, repo, fake.Now(), "off")
			hear := func() {
				for _, m := range fake.Messages() {
					r.hear(m)
				}
			}
			draft := repo.Release(githubtest.Release{Tag: "v1.1.0", Draft: true})
			hear()
			entry := must(e.Releases(ctx, e.owner, e.p.ID))(t)[0]
			must(e.SetReleaseIssues(ctx, e.owner, entry.ID, ReleaseIssuesInput{Add: []string{is.Key}}))(t)
			planned := must(e.CreateRelease(ctx, e.owner, e.p.ID, ReleaseInput{Name: ptr("1.2")}))(t)
			if notes != "" {
				must(e.UpdateRelease(ctx, e.owner, entry.ID, ReleaseInput{Notes: &notes}))(t)
			}
			repo.Retag(draft, "v1.2.0")
			hear()
			var names []string
			for _, one := range must(e.Releases(ctx, e.owner, e.p.ID))(t) {
				names = append(names, one.Name)
			}
			want, in := []string{"1.2"}, planned.ID
			if notes != "" {
				want, in = []string{"v1.2.0", "1.2"}, entry.ID
			}
			if got := e.load(is.ID).ReleaseIDs; !slices.Equal(names, want) || !slices.Equal(got, []string{in}) {
				t.Errorf("notes %q: releases %v, the issue is in %v", notes, names, got)
			}
		}
	})
}

// A program changes a draft and does not name its tag, so GitHub forgets it.
func TestDraftKeepsItsTag(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		fake, app, repo := newLife()
		r := e.follow(fake, app, repo, fake.Now(), "off")
		planned := must(e.CreateRelease(t.Context(), e.owner, e.p.ID, ReleaseInput{Name: ptr("1.1")}))(t)
		hear := func() []Release {
			for _, m := range fake.Messages() {
				r.hear(m)
			}
			return must(e.Releases(t.Context(), e.owner, e.p.ID))(t)
		}
		draft := repo.Release(githubtest.Release{Tag: "v1.1.0", Title: "Spring", Draft: true})
		hear()
		repo.Retag(draft, "untagged-0ae4d098638d2ecff81c")
		if got := hear(); len(got) != 1 || got[0].ID != planned.ID || got[0].Git == nil || got[0].Git.Tag != "v1.1.0" {
			t.Errorf("the planned one lost its draft: %+v", got)
		}
		// One that was never seen with a tag goes by its title.
		repo.Release(githubtest.Release{Tag: "untagged-bddc0f9252120e24f8e5", Title: "Summer", Draft: true})
		if got := hear(); len(got) != 2 || got[1].Name != "Summer" || got[1].Git.Tag != "" {
			t.Errorf("a draft without a tag: %+v", got)
		}
	})
}

func TestNextPlannedRelease(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake, app, repo := newLife()
		r := e.follow(fake, app, repo, fake.Now(), "off")
		repo.Release(githubtest.Release{Tag: "v2.0.0-rc.1", Draft: true, Prerelease: true})
		for _, m := range fake.Messages() {
			r.hear(m)
		}
		if got := must(nextPlanned(ctx, e.DB.Q(), e.p.ID))(t); got != "" {
			t.Error("a pre-release collects issues")
		}
		planned := must(e.CreateRelease(ctx, e.owner, e.p.ID, ReleaseInput{Name: ptr("2.0")}))(t)
		if got := must(nextPlanned(ctx, e.DB.Q(), e.p.ID))(t); got != planned.ID {
			t.Errorf("next: %q", got)
		}
		if got := must(nextRelease(ctx, e.DB.Q(), e.p.ID))(t); got != "" {
			t.Error("issues join although the project does not want that")
		}
		if got := must(e.ReleaseForm(ctx, e.owner, planned.ID))(t); !strings.Contains(got.URL, "nova-works/rocket/releases/new?") || !strings.Contains(got.URL, "tag=2.0") {
			t.Errorf("form: %s", got.URL)
		}
	})
}

// A build or agent that names a version means the release of that name or version, or the
// one that GitHub shipped under its tag.
func TestNamedRelease(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake, app, repo := newLife()
		r := e.follow(fake, app, repo, fake.Now(), "off")
		r.look()
		repo.Release(githubtest.Release{Tag: "v1.1.0"})
		r.look()
		shipped := must(e.Releases(ctx, e.owner, e.p.ID))(t)[0]
		must(e.UpdateRelease(ctx, e.owner, shipped.ID, ReleaseInput{Name: ptr("Spring")}))(t)
		ids := map[string]string{}
		for _, name := range []string{"1.3", "2.0", "v2"} {
			ids[name] = must(e.CreateRelease(ctx, e.owner, e.p.ID, ReleaseInput{Name: &name}))(t).ID
		}
		for name, want := range map[string]string{"v1.1.0": shipped.ID, "1.1": shipped.ID, "Spring": shipped.ID, "1.2": "", "v1.3.0": ids["1.3"], "2.0": ids["2.0"], "2.0.0": ""} {
			if got := must(namedRelease(ctx, e.DB.Q(), e.p.ID, name))(t); got != want {
				t.Errorf("%q means %q, want %q", name, got, want)
			}
		}
	})
}
