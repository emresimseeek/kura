package mcp

import (
	"slices"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/emresimseeek/kura/internal/service"
)

func TestToolCallsAreRecorded(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		c := connect(t, w.Service, w.owner, service.APIKeyInput{Scopes: []string{"read", "write"}})
		key := must(w.APIKeys(t.Context(), w.owner, service.APIKeyQuery{}))(t)[0]
		must(0, w.FlushCalls(t.Context()))(t)
		key = must(w.APIKeys(t.Context(), w.owner, service.APIKeyQuery{}))(t)[0]
		if key.LastUsedAt == nil || key.LastAction != "" || key.LastUsedClient != "test" {
			t.Errorf("after connecting the key is %+v", key)
		}

		c.call("list_workspaces", nil)
		c.call("get_task", map[string]any{"task_id": "NOVA-1"})
		c.call("create_task", map[string]any{"project": "NOVA", "title": "New"})
		c.call("get_task", map[string]any{"task_id": "NOVA-999"})
		c.call("get_task", map[string]any{"wrong": "secret"})
		for _, name := range []string{"delete_task", "no_such_tool", "Secret words"} {
			_, _ = c.CallTool(t.Context(), &sdk.CallToolParams{Name: name, Arguments: map[string]any{"task_id": "NOVA-1"}})
		}
		must(0, w.FlushCalls(t.Context()))(t)

		calls := must(w.APIKeyCalls(t.Context(), w.owner, key.ID, service.APIKeyCallQuery{}))(t)
		slices.Reverse(calls)
		want := []struct {
			action, status, key string
			writes              bool
		}{
			{"list_workspaces", "ok", "", false}, {"get_task", "ok", "NOVA-1", false}, {"create_task", "ok", "NOVA-3", true},
			{"get_task", "not_found", "", false}, {"get_task", "invalid", "", false}, {"delete_task", "forbidden", "", true},
			{"no_such_tool", "not_found", "", false}, {"(unknown)", "not_found", "", false},
		}
		if len(calls) != len(want) {
			t.Fatalf("%d calls instead of %d: %+v", len(calls), len(want), calls)
		}
		for i, got := range calls {
			if x := want[i]; got.Action != x.action || got.Status != x.status || got.Key != x.key || got.Writes != x.writes || got.Client != "test" || got.Via != "mcp" {
				t.Errorf("call %d is %+v, want %+v", i, got, x)
			}
		}
	})
}
