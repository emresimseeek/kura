package service

import (
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/github/githubtest"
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
			var jobCols []struct {
				Name string  `db:"name"`
				Dflt *string `db:"dflt_value"`
			}
			e.ok(e.DB.Q().Select(ctx, &jobCols, `SELECT name, dflt_value FROM pragma_table_info('agent_jobs')`))
			seenJob := map[string]string{}
			for _, c := range jobCols {
				if c.Dflt != nil {
					seenJob[c.Name] = *c.Dflt
				}
			}
			if seenJob["choice_reason"] != "''" || seenJob["repair_cause"] != "''" || seenJob["repair_head_sha"] != "''" {
				t.Fatalf("agent_jobs expected empty string defaults, got choice_reason=%q repair_cause=%q repair_head_sha=%q", seenJob["choice_reason"], seenJob["repair_cause"], seenJob["repair_head_sha"])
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

func TestAgentRepairInterruptedAndMovedPreservesChoiceAndSession(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("rp-int", worksForOwner)
		f2 := e.runnerSetup("rp-int-2", worksForOwner)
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
		is := e.issue("Interrupted repair", IssueInput{AssigneeID: &f.bot.UserID})

		// Initial normal job saves sess-norm on gpt-5.
		p0 := must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-1", Programs: progs, Free: 1}))(t)
		j0 := p0.Jobs[0]
		e.ok(e.RunnerSession(ctx, f.ra, j0.ID, RunnerSessionInput{Attempt: j0.Attempt, Session: "sess-norm"}))
		e.ok(e.RunnerEnd(ctx, f.ra, j0.ID, RunnerEndInput{Attempt: j0.Attempt, Outcome: "done"}))

		// Cheap CI job starts on head1 and stores sess-cheap.
		f.now = f.now.Add(time.Minute)
		j1ID := insertRepairJob(t, e, f, is.ID, "ci", "head111")
		p1 := must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-1", Programs: progs, Free: 1}))(t)
		j1 := p1.Jobs[0]
		if j1.ID != j1ID || j1.Model != "gpt-5-mini" || j1.Effort != "low" || j1.Session != "" {
			t.Fatalf("expected cheap ci in fresh session, got %+v", j1)
		}
		must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-1", Programs: progs, Running: []RunnerRunningRef{{Job: j1.ID, Attempt: j1.Attempt}}}))(t)
		e.ok(e.RunnerSession(ctx, f.ra, j1.ID, RunnerSessionInput{Attempt: j1.Attempt, Session: "sess-cheap"}))

		// Runner restarts without reporting j1: job is requeued with reason='resume' and keeps repair state.
		f.now = f.now.Add(time.Minute)
		pInt := must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-2", Programs: progs, Free: 1}))(t)
		if len(pInt.Jobs) != 1 || pInt.Jobs[0].ID != j1ID {
			t.Fatalf("expected interrupted job %s re-handed, got %+v", j1ID, pInt.Jobs)
		}
		j1Retry := pInt.Jobs[0]
		if j1Retry.Model != "gpt-5-mini" || j1Retry.Effort != "low" || j1Retry.Session != "sess-cheap" {
			t.Fatalf("expected interrupted repair job to keep cheap choice and session, got model=%q effort=%q session=%q", j1Retry.Model, j1Retry.Effort, j1Retry.Session)
		}
		stored := must(e.Job(ctx, e.owner, j1ID))(t)
		if stored.Reason != "resume" || stored.ChoiceReason != choiceReasonRepair || stored.RepairCause != "ci" || stored.RepairHeadSHA != "head111" {
			t.Fatalf("unexpected stored interrupted job: reason=%q choice=%q cause=%q head=%q", stored.Reason, stored.ChoiceReason, stored.RepairCause, stored.RepairHeadSHA)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, j1ID, RunnerEndInput{Attempt: j1Retry.Attempt, Outcome: "done"}))

		// Next CI job on head1 sees the interrupted cheap job and escalates.
		f.now = f.now.Add(time.Minute)
		j2ID := insertRepairJob(t, e, f, is.ID, "ci", "head111")
		p2 := must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-2", Programs: progs, Free: 1}))(t)
		j2 := p2.Jobs[0]
		if j2.ID != j2ID || j2.Model != "gpt-5" || j2.Effort != "xhigh" || j2.Session != "" {
			t.Fatalf("expected escalated normal choice in fresh session after interrupted cheap job, got %+v", j2)
		}
		if got := must(e.Job(ctx, e.owner, j2ID))(t); got.ChoiceReason != choiceReasonRepairAfterFail {
			t.Fatalf("expected choice_reason=%q, got %q", choiceReasonRepairAfterFail, got.ChoiceReason)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, j2ID, RunnerEndInput{Attempt: j2.Attempt, Outcome: "done"}))

		// Moving a cheap job that already ran keeps choice_reason and repair_cause.
		is2 := e.issue("Moved repair", IssueInput{})
		j3ID := insertRepairJob(t, e, f, is2.ID, "conflict", "mv111")
		p3 := must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-2", Programs: progs, Free: 1}))(t)
		j3 := p3.Jobs[0]
		if j3.ID != j3ID || j3.Model != "gpt-5-mini" {
			t.Fatalf("expected cheap conflict job %s, got %+v", j3ID, j3)
		}
		must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-2", Programs: progs, Running: []RunnerRunningRef{{Job: j3.ID, Attempt: j3.Attempt}}}))(t)
		// Make runner1 appear away so SetAgentSetup executes finishMoveJobToTarget immediately.
		e.sql(`UPDATE runners SET last_seen_at = ? WHERE id = ?`, f.now.Add(-time.Hour).UnixMilli(), f.runner.ID)
		stop := true
		must(e.SetAgentSetup(ctx, e.owner, f.bot.UserID, AgentSetupInput{
			RunnerID:     &f2.runner.ID,
			Program:      "codex",
			Model:        "gpt-5",
			Effort:       "xhigh",
			RepairModel:  "gpt-5-mini",
			RepairEffort: "low",
			StopRunning:  &stop,
			Enabled:      true,
		}))(t)
		moved := must(e.Job(ctx, e.owner, j3ID))(t)
		if moved.ChoiceReason != choiceReasonRepair || moved.RepairCause != "conflict" || moved.RepairHeadSHA != "mv111" {
			t.Fatalf("expected move to preserve repair state, got choice=%q cause=%q head=%q", moved.ChoiceReason, moved.RepairCause, moved.RepairHeadSHA)
		}
	})
}

func TestAgentRepairLimitModelOnlyWithAndWithoutFallback(t *testing.T) {
	for _, withSameFallback := range []bool{false, true} {
		name := "without_fallback"
		if withSameFallback {
			name = "with_same_program_fallback"
		}
		t.Run(name, func(t *testing.T) {
			each(t, func(t *testing.T, e *env) {
				ctx := t.Context()
				f := e.runnerSetup("rp-mlim", worksForOwner)
				otherBot := e.runnerAgent(e.owner, "OtherCodex")
				must(e.SetAgentSetup(ctx, e.owner, otherBot.UserID, AgentSetupInput{
					RunnerID: &f.runner.ID,
					Program:  "codex",
					Model:    "gpt-5",
					Effort:   "high",
					Enabled:  true,
				}))(t)
				in := AgentSetupInput{
					RunnerID:     &f.runner.ID,
					Program:      "codex",
					Model:        "gpt-5",
					Effort:       "xhigh",
					RepairModel:  "gpt-5-mini",
					RepairEffort: "low",
					Enabled:      true,
				}
				if withSameFallback {
					in.FallbackProgram = "codex"
					in.FallbackModel = "gpt-5-backup"
					in.FallbackEffort = "medium"
				}
				must(e.SetAgentSetup(ctx, e.owner, f.bot.UserID, in))(t)
				progs := map[string]RunnerProgram{"codex": {Version: "1.0", SignedIn: true}}

				is := e.issue("Repair model limit", IssueInput{})
				j1ID := insertRepairJob(t, e, f, is.ID, "ci", "lim111")
				p1 := must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-1", Programs: progs, Free: 1}))(t)
				j1 := p1.Jobs[0]
				if j1.ID != j1ID || j1.Model != "gpt-5-mini" {
					t.Fatalf("expected cheap model on first try, got %+v", j1)
				}
				e.ok(e.RunnerSession(ctx, f.ra, j1ID, RunnerSessionInput{Attempt: j1.Attempt, Session: "sess-mini"}))

				until := f.now.Add(30 * time.Minute).UnixMilli()
				e.ok(e.RunnerEnd(ctx, f.ra, j1ID, RunnerEndInput{Attempt: j1.Attempt, Outcome: "limit", Detail: "mini quota", Until: &until}))
				// Repeating /end with limit remains accepted idempotently.
				e.ok(e.RunnerEnd(ctx, f.ra, j1ID, RunnerEndInput{Attempt: j1.Attempt, Outcome: "limit", Detail: "mini quota", Until: &until}))

				// Only gpt-5-mini is limited; the whole codex program is not blocked.
				var modelLimitUntil *int64
				e.ok(e.DB.Q().Get(ctx, &modelLimitUntil, `SELECT limit_until FROM runner_model_limits WHERE runner_id = ? AND program = 'codex' AND model = 'gpt-5-mini'`, f.runner.ID))
				if modelLimitUntil == nil || *modelLimitUntil <= f.now.UnixMilli() {
					t.Fatalf("expected active runner_model_limits row for gpt-5-mini, got %v", modelLimitUntil)
				}
				var progLimitUntil *int64
				err := e.DB.Q().Get(ctx, &progLimitUntil, `SELECT limit_until FROM runner_programs WHERE runner_id = ? AND program = 'codex'`, f.runner.ID)
				if err == nil && progLimitUntil != nil && *progLimitUntil > f.now.UnixMilli() {
					t.Fatalf("expected codex program not to be blocked, got limit_until=%d", *progLimitUntil)
				}

				// The job is requeued immediately (no wait_cause / not_before) and runs on normal gpt-5 with a fresh session.
				queued := must(e.Job(ctx, e.owner, j1ID))(t)
				if queued.WaitCause != "" || queued.NotBefore != nil || queued.ChoiceReason != choiceReasonRepair {
					t.Fatalf("expected immediate requeue preserving repair choice, got wait=%q not_before=%v choice=%q", queued.WaitCause, queued.NotBefore, queued.ChoiceReason)
				}
				p2 := must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-1", Programs: progs, Free: 1}))(t)
				if len(p2.Jobs) != 1 || p2.Jobs[0].ID != j1ID {
					t.Fatalf("expected %s re-handed immediately, got %+v", j1ID, p2.Jobs)
				}
				j1Retry := p2.Jobs[0]
				if j1Retry.Model != "gpt-5" || j1Retry.Effort != "xhigh" || j1Retry.Session != "" {
					t.Fatalf("expected normal model in fresh session after mini limit, got model=%q effort=%q session=%q", j1Retry.Model, j1Retry.Effort, j1Retry.Session)
				}
				if got := must(e.Job(ctx, e.owner, j1ID))(t); got.ChoiceReason != choiceReasonRepairAfterFail {
					t.Fatalf("expected choice_reason=%q, got %q", choiceReasonRepairAfterFail, got.ChoiceReason)
				}
				e.ok(e.RunnerEnd(ctx, f.ra, j1ID, RunnerEndInput{Attempt: j1Retry.Attempt, Outcome: "done"}))

				// Another agent on codex on the same runner is unaffected.
				isOther := e.issue("Other codex job", IssueInput{AssigneeID: &otherBot.UserID})
				pOther := must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-1", Programs: progs, Free: 1}))(t)
				if len(pOther.Jobs) != 1 || pOther.Jobs[0].Issue.ID != isOther.ID || pOther.Jobs[0].Model != "gpt-5" {
					t.Fatalf("expected other agent on codex to run unaffected, got %+v", pOther.Jobs)
				}
				e.ok(e.RunnerEnd(ctx, f.ra, pOther.Jobs[0].ID, RunnerEndInput{Attempt: pOther.Jobs[0].Attempt, Outcome: "done"}))

				// A new repair job skips gpt-5-mini while limited and runs on normal gpt-5.
				is2 := e.issue("New repair while mini limited", IssueInput{})
				j2ID := insertRepairJob(t, e, f, is2.ID, "conflict", "lim222")
				p3 := must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-1", Programs: progs, Free: 1}))(t)
				if len(p3.Jobs) != 1 || p3.Jobs[0].ID != j2ID || p3.Jobs[0].Model != "gpt-5" {
					t.Fatalf("expected new repair job to skip limited repair_model, got %+v", p3.Jobs)
				}
				if got := must(e.Job(ctx, e.owner, j2ID))(t); got.ChoiceReason != "" {
					t.Fatalf("expected empty choice_reason when skipped due to limit, got %q", got.ChoiceReason)
				}
			})
		})
	}
}

func TestAgentRepairSignedOutKeepsChoiceAndSession(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("rp-so", worksForOwner)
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
		is := e.issue("Signed out repair", IssueInput{AssigneeID: &f.bot.UserID})

		p0 := must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-1", Programs: progs, Free: 1}))(t)
		j0 := p0.Jobs[0]
		e.ok(e.RunnerSession(ctx, f.ra, j0.ID, RunnerSessionInput{Attempt: j0.Attempt, Session: "sess-norm"}))
		e.ok(e.RunnerEnd(ctx, f.ra, j0.ID, RunnerEndInput{Attempt: j0.Attempt, Outcome: "done"}))

		f.now = f.now.Add(time.Minute)
		j1ID := insertRepairJob(t, e, f, is.ID, "conflict", "so111")
		p1 := must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-1", Programs: progs, Free: 1}))(t)
		j1 := p1.Jobs[0]
		if j1.ID != j1ID || j1.Model != "gpt-5-mini" || j1.Session != "" {
			t.Fatalf("expected cheap conflict in fresh session, got %+v", j1)
		}
		e.ok(e.RunnerSession(ctx, f.ra, j1ID, RunnerSessionInput{Attempt: j1.Attempt, Session: "sess-cheap"}))
		e.ok(e.RunnerEnd(ctx, f.ra, j1ID, RunnerEndInput{Attempt: j1.Attempt, Outcome: "signed_out", Detail: "sign in"}))

		// Signing back in hands out the same cheap choice and keeps its own session.
		f.now = f.now.Add(time.Minute)
		p2 := must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-1", Programs: progs, Free: 1}))(t)
		if len(p2.Jobs) != 1 || p2.Jobs[0].ID != j1ID {
			t.Fatalf("expected %s re-handed after sign-in, got %+v", j1ID, p2.Jobs)
		}
		j1Retry := p2.Jobs[0]
		if j1Retry.Model != "gpt-5-mini" || j1Retry.Effort != "low" || j1Retry.Session != "sess-cheap" {
			t.Fatalf("expected signed_out retry to keep cheap model and own session, got model=%q effort=%q session=%q", j1Retry.Model, j1Retry.Effort, j1Retry.Session)
		}
		if got := must(e.Job(ctx, e.owner, j1ID))(t); got.ChoiceReason != choiceReasonRepair {
			t.Fatalf("expected choice_reason=%q, got %q", choiceReasonRepair, got.ChoiceReason)
		}
	})
}

func TestAgentRepairSolvedConflictAndCheckTracking(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("rp-check", worksForOwner)
		must(e.SetAgentSetup(ctx, e.owner, f.bot.UserID, AgentSetupInput{
			RunnerID:     &f.runner.ID,
			Program:      "codex",
			Model:        "gpt-5",
			Effort:       "xhigh",
			RepairEffort: "low",
			Enabled:      true,
		}))(t)
		progs := map[string]RunnerProgram{"codex": {Version: "1.0", SignedIn: true}}
		is := e.issue("Solved conflict and checks", IssueInput{})

		cf1 := "1111111111111111111111111111111111111111"
		cf2 := "2222222222222222222222222222222222222222"
		ci1 := "3333333333333333333333333333333333333333"
		ci2 := "4444444444444444444444444444444444444444"
		ci3 := "5555555555555555555555555555555555555555"
		ci4 := "6666666666666666666666666666666666666666"

		// Solved conflict pushes head2; a new conflict on head2 starts cheap again.
		j1ID := insertRepairJob(t, e, f, is.ID, "conflict", cf1)
		p1 := must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-1", Programs: progs, Free: 1}))(t)
		j1 := p1.Jobs[0]
		if j1.ID != j1ID || j1.Effort != "low" {
			t.Fatalf("expected cheap first conflict, got %+v", j1)
		}
		e.sql(`UPDATE agent_jobs SET branch = 'kura/test-1' WHERE id = ?`, j1ID)
		e.ok(e.RunnerEnd(ctx, f.ra, j1ID, RunnerEndInput{Attempt: j1.Attempt, Outcome: "done", HeadSHA: cf2, PushedHeadSHA: cf2}))

		f.now = f.now.Add(time.Minute)
		j2ID := insertRepairJob(t, e, f, is.ID, "conflict", cf2)
		p2 := must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-1", Programs: progs, Free: 1}))(t)
		j2 := p2.Jobs[0]
		if j2.ID != j2ID || j2.Effort != "low" {
			t.Fatalf("expected new conflict after solved one to start cheap, got %+v", j2)
		}
		if got := must(e.Job(ctx, e.owner, j2ID))(t); got.ChoiceReason != choiceReasonRepair {
			t.Fatalf("expected choice_reason=%q, got %q", choiceReasonRepair, got.ChoiceReason)
		}
		// Unsolved conflict (no push) escalates the next conflict try.
		e.ok(e.RunnerEnd(ctx, f.ra, j2ID, RunnerEndInput{Attempt: j2.Attempt, Outcome: "done"}))

		f.now = f.now.Add(time.Minute)
		j3ID := insertRepairJob(t, e, f, is.ID, "conflict", cf2)
		p3 := must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-1", Programs: progs, Free: 1}))(t)
		j3 := p3.Jobs[0]
		if j3.ID != j3ID || j3.Effort != "xhigh" {
			t.Fatalf("expected unsolved conflict to escalate, got %+v", j3)
		}
		if got := must(e.Job(ctx, e.owner, j3ID))(t); got.ChoiceReason != choiceReasonRepairAfterFail {
			t.Fatalf("expected choice_reason=%q, got %q", choiceReasonRepairAfterFail, got.ChoiceReason)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, j3ID, RunnerEndInput{Attempt: j3.Attempt, Outcome: "done"}))

		// CI: lint fixed and pushed; different check (tests) starts cheap.
		f.now = f.now.Add(time.Minute)
		j4ID := insertRepairJob(t, e, f, is.ID, "ci", ci1)
		e.sql(`UPDATE agent_jobs SET prompt_extra = ? WHERE id = ?`, "Check: lint\nLog: fail", j4ID)
		p4 := must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-1", Programs: progs, Free: 1}))(t)
		j4 := p4.Jobs[0]
		if j4.ID != j4ID || j4.Effort != "low" {
			t.Fatalf("expected cheap ci for lint, got %+v", j4)
		}
		e.sql(`UPDATE agent_jobs SET branch = 'kura/test-1' WHERE id = ?`, j4ID)
		e.ok(e.RunnerEnd(ctx, f.ra, j4ID, RunnerEndInput{Attempt: j4.Attempt, Outcome: "done", HeadSHA: ci2, PushedHeadSHA: ci2}))

		f.now = f.now.Add(time.Minute)
		j5ID := insertRepairJob(t, e, f, is.ID, "ci", ci2)
		e.sql(`UPDATE agent_jobs SET prompt_extra = ? WHERE id = ?`, "Check: tests\nLog: fail", j5ID)
		p5 := must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-1", Programs: progs, Free: 1}))(t)
		j5 := p5.Jobs[0]
		if j5.ID != j5ID || j5.Effort != "low" {
			t.Fatalf("expected different check (tests) to start cheap, got %+v", j5)
		}
		e.sql(`UPDATE agent_jobs SET branch = 'kura/test-1' WHERE id = ?`, j5ID)
		e.ok(e.RunnerEnd(ctx, f.ra, j5ID, RunnerEndInput{Attempt: j5.Attempt, Outcome: "done", HeadSHA: ci3, PushedHeadSHA: ci3}))

		// Another job (comment) runs in between and pushes ci4.
		f.now = f.now.Add(time.Minute)
		jMidID := insertRepairJob(t, e, f, is.ID, "comment", ci3)
		pMid := must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-1", Programs: progs, Free: 1}))(t)
		e.sql(`UPDATE agent_jobs SET branch = 'kura/test-1' WHERE id = ?`, jMidID)
		e.ok(e.RunnerEnd(ctx, f.ra, pMid.Jobs[0].ID, RunnerEndInput{Attempt: pMid.Jobs[0].Attempt, Outcome: "done", HeadSHA: ci4, PushedHeadSHA: ci4}))

		// Same check (tests) red again on ci4 escalates despite the intervening comment job.
		f.now = f.now.Add(time.Minute)
		j6ID := insertRepairJob(t, e, f, is.ID, "ci", ci4)
		e.sql(`UPDATE agent_jobs SET branch = 'kura/test-1', prompt_extra = ? WHERE id = ?`, "Check: tests\nLog: still fail", j6ID)
		p6 := must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-1", Programs: progs, Free: 1}))(t)
		j6 := p6.Jobs[0]
		if j6.ID != j6ID || j6.Effort != "xhigh" {
			t.Fatalf("expected same check red after intervening job to escalate, got %+v", j6)
		}
		if got := must(e.Job(ctx, e.owner, j6ID))(t); got.ChoiceReason != choiceReasonRepairAfterFail {
			t.Fatalf("expected choice_reason=%q, got %q", choiceReasonRepairAfterFail, got.ChoiceReason)
		}
	})
}

func TestAgentRepairEmptyNormalEffortAndACPFreshSession(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("rp-eff-empty", worksForOwner)
		must(e.SetAgentSetup(ctx, e.owner, f.bot.UserID, AgentSetupInput{
			RunnerID:     &f.runner.ID,
			Program:      "codex",
			Model:        "gpt-5",
			Effort:       "",
			RepairEffort: "low",
			Enabled:      true,
		}))(t)
		progs := map[string]RunnerProgram{
			"codex":    {Version: "1.0", SignedIn: true},
			"opencode": {Version: "1.0", SignedIn: true},
		}
		is := e.issue("Empty normal effort", IssueInput{AssigneeID: &f.bot.UserID})

		p0 := must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-1", Programs: progs, Free: 1}))(t)
		j0 := p0.Jobs[0]
		e.ok(e.RunnerSession(ctx, f.ra, j0.ID, RunnerSessionInput{Attempt: j0.Attempt, Session: "sess-default"}))
		e.ok(e.RunnerEnd(ctx, f.ra, j0.ID, RunnerEndInput{Attempt: j0.Attempt, Outcome: "done"}))

		// Cheap effort reuses sess-default and sets low.
		f.now = f.now.Add(time.Minute)
		j1ID := insertRepairJob(t, e, f, is.ID, "ci", "eff1")
		p1 := must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-1", Programs: progs, Free: 1}))(t)
		j1 := p1.Jobs[0]
		if j1.ID != j1ID || j1.Effort != "low" || j1.Session != "sess-default" {
			t.Fatalf("expected cheap low effort reusing session, got %+v", j1)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, j1ID, RunnerEndInput{Attempt: j1.Attempt, Outcome: "done"}))

		// Escalated job with empty normal effort opens a fresh session so it does not stay at low.
		f.now = f.now.Add(time.Minute)
		j2ID := insertRepairJob(t, e, f, is.ID, "ci", "eff1")
		p2 := must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-1", Programs: progs, Free: 1}))(t)
		j2 := p2.Jobs[0]
		if j2.ID != j2ID || j2.Effort != "" || j2.Session != "" {
			t.Fatalf("expected fresh session when normal effort is empty after repair effort, got effort=%q session=%q", j2.Effort, j2.Session)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, j2ID, RunnerEndInput{Attempt: j2.Attempt, Outcome: "done"}))

		// Normal comment job right after a cheap low-effort job also opens a fresh session.
		f.now = f.now.Add(time.Minute)
		j3ID := insertRepairJob(t, e, f, is.ID, "conflict", "eff2")
		p3 := must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-1", Programs: progs, Free: 1}))(t)
		e.ok(e.RunnerSession(ctx, f.ra, j3ID, RunnerSessionInput{Attempt: p3.Jobs[0].Attempt, Session: "sess-low"}))
		e.ok(e.RunnerEnd(ctx, f.ra, j3ID, RunnerEndInput{Attempt: p3.Jobs[0].Attempt, Outcome: "done"}))

		f.now = f.now.Add(time.Minute)
		j4ID := insertRepairJob(t, e, f, is.ID, "comment", "")
		p4 := must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-1", Programs: progs, Free: 1}))(t)
		j4 := p4.Jobs[0]
		if j4.ID != j4ID || j4.Effort != "" || j4.Session != "" {
			t.Fatalf("expected normal job with empty effort to open fresh session after repair effort, got effort=%q session=%q", j4.Effort, j4.Session)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, j4ID, RunnerEndInput{Attempt: j4.Attempt, Outcome: "done"}))

		// ACP program (opencode) opens a fresh session whenever effort changes across a repair boundary.
		f.now = f.now.Add(time.Minute)
		must(e.SetAgentSetup(ctx, e.owner, f.bot.UserID, AgentSetupInput{
			RunnerID:     &f.runner.ID,
			Program:      "opencode",
			Model:        "oc-main",
			Effort:       "high",
			RepairEffort: "low",
			Enabled:      true,
		}))(t)
		isOC := e.issue("OpenCode repair effort", IssueInput{AssigneeID: &f.bot.UserID})
		pOC0 := must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-1", Programs: progs, Free: 1}))(t)
		e.ok(e.RunnerSession(ctx, f.ra, pOC0.Jobs[0].ID, RunnerSessionInput{Attempt: pOC0.Jobs[0].Attempt, Session: "sess-oc-high"}))
		e.ok(e.RunnerEnd(ctx, f.ra, pOC0.Jobs[0].ID, RunnerEndInput{Attempt: pOC0.Jobs[0].Attempt, Outcome: "done"}))

		f.now = f.now.Add(time.Minute)
		oc1ID := store.NewID()
		e.ok(e.DB.Q().Insert(ctx, "agent_jobs",
			"id, agent_id, issue_id, project_id, runner_id, program, reason, ignores_blockers, state, attempt, detail, head_sha, created_at",
			oc1ID, f.bot.UserID, isOC.ID, e.p.ID, f.runner.ID, "opencode", "ci", true, jobQueued, 0, "", "oc1", f.now.UnixMilli()))
		pOC1 := must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-1", Programs: progs, Free: 1}))(t)
		if pOC1.Jobs[0].Effort != "low" || pOC1.Jobs[0].Session != "" {
			t.Fatalf("expected opencode cheap effort to open fresh session, got effort=%q session=%q", pOC1.Jobs[0].Effort, pOC1.Jobs[0].Session)
		}
		e.ok(e.RunnerSession(ctx, f.ra, oc1ID, RunnerSessionInput{Attempt: pOC1.Jobs[0].Attempt, Session: "sess-oc-low"}))
		e.ok(e.RunnerEnd(ctx, f.ra, oc1ID, RunnerEndInput{Attempt: pOC1.Jobs[0].Attempt, Outcome: "done"}))

		f.now = f.now.Add(time.Minute)
		oc2ID := store.NewID()
		e.ok(e.DB.Q().Insert(ctx, "agent_jobs",
			"id, agent_id, issue_id, project_id, runner_id, program, reason, ignores_blockers, state, attempt, detail, head_sha, created_at",
			oc2ID, f.bot.UserID, isOC.ID, e.p.ID, f.runner.ID, "opencode", "ci", true, jobQueued, 0, "", "oc1", f.now.UnixMilli()))
		pOC2 := must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-1", Programs: progs, Free: 1}))(t)
		if pOC2.Jobs[0].Effort != "high" || pOC2.Jobs[0].Session != "" {
			t.Fatalf("expected opencode escalated effort to open fresh session, got effort=%q session=%q", pOC2.Jobs[0].Effort, pOC2.Jobs[0].Session)
		}
	})
}

func TestAgentRepairTeamNodeProgramOverrideIgnoresRepair(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("rp-ov", worksForOwner)
		must(e.SetAgentSetup(ctx, e.owner, f.bot.UserID, AgentSetupInput{
			RunnerID:     &f.runner.ID,
			Program:      "codex",
			Model:        "gpt-5",
			Effort:       "xhigh",
			RepairModel:  "gpt-5-mini",
			RepairEffort: "low",
			Enabled:      true,
		}))(t)
		claudeProg := "claude code"
		claudeModel := "claude-sonnet-4-6"
		claudeEffort := "medium"
		must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{
			Role:    "Coder",
			AgentID: f.bot.UserID,
			Program: &claudeProg,
			Model:   &claudeModel,
			Effort:  &claudeEffort,
		}))(t)
		progs := map[string]RunnerProgram{
			"codex":       {Version: "1.0", SignedIn: true},
			"claude code": {Version: "2.0", SignedIn: true},
		}
		is := e.issue("Team node override", IssueInput{})
		j1ID := insertRepairJob(t, e, f, is.ID, "ci", "ov111")
		p1 := must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-1", Programs: progs, Free: 1}))(t)
		j1 := p1.Jobs[0]
		if j1.ID != j1ID || j1.Program != "claude code" || j1.Model != "claude-sonnet-4-6" || j1.Effort != "medium" {
			t.Fatalf("expected team node override without codex repair fields, got %+v", j1)
		}
		if got := must(e.Job(ctx, e.owner, j1ID))(t); got.ChoiceReason != "" {
			t.Fatalf("expected empty choice_reason when node overrides program, got %q", got.ChoiceReason)
		}
	})
}

func TestAgentRepairWaitingThenReviewChanges(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("rp-revchg", worksForOwner)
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
		reviewStatus := e.p.status("In Review")
		is := e.issue("Repair waiting then review changes", IssueInput{AssigneeID: &f.bot.UserID})

		// Initial normal job saves sess-norm.
		p0 := must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-1", Programs: progs, Free: 1}))(t)
		j0 := p0.Jobs[0]
		e.ok(e.RunnerSession(ctx, f.ra, j0.ID, RunnerSessionInput{Attempt: j0.Attempt, Session: "sess-norm"}))
		e.ok(e.RunnerEnd(ctx, f.ra, j0.ID, RunnerEndInput{Attempt: j0.Attempt, Outcome: "done"}))

		h1 := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		h2 := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

		// Cheap CI job starts on h1 and saves sess-cheap.
		f.now = f.now.Add(time.Minute)
		j1ID := insertRepairJob(t, e, f, is.ID, "ci", h1)
		e.sql(`UPDATE agent_jobs SET prompt_extra = ?, outside_issue = TRUE WHERE id = ?`, "Check: tests\nLog: fail", j1ID)
		p1 := must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-1", Programs: progs, Free: 1}))(t)
		j1 := p1.Jobs[0]
		if j1.ID != j1ID || j1.Model != "gpt-5-mini" || j1.Effort != "low" || j1.Session != "" {
			t.Fatalf("expected cheap ci job in fresh session, got %+v", j1)
		}
		must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-1", Programs: progs, Running: []RunnerRunningRef{{Job: j1.ID, Attempt: j1.Attempt}}}))(t)
		e.ok(e.RunnerSession(ctx, f.ra, j1.ID, RunnerSessionInput{Attempt: j1.Attempt, Session: "sess-cheap"}))

		// Interrupt twice so j1 lands in waiting with wait_cause=''.
		f.now = f.now.Add(time.Minute)
		pInt1 := must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-2", Programs: progs, Free: 1}))(t)
		if len(pInt1.Jobs) != 1 || pInt1.Jobs[0].ID != j1ID || pInt1.Jobs[0].Model != "gpt-5-mini" || pInt1.Jobs[0].Session != "sess-cheap" {
			t.Fatalf("expected first interrupt to keep cheap choice and session, got %+v", pInt1.Jobs)
		}
		must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-2", Programs: progs, Running: []RunnerRunningRef{{Job: j1.ID, Attempt: pInt1.Jobs[0].Attempt}}}))(t)
		f.now = f.now.Add(time.Minute)
		pInt2 := must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-3", Programs: progs, Free: 1}))(t)
		if len(pInt2.Jobs) != 0 {
			t.Fatalf("expected no job handed out on second interrupt, got %+v", pInt2.Jobs)
		}
		waiting := must(e.Job(ctx, e.owner, j1ID))(t)
		if waiting.State != jobWaiting || waiting.WaitCause != "" || waiting.ChoiceReason != choiceReasonRepair || waiting.RepairCause != "ci" {
			t.Fatalf("expected waiting cheap ci job, got state=%q wait=%q choice=%q cause=%q", waiting.State, waiting.WaitCause, waiting.ChoiceReason, waiting.RepairCause)
		}

		// Queue an undelivered comment input before review asks for changes.
		inputID := store.NewID()
		e.ok(e.DB.Q().Insert(ctx, "agent_job_inputs", "id, job_id, kind, body, created_at", inputID, j1ID, "comment", "extra note", f.now.UnixMilli()))

		// Review requests changes: j1 is canceled preserving repair history; fresh review_changes job starts.
		f.now = f.now.Add(time.Minute)
		must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{StatusID: &reviewStatus}))(t)
		must(e.ReviewIssue(ctx, e.owner, is.ID, ReviewInput{
			Verdict:  "changes",
			Findings: []ReviewFinding{{Where: "a.go:1", Problem: "fix it"}},
		}))(t)

		oldJob := must(e.Job(ctx, e.owner, j1ID))(t)
		if oldJob.State != jobCanceled || oldJob.ChoiceReason != choiceReasonRepair || oldJob.RepairCause != "ci" || oldJob.RepairHeadSHA != h1 {
			t.Fatalf("expected old repair job canceled with history kept, got state=%q choice=%q cause=%q head=%q", oldJob.State, oldJob.ChoiceReason, oldJob.RepairCause, oldJob.RepairHeadSHA)
		}

		pRev := must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-3", Programs: progs, Free: 1}))(t)
		if len(pRev.Jobs) != 1 {
			t.Fatalf("expected review_changes job, got %+v", pRev.Jobs)
		}
		jRev := pRev.Jobs[0]
		if jRev.ID == j1ID || jRev.Reason != jobReasonReviewChanges || jRev.Model != "gpt-5" || jRev.Effort != "xhigh" || jRev.Session != "" {
			t.Fatalf("expected fresh normal review_changes job without cheap session, got id=%s reason=%q model=%q effort=%q session=%q", jRev.ID, jRev.Reason, jRev.Model, jRev.Effort, jRev.Session)
		}
		storedRev := must(e.Job(ctx, e.owner, jRev.ID))(t)
		if storedRev.ChoiceReason != "" || storedRev.RepairCause != "" || !storedRev.OutsideIssue {
			t.Fatalf("expected clean repair fields and preserved outside_issue on review_changes job, got choice=%q cause=%q outside=%v", storedRev.ChoiceReason, storedRev.RepairCause, storedRev.OutsideIssue)
		}
		var movedJobID string
		e.ok(e.DB.Q().Get(ctx, &movedJobID, `SELECT job_id FROM agent_job_inputs WHERE id = ?`, inputID))
		if movedJobID != jRev.ID {
			t.Fatalf("expected undelivered input moved to %s, got %s", jRev.ID, movedJobID)
		}
		e.ok(e.RunnerInputs(ctx, f.ra, jRev.ID, RunnerInputsAck{Attempt: &jRev.Attempt, Delivered: []string{inputID}}))
		e.sql(`UPDATE agent_jobs SET branch = 'kura/test-revchg' WHERE id = ?`, jRev.ID)
		e.ok(e.RunnerEnd(ctx, f.ra, jRev.ID, RunnerEndInput{Attempt: jRev.Attempt, Outcome: "done", HeadSHA: h2, PushedHeadSHA: h2}))

		// Same CI check failing again after review_changes still escalates.
		f.now = f.now.Add(time.Minute)
		j2ID := insertRepairJob(t, e, f, is.ID, "ci", h2)
		e.sql(`UPDATE agent_jobs SET prompt_extra = ? WHERE id = ?`, "Check: tests\nLog: still fail", j2ID)
		p2 := must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-3", Programs: progs, Free: 1}))(t)
		if len(p2.Jobs) != 1 || p2.Jobs[0].ID != j2ID {
			t.Fatalf("expected escalated ci job %s, got %+v", j2ID, p2.Jobs)
		}
		j2 := p2.Jobs[0]
		if j2.Model != "gpt-5" || j2.Effort != "xhigh" {
			t.Fatalf("expected escalated normal choice for repeated ci check, got model=%q effort=%q", j2.Model, j2.Effort)
		}
		if got := must(e.Job(ctx, e.owner, j2ID))(t); got.ChoiceReason != choiceReasonRepairAfterFail {
			t.Fatalf("expected choice_reason=%q, got %q", choiceReasonRepairAfterFail, got.ChoiceReason)
		}
	})
}

func TestAgentRepairDetachedFromMergedPull(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		e.HTTP = fake.Client()
		f := e.runnerSetup("rp-detach", worksForOwner)
		// e.runnerSetup resets e.clock; restore fake.Now so githubtest JWT checks agree.
		e.clock = fake.Now
		must(e.SetAgentSetup(ctx, e.owner, f.bot.UserID, AgentSetupInput{
			RunnerID:     &f.runner.ID,
			Program:      "codex",
			Model:        "gpt-5",
			Effort:       "xhigh",
			RepairModel:  "gpt-5-mini",
			RepairEffort: "low",
			Enabled:      true,
		}))(t)
		repo := fake.NewRepo("nova-works/rocket", true)
		app := fake.NewApp("nova-works")
		instID := app.Install(repo)
		_, repoID, _ := e.connected(app, instID, repo)
		progs := map[string]RunnerProgram{"codex": {Version: "1.0", SignedIn: true}}

		is := e.issue("Detached repair job", IssueInput{AssigneeID: &f.bot.UserID})
		p0 := must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-1", Programs: progs, Free: 1}))(t)
		j0 := p0.Jobs[0]
		repo.Branch(j0.Repo.Branch, "main")
		h1 := repo.Commit(j0.Repo.Branch, "bot", "Initial work")
		pr := must(e.RunnerPullRequest(ctx, f.ra, j0.ID, RunnerPullRequestInput{
			Attempt: j0.Attempt, Branch: j0.Repo.Branch, Head: h1, Title: is.Key + " Initial work", Body: "",
		}))(t)
		e.ok(e.RunnerSession(ctx, f.ra, j0.ID, RunnerSessionInput{Attempt: j0.Attempt, Session: "sess-norm"}))
		e.ok(e.RunnerEnd(ctx, f.ra, j0.ID, RunnerEndInput{Attempt: j0.Attempt, Outcome: "done"}))
		repo.Merge(pr.Number, "squash")
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))

		// Insert an unstarted ci job tied to the merged PR with an unread comment input.
		fake.Pass(time.Minute)
		j1ID := store.NewID()
		e.ok(e.DB.Q().Insert(ctx, "agent_jobs",
			"id, agent_id, issue_id, project_id, runner_id, program, reason, ignores_blockers, state, attempt, detail, repo_id, branch, pr_number, head_sha, created_at",
			j1ID, f.bot.UserID, is.ID, e.p.ID, f.runner.ID, "codex", "ci", true, jobQueued, 0, "", repoID, j0.Repo.Branch, pr.Number, h1, fake.Now().UnixMilli()))
		e.ok(e.DB.Q().Insert(ctx, "agent_job_inputs", "id, job_id, kind, body, created_at",
			store.NewID(), j1ID, "comment", "follow up after merge", fake.Now().UnixMilli()))

		p1 := must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-1", Programs: progs, Free: 1}))(t)
		if len(p1.Jobs) != 1 || p1.Jobs[0].ID != j1ID {
			t.Fatalf("expected detached job %s, got %+v", j1ID, p1.Jobs)
		}
		j1 := p1.Jobs[0]
		if j1.Reason != "comment" || j1.Model != "gpt-5" || j1.Effort != "xhigh" || j1.Session != "sess-norm" {
			t.Fatalf("expected detached job to run normal choice as comment, got reason=%q model=%q effort=%q session=%q", j1.Reason, j1.Model, j1.Effort, j1.Session)
		}
		stored := must(e.Job(ctx, e.owner, j1ID))(t)
		if stored.ChoiceReason != "" || stored.RepairCause != "" || stored.RepairHeadSHA != "" {
			t.Fatalf("expected cleared repair fields on detached job, got choice=%q cause=%q head=%q", stored.ChoiceReason, stored.RepairCause, stored.RepairHeadSHA)
		}
	})
}
