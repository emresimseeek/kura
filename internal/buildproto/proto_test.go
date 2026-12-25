package buildproto

import (
	"bytes"
	"strings"
	"testing"
)

func TestValidateWorkKey(t *testing.T) {
	for _, ok := range []string{"KUR-140", "abc_1.2", "A"} {
		if err := ValidateWorkKey(ok); err != nil {
			t.Errorf("expected %q valid: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "../etc", "a/b", "a..b", ".hidden", "-flag", strings.Repeat("a", 65)} {
		if err := ValidateWorkKey(bad); err == nil {
			t.Errorf("expected %q invalid", bad)
		}
	}
}

func TestValidateProjectID(t *testing.T) {
	for _, ok := range []string{"01951234-5678-7abc-8def-0123456789ab", "proj_a", "A1"} {
		if err := ValidateProjectID(ok); err != nil {
			t.Errorf("expected %q valid: %v", ok, err)
		}
	}
	for _, bad := range []string{"", ".", "..", "a.b", "a/b", "a\\b", ".hidden", "-flag", "a b", strings.Repeat("a", 65)} {
		if err := ValidateProjectID(bad); err == nil {
			t.Errorf("expected %q invalid", bad)
		}
	}
}

func TestIsSafeRelPathAndSymlink(t *testing.T) {
	for _, ok := range []string{"a.go", "dir/sub/file.txt", ".gitignore", "packages/web/package.json"} {
		if !IsSafeRelPath(ok) {
			t.Errorf("expected %q safe", ok)
		}
	}
	for _, bad := range []string{
		"", "/etc/passwd", "../a", "a/../b", "a//b", "./a", "a\\",
		".git", ".git/config", "sub/.GIT/HEAD", "sub/.git\u200c/x", "sub/git~1/config",
		"a\x00b", "a\nb",
	} {
		if IsSafeRelPath(bad) {
			t.Errorf("expected %q unsafe", bad)
		}
	}
	if err := ValidateSymlinkTarget("a/link", "../b/file"); err != nil {
		t.Errorf("expected relative in-tree symlink valid: %v", err)
	}
	for _, tc := range [][2]string{
		{"link", "/etc/passwd"},
		{"link", "../escape"},
		{"a/link", "../../escape"},
		{"a/link", "../.git/config"},
		{".git/link", "x"},
	} {
		if err := ValidateSymlinkTarget(tc[0], tc[1]); err == nil {
			t.Errorf("expected symlink %q -> %q rejected", tc[0], tc[1])
		}
	}
}

func TestFrameRoundTripAndCap(t *testing.T) {
	var buf bytes.Buffer
	in := WorkerMsg{Type: MsgHealth, Protocol: ProtocolVersion, OK: true, Version: "dev"}
	if err := WriteFrame(&buf, in); err != nil {
		t.Fatalf("WriteFrame: %v", err)
	}
	var out WorkerMsg
	if err := ReadFrame(&buf, &out); err != nil {
		t.Fatalf("ReadFrame: %v", err)
	}
	if out.Type != MsgHealth || !out.OK || out.Protocol != ProtocolVersion {
		t.Fatalf("unexpected frame: %+v", out)
	}
	big := WorkerMsg{Type: MsgOutput, Data: bytes.Repeat([]byte("x"), MaxFrameBytes)}
	if err := WriteFrame(&buf, big); err == nil {
		t.Fatal("expected oversized frame error")
	}
}

func TestSetupHashDeterministic(t *testing.T) {
	a := SetupHash("go mod download", map[string]string{"go.sum": "111", "web/pnpm-lock.yaml": "222"})
	b := SetupHash("go mod download", map[string]string{"web/pnpm-lock.yaml": "222", "go.sum": "111"})
	c := SetupHash("go mod download", map[string]string{"go.sum": "333", "web/pnpm-lock.yaml": "222"})
	if a != b {
		t.Fatalf("hash not deterministic: %s vs %s", a, b)
	}
	if a == c {
		t.Fatal("hash did not change on lockfile change")
	}
}
