package service

import (
	"slices"
	"testing"

	"github.com/emresimseeek/kura/internal/store"
)

func TestAgentKindRules(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		nora := e.person("Nora")
		ada := e.person("Ada")
		e.sql(`INSERT INTO workspace_members (workspace_id, user_id, role, joined_at) VALUES (?, ?, 'admin', 1)`, e.ws.ID, nora.UserID)
		e.sql(`INSERT INTO workspace_members (workspace_id, user_id, role, joined_at) VALUES (?, ?, 'member', 1)`, e.ws.ID, ada.UserID)

		runner := must(e.pairTestRunner(nora, "VPS"))(t)
		progMember := must(e.CreateAgentWith(ctx, nora, e.ws.ID, CreateAgentInput{Name: "Claude Code", Program: ptr("claude code")}))(t)
		progID := progMember.User.ID
		if deref(progMember.User.AgentType) != agentProgram {
			t.Fatalf("default agent_type = %q, want program", deref(progMember.User.AgentType))
		}
		// Give the program a child name row before testing conversion.
		childID := "child_" + progID
		e.sql(`INSERT INTO users (id, kind, agent_type, owner_id, program_of, program, name, created_at, updated_at) VALUES (?, 'agent', 'program', ?, ?, 'codex', 'Codex', 1, 1)`, childID, nora.UserID, progID)
		e.sql(`INSERT INTO workspace_members (workspace_id, user_id, role, joined_at) VALUES (?, ?, 'member', 1)`, e.ws.ID, childID)

		// Rule 1: program with valid key cannot receive a runner setup (409).
		keyRow, keyTok, err := e.CreateAPIKey(ctx, nora, APIKeyInput{UserID: progID, Name: "Mac", Scopes: []string{ScopeRead, ScopeWrite}})
		e.ok(err)
		e.refused(skip(e.SetAgentSetup(ctx, nora, progID, AgentSetupInput{RunnerID: &runner.ID, Program: "claude code", Enabled: true})), "wrong_state")

		// Rule 3: assigning an issue to a connected program stays possible.
		is := e.issue("Program task", IssueInput{AssigneeID: &progID})
		if deref(is.AssigneeID) != progID {
			t.Fatalf("expected issue assigned to program %s, got %q", progID, deref(is.AssigneeID))
		}

		// Rule 2: connected program cannot join a team or be chosen as reviewer or message_agent target.
		e.refused(skip(e.CreateTeamNode(ctx, nora, e.p.ID, TeamNodeInput{AgentID: progID, Role: "Dev"})), "invalid")
		e.refused(skip(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsReviewerID: &progID})), "invalid")
		_, err = e.dbResolveAgent(ctx, e.ws.ID, "Claude Code")
		if err == nil {
			t.Fatalf("expected resolveProjectAgentByRef to reject connected program")
		}

		// Rule 2: fresh runner agent with no setup yet can join a team.
		runnerMember := must(e.CreateAgentWith(ctx, nora, e.ws.ID, CreateAgentInput{Name: "Builder", Program: ptr("codex"), Type: agentRunner}))(t)
		runnerAgentID := runnerMember.User.ID
		must(e.CreateTeamNode(ctx, nora, e.p.ID, TeamNodeInput{AgentID: runnerAgentID, Role: "Builder"}))(t)

		// Rule 1: CreateAPIKey for a runner agent is refused.
		_, _, err = e.CreateAPIKey(ctx, nora, APIKeyInput{UserID: runnerAgentID, Name: "Laptop"})
		e.refused(err, "wrong_state")

		// Rule 1: revoking the last valid key lets a program convert to runner with its names.
		e.ok(e.RevokeAPIKey(ctx, nora, keyRow.ID))
		_ = keyTok
		must(e.SetAgentSetup(ctx, nora, progID, AgentSetupInput{
			RunnerID:       &runner.ID,
			Program:        "claude code",
			WorksForAgents: &[]string{runnerAgentID},
			Enabled:        true,
		}))(t)
		for _, id := range []string{progID, childID} {
			var got string
			if err := e.DB.Q().Get(ctx, &got, `SELECT agent_type FROM users WHERE id = ?`, id); err != nil || got != agentRunner {
				t.Fatalf("%s agent_type = %q (%v), want runner", id, got, err)
			}
		}

		// Rule 2: works_for_agents keeps accepting both runner and program agents.
		adaProg := must(e.CreateAgentWith(ctx, nora, e.ws.ID, CreateAgentInput{Name: "OpenCode", Program: ptr("opencode")}))(t)
		must(e.SetAgentSetup(ctx, nora, progID, AgentSetupInput{
			RunnerID:       &runner.ID,
			Program:        "claude code",
			WorksForAgents: &[]string{runnerAgentID, adaProg.User.ID},
			Enabled:        true,
		}))(t)

		// Rule 1: legacy key inserted directly on a runner agent keeps working and can be revoked.
		legacyTok := randomToken("kura_")
		legacyID := "legacy_key_" + runnerAgentID
		e.sql(`INSERT INTO api_keys (id, user_id, name, prefix, key_hash, scopes, limited, own_names, hidden, created_at)
			VALUES (?, ?, 'Old Mac', ?, ?, 'read,write', FALSE, TRUE, FALSE, 1)`, legacyID, runnerAgentID, legacyTok[:10], hashToken(legacyTok))
		legacyActor, err := e.KeyActor(ctx, legacyTok, "mcp", "127.0.0.1")
		e.ok(err)
		if legacyActor.UserID != runnerAgentID {
			t.Fatalf("legacy key actor = %s, want %s", legacyActor.UserID, runnerAgentID)
		}
		// Rule 4: Sign with unknown program or on a runner agent creates no child row.
		beforeUsers := e.count(`SELECT COUNT(*) FROM users WHERE program_of = ?`, runnerAgentID)
		signedUnknown := must(e.Sign(ctx, legacyActor, Client{Name: "kura-probe", Version: "1.0"}))(t)
		signedKnown := must(e.Sign(ctx, legacyActor, Client{Name: "claude-code", Version: "1.0"}))(t)
		if signedUnknown.UserID != runnerAgentID || signedKnown.UserID != runnerAgentID {
			t.Fatalf("Sign on runner agent switched user: %s / %s", signedUnknown.UserID, signedKnown.UserID)
		}
		if after := e.count(`SELECT COUNT(*) FROM users WHERE program_of = ?`, runnerAgentID); after != beforeUsers {
			t.Fatalf("newProgram created rows for runner agent: %d -> %d", beforeUsers, after)
		}

		// Rule 5: WorkspaceConnections privacy and runner-agent legacy key flag.
		adaKey, _, err := e.CreateAPIKey(ctx, ada, APIKeyInput{
			UserID: must(e.CreateAgentWith(ctx, ada, e.ws.ID, CreateAgentInput{Name: "Codex", Program: ptr("codex")}))(t).User.ID,
			Name:   "Ada Laptop",
			Scopes: []string{ScopeRead, ScopeWrite},
		})
		e.ok(err)
		// Nora is workspace admin: sees her own program keys, her runner agent's legacy key marked of_runner_agent, and Ada's program WITHOUT key.
		noraConns := must(e.WorkspaceConnections(ctx, nora, e.ws.ID))(t)
		var sawLegacy, sawAdaNoKey bool
		for _, c := range noraConns {
			if c.OfRunnerAgent && c.Key != nil && c.Key.ID == legacyID {
				sawLegacy = true
			}
			if c.OwnerID == ada.UserID {
				if c.Own || c.Key != nil {
					t.Fatalf("manager saw key of Ada's program: %+v", c)
				}
				sawAdaNoKey = true
			}
		}
		if !sawLegacy || !sawAdaNoKey {
			t.Fatalf("expected legacy=%v and adaNoKey=%v in %+v", sawLegacy, sawAdaNoKey, noraConns)
		}
		// Ada is a member: only sees her own program and key, never Nora's.
		adaConns := must(e.WorkspaceConnections(ctx, ada, e.ws.ID))(t)
		for _, c := range adaConns {
			if c.OwnerID != ada.UserID {
				t.Fatalf("member saw connection of someone else: %+v", c)
			}
		}
		if !slices.ContainsFunc(adaConns, func(c Connection) bool { return c.Key != nil && c.Key.ID == adaKey.ID }) {
			t.Fatalf("Ada missing own key %s", adaKey.ID)
		}
		// Legacy key can still be revoked.
		e.ok(e.RevokeAPIKey(ctx, nora, legacyID))

		// Rule 6: WorkspaceAgents returns runner agents only and hides runner names/online/fallback from others.
		noraAgents := must(e.WorkspaceAgents(ctx, nora, e.ws.ID))(t)
		if !slices.ContainsFunc(noraAgents, func(a WorkspaceAgent) bool { return a.ID == progID && a.Own && a.RunnerName == "VPS" }) {
			t.Fatalf("Nora missing runner name for own agent: %+v", noraAgents)
		}
		if slices.ContainsFunc(noraAgents, func(a WorkspaceAgent) bool { return a.ID == adaProg.User.ID }) {
			t.Fatalf("WorkspaceAgents included connected program: %+v", noraAgents)
		}
		adaAgents := must(e.WorkspaceAgents(ctx, ada, e.ws.ID))(t)
		for _, a := range adaAgents {
			if a.Own {
				continue
			}
			if a.RunnerID != nil || a.RunnerName != "" || a.RunnerOnline || a.FallbackProgram != "" {
				t.Fatalf("foreign agent leaked runner/fallback info: %+v", a)
			}
		}

		// Runs: hidden runner job key sets from_job=true; regular key sets from_job=false.
		jobIssue := e.issue("Run dedupe", IssueInput{AssigneeID: &progID})
		hiddenID, hiddenTok, err := e.DBTxMintJobKey(ctx, progID, e.p.ID, "job")
		e.ok(err)
		jobActor, err := e.KeyActor(ctx, hiddenTok, "mcp", "127.0.0.1")
		e.ok(err)
		must(e.ClaimIssue(ctx, jobActor, jobIssue.ID, ClaimInput{}))(t)
		runs := must(e.Runs(ctx, nora, jobIssue.ID))(t)
		if len(runs) != 1 || !runs[0].FromJob {
			t.Fatalf("expected 1 from_job run for hidden key %s, got %+v", hiddenID, runs)
		}

		progIssue := e.issue("Program run", IssueInput{AssigneeID: &adaProg.User.ID})
		_, pTok, err := e.CreateAPIKey(ctx, nora, APIKeyInput{UserID: adaProg.User.ID, Name: "Mac"})
		e.ok(err)
		pActor, err := e.KeyActor(ctx, pTok, "mcp", "127.0.0.1")
		e.ok(err)
		must(e.ClaimIssue(ctx, pActor, progIssue.ID, ClaimInput{}))(t)
		pRuns := must(e.Runs(ctx, nora, progIssue.ID))(t)
		if len(pRuns) != 1 || pRuns[0].FromJob {
			t.Fatalf("expected 1 non-job run for connected program, got %+v", pRuns)
		}
	})
}

func (e *env) pairTestRunner(owner Actor, name string) (Runner, error) {
	code, err := e.CreateRunnerCode(e.t.Context(), owner)
	if err != nil {
		return Runner{}, err
	}
	paired, err := e.PairRunner(e.t.Context(), PairRunnerInput{Code: code.Code, Name: name}, "192.0.2.1")
	return paired.Runner, err
}

func (e *env) dbResolveAgent(ctx interface{ Done() <-chan struct{} }, wsID, ref string) (string, error) {
	return resolveProjectAgentByRef(e.t.Context(), e.DB.Q(), wsID, ref)
}

func (e *env) DBTxMintJobKey(ctx interface{ Done() <-chan struct{} }, agentID, projectID, name string) (string, string, error) {
	var id, tok string
	err := e.DB.Tx(e.t.Context(), func(q *store.Q) error {
		var err error
		id, tok, err = e.mintJobKey(e.t.Context(), q, agentID, projectID, name, e.clock().UnixMilli(), 30)
		return err
	})
	return id, tok, err
}
