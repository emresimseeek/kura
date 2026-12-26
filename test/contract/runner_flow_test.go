package contract

import "testing"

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

	// Start a poll omitting programs_checked_at (older runner format).
	pollDone := make(chan *response, 1)
	go func() {
		pollDone <- runnerClient.send(t, "POST", "/runner/poll", obj{"instance": "chk-i1", "free": 1, "build_ready": false})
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
				if _, exists := item["programs_checked_at"]; exists {
					t.Fatalf("expected programs_checked_at omitted before first report, got %v", item["programs_checked_at"])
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

	// Second poll clears check_programs and stores programs_checked_at even with no program changes.
	const checkedAt int64 = 1_760_000_000_000
	poll2Done := make(chan *response, 1)
	go func() {
		poll2Done <- runnerClient.send(t, "POST", "/runner/poll", obj{
			"instance":            "chk-i1",
			"free":                1,
			"build_ready":         false,
			"programs_checked_at": checkedAt,
		})
	}()
	// Wait until programs_checked_at is persisted, then wake poll2 via a paused toggle.
	var stored bool
	for range 400 {
		list := owner.list(t, "/runners", "Runner[]")
		for _, item := range list {
			if str(item, "id") == runnerID && num(item, "programs_checked_at") == checkedAt {
				stored = true
			}
		}
		if stored {
			break
		}
	}
	if !stored {
		t.Fatalf("programs_checked_at=%d not stored after poll2 began", checkedAt)
	}
	owner.must(t, "PATCH", "/runners/"+runnerID, obj{"paused": true})
	p2Resp := <-poll2Done
	p2Resp.want(t, 200)
	p2, _ := p2Resp.decode(t, answerOf("POST /runner/poll")).(obj)
	if p2["check_programs"] == true {
		t.Fatalf("expected check_programs cleared on second poll, got %v", p2)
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
