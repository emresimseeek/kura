package service

import (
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
			e.refused(skip(e.RequestReleaseTag(ctx, f.leadKey, rel.ID, ReleaseTagInput{})), "ci_pending")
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
		otherPaired := must(e.PairRunner(ctx, PairRunnerInput{Code: otherCode.Code, Name: "OtherBox", Platform: "darwin/arm64", Version: "2.2.0"}, "192.0.2.9"))(t)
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
