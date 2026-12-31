package service

import (
	"strings"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/github/githubtest"
	"github.com/emresimseeek/kura/internal/store"
)

// silentWorld is an issue with an open pull request whose checks passed, so that its first review is
// queued. Its clock moves at every end of a job, so that what was made before and after it differs.
type silentWorld struct {
	e              *env
	f              *runnerFixture
	fake           *githubtest.Fake
	repo           *githubtest.Repo
	lead, reviewer Actor
	is             IssueDetail
	work           RunnerJob
	pull           int64
	head           string
}

func newSilentWorld(t *testing.T, e *env, withLead bool) *silentWorld {
	t.Helper()
	ctx := t.Context()
	fake := githubtest.New()
	e.HTTP = fake.Client()
	f := e.runnerSetup("Box", worksForOwner)
	e.clock = fake.Now
	w := &silentWorld{e: e, f: f, fake: fake}
	w.lead = w.agent("LeadBot")
	w.reviewer = w.agent("ReviewerBot")
	if withLead {
		node := must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{Role: "Lead", AgentID: w.lead.UserID}))(t)
		must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{Role: "Coder", AgentID: f.bot.UserID, ParentID: &node.ID}))(t)
	}
	must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsReviewerID: &w.reviewer.UserID, AgentsFollow: ptr(followNever)}))(t)

	w.repo = fake.NewRepo("nova-works/rocket", true)
	app := fake.NewApp("nova-works")
	e.connected(app, app.Install(w.repo), w.repo)

	w.is = e.issue("Silent reviewer", IssueInput{AssigneeID: &f.bot.UserID})
	w.work = f.handoffOne("inst-1")
	w.repo.Branch(w.work.Repo.Branch, "main")
	w.head = w.repo.Commit(w.work.Repo.Branch, "bot", "First")
	pr := must(e.RunnerPullRequest(ctx, f.ra, w.work.ID, RunnerPullRequestInput{
		Attempt: w.work.Attempt, Branch: w.work.Repo.Branch, Head: w.head, Title: w.is.Key + " Silent reviewer", Body: "",
	}))(t)
	w.pull = pr.Number
	w.repo.EditPull(pr.Number, w.is.Key+" Silent reviewer", "", false)
	w.end(w.work)
	w.passCI()
	return w
}

func (w *silentWorld) agent(name string) Actor {
	w.e.t.Helper()
	a := w.e.runnerAgent(w.e.owner, name)
	must(w.e.SetAgentSetup(w.e.t.Context(), w.e.owner, a.UserID, AgentSetupInput{
		RunnerID: &w.f.runner.ID, Program: "codex", WorksFor: worksForOwner, MaxMinutes: 60, Enabled: true,
	}))(w.e.t)
	return a
}

// end ends a job as done, acknowledging nothing and saying nothing.
func (w *silentWorld) end(j RunnerJob) {
	w.e.t.Helper()
	w.fake.Pass(time.Second)
	w.e.ok(w.e.RunnerEnd(w.e.t.Context(), w.f.ra, j.ID, RunnerEndInput{Attempt: j.Attempt, Outcome: "done"}))
	w.fake.Pass(time.Second)
}

func (w *silentWorld) review() RunnerJob {
	w.e.t.Helper()
	j := w.f.handoffOne("inst-1")
	if j.Reason != jobReasonReview {
		w.e.t.Fatalf("expected a review job, got %q", j.Reason)
	}
	return j
}

func (w *silentWorld) read() {
	w.e.t.Helper()
	w.e.sql(`UPDATE git_repos SET next_read_at = 0`)
	w.e.ok(w.e.ReadGitRepos(w.e.t.Context()))
}

func (w *silentWorld) passCI() {
	w.e.t.Helper()
	suite := w.repo.AddCheckSuite(w.head, "completed", "success")
	w.repo.AddCheckRun(suite, "unit", "completed", "success", "")
	w.repo.Build(w.head, "SUCCESS")
	w.read()
}

// push puts a new commit of the author on the pull request, without checks.
func (w *silentWorld) push() {
	w.e.t.Helper()
	before := w.head
	w.head = w.repo.Commit(w.work.Repo.Branch, "bot", "Second")
	w.repo.SetPullHead(w.pull, w.head)
	w.e.sql(`INSERT INTO agent_job_pushes (issue_id, repo_id, pr_number, head_sha, agent_id, created_at)
		SELECT issue_id, repo_id, pr_number, ?, agent_id, ? FROM agent_job_pushes WHERE issue_id = ? AND head_sha = ?`,
		w.head, w.fake.Now().UnixMilli(), w.is.ID, before)
}

func (w *silentWorld) reviews() int {
	return w.e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND reason = 'review'`, w.is.ID)
}

func (w *silentWorld) queuedReviews() int {
	return w.e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND reason = 'review' AND head_sha = ? AND state = 'queued'`, w.is.ID, w.head)
}

func (w *silentWorld) leadTold(cause, kind string) int {
	return w.e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ? AND cause = ? AND cause_kind = ? AND leader_agent_id = ?`,
		w.is.ID, cause, kind, w.lead.UserID)
}

func (w *silentWorld) ask(who Actor, in QuestionInput) Question {
	w.e.t.Helper()
	in.Body, in.Options = "Keep the old name?", []string{"Yes", "No"}
	return must(w.e.AskQuestion(w.e.t.Context(), who, w.is.ID, in))(w.e.t)
}

func (w *silentWorld) reviewNote() string {
	w.e.t.Helper()
	return must(w.e.ReviewNote(w.e.t.Context(), w.is.ID))(w.e.t)
}

func TestReviewWithoutVerdictStartsOnceMoreThenTellsTheLead(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		w := newSilentWorld(t, e, true)
		first := w.review()
		w.end(first)
		w.end(first) // the runner repeats its report
		if n := w.reviews(); n != 2 {
			t.Fatalf("expected the review to start once more, got %d review jobs", n)
		}
		if n := w.leadTold(stuckCauseReviewUnavailable, reviewNoVerdict); n != 0 {
			t.Fatalf("expected nothing for the lead after the first silent review, got %d", n)
		}

		second := w.review()
		if !strings.Contains(second.Prompt, reviewRetryNote) {
			t.Fatalf("expected a second review that says why, got prompt:\n%s", second.Prompt)
		}
		w.end(second)
		w.passCI()
		if n := w.reviews(); n != 2 {
			t.Fatalf("expected no third review of the same commit, got %d review jobs", n)
		}
		if n := w.leadTold(stuckCauseReviewUnavailable, reviewNoVerdict); n != 1 {
			t.Fatalf("expected the lead told once, got %d", n)
		}

		w.push()
		w.passCI()
		if n := w.queuedReviews(); n != 1 {
			t.Fatalf("expected a review of the new commit although no verdict was ever given, got %d", n)
		}
	})
}

// Writing to the author or answering restarts the count of review rounds, not the fact that a review ran.
func TestReviewWithoutVerdictNewCommitAfterARestart(t *testing.T) {
	for _, restart := range []string{"message", "answer"} {
		t.Run(restart, func(t *testing.T) {
			each(t, func(t *testing.T, e *env) {
				ctx := t.Context()
				w := newSilentWorld(t, e, false)
				w.end(w.review())
				w.end(w.review())
				if restart == "message" {
					must(e.MessageJob(ctx, e.owner, w.work.ID, "Please push a smaller change"))(t)
				} else {
					x := w.ask(w.f.bot, QuestionInput{})
					must(e.AnswerQuestion(ctx, e.owner, x.ID, "Yes"))(t)
				}
				w.end(w.f.handoffOne("inst-1"))
				w.push()
				w.passCI()
				if n := w.queuedReviews(); n != 1 {
					t.Fatalf("expected a review of the new commit, got %d", n)
				}
			})
		})
	}
}

func TestReviewWithoutVerdictWaitsForAnOpenQuestion(t *testing.T) {
	for _, closed := range []string{"answered", "withdrawn"} {
		t.Run(closed, func(t *testing.T) {
			each(t, func(t *testing.T, e *env) {
				ctx := t.Context()
				w := newSilentWorld(t, e, true)
				first := w.review()
				x := w.ask(w.f.bot, QuestionInput{})
				w.end(first)
				w.passCI()
				if n := w.reviews(); n != 1 {
					t.Fatalf("expected no review while the question is open, got %d review jobs", n)
				}
				if note := w.reviewNote(); note != owedAnswerMessage+"." {
					t.Fatalf("expected the note to say what the review waits for, got %q", note)
				}

				if closed == "answered" {
					must(e.AnswerQuestion(ctx, e.owner, x.ID, "Yes"))(t)
				} else {
					must(e.WithdrawQuestion(ctx, w.f.bot, x.ID))(t)
				}
				if n := w.queuedReviews(); n != 1 {
					t.Fatalf("expected the owed review of the same commit, got %d", n)
				}
				if note := w.reviewNote(); note != "" {
					t.Fatalf("expected no note once the review is queued, got %q", note)
				}
				if closed == "answered" {
					w.end(w.f.handoffOne("inst-1")) // the author, with the answer
				}
				w.end(w.review())
				if w.reviews() != 2 || w.leadTold(stuckCauseReviewUnavailable, reviewNoVerdict) != 1 {
					t.Fatalf("expected the lead told after the second silent review, got reviews=%d told=%d",
						w.reviews(), w.leadTold(stuckCauseReviewUnavailable, reviewNoVerdict))
				}
			})
		})
	}
}

func TestReviewWithoutVerdictWaitsForTheReviewersQuestion(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		w := newSilentWorld(t, e, true)
		first := w.review()
		x := w.ask(actorForJob(t, e, w.reviewer.UserID, first.ID), QuestionInput{ToUserID: e.owner.UserID})
		w.end(first)
		if n := w.reviews(); n != 1 {
			t.Fatalf("expected the review to wait for the reviewer's question, got %d review jobs", n)
		}
		must(e.AnswerQuestion(t.Context(), e.owner, x.ID, "Yes"))(t)
		if n := w.queuedReviews(); n != 1 {
			t.Fatalf("expected the owed review once the question is answered, got %d", n)
		}
	})
}

func TestReviewWithoutVerdictStartChecks(t *testing.T) {
	cases := []struct {
		name  string
		while func(w *silentWorld) // happens while the first review runs
		cause string
		kind  string
	}{
		{name: "review limit", cause: stuckCauseReviewLimit, while: func(w *silentWorld) {
			must(w.e.UpdateProject(w.e.t.Context(), w.e.owner, w.e.p.ID, ProjectInput{AgentsReviewRounds: ptr(int64(1))}))(w.e.t)
			w.e.sql(`INSERT INTO issue_reviews (id, issue_id, head_sha, verdict, findings, created_at) VALUES (?, ?, 'older', 'changes', '[]', ?)`,
				store.NewID(), w.is.ID, w.fake.Now().UnixMilli())
		}},
		{name: "paused reviewer", cause: stuckCauseReviewUnavailable, kind: "cannot_start", while: func(w *silentWorld) {
			w.e.sql(`UPDATE users SET agent_paused_at = ? WHERE id = ?`, w.fake.Now().UnixMilli(), w.reviewer.UserID)
		}},
		{name: "disabled reviewer", cause: stuckCauseReviewUnavailable, kind: "disabled", while: func(w *silentWorld) {
			w.e.sql(`UPDATE users SET disabled_at = ? WHERE id = ?`, w.fake.Now().UnixMilli(), w.reviewer.UserID)
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			each(t, func(t *testing.T, e *env) {
				w := newSilentWorld(t, e, true)
				first := w.review()
				c.while(w)
				w.end(first)
				if w.reviews() != 1 || w.leadTold(c.cause, c.kind) != 1 {
					t.Fatalf("expected no second review and the lead told, got reviews=%d told=%d", w.reviews(), w.leadTold(c.cause, c.kind))
				}
			})
		})
	}
}

// A second review that had to wait for another job of the reviewer carries no note; the count stops it.
func TestReviewWithoutVerdictCountsAnOwedSecondReview(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		w := newSilentWorld(t, e, true)
		first := w.review()
		e.sql(`INSERT INTO agent_job_inputs (id, job_id, kind, body, created_at) VALUES (?, ?, 'agent_message', 'more', ?)`,
			store.NewID(), first.ID, w.fake.Now().UnixMilli())
		w.end(first)
		message := w.f.handoffOne("inst-1")
		var input string
		e.ok(e.DB.Q().Get(ctx, &input, `SELECT id FROM agent_job_inputs WHERE job_id = ? AND delivered_at IS NULL`, message.ID))
		e.ok(e.RunnerInputs(ctx, w.f.ra, message.ID, RunnerInputsAck{Attempt: &message.Attempt, Delivered: []string{input}}))
		w.end(message)

		second := w.review()
		if strings.Contains(second.Prompt, reviewRetryNote) {
			t.Fatal("expected the owed review to start the usual way")
		}
		w.end(second)
		if w.reviews() != 2 || w.leadTold(stuckCauseReviewUnavailable, reviewNoVerdict) != 1 {
			t.Fatalf("expected the lead told and no third review, got reviews=%d told=%d",
				w.reviews(), w.leadTold(stuckCauseReviewUnavailable, reviewNoVerdict))
		}
	})
}

func TestReviewWithoutVerdictOnACommitThatMovedOn(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		w := newSilentWorld(t, e, true)
		first := w.review()
		w.push()
		w.read()
		w.fake.Pass(time.Minute)
		var asked int64
		e.ok(e.DB.Q().Get(t.Context(), &asked, `SELECT COALESCE(MAX(asked_at), 0) FROM git_repos`))
		w.end(first)
		if n := w.reviews(); n != 1 {
			t.Fatalf("expected no second review of a commit that is gone, got %d review jobs", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM git_repos WHERE asked_at > ?`, asked); n != 1 {
			t.Fatalf("expected the repository to be read again, got %d", n)
		}
		w.passCI()
		if n := w.queuedReviews(); n != 1 {
			t.Fatalf("expected green checks to start the review of the new commit, got %d", n)
		}
	})
}

func TestReviewWithoutVerdictTellsTheManagersWithoutALead(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		w := newSilentWorld(t, e, false)
		w.end(w.review())
		w.end(w.review())
		if n := e.count(`SELECT COUNT(*) FROM notifications n JOIN events ev ON ev.id = n.event_id
			WHERE ev.issue_id = ? AND ev.kind = 'issue.review_needed' AND n.user_id = ? AND ev.new_value LIKE 'The review ended twice%'`,
			w.is.ID, e.owner.UserID); n != 1 {
			t.Fatalf("expected the project manager told once, got %d", n)
		}
	})
}

func TestReviewWithoutVerdictAfterTheReviewerChanged(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		w := newSilentWorld(t, e, true)
		first := w.review()
		other := w.agent("OtherReviewer")
		must(e.UpdateProject(t.Context(), e.owner, e.p.ID, ProjectInput{AgentsReviewerID: &other.UserID}))(t)
		w.end(first)
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND reason = 'review' AND agent_id = ? AND state = 'queued'`,
			w.is.ID, other.UserID); n != 1 {
			t.Fatalf("expected the new reviewer to take the second review, got %d", n)
		}
	})
}
