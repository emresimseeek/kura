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

		// Point 3b: delivered outside_job input -> waiting -> fresh retry -> running with full values;
		// moveReassignedInputs moves a new outside_job input onto that row without setting outside_issue,
		// so the input stays undelivered while the job runs and the follow-up job is narrow.
		bot2 := e.runnerAgent(e.owner, "Bot2")
		must(e.SetAgentSetup(ctx, e.owner, bot2.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForMembers, Enabled: true,
		}))(t)
		reFreshIssue := e.issue("Reassign after fresh retry", IssueInput{AssigneeID: &bot2.UserID})
		reFreshJobID := f.jobID(reFreshIssue.ID)
		oldDeliveredID := store.NewID()
		e.sql(`INSERT INTO agent_job_inputs (id, job_id, kind, body, outside, outside_job, created_at)
			VALUES (?, ?, 'agent_message', 'earlier ext input', TRUE, TRUE, ?)`, oldDeliveredID, reFreshJobID, e.clock().UnixMilli())
		rjPrev := f.handoffOne("inst-1")
		if rjPrev.ID != reFreshJobID {
			t.Fatalf("expected job %s, got %s", reFreshJobID, rjPrev.ID)
		}
		assertNarrow(t, rjPrev, internetDocs, 1, wantSetup)
		f.poll("inst-1", []RunnerRunningRef{{Job: rjPrev.ID, Attempt: rjPrev.Attempt}}, 1)
		e.ok(e.RunnerInputs(ctx, f.ra, rjPrev.ID, RunnerInputsAck{Attempt: &rjPrev.Attempt, Delivered: []string{oldDeliveredID}}))
		// Interrupt twice so the row enters waiting with outside_issue=true and an already-delivered outside_job input.
		f.poll("inst-1", nil, 0)
		pInt := f.poll("inst-1", nil, 1)
		if len(pInt.Jobs) != 1 || pInt.Jobs[0].ID != rjPrev.ID {
			t.Fatalf("expected first-interrupt re-handoff of %s, got %+v", rjPrev.ID, pInt.Jobs)
		}
		f.poll("inst-1", []RunnerRunningRef{{Job: pInt.Jobs[0].ID, Attempt: pInt.Jobs[0].Attempt}}, 0)
		f.poll("inst-1", nil, 0)
		if got := must(e.Job(ctx, e.owner, rjPrev.ID))(t); got.State != jobWaiting || !got.OutsideIssue {
			t.Fatalf("expected waiting outside job after two interrupts, got state=%s outside=%v", got.State, got.OutsideIssue)
		}
		// Fresh retry clears outside_issue on the same row and hands it out with full values.
		must(e.RetryJobWith(ctx, e.owner, rjPrev.ID, RetryJobInput{Fresh: true}))(t)
		rjFull := f.handoffOne("inst-1")
		if rjFull.ID != rjPrev.ID || rjFull.Issue.Outside {
			t.Fatalf("expected fresh retry on same row with full values, got id=%s (want %s) outside=%v", rjFull.ID, rjPrev.ID, rjFull.Issue.Outside)
		}
		assertFull(t, rjFull, internetOpen, wantHosts, wantSetup)
		f.poll("inst-1", []RunnerRunningRef{{Job: rjFull.ID, Attempt: rjFull.Attempt}}, 0)

		// Move an unread outside_job message from f.bot to bot2 while bot2 runs rjFull.
		// Assign away to f.bot? Keep bot2 running by inserting an old queued job for f.bot and reassigning to bot2.
		oldReassignJob := store.NewID()
		movedOutID := store.NewID()
		now := e.clock().UnixMilli()
		e.sql(`UPDATE issues SET assignee_id = ? WHERE id = ?`, f.bot.UserID, reFreshIssue.ID)
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, created_at)
			VALUES (?, ?, ?, ?, ?, 'codex', 'assigned', 'queued', 0, '', ?)`, oldReassignJob, f.bot.UserID, reFreshIssue.ID, e.p.ID, f.runner.ID, now)
		e.sql(`INSERT INTO agent_job_inputs (id, job_id, kind, body, author_id, outside, outside_job, meta, created_at)
			VALUES (?, ?, 'agent_message', 'moved ext after fresh', ?, TRUE, TRUE, '{}', ?)`, movedOutID, oldReassignJob, e.owner.UserID, now)
		must(e.UpdateIssue(ctx, e.owner, reFreshIssue.ID, IssueInput{AssigneeID: &bot2.UserID}))(t)
		var moveFlags struct {
			OutsideIssue bool `db:"outside_issue"`
			BrainOutside bool `db:"brain_outside"`
		}
		e.ok(e.DB.Q().Get(ctx, &moveFlags, `SELECT outside_issue, brain_outside FROM agent_jobs WHERE id = ?`, rjFull.ID))
		if moveFlags.OutsideIssue || !moveFlags.BrainOutside {
			t.Fatalf("expected running full-value job outside_issue=false brain_outside=true after move, got %+v", moveFlags)
		}
		pMoved := f.poll("inst-1", []RunnerRunningRef{{Job: rjFull.ID, Attempt: rjFull.Attempt}}, 1)
		if len(pMoved.Inputs) != 1 || len(pMoved.Inputs[0].Items) != 1 || pMoved.Inputs[0].Items[0].ID == movedOutID || pMoved.Inputs[0].Items[0].Kind != "assigned" {
			t.Fatalf("expected only assigned input delivered and moved outside_job input held back, got %+v", pMoved.Inputs)
		}
		e.ok(e.RunnerInputs(ctx, f.ra, rjFull.ID, RunnerInputsAck{Attempt: &rjFull.Attempt, Delivered: []string{pMoved.Inputs[0].Items[0].ID}}))
		var movedDelivered *int64
		e.ok(e.DB.Q().Get(ctx, &movedDelivered, `SELECT delivered_at FROM agent_job_inputs WHERE id = ?`, movedOutID))
		if movedDelivered != nil {
			t.Fatal("expected moved outside_job input to remain undelivered while running")
		}
		e.ok(e.RunnerEnd(ctx, f.ra, rjFull.ID, RunnerEndInput{Attempt: rjFull.Attempt, Outcome: "done"}))
		pMovedFollow := f.poll("inst-1", nil, 1)
		if len(pMovedFollow.Jobs) != 1 || pMovedFollow.Jobs[0].Issue.ID != reFreshIssue.ID {
			t.Fatalf("expected follow-up job after reassigned running job, got %+v", pMovedFollow.Jobs)
		}
		assertNarrow(t, pMovedFollow.Jobs[0], internetDocs, 1, wantSetup)
		if len(pMovedFollow.Inputs) != 1 || len(pMovedFollow.Inputs[0].Items) != 1 || pMovedFollow.Inputs[0].Items[0].ID != movedOutID {
			t.Fatalf("expected moved outside_job input delivered to follow-up job, got %+v", pMovedFollow.Inputs)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, pMovedFollow.Jobs[0].ID, RunnerEndInput{Attempt: pMovedFollow.Jobs[0].Attempt, Outcome: "failed"}))

		// Point 3c: a job handed out with narrow values gets its outside_job input again on the next poll
		// when it was neither acknowledged nor in holds (e.g. letGo / Send error / newer attempt).
		resendIssue := e.issue("Resend narrow input", IssueInput{AssigneeID: &f.bot.UserID})
		resendJobID := f.jobID(resendIssue.ID)
		resendInID := store.NewID()
		e.sql(`INSERT INTO agent_job_inputs (id, job_id, kind, body, outside, outside_job, created_at)
			VALUES (?, ?, 'agent_message', 'must resend', TRUE, TRUE, ?)`, resendInID, resendJobID, e.clock().UnixMilli())
		pResend1 := f.poll("inst-1", nil, 1)
		if len(pResend1.Jobs) != 1 || pResend1.Jobs[0].ID != resendJobID {
			t.Fatalf("expected job %s handed out, got %+v", resendJobID, pResend1.Jobs)
		}
		assertNarrow(t, pResend1.Jobs[0], internetDocs, 1, wantSetup)
		pResend2 := f.poll("inst-1", []RunnerRunningRef{{Job: resendJobID, Attempt: pResend1.Jobs[0].Attempt}}, 0)
		if len(pResend2.Inputs) != 1 || len(pResend2.Inputs[0].Items) != 1 || pResend2.Inputs[0].Items[0].ID != resendInID {
			t.Fatalf("expected unacked outside_job input resent to narrow running job, got %+v", pResend2.Inputs)
		}
		e.ok(e.RunnerInputs(ctx, f.ra, resendJobID, RunnerInputsAck{Attempt: &pResend1.Jobs[0].Attempt, Delivered: []string{resendInID}}))
		e.ok(e.RunnerEnd(ctx, f.ra, resendJobID, RunnerEndInput{Attempt: pResend1.Jobs[0].Attempt, Outcome: "done"}))

		// Point 3d: a job that is outside from the start without an outside_job input of its own
		// receives a new outside_job input immediately while it runs.
		ownOutIssue := e.issue("Already outside no input", IssueInput{AssigneeID: &f.bot.UserID})
		ownOutJobID := f.jobID(ownOutIssue.ID)
		e.sql(`UPDATE agent_jobs SET outside_issue = TRUE WHERE id = ?`, ownOutJobID)
		rjOwnOut := f.handoffOne("inst-1")
		if rjOwnOut.ID != ownOutJobID || !rjOwnOut.Issue.Outside {
			t.Fatalf("expected outside job %s handed out, got id=%s outside=%v", ownOutJobID, rjOwnOut.ID, rjOwnOut.Issue.Outside)
		}
		assertNarrow(t, rjOwnOut, internetDocs, 1, wantSetup)
		f.poll("inst-1", []RunnerRunningRef{{Job: rjOwnOut.ID, Attempt: rjOwnOut.Attempt}}, 0)
		liveOutInID := store.NewID()
		e.sql(`INSERT INTO agent_job_inputs (id, job_id, kind, body, outside, outside_job, created_at)
			VALUES (?, ?, 'agent_message', 'delivered live', TRUE, TRUE, ?)`, liveOutInID, rjOwnOut.ID, e.clock().UnixMilli())
		pOwnOut := f.poll("inst-1", []RunnerRunningRef{{Job: rjOwnOut.ID, Attempt: rjOwnOut.Attempt}}, 0)
		if len(pOwnOut.Inputs) != 1 || len(pOwnOut.Inputs[0].Items) != 1 || pOwnOut.Inputs[0].Items[0].ID != liveOutInID {
			t.Fatalf("expected new outside_job input delivered live to already-outside job, got %+v", pOwnOut.Inputs)
		}
		e.ok(e.RunnerInputs(ctx, f.ra, rjOwnOut.ID, RunnerInputsAck{Attempt: &rjOwnOut.Attempt, Delivered: []string{liveOutInID}}))
		e.ok(e.RunnerEnd(ctx, f.ra, rjOwnOut.ID, RunnerEndInput{Attempt: rjOwnOut.Attempt, Outcome: "done"}))

		// Point 3e: MessageAgent note says when a confined message waits for a running unconfined job to end,
		// preserves runner-away text, and stays empty when the running job is already outside.
		leadNode := must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{Role: "Lead", AgentID: f.bot.UserID}))(t)
		must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{Role: "Worker", AgentID: bot2.UserID, ParentID: &leadNode.ID}))(t)
		must(e.MessageJob(ctx, e.owner, rjOff.ID, "resume confined sender"))(t)
		rjConfSender := f.handoffOne("inst-1")
		senderKey := must(e.KeyActor(ctx, rjConfSender.Key, "api", ""))(t)
		msgTargetIssue := e.issue("Message target live", IssueInput{AssigneeID: &bot2.UserID})
		must(e.LinkIssue(ctx, e.owner, ev.ID, "relates", msgTargetIssue.ID))(t)
		pMsgTarget := f.poll("inst-1", []RunnerRunningRef{{Job: rjConfSender.ID, Attempt: rjConfSender.Attempt}}, 1)
		if len(pMsgTarget.Jobs) != 1 || pMsgTarget.Jobs[0].Issue.ID != msgTargetIssue.ID || pMsgTarget.Jobs[0].Issue.Outside {
			t.Fatalf("expected unconfined target job on %s, got %+v", msgTargetIssue.ID, pMsgTarget.Jobs)
		}
		rjMsgTarget := pMsgTarget.Jobs[0]
		f.poll("inst-1", []RunnerRunningRef{
			{Job: rjConfSender.ID, Attempt: rjConfSender.Attempt},
			{Job: rjMsgTarget.ID, Attempt: rjMsgTarget.Attempt},
		}, 0)
		heldMsgRes := must(e.MessageAgent(ctx, senderKey, MessageAgentInput{To: bot2.UserID, Task: msgTargetIssue.ID, Text: "Please check", Waits: true}))(t)
		if !heldMsgRes.Queued || !strings.Contains(heldMsgRes.Note, "when the running job ends") {
			t.Fatalf("expected deferral note for confined message to running full-value job, got %+v", heldMsgRes)
		}
		if pHeld := f.poll("inst-1", []RunnerRunningRef{
			{Job: rjConfSender.ID, Attempt: rjConfSender.Attempt},
			{Job: rjMsgTarget.ID, Attempt: rjMsgTarget.Attempt},
		}, 0); slices.ContainsFunc(pHeld.Inputs, func(inp RunnerJobInputs) bool { return inp.Job == rjMsgTarget.ID }) {
			t.Fatalf("expected confined message held back while running full-value job, got %+v", pHeld.Inputs)
		}
		// When the runner is away, keep the away note and also say delivery waits until the job ends.
		savedSeen := e.clock().UnixMilli()
		e.sql(`UPDATE runners SET last_seen_at = ? WHERE id = ?`, savedSeen-runnerMissingAfter.Milliseconds()-1, f.runner.ID)
		awayHeldRes := must(e.MessageAgent(ctx, senderKey, MessageAgentInput{To: bot2.UserID, Task: msgTargetIssue.ID, Text: "Still waiting", Waits: true}))(t)
		if !awayHeldRes.Queued || !strings.Contains(awayHeldRes.Note, "away") || !strings.Contains(awayHeldRes.Note, "when the running job ends") {
			t.Fatalf("expected away + deferral note, got %+v", awayHeldRes)
		}
		e.sql(`UPDATE runners SET last_seen_at = ? WHERE id = ?`, savedSeen, f.runner.ID)
		// A running job that is already outside receives the message directly, so note stays empty.
		e.sql(`UPDATE agent_jobs SET outside_issue = TRUE WHERE id = ?`, rjMsgTarget.ID)
		directMsgRes := must(e.MessageAgent(ctx, senderKey, MessageAgentInput{To: bot2.UserID, Task: msgTargetIssue.ID, Text: "Direct now", Waits: true}))(t)
		if !directMsgRes.Queued || directMsgRes.Note != "" {
			t.Fatalf("expected empty note for confined message to already-outside running job, got %+v", directMsgRes)
		}
		pDirect := f.poll("inst-1", []RunnerRunningRef{
			{Job: rjConfSender.ID, Attempt: rjConfSender.Attempt},
			{Job: rjMsgTarget.ID, Attempt: rjMsgTarget.Attempt},
		}, 0)
		var directAck []string
		for _, inp := range pDirect.Inputs {
			if inp.Job == rjMsgTarget.ID {
				for _, it := range inp.Items {
					directAck = append(directAck, it.ID)
				}
			}
		}
		if len(directAck) != 3 {
			t.Fatalf("expected all 3 outside_job messages delivered once target is outside, got %+v", pDirect.Inputs)
		}
		e.ok(e.RunnerInputs(ctx, f.ra, rjMsgTarget.ID, RunnerInputsAck{Attempt: &rjMsgTarget.Attempt, Delivered: directAck}))
		e.ok(e.RunnerEnd(ctx, f.ra, rjMsgTarget.ID, RunnerEndInput{Attempt: rjMsgTarget.Attempt, Outcome: "done"}))
		e.ok(e.RunnerEnd(ctx, f.ra, rjConfSender.ID, RunnerEndInput{Attempt: rjConfSender.Attempt, Outcome: "failed"}))
		e.sql(`DELETE FROM team_nodes WHERE project_id = ?`, e.p.ID)

		// Point 3f: MessageJob and RetryJobWith on a talk job keep outside_issue, and a fresh retry clears it.
		talkJob := must(e.PostTalkMessage(ctx, e.owner, e.p.ID, f.bot.UserID, "Talk about outside"))(t)
		e.sql(`UPDATE agent_jobs SET outside_issue = TRUE WHERE id = ?`, talkJob.ID)
		rjTalk := f.handoffOne("inst-1")
		if rjTalk.ID != talkJob.ID {
			t.Fatalf("expected talk job %s handed out, got %s", talkJob.ID, rjTalk.ID)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, rjTalk.ID, RunnerEndInput{Attempt: rjTalk.Attempt, Outcome: "failed"}))

		msgTalkRes := must(e.MessageJob(ctx, e.owner, rjTalk.ID, "follow-up talk message"))(t)
		var talkOutside bool
		e.ok(e.DB.Q().Get(ctx, &talkOutside, `SELECT outside_issue FROM agent_jobs WHERE id = ?`, msgTalkRes.ID))
		if !talkOutside {
			t.Fatal("expected MessageJob on outside talk job to keep outside_issue=true")
		}
		rjTalkMsg := f.handoffOne("inst-1")
		e.ok(e.RunnerEnd(ctx, f.ra, rjTalkMsg.ID, RunnerEndInput{Attempt: rjTalkMsg.Attempt, Outcome: "failed"}))

		retTalkKeep := must(e.RetryJobWith(ctx, e.owner, rjTalkMsg.ID, RetryJobInput{Fresh: false}))(t)
		e.ok(e.DB.Q().Get(ctx, &talkOutside, `SELECT outside_issue FROM agent_jobs WHERE id = ?`, retTalkKeep.ID))
		if !talkOutside {
			t.Fatal("expected non-fresh RetryJobWith on outside talk job to keep outside_issue=true")
		}
		rjTalkKeep := f.handoffOne("inst-1")
		e.ok(e.RunnerEnd(ctx, f.ra, rjTalkKeep.ID, RunnerEndInput{Attempt: rjTalkKeep.Attempt, Outcome: "failed"}))

		retTalkFresh := must(e.RetryJobWith(ctx, e.owner, rjTalkKeep.ID, RetryJobInput{Fresh: true}))(t)
		e.ok(e.DB.Q().Get(ctx, &talkOutside, `SELECT outside_issue FROM agent_jobs WHERE id = ?`, retTalkFresh.ID))
		if talkOutside {
			t.Fatal("expected fresh RetryJobWith on ended outside talk job to clear outside_issue")
		}
		e.sql(`UPDATE agent_jobs SET state = 'waiting', outside_issue = TRUE, detail = 'Waiting' WHERE id = ?`, retTalkFresh.ID)
		must(e.RetryJobWith(ctx, e.owner, retTalkFresh.ID, RetryJobInput{Fresh: true}))(t)
		e.ok(e.DB.Q().Get(ctx, &talkOutside, `SELECT outside_issue FROM agent_jobs WHERE id = ?`, retTalkFresh.ID))
		if talkOutside {
			t.Fatal("expected fresh RetryJobWith on waiting outside talk job to clear outside_issue")
		}
		rjTalkFresh := f.handoffOne("inst-1")
		e.ok(e.RunnerEnd(ctx, f.ra, rjTalkFresh.ID, RunnerEndInput{Attempt: rjTalkFresh.Attempt, Outcome: "failed"}))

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

func TestOutsideSessionNotResumedByNormalJob(t *testing.T) {
	const outsideLimitLine = "Because this job deals with text from outside, build variables and extra build network addresses are omitted and internet access is at most documentation; a build failing for a missing variable or blocked address is not a fault in the code."

	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("Box", worksForMembers)
		// This one gives every job of a project the same home, so jobs may share a session.
		f.version = "2.7.0"
		wantHosts := []string{"mirror.example.org"}
		const wantSetup = "echo setup"
		must(e.SetProjectEnv(ctx, e.owner, e.p.ID, "APP_ENV", ProjectEnvInput{Value: "test"}))(t)
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{
			AgentsInternet: ptr(internetOpen),
			AgentsBuild:    ptr(true),
			BuildSetup:     ptr(wantSetup),
			BuildNetList:   ptr(false),
			BuildNetHosts:  &wantHosts,
		}))(t)

		assertFull := func(t *testing.T, rj RunnerJob) {
			t.Helper()
			if rj.Issue.Outside {
				t.Fatalf("expected normal job outside=false, got true for %s", rj.ID)
			}
			if rj.Project.Internet != internetOpen || rj.Project.BuildEnv["APP_ENV"] != "test" || rj.Project.BuildNetList || !slices.Equal(rj.Project.BuildNetHosts, wantHosts) {
				t.Fatalf("expected full project values, got internet=%q env=%+v list=%v hosts=%v",
					rj.Project.Internet, rj.Project.BuildEnv, rj.Project.BuildNetList, rj.Project.BuildNetHosts)
			}
			if strings.Contains(rj.Prompt, outsideLimitLine) {
				t.Fatalf("normal job prompt unexpectedly contains outside limit sentence:\n%s", rj.Prompt)
			}
		}
		assertNarrow := func(t *testing.T, rj RunnerJob) {
			t.Helper()
			if !rj.Issue.Outside {
				t.Fatalf("expected outside job outside=true, got false for %s", rj.ID)
			}
			if rj.Project.Internet != internetDocs || len(rj.Project.BuildEnv) != 0 || !rj.Project.BuildNetList || len(rj.Project.BuildNetHosts) != 0 {
				t.Fatalf("expected narrow project values, got internet=%q env=%+v list=%v hosts=%v",
					rj.Project.Internet, rj.Project.BuildEnv, rj.Project.BuildNetList, rj.Project.BuildNetHosts)
			}
			if !strings.Contains(rj.Prompt, outsideLimitLine) {
				t.Fatalf("outside job prompt missing limit sentence:\n%s", rj.Prompt)
			}
		}
		queueJob := func(issueID, reason string, outside bool) string {
			id := store.NewID()
			e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, ignores_blockers, state, attempt, detail, outside_issue, created_at)
				VALUES (?, ?, ?, ?, ?, 'codex', ?, TRUE, 'queued', 0, '', ?, ?)`,
				id, f.bot.UserID, issueID, e.p.ID, f.runner.ID, reason, outside, e.clock().UnixMilli())
			return id
		}

		handoffAndAck := func() RunnerJob {
			t.Helper()
			p := f.poll("inst-1", nil, 2)
			if len(p.Jobs) != 1 {
				t.Fatalf("expected 1 handed job, got %d (%+v)", len(p.Jobs), p.Jobs)
			}
			rj := p.Jobs[0]
			f.poll("inst-1", []RunnerRunningRef{{Job: rj.ID, Attempt: rj.Attempt}}, 1)
			var ids []string
			for _, inp := range p.Inputs {
				if inp.Job == rj.ID {
					for _, it := range inp.Items {
						ids = append(ids, it.ID)
					}
				}
			}
			if len(ids) > 0 {
				e.ok(e.RunnerInputs(ctx, f.ra, rj.ID, RunnerInputsAck{Attempt: &rj.Attempt, Delivered: ids}))
			}
			return rj
		}

		// 1. Outside job ends cleanly with no follow-up; later ci job starts fresh with full values.
		// Then the new normal session saved by ci is resumed by a later review_changes job.
		is1 := e.issue("Outside then CI", IssueInput{AssigneeID: &f.bot.UserID})
		j1ID := f.jobID(is1.ID)
		e.sql(`INSERT INTO agent_job_inputs (id, job_id, kind, body, outside, outside_job, created_at)
			VALUES (?, ?, 'agent_message', 'ext msg', TRUE, TRUE, ?)`, store.NewID(), j1ID, e.clock().UnixMilli())
		rj1 := handoffAndAck()
		if rj1.ID != j1ID || rj1.Session != "" {
			t.Fatalf("expected fresh outside job %s, got id=%s session=%q", j1ID, rj1.ID, rj1.Session)
		}
		assertNarrow(t, rj1)
		e.ok(e.RunnerSession(ctx, f.ra, rj1.ID, RunnerSessionInput{Attempt: rj1.Attempt, Session: "sess-outside"}))
		e.ok(e.RunnerEnd(ctx, f.ra, rj1.ID, RunnerEndInput{Attempt: rj1.Attempt, Outcome: "done"}))
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND state IN ('queued', 'running', 'waiting')`, is1.ID); n != 0 {
			t.Fatalf("expected no follow-up job after clean outside job end, got %d", n)
		}

		ciID := queueJob(is1.ID, "ci", false)
		rjCI := handoffAndAck()
		if rjCI.ID != ciID || rjCI.Session != "" {
			t.Fatalf("expected fresh session for ci job %s after outside job, got id=%s session=%q", ciID, rjCI.ID, rjCI.Session)
		}
		if got := must(e.Job(ctx, e.owner, rjCI.ID))(t); !got.Brain.NewSession {
			t.Fatalf("expected brain.new_session=true for fresh ci job, got %+v", got.Brain)
		}
		assertFull(t, rjCI)
		// Re-reporting the same outside session ID from a non-outside job must not clear outside.
		e.ok(e.RunnerSession(ctx, f.ra, rjCI.ID, RunnerSessionInput{Attempt: rjCI.Attempt, Session: "sess-outside"}))
		var stillOutside bool
		e.ok(e.DB.Q().Get(ctx, &stillOutside, `SELECT outside FROM agent_sessions WHERE agent_id = ? AND issue_id = ? AND program = 'codex'`, f.bot.UserID, is1.ID))
		if !stillOutside {
			t.Fatal("expected re-reporting same outside session ID to keep outside=true")
		}
		// Saving a brand-new session from the clean ci job clears outside so the next normal job resumes it.
		e.ok(e.RunnerSession(ctx, f.ra, rjCI.ID, RunnerSessionInput{Attempt: rjCI.Attempt, Session: "sess-ci"}))
		e.ok(e.RunnerEnd(ctx, f.ra, rjCI.ID, RunnerEndInput{Attempt: rjCI.Attempt, Outcome: "done"}))

		revID := queueJob(is1.ID, jobReasonReviewChanges, false)
		rjRev := f.handoffOne("inst-1")
		if rjRev.ID != revID || rjRev.Session != "sess-ci" {
			t.Fatalf("expected review_changes job %s to resume normal sess-ci, got id=%s session=%q", revID, rjRev.ID, rjRev.Session)
		}
		if got := must(e.Job(ctx, e.owner, rjRev.ID))(t); got.Brain.NewSession {
			t.Fatalf("expected brain.new_session=false for resumed normal session, got %+v", got.Brain)
		}
		assertFull(t, rjRev)
		e.ok(e.RunnerEnd(ctx, f.ra, rjRev.ID, RunnerEndInput{Attempt: rjRev.Attempt, Outcome: "done"}))

		// 2. Normal session resumed by a separate outside job marks the session outside at handoff
		// (even without a RunnerSession call), so a later review_changes job starts fresh with full values,
		// while another outside job may still resume it with narrow values.
		is2 := e.issue("Normal then outside then normal", IssueInput{AssigneeID: &f.bot.UserID})
		rjNorm := f.handoffOne("inst-1")
		if rjNorm.Issue.ID != is2.ID {
			t.Fatalf("expected normal job on %s, got %s", is2.ID, rjNorm.Issue.ID)
		}
		assertFull(t, rjNorm)
		e.ok(e.RunnerSession(ctx, f.ra, rjNorm.ID, RunnerSessionInput{Attempt: rjNorm.Attempt, Session: "sess-norm"}))
		e.ok(e.RunnerEnd(ctx, f.ra, rjNorm.ID, RunnerEndInput{Attempt: rjNorm.Attempt, Outcome: "done"}))

		// Normal follow-up resumes sess-norm with full values.
		must(e.MessageJob(ctx, e.owner, rjNorm.ID, "normal follow-up"))(t)
		rjNorm2 := handoffAndAck()
		if rjNorm2.Session != "sess-norm" {
			t.Fatalf("expected normal job to resume sess-norm, got %q", rjNorm2.Session)
		}
		assertFull(t, rjNorm2)
		e.ok(e.RunnerEnd(ctx, f.ra, rjNorm2.ID, RunnerEndInput{Attempt: rjNorm2.Attempt, Outcome: "done"}))

		// Separate outside job resumes sess-norm with narrow values and marks it outside immediately.
		outLaterID := queueJob(is2.ID, "agent_message", true)
		rjOutLater := handoffAndAck()
		if rjOutLater.ID != outLaterID || rjOutLater.Session != "sess-norm" {
			t.Fatalf("expected outside job %s to resume sess-norm, got id=%s session=%q", outLaterID, rjOutLater.ID, rjOutLater.Session)
		}
		assertNarrow(t, rjOutLater)
		var markedOutside bool
		e.ok(e.DB.Q().Get(ctx, &markedOutside, `SELECT outside FROM agent_sessions WHERE agent_id = ? AND issue_id = ? AND program = 'codex'`, f.bot.UserID, is2.ID))
		if !markedOutside {
			t.Fatal("expected resuming a clean session in an outside job to mark outside=true at handoff")
		}
		// An outside follow-up continues sess-norm with narrow values.
		f.poll("inst-1", []RunnerRunningRef{{Job: rjOutLater.ID, Attempt: rjOutLater.Attempt}}, 1)
		must(e.MessageJob(ctx, e.owner, rjOutLater.ID, "continue outside"))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, rjOutLater.ID, RunnerEndInput{Attempt: rjOutLater.Attempt, Outcome: "done"}))
		rjOutFollow := handoffAndAck()
		if rjOutFollow.Session != "sess-norm" {
			t.Fatalf("expected outside follow-up to continue sess-norm, got %q", rjOutFollow.Session)
		}
		assertNarrow(t, rjOutFollow)
		e.ok(e.RunnerEnd(ctx, f.ra, rjOutFollow.ID, RunnerEndInput{Attempt: rjOutFollow.Attempt, Outcome: "done"}))

		// Separate later normal review_changes job starts fresh with full values.
		rev2ID := queueJob(is2.ID, jobReasonReviewChanges, false)
		rjRev2 := f.handoffOne("inst-1")
		if rjRev2.ID != rev2ID || rjRev2.Session != "" {
			t.Fatalf("expected fresh session for review_changes %s after outside session, got id=%s session=%q", rev2ID, rjRev2.ID, rjRev2.Session)
		}
		assertFull(t, rjRev2)
		e.ok(e.RunnerEnd(ctx, f.ra, rjRev2.ID, RunnerEndInput{Attempt: rjRev2.Attempt, Outcome: "done"}))

		// 3. Session saved before migration 0093 (column defaults to TRUE) is not resumed by a normal job,
		// and may still be resumed by an outside job.
		is3 := e.issue("Pre-update session", IssueInput{AssigneeID: &f.bot.UserID})
		j3Norm := f.jobID(is3.ID)
		e.sql(`INSERT INTO agent_sessions (agent_id, issue_id, program, runner_id, session, updated_at)
			VALUES (?, ?, 'codex', ?, 'sess-pre-update', ?)`, f.bot.UserID, is3.ID, f.runner.ID, e.clock().UnixMilli())
		rjPreNorm := f.handoffOne("inst-1")
		if rjPreNorm.ID != j3Norm || rjPreNorm.Session != "" {
			t.Fatalf("expected normal job %s to start fresh for pre-update session, got id=%s session=%q", j3Norm, rjPreNorm.ID, rjPreNorm.Session)
		}
		assertFull(t, rjPreNorm)
		e.ok(e.RunnerEnd(ctx, f.ra, rjPreNorm.ID, RunnerEndInput{Attempt: rjPreNorm.Attempt, Outcome: "done"}))

		j3Out := queueJob(is3.ID, "agent_message", true)
		rjPreOut := f.handoffOne("inst-1")
		if rjPreOut.ID != j3Out || rjPreOut.Session != "sess-pre-update" {
			t.Fatalf("expected outside job %s to resume pre-update session, got id=%s session=%q", j3Out, rjPreOut.ID, rjPreOut.Session)
		}
		assertNarrow(t, rjPreOut)
		e.ok(e.RunnerEnd(ctx, f.ra, rjPreOut.ID, RunnerEndInput{Attempt: rjPreOut.Attempt, Outcome: "done"}))
	})
}
