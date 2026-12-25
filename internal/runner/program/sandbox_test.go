package program

import (
	"context"
	"os"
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
