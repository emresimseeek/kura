package mcp

import (
	"context"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/emresimseeek/kura/internal/service"
)

// call is one tool call with what it has looked up so far.
type call struct {
	s *service.Service
	a service.Actor

	spacesList   []service.Workspace
	byWS         map[string][]service.Project
	byWSLite     map[string][]service.Project
	projByID     map[string]service.Project
	metaByID     map[string]service.Project
	names        map[string]map[string]string
	checkedNames map[string]map[string]bool
	roles        map[string]map[string]string
	checkedRoles map[string]map[string]bool
	labelList    map[string][]service.Label
	sprintList   map[string][]service.Sprint
	shipList     map[string][]service.Release
	repoList     map[string][]service.ProjectRepo
	full         map[string]service.ProjectDetail
}

func refuse(message string) error {
	return &service.Error{Status: http.StatusUnprocessableEntity, Code: "invalid", Message: message}
}

var errNotFound = &service.Error{Status: http.StatusNotFound, Code: "not_found", Message: "Not found, or you do not have access to it"}

// near tells whether ref is another spelling of a name: "To Do" for "Todo", or
// "1.4.0" for "v1.4.0". It only counts where nothing has the name itself.
func near(what, name, ref string) bool {
	if what == "release" {
		return service.SameVersion(name, ref)
	}
	short := func(s string) string {
		return strings.ToLower(strings.NewReplacer(" ", "", "-", "", "_", "").Replace(s))
	}
	return short(ref) != "" && short(name) == short(ref)
}

// pick finds the item that ref names, by ID or else by one of its names.
func pick[T any](what, ref string, items []T, keys func(T) (id string, names []string)) (T, error) {
	var found []T
	var known []string
	for _, item := range items {
		id, names := keys(item)
		if id == ref {
			return item, nil
		}
		if slices.ContainsFunc(names, func(n string) bool { return n != "" && strings.EqualFold(n, strings.TrimSpace(ref)) }) {
			found = append(found, item)
		}
		if len(names) > 0 && !slices.Contains(known, names[0]) {
			known = append(known, names[0])
		}
	}
	if len(found) == 0 {
		for _, item := range items {
			if _, names := keys(item); slices.ContainsFunc(names, func(n string) bool { return near(what, n, ref) }) {
				found = append(found, item)
			}
		}
	}
	var none T
	switch {
	case len(found) == 1:
		return found[0], nil
	case len(found) > 1:
		ids := make([]string, len(found))
		for i, item := range found {
			ids[i], _ = keys(item)
		}
		return none, refuse("Several match the " + what + " " + service.QuoteName(ref) + ". Use an ID: " + strings.Join(ids, ", "))
	}
	available := "none"
	if len(known) > 0 {
		shown := known[:min(len(known), 50)]
		quoted := make([]string, len(shown))
		for i, n := range shown {
			quoted[i] = service.QuoteName(n)
		}
		available = strings.Join(quoted, ", ")
	}
	return none, refuse("There is no " + what + " " + service.QuoteName(ref) + ". Available: " + available)
}

func (c *call) workspaces(ctx context.Context) ([]service.Workspace, error) {
	if c.spacesList != nil {
		return c.spacesList, nil
	}
	out, err := c.s.Workspaces(ctx, c.a)
	c.spacesList = out
	return out, err
}

// workspace finds a workspace. An empty ref means the only one.
func (c *call) workspace(ctx context.Context, ref string) (service.Workspace, error) {
	all, err := c.workspaces(ctx)
	if err != nil {
		return service.Workspace{}, err
	}
	if ref == "" {
		ref = c.a.WorkspaceID
	}
	if ref == "" && len(all) == 1 {
		return all[0], nil
	}
	if ref == "" {
		names := make([]string, len(all))
		for i, w := range all {
			names[i] = service.QuoteName(w.Slug)
		}
		return service.Workspace{}, refuse("Say which workspace: " + strings.Join(names, ", "))
	}
	return pick("workspace", ref, all, func(w service.Workspace) (string, []string) { return w.ID, []string{w.Slug, w.Name} })
}

// inWorkspaces lists the workspaces to look in: the given one, or all.
func (c *call) inWorkspaces(ctx context.Context, ref string) ([]service.Workspace, error) {
	if ref == "" {
		return c.workspaces(ctx)
	}
	w, err := c.workspace(ctx, ref)
	return []service.Workspace{w}, err
}

// projects lists the projects of a workspace, archived ones included.
func (c *call) projects(ctx context.Context, workspaceID string) ([]service.Project, error) {
	if out, ok := c.byWS[workspaceID]; ok {
		return out, nil
	}
	out, err := c.s.Projects(ctx, c.a, workspaceID, true)
	if err != nil {
		return nil, err
	}
	if c.byWS == nil {
		c.byWS = map[string][]service.Project{}
	}
	c.byWS[workspaceID] = out
	return out, nil
}

func (c *call) allProjects(ctx context.Context, workspaceRef string) ([]service.Project, error) {
	spaces, err := c.inWorkspaces(ctx, workspaceRef)
	if err != nil {
		return nil, err
	}
	var out []service.Project
	for _, w := range spaces {
		projects, err := c.projects(ctx, w.ID)
		if err != nil {
			return nil, err
		}
		out = append(out, projects...)
	}
	return out, nil
}

// projectsLite lists the projects of a workspace with statuses and types, without counts.
func (c *call) projectsLite(ctx context.Context, workspaceID string) ([]service.Project, error) {
	if out, ok := c.byWSLite[workspaceID]; ok {
		return out, nil
	}
	if out, ok := c.byWS[workspaceID]; ok {
		return out, nil
	}
	out, err := c.s.ProjectsSummary(ctx, c.a, workspaceID, true)
	if err != nil {
		return nil, err
	}
	if c.byWSLite == nil {
		c.byWSLite = map[string][]service.Project{}
	}
	c.byWSLite[workspaceID] = out
	if c.metaByID == nil {
		c.metaByID = map[string]service.Project{}
	}
	for _, p := range out {
		c.metaByID[p.ID] = p
	}
	return out, nil
}

func (c *call) allProjectsLite(ctx context.Context, workspaceRef string) ([]service.Project, error) {
	spaces, err := c.inWorkspaces(ctx, workspaceRef)
	if err != nil {
		return nil, err
	}
	var out []service.Project
	for _, w := range spaces {
		projects, err := c.projectsLite(ctx, w.ID)
		if err != nil {
			return nil, err
		}
		out = append(out, projects...)
	}
	return out, nil
}

// project finds a project by ID, key or name without loading counts, statuses or types.
func (c *call) project(ctx context.Context, ref, workspaceRef string) (service.Project, error) {
	if ref == "" {
		return service.Project{}, refuse("Say which project")
	}
	spaces, err := c.inWorkspaces(ctx, workspaceRef)
	if err != nil {
		return service.Project{}, err
	}
	cached := len(spaces) > 0
	var all []service.Project
	wsIDs := make([]string, len(spaces))
	for i, w := range spaces {
		wsIDs[i] = w.ID
		if list, ok := c.byWS[w.ID]; ok {
			all = append(all, list...)
		} else if list, ok := c.byWSLite[w.ID]; ok {
			all = append(all, list...)
		} else {
			cached = false
		}
	}
	if cached {
		return pick("project", ref, all, func(p service.Project) (string, []string) { return p.ID, []string{p.Key, p.Name} })
	}
	p, err := c.s.FindProject(ctx, c.a, wsIDs, ref)
	if err != nil {
		return service.Project{}, err
	}
	if c.projByID == nil {
		c.projByID = map[string]service.Project{}
	}
	c.projByID[p.ID] = p
	return p, nil
}

// projectMeta finds a project by ID, key or name with statuses and types, without counts.
func (c *call) projectMeta(ctx context.Context, ref, workspaceRef string) (service.Project, error) {
	p, err := c.project(ctx, ref, workspaceRef)
	if err != nil {
		return service.Project{}, err
	}
	return c.projectByID(ctx, p.ID)
}

func (c *call) projectByID(ctx context.Context, id string) (service.Project, error) {
	if p, ok := c.metaByID[id]; ok {
		return p, nil
	}
	for _, list := range c.byWS {
		if i := slices.IndexFunc(list, func(p service.Project) bool { return p.ID == id }); i >= 0 {
			return list[i], nil
		}
	}
	p, err := c.s.ProjectSummary(ctx, c.a, id)
	if err != nil {
		return service.Project{}, err
	}
	if c.metaByID == nil {
		c.metaByID = map[string]service.Project{}
	}
	c.metaByID[id] = p
	return p, nil
}

// fullProject loads a project with its custom fields and members.
func (c *call) fullProject(ctx context.Context, id string) (service.ProjectDetail, error) {
	if out, ok := c.full[id]; ok {
		return out, nil
	}
	out, err := c.s.Project(ctx, c.a, id)
	if err != nil {
		return out, err
	}
	if c.full == nil {
		c.full = map[string]service.ProjectDetail{}
	}
	c.full[id] = out
	return out, nil
}

// peopleFor maps the given user IDs to names the caller may see, former members included.
func (c *call) peopleFor(ctx context.Context, workspaceID string, ids ...string) (map[string]string, error) {
	seen := c.checkedNames[workspaceID]
	var missing []string
	for _, id := range ids {
		if id == "" || seen[id] {
			continue
		}
		if seen == nil {
			if c.checkedNames == nil {
				c.checkedNames = map[string]map[string]bool{}
			}
			seen = map[string]bool{}
			c.checkedNames[workspaceID] = seen
		}
		seen[id] = true
		missing = append(missing, id)
	}
	if len(missing) > 0 {
		found, err := c.s.PeopleNames(ctx, c.a, workspaceID, missing)
		if err != nil {
			for _, id := range missing {
				delete(seen, id)
			}
			return nil, err
		}
		if c.names == nil {
			c.names = map[string]map[string]string{}
		}
		if c.names[workspaceID] == nil {
			c.names[workspaceID] = map[string]string{}
		}
		maps.Copy(c.names[workspaceID], found)
	}
	return c.names[workspaceID], nil
}

// authorRoles maps user IDs to their current role in the workspace/project
// ("owner", "manager", "member", "outside", or "agent").
func (c *call) authorRoles(ctx context.Context, workspaceID, projectID string, ids ...string) (map[string]string, error) {
	key := workspaceID + "\x00" + projectID
	seen := c.checkedRoles[key]
	var missing []string
	for _, id := range ids {
		if id == "" || seen[id] {
			continue
		}
		if seen == nil {
			if c.checkedRoles == nil {
				c.checkedRoles = map[string]map[string]bool{}
			}
			seen = map[string]bool{}
			c.checkedRoles[key] = seen
		}
		seen[id] = true
		missing = append(missing, id)
	}
	if len(missing) > 0 {
		found, err := c.s.AuthorRoles(ctx, c.a, workspaceID, projectID, missing)
		if err != nil {
			for _, id := range missing {
				delete(seen, id)
			}
			return nil, err
		}
		if c.roles == nil {
			c.roles = map[string]map[string]string{}
		}
		if c.roles[key] == nil {
			c.roles[key] = map[string]string{}
		}
		maps.Copy(c.roles[key], found)
	}
	return c.roles[key], nil
}

func authorRole(roles map[string]string, id, imported *string) string {
	if id == nil {
		if imported != nil {
			return "outside"
		}
		return ""
	}
	if r := roles[*id]; r != "" {
		return r
	}
	return "outside"
}

func personMatches(m service.Member, trimmed, normRef string) bool {
	display := service.PersonName(m.User.Kind, m.User.Name, m.User.OwnerName)
	emailMatch := service.SameEmail(deref(m.User.Email), trimmed)
	bareMatch := m.User.Name != "" && strings.EqualFold(m.User.Name, trimmed)
	longMatch := m.User.Kind == "agent" && m.User.OwnerName != nil && *m.User.OwnerName != "" && service.NormalizePersonRef(display) == normRef
	return emailMatch || bareMatch || longMatch
}

// uniquePersonName reports whether display resolves back to userID alone via person lookup.
func uniquePersonName(members []service.Member, userID, display string) bool {
	if userID == "" || display == "" {
		return false
	}
	trimmed := strings.TrimSpace(display)
	normRef := service.NormalizePersonRef(trimmed)
	count, matchedID := 0, ""
	for _, m := range members {
		if personMatches(m, trimmed, normRef) {
			count++
			matchedID = m.User.ID
			if count > 1 {
				return false
			}
		}
	}
	return count == 1 && matchedID == userID
}

// person turns a name, "Name · Owner", email address, ID or "me" into a user ID.
// "none" and an empty ref are nobody.
func (c *call) person(ctx context.Context, workspaceID, ref string) (string, error) {
	switch strings.ToLower(ref) {
	case "", "none":
		return "", nil
	case "me":
		return c.a.UserID, nil
	}
	members, err := c.s.Members(ctx, c.a, workspaceID)
	if err != nil {
		return "", err
	}
	trimmed := strings.TrimSpace(ref)
	normRef := service.NormalizePersonRef(trimmed)
	var found []service.Member
	var known []string
	for _, m := range members {
		if m.User.ID == ref {
			return m.User.ID, nil
		}
		display := service.PersonName(m.User.Kind, m.User.Name, m.User.OwnerName)
		if personMatches(m, trimmed, normRef) {
			found = append(found, m)
		}
		if display != "" && !slices.Contains(known, display) {
			known = append(known, display)
		}
	}
	switch {
	case len(found) == 1:
		return found[0].User.ID, nil
	case len(found) > 1:
		choices := make([]string, len(found))
		for i, m := range found {
			display := service.PersonName(m.User.Kind, m.User.Name, m.User.OwnerName)
			choices[i] = service.QuoteName(display) + " (" + m.User.ID + ")"
		}
		return "", refuse("Several match the person " + service.QuoteName(ref) + ": " + strings.Join(choices, ", "))
	}
	available := "none"
	if len(known) > 0 {
		shown := known[:min(len(known), 50)]
		quoted := make([]string, len(shown))
		for i, n := range shown {
			quoted[i] = service.QuoteName(n)
		}
		available = strings.Join(quoted, ", ")
	}
	return "", refuse("There is no person " + service.QuoteName(ref) + ". Available: " + available)
}

func (c *call) labels(ctx context.Context, workspaceID string) ([]service.Label, error) {
	if out, ok := c.labelList[workspaceID]; ok {
		return out, nil
	}
	out, err := c.s.Labels(ctx, c.a, workspaceID)
	if err != nil {
		return nil, err
	}
	if c.labelList == nil {
		c.labelList = map[string][]service.Label{}
	}
	c.labelList[workspaceID] = out
	return out, nil
}

func (c *call) labelIDs(ctx context.Context, workspaceID string, refs []string) ([]string, error) {
	all, err := c.labels(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	return allOf(refs, func(ref string) (string, error) {
		l, err := pick("label", ref, all, func(l service.Label) (string, []string) { return l.ID, []string{l.Name} })
		return l.ID, err
	})
}

// allOf finds the ID of every ref. A refusal has all that mean nothing.
func allOf(refs []string, find func(ref string) (string, error)) ([]string, error) {
	out, refused := []string{}, []error{}
	for _, ref := range refs {
		id, err := find(ref)
		if err := failure(err); err != nil {
			return nil, err
		}
		if err != nil {
			refused = append(refused, err)
			continue
		}
		out = append(out, id)
	}
	return out, together(refused)
}

func (c *call) sprints(ctx context.Context, projectID string) ([]service.Sprint, error) {
	if out, ok := c.sprintList[projectID]; ok {
		return out, nil
	}
	out, err := c.s.Sprints(ctx, c.a, projectID)
	if err != nil {
		return nil, err
	}
	if c.sprintList == nil {
		c.sprintList = map[string][]service.Sprint{}
	}
	c.sprintList[projectID] = out
	return out, nil
}

// sprint finds a sprint of a project by ID, name or "active".
func (c *call) sprint(ctx context.Context, projectID, ref string) (service.Sprint, error) {
	all, err := c.sprints(ctx, projectID)
	if err != nil {
		return service.Sprint{}, err
	}
	if strings.EqualFold(ref, "active") {
		if i := slices.IndexFunc(all, func(s service.Sprint) bool { return s.State == "active" }); i >= 0 {
			return all[i], nil
		}
		return service.Sprint{}, refuse("No sprint is active in this project")
	}
	return pick("sprint", ref, all, func(s service.Sprint) (string, []string) { return s.ID, []string{s.Name} })
}

// sprintID is sprint for fields where "none" or an empty ref clears the value.
func (c *call) sprintID(ctx context.Context, projectID, ref string) (string, error) {
	if ref == "" || strings.EqualFold(ref, "none") {
		return "", nil
	}
	s, err := c.sprint(ctx, projectID, ref)
	return s.ID, err
}

func (c *call) releases(ctx context.Context, projectID string) ([]service.Release, error) {
	if out, ok := c.shipList[projectID]; ok {
		return out, nil
	}
	out, err := c.s.Releases(ctx, c.a, projectID)
	if err != nil {
		return nil, err
	}
	if c.shipList == nil {
		c.shipList = map[string][]service.Release{}
	}
	c.shipList[projectID] = out
	return out, nil
}

// repos are the connected repositories of a project.
func (c *call) repos(ctx context.Context, projectID string) ([]service.ProjectRepo, error) {
	if out, ok := c.repoList[projectID]; ok {
		return out, nil
	}
	out, err := c.s.ProjectRepos(ctx, c.a, projectID)
	if err != nil {
		if _, code, _ := service.StatusOf(err); code == "outside_scope" {
			return nil, nil
		}
		return nil, err
	}
	if c.repoList == nil {
		c.repoList = map[string][]service.ProjectRepo{}
	}
	c.repoList[projectID] = out
	return out, nil
}

// beingRead tells whether Kura looks at a repository. It does not when the account was
// disconnected or has lost its rights.
func beingRead(r service.ProjectRepo) bool { return r.State == "ok" && deref(r.AccountState) == "ok" }

// linkingCode tells how code finds its tasks. It is empty for a project without a
// repository.
func (c *call) linkingCode(ctx context.Context, projectID string) (string, error) {
	repos, err := c.repos(ctx, projectID)
	if err != nil || len(repos) == 0 {
		return "", err
	}
	if !slices.ContainsFunc(repos, beingRead) {
		return "Kura cannot read GitHub at the moment. Give the address of the pull request to add_task_link, and its state to update_task_link when it changes.", nil
	}
	return "Put the key into the branch or title, or give the address of the pull request or commit to add_task_link.", nil
}

// release finds a release of a project by ID or name.
func (c *call) release(ctx context.Context, projectID, ref string) (service.Release, error) {
	all, err := c.releases(ctx, projectID)
	if err != nil {
		return service.Release{}, err
	}
	return pick("release", ref, all, func(r service.Release) (string, []string) { return r.ID, []string{r.Name} })
}

func (c *call) releaseIDs(ctx context.Context, projectID string, refs []string) ([]string, error) {
	return allOf(refs, func(ref string) (string, error) {
		r, err := c.release(ctx, projectID, ref)
		return r.ID, err
	})
}

func statusKeys(s service.Status) (string, []string) { return s.ID, []string{s.Name, s.Slug} }

func typeKeys(t service.IssueType) (string, []string) { return t.ID, []string{t.Name} }

func statusID(p service.Project, ref string) (string, error) {
	s, err := pick("status", ref, p.Statuses, statusKeys)
	return s.ID, err
}

func typeID(p service.Project, ref string) (string, error) {
	t, err := pick("type", ref, p.Types, typeKeys)
	return t.ID, err
}

func deref[T any](p *T) T {
	if p == nil {
		var none T
		return none
	}
	return *p
}

// marked writes a passage with the words that were found in **. An asterisk of the text
// itself gets a backslash, as in Markdown.
func marked(parts []service.TextPart) string {
	var b strings.Builder
	for _, p := range parts {
		if p.Match {
			b.WriteString("**" + p.Text + "**")
		} else {
			b.WriteString(strings.ReplaceAll(p.Text, "*", `\*`))
		}
	}
	return b.String()
}

// at formats a time in milliseconds as ISO 8601.
func at(ms int64) string { return time.UnixMilli(ms).UTC().Format(time.RFC3339) }

func atPtr(ms *int64) string {
	if ms == nil {
		return ""
	}
	return at(*ms)
}

// when reads an ISO 8601 time into milliseconds.
func when(field, value string) (int64, error) {
	t, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return 0, refuse(field + " must be a time like 2026-01-31T14:00:00Z")
	}
	return t.UnixMilli(), nil
}
