package contract

import (
	"bytes"
	"image"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"
)

// TestRunnersAndBrain checks that runner, team, talk, proposal, planned-work,
// brain, and wiki-skill routes require authentication.
func TestRunnersAndBrain(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	nobody := w.callers[signedOut]
	project := "/projects/" + str(w.proj, "id")
	for _, r := range []struct {
		method, path string
		body         any
	}{
		{"POST", "/runners/code", nil},
		{"GET", "/runners", nil},
		{"PATCH", "/runners/" + unknownID, obj{"name": "box"}},
		{"POST", "/runners/" + unknownID + "/clean", nil},
		{"POST", "/runners/" + unknownID + "/check", nil},
		{"DELETE", "/runners/" + unknownID, nil},
		{"GET", "/me/mcp-servers", nil},
		{"POST", "/me/mcp-servers", obj{"name": "docs", "url": "https://example.com/mcp"}},
		{"PATCH", "/me/mcp-servers/" + unknownID, obj{"enabled": false}},
		{"DELETE", "/me/mcp-servers/" + unknownID, nil},
		{"GET", "/agents/" + unknownID + "/setup", nil},
		{"PUT", "/agents/" + unknownID + "/setup", obj{"program": "codex", "enabled": false}},
		{"GET", "/issues/" + unknownID + "/jobs", nil},
		{"GET", "/jobs/" + unknownID, nil},
		{"GET", "/jobs/" + unknownID + "/steps", nil},
		{"POST", "/jobs/" + unknownID + "/message", obj{"body": "hi"}},
		{"POST", "/jobs/" + unknownID + "/stop", nil},
		{"POST", "/jobs/" + unknownID + "/retry", nil},
		{"GET", project + "/teams", nil},
		{"GET", project + "/team", nil},
		{"POST", project + "/team", obj{"role": "Lead", "agent_id": unknownID}},
		{"PATCH", project + "/team/" + unknownID, obj{"role": "Lead"}},
		{"DELETE", project + "/team/" + unknownID, nil},
		{"GET", project + "/talks", nil},
		{"GET", project + "/talks/" + unknownID, nil},
		{"GET", project + "/talks/" + unknownID + "/jobs", nil},
		{"GET", project + "/talks/" + unknownID + "/messages", nil},
		{"POST", project + "/talks/" + unknownID + "/messages", obj{"body": "hi"}},
		{"GET", project + "/proposals", nil},
		{"POST", project + "/proposals/" + unknownID + "/accept", obj{}},
		{"POST", project + "/proposals/" + unknownID + "/refuse", nil},
		{"GET", project + "/planned-work", nil},
		{"POST", project + "/planned-work", obj{"title": "Daily", "date": "2030-01-01", "time": "09:00"}},
		{"PATCH", project + "/planned-work/" + unknownID, obj{"enabled": false}},
		{"DELETE", project + "/planned-work/" + unknownID, nil},
		{"POST", "/runner/poll", obj{"instance": "i1", "free": 0}},
		{"POST", "/runner/jobs/" + unknownID + "/inputs", obj{"delivered": []string{}}},
		{"POST", "/runner/jobs/" + unknownID + "/session", obj{"attempt": 1, "session": "s1"}},
		{"POST", "/runner/jobs/" + unknownID + "/steps", obj{"attempt": 1, "steps": []any{}}},
		{"GET", "/runner/jobs/" + unknownID + "/open-question", nil},
		{"POST", "/runner/jobs/" + unknownID + "/end", obj{"attempt": 1, "outcome": "done", "detail": ""}},
		{"POST", "/runner/jobs/" + unknownID + "/git", obj{"attempt": 1, "for": "read"}},
		{"POST", "/runner/jobs/" + unknownID + "/pull-request", obj{"attempt": 1, "branch": "kura/a-1", "title": "t"}},
		{"POST", "/runner/worktrees/" + unknownID + "/git", obj{}},
		{"POST", "/runner/worktrees/" + unknownID + "/result", obj{"ok": true}},
		{"GET", "/runner/jobs/" + unknownID + "/push/1/repo.git/info/refs?service=git-receive-pack", nil},
		{"POST", "/runner/jobs/" + unknownID + "/push/1/repo.git/git-receive-pack", nil},
		{"GET", "/runner/git-actions/" + unknownID + "/push/repo.git/info/refs?service=git-receive-pack", nil},
		{"POST", "/runner/git-actions/" + unknownID + "/push/repo.git/git-receive-pack", nil},
		{"GET", "/runner/worktrees/" + unknownID + "/push/" + unknownID + "/repo.git/info/refs?service=git-receive-pack", nil},
		{"POST", "/runner/worktrees/" + unknownID + "/push/" + unknownID + "/repo.git/git-receive-pack", nil},
		{"GET", "/agents/" + unknownID + "/brain", nil},
		{"GET", "/agents/" + unknownID + "/brain/notes/" + unknownID, nil},
		{"PUT", "/agents/" + unknownID + "/brain/core", obj{"body": ""}},
		{"POST", "/agents/" + unknownID + "/brain/notes", obj{"title": "t", "body": "b"}},
		{"PATCH", "/agents/" + unknownID + "/brain/notes/" + unknownID, obj{"body": "b"}},
		{"DELETE", "/agents/" + unknownID + "/brain/notes/" + unknownID, nil},
		{"POST", "/agents/" + unknownID + "/brain/pins", obj{"rule": "r"}},
		{"DELETE", "/agents/" + unknownID + "/brain/pins/" + unknownID, nil},
		{"GET", "/agents/" + unknownID + "/brain/changes", nil},
		{"GET", "/jobs/" + unknownID + "/brain-changes", nil},
		{"POST", "/agents/" + unknownID + "/brain/changes/" + unknownID + "/undo", nil},
		{"POST", "/agents/" + unknownID + "/brain/changes/" + unknownID + "/accept", nil},
		{"POST", "/agents/" + unknownID + "/brain/changes/" + unknownID + "/reject", nil},
		{"PUT", "/pages/" + unknownID + "/skill", obj{"line": "Use when needed"}},
		{"DELETE", "/pages/" + unknownID + "/skill", nil},
		{"POST", "/pages/" + unknownID + "/skill/approve", nil},
		{"GET", project + "/skills", nil},
		{"POST", "/issues/" + unknownID + "/review", obj{"verdict": "ok"}},
		{"POST", "/issues/" + unknownID + "/accept", nil},
		{"GET", project + "/error-sources", nil},
		{"PUT", project + "/builds/order", obj{"task_ids": []string{}}},
		{"POST", project + "/error-sources", obj{"name": "Prod"}},
		{"PATCH", "/error-sources/" + unknownID, obj{"enabled": false}},
		{"DELETE", "/error-sources/" + unknownID, nil},
		{"POST", "/errors", obj{"title": "boom"}},
		{"POST", "/errors/kura_err_made_up_0123456789abcdef", obj{"title": "boom"}},
	} {
		nobody.send(t, r.method, r.path, r.body).refused(t, 401, "unauthenticated")
	}
	nobody.send(t, "POST", "/runner/pair", obj{"code": "made-up", "name": "box"}).refused(t, 410, "expired")

	// Success calls for the runner, build, team, talk, proposal, planned-work,
	// brain, wiki-skill, review, and error-source endpoints.
	adminUser := w.admin
	p := w.newProject(t, obj{"agents_run": true, "agents_build": true, "agents_browser": true, "agents_rights": "full"})
	projID := str(p, "id")
	projPath := "/projects/" + projID

	// Runner pairing, listing, update, and clean.
	code := adminUser.object(t, "POST", "/runners/code", nil, answerOf("POST /runners/code"))
	paired := nobody.object(t, "POST", "/runner/pair", obj{
		"code":     str(code, "code"),
		"name":     "FlowBox-" + str(code, "code"),
		"platform": "linux/amd64",
		"version":  "2.4.0",
	}, answerOf("POST /runner/pair"))
	runnerID := str(paired, "runner", "id")
	rc := &client{srv: w.srv, name: "flow-runner", token: str(paired, "token"), ip: "10.99.98.1"}
	adminUser.list(t, "/runners", "Runner[]")
	adminUser.object(t, "PATCH", "/runners/"+runnerID, obj{"name": "FlowBoxRenamed-" + str(code, "code")}, "Runner")

	// Project env vars and leak allows.
	adminUser.object(t, "PUT", projPath+"/env/DEMO_KEY", obj{"value": "dummy"}, "ProjectEnvVar")
	adminUser.list(t, projPath+"/env", "ProjectEnvVar[]")
	adminUser.must(t, "DELETE", projPath+"/env/DEMO_KEY", nil)
	allow := adminUser.object(t, "POST", projPath+"/leak-allows", obj{"pattern": "docs/*.md"}, "ProjectLeakAllow")
	adminUser.list(t, projPath+"/leak-allows", "ProjectLeakAllow[]")
	adminUser.must(t, "DELETE", projPath+"/leak-allows/"+str(allow, "id"), nil)

	// Documentation MCP servers.
	mcpSrv := adminUser.object(t, "POST", "/me/mcp-servers", obj{"name": "docs-" + strings.ToLower(letters(4)), "url": "https://example.com/mcp"}, "AgentMCPServer")
	adminUser.list(t, "/me/mcp-servers", "AgentMCPServer[]")
	adminUser.object(t, "PATCH", "/me/mcp-servers/"+str(mcpSrv, "id"), obj{"enabled": false}, "AgentMCPServer")
	adminUser.must(t, "DELETE", "/me/mcp-servers/"+str(mcpSrv, "id"), nil)

	// Two runner agents in a team tree.
	leadAgent := str(adminUser.object(t, "POST", "/workspaces/"+w.ws+"/agents", obj{"name": "FlowLead " + letters(4)}, "Member"), "user", "id")
	workerAgent := str(adminUser.object(t, "POST", "/workspaces/"+w.ws+"/agents", obj{"name": "FlowWorker " + letters(4)}, "Member"), "user", "id")
	adminUser.must(t, "PUT", projPath+"/members/"+leadAgent, obj{"role": "member"})
	adminUser.must(t, "PUT", projPath+"/members/"+workerAgent, obj{"role": "member"})
	adminUser.object(t, "PUT", "/agents/"+leadAgent+"/setup", obj{"runner_id": runnerID, "program": "codex", "repair_model": "codex-mini", "repair_effort": "low", "enabled": true}, "AgentSetup")
	gotSetup := adminUser.object(t, "GET", "/agents/"+leadAgent+"/setup", nil, "AgentSetup|null")
	if str(gotSetup, "repair_model") != "codex-mini" || str(gotSetup, "repair_effort") != "low" {
		t.Fatalf("expected repair choice persisted on setup, got %v", gotSetup)
	}
	adminUser.object(t, "PUT", "/agents/"+leadAgent+"/setup", obj{"runner_id": runnerID, "program": "codex", "enabled": true}, "AgentSetup")
	adminUser.object(t, "PUT", "/agents/"+workerAgent+"/setup", obj{"runner_id": runnerID, "program": "codex", "enabled": true}, "AgentSetup")

	leadNode := adminUser.object(t, "POST", projPath+"/team", obj{"role": "Lead", "duty": "works", "agent_id": leadAgent}, "TeamNode")
	workerNode := adminUser.object(t, "POST", projPath+"/team", obj{"role": "Worker", "agent_id": workerAgent, "parent_id": leadNode["id"]}, "TeamNode")
	adminUser.list(t, projPath+"/teams", "ProjectTeamSummary[]")
	adminUser.list(t, projPath+"/team", "TeamNode[]")
	adminUser.object(t, "GET", projPath+"/team/status", nil, "TeamStatusResult")
	adminUser.object(t, "PATCH", projPath+"/team/"+str(workerNode, "id"), obj{"role": "Builder"}, "TeamNode")

	// Planned work.
	pw := adminUser.object(t, "POST", projPath+"/planned-work", obj{"title": "Daily check", "date": "2030-01-01", "time": "09:00"}, "PlannedWork")
	adminUser.list(t, projPath+"/planned-work", "PlannedWork[]")
	adminUser.object(t, "PATCH", projPath+"/planned-work/"+str(pw, "id"), obj{"enabled": false}, "PlannedWork")
	adminUser.must(t, "DELETE", projPath+"/planned-work/"+str(pw, "id"), nil)

	// Talks.
	talkJob := adminUser.object(t, "POST", projPath+"/talks/"+leadAgent+"/messages", obj{"body": "Hello lead"}, "AgentJob")
	adminUser.list(t, projPath+"/talks", "ProjectTalk[]")
	adminUser.object(t, "GET", projPath+"/talks/"+leadAgent, nil, "ProjectTalk")
	adminUser.list(t, projPath+"/talks/"+leadAgent+"/jobs", "AgentJob[]")
	adminUser.list(t, projPath+"/talks/"+leadAgent+"/messages", "TalkMessage[]")
	adminUser.must(t, "POST", projPath+"/talks/"+leadAgent+"/read", nil)

	// Stop the queued talk job before polling so the issue job is picked up first.
	adminUser.object(t, "POST", "/jobs/"+str(talkJob, "id")+"/stop", nil, "AgentJob")

	// Issue job lifecycle, callbacks, screenshot, builds, proposals, and applied brain change.
	is := adminUser.issue(t, p, obj{"title": "Runner flow issue", "assignee_id": leadAgent})
	isID, isKey := str(is, "id"), str(is, "key")
	poll := rc.object(t, "POST", "/runner/poll", obj{
		"instance":    "flow-i1",
		"free":        2,
		"build_ready": true,
		"unpushed_worktrees": []obj{
			{"issue_key": isKey, "branch": "kura/discard-1", "reason": "unpushed", "bytes": 1, "commits": 1},
			{"issue_key": isKey, "branch": "kura/push-1", "reason": "unpushed", "bytes": 1, "commits": 1},
		},
	}, answerOf("POST /runner/poll"))
	jobs := objects(poll["jobs"])
	if len(jobs) == 0 {
		t.Fatalf("expected polled issue job, got %+v", poll)
	}
	adminUser.object(t, "POST", "/runners/"+runnerID+"/clean", nil, "Runner")
	job := jobs[0]
	jobID, attempt := str(job, "id"), num(job, "attempt")
	// Confirm handoff via a poll that returns immediately because of the queued clean request.
	rc.object(t, "POST", "/runner/poll", obj{
		"instance":    "flow-i1",
		"free":        0,
		"build_ready": true,
		"running":     []obj{{"job": jobID, "attempt": attempt}},
	}, answerOf("POST /runner/poll"))
	jobKey := &client{srv: w.srv, name: "job-key", token: str(job, "key"), ip: "10.99.98.2"}
	jobMCP := jobKey.tools(t, "http")

	rc.object(t, "POST", "/runner/jobs/"+jobID+"/inputs", obj{"attempt": attempt, "delivered": []string{}}, "{}")
	rc.object(t, "POST", "/runner/jobs/"+jobID+"/session", obj{"attempt": attempt, "session": "sess-1"}, "{}")
	rc.object(t, "POST", "/runner/jobs/"+jobID+"/steps", obj{
		"attempt": attempt,
		"steps":   []obj{{"seq": 1, "kind": "text", "title": "Working", "body": "Running step"}},
	}, "{}")
	rc.object(t, "GET", "/runner/jobs/"+jobID+"/open-question?attempt=1", nil, "{open: boolean}")
	rc.object(t, "POST", "/runner/jobs/"+jobID+"/paths", obj{"attempt": attempt, "paths": []string{"README.md"}}, "{}")

	// Multipart screenshot upload (field name "image").
	var imgBuf bytes.Buffer
	if err := png.Encode(&imgBuf, image.NewGray(image.Rect(0, 0, 8, 8))); err != nil {
		t.Fatal(err)
	}
	var mp bytes.Buffer
	mw := multipart.NewWriter(&mp)
	_ = mw.WriteField("attempt", "1")
	_ = mw.WriteField("text", "Preview")
	part, err := mw.CreateFormFile("image", "shot.png")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write(imgBuf.Bytes())
	_ = mw.Close()
	shotReq, err := http.NewRequest("POST", w.srv.url+"/api/v1/runner/jobs/"+jobID+"/screenshot", &mp)
	if err != nil {
		t.Fatal(err)
	}
	shotReq.Header.Set("Content-Type", mw.FormDataContentType())
	shotReq.Header.Set("Authorization", "Bearer "+rc.token)
	shotResp, err := httpClient.Do(shotReq)
	if err != nil {
		t.Fatal(err)
	}
	shotBody, _ := io.ReadAll(shotResp.Body)
	shotResp.Body.Close()
	recordFlowCall(t, "POST", "/runner/jobs/"+jobID+"/screenshot", false, shotResp.StatusCode)
	if shotResp.StatusCode != 200 {
		t.Fatalf("screenshot returned %d: %s", shotResp.StatusCode, shotBody)
	}

	// Artifacts and CI run endpoints refuse invalid input (missing selector) with 422.
	rc.send(t, "POST", "/runner/jobs/"+jobID+"/artifacts", obj{"attempt": 1}).refusedSomehow(t, 422)
	rc.send(t, "POST", "/runner/jobs/"+jobID+"/artifacts/download", obj{"attempt": 1, "name": "data"}).refusedSomehow(t, 422)
	rc.send(t, "POST", "/runner/jobs/"+jobID+"/ci", obj{"attempt": 1}).refusedSomehow(t, 422)
	rc.send(t, "POST", "/runner/jobs/"+jobID+"/ci", obj{"attempt": 1, "pull_request": 1, "run_id": 2}).refusedSomehow(t, 422)
	rc.send(t, "POST", "/runner/jobs/"+jobID+"/ci", obj{"attempt": 1, "run_id": 2, "job_id": -1}).refusedSomehow(t, 422)

	// Builds reporting, listing, and ordering.
	rc.object(t, "POST", "/runner/builds", obj{
		"builds": []obj{{"id": "b-flow-1", "job_id": jobID, "issue_id": isID, "command": "go test", "state": "waiting", "sort_order": 1, "queued_at": 1767225600000}},
	}, "{}")
	adminUser.list(t, "/runners/"+runnerID+"/builds", "AgentBuild[]")
	adminUser.list(t, projPath+"/builds", "AgentBuild[]")
	adminUser.call(t, "PUT", projPath+"/builds/order", obj{"task_ids": []string{isID}}, "string[]")

	// Job inspection and message.
	adminUser.object(t, "GET", "/agents/"+leadAgent+"/jobs", nil, "JobsPage")
	adminUser.object(t, "GET", projPath+"/jobs", nil, "JobsPage")
	adminUser.list(t, "/issues/"+isID+"/jobs", "AgentJob[]")
	adminUser.object(t, "GET", "/jobs/"+jobID, nil, "AgentJob")
	adminUser.object(t, "GET", "/jobs/"+jobID+"/summary", nil, "JobSummary")
	adminUser.list(t, "/jobs/"+jobID+"/steps", "JobStep[]")
	adminUser.object(t, "POST", "/jobs/"+jobID+"/message", obj{"body": "Keep going"}, "AgentJob")

	// Proposals created by the top agent via MCP, then accepted and refused.
	prop1Raw := jobMCP.use(t, "propose_agent", obj{"project": projID, "role": "Reviewer", "program": "codex", "repair_model": "codex-mini", "repair_effort": "low", "reason": "Reviews"})
	prop1 := str(prop1Raw, "id")
	prop2 := str(jobMCP.use(t, "propose_agent", obj{"project": projID, "role": "Docs", "program": "codex", "reason": "Docs"}), "id")
	adminUser.list(t, projPath+"/proposals", "AgentProposal[]")
	acc1 := adminUser.object(t, "POST", projPath+"/proposals/"+prop1+"/accept", obj{"runner_id": runnerID}, "AcceptedProposal")
	if str(acc1, "setup", "repair_model") != "codex-mini" || str(acc1, "setup", "repair_effort") != "low" {
		t.Fatalf("expected repair choice carried to accepted setup, got %v", acc1)
	}
	adminUser.object(t, "POST", projPath+"/proposals/"+prop2+"/refuse", nil, "AgentProposal")

	// Brain CRUD and undo of an applied brain change.
	adminUser.object(t, "PUT", "/agents/"+leadAgent+"/brain/core", obj{"body": "Core fact"}, "BrainCore")
	note := adminUser.object(t, "POST", "/agents/"+leadAgent+"/brain/notes", obj{"title": "Note A", "body": "Body A"}, "BrainNoteDetail")
	noteID := str(note, "id")
	adminUser.object(t, "GET", "/agents/"+leadAgent+"/brain", nil, "BrainView")
	adminUser.object(t, "GET", "/agents/"+leadAgent+"/brain/notes/"+noteID, nil, "BrainNoteDetail")
	adminUser.object(t, "PATCH", "/agents/"+leadAgent+"/brain/notes/"+noteID, obj{"body": "Body B"}, "BrainNoteDetail")
	pin := adminUser.object(t, "POST", "/agents/"+leadAgent+"/brain/pins", obj{"rule": "Keep it short"}, "BrainPin")
	adminUser.must(t, "DELETE", "/agents/"+leadAgent+"/brain/pins/"+str(pin, "id"), nil)
	adminUser.must(t, "DELETE", "/agents/"+leadAgent+"/brain/notes/"+noteID, nil)

	appliedChange := str(jobMCP.use(t, "brain_change", obj{"action": "add", "scope": "project", "issue": isKey, "title": "Lesson", "body": "Check first", "reason": "Learned"}), "id")
	adminUser.list(t, "/agents/"+leadAgent+"/brain/changes", "BrainChange[]")
	adminUser.list(t, "/jobs/"+jobID+"/brain-changes", "BrainChange[]")
	adminUser.object(t, "POST", "/agents/"+leadAgent+"/brain/changes/"+appliedChange+"/undo", nil, "BrainChange")

	// End and retry the normal job.
	rc.object(t, "POST", "/runner/jobs/"+jobID+"/end", obj{"attempt": attempt, "outcome": "failed", "detail": "retry test"}, "{}")
	retried := adminUser.object(t, "POST", "/jobs/"+jobID+"/retry", nil, "AgentJob")
	adminUser.object(t, "POST", "/jobs/"+str(retried, "id")+"/stop", nil, "AgentJob")

	// Worktree discard/push actions and runner result.
	discardAct := adminUser.object(t, "POST", "/runners/"+runnerID+"/worktrees/"+isKey+"/discard", obj{
		"branch":            "kura/discard-1",
		"confirm_issue_key": isKey,
		"confirm_commits":   1,
	}, "RunnerWorktreeAction")
	adminUser.list(t, "/runners/"+runnerID+"/worktrees/actions", "RunnerWorktreeAction[]")
	rc.object(t, "POST", "/runner/worktrees/"+str(discardAct, "id")+"/result", obj{"ok": true}, "{}")
	pushAct := adminUser.object(t, "POST", "/runners/"+runnerID+"/worktrees/"+isKey+"/push", obj{"branch": "kura/push-1"}, "RunnerWorktreeAction")
	rc.object(t, "POST", "/runner/worktrees/"+str(pushAct, "id")+"/result", obj{"ok": true}, "{}")

	// Wiki skills.
	pg := adminUser.page(t, p, obj{"title": "Skill Page", "body": "How to test."})
	pgID := str(pg, "id")
	adminUser.object(t, "PUT", "/pages/"+pgID+"/skill", obj{"line": "Use when testing"}, "SkillPage")
	adminUser.object(t, "POST", "/pages/"+pgID+"/skill/approve", nil, "SkillPage")
	adminUser.list(t, projPath+"/skills", "SkillPage[]")
	adminUser.must(t, "DELETE", "/pages/"+pgID+"/skill", nil)

	// Review verdict.
	reviewStatus := find(objects(p["statuses"]), "slug", "in-review")
	if reviewStatus == nil {
		reviewStatus = adminUser.object(t, "POST", projPath+"/statuses", obj{"name": "In Review", "category": "in_progress"}, "Status")
	}
	adminUser.must(t, "PATCH", "/issues/"+isID, obj{"status_id": reviewStatus["id"]})
	adminUser.send(t, "POST", "/issues/"+isID+"/review", obj{
		"verdict":  "changes",
		"findings": []obj{{"where": "a.go:1", "problem": "bug", "proof": obj{"test": "", "output": "FAIL"}}},
	}).want(t, 422)
	adminUser.object(t, "POST", "/issues/"+isID+"/review", obj{
		"verdict":  "changes",
		"findings": []obj{{"where": "a.go:1", "problem": "bug", "proof": obj{"test": "func TestBug(t *testing.T){}", "output": "FAIL"}}},
	}, "IssueReview")
	adminUser.must(t, "PATCH", "/issues/"+isID, obj{"status_id": reviewStatus["id"]})
	adminUser.object(t, "POST", "/issues/"+isID+"/review", obj{"verdict": "ok"}, "IssueReview")

	// Error sources, error ingestion (header and path token), outside issue accept, and pending brain accept/reject.
	es := adminUser.object(t, "POST", projPath+"/error-sources", obj{"name": "Prod"}, "CreatedErrorSource")
	esID, esTok := str(es, "source", "id"), str(es, "token")
	adminUser.list(t, projPath+"/error-sources", "ErrorSource[]")
	adminUser.object(t, "PATCH", "/error-sources/"+esID, obj{"name": "Prod API"}, "ErrorSource")
	errClient := &client{srv: w.srv, name: "err-sender", token: esTok, ip: "10.99.98.3"}
	ing, _ := errClient.send(t, "POST", "/errors", obj{"title": "Boom header"}).want(t, 201).decode(t, "ErrorIngestResult").(obj)
	errIssueID := str(ing, "id")
	nobody.send(t, "POST", "/errors/"+esTok, obj{"title": "Boom path"}).want(t, 201).decode(t, "ErrorIngestResult")
	adminUser.object(t, "POST", "/issues/"+errIssueID+"/accept", nil, "IssueDetail")
	adminUser.must(t, "DELETE", "/error-sources/"+esID, nil)

	// Run a job with open internet so brain_change produces pending changes to accept and reject.
	adminUser.must(t, "PATCH", projPath, obj{"agents_internet": "open"})
	pendingIssue := adminUser.issue(t, p, obj{"title": "Open web issue", "assignee_id": leadAgent})
	pendingIssueID := str(pendingIssue, "id")
	poll2 := rc.object(t, "POST", "/runner/poll", obj{"instance": "flow-i1", "free": 1, "build_ready": false}, answerOf("POST /runner/poll"))
	jobs2 := objects(poll2["jobs"])
	if len(jobs2) == 0 {
		t.Fatalf("expected polled open-internet job, got %+v", poll2)
	}
	outJob := jobs2[0]
	outJobKey := &client{srv: w.srv, name: "out-job-key", token: str(outJob, "key"), ip: "10.99.98.4"}
	outMCP := outJobKey.tools(t, "http")
	pChange1 := str(outMCP.use(t, "brain_change", obj{"action": "add", "scope": "project", "issue": pendingIssueID, "title": "Pending 1", "body": "One", "reason": "Check"}), "id")
	pChange2 := str(outMCP.use(t, "brain_change", obj{"action": "add", "scope": "project", "issue": pendingIssueID, "title": "Pending 2", "body": "Two", "reason": "Check"}), "id")
	adminUser.object(t, "POST", "/agents/"+leadAgent+"/brain/changes/"+pChange1+"/accept", nil, "BrainChange")
	adminUser.object(t, "POST", "/agents/"+leadAgent+"/brain/changes/"+pChange2+"/reject", nil, "BrainChange")
	rc.object(t, "POST", "/runner/jobs/"+str(outJob, "id")+"/end", obj{"attempt": num(outJob, "attempt"), "outcome": "done", "detail": "ok"}, "{}")

	// Delete team node and runner.
	adminUser.must(t, "DELETE", projPath+"/team/"+str(workerNode, "id"), nil)
	adminUser.must(t, "DELETE", "/runners/"+runnerID, nil)
}

// TestRunnerProgramCheckFlow checks POST /runners/{id}/check authorization,
// offline refusal, cooldown, one-shot delivery, and programs_checked_at reporting.
func TestRunnerProgramCheckFlow(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	owner := w.callers[member]
	other := w.callers[admin]
	key := w.callers[adminKey]

	code := owner.object(t, "POST", "/runners/code", nil, answerOf("POST /runners/code"))
	paired := w.callers[signedOut].object(t, "POST", "/runner/pair", obj{
		"code":     str(code, "code"),
		"name":     "CheckBox-" + str(code, "code"),
		"platform": "linux/amd64",
		"version":  "2.2.1",
	}, answerOf("POST /runner/pair"))
	runnerID := str(paired, "runner", "id")
	runnerToken := str(paired, "token")
	runnerClient := &client{srv: w.srv, name: "runner", token: runnerToken, ip: "10.99.99.1"}

	// Another person, an API key, and an offline runner are refused.
	other.send(t, "POST", "/runners/"+runnerID+"/check", nil).refused(t, 404, "not_found")
	key.send(t, "POST", "/runners/"+runnerID+"/check", nil).refused(t, 403, "session_required")
	owner.send(t, "POST", "/runners/"+runnerID+"/check", nil).refused(t, 409, "wrong_state")

	// Start a poll reporting programs_checked_at.
	const checkedAt int64 = 1_760_000_000_000
	pollDone := make(chan *response, 1)
	go func() {
		pollDone <- runnerClient.send(t, "POST", "/runner/poll", obj{
			"instance":            "chk-i1",
			"free":                1,
			"build_ready":         false,
			"programs_checked_at": checkedAt,
		})
	}()
	var online bool
	var lastList []obj
	for range 400 {
		select {
		case early := <-pollDone:
			t.Fatalf("poll returned early before check request: %s\nserver log:\n%s", early, w.srv.log.tail(20))
		default:
		}
		lastList = owner.list(t, "/runners", "Runner[]")
		for _, item := range lastList {
			if str(item, "id") == runnerID && item["online"] == true {
				online = true
				if num(item, "programs_checked_at") != checkedAt {
					t.Fatalf("expected programs_checked_at=%d, got %v", checkedAt, item["programs_checked_at"])
				}
			}
		}
		if online {
			break
		}
	}
	if !online {
		t.Fatalf("runner %s did not become online after starting poll; list=%v\nserver log:\n%s", runnerID, lastList, w.srv.log.tail(20))
	}

	// Owner requests a program check; it wakes the waiting poll immediately and refuses cooldown repeats.
	checked := owner.object(t, "POST", "/runners/"+runnerID+"/check", nil, "Runner")
	reqID := str(checked, "check_request_id")
	if reqID == "" {
		t.Fatalf("expected check_request_id in response, got %v", checked)
	}
	owner.send(t, "POST", "/runners/"+runnerID+"/check", nil).refused(t, 429, "rate_limited")

	p1Resp := <-pollDone
	p1Resp.want(t, 200)
	p1, _ := p1Resp.decode(t, answerOf("POST /runner/poll")).(obj)
	if p1["check_programs"] != true || str(p1, "check_request_id") != reqID {
		t.Fatalf("expected check_programs=true and matching id on woken poll, got %v", p1)
	}
}

// TestRunnerFinishingProtocol checks the finishing request field, response shape,
// Runner.finishing exposure, legacy 409 replaced, and 422 validation over HTTP.
func TestRunnerFinishingProtocol(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	owner := w.callers[member]
	code := owner.object(t, "POST", "/runners/code", nil, answerOf("POST /runners/code"))
	paired := w.callers[signedOut].object(t, "POST", "/runner/pair", obj{
		"code":     str(code, "code"),
		"name":     "DrainBox-" + str(code, "code"),
		"platform": "linux/amd64",
		"version":  "2.4.0",
	}, answerOf("POST /runner/pair"))
	runnerID := str(paired, "runner", "id")
	runnerToken := str(paired, "token")
	runnerClient := &client{srv: w.srv, name: "runner", token: runnerToken, ip: "10.99.99.2"}

	// Invalid type for finishing returns 422 invalid.
	runnerClient.send(t, "POST", "/runner/poll", obj{"instance": "d-bad", "finishing": "yes", "free": 0, "build_ready": false}).refused(t, 422, "invalid")

	// Start an active poll that opts in with finishing: false, then finish cleanly when idle.
	pollDone := make(chan *response, 1)
	go func() {
		pollDone <- runnerClient.send(t, "POST", "/runner/poll", obj{"instance": "d-i1", "version": "2.4.0", "finishing": false, "free": 1, "build_ready": false})
	}()
	var online bool
	for range 400 {
		select {
		case early := <-pollDone:
			t.Fatalf("poll returned early before finishing request: %s\nserver log:\n%s", early, w.srv.log.tail(20))
		default:
		}
		for _, item := range owner.list(t, "/runners", "Runner[]") {
			if str(item, "id") == runnerID && item["online"] == true {
				online = true
				if _, exists := item["finishing"]; exists {
					t.Fatalf("expected finishing omitted when idle, got %v", item["finishing"])
				}
			}
		}
		if online {
			break
		}
	}
	if !online {
		t.Fatalf("runner %s did not become online", runnerID)
	}
	// Self-initiated finishing on idle runner returns 200 finishing:true immediately and supersedes d-i1.
	finResp := runnerClient.send(t, "POST", "/runner/poll", obj{"instance": "d-i1", "version": "2.4.0", "finishing": true, "free": 0, "build_ready": false})
	finResp.want(t, 200)
	finBody, _ := finResp.decode(t, answerOf("POST /runner/poll")).(obj)
	if finBody["finishing"] != true {
		t.Fatalf("expected finishing=true, got %v", finBody)
	}
	(<-pollDone).want(t, 200)
	// Subsequent poll from finished instance returns 409 replaced.
	runnerClient.send(t, "POST", "/runner/poll", obj{"instance": "d-i1", "finishing": false, "free": 1, "build_ready": false}).refused(t, 409, "replaced")
	// Unknown instance sending finishing:true also returns 409 replaced.
	runnerClient.send(t, "POST", "/runner/poll", obj{"instance": "d-ghost", "finishing": true, "free": 0, "build_ready": false}).refused(t, 409, "replaced")
}
