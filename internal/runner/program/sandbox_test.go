package program

import (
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
