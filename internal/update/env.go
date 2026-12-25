package update

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// AutoCheckOptions configures the non-blocking auto-update trigger used by
// kura usage, kura mcp, and kura runner.
type AutoCheckOptions struct {
	RunningVersion string
	ServerURL      string
	ServerVersion  string
	StateDir       string
	ExePath        string

	// Optional test hooks.
	Now         func() time.Time
	InContainer func() bool
	Spawn       func(exePath string, args, env []string) error
}

// AutoDisabledEnv reports whether KURA_AUTO_UPDATE disables automatic updates.
func AutoDisabledEnv() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("KURA_AUTO_UPDATE"))) {
	case "off", "false", "0", "no":
		return true
	default:
		return false
	}
}

// InContainer reports whether the current process appears to run inside a container.
func InContainer() bool {
	for _, marker := range []string{"/.dockerenv", "/run/.containerenv"} {
		if _, err := os.Stat(marker); err == nil {
			return true
		}
	}
	if strings.TrimSpace(os.Getenv("container")) != "" {
		return true
	}
	if raw, err := os.ReadFile("/proc/1/cgroup"); err == nil {
		for _, hint := range [][]byte{
			[]byte("docker"),
			[]byte("kubepods"),
			[]byte("containerd"),
			[]byte("libpod"),
			[]byte("podman"),
			[]byte("lxc"),
		} {
			if bytes.Contains(raw, hint) {
				return true
			}
		}
	}
	return false
}

// IsPackageManagerPath reports whether exePath (or its symlink target) looks
// like an executable managed by an OS or language package manager.
func IsPackageManagerPath(exePath string) (string, bool) {
	candidates := []string{exePath}
	if resolved, err := filepath.EvalSymlinks(exePath); err == nil && resolved != exePath {
		candidates = append(candidates, resolved)
	}
	if _, err := os.Stat("/.flatpak-info"); err == nil {
		return "flatpak", true
	}
	for _, p := range candidates {
		norm := strings.ToLower(strings.ReplaceAll(filepath.Clean(p), `\`, "/"))
		switch {
		case strings.Contains(norm, "/cellar/"), strings.Contains(norm, "/homebrew/"), strings.Contains(norm, "/linuxbrew/"):
			return "homebrew", true
		case strings.Contains(norm, "/nix/store/"):
			return "nix", true
		case strings.HasPrefix(norm, "/snap/"):
			return "snap", true
		case strings.Contains(norm, "/scoop/apps/"), strings.Contains(norm, "/scoop/shims/"):
			return "scoop", true
		case strings.Contains(norm, "/microsoft/winget/"):
			return "winget", true
		case strings.Contains(norm, "/chocolatey/lib/"), strings.Contains(norm, "/chocolatey/bin/"):
			return "chocolatey", true
		case strings.Contains(norm, "/windowsapps/"):
			return "microsoft store", true
		case strings.Contains(norm, "/program files/"), strings.Contains(norm, "/program files (x86)/"):
			return "windows installer", true
		case hasUnixSystemPrefix(norm):
			return "system package manager", true
		}
	}
	return "", false
}

func hasUnixSystemPrefix(norm string) bool {
	for _, prefix := range []string{"/usr/bin/", "/usr/sbin/", "/bin/", "/sbin/", "/usr/lib/", "/usr/libexec/", "/usr/share/"} {
		if strings.HasPrefix(norm, prefix) {
			return true
		}
	}
	return false
}

// CheckWritable verifies that exePath is a regular file whose parent directory
// allows creating and replacing files as the current user.
func CheckWritable(exePath string) error {
	if exePath == "" {
		return errors.New("executable path is empty")
	}
	st, err := os.Lstat(exePath)
	if err != nil {
		return err
	}
	if st.Mode()&os.ModeSymlink != 0 || !st.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular executable file", exePath)
	}
	dir := filepath.Dir(exePath)
	tmp, err := os.CreateTemp(dir, ".kura-wtest-*")
	if err != nil {
		return fmt.Errorf("cannot write in %s: %w", dir, err)
	}
	name := tmp.Name()
	_ = tmp.Close()
	_ = os.Remove(name)
	return nil
}

// ResolveExecutable returns the absolute, symlink-resolved path to the running binary.
func ResolveExecutable(override string) (string, error) {
	exe := override
	if exe == "" {
		var err error
		exe, err = os.Executable()
		if err != nil {
			return "", err
		}
	}
	exe, err := filepath.Abs(exe)
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	return exe, nil
}

// MaybeSpawnAutoUpdate checks rate limits and local guards, records the check
// timestamp under lock, and starts a detached `kura update --auto-run` process.
// It performs no network I/O and never fails the caller. Returns true when a
// detached worker was started.
func MaybeSpawnAutoUpdate(opts AutoCheckOptions) bool {
	if AutoDisabledEnv() || IsDevBuild(opts.RunningVersion) {
		return false
	}
	if strings.TrimSpace(opts.ServerURL) == "" {
		return false
	}
	inContainer := opts.InContainer
	if inContainer == nil {
		inContainer = InContainer
	}
	if inContainer() {
		return false
	}
	rawExe := opts.ExePath
	if rawExe == "" {
		var err error
		rawExe, err = os.Executable()
		if err != nil {
			return false
		}
	}
	if _, managed := IsPackageManagerPath(rawExe); managed {
		return false
	}
	exePath, err := ResolveExecutable(rawExe)
	if err != nil {
		return false
	}
	if _, managed := IsPackageManagerPath(exePath); managed {
		return false
	}
	stateDir := opts.StateDir
	if stateDir == "" {
		stateDir, err = DefaultStateDir()
		if err != nil {
			return false
		}
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	now := nowFn()

	f, locked, err := tryLockFile(lockPath(stateDir))
	if err != nil || !locked {
		return false
	}
	st, err := LoadState(stateDir)
	if err != nil || !st.AutoEnabled() {
		unlockFile(f)
		return false
	}
	if st.LastCheckUnix > 0 {
		elapsed := now.Unix() - st.LastCheckUnix
		if elapsed >= 0 && elapsed < int64(CheckInterval.Seconds()) {
			unlockFile(f)
			return false
		}
	}
	if err := CheckWritable(exePath); err != nil {
		unlockFile(f)
		return false
	}
	st.LastCheckUnix = now.Unix()
	if err := SaveState(stateDir, st); err != nil {
		unlockFile(f)
		return false
	}
	unlockFile(f)

	args := []string{"update", "--auto-run", "--server", opts.ServerURL}
	if v := strings.TrimSpace(opts.ServerVersion); v != "" {
		args = append(args, "--server-version", v)
	}
	env := workerEnv()
	spawn := opts.Spawn
	if spawn == nil {
		spawn = spawnDetached
	}
	return spawn(exePath, args, env) == nil
}

// workerEnv passes only non-secret environment variables needed to locate state
// and make HTTPS requests. API keys and runner tokens are never forwarded.
func workerEnv() []string {
	allow := []string{
		"PATH", "HOME", "USERPROFILE", "LOCALAPPDATA", "APPDATA",
		"XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME",
		"TMPDIR", "TEMP", "TMP", "SYSTEMROOT", "WINDIR",
		"SSL_CERT_FILE", "SSL_CERT_DIR",
		"HTTPS_PROXY", "HTTP_PROXY", "NO_PROXY",
		"https_proxy", "http_proxy", "no_proxy",
		"KURA_UPDATE_STATE_DIR", "KURA_AUTO_UPDATE",
	}
	out := make([]string, 0, len(allow))
	for _, key := range allow {
		if val, ok := os.LookupEnv(key); ok {
			out = append(out, key+"="+val)
		}
	}
	return out
}

func spawnDetached(exePath string, args, env []string) error {
	cmd := exec.Command(exePath, args...)
	cmd.Env = env
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = nil
	configureDetached(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

// ProbeVersion runs binPath with the `version` subcommand and returns the
// trimmed version string (without the "kura " prefix).
func ProbeVersion(ctx context.Context, binPath string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, versionProbeTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, binPath, "version")
	cmd.Stdin = nil
	cmd.Env = workerEnv()
	var buf limitedBuffer
	buf.limit = 4096
	cmd.Stdout = &buf
	cmd.Stderr = &limitedBuffer{limit: 4096}
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("failed to start new binary: %w", err)
	}
	line := strings.TrimSpace(buf.String())
	ver, ok := strings.CutPrefix(line, "kura ")
	if !ok || strings.TrimSpace(ver) == "" {
		return "", fmt.Errorf("unexpected version output %q", line)
	}
	return strings.TrimSpace(ver), nil
}

type limitedBuffer struct {
	buf   bytes.Buffer
	limit int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if b.buf.Len() < b.limit {
		n := min(len(p), b.limit-b.buf.Len())
		b.buf.Write(p[:n])
	}
	return len(p), nil
}

func (b *limitedBuffer) String() string { return b.buf.String() }
