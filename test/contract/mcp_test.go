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
	m.use(t, "update_project", obj{"project": key, "description": "Made with tools"})
	same(t, "description", m.use(t, "get_project", obj{"project": key})["description"], "Made with tools")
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
	bot := w.callers[agentKey].tools(t, way)
	taken := obj{"task_id": w.admin.issue(t, w.proj, nil)["key"]}
	same(t, "a claim", bot.use(t, "claim_task", taken)["already_held"], nil)
	held, _ = bot.use(t, "claim_task", taken)["already_held"].(obj)
	same(t, "a task that the agent has", []any{held["key"], held["this_key"]}, []any{string(agentKey), true})
	// This is a key of a person. TestQuestion and TestPlanOfAgent have what an agent can do.
	m.refused(t, "forbidden", "ask_question", obj{"task_id": ref, "question": "Which one?", "options": []string{"Red", "Blue"}})
	m.use(t, "update_task_assignee", obj{"task_id": ref, "assignee": w.callers[member].id})
	m.refused(t, "held", "claim_task", obj{"task_id": ref})
	m.use(t, "update_task_due_date", obj{"task_id": ref, "due_date": "2031-02-02"})
	got := boss.getIssue(t, ref)
	same(t, "the task", []any{got["title"], got["assignee_id"], got["due_date"], got["recurrence"], got["priority"]}, []any{"First again", w.callers[member].id, "2031-02-02", "2w", "high"})
	same(t, "get_task", m.use(t, "get_task", obj{"task_id": id(one)})["key"], ref)
	m.use(t, "update_task", obj{"task_id": ref, "handover": obj{"done": "Half", "where": "branch x"}})
	same(t, "handover", m.use(t, "get_task", obj{"task_id": ref, "include": []string{"handover"}})["handover"].(obj)["where"], "branch x")
	// update_task_due_date above and this one are not in the list any more.
	same(t, "get_task_by_ticket_id", m.use(t, "get_task_by_ticket_id", obj{"ticket_id": ref})["id"], one["id"])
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

	// Releases.
	m.use(t, "save_release", obj{"project": key, "name": "1.0", "add_tasks": []string{ref}})
	same(t, "releases", pluck(objects(m.use(t, "list_releases", obj{"project": key})["releases"]), "name"), []string{"1.0"})
	same(t, "tasks of the release", pluck(objects(m.use(t, "get_release", obj{"project": key, "release": "1.0"})["tasks"]), "key"), []string{ref})
	shipped := m.use(t, "publish_release", obj{"project": key, "release": "1.0", "add_tasks": []string{str(two, "key")}})
	same(t, "a published release", []any{shipped["state"], shipped["published"], num(shipped, "task_count")}, []any{"released", true, 2})
	same(t, "publishing again", m.use(t, "publish_release", obj{"project": key, "release": "1.0"})["published"], false)

	// Wiki.
	page := m.use(t, "create_page", obj{"project": key, "title": "Handbook", "body": "About zebras"})
	below := m.use(t, "create_page", obj{"title": "Below", "parent_page_id": page["id"]})
	m.use(t, "update_page", obj{"page_id": page["id"], "body": "About giraffes", "revision": page["revision"]})
	m.use(t, "move_page", obj{"page_id": below["id"], "parent_page_id": "", "after_page_id": ""})
	m.use(t, "link_page_to_task", obj{"page_id": page["id"], "task_id": ref})
	same(t, "page", []any{m.use(t, "get_page", obj{"page_id": page["id"]})["body"], str(objects(boss.getPage(t, id(page))["issues"])[0], "id")}, []any{"About giraffes", one["id"]})
	raw, _ = json.Marshal(m.use(t, "list_pages", obj{"project": key}))
	if strings.Index(string(raw), "Below") > strings.Index(string(raw), "Handbook") {
		t.Errorf("the moved page is not the first: %s", raw)
	}
	guide := m.use(t, "create_page", obj{"project": key, "title": "Guide", "body": "## Setup\n\nOne\n\n## Use\n\nTwo\n"})
	same(t, "outline", m.use(t, "get_page", obj{"page_id": guide["id"], "outline": true})["outline"], []any{"## Setup", "## Use"})
	m.use(t, "update_page", obj{"page_id": guide["id"], "edits": []obj{{"old": "One", "new": "1"}}})
	m.use(t, "update_page", obj{"page_id": guide["id"], "section": obj{"heading": "Use", "text": "2"}})
	same(t, "a section", m.use(t, "get_page", obj{"page_id": guide["id"], "section": "Use"})["section"], obj{"heading": "## Use", "text": "2"})
	same(t, "the page after changes of parts", m.use(t, "get_page", obj{"page_id": guide["id"]})["body"], "## Setup\n\n1\n\n## Use\n\n2\n")
	m.refused(t, "invalid", "update_page", obj{"page_id": guide["id"], "edits": []obj{{"old": "3", "new": "4"}}})
	m.use(t, "delete_item", obj{"kind": "page", "id": guide["id"]})
	m.use(t, "create_page_comment", obj{"page_id": page["id"], "body": "Good"})
	same(t, "comments of a page", len(objects(m.use(t, "list_page_comments", obj{"page_id": page["id"]})["comments"])), 1)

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
	m.use(t, "create_label", obj{"name": label})
	m.use(t, "update_label", obj{"label": label, "color": "red"})
	m.use(t, "save_filter", obj{"project": key, "name": "Low", "query": obj{"priority": "low"}})
	same(t, "filters", pluck(objects(m.use(t, "list_filters", obj{"project": key})["filters"]), "name"), []string{"Low"})
	same(t, "tasks of the filter", num(m.use(t, "list_tasks", obj{"filter": "Low"}), "total"), 2)
	if len(objects(m.use(t, "list_activity", obj{"project": key, "limit": 5})["activity"])) != 5 {
		t.Error("list_activity does not have five entries")
	}
	plan := obj{"project": key, "title": "Import", "type": "Epic", "status": "Backlog", "plan": []obj{
		{"ref": "read", "title": "Read the file"}, {"title": "Refuse broken ones", "parent": "read", "type": "Subtask"}, {"title": "The page", "blocked_by": []string{"read"}}}}
	made := objects(m.use(t, "create_task", plan)["tasks"])
	same(t, "a plan", pluck(made, "title"), []string{"Import", "Read the file", "Refuse broken ones", "The page"})
	again := m.use(t, "create_task", plan)
	same(t, "the same plan", []any{again["already_created"], pluck(objects(again["tasks"]), "key")}, []any{true, pluck(made, "key")})
	same(t, "blocked", boss.getIssue(t, str(made[3], "key"))["blocked"], true)
	since := m.use(t, "list_activity", obj{"project": key, "since": m.use(t, "whoami", nil)["today"]})
	report := objects(since["projects"])[0]
	same(t, "the report", []any{report["project"], num(report["counts"].(obj), "new") >= 4, report["released"]}, []any{key + " Tools " + key, true, nil})
	m.use(t, "watch", obj{"page_id": page["id"], "stop": true})
	same(t, "watching", boss.getPage(t, id(page))["watching"], false)
	m.refused(t, "not_found", "get_file", obj{"file": "/api/v1/files/none"})
	m.use(t, "prepare_upload", obj{"task_id": ref, "name": "note.txt", "size": 5})
	same(t, "search", str(objects(m.use(t, "search", obj{"query": "giraffes", "project": key})["results"])[0], "id"), page["id"])
	w.callers[wsAdmin].must(t, "PATCH", issuePath(two), obj{"assignee_id": boss.id})
	news := objects(m.use(t, "list_notifications", obj{"kind": "assigned"})["notifications"])
	same(t, "newest notification", str(news[0], "key"), two["key"])
	m.refused(t, "session_required", "mark_notifications_read", obj{"all": true})
	m.refused(t, "forbidden", "order_builds", obj{"project": key, "task_ids": []string{}})
	m.refused(t, "forbidden", "propose_agent", obj{"project": key, "role": "Helper", "program": "codex"})
	m.use(t, "team_status", obj{"project": key})
	m.use(t, "list_conversations", obj{"tab": "you"})
	same(t, "open paths", m.use(t, "open_paths", obj{"project": key})["total_files"], 0)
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
	for way := range ways {
		t.Run(way, func(t *testing.T) {
			ref := obj{"task_id": issue["id"]}
			change := with(ref, obj{"title": "Changed " + letters(4)})
			for _, p := range []persona{readKey, noDeleteKey, hereKey, agentKey, weakAgent, otherKey} {
				m := w.callers[p].tools(t, way)
				mayDelete := p == hereKey || p == otherKey
				for _, name := range m.names(t) {
					if strings.HasPrefix(name, "delete_") && !mayDelete {
						t.Errorf("%s is offered to the %s", name, p)
					}
				}
				switch p {
				case otherKey:
					m.refused(t, "not_found", "get_task", ref)
					m.refused(t, "not_found", "update_task", change)
					m.refused(t, "not_found", "delete_task", ref)
					raw, _ := json.Marshal([]any{m.use(t, "list_projects", nil), m.use(t, "list_tasks", nil), m.use(t, "list_pages", nil)})
					if strings.Contains(string(raw), str(w.proj, "id")) || strings.Contains(string(raw), str(issue, "id")) {
						t.Error("a key for another project sees this one")
					}
					m.refused(t, "forbidden", "create_project", obj{"name": "Mine"})
				case readKey, weakAgent:
					m.use(t, "get_task", ref)
					m.refused(t, "forbidden", "update_task", change)
					m.refused(t, "forbidden", "create_task_comment", with(ref, obj{"body": "x"}))
				default:
					m.use(t, "get_task", ref)
					m.use(t, "update_task", change)
				}
			}
			same(t, "whoami of an agent", w.callers[agentKey].tools(t, way).use(t, "whoami", nil)["kind"], "agent")

			// Two programs share a key and are told apart, also behind kura mcp.
			agent := str(w.admin.object(t, "POST", "/workspaces/"+w.ws+"/agents", obj{"name": "Shared " + letters(4)}, "Member"), "user", "id")
			key := w.admin.key(t, "shared key", obj{"user_id": agent})
			codexTool, openCodeTool := key.toolsOf(t, way, "codex-mcp-client"), key.toolsOf(t, way, "opencode")
			same(t, "reading before writing", openCodeTool.use(t, "whoami", nil)["id"], agent)
			codexTool.use(t, "mark_notifications_read", obj{"all": true})
			openCodeTool.use(t, "mark_notifications_read", obj{"all": true})
			first, second := codexTool.use(t, "whoami", nil), openCodeTool.use(t, "whoami", nil)
			same(t, "the first program", first["id"], agent)
			// In a workspace that already has an "OpenCode", the name says whose it is.
			name, _, _ := strings.Cut(str(second, "name"), " · ")
			same(t, "the second program", []any{name, second["agent"], second["id"] != agent}, []any{"OpenCode", first["name"], true})
		})
	}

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

// TestToolsRepair: an agent is refused by a standard, reads what is missing out
// of the refusal and tries again.
func TestToolsRepair(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	p := w.newProject(t, obj{"standards": "on"})
	kind := objects(p["types"])[slices.IndexFunc(objects(p["types"]), func(x obj) bool { return x["level"] == "standard" })]
	w.admin.object(t, "PUT", "/projects/"+str(p, "id")+"/standards/"+str(kind, "id"), obj{"body": "## Steps\nName every click\n\n## Notes\n",
		"fields": []string{"priority"}, "sections": []obj{{"heading": "Steps", "required": true}}, "done": []string{"other"}}, "ProjectStandard")
	for way := range ways {
		t.Run(way, func(t *testing.T) {
			m := w.callers[agentKey].tools(t, way)
			same(t, "standards_enabled", m.use(t, "get_project", obj{"project": p["key"]})["standards_enabled"], true)
			made := m.use(t, "create_task", obj{"project": p["key"], "type": kind["name"], "title": "Broken button"})
			same(t, "a new incomplete task", []any{made["category"], made["missing"]},
				[]any{"backlog", []obj{{"kind": "section", "name": "Steps"}, {"kind": "field", "name": "priority"}}})
			ref := made["key"]
			text := m.refused(t, "standard_unmet", "update_task_status", obj{"task_id": ref, "status": "In Progress"})
			for _, want := range []string{`"Steps"`, "Name every click", "priority", "get_project_standards"} {
				if !strings.Contains(text, want) {
					t.Errorf("the refusal does not say %s: %s", want, text)
				}
			}
			m.refused(t, "standard_unmet", "update_task_assignee", obj{"task_id": ref, "assignee": "me"})
			same(t, "the refused task", m.use(t, "get_task", obj{"task_id": ref})["category"], "backlog")

			standards := objects(m.use(t, "get_project_standards", obj{"project": p["key"], "type": kind["name"]})["standards"])
			body := str(standards[0], "body")
			same(t, "required_fields", standards[0]["required_fields"], []string{"priority"})
			// A copy of the guidance is not an answer.
			m.refused(t, "standard_unmet", "update_task", obj{"task_id": ref, "description": body, "priority": "high", "status": "In Progress"})
			fixed := m.use(t, "update_task", obj{"task_id": ref, "description": strings.Replace(body, "Name every click", "Open the form and press Save", 1),
				"priority": "high", "status": "In Progress", "assignee": "me"})
			same(t, "the repaired task", []any{fixed["category"], fixed["missing"], fixed["assignee_id"]}, []any{"in_progress", nil, w.callers[agentKey].id})
			same(t, "marks", w.admin.getIssue(t, str(ref))["standard_missing"], []any{})
			same(t, "incomplete tasks", len(objects(m.use(t, "list_tasks", obj{"project": p["key"], "incomplete": true})["tasks"])), 0)

			// What it did itself somebody else finishes. In bulk each refusal says the next step too.
			if text := m.refused(t, "done_unmet", "update_task_status", obj{"task_id": ref, "status": "Done"}); !strings.Contains(text, "Next: ") {
				t.Errorf("the refusal has no next step: %s", text)
			}
			failed := objects(m.use(t, "update_tasks", obj{"task_ids": []any{ref}, "status": "Done"})["failed"])[0]
			same(t, "missing in bulk", []any{failed["code"], failed["missing"]}, []any{"done_unmet", []obj{{"kind": "done", "name": "other"}}})
			if !strings.HasPrefix(str(failed, "next"), "Next: ") {
				t.Errorf("no next step in bulk: %v", failed)
			}
		})
	}
}

func TestTaskFiltersThroughMCP(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	p := w.newProject(t, nil)
	tier := w.admin.object(t, "POST", "/projects/"+str(p, "id")+"/fields", obj{"name": "Tier", "type": "select", "options": []string{"gold", "silver"}}, "CustomField")
	one := w.admin.issue(t, p, obj{"priority": "high", "fields": obj{str(tier, "id"): "gold"}})
	two := w.admin.issue(t, p, obj{"priority": "low", "fields": obj{str(tier, "id"): "silver"}})
	three := w.admin.issue(t, p, obj{"priority": "urgent"})
	for way := range ways {
		t.Run(way, func(t *testing.T) {
			m := w.callers[readKey].tools(t, way)
			keys := func(args obj) []string {
				t.Helper()
				args["project"] = p["key"]
				return pluck(objects(m.use(t, "list_tasks", args)["tasks"]), "key")
			}
			sameSet(t, "single priority", keys(obj{"priority": "high"}), []string{str(one, "key")})
			sameSet(t, "several priorities", keys(obj{"priority": []string{"high", "urgent"}}), []string{str(one, "key"), str(three, "key")})
			sameSet(t, "negated priority", keys(obj{"priority": []string{"!low", "urgent"}}), []string{str(one, "key")})
			sameSet(t, "custom field by name", keys(obj{"custom_fields": obj{"Tier": "gold"}}), []string{str(one, "key")})
			sameSet(t, "custom field empty", keys(obj{"custom_fields": obj{"Tier": nil}}), []string{str(three, "key")})
			sameSet(t, "custom field negated", keys(obj{"custom_fields": obj{"Tier": "!gold"}}), []string{str(two, "key"), str(three, "key")})
			text := m.refused(t, "invalid", "list_tasks", obj{"project": p["key"], "custom_fields": obj{"Nope": "x"}})
			if !strings.Contains(text, "Tier") {
				t.Errorf("unknown custom field error does not list Tier: %s", text)
			}
		})
	}
}

func TestListsSayWhenCut(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	p := w.newProject(t, nil)
	issue := w.admin.issue(t, p, obj{"title": "nebulaanchor 0"})
	page := w.admin.page(t, p, obj{"title": "Comments"})
	for i := range 50 {
		w.admin.comment(t, "/issues/"+str(issue, "id"), "ic "+letters(4))
		w.admin.comment(t, "/pages/"+str(page, "id"), "pc "+letters(4))
		if i > 0 {
			w.admin.issue(t, p, obj{"title": "nebulaanchor " + letters(4)})
		}
	}
	for way := range ways {
		t.Run(way+"/exact", func(t *testing.T) {
			m := w.callers[readKey].tools(t, way)
			if _, cut := m.use(t, "list_task_comments", obj{"task_id": issue["key"]})["cut"]; cut {
				t.Error("50 task comments should not report cut")
			}
			if _, cut := m.use(t, "list_page_comments", obj{"page_id": page["id"]})["cut"]; cut {
				t.Error("50 page comments should not report cut")
			}
			if _, cut := m.use(t, "search", obj{"query": "nebulaanchor", "project": p["key"], "limit": 50})["cut"]; cut {
				t.Error("50 search hits should not report cut")
			}
		})
	}
	w.admin.comment(t, "/issues/"+str(issue, "id"), "ic extra")
	w.admin.comment(t, "/pages/"+str(page, "id"), "pc extra")
	w.admin.issue(t, p, obj{"title": "nebulaanchor extra"})
	for way := range ways {
		t.Run(way+"/cut", func(t *testing.T) {
			m := w.callers[readKey].tools(t, way)
			tc := m.use(t, "list_task_comments", obj{"task_id": issue["key"]})
			if !strings.Contains(str(tc, "cut"), "offset 50") || num(tc, "total") != 51 {
				t.Errorf("51 task comments: %v", tc)
			}
			pc := m.use(t, "list_page_comments", obj{"page_id": page["id"]})
			if !strings.Contains(str(pc, "cut"), "offset 50") || num(pc, "total") != 51 {
				t.Errorf("51 page comments: %v", pc)
			}
			sc := m.use(t, "search", obj{"query": "nebulaanchor", "project": p["key"], "limit": 50})
			if !strings.Contains(str(sc, "cut"), "offset 50") {
				t.Errorf("51 search hits: %v", sc)
			}
			if !strings.Contains(str(m.use(t, "list_activity", obj{"project": p["key"], "limit": 1}), "cut"), "before ") {
				t.Error("list_activity did not report cut")
			}
			if !strings.Contains(str(m.use(t, "list_task_activity", obj{"task_id": issue["key"], "limit": 1}), "cut"), "before ") {
				t.Error("list_task_activity did not report cut")
			}
		})
	}
}

func TestMarkNotificationsRead(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	p := w.newProject(t, nil)
	agentOne := str(w.admin.object(t, "POST", "/workspaces/"+w.ws+"/agents", obj{"name": "Bot One " + letters(4)}, "Member"), "user", "id")
	agentTwo := str(w.admin.object(t, "POST", "/workspaces/"+w.ws+"/agents", obj{"name": "Bot Two " + letters(4)}, "Member"), "user", "id")
	oneWrite := w.admin.key(t, "bot1-write", obj{"user_id": agentOne, "scopes": []string{"read", "write"}})
	oneRead := w.admin.key(t, "bot1-read", obj{"user_id": agentOne, "scopes": []string{"read"}})
	twoWrite := w.admin.key(t, "bot2-write", obj{"user_id": agentTwo, "scopes": []string{"read", "write"}})

	// Notify bot1 (via two tasks), bot2, and admin.
	t1 := w.admin.issue(t, p, obj{"assignee_id": agentOne})
	t2 := w.admin.issue(t, p, obj{"assignee_id": agentOne})
	w.admin.issue(t, p, obj{"assignee_id": agentTwo})
	w.callers[member].issue(t, p, obj{"assignee_id": w.admin.id})
	_ = t1
	_ = t2
	notifShape := answerOf("GET /me/notifications")
	otherID := str(objects(twoWrite.object(t, "GET", "/me/notifications", nil, notifShape)["items"])[0], "id")
	adminID := str(objects(w.admin.object(t, "GET", "/me/notifications", nil, notifShape)["items"])[0], "id")

	for way := range ways {
		t.Run(way, func(t *testing.T) {
			readM := oneRead.tools(t, way)
			readM.refused(t, "forbidden", "mark_notifications_read", obj{"all": true})
			w.callers[hereKey].tools(t, way).refused(t, "session_required", "mark_notifications_read", obj{"all": true})
			m := oneWrite.tools(t, way)
			m.refused(t, "invalid", "mark_notifications_read", obj{})
			m.refused(t, "invalid", "mark_notifications_read", obj{"all": true, "ids": []string{"x"}})

			// Program isolation with one shared key: claude-code and codex get separate accounts.
			claude := oneWrite.toolsOf(t, way, "claude-code")
			codex := oneWrite.toolsOf(t, way, "codex-mcp-client")
			claude.use(t, "mark_notifications_read", obj{"ids": []string{"none"}})
			codex.use(t, "mark_notifications_read", obj{"ids": []string{"none"}})
			claudeID := str(claude.use(t, "whoami", nil), "id")
			codexID := str(codex.use(t, "whoami", nil), "id")
			if claudeID == codexID {
				t.Fatalf("expected distinct program accounts for claude-code and codex, both got %s", claudeID)
			}
			w.admin.issue(t, p, obj{"assignee_id": claudeID})
			w.admin.issue(t, p, obj{"assignee_id": codexID})
			codexNews := objects(codex.use(t, "list_notifications", obj{"unread": true})["notifications"])
			if len(codexNews) > 0 {
				codexNoteID := str(codexNews[0], "id")
				claude.use(t, "mark_notifications_read", obj{"ids": []string{codexNoteID}})
				same(t, "codex notification still unread", num(codex.use(t, "list_notifications", obj{"unread": true}), "unread"), len(codexNews))
			}

			// Passing other agent's and admin's IDs leaves them untouched.
			m.use(t, "mark_notifications_read", obj{"ids": []string{otherID, adminID}})
			if num(twoWrite.object(t, "GET", "/me/notifications", nil, notifShape), "unread") == 0 {
				t.Error("agent marked another agent's notification read")
			}
			if num(w.admin.object(t, "GET", "/me/notifications", nil, notifShape), "unread") == 0 {
				t.Error("agent marked a person's notification read")
			}
		})
	}
	// Mark bot1's own notifications read by ID then all.
	m := oneWrite.tools(t, "http")
	inbox := m.use(t, "list_notifications", obj{"unread": true})
	items := objects(inbox["notifications"])
	if len(items) < 2 {
		t.Fatalf("expected at least 2 notifications for bot1, got %d", len(items))
	}
	m.use(t, "mark_notifications_read", obj{"ids": []string{str(items[0], "id")}})
	same(t, "unread after reading one", num(m.use(t, "list_notifications", obj{"unread": true}), "unread"), len(items)-1)
	m.use(t, "mark_notifications_read", obj{"all": true})
	same(t, "unread after reading all", num(m.use(t, "list_notifications", obj{"unread": true}), "unread"), 0)
	if num(twoWrite.object(t, "GET", "/me/notifications", nil, notifShape), "unread") == 0 {
		t.Error("all: true marked another agent's notification read")
	}
	if num(w.admin.object(t, "GET", "/me/notifications", nil, notifShape), "unread") == 0 {
		t.Error("all: true marked a person's notification read")
	}
}
