package service

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/store"
)

// call runs fn as one recorded call of a key.
func (e *env) call(a Actor, action string, writes bool, fn func(ctx context.Context) error) {
	e.t.Helper()
	ctx := WithCall(e.t.Context())
	e.RecordCall(ctx, a, Call{Action: action, Writes: writes, Status: codeOf(fn(ctx)), Client: "test 1.0"})
}

func (e *env) recorded(a Actor, keyID string, in APIKeyCallQuery) []APIKeyCall {
	e.t.Helper()
	e.ok(e.FlushCalls(e.t.Context()))
	return must(e.APIKeyCalls(e.t.Context(), a, keyID, in))(e.t)
}

func actions(calls []APIKeyCall) []string {
	out := []string{}
	for _, c := range calls {
		out = append(out, c.Action)
	}
	return out
}

func TestCallsOfAKey(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		bot := e.agent(e.owner, "Bot")
		bot.IP = "192.0.2.7"
		is, parent := e.issue("One", IssueInput{}), e.issue("Epic", IssueInput{TypeID: ptr(e.p.kind("Epic"))})
		var made IssueDetail
		e.call(bot, "get_task", false, func(ctx context.Context) error { return skip(e.Issue(ctx, bot, is.Key)) })
		e.call(bot, "create_task", true, func(ctx context.Context) (err error) {
			made, err = e.CreateIssue(ctx, bot, e.p.ID, IssueInput{Title: ptr("Two"), ParentID: &parent.ID})
			return err
		})
		e.call(bot, "delete_task", true, func(ctx context.Context) error { return e.DeleteIssue(ctx, bot, is.ID, false) })
		e.call(bot, "list_tasks", false, func(ctx context.Context) error { return skip(e.Project(ctx, bot, store.NewID())) })
		e.call(bot, "bulk", true, func(ctx context.Context) error {
			return skip(e.BulkIssues(ctx, bot, BulkInput{IDs: []string{is.ID, made.ID}, Change: &IssueInput{Priority: ptr("high")}}))
		})

		got := e.recorded(e.owner, bot.KeyID, APIKeyCallQuery{})
		if want := []string{"bulk", "list_tasks", "delete_task", "create_task", "get_task"}; !slices.Equal(actions(got), want) {
			t.Fatalf("got %v, want %v", actions(got), want)
		}
		if c := got[0]; c.IssueID != nil || deref(c.ProjectID) != e.p.ID {
			t.Errorf("a change of several issues is about %+v", c)
		}
		if c := got[1]; c.Status != "not_found" || c.ProjectID != nil {
			t.Errorf("a refused call is %+v", c)
		}
		if c := got[2]; c.Status != "forbidden" || deref(c.IssueID) != is.ID {
			t.Errorf("a call that may not delete is %+v", c)
		}
		// The new issue goes before its parent, which was only looked at.
		if c := got[3]; deref(c.IssueID) != made.ID || c.Key != made.Key || c.Title != "Two" || deref(c.WorkspaceID) != e.ws.ID || !c.Writes {
			t.Errorf("a new issue is %+v", c)
		}
		if c := got[4]; c.Status != "ok" || deref(c.IssueID) != is.ID || c.IP != "192.0.2.7" || c.Client != "test 1.0" || c.Via != "api" || c.Writes {
			t.Errorf("reading an issue is %+v", c)
		}
		if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'issue.created' AND api_key_id = ?`, made.ID, bot.KeyID); n != 1 {
			t.Errorf("%d events name the key", n)
		}

		keys := must(e.APIKeys(ctx, e.owner, APIKeyQuery{Agents: true}))(t)
		i := slices.IndexFunc(keys, func(k APIKey) bool { return k.ID == bot.KeyID })
		if i < 0 {
			t.Fatal("the keys of all agents lack one")
		}
		if k := keys[i]; k.LastUsedAt == nil || k.LastUsedIP != "192.0.2.7" || deref(k.LastUsedVia) != "api" || k.LastUsedClient != "test 1.0" || k.LastAction != "bulk" {
			t.Errorf("the last use is %+v", k)
		}

		// Filters and pages.
		if got := actions(e.recorded(e.owner, bot.KeyID, APIKeyCallQuery{Only: "errors"})); !slices.Equal(got, []string{"list_tasks", "delete_task"}) {
			t.Errorf("errors: %v", got)
		}
		if got := actions(e.recorded(e.owner, bot.KeyID, APIKeyCallQuery{Only: "writes", Limit: 2})); !slices.Equal(got, []string{"bulk", "delete_task"}) {
			t.Errorf("writes: %v", got)
		}
		if got := actions(e.recorded(e.owner, bot.KeyID, APIKeyCallQuery{Before: got[2].ID})); !slices.Equal(got, []string{"create_task", "get_task"}) {
			t.Errorf("second page: %v", got)
		}

		// Only the person behind the key may look.
		mia := e.join("Mia Member", "admin")
		e.refused(skip(e.APIKeyCalls(ctx, mia, bot.KeyID, APIKeyCallQuery{})), "not_found")
		e.refused(skip(e.APIKeyCalls(ctx, bot, bot.KeyID, APIKeyCallQuery{})), "session_required")

		// What is gone or hidden leaves only the call.
		e.ok(e.DeleteIssue(ctx, e.owner, is.ID, false))
		e.sql(`DELETE FROM issues WHERE id = ?`, is.ID)
		if c := e.recorded(e.owner, bot.KeyID, APIKeyCallQuery{})[4]; c.IssueID != nil || c.Title != "" || deref(c.ProjectID) != e.p.ID {
			t.Errorf("a call about a deleted issue is %+v", c)
		}
		e.sql(`UPDATE workspace_members SET role = 'member', limited = TRUE WHERE user_id = ?`, e.owner.UserID)
		e.sql(`DELETE FROM project_members WHERE user_id = ?`, e.owner.UserID)
		if c := e.recorded(e.owner, bot.KeyID, APIKeyCallQuery{})[3]; c.IssueID != nil || c.ProjectID != nil || c.Title != "" || c.Key != "" {
			t.Errorf("a call about a hidden issue is %+v", c)
		}

		// After revoking the record stays for the owner until the key is removed.
		e.ok(e.RevokeAPIKey(ctx, e.owner, bot.KeyID))
		if n := len(e.recorded(e.owner, bot.KeyID, APIKeyCallQuery{})); n != 5 {
			t.Errorf("%d calls of a revoked key", n)
		}
		e.RecordCall(ctx, bot, Call{Action: "late"})
		e.sql(`DELETE FROM api_keys WHERE id = ?`, bot.KeyID)
		e.ok(e.FlushCalls(ctx))
		if n := e.count(`SELECT COUNT(*) FROM api_key_calls`); n != 0 {
			t.Errorf("%d calls outlive the key", n)
		}
	})
}

func TestCallsWaitAndDrop(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		bot := e.agent(e.owner, "Bot")
		stopped, stop := context.WithCancel(ctx)
		stop()
		e.RecordCall(ctx, bot, Call{Action: "first"})
		if err := e.FlushCalls(stopped); err == nil {
			t.Fatal("wrote without a database")
		}
		for range callBuffer {
			e.RecordCall(ctx, bot, Call{Action: "more"})
		}
		if e.calls.dropped != 1 {
			t.Errorf("dropped %d calls", e.calls.dropped)
		}
		e.UseKey(bot, "")
		e.ok(e.FlushCalls(ctx))
		if n := e.count(`SELECT COUNT(*) FROM api_key_calls`); n != callBuffer {
			t.Errorf("%d calls were written", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM api_key_calls WHERE action = 'first'`); n != 1 {
			t.Error("a call was lost when it could not be written")
		}
		if n := e.count(`SELECT COUNT(*) FROM api_keys WHERE id = ? AND last_action = 'more'`, bot.KeyID); n != 1 {
			t.Error("a use without a call took the last action away")
		}
	})
}

// A hook reports tokens after every turn. That is a use of the key, but not what its agent
// did last, whichever of them is written first.
func TestReportsHideNoAction(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		bot := e.agent(e.owner, "Bot")
		seen := func(want, client, kuraVer string) {
			t.Helper()
			e.ok(e.FlushCalls(ctx))
			for _, k := range must(e.APIKeys(ctx, e.owner, APIKeyQuery{Agents: true}))(t) {
				if k.ID == bot.KeyID && (k.LastAction != want || k.LastUsedClient != client || k.LastKuraVersion != kuraVer || k.LastCall == nil || k.LastCall.Action != want || k.LastCall.Client != client) {
					t.Errorf("the key did %s from %s (kura %q), and its last call is %+v; want %s (kura %q)", k.LastAction, k.LastUsedClient, k.LastKuraVersion, k.LastCall, want, kuraVer)
				}
			}
		}
		work := func() { e.RecordCall(ctx, bot, Call{Action: "get_task", Client: "claude-code 2.1"}) }
		report := func() { e.RecordCall(ctx, bot, Call{Action: reportsUsage, Client: "kura 1.8.0", Writes: true}) }
		report()
		seen(reportsUsage, "kura 1.8.0", "1.8.0")
		work()
		report()
		seen("get_task", "Claude Code 2.1", "1.8.0")
		e.sql(`UPDATE api_keys SET last_used_at = 1 WHERE id = ?`, bot.KeyID)
		report()
		seen("get_task", "Claude Code 2.1", "1.8.0")
		// A program that only connects just after a report has done nothing else either.
		report()
		e.UseKey(bot, "claude-code 2.1")
		seen("get_task", "Claude Code 2.1", "1.8.0")
		if n := e.count(`SELECT COUNT(*) FROM api_keys WHERE id = ? AND last_used_at > 1`, bot.KeyID); n != 1 {
			t.Error("a report is no use of the key")
		}
		if got := e.recorded(e.owner, bot.KeyID, APIKeyCallQuery{}); len(got) != 5 || got[0].Action != reportsUsage || got[3].Client != "Claude Code 2.1" {
			t.Errorf("the record has %+v", got)
		}
		if n := e.count(`SELECT COUNT(*) FROM api_key_calls WHERE client = 'claude-code 2.1'`); n != 1 {
			t.Error("the record no longer has what the program said")
		}
	})
}

// File transfers over one-use links run with curl, so they count as a use and stay in the
// call record with curl, but must not replace the connection's last_used_client.
func TestTransfersKeepConnectionProgram(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
		e.clock = func() time.Time { return now }

		keyOf := func(id string) APIKey {
			t.Helper()
			e.ok(e.FlushCalls(ctx))
			for _, k := range must(e.APIKeys(ctx, e.owner, APIKeyQuery{Agents: true}))(t) {
				if k.ID == id {
					return k
				}
			}
			t.Fatalf("key %s not found", id)
			return APIKey{}
		}
		mcpActor := func(userID, keyID string) Actor {
			return Actor{UserID: userID, Kind: "agent", Via: "mcp", IP: "192.0.2.1", KeyID: keyID}
		}

		// 1. Transfer after a flushed MCP call leaves last_used_client as it was, advances
		// last_used_at, and still records the transfer with curl in api_key_calls.
		bot := e.agent(e.owner, "Bot")
		botMCP := mcpActor(bot.UserID, bot.KeyID)
		e.RecordCall(ctx, botMCP, Call{Action: "prepare_upload", Client: "claude-code 2.1.5"})
		if k := keyOf(bot.KeyID); k.LastUsedClient != "Claude Code 2.1.5" {
			t.Fatalf("after MCP call last_used_client = %q", k.LastUsedClient)
		}
		t1 := now.Add(time.Minute)
		now = t1
		e.RecordCall(ctx, botMCP, Call{Action: "POST /uploads/{token}", Writes: true, Client: "curl 8.7.1"})
		if k := keyOf(bot.KeyID); k.LastUsedClient != "Claude Code 2.1.5" || k.LastUsedAt == nil || *k.LastUsedAt != t1.UnixMilli() {
			t.Fatalf("after upload last_used_client = %q last_used_at = %v, want Claude Code 2.1.5 at %d", k.LastUsedClient, k.LastUsedAt, t1.UnixMilli())
		}
		t2 := now.Add(time.Minute)
		now = t2
		e.RecordCall(ctx, botMCP, Call{Action: "GET /downloads/{token}", Client: "curl 8.7.1"})
		if k := keyOf(bot.KeyID); k.LastUsedClient != "Claude Code 2.1.5" || k.LastUsedAt == nil || *k.LastUsedAt != t2.UnixMilli() {
			t.Fatalf("after download last_used_client = %q last_used_at = %v, want Claude Code 2.1.5 at %d", k.LastUsedClient, k.LastUsedAt, t2.UnixMilli())
		}
		calls := e.recorded(e.owner, bot.KeyID, APIKeyCallQuery{})
		if len(calls) != 3 || calls[0].Action != "GET /downloads/{token}" || calls[0].Client != "curl 8.7.1" ||
			calls[1].Action != "POST /uploads/{token}" || calls[1].Client != "curl 8.7.1" || calls[2].Client != "Claude Code 2.1.5" {
			t.Fatalf("recorded calls = %+v", calls)
		}

		// 2. MCP call and transfer in the same batch: MCP program wins in every order and tie.
		for _, tc := range []struct {
			name   string
			first  func(a Actor)
			second func(a Actor)
			wantAt int64
		}{
			{
				name: "mcp then newer transfer",
				first: func(a Actor) {
					e.RecordCall(ctx, a, Call{Action: "prepare_upload", Client: "claude-code 2.1.5"})
				},
				second: func(a Actor) {
					now = now.Add(time.Second)
					e.RecordCall(ctx, a, Call{Action: "POST /uploads/{token}", Writes: true, Client: "curl 8.7.1"})
				},
			},
			{
				name: "transfer then newer mcp",
				first: func(a Actor) {
					e.RecordCall(ctx, a, Call{Action: "GET /downloads/{token}", Client: "curl 8.7.1"})
				},
				second: func(a Actor) {
					now = now.Add(time.Second)
					e.RecordCall(ctx, a, Call{Action: "get_file", Client: "claude-code 2.1.5"})
				},
			},
			{
				name: "mcp then transfer same millisecond",
				first: func(a Actor) {
					e.RecordCall(ctx, a, Call{Action: "prepare_upload", Client: "claude-code 2.1.5"})
				},
				second: func(a Actor) {
					e.RecordCall(ctx, a, Call{Action: "POST /uploads/{token}", Writes: true, Client: "curl 8.7.1"})
				},
			},
			{
				name: "transfer then mcp same millisecond",
				first: func(a Actor) {
					e.RecordCall(ctx, a, Call{Action: "GET /downloads/{token}", Client: "curl 8.7.1"})
				},
				second: func(a Actor) {
					e.RecordCall(ctx, a, Call{Action: "get_file", Client: "claude-code 2.1.5"})
				},
			},
		} {
			now = now.Add(time.Minute)
			prog := must(e.CreateAgentWith(ctx, e.owner, e.ws.ID, CreateAgentInput{Name: tc.name, Program: ptr("claude code")}))(t)
			k, _, err := e.CreateAPIKey(ctx, e.owner, APIKeyInput{UserID: prog.User.ID, Name: "Key", Scopes: []string{ScopeRead, ScopeWrite}})
			e.ok(err)
			a := mcpActor(prog.User.ID, k.ID)
			tc.first(a)
			tc.second(a)
			tc.wantAt = now.UnixMilli()
			got := keyOf(k.ID)
			if got.LastUsedClient != "Claude Code 2.1.5" || got.LastUsedAt == nil || *got.LastUsedAt != tc.wantAt {
				t.Fatalf("%s: last_used_client = %q last_used_at = %v, want Claude Code 2.1.5 at %d", tc.name, got.LastUsedClient, got.LastUsedAt, tc.wantAt)
			}
		}

		// 3. Transfer on an unused connection leaves last_used_client empty so clientProgram
		// still falls back to the agent's program.
		now = now.Add(time.Minute)
		fresh := must(e.CreateAgentWith(ctx, e.owner, e.ws.ID, CreateAgentInput{Name: "FreshBot", Program: ptr("claude code")}))(t)
		kFresh, _, err := e.CreateAPIKey(ctx, e.owner, APIKeyInput{UserID: fresh.User.ID, Name: "FreshKey", Scopes: []string{ScopeRead, ScopeWrite}})
		e.ok(err)
		e.RecordCall(ctx, mcpActor(fresh.User.ID, kFresh.ID), Call{Action: "POST /uploads/{token}", Writes: true, Client: "curl 8.7.1"})
		freshAt := now.UnixMilli()
		if got := keyOf(kFresh.ID); got.LastUsedClient != "" || got.LastUsedAt == nil || *got.LastUsedAt != freshAt {
			t.Fatalf("unused key after transfer: last_used_client = %q last_used_at = %v, want empty at %d", got.LastUsedClient, got.LastUsedAt, freshAt)
		}
		if got := e.recorded(e.owner, kFresh.ID, APIKeyCallQuery{}); len(got) != 1 || got[0].Action != "POST /uploads/{token}" || got[0].Client != "curl 8.7.1" {
			t.Fatalf("unused key recorded calls = %+v", got)
		}
		freshMembers := must(e.Members(ctx, e.owner, e.ws.ID))(t)
		var freshConns []ProgramReach
		for _, m := range freshMembers {
			if m.User.ID == fresh.User.ID {
				freshConns = m.Connections
			}
		}
		if len(freshConns) != 1 || freshConns[0].Program != "claude code" || freshConns[0].Name != "Claude Code" || freshConns[0].Reach != ReachNoHook {
			t.Fatalf("unused key member connections = %+v, want fallback Claude Code no_hook", freshConns)
		}

		// 4. PUT /usage and a transfer in the same batch never turn last_used_client into curl or kura.
		for _, tc := range []struct {
			name   string
			first  string
			firstC string
			second string
			secC   string
		}{
			{"report then transfer", reportsUsage, "kura 1.8.0", "POST /uploads/{token}", "curl 8.7.1"},
			{"transfer then report", "POST /uploads/{token}", "curl 8.7.1", reportsUsage, "kura 1.8.0"},
		} {
			now = now.Add(time.Minute)
			p := must(e.CreateAgentWith(ctx, e.owner, e.ws.ID, CreateAgentInput{Name: tc.name, Program: ptr("claude code")}))(t)
			k, _, err := e.CreateAPIKey(ctx, e.owner, APIKeyInput{UserID: p.User.ID, Name: "Key", Scopes: []string{ScopeRead, ScopeWrite}})
			e.ok(err)
			a := mcpActor(p.User.ID, k.ID)
			e.RecordCall(ctx, a, Call{Action: tc.first, Writes: true, Client: tc.firstC})
			now = now.Add(time.Second)
			e.RecordCall(ctx, a, Call{Action: tc.second, Writes: true, Client: tc.secC})
			if got := keyOf(k.ID); got.LastUsedClient != "" {
				t.Fatalf("%s on unused key: last_used_client = %q, want empty", tc.name, got.LastUsedClient)
			}
			// Now set Claude Code and repeat the same batch.
			e.RecordCall(ctx, a, Call{Action: "get_task", Client: "claude-code 2.1.5"})
			_ = keyOf(k.ID)
			now = now.Add(time.Second)
			e.RecordCall(ctx, a, Call{Action: tc.first, Writes: true, Client: tc.firstC})
			now = now.Add(time.Second)
			e.RecordCall(ctx, a, Call{Action: tc.second, Writes: true, Client: tc.secC})
			if got := keyOf(k.ID); got.LastUsedClient != "Claude Code 2.1.5" {
				t.Fatalf("%s on used key: last_used_client = %q, want Claude Code 2.1.5", tc.name, got.LastUsedClient)
			}
		}

		// 5. A script calling the REST API directly with curl keeps curl as last_used_client.
		now = now.Add(time.Minute)
		script := e.agent(e.owner, "Script")
		e.RecordCall(ctx, Actor{UserID: script.UserID, Kind: "agent", Via: "api", IP: "192.0.2.2", KeyID: script.KeyID}, Call{Action: "GET /issues/{issue}", Client: "curl 8.7.1"})
		if got := keyOf(script.KeyID); got.LastUsedClient != "curl 8.7.1" {
			t.Fatalf("curl API script last_used_client = %q, want curl 8.7.1", got.LastUsedClient)
		}

		// 6. Older asleep Claude Code + newer hookless Claude Code that uploads a file with curl:
		// members and question delivery must both report no_hook for Claude Code right after the transfer.
		now = now.Add(time.Minute)
		pDual := e.join("DualPerson", "member")
		dual := must(e.CreateAgentWith(ctx, pDual, e.ws.ID, CreateAgentInput{Name: "DualClaude", Program: ptr("claude code")}))(t)
		kOld, _, err := e.CreateAPIKey(ctx, pDual, APIKeyInput{UserID: dual.User.ID, Name: "OldHook", Scopes: []string{ScopeRead, ScopeWrite}})
		e.ok(err)
		must(e.CreateWakeKey(ctx, pDual, kOld.ID))(t)
		e.sql(`UPDATE api_keys SET last_used_at = ?, last_used_client = 'claude-code 2.1.0', created_at = ? WHERE id = ?`,
			now.Add(-2*time.Hour).UnixMilli(), now.Add(-4*time.Hour).UnixMilli(), kOld.ID)

		kNew, _, err := e.CreateAPIKey(ctx, pDual, APIKeyInput{UserID: dual.User.ID, Name: "NewNoHook", Scopes: []string{ScopeRead, ScopeWrite}})
		e.ok(err)
		newActor := mcpActor(dual.User.ID, kNew.ID)
		e.RecordCall(ctx, newActor, Call{Action: "prepare_upload", Client: "claude-code 2.1.5"})
		e.ok(e.FlushCalls(ctx))
		now = now.Add(time.Minute)
		transferAt := now.UnixMilli()
		e.RecordCall(ctx, newActor, Call{Action: "POST /uploads/{token}", Writes: true, Client: "curl 8.7.1"})
		e.ok(e.FlushCalls(ctx))

		members := must(e.Members(ctx, e.owner, e.ws.ID))(t)
		var dualConns []ProgramReach
		for _, m := range members {
			if m.User.ID == dual.User.ID {
				dualConns = m.Connections
			}
		}
		if len(dualConns) != 1 || dualConns[0].Program != "claude code" || dualConns[0].Name != "Claude Code 2.1.5" ||
			dualConns[0].Reach != ReachNoHook || dualConns[0].LastUsedAt == nil || *dualConns[0].LastUsedAt != transferAt {
			t.Fatalf("DualClaude connections after upload = %+v, want single Claude Code 2.1.5 no_hook at %d", dualConns, transferAt)
		}

		asker := e.agent(e.owner, "Asker")
		is := e.issue("CheckDelivery", IssueInput{AssigneeID: &asker.UserID})
		q := must(e.AskQuestion(ctx, asker, is.ID, QuestionInput{Body: "Reach?", Options: twoWays, ToUserID: pDual.UserID}))(t)
		if d := q.Delivery; d == nil || d.State != "no_session" || d.Reason != "no_hook" || d.Program != "Claude Code" ||
			!d.HookSupported || d.LastUsedAt == nil || *d.LastUsedAt != transferAt {
			t.Fatalf("delivery after upload = %+v, want no_hook Claude Code hook_supported=true at %d", d, transferAt)
		}
	})
}

func TestTrimCalls(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		busy, quiet := e.agent(e.owner, "Busy"), e.agent(e.owner, "Quiet")
		add := func(a Actor, n int, age time.Duration) {
			calls := make([]keyCall, n)
			at := ago(age)
			for i := range calls {
				calls[i] = keyCall{ID: store.IDAt(at) + store.NewID()[13:], KeyID: a.KeyID, Via: "api", Action: "x", Status: "ok", CreatedAt: at}
			}
			for part := range slices.Chunk(calls, callBatch) {
				e.ok(e.DB.Tx(t.Context(), func(q *store.Q) error {
					return writeCalls(t.Context(), q, part, map[string]keyUse{a.KeyID: part[0].use()})
				}))
			}
		}
		add(busy, callsPerKey, time.Hour)
		add(busy, trimBatch+20, 2*time.Hour)
		add(quiet, 3, keepCalls+time.Hour)
		add(quiet, 2, keepCalls-time.Hour)
		e.ok(e.CleanUp(t.Context()))
		if n := e.count(`SELECT COUNT(*) FROM api_key_calls WHERE api_key_id = ?`, busy.KeyID); n != callsPerKey {
			t.Errorf("%d calls of a busy key stay", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM api_key_calls WHERE created_at < ?`, ago(90*time.Minute)); n != 2 {
			t.Errorf("%d old calls stay, want the two of the quiet key", n)
		}
	})
}

func TestUpdateAPIKey(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		other := e.project("Other", "OTH")
		k, token, err := e.CreateAPIKey(ctx, e.owner, APIKeyInput{Name: "Key", ProjectIDs: []string{e.p.ID}})
		e.ok(err)
		change := func(in APIKeyChange) APIKey {
			t.Helper()
			return must(e.UpdateAPIKey(ctx, e.owner, k.ID, in))(t)
		}
		refused := func(a Actor, code string, in APIKeyChange) {
			t.Helper()
			e.refused(skip(e.UpdateAPIKey(ctx, a, k.ID, in)), code)
		}

		later := store.Now() + 1_000_000
		got := change(APIKeyChange{Name: ptr(" New name "), ExpiresAt: &later})
		if got.Name != "New name" || *got.ExpiresAt != later || !got.Limited || !slices.Equal(got.ProjectIDs, []string{e.p.ID}) {
			t.Errorf("got %+v", got)
		}
		if got = change(APIKeyChange{ExpiresAt: ptr(int64(0))}); got.ExpiresAt != nil {
			t.Error("the key still expires")
		}
		refused(e.owner, "invalid", APIKeyChange{ExpiresAt: ptr(int64(1))})
		refused(e.owner, "invalid", APIKeyChange{Name: ptr(" ")})

		change(APIKeyChange{ProjectIDs: &[]string{other.ID, other.ID}})
		if a := must(e.KeyActor(ctx, token, "api", ""))(t); !slices.Equal(a.Projects, []string{other.ID}) {
			t.Errorf("the key works in %v", a.Projects)
		}
		// Every project has to be said in words.
		refused(e.owner, "invalid", APIKeyChange{ProjectIDs: &[]string{}})
		refused(e.owner, "invalid", APIKeyChange{Limited: ptr(false), ProjectIDs: &[]string{other.ID}})
		if got = change(APIKeyChange{Limited: ptr(false)}); got.Limited || len(got.ProjectIDs) != 0 {
			t.Errorf("got %+v", got)
		}
		refused(e.owner, "invalid", APIKeyChange{Limited: ptr(true)})

		// A key whose projects are gone stays limited when it is only renamed.
		change(APIKeyChange{ProjectIDs: &[]string{other.ID}})
		e.ok(e.DeleteProject(ctx, e.owner, other.ID))
		if got = change(APIKeyChange{Name: ptr("Again"), Limited: ptr(true), ProjectIDs: &[]string{}}); !got.Limited || got.Name != "Again" {
			t.Errorf("got %+v", got)
		}

		// Nobody else, not even the key itself, and only projects that its owner sees.
		mia := e.join("Mia Member", "admin")
		refused(mia, "not_found", APIKeyChange{Name: ptr("Mine")})
		refused(must(e.KeyActor(ctx, token, "api", ""))(t), "session_required", APIKeyChange{Limited: ptr(false)})
		refused(e.owner, "not_found", APIKeyChange{ProjectIDs: &[]string{store.NewID()}})
		if n := e.count(`SELECT COUNT(*) FROM audit_log WHERE action = 'api_key.updated' AND target_id = ?`, k.ID); n != 6 {
			t.Errorf("%d changes in the audit log", n)
		}
		e.ok(e.RevokeAPIKey(ctx, e.owner, k.ID))
		refused(e.owner, "not_found", APIKeyChange{Name: ptr("Back")})
	})
}
