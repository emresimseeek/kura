package contract

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// tools is a program that uses the MCP server with the key of a caller.
type tools struct {
	*mcp.ClientSession
	name   string
	called map[string]bool
}

type bearer struct{ token, ip string }

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	r.Header.Set("X-Forwarded-For", b.ip)
	return http.DefaultTransport.RoundTrip(r)
}

// ways are the two ways to reach the tools: /mcp and the program kura mcp.
var ways = map[string]func(t *testing.T, c *client) mcp.Transport{
	"http": func(t *testing.T, c *client) mcp.Transport {
		return &mcp.StreamableClientTransport{Endpoint: c.srv.url + "/mcp", HTTPClient: &http.Client{Transport: bearer{c.token, c.ip}}}
	},
	"stdio": func(t *testing.T, c *client) mcp.Transport {
		bin, err := kuraBinary()
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(bin, "mcp")
		cmd.Dir = t.TempDir()
		cmd.Env = []string{"KURA_URL=" + c.srv.url, "KURA_API_KEY=" + c.token}
		return &mcp.CommandTransport{Command: cmd}
	},
}

func (c *client) tools(t *testing.T, way string) *tools {
	t.Helper()
	return c.toolsOf(t, way, "contract")
}

// toolsOf connects as a program of that name.
func (c *client) toolsOf(t *testing.T, way, program string) *tools {
	t.Helper()
	session, err := mcp.NewClient(&mcp.Implementation{Name: program, Version: "1"}, nil).Connect(t.Context(), ways[way](t, c), nil)
	if err != nil {
		t.Fatalf("connecting over %s as %s: %v", way, c.name, err)
	}
	t.Cleanup(func() { session.Close() })
	return &tools{session, c.name, map[string]bool{}}
}

func (m *tools) names(t *testing.T) []string {
	t.Helper()
	list, err := m.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, tool := range list.Tools {
		if out = append(out, tool.Name); tool.Description == "" || tool.InputSchema == nil {
			t.Errorf("%s has no description or no input schema", tool.Name)
		}
	}
	return out
}

func (m *tools) send(t *testing.T, tool string, args obj) (string, bool) {
	t.Helper()
	m.called[tool] = true
	res, err := m.CallTool(t.Context(), &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		t.Fatalf("%s as %s: %v", tool, m.name, err)
	}
	text := ""
	for _, part := range res.Content {
		if p, ok := part.(*mcp.TextContent); ok {
			text += p.Text
		}
	}
	return text, !res.IsError
}

// use calls a tool that must succeed.
func (m *tools) use(t *testing.T, tool string, args obj) obj {
	t.Helper()
	text, ok := m.send(t, tool, args)
	if !ok {
		t.Fatalf("%s as %s: %s", tool, m.name, text)
	}
	var out obj
	d := json.NewDecoder(strings.NewReader(text))
	d.UseNumber()
	if err := d.Decode(&out); err != nil {
		t.Fatalf("%s: the result is not a JSON object: %v", tool, err)
	}
	return out
}

func (m *tools) refused(t *testing.T, code, tool string, args obj) string {
	t.Helper()
	text, ok := m.send(t, tool, args)
	if ok || !strings.HasPrefix(text, code+": ") {
		t.Errorf("%s as %s: want %s, got success %v with %.300s", tool, m.name, code, ok, text)
	}
	return text
}

// documentedTools reads the tools out of both documents.
func documentedTools(t *testing.T) []string {
	t.Helper()
	var out []string
	for path, section := range map[string]string{"../../docs/agents.md": "### Tools", "../../docs/api.md": "## MCP tools"} {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		_, text, found := bytes.Cut(raw, []byte("\n"+section+"\n"))
		if !found {
			t.Fatalf("%s has no section %q", path, section)
		}
		for line := range strings.Lines(string(text)) {
			if strings.HasPrefix(line, "#") || strings.HasPrefix(line, "- ") {
				break
			}
			cells := strings.Split(line, "|")
			if len(cells) < 4 {
				continue
			}
			cell := cells[1]
			if section == "### Tools" {
				cell = cells[2]
			}
			for _, m := range regexp.MustCompile("`([a-z_]+)`").FindAllStringSubmatch(cell, -1) {
				if !slices.Contains(out, m[1]) {
					out = append(out, m[1])
				}
			}
		}
	}
	return out
}

func TestTools(t *testing.T) {
	t.Parallel()
	needServer(t)
	for way := range ways {
		t.Run(way, func(t *testing.T) {
			t.Parallel()
			getWorld(t).everyTool(t, way)
		})
	}
}

// everyTool uses every tool at least once and looks at the results through the
// HTTP API.
func (w *world) everyTool(t *testing.T, way string) {
	boss := w.register(t, w.ws, "person", "admin") // In one workspace, so that no tool has to ask which.
	m := boss.key(t, "tools of the owner", obj{"scopes": allScopes}).tools(t, way)
	names := m.names(t)
	if slices.Contains(names, "report_to_kura") {
		t.Fatal("report_to_kura should not be listed while reporting is off")
	}
	sameSet(t, "tools (reports off)", append(slices.Clone(names), "report_to_kura"), documentedTools(t))
	w.admin.object(t, "PATCH", "/admin/settings", obj{"reports_project_id": str(w.proj, "id")}, settings)
	t.Cleanup(func() { w.admin.send(t, "PATCH", "/admin/settings", obj{"reports_project_id": ""}) })
	mReports := boss.key(t, "tools with reports", obj{"scopes": allScopes}).tools(t, way)
	names = mReports.names(t)
	sameSet(t, "tools", names, documentedTools(t))
	id := func(o obj) string { return str(o, "id") }

	me := m.use(t, "whoami", nil)
	same(t, "whoami", []any{me["id"], me["scopes"]}, []any{boss.id, allScopes})
	same(t, "workspaces", pluck(objects(m.use(t, "list_workspaces", nil)["workspaces"]), "id"), []string{w.ws})
	if find(objects(m.use(t, "list_workspace_members", obj{"workspace": "Example"})["members"]), "user_id", w.callers[member].id) == nil {
		t.Error("list_workspace_members lacks a member")
	}
	key := letters(6)
	p := m.use(t, "create_project", obj{"name": "Tools " + key, "key": key})
	m.use(t, "update_project", obj{"project": key, "description": "Made with tools", "agents_lead_watch": false, "team_idle_hold": obj{"reason": "Waiting for approval", "until": time.Now().UTC().Add(24 * time.Hour).Format(time.RFC3339)}})
	m.refused(t, "invalid", "update_project", obj{"project": key, "team_idle_hold": obj{"reason": "Missing until", "until": ""}})
	m.use(t, "update_project", obj{"project": key, "team_idle_hold": obj{"reason": "", "until": ""}})
	gotProj := m.use(t, "get_project", obj{"project": key})
	same(t, "description", gotProj["description"], "Made with tools")
	same(t, "lead_watch", gotProj["agents"].(obj)["lead_watch"], false)
	if find(objects(m.use(t, "list_projects", nil)["projects"]), "key", key) == nil {
		t.Error("list_projects lacks the new project")
	}
	boss.must(t, "PATCH", "/projects/"+id(p), obj{"sprints_enabled": true})

	// Tasks.
	one := m.use(t, "create_task", obj{"project": key, "title": "First", "description": "Text", "priority": "high", "assignee": "me", "recurrence": "2w", "due_date": "2031-01-01"})
	two := m.use(t, "create_task", obj{"project": "Tools " + key, "title": "Second"})
	ref := str(one, "key")
	m.use(t, "update_task", obj{"task_id": ref, "title": "First again", "revision": one["revision"]})
	m.refused(t, "stale", "update_task", obj{"task_id": ref, "title": "From an old copy", "revision": one["revision"]})
	m.use(t, "update_task_status", obj{"task_id": ref, "status": "in progress"})
	// Keys are noted for agents only. A person can work without one.
	held, _ := m.use(t, "claim_task", obj{"task_id": ref})["already_held"].(obj)
	same(t, "a task that the person has", []any{str(held, "since") != "", held["key"], held["this_key"]}, []any{true, nil, false})
	// This is a key of a person. TestQuestion and internal/mcp cover what an agent can do.
	m.refused(t, "forbidden", "ask_question", obj{"task_id": ref, "question": "Which one?", "options": []string{"Red", "Blue"}})
	m.use(t, "update_task_assignee", obj{"task_id": ref, "assignee": w.callers[member].id})
	m.refused(t, "held", "claim_task", obj{"task_id": ref})
	got := boss.getIssue(t, ref)
	same(t, "the task", []any{got["title"], got["assignee_id"], got["due_date"], got["recurrence"], got["priority"]}, []any{"First again", w.callers[member].id, "2031-01-01", "2w", "high"})
	same(t, "get_task", m.use(t, "get_task", obj{"task_id": id(one)})["key"], ref)
	m.use(t, "update_task", obj{"task_id": ref, "handover": obj{"done": "Half", "where": "branch x"}})
	same(t, "handover", m.use(t, "get_task", obj{"task_id": ref, "include": []string{"handover"}})["handover"].(obj)["where"], "branch x")
	copied := m.use(t, "duplicate_task", obj{"task_id": ref, "title": "Copy"})
	m.use(t, "move_task", obj{"task_id": str(copied, "key"), "after_task_id": ""})
	list := m.use(t, "list_tasks", obj{"project": key, "sort": "rank"})
	same(t, "list_tasks", []any{pluck(objects(list["tasks"]), "title"), list["total"]}, []any{[]string{"Copy", "First again", "Second"}, 3})
	same(t, "no_due_date", pluck(objects(m.use(t, "list_tasks", obj{"project": key, "no_due_date": true})["tasks"]), "title"), []string{"Second"})

	// Relations, links and labels.
	m.use(t, "create_task_relation", obj{"task_id": ref, "relation": "blocks", "target_task_id": str(two, "key")})
	relations := m.use(t, "get_task_relations", obj{"task_id": str(two, "key")})
	raw, _ := json.Marshal(relations)
	if !strings.Contains(string(raw), "blocked_by") || !strings.Contains(string(raw), ref) {
		t.Errorf("get_task_relations: %s", raw)
	}
	link := str(objects(boss.getIssue(t, id(two))["links"])[0], "id")
	m.use(t, "delete_task_relation", obj{"relation_id": link})
	same(t, "blocked", boss.getIssue(t, id(two))["blocked"], false)
	m.use(t, "add_task_link", obj{"task_id": ref, "url": "https://code.example.com/pull/7", "kind": "pull_request"})
	pull := id(objects(m.use(t, "get_task", obj{"task_id": ref})["urls"])[0])
	m.use(t, "update_task_link", obj{"link_id": pull, "state": "merged"})
	same(t, "pull_request_state", boss.getIssue(t, ref)["pull_request_state"], "merged")
	again := m.use(t, "add_task_link", obj{"task_id": ref, "url": "https://www.code.example.com/pull/7/files/", "title": "Renamed PR"})
	same(t, "same task link updated", []any{id(again), str(again, "title"), str(again, "state"), len(objects(m.use(t, "get_task", obj{"task_id": ref})["urls"]))}, []any{pull, "Renamed PR", "merged", 1})
	m.use(t, "delete_task_link", obj{"link_id": pull})
	label := "tool " + letters(6)
	m.use(t, "create_label", obj{"name": label, "color": "teal"})
	m.use(t, "attach_label_to_task", obj{"task_id": ref, "label": label})
	same(t, "labels of the task", m.use(t, "get_task", obj{"task_id": ref})["labels"], []string{label})
	m.use(t, "detach_label_from_task", obj{"task_id": ref, "label": label})
	m.use(t, "delete_label", obj{"label": label})
	if find(objects(m.use(t, "list_workspace_labels", nil)["labels"]), "name", label) != nil {
		t.Error("the label is still there")
	}

	// Comments and time.
	m.use(t, "create_task_comment", obj{"task_id": ref, "body": "Started"})
	comment := id(objects(m.use(t, "list_task_comments", obj{"task_id": ref})["comments"])[0])
	m.use(t, "update_task_comment", obj{"comment_id": comment, "body": "Finished"})
	same(t, "comment", boss.list(t, issuePath(one)+"/comments", "Comment[]")[0]["body"], "Finished")
	m.use(t, "create_task_comment", obj{"task_id": ref, "body": "Later"})
	same(t, "comments desc", objects(m.use(t, "list_task_comments", obj{"task_id": ref, "order": "desc"})["comments"])[0]["body"], "Later")
	m.refused(t, "invalid", "list_task_comments", obj{"task_id": ref, "order": "sideways"})
	m.refused(t, "invalid", "list_task_comments", obj{"task_id": ref, "since": "nope"})
	same(t, "activity_since past", num(m.use(t, "list_tasks", obj{"project": key, "activity_since": "2020-01-01T00:00:00Z"}), "total"), 3)
	same(t, "activity_since future", num(m.use(t, "list_tasks", obj{"project": key, "activity_since": "2099-01-01T00:00:00Z"}), "total"), 0)
	m.refused(t, "invalid", "list_tasks", obj{"project": key, "activity_since": "nope"})
	same(t, "api activity_since past", num(boss.object(t, "GET", "/workspaces/"+w.ws+"/issues?project_id="+id(p)+"&activity_since=1", nil, issueList), "total"), 3)
	same(t, "api activity_since future", num(boss.object(t, "GET", "/workspaces/"+w.ws+"/issues?project_id="+id(p)+"&activity_since=4102444800000", nil, issueList), "total"), 0)
	boss.send(t, "GET", "/workspaces/"+w.ws+"/issues?activity_since=nope", nil).refused(t, 422, "invalid")
	outlined := objects(m.use(t, "list_tasks", obj{"project": key, "outline": true})["tasks"])
	same(t, "outline unassigned", len(find(outlined, "title", "Second")), 3)
	same(t, "outline assigned", len(find(outlined, "title", "First again")), 4)
	m.use(t, "delete_task_comment", obj{"comment_id": comment})
	m.use(t, "create_time_entry", obj{"task_id": ref, "minutes": 30})
	entry := id(objects(m.use(t, "list_task_time_entries", obj{"task_id": ref})["time_entries"])[0])
	m.use(t, "update_time_entry", obj{"time_entry_id": entry, "minutes": 45})
	same(t, "seconds", num(boss.getIssue(t, ref), "seconds_spent"), 45*60)

	// Sprints.
	m.use(t, "create_sprint", obj{"project": key, "name": "One", "start_date": "2031-01-01", "end_date": "2031-01-14"})
	m.use(t, "create_sprint", obj{"project": key, "name": "Two"})
	m.use(t, "update_task", obj{"task_id": ref, "sprint": "One"})
	m.use(t, "start_sprint", obj{"project": key, "sprint": "One"})
	m.use(t, "close_sprint", obj{"project": key, "sprint": "active", "move_open_to": "Two"})
	sprints := objects(m.use(t, "list_sprints", obj{"project": key})["sprints"])
	same(t, "sprints", []any{str(find(sprints, "name", "One"), "state"), num(find(sprints, "name", "Two"), "task_count")}, []any{"closed", 1})

	m.use(t, "update_sprint", obj{"project": key, "sprint": "Two", "goal": "Ship it"})
	same(t, "burndown", m.use(t, "get_sprint_report", obj{"project": key, "sprint": "Two"})["sprint"].(obj)["goal"], "Ship it")
	same(t, "velocity", len(objects(m.use(t, "get_sprint_report", obj{"project": key})["velocity"])), 1)
	same(t, "usage valid_from_version", str(m.use(t, "get_usage_report", obj{"project": key}), "valid_from_version"), "2.5.4")
	m.refused(t, "invalid", "get_usage_report", obj{"project": key, "since": "2026-12-30", "until": "2026-12-29"})

	// Import from Jira. TestJiraImportLifecycleContract covers what it does with one.
	m.use(t, "jira_import", obj{"do": "progress"})
	m.refused(t, "invalid", "jira_import", obj{"do": "report"})

	// Releases.
	m.use(t, "save_release", obj{"project": key, "name": "1.0", "add_tasks": []string{ref}})
	same(t, "releases", pluck(objects(m.use(t, "list_releases", obj{"project": key})["releases"]), "name"), []string{"1.0"})
	same(t, "tasks of the release", pluck(objects(m.use(t, "get_release", obj{"project": key, "release": "1.0"})["tasks"]), "key"), []string{ref})
	shipped := m.use(t, "publish_release", obj{"project": key, "release": "1.0", "add_tasks": []string{str(two, "key")}})
	same(t, "a published release", []any{shipped["state"], shipped["published"], num(shipped, "task_count")}, []any{"released", true, 2})

	// Wiki.
	page := m.use(t, "create_page", obj{"project": key, "title": "Handbook", "body": "About zebras"})
	below := m.use(t, "create_page", obj{"title": "Below", "parent_page_id": page["id"]})
	shallow := m.use(t, "list_pages", obj{"project": key, "depth": 1})
	shallowPages := objects(objects(shallow["wikis"])[0]["pages"])
	same(t, "list_pages depth 1", []any{num(shallow, "total"), len(shallowPages), num(shallowPages[0], "more_children"), strings.Contains(str(shallow, "cut"), "1 deeper page")}, []any{1, 1, 1, true})
	branch := m.use(t, "list_pages", obj{"parent_page_id": page["id"]})
	same(t, "list_pages branch", []any{num(branch, "total"), pluck(objects(objects(branch["wikis"])[0]["pages"]), "title")}, []any{1, []string{"Below"}})
	m.refused(t, "invalid", "list_pages", obj{"project": key, "depth": -1})
	cutMembers := m.use(t, "list_workspace_members", obj{"workspace": "Example", "limit": 1})
	same(t, "list_workspace_members cut", []any{len(objects(cutMembers["members"])), num(cutMembers, "total") > 1, strings.Contains(str(cutMembers, "cut"), "offset 1")}, []any{1, true, true})
	m.use(t, "update_page", obj{"page_id": page["id"], "body": "About giraffes", "revision": page["revision"]})
	m.use(t, "move_page", obj{"page_id": below["id"], "parent_page_id": "", "after_page_id": ""})
	m.use(t, "link_page_to_task", obj{"page_id": page["id"], "task_id": ref})
	same(t, "page", []any{m.use(t, "get_page", obj{"page_id": page["id"]})["body"], str(objects(boss.getPage(t, id(page))["issues"])[0], "id")}, []any{"About giraffes", one["id"]})
	raw, _ = json.Marshal(m.use(t, "list_pages", obj{"project": key}))
	if strings.Index(string(raw), "Below") > strings.Index(string(raw), "Handbook") {
		t.Errorf("the moved page is not the first: %s", raw)
	}
	m.use(t, "create_page_comment", obj{"page_id": page["id"], "body": "Good"})
	same(t, "comments of a page", len(objects(m.use(t, "list_page_comments", obj{"page_id": page["id"]})["comments"])), 1)
	m.refused(t, "invalid", "list_page_comments", obj{"page_id": page["id"], "order": "sideways"})

	versions := objects(m.use(t, "list_page_versions", obj{"page_id": page["id"]})["versions"])
	same(t, "the first version", m.use(t, "list_page_versions", obj{"page_id": page["id"], "revision": versions[len(versions)-1]["revision"]})["body"], "About zebras")
	template := m.use(t, "save_page_template", obj{"project": key, "name": "Meeting", "body": "## Decisions\n"})
	m.use(t, "delete_item", obj{"kind": "page", "id": below["id"]})
	// Other tests of this workspace delete pages too. The last deleted one is first.
	if trash := pluck(objects(m.use(t, "list_trash", nil)["pages"]), "id"); !slices.Contains(trash, id(below)) {
		t.Errorf("the trash lacks the deleted page %s: %v", id(below), trash)
	}
	m.use(t, "restore_item", obj{"page_id": below["id"]})
	for kind, item := range map[string]obj{"page_template": template, "time_entry": {"id": entry}, "release": shipped, "sprint": find(sprints, "name", "Two")} {
		m.use(t, "delete_item", obj{"kind": kind, "id": item["id"]})
	}

	// The rest.
	same(t, "update_tasks", num(m.use(t, "update_tasks", obj{"task_ids": []any{ref, two["key"]}, "priority": "low"}), "changed"), 2)
	labelID := id(m.use(t, "create_label", obj{"name": label}))
	m.use(t, "update_label", obj{"label": label, "color": "red"})
	m.use(t, "save_filter", obj{"project": key, "name": "Low", "query": obj{"priority": "low"}})
	same(t, "filters", pluck(objects(m.use(t, "list_filters", obj{"project": key})["filters"]), "name"), []string{"Low"})
	same(t, "tasks of the filter", num(m.use(t, "list_tasks", obj{"filter": "Low"}), "total"), 2)
	rule := obj{"name": "Low ones", "enabled": true, "trigger": obj{"on": "issue.changed", "field": "status_id", "to": []any{"Done"}}, "condition": obj{"label": label}, "actions": []any{obj{"do": "comment", "text": "{{key}} is done"}}}
	same(t, "a trial of a rule", num(m.use(t, "save_automation", obj{"project": key, "rule": rule, "try": true}), "runs"), 0)
	same(t, "condition of a rule", m.use(t, "save_automation", obj{"project": key, "rule": rule})["condition"], obj{"label_id": labelID})
	same(t, "rules", pluck(objects(m.use(t, "list_automations", obj{"project": key})["automations"]), "name"), []string{"Low ones"})
	m.refused(t, "invalid", "save_automation", obj{"project": key, "automation": "Low ones", "rule": obj{"colour": "red"}})
	badKey := m.refused(t, "invalid", "save_filter", obj{"project": key, "name": "Bad", "query": obj{"bogus": "x"}})
	for _, want := range []string{"label_id", "field.<id>", "aliases:", "label"} {
		if !strings.Contains(badKey, want) {
			t.Errorf("save_filter unknown key refusal %q missing %q", badKey, want)
		}
	}
	named := m.use(t, "save_filter", obj{"project": key, "name": "Labelled", "query": obj{"label": label, "assignee": "me"}})
	same(t, "filter query resolved", named["query"], obj{"label_id": labelID, "assignee_id": "me"})
	if len(objects(m.use(t, "list_activity", obj{"project": key, "limit": 5})["activity"])) != 5 {
		t.Error("list_activity does not have five entries")
	}
	since := m.use(t, "list_activity", obj{"project": key, "since": m.use(t, "whoami", nil)["today"]})
	report := objects(since["projects"])[0]
	same(t, "the report", []any{report["project"], num(report["counts"].(obj), "new") >= 2, report["released"]}, []any{key + " Tools " + key, true, nil})
	m.use(t, "watch", obj{"page_id": page["id"], "stop": true})
	same(t, "watching", boss.getPage(t, id(page))["watching"], false)
	short := m.use(t, "short_link", obj{"path": ref})
	same(t, "short link URL", strings.HasPrefix(str(short, "url"), w.srv.url+"/s/"), true)
	same(t, "short link code length", len(str(short, "code")), 7)
	m.refused(t, "invalid", "short_link", obj{"path": "https://evil.example"})
	m.refused(t, "not_found", "get_file", obj{"file": "/api/v1/files/none"})
	m.use(t, "prepare_upload", obj{"task_id": ref, "name": "note.txt", "size": 5})
	found := objects(m.use(t, "search", obj{"query": "giraffes", "project": key})["results"])[0]
	same(t, "search", []any{found["page_id"], found["id"], found["project_id"]}, []any{page["id"], nil, nil})
	w.callers[wsAdmin].must(t, "PATCH", issuePath(two), obj{"assignee_id": boss.id})
	news := objects(m.use(t, "list_notifications", obj{"kind": "assigned"})["notifications"])
	same(t, "newest notification", str(news[0], "key"), two["key"])
	badKind := m.refused(t, "invalid", "list_notifications", obj{"kind": "nope"})
	for _, want := range []string{"agent.messaged", "assigned", "commented", "due", "mentioned", "question.answered", "status"} {
		if !strings.Contains(badKind, want) {
			t.Errorf("list_notifications unknown kind refusal %q missing %q", badKind, want)
		}
	}
	m.refused(t, "session_required", "mark_notifications_read", obj{"all": true})
	m.refused(t, "forbidden", "order_builds", obj{"project": key, "task_ids": []string{}})
	m.refused(t, "forbidden", "propose_agent", obj{"project": key, "role": "Helper", "program": "codex"})
	m.use(t, "team_status", obj{"project": key})
	m.use(t, "list_conversations", obj{"tab": "you"})
	if badTab := m.refused(t, "invalid", "list_conversations", obj{"tab": "nope"}); !strings.Contains(badTab, "admins of the workspace") {
		t.Errorf("list_conversations unknown tab refusal %q should note all is admin-only", badTab)
	}
	same(t, "open paths", m.use(t, "open_paths", obj{"project": key})["total_files"], 0)
	unmatched := m.use(t, "open_paths", obj{"project": key, "paths": []string{"go.sum"}})
	same(t, "open paths ignored total", unmatched["total_files"], 0)
	same(t, "open paths ignored count", len(objects(unmatched["unmatched"])), 1)
	m.refused(t, "forbidden", "answer_question", obj{"task_id": ref, "answer": "Yes"})
	m.refused(t, "forbidden", "decide_plan", obj{"task_id": ref, "decision": "approve"})
	m.refused(t, "forbidden", "message_agent", obj{"to": "agent", "task": ref, "text": "Hello"})
	m.refused(t, "not_found", "get_job_summary", obj{"task_id": ref, "job_id": "00000000-0000-0000-0000-000000000000"})
	m.refused(t, "session_required", "stop_agent_job", obj{"task_id": ref})
	same(t, "standards", m.use(t, "get_project_standards", obj{"project": key})["enabled"], false)
	activity := objects(m.use(t, "list_task_activity", obj{"task_id": ref})["activity"])
	same(t, "oldest activity", []any{activity[len(activity)-1]["kind"], activity[len(activity)-1]["via"]}, []any{"issue.created", "mcp"})
	same(t, "via in the history", boss.list(t, issuePath(one)+"/history?limit=1", "Event[]")[0]["via"], "mcp")
	m.use(t, "delete_task", obj{"task_id": ref})
	if boss.getIssue(t, id(one))["deleted_at"] == nil {
		t.Error("delete_task did not move the task to the trash")
	}

	m.refused(t, "not_found", "get_task", obj{"task_id": "ZZZZZ-1"})
	m.refused(t, "invalid", "create_task", obj{"project": key, "title": ""})
	rep := mReports.use(t, "report_to_kura", obj{"kind": "missing", "title": "MCP wish", "body": "Please add"})
	same(t, "report_to_kura code", rep["code"], "R-1")
	same(t, "report_to_kura list", len(objects(mReports.use(t, "report_to_kura", obj{})["reports"])), 1)
	m.called["report_to_kura"] = true
	for _, name := range names {
		if !m.called[name] {
			t.Errorf("%s was not used", name)
		}
	}
}

func TestToolsAccess(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	issue := w.admin.issue(t, w.proj, nil)
	ref := obj{"task_id": issue["id"]}
	change := with(ref, obj{"title": "Changed " + letters(4)})
	for _, p := range []persona{hereKey, agentKey, weakAgent} {
		m := w.callers[p].tools(t, "http")
		if p == weakAgent {
			m.use(t, "get_task", ref)
			m.refused(t, "forbidden", "update_task", change)
			m.refused(t, "forbidden", "create_task_comment", with(ref, obj{"body": "x"}))
			m.refused(t, "forbidden", "jira_import", obj{"do": "progress", "workspace": w.ws})
		} else {
			m.use(t, "get_task", ref)
			m.use(t, "update_task", change)
		}
	}
	same(t, "whoami of an agent", w.callers[agentKey].tools(t, "http").use(t, "whoami", nil)["kind"], "agent")

	// Two programs share a key and are told apart behind kura mcp.
	agent := str(w.admin.object(t, "POST", "/workspaces/"+w.ws+"/agents", obj{"name": "Shared " + letters(4)}, "Member"), "user", "id")
	key := w.admin.key(t, "shared key", obj{"user_id": agent})
	codexTool, openCodeTool := key.toolsOf(t, "stdio", "codex-mcp-client"), key.toolsOf(t, "stdio", "opencode")
	same(t, "reading before writing", openCodeTool.use(t, "whoami", nil)["id"], agent)
	codexTool.use(t, "mark_notifications_read", obj{"all": true})
	openCodeTool.use(t, "mark_notifications_read", obj{"all": true})
	first, second := codexTool.use(t, "whoami", nil), openCodeTool.use(t, "whoami", nil)
	same(t, "the first program", first["id"], agent)
	// In a workspace that already has an "OpenCode", the name says whose it is.
	name, _, _ := strings.Cut(str(second, "name"), " · ")
	same(t, "the second program", []any{name, second["agent"], second["id"] != agent}, []any{"OpenCode", first["name"], true})

	// Without a key, with a wrong one and with a session there is no way in.
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	for name, header := range map[string]http.Header{"no key": {}, "wrong key": {"Authorization": {"Bearer kura_madeup"}},
		"session": {"Cookie": {w.callers[member].cookie.String()}, "Origin": {w.srv.url}}} {
		req, _ := http.NewRequest("POST", w.srv.url+"/mcp", strings.NewReader(body))
		req.Header = header
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		resp, err := httpClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 401 {
			t.Errorf("/mcp with %s: want 401, got %d", name, resp.StatusCode)
		}
	}
	bin, _ := kuraBinary()
	cmd := exec.Command(bin, "mcp")
	cmd.Env = []string{"KURA_URL=" + w.srv.url, "KURA_API_KEY=kura_madeup"}
	if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), "KURA_API_KEY") {
		t.Errorf("kura mcp with a wrong key: want an error that names KURA_API_KEY, got %v: %s", err, out)
	}
}

func TestMarkNotificationsRead(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	p := w.newProject(t, nil)
	agentOne := str(w.admin.object(t, "POST", "/workspaces/"+w.ws+"/agents", obj{"name": "Bot One " + letters(4)}, "Member"), "user", "id")
	agentTwo := str(w.admin.object(t, "POST", "/workspaces/"+w.ws+"/agents", obj{"name": "Bot Two " + letters(4)}, "Member"), "user", "id")
	oneWrite := w.admin.key(t, "bot1-write", obj{"user_id": agentOne, "scopes": []string{"read", "write"}})
	twoWrite := w.admin.key(t, "bot2-write", obj{"user_id": agentTwo, "scopes": []string{"read", "write"}})

	w.admin.issue(t, p, obj{"assignee_id": agentOne})
	w.admin.issue(t, p, obj{"assignee_id": agentTwo})
	w.callers[member].issue(t, p, obj{"assignee_id": w.admin.id})
	notifShape := answerOf("GET /me/notifications")
	otherID := str(objects(twoWrite.object(t, "GET", "/me/notifications", nil, notifShape)["items"])[0], "id")
	adminID := str(objects(w.admin.object(t, "GET", "/me/notifications", nil, notifShape)["items"])[0], "id")

	// Passing other agent's and admin's IDs or all: true leaves them untouched.
	m := oneWrite.tools(t, "http")
	m.use(t, "mark_notifications_read", obj{"ids": []string{otherID, adminID}})
	if num(twoWrite.object(t, "GET", "/me/notifications", nil, notifShape), "unread") == 0 {
		t.Error("agent marked another agent's notification read")
	}
	if num(w.admin.object(t, "GET", "/me/notifications", nil, notifShape), "unread") == 0 {
		t.Error("agent marked a person's notification read")
	}
	m.use(t, "mark_notifications_read", obj{"all": true})
	if num(twoWrite.object(t, "GET", "/me/notifications", nil, notifShape), "unread") == 0 {
		t.Error("all: true marked another agent's notification read")
	}
	if num(w.admin.object(t, "GET", "/me/notifications", nil, notifShape), "unread") == 0 {
		t.Error("all: true marked a person's notification read")
	}
}
