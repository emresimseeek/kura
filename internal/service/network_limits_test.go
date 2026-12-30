package service

import (
	"slices"
	"strings"
	"testing"

	"github.com/emresimseeek/kura/internal/store"
)

func TestDocsInternetLevelAndBuildNetworkSettings(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("Box", worksForOwner)
		member := e.join("Ben Member", "member")
		_, tok, err := e.CreateAPIKey(ctx, e.owner, APIKeyInput{Name: "Key", Scopes: []string{ScopeRead, ScopeWrite}})
		e.ok(err)
		keyActor := must(e.KeyActor(ctx, tok, "api", ""))(t)

		// New projects default to agents_internet=docs and build_net_list=true.
		np := must(e.CreateProject(ctx, e.owner, e.p.WorkspaceID, ProjectInput{Name: ptr("Net"), Key: ptr("NET")}))(t)
		if np.AgentsInternet != internetDocs {
			t.Fatalf("expected default agents_internet=%q, got %q", internetDocs, np.AgentsInternet)
		}
		if !np.BuildNetList || len(np.BuildNetHosts) != 0 {
			t.Fatalf("expected build_net_list=true and empty hosts, got list=%v hosts=%v", np.BuildNetList, np.BuildNetHosts)
		}

		// Only signed-in managers may change build_net_list or build_net_hosts.
		hosts := []string{"PACKAGES.Example.COM", "mirror.example.org:443"}
		e.refused(skip(e.UpdateProject(ctx, member, np.ID, ProjectInput{BuildNetList: ptr(false)})), "forbidden")
		e.refused(skip(e.UpdateProject(ctx, keyActor, np.ID, ProjectInput{BuildNetList: ptr(false)})), "session_required")
		e.refused(skip(e.UpdateProject(ctx, keyActor, np.ID, ProjectInput{BuildNetHosts: &hosts})), "session_required")
		e.refused(skip(e.UpdateProject(ctx, member, np.ID, ProjectInput{BuildNetHosts: &hosts})), "forbidden")

		badScheme := []string{"https://example.com"}
		badPort := []string{"example.com:8080"}
		badIP := []string{"127.0.0.1"}
		e.refused(skip(e.UpdateProject(ctx, e.owner, np.ID, ProjectInput{BuildNetHosts: &badScheme})), "invalid")
		e.refused(skip(e.UpdateProject(ctx, e.owner, np.ID, ProjectInput{BuildNetHosts: &badPort})), "invalid")
		e.refused(skip(e.UpdateProject(ctx, e.owner, np.ID, ProjectInput{BuildNetHosts: &badIP})), "invalid")

		updated := must(e.UpdateProject(ctx, e.owner, np.ID, ProjectInput{BuildNetHosts: &hosts}))(t)
		wantHosts := []string{"packages.example.com", "mirror.example.org:443"}
		if !slices.Equal(updated.BuildNetHosts, wantHosts) {
			t.Fatalf("got build_net_hosts=%v, want %v", updated.BuildNetHosts, wantHosts)
		}

		// copy_from carries build_net_list and build_net_hosts.
		copied := must(e.CreateProjectFrom(ctx, e.owner, e.p.WorkspaceID, NewProjectInput{
			ProjectInput: ProjectInput{Name: ptr("Copy"), Key: ptr("CPY")},
			CopyFrom:     np.ID,
		}))(t)
		if !copied.BuildNetList || !slices.Equal(copied.BuildNetHosts, wantHosts) {
			t.Fatalf("copy did not keep build net settings: list=%v hosts=%v", copied.BuildNetList, copied.BuildNetHosts)
		}

		// docs handoff sends MCP servers and docs prompt line, and respects brain_after_web.
		must(e.UpdateMCPServer(ctx, e.owner, builtinContext7, AgentMCPServerPatch{Key: ptr("ctx7_docs_key")}))(t)
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{
			AgentsInternet: ptr(internetDocs),
			AgentsBuild:    ptr(true),
			BuildNetList:   ptr(true),
			BuildNetHosts:  &wantHosts,
		}))(t)
		_, rj, _ := f.startJob("Check docs level", IssueInput{})
		if rj.Project.Internet != internetDocs || len(rj.MCPServers) != 1 {
			t.Fatalf("unexpected docs handoff: internet=%q servers=%+v", rj.Project.Internet, rj.MCPServers)
		}
		if !rj.Project.BuildNetList || !slices.Equal(rj.Project.BuildNetHosts, wantHosts) {
			t.Fatalf("unexpected build net handoff: list=%v hosts=%v", rj.Project.BuildNetList, rj.Project.BuildNetHosts)
		}
		if !strings.Contains(rj.Prompt, "documentation MCP servers") {
			t.Fatalf("expected docs instruction in prompt for docs level: %s", rj.Prompt)
		}
		jobView := must(e.Job(ctx, e.owner, rj.ID))(t)
		if jobView.Brain.Outside {
			t.Fatal("docs without brain_after_web should not mark brain_outside")
		}
		e.ok(e.RunnerEnd(ctx, f.ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: "done"}))

		must(e.SetAgentSetup(ctx, e.owner, f.bot.UserID, AgentSetupInput{
			RunnerID:      &f.runner.ID,
			Program:       "codex",
			BrainAfterWeb: ptr(true),
			Enabled:       true,
		}))(t)
		_, rj2, _ := f.startJob("Docs with brain approval", IssueInput{})
		jobView2 := must(e.Job(ctx, e.owner, rj2.ID))(t)
		if !jobView2.Brain.Outside {
			t.Fatal("docs with brain_after_web=true should mark brain_outside")
		}
		e.ok(e.RunnerEnd(ctx, f.ra, rj2.ID, RunnerEndInput{Attempt: rj2.Attempt, Outcome: "done"}))
	})
}

func TestOutsideJobLimits(t *testing.T) {
	const outsideLimitLine = "Because this job deals with text from outside, build variables and extra build network addresses are omitted and internet access is at most documentation; a build failing for a missing variable or blocked address is not a fault in the code."

	assertNarrow := func(t *testing.T, rj RunnerJob, wantInternet string, wantMCP int, wantSetup string) {
		t.Helper()
		if rj.Project.Internet != wantInternet {
			t.Fatalf("outside job internet = %q, want %q", rj.Project.Internet, wantInternet)
		}
		if len(rj.MCPServers) != wantMCP {
			t.Fatalf("outside job mcp servers = %d, want %d (%+v)", len(rj.MCPServers), wantMCP, rj.MCPServers)
		}
		if len(rj.Project.BuildEnv) != 0 {
			t.Fatalf("outside job build_env = %+v, want empty", rj.Project.BuildEnv)
		}
		if !rj.Project.BuildNetList || len(rj.Project.BuildNetHosts) != 0 {
			t.Fatalf("outside job build net = list:%v hosts:%v, want list:true hosts:[]", rj.Project.BuildNetList, rj.Project.BuildNetHosts)
		}
		if rj.Project.BuildSetup != wantSetup {
			t.Fatalf("outside job build_setup = %q, want %q", rj.Project.BuildSetup, wantSetup)
		}
		if !strings.Contains(rj.Prompt, outsideLimitLine) {
			t.Fatalf("outside job prompt missing limit sentence:\n%s", rj.Prompt)
		}
	}

	assertFull := func(t *testing.T, rj RunnerJob, wantInternet string, wantHosts []string, wantSetup string) {
		t.Helper()
		if rj.Project.Internet != wantInternet {
			t.Fatalf("normal job internet = %q, want %q", rj.Project.Internet, wantInternet)
		}
		if rj.Project.BuildEnv["APP_ENV"] != "test" {
			t.Fatalf("normal job build_env = %+v, want APP_ENV=test", rj.Project.BuildEnv)
		}
		if rj.Project.BuildNetList || !slices.Equal(rj.Project.BuildNetHosts, wantHosts) {
			t.Fatalf("normal job build net = list:%v hosts:%v, want list:false hosts:%v", rj.Project.BuildNetList, rj.Project.BuildNetHosts, wantHosts)
		}
		if rj.Project.BuildSetup != wantSetup {
			t.Fatalf("normal job build_setup = %q, want %q", rj.Project.BuildSetup, wantSetup)
		}
		if strings.Contains(rj.Prompt, outsideLimitLine) {
			t.Fatalf("normal job prompt unexpectedly contains outside limit sentence:\n%s", rj.Prompt)
		}
	}

	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("Box", worksForMembers)
		wantHosts := []string{"mirror.example.org"}
		const wantSetup = "echo setup"
		must(e.UpdateMCPServer(ctx, e.owner, builtinContext7, AgentMCPServerPatch{Key: ptr("ctx7_outside_key")}))(t)
		must(e.SetProjectEnv(ctx, e.owner, e.p.ID, "APP_ENV", ProjectEnvInput{Value: "test"}))(t)
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{
			AgentsInternet: ptr(internetOpen),
			AgentsBuild:    ptr(true),
			BuildSetup:     ptr(wantSetup),
			BuildNetList:   ptr(false),
			BuildNetHosts:  &wantHosts,
		}))(t)

		// Outside issue vs normal issue on project with open internet, env var, custom hosts, and list off.
		src := must(e.CreateErrorSource(ctx, e.owner, e.p.ID, ErrorSourceInput{Name: ptr("Prod")}))(t)
		ev := must(e.ReceiveError(ctx, src.Token, "198.51.100.10", []byte(`{"title":"External crash","body":"boom"}`)))(t)
		must(e.AcceptOutsideIssue(ctx, e.owner, ev.ID))(t)
		must(e.UpdateIssue(ctx, e.owner, ev.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
		rjOutside := f.handoffOne("inst-1")
		if rjOutside.Issue.ID != ev.ID || !rjOutside.Issue.Outside {
			t.Fatalf("expected outside job for %s, got %+v", ev.ID, rjOutside.Issue)
		}
		assertNarrow(t, rjOutside, internetDocs, 1, wantSetup)
		e.ok(e.RunnerEnd(ctx, f.ra, rjOutside.ID, RunnerEndInput{Attempt: rjOutside.Attempt, Outcome: "failed"}))

		// read becomes docs (with MCP servers); off stays off (without MCP servers).
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsInternet: ptr(internetRead)}))(t)
		must(e.RetryJobWith(ctx, e.owner, rjOutside.ID, RetryJobInput{}))(t)
		rjRead := f.handoffOne("inst-1")
		assertNarrow(t, rjRead, internetDocs, 1, wantSetup)
		e.ok(e.RunnerEnd(ctx, f.ra, rjRead.ID, RunnerEndInput{Attempt: rjRead.Attempt, Outcome: "failed"}))

		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsInternet: ptr(internetOff)}))(t)
		must(e.RetryJobWith(ctx, e.owner, rjRead.ID, RetryJobInput{}))(t)
		rjOff := f.handoffOne("inst-1")
		assertNarrow(t, rjOff, internetOff, 0, wantSetup)
		e.ok(e.RunnerEnd(ctx, f.ra, rjOff.ID, RunnerEndInput{Attempt: rjOff.Attempt, Outcome: "done"}))

		// Restore open and confirm stored project settings were never altered, and a normal job gets everything.
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsInternet: ptr(internetOpen)}))(t)
		projNow := must(e.Project(ctx, e.owner, e.p.ID))(t)
		if projNow.AgentsInternet != internetOpen || projNow.BuildNetList || !slices.Equal(projNow.BuildNetHosts, wantHosts) {
			t.Fatalf("stored project settings changed: internet=%q list=%v hosts=%v", projNow.AgentsInternet, projNow.BuildNetList, projNow.BuildNetHosts)
		}
		if vars := must(e.ListProjectEnv(ctx, e.owner, e.p.ID))(t); len(vars) != 1 || vars[0].Name != "APP_ENV" {
			t.Fatalf("stored project env changed: %+v", vars)
		}
		_, rjNormal, _ := f.startJob("Normal job", IssueInput{})
		assertFull(t, rjNormal, internetOpen, wantHosts, wantSetup)
		e.ok(e.RunnerEnd(ctx, f.ra, rjNormal.ID, RunnerEndInput{Attempt: rjNormal.Attempt, Outcome: "done"}))

		// Point 1: re-handoff after an outside_job input was already delivered stays narrow.
		reHand := e.issue("Re-handoff outside", IssueInput{AssigneeID: &f.bot.UserID})
		reHandJobID := f.jobID(reHand.ID)
		inDeliveredID := store.NewID()
		e.sql(`INSERT INTO agent_job_inputs (id, job_id, kind, body, outside, outside_job, created_at)
			VALUES (?, ?, 'agent_message', 'ext input', TRUE, TRUE, ?)`, inDeliveredID, reHandJobID, e.clock().UnixMilli())
		rj1 := f.handoffOne("inst-1")
		if rj1.ID != reHandJobID {
			t.Fatalf("expected job %s, got %s", reHandJobID, rj1.ID)
		}
		assertNarrow(t, rj1, internetDocs, 1, wantSetup)
		f.poll("inst-1", []RunnerRunningRef{{Job: rj1.ID, Attempt: rj1.Attempt}}, 1)
		e.ok(e.RunnerInputs(ctx, f.ra, rj1.ID, RunnerInputsAck{Attempt: &rj1.Attempt, Delivered: []string{inDeliveredID}}))
		// Drop from running list so the server re-queues the interrupted job and hands it out again.
		pRe := f.poll("inst-1", nil, 1)
		if len(pRe.Jobs) != 1 || pRe.Jobs[0].ID != rj1.ID {
			t.Fatalf("expected interrupted job %s re-handed, got %+v", rj1.ID, pRe.Jobs)
		}
		assertNarrow(t, pRe.Jobs[0], internetDocs, 1, wantSetup)
		if !pRe.Jobs[0].Issue.Outside {
			t.Fatal("expected Issue.Outside=true on re-handoff after delivered outside_job input")
		}
		e.ok(e.RunnerEnd(ctx, f.ra, pRe.Jobs[0].ID, RunnerEndInput{Attempt: pRe.Jobs[0].Attempt, Outcome: "done"}))

		// Point 2: follow-up (with input and blocker resume), MessageJob, and non-fresh RetryJob keep outside_issue;
		// fresh RetryJob on a normal issue without undelivered outside_job inputs clears it.
		inFollowID := store.NewID()
		e.sql(`INSERT INTO agent_job_inputs (id, job_id, kind, body, outside, outside_job, created_at)
			VALUES (?, ?, 'message', 'next normal msg', FALSE, FALSE, ?)`, inFollowID, rj1.ID, e.clock().UnixMilli())
		must(e.MessageJob(ctx, e.owner, rj1.ID, "follow-up from person"))(t)
		rjMsg := f.handoffOne("inst-1")
		assertNarrow(t, rjMsg, internetDocs, 1, wantSetup)
		e.ok(e.RunnerEnd(ctx, f.ra, rjMsg.ID, RunnerEndInput{Attempt: rjMsg.Attempt, Outcome: "failed"}))

		// Non-fresh retry keeps outside_issue and narrow values.
		retSame := must(e.RetryJobWith(ctx, e.owner, rjMsg.ID, RetryJobInput{Fresh: false}))(t)
		rjRetSame := f.handoffOne("inst-1")
		if rjRetSame.ID != retSame.ID {
			t.Fatalf("expected retry job %s, got %s", retSame.ID, rjRetSame.ID)
		}
		assertNarrow(t, rjRetSame, internetDocs, 1, wantSetup)

		// Follow-up job with undelivered non-outside input created when running job ends keeps outside_issue.
		f.poll("inst-1", []RunnerRunningRef{{Job: rjRetSame.ID, Attempt: rjRetSame.Attempt}}, 1)
		inAfter := store.NewID()
		e.sql(`INSERT INTO agent_job_inputs (id, job_id, kind, body, outside, outside_job, created_at)
			VALUES (?, ?, 'message', 'later normal msg', FALSE, FALSE, ?)`, inAfter, rjRetSame.ID, e.clock().UnixMilli())
		e.ok(e.RunnerEnd(ctx, f.ra, rjRetSame.ID, RunnerEndInput{Attempt: rjRetSame.Attempt, Outcome: "done"}))
		pFollow := f.poll("inst-1", nil, 1)
		if len(pFollow.Jobs) != 1 {
			t.Fatalf("expected 1 follow-up job, got %+v", pFollow.Jobs)
		}
		rjFollow := pFollow.Jobs[0]
		if rjFollow.ID == rjRetSame.ID || !rjFollow.Issue.Outside {
			t.Fatalf("expected follow-up job to keep outside_issue=true, got id=%s outside=%v", rjFollow.ID, rjFollow.Issue.Outside)
		}
		assertNarrow(t, rjFollow, internetDocs, 1, wantSetup)

		// Blocker-resume follow-up (0 inputs) keeps outside_issue.
		blocker := e.issue("Blocker for resume", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		must(e.LinkIssue(ctx, e.owner, blocker.ID, "blocks", reHand.ID))(t)
		pAck := f.poll("inst-1", []RunnerRunningRef{{Job: rjFollow.ID, Attempt: rjFollow.Attempt}}, 1)
		var ackIDs []string
		for _, inp := range append(pFollow.Inputs, pAck.Inputs...) {
			for _, it := range inp.Items {
				ackIDs = append(ackIDs, it.ID)
			}
		}
		e.ok(e.RunnerInputs(ctx, f.ra, rjFollow.ID, RunnerInputsAck{Attempt: &rjFollow.Attempt, Delivered: ackIDs}))
		e.ok(e.RunnerEnd(ctx, f.ra, rjFollow.ID, RunnerEndInput{Attempt: rjFollow.Attempt, Outcome: "done"}))
		var resumeJob struct {
			ID           string `db:"id"`
			Reason       string `db:"reason"`
			OutsideIssue bool   `db:"outside_issue"`
		}
		e.ok(e.DB.Q().Get(ctx, &resumeJob, `SELECT id, reason, outside_issue FROM agent_jobs WHERE issue_id = ? AND state = 'queued' ORDER BY id DESC LIMIT 1`, reHand.ID))
		if resumeJob.Reason != "resume" || !resumeJob.OutsideIssue {
			t.Fatalf("expected blocker-resume job outside_issue=true, got %+v", resumeJob)
		}
		must(e.UpdateIssue(ctx, e.owner, blocker.ID, IssueInput{StatusID: ptr(e.p.status("Done"))}))(t)
		rjResume := f.handoffOne("inst-1")
		if rjResume.ID != resumeJob.ID {
			t.Fatalf("expected resume job %s, got %s", resumeJob.ID, rjResume.ID)
		}
		assertNarrow(t, rjResume, internetDocs, 1, wantSetup)
		e.ok(e.RunnerEnd(ctx, f.ra, rjResume.ID, RunnerEndInput{Attempt: rjResume.Attempt, Outcome: "failed"}))

		// Fresh retry on a normal issue with no undelivered outside_job inputs clears outside_issue.
		retFresh := must(e.RetryJobWith(ctx, e.owner, rjResume.ID, RetryJobInput{Fresh: true}))(t)
		rjFresh := f.handoffOne("inst-1")
		if rjFresh.ID != retFresh.ID || rjFresh.Issue.Outside {
			t.Fatalf("expected fresh retry on normal issue to clear outside_issue, got id=%s outside=%v", rjFresh.ID, rjFresh.Issue.Outside)
		}
		assertFull(t, rjFresh, internetOpen, wantHosts, wantSetup)
		e.ok(e.RunnerEnd(ctx, f.ra, rjFresh.ID, RunnerEndInput{Attempt: rjFresh.Attempt, Outcome: "failed"}))

		// Fresh retry on a normal issue that still carries an undelivered outside_job input stays outside.
		e.sql(`INSERT INTO agent_job_inputs (id, job_id, kind, body, outside, outside_job, created_at)
			VALUES (?, ?, 'agent_message', 'still waiting outside msg', TRUE, TRUE, ?)`, store.NewID(), rjFresh.ID, e.clock().UnixMilli())
		retFreshKeep := must(e.RetryJobWith(ctx, e.owner, rjFresh.ID, RetryJobInput{Fresh: true}))(t)
		rjFreshKeep := f.handoffOne("inst-1")
		if rjFreshKeep.ID != retFreshKeep.ID || !rjFreshKeep.Issue.Outside {
			t.Fatalf("expected fresh retry carrying undelivered outside_job input to stay outside, got id=%s outside=%v", rjFreshKeep.ID, rjFreshKeep.Issue.Outside)
		}
		assertNarrow(t, rjFreshKeep, internetDocs, 1, wantSetup)
		e.ok(e.RunnerEnd(ctx, f.ra, rjFreshKeep.ID, RunnerEndInput{Attempt: rjFreshKeep.Attempt, Outcome: "failed"}))

		// Fresh retry of a waiting outside job on a normal issue clears outside_issue too.
		waitOut := e.issue("Waiting outside retry", IssueInput{AssigneeID: &f.bot.UserID})
		waitJobID := f.jobID(waitOut.ID)
		e.sql(`UPDATE agent_jobs SET state = 'waiting', outside_issue = TRUE, detail = 'Waiting' WHERE id = ?`, waitJobID)
		must(e.RetryJobWith(ctx, e.owner, waitJobID, RetryJobInput{Fresh: true}))(t)
		rjWaitFresh := f.handoffOne("inst-1")
		if rjWaitFresh.ID != waitJobID || rjWaitFresh.Issue.Outside {
			t.Fatalf("expected waiting fresh retry to clear outside_issue, got id=%s (want %s) outside=%v", rjWaitFresh.ID, waitJobID, rjWaitFresh.Issue.Outside)
		}
		assertFull(t, rjWaitFresh, internetOpen, wantHosts, wantSetup)
		e.ok(e.RunnerEnd(ctx, f.ra, rjWaitFresh.ID, RunnerEndInput{Attempt: rjWaitFresh.Attempt, Outcome: "done"}))

		// Point 3a: outside_job input arriving on a running unconfined job is held back while normal messages arrive.
		liveIssue, rjLive, _ := f.startJob("Live unconfined", IssueInput{})
		assertFull(t, rjLive, internetOpen, wantHosts, wantSetup)
		f.poll("inst-1", []RunnerRunningRef{{Job: rjLive.ID, Attempt: rjLive.Attempt}}, 1)

		heldInID := store.NewID()
		e.sql(`INSERT INTO agent_job_inputs (id, job_id, kind, body, outside, outside_job, created_at)
			VALUES (?, ?, 'agent_message', 'late outside msg', TRUE, TRUE, ?)`, heldInID, rjLive.ID, e.clock().UnixMilli())
		must(e.MessageJob(ctx, e.owner, rjLive.ID, "urgent human message"))(t)
		pLive := f.poll("inst-1", []RunnerRunningRef{{Job: rjLive.ID, Attempt: rjLive.Attempt}}, 1)
		if len(pLive.Inputs) != 1 || len(pLive.Inputs[0].Items) != 1 {
			t.Fatalf("expected only normal message delivered while running, got %+v", pLive.Inputs)
		}
		if pLive.Inputs[0].Items[0].ID == heldInID || pLive.Inputs[0].Items[0].Kind != "message" {
			t.Fatalf("expected held outside_job input omitted and human message delivered, got %+v", pLive.Inputs[0].Items)
		}
		e.ok(e.RunnerInputs(ctx, f.ra, rjLive.ID, RunnerInputsAck{Attempt: &rjLive.Attempt, Delivered: []string{pLive.Inputs[0].Items[0].ID}}))
		var heldDelivered *int64
		e.ok(e.DB.Q().Get(ctx, &heldDelivered, `SELECT delivered_at FROM agent_job_inputs WHERE id = ?`, heldInID))
		if heldDelivered != nil {
			t.Fatal("expected held outside_job input to remain undelivered")
		}

		// When the running job ends, the follow-up job takes over the held input with narrow values.
		e.ok(e.RunnerEnd(ctx, f.ra, rjLive.ID, RunnerEndInput{Attempt: rjLive.Attempt, Outcome: "done"}))
		pAfter := f.poll("inst-1", nil, 1)
		if len(pAfter.Jobs) != 1 || pAfter.Jobs[0].Issue.ID != liveIssue.ID {
			t.Fatalf("expected follow-up job for %s, got %+v", liveIssue.ID, pAfter.Jobs)
		}
		assertNarrow(t, pAfter.Jobs[0], internetDocs, 1, wantSetup)
		if !pAfter.Jobs[0].Issue.Outside {
			t.Fatal("expected follow-up job handling held outside_job input to be outside")
		}
		if len(pAfter.Inputs) != 1 || len(pAfter.Inputs[0].Items) != 1 || pAfter.Inputs[0].Items[0].ID != heldInID {
			t.Fatalf("expected held outside_job input delivered to follow-up job, got %+v", pAfter.Inputs)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, pAfter.Jobs[0].ID, RunnerEndInput{Attempt: pAfter.Jobs[0].Attempt, Outcome: "failed"}))

		// Point 3b: moveReassignedInputs confines a running job row, yet still holds the moved outside_job input
		// because the running process was handed the full values.
		bot2 := e.runnerAgent(e.owner, "Bot2")
		must(e.SetAgentSetup(ctx, e.owner, bot2.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForMembers, Enabled: true,
		}))(t)
		reassignIssue := e.issue("Reassign live", IssueInput{AssigneeID: &f.bot.UserID})
		oldReassignJob := f.jobID(reassignIssue.ID)
		movedOutID := store.NewID()
		e.sql(`INSERT INTO agent_job_inputs (id, job_id, kind, body, author_id, outside, outside_job, meta, created_at)
			VALUES (?, ?, 'agent_message', 'moved ext', ?, TRUE, TRUE, '{}', ?)`, movedOutID, oldReassignJob, e.owner.UserID, e.clock().UnixMilli())
		runTargetID := store.NewID()
		now := e.clock().UnixMilli()
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, created_at, started_at, handed_at)
			VALUES (?, ?, ?, ?, ?, 'codex', 'mentioned', 'running', 1, '', ?, ?, ?)`, runTargetID, bot2.UserID, reassignIssue.ID, e.p.ID, f.runner.ID, now, now, now)
		must(e.UpdateIssue(ctx, e.owner, reassignIssue.ID, IssueInput{AssigneeID: &bot2.UserID}))(t)
		pMoved := f.poll("inst-1", []RunnerRunningRef{{Job: runTargetID, Attempt: 1}}, 1)
		if len(pMoved.Inputs) != 1 || len(pMoved.Inputs[0].Items) != 1 || pMoved.Inputs[0].Items[0].ID == movedOutID || pMoved.Inputs[0].Items[0].Kind != "assigned" {
			t.Fatalf("expected only assigned input delivered and moved outside_job input held back, got %+v", pMoved.Inputs)
		}
		e.ok(e.RunnerInputs(ctx, f.ra, runTargetID, RunnerInputsAck{Attempt: ptr(int64(1)), Delivered: []string{pMoved.Inputs[0].Items[0].ID}}))
		var movedDelivered *int64
		e.ok(e.DB.Q().Get(ctx, &movedDelivered, `SELECT delivered_at FROM agent_job_inputs WHERE id = ?`, movedOutID))
		if movedDelivered != nil {
			t.Fatal("expected moved outside_job input to remain undelivered while running")
		}
		e.ok(e.RunnerEnd(ctx, f.ra, runTargetID, RunnerEndInput{Attempt: 1, Outcome: "done"}))
		pMovedFollow := f.poll("inst-1", nil, 1)
		if len(pMovedFollow.Jobs) != 1 || pMovedFollow.Jobs[0].Issue.ID != reassignIssue.ID {
			t.Fatalf("expected follow-up job after reassigned running job, got %+v", pMovedFollow.Jobs)
		}
		assertNarrow(t, pMovedFollow.Jobs[0], internetDocs, 1, wantSetup)
		if len(pMovedFollow.Inputs) != 1 || len(pMovedFollow.Inputs[0].Items) != 1 || pMovedFollow.Inputs[0].Items[0].ID != movedOutID {
			t.Fatalf("expected moved outside_job input delivered to follow-up job, got %+v", pMovedFollow.Inputs)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, pMovedFollow.Jobs[0].ID, RunnerEndInput{Attempt: pMovedFollow.Jobs[0].Attempt, Outcome: "failed"}))

		// Point 4: runners before 2.2 wait on outside build jobs even when build_net_list is switched off.
		oldIssue := e.issue("Old runner outside input", IssueInput{AssigneeID: &f.bot.UserID})
		oldJobID := f.jobID(oldIssue.ID)
		e.sql(`INSERT INTO agent_job_inputs (id, job_id, kind, body, outside, outside_job, created_at)
			VALUES (?, ?, 'agent_message', 'ext for old runner', TRUE, TRUE, ?)`, store.NewID(), oldJobID, e.clock().UnixMilli())
		evOld := must(e.ReceiveError(ctx, src.Token, "198.51.100.11", []byte(`{"title":"External old runner","body":"boom"}`)))(t)
		must(e.AcceptOutsideIssue(ctx, e.owner, evOld.ID))(t)
		must(e.UpdateIssue(ctx, e.owner, evOld.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
		oldSourceJobID := f.jobID(evOld.ID)
		normalOldIssue := e.issue("Old runner normal", IssueInput{AssigneeID: &f.bot.UserID})
		pOld := must(e.PollRunner(ctx, f.ra, RunnerPollInput{
			Instance: "inst-1", Version: "2.1.1", Platform: "linux/arm64",
			Programs: map[string]RunnerProgram{"codex": {Version: "1.0", SignedIn: true}},
			Free:     3,
		}))(t)
		if len(pOld.Jobs) != 1 || pOld.Jobs[0].Issue.ID != normalOldIssue.ID {
			t.Fatalf("expected only normal job handed to 2.1.1 runner when build_net_list is off, got %+v", pOld.Jobs)
		}
		if got := must(e.Job(ctx, e.owner, oldJobID))(t); got.Detail != waitOldRunner {
			t.Fatalf("expected waitOldRunner on outside-input job for 2.1.1 runner, got %q", got.Detail)
		}
		if got := must(e.Job(ctx, e.owner, oldSourceJobID))(t); got.Detail != waitOldRunner {
			t.Fatalf("expected waitOldRunner on outside-source job for 2.1.1 runner, got %q", got.Detail)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, pOld.Jobs[0].ID, RunnerEndInput{Attempt: pOld.Jobs[0].Attempt, Outcome: "done"}))
	})
}
