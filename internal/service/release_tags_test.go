package service

import (
	"bytes"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/github/githubtest"
	"github.com/emresimseeek/kura/internal/store"
)

type releaseTagFixture struct {
	e         *env
	fake      *githubtest.Fake
	repo      *githubtest.Repo
	app       *githubtest.App
	accountID string
	runner    *runnerFixture
	leadKey   Actor
	leadJob   RunnerJob
}

func newReleaseTagFixture(t *testing.T, e *env, waitMinutes int64) *releaseTagFixture {
	t.Helper()
	ctx := t.Context()
	fake := githubtest.New()
	e.HTTP = fake.Client()

	rf := e.runnerSetup("ReleaseBox", worksForMembers)
	rf.now = fake.Now()
	// runnerSetup replaces e.clock with a closure over rf.now; keep e.clock advancing
	// with fake.Now so JWTs minted later do not expire as the fake repo ticks forward.
	e.clock = fake.Now
	rf.poll("inst-rel", nil, 1)

	must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{
		Role: "Lead", AgentID: rf.bot.UserID,
	}))(t)
	must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{
		AgentsRelease:        ptr(releaseWhoTopAgent),
		AgentsReleaseMinutes: ptr(waitMinutes),
	}))(t)

	repo := fake.NewRepo("nova-works/rocket", true)
	app := fake.NewApp("nova-works")
	instID := app.Install(repo)
	accountID, _, _ := e.connected(app, instID, repo)

	// Start a running job for the top agent so it holds an active job key.
	e.issue("Prepare release", IssueInput{AssigneeID: &rf.bot.UserID})
	job := rf.handoffOne("inst-rel")
	e.sql(`UPDATE agent_jobs SET key_id = 'k-lead-rel' WHERE id = ?`, job.ID)
	leadKey := Actor{UserID: rf.bot.UserID, Kind: "agent", KeyID: "k-lead-rel", JobID: job.ID, Via: "mcp", Scopes: []string{ScopeRead, ScopeWrite}}

	return &releaseTagFixture{
		e:         e,
		fake:      fake,
		repo:      repo,
		app:       app,
		accountID: accountID,
		runner:    rf,
		leadKey:   leadKey,
		leadJob:   job,
	}
}

func (f *releaseTagFixture) markHeadGreen(sha string) {
	suiteID := f.repo.AddCheckSuite(sha, "completed", "success")
	f.repo.AddCheckRun(suiteID, "test", "completed", "success", "")
	f.repo.Build(sha, "SUCCESS")
}

func (f *releaseTagFixture) plannedDoneRelease(t *testing.T, name string) (Release, Issue) {
	t.Helper()
	ctx := t.Context()
	is := f.e.issue("Feature for "+name, IssueInput{StatusID: ptr(f.e.p.status("Done"))})
	rel := must(f.e.CreateFilledRelease(ctx, f.e.owner, f.e.p.ID, NewReleaseInput{
		ReleaseInput:       ReleaseInput{Name: ptr(name)},
		ReleaseIssuesInput: ReleaseIssuesInput{Add: []string{is.ID}},
	}))(t).Release
	return rel, is.Issue
}

func TestReleaseSettingRequiresBrowserSession(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		keyActor := e.key(e.owner, "", []string{ScopeRead, ScopeWrite}, e.p.ID)

		e.refused(skip(e.UpdateProject(ctx, keyActor, e.p.ID, ProjectInput{AgentsRelease: ptr(releaseWhoTopAgent)})), "session_required")
		e.refused(skip(e.UpdateProject(ctx, keyActor, e.p.ID, ProjectInput{AgentsReleaseMinutes: ptr(int64(10))})), "session_required")
		e.refused(skip(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsRelease: ptr("invalid")})), "invalid")
		e.refused(skip(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsReleaseMinutes: ptr(int64(1441))})), "invalid")

		d := must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{
			AgentsRelease:        ptr(releaseWhoTopAgent),
			AgentsReleaseMinutes: ptr(int64(15)),
		}))(t)
		if d.AgentsRelease != releaseWhoTopAgent || d.AgentsReleaseMinutes != 15 {
			t.Fatalf("unexpected release settings: %q %d", d.AgentsRelease, d.AgentsReleaseMinutes)
		}

		copied := must(e.CreateProjectFrom(ctx, e.owner, e.p.WorkspaceID, NewProjectInput{
			ProjectInput: ProjectInput{Name: ptr("CopyRel")},
			CopyFrom:     e.p.ID,
		}))(t)
		if copied.AgentsRelease != releaseWhoTopAgent || copied.AgentsReleaseMinutes != 15 {
			t.Fatalf("expected copied release settings, got %q %d", copied.AgentsRelease, copied.AgentsReleaseMinutes)
		}
	})
}

func TestReleaseReadyMessageComesOnceAndRewakesOnNewState(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := newReleaseTagFixture(t, e, 30)
		// End the setup running job so wakes create new talk jobs we can count cleanly.
		e.ok(e.RunnerEnd(ctx, f.runner.ra, f.leadJob.ID, RunnerEndInput{Attempt: f.leadJob.Attempt, Outcome: "done"}))
		rel, is := f.plannedDoneRelease(t, "1.0.0")

		e.ok(e.SweepReleases(ctx, f.fake.Now()))
		if n := e.count(`SELECT COUNT(*) FROM release_ready_wakes WHERE release_id = ?`, rel.ID); n != 1 {
			t.Fatalf("expected 1 ready wake, got %d", n)
		}
		// Repeated sweep must not wake again for the same state.
		e.ok(e.SweepReleases(ctx, f.fake.Now().Add(time.Minute)))
		if n := e.count(`SELECT COUNT(*) FROM release_ready_wakes WHERE release_id = ?`, rel.ID); n != 1 {
			t.Fatalf("expected still 1 ready wake, got %d", n)
		}
		// Check message tells the lead to prepare like any other work and points to for_agents.
		var body string
		e.ok(e.DB.Q().Get(ctx, &body, `SELECT body FROM agent_job_inputs WHERE kind = ? ORDER BY created_at DESC LIMIT 1`, jobReasonReleaseReady))
		if !strings.Contains(body, "for_agents") || !strings.Contains(body, "publish_release") {
			t.Fatalf("unexpected ready message body: %s", body)
		}

		// Reopen and finish again -> wakes anew (2nd wake).
		must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{StatusID: ptr(e.p.status("Todo"))}))(t)
		e.ok(e.SweepReleases(ctx, f.fake.Now().Add(2*time.Minute)))
		must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{StatusID: ptr(e.p.status("Done"))}))(t)
		e.ok(e.SweepReleases(ctx, f.fake.Now().Add(3*time.Minute)))
		if n := e.count(`SELECT COUNT(*) FROM release_ready_wakes WHERE release_id = ?`, rel.ID); n != 2 {
			t.Fatalf("expected 2 ready wakes after reopen+done, got %d", n)
		}

		// Add another done issue -> wakes anew (3rd wake).
		extra1 := e.issue("Extra 1", IssueInput{StatusID: ptr(e.p.status("Done"))})
		must(e.SetReleaseIssues(ctx, e.owner, rel.ID, ReleaseIssuesInput{Add: []string{extra1.ID}}))(t)
		e.ok(e.SweepReleases(ctx, f.fake.Now().Add(4*time.Minute)))
		if n := e.count(`SELECT COUNT(*) FROM release_ready_wakes WHERE release_id = ?`, rel.ID); n != 3 {
			t.Fatalf("expected 3 ready wakes, got %d", n)
		}

		// 4th state change within 24 hours hits the daily cap of 3, leaving woken_seq open.
		extra2 := e.issue("Extra 2", IssueInput{StatusID: ptr(e.p.status("Done"))})
		must(e.SetReleaseIssues(ctx, e.owner, rel.ID, ReleaseIssuesInput{Add: []string{extra2.ID}}))(t)
		e.ok(e.SweepReleases(ctx, f.fake.Now().Add(5*time.Minute)))
		if n := e.count(`SELECT COUNT(*) FROM release_ready_wakes WHERE release_id = ?`, rel.ID); n != 3 {
			t.Fatalf("expected ready wakes capped at 3 per day, got %d", n)
		}
		var rs struct {
			ReadySeq int64 `db:"ready_seq"`
			WokenSeq int64 `db:"woken_seq"`
		}
		e.ok(e.DB.Q().Get(ctx, &rs, `SELECT ready_seq, woken_seq FROM release_ready_state WHERE release_id = ?`, rel.ID))
		if rs.WokenSeq >= rs.ReadySeq {
			t.Fatalf("expected capped ready state to leave woken_seq < ready_seq, got %+v", rs)
		}
		// Once the 24-hour window frees a slot, the sweep wakes the lead for that waiting state.
		e.ok(e.SweepReleases(ctx, f.fake.Now().Add(24*time.Hour+time.Minute)))
		if n := e.count(`SELECT COUNT(*) FROM release_ready_wakes WHERE release_id = ?`, rel.ID); n != 4 {
			t.Fatalf("expected 4th ready wake after 24h cap window, got %d", n)
		}
		e.ok(e.DB.Q().Get(ctx, &rs, `SELECT ready_seq, woken_seq FROM release_ready_state WHERE release_id = ?`, rel.ID))
		if rs.WokenSeq != rs.ReadySeq {
			t.Fatalf("expected woken_seq == ready_seq after delayed wake, got %+v", rs)
		}
	})
}

func TestRequestReleaseTagRefusalsTable(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := newReleaseTagFixture(t, e, 30)
		head := f.repo.BranchHead("main")
		f.markHeadGreen(head)

		t.Run("setting_off", func(t *testing.T) {
			rel, _ := f.plannedDoneRelease(t, "1.1.0")
			must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsRelease: ptr(releaseWhoPerson)}))(t)
			defer func() {
				must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsRelease: ptr(releaseWhoTopAgent)}))(t)
			}()
			e.refused(skip(e.RequestReleaseTag(ctx, f.leadKey, rel.ID, ReleaseTagInput{})), "forbidden")
		})
		t.Run("no_issues", func(t *testing.T) {
			rel := must(e.CreateRelease(ctx, e.owner, e.p.ID, ReleaseInput{Name: ptr("1.2.0")}))(t)
			e.refused(skip(e.RequestReleaseTag(ctx, f.leadKey, rel.ID, ReleaseTagInput{})), "wrong_state")
		})
		t.Run("open_issue", func(t *testing.T) {
			is := e.issue("Open item", IssueInput{StatusID: ptr(e.p.status("Todo"))})
			rel := must(e.CreateFilledRelease(ctx, e.owner, e.p.ID, NewReleaseInput{
				ReleaseInput:       ReleaseInput{Name: ptr("1.3.0")},
				ReleaseIssuesInput: ReleaseIssuesInput{Add: []string{is.ID}},
			}))(t).Release
			e.refused(skip(e.RequestReleaseTag(ctx, f.leadKey, rel.ID, ReleaseTagInput{})), "wrong_state")
		})
		t.Run("open_question", func(t *testing.T) {
			rel, is := f.plannedDoneRelease(t, "1.4.0")
			e.sql(`INSERT INTO questions (id, issue_id, project_id, kind, asked_by, body, options, state, holds, created_at)
				VALUES (?, ?, NULL, 'question', ?, ?, '["yes","no"]', 'open', TRUE, ?)`,
				store.NewID(), is.ID, f.runner.bot.UserID, "Sure?", f.fake.Now().UnixMilli())
			e.refused(skip(e.RequestReleaseTag(ctx, f.leadKey, rel.ID, ReleaseTagInput{})), "wrong_state")
		})
		t.Run("open_kura_pr", func(t *testing.T) {
			rel, is := f.plannedDoneRelease(t, "1.5.0")
			var repoID string
			e.ok(e.DB.Q().Get(ctx, &repoID, `SELECT id FROM git_repos LIMIT 1`))
			now := f.fake.Now().UnixMilli()
			e.sql(`INSERT INTO git_changes (id, repo_id, number, title, url, author, bot, state, branch, base, head, created_at, changed_at)
				VALUES (?, ?, 77, 'PR 77', 'https://github.com/nova-works/rocket/pull/77', 'kura', TRUE, 'open', 'kura/1', 'main', ?, ?, ?)`,
				store.NewID(), repoID, head, now, now)
			e.sql(`INSERT INTO agent_pulls (repo_id, pr_number, issue_id, branch, opened_by_kura, head_sha, created_at)
				VALUES (?, 77, ?, 'kura/1', TRUE, ?, ?)`, repoID, is.ID, head, now)
			e.refused(skip(e.RequestReleaseTag(ctx, f.leadKey, rel.ID, ReleaseTagInput{})), "wrong_state")
		})
		t.Run("not_planned", func(t *testing.T) {
			rel, _ := f.plannedDoneRelease(t, "1.6.0")
			must(e.ShipRelease(ctx, e.owner, rel.ID, ""))(t)
			e.refused(skip(e.RequestReleaseTag(ctx, f.leadKey, rel.ID, ReleaseTagInput{})), "wrong_state")
		})
		t.Run("invalid_name", func(t *testing.T) {
			rel, _ := f.plannedDoneRelease(t, "release-next")
			e.refused(skip(e.RequestReleaseTag(ctx, f.leadKey, rel.ID, ReleaseTagInput{})), "invalid")
		})
		t.Run("prerelease_name", func(t *testing.T) {
			rel, _ := f.plannedDoneRelease(t, "v1.7.0-rc.1")
			e.refused(skip(e.RequestReleaseTag(ctx, f.leadKey, rel.ID, ReleaseTagInput{})), "invalid")
		})
		t.Run("version_not_higher", func(t *testing.T) {
			f.repo.Tag("v2.0.0", head)
			rel, _ := f.plannedDoneRelease(t, "1.9.0")
			e.refused(skip(e.RequestReleaseTag(ctx, f.leadKey, rel.ID, ReleaseTagInput{})), "version_not_higher")
		})
		t.Run("tag_exists", func(t *testing.T) {
			rel, _ := f.plannedDoneRelease(t, "2.0.0")
			e.refused(skip(e.RequestReleaseTag(ctx, f.leadKey, rel.ID, ReleaseTagInput{})), "version_not_higher")
		})
		t.Run("no_ci_checks", func(t *testing.T) {
			newHead := f.repo.Commit("main", "ada", "No CI commit")
			_ = newHead
			rel, _ := f.plannedDoneRelease(t, "2.1.0")
			e.refused(skip(e.RequestReleaseTag(ctx, f.leadKey, rel.ID, ReleaseTagInput{})), "ci_missing")
		})
		t.Run("ci_pending", func(t *testing.T) {
			h := f.repo.BranchHead("main")
			sID := f.repo.AddCheckSuite(h, "in_progress", "")
			f.repo.AddCheckRun(sID, "build", "in_progress", "", "")
			rel, _ := f.plannedDoneRelease(t, "2.2.0")
			got := must(e.RequestReleaseTag(ctx, f.leadKey, rel.ID, ReleaseTagInput{}))(t)
			if got.State != releaseTagWaitingCI || got.TagAt != 0 || got.Note == "" {
				t.Fatalf("expected waiting_ci with note and zero tag_at, got %+v", got)
			}
		})
		t.Run("ci_failed_while_pending", func(t *testing.T) {
			h := f.repo.Commit("main", "ada", "Partial failure commit")
			s1 := f.repo.AddCheckSuite(h, "in_progress", "")
			f.repo.AddCheckRun(s1, "build", "in_progress", "", "")
			s2 := f.repo.AddCheckSuite(h, "completed", "failure")
			f.repo.AddCheckRun(s2, "test", "completed", "failure", "")
			f.repo.Build(h, "FAILURE")
			rel, _ := f.plannedDoneRelease(t, "2.2.1")
			e.refused(skip(e.RequestReleaseTag(ctx, f.leadKey, rel.ID, ReleaseTagInput{})), "ci_not_green")
		})
		t.Run("ci_red", func(t *testing.T) {
			h := f.repo.Commit("main", "ada", "Red commit")
			sID := f.repo.AddCheckSuite(h, "completed", "failure")
			f.repo.AddCheckRun(sID, "test", "completed", "failure", "")
			f.repo.Build(h, "FAILURE")
			rel, _ := f.plannedDoneRelease(t, "2.3.0")
			e.refused(skip(e.RequestReleaseTag(ctx, f.leadKey, rel.ID, ReleaseTagInput{})), "ci_not_green")
		})
		t.Run("multiple_repos_requires_name", func(t *testing.T) {
			h := f.repo.Commit("main", "ada", "Green again")
			f.markHeadGreen(h)
			repo2 := f.fake.NewRepo("nova-works/second", true)
			f.app.Install(f.repo, repo2)
			now := f.fake.Now().UnixMilli()
			repo2ID, pr2ID := store.NewID(), store.NewID()
			e.sql(`INSERT INTO git_repos (id, workspace_id, account_id, external_id, name, default_branch, next_read_at, created_at) VALUES (?, ?, ?, ?, ?, 'main', ?, ?)`,
				repo2ID, e.ws.ID, f.accountID, repo2.ID(), repo2.Name(), now, now)
			e.sql(`INSERT INTO project_repos (id, project_id, repo_id, follows_releases, enabled_at, created_at) VALUES (?, ?, ?, FALSE, ?, ?)`,
				pr2ID, e.p.ID, repo2ID, now, now)
			rel, _ := f.plannedDoneRelease(t, "2.4.0")
			e.refused(skip(e.RequestReleaseTag(ctx, f.leadKey, rel.ID, ReleaseTagInput{})), "ambiguous_repo")
		})
	})
}

func TestReleaseTagCallerPermissions(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := newReleaseTagFixture(t, e, 30)
		f.markHeadGreen(f.repo.BranchHead("main"))
		rel, _ := f.plannedDoneRelease(t, "1.0.0")

		// Non-top agent in owner's team is refused.
		var rootID string
		e.ok(e.DB.Q().Get(ctx, &rootID, `SELECT id FROM team_nodes WHERE project_id = ? AND agent_id = ?`, e.p.ID, f.runner.bot.UserID))
		subBot := e.runnerAgent(e.owner, "SubBot")
		must(e.SetAgentSetup(ctx, e.owner, subBot.UserID, AgentSetupInput{
			RunnerID: &f.runner.runner.ID, Program: "codex", WorksFor: worksForMembers, Enabled: true,
		}))(t)
		must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{
			Role: "Worker", AgentID: subBot.UserID, ParentID: &rootID,
		}))(t)
		subIssue := e.issue("Sub work", IssueInput{AssigneeID: &subBot.UserID})
		_ = subIssue
		subPoll := f.runner.poll("inst-rel", []RunnerRunningRef{{Job: f.leadJob.ID, Attempt: f.leadJob.Attempt}}, 2)
		if len(subPoll.Jobs) != 1 {
			t.Fatalf("expected 1 handed job for sub-agent, got %d (%+v)", len(subPoll.Jobs), subPoll.Jobs)
		}
		subJob := subPoll.Jobs[0]
		f.runner.poll("inst-rel", []RunnerRunningRef{
			{Job: f.leadJob.ID, Attempt: f.leadJob.Attempt},
			{Job: subJob.ID, Attempt: subJob.Attempt},
		}, 1)
		e.sql(`UPDATE agent_jobs SET key_id = 'k-sub-rel' WHERE id = ?`, subJob.ID)
		subKey := Actor{UserID: subBot.UserID, Kind: "agent", KeyID: "k-sub-rel", JobID: subJob.ID, Via: "mcp", Scopes: []string{ScopeRead, ScopeWrite}}
		e.refused(skip(e.RequestReleaseTag(ctx, subKey, rel.ID, ReleaseTagInput{})), "forbidden")

		// Top agent of another person who does not manage the project is refused.
		other := e.join("Other Member", "member")
		otherBot := e.runnerAgent(other, "OtherLeadBot")
		otherCode := must(e.CreateRunnerCode(ctx, other))(t)
		otherPaired := must(e.PairRunner(ctx, PairRunnerInput{Code: otherCode.Code, Name: "OtherBox", Platform: "darwin/arm64", Version: "2.7.1"}, "192.0.2.9"))(t)
		otherRA := must(e.RunnerActor(ctx, otherPaired.Token, "192.0.2.9"))(t)
		must(e.SetAgentSetup(ctx, other, otherBot.UserID, AgentSetupInput{
			RunnerID: &otherPaired.Runner.ID, Program: "codex", WorksFor: worksForMembers, Enabled: true,
		}))(t)
		must(e.CreateTeamNode(ctx, other, e.p.ID, TeamNodeInput{
			Role: "OtherLead", AgentID: otherBot.UserID,
		}))(t)
		e.issue("Other work", IssueInput{AssigneeID: &otherBot.UserID})
		otherFixture := &runnerFixture{env: e, now: f.fake.Now(), bot: otherBot, runner: otherPaired.Runner, token: otherPaired.Token, ra: otherRA}
		otherFixture.pollTimeout = time.Millisecond
		otherFixture.poll("inst-other", nil, 1)
		otherJob := otherFixture.handoffOne("inst-other")
		e.sql(`UPDATE agent_jobs SET key_id = 'k-other-rel' WHERE id = ?`, otherJob.ID)
		otherKey := Actor{UserID: otherBot.UserID, Kind: "agent", KeyID: "k-other-rel", JobID: otherJob.ID, Via: "mcp", Scopes: []string{ScopeRead, ScopeWrite}}
		e.refused(skip(e.RequestReleaseTag(ctx, otherKey, rel.ID, ReleaseTagInput{})), "forbidden")

		// Connected program key and runner key without a running job are refused.
		progKey := e.agent(e.owner, "ProgBot")
		e.refused(skip(e.RequestReleaseTag(ctx, progKey, rel.ID, ReleaseTagInput{})), "forbidden")
		noJobKey := Actor{UserID: f.runner.bot.UserID, Kind: "agent", KeyID: "k-no-job", Via: "mcp", Scopes: []string{ScopeRead, ScopeWrite}}
		e.refused(skip(e.RequestReleaseTag(ctx, noJobKey, rel.ID, ReleaseTagInput{})), "forbidden")

		// Top agent succeeds and follows v-prefix spelling when existing tags have no v.
		f.repo.Tag("0.9.0", f.repo.BranchHead("main"))
		rel2, _ := f.plannedDoneRelease(t, "v1.0.0")
		got := must(e.RequestReleaseTag(ctx, f.leadKey, rel2.ID, ReleaseTagInput{}))(t)
		if got.TagName != "1.0.0" || got.State != releaseTagAnnounced {
			t.Fatalf("expected announced tag 1.0.0, got %+v", got)
		}

		// Member with write access can Stop, cannot press Now.
		e.refused(skip(e.TagReleaseNow(ctx, other, rel2.ID)), "forbidden")
		stopped := must(e.StopReleaseTag(ctx, other, rel2.ID, StopReleaseTagInput{Note: "Hold until Tuesday"}))(t)
		if stopped.State != releaseTagStopped || stopped.EndNote != "Hold until Tuesday" {
			t.Fatalf("expected stopped tag with note, got %+v", stopped)
		}
	})
}

func TestReleaseTagExactlyOnceAndLostAnswer(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := newReleaseTagFixture(t, e, 0)
		head := f.repo.BranchHead("main")
		f.markHeadGreen(head)

		// First test: lost answer on POST /git/refs -> next sweep finds tag at same commit and marks done once.
		f.repo.SetLoseNextRefAnswer(true)
		rel1, _ := f.plannedDoneRelease(t, "v1.0.0")
		_, err := e.RequestReleaseTag(ctx, f.leadKey, rel1.ID, ReleaseTagInput{})
		if err != nil {
			t.Fatalf("expected immediate TagRef recovery after lost answer, got %v", err)
		}
		if f.repo.TagCommit("v1.0.0") != head {
			t.Fatalf("expected v1.0.0 at %s, got %s", head, f.repo.TagCommit("v1.0.0"))
		}
		if f.repo.RefCreateCount() != 1 || f.repo.TagCreateCount() != 1 {
			t.Fatalf("expected exactly 1 tag+ref creation, got tag=%d ref=%d", f.repo.TagCreateCount(), f.repo.RefCreateCount())
		}
		msg, ok := f.repo.TagObjectMessage("v1.0.0")
		if !ok || msg != "v1.0.0" {
			t.Fatalf("expected annotated tag message to be release name, got %q (%v)", msg, ok)
		}

		// Second test: two servers racing on the same due release tag create it exactly once.
		rel2, _ := f.plannedDoneRelease(t, "v1.1.0")
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsReleaseMinutes: ptr(int64(30))}))(t)
		must(e.RequestReleaseTag(ctx, f.leadKey, rel2.ID, ReleaseTagInput{}))(t)
		dueAt := f.fake.Now().Add(31 * time.Minute)
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			_ = e.SweepReleases(ctx, dueAt)
		}()
		go func() {
			defer wg.Done()
			_ = e.SweepReleases(ctx, dueAt)
		}()
		wg.Wait()

		if f.repo.TagCommit("v1.1.0") != head {
			t.Fatalf("expected v1.1.0 at %s, got %s", head, f.repo.TagCommit("v1.1.0"))
		}
		if f.repo.RefCreateCount() != 2 || f.repo.TagCreateCount() != 2 {
			t.Fatalf("expected exactly 2 total tag+ref creations across both releases, got tag=%d ref=%d", f.repo.TagCreateCount(), f.repo.RefCreateCount())
		}

		// Third test: lost answer leaves state=tagging & ref_attempted=true; even if an issue is
		// reopened before retry, executeReleaseTag checks GitHub first and marks the tag done.
		rel3, is3 := f.plannedDoneRelease(t, "v1.2.0")
		must(e.RequestReleaseTag(ctx, f.leadKey, rel3.ID, ReleaseTagInput{}))(t)
		f.repo.Tag("v1.2.0", head)
		e.sql(`UPDATE release_tags SET state = ?, ref_attempted = TRUE, claimed_at = NULL, claim_id = NULL WHERE release_id = ?`, releaseTagTagging, rel3.ID)
		must(e.UpdateIssue(ctx, e.owner, is3.ID, IssueInput{StatusID: ptr(e.p.status("Todo"))}))(t)
		e.ok(e.SweepReleases(ctx, f.fake.Now().Add(35*time.Minute)))
		got3 := must(e.Release(ctx, e.owner, rel3.ID))(t)
		if got3.Tag == nil || got3.Tag.State != releaseTagDone {
			t.Fatalf("expected existing tag to reconcile as done despite reopened issue, got %+v", got3.Tag)
		}
	})
}

func TestReleaseAnnouncementCancellationAndFailures(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := newReleaseTagFixture(t, e, 30)
		head := f.repo.BranchHead("main")
		f.markHeadGreen(head)

		// New commit cancels announcement.
		rel1, _ := f.plannedDoneRelease(t, "v1.0.0")
		must(e.RequestReleaseTag(ctx, f.leadKey, rel1.ID, ReleaseTagInput{}))(t)
		head2 := f.repo.Commit("main", "ada", "New commit")
		e.ok(e.SweepReleases(ctx, f.fake.Now().Add(time.Minute)))
		got1 := must(e.Release(ctx, e.owner, rel1.ID))(t)
		if got1.Tag == nil || got1.Tag.State != releaseTagCancelled || got1.Tag.EndReason != "new_commit" {
			t.Fatalf("expected cancelled(new_commit), got %+v", got1.Tag)
		}

		// Red check cancels announcement.
		s2 := f.repo.AddCheckSuite(head2, "completed", "success")
		f.repo.AddCheckRun(s2, "test", "completed", "success", "")
		f.repo.Build(head2, "SUCCESS")
		rel2, _ := f.plannedDoneRelease(t, "v1.1.0")
		must(e.RequestReleaseTag(ctx, f.leadKey, rel2.ID, ReleaseTagInput{}))(t)
		f.repo.AddCheckSuite(head2, "completed", "failure")
		s2fail := f.repo.AddCheckSuite(head2, "completed", "failure")
		f.repo.AddCheckRun(s2fail, "lint", "completed", "failure", "")
		f.repo.Build(head2, "FAILURE")
		e.ok(e.SweepReleases(ctx, f.fake.Now().Add(2*time.Minute)))
		got2 := must(e.Release(ctx, e.owner, rel2.ID))(t)
		if got2.Tag == nil || got2.Tag.State != releaseTagCancelled || got2.Tag.EndReason != "ci_not_green" {
			t.Fatalf("expected cancelled(ci_not_green), got %+v", got2.Tag)
		}

		// Workflow refusal sets workflow_blocked and appears in Needs you.
		head3 := f.repo.Commit("main", "ada", "Workflow change")
		f.markHeadGreen(head3)
		f.repo.SetCreateRefFailure(http.StatusForbidden, "refusing to allow a GitHub App to create or update workflow without workflows permission")
		rel3, _ := f.plannedDoneRelease(t, "v1.2.0")
		must(e.RequestReleaseTag(ctx, f.leadKey, rel3.ID, ReleaseTagInput{}))(t)
		must(e.TagReleaseNow(ctx, e.owner, rel3.ID))(t)
		got3 := must(e.Release(ctx, e.owner, rel3.ID))(t)
		if got3.Tag == nil || got3.Tag.State != releaseTagWorkflowBlocked {
			t.Fatalf("expected workflow_blocked, got %+v", got3.Tag)
		}
		needs := must(e.NeedsYou(ctx, e.owner, e.ws.ID))(t)
		foundBlocked := false
		for _, rn := range needs.Releases {
			if rn.ReleaseID == rel3.ID && rn.Kind == releaseTagWorkflowBlocked {
				foundBlocked = true
			}
		}
		if !foundBlocked {
			t.Fatalf("expected workflow_blocked in NeedsYou, got %+v", needs.Releases)
		}

		// Tag-started workflow runs: lead hears once per run up to 3 times, 4th shows in Needs you.
		f.repo.SetCreateRefFailure(0, "")
		rel4, _ := f.plannedDoneRelease(t, "v1.3.0")
		must(e.RequestReleaseTag(ctx, f.leadKey, rel4.ID, ReleaseTagInput{}))(t)
		must(e.TagReleaseNow(ctx, e.owner, rel4.ID))(t)
		for i := 1; i <= 4; i++ {
			runID := f.repo.AddTagWorkflowRun(0, "v1.3.0", head3, "push", "completed", "failure")
			f.repo.AddWorkflowJob(runID, "publish-job", "completed", "failure", "boom")
			// Advance past the 2-minute fast-check interval between post-tag run checks.
			e.ok(e.SweepReleases(ctx, f.fake.Now().Add(time.Duration(i*3)*time.Minute)))
		}
		if n := e.count(`SELECT COUNT(*) FROM release_tag_failures WHERE release_id = ? AND woken_at IS NOT NULL`, rel4.ID); n != 3 {
			t.Fatalf("expected lead woken 3 times for failed tag runs, got %d", n)
		}
		needs = must(e.NeedsYou(ctx, e.owner, e.ws.ID))(t)
		foundFail := false
		for _, rn := range needs.Releases {
			if rn.ReleaseID == rel4.ID && rn.Kind == "tag_failed" {
				foundFail = true
			}
		}
		if !foundFail {
			t.Fatalf("expected tag_failed in NeedsYou on 4th failure, got %+v", needs.Releases)
		}

		// Release renamed during announcement cancels the announcement instead of tagging old name with new message.
		relRename, _ := f.plannedDoneRelease(t, "v1.5.0")
		must(e.RequestReleaseTag(ctx, f.leadKey, relRename.ID, ReleaseTagInput{}))(t)
		must(e.UpdateRelease(ctx, e.owner, relRename.ID, ReleaseInput{Name: ptr("v1.6.0")}))(t)
		e.ok(e.SweepReleases(ctx, f.fake.Now().Add(12*time.Minute)))
		gotRename := must(e.Release(ctx, e.owner, relRename.ID))(t)
		if gotRename.Tag == nil || gotRename.Tag.State != releaseTagCancelled || gotRename.Tag.EndReason != "renamed" {
			t.Fatalf("expected cancelled(renamed), got %+v", gotRename.Tag)
		}
		if f.repo.TagCommit("v1.5.0") != "" {
			t.Fatalf("expected old tag v1.5.0 not to be created after rename")
		}

		// Stopped notice persists while the lead is paused, delivers once unpaused, and escalates to managers after 24h.
		relPause, _ := f.plannedDoneRelease(t, "v1.7.0")
		must(e.RequestReleaseTag(ctx, f.leadKey, relPause.ID, ReleaseTagInput{}))(t)
		pausedAt := f.fake.Now().UnixMilli()
		e.sql(`UPDATE users SET agent_paused_at = ? WHERE id = ?`, pausedAt, f.runner.bot.UserID)
		must(e.StopReleaseTag(ctx, e.owner, relPause.ID, StopReleaseTagInput{Note: "Wait for review"}))(t)
		var pendingNotice string
		e.ok(e.DB.Q().Get(ctx, &pendingNotice, `SELECT lead_notice FROM release_tags WHERE release_id = ?`, relPause.ID))
		if pendingNotice == "" {
			t.Fatalf("expected lead_notice persisted while lead is paused")
		}
		beforeInputs := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE kind = ?`, jobReasonReleaseTag)
		e.ok(e.SweepReleases(ctx, f.fake.Now().Add(13*time.Minute)))
		e.ok(e.DB.Q().Get(ctx, &pendingNotice, `SELECT lead_notice FROM release_tags WHERE release_id = ?`, relPause.ID))
		if pendingNotice == "" {
			t.Fatalf("expected lead_notice to stay queued while lead is paused")
		}
		e.sql(`UPDATE users SET agent_paused_at = NULL WHERE id = ?`, f.runner.bot.UserID)
		e.ok(e.SweepReleases(ctx, f.fake.Now().Add(14*time.Minute)))
		e.ok(e.DB.Q().Get(ctx, &pendingNotice, `SELECT lead_notice FROM release_tags WHERE release_id = ?`, relPause.ID))
		if pendingNotice != "" {
			t.Fatalf("expected lead_notice cleared after delivery, got %q", pendingNotice)
		}
		if afterInputs := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE kind = ?`, jobReasonReleaseTag); afterInputs != beforeInputs+1 {
			t.Fatalf("expected 1 new release_tag input after unpause, got before=%d after=%d", beforeInputs, afterInputs)
		}

		// Undelivered lead notice expires after 24 hours and notifies project managers.
		relExpire, _ := f.plannedDoneRelease(t, "v1.8.0")
		must(e.RequestReleaseTag(ctx, f.leadKey, relExpire.ID, ReleaseTagInput{}))(t)
		e.sql(`UPDATE users SET agent_paused_at = ? WHERE id = ?`, pausedAt, f.runner.bot.UserID)
		must(e.StopReleaseTag(ctx, e.owner, relExpire.ID, StopReleaseTagInput{Note: "Still paused"}))(t)
		e.ok(e.SweepReleases(ctx, f.fake.Now().Add(25*time.Hour)))
		e.ok(e.DB.Q().Get(ctx, &pendingNotice, `SELECT lead_notice FROM release_tags WHERE release_id = ?`, relExpire.ID))
		if pendingNotice != "" {
			t.Fatalf("expected expired lead_notice cleared after 24h, got %q", pendingNotice)
		}
		if n := e.count(`SELECT COUNT(*) FROM events WHERE kind = 'release.tag_refused' AND field = 'lead_notice' AND old_value = 'v1.8.0' AND new_value = 'lead_notice_expired'`); n != 1 {
			t.Fatalf("expected 1 manager escalation event for expired lead notice, got %d", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM notifications n JOIN events ev ON ev.id = n.event_id WHERE n.user_id = ? AND ev.kind = 'release.tag_refused' AND ev.field = 'lead_notice' AND ev.old_value = 'v1.8.0'`, e.owner.UserID); n != 1 {
			t.Fatalf("expected manager inbox notification for expired lead notice, got %d", n)
		}
	})
}

func TestReleaseTagWaitsForCI(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := newReleaseTagFixture(t, e, 30)

		// 1. Called while CI runs -> waits, repeats return the same wait, then green announces
		// with the full 30-minute wait starting at announcement time (not request time).
		h1 := f.repo.BranchHead("main")
		s1 := f.repo.AddCheckSuite(h1, "in_progress", "")
		f.repo.AddCheckRun(s1, "ci", "in_progress", "", "")
		rel1, _ := f.plannedDoneRelease(t, "v1.0.0")
		reqAt := f.fake.Now()
		got1 := must(e.RequestReleaseTag(ctx, f.leadKey, rel1.ID, ReleaseTagInput{}))(t)
		if got1.State != releaseTagWaitingCI || got1.TagAt != 0 || !strings.Contains(got1.Note, "30-minute") {
			t.Fatalf("expected waiting_ci with 30-minute note, got %+v", got1)
		}
		// Visible on Release(), absent from NeedsYou until announced.
		view1 := must(e.Release(ctx, e.owner, rel1.ID))(t)
		if view1.Tag == nil || view1.Tag.State != releaseTagWaitingCI {
			t.Fatalf("expected release view tag waiting_ci, got %+v", view1.Tag)
		}
		needs := must(e.NeedsYou(ctx, e.owner, e.ws.ID))(t)
		for _, rn := range needs.Releases {
			if rn.ReleaseID == rel1.ID {
				t.Fatalf("did not expect waiting_ci release in NeedsYou, got %+v", rn)
			}
		}
		// Calling twice on the same commit keeps requested_at and stays one row.
		f.fake.Pass(5 * time.Minute)
		got1Again := must(e.RequestReleaseTag(ctx, f.leadKey, rel1.ID, ReleaseTagInput{}))(t)
		if got1Again.State != releaseTagWaitingCI || got1Again.RequestedAt != got1.RequestedAt || !strings.Contains(got1Again.Note, "Already waiting") {
			t.Fatalf("expected idempotent waiting_ci keeping requested_at, first=%+v second=%+v", got1, got1Again)
		}
		if n := e.count(`SELECT COUNT(*) FROM release_tag_waits WHERE release_id = ?`, rel1.ID); n != 1 {
			t.Fatalf("expected 1 wait row, got %d", n)
		}
		// Sweep while still pending leaves it waiting (and survives restart with state only in DB).
		e.ok(e.SweepReleases(ctx, f.fake.Now().Add(time.Minute)))
		if n := e.count(`SELECT COUNT(*) FROM release_tag_waits WHERE release_id = ?`, rel1.ID); n != 1 {
			t.Fatalf("expected wait row to remain while pending, got %d", n)
		}
		// CI turns green 10 minutes later; two concurrent sweeps announce exactly once with full 30m wait.
		f.fake.Pass(5 * time.Minute)
		f.repo.SetCheckSuite(s1, "completed", "success")
		f.repo.Build(h1, "SUCCESS")
		announceAt := f.fake.Now()
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			_ = e.SweepReleases(ctx, announceAt)
		}()
		go func() {
			defer wg.Done()
			_ = e.SweepReleases(ctx, announceAt)
		}()
		wg.Wait()
		if n := e.count(`SELECT COUNT(*) FROM release_tag_waits WHERE release_id = ?`, rel1.ID); n != 0 {
			t.Fatalf("expected wait row deleted on green CI, got %d", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM events WHERE kind = 'release.tag_announced' AND old_value IS NULL AND new_value LIKE 'v1.0.0@%'`); n != 1 {
			t.Fatalf("expected exactly 1 release.tag_announced event, got %d", n)
		}
		announced1 := must(e.Release(ctx, e.owner, rel1.ID))(t)
		wantTagAt := announceAt.Add(30 * time.Minute).UnixMilli()
		if announced1.Tag == nil || announced1.Tag.State != releaseTagAnnounced || announced1.Tag.TagAt != wantTagAt {
			t.Fatalf("expected announced with full 30m wait from announceAt=%d (reqAt=%d), got %+v", wantTagAt, reqAt.UnixMilli(), announced1.Tag)
		}
		needs = must(e.NeedsYou(ctx, e.owner, e.ws.ID))(t)
		foundAnn := false
		for _, rn := range needs.Releases {
			if rn.ReleaseID == rel1.ID && rn.Kind == releaseTagAnnounced {
				foundAnn = true
			}
		}
		if !foundAnn {
			t.Fatalf("expected announced tag in NeedsYou, got %+v", needs.Releases)
		}
		// Full wait passes -> tag is created on GitHub.
		f.fake.Pass(30 * time.Minute)
		e.ok(e.SweepReleases(ctx, f.fake.Now()))
		if f.repo.TagCommit("v1.0.0") != h1 {
			t.Fatalf("expected v1.0.0 tagged at %s, got %s", h1, f.repo.TagCommit("v1.0.0"))
		}

		// 2. Called while CI runs -> CI turns red -> cancelled and lead receives message.
		h2 := f.repo.Commit("main", "ada", "Will fail CI")
		s2 := f.repo.AddCheckSuite(h2, "in_progress", "")
		f.repo.AddCheckRun(s2, "ci", "in_progress", "", "")
		rel2, _ := f.plannedDoneRelease(t, "v1.1.0")
		got2 := must(e.RequestReleaseTag(ctx, f.leadKey, rel2.ID, ReleaseTagInput{}))(t)
		if got2.State != releaseTagWaitingCI {
			t.Fatalf("expected waiting_ci for rel2, got %+v", got2)
		}
		beforeInputs := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE kind = ?`, jobReasonReleaseTag)
		f.fake.Pass(2 * time.Minute)
		f.repo.SetCheckSuite(s2, "completed", "failure")
		f.repo.Build(h2, "FAILURE")
		e.ok(e.SweepReleases(ctx, f.fake.Now()))
		cancelled2 := must(e.Release(ctx, e.owner, rel2.ID))(t)
		if cancelled2.Tag == nil || cancelled2.Tag.State != releaseTagCancelled || cancelled2.Tag.EndReason != "ci_not_green" {
			t.Fatalf("expected cancelled(ci_not_green), got %+v", cancelled2.Tag)
		}
		if afterInputs := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE kind = ?`, jobReasonReleaseTag); afterInputs != beforeInputs+1 {
			t.Fatalf("expected lead woken on red CI, before=%d after=%d", beforeInputs, afterInputs)
		}

		// 3. New commit arrives on main while waiting -> cancelled(new_commit) and lead notified.
		h3 := f.repo.Commit("main", "ada", "Wait then move")
		s3 := f.repo.AddCheckSuite(h3, "in_progress", "")
		f.repo.AddCheckRun(s3, "ci", "in_progress", "", "")
		rel3, _ := f.plannedDoneRelease(t, "v1.2.0")
		must(e.RequestReleaseTag(ctx, f.leadKey, rel3.ID, ReleaseTagInput{}))(t)
		beforeInputs = e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE kind = ?`, jobReasonReleaseTag)
		f.repo.Commit("main", "ada", "Moved main")
		f.fake.Pass(time.Minute)
		e.ok(e.SweepReleases(ctx, f.fake.Now()))
		cancelled3 := must(e.Release(ctx, e.owner, rel3.ID))(t)
		if cancelled3.Tag == nil || cancelled3.Tag.State != releaseTagCancelled || cancelled3.Tag.EndReason != "new_commit" {
			t.Fatalf("expected cancelled(new_commit), got %+v", cancelled3.Tag)
		}
		if afterInputs := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE kind = ?`, jobReasonReleaseTag); afterInputs != beforeInputs+1 {
			t.Fatalf("expected lead woken on new_commit, before=%d after=%d", beforeInputs, afterInputs)
		}

		// 4. Issue reopened while waiting cancels immediately and notifies lead.
		h4 := f.repo.BranchHead("main")
		s4 := f.repo.AddCheckSuite(h4, "in_progress", "")
		f.repo.AddCheckRun(s4, "ci", "in_progress", "", "")
		rel4, is4 := f.plannedDoneRelease(t, "v1.3.0")
		must(e.RequestReleaseTag(ctx, f.leadKey, rel4.ID, ReleaseTagInput{}))(t)
		beforeInputs = e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE kind = ?`, jobReasonReleaseTag)
		must(e.UpdateIssue(ctx, e.owner, is4.ID, IssueInput{StatusID: ptr(e.p.status("Todo"))}))(t)
		cancelled4 := must(e.Release(ctx, e.owner, rel4.ID))(t)
		if cancelled4.Tag == nil || cancelled4.Tag.State != releaseTagCancelled || cancelled4.Tag.EndReason != "issue_reopened" {
			t.Fatalf("expected cancelled(issue_reopened), got %+v", cancelled4.Tag)
		}
		if afterInputs := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE kind = ?`, jobReasonReleaseTag); afterInputs != beforeInputs+1 {
			t.Fatalf("expected lead woken on issue_reopened, before=%d after=%d", beforeInputs, afterInputs)
		}

		// 5. Person can stop a waiting request with a note to the lead.
		rel5, _ := f.plannedDoneRelease(t, "v1.4.0")
		must(e.RequestReleaseTag(ctx, f.leadKey, rel5.ID, ReleaseTagInput{}))(t)
		beforeInputs = e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE kind = ?`, jobReasonReleaseTag)
		stopped5 := must(e.StopReleaseTag(ctx, e.owner, rel5.ID, StopReleaseTagInput{Note: "Wait for docs"}))(t)
		if stopped5.State != releaseTagStopped || stopped5.EndNote != "Wait for docs" {
			t.Fatalf("expected stopped waiting_ci with note, got %+v", stopped5)
		}
		if afterInputs := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE kind = ?`, jobReasonReleaseTag); afterInputs != beforeInputs+1 {
			t.Fatalf("expected lead woken on stop, before=%d after=%d", beforeInputs, afterInputs)
		}

		// 6. Calling again once CI turns red clears the wait row and returns ci_not_green.
		rel6, _ := f.plannedDoneRelease(t, "v1.5.0")
		must(e.RequestReleaseTag(ctx, f.leadKey, rel6.ID, ReleaseTagInput{}))(t)
		f.repo.SetCheckSuite(s4, "completed", "failure")
		f.repo.Build(h4, "FAILURE")
		e.refused(skip(e.RequestReleaseTag(ctx, f.leadKey, rel6.ID, ReleaseTagInput{})), "ci_not_green")
		if n := e.count(`SELECT COUNT(*) FROM release_tag_waits WHERE release_id = ?`, rel6.ID); n != 0 {
			t.Fatalf("expected wait row cleared after ci_not_green retry, got %d", n)
		}

		// 7. Turning agents.release off cancels the wait without waking the lead.
		h7 := f.repo.Commit("main", "ada", "Setting off")
		s7 := f.repo.AddCheckSuite(h7, "in_progress", "")
		f.repo.AddCheckRun(s7, "ci", "in_progress", "", "")
		rel7, _ := f.plannedDoneRelease(t, "v1.6.0")
		must(e.RequestReleaseTag(ctx, f.leadKey, rel7.ID, ReleaseTagInput{}))(t)
		beforeInputs = e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE kind = ?`, jobReasonReleaseTag)
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsRelease: ptr(releaseWhoPerson)}))(t)
		cancelled7 := must(e.Release(ctx, e.owner, rel7.ID))(t)
		if cancelled7.Tag == nil || cancelled7.Tag.State != releaseTagCancelled || cancelled7.Tag.EndReason != "setting_off" {
			t.Fatalf("expected cancelled(setting_off), got %+v", cancelled7.Tag)
		}
		if afterInputs := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE kind = ?`, jobReasonReleaseTag); afterInputs != beforeInputs {
			t.Fatalf("did not expect lead woken on setting_off, before=%d after=%d", beforeInputs, afterInputs)
		}
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsRelease: ptr(releaseWhoTopAgent), AgentsReleaseMinutes: ptr(int64(0))}))(t)

		// 8. With wait_minutes == 0, green CI announces and tags immediately.
		rel8, _ := f.plannedDoneRelease(t, "v1.7.0")
		got8 := must(e.RequestReleaseTag(ctx, f.leadKey, rel8.ID, ReleaseTagInput{}))(t)
		if got8.State != releaseTagWaitingCI || !strings.Contains(got8.Note, "create the tag automatically") {
			t.Fatalf("expected waiting_ci note for 0m wait, got %+v", got8)
		}
		f.repo.SetCheckSuite(s7, "completed", "success")
		f.repo.Build(h7, "SUCCESS")
		f.fake.Pass(time.Minute)
		e.ok(e.SweepReleases(ctx, f.fake.Now()))
		if f.repo.TagCommit("v1.7.0") != h7 {
			t.Fatalf("expected v1.7.0 tagged immediately with 0m wait, got %s", f.repo.TagCommit("v1.7.0"))
		}

		// 9. Stuck pending CI times out after 24 hours and notifies the lead.
		h9 := f.repo.Commit("main", "ada", "Stuck CI")
		s9 := f.repo.AddCheckSuite(h9, "in_progress", "")
		f.repo.AddCheckRun(s9, "ci", "in_progress", "", "")
		rel9, _ := f.plannedDoneRelease(t, "v1.8.0")
		must(e.RequestReleaseTag(ctx, f.leadKey, rel9.ID, ReleaseTagInput{}))(t)
		beforeInputs = e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE kind = ?`, jobReasonReleaseTag)
		f.fake.Pass(24*time.Hour + time.Minute)
		e.ok(e.SweepReleases(ctx, f.fake.Now()))
		cancelled9 := must(e.Release(ctx, e.owner, rel9.ID))(t)
		if cancelled9.Tag == nil || cancelled9.Tag.State != releaseTagCancelled || cancelled9.Tag.EndReason != "ci_not_green" || !strings.Contains(cancelled9.Tag.EndNote, "24 hours") {
			t.Fatalf("expected cancelled(ci_not_green, 24h), got %+v", cancelled9.Tag)
		}
		if afterInputs := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE kind = ?`, jobReasonReleaseTag); afterInputs != beforeInputs+1 {
			t.Fatalf("expected lead woken on 24h timeout, before=%d after=%d", beforeInputs, afterInputs)
		}

		// 10. Suites completed/success while the build rollup is still PENDING keeps waiting,
		// and announces once the rollup turns SUCCESS.
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsReleaseMinutes: ptr(int64(30))}))(t)
		baseClient := f.fake.Client()
		h10 := f.repo.Commit("main", "ada", "Lagging rollup")
		s10 := f.repo.AddCheckSuite(h10, "in_progress", "")
		f.repo.AddCheckRun(s10, "ci", "in_progress", "", "")
		rel10, _ := f.plannedDoneRelease(t, "v1.9.0")
		must(e.RequestReleaseTag(ctx, f.leadKey, rel10.ID, ReleaseTagInput{}))(t)
		f.repo.SetCheckSuite(s10, "completed", "success")
		f.repo.Build(h10, "PENDING")
		f.fake.Pass(time.Minute)
		e.ok(e.SweepReleases(ctx, f.fake.Now()))
		still10 := must(e.Release(ctx, e.owner, rel10.ID))(t)
		if still10.Tag == nil || still10.Tag.State != releaseTagWaitingCI {
			t.Fatalf("expected waiting_ci while rollup is PENDING, got %+v", still10.Tag)
		}
		// Failed Builds request also keeps waiting instead of cancelling.
		e.HTTP = &http.Client{Transport: failGraphQLTransport{base: baseClient.Transport, op: "query Builds(", status: http.StatusInternalServerError}}
		e.dropGitClient(f.accountID)
		f.repo.Build(h10, "SUCCESS")
		f.fake.Pass(time.Minute)
		e.ok(e.SweepReleases(ctx, f.fake.Now()))
		still10b := must(e.Release(ctx, e.owner, rel10.ID))(t)
		if still10b.Tag == nil || still10b.Tag.State != releaseTagWaitingCI {
			t.Fatalf("expected waiting_ci when Builds fails, got %+v", still10b.Tag)
		}
		e.HTTP = baseClient
		e.dropGitClient(f.accountID)
		f.fake.Pass(time.Minute)
		e.ok(e.SweepReleases(ctx, f.fake.Now()))
		announced10 := must(e.Release(ctx, e.owner, rel10.ID))(t)
		if announced10.Tag == nil || announced10.Tag.State != releaseTagAnnounced {
			t.Fatalf("expected announced once Builds succeeds, got %+v", announced10.Tag)
		}
		must(e.StopReleaseTag(ctx, e.owner, rel10.ID, StopReleaseTagInput{}))(t)

		// 10b. RequestReleaseTag called while suites are completed/success and the rollup is
		// PENDING answers waiting_ci; repeating in PENDING or when Builds fails keeps the
		// existing row and requested_at; once SUCCESS arrives the sweep announces it.
		h10b := f.repo.Commit("main", "ada", "Request while rollup pending")
		s10b := f.repo.AddCheckSuite(h10b, "completed", "success")
		f.repo.AddCheckRun(s10b, "ci", "completed", "success", "")
		f.repo.Build(h10b, "PENDING")
		rel10b, _ := f.plannedDoneRelease(t, "v1.9.1")
		got10b := must(e.RequestReleaseTag(ctx, f.leadKey, rel10b.ID, ReleaseTagInput{}))(t)
		if got10b.State != releaseTagWaitingCI || got10b.TagAt != 0 || !strings.Contains(got10b.Note, "30-minute") {
			t.Fatalf("expected waiting_ci on first call with pending rollup, got %+v", got10b)
		}
		f.fake.Pass(2 * time.Minute)
		got10bAgain := must(e.RequestReleaseTag(ctx, f.leadKey, rel10b.ID, ReleaseTagInput{}))(t)
		if got10bAgain.State != releaseTagWaitingCI || got10bAgain.RequestedAt != got10b.RequestedAt || !strings.Contains(got10bAgain.Note, "Already waiting") {
			t.Fatalf("expected idempotent waiting_ci on pending rollup, first=%+v second=%+v", got10b, got10bAgain)
		}
		if n := e.count(`SELECT COUNT(*) FROM release_tag_waits WHERE release_id = ?`, rel10b.ID); n != 1 {
			t.Fatalf("expected 1 wait row after repeat on pending rollup, got %d", n)
		}
		e.HTTP = &http.Client{Transport: failGraphQLTransport{base: baseClient.Transport, op: "query Builds(", status: http.StatusInternalServerError}}
		e.dropGitClient(f.accountID)
		f.fake.Pass(2 * time.Minute)
		got10bErr := must(e.RequestReleaseTag(ctx, f.leadKey, rel10b.ID, ReleaseTagInput{}))(t)
		if got10bErr.State != releaseTagWaitingCI || got10bErr.RequestedAt != got10b.RequestedAt || !strings.Contains(got10bErr.Note, "Already waiting") {
			t.Fatalf("expected existing wait kept when Builds fails, first=%+v second=%+v", got10b, got10bErr)
		}
		if n := e.count(`SELECT COUNT(*) FROM release_tag_waits WHERE release_id = ?`, rel10b.ID); n != 1 {
			t.Fatalf("expected 1 wait row when Builds fails, got %d", n)
		}
		e.HTTP = baseClient
		e.dropGitClient(f.accountID)
		f.repo.Build(h10b, "SUCCESS")
		f.fake.Pass(time.Minute)
		e.ok(e.SweepReleases(ctx, f.fake.Now()))
		announced10b := must(e.Release(ctx, e.owner, rel10b.ID))(t)
		if announced10b.Tag == nil || announced10b.Tag.State != releaseTagAnnounced {
			t.Fatalf("expected announced after rollup turns SUCCESS, got %+v", announced10b.Tag)
		}
		must(e.StopReleaseTag(ctx, e.owner, rel10b.ID, StopReleaseTagInput{}))(t)

		// 10c. Suites completed/success with rollup FAILURE refuses with ci_not_green
		// (both on a first call and while waiting, clearing the wait row).
		h10c := f.repo.Commit("main", "ada", "Request while rollup failed")
		s10c := f.repo.AddCheckSuite(h10c, "completed", "success")
		f.repo.AddCheckRun(s10c, "ci", "completed", "success", "")
		f.repo.Build(h10c, "FAILURE")
		rel10c, _ := f.plannedDoneRelease(t, "v1.9.2")
		e.refused(skip(e.RequestReleaseTag(ctx, f.leadKey, rel10c.ID, ReleaseTagInput{})), "ci_not_green")
		if n := e.count(`SELECT COUNT(*) FROM release_tag_waits WHERE release_id = ?`, rel10c.ID); n != 0 {
			t.Fatalf("expected no wait row on failed rollup, got %d", n)
		}
		f.repo.Build(h10c, "PENDING")
		must(e.RequestReleaseTag(ctx, f.leadKey, rel10c.ID, ReleaseTagInput{}))(t)
		f.repo.Build(h10c, "FAILURE")
		e.refused(skip(e.RequestReleaseTag(ctx, f.leadKey, rel10c.ID, ReleaseTagInput{})), "ci_not_green")
		if n := e.count(`SELECT COUNT(*) FROM release_tag_waits WHERE release_id = ?`, rel10c.ID); n != 0 {
			t.Fatalf("expected wait row cleared on failed rollup, got %d", n)
		}

		// 11. Commit-status-only commit: a failed CommitStatus request does not cancel as missing CI.
		h11 := f.repo.Commit("main", "ada", "Commit status only")
		f.repo.SetCommitStatus(h11, "pending")
		rel11, _ := f.plannedDoneRelease(t, "v1.10.0")
		got11 := must(e.RequestReleaseTag(ctx, f.leadKey, rel11.ID, ReleaseTagInput{}))(t)
		if got11.State != releaseTagWaitingCI {
			t.Fatalf("expected waiting_ci for pending commit status, got %+v", got11)
		}
		e.HTTP = &http.Client{Transport: failPathTransport{base: baseClient.Transport, sub: "/status", suffix: true, status: http.StatusInternalServerError}}
		e.dropGitClient(f.accountID)
		f.fake.Pass(time.Minute)
		e.ok(e.SweepReleases(ctx, f.fake.Now()))
		still11 := must(e.Release(ctx, e.owner, rel11.ID))(t)
		if still11.Tag == nil || still11.Tag.State != releaseTagWaitingCI {
			t.Fatalf("expected waiting_ci when CommitStatus fails, got %+v", still11.Tag)
		}
		e.HTTP = baseClient
		e.dropGitClient(f.accountID)
		f.repo.SetCommitStatus(h11, "success")
		f.repo.Build(h11, "SUCCESS")
		f.fake.Pass(time.Minute)
		e.ok(e.SweepReleases(ctx, f.fake.Now()))
		announced11 := must(e.Release(ctx, e.owner, rel11.ID))(t)
		if announced11.Tag == nil || announced11.Tag.State != releaseTagAnnounced {
			t.Fatalf("expected announced once CommitStatus succeeds, got %+v", announced11.Tag)
		}
		must(e.StopReleaseTag(ctx, e.owner, rel11.ID, StopReleaseTagInput{}))(t)

		// 12. Repeated GitHub read errors (Tags) time out after 24 hours and notify the lead.
		h12 := f.repo.Commit("main", "ada", "Unreadable GitHub")
		s12 := f.repo.AddCheckSuite(h12, "in_progress", "")
		f.repo.AddCheckRun(s12, "ci", "in_progress", "", "")
		rel12, _ := f.plannedDoneRelease(t, "v1.11.0")
		must(e.RequestReleaseTag(ctx, f.leadKey, rel12.ID, ReleaseTagInput{}))(t)
		e.HTTP = &http.Client{Transport: failPathTransport{base: baseClient.Transport, sub: "/tags", suffix: true, status: http.StatusInternalServerError}}
		e.dropGitClient(f.accountID)
		f.fake.Pass(time.Hour)
		e.ok(e.SweepReleases(ctx, f.fake.Now()))
		still12 := must(e.Release(ctx, e.owner, rel12.ID))(t)
		if still12.Tag == nil || still12.Tag.State != releaseTagWaitingCI {
			t.Fatalf("expected waiting_ci before 24h on Tags error, got %+v", still12.Tag)
		}
		beforeInputs = e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE kind = ?`, jobReasonReleaseTag)
		f.fake.Pass(23*time.Hour + time.Minute)
		e.ok(e.SweepReleases(ctx, f.fake.Now()))
		cancelled12 := must(e.Release(ctx, e.owner, rel12.ID))(t)
		if cancelled12.Tag == nil || cancelled12.Tag.State != releaseTagCancelled || cancelled12.Tag.EndReason != "github_unreachable" || !strings.Contains(cancelled12.Tag.EndNote, "24 hours") {
			t.Fatalf("expected cancelled(github_unreachable, 24h), got %+v", cancelled12.Tag)
		}
		if afterInputs := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE kind = ?`, jobReasonReleaseTag); afterInputs != beforeInputs+1 {
			t.Fatalf("expected lead woken on 24h unreachable timeout, before=%d after=%d", beforeInputs, afterInputs)
		}
		e.HTTP = baseClient
		e.dropGitClient(f.accountID)

		// 13. Removed GitHub account (account_id = NULL) cancels immediately with not_connected and notifies lead.
		h13 := f.repo.Commit("main", "ada", "Account removed")
		s13 := f.repo.AddCheckSuite(h13, "in_progress", "")
		f.repo.AddCheckRun(s13, "ci", "in_progress", "", "")
		rel13, _ := f.plannedDoneRelease(t, "v1.12.0")
		must(e.RequestReleaseTag(ctx, f.leadKey, rel13.ID, ReleaseTagInput{}))(t)
		var repoID, projectRepoID string
		e.ok(e.DB.Q().Get(ctx, &repoID, `SELECT id FROM git_repos LIMIT 1`))
		e.ok(e.DB.Q().Get(ctx, &projectRepoID, `SELECT id FROM project_repos WHERE project_id = ? AND repo_id = ?`, e.p.ID, repoID))
		beforeInputs = e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE kind = ?`, jobReasonReleaseTag)
		e.sql(`UPDATE git_repos SET account_id = NULL WHERE id = ?`, repoID)
		f.fake.Pass(time.Minute)
		e.ok(e.SweepReleases(ctx, f.fake.Now()))
		cancelled13 := must(e.Release(ctx, e.owner, rel13.ID))(t)
		if cancelled13.Tag == nil || cancelled13.Tag.State != releaseTagCancelled || cancelled13.Tag.EndReason != "not_connected" {
			t.Fatalf("expected cancelled(not_connected) when account_id is NULL, got %+v", cancelled13.Tag)
		}
		if afterInputs := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE kind = ?`, jobReasonReleaseTag); afterInputs != beforeInputs+1 {
			t.Fatalf("expected lead woken when account_id is NULL, before=%d after=%d", beforeInputs, afterInputs)
		}
		e.sql(`UPDATE git_repos SET account_id = ? WHERE id = ?`, f.accountID, repoID)

		// 14. Disconnecting the repository from the project cancels with not_connected even when CI turns green.
		h14 := f.repo.Commit("main", "ada", "Repo disconnected")
		s14 := f.repo.AddCheckSuite(h14, "in_progress", "")
		f.repo.AddCheckRun(s14, "ci", "in_progress", "", "")
		rel14, _ := f.plannedDoneRelease(t, "v1.13.0")
		must(e.RequestReleaseTag(ctx, f.leadKey, rel14.ID, ReleaseTagInput{}))(t)
		beforeInputs = e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE kind = ?`, jobReasonReleaseTag)
		e.ok(e.DisconnectProjectRepo(ctx, e.owner, projectRepoID))
		f.repo.SetCheckSuite(s14, "completed", "success")
		f.repo.Build(h14, "SUCCESS")
		f.fake.Pass(time.Minute)
		e.ok(e.SweepReleases(ctx, f.fake.Now()))
		cancelled14 := must(e.Release(ctx, e.owner, rel14.ID))(t)
		if cancelled14.Tag == nil || cancelled14.Tag.State != releaseTagCancelled || cancelled14.Tag.EndReason != "not_connected" {
			t.Fatalf("expected cancelled(not_connected) after DisconnectProjectRepo, got %+v", cancelled14.Tag)
		}
		if f.repo.TagCommit("v1.13.0") != "" {
			t.Fatalf("did not expect tag v1.13.0 created after DisconnectProjectRepo")
		}
		if afterInputs := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE kind = ?`, jobReasonReleaseTag); afterInputs != beforeInputs+1 {
			t.Fatalf("expected lead woken after DisconnectProjectRepo, before=%d after=%d", beforeInputs, afterInputs)
		}
	})
}

func TestReleaseAnnouncementCancelledWhenRepoDisconnected(t *testing.T) {
	t.Run("check_announced", func(t *testing.T) {
		each(t, func(t *testing.T, e *env) {
			ctx := t.Context()
			f := newReleaseTagFixture(t, e, 30)
			f.markHeadGreen(f.repo.BranchHead("main"))

			rel, _ := f.plannedDoneRelease(t, "v1.0.0")
			must(e.RequestReleaseTag(ctx, f.leadKey, rel.ID, ReleaseTagInput{}))(t)

			var projectRepoID string
			e.ok(e.DB.Q().Get(ctx, &projectRepoID, `SELECT id FROM project_repos WHERE project_id = ?`, e.p.ID))
			beforeInputs := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE kind = ?`, jobReasonReleaseTag)

			e.ok(e.DisconnectProjectRepo(ctx, e.owner, projectRepoID))
			// Before tag_at, SweepReleases runs checkAnnouncedReleaseTag.
			f.fake.Pass(time.Minute)
			e.ok(e.SweepReleases(ctx, f.fake.Now()))

			got := must(e.Release(ctx, e.owner, rel.ID))(t)
			if got.Tag == nil || got.Tag.State != releaseTagCancelled || got.Tag.EndReason != "not_connected" {
				t.Fatalf("expected cancelled(not_connected) from checkAnnouncedReleaseTag, got %+v", got.Tag)
			}
			if f.repo.TagCommit("v1.0.0") != "" || f.repo.TagCreateCount() != 0 || f.repo.RefCreateCount() != 0 {
				t.Fatalf("expected no tag created after disconnect, commit=%q tags=%d refs=%d", f.repo.TagCommit("v1.0.0"), f.repo.TagCreateCount(), f.repo.RefCreateCount())
			}
			if afterInputs := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE kind = ?`, jobReasonReleaseTag); afterInputs != beforeInputs+1 {
				t.Fatalf("expected lead woken after disconnect, before=%d after=%d", beforeInputs, afterInputs)
			}
		})
	})

	t.Run("execute", func(t *testing.T) {
		each(t, func(t *testing.T, e *env) {
			ctx := t.Context()
			f := newReleaseTagFixture(t, e, 30)
			f.markHeadGreen(f.repo.BranchHead("main"))

			rel, _ := f.plannedDoneRelease(t, "v1.0.0")
			must(e.RequestReleaseTag(ctx, f.leadKey, rel.ID, ReleaseTagInput{}))(t)

			var projectRepoID string
			e.ok(e.DB.Q().Get(ctx, &projectRepoID, `SELECT id FROM project_repos WHERE project_id = ?`, e.p.ID))
			beforeInputs := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE kind = ?`, jobReasonReleaseTag)

			e.ok(e.DisconnectProjectRepo(ctx, e.owner, projectRepoID))
			// Past tag_at without an earlier sweep, SweepReleases runs executeReleaseTag directly.
			f.fake.Pass(31 * time.Minute)
			e.ok(e.SweepReleases(ctx, f.fake.Now()))

			got := must(e.Release(ctx, e.owner, rel.ID))(t)
			if got.Tag == nil || got.Tag.State != releaseTagCancelled || got.Tag.EndReason != "not_connected" {
				t.Fatalf("expected cancelled(not_connected) from executeReleaseTag, got %+v", got.Tag)
			}
			if f.repo.TagCommit("v1.0.0") != "" || f.repo.TagCreateCount() != 0 || f.repo.RefCreateCount() != 0 {
				t.Fatalf("expected no tag created after disconnect, commit=%q tags=%d refs=%d", f.repo.TagCommit("v1.0.0"), f.repo.TagCreateCount(), f.repo.RefCreateCount())
			}
			if afterInputs := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE kind = ?`, jobReasonReleaseTag); afterInputs != beforeInputs+1 {
				t.Fatalf("expected lead woken after disconnect, before=%d after=%d", beforeInputs, afterInputs)
			}
		})
	})
}

func TestReleaseAnnouncementCancelledWhenAccountRemoved(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := newReleaseTagFixture(t, e, 30)
		f.markHeadGreen(f.repo.BranchHead("main"))

		rel, _ := f.plannedDoneRelease(t, "v1.0.0")
		must(e.RequestReleaseTag(ctx, f.leadKey, rel.ID, ReleaseTagInput{}))(t)

		beforeInputs := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE kind = ?`, jobReasonReleaseTag)

		e.ok(e.DeleteGitAccount(ctx, e.owner, f.accountID))
		// Before tag_at, SweepReleases runs checkAnnouncedReleaseTag.
		f.fake.Pass(time.Minute)
		e.ok(e.SweepReleases(ctx, f.fake.Now()))

		got := must(e.Release(ctx, e.owner, rel.ID))(t)
		if got.Tag == nil || got.Tag.State != releaseTagCancelled || got.Tag.EndReason != "not_connected" || got.Tag.EndNote != "The repository has no connected GitHub App" {
			t.Fatalf("expected cancelled(not_connected, no GitHub App) from checkAnnouncedReleaseTag, got %+v", got.Tag)
		}
		if f.repo.TagCommit("v1.0.0") != "" || f.repo.TagCreateCount() != 0 || f.repo.RefCreateCount() != 0 {
			t.Fatalf("expected no tag created after account removal, commit=%q tags=%d refs=%d", f.repo.TagCommit("v1.0.0"), f.repo.TagCreateCount(), f.repo.RefCreateCount())
		}
		if afterInputs := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE kind = ?`, jobReasonReleaseTag); afterInputs != beforeInputs+1 {
			t.Fatalf("expected lead woken after account removal, before=%d after=%d", beforeInputs, afterInputs)
		}
	})
}

type failGraphQLTransport struct {
	base   http.RoundTripper
	op     string
	status int
}

func (rt failGraphQLTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method == http.MethodPost && strings.HasSuffix(req.URL.Path, "/graphql") && req.Body != nil {
		body, err := io.ReadAll(req.Body)
		_ = req.Body.Close()
		req.Body = io.NopCloser(bytes.NewReader(body))
		if err == nil && strings.Contains(string(body), rt.op) {
			return &http.Response{
				StatusCode: rt.status,
				Status:     http.StatusText(rt.status),
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body:       http.NoBody,
				Request:    req,
			}, nil
		}
	}
	return rt.base.RoundTrip(req)
}

func TestCancelledSuiteSupersededReleaseTag(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := newReleaseTagFixture(t, e, 30)
		baseClient := e.HTTP

		// 1. Canceled suite covered by newer passing run of same workflow announces tag.
		hCov := f.repo.Commit("main", "ada", "Covered cancelled release")
		s1 := f.repo.AddCheckSuite(hCov, "completed", "cancelled")
		f.repo.AddCheckRun(s1, "CI", "completed", "cancelled", "")
		f.repo.AddWorkflowRunFor(s1, 10, "CI", "push", "main", hCov, "completed", "cancelled")
		s2 := f.repo.AddCheckSuite(hCov, "completed", "success")
		f.repo.AddCheckRun(s2, "CI", "completed", "success", "")
		f.repo.AddWorkflowRunFor(s2, 10, "CI", "push", "main", hCov, "completed", "success")
		f.repo.Build(hCov, "SUCCESS")
		relCov, _ := f.plannedDoneRelease(t, "v2.0.0")
		gotCov := must(e.RequestReleaseTag(ctx, f.leadKey, relCov.ID, ReleaseTagInput{}))(t)
		if gotCov.State != releaseTagAnnounced {
			t.Fatalf("expected announced when canceled suite is superseded, got %+v", gotCov)
		}
		must(e.StopReleaseTag(ctx, e.owner, relCov.ID, StopReleaseTagInput{}))(t)

		// 2. Canceled suite beside newer passing run of a DIFFERENT workflow is refused as ci_not_green.
		hDiff := f.repo.Commit("main", "ada", "Different workflow release")
		sd1 := f.repo.AddCheckSuite(hDiff, "completed", "cancelled")
		f.repo.AddCheckRun(sd1, "CI", "completed", "cancelled", "")
		f.repo.AddWorkflowRunFor(sd1, 10, "CI", "push", "main", hDiff, "completed", "cancelled")
		sd2 := f.repo.AddCheckSuite(hDiff, "completed", "success")
		f.repo.AddCheckRun(sd2, "CI", "completed", "success", "")
		f.repo.AddWorkflowRunFor(sd2, 20, "CI", "push", "main", hDiff, "completed", "success")
		f.repo.Build(hDiff, "SUCCESS")
		relDiff, _ := f.plannedDoneRelease(t, "v2.0.1")
		e.refused(skip(e.RequestReleaseTag(ctx, f.leadKey, relDiff.ID, ReleaseTagInput{})), "ci_not_green")

		// 3. Covered canceled suite of workflow A while workflow B is still running waits instead of failing.
		hWait := f.repo.Commit("main", "ada", "Covered plus pending release")
		sw1 := f.repo.AddCheckSuite(hWait, "completed", "cancelled")
		f.repo.AddCheckRun(sw1, "Guard", "completed", "cancelled", "")
		f.repo.AddWorkflowRunFor(sw1, 10, "Guard", "push", "main", hWait, "completed", "cancelled")
		sw2 := f.repo.AddCheckSuite(hWait, "completed", "success")
		f.repo.AddCheckRun(sw2, "Guard", "completed", "success", "")
		f.repo.AddWorkflowRunFor(sw2, 10, "Guard", "push", "main", hWait, "completed", "success")
		sw3 := f.repo.AddCheckSuite(hWait, "in_progress", "")
		f.repo.AddCheckRun(sw3, "CI", "in_progress", "", "")
		f.repo.AddWorkflowRunFor(sw3, 20, "CI", "push", "main", hWait, "in_progress", "")
		f.repo.Build(hWait, "PENDING")
		relWait, _ := f.plannedDoneRelease(t, "v2.0.2")
		gotWait := must(e.RequestReleaseTag(ctx, f.leadKey, relWait.ID, ReleaseTagInput{}))(t)
		if gotWait.State != releaseTagWaitingCI {
			t.Fatalf("expected waiting_ci when canceled suite is covered and another workflow runs, got %+v", gotWait)
		}

		// 4. Transient 500 on /actions/runs returns ci_unknown (not ci_not_green) and preserves waiting_ci during sweep.
		e.HTTP = &http.Client{Transport: failingPathTransport{base: baseClient.Transport, substr: "/actions/runs", status: http.StatusInternalServerError}}
		e.dropGitClient(f.accountID)
		f.repo.SetCheckSuite(sw3, "completed", "success")
		f.repo.Build(hWait, "SUCCESS")
		f.fake.Pass(time.Minute)
		e.ok(e.SweepReleases(ctx, f.fake.Now()))
		stillWait := must(e.Release(ctx, e.owner, relWait.ID))(t)
		if stillWait.Tag == nil || stillWait.Tag.State != releaseTagWaitingCI {
			t.Fatalf("expected waiting_ci preserved on transient /actions/runs error, got %+v", stillWait.Tag)
		}
		e.refused(skip(e.RequestReleaseTag(ctx, f.leadKey, relWait.ID, ReleaseTagInput{})), "ci_unknown")
		e.HTTP = baseClient
		e.dropGitClient(f.accountID)

		// 5. Once /actions/runs recovers, SweepReleases announces the tag.
		f.fake.Pass(time.Minute)
		e.ok(e.SweepReleases(ctx, f.fake.Now()))
		announced := must(e.Release(ctx, e.owner, relWait.ID))(t)
		if announced.Tag == nil || announced.Tag.State != releaseTagAnnounced {
			t.Fatalf("expected announced once /actions/runs recovers, got %+v", announced.Tag)
		}
	})
}
