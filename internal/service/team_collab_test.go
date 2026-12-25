package service

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/store"
)

func TestTeamKnownPromptAndBounds(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("LeadBox", worksForMembers)
		nowMs := f.now.UnixMilli()

		lead := must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{
			Role: "Lead", Purpose: "splits work across specialists", AgentID: f.bot.UserID,
		}))(t)
		if lead.Duty != dutyAuto || lead.EffectiveDuty != dutyWorks {
			t.Fatalf("solo auto node expected effective_duty=works, got duty=%s effective=%s", lead.Duty, lead.EffectiveDuty)
		}

		// Child with active runner, paused child, and away child.
		workerActive := e.agent(e.owner, "ScreenBot")
		must(e.SetAgentSetup(ctx, e.owner, workerActive.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", Model: "gpt-5", WorksFor: worksForMembers, Enabled: true,
		}))(t)
		workerPaused := e.agent(e.owner, "PausedBot")
		must(e.SetAgentSetup(ctx, e.owner, workerPaused.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "claude code", Model: "sonnet", WorksFor: worksForMembers, Enabled: true,
		}))(t)
		e.sql(`UPDATE users SET agent_paused_at = ? WHERE id = ?`, nowMs, workerPaused.UserID)
		workerAway := e.agent(e.owner, "AwayBot")

		must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{
			Role: "UI", Purpose: "screens and CSS", AgentID: workerActive.UserID, ParentID: &lead.ID,
		}))(t)
		must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{
			Role: "Tests", Purpose: "unit tests", AgentID: workerPaused.UserID, ParentID: &lead.ID,
		}))(t)
		must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{
			Role: "Docs", Purpose: "documentation", AgentID: workerAway.UserID, ParentID: &lead.ID,
		}))(t)

		// Lead now has children, so auto duty becomes divides.
		leadPrompt, divides, err := composeTeamPromptSection(ctx, e.DB.Q(), e.p.ID, f.bot.UserID, nowMs)
		e.ok(err)
		if !divides {
			t.Fatal("expected lead with children in auto duty to divide")
		}
		for _, want := range []string{"ScreenBot", "screens and CSS", "codex/gpt-5", "free", "PausedBot", "paused", "AwayBot", "runner away", "team_status", "read-only"} {
			if !strings.Contains(leadPrompt, want) {
				t.Fatalf("lead prompt missing %q:\n%s", want, leadPrompt)
			}
		}

		// Leaf agent gets own role/purpose and who is above, NOT peers/siblings.
		leafPrompt, leafDivides, err := composeTeamPromptSection(ctx, e.DB.Q(), e.p.ID, workerActive.UserID, nowMs)
		e.ok(err)
		if leafDivides {
			t.Fatal("expected leaf agent not to divide")
		}
		if !strings.Contains(leafPrompt, "screens and CSS") || !strings.Contains(leafPrompt, "Reports to:") {
			t.Fatalf("leaf prompt missing own purpose or parent:\n%s", leafPrompt)
		}
		if strings.Contains(leafPrompt, "PausedBot") || strings.Contains(leafPrompt, "AwayBot") {
			t.Fatalf("leaf prompt should not list siblings:\n%s", leafPrompt)
		}

		// Fresh team_status reflects exact states.
		st := must(e.TeamStatus(ctx, e.owner, e.p.ID))(t)
		byName := map[string]TeamMemberStatus{}
		for _, m := range st.Members {
			byName[m.Name] = m
		}
		if byName["ScreenBot"].State != "free" || byName["PausedBot"].State != "paused" || byName["AwayBot"].State != "runner away" {
			t.Fatalf("unexpected team_status states: %+v", st.Members)
		}

		// Many agents: prompt stays <= 3 KB and includes truncation hint.
		for i := range 30 {
			bot := e.agent(e.owner, fmt.Sprintf("Specialist-%02d", i))
			must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{
				Role:     fmt.Sprintf("Role-%02d", i),
				Purpose:  strings.Repeat("backend and storage work ", 5),
				AgentID:  bot.UserID,
				ParentID: &lead.ID,
			}))(t)
		}
		bigPrompt, _, err := composeTeamPromptSection(ctx, e.DB.Q(), e.p.ID, f.bot.UserID, nowMs)
		e.ok(err)
		if len(bigPrompt) > teamPromptMaxBytes {
			t.Fatalf("team prompt exceeded %d bytes: got %d", teamPromptMaxBytes, len(bigPrompt))
		}
		if !strings.Contains(bigPrompt, "team_status") {
			t.Fatalf("truncated team prompt missing team_status hint:\n%s", bigPrompt)
		}
	})
}

func TestDividesNodeIsReadOnlyAndProjectAtOnceLimit(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("DivBox", worksForMembers)
		lead := must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{
			Role: "Lead", Duty: dutyDivides, AgentID: f.bot.UserID,
		}))(t)
		worker := e.agent(e.owner, "WorkerBot")
		must(e.SetAgentSetup(ctx, e.owner, worker.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "claude code", WorksFor: worksForMembers, AtOnce: 4, Enabled: true,
		}))(t)
		must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{
			Role: "Worker", Duty: dutyWorks, AgentID: worker.UserID, ParentID: &lead.ID,
		}))(t)

		// Raise runner max_jobs and set project agents_at_once = 2.
		must(e.UpdateRunner(ctx, e.owner, f.runner.ID, RunnerInput{MaxJobs: ptr(int64(8))}))(t)
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsRights: ptr(rightsFull), AgentsAtOnce: ptr(int64(2))}))(t)

		// Divides node gets ReadOnly=true, Rights=local, and server refuses push token & PR.
		iLead := e.issue("Plan split", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		must(e.UpdateIssue(ctx, e.owner, iLead.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
		polled := f.poll("inst-div", nil, 4)
		if len(polled.Jobs) != 1 || !polled.Jobs[0].Project.ReadOnly || polled.Jobs[0].Project.Rights != rightsLocal {
			t.Fatalf("expected divides job read-only/local, got %+v", polled.Jobs)
		}
		jLead := polled.Jobs[0]
		ra := RunnerActor{RunnerID: f.runner.ID, UserID: e.owner.UserID}
		e.refused(skip(e.RunnerGitToken(ctx, ra, jLead.ID, RunnerGitTokenInput{Attempt: jLead.Attempt, For: "push"})), "forbidden")
		e.refused(skip(e.RunnerPullRequest(ctx, ra, jLead.ID, RunnerPullRequestInput{Attempt: jLead.Attempt, Branch: "kura/test", Title: "PR"})), "forbidden")

		// Queue two more issues for worker: only 1 of them can start while lead holds 1 slot (project limit 2).
		i2 := e.issue("Work 2", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		i3 := e.issue("Work 3", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		must(e.UpdateIssue(ctx, e.owner, i2.ID, IssueInput{AssigneeID: &worker.UserID}))(t)
		must(e.UpdateIssue(ctx, e.owner, i3.ID, IssueInput{AssigneeID: &worker.UserID}))(t)

		polled2 := f.poll("inst-div", []RunnerRunningRef{{Job: jLead.ID, Attempt: jLead.Attempt}}, 4)
		if len(polled2.Jobs) != 1 {
			t.Fatalf("expected exactly 1 additional job under agents_at_once=2, got %d", len(polled2.Jobs))
		}
		var queuedDetail string
		e.ok(e.DB.Q().Get(ctx, &queuedDetail, `SELECT detail FROM agent_jobs WHERE issue_id = ? AND state = 'queued'`, i3.ID))
		if queuedDetail != waitProjectLimit {
			t.Fatalf("expected queued job detail %q, got %q", waitProjectLimit, queuedDetail)
		}
		_ = store.NewID()
		_ = time.Second
	})
}

func TestBacklogTalkAssignAndRefuseOutside(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("TalkBox", worksForMembers)
		lead := must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{
			Role: "Lead", AgentID: f.bot.UserID,
		}))(t)
		worker := e.agent(e.owner, "BacklogWorker")
		must(e.SetAgentSetup(ctx, e.owner, worker.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForMembers, Enabled: true,
		}))(t)
		must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{
			Role: "Dev", AgentID: worker.UserID, ParentID: &lead.ID,
		}))(t)

		talkJob := must(e.PostTalkMessage(ctx, e.owner, e.p.ID, f.bot.UserID, "give out the backlog"))(t)
		polled := f.poll("inst-talk", nil, 2)
		if len(polled.Jobs) != 1 || polled.Jobs[0].ID != talkJob.ID {
			t.Fatalf("expected talk job handed out, got %+v", polled.Jobs)
		}
		var keyID string
		e.ok(e.DB.Q().Get(ctx, &keyID, `SELECT key_id FROM agent_jobs WHERE id = ?`, talkJob.ID))
		talkActor := Actor{UserID: f.bot.UserID, Kind: "agent", KeyID: keyID, AgentID: f.bot.UserID, JobID: talkJob.ID, JobProjectID: e.p.ID, Scopes: []string{ScopeWrite}}

		backlog := e.issue("Planned from talk", IssueInput{StatusID: ptr(e.p.status("Backlog"))})
		outside := e.issue("From stranger", IssueInput{StatusID: ptr(e.p.status("Backlog"))})
		e.sql(`UPDATE issues SET outside = TRUE WHERE id = ?`, outside.ID)

		// Moving existing backlog issue to Todo and assigning below succeeds.
		moved := must(e.UpdateIssue(ctx, talkActor, backlog.ID, IssueInput{
			StatusID:   ptr(e.p.status("Todo")),
			AssigneeID: &worker.UserID,
		}))(t)
		if moved.StatusID != e.p.status("Todo") || deref(moved.AssigneeID) != worker.UserID {
			t.Fatalf("expected backlog issue moved and assigned, got %+v", moved)
		}

		// Assigning unaccepted outside issue to worker is refused.
		e.refused(skip(e.UpdateIssue(ctx, talkActor, outside.ID, IssueInput{
			StatusID:   ptr(e.p.status("Todo")),
			AssigneeID: &worker.UserID,
		})), "outside")
	})
}
