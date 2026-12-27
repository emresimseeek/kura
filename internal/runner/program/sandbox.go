package program

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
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
	// HostnameBlocked is true when the outer bubblewrap wall works but calling
	// sethostname inside a nested unprivileged user+UTS namespace is denied
	// (which prevents Antigravity's run_command sandbox from starting).
	HostnameBlocked bool
}

// CheckSandbox tests once on Linux whether the outer bubblewrap wall we actually use
// works (user/PID/IPC namespaces, --tmpfs hiding, /tmp, --info-fd, /dev, /proc, and
// a nested bubblewrap matching the programs' own sandboxes).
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
			Detail:   "Install bubblewrap (bwrap) so agent programs can run inside a sandbox.",
			HasSocat: hasSocat,
			Checked:  true,
		}
	}
	probeDir, err := os.MkdirTemp("", "kura-bwrap-probe-*")
	if err != nil {
		return SandboxProbe{
			OK:       false,
			Detail:   classifySandboxFailure(err.Error(), err),
			HasSocat: hasSocat,
			Checked:  true,
		}
	}
	defer os.RemoveAll(probeDir)
	secretPath := filepath.Join(probeDir, "secret")
	if err := os.WriteFile(secretPath, []byte("x"), 0o600); err != nil {
		return SandboxProbe{
			OK:       false,
			Detail:   classifySandboxFailure(err.Error(), err),
			HasSocat: hasSocat,
			Checked:  true,
		}
	}

	infoR, infoW, err := os.Pipe()
	if err != nil {
		return SandboxProbe{
			OK:       false,
			Detail:   classifySandboxFailure(err.Error(), err),
			HasSocat: hasSocat,
			Checked:  true,
		}
	}
	defer infoR.Close()

	probeCtx, cancel := context.WithTimeout(ctx, sandboxCheckTimeout)
	defer cancel()
	realProbe := evalSymlinksOrSelf(probeDir)
	realSecret := filepath.Join(realProbe, "secret")
	args := BuildWallArgs(WallConfig{
		RunnerDirs: []string{realProbe},
		InfoFD:     3,
		Command:    "/bin/sh",
		Args: []string{
			"-c",
			`test ! -e "$1" && exec "$2" --unshare-user --unshare-pid --unshare-net --unshare-ipc --unshare-uts --ro-bind / / --dev /dev --proc /proc --tmpfs /tmp --die-with-parent --new-session -- /bin/true`,
			"kura-probe",
			realSecret,
			bwrapPath,
		},
	})
	cmd := exec.CommandContext(probeCtx, bwrapPath, args...)
	cmd.Env = baseEnv(nil)
	cmd.ExtraFiles = []*os.File{infoW}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	runErr := cmd.Start()
	_ = infoW.Close()
	if runErr != nil {
		return SandboxProbe{
			OK:       false,
			Detail:   classifySandboxFailure(runErr.Error(), runErr),
			HasSocat: hasSocat,
			Checked:  true,
		}
	}
	infoPID := readBwrapChildPID(infoR)
	waitErr := cmd.Wait()
	if waitErr == nil && infoPID > 0 {
		return SandboxProbe{
			OK:              true,
			HasSocat:        hasSocat,
			Checked:         true,
			HostnameBlocked: probeUTSHostnameBlocked(ctx, bwrapPath, realProbe),
		}
	}
	msg := stderr.String()
	if strings.TrimSpace(msg) == "" && waitErr == nil && infoPID <= 0 {
		msg = "bwrap --info-fd did not return child-pid"
	}
	return SandboxProbe{
		OK:       false,
		Detail:   classifySandboxFailure(msg, waitErr),
		HasSocat: hasSocat,
		Checked:  true,
	}
}

// probeUTSHostnameBlocked checks whether sethostname works inside a nested
// unprivileged user+UTS namespace. It returns true only on a hostname/sethostname
// failure (never on timeouts or unrelated errors) so callers do not falsely warn.
func probeUTSHostnameBlocked(ctx context.Context, bwrapPath, realProbe string) bool {
	probeCtx, cancel := context.WithTimeout(ctx, sandboxCheckTimeout)
	defer cancel()
	args := BuildWallArgs(WallConfig{
		RunnerDirs: []string{realProbe},
		Command:    bwrapPath,
		Args: []string{
			"--unshare-user",
			"--unshare-pid",
			"--unshare-net",
			"--unshare-ipc",
			"--unshare-uts",
			"--hostname", "kura-probe",
			"--ro-bind", "/", "/",
			"--dev", "/dev",
			"--proc", "/proc",
			"--tmpfs", "/tmp",
			"--die-with-parent",
			"--new-session",
			"--", "/bin/true",
		},
	})
	cmd := exec.CommandContext(probeCtx, bwrapPath, args...)
	cmd.Env = baseEnv(nil)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err == nil || probeCtx.Err() != nil {
		return false
	}
	return isSetHostnameError(stderr.String())
}

// isSetHostnameError matches bubblewrap's "Can't set hostname to ..." error
// (from SETUP_SET_HOSTNAME in bubblewrap.c) and direct sethostname failures.
func isSetHostnameError(stderr string) bool {
	low := strings.ToLower(stderr)
	return strings.Contains(low, "can't set hostname") || strings.Contains(low, "sethostname")
}

func readBwrapChildPID(r *os.File) int {
	buf := make([]byte, 4096)
	var data []byte
	for len(data) < 16<<10 {
		n, err := r.Read(buf)
		if n > 0 {
			data = append(data, buf[:n]...)
		}
		if err != nil {
			break
		}
	}
	var info struct {
		ChildPID int `json:"child-pid"`
	}
	if json.Unmarshal(data, &info) != nil || info.ChildPID <= 0 {
		return 0
	}
	return info.ChildPID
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
// On Linux, all four programs fail closed when bubblewrap does not work.
func ApplySandbox(name string, st *Status, probe SandboxProbe) {
	if st == nil || !probe.Checked || st.Version == "" {
		return
	}
	if !probe.OK {
		ok := false
		st.SandboxOK = &ok
		st.SandboxDetail = probe.Detail
		return
	}
	if runtime.GOOS == "linux" && name == ClaudeCode && !probe.HasSocat {
		ok := false
		st.SandboxOK = &ok
		st.SandboxDetail = "Install socat so Claude Code's sandbox network proxy can run."
		return
	}
	ok := true
	st.SandboxOK = &ok
	if runtime.GOOS == "linux" && name == OpenCode {
		st.SandboxDetail = "No inner shell sandbox; bubblewrap hides runner and other programs' files, and the container isolates commands."
		return
	}
	if runtime.GOOS == "linux" && name == Antigravity && probe.HostnameBlocked {
		st.SandboxDetail = "Shell command sandbox unavailable (sethostname is blocked in this environment); take the new runner/seccomp-bwrap.json. Jobs note this at the start."
		return
	}
	st.SandboxDetail = ""
}

// NoOuterWallNotice returns a plain one-sentence notice when running on a
// platform without Linux's outer bubblewrap wall.
func NoOuterWallNotice(goos string) string {
	switch goos {
	case "darwin":
		return "On macOS there is no outer sandbox wall; only each program's own sandbox applies."
	case "windows":
		return "On Windows there is no outer sandbox wall; only each program's own sandbox applies."
	default:
		return ""
	}
}
