package contract

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func issuePath(issue obj) string { return "/issues/" + str(issue, "id") }

func TestIssueChanges(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	c, p := w.callers[member], w.proj
	project := "/projects/" + str(p, "id")
	c.send(t, "POST", project+"/issues", obj{"title": ""}).refused(t, 422, "invalid")
	c.send(t, "POST", project+"/issues", obj{"title": strings.Repeat("ü", 301)}).refused(t, 422, "invalid")
	c.send(t, "POST", project+"/issues", obj{"title": "x", "priority": "nonsense"}).refused(t, 422, "invalid")
	c.send(t, "POST", project+"/issues", obj{"title": "x", "due_date": "2031-02-30"}).refused(t, 422, "invalid")
	c.send(t, "POST", project+"/issues", obj{"title": "x", "assignee_id": w.callers[outsider].id}).refused(t, 422, "invalid")

	issue := c.issue(t, p, obj{"title": "Plain", "estimate": 3, "due_date": "2031-05-20", "assignee_id": c.id, "description": "- [ ] one\n- [x] two"})
	path := issuePath(issue)
	same(t, "defaults", []any{issue["type_id"], issue["status_id"], issue["priority"], issue["reporter_id"], issue["watching"], issue["revision"]},
		[]any{issueType(p, "standard"), status(p, "todo"), "none", c.id, true, 1})
	same(t, "checklist", []any{num(issue, "checklist_total"), num(issue, "checklist_done")}, []any{2, 1})
	same(t, "key", str(issue, "key"), str(p, "key")+"-"+str(issue, "number"))
	same(t, "by key", str(c.getIssue(t, strings.ToLower(str(issue, "key"))), "id"), issue["id"])

	// Only what is sent changes, "" clears, null is not sent.
	out := c.object(t, "PATCH", path, obj{"due_date": "", "assignee_id": nil, "estimate": 0}, "IssueDetail")
	same(t, "after clearing", []any{out["due_date"], out["assignee_id"], out["estimate"], out["title"], out["revision"]}, []any{nil, c.id, nil, "Plain", 1})
	out = c.object(t, "PATCH", path, obj{"title": "Newer", "revision": 1}, "IssueDetail")
	same(t, "revision after a new title", out["revision"], 2)
	c.send(t, "PATCH", path, obj{"title": "From an old copy", "revision": 1}).refused(t, 409, "stale")
	same(t, "title after a refusal", c.getIssue(t, str(issue, "id"))["title"], "Newer")

	label := func() string {
		return str(c.object(t, "POST", "/workspaces/"+w.ws+"/labels", obj{"name": "l " + letters(6), "color": "blue"}, "Label"), "id")
	}
	one, two := label(), label()
	sameSet(t, "labels", texts(c.object(t, "PATCH", path, obj{"add_label_ids": []string{one, two}}, "IssueDetail")["label_ids"]), []string{one, two})
	sameSet(t, "labels", texts(c.object(t, "PATCH", path, obj{"remove_label_ids": []string{one}}, "IssueDetail")["label_ids"]), []string{two})
	c.send(t, "PATCH", path, obj{"label_ids": []string{}, "add_label_ids": []string{one}}).refused(t, 422, "invalid")

	// Levels.
	epic := c.issue(t, p, obj{"title": "Epic", "type_id": issueType(p, "epic")})
	child := c.issue(t, p, obj{"title": "Child", "parent_id": epic["id"]})
	c.send(t, "PATCH", issuePath(epic), obj{"parent_id": issue["id"]}).refused(t, 422, "invalid")
	c.send(t, "POST", project+"/issues", obj{"title": "x", "type_id": issueType(p, "subtask")}).refused(t, 422, "invalid")
	got := c.getIssue(t, str(epic, "id"))
	same(t, "children", []any{pluck(objects(got["children"]), "id"), num(got, "child_count")}, []any{[]string{str(child, "id")}, 1})
	same(t, "parent", str(c.getIssue(t, str(child, "id")), "parent", "id"), epic["id"])

	// Links in both directions.
	link := c.object(t, "POST", path+"/links", obj{"kind": "blocks", "target": child["key"]}, "IssueLink")
	other := c.getIssue(t, str(child, "id"))
	same(t, "the other side", []any{other["blocked"], str(objects(other["links"])[0], "kind")}, []any{true, "blocked_by"})
	c.send(t, "POST", path+"/links", obj{"kind": "relates", "target": issue["id"]}).refused(t, 422, "invalid")
	c.must(t, "DELETE", "/issue-links/"+str(link, "id"), nil)
	same(t, "blocked", c.getIssue(t, str(child, "id"))["blocked"], false)

	// A duplicate is finished with its link.
	twin := c.issue(t, p, obj{"title": "Child"})
	near := c.list(t, project+"/similar?title=Child&except="+str(twin, "id"), "{id, key, title, status_id}[]")
	same(t, "similar", pluck(near, "id"), []string{str(child, "id")})
	c.send(t, "POST", issuePath(twin)+"/links", obj{"kind": "relates", "target": child["id"], "close": true}).refused(t, 422, "invalid")
	c.object(t, "POST", issuePath(twin)+"/links", obj{"kind": "duplicates", "target": child["key"], "close": true}, "IssueLink")
	same(t, "both ends", []any{c.getIssue(t, str(twin, "id"))["resolved_at"] != nil, c.getIssue(t, str(child, "id"))["resolved_at"]}, []any{true, nil})

	// Addresses.
	pull := c.object(t, "POST", path+"/urls", obj{"url": "https://code.example.com/pull/1", "kind": "pull_request"}, "IssueUrl")
	same(t, "state of a pull request", []any{pull["state"], c.getIssue(t, str(issue, "id"))["pull_request_state"]}, []any{"open", "open"})
	c.object(t, "PATCH", "/issue-urls/"+str(pull, "id"), obj{"state": "merged"}, "IssueUrl")
	same(t, "pull_request_state", c.getIssue(t, str(issue, "id"))["pull_request_state"], "merged")
	c.send(t, "POST", path+"/urls", obj{"url": "javascript:alert(1)"}).refused(t, 422, "invalid")

	// Broken requests.
	c.send(t, "PATCH", path, obj{"titel": "Typo"}).refused(t, 422, "invalid")
	c.send(t, "PATCH", path, obj{"title": 5}).refused(t, 422, "invalid")

	history := c.list(t, path+"/history", "Event[]")
	same(t, "oldest event", str(history[len(history)-1], "kind"), "issue.created")
	i := slices.IndexFunc(history, func(e obj) bool { return e["field"] == "title" })
	if i < 0 {
		t.Fatal("the history does not name the title")
	}
	same(t, "event of the title", []any{history[i]["kind"], history[i]["old_value"], history[i]["new_value"], history[i]["via"], history[i]["actor_id"]},
		[]any{"issue.updated", "Plain", "Newer", "web", c.id})
	key := w.callers[hereKey]
	key.must(t, "PATCH", path, obj{"priority": "low"})
	same(t, "via of a key", c.list(t, path+"/history?limit=1", "Event[]")[0]["via"], "api")
}

func TestIssueLists(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	c := w.callers[member]
	p := w.newProject(t, nil)
	list := func(query string) []string {
		t.Helper()
		out := c.object(t, "GET", "/workspaces/"+w.ws+"/issues?project_id="+str(p, "id")+"&"+query, nil, issueList)
		return pluck(objects(out["items"]), "title")
	}
	word := "zebra" + strings.ToLower(letters(6))
	a := c.issue(t, p, obj{"title": "A " + word, "priority": "low", "due_date": "2031-01-10", "assignee_id": c.id})
	b := c.issue(t, p, obj{"title": "B", "priority": "urgent", "due_date": "2031-01-05", "description": "has a " + word})
	d := c.issue(t, p, obj{"title": "D", "status_id": status(p, "in_progress")})
	gone, old := c.issue(t, p, obj{"title": "Gone"}), c.issue(t, p, obj{"title": "Old"})
	c.must(t, "DELETE", issuePath(gone), nil)
	c.must(t, "PATCH", issuePath(old), obj{"archived": true})

	for query, want := range map[string][]string{
		"sort=title": {"A " + word, "B", "D"}, "sort=title&order=desc": {"D", "B", "A " + word}, "sort=due": {"B", "A " + word, "D"},
		"sort=priority": {"B", "A " + word, "D"}, "deleted=true": {"Gone"}, "archived=true": {"Old"},
		"priority=low,urgent&sort=title": {"A " + word, "B"}, "priority=!low,urgent": {"D"}, "assignee_id=me": {"A " + word},
		"assignee_id=none&sort=title": {"B", "D"}, "category=in_progress": {"D"}, "due_date=none": {"D"}, "due_date=any&sort=due": {"B", "A " + word},
		"due_from=2031-01-06&due_to=2031-01-10": {"A " + word}, "q=" + word + "&sort=title": {"A " + word, "B"}, "q=" + str(d, "key"): {"D"},
		"sort=number&limit=1&offset=1": {"B"}, "key=" + str(old, "key"): {"Old"},
	} {
		same(t, query, list(query), want)
	}
	total := c.object(t, "GET", "/workspaces/"+w.ws+"/issues?limit=1&project_id="+str(p, "id"), nil, issueList)["total"]
	same(t, "total", total, 3)
	for _, bad := range []string{"sort=nonsense", "limit=5001", "due_from=yesterday", "priority=nonsense"} {
		c.send(t, "GET", "/workspaces/"+w.ws+"/issues?"+bad, nil).refused(t, 422, "invalid")
	}

	// Order.
	move := func(issue obj, body obj) {
		t.Helper()
		c.object(t, "POST", issuePath(issue)+"/move", body, "Issue")
	}
	move(d, obj{"after_id": ""})
	same(t, "rank after moving to the front", list("sort=rank"), []string{"D", "A " + word, "B"})
	move(a, obj{"after_id": b["id"], "status_id": status(p, "done")})
	same(t, "rank after moving behind another", list("sort=rank"), []string{"D", "B", "A " + word})
	if c.getIssue(t, str(a, "id"))["resolved_at"] == nil {
		t.Error("a finished issue has no resolved_at")
	}
}

func TestCustomFields(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	c := w.callers[member]
	p := w.newProject(t, nil)
	field := func(body obj) string {
		t.Helper()
		return str(w.admin.object(t, "POST", "/projects/"+str(p, "id")+"/fields", body, "CustomField"), "id")
	}
	text, number := field(obj{"name": "Customer", "type": "text"}), field(obj{"name": "Cost", "type": "number"})
	choice := field(obj{"name": "Area", "type": "select", "options": []string{"North", "South"}, "default_value": "North"})
	many := field(obj{"name": "Tags", "type": "multi_select", "options": []string{"a", "b,c"}})
	issue := c.issue(t, p, obj{"title": "One", "fields": obj{text: "Example Ltd", number: 12.5, many: []string{"a", "b,c"}}})
	same(t, "fields", issue["fields"], obj{text: "Example Ltd", number: 12.5, many: []string{"a", "b,c"}, choice: "North"})
	for name, bad := range map[string]obj{"option": {choice: "East"}, "number": {number: "many"}, "unknown": {unknownID: "x"}} {
		t.Run(name, func(t *testing.T) {
			c.send(t, "PATCH", issuePath(issue), obj{"fields": bad}).refused(t, 422, "invalid")
		})
	}
	out := c.object(t, "PATCH", issuePath(issue), obj{"fields": obj{text: nil}}, "IssueDetail")
	same(t, "fields after clearing one", out["fields"], obj{number: 12.5, many: []string{"a", "b,c"}, choice: "North"})
	c.issue(t, p, obj{"title": "Two", "fields": obj{choice: "South"}})
	for query, want := range map[string][]string{"field." + choice + "=South": {"Two"}, "field." + many + `=b\,c`: {"One"},
		"field_from." + number + "=12": {"One"}, "field_empty." + number + "=true": {"Two"}} {
		list := c.object(t, "GET", "/workspaces/"+w.ws+"/issues?project_id="+str(p, "id")+"&"+strings.ReplaceAll(query, `\`, "%5C"), nil, issueList)
		same(t, query, pluck(objects(list["items"]), "title"), want)
	}
	w.admin.send(t, "PATCH", "/fields/"+choice, obj{"options": []string{"North"}}).refused(t, 409, "in_use")
	w.admin.object(t, "PATCH", "/fields/"+choice, obj{"hidden_options": []string{"South"}}, "CustomField")
	needed := field(obj{"name": "Reason", "type": "text", "required": true})
	c.send(t, "POST", "/projects/"+str(p, "id")+"/issues", obj{"title": "Without a reason"}).refused(t, 422, "invalid")
	c.must(t, "PATCH", issuePath(issue), obj{"title": "Older ones keep working"})
	c.must(t, "PATCH", issuePath(issue), obj{"fields": obj{needed: "Because"}})
	c.send(t, "PATCH", issuePath(issue), obj{"fields": obj{needed: nil}}).refused(t, 422, "invalid")
}

func TestBulk(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	c, p := w.callers[member], w.proj
	one, two := str(c.issue(t, p, nil), "id"), str(c.issue(t, p, nil), "id")
	hidden := str(w.admin.issue(t, w.newProjectWithout(t), nil), "id")
	bulk := func(by *client, body obj) obj {
		t.Helper()
		return by.object(t, "POST", "/issues/bulk", body, bulkResult)
	}
	codes := func(out obj) map[string]string {
		m := map[string]string{}
		for _, f := range objects(out["failed"]) {
			m[str(f, "id")] = str(f, "code")
		}
		return m
	}
	out := bulk(c, obj{"ids": []string{one, hidden, two, unknownID}, "change": obj{"due_date": "2031-03-03", "priority": "high"}})
	same(t, "changed", num(out, "changed"), 2)
	same(t, "failed", codes(out), map[string]string{hidden: "not_found", unknownID: "not_found"})
	same(t, "due date", c.getIssue(t, two)["due_date"], "2031-03-03")
	bulk(c, obj{"ids": []string{one, two}, "change": obj{"due_date": ""}})
	same(t, "cleared due date", c.getIssue(t, two)["due_date"], nil)
	for p, code := range map[persona]string{viewer: "forbidden", weakAgent: "forbidden", limitedThere: "not_found", otherKey: "not_found", outsider: "not_found"} {
		out := bulk(w.callers[p], obj{"ids": []string{one}, "change": obj{"priority": "low"}})
		same(t, "bulk change by "+string(p), []any{num(out, "changed"), codes(out)}, []any{0, map[string]string{one: code}})
	}
	w.callers[readKey].send(t, "POST", "/issues/bulk", obj{"ids": []string{one}, "change": obj{"priority": "low"}}).refused(t, 403, "forbidden")
	w.callers[noDeleteKey].send(t, "POST", "/issues/bulk", obj{"ids": []string{one}, "action": "delete"}).refused(t, 403, "forbidden")
	for _, field := range []string{"title", "description", "revision", "page_id"} {
		var value any = "x"
		if field == "revision" {
			value = 1
		}
		c.send(t, "POST", "/issues/bulk", obj{"ids": []string{one}, "change": obj{field: value}}).refused(t, 422, "invalid")
	}
	c.send(t, "POST", "/issues/bulk", obj{"ids": []string{one}}).refused(t, 422, "invalid")
	ids := make([]string, 501)
	for i := range ids {
		ids[i] = fmt.Sprint(unknownID[:len(unknownID)-3], 100+i)
	}
	c.send(t, "POST", "/issues/bulk", obj{"ids": ids, "change": obj{"priority": "low"}}).refused(t, 422, "invalid")
	same(t, "archived", num(bulk(c, obj{"ids": []string{one}, "action": "archive"}), "changed"), 1)
	same(t, "deleted", num(bulk(c, obj{"ids": []string{two}, "action": "delete"}), "changed"), 1)
	if c.getIssue(t, one)["archived_at"] == nil || c.getIssue(t, two)["deleted_at"] == nil {
		t.Error("bulk did not archive or delete")
	}
	same(t, "restored", num(bulk(c, obj{"ids": []string{two}, "action": "restore"}), "changed"), 1)
	if c.getIssue(t, two)["deleted_at"] != nil {
		t.Error("bulk did not restore")
	}

	// The two that take a whole project.
	p = w.newProject(t, nil)
	project := "/projects/" + str(p, "id") + "/issues"
	for range 2 {
		c.issue(t, p, nil)
	}
	done := c.issue(t, p, obj{"status_id": status(p, "done")})
	out = c.object(t, "POST", project+"/move-all", obj{"from_status_id": status(p, "todo"), "to_status_id": status(p, "in_progress")}, bulkResult)
	same(t, "move-all", []any{num(out, "changed"), out["failed"]}, []any{2, []any{}})
	same(t, "archive-done", num(c.object(t, "POST", project+"/archive-done", obj{}, bulkResult), "changed"), 1)
	if c.getIssue(t, str(done, "id"))["archived_at"] == nil {
		t.Error("archive-done left the finished issue")
	}
}

func TestTrash(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	c, p := w.callers[lead], w.proj
	issue := c.issue(t, p, nil)
	sub := c.issue(t, p, obj{"type_id": issueType(p, "subtask"), "parent_id": issue["id"]})
	path, subPath := issuePath(issue), issuePath(sub)
	c.send(t, "DELETE", path+"?permanent=true", nil).refused(t, 409, "not_deleted")
	c.send(t, "DELETE", path, nil).want(t, 204)
	if c.getIssue(t, str(sub, "id"))["deleted_at"] == nil {
		t.Error("the subtask did not go to the trash with its issue")
	}
	c.send(t, "PATCH", path, obj{"title": "x"}).refused(t, 409, "deleted")
	c.send(t, "POST", path+"/comments", obj{"body": "x"}).refused(t, 409, "deleted")
	c.send(t, "POST", subPath+"/restore", nil).refused(t, 409, "parent_deleted")
	trash := c.object(t, "GET", "/workspaces/"+w.ws+"/trash", nil, answerOf("GET /workspaces/{id}/trash"))
	if entry := find(objects(trash["issues"]), "id", str(issue, "id")); entry == nil {
		t.Error("the issue is not in the trash")
	} else {
		same(t, "issues that went together", num(entry, "count"), 2)
	}
	if find(objects(trash["issues"]), "id", str(sub, "id")) != nil {
		t.Error("the subtask has an entry of its own in the trash")
	}
	same(t, "deleted_at after restoring", c.object(t, "POST", path+"/restore", nil, "Issue")["deleted_at"], nil)
	same(t, "deleted_at of the subtask", c.getIssue(t, str(sub, "id"))["deleted_at"], nil)
	c.send(t, "DELETE", path, nil).want(t, 204)
	w.callers[member].send(t, "DELETE", path+"?permanent=true", nil).refused(t, 403, "forbidden")
	c.send(t, "DELETE", path+"?permanent=true", nil).want(t, 204)
	c.send(t, "GET", path, nil).refused(t, 404, "not_found")
	c.send(t, "GET", subPath, nil).refused(t, 404, "not_found")

	page := c.page(t, p, nil)
	child := c.page(t, p, obj{"parent_id": page["id"]})
	pagePath := "/pages/" + str(page, "id")
	c.send(t, "DELETE", pagePath, nil).want(t, 204)
	c.send(t, "PATCH", "/pages/"+str(child, "id"), obj{"title": "x"}).refused(t, 409, "deleted")
	restored := c.object(t, "POST", "/pages/"+str(child, "id")+"/restore", nil, "Page")
	same(t, "page whose parent is in the trash", []any{restored["parent_id"], restored["deleted_at"]}, []any{nil, nil})
	c.send(t, "DELETE", pagePath+"?permanent=true", nil).want(t, 204)
	c.send(t, "GET", pagePath, nil).refused(t, 404, "not_found")
}

func TestTransferAndDuplicate(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	c := w.callers[member]
	from, to := w.newProject(t, obj{"sprints_enabled": true}), w.newProject(t, nil)
	c.object(t, "POST", "/projects/"+str(from, "id")+"/sprints", obj{"name": "Sprint"}, "Sprint")
	issue := c.issue(t, from, obj{"title": "Moving", "description": "Text", "priority": "high", "status_id": status(from, "in_progress")})
	sub := c.issue(t, from, obj{"type_id": issueType(from, "subtask"), "parent_id": issue["id"]})
	c.comment(t, issuePath(issue), "Stays behind")

	twin := c.object(t, "POST", issuePath(issue)+"/duplicate", obj{"title": "Copy"}, "IssueDetail")
	same(t, "copy", []any{twin["title"], twin["description"], twin["priority"], twin["status_id"], num(twin, "comment_count"), num(twin, "child_count")},
		[]any{"Copy", "Text", "high", issue["status_id"], 0, 0})

	moved := c.object(t, "POST", issuePath(issue)+"/transfer", obj{"project_id": to["id"]}, "Issue")
	same(t, "after the transfer", []any{moved["id"], moved["project_id"], moved["status_id"], num(moved, "comment_count")},
		[]any{issue["id"], to["id"], status(to, "in_progress"), 1})
	same(t, "the subtask", c.getIssue(t, str(sub, "id"))["project_id"], to["id"])
	same(t, "the old key", str(c.getIssue(t, str(issue, "key")), "id"), issue["id"])
	epic := c.issue(t, from, obj{"type_id": issueType(from, "epic")})
	c.issue(t, from, obj{"parent_id": epic["id"]})
	c.send(t, "POST", issuePath(epic)+"/transfer", obj{"project_id": to["id"]}).refused(t, 409, "in_use")
}

func TestTimeAndRecurrence(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	c, p := w.register(t, w.ws, "person", "member"), w.other
	one, two := c.issue(t, p, nil), c.issue(t, p, nil)
	first := c.object(t, "POST", issuePath(one)+"/time", obj{"note": "Work", "start": true}, "TimeEntry")
	same(t, "a running entry", first["ended_at"], nil)
	same(t, "timer", str(c.object(t, "GET", "/me/timer", nil, answerOf("GET /me/timer")), "issue_key"), one["key"])
	second := c.object(t, "POST", issuePath(two)+"/time", obj{"start": true}, "TimeEntry")
	if c.list(t, issuePath(one)+"/time", "TimeEntry[]")[0]["ended_at"] == nil {
		t.Error("a new timer did not stop the running one")
	}
	c.must(t, "PATCH", issuePath(two), obj{"archived": true})
	if c.list(t, issuePath(two)+"/time", "TimeEntry[]")[0]["ended_at"] == nil {
		t.Error("archiving the issue did not stop its timer")
	}
	same(t, "timer", c.call(t, "GET", "/me/timer", nil, answerOf("GET /me/timer")), nil)
	stopped := c.object(t, "POST", "/time/"+str(second, "id")+"/stop", nil, "TimeEntry")
	same(t, "stopping what is stopped", c.list(t, issuePath(two)+"/time", "TimeEntry[]")[0], stopped)
	start := time.Now().Add(-3 * time.Hour).UnixMilli()
	entry := c.object(t, "PATCH", "/time/"+str(first, "id"), obj{"started_at": start, "seconds": 3600}, "TimeEntry")
	same(t, "ended_at", num(entry, "ended_at"), start+3600_000)
	same(t, "seconds_spent", num(c.getIssue(t, str(one, "id")), "seconds_spent"), 3600)
	c.send(t, "POST", issuePath(one)+"/time", obj{"started_at": time.Now().Add(48 * time.Hour).UnixMilli(), "seconds": 60}).refused(t, 422, "invalid")

	issue := c.issue(t, p, obj{"title": "Weekly", "due_date": "2031-01-06", "start_date": "2031-01-04", "recurrence": "1w:mon", "priority": "low"})
	c.must(t, "PATCH", issuePath(issue), obj{"status_id": status(p, "done")})
	same(t, "rule of the finished issue", c.getIssue(t, str(issue, "id"))["recurrence"], nil)
	list := objects(c.object(t, "GET", "/workspaces/"+w.ws+"/issues?q=Weekly&category=todo&project_id="+str(p, "id"), nil, issueList)["items"])
	if len(list) != 1 {
		t.Fatalf("want one next issue, got %d", len(list))
	}
	same(t, "next issue", []any{list[0]["due_date"], list[0]["start_date"], list[0]["recurrence"], list[0]["priority"]}, []any{"2031-01-13", "2031-01-11", "1w:mon", "low"})
	c.send(t, "PATCH", issuePath(one), obj{"recurrence": "sometimes"}).refused(t, 422, "invalid")
}

func TestStandards(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	c := w.callers[member]
	p := w.newProject(t, obj{"standards": "on"})
	kind := issueType(p, "standard")
	path := "/projects/" + str(p, "id") + "/standards/" + kind
	std := w.admin.object(t, "PUT", path, obj{"body": "## Need\nWhy this matters\n\n## Notes\n", "fields": []string{"priority"},
		"sections": []obj{{"heading": "Need", "required": true}}}, "ProjectStandard")
	same(t, "standard", []any{std["source"], std["sections"]}, []any{"project", []obj{{"heading": "Need", "required": true, "guidance": "Why this matters"},
		{"heading": "Notes", "required": false, "guidance": ""}}})
	same(t, "time", std["asks_from"], nil)
	w.admin.send(t, "PUT", path, obj{"body": "text", "sections": []obj{{"heading": "Elsewhere", "required": true}}}).refused(t, 422, "invalid")

	unmet := func(r *response, want ...string) {
		t.Helper()
		r.refused(t, 422, "standard_unmet")
		got := []string{}
		for _, m := range objects(r.errorBody(t).(obj)["missing"]) {
			got = append(got, str(m, "kind")+":"+str(m, "name"))
		}
		sameSet(t, "missing", got, want)
	}
	issues := "/projects/" + str(p, "id") + "/issues"
	unmet(c.send(t, "POST", issues, obj{"title": "x", "type_id": kind, "status_id": status(p, "todo")}), "section:Need", "field:priority")
	issue := c.issue(t, p, obj{"title": "Incomplete", "type_id": kind, "description": "## Need\nWhy this matters"})
	same(t, "status of an incomplete issue", issue["status_id"], status(p, "backlog"))
	same(t, "marks", len(objects(issue["standard_missing"])), 2)
	unmet(c.send(t, "PATCH", issuePath(issue), obj{"status_id": status(p, "todo"), "priority": "low"}), "section:Need")
	unmet(c.send(t, "POST", issuePath(issue)+"/move", obj{"status_id": status(p, "done")}), "section:Need", "field:priority")
	unmet(c.send(t, "PATCH", issuePath(issue), obj{"assignee_id": w.callers[agentKey].id}), "section:Need", "field:priority")
	out := c.object(t, "POST", "/issues/bulk", obj{"ids": []any{issue["id"]}, "change": obj{"status_id": status(p, "todo")}}, bulkResult)
	same(t, "bulk", []any{num(out, "changed"), str(objects(out["failed"])[0], "code")}, []any{0, "standard_unmet"})
	counts := w.admin.object(t, "GET", "/projects/"+str(p, "id")+"/standards/incomplete", nil, "{issues: int, pages: int}")
	same(t, "incomplete", num(counts, "issues"), 1)
	fixed := c.object(t, "PATCH", issuePath(issue), obj{"status_id": status(p, "todo"), "priority": "low", "description": "## need\nCustomers wait"}, "IssueDetail")
	same(t, "marks of a complete issue", fixed["standard_missing"], []any{})
	unmet(c.send(t, "PATCH", issuePath(issue), obj{"priority": "none"}), "field:priority")
	w.admin.must(t, "PATCH", "/projects/"+str(p, "id"), obj{"standards": "off"})
	c.must(t, "PATCH", issuePath(issue), obj{"priority": "none"})

	// Before done. The rules have names and numbers of their own, alone and in bulk.
	w.admin.must(t, "PATCH", "/projects/"+str(p, "id"), obj{"standards": "on"})
	rules := w.admin.object(t, "PUT", path, obj{"done": []string{"other", "boxes", "checked"}}, "ProjectStandard")
	same(t, "rules before done", rules["done"], []string{"checked", "boxes", "other"})
	ready := c.issue(t, p, obj{"title": "Two boxes", "type_id": kind, "priority": "low", "description": "## Need\nCustomers wait\n\n- [ ] One\n- [ ] Two"})
	lacks := []obj{{"kind": "done", "name": "checked"}, {"kind": "done", "name": "boxes", "count": 2}}
	undone := c.send(t, "PATCH", issuePath(ready), obj{"status_id": status(p, "done")})
	undone.refused(t, 422, "done_unmet")
	same(t, "missing before done", undone.errorBody(t).(obj)["missing"], lacks)
	out = c.object(t, "POST", "/issues/bulk", obj{"ids": []any{ready["id"]}, "change": obj{"status_id": status(p, "done")}}, bulkResult)
	failed := objects(out["failed"])[0]
	same(t, "bulk before done", []any{num(out, "changed"), failed["code"], failed["missing"]}, []any{0, "done_unmet", lacks})
	w.callers[agentKey].send(t, "PATCH", issuePath(ready), obj{"status_id": status(p, "done"), "done_reason": "Fine"}).refused(t, 403, "session_required")
	c.object(t, "PATCH", issuePath(ready), obj{"status_id": status(p, "done"), "done_reason": "Not needed any more"}, "IssueDetail")

	// Dates of new issues, asked for in one step.
	d := w.newProject(t, nil)
	early := c.issue(t, d, obj{"title": "From before"})
	w.admin.call(t, "PUT", "/projects/"+str(d, "id")+"/standards/dates", obj{"required": true}, "ProjectStandard[]")
	d = c.object(t, "GET", "/projects/"+str(d, "id"), nil, "ProjectDetail")
	same(t, "switches", []any{d["standards"], d["standards_enabled"], d["dates"]}, []any{"inherit", false, "on"})
	same(t, "required", d["required_fields"].(obj)[issueType(d, "standard")], []string{"start_date", "due_date"})
	same(t, "an older issue", c.object(t, "GET", issuePath(early), nil, "IssueDetail")["standard_missing"], []any{})

	// Pages.
	w.admin.must(t, "PATCH", "/projects/"+str(p, "id"), obj{"standards": "on"})
	template := w.admin.object(t, "POST", "/workspaces/"+w.ws+"/templates", obj{"name": "Plan " + letters(4), "project_id": p["id"], "body": "## Goal\nOne sentence\n",
		"sections": []obj{{"heading": "Goal", "required": true}}}, "Template")
	page := c.page(t, p, obj{"template_id": template["id"], "body": template["body"]})
	same(t, "state of an incomplete page", page["state"], "draft")
	unmet(c.send(t, "PATCH", "/pages/"+str(page, "id"), obj{"state": "published"}), "section:Goal")
	c.must(t, "PATCH", "/pages/"+str(page, "id"), obj{"state": "published", "body": "## Goal\nShip it"})
	c.send(t, "PATCH", "/templates/"+str(template, "id"), obj{"name": "Mine"}).refused(t, 403, "forbidden")
}

// TestIssuePlan covers many issues in one call: once, again, and refused as a whole.
func TestIssuePlan(t *testing.T) {
	w := getWorld(t)
	p := w.newProject(t, nil)
	path := "/projects/" + str(p, "id") + "/issues/plan"
	outside := w.admin.issue(t, p, nil)
	plan := obj{"issue": obj{"title": "Import"}, "plan": []obj{
		{"ref": "page", "title": "The page", "blocked_by": []any{"api", outside["key"]}}, {"ref": "api", "title": "The API"}, {"title": "Alone", "parent": "none"}}}
	send := func(body obj) obj {
		t.Helper()
		return w.admin.object(t, "POST", path, body, answerOf("POST /projects/{id}/issues/plan"))
	}
	made := send(plan)
	issues := objects(made["issues"])
	same(t, "made", []any{made["already_created"], pluck(issues, "ref"), pluck(issues, "title")}, []any{false, []string{"", "page", "api", ""}, []string{"Import", "The page", "The API", "Alone"}})
	same(t, "parents", []any{w.admin.getIssue(t, str(issues[1], "id"))["parent_id"], w.admin.getIssue(t, str(issues[3], "id"))["parent_id"]}, []any{issues[0]["id"], nil})
	same(t, "blocked by", len(objects(w.admin.getIssue(t, str(issues[1], "id"))["links"])), 2)
	again := send(plan)
	same(t, "again", []any{again["already_created"], pluck(objects(again["issues"]), "id")}, []any{true, pluck(issues, "id")})

	bad := w.admin.send(t, "POST", path, obj{"issue": obj{"title": "Export"}, "plan": []obj{
		{"ref": "a", "title": "One", "parent": "b"}, {"ref": "b", "title": "Two", "priority": "high", "blocked_by": []string{"b"}}, {"title": ""}}})
	bad.refused(t, 422, "invalid")
	for _, part := range []string{"Entry 1 (ref \"a\"", "Entry 2 (ref \"b\"", "Entry 3: Title is required"} {
		if detail := str(bad.errorBody(t).(obj), "detail"); !strings.Contains(detail, part) {
			t.Errorf("the refusal lacks %q: %s", part, detail)
		}
	}
	w.admin.send(t, "POST", path, obj{"issue": obj{"title": "Export"}, "plan": []obj{}}).refused(t, 422, "invalid")
	same(t, "issues", num(w.admin.object(t, "GET", "/workspaces/"+w.ws+"/issues?project_id="+str(p, "id"), nil, issueList), "total"), 5)
}
