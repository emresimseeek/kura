package service

import (
	"strings"
	"testing"

	"github.com/emresimseeek/kura/internal/github/githubtest"
	"github.com/emresimseeek/kura/internal/store"
)

// takeJob hands out the only waiting job to a runner of the given version and reports it running,
// beside the jobs that run already.
func (f *runnerFixture) takeJob(version string) RunnerJob {
	f.t.Helper()
	var running []RunnerRunningRef
	var rows []struct {
		ID      string `db:"id"`
		Attempt int64  `db:"attempt"`
	}
	f.ok(f.DB.Q().Select(f.t.Context(), &rows, `SELECT id, attempt FROM agent_jobs WHERE state = 'running'`))
	for _, r := range rows {
		running = append(running, RunnerRunningRef{Job: r.ID, Attempt: r.Attempt})
	}
	out := f.pollAs(version, running, 2)
	if len(out.Jobs) != 1 {
		var waiting []string
		f.ok(f.DB.Q().Select(f.t.Context(), &waiting, `SELECT reason || ': ' || state || ' ' || detail FROM agent_jobs`))
		f.t.Fatalf("expected 1 handed job, got %d, jobs: %q", len(out.Jobs), waiting)
	}
	f.pollAs(version, append(running, RunnerRunningRef{Job: out.Jobs[0].ID, Attempt: out.Jobs[0].Attempt}), 0)
	return out.Jobs[0]
}

func (f *runnerFixture) pollAs(version string, running []RunnerRunningRef, free int) RunnerPollOutput {
	f.t.Helper()
	return must(f.PollRunner(f.t.Context(), f.ra, RunnerPollInput{
		Instance: "inst-1", Version: version, Platform: "linux/amd64",
		Programs: map[string]RunnerProgram{"codex": {Version: "1.0", SignedIn: true}},
		Running:  running, Free: free,
	}))(f.t)
}

// endJob reports the session of a job, takes its waiting inputs and ends it.
func (f *runnerFixture) endJob(rj RunnerJob, session string) {
	f.t.Helper()
	ctx := f.t.Context()
	f.ok(f.RunnerSession(ctx, f.ra, rj.ID, RunnerSessionInput{Attempt: rj.Attempt, Session: session}))
	var ids []string
	f.ok(f.DB.Q().Select(ctx, &ids, `SELECT id FROM agent_job_inputs WHERE job_id = ? AND sent_at IS NOT NULL AND delivered_at IS NULL`, rj.ID))
	if len(ids) > 0 {
		f.ok(f.RunnerInputs(ctx, f.ra, rj.ID, RunnerInputsAck{Attempt: &rj.Attempt, Delivered: ids}))
	}
	f.ok(f.RunnerEnd(ctx, f.ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: "done"}))
}

// queue adds a further job on the issue, as a rule or a person would.
func (f *runnerFixture) queue(issueID, reason string) {
	f.t.Helper()
	f.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, ignores_blockers, state, attempt, detail, created_at)
		VALUES (?, ?, ?, ?, ?, 'codex', ?, TRUE, 'queued', 0, '', ?)`,
		store.NewID(), f.bot.UserID, issueID, f.p.ID, f.runner.ID, reason, f.clock().UnixMilli())
}

// fromConfined is a message of a job that works on text from outside.
func (f *runnerFixture) fromConfined(jobID string) {
	f.t.Helper()
	f.sql(`INSERT INTO agent_job_inputs (id, job_id, kind, body, outside, outside_job, created_at)
		VALUES (?, ?, 'agent_message', 'from outside', TRUE, TRUE, ?)`, store.NewID(), jobID, f.clock().UnixMilli())
}

func TestOwnHomeForOutsideJobs(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		f := e.runnerSetup("Box", worksForMembers)

		is := e.issue("Widget", IssueInput{AssigneeID: &f.bot.UserID})
		first := f.takeJob("2.7.1")
		if first.OwnHome {
			t.Fatal("a job on text of the team got a home of its own")
		}
		f.endJob(first, "shared-session")

		// The job becomes narrowed: its session cannot be the one in the home of the project.
		f.queue(is.ID, "ci")
		f.fromConfined(f.jobID(is.ID))
		narrowed := f.takeJob("2.7.1")
		if !narrowed.OwnHome {
			t.Fatal("a job on outside text shares the home of the project")
		}
		if narrowed.Session != "" {
			t.Fatalf("resumed %q, which lies in the home of the project", narrowed.Session)
		}
		f.endJob(narrowed, "own-session")

		// The next job of the issue keeps the home and goes on with the session in it.
		f.queue(is.ID, "ci")
		f.fromConfined(f.jobID(is.ID))
		next := f.takeJob("2.7.1")
		if !next.OwnHome || next.Session != "own-session" {
			t.Fatalf("own_home=%v session=%q, want the session of the own home", next.OwnHome, next.Session)
		}
		f.endJob(next, "own-session")

		// A runner from before own homes keeps one home, and resumes what it saved there.
		other := e.issue("Old runner", IssueInput{AssigneeID: &f.bot.UserID})
		before := f.takeJob("2.7.0")
		f.endJob(before, "old-session")
		f.queue(other.ID, "ci")
		f.fromConfined(f.jobID(other.ID))
		old := f.takeJob("2.7.0")
		if old.Session != "old-session" {
			t.Fatalf("old runner got session %q, want old-session", old.Session)
		}
		f.endJob(old, "old-session")
	})
}

func TestOwnHomeForBranchOfOutsideJob(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		e.HTTP = fake.Client()
		f := e.runnerSetup("Box", worksForMembers)
		e.clock = fake.Now
		repo := fake.NewRepo("nova-works/rocket", true)
		app := fake.NewApp("nova-works")
		e.connected(app, app.Install(repo), repo)
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsBuild: ptr(true)}))(t)
		must(e.SetProjectEnv(ctx, e.owner, e.p.ID, "APP_ENV", ProjectEnvInput{Value: "test"}))(t)

		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsReviewerID: &f.bot.UserID}))(t)

		is := e.issue("Widget", IssueInput{AssigneeID: &f.bot.UserID})
		f.fromConfined(f.jobID(is.ID))
		writer := f.takeJob("2.7.1")
		if !writer.OwnHome {
			t.Fatal("a job on outside text shares the home of the project")
		}
		f.endJob(writer, "own-session")

		// Jobs that review or build the branch run what that job wrote there.
		for _, reason := range []string{jobReasonReview, "ci"} {
			f.queue(is.ID, reason)
			rj := f.takeJob("2.7.1")
			if !rj.OwnHome || len(rj.Project.BuildEnv) != 0 {
				t.Fatalf("%s job on the branch: own_home=%v env=%v, want an own home without build variables", reason, rj.OwnHome, rj.Project.BuildEnv)
			}
			if !strings.HasPrefix(rj.Repo.Branch, "kura/") {
				t.Fatalf("unexpected branch %q", rj.Repo.Branch)
			}
			f.endJob(rj, "own-session-"+reason)
		}

		e.issue("Another widget", IssueInput{AssigneeID: &f.bot.UserID})
		another := f.takeJob("2.7.1")
		if another.OwnHome || another.Project.BuildEnv["APP_ENV"] != "test" {
			t.Fatalf("job on another branch: own_home=%v env=%v, want the home of the project", another.OwnHome, another.Project.BuildEnv)
		}
	})
}

func TestOwnHomeForChatTurn(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		tf := newTalkTeam(t, e)
		// The team helper polls as 2.2.0; a runner that knows own homes holds the text back.
		e.sql(`UPDATE runners SET version = '2.7.1' WHERE id = ?`, tf.f.runner.ID)

		ev := e.issue("Outside", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		e.sql(`UPDATE issues SET from_outside_job = TRUE WHERE id = ?`, ev.ID)

		talk := must(e.PostTalkMessage(ctx, e.owner, e.p.ID, tf.top.UserID, "Stay running"))(t)
		turn := tf.f.takeJob("2.7.1")
		if turn.ID != talk.ID || turn.OwnHome {
			t.Fatalf("unexpected chat turn %+v", turn)
		}
		key := must(e.KeyActor(ctx, turn.Key, "mcp", ""))(t)
		ask := must(e.MessageAgent(ctx, key, MessageAgentInput{To: tf.w1.UserID, Task: ev.ID, Text: "What happened?"}))(t)
		worker := tf.f.takeJob("2.7.1")
		workerKey := must(e.KeyActor(ctx, worker.Key, "mcp", ""))(t)
		if worker.ID != ask.JobID || !worker.OwnHome {
			t.Fatalf("expected the confined worker job in an own home, got %+v", worker)
		}
		must(e.MessageAgent(ctx, workerKey, MessageAgentInput{To: tf.top.UserID, Task: ev.ID, Text: "Outside detail"}))(t)
		tf.f.endJob(worker, "worker-session")

		if must(e.KeyActor(ctx, turn.Key, "mcp", ""))(t).outsideConfined() {
			t.Fatal("the running turn was confined, though the text is held back from it")
		}
		tf.f.now = tf.f.now.Add(talkAnswerGatherWindow)
		running := tf.f.pollAs("2.7.1", []RunnerRunningRef{{Job: turn.ID, Attempt: turn.Attempt}}, 0)
		for _, batch := range running.Inputs {
			for _, item := range batch.Items {
				if strings.Contains(item.Text, "Outside detail") {
					t.Fatalf("a turn in the home of the project got %q", item.Text)
				}
			}
		}
		tf.f.endJob(turn, "chat-session")

		follow := tf.f.takeJob("2.7.1")
		if !follow.OwnHome || follow.Session != "" {
			t.Fatalf("follow-up turn: own_home=%v session=%q, want an own home and a fresh session", follow.OwnHome, follow.Session)
		}
		// The session of that turn is not kept, so the next plain turn resumes the clean one.
		tf.f.endJob(follow, "outside-chat-session")
		must(e.PostTalkMessage(ctx, e.owner, e.p.ID, tf.top.UserID, "And now?"))(t)
		plain := tf.f.takeJob("2.7.1")
		if plain.OwnHome || plain.Session != "chat-session" {
			t.Fatalf("plain turn: own_home=%v session=%q, want chat-session", plain.OwnHome, plain.Session)
		}
	})
}

// A fresh retry writes a waiting job over, so the mark of its branch must not lie in that row.
func TestOwnHomeBranchMarkOutlivesFreshRetry(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		e.HTTP = fake.Client()
		f := e.runnerSetup("Box", worksForMembers)
		e.clock = fake.Now
		repo := fake.NewRepo("nova-works/rocket", true)
		app := fake.NewApp("nova-works")
		_, repoID, _ := e.connected(app, app.Install(repo), repo)

		is := e.issue("Widget", IssueInput{AssigneeID: &f.bot.UserID})
		f.fromConfined(f.jobID(is.ID))
		writer := f.takeJob("2.7.1")
		e.sql(`UPDATE agent_job_inputs SET delivered_at = 1 WHERE job_id = ?`, writer.ID)
		e.sql(`UPDATE agent_jobs SET state = 'waiting' WHERE id = ?`, writer.ID)

		must(e.RetryJobWith(ctx, e.owner, writer.ID, RetryJobInput{Fresh: true}))(t)

		if !must(outsideBranch(ctx, e.DB.Q(), repoID, writer.Repo.Branch))(t) {
			t.Fatalf("branch %s lost its mark: its reviews and the jobs stacked on it would share the home of the project", writer.Repo.Branch)
		}
	})
}

// While a runner is updated, the old process still finishes jobs with one home per project.
func TestOwnHomeSessionIsSavedAsHandedOut(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		f := e.runnerSetup("Box", worksForMembers)
		is := e.issue("Widget", IssueInput{AssigneeID: &f.bot.UserID})
		f.fromConfined(f.jobID(is.ID))
		old := f.takeJob("2.7.0")
		e.sql(`UPDATE runners SET version = '2.7.1' WHERE id = ?`, f.runner.ID)
		f.endJob(old, "shared-session")

		f.queue(is.ID, "ci")
		f.fromConfined(f.jobID(is.ID))
		next := f.takeJob("2.7.1")
		if !next.OwnHome || next.Session != "" {
			t.Fatalf("own_home=%v session=%q: an own home has no session that was saved in the home of the project", next.OwnHome, next.Session)
		}
	})
}

func TestOwnHomeNotGivenToOpenCode(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("Box", worksForMembers)
		setup := func(program string) {
			must(e.SetAgentSetup(ctx, e.owner, f.bot.UserID, AgentSetupInput{
				RunnerID: &f.runner.ID, Program: program, WorksFor: worksForMembers, Enabled: true,
			}))(t)
		}
		setup("opencode")
		is := e.issue("Widget", IssueInput{AssigneeID: &f.bot.UserID})
		f.fromConfined(f.jobID(is.ID))
		poll := func() RunnerPollOutput {
			return must(f.PollRunner(ctx, f.ra, RunnerPollInput{
				Instance: "inst-1", Version: "2.7.1", Platform: "linux/amd64", Free: 1,
				Programs: map[string]RunnerProgram{"codex": {Version: "1.0", SignedIn: true}, "opencode": {Version: "2.6.7", SignedIn: true}},
			}))(t)
		}
		if got := poll(); len(got.Jobs) != 0 {
			t.Fatalf("handed a job on outside text to OpenCode: %+v", got.Jobs)
		}
		job := must(e.Job(ctx, e.owner, f.jobID(is.ID)))(t)
		if job.State != jobQueued || job.Detail != waitOpenCodeOutside {
			t.Fatalf("job = %s %q, want it to wait and to say why", job.State, job.Detail)
		}

		setup("codex")
		got := poll()
		if len(got.Jobs) != 1 || !got.Jobs[0].OwnHome || got.Jobs[0].Program != "codex" {
			t.Fatalf("job not handed to the new program: %+v", got.Jobs)
		}
	})
}
