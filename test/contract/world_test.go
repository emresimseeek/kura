package contract

import (
	"bytes"
	"crypto/rand"
	"image"
	"image/png"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

// world is a server with data: one workspace with one caller of every kind, a
// private project they work in, and a second project visible to the whole
// workspace. Everything is made through the API. A world serves many tests, one
// after the other, so they add their own issues, pages and projects and must not
// depend on what others left behind.
type world struct {
	srv     *server
	admin   *client
	callers map[persona]*client
	ws      string // workspace ID
	ws2     string // the outsider's workspace
	proj    obj    // private project, ProjectDetail
	other   obj    // project visible to the workspace, ProjectDetail

	spare string // workspace that may be deleted, see spareWorkspace
}

// free are the worlds that no test has at the moment.
var (
	freeMu sync.Mutex
	free   []*world
)

// getWorld gives the test a world of its own until it ends. Nearly all the time
// of a test is waiting for the database, so tests run beside each other. Many of
// them compare lists of the workspace or the whole instance before and after a
// request, or change settings of the instance: two of them at once in one world
// would see each other. There are as many worlds as tests that run at a time.
func getWorld(t *testing.T) *world {
	t.Helper()
	needServer(t)
	watchFlowCalls(t)
	var w *world
	freeMu.Lock()
	if n := len(free); n > 0 {
		w, free = free[n-1], free[:n-1]
	}
	freeMu.Unlock()
	if w == nil {
		w = newWorld(t)
	}
	t.Cleanup(func() {
		if t.Failed() { // It may have stopped halfway, and the next one must not suffer.
			w.srv.stop()
			return
		}
		freeMu.Lock()
		free = append(free, w)
		freeMu.Unlock()
	})
	return w
}

// letters returns n random capital letters.
func letters(n int) string {
	raw := make([]byte, n)
	rand.Read(raw)
	for i := range raw {
		raw[i] = 'A' + raw[i]%26
	}
	return string(raw)
}

// projectKeys counts the keys that newKey has handed out.
var projectKeys atomic.Uint32

// newKey returns a project key that no other call of this run returns. A world
// keeps every key its tests have used, so random ones collided now and then.
func newKey() string {
	key := []byte("KAAAAAA")
	for i, n := len(key)-1, projectKeys.Add(1); n > 0; i, n = i-1, n/26 {
		key[i] = 'A' + byte(n%26)
	}
	return string(key)
}

func newWorld(t *testing.T) *world {
	t.Helper()
	srv, err := startServer(nil)
	if err != nil {
		t.Fatal(err)
	}
	w := &world{srv: srv, callers: map[persona]*client{}}
	w.admin = w.srv.client(string(admin))
	w.callers[admin] = w.admin
	w.callers[signedOut] = w.srv.client(string(signedOut))

	instance := w.admin.object(t, "GET", "/instance", nil, answerOf("GET /instance"))
	if instance["needs_setup"] != true {
		t.Fatal("the database of the world is not empty")
	}
	w.admin.setup(t, "admin@example.com")

	w.ws = str(w.admin.object(t, "POST", "/workspaces", obj{"name": "Example"}, "Workspace"), "id")
	w.ws2 = str(w.admin.object(t, "POST", "/workspaces", obj{"name": "Elsewhere"}, "Workspace"), "id")

	w.callers[outsider] = w.register(t, w.ws2, string(outsider), "admin")
	w.callers[viewer] = w.register(t, w.ws, string(viewer), "viewer")
	w.callers[member] = w.register(t, w.ws, string(member), "member")
	w.callers[lead] = w.register(t, w.ws, string(lead), "member")
	w.callers[wsAdmin] = w.register(t, w.ws, string(wsAdmin), "admin")
	w.callers[owner] = w.register(t, w.ws, string(owner), "admin")
	w.admin.must(t, "PATCH", "/workspaces/"+w.ws+"/members/"+w.callers[owner].id, obj{"role": "owner"})

	agent := w.admin.object(t, "POST", "/workspaces/"+w.ws+"/agents", obj{"name": "Example agent"}, "Member")
	agentID := str(agent, "user", "id")
	if str(agent, "user", "kind") != "agent" || str(agent, "user", "owner_id") != w.admin.id {
		t.Errorf("new agent: want kind agent owned by the caller, got %s", describe(agent["user"]))
	}
	w.callers[agentKey] = &client{name: string(agentKey), id: agentID}
	w.callers[limitedHere] = w.register(t, w.ws, string(limitedHere), "member")
	w.callers[limitedThere] = w.register(t, w.ws, string(limitedThere), "member")

	// The viewer is a member for a moment, because viewers cannot make agents.
	view := w.callers[viewer]
	w.admin.must(t, "PATCH", "/workspaces/"+w.ws+"/members/"+view.id, obj{"role": "member"})
	weakID := str(view.object(t, "POST", "/workspaces/"+w.ws+"/agents", obj{"name": "Agent of a viewer"}, "Member"), "user", "id")
	w.admin.must(t, "PATCH", "/workspaces/"+w.ws+"/members/"+view.id, obj{"role": "viewer"})
	w.callers[weakAgent] = &client{name: string(weakAgent), id: weakID}

	w.other = w.newProject(t, nil)
	w.proj = w.newProject(t, obj{"visibility": "private", "sprints_enabled": true})
	for p, project := range map[persona]obj{limitedHere: w.proj, limitedThere: w.other} {
		out := w.admin.object(t, "PATCH", "/workspaces/"+w.ws+"/members/"+w.callers[p].id,
			obj{"limited": true, "project_ids": []string{str(project, "id")}}, "Member")
		same(t, "limits of a member", []any{out["limited"], out["project_ids"]}, []any{true, []string{str(project, "id")}})
	}

	own := w.callers[owner]
	w.callers[readKey] = own.key(t, readKey, obj{"scopes": []string{"read"}})
	w.callers[noDeleteKey] = own.key(t, noDeleteKey, obj{"scopes": []string{"read", "write"}})
	w.callers[hereKey] = own.key(t, hereKey, obj{"scopes": allScopes, "project_ids": []string{str(w.proj, "id")}})
	w.callers[otherKey] = own.key(t, otherKey, obj{"scopes": allScopes, "project_ids": []string{str(w.other, "id")}})
	w.callers[adminKey] = w.admin.key(t, adminKey, obj{"scopes": allScopes})
	w.callers[weakAgent] = view.key(t, weakAgent, obj{"user_id": weakID, "scopes": []string{"read", "write"}})
	w.callers[agentKey] = w.admin.key(t, agentKey, obj{"user_id": agentID, "scopes": []string{"read", "write"}})
	return w
}

// setup makes the first account of an empty server.
func (c *client) setup(t *testing.T, email string) obj {
	t.Helper()
	account := c.object(t, "POST", "/setup",
		obj{"name": "Ada Example", "email": email, "password": password, "workspace": "First", "locale": "en"}, "Account")
	c.id, c.email = str(account, "id"), email
	if c.cookie == nil {
		t.Fatal("POST /setup did not set the cookie " + sessionCookie)
	}
	return account
}

// key makes an API key and returns a caller that uses it.
func (c *client) key(t *testing.T, name persona, body obj) *client {
	t.Helper()
	in := obj{"name": string(name), "project_ids": []string{}}
	for k, v := range body {
		in[k] = v
	}
	out := c.object(t, "POST", "/me/api-keys", in, "ApiKey & {token}")
	token := str(out, "token")
	if !strings.HasPrefix(token, "kura_") {
		t.Errorf("API key: want a token starting with kura_, got %d other characters", len(token))
	}
	key := c.srv.client(string(name))
	key.token, key.id = token, str(out, "user_id")
	return key
}

// invite returns the token of a new invitation.
func (w *world) invite(t *testing.T, ws, email, role string) string {
	t.Helper()
	out := w.admin.object(t, "POST", "/workspaces/"+ws+"/invitations", obj{"email": email, "role": role}, "Invitation & {url}")
	return tokenIn(str(out, "url"))
}

func (w *world) newEmail() string { return "person-" + strings.ToLower(letters(8)) + "@example.com" }

// register makes a person through an invitation.
func (w *world) register(t *testing.T, ws, name, role string) *client {
	t.Helper()
	c := w.srv.client(name)
	c.email = w.newEmail()
	out := c.object(t, "POST", "/auth/register",
		obj{"name": "Example " + name, "email": c.email, "password": password, "invite": w.invite(t, ws, c.email, role)}, "Account")
	c.id = str(out, "id")
	if c.cookie == nil {
		t.Fatal("POST /auth/register did not set the cookie " + sessionCookie)
	}
	return c
}

// join adds someone who has an account to another workspace.
func (w *world) join(t *testing.T, ws string, c *client, role string) {
	t.Helper()
	c.object(t, "POST", "/invitations/"+w.invite(t, ws, c.email, role)+"/accept", nil, "Workspace")
}

var allScopes = []string{"read", "write", "delete"}

// newProject makes a project with the callers in their project roles. A private
// one also has the member who is limited to it. When only some of them will use
// it, naming those saves a request for each of the others.
func (w *world) newProject(t *testing.T, change obj, only ...persona) obj {
	t.Helper()
	made := w.admin.object(t, "POST", "/workspaces/"+w.ws+"/projects",
		obj{"name": "Nova", "key": newKey(), "description": "Made-up project", "icon": "rocket"}, "ProjectDetail")
	path := "/projects/" + str(made, "id")
	if change != nil {
		w.admin.must(t, "PATCH", path, change)
	}
	roles := map[persona]string{viewer: "viewer", member: "member", lead: "lead", agentKey: "member", weakAgent: "member"}
	if change["visibility"] == "private" {
		roles[limitedHere] = "member"
	}
	for p, role := range roles {
		if len(only) > 0 && !slices.Contains(only, p) {
			continue
		}
		w.admin.must(t, "PUT", path+"/members/"+w.callers[p].id, obj{"role": role})
	}
	return w.admin.object(t, "GET", path, nil, "ProjectDetail")
}

// spareWorkspace is a workspace with all callers that a test may delete. It is
// made again when it is gone.
func (w *world) spareWorkspace(t *testing.T) string {
	t.Helper()
	if w.spare != "" && find(w.admin.list(t, "/workspaces", "Workspace[]"), "id", w.spare) != nil {
		return w.spare
	}
	w.spare = str(w.admin.object(t, "POST", "/workspaces", obj{"name": "Spare"}, "Workspace"), "id")
	for p, role := range map[persona]string{viewer: "viewer", member: "member", lead: "member", wsAdmin: "admin", owner: "admin"} {
		w.join(t, w.spare, w.callers[p], role)
	}
	w.admin.must(t, "PATCH", "/workspaces/"+w.spare+"/members/"+w.callers[owner].id, obj{"role": "owner"})
	return w.spare
}

func status(p obj, category string) string {
	return str(find(objects(p["statuses"]), "category", category), "id")
}

func issueType(p obj, level string) string {
	return str(find(objects(p["types"]), "level", level), "id")
}

func with(base, more obj) obj {
	out := obj{}
	for k, v := range base {
		out[k] = v
	}
	for k, v := range more {
		out[k] = v
	}
	return out
}

func (c *client) issue(t *testing.T, project obj, more obj) obj {
	t.Helper()
	return c.object(t, "POST", "/projects/"+str(project, "id")+"/issues", with(obj{"title": "Made-up issue"}, more),
		"IssueDetail & {sub_issues: {id, key, title, status_id}[], left_out: LeftOut[]}")
}

func (c *client) page(t *testing.T, project obj, more obj) obj {
	t.Helper()
	return c.object(t, "POST", "/spaces/"+str(project, "space_id")+"/pages",
		with(obj{"title": "Made-up page", "body": "Some text."}, more), "Page")
}

func (c *client) comment(t *testing.T, on, body string) obj {
	t.Helper()
	return c.object(t, "POST", on+"/comments", obj{"body": body}, "Comment")
}

func (c *client) getIssue(t *testing.T, ref string) obj {
	t.Helper()
	return c.object(t, "GET", "/issues/"+ref, nil, "IssueDetail")
}

func (c *client) getPage(t *testing.T, id string) obj {
	t.Helper()
	return c.object(t, "GET", "/pages/"+id, nil, "Page")
}

func textFile(content string) upload {
	return upload{name: "notes.txt", mimeType: "text/plain", content: []byte(content)}
}

func pngFile(t *testing.T) upload {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewGray(image.Rect(0, 0, 16, 16))); err != nil {
		t.Fatal(err)
	}
	return upload{name: "square.png", mimeType: "image/png", content: buf.Bytes()}
}
