package contract

import (
	"archive/zip"
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// env is what a case builder works with.
type env struct {
	*world
	t *testing.T
	p persona
	// by makes the target. It is the caller itself where the caller can write,
	// so that comments, time entries and files are its own.
	by *client
	// caller sends the request in place of the one in the world, see ownProject.
	caller *client
}

func (x *env) projectPath() string { return "/projects/" + str(x.proj, "id") }
func (x *env) wsPath() string      { return "/workspaces/" + x.ws }
func (x *env) issuePath() string   { return "/issues/" + str(x.by.issue(x.t, x.proj, nil), "id") }
func (x *env) pagePath() string    { return "/pages/" + str(x.by.page(x.t, x.proj, nil), "id") }
func (x *env) make(path string, body any, shapeText string) string {
	x.t.Helper()
	return str(x.admin.object(x.t, "POST", path, body, shapeText), "id")
}

// release names are unique in a project.
func (x *env) releaseBody() obj {
	return obj{"name": "v " + letters(6), "notes": "First", "release_date": "2030-02-01"}
}

func (x *env) release() string {
	return x.make(x.projectPath()+"/releases", x.releaseBody(), "Release & {skipped: string[]}")
}

// issueTemplate goes again with its test. A project can have 50, and one server
// may get all the tests that make one.
func (x *env) issueTemplate() string {
	id := x.make(x.issuePath()+"/template", obj{"name": "Bug " + letters(6)}, "IssueTemplate")
	x.t.Cleanup(func() {
		if r := x.admin.send(x.t, "DELETE", "/issue-templates/"+id, nil); r.status != 404 {
			r.want(x.t, 204)
		}
	})
	return id
}

// inTwoDays is a day that is still to come in every time zone.
func inTwoDays() string { return time.Now().Add(48 * time.Hour).UTC().Format(time.DateOnly) }

func (x *env) label() string {
	return x.make(x.wsPath()+"/labels", obj{"name": "label " + letters(6), "color": "teal"}, "Label")
}

func (x *env) sprintBody() obj { return with(sprintDates, obj{"name": "Sprint " + letters(6)}) }

func (x *env) sprint(p obj) string {
	return x.make("/projects/"+str(p, "id")+"/sprints", x.sprintBody(), "Sprint")
}

func (x *env) webhook() string {
	return x.make("/admin/webhooks", x.webhookBody(), "Webhook & {secret}")
}

func (x *env) webhookBody() obj {
	return obj{"workspace_id": x.ws, "project_id": str(x.proj, "id"), "agent_id": x.callers[agentKey].id,
		"name": "Example receiver", "url": "http://127.0.0.1:9/hook", "event_kinds": []string{"agent.assigned"}, "enabled": false}
}

// timeEntry belongs to the maker.
func (x *env) timeEntry(body obj) string {
	return str(x.by.object(x.t, "POST", x.issuePath()+"/time", body, "TimeEntry"), "id")
}

// filter belongs to the caller where it can have one, and is shared otherwise.
func (x *env) filter() string {
	by, share := x.callers[x.p], false
	switch x.p {
	case signedOut, outsider, limitedThere, readKey, otherKey:
		by, share = x.admin, true
	}
	return str(by.object(x.t, "POST", x.wsPath()+"/filters",
		obj{"name": "Urgent " + letters(6), "project_id": str(x.proj, "id"), "query": obj{"priority": "urgent"}, "is_shared": share}, "SavedFilter"), "id")
}

var (
	sprintDates = obj{"goal": "Ship it", "start_date": "2030-01-07", "end_date": "2030-01-18"}
	timeBody    = obj{"note": "Reading", "started_at": 1767225600000, "seconds": 600}
)

func get(path string) request { return request{path: path} }

// cases builds a request for every endpoint of the table. The target is new
// each time where the request changes or removes it.
var cases = map[string]func(x *env) request{
	"GET /instance": func(x *env) request { return get("/instance") },
	"GET /ready":    func(x *env) request { return get("/ready") },
	"GET /invitations/{token}": func(x *env) request {
		return get("/invitations/" + x.invite(x.t, x.ws, x.newEmail(), "member"))
	},
	"POST /invitations/{token}/accept": func(x *env) request {
		return get("/invitations/" + x.invite(x.t, x.ws, x.newEmail(), "member") + "/accept")
	},
	"GET /me":            func(x *env) request { return get("/me") },
	"GET /news":          func(x *env) request { return get("/news") },
	"POST /me/news/seen": func(x *env) request { return get("/me/news/seen") },
	"PATCH /me":          func(x *env) request { return request{path: "/me", body: obj{"locale": "en"}} },
	"POST /me/password": func(x *env) request {
		return request{path: "/me/password", body: obj{"current": password, "next": password + "0"}}
	},
	"GET /me/sessions":         func(x *env) request { return get("/me/sessions") },
	"DELETE /me/sessions/{id}": func(x *env) request { return get("/me/sessions/" + unknownID) },
	"DELETE /me/sessions":      func(x *env) request { return get("/me/sessions") },
	"POST /me/two-factor":      func(x *env) request { return request{path: "/me/two-factor", body: obj{"password": password}} },
	"POST /me/two-factor/confirm": func(x *env) request {
		return request{path: "/me/two-factor/confirm", body: obj{"code": "000000"}}
	},
	"POST /me/two-factor/disable": func(x *env) request {
		return request{path: "/me/two-factor/disable", body: obj{"password": password}}
	},
	"DELETE /me/providers/{provider}": func(x *env) request { return get("/me/providers/google") },
	"GET /me/api-keys":                func(x *env) request { return get("/me/api-keys") },
	"POST /me/api-keys": func(x *env) request {
		return request{path: "/me/api-keys", body: obj{"name": "Extra", "scopes": []string{"read"}, "project_ids": []string{}}}
	},
	"PATCH /me/api-keys/{id}":           func(x *env) request { return request{path: x.apiKey(), body: obj{"name": "Renamed"}} },
	"DELETE /me/api-keys/{id}":          func(x *env) request { return get(x.apiKey()) },
	"GET /me/api-keys/{id}/calls":       func(x *env) request { return get(x.apiKey() + "/calls") },
	"GET /me/api-keys/{id}/wake-key":    func(x *env) request { return get(x.apiKey() + "/wake-key") },
	"POST /me/api-keys/{id}/wake-key":   func(x *env) request { return get(x.apiKey() + "/wake-key") },
	"DELETE /me/api-keys/{id}/wake-key": func(x *env) request { return get(x.apiKey() + "/wake-key") },
	"GET /oauth/request":                func(x *env) request { return get("/oauth/request") },
	"POST /oauth/decision": func(x *env) request {
		return request{path: "/oauth/decision", body: obj{"request": "", "allow": false, "workspace_id": nil, "scopes": []string{}, "computer": ""}}
	},
	"GET /me/notification-settings": func(x *env) request { return get("/me/notification-settings") },
	"PATCH /me/notification-settings": func(x *env) request {
		return request{path: "/me/notification-settings", body: obj{"due_reminder_minutes": 60}}
	},
	"GET /me/calendar-feed":    func(x *env) request { return get("/me/calendar-feed") },
	"POST /me/calendar-feed":   func(x *env) request { return request{path: "/me/calendar-feed", body: obj{}} },
	"DELETE /me/calendar-feed": func(x *env) request { return get("/me/calendar-feed") },

	"POST /me/delete":                   func(x *env) request { return request{path: "/me/delete", body: obj{"password": "wrong"}} },
	"POST /me/verify-email":             func(x *env) request { return get("/me/verify-email") },
	"GET /me/invitations":               func(x *env) request { return get("/me/invitations") },
	"POST /me/invitations/{id}/accept":  func(x *env) request { return get("/me/invitations/" + unknownID + "/accept") },
	"POST /me/invitations/{id}/decline": func(x *env) request { return get("/me/invitations/" + unknownID + "/decline") },
	"PUT /me/notification-settings/workspaces/{id}": func(x *env) request {
		return request{path: "/me/notification-settings/workspaces/" + x.ws, body: obj{"enabled": true, "email": false, "project_ids": nil}}
	},
	"DELETE /me/notification-settings/workspaces/{id}": func(x *env) request { return get("/me/notification-settings/workspaces/" + x.ws) },
	"GET /me/timer": func(x *env) request {
		if x.p.writes() {
			x.timeEntry(obj{"note": "Running", "start": true})
		}
		return get("/me/timer")
	},

	"GET /workspaces":  func(x *env) request { return get("/workspaces") },
	"POST /workspaces": func(x *env) request { return request{path: "/workspaces", body: obj{"name": "Another"}} },
	"PATCH /workspaces/{id}": func(x *env) request {
		return request{path: x.wsPath(), body: obj{"description": "Changed by " + string(x.p)}, watch: "/workspaces"}
	},
	"DELETE /workspaces/{id}": func(x *env) request {
		return request{path: "/workspaces/" + x.spareWorkspace(x.t), watch: "/workspaces"}
	},
	"GET /workspaces/{id}/members":     func(x *env) request { return get(x.wsPath() + "/members") },
	"GET /workspaces/{id}/agents":      func(x *env) request { return get(x.wsPath() + "/agents") },
	"GET /workspaces/{id}/connections": func(x *env) request { return get(x.wsPath() + "/connections") },
	"PATCH /workspaces/{id}/members/{user_id}": func(x *env) request {
		who := x.register(x.t, x.ws, "newcomer", "viewer")
		return request{path: x.wsPath() + "/members/" + who.id, body: obj{"role": "member"}, watch: x.wsPath() + "/members"}
	},
	"DELETE /workspaces/{id}/members/{user_id}": func(x *env) request {
		who := x.register(x.t, x.ws, "newcomer", "viewer")
		return request{path: x.wsPath() + "/members/" + who.id, watch: x.wsPath() + "/members"}
	},
	"POST /workspaces/{id}/agents": func(x *env) request {
		return request{path: x.wsPath() + "/agents", body: obj{"name": "Helper"}, watch: x.wsPath() + "/members"}
	},
	"POST /workspaces/{id}/members/{user_id}/merge": func(x *env) request {
		agent := str(x.admin.object(x.t, "POST", x.wsPath()+"/agents", obj{"name": "Shared " + letters(6)}, "Member"), "user", "id")
		key := x.admin.key(x.t, "shared key", obj{"user_id": agent})
		key.toolsOf(x.t, "http", "codex-mcp-client").use(x.t, "mark_notifications_read", obj{"all": true})
		second := key.toolsOf(x.t, "http", "opencode")
		second.use(x.t, "mark_notifications_read", obj{"all": true})
		name := str(second.use(x.t, "whoami", nil), "id")
		return request{path: x.wsPath() + "/members/" + name + "/merge", body: obj{"into": agent}, watch: x.wsPath() + "/members"}
	},
	"PATCH /agents/{id}": func(x *env) request {
		member := x.admin.object(x.t, "POST", x.wsPath()+"/agents", obj{"name": "Old name"}, "Member")
		return request{path: "/agents/" + str(member, "user", "id"), body: obj{"name": "New name"}, watch: x.wsPath() + "/members"}
	},
	"GET /workspaces/{id}/home": func(x *env) request {
		x.by.issue(x.t, x.proj, obj{"assignee_id": x.by.id, "due_date": "2020-01-01"})
		return get(x.wsPath() + "/home")
	},
	"GET /workspaces/{id}/needs-you": func(x *env) request {
		x.question(x.t)
		return get(x.wsPath() + "/needs-you")
	},
	"GET /workspaces/{id}/conversations": func(x *env) request {
		x.question(x.t)
		return get(x.wsPath() + "/conversations")
	},
	"GET /workspaces/{id}/report": func(x *env) request {
		x.question(x.t)
		return get(x.wsPath() + "/report")
	},
	"POST /workspaces/{id}/visit":   func(x *env) request { return get(x.wsPath() + "/visit") },
	"POST /agents/{id}/pause":       func(x *env) request { return x.newAgent("pause", nil) },
	"POST /agents/{id}/resume":      func(x *env) request { return x.newAgent("resume", obj{"start_issues": true}) },
	"GET /workspaces/{id}/people":   func(x *env) request { return get(x.wsPath() + "/people") },
	"GET /workspaces/{id}/activity": func(x *env) request { x.issuePath(); return get(x.wsPath() + "/activity") },
	"POST /workspaces/{id}/files": func(x *env) request {
		return request{path: x.wsPath() + "/files", body: textFile("made-up text")}
	},
	"POST /invitations/{id}/renew": func(x *env) request {
		id := x.make(x.wsPath()+"/invitations", obj{"email": x.newEmail(), "role": "viewer"}, "Invitation & {url}")
		return request{path: "/invitations/" + id + "/renew", watch: x.wsPath() + "/invitations"}
	},
	"GET /workspaces/{id}/invitations": func(x *env) request { return get(x.wsPath() + "/invitations") },
	"POST /workspaces/{id}/invitations": func(x *env) request {
		return request{path: x.wsPath() + "/invitations", body: obj{"email": x.newEmail(), "role": "viewer"}, watch: x.wsPath() + "/invitations"}
	},
	"DELETE /invitations/{id}": func(x *env) request {
		id := x.make(x.wsPath()+"/invitations", obj{"email": x.newEmail(), "role": "viewer"}, "Invitation & {url}")
		return request{path: "/invitations/" + id, watch: x.wsPath() + "/invitations"}
	},
	"GET /workspaces/{id}/labels": func(x *env) request { x.label(); return get(x.wsPath() + "/labels") },
	"POST /workspaces/{id}/labels": func(x *env) request {
		return request{path: x.wsPath() + "/labels", body: obj{"name": "new " + letters(6), "color": "red"}, watch: x.wsPath() + "/labels"}
	},
	"PATCH /labels/{id}": func(x *env) request {
		return request{path: "/labels/" + x.label(), body: obj{"color": "pink"}, watch: x.wsPath() + "/labels"}
	},
	"DELETE /labels/{id}": func(x *env) request {
		return request{path: "/labels/" + x.label(), watch: x.wsPath() + "/labels"}
	},

	"GET /workspaces/{id}/projects": func(x *env) request { return get(x.wsPath() + "/projects") },
	"POST /workspaces/{id}/projects": func(x *env) request {
		return request{path: x.wsPath() + "/projects", body: obj{"name": "Atlas", "key": newKey()}, watch: x.wsPath() + "/projects"}
	},
	"GET /projects/{id}": func(x *env) request { return get(x.projectPath()) },
	"PATCH /projects/{id}": func(x *env) request {
		return request{path: x.projectPath(), body: obj{"description": "Changed by " + string(x.p)}, watch: x.projectPath()}
	},
	"DELETE /projects/{id}": func(x *env) request {
		path := "/projects/" + str(x.ownProject(obj{"visibility": "private"}), "id")
		return request{path: path, watch: path}
	},
	"POST /projects/{id}/move": func(x *env) request {
		path := "/projects/" + str(x.ownProject(obj{"visibility": "private"}), "id")
		return request{path: path + "/move", body: obj{"workspace_id": x.ws2}, watch: path}
	},
	"GET /workspaces/{id}/standards": func(x *env) request { return get(x.wsPath() + "/standards") },
	"POST /workspaces/{id}/standards": func(x *env) request {
		return request{path: x.wsPath() + "/standards", watch: x.wsPath() + "/standards",
			body: obj{"type_name": "Kind " + letters(6), "body": "## Why\nSay it.", "sections": []obj{{"heading": "Why", "required": true}}, "fields": []string{"priority"}}}
	},
	"PATCH /standards/{id}": func(x *env) request {
		return request{path: "/standards/" + x.standard(), body: obj{"fields": []string{"due_date"}}, watch: x.wsPath() + "/standards"}
	},
	"DELETE /standards/{id}": func(x *env) request {
		return request{path: "/standards/" + x.standard(), watch: x.wsPath() + "/standards"}
	},
	"GET /projects/{id}/standards": func(x *env) request { return get(x.projectPath() + "/standards") },
	"PUT /projects/{id}/standards/dates": func(x *env) request {
		path := "/projects/" + str(x.ownProject(obj{"visibility": "private"}), "id") + "/standards"
		return request{path: path + "/dates", body: obj{"required": true}, watch: path}
	},
	"PUT /projects/{id}/standards/{type_id}": func(x *env) request {
		return request{path: x.projectPath() + "/standards/" + x.newType(x.t, x.proj), watch: x.projectPath() + "/standards",
			body: obj{"body": "## Why\nSay it.", "sections": []obj{{"heading": "Why", "required": true}}, "fields": []string{"estimate"}}}
	},
	"DELETE /projects/{id}/standards/{type_id}": func(x *env) request {
		path := x.projectPath() + "/standards/" + x.newType(x.t, x.proj)
		x.admin.must(x.t, "PUT", path, obj{"body": "## Why"})
		return request{path: path, watch: x.projectPath() + "/standards"}
	},
	"GET /workspaces/{id}/standards/incomplete": func(x *env) request { return get(x.wsPath() + "/standards/incomplete") },
	"GET /projects/{id}/standards/incomplete":   func(x *env) request { return get(x.projectPath() + "/standards/incomplete") },

	"PUT /projects/{id}/members/{user_id}": func(x *env) request {
		return request{path: x.projectPath() + "/members/" + x.callers[wsAdmin].id, body: obj{"role": "lead"}, watch: x.projectPath()}
	},
	"DELETE /projects/{id}/members/{user_id}": func(x *env) request {
		path := x.projectPath() + "/members/" + x.callers[wsAdmin].id
		x.admin.must(x.t, "PUT", path, obj{"role": "lead"})
		return request{path: path, watch: x.projectPath()}
	},
	"POST /projects/{id}/statuses": func(x *env) request {
		return request{path: x.projectPath() + "/statuses", watch: x.projectPath(),
			body: obj{"name": "Step " + letters(6), "category": "in_progress", "color": "blue", "icon": "circle"}}
	},
	"PATCH /statuses/{id}": func(x *env) request {
		return request{path: "/statuses/" + x.newStatus(x.t, x.proj), body: obj{"name": "Renamed " + letters(6)}, watch: x.projectPath()}
	},
	"DELETE /statuses/{id}": func(x *env) request {
		return request{path: "/statuses/" + x.newStatus(x.t, x.proj) + "?move_to=" + status(x.proj, "todo"), watch: x.projectPath()}
	},
	"POST /projects/{id}/types": func(x *env) request {
		return request{path: x.projectPath() + "/types", body: obj{"name": "Kind " + letters(6), "icon": "bug", "level": "standard"}, watch: x.projectPath()}
	},
	"PATCH /types/{id}": func(x *env) request {
		return request{path: "/types/" + x.newType(x.t, x.proj), body: obj{"name": "Renamed " + letters(6)}, watch: x.projectPath()}
	},
	"DELETE /types/{id}": func(x *env) request {
		return request{path: "/types/" + x.newType(x.t, x.proj) + "?move_to=" + issueType(x.proj, "standard"), watch: x.projectPath()}
	},
	"PUT /projects/{id}/transitions": func(x *env) request {
		return request{path: x.projectPath() + "/transitions", body: []obj{}, watch: x.projectPath()}
	},
	"POST /projects/{id}/fields": func(x *env) request {
		return request{path: x.projectPath() + "/fields", watch: x.projectPath(),
			body: obj{"name": "Field " + letters(6), "type": "select", "options": []string{"a", "b"}, "required": false}}
	},
	"PATCH /fields/{id}": func(x *env) request {
		return request{path: "/fields/" + x.newField(x.t, x.proj, "text"), body: obj{"name": "Renamed " + letters(6)}, watch: x.projectPath()}
	},
	"DELETE /fields/{id}": func(x *env) request {
		return request{path: "/fields/" + x.newField(x.t, x.proj, "text"), watch: x.projectPath()}
	},

	"GET /workspaces/{id}/issues": func(x *env) request { x.issuePath(); return get(x.wsPath() + "/issues") },
	"POST /projects/{id}/issues": func(x *env) request {
		return request{path: x.projectPath() + "/issues", body: obj{"title": "New"}, watch: x.projectPath()}
	},
	"GET /issues/{issue}": func(x *env) request { return get(x.issuePath()) },
	"PATCH /issues/{issue}": func(x *env) request {
		path := x.issuePath()
		return request{path: path, body: obj{"title": "Changed"}, watch: path}
	},
	"DELETE /issues/{issue}": func(x *env) request {
		path := x.issuePath()
		return request{path: path, watch: path}
	},
	"POST /issues/{issue}/move": func(x *env) request {
		path := x.issuePath()
		return request{path: path + "/move", body: obj{"status_id": status(x.proj, "in_progress"), "after_id": ""}, watch: path}
	},
	"POST /issues/{issue}/restore": func(x *env) request {
		path := x.issuePath()
		x.admin.must(x.t, "DELETE", path, nil)
		return request{path: path + "/restore", watch: x.wsPath() + "/trash"}
	},
	"POST /issues/{issue}/transfer": func(x *env) request {
		path := x.issuePath()
		return request{path: path + "/transfer", body: obj{"project_id": str(x.other, "id")}, watch: path}
	},
	"POST /issues/bulk": func(x *env) request {
		issue := str(x.admin.issue(x.t, x.proj, nil), "id")
		return request{path: "/issues/bulk", body: obj{"ids": []string{issue}, "change": obj{"priority": "high"}}, watch: "/issues/" + issue}
	},
	"POST /issues/{issue}/duplicate": func(x *env) request {
		return request{path: x.issuePath() + "/duplicate", body: obj{"title": "Copy"}, watch: x.projectPath()}
	},
	"GET /projects/{id}/issues/archive-done": func(x *env) request { return get(x.projectPath() + "/issues/archive-done?after_days=7") },
	"POST /projects/{id}/issues/archive-done": func(x *env) request {
		x.by.issue(x.t, x.proj, obj{"status_id": status(x.proj, "done")})
		return request{path: x.projectPath() + "/issues/archive-done", body: obj{}, watch: x.wsPath() + "/issues?category=done&project_id=" + str(x.proj, "id")}
	},
	"POST /projects/{id}/issues/move-all": func(x *env) request {
		from := x.newStatus(x.t, x.proj)
		x.by.issue(x.t, x.proj, obj{"status_id": from})
		return request{path: x.projectPath() + "/issues/move-all", body: obj{"from_status_id": from, "to_status_id": status(x.proj, "todo")},
			watch: x.wsPath() + "/issues?status_id=" + from}
	},
	"GET /issues/{issue}/handovers": func(x *env) request {
		path := x.issuePath()
		x.admin.must(x.t, "PATCH", path, obj{"handover": obj{"done": "Half", "location": "branch x"}})
		return get(path + "/handovers")
	},
	"GET /issues/{issue}/urls": func(x *env) request { _, issue := x.issueURL(); return get(issue + "/urls") },
	"POST /issues/{issue}/urls": func(x *env) request {
		path := x.issuePath()
		return request{path: path + "/urls", body: obj{"url": "https://example.com/pull/1", "kind": "pull_request"}, watch: path}
	},
	"PATCH /issue-urls/{id}": func(x *env) request {
		id, issue := x.issueURL()
		return request{path: "/issue-urls/" + id, body: obj{"title": "Changed"}, watch: issue}
	},
	"DELETE /issue-urls/{id}": func(x *env) request {
		id, issue := x.issueURL()
		return request{path: "/issue-urls/" + id, watch: issue}
	},
	"POST /issues/{issue}/links": func(x *env) request {
		path := x.issuePath()
		return request{path: path + "/links", body: obj{"kind": "relates", "target": str(x.by.issue(x.t, x.proj, nil), "id")}, watch: path}
	},
	"DELETE /issue-links/{id}": func(x *env) request {
		path := x.issuePath()
		link := x.by.object(x.t, "POST", path+"/links", obj{"kind": "blocks", "target": str(x.by.issue(x.t, x.proj, nil), "id")}, "IssueLink")
		return request{path: "/issue-links/" + str(link, "id"), watch: path}
	},
	"POST /issues/{issue}/agent/approve":   func(x *env) request { return get(x.issuePath() + "/agent/approve") },
	"POST /issues/{issue}/agent/take-back": func(x *env) request { return get(x.issuePath() + "/agent/take-back") },
	"POST /issues/{issue}/claim": func(x *env) request {
		path := x.issuePath()
		return request{path: path + "/claim", body: obj{"due_date": "2031-01-03"}, watch: path}
	},
	"POST /projects/{id}/claim": func(x *env) request {
		path := x.issuePath()
		return request{path: x.projectPath() + "/claim", watch: path}
	},
	"POST /issues/{issue}/questions": func(x *env) request {
		return request{path: x.issuePath() + "/questions", body: whichOne}
	},
	"POST /projects/{id}/questions": func(x *env) request {
		return request{path: x.projectPath() + "/questions", body: with(whichOne, obj{"to_user_id": x.callers[member].id})}
	},
	"GET /questions/{id}": func(x *env) request {
		_, id := x.question(x.t)
		return get("/questions/" + id)
	},
	"POST /questions/{id}/seen": func(x *env) request {
		_, id := x.question(x.t)
		return get("/questions/" + id + "/seen")
	},
	"POST /questions/{id}/answer": func(x *env) request {
		_, id := x.question(x.t)
		return request{path: "/questions/" + id + "/answer", body: obj{"answer": "Red"}}
	},
	"POST /questions/{id}/note": func(x *env) request {
		_, id := x.question(x.t)
		return request{path: "/questions/" + id + "/note", body: obj{"text": "It is done"}}
	},
	"POST /questions/{id}/withdraw": func(x *env) request {
		_, id := x.question(x.t)
		return get("/questions/" + id + "/withdraw")
	},
	"POST /questions/{id}/approve": func(x *env) request {
		return request{path: "/questions/" + x.plan() + "/approve", body: obj{}}
	},
	"POST /questions/{id}/send-back": func(x *env) request {
		return request{path: "/questions/" + x.plan() + "/send-back", body: obj{"text": "Begin with the tests"}}
	},
	"POST /issues/{issue}/agent/stop": func(x *env) request {
		path, _ := x.question(x.t)
		return request{path: path + "/agent/stop", watch: path}
	},
	"GET /projects/{id}/issue-templates": func(x *env) request { x.issueTemplate(); return get(x.projectPath() + "/issue-templates") },
	"POST /issues/{issue}/template": func(x *env) request {
		return request{path: x.issuePath() + "/template", body: obj{"name": "Bug " + letters(6)}, watch: x.projectPath() + "/issue-templates"}
	},
	"PATCH /issue-templates/{id}": func(x *env) request {
		return request{path: "/issue-templates/" + x.issueTemplate(), body: obj{"name": "Bug " + letters(6)}, watch: x.projectPath() + "/issue-templates"}
	},
	"DELETE /issue-templates/{id}": func(x *env) request {
		return request{path: "/issue-templates/" + x.issueTemplate(), watch: x.projectPath() + "/issue-templates"}
	},
	"GET /issues/{issue}/runs": func(x *env) request {
		path, _ := x.question(x.t)
		return get(path + "/runs")
	},
	"PATCH /issues/{issue}/run": func(x *env) request {
		path, _ := x.question(x.t)
		return request{path: path + "/run", body: obj{"line": "Writing the tests"}, watch: path + "/runs"}
	},
	"PUT /usage": func(x *env) request {
		_, run := x.run(x.t)
		return request{path: "/usage", body: usageOf(run, 1200)}
	},
	"GET /projects/{id}/usage":       func(x *env) request { return get(x.projectPath() + "/usage") },
	"GET /projects/{id}/usage/pulls": func(x *env) request { return get(x.projectPath() + "/usage/pulls") },
	"GET /workspaces/{id}/usage":     func(x *env) request { return get(x.wsPath() + "/usage") },
	"POST /projects/{id}/issues/plan": func(x *env) request {
		return request{path: x.projectPath() + "/issues/plan", body: obj{"issue": obj{"title": "Import " + letters(6)},
			"plan": []obj{{"ref": "api", "title": "The API"}, {"title": "The page", "blocked_by": []string{"api"}}}}}
	},
	"POST /undo": func(x *env) request {
		return request{path: "/undo", body: obj{"action_ids": []string{unknownID}}}
	},
	"POST /issues/{issue}/agent/resend": func(x *env) request { return get(x.issuePath() + "/agent/resend") },
	"GET /issues/{issue}/time": func(x *env) request {
		path := x.issuePath() + "/time"
		x.by.must(x.t, "POST", path, timeBody)
		return get(path)
	},
	"POST /issues/{issue}/time": func(x *env) request {
		path := x.issuePath() + "/time"
		return request{path: path, body: timeBody, watch: path}
	},
	"POST /time/{id}/stop": func(x *env) request {
		return get("/time/" + x.timeEntry(obj{"note": "Running", "start": true}) + "/stop")
	},
	"PATCH /time/{id}": func(x *env) request {
		return request{path: "/time/" + x.timeEntry(timeBody), body: obj{"note": "Writing", "seconds": 900}}
	},
	"DELETE /time/{id}": func(x *env) request { return get("/time/" + x.timeEntry(timeBody)) },

	"GET /issues/{issue}/comments":  func(x *env) request { return x.comments(x.issuePath(), false) },
	"GET /pages/{id}/comments":      func(x *env) request { return x.comments(x.pagePath(), false) },
	"POST /issues/{issue}/comments": func(x *env) request { return x.comments(x.issuePath(), true) },
	"POST /pages/{id}/comments":     func(x *env) request { return x.comments(x.pagePath(), true) },
	"PATCH /comments/{id}": func(x *env) request {
		path := x.issuePath()
		return request{path: "/comments/" + str(x.by.comment(x.t, path, "First"), "id"), body: obj{"body": "Second"}, watch: path + "/comments"}
	},
	"DELETE /comments/{id}": func(x *env) request {
		path := x.issuePath()
		return request{path: "/comments/" + str(x.by.comment(x.t, path, "First"), "id"), watch: path + "/comments"}
	},
	"POST /issues/{issue}/files": func(x *env) request {
		path := x.issuePath()
		return request{path: path + "/files", body: textFile("made-up text"), watch: path}
	},
	"POST /pages/{id}/files": func(x *env) request {
		path := x.pagePath()
		return request{path: path + "/files", body: textFile("made-up text"), watch: path}
	},
	"POST /me/avatar":    func(x *env) request { return request{path: "/me/avatar", body: pngFile(x.t)} },
	"GET /files/{id}":    func(x *env) request { path, _ := x.file(); return get(path) },
	"DELETE /files/{id}": func(x *env) request { path, on := x.file(); return request{path: path, watch: on} },
	"GET /issues/{issue}/history": func(x *env) request {
		path := x.issuePath()
		x.by.must(x.t, "PATCH", path, obj{"title": "Changed"})
		return get(path + "/history")
	},
	"GET /pages/{id}/history": func(x *env) request {
		path := x.pagePath()
		x.by.must(x.t, "PATCH", path, obj{"title": "Changed"})
		return get(path + "/history")
	},
	"GET /me/reminders": func(x *env) request { return get("/me/reminders") },
	"PUT /issues/{issue}/reminder": func(x *env) request {
		return request{path: x.issuePath() + "/reminder", body: obj{"date": inTwoDays(), "time": "09:00", "note": "Ask again"}}
	},
	"PUT /pages/{id}/reminder": func(x *env) request {
		return request{path: x.pagePath() + "/reminder", body: obj{"date": inTwoDays(), "time": "09:00"}}
	},
	"DELETE /issues/{issue}/reminder": func(x *env) request { return get(x.issuePath() + "/reminder") },
	"DELETE /pages/{id}/reminder":     func(x *env) request { return get(x.pagePath() + "/reminder") },

	"PUT /issues/{issue}/watch":    func(x *env) request { return get(x.issuePath() + "/watch") },
	"PUT /pages/{id}/watch":        func(x *env) request { return get(x.pagePath() + "/watch") },
	"DELETE /issues/{issue}/watch": func(x *env) request { return get(x.issuePath() + "/watch") },
	"DELETE /pages/{id}/watch":     func(x *env) request { return get(x.pagePath() + "/watch") },

	"POST /short-links": func(x *env) request {
		return request{path: "/short-links", body: obj{"path": "/i/" + str(x.by.issue(x.t, x.proj, nil), "id")}}
	},
	"POST /reports": func(x *env) request {
		return request{path: "/reports", body: obj{"kind": "broken", "title": "Report"}}
	},
	"GET /reports": func(x *env) request { return get("/reports") },
	"POST /reports/{number}/answer": func(x *env) request {
		return request{path: "/reports/1/answer", body: obj{"answer": "Yes"}}
	},
	"POST /issues/{issue}/report/question": func(x *env) request {
		return request{path: x.issuePath() + "/report/question", body: obj{"body": "Which screen?"}}
	},

	"GET /projects/{id}/issue-links": func(x *env) request {
		x.by.object(x.t, "POST", x.issuePath()+"/links", obj{"kind": "blocks", "target": str(x.by.issue(x.t, x.proj, nil), "id")}, "IssueLink")
		return get(x.projectPath() + "/issue-links")
	},
	"GET /projects/{id}/sprints": func(x *env) request { x.sprint(x.proj); return get(x.projectPath() + "/sprints") },
	"POST /projects/{id}/sprints": func(x *env) request {
		return request{path: x.projectPath() + "/sprints", body: x.sprintBody(), watch: x.projectPath() + "/sprints"}
	},
	"PATCH /sprints/{id}": func(x *env) request {
		return request{path: "/sprints/" + x.sprint(x.proj), body: obj{"goal": "Changed"}, watch: x.projectPath() + "/sprints"}
	},
	"DELETE /sprints/{id}": func(x *env) request {
		return request{path: "/sprints/" + x.sprint(x.proj), watch: x.projectPath() + "/sprints"}
	},
	// A project has one active sprint, so these need a project of their own.
	"POST /sprints/{id}/start": func(x *env) request {
		p := x.sprintProject()
		return request{path: "/sprints/" + x.sprint(p) + "/start", watch: "/projects/" + str(p, "id") + "/sprints",
			body: obj{"start_date": "2030-01-07", "end_date": "2030-01-18"}}
	},
	"POST /sprints/{id}/close": func(x *env) request {
		p := x.sprintProject()
		return request{path: "/sprints/" + x.activeSprint(p) + "/close", body: obj{"move_open_to": ""},
			watch: "/projects/" + str(p, "id") + "/sprints"}
	},
	"GET /workspaces/{id}/git-accounts": func(x *env) request { return get(x.wsPath() + "/git-accounts") },
	"POST /workspaces/{id}/git-accounts/app": func(x *env) request {
		return request{path: x.wsPath() + "/git-accounts/app", body: obj{}, watch: x.wsPath() + "/git-accounts"}
	},
	"GET /workspaces/{id}/git-accounts/token": func(x *env) request { return get(x.wsPath() + "/git-accounts/token") },
	"POST /workspaces/{id}/git-accounts/token": func(x *env) request {
		return request{path: x.wsPath() + "/git-accounts/token", body: obj{"token": "made-up"}, watch: x.wsPath() + "/git-accounts"}
	},
	"GET /projects/{id}/repos":          func(x *env) request { return get(x.projectPath() + "/repos") },
	"GET /projects/{id}/repo-addresses": func(x *env) request { return get(x.projectPath() + "/repo-addresses") },
	"POST /projects/{id}/repo-addresses": func(x *env) request {
		return request{path: x.projectPath() + "/repo-addresses", body: obj{"address": "acme/repo-" + strings.ToLower(letters(8))}, watch: x.projectPath() + "/repo-addresses"}
	},
	"DELETE /projects/{id}/repo-addresses/{address_id}": func(x *env) request {
		id := x.make(x.projectPath()+"/repo-addresses", obj{"address": "acme/repo-" + strings.ToLower(letters(8))}, "ProjectRepoAddress")
		return request{path: x.projectPath() + "/repo-addresses/" + id, watch: x.projectPath() + "/repo-addresses"}
	},
	"GET /projects/{id}/github-issues": func(x *env) request { return get(x.projectPath() + "/github-issues") },
	"GET /projects/{id}/similar":       func(x *env) request { return get(x.projectPath() + "/similar?title=Rocket") },
	"GET /projects/{id}/code":          func(x *env) request { return get(x.projectPath() + "/code") },
	"GET /releases/{id}/code":          func(x *env) request { return get("/releases/" + x.release() + "/code") },
	"GET /releases/{id}/github-form":   func(x *env) request { return get("/releases/" + x.release() + "/github-form") },
	"GET /projects/{id}/releases": func(x *env) request {
		x.release()
		return get(x.projectPath() + "/releases")
	},
	"GET /projects/{id}/public-releases-preview": func(x *env) request {
		x.release()
		return get(x.projectPath() + "/public-releases-preview")
	},
	"POST /projects/{id}/releases": func(x *env) request {
		return request{path: x.projectPath() + "/releases", body: x.releaseBody(), watch: x.projectPath() + "/releases"}
	},
	"GET /releases/{id}":       func(x *env) request { return get("/releases/" + x.release()) },
	"GET /releases/{id}/notes": func(x *env) request { return get("/releases/" + x.release() + "/notes") },
	"POST /releases/{id}/issues": func(x *env) request {
		return request{path: "/releases/" + x.release() + "/issues", body: obj{"add": []string{str(x.by.issue(x.t, x.proj, nil), "key")}},
			watch: x.projectPath() + "/releases"}
	},
	"POST /releases/{id}/release": func(x *env) request {
		return request{path: "/releases/" + x.release() + "/release", body: obj{}, watch: x.projectPath() + "/releases"}
	},
	"POST /releases/{id}/tag": func(x *env) request {
		return request{path: "/releases/" + x.release() + "/tag", body: obj{}}
	},
	"POST /releases/{id}/tag/stop": func(x *env) request {
		return request{path: "/releases/" + x.release() + "/tag/stop", body: obj{}}
	},
	"POST /releases/{id}/tag/now": func(x *env) request {
		return request{path: "/releases/" + x.release() + "/tag/now", body: obj{}}
	},
	"POST /projects/{id}/releases/publish": func(x *env) request {
		return request{path: x.projectPath() + "/releases/publish", body: obj{"name": "v " + letters(6)}, watch: x.projectPath() + "/releases"}
	},
	"PATCH /releases/{id}": func(x *env) request {
		return request{path: "/releases/" + x.release(), body: obj{"state": "released"}, watch: x.projectPath() + "/releases"}
	},
	"DELETE /releases/{id}": func(x *env) request {
		return request{path: "/releases/" + x.release(), watch: x.projectPath() + "/releases"}
	},
	"GET /sprints/{id}/burndown": func(x *env) request {
		return get("/sprints/" + x.activeSprint(x.sprintProject()) + "/burndown")
	},
	"GET /projects/{id}/flow": func(x *env) request { return get(x.projectPath() + "/flow") },
	"GET /projects/{id}/velocity": func(x *env) request {
		p := x.sprintProject()
		x.admin.must(x.t, "POST", "/sprints/"+x.activeSprint(p)+"/close", obj{"move_open_to": ""})
		return get("/projects/" + str(p, "id") + "/velocity")
	},
	"GET /workspaces/{id}/filters": func(x *env) request { x.filter(); return get(x.wsPath() + "/filters") },
	"POST /workspaces/{id}/filters": func(x *env) request {
		return request{path: x.wsPath() + "/filters", body: obj{"name": "Mine " + letters(6), "project_id": str(x.proj, "id"), "query": obj{"assignee_id": "me"}, "is_shared": false}}
	},
	"PATCH /filters/{id}": func(x *env) request {
		return request{path: "/filters/" + x.filter(), body: obj{"name": "Renamed " + letters(6)}}
	},
	"DELETE /filters/{id}":                func(x *env) request { return get("/filters/" + x.filter()) },
	"GET /workspaces/{id}/pinned-filters": func(x *env) request { return get(x.wsPath() + "/pinned-filters") },
	"PUT /filters/{id}/pin":               func(x *env) request { return request{path: "/filters/" + x.filter() + "/pin", body: obj{}} },
	"DELETE /filters/{id}/pin":            func(x *env) request { return get("/filters/" + x.filter() + "/pin") },

	"GET /workspaces/{id}/spaces": func(x *env) request { return get(x.wsPath() + "/spaces") },
	"PATCH /spaces/{id}": func(x *env) request {
		return request{path: "/spaces/" + str(x.proj, "space_id"), body: obj{"public_wiki": true}, watch: x.wsPath() + "/spaces"}
	},
	"GET /spaces/{id}/public-preview": func(x *env) request {
		return get("/spaces/" + str(x.proj, "space_id") + "/public-preview")
	},
	"GET /spaces/{id}/public-preview/pages/{page}": func(x *env) request {
		return get("/spaces/" + str(x.proj, "space_id") + "/public-preview/pages/" + str(x.admin.page(x.t, x.proj, nil), "id"))
	},
	"GET /spaces/{id}/pages": func(x *env) request {
		x.pagePath()
		return get("/spaces/" + str(x.proj, "space_id") + "/pages")
	},
	"POST /spaces/{id}/pages": func(x *env) request {
		path := "/spaces/" + str(x.proj, "space_id") + "/pages"
		return request{path: path, body: obj{"title": "New", "body": "Text", "icon": "book", "state": "draft"}, watch: path}
	},
	"GET /pages/{id}": func(x *env) request { return get(x.pagePath()) },
	"GET /html-pages/{id}": func(x *env) request {
		return get("/html-pages/" + str(x.by.page(x.t, x.proj, obj{"kind": "html", "body": "<p>Hi</p>"}), "id"))
	},
	"PATCH /pages/{id}": func(x *env) request {
		path := x.pagePath()
		return request{path: path, body: obj{"body": "Changed", "note": "Why"}, watch: path}
	},
	"DELETE /pages/{id}": func(x *env) request {
		path := x.pagePath()
		return request{path: path, watch: path}
	},
	"PUT /pages/{id}/public": func(x *env) request {
		path := x.pagePath()
		return request{path: path + "/public", body: obj{"public": true}, watch: path}
	},
	"PUT /pages/{id}/confirmation": func(x *env) request {
		path := x.pagePath()
		return request{path: path + "/confirmation", body: obj{"revision": 1}, watch: path}
	},
	"DELETE /pages/{id}/confirmation": func(x *env) request {
		path := x.pagePath()
		return request{path: path + "/confirmation", watch: path}
	},
	"POST /pages/{id}/move": func(x *env) request {
		path := x.pagePath()
		parent := str(x.by.page(x.t, x.proj, nil), "id")
		return request{path: path + "/move", body: obj{"parent_id": parent, "after_id": ""}, watch: path}
	},
	"POST /pages/{id}/restore": func(x *env) request {
		path := x.pagePath()
		x.admin.must(x.t, "DELETE", path, nil)
		return request{path: path + "/restore", body: obj{}, watch: x.wsPath() + "/trash"}
	},
	"GET /pages/{id}/revisions":     func(x *env) request { return get(x.pagePath() + "/revisions") },
	"GET /pages/{id}/revisions/{n}": func(x *env) request { return get(x.pageRevision()) },
	"POST /pages/{id}/issues/{issue}": func(x *env) request {
		path := x.pagePath()
		return request{path: path + x.issuePath(), watch: path}
	},
	"DELETE /pages/{id}/issues/{issue}": func(x *env) request {
		path, issue := x.pagePath(), x.issuePath()
		x.by.must(x.t, "POST", path+issue, nil)
		return request{path: path + issue, watch: path}
	},
	"GET /workspaces/{id}/templates": func(x *env) request { x.template(); return get(x.wsPath() + "/templates") },
	"POST /workspaces/{id}/templates": func(x *env) request {
		return request{path: x.wsPath() + "/templates", body: obj{"name": "Report " + letters(6), "icon": "file", "body": "# Report"}, watch: x.wsPath() + "/templates"}
	},
	"PATCH /templates/{id}": func(x *env) request {
		return request{path: "/templates/" + x.template(), body: obj{"name": "Renamed " + letters(6)}, watch: x.wsPath() + "/templates"}
	},
	"DELETE /templates/{id}": func(x *env) request {
		return request{path: "/templates/" + x.template(), watch: x.wsPath() + "/templates"}
	},

	"GET /spaces/{id}/export": func(x *env) request { x.pagePath(); return get("/spaces/" + str(x.proj, "space_id") + "/export") },

	"GET /workspaces/{id}/search": func(x *env) request {
		issue := x.by.issue(x.t, x.proj, obj{"title": "Quokka issue"})
		x.by.page(x.t, x.proj, obj{"title": "Quokka page"})
		x.by.comment(x.t, "/issues/"+str(issue, "id"), "A quokka comment")
		return get(x.wsPath() + "/search?q=quokka")
	},
	"GET /me/notifications": func(x *env) request { return get("/me/notifications") },
	"POST /me/notifications/read": func(x *env) request {
		return request{path: "/me/notifications/read", body: obj{"all": true}}
	},
	"DELETE /me/notifications": func(x *env) request { return get("/me/notifications?read=true") },
	"GET /workspaces/{id}/trash": func(x *env) request {
		x.admin.must(x.t, "DELETE", x.issuePath(), nil)
		x.admin.must(x.t, "DELETE", x.pagePath(), nil)
		return get(x.wsPath() + "/trash")
	},
	"GET /live": func(x *env) request { return get("/live") },

	"GET /projects/{id}/export": func(x *env) request { return get(x.projectPath() + "/export?format=json") },
	"POST /workspaces/{id}/import": func(x *env) request {
		return request{path: x.wsPath() + "/import", body: upload{name: "issues.csv", mimeType: "text/csv",
			content: []byte("title\nImported issue\n"), fields: map[string]string{"project_id": str(x.proj, "id")}}, watch: x.projectPath()}
	},
	"POST /spaces/{id}/import": func(x *env) request {
		space := "/spaces/" + str(x.proj, "space_id")
		var out bytes.Buffer
		z := zip.NewWriter(&out)
		page, err := z.Create("Imported.md")
		if err == nil {
			_, err = page.Write([]byte("[Gone](gone.md)"))
		}
		if err := errors.Join(err, z.Close()); err != nil {
			x.t.Fatal(err)
		}
		return request{path: space + "/import", body: upload{name: "docs.zip", mimeType: "application/zip", content: out.Bytes(), fields: map[string]string{"new_page": "Docs"}},
			watch: space + "/pages"}
	},
	"GET /workspaces/{id}/import-connections": func(x *env) request {
		return get(x.wsPath() + "/import-connections")
	},
	"POST /workspaces/{id}/import-connections": func(x *env) request {
		return request{path: x.wsPath() + "/import-connections", body: obj{"kind": "jira_cloud", "address": "http://127.0.0.1:8080", "account": "a@example.com", "token": "tok"}}
	},
	"GET /import-connections/{id}": func(x *env) request {
		return get("/import-connections/" + unknownID)
	},
	"PUT /import-connections/{id}/token": func(x *env) request {
		return request{path: "/import-connections/" + unknownID + "/token", body: obj{"token": "tok"}}
	},
	"DELETE /import-connections/{id}": func(x *env) request {
		return request{path: "/import-connections/" + unknownID}
	},
	"GET /import-connections/{id}/projects": func(x *env) request {
		return get("/import-connections/" + unknownID + "/projects")
	},
	"POST /import-connections/{id}/check": func(x *env) request {
		return request{path: "/import-connections/" + unknownID + "/check", body: obj{"source_key": "OPS"}}
	},
	"GET /workspaces/{id}/imports": func(x *env) request {
		return get(x.wsPath() + "/imports")
	},
	"GET /imports/{id}": func(x *env) request {
		return get("/imports/" + unknownID)
	},
	"PATCH /imports/{id}/mapping": func(x *env) request {
		return request{path: "/imports/" + unknownID + "/mapping", body: obj{"target_key": "OPS"}}
	},
	"GET /imports/{id}/notes": func(x *env) request {
		return get("/imports/" + unknownID + "/notes")
	},
	"POST /imports/{id}/start": func(x *env) request {
		return request{path: "/imports/" + unknownID + "/start", body: obj{}}
	},
	"POST /imports/{id}/stop": func(x *env) request {
		return request{path: "/imports/" + unknownID + "/stop", body: obj{}}
	},
	"POST /imports/{id}/resume": func(x *env) request {
		return request{path: "/imports/" + unknownID + "/resume", body: obj{}}
	},
	"DELETE /imports/{id}": func(x *env) request {
		return request{path: "/imports/" + unknownID}
	},
	"GET /imports/{id}/report": func(x *env) request {
		return get("/imports/" + unknownID + "/report")
	},

	"GET /admin/overview": func(x *env) request { return get("/admin/overview") },
	"GET /admin/users":    func(x *env) request { return get("/admin/users") },
	"PATCH /admin/users/{id}": func(x *env) request {
		who := x.register(x.t, x.ws, "newcomer", "viewer")
		return request{path: "/admin/users/" + who.id, body: obj{"is_admin": true}, watch: "/admin/users"}
	},
	"POST /admin/users": func(x *env) request {
		return request{path: "/admin/users", body: obj{"name": "Example person", "email": x.newEmail()}, watch: "/admin/users"}
	},
	"DELETE /admin/users/{id}": func(x *env) request {
		return request{path: "/admin/users/" + x.register(x.t, x.ws, "newcomer", "viewer").id, watch: "/admin/users"}
	},
	"GET /admin/users/{id}/sessions": func(x *env) request { return get("/admin/users/" + x.callers[member].id + "/sessions") },
	"DELETE /admin/users/{id}/sessions": func(x *env) request {
		return get("/admin/users/" + x.register(x.t, x.ws, "newcomer", "viewer").id + "/sessions")
	},
	"DELETE /admin/users/{id}/sessions/{session_id}": func(x *env) request {
		who := x.register(x.t, x.ws, "newcomer", "viewer")
		return get("/admin/users/" + who.id + "/sessions/" + str(who.list(x.t, "/me/sessions", "Session[]")[0], "id"))
	},
	"GET /admin/users/{id}/api-keys": func(x *env) request { return get("/admin/users/" + x.callers[owner].id + "/api-keys") },
	"DELETE /admin/users/{id}/api-keys/{key_id}": func(x *env) request {
		path := "/admin/users/" + x.callers[owner].id + "/api-keys"
		key := x.callers[owner].object(x.t, "POST", "/me/api-keys", obj{"name": "Lost", "scopes": []string{"read"}}, "ApiKey & {token}")
		return request{path: path + "/" + str(key, "id"), watch: path}
	},
	"GET /admin/workspaces/{id}": func(x *env) request { return get("/admin" + x.wsPath()) },
	"DELETE /admin/workspaces/{id}": func(x *env) request {
		return request{path: "/admin/workspaces/" + x.spareWorkspace(x.t), watch: "/admin/workspaces"}
	},
	"PUT /admin/workspaces/{id}/members/{user_id}": func(x *env) request {
		who := x.register(x.t, x.ws2, "newcomer", "viewer")
		return request{path: "/admin" + x.wsPath() + "/members/" + who.id, body: obj{"role": "member"}, watch: "/admin" + x.wsPath()}
	},
	"DELETE /admin/workspaces/{id}/members/{user_id}": func(x *env) request {
		who := x.register(x.t, x.ws, "newcomer", "viewer")
		return request{path: "/admin" + x.wsPath() + "/members/" + who.id, watch: "/admin" + x.wsPath()}
	},
	"POST /admin/users/{id}/reset-password": func(x *env) request {
		return get("/admin/users/" + x.register(x.t, x.ws, "newcomer", "viewer").id + "/reset-password")
	},
	"GET /admin/workspaces": func(x *env) request { return get("/admin/workspaces") },
	"GET /admin/audit":      func(x *env) request { return get("/admin/audit") },
	"GET /admin/system":     func(x *env) request { return get("/admin/system") },
	"GET /admin/settings":   func(x *env) request { return get("/admin/settings") },
	"PATCH /admin/settings": func(x *env) request {
		return request{path: "/admin/settings", body: obj{"registration": "closed"}, watch: "/admin/settings"}
	},
	"GET /admin/settings/providers": func(x *env) request { return get("/admin/settings/providers") },
	"PUT /admin/settings/providers/{provider}": func(x *env) request {
		x.t.Cleanup(func() { x.admin.send(x.t, "DELETE", "/admin/settings/providers/google", nil) })
		return request{
			path:  "/admin/settings/providers/google",
			body:  obj{"client_id": "matrix-google-id", "client_secret": "matrix-google-secret"},
			watch: "/admin/settings/providers",
		}
	},
	"DELETE /admin/settings/providers/{provider}": func(x *env) request {
		x.admin.object(x.t, "PUT", "/admin/settings/providers/github", obj{"client_id": "matrix-github-id", "client_secret": "matrix-github-secret"}, authProvider)
		return request{path: "/admin/settings/providers/github", watch: "/admin/settings/providers"}
	},
	"POST /admin/autoupdate/allow": func(x *env) request {
		return request{path: "/admin/autoupdate/allow", body: obj{"version": "2.4.3"}}
	},
	"POST /admin/autoupdate/install-now": func(x *env) request {
		return request{path: "/admin/autoupdate/install-now", body: obj{"version": "9.9.9"}}
	},
	"POST /admin/test-email": func(x *env) request { return get("/admin/test-email") },
	"GET /admin/webhooks":    func(x *env) request { x.webhook(); return get("/admin/webhooks") },
	"POST /admin/webhooks": func(x *env) request {
		return request{path: "/admin/webhooks", body: x.webhookBody(), watch: "/admin/webhooks"}
	},
	"PATCH /admin/webhooks/{id}": func(x *env) request {
		return request{path: "/admin/webhooks/" + x.webhook(), body: obj{"name": "Renamed"}, watch: "/admin/webhooks"}
	},
	"DELETE /admin/webhooks/{id}": func(x *env) request {
		return request{path: "/admin/webhooks/" + x.webhook(), watch: "/admin/webhooks"}
	},
	"GET /admin/webhooks/{id}/deliveries":     func(x *env) request { return get("/admin/webhooks/" + x.webhook() + "/deliveries") },
	"POST /admin/webhooks/{id}/rotate-secret": func(x *env) request { return get("/admin/webhooks/" + x.webhook() + "/rotate-secret") },
	"POST /admin/webhooks/{id}/test":          func(x *env) request { return get("/admin/webhooks/" + x.webhook() + "/test") },
	"POST /admin/deliveries/{id}/retry": func(x *env) request {
		id := x.webhook()
		x.admin.must(x.t, "PATCH", "/admin/webhooks/"+id, obj{"enabled": true})
		sent := x.admin.object(x.t, "POST", "/admin/webhooks/"+id+"/test", nil, "Delivery")
		return get("/admin/deliveries/" + str(sent, "id") + "/retry")
	},
}

const unknownID = "00000000-0000-7000-8000-000000000000"

func (w *world) newStatus(t *testing.T, p obj) string {
	t.Helper()
	return str(w.admin.object(t, "POST", "/projects/"+str(p, "id")+"/statuses",
		obj{"name": "Step " + letters(6), "category": "in_progress", "color": "blue", "icon": "circle"}, "Status"), "id")
}

func (w *world) newType(t *testing.T, p obj) string {
	t.Helper()
	return str(w.admin.object(t, "POST", "/projects/"+str(p, "id")+"/types",
		obj{"name": "Kind " + letters(6), "icon": "bug", "level": "standard"}, "IssueType"), "id")
}

func (w *world) newField(t *testing.T, p obj, kind string, options ...string) string {
	t.Helper()
	return str(w.admin.object(t, "POST", "/projects/"+str(p, "id")+"/fields",
		obj{"name": "Field " + letters(6), "type": kind, "options": append([]string{}, options...), "required": false}, "CustomField"), "id")
}

func (x *env) comments(path string, post bool) request {
	if post {
		return request{path: path + "/comments", body: obj{"body": "Hello"}, watch: path + "/comments"}
	}
	x.by.comment(x.t, path, "Hello")
	return get(path + "/comments")
}

// file returns the path of a new file and of the issue it belongs to.
func (x *env) file() (string, string) {
	issue := x.issuePath()
	f := x.by.object(x.t, "POST", issue+"/files", textFile("made-up text"), "File")
	return "/files/" + str(f, "id"), issue
}

// issueURL returns the ID of an address and the path of its issue.
var whichOne = obj{"body": "Which one?", "explanation": "Both fit", "options": []string{"Red", "Blue"}}

// question is one of the agent, on an issue that it has just taken.
func (w *world) question(t *testing.T) (issuePath, id string) {
	t.Helper()
	issuePath = "/issues/" + str(w.admin.issue(t, w.proj, nil), "id")
	agent := w.callers[agentKey]
	agent.must(t, "POST", issuePath+"/claim", nil)
	return issuePath, str(agent.object(t, "POST", issuePath+"/questions", whichOne, "Question"), "id")
}

// run is one of the agent, on an issue that it has just taken.
func (w *world) run(t *testing.T) (issuePath, id string) {
	t.Helper()
	issuePath, _ = w.question(t)
	return issuePath, str(w.admin.list(t, issuePath+"/runs", "AgentRun[]")[0], "id")
}

// usageOf is what a program says about a run.
func usageOf(run string, output int) obj {
	return obj{"session": strings.Repeat("0a", 32), "runs": []obj{{"id": run, "lines": []obj{
		{"model": "model-1", "helper": false, "input": 300, "cache_write": 40, "cache_read": 9000, "output": output}}}}}
}

// plan is one of the agent that waits for a person.
func (x *env) plan() string {
	x.t.Helper()
	path := "/issues/" + str(x.admin.issue(x.t, x.proj, nil), "id")
	agent := x.callers[agentKey]
	agent.must(x.t, "POST", path+"/claim", nil)
	return str(agent.object(x.t, "POST", path+"/questions", obj{"plan": "1. Look\n2. Repair"}, "Question"), "id")
}

// newAgent asks for something with a new agent of the administrator.
func (x *env) newAgent(what string, body any) request {
	x.t.Helper()
	member := x.admin.object(x.t, "POST", x.wsPath()+"/agents", obj{"name": "Helper"}, "Member")
	return request{path: "/agents/" + str(member, "user", "id") + "/" + what, body: body, watch: x.wsPath() + "/members"}
}

func (x *env) issueURL() (string, string) {
	issue := x.issuePath()
	return str(x.by.object(x.t, "POST", issue+"/urls", obj{"url": "https://example.com/doc", "title": "Doc"}, "IssueUrl"), "id"), issue
}

// apiKey returns the path of a new key that the caller could manage.
func (x *env) apiKey() string {
	body := obj{"name": "Short-lived", "scopes": []string{"read"}, "project_ids": []string{}}
	maker := x.callers[x.p]
	switch x.p {
	case readKey, noDeleteKey, hereKey, otherKey:
		maker = x.callers[owner]
	case agentKey:
		maker, body["user_id"] = x.admin, x.callers[agentKey].id
	case weakAgent:
		maker, body["user_id"] = x.callers[viewer], x.callers[weakAgent].id
	case signedOut, adminKey:
		maker = x.admin
	}
	return "/me/api-keys/" + str(maker.object(x.t, "POST", "/me/api-keys", body, "ApiKey & {token}"), "id")
}

func (x *env) standard() string {
	return x.make(x.wsPath()+"/standards", obj{"type_name": "Kind " + letters(6), "body": "## Why"}, "WorkspaceStandard")
}

func (x *env) pageRevision() string {
	page := x.by.page(x.t, x.proj, nil)
	return "/pages/" + str(page, "id") + "/revisions/" + str(page, "revision")
}

func (x *env) template() string {
	return x.make(x.wsPath()+"/templates", obj{"name": "Notes " + letters(6), "icon": "file", "body": "# Notes"}, "Template")
}

// ownProject makes a project for this request alone. A key that is limited to
// projects needs one for it.
func (x *env) ownProject(change obj) obj {
	x.t.Helper()
	who := []persona{x.p}
	if x.p == weakAgent { // What an agent may do also depends on its owner.
		who = append(who, viewer)
	}
	p := x.newProject(x.t, change, who...)
	if x.p == hereKey {
		x.caller = x.callers[owner].key(x.t, hereKey, obj{"scopes": allScopes, "project_ids": []string{str(p, "id")}})
	}
	return p
}

func (x *env) sprintProject() obj {
	return x.ownProject(obj{"visibility": "private", "sprints_enabled": true})
}

func (x *env) activeSprint(p obj) string {
	id := x.sprint(p)
	x.admin.must(x.t, "POST", "/sprints/"+id+"/start", obj{"start_date": "2030-01-07", "end_date": "2030-01-18"})
	return id
}

func (w *world) env(t *testing.T, p persona) *env {
	x := &env{world: w, t: t, p: p, by: w.admin}
	if p.writes() {
		x.by = w.callers[p]
	}
	return x
}

// TestDocumentIsCovered needs no server. It fails when docs/api.md and the
// table differ, and when an endpoint of the table has no test.
func TestDocumentIsCovered(t *testing.T) {
	doc, err := readDocument(documentPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.endpoints) < 100 || len(doc.shapes) < 20 {
		t.Fatalf("read only %d endpoints and %d types: the format of the document has changed", len(doc.endpoints), len(doc.shapes))
	}
	check, err := theChecker()
	if err != nil {
		t.Fatal(err)
	}
	tests := testNames(t)
	inDoc := map[string]bool{}
	for _, d := range doc.endpoints {
		inDoc[d.key()] = true
		e := findEndpoint(d.key())
		if e == nil {
			t.Errorf("docs/api.md:%d: %s has no test; add it to endpoints and cases", d.line, d.key())
			continue
		}
		// So must the type that a cell begins with.
		if name := typeInCell.FindString(d.answer); doc.shapes[name] != nil && e.answer != "" && !strings.Contains(e.answer, name) {
			t.Errorf("docs/api.md:%d: %s answers %s, the suite expects %s", d.line, d.key(), name, e.answer)
		}
		// Fields written into the table must be the ones the suite expects.
		written := inlineAnswer(d.answer)
		if written == nil || e.answer == "" || e.answer == file {
			continue
		}
		if s, err := parseShape(e.answer); err == nil && len(fieldNames(s)) > 0 && !slices.Equal(fieldNames(s), fieldNames(written)) {
			t.Errorf("docs/api.md:%d: %s answers %v, the suite expects %v", d.line, d.key(), fieldNames(written), fieldNames(s))
		}
	}
	seen := map[string]bool{}
	for _, e := range endpoints {
		if seen[e.key()] {
			t.Errorf("%s is in the table twice", e.key())
		}
		seen[e.key()] = true
		if !inDoc[e.key()] {
			t.Errorf("%s is in the table but not in docs/api.md", e.key())
		}
		if e.flow != "" && !tests[e.flow] {
			t.Errorf("%s: there is no test %s", e.key(), e.flow)
		}
		if cases[e.key()] == nil && (e.area != open || e.flow == "") {
			t.Errorf("%s has no case", e.key())
		}
		if e.answer == "" || e.answer == file {
			continue
		}
		s, err := parseShape(e.answer)
		if err != nil {
			t.Errorf("%s: answer %q: %v", e.key(), e.answer, err)
			continue
		}
		for _, f := range check.untyped("answer", s) {
			t.Errorf("%s: no type for %s", e.key(), f)
		}
	}
	for key := range cases {
		if !seen[key] {
			t.Errorf("case %s belongs to no endpoint of the table", key)
		}
	}
	for _, name := range doc.order {
		if strings.HasSuffix(name, "Input") {
			continue // sent, never received
		}
		for _, f := range check.untyped(name, doc.shapes[name]) {
			t.Errorf("no type for %s; add it to fieldTypes", f)
		}
	}
}

var typeInCell = regexp.MustCompile(`^[A-Z]\w+`)

// testNames lists the test functions of this folder.
func testNames(t *testing.T) map[string]bool {
	t.Helper()
	files, err := filepath.Glob("*_test.go")
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]bool{}
	for _, name := range files {
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range regexp.MustCompile(`(?m)^func (Test\w+)\(`).FindAllSubmatch(raw, -1) {
			out[string(m[1])] = true
		}
	}
	return out
}

// TestPermissions sends every endpoint as every caller. Allowed requests are
// also the success test of the endpoint: status and answer are checked.
func TestPermissions(t *testing.T) {
	t.Parallel()
	needServer(t)
	for _, e := range endpoints {
		t.Run(strings.ReplaceAll(e.key(), "/", "."), func(t *testing.T) {
			t.Parallel()
			w := getWorld(t)
			if e.flow != "" && !e.noSuccess {
				t.Log("success is tested by " + e.flow)
			}
			for _, p := range personas {
				want := expect(e, p)
				if e.flow != "" && want&allowed != 0 {
					continue
				}
				t.Run(string(p), func(t *testing.T) { w.try(t, e, p, want) })
			}
		})
	}
}

// lastUse is noted in the background some time after a call, also after a
// refused one. So is the sign of life of an agent on its issue. The programs
// of a member take their name, time and order from the last use too.
var lastUse = regexp.MustCompile(`"(last_(seen_at|used_at|used_ip|used_via|used_client|action|call)|agent_seen_at|connections)":(\{("(\\.|[^"\\])*"|[^"}])*\}|\[[^\]]*\]|"[^"]*"|\d+|null)`)

func (w *world) try(t *testing.T, e endpoint, p persona, want outcome) {
	x := w.env(t, p)
	req := cases[e.key()](x)
	if path, _, _ := strings.Cut(req.path, "?"); !matchesPath(e.path, path) {
		t.Fatalf("the case sends %s for %s", req.path, e.path)
	}
	var before []byte
	watched := req.watch != "" && want&allowed == 0
	if watched {
		before = w.admin.send(t, "GET", req.watch, nil).want(t, 200).body
	}
	caller := x.caller
	if caller == nil {
		caller = w.callers[p]
	}
	r := caller.send(t, e.method, req.path, req.body)
	code := ""
	if r.status >= 400 {
		code = str(r.errorBody(t), "code")
	}
	if p == agentKey && e.method == "POST" && e.path == "/issues/{issue}/agent/stop" {
		want = forbidden
	}
	if outcomeOf(r.status, code)&want == 0 {
		t.Errorf("%s: want %s, got %s", r.sent, want, r)
		return
	}
	if r.status < 300 {
		if r.want(t, e.status()); e.answer != "" && e.answer != file {
			r.decode(t, e.answer)
		}
		return
	}
	if watched {
		after := w.admin.send(t, "GET", req.watch, nil).want(t, 200).body
		if !bytes.Equal(lastUse.ReplaceAll(before, nil), lastUse.ReplaceAll(after, nil)) {
			t.Errorf("%s was refused but changed GET %s", r.sent, req.watch)
		}
	}
}

// TestUnknownIDs asks for things that do not exist, as someone who may do
// everything.
func TestUnknownIDs(t *testing.T) {
	t.Parallel()
	needServer(t)
	for _, e := range endpoints {
		names := params(e.path)
		if len(names) == 0 || slices.Contains(names, "provider") || cases[e.key()] == nil ||
			e.key() == "DELETE /me/notification-settings/workspaces/{id}" { // Nothing to delete is as good as deleted.
			continue
		}
		status, code := 404, "not_found"
		if strings.HasPrefix(e.path, "/invitations/{token}") {
			status, code = 410, "expired"
		}
		unknown := []string{unknownID}
		switch names[len(names)-1] {
		case "issue":
			if e.key() == "GET /issues/{issue}" {
				unknown = append(unknown, "ZZZZZ-999999")
			}
		case "n", "number":
			unknown = []string{"999999"}
		}
		// All parameters are unknown at first, then only the last one.
		for _, value := range unknown {
			t.Run(strings.ReplaceAll(e.key(), "/", ".")+" "+value, func(t *testing.T) {
				t.Parallel()
				w := getWorld(t)
				req := cases[e.key()](w.env(t, admin))
				real, query, hasQuery := strings.Cut(req.path, "?")
				all := make([]string, len(names))
				for i := range all {
					all[i] = unknownID
				}
				all[len(all)-1] = value
				tries := []string{fill(e.path, all...)}
				if len(names) > 1 && e.method != "PUT" {
					tries = append(tries, real[:strings.LastIndex(real, "/")+1]+value)
				}
				for _, path := range tries {
					if hasQuery {
						path += "?" + query
					}
					w.admin.send(t, e.method, path, req.body).refused(t, status, code)
				}
			})
		}
	}
}
