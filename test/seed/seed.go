package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type object map[string]any

type created struct {
	ID  string `json:"id"`
	Key string `json:"key"`
}

type named struct {
	ID       string  `json:"id"`
	Name     string  `json:"name"`
	Key      string  `json:"key"`
	Category string  `json:"category"`
	Level    string  `json:"level"`
	Project  *string `json:"project_id"`
}

type projectDetail struct {
	ID       string  `json:"id"`
	Statuses []named `json:"statuses"`
	Types    []named `json:"types"`
	SpaceID  string  `json:"space_id"`
}

// seededProject holds the server's IDs for one project.
type seededProject struct {
	*project
	detail     projectDetail
	sprintIDs  []string
	releaseIDs map[string]string
	fieldIDs   map[string]string
}

type seeder struct {
	o     options
	data  *content
	out   io.Writer
	rng   *rand.Rand
	today time.Time

	admin     *client
	people    []string           // refs, in cast order
	clients   map[string]*client // by ref, including the agent
	ids       map[string]string  // user ID by ref
	names     map[string]string  // user name by ref
	workspace string
	labels    map[string]string  // ID by name
	issues    map[string]created // by project key + "/" + ref
	pages     map[string]string  // ID by title
	bodies    map[string]string  // text of a page as it was sent, by title
}

func newSeeder(o options, data *content, out io.Writer) (*seeder, error) {
	admin, err := newClient(o.url)
	if err != nil {
		return nil, err
	}
	return &seeder{
		o: o, data: data, out: out, admin: admin,
		rng:     rand.New(rand.NewPCG(o.seed, 0x6b757261)),
		today:   time.Now().UTC().Truncate(24 * time.Hour),
		clients: map[string]*client{}, ids: map[string]string{}, names: map[string]string{},
		labels: map[string]string{}, issues: map[string]created{}, pages: map[string]string{}, bodies: map[string]string{},
	}, nil
}

func (s *seeder) logf(format string, args ...any) { fmt.Fprintf(s.out, format+"\n", args...) }

func (s *seeder) date(days int) string { return s.today.AddDate(0, 0, days).Format(time.DateOnly) }

func (s *seeder) run(ctx context.Context) error {
	if err := s.signIn(ctx); err != nil {
		return err
	}
	if err := s.pickWorkspace(ctx); err != nil {
		return err
	}
	if err := s.seedPeople(ctx); err != nil {
		return err
	}
	revoke, err := s.seedAgent(ctx)
	if err != nil {
		return err
	}
	defer revoke()
	if err := s.seedLabels(ctx); err != nil {
		return err
	}
	var projects []*seededProject
	for _, p := range s.data.projects {
		sp, err := s.seedProject(ctx, p)
		if err != nil {
			return err
		}
		projects = append(projects, sp)
		s.logf("project %s: %d issues", p.key, len(p.issues))
	}
	// Text that mentions issues goes last, when every key is known.
	for _, p := range projects {
		if err := s.seedDiscussion(ctx, p); err != nil {
			return err
		}
	}
	if err := s.seedWikis(ctx, projects); err != nil {
		return err
	}
	if s.o.extra > 0 {
		for _, p := range projects {
			if p.key == s.o.loadProject {
				if err := s.seedLoad(ctx, p); err != nil {
					return err
				}
			}
		}
	}
	for _, p := range projects {
		if p.standards {
			if err := s.turnOnStandards(ctx, p); err != nil {
				return err
			}
		}
	}
	s.logf("done: sign in at %s as %s; every seeded account has the same password", s.o.url, s.o.adminEmail)
	return nil
}

func (s *seeder) signIn(ctx context.Context) error {
	var instance struct {
		NeedsSetup bool `json:"needs_setup"`
	}
	if err := s.admin.do(ctx, "GET", "/instance", nil, &instance); err != nil {
		return err
	}
	if s.o.password == "" {
		if !instance.NeedsSetup {
			return fmt.Errorf("this Kura is already set up: put the password of %s in %s", s.o.adminEmail, passwordEnv)
		}
		s.o.password = newPassword()
		s.logf("generated password (shown only now): %s", s.o.password)
	}
	var account created
	if instance.NeedsSetup {
		err := s.admin.do(ctx, "POST", "/setup", object{"name": s.o.adminName, "email": s.o.adminEmail,
			"password": s.o.password, "workspace": s.o.workspace, "locale": "en"}, &account)
		if err != nil {
			return err
		}
	} else if err := s.admin.do(ctx, "POST", "/auth/login", object{"email": s.o.adminEmail, "password": s.o.password}, &account); err != nil {
		return err
	}
	ref := cast[0].ref
	s.people = []string{ref}
	s.clients[ref], s.ids[ref], s.names[ref] = s.admin, account.ID, s.o.adminName
	return nil
}

// pickWorkspace reuses the workspace with the wanted name, or creates it, and
// refuses one that already holds any of the seeded projects.
func (s *seeder) pickWorkspace(ctx context.Context) error {
	var all []named
	if err := s.admin.do(ctx, "GET", "/workspaces", nil, &all); err != nil {
		return err
	}
	for _, w := range all {
		if w.Name == s.o.workspace {
			s.workspace = w.ID
		}
	}
	if s.workspace == "" {
		var w created
		if err := s.admin.do(ctx, "POST", "/workspaces", object{"name": s.o.workspace}, &w); err != nil {
			return err
		}
		s.workspace = w.ID
		return nil
	}
	var projects []named
	if err := s.admin.do(ctx, "GET", "/workspaces/"+s.workspace+"/projects?archived=true", nil, &projects); err != nil {
		return err
	}
	for _, p := range projects {
		if s.data.project(p.Key) != nil {
			return fmt.Errorf("workspace %q already has project %s: seed an empty Kura", s.o.workspace, p.Key)
		}
	}
	return nil
}

func inviteToken(link string) (string, error) {
	u, err := url.Parse(link)
	if err == nil {
		for _, k := range []string{"invite", "token"} {
			if v := u.Query().Get(k); v != "" {
				return v, nil
			}
		}
		if t := path.Base(u.Path); t != "." && t != "/" {
			return t, nil
		}
	}
	return "", fmt.Errorf("cannot find the token in invitation link %q", link)
}

func (s *seeder) seedPeople(ctx context.Context) error {
	for _, p := range cast[1:] {
		if strings.EqualFold(p.email, s.o.adminEmail) {
			return fmt.Errorf("-admin-email %s belongs to another seeded person", p.email)
		}
		var inv struct {
			URL string `json:"url"`
		}
		err := s.admin.do(ctx, "POST", "/workspaces/"+s.workspace+"/invitations", object{"email": p.email, "role": p.role}, &inv)
		if err != nil {
			return err
		}
		token, err := inviteToken(inv.URL)
		if err != nil {
			return err
		}
		c, err := newClient(s.o.url)
		if err != nil {
			return err
		}
		var account created
		err = c.do(ctx, "POST", "/auth/register", object{"name": p.name, "email": p.email, "password": s.o.password, "invite": token}, &account)
		var api *apiError
		switch {
		case errors.As(err, &api) && api.code == "exists":
			// Left over from an earlier run: sign in and join.
			if err := c.do(ctx, "POST", "/auth/login", object{"email": p.email, "password": s.o.password}, &account); err != nil {
				return err
			}
			if err := c.do(ctx, "POST", "/invitations/"+url.PathEscape(token)+"/accept", nil, nil); err != nil {
				return err
			}
		case err != nil:
			return err
		}
		// Registering with an invitation may or may not accept it.
		var mine []named
		if err := c.do(ctx, "GET", "/workspaces", nil, &mine); err != nil {
			return err
		}
		joined := false
		for _, w := range mine {
			joined = joined || w.ID == s.workspace
		}
		if !joined {
			if err := c.do(ctx, "POST", "/invitations/"+url.PathEscape(token)+"/accept", nil, nil); err != nil {
				return err
			}
		}
		s.people = append(s.people, p.ref)
		s.clients[p.ref], s.ids[p.ref], s.names[p.ref] = c, account.ID, p.name
	}
	s.logf("people: %d", len(s.people))
	return nil
}

// seedAgent creates the agent and a short-lived key so it can write its own
// comments. The returned function revokes the key.
func (s *seeder) seedAgent(ctx context.Context) (func(), error) {
	var member struct {
		User created `json:"user"`
	}
	if err := s.admin.do(ctx, "POST", "/workspaces/"+s.workspace+"/agents", object{"name": agentName}, &member); err != nil {
		return nil, err
	}
	s.ids[agentRef], s.names[agentRef] = member.User.ID, agentName
	var key struct {
		ID    string `json:"id"`
		Token string `json:"token"`
	}
	err := s.admin.do(ctx, "POST", "/me/api-keys", object{"user_id": member.User.ID, "name": "demo data",
		"scopes": []string{"read", "write"}, "project_ids": []string{}, "expires_at": time.Now().Add(24 * time.Hour).UnixMilli()}, &key)
	if err != nil {
		return nil, err
	}
	c, err := newClient(s.o.url)
	if err != nil {
		return nil, err
	}
	c.token = key.Token
	s.clients[agentRef] = c
	return func() {
		// Runs after a failed or interrupted seed too.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		if err := s.admin.do(ctx, "DELETE", "/me/api-keys/"+key.ID, nil, nil); err != nil {
			s.logf("warning: the agent's key was not revoked: %v", err)
		}
	}, nil
}

func (s *seeder) seedLabels(ctx context.Context) error {
	p := "/workspaces/" + s.workspace + "/labels"
	var have []named
	if err := s.admin.do(ctx, "GET", p, nil, &have); err != nil {
		return err
	}
	for _, l := range have {
		s.labels[strings.ToLower(l.Name)] = l.ID // a new workspace has some, such as "Design"
	}
	for _, l := range labels {
		if s.labels[l.name] != "" {
			continue
		}
		var made created
		if err := s.admin.do(ctx, "POST", p, object{"name": l.name, "color": l.color}, &made); err != nil {
			return err
		}
		s.labels[l.name] = made.ID
	}
	return nil
}

// taskStandard replaces the workspace's standard for tasks in projects with standards.
var taskStandard = object{
	"body":     "## What to do\n\nThe result, and how we see that it works.\n\n## Way back\n\nHow to undo it when it goes wrong.\n",
	"sections": []object{{"heading": "What to do", "required": false}, {"heading": "Way back", "required": false}},
	"fields":   []string{"assignee_id"},
}

// turnOnStandards runs last, as in a project with older work: issues that are
// incomplete by then keep their status and are marked.
func (s *seeder) turnOnStandards(ctx context.Context, p *seededProject) error {
	task, err := p.issueType("task")
	if err != nil {
		return err
	}
	base := "/projects/" + p.detail.ID
	if err := s.admin.do(ctx, "PUT", base+"/standards/"+task, taskStandard, nil); err != nil {
		return err
	}
	if err := s.admin.do(ctx, "PATCH", base, object{"standards": "on"}, nil); err != nil {
		return err
	}
	var count struct{ Issues, Pages int }
	if err := s.admin.do(ctx, "GET", base+"/standards/incomplete", nil, &count); err != nil {
		return err
	}
	s.logf("standards: on in %s, %d issues incomplete", p.key, count.Issues)
	return nil
}

var (
	statusNames = map[string]struct{ name, category string }{
		"backlog": {"Backlog", "backlog"}, "todo": {"Todo", "todo"}, "progress": {"In Progress", "in_progress"},
		"review": {"In Review", "in_progress"}, "done": {"Done", "done"},
	}
	typeNames = map[string]struct{ name, level string }{
		"epic": {"Epic", "epic"}, "story": {"Story", "standard"}, "task": {"Task", "standard"},
		"bug": {"Bug", "standard"}, "subtask": {"Subtask", "subtask"},
	}
)

// status finds a status by its default name, else by category.
func (p *seededProject) status(key string) (string, error) {
	want := statusNames[key]
	for _, st := range p.detail.Statuses {
		if st.Name == want.name {
			return st.ID, nil
		}
	}
	for _, st := range p.detail.Statuses {
		if st.Category == want.category {
			return st.ID, nil
		}
	}
	return "", fmt.Errorf("project %s has no status for %q", p.key, key)
}

func (p *seededProject) issueType(key string) (string, error) {
	want := typeNames[key]
	for _, t := range p.detail.Types {
		if t.Name == want.name {
			return t.ID, nil
		}
	}
	for _, t := range p.detail.Types {
		if want.level != "" && t.Level == want.level {
			return t.ID, nil
		}
	}
	return "", fmt.Errorf("project %s has no type for %q", p.key, key)
}

func (s *seeder) seedProject(ctx context.Context, src *project) (*seededProject, error) {
	p := &seededProject{project: src, releaseIDs: map[string]string{}, fieldIDs: map[string]string{}}
	var made created
	err := s.admin.do(ctx, "POST", "/workspaces/"+s.workspace+"/projects",
		object{"name": p.name, "key": p.key, "description": p.description, "icon": ""}, &made)
	if err != nil {
		return nil, err
	}
	base := "/projects/" + made.ID
	if len(p.sprints) > 0 {
		if err := s.admin.do(ctx, "PATCH", base, object{"sprints_enabled": true}, nil); err != nil {
			return nil, err
		}
	}
	if err := s.admin.do(ctx, "GET", base, nil, &p.detail); err != nil {
		return nil, err
	}
	for _, f := range p.fields {
		var out created
		options := append([]string{}, f.options...)
		err := s.admin.do(ctx, "POST", base+"/fields",
			object{"name": f.name, "type": f.kind, "options": options, "default_value": "", "required": false}, &out)
		if err != nil {
			return nil, err
		}
		p.fieldIDs[f.name] = out.ID
	}
	for _, r := range p.releases {
		var out created
		err := s.admin.do(ctx, "POST", base+"/releases", object{"name": r.name, "notes": r.notes, "release_date": s.date(r.day)}, &out)
		if err != nil {
			return nil, err
		}
		p.releaseIDs[r.name] = out.ID
	}
	for _, sp := range p.sprints {
		var out created
		err := s.admin.do(ctx, "POST", base+"/sprints",
			object{"name": sp.name, "goal": sp.goal, "start_date": s.date(sp.start), "end_date": s.date(sp.end)}, &out)
		if err != nil {
			return nil, err
		}
		p.sprintIDs = append(p.sprintIDs, out.ID)
	}
	for _, i := range p.issues {
		if err := s.createIssue(ctx, p, i); err != nil {
			return nil, err
		}
	}
	if err := s.linkIssues(ctx, p); err != nil {
		return nil, err
	}
	if err := s.runSprints(ctx, p); err != nil {
		return nil, err
	}
	for _, r := range p.releases {
		if r.released {
			if err := s.admin.do(ctx, "PATCH", "/releases/"+p.releaseIDs[r.name], object{"state": "released"}, nil); err != nil {
				return nil, err
			}
		}
	}
	for _, f := range p.filters {
		body := object{"name": f.name, "query": f.query, "is_shared": f.shared, "project_id": made.ID}
		if err := s.admin.do(ctx, "POST", "/workspaces/"+s.workspace+"/filters", body, nil); err != nil {
			return nil, err
		}
	}
	return p, nil
}

func (s *seeder) person() string { return s.people[s.rng.IntN(len(s.people))] }

var mention = regexp.MustCompile(`\{\{([^{}]+)\}\}`)

// expand resolves {{ref}} to an issue key, {{@who}} to a person mention and
// {{page:Title}} to a page link. What is not (yet) known becomes plain text.
func (s *seeder) expand(p *seededProject, text string) string {
	return mention.ReplaceAllStringFunc(text, func(m string) string {
		ref := m[2 : len(m)-2]
		if who, ok := strings.CutPrefix(ref, "@"); ok && s.ids[who] != "" {
			return "[@" + s.names[who] + "](/u/" + s.ids[who] + ")"
		}
		if title, ok := strings.CutPrefix(ref, "page:"); ok {
			if id := s.pages[title]; id != "" {
				return "[" + title + "](/p/" + id + ")"
			}
			return title
		}
		// A bare ref means this project; "KEY/ref" names another one.
		full := ref
		if !strings.Contains(ref, "/") && p != nil {
			full = p.key + "/" + ref
		}
		if i, ok := s.issues[full]; ok {
			return i.Key
		}
		key, short, _ := strings.Cut(full, "/")
		if src := s.data.project(key); src != nil {
			for _, i := range src.issues {
				if i.ref == short {
					return i.title
				}
			}
		}
		return "an earlier issue"
	})
}

// fieldValue turns the text form of a field into its JSON value. An empty text
// picks a random value.
func (s *seeder) fieldValue(f field, text string) (any, error) {
	switch f.kind {
	case "select", "multi_select":
		if text == "" {
			text = f.options[s.rng.IntN(len(f.options))]
		}
		if f.kind == "multi_select" {
			return strings.Split(text, "+"), nil
		}
		return text, nil
	case "number":
		if text == "" {
			return 1 + s.rng.IntN(5), nil
		}
		return strconv.ParseFloat(text, 64)
	case "checkbox":
		if text == "" {
			return s.rng.IntN(2) == 1, nil
		}
		return strconv.ParseBool(text)
	case "date":
		days := s.rng.IntN(30) - 10
		if text != "" {
			var err error
			if days, err = strconv.Atoi(text); err != nil {
				return nil, err
			}
		}
		return s.date(days), nil
	case "user":
		if text == "" {
			text = s.person()
		}
		return s.ids[text], nil
	case "url":
		if text == "" {
			return fmt.Sprintf("https://example.com/notes/%d", 100+s.rng.IntN(900)), nil
		}
	}
	return text, nil
}

func (s *seeder) createIssue(ctx context.Context, p *seededProject, i *issue) error {
	typeID, err := p.issueType(i.kind)
	if err != nil {
		return err
	}
	status := i.status
	// Sprint work starts open; runSprints finishes it once the sprint runs.
	if i.sprint > 0 && status == "done" {
		status = "todo"
	}
	statusID, err := p.status(status)
	if err != nil {
		return err
	}
	in := object{"title": i.title, "description": s.expand(p, i.description), "type_id": typeID, "status_id": statusID, "priority": i.priority}
	if i.assignee != "" {
		in["assignee_id"] = s.ids[i.assignee]
	}
	if parent, ok := s.issues[p.key+"/"+i.parent]; ok {
		in["parent_id"] = parent.ID
	}
	if i.sprint > 0 {
		in["sprint_id"] = p.sprintIDs[i.sprint-1]
	}
	if i.estimate > 0 {
		in["estimate"] = i.estimate
	}
	if i.due != nil {
		in["due_date"] = s.date(*i.due)
		in["start_date"] = s.date(*i.due - 2 - s.rng.IntN(9))
	}
	if len(i.labels) > 0 {
		var ids []string
		for _, name := range i.labels {
			ids = append(ids, s.labels[name])
		}
		in["label_ids"] = ids
	}
	if i.release != "" {
		in["release_ids"] = []string{p.releaseIDs[i.release]}
	}
	values := object{}
	for _, f := range p.fields {
		text, set := i.fields[f.name]
		if !set && s.rng.IntN(100) >= 40 {
			continue
		}
		v, err := s.fieldValue(f, text)
		if err != nil {
			return fmt.Errorf("%s/%s field %s: %w", p.key, i.ref, f.name, err)
		}
		values[p.fieldIDs[f.name]] = v
	}
	if len(values) > 0 {
		in["fields"] = values
	}
	var out created
	if err := s.clients[s.person()].do(ctx, "POST", "/projects/"+p.detail.ID+"/issues", in, &out); err != nil {
		return err
	}
	s.issues[p.key+"/"+i.ref] = out
	return nil
}

func (s *seeder) linkIssues(ctx context.Context, p *seededProject) error {
	for _, i := range p.issues {
		for _, l := range []struct {
			kind string
			refs []string
		}{{"blocks", i.blocks}, {"relates", i.relates}} {
			for _, ref := range l.refs {
				target, ok := s.issues[p.key+"/"+ref]
				if !ok {
					continue // cut by -small
				}
				err := s.admin.do(ctx, "POST", "/issues/"+s.issues[p.key+"/"+i.ref].ID+"/links", object{"kind": l.kind, "target": target.ID}, nil)
				if err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// runSprints starts and closes the sprints in order, moving open work forward,
// so only one is ever active.
func (s *seeder) runSprints(ctx context.Context, p *seededProject) error {
	for n, sp := range p.sprints {
		if sp.state != "planned" {
			err := s.admin.do(ctx, "POST", "/sprints/"+p.sprintIDs[n]+"/start",
				object{"start_date": s.date(sp.start), "end_date": s.date(sp.end)}, nil)
			if err != nil {
				return err
			}
		}
		for _, i := range p.issues {
			if i.sprint != n+1 || i.status != "done" {
				continue
			}
			done, err := p.status("done")
			if err != nil {
				return err
			}
			who := i.assignee
			if who == "" {
				who = s.people[0]
			}
			if err := s.clients[who].do(ctx, "PATCH", "/issues/"+s.issues[p.key+"/"+i.ref].ID, object{"status_id": done}, nil); err != nil {
				return err
			}
		}
		if sp.state == "closed" {
			next := ""
			if n+1 < len(p.sprintIDs) {
				next = p.sprintIDs[n+1]
			}
			if err := s.admin.do(ctx, "POST", "/sprints/"+p.sprintIDs[n]+"/close", object{"move_open_to": next}, nil); err != nil {
				return err
			}
		}
	}
	return nil
}

var timeNotes = map[bool][]string{
	false: {"Implementation", "Review and fixes", "Testing on devices", "Investigation", "Pairing", "Writing the notes"},
	true:  {"Geliştirme", "İnceleme ve düzeltmeler", "Test", "Araştırma", "Birlikte çalışma", "Notların yazılması"},
}

func (s *seeder) addTime(ctx context.Context, issueID, who, note string, hours float64, daysAgo int) error {
	start := s.today.AddDate(0, 0, -daysAgo).Add(time.Duration(8+s.rng.IntN(8)) * time.Hour)
	return s.clients[who].do(ctx, "POST", "/issues/"+issueID+"/time",
		object{"note": note, "started_at": start.UnixMilli(), "seconds": int(hours * 3600)}, nil)
}

// seedDiscussion adds comments and time entries.
func (s *seeder) seedDiscussion(ctx context.Context, p *seededProject) error {
	for _, i := range p.issues {
		id := s.issues[p.key+"/"+i.ref].ID
		for _, c := range i.comments {
			err := s.clients[c.who].do(ctx, "POST", "/issues/"+id+"/comments", object{"body": s.expand(p, c.body)}, nil)
			if err != nil {
				return err
			}
		}
		for _, t := range i.times {
			if err := s.addTime(ctx, id, t.who, t.note, t.hours, t.daysAgo); err != nil {
				return err
			}
		}
		started := i.status == "progress" || i.status == "review" || i.status == "done"
		if len(i.times) == 0 && started && i.kind != "epic" && i.assignee != "" && i.assignee != agentRef && s.rng.IntN(100) < 60 {
			notes := timeNotes[p.key == "SHOP"]
			for range 1 + s.rng.IntN(3) {
				hours := float64(1+s.rng.IntN(10)) / 2
				if err := s.addTime(ctx, id, i.assignee, notes[s.rng.IntN(len(notes))], hours, 1+s.rng.IntN(20)); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (s *seeder) seedPages(ctx context.Context, p *seededProject, space string, pages []page) error {
	var parents []string // page ID at each depth
	for _, pg := range pages {
		state := "published"
		if pg.draft {
			state = "draft"
		}
		in := object{"title": pg.title, "body": s.expand(p, pg.body), "state": state}
		parents = parents[:pg.depth]
		if pg.depth > 0 {
			in["parent_id"] = parents[pg.depth-1]
		}
		var out created
		if err := s.clients[s.person()].do(ctx, "POST", "/spaces/"+space+"/pages", in, &out); err != nil {
			return err
		}
		parents = append(parents, out.ID)
		s.pages[pg.title], s.bodies[pg.title] = out.ID, in["body"].(string)
	}
	return nil
}

// linkLaterPages writes the pages again that name one which came after them.
func (s *seeder) linkLaterPages(ctx context.Context, p *seededProject, pages []page) error {
	for _, pg := range pages {
		body := s.expand(p, pg.body)
		if body == s.bodies[pg.title] {
			continue
		}
		if err := s.admin.do(ctx, "PATCH", "/pages/"+s.pages[pg.title], object{"body": body}, nil); err != nil {
			return err
		}
	}
	return nil
}

// seedWikis writes the project wikis first so the workspace wiki can link to them.
func (s *seeder) seedWikis(ctx context.Context, projects []*seededProject) error {
	for _, p := range projects {
		if err := s.seedPages(ctx, p, p.detail.SpaceID, p.wiki); err != nil {
			return err
		}
		if err := s.linkLaterPages(ctx, p, p.wiki); err != nil {
			return err
		}
	}
	var spaces []named
	if err := s.admin.do(ctx, "GET", "/workspaces/"+s.workspace+"/spaces", nil, &spaces); err != nil {
		return err
	}
	for _, sp := range spaces {
		if sp.Project == nil {
			if err := s.seedPages(ctx, nil, sp.ID, s.data.wiki); err != nil {
				return err
			}
			if err := s.linkLaterPages(ctx, nil, s.data.wiki); err != nil {
				return err
			}
			s.logf("wiki: %d pages", len(s.pages))
			return nil
		}
	}
	return fmt.Errorf("GET /api/v1/workspaces/%s/spaces: no space without a project for the workspace wiki", s.workspace)
}
