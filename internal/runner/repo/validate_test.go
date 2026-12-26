package repo

import (
	"errors"
	"strings"
	"testing"
)

func TestValidateJobBranchAny(t *testing.T) {
	t.Parallel()
	ok := []struct {
		branch, key string
		former      []string
	}{
		{"kura/kur-1", "KUR-1", nil},
		{"kura/kur-1-2", "KUR-1", nil},
		{"kura/kur-1-12", "KUR-1", nil},
		{"kura/old-12", "NEW-12", []string{"OLD"}},
		{"kura/old-12-3", "NEW-12", []string{"OLD"}},
	}
	for _, tc := range ok {
		if err := ValidateJobBranchAny(tc.branch, tc.key, "main", tc.former); err != nil {
			t.Errorf("ValidateJobBranchAny(%q, %q, %v) unexpected error: %v", tc.branch, tc.key, tc.former, err)
		}
	}
	bad := []struct {
		branch, key string
		former      []string
	}{
		{"kura/kur-1-0", "KUR-1", nil},
		{"kura/kur-1-1", "KUR-1", nil},
		{"kura/kur-1-02", "KUR-1", nil},
		{"kura/kur-1-foo", "KUR-1", nil},
		{"kura/kur-2", "KUR-1", nil},
		{"kura/other-12", "NEW-12", []string{"OLD"}},
		{"kura/old-99", "NEW-12", []string{"OLD"}},
	}
	for _, tc := range bad {
		if err := ValidateJobBranchAny(tc.branch, tc.key, "main", tc.former); err == nil {
			t.Errorf("ValidateJobBranchAny(%q, %q, %v) succeeded, want error", tc.branch, tc.key, tc.former)
		}
	}
}

func TestValidateJobBranchForNeutralAndWorktreeKey(t *testing.T) {
	t.Parallel()
	id := "01a2af9e-b3c4-79d5-8a0c-b8d2a90b8ad8"
	otherID := "01a2af9e-b3c4-79d5-8a0c-112233445566"
	base := NeutralJobBranch(id)
	if base != "kura/b8d2a90b8ad8" {
		t.Fatalf("unexpected neutral branch: %q", base)
	}
	for _, br := range []string{base, base + "-2", base + "-12", "kura/nova-12", "kura/nova-12-2", "kura/old-12"} {
		if err := ValidateJobBranchFor(br, id, "NOVA-12", "main", []string{"OLD"}); err != nil {
			t.Errorf("ValidateJobBranchFor(%q) unexpected error: %v", br, err)
		}
	}
	for _, br := range []string{"main", base + "-0", base + "-1", base + "-02", base + "-foo", NeutralJobBranch(otherID), "feat/invented", "kura/nova-13"} {
		if err := ValidateJobBranchFor(br, id, "NOVA-12", "main", []string{"OLD"}); !errors.Is(err, ErrInvalidName) {
			t.Errorf("ValidateJobBranchFor(%q) = %v, want ErrInvalidName", br, err)
		}
	}
	// Without issueID, neutral branch names must be rejected.
	if err := ValidateJobBranchFor(base, "", "NOVA-12", "main", nil); err == nil {
		t.Fatalf("expected neutral branch without issueID to be refused")
	}
	// Fresh retry on a neutral branch gets its own worktree folder.
	wt1 := WorktreeKey("NOVA-12", id, base, nil, false)
	wt2 := WorktreeKey("NOVA-12", id, base+"-2", nil, false)
	if wt1 == wt2 || !strings.HasSuffix(wt2, "-2") {
		t.Fatalf("expected distinct worktree folders for fresh retry: %q vs %q", wt1, wt2)
	}
	// Short issue ID still produces a 12-character neutral suffix.
	if short := NeutralJobBranch("iss-1"); len(strings.TrimPrefix(short, "kura/")) != 12 {
		t.Fatalf("expected 12-char neutral suffix for short ID, got %q", short)
	}
}

func TestPublicTextStripsProjectKeys(t *testing.T) {
	t.Parallel()
	former := []string{"OLD"}
	// Agent writes no Commit:, PR-Title:, or PR-Body: while issue title/desc hold present and former keys.
	msg := FormatCommitMessageFor("Done.", "NOVA-12", "NOVA-12: Support UTF-8 and SHA-256 (OLD-9)", former, true, nil, nil)
	if msg != "Support UTF-8 and SHA-256" {
		t.Fatalf("unexpected public commit message: %q", msg)
	}
	if empty := FormatCommitMessageFor("Commit: NOVA-12", "NOVA-12", "[OLD-4]", former, true, nil, nil); empty != NeutralCommitMessage {
		t.Fatalf("expected neutral commit message, got %q", empty)
	}
	if priv := FormatCommitMessageFor("Commit: NOVA-12 fix UTF-8", "NOVA-12", "Title", former, false, nil, nil); priv != "NOVA-12 fix UTF-8" {
		t.Fatalf("private commit message changed: %q", priv)
	}
	title := CleanPRTitleFor("", "NOVA-12 - Fix UTF-8 for OLD-3", "NOVA-12", former, true, nil, nil)
	if title != "Fix UTF-8 for" && title != "Fix UTF-8" {
		t.Fatalf("unexpected public PR title: %q", title)
	}
	if strings.Contains(title, "NOVA") || strings.Contains(title, "OLD") || !strings.Contains(title, "UTF-8") {
		t.Fatalf("public PR title key/word mismatch: %q", title)
	}
	if empty := CleanPRTitleFor("NOVA-12", "OLD-7", "NOVA-12", former, true, nil, nil); empty != NeutralPRTitle {
		t.Fatalf("expected neutral PR title, got %q", empty)
	}
	body := FormatFallbackPRBodyFor("NOVA-12", "NOVA-12 Fix UTF-8", "Replaces OLD-3 using SHA-256 on kura/nova-12-2.", former, false, true, nil, nil)
	for _, banned := range []string{"NOVA-12", "OLD-3", "kura/nova-12"} {
		if strings.Contains(body, banned) {
			t.Fatalf("public fallback PR body leaked %q: %q", banned, body)
		}
	}
	for _, keep := range []string{"UTF-8", "SHA-256"} {
		if !strings.Contains(body, keep) {
			t.Fatalf("public fallback PR body dropped %q: %q", keep, body)
		}
	}
	if mm := MergeCommitMessage("kura/nova-12", true, "NOVA-12", former, true); mm != NeutralMergeMessage {
		t.Fatalf("expected neutral merge message for old key branch, got %q", mm)
	}
	if mm := MergeCommitMessage("main", false, "NOVA-12", former, true); mm != "Merge main" {
		t.Fatalf("expected clean default-branch merge message, got %q", mm)
	}
	if mm := MergeCommitMessage("", false, "NOVA-12", former, true); mm != NeutralMergeMessage {
		t.Fatalf("expected neutral empty merge message in public repo, got %q", mm)
	}
	if mm := MergeCommitMessage("", false, "NOVA-12", former, false); mm != "NOVA-12 merge" {
		t.Fatalf("private empty merge message changed: %q", mm)
	}
	if privBody := FormatFallbackPRBodyFor("NOVA-12", "NOVA-12 Fix", "Refs OLD-3", former, false, false, nil, nil); !strings.Contains(privBody, "NOVA-12") || !strings.Contains(privBody, "OLD-3") {
		t.Fatalf("private fallback PR body changed: %q", privBody)
	}
	if cleaned := CleanPRBodyFor("Line 1 NOVA-12\n  Indented OLD-5 UTF-8\n\n\nNext", "NOVA-12", former, true, nil, nil); strings.Contains(cleaned, "NOVA-12") || strings.Contains(cleaned, "OLD-5") || !strings.Contains(cleaned, "  Indented UTF-8") {
		t.Fatalf("unexpected cleaned public PR body: %q", cleaned)
	}
}
