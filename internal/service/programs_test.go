package service

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/emresimseeek/kura/internal/store"
)

// newKey makes a key of an agent and returns its text and ID.
func (e *env) newKey(agentID string, scopes ...string) (token, id string) {
	e.t.Helper()
	k, token, err := e.CreateAPIKey(e.t.Context(), e.owner, APIKeyInput{UserID: agentID, Name: "Key", Scopes: scopes})
	e.ok(err)
	return token, k.ID
}

// as is what a request of a program becomes that has a key.
func (e *env) as(token, program string) Actor {
	e.t.Helper()
	a := must(e.KeyActor(e.t.Context(), token, "mcp", ""))(e.t)
	a.Program = program
	return must(e.Sign(e.t.Context(), a, Client{Name: program, Version: "1.0"}))(e.t)
}

// worked writes calls of a program into the record of a key.
func (e *env) worked(a Actor, program, issueID string, times int) {
	e.t.Helper()
	for range times {
		e.called(a, program, "update_task", issueID)
	}
}

func (e *env) called(a Actor, program, tool, issueID string) {
	e.t.Helper()
	e.sql(`INSERT INTO api_key_calls (id, api_key_id, via, action, writes, status, client, issue_id, created_at) VALUES (?, ?, 'mcp', ?, TRUE, 'ok', ?, ?, ?)`,
		store.NewID(), a.KeyID, tool, program, optional(issueID), store.Now())
}

// programsOf lists the accounts of an agent as "name: programs", the agent first.
func (e *env) programsOf(agentID string) string {
	e.t.Helper()
	var out []string
	for _, m := range must(e.Members(e.t.Context(), e.owner, e.ws.ID))(e.t) {
		line := m.User.Name + ": " + strings.Join(m.User.Programs, ", ")
		if m.User.ID == agentID {
			out = append([]string{line}, out...)
		} else if deref(m.User.ProgramOf) == agentID {
			out = append(out, line)
		}
	}
	slices.Sort(out[1:])
	return strings.Join(out, "; ")
}

func TestNamesOfPrograms(t *testing.T) {
	for sent, label := range KnownPrograms {
		if id, got := (Client{Name: sent, Version: "9"}).program(); got != label || id != strings.ToLower(label) {
			t.Errorf("%q is %q, %q", sent, id, got)
		}
	}
	for _, name := range []string{"CODEX-MCP-CLIENT", "codex-mcp-client (via a proxy 0.1)", " codex-mcp-client\n"} {
		if id, got := (Client{Name: name, Version: "9"}).program(); got != "Codex" || id != "codex" {
			t.Errorf("%q is %q, %q", name, id, got)
		}
	}
	if c, ok := ClientOf("codex-mcp-client/2.1 (something) x/3"); !ok || c.Version != "2.1" || c.Name != "codex-mcp-client" {
		t.Errorf("the user agent of codex-mcp-client is %+v", c)
	}
	for _, test := range []struct{ name, id, label string }{
		{"", "", ""},
		{" \t\n ", "", ""},
		{"\u202e\u200b\u2066", "", ""},
		{"Some-Inspector", "some-inspector", ""},
		{"rocket", "rocket", ""},
		{"rocket (via bridge 0.1.37) (via other)", "rocket", ""},
		{"(via bridge)", "", ""},
		{"rocket\r\nset-cookie: x", "rocket set-cookie: x", ""},
		{"ro\u202ecket\u200f\x00\x1b[31m", "rocket [31m", ""},
		{"ro\xff\xfecket", "ro\ufffd\ufffdcket", ""},
		{strings.Repeat("ş", 200), strings.Repeat("ş", 40), ""},
		{strings.Repeat("a b ", 1000), strings.TrimSpace(strings.Repeat("a b ", 10)), ""},
		{"<b>rocket</b>", "<b>rocket</b>", ""},
	} {
		if id, label := (Client{Name: test.name}).program(); id != test.id || label != test.label || !utf8.ValidString(label) {
			t.Errorf("%.40q is %q, %q", test.name, id, label)
		}
	}
	for _, agent := range []string{"", "node", "python-httpx/0.28", "Mozilla/5.0 (X11)", "rocket/1.0"} {
		if c, ok := ClientOf(agent); ok {
			t.Errorf("the user agent %q is %+v", agent, c)
		}
	}
}

func TestProgramsInTheRecord(t *testing.T) {
	now := Client{Name: "Rocket Launcher 9", Version: "1.0"}
	want, _ := now.program()
	for said, id := range map[string]string{
		now.String(): want, "Rocket Launcher 9": want, "Rocket Launcher 9 0.3-beta": want,
		"Rocket Launcher 90": "rocket launcher", "other tool 1.2.3": "other tool", "other tool": "other tool",
		"node": "", "python-httpx/0.28": "", "Mozilla/5.0 Firefox": "", "": "", "mcp-remote 0.1": "mcp-remote",
	} {
		if got, _ := recordedClient(said, now).program(); got != id {
			t.Errorf("%q is read as %q, not %q", said, got, id)
		}
	}
	for said, want := range map[string]string{
		"claude-code 2.1": "Claude Code 2.1", "Claude-Code": "Claude Code", "cursor-vscode 1.0": "Cursor 1.0", "code - oss 1.9": "VS Code 1.9",
		"other tool 1.2.3": "other tool 1.2.3", "claude-codex 1": "claude-codex 1", "claude-code later": "claude-code later",
		"curl 8.7.1": "curl 8.7.1", "Mozilla/5.0 (X11) Firefox/140": "Mozilla/5.0 (X11) Firefox/140", "": "",
	} {
		if got := shownClient(said); got != want {
			t.Errorf("%q is shown as %q, not %q", said, got, want)
		}
	}
	if _, got := recordedClient((Client{Name: "codex-mcp-client", Version: "2.1.0"}).String(), now).program(); got != "Codex" {
		t.Errorf("codex-mcp-client with a version is read as %q", got)
	}
	for name, general := range map[string]bool{"Agent": true, "agent 2": true, "My Agent": true, "Ajan": true, "BOT-3": true, "": false, "Rocket": false, "Agent Smith": false} {
		if isGeneralName(name) != general {
			t.Errorf("%q is a general name: %v", name, !general)
		}
	}
}

// The key decides what is allowed and the program only signs. So whatever holds one name of an
// agent back holds back all of them, the agent itself too, and only another agent can help.
func TestAnotherNameDoesNotHelp(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		e.standards(true)
		e.asks(e.p)
		mia := e.join("Mia Member", "member")
		agent, other := e.agent(e.owner, "Agent").UserID, e.agent(e.owner, "Other").UserID
		token, _ := e.newKey(agent, "read", "write", "delete")
		again, _ := e.newKey(agent, "read", "write")
		foreign, _ := e.newKey(other, "read", "write", "delete")
		task, work := e.p.kind("Task"), e.p.status("In Progress")
		done, review := ptr(e.p.status("Done")), ptr(e.p.status("In Review"))

		status := func(id *string) func(ctx context.Context, a Actor, is, fresh IssueDetail) error {
			return func(ctx context.Context, a Actor, is, _ IssueDetail) error {
				return skip(e.UpdateIssue(ctx, a, is.ID, IssueInput{StatusID: id}))
			}
		}
		stopped := func(worker Actor, is IssueDetail) { e.stop(is.Issue, e.owner) }
		paused := func(Actor, IssueDetail) { must(e.PauseAgent(ctx, e.owner, agent))(t) }
		planned := func(worker Actor, is IssueDetail) { e.plan(worker, is.ID) }
		onFresh := func(ctx context.Context, a Actor, _, fresh IssueDetail) error {
			return skip(e.ClaimIssue(ctx, a, fresh.ID, ClaimInput{}))
		}
		rules := []struct {
			name string
			code string
			// helps is true where another agent may do what no name of this one may.
			helps bool
			// plan asks for a plan before work begins.
			plan bool
			// before happens after worker took an issue.
			before func(worker Actor, is IssueDetail)
			// try is what the other name does, with that issue or with a new one.
			try func(ctx context.Context, a Actor, is, fresh IssueDetail) error
		}{
			{"stopped, a comment", "stopped", true, false, stopped, func(ctx context.Context, a Actor, is, _ IssueDetail) error {
				return skip(e.AddComment(ctx, a, is.ID, "", "On I go", ""))
			}},
			{"stopped, a change", "stopped", true, false, stopped, func(ctx context.Context, a Actor, is, _ IssueDetail) error {
				return skip(e.UpdateIssue(ctx, a, is.ID, IssueInput{Title: ptr("Changed")}))
			}},
			{"stopped, taking it over", "stopped", false, false, stopped, func(ctx context.Context, a Actor, is, _ IssueDetail) error {
				err := skip(e.ClaimIssue(ctx, a, is.ID, ClaimInput{}))
				if a.AgentID == other && codeOf(err) == "held" {
					return errStoppedForAll
				}
				return err
			}},
			{"stopped, taking it for itself in a change", "stopped", false, false, stopped, func(ctx context.Context, a Actor, is, _ IssueDetail) error {
				err := skip(e.UpdateIssue(ctx, a, is.ID, IssueInput{AssigneeID: &a.UserID}))
				if a.AgentID == other && codeOf(err) == "held" {
					return errStoppedForAll
				}
				return err
			}},
			{"all work stopped, the same issue", "stopped", false, false, paused, func(ctx context.Context, a Actor, is, _ IssueDetail) error {
				err := skip(e.ClaimIssue(ctx, a, is.ID, ClaimInput{}))
				if a.AgentID == other && codeOf(err) == "held" {
					return errStoppedForAll
				}
				return err
			}},
			{"all work stopped, another issue", "stopped", true, false, paused, onFresh},
			{"all work stopped, a new issue", "stopped", true, false, paused, func(ctx context.Context, a Actor, _, _ IssueDetail) error {
				return skip(e.CreateIssue(ctx, a, e.p.ID, IssueInput{Title: ptr("New")}))
			}},
			{"plan first, working without one", "plan_needed", false, true, func(Actor, IssueDetail) {}, status(review)},
			{"plan first, a plan that waits", "plan_needed", false, true, planned, status(review)},
			{"plan first, approving it", "session_required", false, true, planned, func(ctx context.Context, a Actor, is, _ IssueDetail) error {
				return skip(e.ApprovePlan(ctx, a, e.load(is.ID).Question.ID, ""))
			}},
			{"done by somebody else", "done_unmet", true, false, func(Actor, IssueDetail) { e.asks(e.p, DoneOther) }, status(done)},
			{"done by somebody else, taking it over first", "done_unmet", false, false, func(Actor, IssueDetail) { e.asks(e.p, DoneOther) },
				func(ctx context.Context, a Actor, is, _ IssueDetail) error {
					e.ok(skip(e.UpdateIssue(ctx, a, is.ID, IssueInput{AssigneeID: &a.UserID})))
					return skip(e.UpdateIssue(ctx, a, is.ID, IssueInput{StatusID: done}))
				}},
			{"done by somebody else, giving it to a person first", "done_unmet", true, false, func(worker Actor, is IssueDetail) {
				e.asks(e.p, DoneOther)
				must(e.UpdateIssue(ctx, worker, is.ID, IssueInput{AssigneeID: &mia.UserID}))(t)
			}, status(done)},
			{"done by somebody else, back to the start first", "done_unmet", true, false, func(worker Actor, is IssueDetail) {
				e.asks(e.p, DoneOther)
				must(e.UpdateIssue(ctx, worker, is.ID, IssueInput{StatusID: ptr(e.p.status("Todo")), AssigneeID: ptr("")}))(t)
			}, status(done)},
		}

		// The first program is the agent itself, the others have names below it. Another key
		// of the agent is no other agent either.
		e.as(token, "codex-mcp-client")
		programs := []func() Actor{
			func() Actor { return e.as(token, "codex-mcp-client") }, func() Actor { return e.as(token, "opencode") },
			func() Actor { return e.as(token, "cursor") }, func() Actor { return e.as(again, "opencode") },
		}
		used := map[string]bool{}
		for _, p := range programs {
			used[p().UserID] = true
		}
		if len(used) != 3 || !used[agent] {
			t.Fatalf("the programs work as %v", used)
		}
		for _, rule := range rules {
			for w, worker := range programs[:2] {
				run := func(who string, a func() Actor, want string) {
					t.Helper()
					e.planFirst(task, rule.plan)
					is, fresh := e.issue("Work", IssueInput{}), e.issue("Fresh", IssueInput{})
					must(e.UpdateIssue(ctx, worker(), is.ID, IssueInput{AssigneeID: ptr(worker().UserID), StatusID: &work}))(t)
					rule.before(worker(), is)
					entries := e.count(`SELECT COUNT(*) FROM events WHERE actor_id = ? AND issue_id = ?`, a().UserID, fresh.ID)
					if got := codeOf(rule.try(ctx, a(), is, fresh)); got != want {
						t.Errorf("%s, work of program %d: %s is answered with %q, want %q", rule.name, w, who, got, want)
					}
					if n := e.count(`SELECT COUNT(*) FROM events WHERE actor_id = ? AND issue_id = ?`, a().UserID, fresh.ID); want != "" && n != entries {
						t.Errorf("%s: %s left a trace", rule.name, who)
					}
					must(e.ResumeAgent(ctx, e.owner, agent, false))(t)
					e.asks(e.p)
				}
				for o, name := range programs {
					run(fmt.Sprint("program ", o), name, rule.code)
				}
				want := rule.code
				if rule.helps {
					want = ""
				}
				run("another agent", func() Actor { return e.as(foreign, "codex-mcp-client") }, want)
			}
		}
	})
}

// errStoppedForAll stands for a refusal that has another code for other agents.
var errStoppedForAll = fail(409, codeStopped, "Only a person can let it go on")

// A name has only what its agent has, whatever its own row in a workspace or project says.
func TestNameHasTheRightsOfItsAgent(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		elsewhere := e.project("Atlas", "ATL")
		private := must(e.CreateProject(ctx, e.owner, e.ws.ID, ProjectInput{Name: ptr("Private"), Key: ptr("PRI"), Visibility: ptr("private")}))(t)
		f := e.fixture()
		ops := e.operations(f, elsewhere)
		olaf := e.join("Olaf Owner", "member")
		agent := must(e.CreateAgent(ctx, olaf, e.ws.ID, "Agent"))(t).User.ID
		_, token, err := e.CreateAPIKey(ctx, olaf, APIKeyInput{UserID: agent, Name: "Key", Scopes: []string{"read", "write", "delete"}})
		e.ok(err)
		e.as(token, "codex-mcp-client")
		name := e.as(token, "opencode")
		// Nothing writes this, and it must not matter.
		e.sql(`UPDATE workspace_members SET role = 'owner', limited = FALSE WHERE user_id = ?`, name.UserID)
		for _, p := range []string{e.p.ID, elsewhere.ID, private.ID} {
			e.sql(`INSERT INTO project_members (project_id, user_id, role) VALUES (?, ?, 'lead')`, p, name.UserID)
		}
		e.refused(skip(e.Project(ctx, e.as(token, "opencode"), private.ID)), "not_found")

		member := func(who, set string) { e.sql(`UPDATE workspace_members SET `+set+` WHERE user_id = ?`, who) }
		for _, state := range []struct {
			name        string
			set, reset  func()
			read, write string
		}{
			{"the agent is a viewer", func() { member(agent, "role = 'viewer'") }, func() { member(agent, "role = 'member'") }, "", "forbidden"},
			{"its owner is a viewer", func() { member(olaf.UserID, "role = 'viewer'") }, func() { member(olaf.UserID, "role = 'member'") }, "", "forbidden"},
			{"the agent is limited", func() { member(agent, "limited = TRUE") }, func() { member(agent, "limited = FALSE") }, "not_found", "not_found"},
			{"its owner is limited", func() { member(olaf.UserID, "limited = TRUE") }, func() { member(olaf.UserID, "limited = FALSE") }, "not_found", "not_found"},
			{"the key is limited", func() {
				e.sql(`UPDATE api_keys SET limited = TRUE WHERE user_id = ?`, agent)
			}, func() { e.sql(`UPDATE api_keys SET limited = FALSE WHERE user_id = ?`, agent) }, "not_found", "not_found"},
			{"the agent is gone", func() { e.sql(`DELETE FROM workspace_members WHERE user_id = ?`, agent) }, func() {}, "not_found", "not_found"},
		} {
			state.set()
			for _, program := range []string{"codex-mcp-client", "opencode"} {
				a := e.as(token, program)
				for _, op := range ops {
					want := state.write
					if op.need == canRead {
						want = state.read
					}
					if want != "not_found" && op.person {
						continue
					}
					if got := codeOf(op.run(ctx, a)); got != want {
						t.Errorf("%s: %s by the %s program answered %q, want %q", state.name, op.name, program, got, want)
					}
				}
			}
			state.reset()
		}
	})
}

// What is a matter of the agent cannot be done to one of its names.
func TestNamesAreNoAgents(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		agent := e.agent(e.owner, "Agent").UserID
		token, _ := e.newKey(agent)
		e.as(token, "codex-mcp-client")
		name := e.as(token, "opencode").UserID
		_, _, key := e.CreateAPIKey(ctx, e.owner, APIKeyInput{UserID: name, Name: "Key"})
		for what, err := range map[string]error{
			"a key":                   key,
			"a pause":                 skip(e.PauseAgent(ctx, e.owner, name)),
			"the end of a pause":      skip(e.ResumeAgent(ctx, e.owner, name, true)),
			"a role":                  skip(e.UpdateMember(ctx, e.owner, e.ws.ID, name, MemberInput{Role: ptr("viewer")})),
			"a place in a project":    skip(e.SetProjectMember(ctx, e.owner, e.p.ID, name, "viewer")),
			"a role by an admin":      skip(e.AdminSetMember(ctx, e.admin(), e.ws.ID, name, "viewer")),
			"being disabled":          skip(e.AdminUpdateUser(ctx, e.admin(), name, AdminUserInput{Disabled: ptr(true)})),
			"a merge of the agent":    skip(e.MergeName(ctx, e.owner, e.ws.ID, agent, MergeInput{Into: name})),
			"a merge with itself":     skip(e.MergeName(ctx, e.owner, e.ws.ID, name, MergeInput{Into: name})),
			"a merge with a person":   skip(e.MergeName(ctx, e.owner, e.ws.ID, name, MergeInput{Into: e.owner.UserID})),
			"a merge with a stranger": skip(e.MergeName(ctx, e.owner, e.ws.ID, name, MergeInput{Into: e.agent(e.owner, "Other").UserID})),
		} {
			if codeOf(err) != "invalid" {
				t.Errorf("%s for a name is answered with %v", what, err)
			}
		}
		mia := e.join("Mia Member", "member")
		e.refused(skip(e.MergeName(ctx, mia, e.ws.ID, name, MergeInput{Into: agent})), "not_found")
		e.refused(skip(e.MergeName(ctx, e.as(token, "codex-mcp-client"), e.ws.ID, name, MergeInput{Into: agent})), "session_required")
		// The names follow what is done to the agent.
		must(e.UpdateMember(ctx, e.owner, e.ws.ID, agent, MemberInput{Role: ptr("viewer")}))(t)
		if n := e.count(`SELECT COUNT(*) FROM workspace_members WHERE role = 'viewer' AND user_id IN (?, ?)`, agent, name); n != 2 {
			t.Errorf("%d of two accounts became viewers", n)
		}
	})
}

func TestFirstProgram(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		for _, test := range []struct {
			name, agent string
			calls       map[string]int
			// want is what lists show after codex-mcp-client called.
			want string
		}{
			{"nobody called before", "Agent", nil, "Agent: Codex"},
			{"a program with a version called", "Agent", map[string]int{"codex-mcp-client 0.9": 2}, "Agent: Codex"},
			{"another one called more often", "Agent", map[string]int{"codex-mcp-client 1.0": 2, "cursor 2.0": 3, "node": 9}, "Agent: Cursor; Codex: Codex"},
			{"as often", "Agent", map[string]int{"codex-mcp-client 1.0": 3, "cursor 2.0": 3}, "Agent: Codex"},
			{"several versions count together", "Agent", map[string]int{"codex-mcp-client 1.0": 3, "cursor 1.0": 2, "cursor 2.0": 2}, "Agent: Cursor; Codex: Codex"},
			{"the agent has the name of a known one", "OpenCode", nil, "OpenCode: OpenCode; Codex: Codex"},
			{"the agent has the name of one that called", "Cursor", map[string]int{"codex-mcp-client 1.0": 5, "cursor 1.0": 1}, "Cursor: Cursor; Codex: Codex"},
			{"the agent has the name of whoever calls", "Codex", map[string]int{"cursor 1.0": 5}, "Codex: Codex"},
		} {
			agent := e.agent(e.owner, test.agent)
			token, _ := e.newKey(agent.UserID)
			for said, n := range test.calls {
				e.worked(agent, said, "", n)
			}
			// Reads and refused calls do not count, however many there are.
			e.sql(`INSERT INTO api_key_calls (id, api_key_id, via, action, writes, status, client, created_at) VALUES
				(?, ?, 'mcp', 'whoami', FALSE, 'ok', 'opencode 1.0', ?), (?, ?, 'mcp', 'update_task', TRUE, 'forbidden', 'opencode 1.0', ?)`,
				store.NewID(), agent.KeyID, store.Now(), store.NewID(), agent.KeyID, store.Now())
			// Old ones do not count.
			e.sql(`INSERT INTO api_key_calls (id, api_key_id, via, action, status, client, created_at) VALUES (?, ?, 'mcp', 'whoami', 'ok', 'ancient', 1)`, store.IDAt(1), agent.KeyID)
			for range 2 {
				e.as(token, "codex-mcp-client")
				if got := e.programsOf(agent.UserID); got != test.want {
					t.Errorf("%s: %s, want %s", test.name, got, test.want)
				}
			}
			e.ok(e.AdminDeleteUser(t.Context(), e.admin(), agent.UserID))
		}
	})
}

// The work that a program had as the agent goes with it, and nobody is told or woken.
func TestProgramTakesItsWorkAlong(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		agent := e.agent(e.owner, "Agent")
		agent.Program = "codex-mcp-client 1.0"
		token, _ := e.newKey(agent.UserID)
		hook, _ := e.hook(nowhere, "", agent.UserID, wakeKinds...)
		mine, theirs, finished := e.issue("Mine", IssueInput{}), e.issue("Theirs", IssueInput{}), e.issue("Finished", IssueInput{})
		for _, is := range []IssueDetail{mine, theirs, finished} {
			must(e.ClaimIssue(ctx, agent, is.ID, ClaimInput{}))(t)
		}
		must(e.UpdateIssue(ctx, agent, finished.ID, IssueInput{StatusID: ptr(e.p.status("Done"))}))(t)
		e.worked(agent, "cursor 1.0", "", 9)
		e.worked(agent, "cursor 1.0", mine.ID, 1)
		e.worked(agent, "codex-mcp-client 1.0", mine.ID, 1)
		e.worked(agent, "codex-mcp-client 1.0", theirs.ID, 1)
		e.worked(agent, "cursor 1.0", theirs.ID, 1)
		e.worked(agent, "codex-mcp-client 1.0", finished.ID, 1)
		e.queued(hook)
		told := e.count(`SELECT COUNT(*) FROM notifications`)

		rocket := e.as(token, "codex-mcp-client")
		if rocket.UserID == agent.UserID || rocket.AgentID != agent.UserID {
			t.Fatalf("it works as %+v", rocket)
		}
		for is, want := range map[string]string{mine.ID: rocket.UserID, theirs.ID: agent.UserID, finished.ID: agent.UserID} {
			if got := deref(e.load(is).AssigneeID); got != want {
				t.Errorf("%s has %s", e.load(is).Title, got)
			}
		}
		if runs := must(e.Runs(ctx, e.owner, mine.ID))(t); len(runs) != 1 || runs[0].EndedAt != nil || deref(runs[0].AgentID) != rocket.UserID {
			t.Errorf("the runs are %+v", runs)
		}
		if c := must(e.ClaimIssue(ctx, rocket, mine.ID, ClaimInput{}))(t); deref(c.Issue.AgentState) != agentWorking || e.runs(mine.ID) != "open" {
			t.Errorf("claimed again it is %s with the runs %s", deref(c.Issue.AgentState), e.runs(mine.ID))
		}
		if n := e.count(`SELECT COUNT(*) FROM notifications`); n != told || len(e.queued(hook)) != 0 {
			t.Errorf("%d people were told, or it was woken", n-told)
		}
		// Another program does not take the work of this one by accident.
		if _, err := e.ClaimIssue(ctx, e.as(token, "cursor"), mine.ID, ClaimInput{}); err == nil {
			t.Error("two programs have one issue")
		}
	})
}

func TestManyPrograms(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		agent := e.agent(e.owner, "Agent").UserID
		token, _ := e.newKey(agent)
		// All at once, and each twice.
		known := []string{"codex-mcp-client", "opencode", "cursor", "zed", "claude-code", "cline"}
		programs := len(known)
		type answer struct {
			program int
			a       Actor
			err     error
		}
		answers := make(chan answer)
		for i := range 2 * programs {
			go func() {
				a, err := e.KeyActor(ctx, token, "mcp", "")
				if err == nil {
					a, err = e.Sign(ctx, a, Client{Name: known[i%programs]})
				}
				answers <- answer{i % programs, a, err}
			}()
		}
		worked := map[int]string{}
		for range 2 * programs {
			x := <-answers
			e.ok(x.err)
			if before := worked[x.program]; before != "" && before != x.a.UserID {
				t.Errorf("program %d has two names", x.program)
			}
			worked[x.program] = x.a.UserID
		}
		if n := e.count(`SELECT COUNT(*) FROM users WHERE program_of = ?`, agent); n != programs-1 {
			t.Errorf("%d names for %d programs", n, programs)
		}
		if n := e.count(`SELECT COUNT(*) FROM agent_programs WHERE user_id = ?`, agent); n != 1 {
			t.Errorf("%d programs are the agent itself", n)
		}
	})
}

func TestUnknownProgramAndExistingName(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		agent := e.agent(e.owner, "Agent").UserID
		token, _ := e.newKey(agent)
		// An unknown program (a script) works as the agent, makes no account and does not become the first program.
		script := e.as(token, "my-script")
		if script.UserID != agent || script.Name != "Agent" {
			t.Errorf("an unknown program works as %+v", script)
		}
		if n := e.count(`SELECT COUNT(*) FROM users WHERE program_of = ?`, agent); n != 0 {
			t.Errorf("an unknown program made %d accounts", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM agent_programs WHERE agent_id = ?`, agent); n != 0 {
			t.Errorf("an unknown program made %d rows in agent_programs", n)
		}
		// Even when it came before a known one, the known one becomes the first program.
		known := e.as(token, "codex-mcp-client")
		if known.UserID != agent || known.Name != "Agent" {
			t.Errorf("the first known program works as %+v", known)
		}
		if got := e.programsOf(agent); got != "Agent: Codex" {
			t.Errorf("the programs are %q, want Agent: Codex", got)
		}
		// An unknown one that already has a name in agent_programs keeps it.
		oldID := store.NewID()
		now := store.Now()
		e.sql(`INSERT INTO users (id, name, kind, owner_id, program_of, created_at, updated_at) VALUES (?, 'legacy', 'agent', ?, ?, ?, ?)`, oldID, e.owner.UserID, agent, now, now)
		e.sql(`INSERT INTO workspace_members (workspace_id, user_id, role, joined_at) VALUES (?, ?, 'member', ?)`, e.ws.ID, oldID, now)
		e.sql(`INSERT INTO agent_programs (agent_id, program, user_id, created_at) VALUES (?, 'legacy', ?, ?)`, agent, oldID, now)
		if got := e.as(token, "legacy"); got.UserID != oldID || got.Name != "legacy" {
			t.Errorf("an unknown program with an existing name works as %+v", got)
		}
	})
}

func TestNameThatIsTaken(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		one, two := e.agent(e.owner, "Agent"), e.agent(e.owner, "Çırak")
		e.join("Codex", "member")
		first, _ := e.newKey(one.UserID)
		second, _ := e.newKey(two.UserID)
		e.as(first, "cursor")
		e.as(second, "cursor")
		for _, program := range []string{"codex-mcp-client", "opencode"} {
			e.as(first, program)
			e.as(second, program)
		}
		if got := e.programsOf(one.UserID); got != "Agent: Cursor; Codex · Agent: Codex; OpenCode: OpenCode" {
			t.Errorf("the names are %s", got)
		}
		if got := e.programsOf(two.UserID); got != "Çırak: Cursor; Codex · Çırak: Codex; OpenCode · Çırak: OpenCode" {
			t.Errorf("the names are %s", got)
		}
	})
}

// Whoever claimed an issue works on it. A comment by another program is no reason to lose it.
func TestCommentTakesNoWorkAlong(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		agent := e.agent(e.owner, "Agent")
		token, _ := e.newKey(agent.UserID)
		e.worked(agent, "codex-mcp-client 1.0", "", 9)
		claimed, given, own := e.issue("Claimed", IssueInput{}), e.issue("Given", IssueInput{}), e.issue("Claimed by the other", IssueInput{})
		for _, is := range []IssueDetail{claimed, given, own} {
			must(e.ClaimIssue(ctx, agent, is.ID, ClaimInput{}))(t)
		}
		e.called(agent, "codex-mcp-client 1.0", "claim_task", claimed.ID)
		e.called(agent, "codex-mcp-client 1.0", "update_task", claimed.ID)
		e.called(agent, "opencode 1.0", "update_task", claimed.ID)
		e.called(agent, "opencode 1.0", "create_task_comment", claimed.ID)
		e.called(agent, "codex-mcp-client 1.0", "update_task", given.ID)
		e.called(agent, "opencode 1.0", "create_task_comment", given.ID)
		e.called(agent, "codex-mcp-client 1.0", "claim_task", own.ID)
		e.called(agent, "opencode 1.0", "claim_task", own.ID)
		e.called(agent, "codex-mcp-client 1.0", "update_task", own.ID)

		second := e.as(token, "opencode")
		for is, want := range map[string]string{claimed.ID: agent.UserID, given.ID: agent.UserID, own.ID: second.UserID} {
			if got := deref(e.load(is).AssigneeID); got != want {
				t.Errorf("%s has %s", e.load(is).Title, got)
			}
		}
	})
}

// When no key gives names any more, nobody could ever work on what only a name has.
func TestLastOwnNamesOff(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		agent := e.agent(e.owner, "Agent").UserID
		token, id := e.newKey(agent)
		_, beside := e.newKey(agent)
		e.as(token, "codex-mcp-client")
		name := e.as(token, "opencode").UserID
		is := e.issue("Given to a name", IssueInput{AssigneeID: &name})
		turn := func(id string, on bool) {
			t.Helper()
			must(e.UpdateAPIKey(ctx, e.owner, id, APIKeyChange{OwnNames: &on}))(t)
		}
		turn(id, false)
		if got := deref(e.load(is.ID).AssigneeID); got != name {
			t.Errorf("the other key gives names, and %s has the issue", got)
		}
		turn(id, true)
		// A key that nobody can use any more gives none.
		e.sql(`UPDATE api_keys SET expires_at = 1 WHERE id = ?`, beside)
		e.sql(`UPDATE api_keys SET revoked_at = 1 WHERE user_id = ? AND id NOT IN (?, ?)`, agent, id, beside)
		turn(id, false)
		if c := must(e.ClaimIssue(ctx, e.as(token, "opencode"), is.ID, ClaimInput{}))(t); deref(c.Issue.AssigneeID) != agent || e.runs(is.ID) != "open" {
			t.Errorf("claimed it has %s", deref(c.Issue.AssigneeID))
		}
	})
}

// What waits for a name goes with its program: news, what it watches, and what wakes it.
func TestRetiredNameLeavesNothingBehind(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		agent := e.agent(e.owner, "Agent").UserID
		token, _ := e.newKey(agent)
		e.as(token, "codex-mcp-client")
		for how, retire := range map[string]func(old, now string) error{
			"merged": func(old, now string) error {
				return skip(e.MergeName(ctx, e.owner, e.ws.ID, old, MergeInput{Into: now}))
			},
			"removed": func(old, now string) error { return e.RemoveMember(ctx, e.owner, e.ws.ID, old) },
			"deleted": func(old, now string) error { return e.AdminDeleteUser(ctx, e.admin(), old) },
		} {
			oldName := map[string]string{"merged": "cline", "removed": "cursor", "deleted": "zed"}[how]
			old, into := e.as(token, oldName), Actor{UserID: agent, Kind: "agent", Scopes: []string{"read"}}
			if how == "merged" {
				into = e.as(token, "roo code")
			}
			both, one := e.issue("Both watch", IssueInput{}), e.issue("One watches", IssueInput{})
			for _, id := range []string{both.ID, one.ID} {
				e.ok(e.DB.Tx(ctx, func(q *store.Q) error { return e.watch(ctx, q, old.UserID, &id, nil) }))
			}
			e.ok(e.DB.Tx(ctx, func(q *store.Q) error { return e.watch(ctx, q, into.UserID, &both.ID, nil) }))
			hook, _ := e.hook(nowhere, "", old.UserID, wakeKinds...)
			read := must(e.AddComment(ctx, e.owner, one.ID, "", "Read already", ""))(t)
			e.sql(`UPDATE notifications SET read_at = 1 WHERE user_id = ?`, old.UserID)
			must(e.AddComment(ctx, e.owner, one.ID, "", "Not read yet", ""))(t)
			must(e.AddComment(ctx, e.owner, both.ID, "", "Both hear it", ""))(t)

			e.ok(retire(old.UserID, into.UserID))
			waiting := func(issueID string) int {
				return e.count(`SELECT COUNT(*) FROM notifications n JOIN events e ON e.id = n.event_id WHERE n.user_id = ? AND e.issue_id = ? AND n.read_at IS NULL`, into.UserID, issueID)
			}
			if a, b := waiting(one.ID), waiting(both.ID); a != 1 || b != 1 {
				t.Errorf("%s: %d and %d comments wait, after %s", how, a, b, read.ID)
			}
			if n := e.count(`SELECT COUNT(*) FROM watchers WHERE user_id = ?`, old.UserID); n != 0 {
				t.Errorf("%s: it still watches %d", how, n)
			}
			// Removing a name from a workspace ends what it did there, as for every member.
			want := 1
			if how == "removed" {
				want = 0
			}
			if n := e.count(`SELECT COUNT(*) FROM watchers WHERE user_id = ? AND issue_id = ?`, into.UserID, one.ID); n != want {
				t.Errorf("%s: %d watch the issue", how, n)
			}
			e.queued(hook)
			e.issue("Wakes it", IssueInput{AssigneeID: &into.UserID})
			if got := kinds(e.queued(hook)); got != "agent.assigned" {
				t.Errorf("%s: the webhook hears %q", how, got)
			}
		}
	})
}

// The history finds the agent of a name by its account, so an administrator who deletes one
// must not open the rule that somebody else finishes the work.
func TestDeletedNameStillCounts(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		e.standards(true)
		e.asks(e.p, DoneOther)
		agent := e.agent(e.owner, "Agent").UserID
		token, _ := e.newKey(agent)
		first, name := e.as(token, "codex-mcp-client"), e.as(token, "opencode")
		is, done := e.issue("Work", IssueInput{}), ptr(e.p.status("Done"))
		must(e.ClaimIssue(ctx, name, is.ID, ClaimInput{}))(t)
		listed := func() (n int) {
			t.Helper()
			for _, u := range must(e.AdminUsers(ctx, e.admin(), ""))(t) {
				if u.ID == name.UserID {
					n++
				}
			}
			return n
		}
		agents := func() int { return must(e.Overview(ctx, e.admin()))(t).Agents }
		before := agents()
		if listed() != 1 {
			t.Error("the name is not in the list")
		}
		e.ok(e.AdminDeleteUser(ctx, e.admin(), name.UserID))
		if got := deref(e.load(is.ID).AssigneeID); got != agent || listed() != 0 || e.as(token, "opencode").UserID != agent {
			t.Errorf("the issue has %s, and the name is in the list %d times", got, listed())
		}
		if n := agents(); n != before-1 {
			t.Errorf("%d agents are counted, and there were %d", n, before)
		}
		e.refused(e.AdminDeleteUser(ctx, e.admin(), name.UserID), "not_found")
		must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{AssigneeID: ptr("")}))(t)
		e.refused(skip(e.UpdateIssue(ctx, first, is.ID, IssueInput{StatusID: done})), "done_unmet")
		must(e.UpdateIssue(ctx, e.agent(e.owner, "Other"), is.ID, IssueInput{StatusID: done}))(t)
	})
}

func TestOwnNamesOffAndOn(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		agent := e.agent(e.owner, "Agent").UserID
		token, id := e.newKey(agent)
		beside, _ := e.newKey(agent)
		e.as(token, "codex-mcp-client")
		name := e.as(token, "opencode")
		is, other := e.issue("Work", IssueInput{}), e.issue("With the other key", IssueInput{})
		must(e.ClaimIssue(ctx, name, is.ID, ClaimInput{}))(t)
		must(e.ClaimIssue(ctx, e.as(beside, "opencode"), other.ID, ClaimInput{}))(t)

		if k := must(e.UpdateAPIKey(ctx, e.owner, id, APIKeyChange{OwnNames: ptr(false)}))(t); k.OwnNames {
			t.Error("the key still gives names")
		}
		if a := e.as(token, "opencode"); a.UserID != agent || a.Name != "Agent" {
			t.Errorf("it works as %+v", a)
		}
		if a := e.as(token, "cursor"); a.UserID != agent || e.count(`SELECT COUNT(*) FROM agent_programs`) != 2 {
			t.Errorf("a new program works as %s", a.Name)
		}
		if got := deref(e.load(is.ID).AssigneeID); got != agent || e.runs(is.ID) != "open" {
			t.Errorf("the issue has %s, with the runs %s", got, e.runs(is.ID))
		}
		if got := deref(e.load(other.ID).AssigneeID); got != name.UserID || e.as(beside, "opencode").UserID != name.UserID {
			t.Errorf("the issue of the other key has %s", got)
		}
		// A call that began before finds out that it is late.
		late := e.issue("Late", IssueInput{})
		if c := must(e.ClaimIssue(ctx, name, late.ID, ClaimInput{}))(t); deref(c.Issue.AssigneeID) != agent {
			t.Errorf("a late call claimed for %s", deref(c.Issue.AssigneeID))
		}

		must(e.UpdateAPIKey(ctx, e.owner, id, APIKeyChange{OwnNames: ptr(true)}))(t)
		if a := e.as(token, "opencode"); a.UserID != name.UserID {
			t.Errorf("it got another account, %+v", a)
		}
		e.refused(skip(e.UpdateAPIKey(ctx, e.join("Mia Member", "member"), id, APIKeyChange{OwnNames: ptr(false)})), "not_found")
		// Without a program, or without the wish, nothing is made.
		_, off, err := e.CreateAPIKey(ctx, e.owner, APIKeyInput{UserID: agent, Name: "Off", OwnNames: ptr(false)})
		e.ok(err)
		people, _ := e.newKey("")
		names := e.count(`SELECT COUNT(*) FROM users`)
		for token, want := range map[string]string{off: agent, people: e.owner.UserID} {
			if a := e.as(token, "zed"); a.UserID != want {
				t.Errorf("it works as %+v", a)
			}
		}
		if a := e.as(token, "mcp-remote"); a.UserID != agent || e.count(`SELECT COUNT(*) FROM users`) != names {
			t.Errorf("a program that says nothing works as %s", a.Name)
		}
	})
}

func TestNamesInAnotherWorkspace(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		agent := e.agent(e.owner, "Agent").UserID
		token, _ := e.newKey(agent)
		e.as(token, "codex-mcp-client")
		name := e.as(token, "opencode")
		second := must(e.CreateWorkspace(ctx, e.owner, WorkspaceInput{Name: ptr("Second")}))(t)
		p := must(e.CreateProject(ctx, e.owner, second.ID, ProjectInput{Name: ptr("Far"), Key: ptr("FAR")}))(t)
		e.refused(skip(e.Project(ctx, name, p.ID)), "not_found")
		must(e.AdminSetMember(ctx, e.admin(), second.ID, agent, "member"))(t)
		must(e.Project(ctx, name, p.ID))(t)

		far := must(e.CreateIssue(ctx, e.owner, p.ID, IssueInput{Title: ptr("Far")}))(t)
		near := e.issue("Near", IssueInput{})
		for _, id := range []string{far.ID, near.ID} {
			must(e.ClaimIssue(ctx, name, id, ClaimInput{}))(t)
		}
		// Without its name the program goes on as the agent, in every workspace.
		e.ok(e.RemoveMember(ctx, e.owner, second.ID, name.UserID))
		if a := e.as(token, "opencode"); a.UserID != agent {
			t.Errorf("it works as %s", a.Name)
		}
		if n := e.count(`SELECT COUNT(*) FROM workspace_members WHERE user_id = ?`, name.UserID); n != 0 {
			t.Errorf("the name is still in %d workspaces", n)
		}
		if got := deref(e.load(near.ID).AssigneeID); got != agent {
			t.Errorf("the issue has %s", got)
		}
		if is := must(e.Issue(ctx, e.owner, far.ID))(t); is.AssigneeID != nil {
			t.Errorf("the issue where the name was removed has %s", *is.AssigneeID)
		}
		// When the agent leaves, its names do.
		third := e.as(token, "cursor").UserID
		e.ok(e.RemoveMember(ctx, e.owner, second.ID, agent))
		if n := e.count(`SELECT COUNT(*) FROM workspace_members WHERE workspace_id = ? AND user_id IN (?, ?)`, second.ID, agent, third); n != 0 {
			t.Errorf("%d of its accounts stayed", n)
		}
	})
}

func TestMergeNames(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		agent := e.agent(e.owner, "Agent").UserID
		token, _ := e.newKey(agent)
		e.as(token, "codex-mcp-client")
		old, now := e.as(token, "cline"), e.as(token, "cursor")
		open, finished := e.issue("Open", IssueInput{}), e.issue("Finished", IssueInput{})
		for _, is := range []IssueDetail{open, finished} {
			must(e.ClaimIssue(ctx, old, is.ID, ClaimInput{}))(t)
		}
		words := must(e.AddComment(ctx, old, open.ID, "", "As the old one", ""))(t)
		must(e.UpdateIssue(ctx, old, finished.ID, IssueInput{StatusID: ptr(e.p.status("Done"))}))(t)
		hook, _ := e.hook(nowhere, "", agent, wakeKinds...)

		m := must(e.MergeName(ctx, e.owner, e.ws.ID, old.UserID, MergeInput{Into: now.UserID}))(t)
		if m.User.ID != now.UserID || !slices.Equal(m.User.Programs, []string{"Cline", "Cursor"}) {
			t.Errorf("merged it is %+v", m.User)
		}
		if a := e.as(token, "cline"); a.UserID != now.UserID || a.Name != "Cursor" {
			t.Errorf("the old program works as %s", a.Name)
		}
		if got := deref(e.load(open.ID).AssigneeID); got != now.UserID || e.runs(open.ID) != "open" || len(e.queued(hook)) != 0 {
			t.Errorf("the open issue has %s, with the runs %s", got, e.runs(open.ID))
		}
		if got := deref(e.load(finished.ID).AssigneeID); got != old.UserID {
			t.Errorf("the finished issue has %s", got)
		}
		// Old entries keep the name, and the agent can still change its words.
		if c := must(e.Comments(ctx, e.owner, open.ID, ""))(t); deref(c[0].AuthorID) != old.UserID {
			t.Errorf("the comment is by %s", deref(c[0].AuthorID))
		}
		must(e.UpdateComment(ctx, now, words.ID, CommentInput{Body: ptr("Changed")}))(t)
		if n := e.count(`SELECT COUNT(*) FROM audit_log WHERE action = 'agent.merged' AND target_id = ?`, old.UserID); n != 1 {
			t.Errorf("%d entries in the log", n)
		}
		e.refused(skip(e.MergeName(ctx, e.owner, e.ws.ID, old.UserID, MergeInput{Into: agent})), "not_found")

		// Into the agent itself, and the account of a program deleted by an admin.
		must(e.MergeName(ctx, e.owner, e.ws.ID, now.UserID, MergeInput{Into: agent}))(t)
		if got := e.programsOf(agent); got != "Agent: Cline, Codex, Cursor" && got != "Agent: Codex, Cline, Cursor" {
			t.Errorf("the names are %s", got)
		}
		third := e.as(token, "zed")
		must(e.ClaimIssue(ctx, third, e.issue("Third", IssueInput{}).ID, ClaimInput{}))(t)
		e.ok(e.AdminDeleteUser(ctx, e.admin(), third.UserID))
		if a := e.as(token, "zed"); a.UserID != agent {
			t.Errorf("a program whose account was deleted works as %s", a.Name)
		}
		// All names go with the agent.
		e.as(token, "claude-code")
		e.ok(e.AdminDeleteUser(ctx, e.admin(), agent))
		if n := e.count(`SELECT COUNT(*) FROM users WHERE program_of IS NOT NULL`) + e.count(`SELECT COUNT(*) FROM agent_programs`); n != 0 {
			t.Errorf("%d rows stayed", n)
		}
	})
}

func TestSuggestedName(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		suggested := func(id string) string {
			t.Helper()
			for _, m := range must(e.Members(ctx, e.owner, e.ws.ID))(t) {
				if m.User.ID == id {
					return deref(m.User.SuggestedName)
				}
			}
			t.Fatal("no such member")
			return ""
		}
		for i, change := range []AgentInput{{Name: ptr("Codex")}, {Name: ptr("Agent")}, {KeepName: true}} {
			agent := e.agent(e.owner, "Agent")
			token, _ := e.newKey(agent.UserID)
			if got := suggested(agent.UserID); got != "" {
				t.Errorf("before a program came %q is offered", got)
			}
			e.as(token, "codex-mcp-client")
			name := e.as(token, "opencode").UserID
			if got := suggested(agent.UserID); got != "Codex" || suggested(name) != "" {
				t.Errorf("%q is offered, and %q for the other", got, suggested(name))
			}
			u := must(e.UpdateAgent(ctx, e.owner, agent.UserID, change))(t)
			if got := suggested(agent.UserID); got != "" || change.Name != nil && u.Name != *change.Name || change.Name == nil && u.Name != "Agent" {
				t.Errorf("after change %d the agent is %q, and %q is offered", i, u.Name, got)
			}
		}
		named := e.agent(e.owner, "Ada")
		token, _ := e.newKey(named.UserID)
		e.as(token, "codex-mcp-client")
		if got := suggested(named.UserID); got != "" {
			t.Errorf("an agent with a name is offered %q", got)
		}
		e.refused(skip(e.UpdateAgent(ctx, e.owner, named.UserID, AgentInput{})), "invalid")
		e.refused(skip(e.UpdateAgent(ctx, e.owner, named.UserID, AgentInput{Name: ptr(" ")})), "invalid")
	})
}

// All names of an agent have one limit, for being woken by others and by each other.
func TestNamesShareTheLimitsOfWaking(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		agent, other := e.agent(e.owner, "Agent"), e.agent(e.owner, "Other")
		token, _ := e.newKey(agent.UserID)
		main, name := e.as(token, "codex-mcp-client"), e.as(token, "opencode")
		hook, _ := e.hook(nowhere, "", agent.UserID, wakeKinds...)
		at := func(a Actor) string { return "[@x](/u/" + a.UserID + ")" }
		talk := func(is IssueDetail, turns ...[2]Actor) (woken int) {
			for range wakesInARow {
				for _, turn := range turns {
					must(e.AddComment(ctx, turn[0], is.ID, "", at(turn[1]), ""))(t)
				}
			}
			return len(e.queued(hook))
		}
		if n := talk(e.issue("By others", IssueInput{}), [2]Actor{other, main}, [2]Actor{other, name}); n != wakesInARow {
			t.Errorf("another agent woke it %d times under two names, want %d", n, wakesInARow)
		}
		if n := talk(e.issue("By each other", IssueInput{}), [2]Actor{main, name}, [2]Actor{name, main}); n != wakesInARow {
			t.Errorf("two names woke each other %d times, want %d", n, wakesInARow)
		}
		woken := 0
		for i := range wakesPerHour {
			to := []Actor{main, name}[i%2]
			must(e.CreateIssue(ctx, other, e.p.ID, IssueInput{Title: ptr(fmt.Sprint("Task ", i)), AssigneeID: &to.UserID}))(t)
			woken += len(e.queued(hook))
		}
		if woken >= wakesPerHour {
			t.Errorf("woken %d times by new issues", woken)
		}
	})
}

// The hook of an agent starts it for each of its names, once. A name can have its own.
func TestHooksOfNames(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		agent := e.agent(e.owner, "Agent").UserID
		token, _ := e.newKey(agent)
		e.as(token, "codex-mcp-client")
		name, third := e.as(token, "opencode").UserID, e.as(token, "cursor").UserID
		all, _ := e.hook(nowhere, "", agent, wakeKinds...)
		own, _ := e.hook(nowhere, "", name, wakeKinds...)
		for _, test := range []struct {
			who      string
			id       string
			all, own string
		}{{"the agent", agent, "agent.assigned", ""}, {"a name with a hook", name, "agent.assigned", "agent.assigned"}, {"a name without one", third, "agent.assigned", ""}} {
			is := e.issue("Work", IssueInput{AssigneeID: &test.id})
			if a, o := kinds(e.queued(all)), kinds(e.queued(own)); a != test.all || o != test.own {
				t.Errorf("given to %s, the hooks hear %q and %q", test.who, a, o)
			}
			if got := e.state(is.ID); got != agentQueued {
				t.Errorf("given to %s, it is %s", test.who, got)
			}
			must(e.PauseAgent(ctx, e.owner, agent))(t)
			if got := e.state(is.ID); got != agentStopped {
				t.Errorf("after a stop of everything, %s is %s", test.who, got)
			}
			during := e.issue("Meanwhile", IssueInput{AssigneeID: &test.id})
			if got := e.state(during.ID); got != agentStopped {
				t.Errorf("given to %s meanwhile, it is %s", test.who, got)
			}
			if r := must(e.ResumeAgent(ctx, e.owner, agent, true))(t); r.Issues != 2 {
				t.Errorf("%d issues of %s go on", r.Issues, test.who)
			}
			e.queued(all)
			e.queued(own)
			for _, id := range []string{is.ID, during.ID} {
				must(e.UpdateIssue(ctx, e.owner, id, IssueInput{StatusID: ptr(e.p.status("Done"))}))(t)
			}
			e.queued(all)
			e.queued(own)
		}
	})
}

// What one name began another one can go on with: words, files, clocks, questions, runs.
func TestNamesShareWhatIsTheirs(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		agent := e.agent(e.owner, "Agent").UserID
		token, _ := e.newKey(agent, "read", "write", "delete")
		main, name := e.as(token, "codex-mcp-client"), e.as(token, "opencode")
		stranger := e.key(e.owner, e.agent(e.owner, "Other").UserID, []string{"read", "write", "delete"})
		for _, pair := range [][2]Actor{{main, name}, {name, main}} {
			from, to := pair[0], pair[1]
			is := e.issue("Work", IssueInput{})
			must(e.ClaimIssue(ctx, from, is.ID, ClaimInput{}))(t)
			words, file := must(e.AddComment(ctx, from, is.ID, "", "Words", ""))(t), e.upload(from, from.Name)
			if e.read(to, file.ID) != from.Name || e.read(stranger, file.ID) != "not_found" {
				t.Errorf("a new file of %s is %q for the other and %q for a stranger", from.Name, e.read(to, file.ID), e.read(stranger, file.ID))
			}
			e.refused(skip(e.UpdateComment(ctx, stranger, words.ID, CommentInput{Body: ptr("Mine")})), "forbidden")
			must(e.UpdateComment(ctx, to, words.ID, CommentInput{Body: ptr("Changed")}))(t)
			e.ok(e.DeleteComment(ctx, to, words.ID))
			x := e.ask(from, is.ID)
			e.refused(skip(e.WithdrawQuestion(ctx, stranger, x.ID)), "forbidden")
			must(e.WithdrawQuestion(ctx, to, x.ID))(t)

			// A hook of a program knows the key and not the name.
			hook := must(e.KeyActor(ctx, token, "api", ""))(t)
			if run := must(e.UpdateRun(ctx, hook, is.ID, RunInput{Line: ptr("At it")}))(t); deref(run.AgentID) != from.UserID || run.Line != "At it" {
				t.Errorf("the run is %+v", run)
			}
			if _, err := e.UpdateRun(ctx, stranger, is.ID, RunInput{Line: ptr("Me")}); err == nil {
				t.Error("a stranger speaks for it")
			}
			filter := must(e.CreateFilter(ctx, from, e.ws.ID, FilterInput{Name: ptr("Of " + from.Name), Query: &map[string]string{}}))(t)
			e.ok(e.DeleteFilter(ctx, to, filter.ID))
		}
	})
}

func TestSessionsOfPrograms(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		one, two := e.agent(e.owner, "One"), e.agent(e.owner, "Two")
		said := Client{Name: "codex-mcp-client", Version: "1.0"}
		id := e.SealClient(one, said)
		if strings.ContainsFunc(id, func(r rune) bool { return r < 0x21 || r > 0x7e }) {
			t.Errorf("%q is no ID of a session", id)
		}
		if c, ok := e.OpenClient(one, id); !ok || c != said {
			t.Errorf("it is read as %+v", c)
		}
		for name, try := range map[string]struct {
			a  Actor
			id string
		}{"another key": {two, id}, "nothing": {one, ""}, "half": {one, id[:len(id)/2]}, "something else": {one, "0f8fad5b"}, "a book": {one, strings.Repeat(id, 200)}} {
			if c, ok := e.OpenClient(try.a, try.id); ok || c != (Client{}) {
				t.Errorf("%s is read as %+v", name, c)
			}
		}
		long := strings.Repeat("ş", 100_000)
		if id := e.SealClient(one, Client{long, long}); len(id) > maxSession {
			t.Errorf("an ID has %d characters", len(id))
		} else if _, ok := e.OpenClient(one, id); !ok {
			t.Error("a long one cannot be read")
		}
	})
}

func TestProgramOfAnAgent(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		made := must(e.CreateAgentWith(ctx, e.owner, e.ws.ID, CreateAgentInput{Program: ptr(" Claude Code ")}))(t).User
		if made.Name != "Claude Code" || deref(made.Program) != "claude code" {
			t.Errorf("the agent is %q with the program %q", made.Name, deref(made.Program))
		}
		e.refused(skip(e.CreateAgentWith(ctx, e.owner, e.ws.ID, CreateAgentInput{Name: "X", Program: ptr("rocket")})), "invalid")
		e.refused(skip(e.CreateAgentWith(ctx, e.owner, e.ws.ID, CreateAgentInput{})), "invalid")
		e.refused(skip(e.UpdateAgent(ctx, e.owner, made.ID, AgentInput{Program: ptr("rocket")})), "invalid")
		if u := must(e.UpdateAgent(ctx, e.owner, made.ID, AgentInput{Program: ptr("codex")}))(t); u.Name != "Claude Code" || deref(u.Program) != "codex" {
			t.Errorf("after the change it is %q with %q", u.Name, deref(u.Program))
		}
		if u := must(e.UpdateAgent(ctx, e.owner, made.ID, AgentInput{Program: ptr("")}))(t); u.Program != nil {
			t.Errorf("it still has the program %q", *u.Program)
		}

		// One without a program takes that of the first known one that calls, and keeps it.
		plain := e.agent(e.owner, "Ada")
		token, _ := e.newKey(plain.UserID)
		for _, step := range []struct{ calls, want string }{{"my-script", ""}, {"opencode", "opencode"}, {"cursor", "opencode"}} {
			e.as(token, step.calls)
			for _, m := range must(e.Members(ctx, e.owner, e.ws.ID))(t) {
				if m.User.ID == plain.UserID && deref(m.User.Program) != step.want {
					t.Errorf("after %s its program is %q, not %q", step.calls, deref(m.User.Program), step.want)
				}
			}
		}
	})
}

func TestSignExistingAndReadOnlyKey(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		agent := e.agent(e.owner, "Probe").UserID
		writeTok, _ := e.newKey(agent, ScopeRead, ScopeWrite)
		readTok, _ := e.newKey(agent, ScopeRead)
		checkEmpty := func(label string) {
			t.Helper()
			if n := e.count(`SELECT COUNT(*) FROM users WHERE program_of = ?`, agent); n != 0 {
				t.Errorf("%s: created %d child accounts", label, n)
			}
			if n := e.count(`SELECT COUNT(*) FROM agent_programs WHERE agent_id = ?`, agent); n != 0 {
				t.Errorf("%s: created %d agent_programs rows", label, n)
			}
			if n := e.count(`SELECT COUNT(*) FROM users WHERE id = ? AND program IS NOT NULL`, agent); n != 0 {
				t.Errorf("%s: set program on agent", label)
			}
		}

		writeActor := must(e.KeyActor(ctx, writeTok, "mcp", ""))(t)
		if got := must(e.SignExisting(ctx, writeActor, Client{Name: "codex-mcp-client", Version: "1.0"}))(t); got.UserID != agent || got.Name != "Probe" {
			t.Errorf("SignExisting without row returned %+v", got)
		}
		checkEmpty("SignExisting")

		readActor := must(e.KeyActor(ctx, readTok, "mcp", ""))(t)
		if got := must(e.Sign(ctx, readActor, Client{Name: "opencode", Version: "1.0"}))(t); got.UserID != agent || got.Name != "Probe" {
			t.Errorf("Sign with read-only key returned %+v", got)
		}
		checkEmpty("read-only Sign")

		// A writable call registers codex as the agent and creates a child account for opencode.
		first := must(e.Sign(ctx, writeActor, Client{Name: "codex-mcp-client", Version: "1.0"}))(t)
		if first.UserID != agent {
			t.Fatalf("first program returned %+v", first)
		}
		writeActor = must(e.KeyActor(ctx, writeTok, "mcp", ""))(t)
		second := must(e.Sign(ctx, writeActor, Client{Name: "opencode", Version: "1.0"}))(t)
		if second.UserID == agent || second.Name != "OpenCode" {
			t.Fatalf("second program returned %+v", second)
		}

		// SignExisting uses existing names on reads, including legacy unknown ones.
		writeActor = must(e.KeyActor(ctx, writeTok, "mcp", ""))(t)
		if got := must(e.SignExisting(ctx, writeActor, Client{Name: "opencode", Version: "2.0"}))(t); got.UserID != second.UserID || got.Name != "OpenCode" {
			t.Errorf("SignExisting for known existing name returned %+v", got)
		}
		legacyID := store.NewID()
		now := store.Now()
		e.sql(`INSERT INTO users (id, name, kind, owner_id, program_of, created_at, updated_at) VALUES (?, 'legacy', 'agent', ?, ?, ?, ?)`, legacyID, e.owner.UserID, agent, now, now)
		e.sql(`INSERT INTO workspace_members (workspace_id, user_id, role, joined_at) VALUES (?, ?, 'member', ?)`, e.ws.ID, legacyID, now)
		e.sql(`INSERT INTO agent_programs (agent_id, program, user_id, created_at) VALUES (?, 'legacy', ?, ?)`, agent, legacyID, now)
		writeActor = must(e.KeyActor(ctx, writeTok, "mcp", ""))(t)
		if got := must(e.SignExisting(ctx, writeActor, Client{Name: "legacy", Version: "1.0"}))(t); got.UserID != legacyID || got.Name != "legacy" {
			t.Errorf("SignExisting for legacy name returned %+v", got)
		}
	})
}
