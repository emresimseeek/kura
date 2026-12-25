package program

import (
	"context"
	"os"
	"strings"
	"testing"
)

func TestClaudeStopsWhenKuraMCPUnreachable(t *testing.T) {
	withoutWallIfUnavailable(t)
	c := &ClaudeCLI{Binary: os.Args[0]}
	sess, err := c.Start(context.Background(), Spec{
		Dir:      t.TempDir(),
		JobDir:   t.TempDir(),
		Prompt:   "hi",
		MCPURL:   "http://127.0.0.1:9999/mcp",
		Key:      "kura_secret",
		Internet: InternetOff,
		Env: []string{
			"KURA_TEST_FAKE_PROGRAM=claude-stream",
			"KURA_TEST_MODE=broken-kura-mcp",
		},
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	sawNotice := false
	for ev := range sess.Events() {
		if ev.Kind == Notice && ev.Failed && ev.Title == "MCP server kura failed to connect" {
			sawNotice = true
		}
	}
	res := sess.Wait()
	if !sawNotice {
		t.Fatalf("expected failed notice for kura MCP server")
	}
	if res.Outcome != Failed || !strings.Contains(res.Detail, "Kura tools were not reachable") {
		t.Fatalf("expected failed kura MCP outcome, got outcome=%q detail=%q", res.Outcome, res.Detail)
	}
}
