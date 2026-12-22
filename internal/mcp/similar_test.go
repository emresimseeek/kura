package mcp

import (
	"strings"
	"testing"

	"github.com/emresimseeek/kura/internal/service"
)

// A task that somebody else has written already is named, and finished as a duplicate in one call.
func TestDuplicatesThroughTools(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		c := connect(t, w.Service, w.owner, service.APIKeyInput{Scopes: []string{"read", "write"}})
		use := func(name string, args map[string]any, want, not string) {
			t.Helper()
			text, ok := c.call(name, args)
			text = strings.ReplaceAll(text, `\"`, `"`)
			if !ok || !strings.Contains(text, want) || strings.Contains(text, not) {
				t.Errorf("%s says %s, want %s and not %s", name, text, want, not)
			}
		}
		use("create_task", map[string]any{"project": "NOVA", "title": "Dark theme for the board"}, `"key":"NOVA-3"`, `"similar"`)
		use("create_task", map[string]any{"project": "NOVA", "title": "Board: dark theme"}, `"key":"NOVA-3","title":"Dark theme for the board","status":"Todo"}]`, `NOVA-4,`)
		use("create_task", map[string]any{"project": "NOVA", "title": "Board: dark theme for lanes", "parent": "NOVA-3", "type": "Subtask"}, "Compare with NOVA-4.", "Compare with NOVA-3")
		use("create_task_relation", map[string]any{"task_id": "NOVA-4", "relation": "duplicates", "target_task_id": "NOVA-3"}, `"relation":"duplicates","task":{`, `"category":"done"`)
		use("get_task", map[string]any{"task_id": "NOVA-4"}, `"category":"done"`, `"resolved_at":""`)
	})
}
