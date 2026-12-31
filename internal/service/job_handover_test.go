package service

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/store"
)

func TestHandoverCancelsAllWaitingJobReasons(t *testing.T) {
	reasons := []struct {
		name   string
		reason string
		state  string
	}{
		{"assigned", "assigned", jobQueued},
		{"message", "message", jobQueued},
		{"agent_message", "agent_message", jobQueued},
		{"review_changes", jobReasonReviewChanges, jobQueued},
		{"ci", "ci", jobQueued},
		{"conflict", "conflict", jobQueued},
		{"pr_comment", jobReasonPRComment, jobQueued},
		{"waiting_ci", "ci", jobWaiting},
	}
	for _, tc := range reasons {
		t.Run(tc.name, func(t *testing.T) {
			each(t, func(t *testing.T, e *env) {
				ctx := t.Context()
				f := e.runnerSetup("Box", worksForMembers)
				bot2 := e.runnerAgent(e.owner, "Bot2")
				must(e.SetAgentSetup(ctx, e.owner, bot2.UserID, AgentSetupInput{
					RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForMembers, Enabled: true,
				}))(t)

				is := e.issue("Task "+tc.name, IssueInput{StatusID: ptr(e.p.status("Todo"))})
				must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
				oldJobID := f.jobID(is.ID)
				e.sql(`UPDATE agent_jobs SET reason = ?, state = ? WHERE id = ?`, tc.reason, tc.state, oldJobID)

				must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{AssigneeID: &bot2.UserID}))(t)
				oldJob := must(e.Job(ctx, e.owner, oldJobID))(t)
				if oldJob.State != jobCanceled || oldJob.Detail != jobCanceledReassignedDetail {
					t.Fatalf("expected old %s/%s job canceled with %q, got state=%s detail=%q",
						tc.state, tc.reason, jobCanceledReassignedDetail, oldJob.State, oldJob.Detail)
				}
				poll := f.poll("inst-handover-"+tc.name, nil, 4)
				for _, rj := range poll.Jobs {
					if rj.ID == oldJobID {
						t.Fatalf("old job %s must not start after handover", oldJobID)
					}
				}
				if len(poll.Jobs) != 1 || poll.Jobs[0].Agent.ID != bot2.UserID {
					t.Fatalf("expected only bot2 job handed out, got %+v", poll.Jobs)
				}
			})
		})
	}

	t.Run("same agent program alias keeps job, handover away from alias cancels it", func(t *testing.T) {
		each(t, func(t *testing.T, e *env) {
			ctx := t.Context()
			f := e.runnerSetup("Box", worksForMembers)
			aliasID := store.NewID()
			e.sql(`INSERT INTO users (id, kind, owner_id, program_of, program, name, created_at, updated_at) VALUES (?, 'agent', ?, ?, 'codex', 'Codex Alias', 1, 1)`, aliasID, e.owner.UserID, f.bot.UserID)
			e.sql(`INSERT INTO workspace_members (workspace_id, user_id, role, limited, joined_at) VALUES (?, ?, 'member', FALSE, 1)`, e.ws.ID, aliasID)
			bot2 := e.runnerAgent(e.owner, "Bot2")
			must(e.SetAgentSetup(ctx, e.owner, bot2.UserID, AgentSetupInput{
				RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForMembers, Enabled: true,
			}))(t)

			is := e.issue("Alias task", IssueInput{StatusID: ptr(e.p.status("Todo"))})
			must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
			j1ID := f.jobID(is.ID)
			e.sql(`UPDATE agent_jobs SET reason = 'ci' WHERE id = ?`, j1ID)

			// Reassigning to another name of the same agent keeps its waiting job.
			must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{AssigneeID: &aliasID}))(t)
			if j1 := must(e.Job(ctx, e.owner, j1ID))(t); j1.State != jobQueued {
				t.Fatalf("expected same-agent alias handover to keep job queued, got %s", j1.State)
			}

			// Reassigning from the alias to a different agent cancels it.
			must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{AssigneeID: &bot2.UserID}))(t)
			if j1 := must(e.Job(ctx, e.owner, j1ID))(t); j1.State != jobCanceled || j1.Detail != jobCanceledReassignedDetail {
				t.Fatalf("expected handover away from alias to cancel job, got state=%s detail=%q", j1.State, j1.Detail)
			}
		})
	})

	t.Run("non-assignee agent_message and mentioned jobs stay on handover", func(t *testing.T) {
		each(t, func(t *testing.T, e *env) {
			ctx := t.Context()
			f := e.runnerSetup("Box", worksForMembers)
			bot2 := e.runnerAgent(e.owner, "Bot2")
			lead := e.runnerAgent(e.owner, "LeadBot")
			other := e.runnerAgent(e.owner, "MentionedBot")
			for _, ag := range []Actor{bot2, lead, other} {
				must(e.SetAgentSetup(ctx, e.owner, ag.UserID, AgentSetupInput{
					RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForMembers, Enabled: true,
				}))(t)
			}

			is := e.issue("Team task", IssueInput{StatusID: ptr(e.p.status("Todo"))})
			must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
			oldJobID := f.jobID(is.ID)

			leadJobID := store.NewID()
			otherJobID := store.NewID()
			now := e.clock().UnixMilli()
			e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, created_at)
				VALUES (?, ?, ?, ?, ?, 'codex', 'agent_message', 'queued', 0, '', ?)`, leadJobID, lead.UserID, is.ID, e.p.ID, f.runner.ID, now)
			e.sql(`INSERT INTO agent_job_inputs (id, job_id, kind, body, author_id, created_at)
				VALUES (?, ?, 'agent_message', 'For lead only', ?, ?)`, store.NewID(), leadJobID, f.bot.UserID, now)
			e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, created_at)
				VALUES (?, ?, ?, ?, ?, 'codex', 'mentioned', 'queued', 0, '', ?)`, otherJobID, other.UserID, is.ID, e.p.ID, f.runner.ID, now)

			must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{AssigneeID: &bot2.UserID}))(t)
			if j := must(e.Job(ctx, e.owner, oldJobID))(t); j.State != jobCanceled {
				t.Fatalf("expected old assignee job canceled, got %s", j.State)
			}
			if j := must(e.Job(ctx, e.owner, leadJobID))(t); j.State != jobQueued {
				t.Fatalf("expected non-assignee agent_message job to stay queued, got %s", j.State)
			}
			if j := must(e.Job(ctx, e.owner, otherJobID))(t); j.State != jobQueued {
				t.Fatalf("expected non-assignee mentioned job to stay queued, got %s", j.State)
			}
			if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE job_id = ? AND body = 'For lead only'`, leadJobID); n != 1 {
				t.Fatalf("expected lead's message to stay on lead's job, got %d", n)
			}
		})
	})
}

func TestHandoverMovesUnreadMessagesAndPreservesMarks(t *testing.T) {
	t.Run("moves unread message, agent_message, and pr_comment once in order with author and outside marks", func(t *testing.T) {
		each(t, func(t *testing.T, e *env) {
			ctx := t.Context()
			f := e.runnerSetup("Box", worksForMembers)
			bot2 := e.runnerAgent(e.owner, "Bot2")
			sender := e.runnerAgent(e.owner, "SenderBot")
			mia := e.join("Mia", "member")
			must(e.SetAgentSetup(ctx, e.owner, bot2.UserID, AgentSetupInput{
				RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForMembers, Enabled: true,
			}))(t)

			is := e.issue("Carry inputs", IssueInput{StatusID: ptr(e.p.status("Todo"))})
			must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
			oldJobID := f.jobID(is.ID)

			now := e.clock().UnixMilli()
			readID := store.NewID()
			msgID := store.NewID()
			agentMsgID := store.NewID()
			prID := store.NewID()
			ciID := store.NewID()
			conflictID := store.NewID()
			movedID := store.NewID()
			revChangesID := store.NewID()
			commentID := store.NewID()
			mentionedID := store.NewID()
			childDoneID := store.NewID()
			overlapID := store.NewID()
			issueChangedID := store.NewID()
			metaWant := `{"from_issue":"` + is.Key + `","waits":true}`

			e.sql(`INSERT INTO agent_job_inputs (id, job_id, kind, body, author_id, outside, outside_job, meta, created_at, delivered_at)
				VALUES (?, ?, 'message', 'already read', ?, FALSE, FALSE, '{}', ?, ?)`, readID, oldJobID, mia.UserID, now, now)
			e.sql(`INSERT INTO agent_job_inputs (id, job_id, kind, body, author_id, outside, outside_job, meta, created_at)
				VALUES (?, ?, 'message', 'first unread', ?, FALSE, FALSE, '{}', ?)`, msgID, oldJobID, mia.UserID, now+1)
			e.sql(`INSERT INTO agent_job_inputs (id, job_id, kind, body, author_id, outside, outside_job, meta, created_at)
				VALUES (?, ?, 'agent_message', 'second unread', ?, TRUE, TRUE, ?, ?)`, agentMsgID, oldJobID, sender.UserID, metaWant, now+2)
			e.sql(`INSERT INTO agent_job_inputs (id, job_id, kind, body, author_id, outside, outside_job, meta, group_key, created_at)
				VALUES (?, ?, 'pr_comment', 'third unread pr comment', ?, FALSE, FALSE, '{}', 'pr:r1:1', ?)`, prID, oldJobID, mia.UserID, now+3)

			for _, skip := range []struct{ id, kind, body string }{
				{ciID, "ci", "old ci log"},
				{conflictID, "conflict", "old conflict"},
				{movedID, "default_moved", "old default moved"},
				{revChangesID, jobReasonReviewChanges, ""},
				{commentID, "comment", ""},
				{mentionedID, "mentioned", ""},
				{childDoneID, "child_done", "NOVA-9"},
				{overlapID, "overlap", "old overlap"},
				{issueChangedID, inputKindIssueChanged, ""},
			} {
				e.sql(`INSERT INTO agent_job_inputs (id, job_id, kind, body, created_at) VALUES (?, ?, ?, ?, ?)`,
					skip.id, oldJobID, skip.kind, skip.body, now+4)
			}

			must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{AssigneeID: &bot2.UserID}))(t)
			newJobs := must(e.IssueJobs(ctx, e.owner, is.ID))(t)
			var newJobID string
			for _, j := range newJobs {
				if deref(j.AgentID) == bot2.UserID && j.State == jobQueued {
					newJobID = j.ID
				}
			}
			if newJobID == "" {
				t.Fatalf("expected queued job for bot2, got %+v", newJobs)
			}

			type inpRow struct {
				ID         string  `db:"id"`
				Kind       string  `db:"kind"`
				AuthorID   *string `db:"author_id"`
				Outside    bool    `db:"outside"`
				OutsideJob bool    `db:"outside_job"`
				Meta       string  `db:"meta"`
				GroupKey   *string `db:"group_key"`
			}
			var moved []inpRow
			e.ok(e.DB.Q().Select(ctx, &moved, `SELECT id, kind, author_id, outside, outside_job, meta, group_key
				FROM agent_job_inputs WHERE job_id = ? ORDER BY id`, newJobID))
			if len(moved) != 3 {
				t.Fatalf("expected exactly 3 moved unread inputs, got %+v", moved)
			}
			if moved[0].ID != msgID || moved[0].Kind != "message" || deref(moved[0].AuthorID) != mia.UserID || moved[0].Outside || moved[0].OutsideJob {
				t.Fatalf("unexpected first moved input: %+v", moved[0])
			}
			if moved[1].ID != agentMsgID || moved[1].Kind != "agent_message" || deref(moved[1].AuthorID) != sender.UserID || !moved[1].Outside || !moved[1].OutsideJob || moved[1].Meta != metaWant {
				t.Fatalf("unexpected second moved input: %+v", moved[1])
			}
			if moved[2].ID != prID || moved[2].Kind != "pr_comment" || deref(moved[2].AuthorID) != mia.UserID || deref(moved[2].GroupKey) != "pr:r1:1" {
				t.Fatalf("unexpected third moved input: %+v", moved[2])
			}

			// Read message and session-bound inputs remain on the canceled old job.
			if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE job_id = ? AND delivered_at IS NOT NULL`, oldJobID); n != 1 {
				t.Fatalf("expected read message to remain on old job, got %d", n)
			}
			if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE job_id = ? AND kind IN ('ci', 'conflict', 'default_moved', 'review_changes', 'comment', 'mentioned', 'child_done', 'overlap', 'issue_changed')`, oldJobID); n != 9 {
				t.Fatalf("expected 9 non-movable inputs to stay on old job, got %d", n)
			}

			// New job is confined immediately because the moved agent_message had outside_job=true.
			var flags struct {
				OutsideIssue bool `db:"outside_issue"`
				BrainOutside bool `db:"brain_outside"`
			}
			e.ok(e.DB.Q().Get(ctx, &flags, `SELECT outside_issue, brain_outside FROM agent_jobs WHERE id = ?`, newJobID))
			if !flags.OutsideIssue || !flags.BrainOutside {
				t.Fatalf("expected new job confined after moving outside_job input, got %+v", flags)
			}

			// Runner handoff delivers the three unread items once, in order, with author and outside warning.
			poll := f.poll("inst-move-1", nil, 2)
			if len(poll.Jobs) != 1 || poll.Jobs[0].ID != newJobID || !poll.Jobs[0].Issue.Outside {
				t.Fatalf("expected bot2 confined job handed out, got %+v", poll.Jobs)
			}
			if len(poll.Inputs) != 1 || poll.Inputs[0].Job != newJobID || len(poll.Inputs[0].Items) != 3 {
				t.Fatalf("expected 3 delivered input items, got %+v", poll.Inputs)
			}
			items := poll.Inputs[0].Items
			if items[0].ID != msgID || !strings.Contains(items[0].Text, "Mia") || !strings.Contains(items[0].Text, "first unread") {
				t.Fatalf("unexpected item 0: %+v", items[0])
			}
			if items[1].ID != agentMsgID || !strings.Contains(items[1].Text, "SenderBot") || !strings.Contains(items[1].Text, "Outside text: yes") || !strings.Contains(items[1].Text, "second unread") {
				t.Fatalf("unexpected item 1: %+v", items[1])
			}
			if items[2].ID != prID || !strings.Contains(items[2].Text, "third unread pr comment") {
				t.Fatalf("unexpected item 2: %+v", items[2])
			}
		})
	})

	t.Run("no job created when new agent does not wake on assignment", func(t *testing.T) {
		each(t, func(t *testing.T, e *env) {
			ctx := t.Context()
			f := e.runnerSetup("Box", worksForMembers)
			bot2 := e.runnerAgent(e.owner, "Bot2")
			noAssign := defaultWakes()
			noAssign.Assigned = false
			must(e.SetAgentSetup(ctx, e.owner, bot2.UserID, AgentSetupInput{
				RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForMembers, Wakes: &noAssign, Enabled: true,
			}))(t)

			is := e.issue("No wake task", IssueInput{StatusID: ptr(e.p.status("Todo"))})
			must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
			oldJobID := f.jobID(is.ID)
			must(e.MessageJob(ctx, e.owner, oldJobID, "Do not start bot2"))(t)

			must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{AssigneeID: &bot2.UserID}))(t)
			if j := must(e.Job(ctx, e.owner, oldJobID))(t); j.State != jobCanceled {
				t.Fatalf("expected old job canceled, got %s", j.State)
			}
			if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND agent_id = ?`, is.ID, bot2.UserID); n != 0 {
				t.Fatalf("expected no job started for bot2, got %d", n)
			}
			if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE job_id = ? AND delivered_at IS NULL`, oldJobID); n != 1 {
				t.Fatalf("expected unread message to stay on canceled job, got %d", n)
			}
		})
	})

	t.Run("holds moved outside_job message until running job of new agent ends", func(t *testing.T) {
		each(t, func(t *testing.T, e *env) {
			ctx := t.Context()
			f := e.runnerSetup("Box", worksForMembers)
			bot2 := e.runnerAgent(e.owner, "Bot2")
			must(e.SetAgentSetup(ctx, e.owner, bot2.UserID, AgentSetupInput{
				RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForMembers, Enabled: true,
			}))(t)
			wantHosts := []string{"mirror.example.org"}
			must(e.SetProjectEnv(ctx, e.owner, e.p.ID, "APP_ENV", ProjectEnvInput{Value: "test"}))(t)
			must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{
				AgentsInternet: ptr(internetOpen),
				AgentsBuild:    ptr(true),
				BuildNetList:   ptr(false),
				BuildNetHosts:  &wantHosts,
			}))(t)

			is := e.issue("Running target", IssueInput{StatusID: ptr(e.p.status("Todo"))})
			must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
			oldJobID := f.jobID(is.ID)
			now := e.clock().UnixMilli()
			inID := store.NewID()
			e.sql(`INSERT INTO agent_job_inputs (id, job_id, kind, body, author_id, outside, outside_job, meta, created_at)
				VALUES (?, ?, 'agent_message', 'confined msg', ?, TRUE, TRUE, '{}', ?)`, inID, oldJobID, e.owner.UserID, now)

			runJobID := store.NewID()
			e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, created_at, started_at, handed_at)
				VALUES (?, ?, ?, ?, ?, 'codex', 'mentioned', 'running', 1, '', ?, ?, ?)`, runJobID, bot2.UserID, is.ID, e.p.ID, f.runner.ID, now, now, now)

			must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{AssigneeID: &bot2.UserID}))(t)
			var flags struct {
				OutsideIssue bool `db:"outside_issue"`
				BrainOutside bool `db:"brain_outside"`
			}
			e.ok(e.DB.Q().Get(ctx, &flags, `SELECT outside_issue, brain_outside FROM agent_jobs WHERE id = ?`, runJobID))
			if flags.OutsideIssue || !flags.BrainOutside {
				t.Fatalf("expected running target to keep outside_issue=false and set brain_outside=true, got %+v", flags)
			}
			if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE id = ? AND job_id = ? AND outside AND outside_job`, inID, runJobID); n != 1 {
				t.Fatalf("expected confined input moved to running job, got %d", n)
			}

			// Polling while the full-value job runs delivers assigned, not the moved outside_job message.
			pRun := f.poll("inst-move-run", []RunnerRunningRef{{Job: runJobID, Attempt: 1}}, 1)
			if len(pRun.Inputs) != 1 || len(pRun.Inputs[0].Items) != 1 || pRun.Inputs[0].Items[0].ID == inID || pRun.Inputs[0].Items[0].Kind != "assigned" {
				t.Fatalf("expected only assigned input delivered while running, got %+v", pRun.Inputs)
			}
			e.ok(e.RunnerInputs(ctx, f.ra, runJobID, RunnerInputsAck{Attempt: ptr(int64(1)), Delivered: []string{pRun.Inputs[0].Items[0].ID}}))
			var deliveredAt *int64
			e.ok(e.DB.Q().Get(ctx, &deliveredAt, `SELECT delivered_at FROM agent_job_inputs WHERE id = ?`, inID))
			if deliveredAt != nil {
				t.Fatal("expected moved outside_job input to remain undelivered while running")
			}

			// Ending the running job hands the moved input to a narrow follow-up job.
			e.ok(e.RunnerEnd(ctx, f.ra, runJobID, RunnerEndInput{Attempt: 1, Outcome: "done"}))
			pAfter := f.poll("inst-move-run", nil, 1)
			if len(pAfter.Jobs) != 1 || pAfter.Jobs[0].Issue.ID != is.ID {
				t.Fatalf("expected follow-up job for %s, got %+v", is.ID, pAfter.Jobs)
			}
			rj := pAfter.Jobs[0]
			if !rj.Issue.Outside || rj.Project.Internet != internetDocs || len(rj.Project.BuildEnv) != 0 || !rj.Project.BuildNetList || len(rj.Project.BuildNetHosts) != 0 {
				t.Fatalf("expected narrow follow-up job, got outside=%v project=%+v", rj.Issue.Outside, rj.Project)
			}
			if len(pAfter.Inputs) != 1 || len(pAfter.Inputs[0].Items) != 1 || pAfter.Inputs[0].Items[0].ID != inID {
				t.Fatalf("expected moved outside_job input delivered to follow-up job, got %+v", pAfter.Inputs)
			}
			e.ok(e.RunnerEnd(ctx, f.ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: "done"}))
		})
	})
}

func TestHandoverKeepsReviewJobsAndChats(t *testing.T) {
	for _, reviewState := range []string{jobQueued, jobRunning} {
		t.Run("review_"+reviewState, func(t *testing.T) {
			each(t, func(t *testing.T, e *env) {
				ctx := t.Context()
				f := e.runnerSetup("Box", worksForMembers)
				reviewer := e.runnerAgent(e.owner, "ReviewerBot")
				bot2 := e.runnerAgent(e.owner, "Bot2")
				approvalBot := e.runnerAgent(e.owner, "ApprovalBot")
				member := e.join("Mia", "member")
				for _, ag := range []Actor{reviewer, bot2, approvalBot} {
					must(e.SetAgentSetup(ctx, e.owner, ag.UserID, AgentSetupInput{
						RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForMembers, Enabled: true,
					}))(t)
				}
				must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsReviewerID: &reviewer.UserID}))(t)

				is := e.issue("Reviewed task", IssueInput{StatusID: ptr(e.p.status("Todo"))})
				must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
				talkJob := must(e.PostTalkMessage(ctx, e.owner, e.p.ID, f.bot.UserID, "Keep this chat"))(t)

				revJobID := store.NewID()
				now := e.clock().UnixMilli()
				var startedAt, handedAt *int64
				attempt := int64(0)
				if reviewState == jobRunning {
					startedAt, handedAt, attempt = &now, &now, 1
				}
				e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, created_at, started_at, handed_at)
					VALUES (?, ?, ?, ?, ?, 'codex', 'review', ?, ?, '', ?, ?, ?)`,
					revJobID, reviewer.UserID, is.ID, e.p.ID, f.runner.ID, reviewState, attempt, now, startedAt, handedAt)

				checkKept := func(step string) {
					t.Helper()
					if rj := must(e.Job(ctx, e.owner, revJobID))(t); rj.State != reviewState {
						t.Fatalf("%s: expected review job to stay %s, got %s (%q)", step, reviewState, rj.State, rj.Detail)
					}
					if tj := must(e.Job(ctx, e.owner, talkJob.ID))(t); tj.State != jobQueued {
						t.Fatalf("%s: expected chat job to stay queued, got %s", step, tj.State)
					}
				}

				must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{AssigneeID: &bot2.UserID}))(t)
				checkKept("to bot2")

				must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{AssigneeID: &member.UserID}))(t)
				checkKept("to person")

				must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{AssigneeID: ptr("")}))(t)
				checkKept("to nobody")

				must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentApproval: ptr(true)}))(t)
				must(e.UpdateIssue(ctx, member, is.ID, IssueInput{AssigneeID: &approvalBot.UserID}))(t)
				checkKept("to approval agent")

				// Resolving the issue still cancels the review job.
				done := e.p.status("Done")
				must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{StatusID: &done}))(t)
				if rj := must(e.Job(ctx, e.owner, revJobID))(t); rj.State != jobCanceled {
					t.Fatalf("expected review job canceled when issue is resolved, got %s", rj.State)
				}
			})
		})
	}
}

func TestHandoverToPersonNobodyAndBack(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("Box", worksForMembers)
		bot2 := e.runnerAgent(e.owner, "Bot2")
		member := e.join("Mia", "member")
		must(e.SetAgentSetup(ctx, e.owner, bot2.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForMembers, Enabled: true,
		}))(t)

		// 1. Hand over to a person, then back to bot1: old unread message stays on canceled job and is not re-sent.
		is1 := e.issue("To person and back", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		must(e.UpdateIssue(ctx, e.owner, is1.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
		j1 := f.jobID(is1.ID)
		must(e.MessageJob(ctx, e.owner, j1, "stay on j1"))(t)

		must(e.UpdateIssue(ctx, e.owner, is1.ID, IssueInput{AssigneeID: &member.UserID}))(t)
		if got := must(e.Job(ctx, e.owner, j1))(t); got.State != jobCanceled || got.Detail != jobCanceledReassignedDetail {
			t.Fatalf("expected j1 canceled on handover to person, got %s (%q)", got.State, got.Detail)
		}
		if poll := f.poll("inst-person", nil, 2); len(poll.Jobs) != 0 {
			t.Fatalf("expected nothing started for person handover, got %+v", poll.Jobs)
		}
		must(e.UpdateIssue(ctx, e.owner, is1.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
		poll1 := f.poll("inst-person", nil, 2)
		if len(poll1.Jobs) != 1 || poll1.Jobs[0].ID == j1 {
			t.Fatalf("expected fresh job for bot1, got %+v", poll1.Jobs)
		}
		if len(poll1.Inputs) != 0 {
			t.Fatalf("expected old unread message not re-sent after handover via person, got %+v", poll1.Inputs)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, poll1.Jobs[0].ID, RunnerEndInput{Attempt: poll1.Jobs[0].Attempt, Outcome: "done"}))

		// 2. Hand over to nobody, nothing starts.
		is2 := e.issue("To nobody", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		must(e.UpdateIssue(ctx, e.owner, is2.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
		j2 := f.jobID(is2.ID)
		must(e.MessageJob(ctx, e.owner, j2, "stay on j2"))(t)
		must(e.UpdateIssue(ctx, e.owner, is2.ID, IssueInput{AssigneeID: ptr("")}))(t)
		if got := must(e.Job(ctx, e.owner, j2))(t); got.State != jobCanceled || got.Detail != jobCanceledReassignedDetail {
			t.Fatalf("expected j2 canceled on unassign, got %s (%q)", got.State, got.Detail)
		}
		if n := e.count(`SELECT COUNT(*) FROM comments WHERE issue_id = ? AND body LIKE '%stay on j2%'`, is2.ID); n != 1 {
			t.Fatalf("expected unread message posted once as comment on unassigned issue, got %d", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE job_id = ? AND delivered_at IS NULL`, j2); n != 0 {
			t.Fatalf("expected posted message marked handled on j2, got %d unread", n)
		}

		// 3. Hand over bot1 -> bot2 -> bot1 while unread, then after read.
		is3 := e.issue("Ping pong", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		must(e.UpdateIssue(ctx, e.owner, is3.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
		a1 := f.jobID(is3.ID)
		must(e.MessageJob(ctx, e.owner, a1, "follow ping pong"))(t)

		must(e.UpdateIssue(ctx, e.owner, is3.ID, IssueInput{AssigneeID: &bot2.UserID}))(t)
		must(e.UpdateIssue(ctx, e.owner, is3.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
		pBack := f.poll("inst-person", nil, 2)
		if len(pBack.Jobs) != 1 || pBack.Jobs[0].Issue.ID != is3.ID || pBack.Jobs[0].Agent.ID != f.bot.UserID {
			t.Fatalf("expected bot1 job for %s after ping pong, got %+v", is3.ID, pBack.Jobs)
		}
		if len(pBack.Inputs) != 1 || len(pBack.Inputs[0].Items) != 1 || !strings.Contains(pBack.Inputs[0].Items[0].Text, "follow ping pong") {
			t.Fatalf("expected unread message carried back to bot1 once, got %+v", pBack.Inputs)
		}

		// Mark delivered, end bot1's job, hand to bot2: already-read message is not sent again.
		deliveredID := pBack.Inputs[0].Items[0].ID
		att := pBack.Jobs[0].Attempt
		e.ok(e.RunnerInputs(ctx, f.ra, pBack.Jobs[0].ID, RunnerInputsAck{Attempt: &att, Delivered: []string{deliveredID}}))
		e.ok(e.RunnerEnd(ctx, f.ra, pBack.Jobs[0].ID, RunnerEndInput{Attempt: att, Outcome: "done"}))
		must(e.UpdateIssue(ctx, e.owner, is3.ID, IssueInput{AssigneeID: &bot2.UserID}))(t)
		pRead := f.poll("inst-person", nil, 2)
		if len(pRead.Inputs) != 0 {
			t.Fatalf("expected already-read message not re-sent to bot2, got %+v", pRead.Inputs)
		}
	})
}

func TestHandoverConcurrentWithRunnerHandoff(t *testing.T) {
	t.Run("reassigned agent jobs of any non-review reason are canceled while review stays", func(t *testing.T) {
		for _, tc := range []struct {
			reason     string
			wantCancel bool
		}{
			{"assigned", true},
			{"message", true},
			{"resume", true},
			{"limit", true},
			{"retry", true},
			{jobReasonReviewChanges, true},
			{"ci", true},
			{"conflict", true},
			{jobReasonPRComment, true},
			{"answered", true},
			{"agent_message", true},
			{jobReasonReview, false},
			{jobReasonMerge, false},
		} {
			t.Run(tc.reason, func(t *testing.T) {
				each(t, func(t *testing.T, e *env) {
					ctx := t.Context()
					f := e.runnerSetup("Box", worksForMembers)
					ada := e.join("Ada", "member")
					if tc.reason == jobReasonReview {
						must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsReviewerID: &f.bot.UserID}))(t)
					} else if tc.reason == jobReasonMerge {
						must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{
							AgentsRights: ptr(rightsFull),
							AgentsMerge:  ptr(mergeTopAgent),
						}))(t)
						must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{Role: "Lead", AgentID: f.bot.UserID, Duty: dutyWorks}))(t)
					}
					is := e.issue("Race "+tc.reason, IssueInput{StatusID: ptr(e.p.status("Todo"))})
					must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
					j1ID := f.jobID(is.ID)
					e.sql(`UPDATE agent_jobs SET reason = ? WHERE id = ?`, tc.reason, j1ID)
					e.sql(`UPDATE issues SET assignee_id = ? WHERE id = ?`, ada.UserID, is.ID)
					e.sql(`INSERT INTO events (id, workspace_id, project_id, issue_id, via, kind, field, old_value, new_value, created_at)
						VALUES (?, ?, ?, ?, 'web', 'issue.updated', 'assignee_id', ?, ?, ?)`,
						store.NewID(), e.ws.ID, e.p.ID, is.ID, f.bot.UserID, ada.UserID, e.clock().UnixMilli())

					poll := f.poll("inst-race-"+tc.reason, nil, 2)
					if tc.wantCancel {
						if len(poll.Jobs) != 0 {
							t.Fatalf("expected %s job not handed out, got %+v", tc.reason, poll.Jobs)
						}
						if j := must(e.Job(ctx, e.owner, j1ID))(t); j.State != jobCanceled || j.Detail != jobCanceledReassignedDetail {
							t.Fatalf("expected %s job canceled with %q, got state=%s detail=%q", tc.reason, jobCanceledReassignedDetail, j.State, j.Detail)
						}
					} else if len(poll.Jobs) != 1 || poll.Jobs[0].ID != j1ID {
						t.Fatalf("expected %s job %s handed out, got %+v", tc.reason, j1ID, poll.Jobs)
					}
				})
			})
		}
	})

	t.Run("mentioned agent after restart and retried review keep running", func(t *testing.T) {
		each(t, func(t *testing.T, e *env) {
			ctx := t.Context()
			f := e.runnerSetup("Box", worksForMembers)
			ada := e.join("Ada", "member")
			is := e.issue("Mentioned restart", IssueInput{StatusID: ptr(e.p.status("Todo")), AssigneeID: &ada.UserID})
			// Agent was never the assignee; its job became resume after a runner restart.
			mentionJobID := store.NewID()
			now := e.clock().UnixMilli()
			e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, created_at)
				VALUES (?, ?, ?, ?, ?, 'codex', 'resume', 'queued', 1, '', ?)`,
				mentionJobID, f.bot.UserID, is.ID, e.p.ID, f.runner.ID, now)
			pMention := f.poll("inst-mention", nil, 2)
			if len(pMention.Jobs) != 1 || pMention.Jobs[0].ID != mentionJobID {
				t.Fatalf("mentioned agent job after restart must start, got %+v", pMention.Jobs)
			}
			e.ok(e.RunnerEnd(ctx, f.ra, mentionJobID, RunnerEndInput{Attempt: pMention.Jobs[0].Attempt, Outcome: "done"}))

			// Retried review job keeps review reason and starts even when assigned to another person.
			must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsReviewerID: &f.bot.UserID}))(t)
			isRev := e.issue("Retried review", IssueInput{StatusID: ptr(e.p.status("In Review")), AssigneeID: &ada.UserID})
			revJobID := store.NewID()
			e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, created_at)
				VALUES (?, ?, ?, ?, ?, 'codex', ?, 'failed', 1, 'boom', ?)`,
				revJobID, f.bot.UserID, isRev.ID, e.p.ID, f.runner.ID, jobReasonReview, now)
			retried := must(e.RetryJob(ctx, e.owner, revJobID))(t)
			if retried.Reason != jobReasonReview {
				t.Fatalf("expected retried review to keep reason %q, got %q", jobReasonReview, retried.Reason)
			}
			pRev := f.poll("inst-rev", nil, 2)
			if len(pRev.Jobs) != 1 || pRev.Jobs[0].ID != retried.ID {
				t.Fatalf("retried review job must start, got %+v", pRev.Jobs)
			}
		})
	})

	t.Run("concurrent UpdateIssue and PollRunner never start both agents", func(t *testing.T) {
		each(t, func(t *testing.T, e *env) {
			ctx := t.Context()
			e.pollTimeout = time.Millisecond
			f := e.runnerSetup("Box", worksForMembers)
			bot2 := e.runnerAgent(e.owner, "Bot2")
			must(e.SetAgentSetup(ctx, e.owner, bot2.UserID, AgentSetupInput{
				RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForMembers, Enabled: true,
			}))(t)
			must(e.UpdateRunner(ctx, e.owner, f.runner.ID, RunnerInput{MaxJobs: ptr(int64(4))}))(t)

			is := e.issue("Concurrent handover", IssueInput{StatusID: ptr(e.p.status("Todo"))})
			must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
			oldJobID := f.jobID(is.ID)
			must(e.MessageJob(ctx, e.owner, oldJobID, "race message"))(t)

			start := make(chan struct{})
			var wg sync.WaitGroup
			errCh := make(chan error, 2)
			pollCh := make(chan RunnerPollOutput, 1)
			wg.Add(2)
			go func() {
				defer wg.Done()
				<-start
				_, err := e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{AssigneeID: &bot2.UserID})
				errCh <- err
			}()
			go func() {
				defer wg.Done()
				<-start
				out, err := e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-conc", Free: 4})
				pollCh <- out
				errCh <- err
			}()
			close(start)
			wg.Wait()
			close(errCh)
			for err := range errCh {
				if err != nil {
					t.Fatalf("concurrent call failed: %v", err)
				}
			}

			polled := <-pollCh
			var agents []string
			for _, rj := range polled.Jobs {
				agents = append(agents, rj.Agent.ID)
			}
			if slices.Contains(agents, f.bot.UserID) && slices.Contains(agents, bot2.UserID) {
				t.Fatalf("both agents started concurrently: %+v", polled.Jobs)
			}
			handedCount := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND (state = 'running' OR (state = 'queued' AND handed_at IS NOT NULL))`, is.ID)
			if handedCount > 1 {
				t.Fatalf("expected at most 1 handed/running job on issue, got %d", handedCount)
			}

			oldJob := must(e.Job(ctx, e.owner, oldJobID))(t)
			var bot2Job AgentJob
			e.ok(e.DB.Q().Get(ctx, &bot2Job, jobSelect+`WHERE j.issue_id = ? AND j.agent_id = ?`, is.ID, bot2.UserID))
			if oldJob.State == jobCanceled {
				if oldJob.Detail != jobCanceledReassignedDetail {
					t.Fatalf("expected old job canceled with %q, got %q", jobCanceledReassignedDetail, oldJob.Detail)
				}
				if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE job_id = ? AND body = 'race message'`, bot2Job.ID); n != 1 {
					t.Fatalf("expected unread message moved to bot2 job when handover won, got %d", n)
				}
			} else if bot2Job.State == jobQueued && bot2Job.Detail != waitIssueBusy {
				t.Fatalf("expected bot2 job waiting for old active job (%q), got state=%s detail=%q", waitIssueBusy, bot2Job.State, bot2Job.Detail)
			}
		})
	})
}

func TestHandoverTalkWaiterNotLeftWaiting(t *testing.T) {
	t.Run("handover to another agent closes waiter and delivers no_answer immediately", func(t *testing.T) {
		each(t, func(t *testing.T, e *env) {
			ctx := t.Context()
			tf := newTalkTeam(t, e)
			talkJob := must(e.PostTalkMessage(ctx, e.owner, e.p.ID, tf.top.UserID, "Ask worker one"))(t)
			_, talkKey := tf.startJob(t, talkJob.ID)

			askRes := must(e.MessageAgent(ctx, talkKey, MessageAgentInput{To: tf.w1.UserID, Task: tf.issue1.ID, Text: "Status please?"}))(t)
			if !askRes.Queued {
				t.Fatalf("expected queued job for w1, got %+v", askRes)
			}
			var qInputID string
			e.ok(e.DB.Q().Get(ctx, &qInputID, `SELECT id FROM agent_job_inputs WHERE job_id = ? AND kind = 'agent_message'`, askRes.JobID))

			// Hand the issue over from w1 to w2 while w1's job is still queued.
			must(e.UpdateIssue(ctx, e.owner, tf.issue1.ID, IssueInput{AssigneeID: &tf.w1.UserID}))(t)
			must(e.UpdateIssue(ctx, e.owner, tf.issue1.ID, IssueInput{AssigneeID: &tf.w2.UserID}))(t)

			var waiter struct {
				State        string `db:"state"`
				Reason       string `db:"reason"`
				NoticeSentAt *int64 `db:"notice_sent_at"`
			}
			e.ok(e.DB.Q().Get(ctx, &waiter, `SELECT state, reason, notice_sent_at FROM talk_waiters WHERE question_input_id = ?`, qInputID))
			if waiter.State != "no_answer" || waiter.Reason != talkNoAnswerJobEnded || waiter.NoticeSentAt == nil {
				t.Fatalf("expected waiter closed and notice delivered immediately, got %+v", waiter)
			}
			talk := must(e.ProjectTalk(ctx, e.owner, e.p.ID, tf.top.UserID))(t)
			if len(talk.WaitingFor) != 0 {
				t.Fatalf("expected talk no longer waiting for w1, got %+v", talk.WaitingFor)
			}
			if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs inp JOIN agent_jobs j ON j.id = inp.job_id WHERE j.talk_id = ? AND inp.kind = ? AND inp.author_id = ?`,
				*talkJob.TalkID, inputKindTalkNoAnswer, tf.w1.UserID); n != 1 {
				t.Fatalf("expected 1 talk_no_answer notice for w1, got %d", n)
			}

			// The unread question moved to w2's job with author and meta intact.
			var moved struct {
				JobID    string  `db:"job_id"`
				AuthorID *string `db:"author_id"`
				Meta     string  `db:"meta"`
			}
			e.ok(e.DB.Q().Get(ctx, &moved, `SELECT job_id, author_id, meta FROM agent_job_inputs WHERE id = ?`, qInputID))
			if moved.JobID == askRes.JobID || deref(moved.AuthorID) != tf.top.UserID || !fromJSON[agentMessageMeta](moved.Meta).FromTalk {
				t.Fatalf("expected question moved to w2 with author and meta intact, got %+v", moved)
			}
		})
	})

	t.Run("handover to person while worker job runs closes waiter immediately", func(t *testing.T) {
		each(t, func(t *testing.T, e *env) {
			ctx := t.Context()
			tf := newTalkTeam(t, e)
			member := e.join("Mia", "member")
			talkJob := must(e.PostTalkMessage(ctx, e.owner, e.p.ID, tf.top.UserID, "Ask running worker"))(t)
			_, talkKey := tf.startJob(t, talkJob.ID)

			must(e.UpdateIssue(ctx, e.owner, tf.issue1.ID, IssueInput{AssigneeID: &tf.w1.UserID}))(t)
			askRes := must(e.MessageAgent(ctx, talkKey, MessageAgentInput{To: tf.w1.UserID, Task: tf.issue1.ID, Text: "Still working?"}))(t)
			tf.startJob(t, askRes.JobID)

			must(e.UpdateIssue(ctx, e.owner, tf.issue1.ID, IssueInput{AssigneeID: &member.UserID}))(t)
			talk := must(e.ProjectTalk(ctx, e.owner, e.p.ID, tf.top.UserID))(t)
			if len(talk.WaitingFor) != 0 {
				t.Fatalf("expected talk no longer waiting after handover to person, got %+v", talk.WaitingFor)
			}
			if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs inp JOIN agent_jobs j ON j.id = inp.job_id WHERE j.talk_id = ? AND inp.kind = ? AND inp.author_id = ?`,
				*talkJob.TalkID, inputKindTalkNoAnswer, tf.w1.UserID); n != 1 {
				t.Fatalf("expected 1 talk_no_answer notice for w1, got %d", n)
			}
		})
	})
}

func TestHandoverFollowUpApprovalReviewAndReadableComments(t *testing.T) {
	t.Run("old running job ending with unread agent_message does not restart old agent and delivers once to new agent", func(t *testing.T) {
		each(t, func(t *testing.T, e *env) {
			ctx := t.Context()
			f := e.runnerSetup("Box", worksForMembers)
			bot2 := e.runnerAgent(e.owner, "Bot2")
			sender := e.runnerAgent(e.owner, "Sender")
			must(e.SetAgentSetup(ctx, e.owner, bot2.UserID, AgentSetupInput{
				RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForMembers, Enabled: true,
			}))(t)

			is := e.issue("Running handover", IssueInput{StatusID: ptr(e.p.status("Todo"))})
			must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
			p1 := f.poll("inst-fu", nil, 2)
			j1 := p1.Jobs[0]
			now := e.clock().UnixMilli()
			inID := store.NewID()
			e.sql(`INSERT INTO agent_job_inputs (id, job_id, kind, body, author_id, outside, outside_job, created_at)
				VALUES (?, ?, 'agent_message', 'late agent note', ?, TRUE, TRUE, ?)`, inID, j1.ID, sender.UserID, now)

			must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{AssigneeID: &bot2.UserID}))(t)
			e.ok(e.RunnerEnd(ctx, f.ra, j1.ID, RunnerEndInput{Attempt: j1.Attempt, Outcome: "done"}))

			if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND agent_id = ? AND state IN ('queued', 'running', 'waiting')`, is.ID, f.bot.UserID); n != 0 {
				t.Fatalf("old agent must not start a follow-up job after handover, got %d", n)
			}
			p2 := f.poll("inst-fu", nil, 2)
			if len(p2.Jobs) != 1 || p2.Jobs[0].Agent.ID != bot2.UserID {
				t.Fatalf("expected only bot2 job handed out, got %+v", p2.Jobs)
			}
			var got struct {
				JobID      string  `db:"job_id"`
				AuthorID   *string `db:"author_id"`
				Outside    bool    `db:"outside"`
				OutsideJob bool    `db:"outside_job"`
			}
			e.ok(e.DB.Q().Get(ctx, &got, `SELECT job_id, author_id, outside, outside_job FROM agent_job_inputs WHERE id = ?`, inID))
			if got.JobID != p2.Jobs[0].ID || deref(got.AuthorID) != sender.UserID || !got.Outside || !got.OutsideJob {
				t.Fatalf("unexpected moved agent_message: %+v", got)
			}
		})
	})

	t.Run("handoff cancellation approval and open review job deliver unread messages once", func(t *testing.T) {
		each(t, func(t *testing.T, e *env) {
			ctx := t.Context()
			f := e.runnerSetup("Box", worksForMembers)
			bot2 := e.runnerAgent(e.owner, "Bot2")
			mia := e.join("Mia", "member")
			must(e.SetAgentSetup(ctx, e.owner, bot2.UserID, AgentSetupInput{
				RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForMembers, Enabled: true,
			}))(t)

			// 1. Running job re-queued and canceled at handoff forwards unread message to bot2.
			isRace := e.issue("Handoff race msg", IssueInput{StatusID: ptr(e.p.status("Todo"))})
			must(e.UpdateIssue(ctx, e.owner, isRace.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
			jOld := f.jobID(isRace.ID)
			raceMsgID := store.NewID()
			now := e.clock().UnixMilli()
			e.sql(`INSERT INTO agent_job_inputs (id, job_id, kind, body, author_id, outside, outside_job, created_at)
				VALUES (?, ?, 'message', 'from handoff cancel', ?, TRUE, FALSE, ?)`, raceMsgID, jOld, mia.UserID, now)
			e.sql(`UPDATE agent_jobs SET state = 'running', handed_at = ? WHERE id = ?`, now, jOld)
			must(e.UpdateIssue(ctx, e.owner, isRace.ID, IssueInput{AssigneeID: &bot2.UserID}))(t)
			e.sql(`UPDATE agent_jobs SET state = 'queued', handed_at = NULL WHERE id = ?`, jOld)
			pRace := f.poll("inst-hr", nil, 2)
			var jNewID string
			for _, rj := range pRace.Jobs {
				if rj.Agent.ID == bot2.UserID {
					jNewID = rj.ID
				}
			}
			if jNewID == "" {
				t.Fatalf("expected bot2 job started, got %+v", pRace.Jobs)
			}
			var raceIn struct {
				JobID    string  `db:"job_id"`
				AuthorID *string `db:"author_id"`
				Outside  bool    `db:"outside"`
			}
			e.ok(e.DB.Q().Get(ctx, &raceIn, `SELECT job_id, author_id, outside FROM agent_job_inputs WHERE id = ?`, raceMsgID))
			if raceIn.JobID != jNewID || deref(raceIn.AuthorID) != mia.UserID || !raceIn.Outside {
				t.Fatalf("expected handoff-canceled unread input delivered to bot2 with marks, got %+v (want job %s)", raceIn, jNewID)
			}
			att1 := int64(1)
			e.ok(e.RunnerInputs(ctx, f.ra, jNewID, RunnerInputsAck{Attempt: &att1, Delivered: []string{raceMsgID}}))
			e.ok(e.RunnerEnd(ctx, f.ra, jNewID, RunnerEndInput{Attempt: 1, Outcome: "done"}))

			// 2. Handover requiring approval holds message until ApproveAgent, then delivers once.
			must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentApproval: ptr(true)}))(t)
			isApp := e.issue("Approval carry", IssueInput{StatusID: ptr(e.p.status("Todo"))})
			must(e.UpdateIssue(ctx, e.owner, isApp.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
			jAppOld := f.jobID(isApp.ID)
			appMsgID := store.NewID()
			e.sql(`INSERT INTO agent_job_inputs (id, job_id, kind, body, author_id, outside, outside_job, created_at)
				VALUES (?, ?, 'message', 'after approval', ?, TRUE, TRUE, ?)`, appMsgID, jAppOld, mia.UserID, now)
			must(e.UpdateIssue(ctx, mia, isApp.ID, IssueInput{AssigneeID: &bot2.UserID}))(t)
			if e.load(isApp.ID).AgentState == nil || *e.load(isApp.ID).AgentState != agentNeedsApproval {
				t.Fatalf("expected needs_approval, got %+v", e.load(isApp.ID).AgentState)
			}
			must(e.ApproveAgent(ctx, e.owner, isApp.ID))(t)
			pApp := f.poll("inst-hr", nil, 2)
			if len(pApp.Jobs) != 1 || pApp.Jobs[0].Issue.ID != isApp.ID || pApp.Jobs[0].Agent.ID != bot2.UserID {
				t.Fatalf("expected bot2 job after approval, got %+v", pApp.Jobs)
			}
			var appIn struct {
				JobID      string  `db:"job_id"`
				AuthorID   *string `db:"author_id"`
				Outside    bool    `db:"outside"`
				OutsideJob bool    `db:"outside_job"`
			}
			e.ok(e.DB.Q().Get(ctx, &appIn, `SELECT job_id, author_id, outside, outside_job FROM agent_job_inputs WHERE id = ?`, appMsgID))
			if appIn.JobID != pApp.Jobs[0].ID || deref(appIn.AuthorID) != mia.UserID || !appIn.Outside || !appIn.OutsideJob {
				t.Fatalf("expected message delivered once after approval with marks, got %+v", appIn)
			}
			att2 := pApp.Jobs[0].Attempt
			e.ok(e.RunnerInputs(ctx, f.ra, pApp.Jobs[0].ID, RunnerInputsAck{Attempt: &att2, Delivered: []string{appMsgID}}))
			e.ok(e.RunnerEnd(ctx, f.ra, pApp.Jobs[0].ID, RunnerEndInput{Attempt: att2, Outcome: "done"}))

			// 3. New agent with an open review job does not receive the message on the review job;
			// its subsequent non-review job receives it once.
			must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentApproval: ptr(false), AgentsReviewerID: &bot2.UserID}))(t)
			isRev := e.issue("Review open carry", IssueInput{StatusID: ptr(e.p.status("In Review"))})
			must(e.UpdateIssue(ctx, e.owner, isRev.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
			jRevOld := f.jobID(isRev.ID)
			revMsgID := store.NewID()
			e.sql(`INSERT INTO agent_job_inputs (id, job_id, kind, body, author_id, created_at)
				VALUES (?, ?, 'message', 'not for review job', ?, ?)`, revMsgID, jRevOld, mia.UserID, now)
			revJobID := store.NewID()
			e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, created_at)
				VALUES (?, ?, ?, ?, ?, 'codex', ?, 'queued', 0, '', ?)`, revJobID, bot2.UserID, isRev.ID, e.p.ID, f.runner.ID, jobReasonReview, now)
			must(e.UpdateIssue(ctx, e.owner, isRev.ID, IssueInput{AssigneeID: &bot2.UserID}))(t)
			if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE job_id = ? AND kind IN ('message', 'agent_message', 'pr_comment')`, revJobID); n != 0 {
				t.Fatalf("review job must not receive handed-over messages, got %d", n)
			}
			pRev := f.poll("inst-hr", nil, 2)
			var bot2WorkID string
			var revAtt int64
			for _, rj := range pRev.Jobs {
				if rj.ID == revJobID {
					revAtt = rj.Attempt
				} else if rj.Agent.ID == bot2.UserID && rj.Issue.ID == isRev.ID {
					bot2WorkID = rj.ID
				}
			}
			if bot2WorkID == "" {
				if revAtt == 0 {
					t.Fatalf("expected review job %s handed out, got %+v", revJobID, pRev.Jobs)
				}
				e.ok(e.RunnerEnd(ctx, f.ra, revJobID, RunnerEndInput{Attempt: revAtt, Outcome: "done"}))
				pWork := f.poll("inst-hr", nil, 2)
				if len(pWork.Jobs) != 1 || pWork.Jobs[0].Issue.ID != isRev.ID || pWork.Jobs[0].Agent.ID != bot2.UserID {
					t.Fatalf("expected bot2 non-review job after review, got %+v", pWork.Jobs)
				}
				bot2WorkID = pWork.Jobs[0].ID
			}
			var gotRevJobID string
			e.ok(e.DB.Q().Get(ctx, &gotRevJobID, `SELECT job_id FROM agent_job_inputs WHERE id = ?`, revMsgID))
			if gotRevJobID != bot2WorkID {
				t.Fatalf("expected message swept to bot2 work job %s, got %s", bot2WorkID, gotRevJobID)
			}
		})
	})

	t.Run("handover to person or nobody posts unread message and pr_comment on the issue once", func(t *testing.T) {
		each(t, func(t *testing.T, e *env) {
			ctx := t.Context()
			f := e.runnerSetup("Box", worksForMembers)
			mia := e.join("Mia", "member")
			now := e.clock().UnixMilli()

			is := e.issue("Readable on issue", IssueInput{StatusID: ptr(e.p.status("Todo"))})
			must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
			jOld := f.jobID(is.ID)
			must(e.MessageJob(ctx, mia, jOld, "important human note"))(t)
			e.sql(`INSERT INTO agent_job_inputs (id, job_id, kind, body, author_id, created_at)
				VALUES (?, ?, 'pr_comment', 'review comment on PR #7', ?, ?)`, store.NewID(), jOld, mia.UserID, now+1)

			must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{AssigneeID: &mia.UserID}))(t)
			if n := e.count(`SELECT COUNT(*) FROM comments WHERE issue_id = ? AND author_id = ? AND body LIKE '%important human note%'`, is.ID, mia.UserID); n != 1 {
				t.Fatalf("expected person message readable once as comment on issue, got %d", n)
			}
			if n := e.count(`SELECT COUNT(*) FROM comments WHERE issue_id = ? AND author_id = ? AND body LIKE '%review comment on PR #7%'`, is.ID, mia.UserID); n != 1 {
				t.Fatalf("expected pr_comment readable once as comment on issue, got %d", n)
			}
			// Reassigning back to agent does not re-send already posted comments.
			must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
			pBack := f.poll("inst-readable", nil, 2)
			if len(pBack.Inputs) != 0 {
				t.Fatalf("expected posted comments not re-sent as unread inputs, got %+v", pBack.Inputs)
			}
		})
	})
}

func TestHandoverUndeliveredAgentMessages(t *testing.T) {
	t.Run("in review reassignment notifies running sender and never delivers twice", func(t *testing.T) {
		each(t, func(t *testing.T, e *env) {
			ctx := t.Context()
			tf := newTalkTeam(t, e)
			must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsReviewerID: &tf.top.UserID, AgentsSide: ptr(true)}))(t)

			// Replay of the short event sequence:
			// issue1 assigned to w1 -> w1 runs and finishes -> issue1 enters review with queued review job for top.
			must(e.UpdateIssue(ctx, e.owner, tf.issue1.ID, IssueInput{AssigneeID: &tf.w1.UserID}))(t)
			j1, _ := tf.startJob(t, tf.f.jobID(tf.issue1.ID))
			e.ok(e.RunnerEnd(ctx, tf.f.ra, j1.ID, RunnerEndInput{Attempt: j1.Attempt, Outcome: "done"}))
			inReview := e.p.status("In Review")
			must(e.UpdateIssue(ctx, e.owner, tf.issue1.ID, IssueInput{StatusID: &inReview}))(t)
			revJobID := store.NewID()
			now := e.clock().UnixMilli()
			e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, created_at)
				VALUES (?, ?, ?, ?, ?, 'codex', ?, 'queued', 0, '', ?)`,
				revJobID, tf.top.UserID, tf.issue1.ID, e.p.ID, tf.f.runner.ID, jobReasonReview, now)

			// w2 starts working on issue2 and sends message_agent to w1 on issue1.
			must(e.UpdateIssue(ctx, e.owner, tf.issue2.ID, IssueInput{AssigneeID: &tf.w2.UserID}))(t)
			j2, w2Key := tf.startJob(t, tf.f.jobID(tf.issue2.ID))
			msgRes := must(e.MessageAgent(ctx, w2Key, MessageAgentInput{
				To: tf.w1.UserID, Task: tf.issue1.ID, Text: "Heads up on API task",
			}))(t)
			if !msgRes.Queued || msgRes.JobID == "" {
				t.Fatalf("expected queued agent_message job for w1, got %+v", msgRes)
			}
			var msgInputID string
			e.ok(e.DB.Q().Get(ctx, &msgInputID, `SELECT id FROM agent_job_inputs WHERE job_id = ? AND kind = 'agent_message'`, msgRes.JobID))

			// Reassign issue1 from w1 to top (who only holds the queued review job on issue1).
			must(e.UpdateIssue(ctx, e.owner, tf.issue1.ID, IssueInput{AssigneeID: &tf.top.UserID}))(t)

			oldJob := must(e.Job(ctx, e.owner, msgRes.JobID))(t)
			if oldJob.State != jobCanceled || oldJob.Detail != jobCanceledReassignedDetail {
				t.Fatalf("expected w1 agent_message job canceled with %q, got state=%s detail=%q", jobCanceledReassignedDetail, oldJob.State, oldJob.Detail)
			}
			var deliveredAt *int64
			e.ok(e.DB.Q().Get(ctx, &deliveredAt, `SELECT delivered_at FROM agent_job_inputs WHERE id = ?`, msgInputID))
			if deliveredAt == nil {
				t.Fatal("expected unread agent_message marked handled after notifying sender")
			}
			if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE job_id = ? AND kind IN ('message', 'agent_message', 'pr_comment')`, revJobID); n != 0 {
				t.Fatalf("review job must not receive handed-over messages, got %d", n)
			}
			if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'agent.message_undelivered' AND field = 'reassigned_review' AND old_value = ? AND new_value = ?`,
				tf.issue1.ID, tf.w1.UserID, tf.w2.UserID); n != 1 {
				t.Fatalf("expected 1 agent.message_undelivered event on %s, got %d", tf.issue1.Key, n)
			}

			// Poll returns the message_undelivered notice to w2's running job on issue2.
			pNotice := tf.pollRunning(t, 4)
			var gotNotice string
			for _, bi := range pNotice.Inputs {
				if bi.Job != j2.ID {
					continue
				}
				for _, item := range bi.Items {
					if item.Kind == inputKindMessageUndelivered {
						gotNotice = item.Text
					}
				}
			}
			for _, want := range []string{"WorkerOne", tf.issue1.Key, "review", "not delivered"} {
				if !strings.Contains(gotNotice, want) {
					t.Fatalf("expected undelivered notice on w2 job containing %q, got %q (inputs=%+v)", want, gotNotice, pNotice.Inputs)
				}
			}
			tf.ackInputs(t, pNotice.Inputs)

			// Finishing top's review job and starting its follow-up work job must not re-deliver msgInputID.
			var revAtt int64
			for _, rj := range pNotice.Jobs {
				if rj.ID == revJobID {
					revAtt = rj.Attempt
				}
			}
			if revAtt == 0 {
				revJob, _ := tf.startJob(t, revJobID)
				revAtt = revJob.Attempt
			}
			e.ok(e.RunnerEnd(ctx, tf.f.ra, revJobID, RunnerEndInput{Attempt: revAtt, Outcome: "done"}))
			pAfter := tf.pollRunning(t, 4)
			for _, bi := range pAfter.Inputs {
				for _, item := range bi.Items {
					if item.ID == msgInputID {
						t.Fatalf("expected msgInputID %s not delivered a second time, got %+v", msgInputID, item)
					}
				}
			}
			var curJobID string
			e.ok(e.DB.Q().Get(ctx, &curJobID, `SELECT job_id FROM agent_job_inputs WHERE id = ?`, msgInputID))
			if curJobID != msgRes.JobID {
				t.Fatalf("expected handled agent_message to stay on canceled job %s, moved to %s", msgRes.JobID, curJobID)
			}
		})
	})

	t.Run("already read agent_message is not reported as lost", func(t *testing.T) {
		each(t, func(t *testing.T, e *env) {
			ctx := t.Context()
			tf := newTalkTeam(t, e)
			must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsReviewerID: &tf.top.UserID, AgentsSide: ptr(true)}))(t)
			inReview := e.p.status("In Review")
			must(e.UpdateIssue(ctx, e.owner, tf.issue1.ID, IssueInput{StatusID: &inReview, AssigneeID: &tf.w1.UserID}))(t)
			j1, _ := tf.startJob(t, tf.f.jobID(tf.issue1.ID))

			must(e.UpdateIssue(ctx, e.owner, tf.issue2.ID, IssueInput{AssigneeID: &tf.w2.UserID}))(t)
			_, w2Key := tf.startJob(t, tf.f.jobID(tf.issue2.ID))
			msgRes := must(e.MessageAgent(ctx, w2Key, MessageAgentInput{
				To: tf.w1.UserID, Task: tf.issue1.ID, Text: "Already read message",
			}))(t)
			var msgInputID string
			e.ok(e.DB.Q().Get(ctx, &msgInputID, `SELECT id FROM agent_job_inputs WHERE job_id = ? AND kind = 'agent_message'`, msgRes.JobID))
			// Deliver and acknowledge the message while w1 runs.
			pRead := tf.pollRunning(t, 4)
			tf.ackInputs(t, pRead.Inputs)

			// Queue a review job for top and reassign issue1 to top, then end w1's job.
			revJobID := store.NewID()
			now := e.clock().UnixMilli()
			e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, created_at)
				VALUES (?, ?, ?, ?, ?, 'codex', ?, 'queued', 0, '', ?)`,
				revJobID, tf.top.UserID, tf.issue1.ID, e.p.ID, tf.f.runner.ID, jobReasonReview, now)
			must(e.UpdateIssue(ctx, e.owner, tf.issue1.ID, IssueInput{AssigneeID: &tf.top.UserID}))(t)
			e.ok(e.RunnerEnd(ctx, tf.f.ra, j1.ID, RunnerEndInput{Attempt: j1.Attempt, Outcome: "done"}))

			if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE kind = ?`, inputKindMessageUndelivered); n != 0 {
				t.Fatalf("expected 0 message_undelivered inputs for read message, got %d", n)
			}
			if n := e.count(`SELECT COUNT(*) FROM events WHERE kind = 'agent.message_undelivered'`); n != 0 {
				t.Fatalf("expected 0 agent.message_undelivered events for read message, got %d", n)
			}
		})
	})

	t.Run("no open sender job, connected program sender, and talk sender", func(t *testing.T) {
		each(t, func(t *testing.T, e *env) {
			ctx := t.Context()
			tf := newTalkTeam(t, e)
			must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsReviewerID: &tf.top.UserID, AgentsSide: ptr(true)}))(t)
			inReview := e.p.status("In Review")
			now := e.clock().UnixMilli()

			// 1. Runner sender whose own issue job already ended gets a queued message_undelivered job.
			must(e.UpdateIssue(ctx, e.owner, tf.issue1.ID, IssueInput{StatusID: &inReview, AssigneeID: &tf.w1.UserID}))(t)
			j1, _ := tf.startJob(t, tf.f.jobID(tf.issue1.ID))
			e.ok(e.RunnerEnd(ctx, tf.f.ra, j1.ID, RunnerEndInput{Attempt: j1.Attempt, Outcome: "done"}))
			rev1 := store.NewID()
			e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, created_at)
				VALUES (?, ?, ?, ?, ?, 'codex', ?, 'queued', 0, '', ?)`,
				rev1, tf.top.UserID, tf.issue1.ID, e.p.ID, tf.f.runner.ID, jobReasonReview, now)

			must(e.UpdateIssue(ctx, e.owner, tf.issue2.ID, IssueInput{AssigneeID: &tf.w2.UserID}))(t)
			j2, w2Key := tf.startJob(t, tf.f.jobID(tf.issue2.ID))
			must(e.MessageAgent(ctx, w2Key, MessageAgentInput{To: tf.w1.UserID, Task: tf.issue1.ID, Text: "Later check"}))(t)
			e.ok(e.RunnerEnd(ctx, tf.f.ra, j2.ID, RunnerEndInput{Attempt: j2.Attempt, Outcome: "done"}))

			must(e.UpdateIssue(ctx, e.owner, tf.issue1.ID, IssueInput{AssigneeID: &tf.top.UserID}))(t)
			var queuedNotice AgentJob
			e.ok(e.DB.Q().Get(ctx, &queuedNotice, jobSelect+`WHERE j.issue_id = ? AND j.agent_id = ? AND j.reason = ? AND j.state = 'queued'`,
				tf.issue2.ID, tf.w2.UserID, inputKindMessageUndelivered))
			pW2 := tf.pollRunning(t, 4)
			tf.ackInputs(t, pW2.Inputs)
			var foundJob bool
			for _, rj := range pW2.Jobs {
				if rj.ID == queuedNotice.ID {
					foundJob = true
					if !strings.Contains(rj.Prompt, "was not delivered") {
						t.Fatalf("expected undelivered prompt guidance, got %q", rj.Prompt)
					}
					e.ok(e.RunnerEnd(ctx, tf.f.ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: "done"}))
				}
			}
			if !foundJob {
				t.Fatalf("expected queued notice job %s handed out, got %+v", queuedNotice.ID, pW2.Jobs)
			}
			var foundItem bool
			for _, bi := range pW2.Inputs {
				if bi.Job == queuedNotice.ID && len(bi.Items) == 1 && bi.Items[0].Kind == inputKindMessageUndelivered && strings.Contains(bi.Items[0].Text, tf.issue1.Key) {
					foundItem = true
				}
			}
			if !foundItem {
				t.Fatalf("expected message_undelivered item on job %s, got %+v", queuedNotice.ID, pW2.Inputs)
			}

			// 2. Connected program sender receives an inbox-only agent.message_undelivered notification (no email).
			prog := e.agent(e.owner, "ProgSender")
			progKey := Actor{UserID: prog.UserID, Kind: "agent", agentType: agentProgram, KeyID: "k-prog-undeliv", Via: "mcp", Scopes: []string{ScopeRead, ScopeWrite}}
			must(e.SetAgentSetup(ctx, e.owner, tf.w1.UserID, AgentSetupInput{
				RunnerID: &tf.f.runner.ID, Program: "codex", WorksFor: worksForMembers, OwnPrograms: ptr(true), AtOnce: 4, Enabled: true,
			}))(t)
			must(e.UpdateIssue(ctx, e.owner, tf.issue3.ID, IssueInput{StatusID: &inReview, AssigneeID: &tf.w1.UserID}))(t)
			j3, _ := tf.startJob(t, tf.f.jobID(tf.issue3.ID))
			e.ok(e.RunnerEnd(ctx, tf.f.ra, j3.ID, RunnerEndInput{Attempt: j3.Attempt, Outcome: "done"}))
			rev3 := store.NewID()
			e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, created_at)
				VALUES (?, ?, ?, ?, ?, 'codex', ?, 'queued', 0, '', ?)`,
				rev3, tf.top.UserID, tf.issue3.ID, e.p.ID, tf.f.runner.ID, jobReasonReview, now)
			// Turn off assigned notifications to confirm agent.message_undelivered still lands in the program's inbox.
			e.sql(`INSERT INTO notification_settings (user_id, email, kinds) VALUES (?, TRUE, '[]')
				ON CONFLICT (user_id) DO UPDATE SET email = TRUE, kinds = '[]'`, prog.UserID)
			must(e.MessageAgent(ctx, progKey, MessageAgentInput{To: tf.w1.UserID, Task: tf.issue3.ID, Text: "Program ping"}))(t)
			must(e.UpdateIssue(ctx, e.owner, tf.issue3.ID, IssueInput{AssigneeID: &tf.top.UserID}))(t)

			if n := e.count(`SELECT COUNT(*) FROM notifications n JOIN events ev ON ev.id = n.event_id
				WHERE n.user_id = ? AND ev.issue_id = ? AND ev.kind = 'agent.message_undelivered' AND n.mail_waits = FALSE`,
				prog.UserID, tf.issue3.ID); n != 1 {
				t.Fatalf("expected 1 inbox-only agent.message_undelivered notification for connected program, got %d", n)
			}
			if n := e.count(`SELECT COUNT(*) FROM notification_mails WHERE user_id = ?`, prog.UserID); n != 0 {
				t.Fatalf("expected 0 emails queued for agent.message_undelivered, got %d", n)
			}

			// 3. Project talk sender gets only talk_no_answer (no duplicate message_undelivered notice).
			must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsReviewerID: &tf.w3.UserID}))(t)
			isTalk := e.issue("Talk review handover", IssueInput{StatusID: &inReview, AssigneeID: &tf.w1.UserID})
			jt, _ := tf.startJob(t, tf.f.jobID(isTalk.ID))
			e.ok(e.RunnerEnd(ctx, tf.f.ra, jt.ID, RunnerEndInput{Attempt: jt.Attempt, Outcome: "done"}))
			revTalk := store.NewID()
			e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, created_at)
				VALUES (?, ?, ?, ?, ?, 'codex', ?, 'queued', 0, '', ?)`,
				revTalk, tf.w3.UserID, isTalk.ID, e.p.ID, tf.f.runner.ID, jobReasonReview, now)
			talkJob := must(e.PostTalkMessage(ctx, e.owner, e.p.ID, tf.top.UserID, "Ask w1 in review"))(t)
			_, talkKey := tf.startJob(t, talkJob.ID)
			askRes := must(e.MessageAgent(ctx, talkKey, MessageAgentInput{To: tf.w1.UserID, Task: isTalk.ID, Text: "Status?"}))(t)
			must(e.UpdateIssue(ctx, e.owner, isTalk.ID, IssueInput{AssigneeID: &tf.w3.UserID}))(t)

			if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs inp JOIN agent_jobs j ON j.id = inp.job_id
				WHERE j.talk_id = ? AND inp.kind = ? AND inp.author_id = ?`, *talkJob.TalkID, inputKindTalkNoAnswer, tf.w1.UserID); n != 1 {
				t.Fatalf("expected 1 talk_no_answer notice for talk sender, got %d", n)
			}
			if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE kind = ? AND group_key IN (SELECT 'undelivered:' || id FROM agent_job_inputs WHERE job_id = ?)`,
				inputKindMessageUndelivered, askRes.JobID); n != 0 {
				t.Fatalf("expected 0 duplicate message_undelivered notices for talk sender, got %d", n)
			}
			if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'agent.message_undelivered'`, isTalk.ID); n != 0 {
				t.Fatalf("expected 0 agent.message_undelivered events for talk sender, got %d", n)
			}
		})
	})

	t.Run("person, nobody, and approval handovers", func(t *testing.T) {
		each(t, func(t *testing.T, e *env) {
			ctx := t.Context()
			tf := newTalkTeam(t, e)
			must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsSide: ptr(true)}))(t)
			mia := e.join("Mia", "member")

			must(e.UpdateIssue(ctx, e.owner, tf.issue2.ID, IssueInput{AssigneeID: &tf.w2.UserID}))(t)
			_, w2Key := tf.startJob(t, tf.f.jobID(tf.issue2.ID))

			// 1. Handover to a person notifies w2 and marks input handled so reassigning back does not re-deliver.
			must(e.UpdateIssue(ctx, e.owner, tf.issue1.ID, IssueInput{AssigneeID: &tf.w1.UserID}))(t)
			j1, _ := tf.startJob(t, tf.f.jobID(tf.issue1.ID))
			e.ok(e.RunnerEnd(ctx, tf.f.ra, j1.ID, RunnerEndInput{Attempt: j1.Attempt, Outcome: "done"}))
			mPerson := must(e.MessageAgent(ctx, w2Key, MessageAgentInput{To: tf.w1.UserID, Task: tf.issue1.ID, Text: "For person handover"}))(t)
			must(e.UpdateIssue(ctx, e.owner, tf.issue1.ID, IssueInput{AssigneeID: &mia.UserID}))(t)
			if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE job_id = ? AND kind = 'agent_message' AND delivered_at IS NULL`, mPerson.JobID); n != 0 {
				t.Fatalf("expected person handover to mark agent_message handled, got %d unread", n)
			}
			if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'agent.message_undelivered' AND field = 'reassigned_person'`, tf.issue1.ID); n != 1 {
				t.Fatalf("expected 1 reassigned_person event, got %d", n)
			}
			must(e.UpdateIssue(ctx, e.owner, tf.issue1.ID, IssueInput{AssigneeID: &tf.w1.UserID}))(t)
			if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE job_id = ? AND kind = 'agent_message'`, tf.f.jobID(tf.issue1.ID)); n != 0 {
				t.Fatalf("expected handled agent_message not re-delivered on reassign back, got %d", n)
			}

			// 2. Handover to nobody notifies w2 with unassigned.
			must(e.UpdateIssue(ctx, e.owner, tf.issue3.ID, IssueInput{AssigneeID: &tf.w1.UserID}))(t)
			j3, _ := tf.startJob(t, tf.f.jobID(tf.issue3.ID))
			e.ok(e.RunnerEnd(ctx, tf.f.ra, j3.ID, RunnerEndInput{Attempt: j3.Attempt, Outcome: "done"}))
			mNobody := must(e.MessageAgent(ctx, w2Key, MessageAgentInput{To: tf.w1.UserID, Task: tf.issue3.ID, Text: "For unassign handover"}))(t)
			must(e.UpdateIssue(ctx, e.owner, tf.issue3.ID, IssueInput{AssigneeID: ptr("")}))(t)
			if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE job_id = ? AND kind = 'agent_message' AND delivered_at IS NULL`, mNobody.JobID); n != 0 {
				t.Fatalf("expected unassign to mark agent_message handled, got %d unread", n)
			}
			if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'agent.message_undelivered' AND field = 'unassigned'`, tf.issue3.ID); n != 1 {
				t.Fatalf("expected 1 unassigned event, got %d", n)
			}

			// 3. Handover requiring approval holds agent_message until ApproveAgent delivers it once.
			must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentApproval: ptr(true)}))(t)
			isApp := e.issue("Approval agent_message", IssueInput{StatusID: ptr(e.p.status("Todo"))})
			must(e.UpdateIssue(ctx, e.owner, isApp.ID, IssueInput{AssigneeID: &tf.w1.UserID}))(t)
			jApp, _ := tf.startJob(t, tf.f.jobID(isApp.ID))
			e.ok(e.RunnerEnd(ctx, tf.f.ra, jApp.ID, RunnerEndInput{Attempt: jApp.Attempt, Outcome: "done"}))
			mApp := must(e.MessageAgent(ctx, w2Key, MessageAgentInput{To: tf.w1.UserID, Task: isApp.ID, Text: "Wait for approval"}))(t)
			var appInputID string
			e.ok(e.DB.Q().Get(ctx, &appInputID, `SELECT id FROM agent_job_inputs WHERE job_id = ? AND kind = 'agent_message'`, mApp.JobID))
			must(e.UpdateIssue(ctx, mia, isApp.ID, IssueInput{AssigneeID: &tf.w3.UserID}))(t)
			if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE id = ? AND delivered_at IS NULL`, appInputID); n != 1 {
				t.Fatalf("expected agent_message held unread while awaiting approval, got %d", n)
			}
			if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'agent.message_undelivered'`, isApp.ID); n != 0 {
				t.Fatalf("expected 0 agent.message_undelivered events while awaiting approval, got %d", n)
			}
			must(e.ApproveAgent(ctx, e.owner, isApp.ID))(t)
			pApp := tf.pollRunning(t, 4)
			var gotAppJobID string
			e.ok(e.DB.Q().Get(ctx, &gotAppJobID, `SELECT job_id FROM agent_job_inputs WHERE id = ?`, appInputID))
			if gotAppJobID == mApp.JobID {
				t.Fatalf("expected approved job to receive held agent_message %s, still on canceled job %s (polled=%+v)", appInputID, mApp.JobID, pApp.Jobs)
			}
		})
	})

	t.Run("canceled context after commit and crash leftover are delivered once", func(t *testing.T) {
		each(t, func(t *testing.T, e *env) {
			ctx := t.Context()
			tf := newTalkTeam(t, e)
			must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsReviewerID: &tf.top.UserID, AgentsSide: ptr(true)}))(t)
			inReview := e.p.status("In Review")
			now := e.clock().UnixMilli()

			// 1. Context canceled strictly after commit still delivers the notice via WithoutCancel.
			must(e.UpdateIssue(ctx, e.owner, tf.issue1.ID, IssueInput{StatusID: &inReview, AssigneeID: &tf.w1.UserID}))(t)
			j1, _ := tf.startJob(t, tf.f.jobID(tf.issue1.ID))
			e.ok(e.RunnerEnd(ctx, tf.f.ra, j1.ID, RunnerEndInput{Attempt: j1.Attempt, Outcome: "done"}))
			must(e.UpdateIssue(ctx, e.owner, tf.issue2.ID, IssueInput{AssigneeID: &tf.w2.UserID}))(t)
			j2, w2Key := tf.startJob(t, tf.f.jobID(tf.issue2.ID))
			msg1 := must(e.MessageAgent(ctx, w2Key, MessageAgentInput{To: tf.w1.UserID, Task: tf.issue1.ID, Text: "Cancel after commit"}))(t)
			dCtx, cancel := context.WithCancel(ctx)
			defer cancel()
			e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
				is1, err := loadIssue(dCtx, q, tf.issue1.ID)
				if err != nil {
					return err
				}
				is1.AssigneeID = nil
				ids, err := e.claimUndeliveredAgentMessages(dCtx, q, is1, []string{msg1.JobID}, false)
				if err != nil {
					return err
				}
				if len(ids) != 1 {
					t.Fatalf("expected 1 claimed notice, got %v", ids)
				}
				q.AfterCommit(cancel)
				e.deliverUndeliveredAgentMessagesAfterCommit(dCtx, q, ids)
				return nil
			}))
			if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE job_id = ? AND kind = ?`, j2.ID, inputKindMessageUndelivered); n != 1 {
				t.Fatalf("expected notice delivered even when ctx canceled after commit, got %d", n)
			}
			e.ok(e.SweepUndeliveredAgentMessages(ctx, e.clock()))
			if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE job_id = ? AND kind = ?`, j2.ID, inputKindMessageUndelivered); n != 1 {
				t.Fatalf("expected sweep not to duplicate already-delivered notice, got %d", n)
			}

			// 2. Notice left pending after a simulated crash between commit and delivery is swept exactly once.
			msg2 := must(e.MessageAgent(ctx, w2Key, MessageAgentInput{To: tf.w1.UserID, Task: tf.issue1.ID, Text: "Crash leftover"}))(t)
			var msg2InputID string
			// Both messages lie on the same job with the same time of the test clock; only
			// this one is still unread.
			e.ok(e.DB.Q().Get(ctx, &msg2InputID, `SELECT id FROM agent_job_inputs WHERE job_id = ? AND kind = 'agent_message' AND delivered_at IS NULL`, msg2.JobID))
			e.sql(`UPDATE agent_job_inputs SET delivered_at = ? WHERE id = ?`, now, msg2InputID)
			e.sql(`INSERT INTO undelivered_agent_message_notices (input_id, issue_id, old_agent_id, new_agent_id, sender_id, from_issue_id, from_issue, reason, created_at)
				VALUES (?, ?, ?, ?, ?, ?, ?, 'reassigned_review', ?)`,
				msg2InputID, tf.issue1.ID, tf.w1.UserID, tf.top.UserID, tf.w2.UserID, tf.issue2.ID, tf.issue2.Key, now)
			e.ok(e.SweepUndeliveredAgentMessages(ctx, e.clock()))
			e.ok(e.SweepUndeliveredAgentMessages(ctx, e.clock()))
			if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE job_id = ? AND kind = ? AND group_key = ?`, j2.ID, inputKindMessageUndelivered, "undelivered:"+msg2InputID); n != 1 {
				t.Fatalf("expected crash leftover swept exactly once, got %d", n)
			}
			if n := e.count(`SELECT COUNT(*) FROM undelivered_agent_message_notices WHERE input_id = ? AND delivered_at IS NOT NULL`, msg2InputID); n != 1 {
				t.Fatalf("expected notice row marked delivered after sweep, got %d", n)
			}
		})
	})

	t.Run("running job canceled on handover to person or nobody respects send and ack state", func(t *testing.T) {
		for _, target := range []string{"person", "nobody"} {
			t.Run(target, func(t *testing.T) {
				each(t, func(t *testing.T, e *env) {
					ctx := t.Context()
					tf := newTalkTeam(t, e)
					must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsSide: ptr(true)}))(t)
					mia := e.join("Mia", "member")
					newAssignee := ptr("")
					wantField := "unassigned"
					if target == "person" {
						newAssignee = &mia.UserID
						wantField = "reassigned_person"
					}

					must(e.UpdateIssue(ctx, e.owner, tf.issue2.ID, IssueInput{AssigneeID: &tf.w2.UserID}))(t)
					_, w2Key := tf.startJob(t, tf.f.jobID(tf.issue2.ID))

					// 1. Unsent unread message (plus held outside_job message) on running job -> 1 notice each immediately.
					must(e.UpdateIssue(ctx, e.owner, tf.issue1.ID, IssueInput{AssigneeID: &tf.w1.UserID}))(t)
					j1, _ := tf.startJob(t, tf.f.jobID(tf.issue1.ID))
					must(e.MessageAgent(ctx, w2Key, MessageAgentInput{To: tf.w1.UserID, Task: tf.issue1.ID, Text: "Not yet polled"}))(t)
					var unsentID string
					e.ok(e.DB.Q().Get(ctx, &unsentID, `SELECT id FROM agent_job_inputs WHERE job_id = ? AND kind = 'agent_message' ORDER BY created_at DESC LIMIT 1`, j1.ID))
					outID := store.NewID()
					e.sql(`INSERT INTO agent_job_inputs (id, job_id, kind, body, author_id, outside, outside_job, meta, created_at)
						VALUES (?, ?, 'agent_message', 'Held outside_job', ?, TRUE, TRUE, ?, ?)`,
						outID, j1.ID, tf.w2.UserID, toJSON(agentMessageMeta{FromIssueID: tf.issue2.ID, FromIssue: tf.issue2.Key}), e.clock().UnixMilli())
					// Polling holds back outside_job while delivering unsentID; clear sent_at on unsentID
					// only after checking a separate sent-but-unacked input below.
					pOut := tf.pollRunning(t, 4)
					for _, bi := range pOut.Inputs {
						for _, item := range bi.Items {
							if item.ID == outID {
								t.Fatalf("expected outside_job input %s held back from non-outside running job", outID)
							}
						}
					}
					// Reset unsentID as not yet sent so we test both held outside_job and never-polled inputs.
					e.sql(`UPDATE agent_job_inputs SET sent_at = NULL WHERE id = ?`, unsentID)
					must(e.UpdateIssue(ctx, e.owner, tf.issue1.ID, IssueInput{AssigneeID: newAssignee}))(t)
					if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'agent.message_undelivered' AND field = ?`, tf.issue1.ID, wantField); n != 2 {
						t.Fatalf("expected 2 immediate notices (unsent + held outside_job) for %s, got %d", target, n)
					}

					// 2. Sent and acknowledged message on running job -> 0 notices.
					must(e.UpdateIssue(ctx, e.owner, tf.issue3.ID, IssueInput{AssigneeID: &tf.w1.UserID}))(t)
					j3, _ := tf.startJob(t, tf.f.jobID(tf.issue3.ID))
					must(e.MessageAgent(ctx, w2Key, MessageAgentInput{To: tf.w1.UserID, Task: tf.issue3.ID, Text: "Acked before handover"}))(t)
					pAck := tf.pollRunning(t, 4)
					tf.ackInputs(t, pAck.Inputs)
					must(e.UpdateIssue(ctx, e.owner, tf.issue3.ID, IssueInput{AssigneeID: newAssignee}))(t)
					e.refused(e.RunnerEnd(ctx, tf.f.ra, j3.ID, RunnerEndInput{Attempt: j3.Attempt, Outcome: "stopped"}), codeStopped)
					if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'agent.message_undelivered'`, tf.issue3.ID); n != 0 {
						t.Fatalf("expected 0 notices for acknowledged message on %s handover, got %d", target, n)
					}

					// 3. Sent-but-unacked message: not reported on UpdateIssue; late RunnerInputs prevents notice on RunnerEnd.
					isLateAck := e.issue("Late ack "+target, IssueInput{StatusID: ptr(e.p.status("Todo"))})
					must(e.UpdateIssue(ctx, e.owner, isLateAck.ID, IssueInput{AssigneeID: &tf.w1.UserID}))(t)
					jLate, _ := tf.startJob(t, tf.f.jobID(isLateAck.ID))
					must(e.MessageAgent(ctx, w2Key, MessageAgentInput{To: tf.w1.UserID, Task: isLateAck.ID, Text: "Received, acking late"}))(t)
					var lateID string
					e.ok(e.DB.Q().Get(ctx, &lateID, `SELECT id FROM agent_job_inputs WHERE job_id = ? AND kind = 'agent_message' ORDER BY created_at DESC LIMIT 1`, jLate.ID))
					tf.pollRunning(t, 4)
					must(e.UpdateIssue(ctx, e.owner, isLateAck.ID, IssueInput{AssigneeID: newAssignee}))(t)
					if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'agent.message_undelivered'`, isLateAck.ID); n != 0 {
						t.Fatalf("expected 0 notices while sent input awaits runner ack or end, got %d", n)
					}
					// Resolving in between does not report a message that the runner was sent.
					must(e.UpdateIssue(ctx, e.owner, isLateAck.ID, IssueInput{StatusID: ptr(e.p.status("Done"))}))(t)
					if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'agent.message_undelivered'`, isLateAck.ID); n != 0 {
						t.Fatalf("expected 0 notices when resolved before the runner reported, got %d", n)
					}
					// Runners send the session first and drop the acknowledgement when it is refused.
					e.ok(e.RunnerSession(ctx, tf.f.ra, jLate.ID, RunnerSessionInput{Attempt: jLate.Attempt, Session: "sess-late-handover"}))
					e.refused(e.RunnerInputs(ctx, tf.f.ra, jLate.ID, RunnerInputsAck{Attempt: &jLate.Attempt, Delivered: []string{lateID}}), codeStopped)
					e.refused(e.RunnerEnd(ctx, tf.f.ra, jLate.ID, RunnerEndInput{Attempt: jLate.Attempt, Outcome: "stopped"}), codeStopped)
					if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'agent.message_undelivered'`, isLateAck.ID); n != 0 {
						t.Fatalf("expected 0 notices when late RunnerInputs acknowledged input, got %d", n)
					}

					// 4. Sent-but-unacked message where runner ends without acking -> 1 notice on RunnerEnd.
					isNoAck := e.issue("No ack "+target, IssueInput{StatusID: ptr(e.p.status("Todo"))})
					must(e.UpdateIssue(ctx, e.owner, isNoAck.ID, IssueInput{AssigneeID: &tf.w1.UserID}))(t)
					jNoAck, _ := tf.startJob(t, tf.f.jobID(isNoAck.ID))
					must(e.MessageAgent(ctx, w2Key, MessageAgentInput{To: tf.w1.UserID, Task: isNoAck.ID, Text: "Received, stopped unread"}))(t)
					tf.pollRunning(t, 4)
					must(e.UpdateIssue(ctx, e.owner, isNoAck.ID, IssueInput{AssigneeID: newAssignee}))(t)
					if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'agent.message_undelivered'`, isNoAck.ID); n != 0 {
						t.Fatalf("expected 0 notices before runner ends with sent input, got %d", n)
					}
					e.refused(e.RunnerEnd(ctx, tf.f.ra, jNoAck.ID, RunnerEndInput{Attempt: jNoAck.Attempt, Outcome: "stopped"}), codeStopped)
					if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'agent.message_undelivered' AND field = ?`, isNoAck.ID, wantField); n != 1 {
						t.Fatalf("expected 1 notice when canceled runner ended without acking, got %d", n)
					}

					// 5. Sent-but-unacked message where RunnerSteps gets stopped and no RunnerEnd follows:
					// no notice before the grace time, exactly one after (including across repeated sweeps).
					isNoEnd := e.issue("No end "+target, IssueInput{StatusID: ptr(e.p.status("Todo"))})
					must(e.UpdateIssue(ctx, e.owner, isNoEnd.ID, IssueInput{AssigneeID: &tf.w1.UserID}))(t)
					jNoEnd, _ := tf.startJob(t, tf.f.jobID(isNoEnd.ID))
					must(e.MessageAgent(ctx, w2Key, MessageAgentInput{To: tf.w1.UserID, Task: isNoEnd.ID, Text: "Received, no end"}))(t)
					var noEndID string
					e.ok(e.DB.Q().Get(ctx, &noEndID, `SELECT id FROM agent_job_inputs WHERE job_id = ? AND kind = 'agent_message' ORDER BY created_at DESC LIMIT 1`, jNoEnd.ID))
					tf.pollRunning(t, 4)
					var noEndSentAt *int64
					e.ok(e.DB.Q().Get(ctx, &noEndSentAt, `SELECT sent_at FROM agent_job_inputs WHERE id = ?`, noEndID))
					if noEndSentAt == nil {
						t.Fatal("expected sent_at set after polling agent_message")
					}
					must(e.UpdateIssue(ctx, e.owner, isNoEnd.ID, IssueInput{AssigneeID: newAssignee}))(t)
					e.refused(e.RunnerSteps(ctx, tf.f.ra, jNoEnd.ID, RunnerStepsInput{
						Attempt: jNoEnd.Attempt,
						Steps:   []RunnerStepInput{{Seq: 1, Kind: "text", Title: "working"}},
					}), codeStopped)
					tf.f.now = tf.f.now.Add(undeliveredSentGrace - time.Second)
					e.ok(e.SweepUndeliveredAgentMessages(ctx, e.clock()))
					if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'agent.message_undelivered'`, isNoEnd.ID); n != 0 {
						t.Fatalf("expected 0 notices before grace time when no RunnerEnd follows, got %d", n)
					}
					tf.f.now = tf.f.now.Add(time.Second)
					e.ok(e.SweepUndeliveredAgentMessages(ctx, e.clock()))
					e.ok(e.SweepUndeliveredAgentMessages(ctx, e.clock()))
					if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'agent.message_undelivered' AND field = ?`, isNoEnd.ID, wantField); n != 1 {
						t.Fatalf("expected 1 notice after grace time across repeated sweeps, got %d", n)
					}
					if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE id = ? AND delivered_at IS NULL`, noEndID); n != 0 {
						t.Fatalf("expected sent-but-unacked input marked handled after sweep, got %d unread", n)
					}

					// 6. Sent-but-unacked message where RunnerSteps gets stopped, a late RunnerInputs ack
					// arrives inside the grace time, and no RunnerEnd follows -> 0 notices after grace time.
					isLateNoEnd := e.issue("Late ack no end "+target, IssueInput{StatusID: ptr(e.p.status("Todo"))})
					must(e.UpdateIssue(ctx, e.owner, isLateNoEnd.ID, IssueInput{AssigneeID: &tf.w1.UserID}))(t)
					jLateNoEnd, _ := tf.startJob(t, tf.f.jobID(isLateNoEnd.ID))
					must(e.MessageAgent(ctx, w2Key, MessageAgentInput{To: tf.w1.UserID, Task: isLateNoEnd.ID, Text: "Late ack, no end"}))(t)
					var lateNoEndID string
					e.ok(e.DB.Q().Get(ctx, &lateNoEndID, `SELECT id FROM agent_job_inputs WHERE job_id = ? AND kind = 'agent_message' ORDER BY created_at DESC LIMIT 1`, jLateNoEnd.ID))
					tf.pollRunning(t, 4)
					var lateNoEndSentAt *int64
					e.ok(e.DB.Q().Get(ctx, &lateNoEndSentAt, `SELECT sent_at FROM agent_job_inputs WHERE id = ?`, lateNoEndID))
					if lateNoEndSentAt == nil {
						t.Fatal("expected sent_at set after polling agent_message")
					}
					must(e.UpdateIssue(ctx, e.owner, isLateNoEnd.ID, IssueInput{AssigneeID: newAssignee}))(t)
					e.refused(e.RunnerSteps(ctx, tf.f.ra, jLateNoEnd.ID, RunnerStepsInput{
						Attempt: jLateNoEnd.Attempt,
						Steps:   []RunnerStepInput{{Seq: 1, Kind: "text", Title: "working"}},
					}), codeStopped)
					tf.f.now = tf.f.now.Add(undeliveredSentGrace / 2)
					e.refused(e.RunnerInputs(ctx, tf.f.ra, jLateNoEnd.ID, RunnerInputsAck{Attempt: &jLateNoEnd.Attempt, Delivered: []string{lateNoEndID}}), codeStopped)
					tf.f.now = tf.f.now.Add(undeliveredSentGrace)
					e.ok(e.SweepUndeliveredAgentMessages(ctx, e.clock()))
					if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'agent.message_undelivered'`, isLateNoEnd.ID); n != 0 {
						t.Fatalf("expected 0 notices after late RunnerInputs inside grace time with no RunnerEnd, got %d", n)
					}
				})
			})
		}
	})

	t.Run("running job ending failed, time, or stopped after handover notifies sender once", func(t *testing.T) {
		for _, outcome := range []string{"failed", "time", "stopped"} {
			t.Run(outcome, func(t *testing.T) {
				each(t, func(t *testing.T, e *env) {
					ctx := t.Context()
					tf := newTalkTeam(t, e)
					must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsReviewerID: &tf.top.UserID, AgentsSide: ptr(true)}))(t)
					inReview := e.p.status("In Review")
					now := e.clock().UnixMilli()

					must(e.UpdateIssue(ctx, e.owner, tf.issue2.ID, IssueInput{AssigneeID: &tf.w2.UserID}))(t)
					_, w2Key := tf.startJob(t, tf.f.jobID(tf.issue2.ID))

					must(e.UpdateIssue(ctx, e.owner, tf.issue1.ID, IssueInput{StatusID: &inReview, AssigneeID: &tf.w1.UserID}))(t)
					j1, _ := tf.startJob(t, tf.f.jobID(tf.issue1.ID))
					must(e.MessageAgent(ctx, w2Key, MessageAgentInput{To: tf.w1.UserID, Task: tf.issue1.ID, Text: "After handover " + outcome}))(t)

					revJobID := store.NewID()
					e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, created_at)
						VALUES (?, ?, ?, ?, ?, 'codex', ?, 'queued', 0, '', ?)`,
						revJobID, tf.top.UserID, tf.issue1.ID, e.p.ID, tf.f.runner.ID, jobReasonReview, now)
					must(e.UpdateIssue(ctx, e.owner, tf.issue1.ID, IssueInput{AssigneeID: &tf.top.UserID}))(t)

					e.ok(e.RunnerEnd(ctx, tf.f.ra, j1.ID, RunnerEndInput{Attempt: j1.Attempt, Outcome: outcome, Detail: "ended " + outcome}))
					if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'agent.message_undelivered' AND field = 'reassigned_review'`, tf.issue1.ID); n != 1 {
						t.Fatalf("expected 1 reassigned_review notice after %s end, got %d", outcome, n)
					}
					if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE job_id = ? AND kind = 'agent_message' AND delivered_at IS NULL`, j1.ID); n != 0 {
						t.Fatalf("expected agent_message marked handled after %s end, got %d unread", outcome, n)
					}
					endedJob := must(e.Job(ctx, e.owner, j1.ID))(t)
					if strings.Contains(endedJob.Detail, "message waiting") || strings.Contains(endedJob.Detail, "messages waiting") {
						t.Fatalf("expected ended job detail not to claim message waiting, got %q", endedJob.Detail)
					}
				})
			})
		}
	})

	t.Run("held messages from approval wait or paused agent notify on next handover or jobless approval", func(t *testing.T) {
		each(t, func(t *testing.T, e *env) {
			ctx := t.Context()
			tf := newTalkTeam(t, e)
			must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsSide: ptr(true)}))(t)
			mia := e.join("Mia", "member")
			must(e.UpdateIssue(ctx, e.owner, tf.issue2.ID, IssueInput{AssigneeID: &tf.w2.UserID}))(t)
			_, w2Key := tf.startJob(t, tf.f.jobID(tf.issue2.ID))

			// 1. w1 -> w3 waiting for approval -> person.
			must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentApproval: ptr(true)}))(t)
			must(e.UpdateIssue(ctx, e.owner, tf.issue1.ID, IssueInput{AssigneeID: &tf.w1.UserID}))(t)
			j1, _ := tf.startJob(t, tf.f.jobID(tf.issue1.ID))
			e.ok(e.RunnerEnd(ctx, tf.f.ra, j1.ID, RunnerEndInput{Attempt: j1.Attempt, Outcome: "done"}))
			m1 := must(e.MessageAgent(ctx, w2Key, MessageAgentInput{To: tf.w1.UserID, Task: tf.issue1.ID, Text: "Held approval -> person"}))(t)
			must(e.UpdateIssue(ctx, mia, tf.issue1.ID, IssueInput{AssigneeID: &tf.w3.UserID}))(t)
			if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE job_id = ? AND kind = 'agent_message' AND delivered_at IS NULL`, m1.JobID); n != 1 {
				t.Fatalf("expected message held while w3 awaits approval, got %d", n)
			}
			must(e.UpdateIssue(ctx, e.owner, tf.issue1.ID, IssueInput{AssigneeID: &mia.UserID}))(t)
			if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'agent.message_undelivered' AND field = 'reassigned_person'`, tf.issue1.ID); n != 1 {
				t.Fatalf("expected 1 reassigned_person notice for held approval message, got %d", n)
			}

			// 2. w1 -> w3 paused (stopped) -> nobody.
			must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentApproval: ptr(false)}))(t)
			must(e.PauseAgent(ctx, e.owner, tf.w3.UserID))(t)
			must(e.UpdateIssue(ctx, e.owner, tf.issue3.ID, IssueInput{AssigneeID: &tf.w1.UserID}))(t)
			j3, _ := tf.startJob(t, tf.f.jobID(tf.issue3.ID))
			e.ok(e.RunnerEnd(ctx, tf.f.ra, j3.ID, RunnerEndInput{Attempt: j3.Attempt, Outcome: "done"}))
			m3 := must(e.MessageAgent(ctx, w2Key, MessageAgentInput{To: tf.w1.UserID, Task: tf.issue3.ID, Text: "Held paused -> nobody"}))(t)
			must(e.UpdateIssue(ctx, e.owner, tf.issue3.ID, IssueInput{AssigneeID: &tf.w3.UserID}))(t)
			if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE job_id = ? AND kind = 'agent_message' AND delivered_at IS NULL`, m3.JobID); n != 1 {
				t.Fatalf("expected message held while w3 is paused, got %d", n)
			}
			must(e.UpdateIssue(ctx, e.owner, tf.issue3.ID, IssueInput{AssigneeID: ptr("")}))(t)
			if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'agent.message_undelivered' AND field = 'unassigned'`, tf.issue3.ID); n != 1 {
				t.Fatalf("expected 1 unassigned notice for held paused message, got %d", n)
			}
			must(e.ResumeAgent(ctx, e.owner, tf.w3.UserID, false))(t)

			// 3. w1 -> w3 waiting for approval -> ApproveAgent with wakes.assigned off -> reassigned_no_job.
			must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentApproval: ptr(true)}))(t)
			offWakes := SetupWakes{Assigned: false, Answered: true, Comment: true, Mentioned: true, CI: true}
			must(e.SetAgentSetup(ctx, e.owner, tf.w3.UserID, AgentSetupInput{
				RunnerID: &tf.f.runner.ID, Program: "codex", WorksFor: worksForMembers, Wakes: &offWakes, AtOnce: 4, Enabled: true,
			}))(t)
			isAppOff := e.issue("Approve no job", IssueInput{StatusID: ptr(e.p.status("Todo"))})
			must(e.UpdateIssue(ctx, e.owner, isAppOff.ID, IssueInput{AssigneeID: &tf.w1.UserID}))(t)
			jAppOff, _ := tf.startJob(t, tf.f.jobID(isAppOff.ID))
			e.ok(e.RunnerEnd(ctx, tf.f.ra, jAppOff.ID, RunnerEndInput{Attempt: jAppOff.Attempt, Outcome: "done"}))
			must(e.MessageAgent(ctx, w2Key, MessageAgentInput{To: tf.w1.UserID, Task: isAppOff.ID, Text: "Approve with wakes off"}))(t)
			must(e.UpdateIssue(ctx, mia, isAppOff.ID, IssueInput{AssigneeID: &tf.w3.UserID}))(t)
			must(e.ApproveAgent(ctx, e.owner, isAppOff.ID))(t)
			if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'agent.message_undelivered' AND field = 'reassigned_no_job'`, isAppOff.ID); n != 1 {
				t.Fatalf("expected 1 reassigned_no_job notice after approval with wakes.assigned off, got %d", n)
			}
		})
	})

	t.Run("reassigned_merge and reassigned_no_job reasons", func(t *testing.T) {
		each(t, func(t *testing.T, e *env) {
			ctx := t.Context()
			tf := newTalkTeam(t, e)
			must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsSide: ptr(true)}))(t)
			now := e.clock().UnixMilli()
			must(e.UpdateIssue(ctx, e.owner, tf.issue2.ID, IssueInput{AssigneeID: &tf.w2.UserID}))(t)
			_, w2Key := tf.startJob(t, tf.f.jobID(tf.issue2.ID))

			// 1. New assignee holds a merge job -> reassigned_merge.
			must(e.UpdateIssue(ctx, e.owner, tf.issue1.ID, IssueInput{AssigneeID: &tf.w1.UserID}))(t)
			j1, _ := tf.startJob(t, tf.f.jobID(tf.issue1.ID))
			e.ok(e.RunnerEnd(ctx, tf.f.ra, j1.ID, RunnerEndInput{Attempt: j1.Attempt, Outcome: "done"}))
			mergeJobID := store.NewID()
			e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, created_at)
				VALUES (?, ?, ?, ?, ?, 'codex', ?, 'queued', 0, '', ?)`,
				mergeJobID, tf.top.UserID, tf.issue1.ID, e.p.ID, tf.f.runner.ID, jobReasonMerge, now)
			must(e.MessageAgent(ctx, w2Key, MessageAgentInput{To: tf.w1.UserID, Task: tf.issue1.ID, Text: "Merge handover"}))(t)
			must(e.UpdateIssue(ctx, e.owner, tf.issue1.ID, IssueInput{AssigneeID: &tf.top.UserID}))(t)
			if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'agent.message_undelivered' AND field = 'reassigned_merge'`, tf.issue1.ID); n != 1 {
				t.Fatalf("expected 1 reassigned_merge event, got %d", n)
			}
			if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE job_id = ? AND kind IN ('message', 'agent_message', 'pr_comment')`, mergeJobID); n != 0 {
				t.Fatalf("merge job must not receive handed-over messages, got %d", n)
			}

			// 2. New assignee gets no job (wakes.assigned off) -> reassigned_no_job.
			offWakes := SetupWakes{Assigned: false, Answered: true, Comment: true, Mentioned: true, CI: true}
			must(e.SetAgentSetup(ctx, e.owner, tf.w3.UserID, AgentSetupInput{
				RunnerID: &tf.f.runner.ID, Program: "codex", WorksFor: worksForMembers, Wakes: &offWakes, AtOnce: 4, Enabled: true,
			}))(t)
			must(e.UpdateIssue(ctx, e.owner, tf.issue3.ID, IssueInput{AssigneeID: &tf.w1.UserID}))(t)
			j3, _ := tf.startJob(t, tf.f.jobID(tf.issue3.ID))
			e.ok(e.RunnerEnd(ctx, tf.f.ra, j3.ID, RunnerEndInput{Attempt: j3.Attempt, Outcome: "done"}))
			must(e.MessageAgent(ctx, w2Key, MessageAgentInput{To: tf.w1.UserID, Task: tf.issue3.ID, Text: "No job handover"}))(t)
			must(e.UpdateIssue(ctx, e.owner, tf.issue3.ID, IssueInput{AssigneeID: &tf.w3.UserID}))(t)
			if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'agent.message_undelivered' AND field = 'reassigned_no_job'`, tf.issue3.ID); n != 1 {
				t.Fatalf("expected 1 reassigned_no_job event, got %d", n)
			}
		})
	})
}

func TestResolvedIssueUndeliveredAgentMessages(t *testing.T) {
	t.Run("resolving issue notifies running sender and never delivers twice", func(t *testing.T) {
		each(t, func(t *testing.T, e *env) {
			ctx := t.Context()
			tf := newTalkTeam(t, e)
			must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsSide: ptr(true)}))(t)

			// Short event sequence: w1 takes issue2, messages top on issue1, owner resolves issue1.
			must(e.UpdateIssue(ctx, e.owner, tf.issue2.ID, IssueInput{AssigneeID: &tf.w1.UserID}))(t)
			j2, w1Key := tf.startJob(t, tf.f.jobID(tf.issue2.ID))
			msgRes := must(e.MessageAgent(ctx, w1Key, MessageAgentInput{
				To: tf.top.UserID, Task: tf.issue1.ID, Text: "Quick note before closing",
			}))(t)
			if !msgRes.Queued || msgRes.JobID == "" {
				t.Fatalf("expected queued agent_message job for top, got %+v", msgRes)
			}
			var msgInputID string
			e.ok(e.DB.Q().Get(ctx, &msgInputID, `SELECT id FROM agent_job_inputs WHERE job_id = ? AND kind = 'agent_message'`, msgRes.JobID))

			done := e.p.status("Done")
			must(e.UpdateIssue(ctx, e.owner, tf.issue1.ID, IssueInput{StatusID: &done}))(t)

			canceled := must(e.Job(ctx, e.owner, msgRes.JobID))(t)
			if canceled.State != jobCanceled || canceled.Detail != jobCanceledResolvedDetail {
				t.Fatalf("expected agent_message job canceled with %q, got state=%s detail=%q", jobCanceledResolvedDetail, canceled.State, canceled.Detail)
			}
			var deliveredAt *int64
			e.ok(e.DB.Q().Get(ctx, &deliveredAt, `SELECT delivered_at FROM agent_job_inputs WHERE id = ?`, msgInputID))
			if deliveredAt == nil {
				t.Fatal("expected unread agent_message marked handled after resolving issue")
			}
			if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'agent.message_undelivered' AND field = 'issue_resolved' AND old_value = ? AND new_value = ?`,
				tf.issue1.ID, tf.top.UserID, tf.w1.UserID); n != 1 {
				t.Fatalf("expected 1 issue_resolved agent.message_undelivered event on %s, got %d", tf.issue1.Key, n)
			}

			pNotice := tf.pollRunning(t, 4)
			var gotNotice string
			for _, bi := range pNotice.Inputs {
				if bi.Job != j2.ID {
					continue
				}
				for _, item := range bi.Items {
					if item.Kind == inputKindMessageUndelivered {
						gotNotice = item.Text
					}
				}
			}
			topName := loadDisplayName(ctx, e.DB.Q(), tf.top.UserID)
			for _, want := range []string{topName, tf.issue1.Key, "not delivered", "resolved before it was read"} {
				if !strings.Contains(gotNotice, want) {
					t.Fatalf("expected resolved undelivered notice on w1 job containing %q, got %q (inputs=%+v)", want, gotNotice, pNotice.Inputs)
				}
			}
			tf.ackInputs(t, pNotice.Inputs)

			// Reopening and starting a new job for top must not re-deliver msgInputID.
			todo := e.p.status("Todo")
			must(e.UpdateIssue(ctx, e.owner, tf.issue1.ID, IssueInput{StatusID: &todo, AssigneeID: &tf.top.UserID}))(t)
			pAfter := tf.pollRunning(t, 4)
			for _, bi := range pAfter.Inputs {
				for _, item := range bi.Items {
					if item.ID == msgInputID {
						t.Fatalf("expected msgInputID %s not delivered a second time, got %+v", msgInputID, item)
					}
				}
			}
			var curJobID string
			e.ok(e.DB.Q().Get(ctx, &curJobID, `SELECT job_id FROM agent_job_inputs WHERE id = ?`, msgInputID))
			if curJobID != msgRes.JobID {
				t.Fatalf("expected handled agent_message to stay on canceled job %s, moved to %s", msgRes.JobID, curJobID)
			}
		})
	})

	t.Run("resolving together with a new assignee notifies sender for both agent states", func(t *testing.T) {
		each(t, func(t *testing.T, e *env) {
			ctx := t.Context()
			tf := newTalkTeam(t, e)
			must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsSide: ptr(true)}))(t)
			mia := e.join("Mia", "member")
			done := e.p.status("Done")

			must(e.UpdateIssue(ctx, e.owner, tf.issue2.ID, IssueInput{AssigneeID: &tf.w2.UserID}))(t)
			j2, w2Key := tf.startJob(t, tf.f.jobID(tf.issue2.ID))

			// Case A: agent_state is queued (hits setAgentState -> stopReassignedIssueJobs).
			must(e.UpdateIssue(ctx, e.owner, tf.issue1.ID, IssueInput{AssigneeID: &tf.w1.UserID}))(t)
			mQueued := must(e.MessageAgent(ctx, w2Key, MessageAgentInput{
				To: tf.w1.UserID, Task: tf.issue1.ID, Text: "While queued",
			}))(t)
			var inQueued string
			e.ok(e.DB.Q().Get(ctx, &inQueued, `SELECT id FROM agent_job_inputs WHERE job_id = ? AND kind = 'agent_message'`, mQueued.JobID))
			must(e.UpdateIssue(ctx, e.owner, tf.issue1.ID, IssueInput{StatusID: &done, AssigneeID: &tf.w3.UserID}))(t)

			jA := must(e.Job(ctx, e.owner, mQueued.JobID))(t)
			if jA.State != jobCanceled || jA.Detail != jobCanceledResolvedDetail {
				t.Fatalf("case A: expected canceled with %q, got state=%s detail=%q", jobCanceledResolvedDetail, jA.State, jA.Detail)
			}
			if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE id = ? AND delivered_at IS NOT NULL`, inQueued); n != 1 {
				t.Fatalf("case A: expected input marked handled, got %d", n)
			}
			if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'agent.message_undelivered' AND field = 'issue_resolved' AND old_value = ? AND new_value = ?`,
				tf.issue1.ID, tf.w1.UserID, tf.w2.UserID); n != 1 {
				t.Fatalf("case A: expected 1 issue_resolved event, got %d", n)
			}
			// Collect Case A's notice before startJob polls and acks inputs for Case B.
			pNoticeA := tf.pollRunning(t, 4)
			var gotA string
			for _, bi := range pNoticeA.Inputs {
				if bi.Job != j2.ID {
					continue
				}
				for _, item := range bi.Items {
					if item.Kind == inputKindMessageUndelivered {
						gotA = item.Text
					}
				}
			}
			for _, want := range []string{tf.issue1.Key, "not delivered", "resolved before it was read"} {
				if !strings.Contains(gotA, want) {
					t.Fatalf("case A: expected resolved notice containing %q, got %q (inputs=%+v)", want, gotA, pNoticeA.Inputs)
				}
			}
			tf.ackInputs(t, pNoticeA.Inputs)

			// Case B: agent_state is empty after w1's previous job ended (hits handoverAndAssign directly).
			must(e.UpdateIssue(ctx, e.owner, tf.issue3.ID, IssueInput{AssigneeID: &tf.w1.UserID}))(t)
			j3, _ := tf.startJob(t, tf.f.jobID(tf.issue3.ID))
			e.ok(e.RunnerEnd(ctx, tf.f.ra, j3.ID, RunnerEndInput{Attempt: j3.Attempt, Outcome: "done"}))
			mEmpty := must(e.MessageAgent(ctx, w2Key, MessageAgentInput{
				To: tf.w1.UserID, Task: tf.issue3.ID, Text: "While agent_state empty",
			}))(t)
			var inEmpty string
			e.ok(e.DB.Q().Get(ctx, &inEmpty, `SELECT id FROM agent_job_inputs WHERE job_id = ? AND kind = 'agent_message'`, mEmpty.JobID))
			must(e.UpdateIssue(ctx, e.owner, tf.issue3.ID, IssueInput{StatusID: &done, AssigneeID: &mia.UserID}))(t)

			jB := must(e.Job(ctx, e.owner, mEmpty.JobID))(t)
			if jB.State != jobCanceled || jB.Detail != jobCanceledResolvedDetail {
				t.Fatalf("case B: expected canceled with %q, got state=%s detail=%q", jobCanceledResolvedDetail, jB.State, jB.Detail)
			}
			if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE id = ? AND delivered_at IS NOT NULL`, inEmpty); n != 1 {
				t.Fatalf("case B: expected input marked handled, got %d", n)
			}
			if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'agent.message_undelivered' AND field = 'issue_resolved' AND old_value = ? AND new_value = ?`,
				tf.issue3.ID, tf.w1.UserID, tf.w2.UserID); n != 1 {
				t.Fatalf("case B: expected 1 issue_resolved event, got %d", n)
			}

			// Collect Case B's resolved notice on w2's running job.
			pNoticeB := tf.pollRunning(t, 4)
			var gotB string
			for _, bi := range pNoticeB.Inputs {
				if bi.Job != j2.ID {
					continue
				}
				for _, item := range bi.Items {
					if item.Kind == inputKindMessageUndelivered {
						gotB = item.Text
					}
				}
			}
			for _, want := range []string{tf.issue3.Key, "not delivered", "resolved before it was read"} {
				if !strings.Contains(gotB, want) {
					t.Fatalf("case B: expected resolved notice containing %q, got %q (inputs=%+v)", want, gotB, pNoticeB.Inputs)
				}
			}
		})
	})

	t.Run("read message, sender on finished issue, and talk sender", func(t *testing.T) {
		each(t, func(t *testing.T, e *env) {
			ctx := t.Context()
			tf := newTalkTeam(t, e)
			e.Cfg.SMTPURL = "smtp://127.0.0.1:1"
			must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsSide: ptr(true)}))(t)
			done := e.p.status("Done")
			todo := e.p.status("Todo")

			// 1. Already-read message emits no notice when the issue is resolved.
			must(e.UpdateIssue(ctx, e.owner, tf.issue1.ID, IssueInput{AssigneeID: &tf.w1.UserID}))(t)
			j1, _ := tf.startJob(t, tf.f.jobID(tf.issue1.ID))
			must(e.UpdateIssue(ctx, e.owner, tf.issue2.ID, IssueInput{AssigneeID: &tf.w2.UserID}))(t)
			j2, w2Key := tf.startJob(t, tf.f.jobID(tf.issue2.ID))
			must(e.MessageAgent(ctx, w2Key, MessageAgentInput{
				To: tf.w1.UserID, Task: tf.issue1.ID, Text: "Already read before done",
			}))(t)
			pRead := tf.pollRunning(t, 4)
			tf.ackInputs(t, pRead.Inputs)
			must(e.UpdateIssue(ctx, e.owner, tf.issue1.ID, IssueInput{StatusID: &done}))(t)
			j1After := must(e.Job(ctx, e.owner, j1.ID))(t)
			if j1After.State != jobCanceled || j1After.Detail != jobCanceledResolvedDetail {
				t.Fatalf("expected running job canceled with %q, got state=%s detail=%q", jobCanceledResolvedDetail, j1After.State, j1After.Detail)
			}
			if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE kind = ?`, inputKindMessageUndelivered); n != 0 {
				t.Fatalf("expected 0 message_undelivered inputs for read message, got %d", n)
			}
			if n := e.count(`SELECT COUNT(*) FROM events WHERE kind = 'agent.message_undelivered'`); n != 0 {
				t.Fatalf("expected 0 agent.message_undelivered events for read message, got %d", n)
			}

			// 2. Sender whose own source issue is already finished starts no new job and receives an inbox-only notice.
			must(e.MessageAgent(ctx, w2Key, MessageAgentInput{
				To: tf.w1.UserID, Task: tf.issue3.ID, Text: "From soon-finished issue",
			}))(t)
			e.ok(e.RunnerEnd(ctx, tf.f.ra, j2.ID, RunnerEndInput{Attempt: j2.Attempt, Outcome: "done"}))
			must(e.UpdateIssue(ctx, e.owner, tf.issue2.ID, IssueInput{StatusID: &done}))(t)
			e.sql(`UPDATE users SET email_verified_at = 1 WHERE id = ?`, tf.w2.UserID)
			e.sql(`INSERT INTO notification_settings (user_id, email, kinds) VALUES (?, TRUE, '[]')
				ON CONFLICT (user_id) DO UPDATE SET email = TRUE, kinds = '[]'`, tf.w2.UserID)
			must(e.UpdateIssue(ctx, e.owner, tf.issue3.ID, IssueInput{StatusID: &done}))(t)

			if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND reason = ?`, tf.issue2.ID, inputKindMessageUndelivered); n != 0 {
				t.Fatalf("expected no new job started on finished sender issue %s, got %d", tf.issue2.Key, n)
			}
			if n := e.count(`SELECT COUNT(*) FROM notifications n JOIN events ev ON ev.id = n.event_id
				WHERE n.user_id = ? AND ev.issue_id = ? AND ev.kind = 'agent.message_undelivered' AND ev.field = 'issue_resolved' AND n.mail_waits = FALSE`,
				tf.w2.UserID, tf.issue3.ID); n != 1 {
				t.Fatalf("expected 1 inbox-only agent.message_undelivered notification for finished sender, got %d", n)
			}
			if n := e.count(`SELECT COUNT(*) FROM notification_mails WHERE user_id = ?`, tf.w2.UserID); n != 0 {
				t.Fatalf("expected 0 emails queued for agent.message_undelivered, got %d", n)
			}

			// 3. Project talk sender receives no duplicate message_undelivered notice.
			isTalk := e.issue("Talk resolved issue", IssueInput{StatusID: &todo})
			talkJob := must(e.PostTalkMessage(ctx, e.owner, e.p.ID, tf.top.UserID, "Ask w1 before close"))(t)
			_, talkKey := tf.startJob(t, talkJob.ID)
			askRes := must(e.MessageAgent(ctx, talkKey, MessageAgentInput{To: tf.w1.UserID, Task: isTalk.ID, Text: "Still open?"}))(t)
			must(e.UpdateIssue(ctx, e.owner, isTalk.ID, IssueInput{StatusID: &done}))(t)

			if n := e.count(`SELECT COUNT(*) FROM talk_waiters WHERE talk_id = ? AND issue_id = ? AND state = 'no_answer'`, *talkJob.TalkID, isTalk.ID); n != 1 {
				t.Fatalf("expected talk_waiter closed as no_answer, got %d", n)
			}
			if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE kind = ? AND group_key IN (SELECT 'undelivered:' || id FROM agent_job_inputs WHERE job_id = ?)`,
				inputKindMessageUndelivered, askRes.JobID); n != 0 {
				t.Fatalf("expected 0 duplicate message_undelivered notices for talk sender, got %d", n)
			}
			if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'agent.message_undelivered'`, isTalk.ID); n != 0 {
				t.Fatalf("expected 0 agent.message_undelivered events for talk sender, got %d", n)
			}
		})
	})

	t.Run("receiver resolves own issue then job ends with every outcome", func(t *testing.T) {
		each(t, func(t *testing.T, e *env) {
			ctx := t.Context()
			tf := newTalkTeam(t, e)
			must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsSide: ptr(true)}))(t)
			done := e.p.status("Done")
			todo := e.p.status("Todo")

			must(e.UpdateIssue(ctx, e.owner, tf.issue2.ID, IssueInput{AssigneeID: &tf.w2.UserID}))(t)
			j2, w2Key := tf.startJob(t, tf.f.jobID(tf.issue2.ID))

			for _, tc := range []struct {
				name       string
				outcome    string
				outsideJob bool
				ackBefore  bool
				wantNotice int
			}{
				{name: "done unread", outcome: "done", wantNotice: 1},
				{name: "done outside_job held back", outcome: "done", outsideJob: true, wantNotice: 1},
				{name: "failed unread", outcome: "failed", wantNotice: 1},
				{name: "time unread", outcome: "time", wantNotice: 1},
				{name: "stopped unread", outcome: "stopped", wantNotice: 1},
				{name: "done already acknowledged", outcome: "done", ackBefore: true, wantNotice: 0},
				{name: "limit canceled immediately on resolved issue", outcome: "limit", wantNotice: 1},
			} {
				is := e.issue("Self resolve "+tc.name, IssueInput{StatusID: &todo, AssigneeID: &tf.w1.UserID})
				rj, w1Key := tf.startJob(t, tf.f.jobID(is.ID))
				must(e.MessageAgent(ctx, w2Key, MessageAgentInput{
					To: tf.w1.UserID, Task: is.ID, Text: "Message for " + tc.name,
				}))(t)
				var msgInputID string
				e.ok(e.DB.Q().Get(ctx, &msgInputID, `SELECT id FROM agent_job_inputs WHERE job_id = ? AND kind = 'agent_message' ORDER BY id DESC LIMIT 1`, rj.ID))
				if tc.outsideJob {
					e.sql(`UPDATE agent_job_inputs SET outside_job = TRUE WHERE id = ?`, msgInputID)
				}
				if tc.ackBefore {
					pIn := tf.pollRunning(t, 4)
					tf.ackInputs(t, pIn.Inputs)
				}

				// Resolve with the running job's own key: job stays running and message is not claimed yet.
				must(e.UpdateIssue(ctx, w1Key, is.ID, IssueInput{StatusID: &done}))(t)
				if got := must(e.Job(ctx, e.owner, rj.ID))(t); got.State != jobRunning {
					t.Fatalf("%s: expected own job to stay running after self-resolve, got state=%s detail=%q", tc.name, got.State, got.Detail)
				}
				if !tc.ackBefore {
					if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE id = ? AND delivered_at IS NULL`, msgInputID); n != 1 {
						t.Fatalf("%s: expected unread input not claimed at resolve time", tc.name)
					}
					if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'agent.message_undelivered'`, is.ID); n != 0 {
						t.Fatalf("%s: expected 0 events before job ends, got %d", tc.name, n)
					}
				}

				endIn := RunnerEndInput{Attempt: rj.Attempt, Outcome: tc.outcome}
				if tc.outcome == "limit" {
					until := tf.f.now.Add(10 * time.Minute).UnixMilli()
					endIn.Until = &until
				}
				e.ok(e.RunnerEnd(ctx, tf.f.ra, rj.ID, endIn))
				if tc.outcome == "limit" {
					canceled := must(e.Job(ctx, e.owner, rj.ID))(t)
					if canceled.State != jobCanceled || canceled.Detail != jobCanceledResolvedDetail {
						t.Fatalf("%s: expected canceled with %q, got state=%s detail=%q", tc.name, jobCanceledResolvedDetail, canceled.State, canceled.Detail)
					}
				}

				if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE id = ? AND delivered_at IS NOT NULL`, msgInputID); n != 1 {
					t.Fatalf("%s: expected input marked handled after end, got %d", tc.name, n)
				}
				if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'agent.message_undelivered' AND field = 'issue_resolved' AND old_value = ? AND new_value = ?`,
					is.ID, tf.w1.UserID, tf.w2.UserID); n != tc.wantNotice {
					t.Fatalf("%s: expected %d issue_resolved events, got %d", tc.name, tc.wantNotice, n)
				}
				if tc.wantNotice == 1 {
					if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE job_id = ? AND kind = ? AND group_key = ?`,
						j2.ID, inputKindMessageUndelivered, "undelivered:"+msgInputID); n != 1 {
						t.Fatalf("%s: expected 1 message_undelivered input on sender job, got %d", tc.name, n)
					}
					if oneOf(tc.outcome, "failed", "time", "stopped") {
						ended := must(e.Job(ctx, e.owner, rj.ID))(t)
						if strings.Contains(ended.Detail, "message waiting") || strings.Contains(ended.Detail, "messages waiting") {
							t.Fatalf("%s: expected claimed message omitted from job detail, got %q", tc.name, ended.Detail)
						}
					}
				}
			}
		})
	})

	t.Run("earlier ended jobs notify when issue is resolved", func(t *testing.T) {
		each(t, func(t *testing.T, e *env) {
			ctx := t.Context()
			tf := newTalkTeam(t, e)
			must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsSide: ptr(true)}))(t)
			mia := e.join("Mia", "member")
			done := e.p.status("Done")
			todo := e.p.status("Todo")

			must(e.UpdateIssue(ctx, e.owner, tf.issue2.ID, IssueInput{AssigneeID: &tf.w2.UserID}))(t)
			j2, w2Key := tf.startJob(t, tf.f.jobID(tf.issue2.ID))

			// 1. w1 -> w3 waiting for approval, then resolved.
			must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentApproval: ptr(true)}))(t)
			isApp := e.issue("Approval then resolved", IssueInput{StatusID: &todo, AssigneeID: &tf.w1.UserID})
			jApp, _ := tf.startJob(t, tf.f.jobID(isApp.ID))
			e.ok(e.RunnerEnd(ctx, tf.f.ra, jApp.ID, RunnerEndInput{Attempt: jApp.Attempt, Outcome: "done"}))
			mApp := must(e.MessageAgent(ctx, w2Key, MessageAgentInput{To: tf.w1.UserID, Task: isApp.ID, Text: "Held for approval"}))(t)
			var inApp string
			e.ok(e.DB.Q().Get(ctx, &inApp, `SELECT id FROM agent_job_inputs WHERE job_id = ? AND kind = 'agent_message'`, mApp.JobID))
			must(e.UpdateIssue(ctx, mia, isApp.ID, IssueInput{AssigneeID: &tf.w3.UserID}))(t)
			must(e.UpdateIssue(ctx, e.owner, isApp.ID, IssueInput{StatusID: &done}))(t)
			if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE id = ? AND delivered_at IS NOT NULL`, inApp); n != 1 {
				t.Fatalf("approval->resolve: expected input claimed, got %d", n)
			}
			if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'agent.message_undelivered' AND field = 'issue_resolved'`, isApp.ID); n != 1 {
				t.Fatalf("approval->resolve: expected 1 issue_resolved event, got %d", n)
			}
			must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentApproval: ptr(false)}))(t)

			// 2. w1 -> w3 paused, then resolved.
			isPaused := e.issue("Paused then resolved", IssueInput{StatusID: &todo, AssigneeID: &tf.w1.UserID})
			jPaused, _ := tf.startJob(t, tf.f.jobID(isPaused.ID))
			e.ok(e.RunnerEnd(ctx, tf.f.ra, jPaused.ID, RunnerEndInput{Attempt: jPaused.Attempt, Outcome: "done"}))
			mPaused := must(e.MessageAgent(ctx, w2Key, MessageAgentInput{To: tf.w1.UserID, Task: isPaused.ID, Text: "Held for paused"}))(t)
			var inPaused string
			e.ok(e.DB.Q().Get(ctx, &inPaused, `SELECT id FROM agent_job_inputs WHERE job_id = ? AND kind = 'agent_message'`, mPaused.JobID))
			must(e.PauseAgent(ctx, e.owner, tf.w3.UserID))(t)
			must(e.UpdateIssue(ctx, e.owner, isPaused.ID, IssueInput{AssigneeID: &tf.w3.UserID}))(t)
			if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE id = ? AND delivered_at IS NULL`, inPaused); n != 1 {
				t.Fatalf("paused->resolve: expected input still waiting before resolve, got %d", n)
			}
			must(e.UpdateIssue(ctx, e.owner, isPaused.ID, IssueInput{StatusID: &done}))(t)
			if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE id = ? AND delivered_at IS NOT NULL`, inPaused); n != 1 {
				t.Fatalf("paused->resolve: expected input claimed, got %d", n)
			}
			if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'agent.message_undelivered' AND field = 'issue_resolved'`, isPaused.ID); n != 1 {
				t.Fatalf("paused->resolve: expected 1 issue_resolved event, got %d", n)
			}

			// 3. Job ended failed and job ended stopped with an unread message, then resolved.
			for _, outcome := range []string{"failed", "stopped"} {
				isEnded := e.issue("Ended "+outcome+" then resolved", IssueInput{StatusID: &todo, AssigneeID: &tf.w1.UserID})
				rj, _ := tf.startJob(t, tf.f.jobID(isEnded.ID))
				must(e.MessageAgent(ctx, w2Key, MessageAgentInput{To: tf.w1.UserID, Task: isEnded.ID, Text: "Before " + outcome}))(t)
				var inID string
				e.ok(e.DB.Q().Get(ctx, &inID, `SELECT id FROM agent_job_inputs WHERE job_id = ? AND kind = 'agent_message'`, rj.ID))
				e.ok(e.RunnerEnd(ctx, tf.f.ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: outcome}))
				if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE id = ? AND delivered_at IS NULL`, inID); n != 1 {
					t.Fatalf("%s->resolve: expected input still unread after %s, got %d", outcome, outcome, n)
				}
				must(e.UpdateIssue(ctx, e.owner, isEnded.ID, IssueInput{StatusID: &done}))(t)
				if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE id = ? AND delivered_at IS NOT NULL`, inID); n != 1 {
					t.Fatalf("%s->resolve: expected input claimed on resolve, got %d", outcome, n)
				}
				if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'agent.message_undelivered' AND field = 'issue_resolved'`, isEnded.ID); n != 1 {
					t.Fatalf("%s->resolve: expected 1 issue_resolved event, got %d", outcome, n)
				}
			}
			if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE job_id = ? AND kind = ?`, j2.ID, inputKindMessageUndelivered); n != 4 {
				t.Fatalf("expected 4 undelivered notices on sender job, got %d", n)
			}
		})
	})

	t.Run("running and handed-out jobs wait for late ack and runner end with fallback sweep", func(t *testing.T) {
		each(t, func(t *testing.T, e *env) {
			ctx := t.Context()
			tf := newTalkTeam(t, e)
			must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsSide: ptr(true)}))(t)
			mia := e.join("Mia", "member")
			done := e.p.status("Done")
			todo := e.p.status("Todo")

			must(e.UpdateIssue(ctx, e.owner, tf.issue2.ID, IssueInput{AssigneeID: &tf.w2.UserID}))(t)
			j2, w2Key := tf.startJob(t, tf.f.jobID(tf.issue2.ID))

			// 1. Running job: m1 handed to runner (unacked), m2 never sent to runner.
			must(e.UpdateIssue(ctx, e.owner, tf.issue1.ID, IssueInput{AssigneeID: &tf.w1.UserID}))(t)
			jRun, _ := tf.startJob(t, tf.f.jobID(tf.issue1.ID))
			must(e.MessageAgent(ctx, w2Key, MessageAgentInput{To: tf.w1.UserID, Task: tf.issue1.ID, Text: "Handed to runner"}))(t)
			var m1RunID string
			e.ok(e.DB.Q().Get(ctx, &m1RunID, `SELECT id FROM agent_job_inputs WHERE job_id = ? AND kind = 'agent_message' ORDER BY id DESC LIMIT 1`, jRun.ID))
			// Poll delivers m1 to runner, intentionally without acknowledging yet.
			_ = tf.pollRunning(t, 4)
			must(e.MessageAgent(ctx, w2Key, MessageAgentInput{To: tf.w1.UserID, Task: tf.issue1.ID, Text: "Never sent to runner"}))(t)
			var m2RunID string
			e.ok(e.DB.Q().Get(ctx, &m2RunID, `SELECT id FROM agent_job_inputs WHERE job_id = ? AND kind = 'agent_message' ORDER BY id DESC LIMIT 1`, jRun.ID))

			// Person resolves (and reassigns while still resolved): neither input is claimed yet.
			must(e.UpdateIssue(ctx, e.owner, tf.issue1.ID, IssueInput{StatusID: &done}))(t)
			must(e.UpdateIssue(ctx, e.owner, tf.issue1.ID, IssueInput{AssigneeID: &mia.UserID}))(t)
			if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE id IN (?, ?) AND delivered_at IS NULL`, m1RunID, m2RunID); n != 2 {
				t.Fatalf("running resolve: expected both inputs awaiting runner report, got %d unread", n)
			}
			if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'agent.message_undelivered'`, tf.issue1.ID); n != 0 {
				t.Fatalf("running resolve: expected 0 events before runner report, got %d", n)
			}

			// Late ack for m1 succeeds; RunnerEnd returns errRunnerStopped and notifies only for m2.
			e.ok(e.RunnerInputs(ctx, tf.f.ra, jRun.ID, RunnerInputsAck{Attempt: &jRun.Attempt, Delivered: []string{m1RunID}}))
			if err := e.RunnerEnd(ctx, tf.f.ra, jRun.ID, RunnerEndInput{Attempt: jRun.Attempt, Outcome: "stopped"}); err != errRunnerStopped {
				t.Fatalf("running resolve: expected errRunnerStopped, got %v", err)
			}
			if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE id = ? AND delivered_at IS NOT NULL`, m1RunID); n != 1 {
				t.Fatalf("running resolve: expected m1 marked delivered by late ack")
			}
			if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE job_id = ? AND kind = ? AND group_key = ?`, j2.ID, inputKindMessageUndelivered, "undelivered:"+m1RunID); n != 0 {
				t.Fatalf("running resolve: expected no false notice for read m1, got %d", n)
			}
			if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE job_id = ? AND kind = ? AND group_key = ?`, j2.ID, inputKindMessageUndelivered, "undelivered:"+m2RunID); n != 1 {
				t.Fatalf("running resolve: expected 1 notice for unread m2, got %d", n)
			}
			if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'agent.message_undelivered' AND field = 'issue_resolved'`, tf.issue1.ID); n != 1 {
				t.Fatalf("running resolve: expected 1 issue_resolved event, got %d", n)
			}

			// 2. Handed-out job (queued with handed_at != nil): m1 sent in handoff, m2 never sent.
			must(e.UpdateIssue(ctx, e.owner, tf.issue3.ID, IssueInput{AssigneeID: &tf.w1.UserID}))(t)
			m1Handoff := must(e.MessageAgent(ctx, w2Key, MessageAgentInput{To: tf.w1.UserID, Task: tf.issue3.ID, Text: "In start prompt"}))(t)
			var m1HandID string
			e.ok(e.DB.Q().Get(ctx, &m1HandID, `SELECT id FROM agent_job_inputs WHERE job_id = ? AND kind = 'agent_message' ORDER BY id DESC LIMIT 1`, m1Handoff.JobID))
			pHand := tf.pollRunning(t, 4)
			var jHand RunnerJob
			for _, rj := range pHand.Jobs {
				if rj.ID == m1Handoff.JobID {
					jHand = rj
				}
			}
			if jHand.ID == "" {
				t.Fatalf("handed-out resolve: expected job %s handed out, got %+v", m1Handoff.JobID, pHand.Jobs)
			}
			must(e.MessageAgent(ctx, w2Key, MessageAgentInput{To: tf.w1.UserID, Task: tf.issue3.ID, Text: "After handoff"}))(t)
			var m2HandID string
			e.ok(e.DB.Q().Get(ctx, &m2HandID, `SELECT id FROM agent_job_inputs WHERE job_id = ? AND kind = 'agent_message' ORDER BY id DESC LIMIT 1`, jHand.ID))

			must(e.UpdateIssue(ctx, e.owner, tf.issue3.ID, IssueInput{StatusID: &done}))(t)
			if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE id IN (?, ?) AND delivered_at IS NULL`, m1HandID, m2HandID); n != 2 {
				t.Fatalf("handed-out resolve: expected both inputs awaiting runner report, got %d unread", n)
			}
			// Call in the runner's real send order: RunnerSession, RunnerInputs, RunnerEnd.
			e.ok(e.RunnerSession(ctx, tf.f.ra, jHand.ID, RunnerSessionInput{Attempt: jHand.Attempt, Session: "sess-late-hand"}))
			if n := e.count(`SELECT COUNT(*) FROM agent_sessions WHERE issue_id = ? AND session = 'sess-late-hand'`, tf.issue3.ID); n != 0 {
				t.Fatalf("handed-out resolve: expected late session update discarded, got %d rows", n)
			}
			e.ok(e.RunnerInputs(ctx, tf.f.ra, jHand.ID, RunnerInputsAck{Attempt: &jHand.Attempt, Delivered: []string{m1HandID}}))
			if err := e.RunnerEnd(ctx, tf.f.ra, jHand.ID, RunnerEndInput{Attempt: jHand.Attempt, Outcome: "stopped"}); err != errRunnerStopped {
				t.Fatalf("handed-out resolve: expected errRunnerStopped, got %v", err)
			}
			if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE job_id = ? AND kind = ? AND group_key = ?`, j2.ID, inputKindMessageUndelivered, "undelivered:"+m1HandID); n != 0 {
				t.Fatalf("handed-out resolve: expected no false notice for read m1, got %d", n)
			}
			if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE job_id = ? AND kind = ? AND group_key = ?`, j2.ID, inputKindMessageUndelivered, "undelivered:"+m2HandID); n != 1 {
				t.Fatalf("handed-out resolve: expected 1 notice for unread m2, got %d", n)
			}
			if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'agent.message_undelivered' AND field = 'issue_resolved'`, tf.issue3.ID); n != 1 {
				t.Fatalf("handed-out resolve: expected 1 issue_resolved event, got %d", n)
			}

			// 3. Fallback sweep when runner never reports end (waits runnerMissingAfter while runner exists, immediate when deleted).
			isSweep := e.issue("Sweep grace fallback", IssueInput{StatusID: &todo, AssigneeID: &tf.w1.UserID})
			jSweep, _ := tf.startJob(t, tf.f.jobID(isSweep.ID))
			must(e.MessageAgent(ctx, w2Key, MessageAgentInput{To: tf.w1.UserID, Task: isSweep.ID, Text: "Runner disappears"}))(t)
			var mSweepID string
			e.ok(e.DB.Q().Get(ctx, &mSweepID, `SELECT id FROM agent_job_inputs WHERE job_id = ? AND kind = 'agent_message' ORDER BY id DESC LIMIT 1`, jSweep.ID))
			must(e.UpdateIssue(ctx, e.owner, isSweep.ID, IssueInput{StatusID: &done}))(t)

			e.ok(e.SweepUndeliveredAgentMessages(ctx, tf.f.now.Add(runnerMissingAfter-time.Second)))
			if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'agent.message_undelivered'`, isSweep.ID); n != 0 {
				t.Fatalf("sweep before grace: expected 0 events, got %d", n)
			}
			e.ok(e.SweepUndeliveredAgentMessages(ctx, tf.f.now.Add(runnerMissingAfter+time.Second)))
			if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE id = ? AND delivered_at IS NOT NULL`, mSweepID); n != 1 {
				t.Fatalf("sweep after grace: expected mSweep marked delivered")
			}
			if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE job_id = ? AND kind = ? AND group_key = ?`, j2.ID, inputKindMessageUndelivered, "undelivered:"+mSweepID); n != 1 {
				t.Fatalf("sweep after grace: expected 1 notice for mSweep, got %d", n)
			}
			if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'agent.message_undelivered' AND field = 'issue_resolved'`, isSweep.ID); n != 1 {
				t.Fatalf("sweep after grace: expected 1 issue_resolved event, got %d", n)
			}

			// Deleted runner triggers immediate sweep without waiting runnerMissingAfter.
			code2 := must(e.CreateRunnerCode(ctx, e.owner))(t)
			r2 := must(e.PairRunner(ctx, PairRunnerInput{Code: code2.Code, Name: "TempBox", Platform: "darwin/arm64", Version: "2.2.0"}, "192.0.2.2"))(t)
			must(e.UpdateRunner(ctx, e.owner, r2.Runner.ID, RunnerInput{MaxJobs: ptr(int64(2))}))(t)
			ra2 := must(e.RunnerActor(ctx, r2.Token, "192.0.2.2"))(t)
			wDel := e.runnerAgent(e.owner, "WorkerDel")
			must(e.SetAgentSetup(ctx, e.owner, wDel.UserID, AgentSetupInput{
				RunnerID: &r2.Runner.ID, Program: "codex", WorksFor: worksForMembers, AtOnce: 2, Enabled: true,
			}))(t)
			must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{Role: "Temp", AgentID: wDel.UserID, ParentID: &tf.nTop.ID}))(t)
			isDel := e.issue("Deleted runner fallback", IssueInput{StatusID: &todo, AssigneeID: &wDel.UserID})
			pDel := must(e.PollRunner(ctx, ra2, RunnerPollInput{Instance: "inst-del", Free: 2}))(t)
			jDel := pDel.Jobs[0]
			must(e.PollRunner(ctx, ra2, RunnerPollInput{Instance: "inst-del", Running: []RunnerRunningRef{{Job: jDel.ID, Attempt: jDel.Attempt}}, Free: 1}))(t)
			must(e.MessageAgent(ctx, w2Key, MessageAgentInput{To: wDel.UserID, Task: isDel.ID, Text: "Runner deleted"}))(t)
			var mDelID string
			e.ok(e.DB.Q().Get(ctx, &mDelID, `SELECT id FROM agent_job_inputs WHERE job_id = ? AND kind = 'agent_message' ORDER BY id DESC LIMIT 1`, jDel.ID))
			must(e.UpdateIssue(ctx, e.owner, isDel.ID, IssueInput{StatusID: &done}))(t)
			e.ok(e.DeleteRunner(ctx, e.owner, r2.Runner.ID))
			e.ok(e.SweepUndeliveredAgentMessages(ctx, tf.f.now))
			if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE job_id = ? AND kind = ? AND group_key = ?`, j2.ID, inputKindMessageUndelivered, "undelivered:"+mDelID); n != 1 {
				t.Fatalf("deleted runner sweep: expected 1 notice for mDel, got %d", n)
			}
			if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'agent.message_undelivered' AND field = 'issue_resolved'`, isDel.ID); n != 1 {
				t.Fatalf("deleted runner sweep: expected 1 issue_resolved event, got %d", n)
			}
			// 4. Job resolves its own issue with an unread message, person stops the job, and no RunnerEnd arrives.
			isSelfStop := e.issue("Self resolve then stopped", IssueInput{StatusID: &todo, AssigneeID: &tf.w1.UserID})
			jSelfStop, w1SelfStopKey := tf.startJob(t, tf.f.jobID(isSelfStop.ID))
			must(e.MessageAgent(ctx, w2Key, MessageAgentInput{To: tf.w1.UserID, Task: isSelfStop.ID, Text: "Unread before stop"}))(t)
			var mSelfStopID string
			e.ok(e.DB.Q().Get(ctx, &mSelfStopID, `SELECT id FROM agent_job_inputs WHERE job_id = ? AND kind = 'agent_message' ORDER BY id DESC LIMIT 1`, jSelfStop.ID))
			must(e.UpdateIssue(ctx, w1SelfStopKey, isSelfStop.ID, IssueInput{StatusID: &done}))(t)
			stoppedSelf := must(e.StopJob(ctx, e.owner, jSelfStop.ID))(t)
			if stoppedSelf.State != jobStopped {
				t.Fatalf("self-resolve stop: expected stopped, got state=%s detail=%q", stoppedSelf.State, stoppedSelf.Detail)
			}
			e.ok(e.RunnerSession(ctx, tf.f.ra, jSelfStop.ID, RunnerSessionInput{Attempt: jSelfStop.Attempt, Session: "sess-late-stopped"}))
			if n := e.count(`SELECT COUNT(*) FROM agent_sessions WHERE issue_id = ? AND session = 'sess-late-stopped'`, isSelfStop.ID); n != 0 {
				t.Fatalf("self-resolve stop: expected late session update discarded, got %d rows", n)
			}
			e.ok(e.SweepUndeliveredAgentMessages(ctx, tf.f.now.Add(runnerMissingAfter-time.Second)))
			if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE id = ? AND delivered_at IS NULL`, mSelfStopID); n != 1 {
				t.Fatalf("self-resolve stop before grace: expected input still unread, got %d", n)
			}
			if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'agent.message_undelivered'`, isSelfStop.ID); n != 0 {
				t.Fatalf("self-resolve stop before grace: expected 0 events, got %d", n)
			}
			e.ok(e.SweepUndeliveredAgentMessages(ctx, tf.f.now.Add(runnerMissingAfter+time.Second)))
			if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE id = ? AND delivered_at IS NOT NULL`, mSelfStopID); n != 1 {
				t.Fatalf("self-resolve stop after grace: expected mSelfStop marked delivered")
			}
			if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE job_id = ? AND kind = ? AND group_key = ?`, j2.ID, inputKindMessageUndelivered, "undelivered:"+mSelfStopID); n != 1 {
				t.Fatalf("self-resolve stop after grace: expected 1 notice for mSelfStop, got %d", n)
			}
			if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'agent.message_undelivered' AND field = 'issue_resolved'`, isSelfStop.ID); n != 1 {
				t.Fatalf("self-resolve stop after grace: expected 1 issue_resolved event, got %d", n)
			}
			// Repeating the sweep sends no duplicate notice.
			e.ok(e.SweepUndeliveredAgentMessages(ctx, tf.f.now.Add(runnerMissingAfter+2*time.Second)))
			if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'agent.message_undelivered'`, isSelfStop.ID); n != 1 {
				t.Fatalf("self-resolve stop repeat sweep: expected 1 event, got %d", n)
			}
			if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE job_id = ? AND kind = ?`, j2.ID, inputKindMessageUndelivered); n != 5 {
				t.Fatalf("expected 5 undelivered notices on sender job, got %d", n)
			}
		})
	})

	t.Run("the sweep leaves what ended long ago alone", func(t *testing.T) {
		each(t, func(t *testing.T, e *env) {
			ctx := t.Context()
			tf := newTalkTeam(t, e)
			must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsSide: ptr(true)}))(t)
			must(e.UpdateIssue(ctx, e.owner, tf.issue2.ID, IssueInput{AssigneeID: &tf.w1.UserID}))(t)
			j2, w1Key := tf.startJob(t, tf.f.jobID(tf.issue2.ID))

			// A job that ended with its message unread on an issue that is done, as it lies
			// on a server after an update: written directly, since resolving would claim it.
			leftUnread := func(issueID string, ago time.Duration) string {
				msg := must(e.MessageAgent(ctx, w1Key, MessageAgentInput{To: tf.top.UserID, Task: issueID, Text: "Left unread"}))(t)
				var inputID string
				e.ok(e.DB.Q().Get(ctx, &inputID, `SELECT id FROM agent_job_inputs WHERE job_id = ? AND kind = 'agent_message'`, msg.JobID))
				at := tf.f.now.Add(-ago).UnixMilli()
				e.sql(`UPDATE agent_jobs SET state = 'done', ended_at = ? WHERE id = ?`, at, msg.JobID)
				e.sql(`UPDATE issues SET resolved_at = ? WHERE id = ?`, at, issueID)
				return inputID
			}
			old := leftUnread(tf.issue1.ID, 48*time.Hour)
			recent := leftUnread(tf.issue3.ID, time.Hour)

			e.ok(e.SweepUndeliveredAgentMessages(ctx, tf.f.now))
			for inputID, want := range map[string]int{old: 0, recent: 1} {
				if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE job_id = ? AND kind = ? AND group_key = ?`, j2.ID, inputKindMessageUndelivered, "undelivered:"+inputID); n != want {
					t.Fatalf("expected %d notices for the input, got %d (old %s, recent %s)", want, n, old, recent)
				}
			}
		})
	})

	t.Run("a sent message is reported when the issue is resolved days after its job ended", func(t *testing.T) {
		each(t, func(t *testing.T, e *env) {
			ctx := t.Context()
			tf := newTalkTeam(t, e)
			must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsSide: ptr(true)}))(t)
			mia := e.join("Mia", "member")
			done, todo := e.p.status("Done"), e.p.status("Todo")
			must(e.UpdateIssue(ctx, e.owner, tf.issue2.ID, IssueInput{AssigneeID: &tf.w2.UserID}))(t)
			j2, w2Key := tf.startJob(t, tf.f.jobID(tf.issue2.ID))

			// A message that a poll gave to the runner of w1's job.
			sent := func(title string) (string, RunnerJob, []RunnerJobInputs) {
				is := e.issue(title, IssueInput{StatusID: &todo, AssigneeID: &tf.w1.UserID})
				j, _ := tf.startJob(t, tf.f.jobID(is.ID))
				must(e.MessageAgent(ctx, w2Key, MessageAgentInput{To: tf.w1.UserID, Task: is.ID, Text: title}))(t)
				return is.ID, j, tf.pollRunning(t, 4).Inputs
			}
			unread, unreadJob, _ := sent("Stopped before acknowledging")
			must(e.StopJob(ctx, e.owner, unreadJob.ID))(t)
			read, readJob, inputs := sent("Stopped after acknowledging")
			tf.ackInputs(t, inputs)
			must(e.StopJob(ctx, e.owner, readJob.ID))(t)
			must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentApproval: ptr(true)}))(t)
			held, _, _ := sent("Handed to an agent that needs approval")
			must(e.UpdateIssue(ctx, mia, held, IssueInput{AssigneeID: &tf.w3.UserID}))(t)

			tf.f.now = tf.f.now.Add(unreportedMessageMaxAge + time.Hour)
			want := map[string]int{unread: 1, read: 0, held: 1}
			e.ok(e.SweepUndeliveredAgentMessages(ctx, e.clock()))
			for issueID := range want {
				if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'agent.message_undelivered'`, issueID); n != 0 {
					t.Fatalf("expected no notice while the issue is open, got %d", n)
				}
			}
			for issueID := range want {
				must(e.UpdateIssue(ctx, e.owner, issueID, IssueInput{StatusID: &done}))(t)
			}
			e.ok(e.SweepUndeliveredAgentMessages(ctx, e.clock()))
			e.ok(e.SweepUndeliveredAgentMessages(ctx, e.clock()))
			for issueID, n := range want {
				if got := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'agent.message_undelivered' AND field = 'issue_resolved'`, issueID); got != n {
					t.Fatalf("expected %d issue_resolved notices, got %d (unread %s, read %s, held %s)", n, got, unread, read, held)
				}
			}
			if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE job_id = ? AND kind = ?`, j2.ID, inputKindMessageUndelivered); n != 2 {
				t.Fatalf("expected 2 notices on the sender's job, got %d", n)
			}
		})
	})

	t.Run("a message that the handover and the resolved sweep both see is reported once", func(t *testing.T) {
		each(t, func(t *testing.T, e *env) {
			ctx := t.Context()
			tf := newTalkTeam(t, e)
			must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsSide: ptr(true)}))(t)
			must(e.UpdateIssue(ctx, e.owner, tf.issue2.ID, IssueInput{AssigneeID: &tf.w2.UserID}))(t)
			j2, w2Key := tf.startJob(t, tf.f.jobID(tf.issue2.ID))
			done, todo := e.p.status("Done"), e.p.status("Todo")

			// Sent to a runner that never answers, then the issue is taken from the agent.
			sentThenHandedOver := func(title string) string {
				is := e.issue(title, IssueInput{StatusID: &todo, AssigneeID: &tf.w1.UserID})
				tf.startJob(t, tf.f.jobID(is.ID))
				must(e.MessageAgent(ctx, w2Key, MessageAgentInput{To: tf.w1.UserID, Task: is.ID, Text: title}))(t)
				tf.pollRunning(t, 4)
				must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{AssigneeID: ptr("")}))(t)
				return is.ID
			}
			first := sentThenHandedOver("Handover sweep first")
			second := sentThenHandedOver("Resolved sweep first")
			setStatus := func(issueID, status string) {
				must(e.UpdateIssue(ctx, e.owner, issueID, IssueInput{StatusID: &status}))(t)
			}
			sweep := func(step string, wantFirst, wantSecond int) {
				e.ok(e.SweepUndeliveredAgentMessages(ctx, e.clock()))
				for issueID, want := range map[string]int{first: wantFirst, second: wantSecond} {
					if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'agent.message_undelivered'`, issueID); n != want {
						t.Fatalf("%s: expected %d notices, got %d", step, want, n)
					}
				}
			}

			setStatus(second, done)
			tf.f.now = tf.f.now.Add(undeliveredSentGrace)
			sweep("handover grace over", 1, 0)
			setStatus(first, done)
			tf.f.now = tf.f.now.Add(resolvedReportGrace)
			sweep("resolved grace over", 1, 1)
			setStatus(second, todo)
			sweep("reopened", 1, 1)
			if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE job_id = ? AND kind = ?`, j2.ID, inputKindMessageUndelivered); n != 2 {
				t.Fatalf("expected 2 notices on the sender's job, got %d", n)
			}
		})
	})

	t.Run("a delivery that fails after resolving is made up by the sweep", func(t *testing.T) {
		each(t, func(t *testing.T, e *env) {
			ctx := t.Context()
			tf := newTalkTeam(t, e)
			must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsSide: ptr(true)}))(t)
			must(e.UpdateIssue(ctx, e.owner, tf.issue2.ID, IssueInput{AssigneeID: &tf.w1.UserID}))(t)
			j2, w1Key := tf.startJob(t, tf.f.jobID(tf.issue2.ID))
			msg := must(e.MessageAgent(ctx, w1Key, MessageAgentInput{To: tf.top.UserID, Task: tf.issue1.ID, Text: "While the database fails"}))(t)
			var inputID string
			e.ok(e.DB.Q().Get(ctx, &inputID, `SELECT id FROM agent_job_inputs WHERE job_id = ? AND kind = 'agent_message'`, msg.JobID))

			// Only the delivery updates an owed notice, so this fails that and nothing before it.
			if e.DB.Dialect == store.Postgres {
				e.sql(`CREATE FUNCTION notice_down() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'down'; END $$`)
				e.sql(`CREATE TRIGGER notice_down BEFORE UPDATE ON undelivered_agent_message_notices FOR EACH ROW EXECUTE FUNCTION notice_down()`)
			} else {
				e.sql(`CREATE TRIGGER notice_down BEFORE UPDATE ON undelivered_agent_message_notices BEGIN SELECT RAISE(ABORT, 'down'); END`)
			}
			done := e.p.status("Done")
			must(e.UpdateIssue(ctx, e.owner, tf.issue1.ID, IssueInput{StatusID: &done}))(t)
			if err := e.SweepUndeliveredAgentMessages(ctx, tf.f.now); err == nil {
				t.Fatal("expected the sweep to report the failed delivery")
			}
			if n := e.count(`SELECT COUNT(*) FROM undelivered_agent_message_notices WHERE input_id = ? AND reason = 'issue_resolved' AND delivered_at IS NULL`, inputID); n != 1 {
				t.Fatalf("expected the notice still owed, got %d", n)
			}
			if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'agent.message_undelivered'`, tf.issue1.ID); n != 0 {
				t.Fatalf("expected no notice while delivery fails, got %d", n)
			}

			if e.DB.Dialect == store.Postgres {
				e.sql(`DROP TRIGGER notice_down ON undelivered_agent_message_notices`)
			} else {
				e.sql(`DROP TRIGGER notice_down`)
			}
			e.ok(e.SweepUndeliveredAgentMessages(ctx, tf.f.now))
			e.ok(e.SweepUndeliveredAgentMessages(ctx, tf.f.now))
			if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'agent.message_undelivered' AND field = 'issue_resolved'`, tf.issue1.ID); n != 1 {
				t.Fatalf("expected 1 issue_resolved event after the sweep, got %d", n)
			}
			if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE job_id = ? AND kind = ? AND group_key = ?`, j2.ID, inputKindMessageUndelivered, "undelivered:"+inputID); n != 1 {
				t.Fatalf("expected 1 notice on the sender's job, got %d", n)
			}
		})
	})

	t.Run("status category change to done and status deletion notify sender", func(t *testing.T) {
		each(t, func(t *testing.T, e *env) {
			ctx := t.Context()
			tf := newTalkTeam(t, e)
			must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsSide: ptr(true)}))(t)
			done := e.p.status("Done")

			must(e.UpdateIssue(ctx, e.owner, tf.issue2.ID, IssueInput{AssigneeID: &tf.w2.UserID}))(t)
			j2, w2Key := tf.startJob(t, tf.f.jobID(tf.issue2.ID))

			// 1. UpdateStatus changing an open status to category done.
			qaStatus := must(e.CreateStatus(ctx, e.owner, e.p.ID, StatusInput{Name: ptr("QA"), Category: ptr("todo")}))(t)
			isCat := e.issue("Status becomes done", IssueInput{StatusID: &qaStatus.ID})
			mCat := must(e.MessageAgent(ctx, w2Key, MessageAgentInput{To: tf.w1.UserID, Task: isCat.ID, Text: "Before category done"}))(t)
			var inCat string
			e.ok(e.DB.Q().Get(ctx, &inCat, `SELECT id FROM agent_job_inputs WHERE job_id = ? AND kind = 'agent_message'`, mCat.JobID))
			must(e.UpdateStatus(ctx, e.owner, qaStatus.ID, StatusInput{Category: ptr("done")}))(t)
			jCat := must(e.Job(ctx, e.owner, mCat.JobID))(t)
			if jCat.State != jobCanceled || jCat.Detail != jobCanceledResolvedDetail {
				t.Fatalf("UpdateStatus done: expected canceled with %q, got state=%s detail=%q", jobCanceledResolvedDetail, jCat.State, jCat.Detail)
			}
			if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE id = ? AND delivered_at IS NOT NULL`, inCat); n != 1 {
				t.Fatalf("UpdateStatus done: expected input claimed, got %d", n)
			}
			if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'agent.message_undelivered' AND field = 'issue_resolved'`, isCat.ID); n != 1 {
				t.Fatalf("UpdateStatus done: expected 1 issue_resolved event, got %d", n)
			}

			// 2. DeleteStatus moving issues into a done status.
			oldStatus := must(e.CreateStatus(ctx, e.owner, e.p.ID, StatusInput{Name: ptr("Old"), Category: ptr("todo")}))(t)
			isDel := e.issue("Status deleted to done", IssueInput{StatusID: &oldStatus.ID})
			mDel := must(e.MessageAgent(ctx, w2Key, MessageAgentInput{To: tf.w1.UserID, Task: isDel.ID, Text: "Before delete to done"}))(t)
			var inDel string
			e.ok(e.DB.Q().Get(ctx, &inDel, `SELECT id FROM agent_job_inputs WHERE job_id = ? AND kind = 'agent_message'`, mDel.JobID))
			e.ok(e.DeleteStatus(ctx, e.owner, oldStatus.ID, done))
			jDel := must(e.Job(ctx, e.owner, mDel.JobID))(t)
			if jDel.State != jobCanceled || jDel.Detail != jobCanceledResolvedDetail {
				t.Fatalf("DeleteStatus done: expected canceled with %q, got state=%s detail=%q", jobCanceledResolvedDetail, jDel.State, jDel.Detail)
			}
			if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE id = ? AND delivered_at IS NOT NULL`, inDel); n != 1 {
				t.Fatalf("DeleteStatus done: expected input claimed, got %d", n)
			}
			if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'agent.message_undelivered' AND field = 'issue_resolved'`, isDel.ID); n != 1 {
				t.Fatalf("DeleteStatus done: expected 1 issue_resolved event, got %d", n)
			}

			if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE job_id = ? AND kind = ?`, j2.ID, inputKindMessageUndelivered); n != 2 {
				t.Fatalf("expected 2 undelivered notices on sender job, got %d", n)
			}
		})
	})
}
