package program

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestClassifySandboxFailureAndApply(t *testing.T) {
	msgProc := classifySandboxFailure("bwrap: Can't mount proc on /proc: Operation not permitted", nil)
	if !strings.Contains(msgProc, "seccomp-bwrap.json") || !strings.Contains(msgProc, "/proc") {
		t.Fatalf("unexpected proc message: %q", msgProc)
	}
	msgNS := classifySandboxFailure("bwrap: No permissions to create a new namespace", nil)
	if !strings.Contains(msgNS, "seccomp-bwrap.json") || !strings.Contains(msgNS, "apparmor-kura-runner") {
		t.Fatalf("unexpected ns message: %q", msgNS)
	}

	failProbe := SandboxProbe{OK: false, Detail: msgNS, HasSocat: true, Checked: true}
	stClaude := Status{Version: "2.1.0", SignedIn: true}
	ApplySandbox(ClaudeCode, &stClaude, failProbe)
	if stClaude.SandboxOK == nil || *stClaude.SandboxOK || stClaude.SandboxDetail != msgNS {
		t.Fatalf("expected claude blocked by failed sandbox, got %+v", stClaude)
	}
	stCodex := Status{Version: "0.180.0", SignedIn: true}
	ApplySandbox(Codex, &stCodex, failProbe)
	if stCodex.SandboxOK == nil || *stCodex.SandboxOK {
		t.Fatalf("expected codex blocked by failed sandbox, got %+v", stCodex)
	}
	stOpenCode := Status{Version: "2.6.7", SignedIn: true}
	ApplySandbox(OpenCode, &stOpenCode, failProbe)
	if stOpenCode.SandboxOK == nil || *stOpenCode.SandboxOK || stOpenCode.SandboxDetail != msgNS {
		t.Fatalf("expected opencode blocked by failed bwrap probe, got %+v", stOpenCode)
	}
	okProbe := SandboxProbe{OK: true, HasSocat: true, Checked: true}
	ApplySandbox(OpenCode, &stOpenCode, okProbe)
	if stOpenCode.SandboxOK == nil || !*stOpenCode.SandboxOK {
		t.Fatalf("expected opencode allowed when bwrap probe succeeds, got %+v", stOpenCode)
	}
	if runtime.GOOS == "linux" {
		if !strings.Contains(stOpenCode.SandboxDetail, "bubblewrap") {
			t.Fatalf("expected updated opencode linux detail, got %q", stOpenCode.SandboxDetail)
		}
		noSocat := SandboxProbe{OK: true, HasSocat: false, Checked: true}
		stNoSocat := Status{Version: "2.1.0", SignedIn: true}
		ApplySandbox(ClaudeCode, &stNoSocat, noSocat)
		if stNoSocat.SandboxOK == nil || *stNoSocat.SandboxOK || !strings.Contains(stNoSocat.SandboxDetail, "socat") {
			t.Fatalf("expected claude blocked when socat missing on linux, got %+v", stNoSocat)
		}
	}
}

func TestChecksRefuseWhenSandboxUnavailable(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("linux-only bwrap refusal check")
	}
	ctx := WithWallProbe(context.Background(), SandboxProbe{
		OK:      false,
		Detail:  "bwrap unavailable",
		Checked: true,
	})
	for _, prog := range []Program{
		&ClaudeCLI{Binary: os.Args[0]},
		&CodexCLI{Binary: os.Args[0]},
		&AntigravityCLI{Binary: os.Args[0]},
		&OpenCodeCLI{Binary: os.Args[0]},
	} {
		st, err := prog.Check(ctx)
		if err != nil {
			t.Fatalf("%s Check error: %v", prog.Name(), err)
		}
		if st.Version != "installed" || st.SignedIn || st.Detail != "sandbox unavailable" {
			t.Fatalf("%s unexpected status when sandbox unavailable: %+v", prog.Name(), st)
		}
	}
}

func TestStartProcessWithWallRefusesWithoutBwrap(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("linux-only bwrap refusal check")
	}
	t.Setenv("PATH", t.TempDir())
	_, err := startProcessWithWall(context.Background(), os.Args[0], nil, t.TempDir(), baseEnv(nil), &WallSpec{
		Program:   ClaudeCode,
		Binary:    os.Args[0],
		CheckOnly: true,
	})
	if err == nil || !strings.Contains(err.Error(), "bwrap") {
		t.Fatalf("expected bwrap refusal error, got %v", err)
	}
}

func TestSetHostnameDetectionAndApply(t *testing.T) {
	cases := []struct {
		stderr string
		want   bool
	}{
		{"bwrap: Can't set hostname to kura-probe: Operation not permitted\n", true},
		{"sandbox setup: sethostname: operation not permitted", true},
		{"bwrap: Can't mount proc on /proc: Operation not permitted", false},
		{"bwrap: Unknown option --hostname", false},
		{"", false},
	}
	for _, tc := range cases {
		if got := isSetHostnameError(tc.stderr); got != tc.want {
			t.Fatalf("isSetHostnameError(%q) = %v, want %v", tc.stderr, got, tc.want)
		}
	}

	probe := SandboxProbe{OK: true, HasSocat: true, Checked: true, HostnameBlocked: true}
	stAgy := Status{Version: "1.6.4", SignedIn: true}
	ApplySandbox(Antigravity, &stAgy, probe)
	if stAgy.SandboxOK == nil || !*stAgy.SandboxOK {
		t.Fatalf("expected antigravity sandbox_ok to stay true when only sethostname is blocked, got %+v", stAgy)
	}
	if runtime.GOOS == "linux" && (!strings.Contains(stAgy.SandboxDetail, "sethostname") || !strings.Contains(stAgy.SandboxDetail, "runner/seccomp-bwrap.json")) {
		t.Fatalf("expected antigravity linux detail mentioning sethostname and runner/seccomp-bwrap.json, got %q", stAgy.SandboxDetail)
	}

	stCodex := Status{Version: "0.180.0", SignedIn: true}
	ApplySandbox(Codex, &stCodex, probe)
	if stCodex.SandboxOK == nil || !*stCodex.SandboxOK || stCodex.SandboxDetail != "" {
		t.Fatalf("expected codex unchanged when only sethostname is blocked, got %+v", stCodex)
	}
}

func TestProbeUTSHostnameBlocked(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("linux-only bwrap probe check")
	}
	probeDir := t.TempDir()
	writeFakeBwrap := func(t *testing.T, body string) string {
		t.Helper()
		p := filepath.Join(t.TempDir(), "bwrap")
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body), 0o700); err != nil {
			t.Fatal(err)
		}
		return p
	}

	blocked := writeFakeBwrap(t, `
saw_sep=0
saw_nested=0
saw_uts=0
saw_host=0
prev=""
for arg in "$@"; do
  if [ "$saw_sep" -eq 0 ]; then
    [ "$arg" = "--" ] && saw_sep=1
    continue
  fi
  if [ "$saw_nested" -eq 0 ]; then
    [ "$arg" = "$0" ] && saw_nested=1
    continue
  fi
  [ "$arg" = "--unshare-uts" ] && saw_uts=1
  [ "$prev" = "--hostname" ] && [ "$arg" = "kura-probe" ] && saw_host=1
  prev="$arg"
done
if [ "$saw_nested" -eq 1 ] && [ "$saw_uts" -eq 1 ] && [ "$saw_host" -eq 1 ]; then
  echo "bwrap: Can't set hostname to kura-probe: Operation not permitted" >&2
  exit 1
fi
echo "unexpected args: $*" >&2
exit 2
`)
	if !probeUTSHostnameBlocked(context.Background(), blocked, probeDir) {
		t.Fatal("expected probeUTSHostnameBlocked to return true when fake bwrap receives --unshare-uts --hostname kura-probe and fails with Can't set hostname")
	}

	allowed := writeFakeBwrap(t, "exit 0\n")
	if probeUTSHostnameBlocked(context.Background(), allowed, probeDir) {
		t.Fatal("expected probeUTSHostnameBlocked to return false on exit 0")
	}

	otherErr := writeFakeBwrap(t, "echo \"bwrap: Can't mount proc on /proc: Operation not permitted\" >&2\nexit 1\n")
	if probeUTSHostnameBlocked(context.Background(), otherErr, probeDir) {
		t.Fatal("expected probeUTSHostnameBlocked to return false on unrelated error")
	}

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if probeUTSHostnameBlocked(canceledCtx, blocked, probeDir) {
		t.Fatal("expected probeUTSHostnameBlocked to return false on canceled context")
	}
}
