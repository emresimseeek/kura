//go:build !windows

package runner

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

func enableAutostartOS(ctx context.Context, cfg AutostartConfig) (AutostartArtifact, error) {
	art, err := RenderAutostart(cfg)
	if err != nil {
		return art, err
	}
	if existing, err := os.ReadFile(art.Path); err == nil {
		if !isManagedAutostartContent(string(existing)) {
			return art, fmt.Errorf("refusing to overwrite %s because it was not written by kura runner autostart", art.Path)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return art, err
	}
	if err := os.MkdirAll(filepath.Dir(art.Path), 0o755); err != nil {
		return art, err
	}
	if art.Kind == "launchd" && cfg.RunnerDir != "" {
		if err := os.MkdirAll(filepath.Join(cfg.RunnerDir, "logs"), 0o700); err != nil {
			return art, err
		}
	}
	if err := writeFileAtomic(art.Path, []byte(art.Content), 0o644); err != nil {
		return art, err
	}
	switch art.Kind {
	case "systemd":
		if _, err := exec.CommandContext(ctx, "systemctl", "--user", "daemon-reload").CombinedOutput(); err != nil {
			return art, fmt.Errorf("wrote %s, but systemctl --user daemon-reload failed: %w", art.Path, err)
		}
		if out, err := exec.CommandContext(ctx, "systemctl", "--user", "enable", "--now", systemdUnitName).CombinedOutput(); err != nil {
			return art, fmt.Errorf("wrote %s, but systemctl --user enable --now failed: %s", art.Path, singleLine(string(out), 200))
		}
	case "launchd":
		domain := "gui/" + strconv.Itoa(os.Getuid())
		// Ignore bootout error when the agent was not loaded yet.
		_, _ = exec.CommandContext(ctx, "launchctl", "bootout", domain, art.Path).CombinedOutput()
		if out, err := exec.CommandContext(ctx, "launchctl", "bootstrap", domain, art.Path).CombinedOutput(); err != nil {
			return art, fmt.Errorf("wrote %s, but launchctl bootstrap failed: %s", art.Path, singleLine(string(out), 200))
		}
	}
	return art, nil
}

func disableAutostartOS(ctx context.Context, cfg AutostartConfig) (AutostartArtifact, error) {
	art, err := RenderAutostart(cfg)
	if err != nil {
		return art, err
	}
	existing, err := os.ReadFile(art.Path)
	if errors.Is(err, os.ErrNotExist) {
		return art, nil
	}
	if err != nil {
		return art, err
	}
	if !isManagedAutostartContent(string(existing)) {
		return art, fmt.Errorf("refusing to remove %s because it was not written by kura runner autostart", art.Path)
	}
	switch art.Kind {
	case "systemd":
		_, _ = exec.CommandContext(ctx, "systemctl", "--user", "disable", "--now", systemdUnitName).CombinedOutput()
	case "launchd":
		domain := "gui/" + strconv.Itoa(os.Getuid())
		_, _ = exec.CommandContext(ctx, "launchctl", "bootout", domain, art.Path).CombinedOutput()
	}
	if err := os.Remove(art.Path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return art, err
	}
	if art.Kind == "systemd" {
		_, _ = exec.CommandContext(ctx, "systemctl", "--user", "daemon-reload").CombinedOutput()
	}
	return art, nil
}

func inspectAutostartOS(ctx context.Context, cfg AutostartConfig) (AutostartStatus, error) {
	art, err := RenderAutostart(cfg)
	if err != nil {
		return AutostartStatus{}, err
	}
	st := AutostartStatus{
		Path:      art.Path,
		ExtraNote: art.ExtraNote,
	}
	raw, err := os.ReadFile(art.Path)
	if errors.Is(err, os.ErrNotExist) {
		st.Detail = "not installed"
		return st, nil
	}
	if err != nil {
		return st, err
	}
	st.Installed = true
	st.Content = string(raw)
	st.Managed = isManagedAutostartContent(st.Content)
	if !st.Managed {
		st.Detail = "installed, not managed by kura runner autostart"
		return st, nil
	}
	switch art.Kind {
	case "systemd":
		out, err := exec.CommandContext(ctx, "systemctl", "--user", "is-active", systemdUnitName).Output()
		state := strings.TrimSpace(string(out))
		st.Running = err == nil && state == "active"
		if state == "" {
			state = "inactive"
		}
		st.Detail = state
	case "launchd":
		target := "gui/" + strconv.Itoa(os.Getuid()) + "/" + launchAgentName
		err := exec.CommandContext(ctx, "launchctl", "print", target).Run()
		st.Running = err == nil
		if st.Running {
			st.Detail = "loaded"
		} else {
			st.Detail = "installed, not loaded"
		}
	}
	return st, nil
}
