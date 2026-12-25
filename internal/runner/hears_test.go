package runner

import (
	"fmt"
	"strings"
	"testing"

	"github.com/emresimseeek/kura/internal/runner/program"
)

func TestUnpushedWorktreesSnapshotCappedAndSorted(t *testing.T) {
	r, err := New(Options{
		Dir: t.TempDir(),
		Config: Config{
			ServerURL: "https://example.com",
			Token:     "kura_runner_test_token_123456",
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	for i := 0; i < 60; i++ {
		key := fmt.Sprintf("KUR-%02d", 60-i)
		r.worktrees[key] = worktreeRecord{
			IssueKey:       key,
			UnpushedReason: "unpushed commits",
			UnpushedBytes:  int64(i * 100),
		}
	}
	r.worktrees["CLEAN-1"] = worktreeRecord{IssueKey: "CLEAN-1"}

	got := r.unpushedWorktreesSnapshot()
	if len(got) != maxUnpushedWorktrees {
		t.Fatalf("expected cap %d, got %d", maxUnpushedWorktrees, len(got))
	}
	if got[0].IssueKey != "KUR-01" || got[len(got)-1].IssueKey != "KUR-50" {
		t.Fatalf("unexpected sort order: first=%s last=%s", got[0].IssueKey, got[len(got)-1].IssueKey)
	}
}

func TestMarkProgramSignedOutClearsCachedTrue(t *testing.T) {
	r, err := New(Options{
		Dir: t.TempDir(),
		Config: Config{
			ServerURL: "https://example.com",
			Token:     "kura_runner_test_token_123456",
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	r.programStatuses[program.ClaudeCode] = program.Status{Version: "2.1.0", SignedIn: true}
	r.markProgramSignedOut(program.ClaudeCode, "token expired")
	st := r.programStatusesSnapshot()[program.ClaudeCode]
	if st.SignedIn || st.Detail != "token expired" {
		t.Fatalf("expected SignedIn=false after markProgramSignedOut, got %+v", st)
	}
}

func TestScrubRunnerTokenRedactsOAuthToken(t *testing.T) {
	const tok = "sk-ant-oat01-super-secret-value"
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", tok)
	r, err := New(Options{
		Dir: t.TempDir(),
		Config: Config{
			ServerURL: "https://example.com",
			Token:     "kura_runner_test_token_123456",
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	got := r.scrubRunnerToken("failed with " + tok)
	if strings.Contains(got, tok) || !strings.Contains(got, "[redacted]") {
		t.Fatalf("oauth token was not redacted: %q", got)
	}
}
