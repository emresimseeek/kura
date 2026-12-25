package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/emresimseeek/kura/internal/runner"
	"github.com/emresimseeek/kura/internal/update"
)

func updateCommand(ctx context.Context, args []string, out io.Writer) error {
	flags := flag.NewFlagSet("kura update", flag.ContinueOnError)
	flags.SetOutput(out)
	checkOnly := flags.Bool("check", false, "check whether an update is available without installing")
	ver := flags.String("version", "", "install an exact release version (same major as server when configured)")
	autoMode := flags.String("auto", "", "turn automatic updates on or off")
	undo := flags.Bool("undo", false, "restore kura.old and pause automatic updates until a newer version")
	autoRun := flags.Bool("auto-run", false, "")
	serverFlag := flags.String("server", "", "")
	serverVerFlag := flags.String("server-version", "", "")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("use kura update [--check] [--version V] [--auto on|off] [--undo]")
	}

	if *autoMode != "" {
		if *checkOnly || *ver != "" || *undo || *autoRun {
			return errors.New("--auto cannot be combined with other options")
		}
		var enabled bool
		switch strings.ToLower(strings.TrimSpace(*autoMode)) {
		case "on", "true", "1", "yes":
			enabled = true
		case "off", "false", "0", "no":
			enabled = false
		default:
			return fmt.Errorf("invalid value %q for --auto (expected on or off)", *autoMode)
		}
		if err := update.SetAuto("", enabled); err != nil {
			return err
		}
		if enabled {
			fmt.Fprintln(out, "Automatic updates are on.")
		} else {
			fmt.Fprintln(out, "Automatic updates are off.")
		}
		return nil
	}

	if *undo {
		if *checkOnly || *ver != "" || *autoRun {
			return errors.New("--undo cannot be combined with other options")
		}
		res, err := update.Undo(ctx, update.Options{RunningVersion: versionName()})
		if err != nil {
			return err
		}
		fmt.Fprintln(out, res.Message)
		return nil
	}

	serverURL := strings.TrimSpace(*serverFlag)
	if serverURL == "" {
		serverURL = configuredServerURL()
	}

	opts := update.Options{
		RunningVersion:   versionName(),
		ServerURL:        serverURL,
		ServerVersion:    strings.TrimSpace(*serverVerFlag),
		RequestedVersion: strings.TrimSpace(*ver),
		Auto:             *autoRun,
	}

	if *autoRun {
		if *checkOnly || *ver != "" {
			return errors.New("--auto-run cannot be combined with --check or --version")
		}
		_, err := update.Apply(ctx, opts)
		return err
	}

	if *checkOnly {
		res, err := update.Check(ctx, opts)
		if err != nil {
			return err
		}
		fmt.Fprintln(out, res.Message)
		return nil
	}

	res, err := update.Apply(ctx, opts)
	if err != nil {
		return err
	}
	fmt.Fprintln(out, res.Message)
	return nil
}

// configuredServerURL returns KURA_URL if set, or the paired runner's server URL.
// It never returns or exposes API keys or runner tokens.
func configuredServerURL() string {
	if u := strings.TrimSpace(os.Getenv("KURA_URL")); u != "" {
		return u
	}
	dir, err := runner.DefaultDir()
	if err != nil {
		return ""
	}
	cfg, err := runner.LoadConfig(dir)
	if err != nil {
		return ""
	}
	return cfg.ServerURL
}
