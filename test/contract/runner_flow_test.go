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
