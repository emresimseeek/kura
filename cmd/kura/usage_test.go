package main

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const claimed = "../../internal/usage/testdata/codex/thread.jsonl"

func hookOf(path string) string {
	return `{"hook_event_name":"Stop","session_id":"thread-1","transcript_path":"` + path + `"}`
}

func TestUsageCommand(t *testing.T) {
	asked, status := 0, http.StatusOK
	kura := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked++
		w.WriteHeader(status)
		_, _ = io.WriteString(w, `{"saved":1,"refused":["00000000-0000-4000-8000-000000000002"],"detail":"No\nway."}`)
	}))
	defer kura.Close()
	tests := []struct {
		name, args, in string
		url            string
		status         int
		// out is in standard output, and err in the one line on standard error. Empty is nothing.
		out, err string
		asked    int
	}{
		{"nothing said", "", "", kura.URL, 200, "", "claude-code, codex, gemini-cli, opencode", 0},
		{"unknown program", "other", "{}", kura.URL, 200, "", `unknown program "other"`, 0},
		{"too much said", "codex now", "{}", kura.URL, 200, "", `without "now"`, 0},
		{"no session", "opencode", "{}", kura.URL, 200, "", "opencode SESSION", 0},
		{"no record", "codex", "{}", kura.URL, 200, "", "names no record", 0},
		{"unknown record", "codex", hookOf("usage.go"), kura.URL, 200, "", "does not know", 0},
		{"no address", "codex", hookOf(claimed), "", 200, "", "set KURA_URL", 0},
		{"only shown", "codex --dry-run", hookOf(claimed), "", 200, "none, not sent", "", 0},
		{"sent, one refused", "codex", hookOf(claimed), kura.URL, 200, "", "1 of 2 runs", 1},
		{"not taken", "codex", hookOf(claimed), kura.URL, 403, "", "403 Forbidden No way.", 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			asked, status = 0, tt.status
			t.Setenv("KURA_URL", tt.url)
			t.Setenv("KURA_API_KEY", "secret-key")
			var out, errs bytes.Buffer
			usageCommand(t.Context(), strings.Fields(tt.args), strings.NewReader(tt.in), &out, &errs)
			if (tt.out == "") != (out.Len() == 0) || !strings.Contains(out.String(), tt.out) {
				t.Errorf("standard output %q, want %q", out.String(), tt.out)
			}
			lines := strings.Count(errs.String(), "\n")
			if tt.err == "" && errs.Len() > 0 || tt.err != "" && (lines != 1 || !strings.HasPrefix(errs.String(), "kura usage: ")) ||
				!strings.Contains(errs.String(), tt.err) || strings.Contains(errs.String(), "secret-key") {
				t.Errorf("standard error %q, want one line with %q", errs.String(), tt.err)
			}
			if asked != tt.asked {
				t.Errorf("asked Kura %d times, want %d", asked, tt.asked)
			}
		})
	}
}
