package mcp

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/emresimseeek/kura/internal/service"
)

func TestReportToKuraTool(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		ctx := t.Context()
		w.Service.DB.Q().Exec(ctx, `UPDATE users SET is_admin = TRUE WHERE id = ?`, w.owner.UserID)
		w.owner.IsAdmin = true

		toolNames := func(c client) []string {
			var out []string
			for _, tool := range c.tools() {
				out = append(out, tool.Name)
			}
			return out
		}

		// Hidden while no receiving project is set.
		c := connect(t, w.Service, w.owner, service.APIKeyInput{Scopes: []string{"read", "write"}})
		if slices.Contains(toolNames(c), "report_to_kura") {
			t.Fatal("report_to_kura must not be listed before a receiving project is set")
		}

		// Enable reporting: tool appears immediately and stays within the definition size budget.
		must(w.SetSettings(ctx, w.owner, service.SettingsInput{ReportsProjectID: &w.p.ID}))(t)
		cOn := connect(t, w.Service, w.owner, service.APIKeyInput{Scopes: []string{"read", "write", "delete"}})
		tools := cOn.tools()
		var names []string
		for _, tool := range tools {
			names = append(names, tool.Name)
		}
		if !slices.Contains(names, "report_to_kura") {
			t.Fatal("report_to_kura missing once receiving project is set")
		}
		if size := len(must(json.Marshal(tools))(t)); size > 50_300 {
			t.Errorf("tool definitions with report_to_kura = %d bytes, exceeds 50300", size)
		}

		// Submit and list.
		createdText, ok := cOn.call("report_to_kura", map[string]any{"kind": "broken", "title": "Search typo", "body": "Details"})
		if !ok || !strings.Contains(createdText, `R-1`) || strings.Contains(createdText, "NOVA") {
			t.Fatalf("unexpected create response: ok=%v text=%s", ok, createdText)
		}
		listText, ok := cOn.call("report_to_kura", map[string]any{})
		if !ok || !strings.Contains(listText, `Search typo`) || !strings.Contains(listText, `received`) {
			t.Fatalf("unexpected list response: ok=%v text=%s", ok, listText)
		}

		// Read-only key can list own reports but cannot submit.
		ro := connect(t, w.Service, w.owner, service.APIKeyInput{Scopes: []string{"read"}})
		if text, ok := ro.call("report_to_kura", map[string]any{}); !ok || !strings.Contains(text, `R-1`) {
			t.Fatalf("read-only list failed: ok=%v text=%s", ok, text)
		}
		if text, ok := ro.call("report_to_kura", map[string]any{"kind": "missing", "title": "Nope"}); ok || !strings.Contains(text, "forbidden") {
			t.Fatalf("read-only create should be refused: ok=%v text=%s", ok, text)
		}

		// Disabling hides it again immediately.
		must(w.SetSettings(ctx, w.owner, service.SettingsInput{ReportsProjectID: ptr("")}))(t)
		if slices.Contains(toolNames(cOn), "report_to_kura") {
			t.Fatal("report_to_kura must disappear once receiving project is cleared")
		}
	})
}
