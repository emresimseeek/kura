package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"runtime"
	"time"

	"github.com/emresimseeek/kura/internal/runner"
	"github.com/emresimseeek/kura/internal/runner/program"
	"github.com/emresimseeek/kura/internal/update"
)

// runnerPrograms holds the adapters built into this binary.
var runnerPrograms = map[string]program.Program{
	program.ClaudeCode:  &program.ClaudeCLI{},
	program.Codex:       &program.CodexCLI{},
	program.Antigravity: &program.AntigravityCLI{},
	program.OpenCode:    &program.OpenCodeCLI{},
}

var errRunnerUsage = errors.New("use kura runner, kura runner pair [--name NAME] ADDRESS CODE, kura runner install [--version VER] [--dir DIR] PROGRAM, kura runner autostart on|off|status, or kura runner status")

func runnerCommand(ctx context.Context, args []string, out io.Writer) error {
	if len(args) > 0 && args[0] == "install" {
		return runRunnerInstall(ctx, args[1:], out)
	}
	dir, err := runner.DefaultDir()
	if err != nil {
		return err
	}
	if len(args) == 0 {
		return runRunnerLoop(ctx, dir)
	}
	switch args[0] {
	case "pair":
		return runRunnerPair(ctx, dir, args[1:], out)
	case "status":
		return runRunnerStatus(ctx, dir, args[1:], out)
	case "autostart":
		return runRunnerAutostart(ctx, dir, args[1:], out)
	default:
		return errRunnerUsage
	}
}

func runRunnerAutostart(ctx context.Context, dir string, args []string, out io.Writer) error {
	if len(args) != 1 {
		return errRunnerUsage
	}
	cfg, err := runner.DefaultAutostartConfig(dir)
	if err != nil {
		return err
	}
	switch args[0] {
	case "on":
		art, err := runner.EnableAutostart(ctx, cfg)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "Autostart enabled (%s): %s\n", art.Kind, art.Path)
		fmt.Fprintln(out, art.Content)
		if art.ExtraNote != "" {
			fmt.Fprintln(out, art.ExtraNote)
		}
		return nil
	case "off":
		art, err := runner.DisableAutostart(ctx, cfg)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "Autostart disabled (%s): %s\n", art.Kind, art.Path)
		return nil
	case "status":
		st, err := runner.InspectAutostart(ctx, cfg)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "Autostart: %s (%s)\n", st.Path, st.Detail)
		if st.Content != "" {
			fmt.Fprintln(out, st.Content)
		}
		if st.ExtraNote != "" {
			fmt.Fprintln(out, st.ExtraNote)
		}
		return nil
	default:
		return errRunnerUsage
	}
}

func runRunnerInstall(ctx context.Context, args []string, out io.Writer) error {
	flags := flag.NewFlagSet("kura runner install", flag.ContinueOnError)
	flags.SetOutput(out)
	ver := flags.String("version", "", "exact version to install (defaults to current)")
	binDir := flags.String("dir", "", "target binary directory (defaults to ~/.local/bin)")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 1 {
		return errRunnerUsage
	}
	res, err := runner.Install(ctx, runner.InstallOptions{
		Program: flags.Arg(0),
		Version: *ver,
		BinDir:  *binDir,
		Out:     out,
	})
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "Installed %s %s to %s.\nVerified: %s.\n", res.Program, res.Version, res.Path, res.Verified)
	if res.Note != "" {
		fmt.Fprintf(out, "Note: %s.\n", res.Note)
	}
	return nil
}

func runRunnerPair(ctx context.Context, dir string, args []string, out io.Writer) error {
	flags := flag.NewFlagSet("kura runner pair", flag.ContinueOnError)
	flags.SetOutput(out)
	name := flags.String("name", "", "name for this runner (defaults to hostname)")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 2 {
		return errRunnerUsage
	}
	cfg, err := runner.Pair(ctx, dir, flags.Arg(0), flags.Arg(1), *name, versionName())
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "Paired runner %q with %s.\nConfig saved to %s.\n", cfg.Name, cfg.ServerURL, runner.ConfigPath(dir))
	if note := program.NoOuterWallNotice(runtime.GOOS); note != "" {
		fmt.Fprintln(out, note)
	}
	return nil
}

func runRunnerStatus(ctx context.Context, dir string, args []string, out io.Writer) error {
	if len(args) != 0 {
		return errRunnerUsage
	}
	checkCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	rep := runner.Inspect(checkCtx, dir, runnerPrograms)

	fmt.Fprintf(out, "Folder: %s\n", rep.Dir)
	switch {
	case rep.Paired:
		fmt.Fprintf(out, "Paired: yes (%s as %q)\n", rep.ServerURL, rep.RunnerName)
	case rep.ConfigError != "":
		fmt.Fprintf(out, "Paired: error (%s)\n", rep.ConfigError)
	default:
		fmt.Fprintln(out, "Paired: no")
	}
	if rep.ProxyBlocked != "" {
		fmt.Fprintf(out, "Status: stopped (%s)\n", rep.ProxyBlocked)
	}
	fmt.Fprintf(out, "Runner disk: %s / %d GB\n", formatDiskSize(rep.DiskUsed), rep.DiskLimitGB)
	if rep.BuildReady {
		fmt.Fprintf(out, "Builds disk: %s / %d GB\n", formatDiskSize(rep.BuildDiskUsed), rep.BuildDiskLimitGB)
	} else {
		fmt.Fprintf(out, "Builds disk: unavailable (limit %d GB)\n", rep.BuildDiskLimitGB)
	}
	if rep.DiskTotal > 0 || rep.DiskFree > 0 {
		fmt.Fprintf(out, "Free space: %s / min %s\n", formatDiskSize(int64(rep.DiskFree)), formatDiskSize(int64(rep.MinFreeBytes)))
	}
	if next, due := update.PendingRestart("", versionName()); due {
		fmt.Fprintf(out, "Update: kura %s installed; restart runner to use it\n", next)
	}
	if note := program.NoOuterWallNotice(runtime.GOOS); note != "" {
		fmt.Fprintln(out, note)
	}

	if len(rep.Programs) == 0 {
		fmt.Fprintln(out, "Programs: none built into this version")
		return nil
	}
	fmt.Fprintln(out, "Programs:")
	for _, p := range rep.Programs {
		switch {
		case p.Err != "":
			fmt.Fprintf(out, "  %s: error (%s)\n", p.Name, p.Err)
		case p.Status.Version == "":
			if p.Status.Detail != "" && p.Status.Detail != "claude is not installed" && p.Status.Detail != "codex is not installed" && p.Status.Detail != "agy is not installed" && p.Status.Detail != "opencode is not installed" {
				fmt.Fprintf(out, "  %s: unavailable (%s)\n", p.Name, p.Status.Detail)
			} else {
				fmt.Fprintf(out, "  %s: not installed\n", p.Name)
			}
		case p.Status.SignedIn:
			fmt.Fprintf(out, "  %s: %s, signed in%s\n", p.Name, p.Status.Version, formatSandboxStatus(p.Status))
		default:
			if p.Status.Detail != "" {
				fmt.Fprintf(out, "  %s: %s, signed out (%s)%s\n", p.Name, p.Status.Version, p.Status.Detail, formatSandboxStatus(p.Status))
			} else {
				fmt.Fprintf(out, "  %s: %s, signed out%s\n", p.Name, p.Status.Version, formatSandboxStatus(p.Status))
			}
		}
	}
	return nil
}

func formatDiskSize(bytes int64) string {
	if bytes >= 1<<30 {
		return fmt.Sprintf("%.1f GB", float64(bytes)/(1<<30))
	}
	return fmt.Sprintf("%.1f MB", float64(bytes)/(1<<20))
}

func formatSandboxStatus(st program.Status) string {
	if st.SandboxOK == nil {
		return ""
	}
	if *st.SandboxOK {
		if st.SandboxDetail != "" {
			return ", sandbox: ok (" + st.SandboxDetail + ")"
		}
		return ", sandbox: ok"
	}
	if st.SandboxDetail != "" {
		return ", sandbox: unavailable (" + st.SandboxDetail + ")"
	}
	return ", sandbox: unavailable"
}

func runRunnerLoop(ctx context.Context, dir string) error {
	ver := versionName()
	update.ConfirmRunning("", ver, "")
	cfg, err := runner.LoadConfig(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return errors.New("not paired yet, run kura runner pair ADDRESS CODE")
		}
		return err
	}
	r, err := runner.New(runner.Options{
		Dir:      dir,
		Config:   cfg,
		Version:  ver,
		Programs: runnerPrograms,
		Log:      slog.New(slog.NewTextHandler(os.Stderr, nil)),
		CheckUpdate: func(serverURL, curVer string) {
			update.MaybeSpawnAutoUpdate(update.AutoCheckOptions{
				RunningVersion: curVer,
				ServerURL:      serverURL,
			})
		},
		CheckRestart: func(curVer string) (string, bool) {
			return update.PendingRestart("", curVer)
		},
		VerifyBinary: func(ctx context.Context, wantVer string) bool {
			exe, err := update.ResolveExecutable("")
			if err != nil {
				return false
			}
			got, err := update.ProbeVersion(ctx, exe)
			return err == nil && got == wantVer
		},
	})
	if err != nil {
		return err
	}
	return r.Run(ctx)
}
