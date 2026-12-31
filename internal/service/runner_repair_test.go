package service

import (
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/store"
)

func TestAgentRepairSetupPermissionsAndProposal(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("rp-box", worksForOwner)

		// An agent key cannot change repair choice fields.
		botKey := f.bot
		botKey.KeyID = "test-key"
		botKey.Scopes = []string{ScopeRead, ScopeWrite}
		e.refused(skip(e.SetAgentSetup(ctx, botKey, f.bot.UserID, AgentSetupInput{
			RunnerID:     &f.runner.ID,
			Program:      "codex",
			RepairModel:  "gpt-5-mini",
			RepairEffort: "low",
			Enabled:      true,
		})), "session_required")

		// Default columns are empty for existing rows.
		if e.DB.Dialect == store.SQLite {
			for _, tbl := range []string{"agent_setups", "agent_proposals"} {
				var cols []struct {
					Name string  `db:"name"`
					Dflt *string `db:"dflt_value"`
				}
				e.ok(e.DB.Q().Select(ctx, &cols, `SELECT name, dflt_value FROM pragma_table_info('`+tbl+`')`))
				seen := map[string]string{}
				for _, c := range cols {
					if c.Dflt != nil {
						seen[c.Name] = *c.Dflt
					}
				}
				if seen["repair_model"] != "''" || seen["repair_effort"] != "''" {
					t.Fatalf("%s expected empty string defaults, got repair_model=%q repair_effort=%q", tbl, seen["repair_model"], seen["repair_effort"])
				}
			}
		}

		// Save and clear repair choice on an existing setup.
		saved := must(e.SetAgentSetup(ctx, e.owner, f.bot.UserID, AgentSetupInput{
			RunnerID:     &f.runner.ID,
			Program:      "codex",
			Model:        "gpt-5",
			Effort:       "xhigh",
			RepairModel:  "gpt-5-mini",
			RepairEffort: "low",
			Enabled:      true,
		}))(t)
		if saved.RepairModel != "gpt-5-mini" || saved.RepairEffort != "low" {
			t.Fatalf("unexpected saved repair choice: %+v", saved)
		}
		cleared := must(e.SetAgentSetup(ctx, e.owner, f.bot.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID,
			Program:  "codex",
			Model:    "gpt-5",
			Effort:   "xhigh",
			Enabled:  true,
		}))(t)
		if cleared.RepairModel != "" || cleared.RepairEffort != "" {
			t.Fatalf("expected cleared repair choice, got %+v", cleared)
		}

		// Top agent proposal carries repair fields into the accepted setup and allows owner override.
		top := e.runnerAgent(e.owner, "TopRepair")
		must(e.SetAgentSetup(ctx, e.owner, top.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", Enabled: true,
		}))(t)
		must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{Role: "Lead", AgentID: top.UserID}))(t)
		topKey := top
		topKey.KeyID = "test-key-top-rp"
		topKey.Scopes = []string{ScopeRead, ScopeWrite}

		prop := must(e.ProposeAgent(ctx, topKey, e.p.ID, AgentProposalInput{
			Role:         "Helper",
			Program:      "codex",
			Model:        "gpt-5",
			Effort:       "xhigh",
			RepairModel:  "gpt-5-mini",
			RepairEffort: "low",
		}))(t)
		if prop.RepairModel != "gpt-5-mini" || prop.RepairEffort != "low" {
			t.Fatalf("unexpected proposal repair fields: %+v", prop)
		}
		accepted := must(e.AcceptAgentProposal(ctx, e.owner, e.p.ID, prop.ID, AcceptProposalInput{
			RunnerID: &f.runner.ID,
		}))(t)
		if accepted.Setup.RepairModel != "gpt-5-mini" || accepted.Setup.RepairEffort != "low" {
			t.Fatalf("expected accepted setup to inherit repair fields, got %+v", accepted.Setup)
		}

		prop2 := must(e.ProposeAgent(ctx, topKey, e.p.ID, AgentProposalInput{
			Role:         "Helper 2",
			Program:      "codex",
			Model:        "gpt-5",
			Effort:       "xhigh",
			RepairModel:  "gpt-5-mini",
			RepairEffort: "low",
		}))(t)
		empty := ""
		medium := "medium"
		accepted2 := must(e.AcceptAgentProposal(ctx, e.owner, e.p.ID, prop2.ID, AcceptProposalInput{
			RunnerID:     &f.runner.ID,
			RepairModel:  &empty,
			RepairEffort: &medium,
		}))(t)
		if accepted2.Setup.RepairModel != "" || accepted2.Setup.RepairEffort != "medium" {
			t.Fatalf("expected accepted setup to honor override, got %+v", accepted2.Setup)
		}
	})
}

func insertRepairJob(t *testing.T, e *env, f *runnerFixture, issueID, reason, headSHA string) string {
	t.Helper()
	id := store.NewID()
	e.ok(e.DB.Q().Insert(t.Context(), "agent_jobs",
		"id, agent_id, issue_id, project_id, runner_id, program, reason, ignores_blockers, state, attempt, detail, head_sha, created_at",
		id, f.bot.UserID, issueID, e.p.ID, f.runner.ID, "codex", reason, oneOf(reason, "conflict", "ci"), jobQueued, 0, "", headSHA, f.now.UnixMilli()))
	return id
}

func TestAgentRepairEmptyStaysUnchanged(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("rp-empty", worksForOwner)
		must(e.SetAgentSetup(ctx, e.owner, f.bot.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID,
			Program:  "codex",
			Model:    "gpt-5",
			Effort:   "xhigh",
			Enabled:  true,
		}))(t)
		progs := map[string]RunnerProgram{"codex": {Version: "1.0", SignedIn: true}}
		is := e.issue("Empty repair", IssueInput{})

		j1ID := insertRepairJob(t, e, f, is.ID, "conflict", "aaa1111")
		p1 := must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-1", Programs: progs, Free: 1}))(t)
		if len(p1.Jobs) != 1 || p1.Jobs[0].ID != j1ID {
			t.Fatalf("expected %s, got %+v", j1ID, p1.Jobs)
		}
		if p1.Jobs[0].Model != "gpt-5" || p1.Jobs[0].Effort != "xhigh" {
			t.Fatalf("expected normal choice when repair empty, got model=%q effort=%q", p1.Jobs[0].Model, p1.Jobs[0].Effort)
		}
		stored := must(e.Job(ctx, e.owner, j1ID))(t)
		if stored.ChoiceReason != "" {
			t.Fatalf("expected empty choice_reason, got %q", stored.ChoiceReason)
		}
	})
}

func TestAgentRepairEffortOnlyKeepsSessionAndEscalates(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("rp-effort", worksForOwner)
		must(e.SetAgentSetup(ctx, e.owner, f.bot.UserID, AgentSetupInput{
			RunnerID:     &f.runner.ID,
			Program:      "codex",
			Model:        "gpt-5",
			Effort:       "xhigh",
			RepairEffort: "low",
			Enabled:      true,
		}))(t)
		progs := map[string]RunnerProgram{"codex": {Version: "1.0", SignedIn: true}}
		is := e.issue("Effort only repair", IssueInput{AssigneeID: &f.bot.UserID})

		// First job runs normally and stores a session.
		p0 := must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-1", Programs: progs, Free: 1}))(t)
		if len(p0.Jobs) != 1 {
			t.Fatalf("expected initial job, got %+v", p0.Jobs)
		}
		j0 := p0.Jobs[0]
		if j0.Model != "gpt-5" || j0.Effort != "xhigh" {
			t.Fatalf("expected normal initial job, got model=%q effort=%q", j0.Model, j0.Effort)
		}
		e.ok(e.RunnerSession(ctx, f.ra, j0.ID, RunnerSessionInput{Attempt: j0.Attempt, Session: "sess-1"}))
		e.ok(e.RunnerEnd(ctx, f.ra, j0.ID, RunnerEndInput{Attempt: j0.Attempt, Outcome: "done"}))

		// First conflict on head1 uses cheap effort and resumes sess-1.
		f.now = f.now.Add(time.Minute)
		j1ID := insertRepairJob(t, e, f, is.ID, "conflict", "head111")
		p1 := must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-1", Programs: progs, Free: 1}))(t)
		if len(p1.Jobs) != 1 || p1.Jobs[0].ID != j1ID {
			t.Fatalf("expected conflict job %s, got %+v", j1ID, p1.Jobs)
		}
		j1 := p1.Jobs[0]
		if j1.Model != "gpt-5" || j1.Effort != "low" || j1.Session != "sess-1" {
			t.Fatalf("expected cheap effort reusing session, got model=%q effort=%q session=%q", j1.Model, j1.Effort, j1.Session)
		}
		if got := must(e.Job(ctx, e.owner, j1.ID))(t); got.ChoiceReason != choiceReasonRepair {
			t.Fatalf("expected choice_reason=%q, got %q", choiceReasonRepair, got.ChoiceReason)
		}

		// Lost poll response for the same attempt keeps the same repair choice.
		p1Dup := must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-1", Programs: progs, Free: 1}))(t)
		if len(p1Dup.Jobs) != 1 || p1Dup.Jobs[0].ID != j1ID || p1Dup.Jobs[0].Attempt != j1.Attempt || p1Dup.Jobs[0].Effort != "low" {
			t.Fatalf("expected idempotent re-handoff with low effort, got %+v", p1Dup.Jobs)
		}
		if got := must(e.Job(ctx, e.owner, j1.ID))(t); got.ChoiceReason != choiceReasonRepair {
			t.Fatalf("expected choice_reason=%q on re-handoff, got %q", choiceReasonRepair, got.ChoiceReason)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, j1.ID, RunnerEndInput{Attempt: j1.Attempt, Outcome: "done"}))

		// Second conflict on the same head1 escalates to normal effort and keeps sess-1 (same model).
		f.now = f.now.Add(time.Minute)
		j2ID := insertRepairJob(t, e, f, is.ID, "conflict", "head111")
		p2 := must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-1", Programs: progs, Free: 1}))(t)
		if len(p2.Jobs) != 1 || p2.Jobs[0].ID != j2ID {
			t.Fatalf("expected escalated conflict job %s, got %+v", j2ID, p2.Jobs)
		}
		j2 := p2.Jobs[0]
		if j2.Model != "gpt-5" || j2.Effort != "xhigh" || j2.Session != "sess-1" {
			t.Fatalf("expected normal effort reusing session, got model=%q effort=%q session=%q", j2.Model, j2.Effort, j2.Session)
		}
		if got := must(e.Job(ctx, e.owner, j2.ID))(t); got.ChoiceReason != choiceReasonRepairAfterFail {
			t.Fatalf("expected choice_reason=%q, got %q", choiceReasonRepairAfterFail, got.ChoiceReason)
		}
	})
}

func TestAgentRepairModelSwitchFreshSessionAndConsecutiveCause(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("rp-model", worksForOwner)
		must(e.SetAgentSetup(ctx, e.owner, f.bot.UserID, AgentSetupInput{
			RunnerID:     &f.runner.ID,
			Program:      "codex",
			Model:        "gpt-5",
			Effort:       "xhigh",
			RepairModel:  "gpt-5-mini",
			RepairEffort: "low",
			Enabled:      true,
		}))(t)
		progs := map[string]RunnerProgram{"codex": {Version: "1.0", SignedIn: true}}
		is := e.issue("Model switch repair", IssueInput{AssigneeID: &f.bot.UserID})

		// Initial job stores sess-norm on gpt-5.
		p0 := must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-1", Programs: progs, Free: 1}))(t)
		j0 := p0.Jobs[0]
		e.ok(e.RunnerSession(ctx, f.ra, j0.ID, RunnerSessionInput{Attempt: j0.Attempt, Session: "sess-norm"}))
		e.ok(e.RunnerEnd(ctx, f.ra, j0.ID, RunnerEndInput{Attempt: j0.Attempt, Outcome: "done"}))

		// First CI try on head1 switches to gpt-5-mini/low in a fresh session.
		f.now = f.now.Add(time.Minute)
		j1ID := insertRepairJob(t, e, f, is.ID, "ci", "head111")
		p1 := must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-1", Programs: progs, Free: 1}))(t)
		j1 := p1.Jobs[0]
		if j1.ID != j1ID || j1.Model != "gpt-5-mini" || j1.Effort != "low" || j1.Session != "" {
			t.Fatalf("expected cheap model in fresh session, got %+v", j1)
		}
		if got := must(e.Job(ctx, e.owner, j1.ID))(t); got.ChoiceReason != choiceReasonRepair {
			t.Fatalf("expected choice_reason=%q, got %q", choiceReasonRepair, got.ChoiceReason)
		}
		e.ok(e.RunnerSession(ctx, f.ra, j1.ID, RunnerSessionInput{Attempt: j1.Attempt, Session: "sess-cheap"}))
		e.ok(e.RunnerEnd(ctx, f.ra, j1.ID, RunnerEndInput{Attempt: j1.Attempt, Outcome: "done"}))

		// Consecutive CI try even on head2 escalates to normal model/effort in a fresh session.
		f.now = f.now.Add(time.Minute)
		j2ID := insertRepairJob(t, e, f, is.ID, "ci", "head222")
		p2 := must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-1", Programs: progs, Free: 1}))(t)
		j2 := p2.Jobs[0]
		if j2.ID != j2ID || j2.Model != "gpt-5" || j2.Effort != "xhigh" || j2.Session != "" {
			t.Fatalf("expected escalated normal model in fresh session, got %+v", j2)
		}
		if got := must(e.Job(ctx, e.owner, j2.ID))(t); got.ChoiceReason != choiceReasonRepairAfterFail {
			t.Fatalf("expected choice_reason=%q, got %q", choiceReasonRepairAfterFail, got.ChoiceReason)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, j2.ID, RunnerEndInput{Attempt: j2.Attempt, Outcome: "done"}))

		// Different cause (conflict) on head2 starts cheap again.
		f.now = f.now.Add(time.Minute)
		j3ID := insertRepairJob(t, e, f, is.ID, "conflict", "head222")
		p3 := must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-1", Programs: progs, Free: 1}))(t)
		j3 := p3.Jobs[0]
		if j3.ID != j3ID || j3.Model != "gpt-5-mini" || j3.Effort != "low" {
			t.Fatalf("expected conflict to start cheap, got %+v", j3)
		}
		if got := must(e.Job(ctx, e.owner, j3.ID))(t); got.ChoiceReason != choiceReasonRepair {
			t.Fatalf("expected choice_reason=%q, got %q", choiceReasonRepair, got.ChoiceReason)
		}
		e.ok(e.RunnerSession(ctx, f.ra, j3.ID, RunnerSessionInput{Attempt: j3.Attempt, Session: "sess-conflict-cheap"}))
		e.ok(e.RunnerEnd(ctx, f.ra, j3.ID, RunnerEndInput{Attempt: j3.Attempt, Outcome: "done"}))

		// Non-repair job after cheap repair switches back to normal model in a fresh session.
		f.now = f.now.Add(time.Minute)
		j4ID := insertRepairJob(t, e, f, is.ID, "comment", "")
		p4 := must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-1", Programs: progs, Free: 1}))(t)
		j4 := p4.Jobs[0]
		if j4.ID != j4ID || j4.Model != "gpt-5" || j4.Effort != "xhigh" || j4.Session != "" {
			t.Fatalf("expected normal choice in fresh session after cheap repair, got %+v", j4)
		}
		if got := must(e.Job(ctx, e.owner, j4.ID))(t); got.ChoiceReason != "" {
			t.Fatalf("expected empty choice_reason on comment job, got %q", got.ChoiceReason)
		}
	})
}

func TestAgentRepairSkipsWhenModelLimitedOrFallbackActive(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("rp-lim", worksForOwner)
		must(e.SetAgentSetup(ctx, e.owner, f.bot.UserID, AgentSetupInput{
			RunnerID:        &f.runner.ID,
			Program:         "codex",
			Model:           "gpt-5",
			Effort:          "xhigh",
			RepairModel:     "gpt-5-mini",
			RepairEffort:    "low",
			FallbackProgram: "claude code",
			FallbackModel:   "claude-sonnet-4-6",
			FallbackEffort:  "medium",
			Enabled:         true,
		}))(t)
		progs := map[string]RunnerProgram{
			"codex":       {Version: "1.0", SignedIn: true},
			"claude code": {Version: "2.0", SignedIn: true},
		}
		is := e.issue("Repair limit and fallback", IssueInput{})

		// When repair_model is limited, run with the normal model/effort.
		until := f.now.Add(30 * time.Minute).UnixMilli()
		e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
			_, err := e.recordJobLimit(ctx, q, f.runner.ID, "codex", "gpt-5-mini", true, "mini limit", &until, f.now.UnixMilli())
			return err
		}))
		j1ID := insertRepairJob(t, e, f, is.ID, "ci", "head111")
		p1 := must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-1", Programs: progs, Free: 1}))(t)
		j1 := p1.Jobs[0]
		if j1.ID != j1ID || j1.Program != "codex" || j1.Model != "gpt-5" || j1.Effort != "xhigh" {
			t.Fatalf("expected normal choice when repair model limited, got %+v", j1)
		}
		if got := must(e.Job(ctx, e.owner, j1.ID))(t); got.ChoiceReason != "" {
			t.Fatalf("expected empty choice_reason when repair skipped, got %q", got.ChoiceReason)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, j1.ID, RunnerEndInput{Attempt: j1.Attempt, Outcome: "done"}))

		// When primary program is limited, fallback wins over repair choice.
		f.now = f.now.Add(time.Minute)
		e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
			if err := resetModelLimitAfterSuccess(ctx, q, f.runner.ID, "codex", "gpt-5-mini", f.now.UnixMilli()); err != nil {
				return err
			}
			_, err := e.recordProgramLimit(ctx, q, f.runner.ID, "codex", "codex limit", &until, f.now.UnixMilli())
			return err
		}))
		j2ID := insertRepairJob(t, e, f, is.ID, "conflict", "head222")
		p2 := must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-1", Programs: progs, Free: 1}))(t)
		j2 := p2.Jobs[0]
		if j2.ID != j2ID || j2.Program != "claude code" || j2.Model != "claude-sonnet-4-6" || j2.Effort != "medium" {
			t.Fatalf("expected fallback choice to win, got %+v", j2)
		}
		stored := must(e.Job(ctx, e.owner, j2.ID))(t)
		if stored.FallbackReason != "limit" || stored.ChoiceReason != "" {
			t.Fatalf("expected fallback_reason=limit and empty choice_reason, got %+v", stored)
		}
	})
}

func TestAgentRepairFollowUpWithoutHeadEscalates(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("rp-fu", worksForOwner)
		must(e.SetAgentSetup(ctx, e.owner, f.bot.UserID, AgentSetupInput{
			RunnerID:     &f.runner.ID,
			Program:      "codex",
			Model:        "gpt-5",
			Effort:       "xhigh",
			RepairEffort: "low",
			Enabled:      true,
		}))(t)
		progs := map[string]RunnerProgram{"codex": {Version: "1.0", SignedIn: true}}
		is := e.issue("Follow up repair", IssueInput{})

		j1ID := insertRepairJob(t, e, f, is.ID, "ci", "head111")
		p1 := must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-1", Programs: progs, Free: 1}))(t)
		j1 := p1.Jobs[0]
		if j1.ID != j1ID || j1.Effort != "low" {
			t.Fatalf("expected cheap first ci try, got %+v", j1)
		}
		e.ok(e.DB.Q().Insert(ctx, "agent_job_inputs", "id, job_id, kind, body, created_at", store.NewID(), j1.ID, "ci", "still red", f.now.UnixMilli()))
		e.ok(e.RunnerEnd(ctx, f.ra, j1.ID, RunnerEndInput{Attempt: j1.Attempt, Outcome: "done"}))

		p2 := must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-1", Programs: progs, Free: 1}))(t)
		if len(p2.Jobs) != 1 {
			t.Fatalf("expected follow-up ci job, got %+v", p2.Jobs)
		}
		j2 := p2.Jobs[0]
		if j2.Reason != "ci" || j2.Effort != "xhigh" {
			t.Fatalf("expected follow-up ci job to escalate to xhigh, got reason=%q effort=%q", j2.Reason, j2.Effort)
		}
		if got := must(e.Job(ctx, e.owner, j2.ID))(t); got.ChoiceReason != choiceReasonRepairAfterFail {
			t.Fatalf("expected choice_reason=%q, got %q", choiceReasonRepairAfterFail, got.ChoiceReason)
		}
	})
}
