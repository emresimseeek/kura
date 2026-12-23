package mcp

import (
	"encoding/json"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/emresimseeek/kura/internal/service"
)

func TestPrepareUploadThroughTools(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		ctx := t.Context()
		c := connect(t, w.Service, w.owner, service.APIKeyInput{Scopes: []string{"read", "write"}})
		res := must(c.CallTool(ctx, &sdk.CallToolParams{Name: "prepare_upload", Arguments: map[string]any{
			"task_id": "NOVA-1", "name": "shot.png", "size": 5,
		}}))(t)
		if res.IsError {
			raw, _ := json.Marshal(res.Content)
			t.Fatalf("prepare_upload: %s", raw)
		}
		raw := res.Content[0].(*sdk.TextContent).Text
		var out struct {
			UploadURL string `json:"upload_url"`
			ExpiresAt string `json:"expires_at"`
			Method    string `json:"method"`
			Next      string `json:"next"`
		}
		if err := json.Unmarshal([]byte(raw), &out); err != nil {
			t.Fatalf("prepare_upload answers %s: %v", raw, err)
		}
		if !strings.HasPrefix(out.UploadURL, "http://kura.test/api/v1/uploads/") || out.ExpiresAt == "" || out.Method != "POST" ||
			!strings.Contains(out.Next, "curl -sS --fail-with-body --data-binary \"@FILE\" '"+out.UploadURL+"'") || !strings.Contains(out.Next, "markdown") {
			t.Errorf("prepare_upload answers %+v", out)
		}
		token := out.UploadURL[strings.LastIndex(out.UploadURL, "/")+1:]
		f := must(w.UploadFile(ctx, token, "192.0.2.20", 5, strings.NewReader("hello")))(t)
		if f.Name != "shot.png" || f.Markdown() != "![shot.png]("+f.URL+")" {
			t.Errorf("the upload is %+v, markdown %s", f, f.Markdown())
		}

		read := connect(t, w.Service, w.owner, service.APIKeyInput{Scopes: []string{"read"}})
		if text, ok := read.call("prepare_upload", map[string]any{"task_id": "NOVA-1", "name": "a.txt", "size": 1}); ok || !strings.Contains(text, "forbidden") {
			t.Errorf("a read key: %s", text)
		}
		if text, ok := c.call("prepare_upload", map[string]any{"task_id": "NOVA-1", "page_id": w.args["page_id"], "name": "a.txt", "size": 1}); ok || !strings.Contains(text, "not both") {
			t.Errorf("both targets: %s", text)
		}
		if text, ok := c.call("prepare_upload", map[string]any{"task_id": "NOVA-1", "name": "a.txt", "size": 0}); ok || !strings.Contains(text, "more than 0") {
			t.Errorf("size zero: %s", text)
		}
		if text, ok := c.call("prepare_upload", map[string]any{"task_id": "NOVA-1", "name": "a.txt", "size": w.Cfg.MaxUploadBytes + 1}); ok || !strings.Contains(text, "too_large") {
			t.Errorf("too large: %s", text)
		}
	})
}
