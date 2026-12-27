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
		projReach := must(e.connectionReach(ctx, e.DB.Q(), []string{progID}, "", e.p.ID, nowMs))(t)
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
