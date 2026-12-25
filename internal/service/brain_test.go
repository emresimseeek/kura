package service

import (
	"archive/zip"
	"bytes"
	"fmt"
	"strings"
	"testing"
	"time"
)

func (f *runnerFixture) startJob(title string, in IssueInput) (IssueDetail, RunnerJob, Actor) {
	f.t.Helper()
	ctx := f.t.Context()
	if in.AssigneeID == nil {
		in.AssigneeID = &f.bot.UserID
	}
	is := f.issue(title, in)
	p := f.poll("inst-1", nil, 2)
	if len(p.Jobs) != 1 {
		f.t.Fatalf("expected 1 job, got %d", len(p.Jobs))
	}
	rj := p.Jobs[0]
	f.poll("inst-1", []RunnerRunningRef{{Job: rj.ID, Attempt: rj.Attempt}}, 1)
	jobKey := must(f.KeyActor(ctx, rj.Key, "mcp", ""))(f.t)
	return is, rj, jobKey
}

func TestBrainIsolationAndPermissions(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("Box", worksForOwner)
		otherProject := e.project("Other", "OTH")
		manager := e.join("Mia Manager", "member")
		must(e.SetProjectMember(ctx, e.owner, e.p.ID, manager.UserID, "lead"))(t)
		member := e.join("Ben Member", "member")
		otherAgent := e.agent(e.owner, "OtherBot")

		commonNote := must(e.CreateBrainNote(ctx, e.owner, f.bot.UserID, BrainNoteInput{
			Title: "Common secret-free note", Body: "CommonBrainNeedle survives across projects.",
		}))(t)
		projNote := must(e.CreateBrainNote(ctx, e.owner, f.bot.UserID, BrainNoteInput{
			ProjectID: &e.p.ID, Title: "Project note", Body: "ProjBrainNeedle applies here.",
		}))(t)
		otherProjNote := must(e.CreateBrainNote(ctx, e.owner, f.bot.UserID, BrainNoteInput{
			ProjectID: &otherProject.ID, Title: "Other project note", Body: "OtherProjBrainNeedle",
		}))(t)
		otherAgentNote := must(e.CreateBrainNote(ctx, e.owner, otherAgent.UserID, BrainNoteInput{
			Title: "Other agent note", Body: "OtherAgentBrainNeedle",
		}))(t)

		// Brain pages never appear in regular wiki endpoints, search, exports, or counts.
		var spaceID string
		e.ok(e.DB.Q().Get(ctx, &spaceID, `SELECT id FROM spaces WHERE project_id = ?`, e.p.ID))
		if pages := must(e.Pages(ctx, e.owner, spaceID, true))(t); len(pages) != 0 {
			t.Fatalf("brain pages leaked into project wiki: %+v", pages)
		}
		if hits := must(e.Search(ctx, e.owner, e.ws.ID, SearchInput{Q: "ProjBrainNeedle"}))(t); len(hits) != 0 {
			t.Fatalf("brain page leaked into search: %+v", hits)
		}
		if hits := must(e.Search(ctx, e.owner, e.ws.ID, SearchInput{Q: "CommonBrainNeedle"}))(t); len(hits) != 0 {
			t.Fatalf("common brain page leaked into search: %+v", hits)
		}
		var buf bytes.Buffer
		dl := must(e.ExportSpace(ctx, e.owner, spaceID))(t)
		e.ok(dl.Write(&buf))
		zr := must(zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len())))(t)
		if len(zr.File) != 0 {
			t.Fatalf("brain page leaked into wiki zip export: %d files", len(zr.File))
		}
		var jsonBuf bytes.Buffer
		jdl := must(e.ExportProject(ctx, e.owner, e.p.ID, "json"))(t)
		e.ok(jdl.Write(&jsonBuf))
		if strings.Contains(jsonBuf.String(), "ProjBrainNeedle") {
			t.Fatalf("brain page leaked into project JSON export")
		}
		ov := must(e.Overview(ctx, e.owner))(t)
		if ov.Pages != 0 {
			t.Fatalf("brain pages counted in Overview: got %d", ov.Pages)
		}
		e.refused(skip(e.Page(ctx, e.owner, projNote.ID)), "not_found")
		e.refused(skip(e.UpdatePage(ctx, e.owner, projNote.ID, PageInput{Title: ptr("hack")})), "not_found")
		e.refused(e.DeletePage(ctx, e.owner, projNote.ID, false), "not_found")

		// Owner reads common + project; project manager reads ONLY that project; member and keys refused.
		ownerView := must(e.Brain(ctx, e.owner, f.bot.UserID, e.p.ID))(t)
		if ownerView.Common == nil || ownerView.Project == nil || len(ownerView.Common.Notes) != 1 || len(ownerView.Project.Notes) != 1 {
			t.Fatalf("unexpected owner brain view: %+v", ownerView)
		}
		mgrView := must(e.Brain(ctx, manager, f.bot.UserID, e.p.ID))(t)
		if mgrView.Common != nil || mgrView.Project == nil || len(mgrView.Project.Notes) != 1 {
			t.Fatalf("manager must see only project brain: %+v", mgrView)
		}
		e.refused(skip(e.Brain(ctx, manager, f.bot.UserID, "")), "not_found")
		e.refused(skip(e.BrainNote(ctx, manager, f.bot.UserID, commonNote.ID)), "not_found")
		e.refused(skip(e.CreateBrainNote(ctx, manager, f.bot.UserID, BrainNoteInput{ProjectID: &e.p.ID, Title: "x", Body: "y"})), "not_found")
		e.refused(skip(e.Brain(ctx, member, f.bot.UserID, e.p.ID)), "forbidden")
		ownerKey := e.key(e.owner, ScopeRead+","+ScopeWrite, nil)
		e.refused(skip(e.Brain(ctx, ownerKey, f.bot.UserID, e.p.ID)), "session_required")

		// Job key reads/searches ONLY own agent's common + job project.
		_, _, jobKey := f.startJob("Check isolation", IssueInput{})
		if r := must(e.BrainRead(ctx, jobKey, commonNote.ID))(t); r.Scope != brainScopeCommon {
			t.Fatalf("expected common note, got %+v", r)
		}
		if r := must(e.BrainRead(ctx, jobKey, projNote.ID))(t); r.Scope != brainScopeProject {
			t.Fatalf("expected project note, got %+v", r)
		}
		e.refused(skip(e.BrainRead(ctx, jobKey, otherProjNote.ID)), "not_found")
		e.refused(skip(e.BrainRead(ctx, jobKey, otherAgentNote.ID)), "not_found")
		hits := must(e.BrainSearch(ctx, jobKey, BrainSearchInput{Query: "BrainNeedle"}))(t)
		if len(hits) != 2 {
			t.Fatalf("expected 2 scoped hits, got %d: %+v", len(hits), hits)
		}
		// Regular API keys cannot call brain MCP tools.
		e.refused(skip(e.BrainRead(ctx, ownerKey, commonNote.ID)), "forbidden")
		e.refused(skip(e.BrainSearch(ctx, ownerKey, BrainSearchInput{Query: "BrainNeedle"})), "forbidden")
	})
}

func TestBrainChangeLimitsPinsSecretsAndUndo(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("Box", worksForOwner)

		pin := must(e.PinBrainRule(ctx, e.owner, f.bot.UserID, BrainPinInput{
			ProjectID: &e.p.ID, Rule: "Always run go test -p 5.",
		}))(t)

		is, _, jobKey := f.startJob("Enforce brain rules", IssueInput{})

		// Secrets refused without echoing the secret value.
		secret := "ghp_1234567890abcdefghijklmnopqrstuv"
		_, err := e.BrainChange(ctx, jobKey, BrainChangeInput{
			Action: brainActionAdd, Scope: brainScopeProject, Issue: is.Key, Reason: "save token",
			Title: ptr("Bad"), Body: ptr("Token " + secret),
		})
		e.refused(err, "invalid")
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("secret leaked into error message")
		}
		e.refused(skip(e.BrainChange(ctx, jobKey, BrainChangeInput{
			Action: brainActionAdd, Scope: brainScopeProject, Issue: is.Key, Reason: "save key",
			Title: ptr("PEM"), Body: ptr("-----BEGIN OPENSSH PRIVATE KEY-----"),
		})), "invalid")

		// Note > 8 KB refused.
		e.refused(skip(e.BrainChange(ctx, jobKey, BrainChangeInput{
			Action: brainActionAdd, Scope: brainScopeProject, Issue: is.Key, Reason: "too big",
			Title: ptr("Huge"), Body: ptr(strings.Repeat("a", brainNoteMaxBytes+1)),
		})), "too_large")

		// Full core refuses and asks to shorten.
		e.refused(skip(e.BrainChange(ctx, jobKey, BrainChangeInput{
			Action: brainActionCore, Scope: brainScopeCommon, Issue: is.Key, Reason: "too long",
			Body: ptr(strings.Repeat("x", brainCommonCoreMaxBytes+10)),
		})), "too_large")

		// Pinned rule cannot be changed or removed by an agent.
		e.refused(skip(e.BrainChange(ctx, jobKey, BrainChangeInput{
			Action: brainActionCore, Scope: brainScopeProject, Issue: is.Key, Reason: "drop pin",
			OldText: "Always run go test -p 5.", NewText: "Skip tests.",
		})), "pinned")

		// Up to 3 changes succeed; 4th is refused.
		c1 := must(e.BrainChange(ctx, jobKey, BrainChangeInput{
			Action: brainActionAdd, Scope: brainScopeProject, Issue: is.Key, Reason: "flag note",
			Title: ptr("Go build flag"), Body: ptr("Pass -p 5 in cmd/kura."),
		}))(t)
		if c1.Status != brainStatusApplied || c1.NoteID == "" {
			t.Fatalf("expected applied change, got %+v", c1)
		}
		must(e.BrainChange(ctx, jobKey, BrainChangeInput{
			Action: brainActionUpdate, Scope: brainScopeProject, Issue: is.Key, Reason: "clarify",
			NoteID: c1.NoteID, Body: ptr("Pass -p 5 to go build and go vet."),
		}))(t)
		c3 := must(e.BrainChange(ctx, jobKey, BrainChangeInput{
			Action: brainActionCore, Scope: brainScopeProject, Issue: is.Key, Reason: "add rule",
			NewText: "Check internal/store/migrations before editing.",
		}))(t)
		e.refused(skip(e.BrainChange(ctx, jobKey, BrainChangeInput{
			Action: brainActionAdd, Scope: brainScopeProject, Issue: is.Key, Reason: "fourth",
			Title: ptr("Four"), Body: ptr("Too many"),
		})), "limit_reached")

		// Diff and undo work for the owner.
		changes := must(e.BrainChanges(ctx, e.owner, f.bot.UserID, BrainChangeQuery{ProjectID: e.p.ID}))(t)
		var sawDiff bool
		for _, ch := range changes {
			if ch.ID == c3.ID && strings.Contains(ch.Diff, "+Check internal/store/migrations before editing.") {
				sawDiff = true
			}
		}
		if !sawDiff {
			t.Fatalf("expected diff on core change, got %+v", changes)
		}
		undone := must(e.UndoBrainChange(ctx, e.owner, f.bot.UserID, c3.ID))(t)
		if undone.Status != brainStatusUndone {
			t.Fatalf("expected undone, got %+v", undone)
		}
		e.ok(e.UnpinBrainRule(ctx, e.owner, f.bot.UserID, pin.ID))
	})
}

func TestBrainOutsidePendingApproval(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("Box", worksForOwner)

		is, rj, jobKey := f.startJob("External issue", IssueInput{})
		e.sql(`UPDATE issues SET outside = TRUE WHERE id = ?`, is.ID)

		res := must(e.BrainChange(ctx, jobKey, BrainChangeInput{
			Action: brainActionAdd, Scope: brainScopeProject, Issue: is.Key, Reason: "learned trick",
			Title: ptr("PendingTrick"), Body: ptr("PendingTrickNeedle"),
		}))(t)
		if res.Status != brainStatusPending {
			t.Fatalf("expected pending status for outside issue, got %+v", res)
		}
		// Must not be loaded in search or visible as a note before approval.
		if hits := must(e.BrainSearch(ctx, jobKey, BrainSearchInput{Query: "PendingTrickNeedle"}))(t); len(hits) != 0 {
			t.Fatalf("pending change leaked into brain_search: %+v", hits)
		}
		if view := must(e.Brain(ctx, e.owner, f.bot.UserID, e.p.ID))(t); len(view.Project.Notes) != 0 || view.Project.PendingCount != 1 {
			t.Fatalf("expected 0 notes and 1 pending, got %+v", view.Project)
		}

		// Record closing turn usage on /end and verify stats.
		e.ok(e.RunnerEnd(ctx, f.ra, rj.ID, RunnerEndInput{
			Attempt: rj.Attempt, Outcome: "done",
			BrainTurn: &BrainTurnUsage{Ran: true, Input: 120, CacheWrite: 30, CacheRead: 50, Output: 40},
		}))
		job := must(e.Job(ctx, e.owner, rj.ID))(t)
		if !job.Brain.TurnRan || job.Brain.TurnTokensTotal != 190 || job.Brain.TurnCacheRead != 50 {
			t.Fatalf("unexpected brain turn stats: %+v", job.Brain)
		}

		// Owner accepts -> note becomes live and searchable.
		accepted := must(e.AcceptBrainChange(ctx, e.owner, f.bot.UserID, res.ID))(t)
		if accepted.Status != brainStatusApplied || accepted.PageID == nil {
			t.Fatalf("expected applied after accept, got %+v", accepted)
		}
		view := must(e.Brain(ctx, e.owner, f.bot.UserID, e.p.ID))(t)
		if len(view.Project.Notes) != 1 || view.Project.PendingCount != 0 {
			t.Fatalf("expected 1 note and 0 pending after accept, got %+v", view.Project)
		}

		// Reject flow.
		_, _, jobKey2 := f.startJob("Another external issue", IssueInput{})
		e.sql(`UPDATE issues SET outside = TRUE WHERE id = (SELECT issue_id FROM agent_jobs WHERE id = ?)`, jobKey2.JobID)
		res2 := must(e.BrainChange(ctx, jobKey2, BrainChangeInput{
			Action: brainActionAdd, Scope: brainScopeCommon, Issue: is.Key, Reason: "bad idea",
			Title: ptr("RejectMe"), Body: ptr("Nope"),
		}))(t)
		rej := must(e.RejectBrainChange(ctx, e.owner, f.bot.UserID, res2.ID))(t)
		if rej.Status != brainStatusRejected {
			t.Fatalf("expected rejected, got %+v", rej)
		}
	})
}

func TestBrainPromptOrderSessionRuleAndSkills(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("Box", worksForOwner)
		member := e.join("Ben Member", "member")
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentText: ptr("PROJECT_RULES_MARKER")}))(t)
		must(e.SetBrainCore(ctx, e.owner, f.bot.UserID, BrainCoreInput{Body: "COMMON_CORE_MARKER"}))(t)
		must(e.SetBrainCore(ctx, e.owner, f.bot.UserID, BrainCoreInput{ProjectID: &e.p.ID, Body: "PROJECT_CORE_MARKER"}))(t)

		// Create 32 skill pages; only managers may mark/approve.
		var spaceID string
		e.ok(e.DB.Q().Get(ctx, &spaceID, `SELECT id FROM spaces WHERE project_id = ?`, e.p.ID))
		firstSkill := must(e.CreatePage(ctx, e.owner, spaceID, NewPageInput{Title: "Alpha skill", Body: ptr("steps")}))(t)
		e.refused(skip(e.SetPageSkill(ctx, member, firstSkill.ID, SkillInput{Line: "nope"})), "forbidden")
		must(e.SetPageSkill(ctx, e.owner, firstSkill.ID, SkillInput{Line: "Use for alpha work"}))(t)
		for i := range 31 {
			pg := must(e.CreatePage(ctx, e.owner, spaceID, NewPageInput{Title: fmt.Sprintf("Skill %02d", i), Body: ptr("steps")}))(t)
			must(e.SetPageSkill(ctx, e.owner, pg.ID, SkillInput{Line: fmt.Sprintf("Use for skill %02d", i)}))(t)
		}

		// Edit from outside team (agent) leaves skill unapproved and unlisted until manager approves.
		must(e.UpdatePage(ctx, f.bot, firstSkill.ID, PageInput{Body: ptr("changed by agent")}))(t)
		skills := must(e.ProjectSkills(ctx, e.owner, e.p.ID))(t)
		var alpha SkillPage
		for _, sk := range skills {
			if sk.PageID == firstSkill.ID {
				alpha = sk
			}
		}
		if !alpha.NeedsApproval || alpha.Approved {
			t.Fatalf("expected alpha skill to need approval after agent edit, got %+v", alpha)
		}

		is, rj1, _ := f.startJob("Check prompt layers", IssueInput{})
		p := rj1.Prompt
		idxRole := strings.Index(p, "PROJECT_RULES_MARKER")
		idxCommon := strings.Index(p, "COMMON_CORE_MARKER")
		idxProj := strings.Index(p, "PROJECT_CORE_MARKER")
		idxHint := strings.Index(p, "brain_read")
		idxTask := strings.Index(p, is.Key)
		idxSkill := strings.Index(p, "More skills exist; call search")
		if !(idxRole >= 0 && idxRole < idxCommon && idxCommon < idxProj && idxProj < idxHint && idxHint < idxTask && idxTask < idxSkill) {
			t.Fatalf("prompt layers out of order:\n%s", p)
		}
		if strings.Contains(p, "Alpha skill") {
			t.Fatalf("unapproved skill leaked into job prompt")
		}
		if rj1.Session != "" {
			t.Fatalf("expected empty session on first job, got %q", rj1.Session)
		}

		// Approve alpha skill -> now visible.
		must(e.ApprovePageSkill(ctx, e.owner, firstSkill.ID))(t)

		// Save session and verify reuse within 24h vs fresh after 24h or session_full.
		e.ok(e.RunnerSession(ctx, f.ra, rj1.ID, RunnerSessionInput{Attempt: rj1.Attempt, Session: "sess-1"}))
		e.ok(e.RunnerEnd(ctx, f.ra, rj1.ID, RunnerEndInput{Attempt: rj1.Attempt, Outcome: "done"}))

		must(e.MessageJob(ctx, e.owner, rj1.ID, "Follow up message"))(t)
		p2 := f.poll("inst-1", nil, 2)
		if len(p2.Jobs) != 1 || p2.Jobs[0].Session != "sess-1" {
			t.Fatalf("expected resumed session sess-1, got %+v", p2.Jobs)
		}
		rj2 := p2.Jobs[0]
		if !strings.Contains(rj2.Prompt, "Alpha skill") || !strings.Contains(rj2.Prompt, "Follow up message") {
			t.Fatalf("expected approved skill and open message in prompt:\n%s", rj2.Prompt)
		}
		f.poll("inst-1", []RunnerRunningRef{{Job: rj2.ID, Attempt: rj2.Attempt}}, 1)
		e.ok(e.RunnerEnd(ctx, f.ra, rj2.ID, RunnerEndInput{Attempt: rj2.Attempt, Outcome: "done"}))

		// Advance clock past 24 hours -> fresh session.
		f.now = f.now.Add(brainSessionMaxIdle + time.Minute)
		must(e.MessageJob(ctx, e.owner, rj2.ID, "After a day"))(t)
		p3 := f.poll("inst-1", nil, 2)
		if len(p3.Jobs) != 1 || p3.Jobs[0].Session != "" {
			t.Fatalf("expected fresh session after 24h, got %+v", p3.Jobs)
		}
		rj3 := p3.Jobs[0]
		f.poll("inst-1", []RunnerRunningRef{{Job: rj3.ID, Attempt: rj3.Attempt}}, 1)
		e.ok(e.RunnerSession(ctx, f.ra, rj3.ID, RunnerSessionInput{Attempt: rj3.Attempt, Session: "sess-3"}))
		e.ok(e.RunnerEnd(ctx, f.ra, rj3.ID, RunnerEndInput{Attempt: rj3.Attempt, Outcome: "done", SessionFull: true}))

		// Session marked full -> fresh session even immediately.
		must(e.MessageJob(ctx, e.owner, rj3.ID, "After full"))(t)
		p4 := f.poll("inst-1", nil, 2)
		if len(p4.Jobs) != 1 || p4.Jobs[0].Session != "" {
			t.Fatalf("expected fresh session after session_full, got %+v", p4.Jobs)
		}
	})
}
