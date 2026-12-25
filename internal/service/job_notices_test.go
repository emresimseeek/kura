package service

import (
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/github/githubtest"
)

func TestRunningJobIssueEditBacklogAndBlockerNotices(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		f := e.runnerSetup("Box", worksForOwner)
		e.clock = fake.Now

		is := e.issue("Original title", IssueInput{AssigneeID: &f.bot.UserID})
		rj := f.handoffOne("inst-1")

		// Labels, rank, and dates send nothing.
		lbl := must(e.CreateLabel(ctx, e.owner, e.p.WorkspaceID, LabelInput{Name: ptr("bug"), Color: ptr("red")}))(t)
		must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{LabelIDs: &[]string{lbl.ID}, DueDate: ptr("2026-12-30")}))(t)
		if e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE job_id = ?`, rj.ID) != 0 {
			t.Fatal("labels and dates must not notify running job")
		}

		// Agent editing its own issue sends nothing.
		agentActor := Actor{UserID: f.bot.UserID, Kind: "agent", KeyID: "k-self", JobID: rj.ID, Via: "mcp", Scopes: []string{ScopeRead, ScopeWrite}}
		e.sql(`UPDATE agent_jobs SET key_id = 'k-self' WHERE id = ?`, rj.ID)
		must(e.UpdateIssue(ctx, agentActor, is.ID, IssueInput{Title: ptr("Agent edit")}))(t)
		if e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE job_id = ?`, rj.ID) != 0 {
			t.Fatal("agent self-edits must not notify running job")
		}

		// Multiple human title/description edits coalesce into ONE input after 2 minutes.
		must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{Title: ptr("First edit")}))(t)
		must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{Description: ptr("Second edit")}))(t)
		if e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE job_id = ? AND kind = ?`, rj.ID, inputKindIssueChanged) != 1 {
			t.Fatal("expected single coalesced issue_changed input")
		}
		if p := f.poll("inst-1", []RunnerRunningRef{{Job: rj.ID, Attempt: rj.Attempt}}, 1); len(p.Inputs) != 0 {
			t.Fatalf("expected issue_changed held during 2m window, got %+v", p.Inputs)
		}
		fake.Pass(issueEditCollectWindow + time.Second)
		if p := f.poll("inst-1", []RunnerRunningRef{{Job: rj.ID, Attempt: rj.Attempt}}, 1); len(p.Inputs) != 1 || p.Inputs[0].Items[0].Kind != inputKindIssueChanged {
			t.Fatalf("expected issue_changed delivered after 2m window, got %+v", p.Inputs)
		}

		// Moving to backlog notifies running job immediately.
		backlog := e.p.status("Backlog")
		must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{StatusID: &backlog}))(t)
		if e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE job_id = ? AND kind = ?`, rj.ID, inputKindIssueBacklog) != 1 {
			t.Fatal("expected issue_backlog input on running job")
		}

		// Adding an open blocker notifies running job immediately.
		blocker := e.issue("Blocker", IssueInput{})
		must(e.LinkIssue(ctx, e.owner, blocker.ID, "blocks", is.ID))(t)
		if e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE job_id = ? AND kind = ?`, rj.ID, inputKindIssueBlocked) != 1 {
			t.Fatal("expected issue_blocked input on running job")
		}
	})
}
