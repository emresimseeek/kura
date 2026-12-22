package contract

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"
)

func TestProjectSettings(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	c := w.callers[lead]
	p := w.newProject(t, nil)
	path := "/projects/" + str(p, "id")
	same(t, "access", []any{c.object(t, "GET", path, nil, "ProjectDetail")["access"], w.callers[member].object(t, "GET", path, nil, "ProjectDetail")["access"],
		w.callers[viewer].object(t, "GET", path, nil, "ProjectDetail")["access"]}, []any{"manage", "write", "read"})
	issues := w.callers[member]
	issue := issues.issue(t, p, nil)

	c.send(t, "PATCH", path, obj{"key": str(w.other, "key")}).refused(t, 409, "exists")
	c.send(t, "PATCH", path, obj{"key": "1A"}).refused(t, 422, "invalid")
	key := letters(6)
	same(t, "key", c.object(t, "PATCH", path, obj{"key": strings.ToLower(key)}, "ProjectDetail")["key"], key)
	same(t, "key of an issue", issues.getIssue(t, str(issue, "key"))["key"], key+"-1")

	// Statuses and types.
	made := c.object(t, "POST", path+"/statuses", obj{"name": "Review", "category": "in_progress", "color": "purple", "icon": "eye"}, "Status")
	c.send(t, "POST", path+"/statuses", obj{"name": "Odd", "category": "nonsense"}).refused(t, 422, "invalid")
	issues.must(t, "PATCH", issuePath(issue), obj{"status_id": made["id"]})
	c.send(t, "DELETE", "/statuses/"+str(made, "id"), nil).refused(t, 409, "in_use")
	c.send(t, "DELETE", "/statuses/"+str(made, "id")+"?move_to="+status(p, "todo"), nil).want(t, 204)
	same(t, "status after deleting it", issues.getIssue(t, str(issue, "id"))["status_id"], status(p, "todo"))
	c.send(t, "DELETE", "/statuses/"+status(p, "done"), nil).refused(t, 409, "needed")
	first := c.object(t, "PATCH", "/statuses/"+status(p, "done"), obj{"after_id": ""}, "Status")
	same(t, "first status", str(objects(c.object(t, "GET", path, nil, "ProjectDetail")["statuses"])[0], "id"), first["id"])

	// Transitions.
	c.object(t, "PATCH", path, obj{"description": "Checked"}, "ProjectDetail")
	c.call(t, "PUT", path+"/transitions", []obj{{"from_status_id": status(p, "todo"), "to_status_id": status(p, "in_progress"), "min_role": "member"},
		{"from_status_id": nil, "to_status_id": status(p, "done"), "min_role": "admin"}}, "Transition[]")
	issues.send(t, "PATCH", issuePath(issue), obj{"status_id": status(p, "backlog")}).refused(t, 409, "transition")
	issues.send(t, "POST", issuePath(issue)+"/move", obj{"status_id": status(p, "done")}).refused(t, 409, "transition")
	issues.must(t, "PATCH", issuePath(issue), obj{"status_id": status(p, "in_progress")})
	c.must(t, "PATCH", issuePath(issue), obj{"status_id": status(p, "done")})

	// People.
	w.admin.send(t, "PUT", path+"/members/"+w.callers[outsider].id, obj{"role": "member"}).refusedSomehow(t, 404, 422)
	w.admin.send(t, "PUT", path+"/members/"+w.callers[member].id, obj{"role": "owner"}).refused(t, 422, "invalid")

	// A key may change three fields of what its user manages, and nothing else.
	key1 := w.callers[noDeleteKey]
	key1.object(t, "PATCH", path, obj{"name": "By a program", "icon": "star"}, "ProjectDetail")
	key1.send(t, "PATCH", path, obj{"name": "By a program", "visibility": "public"}).refused(t, 403, "session_required")

	// The archive is read-only.
	c.object(t, "PATCH", path, obj{"archived": true}, "ProjectDetail")
	issues.send(t, "PATCH", issuePath(issue), obj{"title": "x"}).refused(t, 409, "archived")
	issues.send(t, "POST", path+"/issues", obj{"title": "x"}).refused(t, 409, "archived")
	c.send(t, "POST", path+"/statuses", obj{"name": "x", "category": "todo"}).refused(t, 409, "archived")
	if find(c.list(t, "/workspaces/"+w.ws+"/projects", "Project[]"), "id", str(p, "id")) != nil {
		t.Error("an archived project is in the plain list")
	}
	if find(c.list(t, "/workspaces/"+w.ws+"/projects?archived=true", "Project[]"), "id", str(p, "id")) == nil {
		t.Error("an archived project is not in the list with archived=true")
	}
	c.object(t, "PATCH", path, obj{"archived": false}, "ProjectDetail")
	issues.must(t, "PATCH", issuePath(issue), obj{"title": "Back"})
}

func TestWorkspaceMembers(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	boss := w.register(t, w.ws2, "founder", "member")
	ws := str(boss.object(t, "POST", "/workspaces", obj{"name": "Members"}, "Workspace"), "id")
	path := "/workspaces/" + ws
	boss.send(t, "PATCH", path+"/members/"+boss.id, obj{"role": "member"}).refused(t, 409, "last_owner")
	boss.send(t, "DELETE", path+"/members/"+boss.id, nil).refused(t, 409, "last_owner")
	boss.send(t, "POST", "/me/delete", obj{"password": password}).refused(t, 409, "last_owner")

	p := boss.object(t, "POST", path+"/projects", obj{"name": "Alpha", "key": letters(5)}, "ProjectDetail")
	hidden := boss.object(t, "POST", path+"/projects", obj{"name": "Beta", "key": letters(5)}, "ProjectDetail")
	c := w.srv.client("guest")
	c.email = w.newEmail()
	invitation := boss.object(t, "POST", path+"/invitations", obj{"email": c.email, "role": "member", "project_ids": []any{p["id"]}}, "Invitation & {url}")
	renewed := boss.object(t, "POST", "/invitations/"+str(invitation, "id")+"/renew", nil, "Invitation & {url}")
	c.send(t, "GET", "/invitations/"+tokenIn(str(invitation, "url")), nil).refused(t, 410, "expired")
	out := c.object(t, "POST", "/auth/register", obj{"name": "Guest", "email": c.email, "password": password, "invite": tokenIn(str(renewed, "url"))}, "Account")
	c.id = str(out, "id")
	same(t, "projects of a limited member", pluck(c.list(t, path+"/projects", "Project[]"), "id"), []string{str(p, "id")})
	c.send(t, "GET", "/projects/"+str(hidden, "id"), nil).refused(t, 404, "not_found")
	c.send(t, "POST", path+"/projects", obj{"name": "Mine"}).refused(t, 403, "forbidden")
	same(t, "email of somebody else for a limited member", find(memberUsers(c.list(t, path+"/members", "Member[]")), "id", boss.id)["email"], nil)
	issue := c.issue(t, p, obj{"assignee_id": c.id, "title": "Late", "due_date": "2020-01-01"})
	same(t, "this week", pluck(objects(c.object(t, "GET", path+"/home", nil, "Home")["this_week"]), "id"), []string{str(issue, "id")})

	c.send(t, "PATCH", path+"/members/"+c.id, obj{"role": "admin"}).refused(t, 403, "forbidden")
	boss.object(t, "PATCH", path+"/members/"+c.id, obj{"role": "admin", "limited": false}, "Member")
	c.object(t, "GET", "/projects/"+str(hidden, "id"), nil, "ProjectDetail")
	c.send(t, "PATCH", path+"/members/"+c.id, obj{"role": "owner"}).refused(t, 403, "forbidden")
	c.send(t, "DELETE", path, nil).refused(t, 403, "forbidden")

	// An agent never has more access than its owner, and leaves with them.
	agent := c.object(t, "POST", path+"/agents", obj{"name": "Helper"}, "Member")
	key := c.key(t, "helper", obj{"user_id": str(agent, "user", "id"), "scopes": allScopes})
	key.must(t, "PATCH", issuePath(issue), obj{"priority": "low"})
	boss.object(t, "PATCH", path+"/members/"+c.id, obj{"role": "viewer"}, "Member")
	key.send(t, "PATCH", issuePath(issue), obj{"priority": "high"}).refused(t, 403, "forbidden")
	c.send(t, "DELETE", path+"/members/"+c.id, nil).want(t, 204)
	key.send(t, "GET", issuePath(issue), nil).refused(t, 404, "not_found")
	c.send(t, "GET", path+"/members", nil).refused(t, 404, "not_found")
	same(t, "members", pluck(memberUsers(boss.list(t, path+"/members", "Member[]")), "id"), []string{boss.id})
	names := pluck(boss.list(t, path+"/people", "Person[]"), "name")
	sameSet(t, "people", names, []string{"Guest", "Helper", "Example founder"})
	boss.send(t, "PATCH", path, obj{"slug": "Not a slug!"}).refused(t, 422, "invalid")
}

func memberUsers(members []obj) []obj {
	var out []obj
	for _, m := range members {
		u, _ := m["user"].(obj)
		out = append(out, u)
	}
	return out
}

func TestSprintAndReports(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	c := w.callers[member]
	p := w.newProject(t, obj{"sprints_enabled": true})
	path := "/projects/" + str(p, "id")
	sprint := func(name string) obj {
		return c.object(t, "POST", path+"/sprints", obj{"name": name}, "Sprint")
	}
	one, two := sprint("One"), sprint("Two")
	start := "/sprints/" + str(one, "id") + "/start"
	today := time.Now().UTC() // The day of new accounts.
	dates := obj{"start_date": today.Format("2006-01-02"), "end_date": today.AddDate(0, 0, 6).Format("2006-01-02")}
	open := c.issue(t, p, obj{"sprint_id": one["id"], "estimate": 3})
	done := c.issue(t, p, obj{"sprint_id": one["id"], "estimate": 5})
	c.send(t, "POST", start, obj{}).refused(t, 422, "invalid")
	same(t, "state", c.object(t, "POST", start, dates, "Sprint")["state"], "active")
	c.send(t, "POST", "/sprints/"+str(two, "id")+"/start", dates).refused(t, 409, "exists")
	c.must(t, "PATCH", issuePath(done), obj{"status_id": status(p, "done")})
	down := c.object(t, "GET", "/sprints/"+str(one, "id")+"/burndown", nil, answerOf("GET /sprints/{id}/burndown"))
	days := objects(down["days"])
	same(t, "burndown", []any{down["unit"], down["total"], len(days), days[6]["remaining"], days[6]["ideal"]}, []any{"points", 8, 7, nil, 0})
	closed := c.object(t, "POST", "/sprints/"+str(one, "id")+"/close", obj{"move_open_to": two["id"]}, "Sprint")
	same(t, "closed sprint", []any{closed["state"], num(closed, "issue_count"), num(closed, "done_count")}, []any{"closed", 1, 1})
	same(t, "sprint of the open issue", c.getIssue(t, str(open, "id"))["sprint_id"], two["id"])
	c.send(t, "PATCH", "/sprints/"+str(one, "id"), obj{"name": "x"}).refused(t, 409, "wrong_state")
	velocity := c.list(t, path+"/velocity", answerOf("GET /projects/{id}/velocity"))
	same(t, "velocity", []any{len(velocity), velocity[0]["committed"]}, []any{1, 8})
	same(t, "issues of the active sprint", num(c.object(t, "GET", "/workspaces/"+w.ws+"/issues?sprint_id=active&project_id="+str(p, "id"), nil, issueList), "total"), 0)

	release := c.object(t, "POST", path+"/releases", obj{"name": "1.0"}, "Release & {skipped: string[]}")
	c.must(t, "PATCH", issuePath(done), obj{"release_ids": []any{release["id"]}})
	released := c.object(t, "PATCH", "/releases/"+str(release, "id"), obj{"state": "released"}, "Release")
	same(t, "release", []any{num(released, "issue_count"), num(released, "done_count"), released["released_at"] != nil}, []any{1, 1, true})
	c.send(t, "POST", path+"/releases", obj{"name": "1.0"}).refused(t, 409, "exists")
	c.send(t, "POST", "/releases/"+str(release, "id")+"/release", obj{}).refused(t, 409, "wrong_state")
	publish := answerOf("POST /projects/{id}/releases/publish")
	body := obj{"name": "1.1", "issue_keys": []any{open["key"], "NOPE-1"}}
	first := c.object(t, "POST", path+"/releases/publish", body, publish)
	same(t, "published", []any{first["published"], first["state"], num(first, "issue_count"), first["skipped"]}, []any{true, "released", 1, []any{"NOPE-1"}})
	again := c.object(t, "POST", path+"/releases/publish", body, publish)
	same(t, "published again", []any{again["published"], again["id"], again["released_at"]}, []any{false, first["id"], first["released_at"]})
}

func TestWiki(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	c, p := w.callers[member], w.other
	c.send(t, "POST", "/spaces/"+str(p, "space_id")+"/pages", obj{"title": ""}).refused(t, 422, "invalid")
	issue := c.issue(t, p, nil)
	page := c.page(t, p, obj{"title": "Guide", "body": "About " + str(issue, "key")})
	path := "/pages/" + str(page, "id")
	same(t, "state", page["state"], "published")
	same(t, "linked issue", str(objects(page["issues"])[0], "origin"), "mention")
	c.send(t, "DELETE", path+"/issues/"+str(issue, "id"), nil).want(t, 204)
	same(t, "a mentioned issue stays", len(objects(c.getPage(t, str(page, "id"))["issues"])), 1)
	c.must(t, "PATCH", path, obj{"body": "Nothing"})
	same(t, "links after the mention is gone", len(objects(c.getPage(t, str(page, "id"))["issues"])), 0)

	out := c.object(t, "PATCH", path, obj{"body": "Second text", "revision": 2, "note": "Why"}, "Page")
	same(t, "revision", out["revision"], 3)
	c.send(t, "PATCH", path, obj{"body": "Old copy", "revision": 1}).refused(t, 409, "stale")
	same(t, "revision after an icon", c.object(t, "PATCH", path, obj{"icon": "book"}, "Page")["revision"], 3)
	revisions := c.list(t, path+"/revisions", "Revision[]")
	same(t, "revisions", []any{len(revisions), revisions[0]["note"], revisions[0]["revision"]}, []any{3, "Why", 3})
	if _, has := revisions[0]["body"]; has {
		t.Error("the list of revisions has the texts")
	}
	same(t, "first text", c.object(t, "GET", path+"/revisions/1", nil, "Revision")["body"], "About "+str(issue, "key"))
	out = c.object(t, "POST", path+"/restore", obj{"revision": 2}, "Page")
	same(t, "restored version", []any{out["body"], out["revision"]}, []any{"Nothing", 4})

	// Drafts exist only for people who can write.
	draft := c.page(t, p, obj{"title": "Draft " + letters(8), "state": "draft", "parent_id": page["id"]})
	draftPath := "/pages/" + str(draft, "id")
	upload := c.send(t, "POST", draftPath+"/files", textFile("secret")).want(t, 200).decode(t, "File").(obj)
	view := w.callers[viewer]
	view.send(t, "GET", draftPath, nil).refused(t, 404, "not_found")
	view.send(t, "GET", "/files/"+str(upload, "id"), nil).refused(t, 404, "not_found")
	if find(view.list(t, "/spaces/"+str(p, "space_id")+"/pages", "PageNode[]"), "id", str(draft, "id")) != nil {
		t.Error("a viewer sees a draft in the tree")
	}
	search := answerOf("GET /workspaces/{id}/search")
	same(t, "a draft in the search of a viewer", len(view.list(t, "/workspaces/"+w.ws+"/search?q="+q(str(draft, "title")), search)), 0)
	same(t, "a draft in the search of its author", len(c.list(t, "/workspaces/"+w.ws+"/search?q="+q(str(draft, "title")), search)), 1)
	c.must(t, "PATCH", draftPath, obj{"state": "published"})
	view.object(t, "GET", draftPath, nil, "Page")

	// Moves.
	c.send(t, "POST", path+"/move", obj{"parent_id": draft["id"]}).refused(t, 422, "invalid")
	same(t, "top level", c.object(t, "POST", draftPath+"/move", obj{"parent_id": "", "after_id": page["id"]}, "PageNode")["parent_id"], nil)
	c.must(t, "POST", draftPath+"/move", obj{"parent_id": page["id"]})
	moved := c.object(t, "POST", path+"/move", obj{"space_id": w.proj["space_id"]}, "PageNode")
	same(t, "space", []any{moved["space_id"], c.getPage(t, str(draft, "id"))["space_id"]}, []any{w.proj["space_id"], w.proj["space_id"]})
	w.callers[limitedThere].send(t, "GET", draftPath, nil).refused(t, 404, "not_found")
	c.must(t, "PATCH", path, obj{"archived": true})
	if c.getPage(t, str(draft, "id"))["archived_at"] == nil {
		t.Error("archiving a page left the pages below")
	}
}

func TestCommentsAndFiles(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	c, p := w.callers[member], w.other
	issue := c.issue(t, p, nil)
	path := issuePath(issue)
	first := c.comment(t, path, "First")
	reply := c.object(t, "POST", path+"/comments", obj{"body": "Reply", "parent_id": first["id"]}, "Comment")
	second := w.callers[lead].object(t, "POST", path+"/comments", obj{"body": "Reply to the reply", "parent_id": reply["id"]}, "Comment")
	same(t, "thread", second["parent_id"], first["id"])
	c.send(t, "POST", path+"/comments", obj{"body": "  "}).refused(t, 422, "invalid")
	w.callers[lead].send(t, "PATCH", "/comments/"+str(first, "id"), obj{"body": "Not mine"}).refused(t, 403, "forbidden")
	if out := c.object(t, "PATCH", "/comments/"+str(first, "id"), obj{"body": "Changed"}, "Comment"); out["edited_at"] == nil {
		t.Error("a changed comment has no edited_at")
	}
	if out := w.callers[lead].object(t, "PATCH", "/comments/"+str(first, "id"), obj{"resolved": true}, "Comment"); out["resolved_at"] == nil {
		t.Error("a resolved comment has no resolved_at")
	}
	c.send(t, "DELETE", "/comments/"+str(second, "id"), nil).refused(t, 403, "forbidden")
	c.send(t, "DELETE", "/comments/"+str(first, "id"), nil).want(t, 204)
	left := c.list(t, path+"/comments", "Comment[]")
	same(t, "a deleted comment with replies", []any{len(left), left[0]["body"], left[0]["author_id"]}, []any{3, "", nil})

	png := c.send(t, "POST", path+"/files", pngFile(t)).want(t, 200).decode(t, "File").(obj)
	r := c.send(t, "GET", "/files/"+str(png, "id"), nil).want(t, 200)
	same(t, "image", []string{r.header.Get("Content-Type"), r.header.Get("X-Content-Type-Options"), r.header.Get("Content-Security-Policy")},
		[]string{"image/png", "nosniff", "default-src 'none'; sandbox"})
	if !strings.HasPrefix(r.header.Get("Cache-Control"), "private") || !bytes.Equal(r.body, pngFile(t).content) {
		t.Error("the image came back with another content or a public cache")
	}
	r = c.send(t, "GET", "/files/"+str(png, "id")+"?download=1", nil).want(t, 200)
	if !strings.HasPrefix(r.header.Get("Content-Disposition"), "attachment") {
		t.Error("download=1 does not download")
	}
	page := c.send(t, "POST", path+"/files", upload{name: "ä\"<b>.html", mimeType: "text/html", content: []byte("<script>alert(1)</script>")}).want(t, 200).decode(t, "File").(obj)
	r = c.send(t, "GET", "/files/"+str(page, "id"), nil).want(t, 200)
	if r.header.Get("Content-Type") != "application/octet-stream" || !strings.HasPrefix(r.header.Get("Content-Disposition"), "attachment") {
		t.Errorf("an uploaded page is served as %s, %s", r.header.Get("Content-Type"), r.header.Get("Content-Disposition"))
	}
	sameSet(t, "files of the issue", pluck(objects(c.getIssue(t, str(issue, "id"))["files"]), "id"), []string{str(png, "id"), str(page, "id")})
	c.send(t, "DELETE", "/files/"+str(png, "id"), nil).want(t, 204)
	c.send(t, "GET", "/files/"+str(png, "id"), nil).refused(t, 404, "not_found")

	// Not saved yet: only the uploader can read it.
	loose := c.send(t, "POST", "/workspaces/"+w.ws+"/files", pngFile(t)).want(t, 200).decode(t, "File").(obj)
	w.callers[lead].send(t, "GET", "/files/"+str(loose, "id"), nil).refused(t, 404, "not_found")
	c.issue(t, p, obj{"description": "![](/api/v1/files/" + str(loose, "id") + ")"})
	w.callers[lead].send(t, "GET", "/files/"+str(loose, "id"), nil).want(t, 200)
}

func TestTooLarge(t *testing.T) {
	t.Parallel()
	s := ownServer(t, map[string]string{"KURA_MAX_UPLOAD_MB": "1"})
	c := s.client("first person")
	c.setup(t, "ada@example.com")
	same(t, "max_upload_bytes", num(c.object(t, "GET", "/instance", nil, instance), "max_upload_bytes"), 1<<20)
	ws := "/workspaces/" + str(c.list(t, "/workspaces", "Workspace[]")[0], "id")
	big := upload{name: "big.txt", mimeType: "text/plain", content: bytes.Repeat([]byte("x"), 1<<20+1)}
	c.send(t, "POST", ws+"/files", big).refused(t, 413, "too_large")
	big.content = big.content[1:]
	c.send(t, "POST", ws+"/files", big).want(t, 200)
	p := c.object(t, "POST", ws+"/projects", obj{"name": "Nova"}, "ProjectDetail") // The key is made from the name.
	c.send(t, "POST", "/projects/"+str(p, "id")+"/issues", obj{"title": "x", "description": strings.Repeat("x", 500_001)}).refused(t, 422, "invalid")
	c.send(t, "POST", "/projects/"+str(p, "id")+"/issues", obj{"title": "x", "description": strings.Repeat("x", 2<<20)}).refused(t, 413, "too_large")
}

func TestExportAndImport(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	c := w.callers[member]
	p := w.newProject(t, obj{"standards": "on"})
	path := "/projects/" + str(p, "id")
	epic := c.issue(t, p, obj{"title": "Epic, with \"signs\"", "type_id": issueType(p, "epic")})
	issue := c.issue(t, p, obj{"title": "=1+1", "description": "Ünï", "priority": "high", "assignee_id": c.id, "parent_id": epic["id"], "estimate": 2, "due_date": "2031-02-03"})
	c.comment(t, issuePath(issue), "Kept")
	page := c.page(t, p, obj{"title": "Handbook", "body": "See " + str(issue, "key")})
	c.page(t, p, obj{"title": "Below", "parent_id": page["id"]})
	doc := c.send(t, "GET", path+"/export?format=json", nil).want(t, 200)
	var content obj
	if err := json.Unmarshal(doc.body, &content); err != nil {
		t.Fatal(err)
	}
	same(t, "format", []any{content["format"], content["version"]}, []any{"kura", 1})

	const shape = "{project_id: id, created: int, incomplete: int, failed: {row?: int, id?, detail: id}[]}"
	importing := func(by *client, name string, raw []byte, fields map[string]string) *response {
		t.Helper()
		return by.send(t, "POST", "/workspaces/"+w.ws+"/import", upload{name: name, mimeType: "application/octet-stream", content: raw, fields: fields})
	}
	importing(c, "p.json", doc.body, nil).refused(t, 409, "exists")
	key := letters(6)
	out := importing(c, "p.json", doc.body, map[string]string{"key": key}).want(t, 200).decode(t, shape).(obj)
	same(t, "created", num(out, "created"), 2)
	twin := c.getIssue(t, key+"-2")
	same(t, "imported issue", []any{twin["title"], twin["description"], twin["priority"], twin["assignee_id"], twin["due_date"], num(twin, "comment_count"), str(twin, "parent", "title")},
		[]any{"=1+1", "Ünï", "high", c.id, "2031-02-03", 1, epic["title"]})
	if twin["id"] == issue["id"] {
		t.Error("an import kept the ID")
	}
	same(t, "via", c.list(t, issuePath(twin)+"/history", "Event[]")[0]["via"], "import")
	again := c.object(t, "GET", "/projects/"+str(out, "project_id"), nil, "ProjectDetail")
	same(t, "pages", pluck(c.list(t, "/spaces/"+str(again, "space_id")+"/pages", "PageNode[]"), "title"), []string{"Handbook", "Below"})

	// Limited people cannot make projects, and nonsense is not a project.
	importing(w.callers[limitedThere], "p.json", doc.body, map[string]string{"key": letters(6)}).refused(t, 403, "forbidden")
	importing(c, "p.json", []byte(`{"format": "else"}`), nil).refused(t, 422, "invalid")

	csv := c.send(t, "GET", path+"/export?format=csv", nil).want(t, 200)
	lines := string(csv.body)
	for _, want := range []string{"key,title,description,type,status,priority,assignee_email,parent_key,sprint,estimate,start_date,due_date,labels", "'=1+1", `"Epic, with ""signs"""`, c.email} {
		if !strings.Contains(lines, want) {
			t.Errorf("CSV: %q is missing in\n%s", want, lines)
		}
	}
	if view := string(w.callers[viewer].send(t, "GET", path+"/export?format=csv", nil).want(t, 200).body); strings.Contains(view, c.email) {
		t.Error("a viewer gets email addresses in the export")
	}
	to := w.newProject(t, nil)
	out = importing(c, "p.csv", csv.body, map[string]string{"project_id": str(to, "id")}).want(t, 200).decode(t, shape).(obj)
	same(t, "created from CSV", []any{num(out, "created"), len(objects(out["failed"]))}, []any{2, 0})
	list := objects(c.object(t, "GET", "/workspaces/"+w.ws+"/issues?sort=number&project_id="+str(to, "id"), nil, issueList)["items"])
	same(t, "titles from CSV", pluck(list, "title"), []string{str(epic, "title"), "=1+1"})
	same(t, "from CSV", []any{list[1]["parent_id"], list[1]["assignee_id"], list[1]["priority"]}, []any{list[0]["id"], c.id, "high"})
	out = importing(c, "p.csv", []byte("title,assignee_email\nOnly,nobody@example.com\n"), map[string]string{"project_id": str(to, "id")}).want(t, 200).decode(t, shape).(obj)
	same(t, "an unknown person", []any{num(out, "created"), len(objects(out["failed"]))}, []any{1, 1})

	raw := c.send(t, "GET", path+"/export?format=markdown", nil).want(t, 200)
	same(t, "files of the wiki", zipNames(t, raw.body), []string{"Handbook.md", "Handbook/Below.md"})
	same(t, "files of the space", zipNames(t, c.send(t, "GET", "/spaces/"+str(p, "space_id")+"/export", nil).want(t, 200).body), []string{"Handbook.md", "Handbook/Below.md"})
	c.send(t, "GET", path+"/export?format=nonsense", nil).refused(t, 422, "invalid")
}

func zipNames(t *testing.T, raw []byte) []string {
	t.Helper()
	z, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, f := range z.File {
		if strings.HasSuffix(f.Name, "/") {
			continue
		}
		in, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.Copy(io.Discard, in); err != nil {
			t.Errorf("%s: %v", f.Name, err)
		}
		out = append(out, f.Name)
	}
	return out
}

func TestAdministration(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	boss := w.admin
	email := w.newEmail()
	made := boss.object(t, "POST", "/admin/users", obj{"name": "Made Person", "email": email}, "{user: AdminUser, url}")
	id := str(made, "user", "id")
	c := w.srv.client("made")
	c.email, c.id = email, id
	c.send(t, "POST", "/auth/reset-password", obj{"token": tokenIn(str(made, "url")), "password": password}).want(t, 204)
	c.login(t, email, password, "").want(t, 200)
	boss.send(t, "POST", "/admin/users", obj{"name": "Twin", "email": email}).refused(t, 409, "exists")
	same(t, "search for people", pluck(boss.list(t, "/admin/users?q="+q(email), "AdminUser[]"), "id"), []string{id})

	key := c.key(t, "key", obj{"scopes": []string{"read"}})
	keys := boss.list(t, "/admin/users/"+id+"/api-keys", "ApiKey[]")
	boss.send(t, "DELETE", "/admin/users/"+id+"/api-keys/"+str(keys[0], "id"), nil).want(t, 204)
	key.send(t, "GET", "/me", nil).refused(t, 401, "bad_key")
	boss.send(t, "DELETE", "/admin/users/"+id+"/sessions", nil).want(t, 204)
	if c.signedIn(t) {
		t.Error("the session works after the administrator ended it")
	}

	// Being an administrator does not open workspaces, but can repair them.
	c.login(t, email, password, "").want(t, 200)
	ws := str(c.object(t, "POST", "/workspaces", obj{"name": "Theirs"}, "Workspace"), "id")
	boss.send(t, "GET", "/workspaces/"+ws+"/projects", nil).refused(t, 404, "not_found")
	boss.object(t, "PUT", "/admin/workspaces/"+ws+"/members/"+boss.id, obj{"role": "owner"}, "Member")
	boss.list(t, "/workspaces/"+ws+"/projects", "Project[]")
	boss.send(t, "DELETE", "/admin/workspaces/"+ws, nil).want(t, 204)
	c.send(t, "GET", "/workspaces/"+ws+"/projects", nil).refused(t, 404, "not_found")

	defer boss.must(t, "PATCH", "/admin/settings", obj{"workspace_creation": "everyone", "name": ""})
	out := boss.object(t, "PATCH", "/admin/settings", obj{"workspace_creation": "admins", "name": "Example tracker"}, settings)
	same(t, "name", out["name"], "Example tracker")
	c.send(t, "POST", "/workspaces", obj{"name": "x"}).refused(t, 403, "forbidden")
	boss.send(t, "PATCH", "/admin/settings", obj{"google": true}).refused(t, 422, "invalid")
	boss.send(t, "PATCH", "/admin/settings", obj{"oidc_join": true}).refused(t, 422, "invalid")
	boss.send(t, "PATCH", "/admin/settings", obj{"require_email_verification": true}).refusedSomehow(t, 409, 422)
	same(t, "name in /instance", c.object(t, "GET", "/instance", nil, instance)["name"], "Example tracker")

	boss.send(t, "DELETE", "/admin/users/"+id, nil).want(t, 204)
	if c.signedIn(t) {
		t.Error("a deleted account is signed in")
	}
	log := boss.list(t, "/admin/audit?action=user&target_id="+id, answerOf("GET /admin/audit"))
	if len(log) < 2 {
		t.Fatalf("want the audit log to name what happened to the account, got %d entries", len(log))
	}
	same(t, "name in the audit log after deleting", []any{log[0]["target_name"], log[0]["actor_id"]}, []any{"Made Person", boss.id})
}

// TestKeysOfTwoWorkspaces: the same key can be in two workspaces.
func TestKeysOfTwoWorkspaces(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	c := w.admin
	key := letters(6)
	ids := map[string]string{}
	for _, ws := range []string{w.ws, w.ws2} {
		p := c.object(t, "POST", "/workspaces/"+ws+"/projects", obj{"name": "Twin", "key": key}, "ProjectDetail")
		ids[ws] = str(c.issue(t, p, nil), "id")
	}
	c.send(t, "GET", "/issues/"+key+"-1", nil).refused(t, 409, "ambiguous")
	for ws, id := range ids {
		same(t, "issue", str(c.getIssue(t, key+"-1?workspace_id="+ws), "id"), id)
	}
	same(t, "issue for somebody in one of them", str(w.callers[member].getIssue(t, key+"-1"), "id"), ids[w.ws])
	c.send(t, "POST", "/workspaces/"+w.ws+"/projects", obj{"name": "Twin", "key": key}).refused(t, 409, "exists")
	p := c.object(t, "POST", "/workspaces/"+w.ws+"/projects", obj{"name": "Going"}, "ProjectDetail")
	c.send(t, "POST", "/projects/"+str(p, "id")+"/move", obj{"workspace_id": w.ws2, "key": key}).refused(t, 409, "exists")
	moved := c.object(t, "POST", "/projects/"+str(p, "id")+"/move", obj{"workspace_id": w.ws2}, "{project: ProjectDetail, unassigned: int}")
	same(t, "workspace", str(moved, "project", "workspace_id"), w.ws2)
}
