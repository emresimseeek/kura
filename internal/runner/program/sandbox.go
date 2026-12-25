package program

import (
	"context"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

const sandboxCheckTimeout = 5 * time.Second

// SandboxProbe is the result of running a single bubblewrap capability probe on Linux.
type SandboxProbe struct {
	OK         bool
	Detail     string
	HasSocat   bool
	Checked    bool
	NotRequire bool
}

// CheckSandbox tests once whether bubblewrap can create unprivileged user, PID,
// mount, IPC, UTS, and network namespaces with a fresh /proc mount.
func CheckSandbox(ctx context.Context) SandboxProbe {
	if runtime.GOOS != "linux" {
		return SandboxProbe{OK: true, Checked: true}
	}
	_, socatErr := exec.LookPath("socat")
	hasSocat := socatErr == nil

	bwrapPath, err := exec.LookPath("bwrap")
	if err != nil {
		return SandboxProbe{
			OK:       false,
			Detail:   "Install bubblewrap (bwrap) so agent shell commands can run inside a sandbox.",
			HasSocat: hasSocat,
			Checked:  true,
		}
	}
	probeCtx, cancel := context.WithTimeout(ctx, sandboxCheckTimeout)
	defer cancel()
	args := []string{
		"--unshare-user",
		"--unshare-pid",
		"--unshare-net",
		"--unshare-ipc",
		"--unshare-uts",
		"--ro-bind", "/", "/",
		"--dev", "/dev",
		"--proc", "/proc",
		"--tmpfs", "/tmp",
		"--die-with-parent",
		"--new-session",
		"--", "/bin/true",
	}
	_, stderr, code, runErr := runCommand(probeCtx, bwrapPath, args, baseEnv(nil), 4<<10)
	if runErr == nil && code == 0 {
		return SandboxProbe{OK: true, HasSocat: hasSocat, Checked: true}
	}
	return SandboxProbe{
		OK:       false,
		Detail:   classifySandboxFailure(stderr, runErr),
		HasSocat: hasSocat,
		Checked:  true,
	}
}

func classifySandboxFailure(stderr string, runErr error) string {
	msg := stderr
	if strings.TrimSpace(msg) == "" && runErr != nil {
		msg = runErr.Error()
	}
	low := strings.ToLower(msg)
	switch {
	case strings.Contains(low, "can't mount proc"):
		return "Sandbox cannot mount /proc inside this container; use runner/seccomp-bwrap.json (and runner/apparmor-kura-runner on Ubuntu 24.04+) and note Docker's masked /proc requires unmasking system paths."
	case strings.Contains(low, "no permissions to create a new namespace"),
		strings.Contains(low, "unshare user ns"),
		strings.Contains(low, "setting up uid map"),
		strings.Contains(low, "rtm_newaddr"),
		strings.Contains(low, "operation not permitted"),
		strings.Contains(low, "permission denied"):
		return "Sandbox cannot create unprivileged user namespaces; apply runner/seccomp-bwrap.json (and runner/apparmor-kura-runner on Ubuntu 24.04+)."
	default:
		line := sanitizeLine(firstLine(msg), 120)
		if line == "" {
			line = "unknown error"
		}
		return "Sandbox check failed (" + line + "); apply runner/seccomp-bwrap.json (and runner/apparmor-kura-runner on Ubuntu 24.04+)."
	}
}

// ApplySandbox sets SandboxOK and SandboxDetail on st for the named program.
func ApplySandbox(name string, st *Status, probe SandboxProbe) {
	if st == nil || !probe.Checked || st.Version == "" {
		return
	}
	if name == OpenCode {
		ok := true
		st.SandboxOK = &ok
		if runtime.GOOS == "linux" {
			st.SandboxDetail = "No shell sandbox; the container isolates commands."
		} else {
			st.SandboxDetail = ""
		}
		return
	}
	if runtime.GOOS == "linux" && name == ClaudeCode && probe.OK && !probe.HasSocat {
		ok := false
		st.SandboxOK = &ok
		st.SandboxDetail = "Install socat so Claude Code's sandbox network proxy can run."
		return
	}
	ok := probe.OK
	st.SandboxOK = &ok
	if !ok {
		st.SandboxDetail = probe.Detail
	} else {
		st.SandboxDetail = ""
	}
}
