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
