package service

import (
	"fmt"
	"testing"
	"time"
)

// unreadWorld has an agent with a runner and a member who writes to it. Its clock moves between the
// steps, so that what was made before and after differs.
type unreadWorld struct {
	*env
	f    *runnerFixture
	mia  Actor
	done string
}

func newUnreadWorld(t *testing.T, e *env) *unreadWorld {
	t.Helper()
	return &unreadWorld{env: e, f: e.runnerSetup("Box", worksForMembers), mia: e.join("Mia Member", "member"), done: e.p.status("Done")}
}

func eachUnread(t *testing.T, fn func(t *testing.T, w *unreadWorld)) {
	t.Helper()
	each(t, func(t *testing.T, e *env) { fn(t, newUnreadWorld(t, e)) })
}

func (w *unreadWorld) pass() { w.f.now = w.f.now.Add(time.Second) }

func (w *unreadWorld) assigned(title string) IssueDetail {
	return w.issue(title, IssueInput{AssigneeID: &w.f.bot.UserID})
}

// worked is an issue whose first job has ended, so that a comment gets a job of its own.
func (w *unreadWorld) worked(title string) IssueDetail {
	w.t.Helper()
	is := w.assigned(title)
	w.end(w.f.handoffOne("inst-1"), "done")
	return is
}

func (w *unreadWorld) end(j RunnerJob, outcome string) {
	w.t.Helper()
	w.pass()
	w.ok(w.RunnerEnd(w.t.Context(), w.f.ra, j.ID, RunnerEndInput{Attempt: j.Attempt, Outcome: outcome}))
}

// endStopped is the report of a runner whose job was ended meanwhile.
func (w *unreadWorld) endStopped(j RunnerJob) {
	w.t.Helper()
	w.pass()
	w.refused(w.RunnerEnd(w.t.Context(), w.f.ra, j.ID, RunnerEndInput{Attempt: j.Attempt, Outcome: "stopped"}), codeStopped)
}

func (w *unreadWorld) comment(who Actor, issueID, body string) {
	w.t.Helper()
	w.pass()
	must(w.AddComment(w.t.Context(), who, issueID, "", body, ""))(w.t)
}

func (w *unreadWorld) status(who Actor, issueID, status string) {
	w.t.Helper()
	w.pass()
	must(w.UpdateIssue(w.t.Context(), who, issueID, IssueInput{StatusID: &status}))(w.t)
}

func (w *unreadWorld) give(issueID, userID string) {
	w.t.Helper()
	w.pass()
	must(w.UpdateIssue(w.t.Context(), w.owner, issueID, IssueInput{AssigneeID: &userID}))(w.t)
}

func (w *unreadWorld) otherBot() Actor {
	w.t.Helper()
	other := w.runnerAgent(w.owner, "OtherBot")
	must(w.SetAgentSetup(w.t.Context(), w.owner, other.UserID, AgentSetupInput{
		RunnerID: &w.f.runner.ID, Program: "codex", WorksFor: worksForMembers, MaxMinutes: 60, Enabled: true,
	}))(w.t)
	return other
}

func (w *unreadWorld) sent(j RunnerJob) []string {
	w.t.Helper()
	w.pass()
	var ids []string
	for _, group := range w.f.poll("inst-1", []RunnerRunningRef{{Job: j.ID, Attempt: j.Attempt}}, 0).Inputs {
		for _, item := range group.Items {
			ids = append(ids, item.ID)
		}
	}
	if len(ids) == 0 {
		w.t.Fatal("expected the comment sent to the runner")
	}
	return ids
}

func (w *unreadWorld) ack(j RunnerJob, ids []string) {
	w.t.Helper()
	w.pass()
	err := w.RunnerInputs(w.t.Context(), w.f.ra, j.ID, RunnerInputsAck{Attempt: &j.Attempt, Delivered: ids})
	if err != nil {
		// After a handover the runner hears that its job is over.
		w.refused(err, codeStopped)
	}
}

func (w *unreadWorld) told(issueID string, who Actor) int {
	return w.count(`SELECT COUNT(*) FROM notifications n JOIN events ev ON ev.id = n.event_id
		WHERE ev.issue_id = ? AND ev.kind = ? AND n.user_id = ?`, issueID, eventCommentUnread, who.UserID)
}

func (w *unreadWorld) expect(issueID string, who Actor, want int, when string) {
	w.t.Helper()
	if n := w.told(issueID, who); n != want {
		w.t.Fatalf("%s: told %d times, want %d", when, n, want)
	}
}

// sweep runs the catch-up once every runner had its time to report.
func (w *unreadWorld) sweep() {
	w.t.Helper()
	w.f.now = w.f.now.Add(resolvedReportGrace + time.Second)
	w.ok(w.SweepUndeliveredAgentMessages(w.t.Context(), w.f.now))
}

func TestAuthorHearsOfACommentNoAgentReadBeforeTheIssueWasFinished(t *testing.T) {
	eachUnread(t, func(t *testing.T, w *unreadWorld) {
		ctx := t.Context()

		// The agent finishes the issue before it reads what two people wrote.
		closed := w.assigned("Agent closes")
		j := w.f.handoffOne("inst-1")
		w.comment(w.owner, closed.ID, "Also the second page")
		w.comment(w.owner, closed.ID, "And the third")
		w.comment(w.mia, closed.ID, "One more thing")
		w.status(actorForJob(t, w.env, w.f.bot.UserID, j.ID), closed.ID, w.done)
		w.end(j, "done")
		w.expect(closed.ID, w.owner, 1, "two comments, one note")
		w.expect(closed.ID, w.mia, 1, "a second author")
		if n := w.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND state IN ('queued', 'running', 'waiting')`, closed.ID); n != 0 {
			t.Fatalf("expected no job started, got %d", n)
		}

		// A person closes while another one's comment waits for a job of its own; their own stays quiet.
		waiting := w.worked("Person closes")
		w.comment(w.mia, waiting.ID, "Please check the dates")
		w.comment(w.owner, waiting.ID, "Or leave it")
		w.status(w.owner, waiting.ID, w.done)
		w.expect(waiting.ID, w.mia, 1, "waiting comment")
		w.expect(waiting.ID, w.owner, 0, "their own finishing")

		// Once for each comment: finishing again says nothing, a new comment does.
		w.status(w.owner, waiting.ID, w.p.status("Todo"))
		w.status(w.owner, waiting.ID, w.done)
		w.sweep()
		w.expect(waiting.ID, w.mia, 1, "finished again")
		w.status(w.owner, waiting.ID, w.p.status("Todo"))
		w.comment(w.mia, waiting.ID, "One more, then")
		w.status(w.owner, waiting.ID, w.done)
		w.expect(waiting.ID, w.mia, 2, "a new comment")

		// What the runner acknowledged was read.
		read := w.assigned("Read in time")
		rj := w.f.handoffOne("inst-1")
		w.comment(w.mia, read.ID, "Use the new name")
		w.ack(rj, w.sent(rj))
		w.status(actorForJob(t, w.env, w.f.bot.UserID, rj.ID), read.ID, w.done)
		w.end(rj, "done")
		w.sweep()
		w.expect(read.ID, w.mia, 0, "acknowledged")

		// So was what a job read that started after it.
		started := w.worked("Job started")
		w.comment(w.mia, started.ID, "Look at the footer")
		sj := w.f.handoffOne("inst-1")
		w.status(w.owner, started.ID, w.done)
		w.endStopped(sj)
		w.sweep()
		w.expect(started.ID, w.mia, 0, "job started")

		// A mention in the description is no comment.
		described := w.worked("Description")
		w.pass()
		must(w.UpdateIssue(ctx, w.mia, described.ID, IssueInput{Description: ptr(fmt.Sprintf("[@RunnerBot](/u/%s) see above", w.f.bot.UserID))}))(t)
		w.status(w.owner, described.ID, w.done)
		w.sweep()
		w.expect(described.ID, w.mia, 0, "description")
	})
}

func TestUnreadCommentOfAJobThatEndedBeforeItStarted(t *testing.T) {
	endings := map[string]func(w *unreadWorld, issueID string){
		"given to a person": func(w *unreadWorld, id string) { w.give(id, w.owner.UserID) },
		"given to an agent": func(w *unreadWorld, id string) { w.give(id, w.otherBot().UserID) },
		"agent stopped": func(w *unreadWorld, id string) {
			_, _, err := w.StopAgentJob(w.t.Context(), w.owner, id, "")
			w.ok(err)
		},
		"agent paused": func(w *unreadWorld, _ string) {
			must(w.PauseAgent(w.t.Context(), w.owner, w.f.bot.UserID))(w.t)
		},
		"agent runs off": func(w *unreadWorld, _ string) {
			must(w.UpdateProject(w.t.Context(), w.owner, w.p.ID, ProjectInput{AgentsRun: ptr(false)}))(w.t)
		},
		"stopped and retried": func(w *unreadWorld, id string) {
			var job string
			w.ok(w.DB.Q().Get(w.t.Context(), &job, `SELECT id FROM agent_jobs WHERE issue_id = ? AND reason = 'comment'`, id))
			_, _, err := w.StopAgentJob(w.t.Context(), w.owner, id, job)
			w.ok(err)
			w.pass()
			must(w.RetryJob(w.t.Context(), w.owner, job))(w.t)
		},
	}
	for name, end := range endings {
		t.Run(name, func(t *testing.T) {
			eachUnread(t, func(t *testing.T, w *unreadWorld) {
				is := w.worked("Waiting comment")
				w.comment(w.mia, is.ID, "one")
				w.pass()
				end(w, is.ID)
				w.status(w.owner, is.ID, w.done)
				w.expect(is.ID, w.mia, 1, name)
				w.sweep()
				w.expect(is.ID, w.mia, 1, name+", swept")
			})
		})
	}
}

func TestUnreadCommentOnAMovedIssue(t *testing.T) {
	eachUnread(t, func(t *testing.T, w *unreadWorld) {
		is := w.worked("Moved")
		other := w.project("Other", "OTH")
		w.comment(w.mia, is.ID, "one")
		w.pass()
		must(w.TransferIssue(t.Context(), w.owner, is.ID, TransferInput{ProjectID: other.ID}))(t)
		w.status(w.owner, is.ID, other.status("Done"))
		w.expect(is.ID, w.mia, 1, "moved")
	})
}

func TestUnreadCommentOfAJobHandedOutAndNotStarted(t *testing.T) {
	for _, reports := range []bool{true, false} {
		t.Run(fmt.Sprintf("runner reports %v", reports), func(t *testing.T) {
			eachUnread(t, func(t *testing.T, w *unreadWorld) {
				is := w.worked("Handed out")
				w.comment(w.mia, is.ID, "three")
				w.pass()
				handed := w.f.poll("inst-1", nil, 1)
				if len(handed.Jobs) != 1 {
					t.Fatalf("expected the comment job handed out, got %d jobs", len(handed.Jobs))
				}
				w.status(w.owner, is.ID, w.done)
				w.expect(is.ID, w.mia, 0, "before the runner was heard")
				if reports {
					w.endStopped(handed.Jobs[0])
					w.expect(is.ID, w.mia, 1, "end report")
				}
				w.sweep()
				w.expect(is.ID, w.mia, 1, "swept")
			})
		})
	}
}

func TestUnreadCommentOfAJobThatRanAndWasRetried(t *testing.T) {
	eachUnread(t, func(t *testing.T, w *unreadWorld) {
		is := w.worked("Ran once")
		w.comment(w.mia, is.ID, "four")
		j := w.f.handoffOne("inst-1")
		w.end(j, "failed")
		w.pass()
		must(w.RetryJob(t.Context(), w.owner, j.ID))(t)
		w.status(w.owner, is.ID, w.done)
		w.sweep()
		w.expect(is.ID, w.mia, 0, "read by the run that failed")
	})
}

func TestUnreadCommentOnARunningJob(t *testing.T) {
	// A comment the runner was never sent cannot have been read; one it was sent waits for its report.
	for _, sent := range []bool{false, true} {
		t.Run(fmt.Sprintf("sent %v", sent), func(t *testing.T) {
			eachUnread(t, func(t *testing.T, w *unreadWorld) {
				is := w.assigned("Runner gone")
				j := w.f.handoffOne("inst-1")
				w.comment(w.mia, is.ID, "five")
				if sent {
					w.sent(j)
				}
				w.status(w.owner, is.ID, w.done)
				if sent {
					w.expect(is.ID, w.mia, 0, "before the runner was heard")
				}
				w.sweep()
				w.sweep()
				w.expect(is.ID, w.mia, 1, "swept")
			})
		})
	}
}

func TestCommentAcknowledgedAfterHandoverAndFinishingWasRead(t *testing.T) {
	eachUnread(t, func(t *testing.T, w *unreadWorld) {
		is := w.assigned("Acknowledged late")
		j := w.f.handoffOne("inst-1")
		w.comment(w.mia, is.ID, "four")
		ids := w.sent(j)
		w.give(is.ID, w.owner.UserID)
		w.status(w.owner, is.ID, w.done)
		w.expect(is.ID, w.mia, 0, "sent and not yet acknowledged")
		w.ack(j, ids)
		w.pass()
		if err := w.RunnerEnd(t.Context(), w.f.ra, j.ID, RunnerEndInput{Attempt: j.Attempt, Outcome: "stopped"}); err != nil {
			w.refused(err, codeStopped)
		}
		w.sweep()
		w.expect(is.ID, w.mia, 0, "acknowledged")
	})
}

func TestUnreadCommentThatMentionsAnotherAgent(t *testing.T) {
	for _, read := range []bool{true, false} {
		t.Run(fmt.Sprintf("read %v", read), func(t *testing.T) {
			eachUnread(t, func(t *testing.T, w *unreadWorld) {
				other := w.otherBot()
				mention := fmt.Sprintf("[@OtherBot](/u/%s) please look", other.UserID)
				want := 1
				if read {
					want = 0
				}

				is := w.assigned("Mention")
				j := w.f.handoffOne("inst-1")
				w.comment(w.mia, is.ID, mention)
				if n := w.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND agent_id = ? AND state = 'queued'`, is.ID, other.UserID); n != 1 {
					t.Fatalf("expected a job waiting for the mentioned agent, got %d", n)
				}
				if read {
					w.ack(j, w.sent(j))
				}
				w.status(actorForJob(t, w.env, w.f.bot.UserID, j.ID), is.ID, w.done)
				w.end(j, "done")
				w.sweep()
				w.expect(is.ID, w.mia, want, "mention")
			})
		})
	}
}
