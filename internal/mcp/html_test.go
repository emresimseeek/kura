package mcp

import (
	"encoding/json"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/emresimseeek/kura/internal/service"
)

func TestHTMLPagesThroughTools(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		ctx := t.Context()
		c := connect(t, w.Service, w.owner, service.APIKeyInput{Scopes: []string{"read", "write"}})

		const htmlV1 = `<!doctype html><html><head><style>.x{color:red} hiddenstyle</style></head><body><h1>Dashboard</h1><script>const secret = "hiddenscript";</script><p>Summary value 42.</p></body></html>`
		prep := must(c.CallTool(ctx, &sdk.CallToolParams{Name: "prepare_upload", Arguments: map[string]any{
			"workspace": "Nova", "name": "dash.html", "size": len(htmlV1),
		}}))(t)
		var ticket struct {
			UploadURL string `json:"upload_url"`
		}
		must(0, json.Unmarshal([]byte(prep.Content[0].(*sdk.TextContent).Text), &ticket))(t)
		token := ticket.UploadURL[strings.LastIndex(ticket.UploadURL, "/")+1:]
		f := must(w.UploadFile(ctx, token, "192.0.2.30", int64(len(htmlV1)), strings.NewReader(htmlV1)))(t)

		createdRaw, ok := c.call("create_page", map[string]any{
			"project": "NOVA", "title": "Dashboard", "kind": "html", "file_id": f.ID,
		})
		if !ok {
			t.Fatalf("create_page failed: %s", createdRaw)
		}
		var created struct {
			ID   string `json:"id"`
			Kind string `json:"kind"`
		}
		// Unwrap MCP content array.
		var content []struct {
			Text string `json:"text"`
		}
		must(0, json.Unmarshal([]byte(createdRaw), &content))(t)
		must(0, json.Unmarshal([]byte(content[0].Text), &created))(t)
		if created.Kind != "html" {
			t.Fatalf("created kind = %q, want html", created.Kind)
		}

		// get_page returns extracted text, kind: "html", and source_total.
		gotRaw, ok := c.call("get_page", map[string]any{"page_id": created.ID})
		if !ok {
			t.Fatalf("get_page failed: %s", gotRaw)
		}
		var gotParts []struct {
			Text string `json:"text"`
		}
		must(0, json.Unmarshal([]byte(gotRaw), &gotParts))(t)
		gotText := gotParts[0].Text
		if !strings.Contains(gotText, `"kind":"html"`) || !strings.Contains(gotText, "Summary value 42.") ||
			strings.Contains(gotText, "hiddenscript") || strings.Contains(gotText, "hiddenstyle") {
			t.Errorf("get_page returned %s", gotText)
		}

		// Source can be read in parts.
		part1Raw, ok := c.call("get_page", map[string]any{"page_id": created.ID, "source_offset": 0, "source_limit": 40})
		var part1Parts []struct {
			Text string `json:"text"`
		}
		must(0, json.Unmarshal([]byte(part1Raw), &part1Parts))(t)
		var part1 struct {
			Source     string `json:"source"`
			NextOffset int    `json:"next_offset"`
		}
		must(0, json.Unmarshal([]byte(part1Parts[0].Text), &part1))(t)
		if !ok || part1.NextOffset != 40 || !strings.HasPrefix(part1.Source, "<!doctype html>") {
			t.Errorf("get_page source part 1 = %v %+v", ok, part1)
		}
		if text, ok := c.call("get_page", map[string]any{"page_id": created.ID, "outline": true}); ok || !strings.Contains(text, "source_offset") {
			t.Errorf("outline on HTML page = %v %s", ok, text)
		}
		if text, ok := c.call("get_page", map[string]any{"page_id": w.args["page_id"], "source_offset": 0}); ok || !strings.Contains(text, "only for HTML") {
			t.Errorf("source_offset on Markdown page = %v %s", ok, text)
		}

		// list_page_versions returns extracted text by default (never dumping raw HTML unasked).
		verRaw, ok := c.call("list_page_versions", map[string]any{"page_id": created.ID, "revision": 1})
		var verParts []struct {
			Text string `json:"text"`
		}
		must(0, json.Unmarshal([]byte(verRaw), &verParts))(t)
		if !ok || !strings.Contains(verParts[0].Text, `"kind":"html"`) || strings.Contains(verParts[0].Text, "hiddenscript") {
			t.Errorf("list_page_versions = %v %s", ok, verParts[0].Text)
		}

		// Update via prepare_upload + file_id.
		const htmlV2 = `<!doctype html><html><body><p>Updated report</p></body></html>`
		prep2 := must(c.CallTool(ctx, &sdk.CallToolParams{Name: "prepare_upload", Arguments: map[string]any{
			"page_id": created.ID, "name": "dash-v2.html", "size": len(htmlV2),
		}}))(t)
		must(0, json.Unmarshal([]byte(prep2.Content[0].(*sdk.TextContent).Text), &ticket))(t)
		token2 := ticket.UploadURL[strings.LastIndex(ticket.UploadURL, "/")+1:]
		f2 := must(w.UploadFile(ctx, token2, "192.0.2.30", int64(len(htmlV2)), strings.NewReader(htmlV2)))(t)
		if text, ok := c.call("update_page", map[string]any{"page_id": created.ID, "file_id": f2.ID, "revision": 1}); !ok {
			t.Fatalf("update_page failed: %s", text)
		}
		got2Raw, _ := c.call("get_page", map[string]any{"page_id": created.ID})
		var got2Parts []struct {
			Text string `json:"text"`
		}
		must(0, json.Unmarshal([]byte(got2Raw), &got2Parts))(t)
		if !strings.Contains(got2Parts[0].Text, "Updated report") || !strings.Contains(got2Parts[0].Text, `"revision":2`) {
			t.Errorf("after update get_page = %s", got2Parts[0].Text)
		}
	})
}
