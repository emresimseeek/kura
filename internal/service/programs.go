package service

import (
	"cmp"
	"context"
	"math"
	"slices"
	"strings"
	"unicode"

	"github.com/emresimseeek/kura/internal/store"
)

// Programs of an agent under their own names. The key decides what is allowed and the
// program only signs: its account below the agent has no rights of its own, and wherever
// work is stopped, checked or counted, all names of one agent are one.
// docs/api.md, "Programs of an agent", has the rules.

// KnownPrograms are programs that call themselves otherwise than people do, by what they
// send in lower case. Only these get a name of their own; any other one works as the agent.
var KnownPrograms = map[string]string{
	"antigravity-client":    "Antigravity",
	"claude-code":           "Claude Code",
	"cline":                 "Cline",
	"code - oss":            "VS Code",
	"codex-mcp-client":      "Codex",
	"cursor":                "Cursor",
	"cursor-vscode":         "Cursor",
	"gemini-cli-mcp-client": "Gemini CLI",
	"opencode":              "OpenCode",
	"roo code":              "Roo Code",
	"visual studio code":    "VS Code",
	"zed":                   "Zed",
}

// httpLibraries are what the record of a key has for programs that did not say who they
// are. None of them is a program that worked.
var httpLibraries = []string{"aiohttp", "apache-httpclient", "axios", "bun", "curl", "deno", "go-http-client", "got", "java-http-client",
	"mozilla", "node", "node-fetch", "okhttp", "python", "python-httpx", "python-requests", "reqwest", "ruby", "undici"}

const (
	// maxProgramName is how much of the name that a program gives itself is kept.
	maxProgramName = 40
	// maxSaid is how much of what a program says about itself is looked at.
	maxSaid = 200
)

// Client is what a program says about itself.
type Client struct {
	Name    string `json:"name"`
	Version string `json:"version,omitempty"`
}

// String is what the record of a key says.
func (c Client) String() string { return clientName(c.Name + " " + c.Version) }

// cut keeps a program from sending a book.
func (c Client) cut() Client {
	return Client{cutRunes(c.Name, maxSaid), cutRunes(c.Version, maxSaid)}
}

func cutRunes(v string, n int) string {
	r := []rune(v[:min(len(v), 4*n)])
	return string(r[:min(len(r), n)])
}

// ClientOf finds a known program in a user agent. Others only say there which library
// they use.
func ClientOf(agent string) (Client, bool) {
	name, version, _ := strings.Cut(agent, "/")
	if KnownPrograms[strings.ToLower(name)] == "" {
		return Client{}, false
	}
	version, _, _ = strings.Cut(version, " ")
	return Client{Name: name, Version: version}.cut(), true
}

// cleanProgram makes one short line of the name that a program gives, without what a
// program in between has added.
func cleanProgram(v string) string {
	v = strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r), unicode.IsControl(r):
			return ' '
		case !unicode.IsPrint(r):
			return -1
		}
		return r
	}, cutRunes(v, maxSaid))), " ")
	for strings.HasSuffix(v, ")") {
		i := strings.LastIndex(v, "(via ")
		if i < 0 {
			break
		}
		v = strings.TrimSpace(v[:i])
	}
	return strings.TrimSpace(cutRunes(v, maxProgramName))
}

// program returns how a program is found, and how it is shown when people know it. Its
// version is no part of either, so that an update makes no new agent.
func (c Client) program() (id, label string) {
	id = strings.ToLower(cleanProgram(c.Name))
	if known := KnownPrograms[id]; known != "" {
		return strings.ToLower(known), known
	}
	return id, ""
}

// recordedClient is the way back from Client.String, as far as there is one. now is the
// program that calls, whose name is known without a version.
func recordedClient(said string, now Client) Client {
	lower := strings.ToLower(said)
	is := func(name string) bool {
		rest, ok := strings.CutPrefix(lower, name)
		return ok && (rest == "" || rest[0] == ' ' && isVersion(rest[1:]))
	}
	if is(strings.ToLower(clientName(now.Name))) {
		return now
	}
	for name := range KnownPrograms {
		if is(name) {
			return Client{Name: name}
		}
	}
	// All browsers begin with the same one, see ProgramOf.
	if library, _, _ := strings.Cut(strings.ReplaceAll(lower, "/", " "), " "); slices.Contains(httpLibraries, library) {
		return Client{}
	}
	if i := strings.LastIndexByte(said, ' '); i > 0 && isVersion(said[i+1:]) {
		said = said[:i]
	}
	return Client{Name: said}
}

// shownClient is what people read of the record of a key: a known program has the name there
// that it has as an agent, with its version. What is stored stays as it was said.
func shownClient(said string) string {
	label := KnownPrograms[strings.ToLower(recordedClient(said, Client{}).Name)]
	if label == "" {
		return said
	}
	if i := strings.LastIndexByte(said, ' '); i > 0 && isVersion(said[i+1:]) {
		label += said[i:]
	}
	return label
}

// isVersion tells 2.1.0, v3 or latest/2.6 from the second word of a name.
func isVersion(v string) bool {
	return !strings.Contains(v, " ") && strings.ContainsFunc(v, unicode.IsDigit)
}

// generalNames are what people call an agent before they think of a name. Only then does
// Kura offer that of its program.
var generalNames = []string{"agent", "agents", "ai", "ai agent", "ai assistant", "assistant", "bot", "coding agent", "my agent",
	"ajan", "asistan", "ai asistan", "yapay zeka"}

func isGeneralName(name string) bool {
	return slices.Contains(generalNames, strings.Join(strings.Fields(strings.Trim(strings.ToLower(name), "0123456789 #-")), " "))
}

// One agent

// oneAgent are the accounts of the agent that an account belongs to: that agent and all
// names below it, also those that are not used any more. For a person it is the person. It
// takes the ID of the account.
const oneAgent = `(SELECT n.id FROM users one JOIN users n ON n.id = COALESCE(one.program_of, one.id) OR n.program_of = COALESCE(one.program_of, one.id) WHERE one.id = ?)`

// owns reports whether what belongs to an account is the caller's: their own, or for an
// agent that of any of its names, because its key could sign with each of them.
func (a Actor) owns(ctx context.Context, q *store.Q, id *string) (own bool, err error) {
	if id == nil || a.UserID == "" || *id == a.UserID || a.Kind != "agent" {
		return id != nil && *id == a.UserID && *id != "", nil
	}
	return sameAgent(ctx, q, *id, a.UserID)
}

// sameAgent reports whether two accounts are names of one agent.
func sameAgent(ctx context.Context, q *store.Q, one, other string) (same bool, err error) {
	if one == other {
		return true, nil
	}
	return same, q.Get(ctx, &same, `SELECT ? IN `+oneAgent, one, other)
}

// mainAgent is the agent that a name belongs to, and every other account itself.
func mainAgent(ctx context.Context, q *store.Q, id string) (string, error) {
	var of *string
	err := q.Get(ctx, &of, `SELECT program_of FROM users WHERE id = ?`, id)
	if store.NotFound(err) {
		err = nil
	}
	return firstNonEmpty(deref(of), id), err
}

// notAName refuses what belongs to the agent for the account of one of its programs.
func notAName(ctx context.Context, q *store.Q, id string, about matter) error {
	var agent string
	err := q.Get(ctx, &agent, `SELECT m.name FROM users u JOIN users m ON m.id = u.program_of WHERE u.id = ?`, id)
	if store.NotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if about == itsRole {
		return invalid("It has the role of " + QuoteName(agent))
	}
	return invalid("This is the name of a program. Do that with its agent " + QuoteName(agent))
}

// matter is what somebody wants to change of an account.
type matter int

const (
	anything matter = iota
	itsRole
)

// Who signs

// signature is a program of an agent with the account that it works with.
type signature struct {
	Program string `db:"program"`
	UserID  string `db:"user_id"`
	Name    string `db:"name"`
}

func signaturesOf(ctx context.Context, q *store.Q, agentID string) (all []signature, err error) {
	return all, q.Select(ctx, &all, `SELECT ap.program, ap.user_id, u.name FROM agent_programs ap JOIN users u ON u.id = ap.user_id WHERE ap.agent_id = ?`, agentID)
}

// as is the caller under one of its names, or as it is when the program is unknown.
func (a Actor) as(program string) (Actor, bool) {
	i := slices.IndexFunc(a.signatures, func(x signature) bool { return x.Program == program })
	if i < 0 {
		return a, false
	}
	a.UserID, a.Name = a.signatures[i].UserID, a.signatures[i].Name
	return a, true
}

// knownProgramLabel returns the canonical display label for a known program ID, or empty if unknown.
func knownProgramLabel(id string) string {
	for _, label := range KnownPrograms {
		if strings.ToLower(label) == id {
			return label
		}
	}
	return ""
}

func isKnownProgram(id string) bool {
	return knownProgramLabel(id) != ""
}

// Sign returns the caller under the name of the program that calls, creating one for a
// known program when it calls with a writable key. That never fails for what a program says:
// whoever is unknown works as the agent itself.
func (s *Service) Sign(ctx context.Context, a Actor, c Client) (Actor, error) {
	return s.sign(ctx, a, c, true)
}

// SignExisting returns the caller under its existing program name without creating a new
// account or recording a program on the agent.
func (s *Service) SignExisting(ctx context.Context, a Actor, c Client) (Actor, error) {
	return s.sign(ctx, a, c, false)
}

func (s *Service) sign(ctx context.Context, a Actor, c Client, create bool) (Actor, error) {
	if a.Kind != "agent" || a.KeyID == "" {
		return a, nil
	}
	id, label := c.program()
	canCreate := create && a.allows(ScopeWrite)
	if canCreate && a.agentType != agentRunner && a.program == nil && id != "" && isKnownProgram(id) {
		if err := s.setAgentProgram(ctx, a.AgentID, id); err != nil {
			return a, err
		}
		a.program = &id
	}
	if !a.ownNames || id == "" {
		return a, nil
	}
	// A name is for a program that people know. A script or a test that calls itself something
	// would only fill the list of agents, so it gets none; one from an earlier version stays.
	if named, ok := a.as(id); ok || !canCreate || !isKnownProgram(id) || label == "" || a.agentType == agentRunner {
		return named, nil
	}
	return s.newProgram(ctx, a, c, id, label)
}

func (s *Service) setAgentProgram(ctx context.Context, agentID, program string) error {
	return s.DB.Q().Exec(ctx, `UPDATE users SET program = ?, updated_at = ? WHERE id = ? AND kind = 'agent' AND program IS NULL`,
		program, store.Now(), agentID)
}

// signsStill gives back the agent itself when its key stopped giving names since the call
// began. The workspace must be shared, so that this holds until the end.
func (a Actor) signsStill(ctx context.Context, q *store.Q) (Actor, error) {
	if a.AgentID == "" || a.AgentID == a.UserID {
		return a, nil
	}
	var on bool
	if err := q.Get(ctx, &on, `SELECT own_names FROM api_keys WHERE id = ?`, a.KeyID); err != nil || on {
		return a, orNotFound(err)
	}
	a.UserID, a.Name = a.AgentID, a.AgentName
	return a, nil
}

// lockAgent locks the workspaces of an agent and then the agent itself, in the order of
// ARCHITECTURE.md, and returns the workspaces. Names come, go and hand over work only then.
func lockAgent(ctx context.Context, q *store.Q, agentID string) ([]string, error) {
	of := func() (ids []string, err error) {
		return ids, q.Select(ctx, &ids, `SELECT workspace_id FROM workspace_members WHERE user_id = ? ORDER BY workspace_id`, agentID)
	}
	ids, err := of()
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		if err := q.Lock(ctx, "workspaces", id); err != nil {
			return nil, err
		}
	}
	if err := q.Lock(ctx, "users", agentID); err != nil {
		return nil, err
	}
	return of()
}

// newProgram finds out which account a program works with that has not called before.
func (s *Service) newProgram(ctx context.Context, a Actor, c Client, id, label string) (Actor, error) {
	if !isKnownProgram(id) || label == "" || a.agentType == agentRunner {
		return a, nil
	}
	// The call is about something else.
	ctx = withoutSubject(withoutAction(ctx))
	named := a
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		workspaces, err := lockAgent(ctx, q, a.AgentID)
		if err != nil || len(workspaces) == 0 {
			return err
		}
		if a.signatures, err = signaturesOf(ctx, q, a.AgentID); err != nil {
			return err
		}
		if len(a.signatures) == 0 {
			// Whoever worked most with this agent goes on as it, with all that is there.
			if err := firstProgram(ctx, q, a, c); err != nil {
				return err
			}
			if a.signatures, err = signaturesOf(ctx, q, a.AgentID); err != nil {
				return err
			}
		}
		// Somebody can have been faster.
		var ok bool
		if named, ok = a.as(id); ok {
			return nil
		}
		x := signature{Program: id, UserID: store.NewID()}
		if x.Name, err = nameOfProgram(ctx, q, a, label); err != nil {
			return err
		}
		now := store.Now()
		if err := q.Exec(ctx, `INSERT INTO users (id, kind, agent_type, owner_id, program_of, program, name, created_at, updated_at)
			SELECT CAST(? AS TEXT), kind, agent_type, owner_id, id, CAST(? AS TEXT), CAST(? AS TEXT), CAST(? AS BIGINT), CAST(? AS BIGINT) FROM users WHERE id = ?`, x.UserID, id, x.Name, now, now, a.AgentID); err != nil {
			return err
		}
		if err := q.Exec(ctx, `INSERT INTO workspace_members (workspace_id, user_id, role, limited, joined_at)
			SELECT workspace_id, CAST(? AS TEXT), role, limited, CAST(? AS BIGINT) FROM workspace_members WHERE user_id = ?`, x.UserID, now, a.AgentID); err != nil {
			return err
		}
		if err := addProgram(ctx, q, a.AgentID, id, label, x.UserID); err != nil {
			return err
		}
		var events changes
		for _, w := range workspaces {
			events = append(events, Event{WorkspaceID: w, Kind: "member.created", NewValue: &x.UserID})
		}
		if err := s.audit(ctx, q, a, "agent.created", "user", x.UserID, map[string]any{"name": x.Name, "program_of": a.AgentID}); err != nil {
			return err
		}
		if err := s.record(ctx, q, a, events...); err != nil {
			return err
		}
		open, err := workOf(ctx, q, a.AgentID, c)
		if err != nil {
			return err
		}
		if err := s.passOn(ctx, q, a, open, x.UserID); err != nil {
			return err
		}
		a.signatures = append(a.signatures, x)
		named, _ = a.as(id)
		return nil
	})
	return named, err
}

func addProgram(ctx context.Context, q *store.Q, agentID, id, label, userID string) error {
	return q.Insert(ctx, "agent_programs", "agent_id, program, label, user_id, created_at", agentID, id, label, userID, store.Now())
}

// callsOf limits calls c to those that programs of an agent made with its own keys.
const callsOf = `c.via = 'mcp' AND c.api_key_id IN (SELECT id FROM api_keys WHERE user_id = ?)`

// firstProgram writes down which program takes over the agent itself: the one that a person
// named it after, or the one that did the most lately, or else whoever comes first. Reads and
// refused calls do not count, because a test of the connection makes those too. This is decided once.
func firstProgram(ctx context.Context, q *store.Q, a Actor, c Client) error {
	var rows []struct {
		Client string `db:"client"`
		Calls  int    `db:"calls"`
	}
	if err := q.Select(ctx, &rows, `SELECT c.client, COUNT(*) AS calls FROM api_key_calls c WHERE `+callsOf+` AND c.id >= ? AND c.writes AND c.status = 'ok' GROUP BY c.client ORDER BY c.client`,
		a.AgentID, store.IDAt(ago(keepCalls))); err != nil {
		return err
	}
	type tally struct {
		id, label string
		calls     int
	}
	id, label := c.program()
	all := []tally{{id: id, label: label}}
	for _, r := range rows {
		id, label := recordedClient(r.Client, c).program()
		if !isKnownProgram(id) {
			continue
		}
		i := slices.IndexFunc(all, func(t tally) bool { return t.id == id })
		if i < 0 {
			i, all = len(all), append(all, tally{id: id, label: label})
		}
		all[i].calls += r.Calls
	}
	name := strings.ToLower(strings.TrimSpace(a.AgentName))
	for _, known := range KnownPrograms {
		if strings.ToLower(known) == name && !slices.ContainsFunc(all, func(t tally) bool { return t.id == name }) {
			all = append(all, tally{id: name, label: known})
		}
	}
	for i := range all {
		if all[i].id == name || strings.ToLower(all[i].label) == name {
			all[i].calls = math.MaxInt
		}
	}
	// The first of equal ones is whoever calls now.
	most := slices.MaxFunc(all, func(x, y tally) int { return cmp.Compare(x.calls, y.calls) })
	if err := q.Exec(ctx, `UPDATE users SET program = ?, updated_at = ? WHERE id = ? AND kind = 'agent' AND program IS NULL`,
		most.id, store.Now(), a.AgentID); err != nil {
		return err
	}
	return addProgram(ctx, q, a.AgentID, most.id, most.label, a.AgentID)
}

// workOf returns the open issues of the agent itself that a program works on: it claimed
// them last, or where nobody did, it wrote on them last with more than a comment. They are
// its work, and it would hear otherwise that somebody else has them.
func workOf(ctx context.Context, q *store.Q, agentID string, c Client) ([]string, error) {
	var rows []struct {
		IssueID string `db:"issue_id"`
		Client  string `db:"client"`
		Claims  bool   `db:"claims"`
	}
	if err := q.Select(ctx, &rows, `SELECT c.issue_id, c.client, c.action = 'claim_task' AS claims FROM api_key_calls c JOIN issues i ON i.id = c.issue_id
		WHERE `+callsOf+` AND c.writes AND c.status = 'ok' AND c.action <> 'create_task_comment' AND i.assignee_id = ? AND i.resolved_at IS NULL ORDER BY c.id`, agentID, agentID); err != nil {
		return nil, err
	}
	last, claimed := map[string]string{}, map[string]bool{}
	for _, r := range rows {
		if r.Claims || !claimed[r.IssueID] {
			last[r.IssueID], claimed[r.IssueID] = r.Client, r.Claims
		}
	}
	want, _ := c.program()
	var out []string
	for id, client := range last {
		if got, _ := recordedClient(client, c).program(); got == want {
			out = append(out, id)
		}
	}
	slices.Sort(out)
	return out, nil
}

// nameOfProgram is the name for a program that nobody has yet where the agent works.
func nameOfProgram(ctx context.Context, q *store.Q, a Actor, label string) (string, error) {
	var taken []string
	if err := q.Select(ctx, &taken, `SELECT DISTINCT u.name FROM users u JOIN workspace_members wm ON wm.user_id = u.id
		WHERE wm.workspace_id IN (SELECT workspace_id FROM workspace_members WHERE user_id = ?)`, a.AgentID); err != nil {
		return "", err
	}
	if !slices.ContainsFunc(taken, func(name string) bool { return store.Normalize(name) == store.Normalize(label) }) {
		return label, nil
	}
	return strings.TrimSpace(cutRunes(label+" · "+a.AgentName, 80)), nil
}

// passOn gives open issues of one name of an agent to another, with the run that goes on.
// The work goes on as it was, so nobody is told and nobody is woken. The workspaces must be
// locked.
func (s *Service) passOn(ctx context.Context, q *store.Q, a Actor, ids []string, to string) error {
	for _, id := range ids {
		p, err := projectWith(ctx, q, id)
		if err != nil {
			return err
		}
		is, err := loadIssue(ctx, q, id)
		if err != nil {
			return err
		}
		if err := q.Exec(ctx, `UPDATE issues SET assignee_id = ?, updated_at = ? WHERE id = ?`, to, store.Now(), id); err != nil {
			return err
		}
		if err := q.Exec(ctx, `UPDATE agent_runs SET agent_id = ? WHERE issue_id = ? AND agent_id = ? AND ended_at IS NULL`, to, id, is.AssigneeID); err != nil {
			return err
		}
		e := issueEvent(p, id, "issue.updated").changed("assignee_id", is.AssigneeID, &to)
		e.Quiet = true
		if err := s.record(ctx, q, a, e); err != nil {
			return err
		}
	}
	return nil
}

func openIssuesOf(ctx context.Context, q *store.Q, userID string) (ids []string, err error) {
	return ids, q.Select(ctx, &ids, `SELECT id FROM issues WHERE assignee_id = ? AND resolved_at IS NULL ORDER BY id`, userID)
}

// endNames makes all programs of a key the agent itself again. What its names hold through
// this key goes back to the agent, whose workspaces must be locked. When no other key gives
// names, nobody can work under one any more, so everything that the names have goes back.
func (s *Service) endNames(ctx context.Context, q *store.Q, a Actor, k APIKey) error {
	var ids []string
	if err := q.Select(ctx, &ids, `SELECT id FROM issues WHERE resolved_at IS NULL AND assignee_id IN (SELECT id FROM users WHERE program_of = ?)
		AND (claimed_key_id = ? OR NOT EXISTS (SELECT 1 FROM api_keys o WHERE o.user_id = ? AND o.id <> ? AND o.own_names AND o.revoked_at IS NULL
			AND (o.expires_at IS NULL OR o.expires_at > ?))) ORDER BY id`, k.UserID, k.ID, k.UserID, k.ID, store.Now()); err != nil {
		return err
	}
	return s.passOn(ctx, q, a, ids, k.UserID)
}

// retireName ends a name: its programs work as another account of the same agent from now
// on, which gets its open issues, what it has not read, what it watches and the webhooks
// that wake it. It leaves every workspace, and all entries keep it. The agent must be
// locked.
func (s *Service) retireName(ctx context.Context, q *store.Q, a Actor, id, into string) error {
	open, err := openIssuesOf(ctx, q, id)
	if err != nil {
		return err
	}
	if err := s.passOn(ctx, q, a, open, into); err != nil {
		return err
	}
	for _, move := range []string{
		`UPDATE agent_programs SET user_id = ? WHERE user_id = ?`,
		`UPDATE webhooks SET agent_id = ? WHERE agent_id = ?`,
	} {
		if err := q.Exec(ctx, move, into, id); err != nil {
			return err
		}
	}
	if err := q.Exec(ctx, `UPDATE notifications SET user_id = ? WHERE user_id = ? AND read_at IS NULL
		AND NOT EXISTS (SELECT 1 FROM notifications o WHERE o.user_id = ? AND o.event_id = notifications.event_id)`, into, id, into); err != nil {
		return err
	}
	var watched []struct {
		IssueID *string `db:"issue_id"`
		PageID  *string `db:"page_id"`
	}
	if err := q.Select(ctx, &watched, `SELECT issue_id, page_id FROM watchers WHERE user_id = ? ORDER BY id`, id); err != nil {
		return err
	}
	for _, w := range watched {
		if err := s.watch(ctx, q, into, w.IssueID, w.PageID); err != nil {
			return err
		}
	}
	var workspaces []string
	if err := q.Select(ctx, &workspaces, `SELECT workspace_id FROM workspace_members WHERE user_id = ? ORDER BY workspace_id`, id); err != nil {
		return err
	}
	var events changes
	for _, w := range workspaces {
		if err := s.leave(ctx, q, w, id); err != nil {
			return err
		}
		events = append(events, Event{WorkspaceID: w, Kind: "member.deleted", OldValue: &id})
	}
	return s.record(ctx, q, a, events...)
}

// MergeInput says with which account a program goes on.
type MergeInput struct {
	Into string `json:"into" doc:"The agent, or another name below it"`
}

// MergeName lets a program work under another name of the same agent, such as after it
// changed what it calls itself. Whoever can rename the agent can do that.
func (s *Service) MergeName(ctx context.Context, a Actor, workspaceID, id string, in MergeInput) (Member, error) {
	var m Member
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		if _, err := s.managedUser(ctx, q, a, id); err != nil {
			return err
		}
		if _, err := s.workspaceRole(ctx, q, a, workspaceID, canRead); err != nil {
			return err
		}
		agent, err := mainAgent(ctx, q, id)
		if err != nil {
			return err
		}
		if _, err := lockAgent(ctx, q, agent); err != nil {
			return err
		}
		from, err := loadMember(ctx, q, workspaceID, id)
		if err != nil {
			return err
		}
		if from.User.ProgramOf == nil {
			return invalid("Only the name of a program can be merged, not an agent")
		}
		if m, err = loadMember(ctx, q, workspaceID, in.Into); err != nil && err != errNotFound {
			return err
		}
		if in.Into == id || err != nil || in.Into != agent && deref(m.User.ProgramOf) != agent {
			return invalid("Choose another name of the same agent")
		}
		if err := s.audit(ctx, q, a, "agent.merged", "user", id, map[string]any{"into": in.Into, "name": m.User.Name}); err != nil {
			return err
		}
		if err := s.retireName(ctx, q, a, id, in.Into); err != nil {
			return err
		}
		m, err = loadMember(ctx, q, workspaceID, in.Into)
		return err
	})
	return m, err
}

// loadPrograms fills in what the programs of each member are called, and for an agent that
// still has a general name the one that it could have.
func loadPrograms(ctx context.Context, q *store.Q, workspaceID string, members []Member) error {
	var rows []struct {
		UserID   string `db:"user_id"`
		Label    string `db:"label"`
		Declined bool   `db:"name_declined"`
	}
	if err := q.Select(ctx, &rows, `SELECT ap.user_id, ap.label, ap.name_declined FROM agent_programs ap JOIN workspace_members wm ON wm.user_id = ap.user_id
		WHERE wm.workspace_id = ? ORDER BY ap.created_at, ap.program`, workspaceID); err != nil {
		return err
	}
	programs, declined := map[string][]string{}, map[string]bool{}
	for _, r := range rows {
		programs[r.UserID] = append(programs[r.UserID], r.Label)
		declined[r.UserID] = declined[r.UserID] || r.Declined
	}
	for i := range members {
		u := &members[i].User
		u.Programs = orEmpty(programs[u.ID])
		if len(u.Programs) > 0 && u.ProgramOf == nil && !declined[u.ID] && isGeneralName(u.Name) {
			u.SuggestedName = &u.Programs[0]
		}
	}
	return nil
}

// lockName locks all workspaces of a name below an agent, because the name leaves all of them
// with one. For every other account it does nothing.
func lockName(ctx context.Context, q *store.Q, id string) error {
	agent, err := mainAgent(ctx, q, id)
	if err == nil && agent != id {
		_, err = lockAgent(ctx, q, agent)
	}
	return err
}

// namesJoin brings the names that programs of an agent use into a workspace that the agent
// has joined.
func namesJoin(ctx context.Context, q *store.Q, workspaceID, agentID string) error {
	return q.Exec(ctx, `INSERT INTO workspace_members (workspace_id, user_id, role, limited, joined_at)
		SELECT wm.workspace_id, u.id, wm.role, wm.limited, wm.joined_at FROM workspace_members wm JOIN users u ON u.program_of = wm.user_id
		WHERE wm.workspace_id = ? AND wm.user_id = ? AND u.id IN (SELECT user_id FROM agent_programs) ON CONFLICT DO NOTHING`, workspaceID, agentID)
}

// namesFollow keeps the role of the names of an agent the same as its own. Their rights
// come from the agent anyway, but this is what lists show.
func namesFollow(ctx context.Context, q *store.Q, workspaceID, agentID string) error {
	return q.Exec(ctx, `UPDATE workspace_members SET role = (SELECT m.role FROM workspace_members m WHERE m.workspace_id = ? AND m.user_id = ?),
		limited = (SELECT m.limited FROM workspace_members m WHERE m.workspace_id = ? AND m.user_id = ?)
		WHERE workspace_id = ? AND user_id IN (SELECT id FROM users WHERE program_of = ?)`, workspaceID, agentID, workspaceID, agentID, workspaceID, agentID)
}

// Sessions of older clients

// SealClient keeps what a program said when it connected, for the ID of its session: older
// ones do not say it again. That is no sign-in, because every request has its key.
func (s *Service) SealClient(a Actor, c Client) string {
	return s.seal("mcp-session:"+a.KeyID, toJSON(c.cut()))
}

// maxSession is longer than any ID that SealClient makes.
const maxSession = 8000

// OpenClient reads it back. An ID that is damaged, made for another key or by somebody else
// counts as none.
func (s *Service) OpenClient(a Actor, id string) (Client, bool) {
	if id == "" || len(id) > maxSession {
		return Client{}, false
	}
	plain, err := s.unseal("mcp-session:"+a.KeyID, id)
	if err != nil {
		return Client{}, false
	}
	c := fromJSON[Client](plain)
	return c, c.Name != ""
}
