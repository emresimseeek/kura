package mcp

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/emresimseeek/kura/internal/service"
)

func TestShortLinkTool(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		c := connect(t, w.Service, w.owner, service.APIKeyInput{Scopes: []string{"read", "write"}})
		byKey, ok := c.call("short_link", map[string]any{"path": "NOVA-1"})
		if !ok {
			t.Fatalf("short_link by key failed: %s", byKey)
		}
		byPath, ok := c.call("short_link", map[string]any{"path": "/i/" + w.args["task_id"].(string)})
		if !ok {
			t.Fatalf("short_link by path failed: %s", byPath)
		}
		if byKey != byPath {
			t.Errorf("short_link key vs path differ: %s vs %s", byKey, byPath)
		}
		var content []struct {
			Text string `json:"text"`
		}
		must(0, json.Unmarshal([]byte(byKey), &content))(t)
		var out service.ShortLink
		must(0, json.Unmarshal([]byte(content[0].Text), &out))(t)
		if !strings.HasPrefix(out.URL, "http://kura.test/s/") || len(out.Code) != 7 {
			t.Errorf("unexpected short_link output: %+v", out)
		}

		pageID := w.args["page_id"].(string)
		byPageID, ok := c.call("short_link", map[string]any{"path": pageID})
		if !ok {
			t.Fatalf("short_link by page ID failed: %s", byPageID)
		}
		byPagePath, ok := c.call("short_link", map[string]any{"path": "/p/" + pageID})
		if !ok {
			t.Fatalf("short_link by page path failed: %s", byPagePath)
		}
		if byPageID != byPagePath {
			t.Errorf("short_link page ID vs path differ: %s vs %s", byPageID, byPagePath)
		}
		if text, ok := c.call("short_link", map[string]any{"path": "https://evil.example"}); ok || !strings.Contains(text, "invalid") {
			t.Errorf("foreign URL: ok=%v text=%s", ok, text)
		}
	})
}
