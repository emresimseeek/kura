package main

// A small stand-in for the server. It accepts only the routes, fields, value
// types and enums of docs/api.md (and the data rules of docs/schema.md) that the
// seeder relies on, and records anything else as a violation.

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

type check func(v any) bool

func isString(v any) bool { _, ok := v.(string); return ok }
func isText(v any) bool   { s, ok := v.(string); return ok && s != "" }
func isBool(v any) bool   { _, ok := v.(bool); return ok }
func isNumber(v any) bool { _, ok := v.(float64); return ok }
func isObject(v any) bool { _, ok := v.(map[string]any); return ok }
func isDate(v any) bool {
	s, ok := v.(string)
	_, err := time.Parse(time.DateOnly, s)
	return ok && err == nil
}
func isStrings(v any) bool {
	l, ok := v.([]any)
	return ok && !slices.ContainsFunc(l, func(e any) bool { return !isString(e) })
}
func oneOf(values ...string) check {
	return func(v any) bool { s, ok := v.(string); return ok && slices.Contains(values, s) }
}

var issueFields = map[string]check{
	"title": isText, "description": isString, "type_id": isText, "status_id": isText,
	"priority": oneOf("none", "low", "medium", "high", "urgent"), "assignee_id": isText, "parent_id": isText,
	"sprint_id": isText, "estimate": isNumber, "start_date": isDate, "due_date": isDate,
	"label_ids": isStrings, "fields": isObject, "release_ids": isStrings,
}

type fakeIssue struct {
	id, key, project, status, sprint, kind string
}

type fakeSprint struct{ id, project, state string }

type fake struct {
	mu         sync.Mutex
	next       int
	setup      bool
	users      map[string]string // email -> id
	passwords  map[string]string // email -> password
	sessions   map[string]string // cookie -> email
	invites    map[string]string // token -> email
	members    map[string]bool   // email
	keys       map[string]bool   // token -> live
	workspaces []map[string]any
	projects   map[string]map[string]any // id -> detail
	spaces     []map[string]any
	labels     []map[string]any
	issues     map[string]*fakeIssue // by id
	sprints    map[string]*fakeSprint
	fields     map[string]map[string]any // id -> field
	ids        map[string]string         // id -> what it is
	pages      map[string]string         // id -> space
	pageCount  int
	comments   int
	times      int
	links      int
	texts      []string
	issueLog   []string
	violations []string
	// failOn makes one route answer 500.
	failOn string
}

func newFake(t *testing.T) (*fake, *httptest.Server) {
	f := &fake{
		users: map[string]string{}, passwords: map[string]string{}, sessions: map[string]string{},
		invites: map[string]string{}, members: map[string]bool{}, keys: map[string]bool{},
		projects: map[string]map[string]any{}, issues: map[string]*fakeIssue{}, sprints: map[string]*fakeSprint{},
		fields: map[string]map[string]any{}, ids: map[string]string{}, pages: map[string]string{},
	}
	srv := httptest.NewServer(f)
	t.Cleanup(func() {
		srv.Close()
		for _, v := range f.violations {
			t.Error("contract violation:", v)
		}
	})
	return f, srv
}

func (f *fake) id(kind string) string {
	f.next++
	id := kind + "-" + strconv.Itoa(f.next)
	f.ids[id] = kind
	return id
}

type route struct {
	method   string
	path     *regexp.Regexp
	required []string
	fields   map[string]check
	handle   func(f *fake, c *call) (int, any)
}

type call struct {
	email  string // the signed-in user; "agent" for a key
	params []string
	body   map[string]any
	w      http.ResponseWriter
}

func (c *call) str(k string) string { s, _ := c.body[k].(string); return s }

func r(method, path string, required string, fields map[string]check, handle func(*fake, *call) (int, any)) route {
	return route{method, regexp.MustCompile("^/api/v1" + strings.ReplaceAll(path, "{}", "([^/]+)") + "$"), strings.Fields(required), fields, handle}
}

func (f *fake) signIn(c *call, email string) (int, any) {
	token := f.id("session")
	f.sessions[token] = email
	http.SetCookie(c.w, &http.Cookie{Name: "kura_session", Value: token, Path: "/", HttpOnly: true})
	return 200, map[string]any{"id": f.users[email], "email": email}
}

func (f *fake) newUser(c *call) (string, bool) {
	email := c.str("email")
	if len(c.str("password")) < 10 || !strings.HasSuffix(email, "@example.com") {
		return "", false
	}
	f.users[email], f.passwords[email] = f.id("user"), c.str("password")
	return email, true
}

func (f *fake) newWorkspace(name string) map[string]any {
	w := map[string]any{"id": f.id("workspace"), "name": name}
	f.workspaces = append(f.workspaces, w)
	f.spaces = append(f.spaces, map[string]any{"id": f.id("space"), "project_id": nil})
	return w
}

func problem(status int, code, detail string) (int, any) {
	return status, map[string]any{"status": status, "code": code, "detail": detail}
}

func invalid(detail string) (int, any) { return problem(422, "invalid", detail) }

var routes = []route{
	r("GET", "/instance", "", nil, func(f *fake, c *call) (int, any) { return 200, map[string]any{"needs_setup": !f.setup} }),
	r("POST", "/setup", "name email password workspace locale",
		map[string]check{"name": isText, "email": isText, "password": isText, "workspace": isText, "locale": oneOf("en", "tr")},
		func(f *fake, c *call) (int, any) {
			email, ok := f.newUser(c)
			if f.setup || !ok {
				return invalid("setup")
			}
			f.setup, f.members[email] = true, true
			f.newWorkspace(c.str("workspace"))
			return f.signIn(c, email)
		}),
	r("POST", "/auth/login", "email password", map[string]check{"email": isText, "password": isText},
		func(f *fake, c *call) (int, any) {
			if f.passwords[c.str("email")] != c.str("password") {
				return problem(401, "unauthenticated", "Wrong email or password")
			}
			return f.signIn(c, c.str("email"))
		}),
	r("POST", "/auth/register", "name email password invite",
		map[string]check{"name": isText, "email": isText, "password": isText, "invite": isText},
		func(f *fake, c *call) (int, any) {
			if f.invites[c.str("invite")] != c.str("email") {
				return invalid("bad invitation")
			}
			if f.users[c.str("email")] != "" {
				return problem(409, "exists", "An account with this email exists")
			}
			email, ok := f.newUser(c)
			if !ok {
				return invalid("register")
			}
			return f.signIn(c, email)
		}),
	r("POST", "/invitations/{}/accept", "", nil, func(f *fake, c *call) (int, any) {
		if f.invites[c.params[0]] != c.email {
			return invalid("not your invitation")
		}
		f.members[c.email] = true
		return 200, f.workspaces[0]
	}),
	r("GET", "/workspaces", "", nil, func(f *fake, c *call) (int, any) {
		if !f.members[c.email] {
			return 200, []any{}
		}
		return 200, f.workspaces
	}),
	r("POST", "/workspaces", "name", map[string]check{"name": isText}, func(f *fake, c *call) (int, any) {
		return 200, f.newWorkspace(c.str("name"))
	}),
	r("POST", "/workspaces/{}/invitations", "email role",
		map[string]check{"email": isText, "role": oneOf("owner", "admin", "member", "viewer")},
		func(f *fake, c *call) (int, any) {
			token := f.id("invite")
			f.invites[token] = c.str("email")
			return 200, map[string]any{"id": f.id("invitation"), "url": "http://kura.example/invite/" + token}
		}),
	r("POST", "/workspaces/{}/agents", "name", map[string]check{"name": isText}, func(f *fake, c *call) (int, any) {
		return 200, map[string]any{"user": map[string]any{"id": f.id("user"), "kind": "agent"}, "role": "member"}
	}),
	r("POST", "/me/api-keys", "user_id name scopes project_ids",
		map[string]check{"user_id": isText, "name": isText, "scopes": isStrings, "project_ids": isStrings, "expires_at": isNumber},
		func(f *fake, c *call) (int, any) {
			token := "kura_" + f.id("token")
			f.keys[token] = true
			return 200, map[string]any{"id": token, "token": token}
		}),
	r("DELETE", "/me/api-keys/{}", "", nil, func(f *fake, c *call) (int, any) {
		f.keys[c.params[0]] = false
		return 204, nil
	}),
	r("GET", "/workspaces/{}/labels", "", nil, func(f *fake, c *call) (int, any) { return 200, append([]map[string]any{}, f.labels...) }),
	r("POST", "/workspaces/{}/labels", "name color",
		map[string]check{"name": isText, "color": oneOf("gray", "red", "orange", "amber", "green", "teal", "blue", "indigo", "purple", "pink")},
		func(f *fake, c *call) (int, any) {
			l := map[string]any{"id": f.id("label"), "name": c.str("name")}
			f.labels = append(f.labels, l)
			return 200, l
		}),
	r("GET", "/workspaces/{}/projects", "", nil, func(f *fake, c *call) (int, any) {
		out := []any{}
		for _, p := range f.projects {
			out = append(out, p)
		}
		return 200, out
	}),
	r("POST", "/workspaces/{}/projects", "name key",
		map[string]check{"name": isText, "key": isText, "description": isString, "icon": isString},
		func(f *fake, c *call) (int, any) {
			id := f.id("project")
			p := map[string]any{"id": id, "key": c.str("key"), "name": c.str("name")}
			var statuses, types []any
			for _, s := range [][2]string{{"Backlog", "backlog"}, {"Todo", "todo"}, {"In Progress", "in_progress"}, {"In Review", "in_progress"}, {"Done", "done"}} {
				statuses = append(statuses, map[string]any{"id": f.id("status"), "name": s[0], "category": s[1]})
			}
			for _, t := range [][2]string{{"Epic", "epic"}, {"Story", "standard"}, {"Task", "standard"}, {"Bug", "standard"}, {"Subtask", "subtask"}} {
				kind := f.id("type")
				f.ids[kind] = t[1]
				types = append(types, map[string]any{"id": kind, "name": t[0], "level": t[1]})
			}
			space := f.id("space")
			f.spaces = append(f.spaces, map[string]any{"id": space, "project_id": id})
			p["statuses"], p["types"], p["space_id"], p["sprints_enabled"] = statuses, types, space, false
			f.projects[id] = p
			return 200, p
		}),
	r("GET", "/projects/{}", "", nil, func(f *fake, c *call) (int, any) { return 200, f.projects[c.params[0]] }),
	r("PATCH", "/projects/{}", "", map[string]check{"sprints_enabled": isBool, "standards": oneOf("inherit", "on", "off")}, func(f *fake, c *call) (int, any) {
		for k, v := range c.body {
			f.projects[c.params[0]][k] = v
		}
		return 200, f.projects[c.params[0]]
	}),
	r("PUT", "/projects/{}/standards/{}", "body sections fields",
		map[string]check{"body": isString, "sections": func(v any) bool { _, ok := v.([]any); return ok }, "fields": isStrings},
		func(f *fake, c *call) (int, any) {
			if f.ids[c.params[1]] != "standard" {
				return problem(404, "not_found", "type")
			}
			return 200, map[string]any{"type_id": c.params[1], "source": "project"}
		}),
	r("GET", "/projects/{}/standards/incomplete", "", nil, func(f *fake, c *call) (int, any) {
		return 200, map[string]any{"issues": 0, "pages": 0}
	}),
	r("POST", "/projects/{}/fields", "name type",
		map[string]check{"name": isText, "type": oneOf("text", "number", "date", "checkbox", "select", "multi_select", "user", "url"),
			"options": isStrings, "default_value": isString, "required": isBool},
		func(f *fake, c *call) (int, any) {
			id := f.id("field")
			f.fields[id] = c.body
			return 200, map[string]any{"id": id}
		}),
	r("POST", "/projects/{}/releases", "name", map[string]check{"name": isText, "notes": isString, "release_date": isDate},
		func(f *fake, c *call) (int, any) { return 200, map[string]any{"id": f.id("release")} }),
	r("PATCH", "/releases/{}", "state", map[string]check{"state": oneOf("planned", "released", "archived")},
		func(f *fake, c *call) (int, any) { return 200, map[string]any{"id": c.params[0]} }),
	r("POST", "/projects/{}/sprints", "name", map[string]check{"name": isText, "goal": isString, "start_date": isDate, "end_date": isDate},
		func(f *fake, c *call) (int, any) {
			if f.projects[c.params[0]]["sprints_enabled"] != true {
				return invalid("sprints are off")
			}
			s := &fakeSprint{id: f.id("sprint"), project: c.params[0], state: "planned"}
			f.sprints[s.id] = s
			return 200, map[string]any{"id": s.id}
		}),
	r("POST", "/sprints/{}/start", "start_date end_date", map[string]check{"start_date": isDate, "end_date": isDate},
		func(f *fake, c *call) (int, any) {
			s := f.sprints[c.params[0]]
			for _, o := range f.sprints {
				if o.project == s.project && o.state == "active" {
					return invalid("another sprint is active")
				}
			}
			if s.state != "planned" {
				return invalid("not planned")
			}
			s.state = "active"
			return 200, map[string]any{"id": s.id}
		}),
	r("POST", "/sprints/{}/close", "move_open_to", map[string]check{"move_open_to": isString}, func(f *fake, c *call) (int, any) {
		s, to := f.sprints[c.params[0]], c.str("move_open_to")
		if s.state != "active" || (to != "" && f.sprints[to] == nil) {
			return invalid("cannot close")
		}
		s.state = "closed"
		for _, i := range f.issues {
			if i.sprint == s.id && !f.isDone(i) {
				i.sprint = to
			}
		}
		return 200, map[string]any{"id": s.id}
	}),
	r("POST", "/projects/{}/issues", "title", issueFields, func(f *fake, c *call) (int, any) {
		p := f.projects[c.params[0]]
		kind := f.ids[c.str("type_id")]
		parent := f.issues[c.str("parent_id")]
		switch {
		case p == nil:
			return problem(404, "not_found", "project")
		case kind == "subtask" && parent == nil:
			return invalid("a subtask needs a parent")
		case kind == "epic" && c.str("parent_id") != "":
			return invalid("an epic cannot have a parent")
		case c.str("parent_id") != "" && (parent == nil || parent.project != c.params[0]):
			return invalid("bad parent")
		case c.str("sprint_id") != "" && f.sprints[c.str("sprint_id")].project != c.params[0]:
			return invalid("bad sprint")
		}
		for _, list := range []string{"label_ids", "release_ids"} {
			l, _ := c.body[list].([]any)
			for _, id := range l {
				if f.ids[id.(string)] != strings.TrimSuffix(list, "_ids") {
					return invalid("unknown id in " + list)
				}
			}
		}
		values, _ := c.body["fields"].(map[string]any)
		for id, v := range values {
			field := f.fields[id]
			if field == nil {
				return invalid("unknown field")
			}
			ok := map[string]check{"text": isString, "url": isString, "user": isText, "date": isDate, "number": isNumber,
				"checkbox": isBool, "multi_select": isStrings}[field["type"].(string)]
			if field["type"] == "select" {
				var options []string
				for _, o := range field["options"].([]any) {
					options = append(options, o.(string))
				}
				ok = oneOf(options...)
			}
			if !ok(v) {
				return invalid(fmt.Sprintf("bad value %v for field %v", v, field["name"]))
			}
		}
		n := 1
		for _, i := range f.issues {
			if i.project == c.params[0] {
				n++
			}
		}
		i := &fakeIssue{id: f.id("issue"), key: fmt.Sprintf("%s-%d", p["key"], n), project: c.params[0],
			status: c.str("status_id"), sprint: c.str("sprint_id"), kind: kind}
		f.issues[i.id] = i
		f.texts = append(f.texts, c.str("title"), c.str("description"))
		logged, _ := json.Marshal(c.body)
		f.issueLog = append(f.issueLog, string(logged))
		return 200, map[string]any{"id": i.id, "key": i.key}
	}),
	r("PATCH", "/issues/{}", "status_id", map[string]check{"status_id": isText}, func(f *fake, c *call) (int, any) {
		i := f.issues[c.params[0]]
		if i == nil {
			return problem(404, "not_found", "issue")
		}
		i.status = c.str("status_id")
		return 200, map[string]any{"id": i.id}
	}),
	r("POST", "/issues/{}/links", "kind target",
		map[string]check{"kind": oneOf("blocks", "blocked_by", "relates", "duplicates", "duplicated_by"), "target": isText},
		func(f *fake, c *call) (int, any) {
			if f.issues[c.params[0]] == nil || f.issues[c.str("target")] == nil {
				return invalid("unknown issue")
			}
			f.links++
			return 200, map[string]any{"id": f.id("link")}
		}),
	r("POST", "/issues/{}/comments", "body", map[string]check{"body": isText}, func(f *fake, c *call) (int, any) {
		if f.issues[c.params[0]] == nil {
			return problem(404, "not_found", "issue")
		}
		f.comments++
		f.texts = append(f.texts, c.str("body"))
		return 200, map[string]any{"id": f.id("comment")}
	}),
	r("POST", "/issues/{}/time", "started_at seconds", map[string]check{"note": isString, "started_at": isNumber, "seconds": isNumber},
		func(f *fake, c *call) (int, any) {
			started, _ := c.body["started_at"].(float64)
			if f.issues[c.params[0]] == nil || int64(started) >= time.Now().UnixMilli() {
				return invalid("bad time entry")
			}
			f.times++
			return 200, []any{}
		}),
	r("POST", "/workspaces/{}/filters", "name query",
		map[string]check{"name": isText, "project_id": isText, "query": isObject, "is_shared": isBool},
		func(f *fake, c *call) (int, any) {
			known := []string{"project_id", "q", "status_id", "category", "type_id", "priority", "assignee_id", "label_id",
				"sprint_id", "parent_id", "release_id", "due_from", "due_to", "updated_since", "archived", "deleted", "sort"}
			for k := range c.body["query"].(map[string]any) {
				if !slices.Contains(known, k) {
					return invalid("unknown filter key " + k)
				}
			}
			return 200, map[string]any{"id": f.id("filter")}
		}),
	r("GET", "/workspaces/{}/spaces", "", nil, func(f *fake, c *call) (int, any) { return 200, f.spaces }),
	r("POST", "/spaces/{}/pages", "title",
		map[string]check{"title": isText, "parent_id": isText, "body": isString, "state": oneOf("draft", "published")},
		func(f *fake, c *call) (int, any) {
			if parent := c.str("parent_id"); parent != "" && f.pages[parent] != c.params[0] {
				return invalid("parent is in another space")
			}
			id := f.id("page")
			f.pages[id] = c.params[0]
			f.pageCount++
			f.texts = append(f.texts, c.str("body"))
			return 200, map[string]any{"id": id}
		}),
	r("PATCH", "/pages/{}", "body", map[string]check{"body": isText},
		func(f *fake, c *call) (int, any) {
			if f.pages[c.params[0]] == "" {
				return invalid("unknown page")
			}
			f.texts = append(f.texts, c.str("body"))
			return 200, map[string]any{"id": c.params[0]}
		}),
}

func (f *fake) isDone(i *fakeIssue) bool {
	statuses := f.projects[i.project]["statuses"].([]any)
	return i.status == statuses[len(statuses)-1].(map[string]any)["id"]
}

func (f *fake) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	violate := func(msg string) {
		f.violations = append(f.violations, req.Method+" "+req.URL.Path+": "+msg)
	}
	for _, rt := range routes {
		m := rt.path.FindStringSubmatch(req.URL.Path)
		if m == nil || rt.method != req.Method {
			continue
		}
		c := &call{params: m[1:], w: w, body: map[string]any{}}
		raw, _ := io.ReadAll(req.Body)
		if len(raw) > 0 {
			if req.Header.Get("Content-Type") != "application/json" {
				violate("body without a JSON content type")
			}
			if err := json.Unmarshal(raw, &c.body); err != nil {
				violate("body is not a JSON object")
			}
		}
		for k, v := range c.body {
			if ok := rt.fields[k]; ok == nil {
				violate("field not in the contract: " + k)
			} else if !ok(v) {
				violate(fmt.Sprintf("bad value for %s: %v", k, v))
			}
		}
		for _, k := range rt.required {
			if _, ok := c.body[k]; !ok {
				violate("missing field " + k)
			}
		}
		public := req.URL.Path == "/api/v1/instance" || req.URL.Path == "/api/v1/setup" ||
			req.URL.Path == "/api/v1/auth/login" || req.URL.Path == "/api/v1/auth/register"
		if bearer, ok := strings.CutPrefix(req.Header.Get("Authorization"), "Bearer "); ok {
			if !f.keys[bearer] || strings.HasPrefix(req.URL.Path, "/api/v1/me/") {
				violate("key not allowed here")
			}
			c.email = "agent"
		} else {
			if req.Method != "GET" && req.Header.Get("Origin") != "http://"+req.Host {
				violate("missing or wrong Origin")
			}
			if cookie, err := req.Cookie("kura_session"); err == nil {
				c.email = f.sessions[cookie.Value]
			}
		}
		var status int
		var out any
		switch {
		case !public && c.email == "":
			violate("not signed in")
			status, out = problem(401, "unauthenticated", "Sign in")
		case f.failOn == req.Method+" "+req.URL.Path:
			status, out = problem(500, "internal", "boom")
		default:
			status, out = rt.handle(f, c)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		if status != 204 {
			json.NewEncoder(w).Encode(out)
		}
		return
	}
	violate("no such route in the contract")
	w.WriteHeader(404)
}
