package service

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestConnectionReachAndMemberFields(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
		e.clock = func() time.Time { return now }
		nowMs := now.UnixMilli()

		alice := e.person("Alice")
		limitedMember := e.person("Lin")
		stranger := e.person("Sam")
		e.sql(`INSERT INTO workspace_members (workspace_id, user_id, role, joined_at) VALUES (?, ?, 'member', 1)`, e.ws.ID, alice.UserID)
		e.sql(`INSERT INTO workspace_members (workspace_id, user_id, role, limited, joined_at) VALUES (?, ?, 'member', TRUE, 1)`, e.ws.ID, limitedMember.UserID)

		// Visible project for Lin, hidden project in this workspace, and a second workspace with a project.
		visProj := must(e.CreateProject(ctx, e.owner, e.ws.ID, ProjectInput{Name: ptr("Visible"), Key: ptr("VIS")}))(t)
		e.sql(`INSERT INTO project_members (project_id, user_id, role) VALUES (?, ?, 'member')`, visProj.ID, limitedMember.UserID)
		otherWS := must(e.CreateWorkspace(ctx, e.owner, WorkspaceInput{Name: ptr("OtherWS")}))(t)
		otherWSProj := must(e.CreateProject(ctx, e.owner, otherWS.ID, ProjectInput{Name: ptr("SecretProj"), Key: ptr("SEC")}))(t)
		e.sql(`INSERT INTO workspace_members (workspace_id, user_id, role, joined_at) VALUES (?, ?, 'member', 1)`, otherWS.ID, alice.UserID)
		e.sql(`INSERT INTO workspace_members (workspace_id, user_id, role, joined_at) VALUES (?, ?, 'owner', 1)`, otherWS.ID, stranger.UserID)

		// 1. Connected program agent with stale asleep key, newer no_hook key (same program, newer version),
		// separate listening Codex key, revoked key, expired key, hidden key, and key limited to another workspace.
		prog := must(e.CreateAgentWith(ctx, alice, e.ws.ID, CreateAgentInput{Name: "AliceBot", Program: ptr("claude code")}))(t)
		progID := prog.User.ID
		// Also make sure AliceBot is in visProj so limitedMember sees it as a colleague.
		e.sql(`INSERT INTO project_members (project_id, user_id, role) VALUES (?, ?, 'member')`, visProj.ID, progID)
		e.sql(`INSERT INTO workspace_members (workspace_id, user_id, role, joined_at) VALUES (?, ?, 'member', 1)`, otherWS.ID, progID)

		kStale, _, err := e.CreateAPIKey(ctx, alice, APIKeyInput{UserID: progID, Name: "Old Mac", Scopes: []string{ScopeRead, ScopeWrite}})
		e.ok(err)
		must(e.CreateWakeKey(ctx, alice, kStale.ID))(t)
		e.sql(`UPDATE api_keys SET last_used_at = ?, last_used_client = 'claude-code 2.1.0', last_used_ip = '203.0.113.10', created_at = ? WHERE id = ?`,
			nowMs-2*time.Hour.Milliseconds(), nowMs-4*time.Hour.Milliseconds(), kStale.ID)
		e.sql(`INSERT INTO wake_sessions (connection_id, session_id, repo, last_active_at, last_polled_at) VALUES (?, 'sess-stale-secret', 'org/private-repo', ?, ?)`,
			kStale.ID, nowMs-2*time.Hour.Milliseconds(), nowMs-2*time.Minute.Milliseconds())

		kActive, _, err := e.CreateAPIKey(ctx, alice, APIKeyInput{UserID: progID, Name: "New Laptop", Scopes: []string{ScopeRead, ScopeWrite}})
		e.ok(err)
		e.sql(`UPDATE api_keys SET last_used_at = ?, last_used_client = 'claude-code 2.1.5', last_used_ip = '203.0.113.11', created_at = ? WHERE id = ?`,
			nowMs-3*time.Minute.Milliseconds(), nowMs-time.Hour.Milliseconds(), kActive.ID)

		kCodex, _, err := e.CreateAPIKey(ctx, alice, APIKeyInput{UserID: progID, Name: "Codex Box", Scopes: []string{ScopeRead, ScopeWrite}, ProjectIDs: []string{visProj.ID}})
		e.ok(err)
		must(e.CreateWakeKey(ctx, alice, kCodex.ID))(t)
		e.sql(`UPDATE api_keys SET last_used_at = ?, last_used_client = 'codex-mcp-client 1.0', created_at = ? WHERE id = ?`,
			nowMs-10*time.Minute.Milliseconds(), nowMs-2*time.Hour.Milliseconds(), kCodex.ID)
		e.sql(`INSERT INTO wake_sessions (connection_id, session_id, repo, last_active_at, last_polled_at) VALUES (?, 'sess-live-secret', 'org/private-repo', ?, ?)`,
			kCodex.ID, nowMs-time.Minute.Milliseconds(), nowMs-30*time.Second.Milliseconds())

		// Revoked, expired, hidden, and out-of-workspace limited keys must be ignored.
		kRevoked, _, err := e.CreateAPIKey(ctx, alice, APIKeyInput{UserID: progID, Name: "Revoked", Scopes: []string{ScopeRead}})
		e.ok(err)
		e.sql(`UPDATE api_keys SET revoked_at = ?, last_used_at = ?, last_used_client = 'cursor 1.0' WHERE id = ?`, nowMs-time.Second.Milliseconds(), nowMs, kRevoked.ID)

		kExpired, _, err := e.CreateAPIKey(ctx, alice, APIKeyInput{UserID: progID, Name: "Expired", Scopes: []string{ScopeRead}})
		e.ok(err)
		e.sql(`UPDATE api_keys SET expires_at = ?, last_used_at = ?, last_used_client = 'cline 1.0' WHERE id = ?`, nowMs, nowMs, kExpired.ID)

		kHidden, _, err := e.CreateAPIKey(ctx, alice, APIKeyInput{UserID: progID, Name: "Hidden", Scopes: []string{ScopeRead}})
		e.ok(err)
		e.sql(`UPDATE api_keys SET hidden = TRUE, last_used_at = ?, last_used_client = 'zed 1.0' WHERE id = ?`, nowMs, kHidden.ID)

		kOtherWS, _, err := e.CreateAPIKey(ctx, alice, APIKeyInput{UserID: progID, Name: "OtherWSOnly", Scopes: []string{ScopeRead}, ProjectIDs: []string{otherWSProj.ID}})
		e.ok(err)
		must(e.CreateWakeKey(ctx, alice, kOtherWS.ID))(t)
		e.sql(`UPDATE api_keys SET last_used_at = ?, last_used_client = 'opencode 2.0' WHERE id = ?`, nowMs, kOtherWS.ID)

		// Limited key whose projects are all gone must stay excluded.
		kEmptyLim, _, err := e.CreateAPIKey(ctx, alice, APIKeyInput{UserID: progID, Name: "EmptyLim", Scopes: []string{ScopeRead}})
		e.ok(err)
		e.sql(`UPDATE api_keys SET limited = TRUE, last_used_at = ?, last_used_client = 'roo code 1.0' WHERE id = ?`, nowMs, kEmptyLim.ID)

		// 2. Agent in another project only (busy via working_since) — hidden from limitedMember.
		busyAgent := must(e.CreateAgentWith(ctx, e.owner, e.ws.ID, CreateAgentInput{Name: "OwnerBot", Program: ptr("opencode")}))(t)
		e.sql(`UPDATE workspace_members SET limited = TRUE WHERE workspace_id = ? AND user_id = ?`, e.ws.ID, busyAgent.User.ID)
		e.sql(`INSERT INTO project_members (project_id, user_id, role) VALUES (?, ?, 'member')`, e.p.ID, busyAgent.User.ID)
		kBusy, _, err := e.CreateAPIKey(ctx, e.owner, APIKeyInput{UserID: busyAgent.User.ID, Name: "BusyKey", Scopes: []string{ScopeRead, ScopeWrite}})
		e.ok(err)
		must(e.CreateWakeKey(ctx, e.owner, kBusy.ID))(t)
		e.sql(`UPDATE api_keys SET last_used_at = ?, last_used_client = 'opencode 2.6' WHERE id = ?`, nowMs-time.Hour.Milliseconds(), kBusy.ID)
		// Poll is older than 60s, but working_since is inside the 2h busy window -> still listening.
		e.sql(`INSERT INTO wake_sessions (connection_id, session_id, repo, last_active_at, last_polled_at, working_since) VALUES (?, 'sess-busy', 'org/repo', ?, ?, ?)`,
			kBusy.ID, nowMs-time.Hour.Milliseconds(), nowMs-10*time.Minute.Milliseconds(), nowMs-30*time.Minute.Milliseconds())

		// 3. Agent with asleep wake key only and a fallback agent with unused key + curl key.
		asleepAgent := must(e.CreateAgentWith(ctx, alice, e.ws.ID, CreateAgentInput{Name: "SleepBot", Program: ptr("claude code")}))(t)
		kAsleep, _, err := e.CreateAPIKey(ctx, alice, APIKeyInput{UserID: asleepAgent.User.ID, Name: "SleepKey", Scopes: []string{ScopeRead, ScopeWrite}})
		e.ok(err)
		must(e.CreateWakeKey(ctx, alice, kAsleep.ID))(t)
		e.sql(`UPDATE api_keys SET last_used_at = ?, last_used_client = 'curl 8.7.1' WHERE id = ?`, nowMs-20*time.Minute.Milliseconds(), kAsleep.ID)

		// 4. Listening connection with older last_used_at still wins over a newer no_hook connection of the same program.
		winAgent := must(e.CreateAgentWith(ctx, alice, e.ws.ID, CreateAgentInput{Name: "DualBot", Program: ptr("claude code")}))(t)
		kListen, _, err := e.CreateAPIKey(ctx, alice, APIKeyInput{UserID: winAgent.User.ID, Name: "Desk", Scopes: []string{ScopeRead, ScopeWrite}})
		e.ok(err)
		must(e.CreateWakeKey(ctx, alice, kListen.ID))(t)
		e.sql(`UPDATE api_keys SET last_used_at = ?, last_used_client = 'claude-code 2.1.1' WHERE id = ?`, nowMs-2*time.Hour.Milliseconds(), kListen.ID)
		e.sql(`INSERT INTO wake_sessions (connection_id, session_id, repo, last_active_at, last_polled_at) VALUES (?, 'sess-dual', '', ?, ?)`,
			kListen.ID, nowMs-2*time.Hour.Milliseconds(), nowMs-10*time.Second.Milliseconds())
		kNoHookNew, _, err := e.CreateAPIKey(ctx, alice, APIKeyInput{UserID: winAgent.User.ID, Name: "Lap", Scopes: []string{ScopeRead, ScopeWrite}})
		e.ok(err)
		e.sql(`UPDATE api_keys SET last_used_at = ?, last_used_client = 'claude-code 2.1.9' WHERE id = ?`, nowMs-2*time.Minute.Milliseconds(), kNoHookNew.ID)

		// 4b. Connections known only by an HTTP library must not override a named program
		// or be assigned the account's program when the account has multiple programs.
		scriptAgent := must(e.CreateAgentWith(ctx, alice, e.ws.ID, CreateAgentInput{Name: "ScriptBot", Program: ptr("claude code")}))(t)
		kClaudeAsleep, _, err := e.CreateAPIKey(ctx, alice, APIKeyInput{UserID: scriptAgent.User.ID, Name: "ClaudeHook", Scopes: []string{ScopeRead, ScopeWrite}})
		e.ok(err)
		must(e.CreateWakeKey(ctx, alice, kClaudeAsleep.ID))(t)
		e.sql(`UPDATE api_keys SET last_used_at = ?, last_used_client = 'claude-code 2.1.0' WHERE id = ?`,
			nowMs-10*time.Minute.Milliseconds(), kClaudeAsleep.ID)
		kScriptCurl, _, err := e.CreateAPIKey(ctx, alice, APIKeyInput{UserID: scriptAgent.User.ID, Name: "CurlScript", Scopes: []string{ScopeRead, ScopeWrite}})
		e.ok(err)
		e.sql(`UPDATE api_keys SET last_used_at = ?, last_used_client = 'curl 8.7.1' WHERE id = ?`,
			nowMs-time.Minute.Milliseconds(), kScriptCurl.ID)

		// Upload via curl overwrites last_used_client on a Codex key of an agent whose program is claude code.
		multiAgent := must(e.CreateAgentWith(ctx, alice, e.ws.ID, CreateAgentInput{Name: "MultiBot", Program: ptr("claude code")}))(t)
		kMultiClaude, _, err := e.CreateAPIKey(ctx, alice, APIKeyInput{UserID: multiAgent.User.ID, Name: "MultiClaude", Scopes: []string{ScopeRead, ScopeWrite}})
		e.ok(err)
		must(e.CreateWakeKey(ctx, alice, kMultiClaude.ID))(t)
		e.sql(`UPDATE api_keys SET last_used_at = ?, last_used_client = 'claude-code 2.1.0' WHERE id = ?`,
			nowMs-15*time.Minute.Milliseconds(), kMultiClaude.ID)
		kMultiCodexCurl, _, err := e.CreateAPIKey(ctx, alice, APIKeyInput{UserID: multiAgent.User.ID, Name: "MultiCodex", Scopes: []string{ScopeRead, ScopeWrite}})
		e.ok(err)
		e.sql(`UPDATE api_keys SET last_used_at = ?, last_used_client = 'curl 8.7.1' WHERE id = ?`,
			nowMs-2*time.Minute.Milliseconds(), kMultiCodexCurl.ID)

		// Agent whose only key was overwritten by curl, while agent_programs records codex alongside users.program = claude code.
		apMultiAgent := must(e.CreateAgentWith(ctx, alice, e.ws.ID, CreateAgentInput{Name: "APMultiBot", Program: ptr("claude code")}))(t)
		codexSubID := "codex-sub-1"
		e.sql(`INSERT INTO users (id, kind, owner_id, program_of, name, created_at, updated_at) VALUES (?, 'agent', ?, ?, 'Codex', ?, ?)`,
			codexSubID, alice.UserID, apMultiAgent.User.ID, nowMs, nowMs)
		e.sql(`INSERT INTO agent_programs (agent_id, program, label, user_id, created_at) VALUES (?, 'codex', 'Codex', ?, ?)`,
			apMultiAgent.User.ID, codexSubID, nowMs)
		kAPCurl, _, err := e.CreateAPIKey(ctx, alice, APIKeyInput{UserID: apMultiAgent.User.ID, Name: "APCodexCurl", Scopes: []string{ScopeRead, ScopeWrite}})
		e.ok(err)
		e.sql(`UPDATE api_keys SET last_used_at = ?, last_used_client = 'curl 8.7.1' WHERE id = ?`,
			nowMs-5*time.Minute.Milliseconds(), kAPCurl.ID)

		// Agent with a named Codex key and a separate curl key must not turn the curl key into claude code.
		namedOtherAgent := must(e.CreateAgentWith(ctx, alice, e.ws.ID, CreateAgentInput{Name: "NamedOtherBot", Program: ptr("claude code")}))(t)
		kOtherCodex, _, err := e.CreateAPIKey(ctx, alice, APIKeyInput{UserID: namedOtherAgent.User.ID, Name: "OtherCodex", Scopes: []string{ScopeRead, ScopeWrite}})
		e.ok(err)
		e.sql(`UPDATE api_keys SET last_used_at = ?, last_used_client = 'codex-mcp-client 1.0' WHERE id = ?`,
			nowMs-12*time.Minute.Milliseconds(), kOtherCodex.ID)
		kOtherCurl, _, err := e.CreateAPIKey(ctx, alice, APIKeyInput{UserID: namedOtherAgent.User.ID, Name: "OtherCurl", Scopes: []string{ScopeRead, ScopeWrite}})
		e.ok(err)
		e.sql(`UPDATE api_keys SET last_used_at = ?, last_used_client = 'curl 8.7.1' WHERE id = ?`,
			nowMs-3*time.Minute.Milliseconds(), kOtherCurl.ID)

		// 5. Runner agents: free (even when runner is offline), working, paused, disabled, no setup, no runner, and enabled = FALSE.
		e.sql(`INSERT INTO runners (id, user_id, name, token_hash, created_at, last_seen_at) VALUES ('runner-1', ?, 'AliceBox', 'hash-runner-1', ?, ?)`,
			alice.UserID, nowMs-time.Hour.Milliseconds(), nowMs-time.Hour.Milliseconds())
		rFree := must(e.CreateAgentWith(ctx, alice, e.ws.ID, CreateAgentInput{Name: "FreeRunner", Program: ptr("codex"), Type: agentRunner}))(t)
		rWork := must(e.CreateAgentWith(ctx, alice, e.ws.ID, CreateAgentInput{Name: "WorkRunner", Program: ptr("codex"), Type: agentRunner}))(t)
		rPause := must(e.CreateAgentWith(ctx, alice, e.ws.ID, CreateAgentInput{Name: "PauseRunner", Program: ptr("opencode"), Type: agentRunner}))(t)
		rDisabled := must(e.CreateAgentWith(ctx, alice, e.ws.ID, CreateAgentInput{Name: "DisabledRunner", Program: ptr("codex"), Type: agentRunner}))(t)
		rNoSetup := must(e.CreateAgentWith(ctx, alice, e.ws.ID, CreateAgentInput{Name: "NoSetupRunner", Program: ptr("codex"), Type: agentRunner}))(t)
		rNoSetupNoProg := must(e.CreateAgentWith(ctx, alice, e.ws.ID, CreateAgentInput{Name: "BareRunner", Type: agentRunner}))(t)
		rNoRunner := must(e.CreateAgentWith(ctx, alice, e.ws.ID, CreateAgentInput{Name: "NoRunnerID", Program: ptr("codex"), Type: agentRunner}))(t)
		rDisabledSetup := must(e.CreateAgentWith(ctx, alice, e.ws.ID, CreateAgentInput{Name: "DisabledSetup", Program: ptr("opencode"), Type: agentRunner}))(t)
		e.sql(`INSERT INTO agent_setups (agent_id, runner_id, program, model, enabled) VALUES (?, 'runner-1', 'claude code', 'sonnet-4', TRUE)`, rFree.User.ID)
		e.sql(`INSERT INTO agent_setups (agent_id, runner_id, program, model, enabled) VALUES (?, 'runner-1', 'codex', 'gpt-5', TRUE)`, rWork.User.ID)
		e.sql(`INSERT INTO agent_setups (agent_id, runner_id, program, model, enabled) VALUES (?, 'runner-1', 'opencode', '', TRUE)`, rPause.User.ID)
		e.sql(`INSERT INTO agent_setups (agent_id, runner_id, program, model, enabled) VALUES (?, 'runner-1', 'codex', 'gpt-5', TRUE)`, rDisabled.User.ID)
		e.sql(`INSERT INTO agent_setups (agent_id, runner_id, program, model, enabled) VALUES (?, NULL, 'codex', 'gpt-5', TRUE)`, rNoRunner.User.ID)
		e.sql(`INSERT INTO agent_setups (agent_id, runner_id, program, model, enabled) VALUES (?, 'runner-1', 'opencode', 'o3', FALSE)`, rDisabledSetup.User.ID)
		secretIssue := e.issue("Top secret issue", IssueInput{AssigneeID: &rWork.User.ID})
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, reason, state, created_at) VALUES ('job-work', ?, ?, ?, 'assigned', 'running', ?)`,
			rWork.User.ID, secretIssue.ID, e.p.ID, nowMs)
		disabledIssue := e.issue("Disabled agent issue", IssueInput{AssigneeID: &rDisabled.User.ID})
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, reason, state, created_at) VALUES ('job-dis', ?, ?, ?, 'assigned', 'running', ?)`,
			rDisabled.User.ID, disabledIssue.ID, e.p.ID, nowMs)
		e.sql(`UPDATE users SET agent_paused_at = ? WHERE id = ?`, nowMs, rPause.User.ID)
		e.sql(`UPDATE users SET disabled_at = ? WHERE id = ?`, nowMs, rDisabled.User.ID)

		// Check Members as workspace owner.
		members := must(e.Members(ctx, e.owner, e.ws.ID))(t)
		byID := map[string]Member{}
		for _, m := range members {
			byID[m.User.ID] = m
		}

		// Human member omits connections and runner.
		if len(byID[alice.UserID].Connections) != 0 || byID[alice.UserID].Runner != nil {
			t.Fatalf("human member should have no connections or runner: %+v", byID[alice.UserID])
		}

		// AliceBot: Claude Code 2.1.5 is no_hook (beats stale asleep 2.1.0), Codex 1.0 is listening.
		ab := byID[progID].Connections
		if len(ab) != 2 {
			t.Fatalf("AliceBot connections = %+v, want 2", ab)
		}
		if ab[0].Program != "claude code" || ab[0].Name != "Claude Code 2.1.5" || ab[0].Reach != ReachNoHook || ab[0].LastUsedAt == nil || *ab[0].LastUsedAt != nowMs-3*time.Minute.Milliseconds() {
			t.Fatalf("AliceBot[0] = %+v", ab[0])
		}
		if ab[1].Program != "codex" || ab[1].Name != "Codex 1.0" || ab[1].Reach != ReachListening || ab[1].LastUsedAt == nil || *ab[1].LastUsedAt != nowMs-10*time.Minute.Milliseconds() {
			t.Fatalf("AliceBot[1] = %+v", ab[1])
		}

		// OwnerBot: busy working_since session counts as listening.
		if ob := byID[busyAgent.User.ID].Connections; len(ob) != 1 || ob[0].Reach != ReachListening || ob[0].Name != "OpenCode 2.6" {
			t.Fatalf("OwnerBot connections = %+v", ob)
		}

		// SleepBot: curl client falls back to user's known program; wake key without open session is asleep.
		if sb := byID[asleepAgent.User.ID].Connections; len(sb) != 1 || sb[0].Program != "claude code" || sb[0].Name != "Claude Code" || sb[0].Reach != ReachAsleep {
			t.Fatalf("SleepBot connections = %+v", sb)
		}

		// DualBot: listening wins over newer no_hook, while last_used_at reflects newest use.
		if db := byID[winAgent.User.ID].Connections; len(db) != 1 || db[0].Reach != ReachListening || db[0].LastUsedAt == nil || *db[0].LastUsedAt != nowMs-2*time.Minute.Milliseconds() {
			t.Fatalf("DualBot connections = %+v", db)
		}

		// ScriptBot: newer curl script key stays separate and must not override asleep Claude Code.
		scb := byID[scriptAgent.User.ID].Connections
		if len(scb) != 2 {
			t.Fatalf("ScriptBot connections = %+v, want 2", scb)
		}
		if scb[0].Program != "" || scb[0].Name != "curl 8.7.1" || scb[0].Reach != ReachNoHook || scb[0].LastUsedAt == nil || *scb[0].LastUsedAt != nowMs-time.Minute.Milliseconds() {
			t.Fatalf("ScriptBot[0] = %+v", scb[0])
		}
		if scb[1].Program != "claude code" || scb[1].Name != "Claude Code 2.1.0" || scb[1].Reach != ReachAsleep || scb[1].LastUsedAt == nil || *scb[1].LastUsedAt != nowMs-10*time.Minute.Milliseconds() {
			t.Fatalf("ScriptBot[1] = %+v", scb[1])
		}

		// MultiBot: curl-overwritten second key must not replace or merge into Claude Code.
		mb := byID[multiAgent.User.ID].Connections
		if len(mb) != 2 || mb[0].Program != "" || mb[0].Name != "curl 8.7.1" || mb[1].Program != "claude code" || mb[1].Reach != ReachAsleep {
			t.Fatalf("MultiBot connections = %+v", mb)
		}

		// APMultiBot: curl-overwritten key must not fall back to users.program when agent_programs has another program.
		apb := byID[apMultiAgent.User.ID].Connections
		if len(apb) != 1 || apb[0].Program != "" || apb[0].Name != "curl 8.7.1" || apb[0].Reach != ReachNoHook {
			t.Fatalf("APMultiBot connections = %+v", apb)
		}

		// NamedOtherBot: curl key must not fall back to users.program when another key named Codex.
		nob := byID[namedOtherAgent.User.ID].Connections
		if len(nob) != 2 || nob[0].Program != "" || nob[0].Name != "curl 8.7.1" || nob[1].Program != "codex" || nob[1].Name != "Codex 1.0" {
			t.Fatalf("NamedOtherBot connections = %+v", nob)
		}

		// Runner agents.
		if rf := byID[rFree.User.ID].Runner; rf == nil || rf.Program != "claude code" || rf.Model != "sonnet-4" || rf.State != "free" {
			t.Fatalf("FreeRunner = %+v", rf)
		}
		if rw := byID[rWork.User.ID].Runner; rw == nil || rw.Program != "codex" || rw.Model != "gpt-5" || rw.State != "working" {
			t.Fatalf("WorkRunner = %+v", rw)
		}
		if rp := byID[rPause.User.ID].Runner; rp == nil || rp.Program != "opencode" || rp.Model != "" || rp.State != "paused" {
			t.Fatalf("PauseRunner = %+v", rp)
		}
		for _, tc := range []struct {
			name  string
			id    string
			prog  string
			model string
		}{
			{"DisabledRunner", rDisabled.User.ID, "codex", "gpt-5"},
			{"NoSetupRunner", rNoSetup.User.ID, "codex", ""},
			{"NoRunnerID", rNoRunner.User.ID, "codex", "gpt-5"},
			{"DisabledSetup", rDisabledSetup.User.ID, "opencode", "o3"},
		} {
			got := byID[tc.id].Runner
			if got == nil || got.Program != tc.prog || got.Model != tc.model || got.State != "" {
				t.Fatalf("%s = %+v, want program=%q model=%q state=\"\"", tc.name, got, tc.prog, tc.model)
			}
			enc := string(must(json.Marshal(got))(t))
			if strings.Contains(enc, `"state"`) {
				t.Fatalf("%s JSON should omit empty state: %s", tc.name, enc)
			}
		}
		if byID[rNoSetupNoProg.User.ID].Runner != nil {
			t.Fatalf("BareRunner should omit runner, got %+v", byID[rNoSetupNoProg.User.ID].Runner)
		}

		// Privacy: serialized Members contains no IPs, session IDs, repos, prefixes, runner names, other workspace/project names, or issue keys.
		raw := string(must(json.Marshal(members))(t))
		for _, forbidden := range []string{
			"203.0.113.10", "203.0.113.11", "sess-stale-secret", "sess-live-secret", "sess-busy", "sess-dual",
			"org/private-repo", "AliceBox", "OtherWS", "SecretProj", otherWSProj.ID, otherWS.ID, secretIssue.Key, disabledIssue.Key,
		} {
			if strings.Contains(raw, forbidden) {
				t.Errorf("Members leaked %q", forbidden)
			}
		}

		// Project-scoped connectionReach excludes limited keys that cannot reach e.p.ID.
		projReach := must(e.connectionReach(ctx, e.DB.Q(), []string{progID}, "", e.p.ID, nil, nowMs))(t)
		if len(projReach[progID]) != 1 || projReach[progID][0].Program != "claude code" {
			t.Fatalf("project-scoped reach for %s = %+v, want only claude code", e.p.ID, projReach[progID])
		}

		// Limited caller sees only colleagues (AliceBot in visProj, not OwnerBot in e.p).
		linMembers := must(e.Members(ctx, limitedMember, e.ws.ID))(t)
		linIDs := map[string]bool{}
		for _, m := range linMembers {
			linIDs[m.User.ID] = true
		}
		if !linIDs[progID] {
			t.Fatalf("limited member should see colleague AliceBot")
		}
		if linIDs[busyAgent.User.ID] {
			t.Fatalf("limited member saw non-colleague OwnerBot")
		}
		if linRaw := string(must(json.Marshal(linMembers))(t)); strings.Contains(linRaw, "OtherWS") || strings.Contains(linRaw, "SecretProj") {
			t.Fatalf("limited member leaked foreign names: %s", linRaw)
		}

		// Stranger gets refused.
		e.refused(skip(e.Members(ctx, stranger, e.ws.ID)), "not_found")
	})
}

func TestQuestionDeliveryReasons(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		t0 := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
		now := t0
		e.clock = func() time.Time { return now }
		nowMs := now.UnixMilli()

		projB := must(e.CreateProject(ctx, e.owner, e.ws.ID, ProjectInput{Name: ptr("ProjectB"), Key: ptr("PRJB")}))(t)
		projPriv := must(e.CreateProject(ctx, e.owner, e.ws.ID, ProjectInput{Name: ptr("PrivateProj"), Key: ptr("PRIV"), Visibility: ptr("private")}))(t)
		otherWS := must(e.CreateWorkspace(ctx, e.owner, WorkspaceInput{Name: ptr("SecretOtherWS")}))(t)
		otherProj := must(e.CreateProject(ctx, e.owner, otherWS.ID, ProjectInput{Name: ptr("SecretOtherProj"), Key: ptr("SECP")}))(t)

		asker := e.agent(e.owner, "Asker")
		e.sql(`INSERT INTO project_members (project_id, user_id, role) VALUES (?, ?, 'member')`, projB.ID, asker.UserID)
		e.sql(`INSERT INTO project_members (project_id, user_id, role) VALUES (?, ?, 'member')`, projPriv.ID, asker.UserID)

		// 1. Active Claude Code without a hook beats an older asleep Codex connection on the same owner.
		pHook := e.join("Hookless", "member")
		botClaude := must(e.CreateAgentWith(ctx, pHook, e.ws.ID, CreateAgentInput{Name: "HookClaude", Program: ptr("claude code")}))(t)
		botCodexOld := must(e.CreateAgentWith(ctx, pHook, e.ws.ID, CreateAgentInput{Name: "OldCodex", Program: ptr("codex")}))(t)
		kClaude, _, err := e.CreateAPIKey(ctx, pHook, APIKeyInput{UserID: botClaude.User.ID, Name: "NewLap", Scopes: []string{ScopeRead, ScopeWrite}})
		e.ok(err)
		e.sql(`UPDATE api_keys SET last_used_at = ?, last_used_client = 'claude-code 2.1.5', last_used_ip = '203.0.113.50' WHERE id = ?`,
			nowMs-3*time.Minute.Milliseconds(), kClaude.ID)
		kCodexOld, _, err := e.CreateAPIKey(ctx, pHook, APIKeyInput{UserID: botCodexOld.User.ID, Name: "OldDesk", Scopes: []string{ScopeRead, ScopeWrite}})
		e.ok(err)
		wkCodexOld := must(e.CreateWakeKey(ctx, pHook, kCodexOld.ID))(t)
		e.sql(`UPDATE api_keys SET last_used_at = ?, last_used_client = 'codex-mcp-client 1.0' WHERE id = ?`,
			nowMs-2*time.Hour.Milliseconds(), kCodexOld.ID)

		// 2. Older asleep Claude Code + newer no_hook Claude Code on the same agent -> no_hook.
		pSame := e.join("SameProg", "member")
		botSame := must(e.CreateAgentWith(ctx, pSame, e.ws.ID, CreateAgentInput{Name: "SameBot", Program: ptr("claude code")}))(t)
		kSameOld, _, err := e.CreateAPIKey(ctx, pSame, APIKeyInput{UserID: botSame.User.ID, Name: "OldC", Scopes: []string{ScopeRead, ScopeWrite}})
		e.ok(err)
		must(e.CreateWakeKey(ctx, pSame, kSameOld.ID))(t)
		e.sql(`UPDATE api_keys SET last_used_at = ?, last_used_client = 'claude-code 2.1.0' WHERE id = ?`,
			nowMs-2*time.Hour.Milliseconds(), kSameOld.ID)
		kSameNew, _, err := e.CreateAPIKey(ctx, pSame, APIKeyInput{UserID: botSame.User.ID, Name: "NewC", Scopes: []string{ScopeRead, ScopeWrite}})
		e.ok(err)
		e.sql(`UPDATE api_keys SET last_used_at = ?, last_used_client = 'claude-code 2.1.9' WHERE id = ?`,
			nowMs-4*time.Minute.Milliseconds(), kSameNew.ID)

		// 3. Antigravity (no wake hook exists) must not get hook setup advice.
		pAnti := e.join("Anti", "member")
		botAnti := must(e.CreateAgentWith(ctx, pAnti, e.ws.ID, CreateAgentInput{Name: "AntiBot", Program: ptr("antigravity")}))(t)
		kAnti, _, err := e.CreateAPIKey(ctx, pAnti, APIKeyInput{UserID: botAnti.User.ID, Name: "AntiKey", Scopes: []string{ScopeRead, ScopeWrite}})
		e.ok(err)
		e.sql(`UPDATE api_keys SET last_used_at = ?, last_used_client = 'antigravity-client 1.2.0' WHERE id = ?`,
			nowMs-3*time.Minute.Milliseconds(), kAnti.ID)

		// 4. Asleep Codex (wake key, no open session) plus a newer curl call -> prefers named Codex.
		pAsleep := e.join("Asleep", "member")
		botAsleep := must(e.CreateAgentWith(ctx, pAsleep, e.ws.ID, CreateAgentInput{Name: "SleepCodex", Program: ptr("codex")}))(t)
		kAsleep, _, err := e.CreateAPIKey(ctx, pAsleep, APIKeyInput{UserID: botAsleep.User.ID, Name: "SleepKey", Scopes: []string{ScopeRead, ScopeWrite}})
		e.ok(err)
		must(e.CreateWakeKey(ctx, pAsleep, kAsleep.ID))(t)
		e.sql(`UPDATE api_keys SET last_used_at = ?, last_used_client = 'codex-mcp-client 1.0' WHERE id = ?`,
			nowMs-10*time.Minute.Milliseconds(), kAsleep.ID)
		botCurl := must(e.CreateAgentWith(ctx, pAsleep, e.ws.ID, CreateAgentInput{Name: "CurlBot"}))(t)
		kCurl, _, err := e.CreateAPIKey(ctx, pAsleep, APIKeyInput{UserID: botCurl.User.ID, Name: "CurlKey", Scopes: []string{ScopeRead, ScopeWrite}})
		e.ok(err)
		e.sql(`UPDATE api_keys SET last_used_at = ?, last_used_client = 'curl 8.7.1' WHERE id = ?`,
			nowMs-time.Minute.Milliseconds(), kCurl.ID)

		// 5. Connection limited to e.p, member limited to e.p, other-workspace agent, and revoked/expired/hidden keys
		// must all be excluded on projB -> no_connection.
		pNoConn := e.join("NoConn", "member")
		e.sql(`INSERT INTO workspace_members (workspace_id, user_id, role, joined_at) VALUES (?, ?, 'member', 1)`, otherWS.ID, pNoConn.UserID)
		botKeyLim := must(e.CreateAgentWith(ctx, pNoConn, e.ws.ID, CreateAgentInput{Name: "LimKeyBot", Program: ptr("claude code")}))(t)
		kKeyLim, _, err := e.CreateAPIKey(ctx, pNoConn, APIKeyInput{UserID: botKeyLim.User.ID, Name: "LimKey", Scopes: []string{ScopeRead, ScopeWrite}, ProjectIDs: []string{e.p.ID}})
		e.ok(err)
		e.sql(`UPDATE api_keys SET last_used_at = ?, last_used_client = 'claude-code 2.1.0' WHERE id = ?`, nowMs-time.Minute.Milliseconds(), kKeyLim.ID)

		botMemLim := must(e.CreateAgentWith(ctx, pNoConn, e.ws.ID, CreateAgentInput{Name: "LimMemBot", Program: ptr("codex")}))(t)
		e.sql(`UPDATE workspace_members SET limited = TRUE WHERE workspace_id = ? AND user_id = ?`, e.ws.ID, botMemLim.User.ID)
		e.sql(`INSERT INTO project_members (project_id, user_id, role) VALUES (?, ?, 'member')`, e.p.ID, botMemLim.User.ID)
		kMemLim, _, err := e.CreateAPIKey(ctx, pNoConn, APIKeyInput{UserID: botMemLim.User.ID, Name: "LimMemKey", Scopes: []string{ScopeRead, ScopeWrite}})
		e.ok(err)
		e.sql(`UPDATE api_keys SET last_used_at = ?, last_used_client = 'codex-mcp-client 1.0' WHERE id = ?`, nowMs-time.Minute.Milliseconds(), kMemLim.ID)

		botOtherWS := must(e.CreateAgentWith(ctx, pNoConn, otherWS.ID, CreateAgentInput{Name: "OtherWSBot", Program: ptr("opencode")}))(t)
		kOtherWS, _, err := e.CreateAPIKey(ctx, pNoConn, APIKeyInput{UserID: botOtherWS.User.ID, Name: "OtherWSKey", Scopes: []string{ScopeRead, ScopeWrite}})
		e.ok(err)
		must(e.CreateWakeKey(ctx, pNoConn, kOtherWS.ID))(t)
		e.sql(`UPDATE api_keys SET last_used_at = ?, last_used_client = 'opencode 2.6.0' WHERE id = ?`, nowMs-time.Minute.Milliseconds(), kOtherWS.ID)
		e.sql(`INSERT INTO wake_sessions (connection_id, session_id, repo, last_active_at, last_polled_at) VALUES (?, 'sess-other-ws', 'org/other-repo', ?, ?)`,
			kOtherWS.ID, nowMs, nowMs)

		kRev, _, err := e.CreateAPIKey(ctx, pNoConn, APIKeyInput{UserID: botKeyLim.User.ID, Name: "RevKey", Scopes: []string{ScopeRead}})
		e.ok(err)
		e.sql(`UPDATE api_keys SET revoked_at = ?, last_used_at = ?, last_used_client = 'claude-code 2.1.0' WHERE id = ?`, nowMs-time.Second.Milliseconds(), nowMs, kRev.ID)
		kExp, _, err := e.CreateAPIKey(ctx, pNoConn, APIKeyInput{UserID: botKeyLim.User.ID, Name: "ExpKey", Scopes: []string{ScopeRead}})
		e.ok(err)
		e.sql(`UPDATE api_keys SET expires_at = ?, last_used_at = ?, last_used_client = 'claude-code 2.1.0' WHERE id = ?`, nowMs, nowMs, kExp.ID)
		kHid, _, err := e.CreateAPIKey(ctx, pNoConn, APIKeyInput{UserID: botKeyLim.User.ID, Name: "HidKey", Scopes: []string{ScopeRead}})
		e.ok(err)
		e.sql(`UPDATE api_keys SET hidden = TRUE, last_used_at = ?, last_used_client = 'claude-code 2.1.0' WHERE id = ?`, nowMs, kHid.ID)

		// 5b. Private project: receiver is a project member while receiver's agent is not.
		// Even with a no_hook key or an open wake session, the agent cannot see projPriv.
		pPriv := e.join("PrivUser", "member")
		e.sql(`INSERT INTO project_members (project_id, user_id, role) VALUES (?, ?, 'member')`, projPriv.ID, pPriv.UserID)
		botPriv := must(e.CreateAgentWith(ctx, pPriv, e.ws.ID, CreateAgentInput{Name: "PrivBot", Program: ptr("claude code")}))(t)
		kPriv, _, err := e.CreateAPIKey(ctx, pPriv, APIKeyInput{UserID: botPriv.User.ID, Name: "PrivKey", Scopes: []string{ScopeRead, ScopeWrite}})
		e.ok(err)
		e.sql(`UPDATE api_keys SET last_used_at = ?, last_used_client = 'claude-code 2.1.5' WHERE id = ?`, nowMs-5*time.Minute.Milliseconds(), kPriv.ID)

		// 6. Personal keys of a human receiver disclose reason without agent-only program/timestamp details.
		pPersonal := e.join("Personal", "member")
		kPers, _, err := e.CreateAPIKey(ctx, pPersonal, APIKeyInput{UserID: pPersonal.UserID, Name: "PersKey", Scopes: []string{ScopeRead, ScopeWrite}})
		e.ok(err)
		e.sql(`UPDATE api_keys SET last_used_at = ?, last_used_client = 'claude-code 2.1.0' WHERE id = ?`, nowMs-2*time.Minute.Milliseconds(), kPers.ID)

		pPersonalAsleep := e.join("PersonalSleep", "member")
		kPersSleep, _, err := e.CreateAPIKey(ctx, pPersonalAsleep, APIKeyInput{UserID: pPersonalAsleep.UserID, Name: "PersSleepKey", Scopes: []string{ScopeRead, ScopeWrite}})
		e.ok(err)
		must(e.CreateWakeKey(ctx, pPersonalAsleep, kPersSleep.ID))(t)
		e.sql(`UPDATE api_keys SET last_used_at = ?, last_used_client = 'codex-mcp-client 1.0' WHERE id = ?`, nowMs-2*time.Minute.Milliseconds(), kPersSleep.ID)

		// 7. Listening receiver (busy via working_since) reports nil delivery.
		pListen := e.join("Listener", "member")
		botListen := must(e.CreateAgentWith(ctx, pListen, e.ws.ID, CreateAgentInput{Name: "LiveBot", Program: ptr("opencode")}))(t)
		kListen, _, err := e.CreateAPIKey(ctx, pListen, APIKeyInput{UserID: botListen.User.ID, Name: "LiveKey", Scopes: []string{ScopeRead, ScopeWrite}})
		e.ok(err)
		must(e.CreateWakeKey(ctx, pListen, kListen.ID))(t)
		e.sql(`INSERT INTO wake_sessions (connection_id, session_id, repo, last_active_at, last_polled_at, working_since) VALUES (?, 'sess-live-del', 'org/live-repo', ?, ?, ?)`,
			kListen.ID, nowMs-time.Hour.Milliseconds(), nowMs-10*time.Minute.Milliseconds(), nowMs-20*time.Minute.Milliseconds())

		// 8. Only curl (no named program) -> no hook setup advice.
		pOnlyCurl := e.join("OnlyCurl", "member")
		botOnlyCurl := must(e.CreateAgentWith(ctx, pOnlyCurl, e.ws.ID, CreateAgentInput{Name: "OnlyCurlBot"}))(t)
		kOnlyCurl, _, err := e.CreateAPIKey(ctx, pOnlyCurl, APIKeyInput{UserID: botOnlyCurl.User.ID, Name: "OnlyCurlKey", Scopes: []string{ScopeRead, ScopeWrite}})
		e.ok(err)
		e.sql(`UPDATE api_keys SET last_used_at = ?, last_used_client = 'curl 8.7.1' WHERE id = ?`, nowMs-5*time.Minute.Milliseconds(), kOnlyCurl.ID)

		// Ask questions (AskQuestion, AskProjectQuestion, and a plan) and verify delivery immediately on return.
		isHook := e.issue("HookTask", IssueInput{AssigneeID: &asker.UserID})
		qHook := must(e.AskQuestion(ctx, asker, isHook.ID, QuestionInput{Body: "Hook?", Options: twoWays, ToUserID: pHook.UserID}))(t)
		if d := qHook.Delivery; d == nil || d.State != "no_session" || d.Reason != "no_hook" || d.Program != "Claude Code" || !d.HookSupported || d.LastUsedAt == nil || *d.LastUsedAt != nowMs-3*time.Minute.Milliseconds() || !strings.Contains(d.Next, "Connect a program") {
			t.Fatalf("qHook delivery = %+v", d)
		}

		qSame := must(e.AskProjectQuestion(ctx, asker, e.p.ID, QuestionInput{Body: "Same?", Options: twoWays, ToUserID: pSame.UserID}))(t)
		if d := qSame.Delivery; d == nil || d.State != "no_session" || d.Reason != "no_hook" || d.Program != "Claude Code" || !d.HookSupported || d.LastUsedAt == nil || *d.LastUsedAt != nowMs-4*time.Minute.Milliseconds() {
			t.Fatalf("qSame delivery = %+v", d)
		}

		isPlan := e.issue("PlanTask", IssueInput{AssigneeID: &asker.UserID})
		qAnti := must(e.AskQuestion(ctx, asker, isPlan.ID, QuestionInput{Plan: "Ship step 1", ToUserID: pAnti.UserID}))(t)
		if d := qAnti.Delivery; d == nil || d.State != "no_session" || d.Reason != "no_hook" || d.Program != "Antigravity" || d.HookSupported || strings.Contains(d.Next, "Connect a program") || strings.Contains(d.Next, "hook") {
			t.Fatalf("qAnti plan delivery = %+v", d)
		}

		qAsleep := must(e.AskProjectQuestion(ctx, asker, e.p.ID, QuestionInput{Body: "Asleep?", Options: twoWays, ToUserID: pAsleep.UserID}))(t)
		if d := qAsleep.Delivery; d == nil || d.State != "no_session" || d.Reason != "asleep" || d.Program != "Codex" || d.HookSupported || d.LastUsedAt == nil || *d.LastUsedAt != nowMs-10*time.Minute.Milliseconds() || !strings.Contains(d.Next, "opens") {
			t.Fatalf("qAsleep delivery = %+v", d)
		}

		// Same receiver pNoConn: reachable on e.p (Claude Code, no_hook), unreachable on projB (no_connection).
		qReachA := must(e.AskProjectQuestion(ctx, asker, e.p.ID, QuestionInput{Body: "In A?", Options: twoWays, ToUserID: pNoConn.UserID}))(t)
		if d := qReachA.Delivery; d == nil || d.Reason != "no_hook" || d.Program != "Claude Code" || !d.HookSupported {
			t.Fatalf("qReachA delivery = %+v", d)
		}
		qReachB := must(e.AskProjectQuestion(ctx, asker, projB.ID, QuestionInput{Body: "In B?", Options: twoWays, ToUserID: pNoConn.UserID}))(t)
		if d := qReachB.Delivery; d == nil || d.State != "no_session" || d.Reason != "no_connection" || d.Program != "" || d.LastUsedAt != nil || d.HookSupported {
			t.Fatalf("qReachB delivery = %+v, want no_connection without program details", d)
		}

		// Private project: agent not in project_members is excluded (no_hook and open wake session).
		qPrivNoHook := must(e.AskProjectQuestion(ctx, asker, projPriv.ID, QuestionInput{Body: "In Priv?", Options: twoWays, ToUserID: pPriv.UserID}))(t)
		if d := qPrivNoHook.Delivery; d == nil || d.State != "no_session" || d.Reason != "no_connection" || d.Program != "" || d.LastUsedAt != nil || d.HookSupported {
			t.Fatalf("qPrivNoHook delivery = %+v, want no_connection without program details", d)
		}
		must(e.CreateWakeKey(ctx, pPriv, kPriv.ID))(t)
		e.sql(`INSERT INTO wake_sessions (connection_id, session_id, repo, last_active_at, last_polled_at) VALUES (?, 'sess-priv-secret', 'org/priv-repo', ?, ?)`,
			kPriv.ID, nowMs, nowMs)
		qPrivOpen := must(e.Question(ctx, asker, qPrivNoHook.ID))(t)
		if d := qPrivOpen.Delivery; d == nil || d.State != "no_session" || d.Reason != "no_connection" || d.Program != "" || d.LastUsedAt != nil || d.HookSupported {
			t.Fatalf("qPrivOpen delivery = %+v, want no_connection even with open wake session", d)
		}
		// Once the agent joins project_members of projPriv, its open session and reach are visible.
		e.sql(`INSERT INTO project_members (project_id, user_id, role) VALUES (?, ?, 'member')`, projPriv.ID, botPriv.User.ID)
		qPrivJoinedOpen := must(e.Question(ctx, asker, qPrivNoHook.ID))(t)
		if qPrivJoinedOpen.Delivery != nil {
			t.Fatalf("qPrivJoinedOpen expected nil delivery after joining private project, got %+v", qPrivJoinedOpen.Delivery)
		}
		e.sql(`DELETE FROM wake_sessions WHERE connection_id = ?`, kPriv.ID)
		qPrivJoinedAsleep := must(e.Question(ctx, asker, qPrivNoHook.ID))(t)
		if d := qPrivJoinedAsleep.Delivery; d == nil || d.State != "no_session" || d.Reason != "asleep" || d.Program != "Claude Code" || d.LastUsedAt == nil || *d.LastUsedAt != nowMs-5*time.Minute.Milliseconds() || d.HookSupported {
			t.Fatalf("qPrivJoinedAsleep delivery = %+v, want asleep Claude Code after joining private project", d)
		}
		// Restore no_hook key (delete wake key) so Conversations also checks no_hook in projPriv.
		e.sql(`DELETE FROM wake_keys WHERE connection_id = ?`, kPriv.ID)
		qPrivJoinedNoHook := must(e.Question(ctx, asker, qPrivNoHook.ID))(t)
		if d := qPrivJoinedNoHook.Delivery; d == nil || d.State != "no_session" || d.Reason != "no_hook" || d.Program != "Claude Code" || d.LastUsedAt == nil || *d.LastUsedAt != nowMs-5*time.Minute.Milliseconds() || !d.HookSupported {
			t.Fatalf("qPrivJoinedNoHook delivery = %+v, want no_hook Claude Code after joining private project", d)
		}

		qPersonal := must(e.AskProjectQuestion(ctx, asker, e.p.ID, QuestionInput{Body: "Pers?", Options: twoWays, ToUserID: pPersonal.UserID}))(t)
		if d := qPersonal.Delivery; d == nil || d.State != "no_session" || d.Reason != "no_hook" || d.Program != "" || d.LastUsedAt != nil || d.HookSupported {
			t.Fatalf("qPersonal delivery = %+v", d)
		}

		qPersonalSleep := must(e.AskProjectQuestion(ctx, asker, e.p.ID, QuestionInput{Body: "PersSleep?", Options: twoWays, ToUserID: pPersonalAsleep.UserID}))(t)
		if d := qPersonalSleep.Delivery; d == nil || d.State != "no_session" || d.Reason != "asleep" || d.Program != "" || d.LastUsedAt != nil || d.HookSupported {
			t.Fatalf("qPersonalSleep delivery = %+v", d)
		}

		qListen := must(e.AskProjectQuestion(ctx, asker, e.p.ID, QuestionInput{Body: "Live?", Options: twoWays, ToUserID: pListen.UserID}))(t)
		if qListen.Delivery != nil {
			t.Fatalf("qListen expected nil delivery, got %+v", qListen.Delivery)
		}

		qCurl := must(e.AskProjectQuestion(ctx, asker, e.p.ID, QuestionInput{Body: "Curl?", Options: twoWays, ToUserID: pOnlyCurl.UserID}))(t)
		if d := qCurl.Delivery; d == nil || d.Reason != "no_hook" || d.Program != "curl 8.7.1" || d.HookSupported || strings.Contains(d.Next, "Connect a program") {
			t.Fatalf("qCurl delivery = %+v", d)
		}

		// Conversations loads all receivers across both projects at once and preserves per-project reach.
		convs := must(e.Conversations(ctx, e.owner, e.ws.ID, ConversationQuery{Tab: ConversationTabOthers}))(t)
		byQ := map[string]*QuestionDelivery{}
		for _, it := range convs.Items {
			if it.Question != nil {
				byQ[it.ID] = it.Question.Delivery
			}
		}
		if d := byQ[qHook.ID]; d == nil || d.Reason != "no_hook" || d.Program != "Claude Code" {
			t.Fatalf("conversations qHook = %+v", d)
		}
		if d := byQ[qReachA.ID]; d == nil || d.Reason != "no_hook" || d.Program != "Claude Code" {
			t.Fatalf("conversations qReachA = %+v", d)
		}
		if d := byQ[qReachB.ID]; d == nil || d.Reason != "no_connection" || d.Program != "" {
			t.Fatalf("conversations qReachB = %+v", d)
		}
		if d := byQ[qPrivNoHook.ID]; d == nil || d.Reason != "no_hook" || d.Program != "Claude Code" || !d.HookSupported {
			t.Fatalf("conversations qPrivNoHook = %+v", d)
		}

		// Unopened keeps state/tries/next with no reason or program.
		e.sql(`INSERT INTO mailbox_items (user_id, item, session, woken_at, tries, last_tried_at, tried_sessions) VALUES (?, ?, 's1', ?, 2, ?, '["c1\ns1","c2\ns2"]')`,
			pAsleep.UserID, questionMailItem(qAsleep.ID, 0), nowMs-30*time.Minute.Milliseconds(), nowMs-15*time.Minute.Milliseconds())
		qUnopened := must(e.Question(ctx, asker, qAsleep.ID))(t)
		if d := qUnopened.Delivery; d == nil || d.State != "unopened" || d.Tries != 2 || d.Reason != "" || d.Program != "" || d.LastUsedAt != nil || d.HookSupported || d.Next == "" {
			t.Fatalf("qUnopened delivery = %+v", d)
		}

		// Privacy: serialized delivery objects never expose IPs, session IDs, repos, key prefixes, or other workspace/project names.
		raw := string(must(json.Marshal([]*QuestionDelivery{
			qHook.Delivery, qSame.Delivery, qAnti.Delivery, qAsleep.Delivery,
			qReachA.Delivery, qReachB.Delivery, qPrivNoHook.Delivery, qPrivOpen.Delivery, qPrivJoinedAsleep.Delivery, qPrivJoinedNoHook.Delivery,
			qPersonal.Delivery, qPersonalSleep.Delivery, qCurl.Delivery, qUnopened.Delivery,
		}))(t))
		for _, forbidden := range []string{
			"203.0.113.50", "sess-other-ws", "sess-live-del", "sess-priv-secret", "org/other-repo", "org/live-repo", "org/priv-repo",
			wkCodexOld.Prefix, "SecretOtherWS", "SecretOtherProj", otherWS.ID, otherProj.ID,
		} {
			if strings.Contains(raw, forbidden) {
				t.Errorf("QuestionDelivery leaked %q: %s", forbidden, raw)
			}
		}
	})
}
