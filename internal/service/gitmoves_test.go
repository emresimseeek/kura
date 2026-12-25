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

func TestDueSteps(t *testing.T) {
	opened, merged := []string{moveOpened}, []string{moveMerged}
	at := func(n int64) *int64 { return &n }
	for _, x := range []struct {
		name string
		m    dueMove
		want []string
		over bool
	}{
		{"opened", dueMove{Due: moveOpened, State: github.Open, OpenedAt: 110}, opened, true},
		{"closed since then", dueMove{Due: moveOpened, State: github.Closed, OpenedAt: 110}, nil, true},
		{"merged, seen before", dueMove{Due: moveMerged, State: github.Merged, Moved: new(moveOpened), OpenedAt: 110, MergedAt: at(120)}, merged, true},
		{"merged, never seen open", dueMove{Due: moveMerged, State: github.Merged, OpenedAt: 110, MergedAt: at(120)}, []string{moveOpened, moveMerged}, true},
		{"opened before connecting", dueMove{Due: moveMerged, State: github.Merged, OpenedAt: 90, MergedAt: at(120)}, merged, true},
		{"another one is open", dueMove{Due: moveMerged, State: github.Merged, OpenedAt: 110, MergedAt: at(120), Waits: true}, opened, false},
		{"still open", dueMove{Due: moveMerged, State: github.Merged, Moved: new(moveOpened), OpenedAt: 110, MergedAt: at(120), Waits: true}, nil, false},
		{"merged while the project was archived", dueMove{Due: moveMerged, State: github.Merged, OpenedAt: 80, MergedAt: at(90)}, nil, true},
	} {
		if got, over := x.m.steps(100); !slices.Equal(got, x.want) || over != x.over {
			t.Errorf("%s: got %v %v", x.name, got, over)
		}
	}
}

func TestRefusedMove(t *testing.T) {
	rules := &Error{Status: 409, Code: "transition", Message: "The project's rules do not allow this status change"}
	if got := refusedMove(moveMerged, "Review", "Done", rules); got != `Merged, but the rules of the project do not allow "Done" from "Review"` {
		t.Error(got)
	}
	if got := refusedMove(moveOpened, "Todo", "Doing", &Error{Status: 422, Message: "A description is missing"}); got != `Opened, but the issue could not go to "Doing". A description is missing` {
		t.Error(got)
	}
}

// It is asked for whenever somebody adds an address, so it must not read the whole history.
func TestRestoredHasAnIndex(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		if e.DB.Dialect != store.SQLite {
			t.Skip("PostgreSQL chooses by the size of the table")
		}
		var plan []struct {
			ID      int    `db:"id"`
			Parent  int    `db:"parent"`
			NotUsed int    `db:"notused"`
			Detail  string `db:"detail"`
		}
		e.ok(e.DB.Q().Select(t.Context(), &plan, "EXPLAIN QUERY PLAN "+restoredSQL, e.p.ID))
		if got := fmt.Sprint(plan); !strings.Contains(got, "events_restored") {
			t.Errorf("the plan: %s", got)
		}
	})
}

// moving lets pull requests move the issues of the project.
func (r *reading) moving() *reading {
	r.sql(`UPDATE project_repos SET opened_status_id = ?, merged_status_id = ? WHERE id = ?`, r.p.status("In Progress"), r.p.status("Done"), r.link)
	return r
}

// sees is what a person sees of code on issues, without IDs.
func (r *reading) sees(ids ...string) string {
	r.t.Helper()
	names := map[string]string{}
	for _, rel := range must(r.Releases(r.t.Context(), r.owner, r.p.ID))(r.t) {
		names[rel.ID] = rel.Name
	}
	var out []string
	for _, id := range ids {
		is := r.load(id)
		out = append(out, is.Title+" is "+r.status(id))
		for _, c := range is.Code {
			out = append(out, fmt.Sprintf("  %s %s, by %s, moves %v, refused %q", c.Title, c.State, c.FoundIn, c.Moves, deref(c.Refused)))
		}
		for _, u := range is.URLs {
			out = append(out, fmt.Sprintf("  %s %s %q %s", u.Kind, u.URL, u.Title, deref(u.State)))
		}
		for _, rel := range is.ReleaseIDs {
			out = append(out, "  in "+names[rel])
		}
	}
	return strings.Join(out, "\n")
}

// status is the name of the status of an issue.
func (r *reading) status(id string) string {
	r.t.Helper()
	is := r.load(id)
	return r.p.Statuses[slices.IndexFunc(r.p.Statuses, func(s Status) bool { return s.ID == is.StatusID })].Name
}

// work is what happens to the code of four issues. A server can miss every step.
func work(repo *githubtest.Repo, keys []string) []func() {
	var first, second, outside, only int64
	return []func(){
		func() { first = repo.Open(githubtest.Pull{Title: keys[0] + " Faster lists", Branch: "lists"}) },
		func() {
			second = repo.Open(githubtest.Pull{Title: "The other half", Branch: "ada/" + strings.ToLower(keys[0]) + "-rest"})
		},
		func() { repo.Merge(first, "squash") },
		func() {
			outside = repo.Open(githubtest.Pull{Title: keys[1] + " From outside", Branch: "patch", Fork: true, Association: "NONE"})
		},
		func() { repo.Merge(second, "merge") },
		func() {
			only = repo.Open(githubtest.Pull{Title: "Groundwork", Branch: "ground", Text: "Refs " + keys[2]})
		},
		func() { repo.Merge(only, "rebase") },
		func() { repo.Merge(outside, "squash") },
		func() { repo.Commit("main", "ada", keys[3]+" Straight to the branch") },
		func() { repo.Release(githubtest.Release{Tag: "v1.1.0"}) },
	}
}

// However often and whenever Kura looks, and whatever messages come, the issues end in
// the same place.
func TestCodeMovesIssuesWheneverItIsSeen(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		var ids, keys []string
		for _, title := range []string{"One", "Two", "Three", "Four"} {
			is := e.issue(title, IssueInput{})
			ids, keys = append(ids, is.ID), append(keys, is.Key)
		}
		// play begins anew, and runs after behind every step.
		play := func(after func(r *reading, step int)) string {
			t.Helper()
			e.sql(`DELETE FROM issue_urls`)
			e.sql(`UPDATE issues SET status_id = ?, resolved_at = NULL, start_date = NULL`, e.p.status("Todo"))
			fake, app, repo := newLife()
			r := e.follow(fake, app, repo, fake.Now(), "off").moving()
			for i, step := range work(repo, keys) {
				step()
				after(r, i)
			}
			r.look()
			return r.state() + "\n" + r.sees(ids...)
		}
		want := play(func(r *reading, _ int) { r.look() })
		for _, part := range []string{"One is Done", "Two is Done", "Three is Todo", "Four is Todo", "The other half merged, by branch, moves true", "Groundwork merged, by text, moves false",
			"Straight to the branch merged, by title, moves true", "  in v1.1.0"} {
			if !strings.Contains(want, part) {
				t.Fatalf("%q is missing in\n%s", part, want)
			}
		}
		if n := strings.Count(want, "  in v1.1.0"); n != 2 {
			t.Errorf("%d issues joined the release\n%s", n, want)
		}
		same := func(name, got string) {
			t.Helper()
			if got != want {
				t.Fatalf("%s:\n%s\nwant\n%s", name, got, want)
			}
		}
		same("a server that was off", play(func(*reading, int) {}))
		for only := range 9 {
			same(fmt.Sprintf("one look after step %d", only), play(func(r *reading, step int) {
				if step == only {
					r.look()
				}
			}))
		}
		same("every message, late, backwards and twice", play(func(r *reading, step int) {
			if step%3 == 2 {
				messages := r.fake.Messages()
				slices.Reverse(messages)
				for _, m := range messages {
					r.hear(m)
					r.hear(m)
				}
				r.look()
				r.look()
			}
		}))
	})
}

func TestCodeMovesOnlyForward(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake, app, repo := newLife()
		past, further, closed, held := e.issue("Past", IssueInput{}), e.issue("Further", IssueInput{}), e.issue("Closed", IssueInput{}), e.issue("Held", IssueInput{})
		before := repo.Open(githubtest.Pull{Title: past.Key + " Begun before", Branch: "before"})
		r := e.follow(fake, app, repo, fake.Now(), "off").moving()
		must(e.UpdateIssue(ctx, e.owner, further.ID, IssueInput{StatusID: ptr(e.p.status("In Review"))}))(t)
		r.look()
		if got := r.status(past.ID); got != "Todo" {
			t.Errorf("a pull request from before moved its issue to %s", got)
		}

		repo.Open(githubtest.Pull{Title: further.Key + " More", Branch: "more"})
		dropped := repo.Open(githubtest.Pull{Title: closed.Key + " A try", Branch: "try"})
		r.look()
		repo.Close(dropped)
		repo.Merge(before, "squash")
		r.look()
		for id, want := range map[string]string{further.ID: "In Review", closed.ID: "In Progress", past.ID: "Done"} {
			if got := r.status(id); got != want {
				t.Errorf("%s is %s, want %s", r.load(id).Title, got, want)
			}
		}
		if is := r.load(closed.ID); is.BuildState != nil || is.Code[0].State != github.Closed || deref(is.URLs[0].State) != github.Closed {
			t.Errorf("a closed pull request: %+v %+v", is.Code, is.URLs)
		}

		// The rules hold, and there is no second try.
		must(e.SetTransitions(ctx, e.owner, e.p.ID, []TransitionInput{{ToStatusID: e.p.status("In Progress")}, {ToStatusID: e.p.status("Done"), MinRole: "admin"}}))(t)
		n := repo.Open(githubtest.Pull{Title: held.Key + " Ready", Branch: "ready"})
		repo.Merge(n, "squash")
		r.look()
		must(e.SetTransitions(ctx, e.owner, e.p.ID, []TransitionInput{}))(t)
		r.look()
		is := r.load(held.ID)
		if got := r.status(held.ID); got != "In Progress" || deref(is.Code[0].Refused) != `Merged, but the rules of the project do not allow "Done" from "In Progress"` {
			t.Errorf("held is %s, %+v", got, is.Code)
		}
		if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND field = 'pull_opened' AND via = 'system' AND actor_id IS NULL`, held.ID); n != 1 {
			t.Errorf("%d lines in the history name the pull request", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND field = 'pull_merged'`, held.ID); n != 0 {
			t.Error("a refused move is in the history")
		}

		// Nothing touches an issue in the archive.
		must(e.UpdateIssue(ctx, e.owner, held.ID, IssueInput{Archived: ptr(true)}))(t)
		n = repo.Open(githubtest.Pull{Title: held.Key + " Again", Branch: "again"})
		repo.Merge(n, "squash")
		r.look()
		if got := r.status(held.ID); got != "In Progress" {
			t.Errorf("an archived issue went to %s", got)
		}
	})
}

// Opening a pull request is the work of an agent, and merging one is not.
func TestOpenedPullOfAgent(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		mia, bot := e.join("Mia Member", "member"), e.agent(e.owner, "Bot")
		review := must(e.UpdateStatus(ctx, e.owner, e.p.status("In Review"), StatusInput{WaitsForPerson: ptr(true)}))(t).ID
		e.planFirst(e.p.kind("Task"), true)
		fake, app, repo := newLife()
		r := e.follow(fake, app, repo, fake.Now(), "off").moving()
		e.sql(`UPDATE project_repos SET opened_status_id = ?`, review)
		claimed, free, stopped := e.issue("Claimed", IssueInput{}), e.issue("Free", IssueInput{}), e.issue("Stopped", IssueInput{TypeID: ptr(e.p.kind("Bug"))})
		planned, person := e.issue("Planned", IssueInput{}), e.issue("Of a person", IssueInput{AssigneeID: &mia.UserID})
		for _, is := range []IssueDetail{claimed, planned, stopped} {
			must(e.ClaimIssue(ctx, bot, is.ID, ClaimInput{}))(t)
		}
		e.stop(stopped.Issue, e.owner)
		must(e.ApprovePlan(ctx, e.owner, e.plan(bot, planned.ID).ID, ""))(t)

		pulls := map[string]int64{}
		for _, is := range []IssueDetail{claimed, free, stopped, planned, person} {
			pulls[is.ID] = repo.Open(githubtest.Pull{Title: is.Key + " Work", Branch: "work-" + strings.ToLower(is.Key)})
		}
		r.look()
		for _, tt := range []struct {
			is            IssueDetail
			want, refused string
		}{
			{claimed, "In Progress", `Opened, but the issue could not go to "In Review". The issue cannot go to "In Review" before a person has approved a plan for it. Hand one in`},
			{free, "Todo", `Opened, but the issue could not go to "In Review". The issue cannot go to "In Review" before a person has approved a plan for it. Hand one in`},
			{stopped, "In Progress", `Opened, but the issue could not go to "In Review". The work on ` + stopped.Key + " was stopped. Only a person can let it go on, in the web app"},
			{planned, "In Review", ""},
			{person, "In Review", ""},
		} {
			if got, code := r.status(tt.is.ID), r.load(tt.is.ID).Code; got != tt.want || len(code) != 1 || deref(code[0].Refused) != tt.refused {
				t.Errorf("%s is %s, want %s: %+v", tt.is.Title, got, tt.want, code)
			}
		}
		if got := e.state(stopped.ID); got != agentStopped {
			t.Errorf("an opened pull request left the agent %s", got)
		}
		for _, is := range []IssueDetail{claimed, stopped} {
			repo.Merge(pulls[is.ID], "squash")
		}
		r.look()
		for _, is := range []IssueDetail{claimed, stopped} {
			if got := r.status(is.ID); got != "Done" {
				t.Errorf("merged, %s is %s", is.Title, got)
			}
		}
	})
}

// Merging a pull request from outside accepts what it says then, and not what its author
// writes into it later.
func TestMergeVouchesOnce(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake, app, repo := newLife()
		r := e.follow(fake, app, repo, fake.Now(), "off").moving()
		named, referred, victim, added := e.issue("Named", IssueInput{}), e.issue("Referred to", IssueInput{}), e.issue("Victim", IssueInput{}), e.issue("Added", IssueInput{})
		star := e.project("Star", "STAR")
		there := must(e.CreateIssue(ctx, e.owner, star.ID, IssueInput{Title: ptr("There")}))(t)
		outside := repo.Open(githubtest.Pull{Title: "Fix a typo", Branch: "typo", Text: "Closes " + named.Key + ", refs " + referred.Key, Fork: true, Association: "NONE"})
		inside := repo.Open(githubtest.Pull{Title: "Our work", Branch: "work"})
		repo.Merge(outside, "squash")
		repo.Merge(inside, "squash")
		r.look()
		want := r.sees(named.ID, referred.ID, victim.ID)
		for _, part := range []string{"Named is Done", "Referred to is Todo\n  Fix a typo merged, by text, moves false", "Victim is Todo"} {
			if !strings.Contains(want, part) {
				t.Fatalf("%q is missing in\n%s", part, want)
			}
		}
		repo.EditPull(outside, "Fix a typo", "Closes "+referred.Key+", closes "+victim.Key+", closes "+there.Key, false)
		r.look()
		if got := r.sees(named.ID, referred.ID, victim.ID); got != want {
			t.Errorf("after the edit:\n%s\nwant\n%s", got, want)
		}

		// A member of the project can still say that it belongs to an issue.
		must(e.AddIssueURL(ctx, e.owner, added.ID, IssueURLInput{URL: github.RepoURL(repo.Name()) + "/pull/" + fmt.Sprint(outside)}))(t)
		r.look()
		if got := r.status(added.ID); got != "Done" {
			t.Errorf("with the address added by a member it is %s", got)
		}
		// Whoever may write to the repository can add a key later.
		repo.EditPull(inside, "Our work", "Closes "+victim.Key, false)
		r.look()
		if got := r.status(victim.ID); got != "Done" {
			t.Errorf("named by a member after the merge it is %s", got)
		}

		// A project that is connected later finds its issues, and nothing moves. For the
		// others that look changes nothing.
		want = r.sees(named.ID, referred.ID)
		e.sql(`INSERT INTO project_repos (id, project_id, repo_id, follows_releases, enabled_at, merged_status_id, created_at) VALUES (?, ?, ?, FALSE, ?, ?, ?)`,
			store.NewID(), star.ID, r.id, fake.Now().UnixMilli(), star.status("Done"), fake.Now().UnixMilli())
		repo.EditPull(outside, "Fix a typo", "Closes "+referred.Key+", closes "+there.Key, false)
		r.look()
		if d := r.load(there.ID); len(d.Code) != 1 || d.StatusID != there.StatusID {
			t.Errorf("in the project that came later: moved %v, %+v", d.StatusID != there.StatusID, d.Code)
		}
		if got := r.sees(named.ID, referred.ID); got != want {
			t.Errorf("after another project came:\n%s\nwant\n%s", got, want)
		}
	})
}

// After a long time without a look everybody gets one message for the project and no flood.
func TestManyMovesAtOnce(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		fake, app, repo := newLife()
		r := e.follow(fake, app, repo, fake.Now(), "off").moving()
		watcher := e.join("Mia Member", "member")
		// Vera follows nothing that moves, and Lara cannot see the project any more.
		vera, lara := e.join("Vera Viewer", "viewer"), e.join("Lara Limited", "member", e.project("Atlas", "ATL").ID)
		e.Cfg.SMTPURL = "smtp://127.0.0.1:1"
		must(e.SetNotificationSettings(t.Context(), watcher, NotificationSettingsInput{Email: ptr(true)}))(t)
		for i := range movesAtOnce + 1 {
			is := e.issue(fmt.Sprintf("Issue %d", i), IssueInput{AssigneeID: &watcher.UserID})
			e.sql(`INSERT INTO watchers (id, user_id, issue_id, created_at) VALUES (?, ?, ?, 1)`, store.NewID(), lara.UserID, is.ID)
			repo.Open(githubtest.Pull{Title: is.Key + " Work", Branch: fmt.Sprintf("work-%d", i)})
		}
		e.mails()
		e.sql(`DELETE FROM notifications`)
		r.look()
		if n := e.count(`SELECT COUNT(*) FROM issues WHERE status_id = ?`, e.p.status("In Progress")); n != movesAtOnce+1 {
			t.Errorf("%d issues moved", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM events WHERE kind = 'repository.moved' AND new_value = ?`, fmt.Sprint(movesAtOnce+1)); n != 1 {
			t.Errorf("%d lines for the project", n)
		}
		for _, x := range []struct {
			who  Actor
			want int
		}{{watcher, 1}, {vera, 0}, {lara, 0}} {
			list := must(e.Notifications(t.Context(), x.who, NotificationQuery{Kind: []string{"status"}}))(t)
			if len(list.Items) != x.want || list.Unread != x.want {
				t.Fatalf("%s has %s", x.who.Name, toJSON(list))
			}
			for _, n := range list.Items {
				if n.Event.Kind != "repository.moved" || deref(n.Event.NewValue) != fmt.Sprint(movesAtOnce+1) || n.Title != e.p.Name || n.Key != e.p.Key {
					t.Errorf("the message is %s", toJSON(n))
				}
			}
		}
		if mails := e.mails(); len(mails) != 1 || !strings.Contains(mails[0].Text, "/w/"+e.ws.Slug+"/p/"+e.p.Key+"\n") || !strings.HasPrefix(mails[0].Text, "Pull requests moved") {
			t.Errorf("mails: %+v", mails)
		}
	})
}

// A server that was off ends where one that saw every step does, also with these.
func TestReleasesWheneverTheyAreSeen(t *testing.T) {
	type world struct {
		*reading
		key string
	}
	merge := func(w world, title, branch string) func() {
		return func() { w.repo.Merge(w.repo.Open(githubtest.Pull{Title: title, Branch: branch}), "squash") }
	}
	// drafted is a draft that gets another version before it comes out, as tools do that
	// write them.
	drafted := func(w world) []func() {
		var id int64
		return []func(){merge(w, w.key+" Lists", "a"), func() { id = w.repo.Release(githubtest.Release{Tag: "v1.1.0", Notes: "Soon", Draft: true}) },
			func() { w.repo.Retag(id, "v1.2.0") }, func() { w.repo.Publish(id) }}
	}
	release := func(w world, tag string) func() { return func() { w.repo.Release(githubtest.Release{Tag: tag}) } }
	for _, x := range []struct {
		name  string
		plan  []string
		steps func(w world) []func()
		want  []string
	}{
		{"code of one issue in two releases", nil, func(w world) []func() {
			return []func(){merge(w, w.key+" Lists", "a"), release(w, "v1.1.0"), merge(w, w.key+" Rest", "b"), release(w, "v1.2.0")}
		}, []string{"One is Done", "\n  in v1.1.0"}},
		{"a pre-release that becomes final", nil, func(w world) []func() {
			var id int64
			return []func(){merge(w, w.key+" Lists", "a"), func() { w.repo.Release(githubtest.Release{Tag: "v1.1.0-rc.1", Prerelease: true}) },
				merge(w, "Last repair", "b"), func() { id = w.repo.Release(githubtest.Release{Tag: "v1.1.0", Prerelease: true}) },
				func() { w.repo.Edit(id, "", "", false) }}
		}, []string{`changes ["Last repair" "NOVA-1 Lists"]`, "compare/v1.0.0...v1.1.0\"", "One is Done", "\n  in v1.1.0"}},
		{"a draft that means another planned one", []string{"1.1", "1.2"}, drafted, []string{`1.1 planned  0 "" from own`, "1.2 released", "\n  in 1.2"}},
		{"a draft that means a planned one no longer", []string{"1.1"}, drafted, []string{`1.1 planned  0 "" from own`, "v1.2.0 released", "\n  in v1.2.0"}},
		{"a draft that means a planned one now", []string{"1.2"}, drafted, []string{"1.2 released", "\n  in 1.2"}},
	} {
		t.Run(x.name, func(t *testing.T) {
			each(t, func(t *testing.T, e *env) {
				is := e.issue("One", IssueInput{})
				play := func(always bool) string {
					t.Helper()
					e.sql(`DELETE FROM issue_urls`)
					e.sql(`UPDATE issues SET status_id = ?, resolved_at = NULL, start_date = NULL`, e.p.status("Todo"))
					fake, app, repo := newLife()
					r := e.follow(fake, app, repo, fake.Now(), "off").moving()
					for _, name := range x.plan {
						must(e.CreateRelease(t.Context(), e.owner, e.p.ID, ReleaseInput{Name: &name}))(t)
					}
					for _, step := range x.steps(world{r, is.Key}) {
						step()
						if always {
							for _, m := range fake.Messages() {
								r.hear(m)
							}
							r.look()
						}
					}
					r.look()
					return r.state() + "\n" + r.sees(is.ID)
				}
				seen, late := play(true), play(false)
				if seen != late {
					t.Errorf("seen step by step:\n%s\nseen once:\n%s", seen, late)
				}
				for _, part := range x.want {
					if !strings.Contains(late, part) {
						t.Errorf("%q is missing in\n%s", part, late)
					}
				}
			})
		})
	}
}
