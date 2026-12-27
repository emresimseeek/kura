package contract

import "testing"

// TestReleaseTagContract checks the release tagging setting and endpoints through REST and MCP.
func TestReleaseTagContract(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	p := w.newProject(t, nil)
	pid := str(p, "id")
	pkey := str(p, "key")
	member := w.callers[persona("member")]
	if member == nil {
		member = w.register(t, w.ws, "RelMember "+letters(4), "member")
	}
	w.admin.must(t, "PUT", "/projects/"+pid+"/members/"+member.id, obj{"role": "member"})

	// Setting defaults to person / 30 and rejects API keys and invalid values.
	got := w.admin.object(t, "GET", "/projects/"+pid, nil, "ProjectDetail")
	same(t, "default agents_release", got["agents_release"], "person")
	same(t, "default agents_release_minutes", num(got, "agents_release_minutes"), 30)

	agentKey := w.admin.key(t, "relkey", obj{"scopes": []string{"read", "write"}, "project_ids": []string{pid}})
	agentKey.send(t, "PATCH", "/projects/"+pid, obj{"agents_release": "top_agent"}).refused(t, 403, "session_required")
	w.admin.send(t, "PATCH", "/projects/"+pid, obj{"agents_release_minutes": 1441}).refused(t, 422, "invalid")

	rel := w.admin.object(t, "POST", "/projects/"+pid+"/releases", obj{"name": "1.0.0"}, "Release & {skipped: string[]}")
	rid := str(rel, "id")

	// Refused while setting is person.
	w.admin.send(t, "POST", "/releases/"+rid+"/tag", obj{}).refused(t, 403, "forbidden")

	// Turn setting on via browser session.
	updated := w.admin.object(t, "PATCH", "/projects/"+pid, obj{"agents_release": "top_agent", "agents_release_minutes": 15}, "ProjectDetail")
	same(t, "updated agents_release", updated["agents_release"], "top_agent")
	same(t, "updated agents_release_minutes", num(updated, "agents_release_minutes"), 15)

	// MCP get_project reports release settings and publish_release tag: true refuses cleanly.
	m := agentKey.tools(t, "http")
	projView := m.use(t, "get_project", obj{"project": pkey})
	agents := projView["agents"].(obj)
	same(t, "mcp agents.release", agents["release"], "top_agent")
	same(t, "mcp agents.release_minutes", num(agents, "release_minutes"), 15)
	m.refused(t, "forbidden", "publish_release", obj{"project": pkey, "release": "1.0.0", "tag": true})

	// Empty release is refused with wrong_state; stop/now require an announced tag and enforce permissions.
	w.admin.send(t, "POST", "/releases/"+rid+"/tag", obj{}).refused(t, 409, "wrong_state")
	w.admin.send(t, "POST", "/releases/"+rid+"/tag/stop", obj{"note": "wait"}).refused(t, 409, "wrong_state")
	w.admin.send(t, "POST", "/releases/"+rid+"/tag/now", nil).refused(t, 409, "wrong_state")
	member.send(t, "POST", "/releases/"+rid+"/tag/now", nil).refused(t, 403, "forbidden")
	agentKey.send(t, "POST", "/releases/"+rid+"/tag/stop", obj{}).refused(t, 403, "session_required")
	agentKey.send(t, "POST", "/releases/"+rid+"/tag/now", nil).refused(t, 403, "session_required")
}
