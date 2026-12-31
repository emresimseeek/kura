package contract

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// live is an open connection to /live. Its messages are decoded in the
// background; messages is closed with the connection.
type live struct {
	conn     *websocket.Conn
	messages chan obj
}

func (c *client) live(t *testing.T) *live {
	t.Helper()
	return c.liveSince(t, "")
}

// liveSince also asks for the messages of a time before the connection.
func (c *client) liveSince(t *testing.T, query string) *live {
	t.Helper()
	header := http.Header{"X-Forwarded-For": {c.ip}, "Origin": {c.srv.url}}
	if c.cookie != nil {
		header.Set("Cookie", c.cookie.String())
	}
	conn, resp, err := websocket.Dial(t.Context(), c.srv.url+"/api/v1/live"+query, &websocket.DialOptions{HTTPHeader: header})
	if err != nil {
		t.Fatalf("GET /live as %s: %v", c.name, err)
	}
	if resp != nil {
		recordFlowCall(t, "GET", "/live", false, resp.StatusCode)
	}
	t.Cleanup(func() { conn.CloseNow() })
	l := &live{conn, make(chan obj, 100)}
	go func() {
		defer close(l.messages)
		for {
			_, raw, err := conn.Read(context.Background())
			if err != nil {
				return
			}
			var m obj
			if json.Unmarshal(raw, &m) != nil {
				m = obj{"kind": "not JSON: " + string(raw)}
			}
			l.messages <- m
		}
	}()
	return l
}

// until collects messages up to the first one that ok accepts.
func (l *live) until(t *testing.T, what string, ok func(m obj) bool) []obj {
	t.Helper()
	var got []obj
	for deadline := time.After(10 * time.Second); ; {
		select {
		case m, open := <-l.messages:
			if !open {
				t.Fatalf("the connection closed before %s", what)
			}
			if got = append(got, m); ok(m) {
				return got
			}
		case <-deadline:
			t.Fatalf("%s did not arrive within 10 seconds, only %v", what, got)
		}
	}
}

func (l *live) closed(t *testing.T, after string) {
	t.Helper()
	for deadline := time.After(10 * time.Second); ; {
		select {
		case _, open := <-l.messages:
			if !open {
				return
			}
		case <-deadline:
			t.Errorf("the connection is still open 10 seconds after %s", after)
			return
		}
	}
}

func TestLiveReachesOnlyPeopleWithAccess(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	for _, p := range []persona{signedOut, readKey, adminKey} {
		code, status := "session_required", 403
		if p == signedOut {
			code, status = "unauthenticated", 401
		}
		w.callers[p].send(t, "GET", "/live", nil).refused(t, status, code)
	}

	in, out := w.callers[member].live(t), w.callers[limitedThere].live(t)
	stranger := w.callers[outsider].live(t)
	author := w.callers[lead]
	secret := str(author.issue(t, w.proj, nil), "id")
	author.comment(t, "/issues/"+secret, "Only for people in this project")
	seen := str(author.issue(t, w.other, nil), "id")
	about := func(id string) func(obj) bool { return func(m obj) bool { return m["issue_id"] == id } }

	got := in.until(t, "the second issue", about(seen))
	kinds := []string{}
	for _, m := range got {
		if m["issue_id"] == secret {
			kinds = append(kinds, str(m, "kind"))
			same(t, "message", []any{m["workspace_id"], m["project_id"], m["actor_id"]}, []any{w.ws, w.proj["id"], author.id})
		}
		for k := range m {
			if !strings.Contains(" kind workspace_id project_id issue_id page_id actor_id build ", " "+k+" ") {
				t.Errorf("a live message has %s, which the document does not name", k)
			}
		}
	}
	if joined := strings.Join(kinds, " "); !strings.Contains(joined, "issue.created") || !strings.Contains(joined, "comment.created") {
		t.Errorf("want issue.created and comment.created, got %v", kinds)
	}
	for _, m := range out.until(t, "the issue of the other project", about(seen)) {
		if m["project_id"] == w.proj["id"] {
			t.Errorf("somebody without access heard %v", m)
		}
	}

	// A notification reaches only its receiver.
	author.must(t, "PATCH", "/issues/"+seen, obj{"assignee_id": w.callers[member].id})
	in.until(t, "the notification", func(m obj) bool { return m["kind"] == "notification" })
	author.must(t, "PATCH", "/issues/"+seen, obj{"title": "Changed"})
	last := func(m obj) bool { return m["issue_id"] == seen && m["kind"] == "issue.updated" }
	for _, m := range out.until(t, "the last change", last) {
		if m["kind"] == "notification" {
			t.Error("somebody else heard of a notification")
		}
	}
	page := str(w.callers[outsider].object(t, "POST", "/workspaces/"+w.ws2+"/projects", obj{"name": "Else", "key": newKey()}, "ProjectDetail"), "id")
	for _, m := range stranger.until(t, "news of the own workspace", func(m obj) bool { return m["project_id"] == page }) {
		if m["workspace_id"] == w.ws {
			t.Errorf("another workspace heard %v", m)
		}
	}

	person := w.register(t, w.ws, "person", "member")
	session := person.live(t)
	person.send(t, "POST", "/auth/logout", nil).want(t, 204)
	session.closed(t, "logout")
	person = w.register(t, w.ws, "person", "member")
	session = person.live(t)
	w.admin.must(t, "PATCH", "/admin/users/"+person.id, obj{"disabled": true})
	session.closed(t, "disabling the account")

	person = w.register(t, w.ws, "person", "member")
	session = person.live(t)
	w.admin.must(t, "DELETE", "/workspaces/"+w.ws+"/members/"+person.id, nil)
	session.closed(t, "removing the member")
}

func TestPublicProject(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	nobody, author := w.callers[signedOut], w.callers[lead]
	p := w.newProject(t, obj{"visibility": "public"})
	path := "/public/projects/" + str(p, "id")
	field := str(w.admin.object(t, "POST", "/projects/"+str(p, "id")+"/fields", obj{"name": "Customer", "type": "text"}, "CustomField"), "id")
	used := str(w.admin.object(t, "POST", "/workspaces/"+w.ws+"/labels", obj{"name": "used " + letters(6), "color": "red"}, "Label"), "id")
	w.admin.object(t, "POST", "/workspaces/"+w.ws+"/labels", obj{"name": "unused " + letters(6), "color": "red"}, "Label")

	first := author.issue(t, p, obj{"title": "First", "description": "For everyone<!-- Hidden hint -->", "label_ids": []string{used}, "assignee_id": author.id,
		"fields": obj{field: "Hidden customer"}})
	second := author.issue(t, p, obj{"title": "Second"})
	child := author.issue(t, p, obj{"title": "Child", "type_id": issueType(p, "subtask"), "parent_id": first["id"]})
	author.comment(t, "/issues/"+str(first, "id"), "Hidden comment")
	archived, trashed := author.issue(t, p, nil), author.issue(t, p, nil)
	author.must(t, "PATCH", "/issues/"+str(archived, "id"), obj{"archived": true})
	author.must(t, "DELETE", "/issues/"+str(trashed, "id"), nil)

	project := nobody.object(t, "GET", path, nil, "PublicProject")
	same(t, "labels", pluck(objects(project["labels"]), "id"), []string{used})
	list := nobody.object(t, "GET", path+"/issues", nil, answerOf("GET /public/projects/{id}/issues"))
	sameSet(t, "public issues", pluck(objects(list["items"]), "id"), []string{str(first, "id"), str(second, "id"), str(child, "id")})
	same(t, "total", num(list, "total"), 3)
	list = nobody.object(t, "GET", path+"/issues?limit=1&offset=1&assignee_id=none", nil, answerOf("GET /public/projects/{id}/issues"))
	same(t, "second of the list", []any{pluck(objects(list["items"]), "title"), num(list, "total")}, []any{[]string{"Second"}, 3})
	one := nobody.object(t, "GET", path+"/issues/"+str(first, "id"), nil, "PublicIssue & {description}")
	same(t, "description", one["description"], "For everyone")
	same(t, "by key", nobody.object(t, "GET", path+"/issues/"+str(first, "key"), nil, "PublicIssue & {description}"), one)
	body := string(nobody.send(t, "GET", path+"/issues/"+str(first, "id"), nil).body) + string(nobody.send(t, "GET", path+"/issues", nil).body)
	for _, hidden := range []string{"Hidden", author.id, field, "comment"} {
		if strings.Contains(body, hidden) {
			t.Errorf("a public answer contains %q", hidden)
		}
	}
	for _, id := range []string{str(archived, "id"), str(trashed, "id"), str(author.issue(t, w.proj, nil), "id")} {
		nobody.send(t, "GET", path+"/issues/"+id, nil).refused(t, 404, "not_found")
	}
	// One address reads as often as any other public route allows, and is told to wait then.
	eager := w.srv.client("eager visitor")
	for range 120 {
		eager.send(t, "GET", path, nil).want(t, 200)
	}
	for _, below := range []string{"", "/issues", "/issues/" + str(first, "id")} {
		eager.send(t, "GET", path+below, nil).refused(t, 429, "rate_limited")
	}
	// Everything but the public page still needs an account with access.
	nobody.send(t, "GET", "/projects/"+str(p, "id"), nil).refused(t, 401, "unauthenticated")
	w.callers[outsider].send(t, "GET", "/projects/"+str(p, "id"), nil).refused(t, 404, "not_found")

	for _, change := range []obj{{"archived": true}, {"archived": false, "visibility": "private"}, {"visibility": "workspace"}} {
		w.admin.must(t, "PATCH", "/projects/"+str(p, "id"), change)
		for _, below := range []string{"", "/issues", "/issues/" + str(first, "id")} {
			nobody.send(t, "GET", path+below, nil).refused(t, 404, "not_found")
		}
	}
}

func TestPublicReleaseNotes(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	nobody, author := w.callers[signedOut], w.callers[lead]
	p := w.newProject(t, obj{"name": "Secret Proj " + letters(6)})
	pid := str(p, "id")
	path := "/public/projects/" + pid + "/releases"

	// Off by default, identical 404 to an unknown project and without project name.
	offRes := nobody.send(t, "GET", path, nil)
	offRes.refused(t, 404, "not_found")
	missingRes := nobody.send(t, "GET", "/public/projects/"+unknownID+"/releases", nil)
	missingRes.refused(t, 404, "not_found")
	same(t, "off vs missing body", string(offRes.body), string(missingRes.body))
	if strings.Contains(string(offRes.body), str(p, "name")) {
		t.Fatalf("off 404 leaked project name: %s", offRes.body)
	}

	// API key and agent cannot enable public release notes.
	w.callers[agentKey].send(t, "PATCH", "/projects/"+pid, obj{"public_release_notes": true}).refused(t, 403, "forbidden")
	ownerKey := w.admin.key(t, "rel-notes-owner", obj{"scopes": allScopes})
	ownerKey.send(t, "PATCH", "/projects/"+pid, obj{"public_release_notes": true}).refused(t, 403, "session_required")

	// The preview answers while the switch is off, to a signed-in manager only.
	preview := "/projects/" + pid + "/public-releases-preview"
	w.admin.object(t, "GET", preview+"?limit=1", nil, answerOf("GET /projects/{id}/public-releases-preview"))
	w.admin.send(t, "GET", preview+"?limit=many", nil).refused(t, 422, "invalid")
	ownerKey.send(t, "GET", preview, nil).refused(t, 403, "session_required")
	nobody.send(t, "GET", preview, nil).refused(t, 401, "unauthenticated")
	nobody.send(t, "GET", path, nil).refused(t, 404, "not_found")

	// Signed-in manager enables public release notes.
	w.admin.must(t, "PATCH", "/projects/"+pid, obj{"public_release_notes": true})

	is := author.issue(t, p, obj{"title": "PrivateIssueTitle"})
	pg := author.page(t, p, obj{"title": "PrivatePageTitle", "body": "hidden"})
	file := rawObject(t, author, "POST", "/issues/"+str(is, "id")+"/files", upload{name: "private-file.pdf", mimeType: "application/pdf", content: []byte("secret")})
	notes := strings.Join([]string{
		"Released cleanly.<!-- hidden comment -->",
		"Issue: [PrivateIssueTitle](/i/" + str(is, "id") + ") " + str(is, "key"),
		"Page: [PrivatePageTitle](/p/" + str(pg, "id") + ")",
		"File: ![private-file.pdf](" + str(file, "url") + ")",
	}, "\n")
	released := w.admin.object(t, "POST", "/projects/"+pid+"/releases", obj{
		"name":         "v1.0.0",
		"state":        "released",
		"release_date": "2030-03-01",
		"notes":        notes,
	}, "Release & {skipped: string[]}")
	rid := str(released, "id")
	planned := w.admin.object(t, "POST", "/projects/"+pid+"/releases", obj{"name": "v2.0.0", "state": "planned", "notes": "Future"}, "Release & {skipped: string[]}")
	archived := w.admin.object(t, "POST", "/projects/"+pid+"/releases", obj{"name": "v0.9.0", "state": "archived", "notes": "Old"}, "Release & {skipped: string[]}")

	listResp := nobody.send(t, "GET", path, nil)
	listResp.want(t, 200)
	same(t, "cache-control", listResp.header.Get("Cache-Control"), "no-store")
	same(t, "x-robots-tag", listResp.header.Get("X-Robots-Tag"), "noindex")
	list := nobody.object(t, "GET", path+"?limit=1&offset=0", nil, answerOf("GET /public/projects/{id}/releases"))
	same(t, "only released listed", pluck(objects(list["items"]), "id"), []string{rid})
	same(t, "total count", list["total"], float64(1))
	emptyPage := nobody.object(t, "GET", path+"?limit=1&offset=1", nil, answerOf("GET /public/projects/{id}/releases"))
	same(t, "offset past end", len(objects(emptyPage["items"])), 0)
	same(t, "offset total count", emptyPage["total"], float64(1))

	detail := nobody.object(t, "GET", path+"/"+rid, nil, answerOf("GET /public/projects/{id}/releases/{release}"))
	mdResp := nobody.send(t, "GET", path+"/"+rid+"/markdown", nil)
	mdResp.want(t, 200)
	same(t, "md cache-control", mdResp.header.Get("Cache-Control"), "no-store")
	same(t, "md x-robots-tag", mdResp.header.Get("X-Robots-Tag"), "noindex")
	if !strings.HasPrefix(mdResp.header.Get("Content-Type"), "text/markdown") {
		t.Fatalf("markdown Content-Type = %q", mdResp.header.Get("Content-Type"))
	}

	gotJSON := str(detail, "notes")
	gotMD := string(mdResp.body)
	for _, hidden := range []string{"hidden comment", "PrivateIssueTitle", str(is, "key"), str(is, "id"), "PrivatePageTitle", str(pg, "id"), "private-file.pdf", str(file, "id")} {
		if strings.Contains(gotJSON, hidden) {
			t.Errorf("JSON notes leaked %q: %s", hidden, gotJSON)
		}
		if strings.Contains(gotMD, hidden) {
			t.Errorf("Markdown leaked %q: %s", hidden, gotMD)
		}
	}
	if !strings.Contains(gotMD, gotJSON) {
		t.Errorf("Markdown did not reuse filtered JSON notes:\nJSON: %q\nMD: %q", gotJSON, gotMD)
	}
	for _, hiddenRel := range []string{str(planned, "id"), str(archived, "id")} {
		nobody.send(t, "GET", path+"/"+hiddenRel, nil).refused(t, 404, "not_found")
		nobody.send(t, "GET", path+"/"+hiddenRel+"/markdown", nil).refused(t, 404, "not_found")
	}

	// Turning it off takes effect immediately.
	w.admin.must(t, "PATCH", "/projects/"+pid, obj{"public_release_notes": false})
	nobody.send(t, "GET", path, nil).refused(t, 404, "not_found")
	nobody.send(t, "GET", path+"/"+rid, nil).refused(t, 404, "not_found")
	nobody.send(t, "GET", path+"/"+rid+"/markdown", nil).refused(t, 404, "not_found")
}

func TestPublicWiki(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	nobody, author := w.callers[signedOut], w.callers[lead]
	p := w.newProject(t, obj{"name": "Secret Wiki " + letters(6)})
	spaceID := str(p, "space_id")
	treePath := "/public/spaces/" + spaceID + "/pages"

	// Off by default, identical 404 to an unknown space and without space name.
	offRes := nobody.send(t, "GET", treePath, nil)
	offRes.refused(t, 404, "not_found")
	missingRes := nobody.send(t, "GET", "/public/spaces/"+unknownID+"/pages", nil)
	missingRes.refused(t, 404, "not_found")
	same(t, "off vs missing body", string(offRes.body), string(missingRes.body))
	if strings.Contains(string(offRes.body), str(p, "name")) {
		t.Fatalf("off 404 leaked space name: %s", offRes.body)
	}

	// API key and agent cannot enable public wiki.
	w.callers[agentKey].send(t, "PATCH", "/spaces/"+spaceID, obj{"public_wiki": true}).refused(t, 403, "forbidden")
	ownerKey := w.admin.key(t, "wiki-owner", obj{"scopes": allScopes})
	ownerKey.send(t, "PATCH", "/spaces/"+spaceID, obj{"public_wiki": true}).refused(t, 403, "session_required")

	// Signed-in manager enables public wiki.
	updated := w.admin.object(t, "PATCH", "/spaces/"+spaceID, obj{"public_wiki": true}, "Space")
	if b, _ := updated["public_wiki"].(bool); !b {
		t.Fatalf("expected public_wiki=true, got %v", updated["public_wiki"])
	}

	privIssue := author.issue(t, p, obj{"title": "PrivateWikiIssueTitle"})
	draft := author.page(t, p, obj{"title": "DraftWikiTitle", "state": "draft", "body": "hidden"})
	pubPage := author.page(t, p, obj{"title": "PublicGuide", "parent_id": str(draft, "id"), "body": "Initial"})
	shownFile := rawObject(t, author, "POST", "/pages/"+str(pubPage, "id")+"/files", upload{name: "shown.txt", mimeType: "text/plain", content: []byte("public-file")})
	unrefFile := rawObject(t, author, "POST", "/pages/"+str(pubPage, "id")+"/files", upload{name: "unref.txt", mimeType: "text/plain", content: []byte("secret-file")})
	body := strings.Join([]string{
		"Public guide.<!-- hidden comment -->",
		"Issue: [PrivateWikiIssueTitle](/i/" + str(privIssue, "id") + ") " + str(privIssue, "key"),
		"Draft: [DraftWikiTitle](/p/" + str(draft, "id") + ")",
		"File: [shown.txt](" + str(shownFile, "url") + ")",
	}, "\n")
	author.must(t, "PATCH", "/pages/"+str(pubPage, "id"), obj{"body": body})
	htmlPage := author.page(t, p, obj{"title": "Chart", "kind": "html", "body": "<h1>Chart</h1>"})

	treeResp := nobody.send(t, "GET", treePath, nil)
	treeResp.want(t, 200)
	same(t, "tree cache-control", treeResp.header.Get("Cache-Control"), "no-store")
	same(t, "tree x-robots-tag", treeResp.header.Get("X-Robots-Tag"), "noindex")
	tree := nobody.object(t, "GET", treePath, nil, answerOf("GET /public/spaces/{id}/pages"))
	same(t, "only published pages in tree", len(objects(tree["items"])), 2)

	detail := nobody.object(t, "GET", treePath+"/"+str(pubPage, "id"), nil, answerOf("GET /public/spaces/{id}/pages/{page}"))
	mdResp := nobody.send(t, "GET", treePath+"/"+str(pubPage, "id")+"/markdown", nil)
	mdResp.want(t, 200)
	same(t, "md cache-control", mdResp.header.Get("Cache-Control"), "no-store")
	same(t, "md x-robots-tag", mdResp.header.Get("X-Robots-Tag"), "noindex")
	if !strings.HasPrefix(mdResp.header.Get("Content-Type"), "text/markdown") {
		t.Fatalf("markdown Content-Type = %q", mdResp.header.Get("Content-Type"))
	}
	for _, hidden := range []string{"hidden comment", "PrivateWikiIssueTitle", str(privIssue, "key"), "DraftWikiTitle", str(draft, "id"), "unref.txt", str(unrefFile, "id")} {
		if strings.Contains(str(detail, "body"), hidden) || strings.Contains(string(mdResp.body), hidden) {
			t.Errorf("leaked %q in page JSON or Markdown", hidden)
		}
	}

	// Shown file returns 200; unreferenced file returns 404.
	fileResp := nobody.send(t, "GET", "/public/spaces/"+spaceID+"/files/"+str(shownFile, "id"), nil)
	fileResp.want(t, 200)
	same(t, "file cache-control", fileResp.header.Get("Cache-Control"), "no-store")
	same(t, "file x-robots-tag", fileResp.header.Get("X-Robots-Tag"), "noindex")
	nobody.send(t, "GET", "/public/spaces/"+spaceID+"/files/"+str(unrefFile, "id"), nil).refused(t, 404, "not_found")
	nobody.send(t, "GET", treePath+"/"+str(draft, "id"), nil).refused(t, 404, "not_found")

	// HTML page returns sandboxed document; markdown route returns 404.
	htmlResp := nobody.send(t, "GET", "/public/html-pages/"+spaceID+"/"+str(htmlPage, "id"), nil)
	htmlResp.want(t, 200)
	same(t, "html cache-control", htmlResp.header.Get("Cache-Control"), "no-store")
	same(t, "html x-robots-tag", htmlResp.header.Get("X-Robots-Tag"), "noindex")
	nobody.send(t, "GET", treePath+"/"+str(htmlPage, "id")+"/markdown", nil).refused(t, 404, "not_found")

	// The preview has what visitors get now, and keeps it when the switch is off.
	preview := "/spaces/" + spaceID + "/public-preview"
	same(t, "preview tree", w.admin.object(t, "GET", preview, nil, answerOf("GET /spaces/{id}/public-preview")), tree)
	same(t, "preview page", w.admin.object(t, "GET", preview+"/pages/"+str(pubPage, "id"), nil, answerOf("GET /spaces/{id}/public-preview/pages/{page}")), detail)

	// Turning it off takes effect immediately.
	w.admin.must(t, "PATCH", "/spaces/"+spaceID, obj{"public_wiki": false})
	same(t, "preview of a wiki that is off", w.admin.object(t, "GET", preview+"/pages/"+str(pubPage, "id"), nil, answerOf("GET /spaces/{id}/public-preview/pages/{page}")), detail)
	w.admin.send(t, "GET", preview+"/pages/"+str(draft, "id"), nil).refused(t, 404, "not_found")
	ownerKey.send(t, "GET", preview, nil).refused(t, 403, "session_required")
	nobody.send(t, "GET", preview, nil).refused(t, 401, "unauthenticated")
	nobody.send(t, "GET", treePath, nil).refused(t, 404, "not_found")
	nobody.send(t, "GET", treePath+"/"+str(pubPage, "id"), nil).refused(t, 404, "not_found")
	nobody.send(t, "GET", treePath+"/"+str(pubPage, "id")+"/markdown", nil).refused(t, 404, "not_found")
	nobody.send(t, "GET", "/public/spaces/"+spaceID+"/files/"+str(shownFile, "id"), nil).refused(t, 404, "not_found")
	nobody.send(t, "GET", "/public/html-pages/"+spaceID+"/"+str(htmlPage, "id"), nil).refused(t, 404, "not_found")
}

func TestPublicPage(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	nobody, author := w.callers[signedOut], w.callers[lead]
	p := w.newProject(t, obj{"name": "Quiet Wiki " + letters(6)})
	spaceID := str(p, "space_id")
	treePath := "/public/spaces/" + spaceID + "/pages"
	above := author.page(t, p, obj{"title": "PrivateAboveTitle"})
	page := author.page(t, p, obj{"title": "Handbook", "parent_id": str(above, "id")})
	sub := author.page(t, p, obj{"title": "Install", "parent_id": str(page, "id")})
	path := "/pages/" + str(page, "id") + "/public"

	// A key and an agent cannot switch it, and the request says what it sets.
	w.callers[agentKey].send(t, "PUT", path, obj{"public": true}).refused(t, 403, "forbidden")
	w.admin.key(t, "page-owner", obj{"scopes": allScopes}).send(t, "PUT", path, obj{"public": true}).refused(t, 403, "session_required")
	w.admin.send(t, "PUT", path, obj{}).refused(t, 422, "invalid")
	nobody.send(t, "PUT", path, obj{"public": true}).refused(t, 401, "unauthenticated")
	nobody.send(t, "GET", treePath, nil).refused(t, 404, "not_found")

	w.admin.object(t, "PUT", path, obj{"public": true, "with_children": true}, "Page")
	tree := nobody.object(t, "GET", treePath, nil, answerOf("GET /public/spaces/{id}/pages"))
	sameSet(t, "public pages", pluck(objects(tree["items"]), "id"), []string{str(page, "id"), str(sub, "id")})
	answer := nobody.send(t, "GET", treePath, nil)
	for _, hidden := range []string{"PrivateAboveTitle", str(above, "id"), str(p, "name")} {
		if strings.Contains(string(answer.body), hidden) {
			t.Errorf("the tree has %q: %s", hidden, answer.body)
		}
	}
	nobody.object(t, "GET", treePath+"/"+str(sub, "id"), nil, answerOf("GET /public/spaces/{id}/pages/{page}"))
	nobody.send(t, "GET", treePath+"/"+str(above, "id"), nil).refused(t, 404, "not_found")
	author.object(t, "GET", "/pages/"+str(sub, "id"), nil, "Page")
	author.list(t, "/spaces/"+spaceID+"/pages", "PageNode[]")
	preview := "/spaces/" + spaceID + "/public-preview?with_page=" + str(page, "id") + "&with_children=true"
	same(t, "preview tree", w.admin.object(t, "GET", preview, nil, answerOf("GET /spaces/{id}/public-preview")), tree)

	w.admin.object(t, "PUT", path, obj{"public": false}, "Page")
	nobody.send(t, "GET", treePath, nil).refused(t, 404, "not_found")
	nobody.send(t, "GET", treePath+"/"+str(sub, "id"), nil).refused(t, 404, "not_found")

	// A page in the trash cannot be switched.
	author.must(t, "DELETE", "/pages/"+str(page, "id"), nil)
	w.admin.send(t, "PUT", path, obj{"public": true}).refused(t, 409, "deleted")
}

// A page loads its data before it connects. What changes in between must reach it.
func TestLiveTellsWhatChangedWhileThePageLoaded(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	author := w.callers[lead]
	id := author.issue(t, w.proj, nil)["id"]
	// Other tests change much at the same time, so it may also hear that it has missed more.
	author.liveSince(t, "?back=60000").until(t, "the issue from before the connection", func(m obj) bool {
		return m["issue_id"] == id || m["kind"] == "missed"
	})
}
