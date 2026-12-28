package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/emresimseeek/kura/internal/api"
	"github.com/emresimseeek/kura/internal/config"
	"github.com/emresimseeek/kura/internal/update"
)

const autoUpdateTempBackupName = ".kura-autoupdate.tar.gz"

func autoUpdateCommand(ctx context.Context, args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New("use kura autoupdate next|health|report|clean-backup|script")
	}
	switch args[0] {
	case "next":
		return autoUpdateNext(ctx, args[1:], out)
	case "health":
		return autoUpdateHealth(ctx, args[1:], out)
	case "report":
		return autoUpdateReport(ctx, args[1:], out)
	case "clean-backup":
		return autoUpdateCleanBackup(args[1:], out)
	case "script":
		return autoUpdateScript(ctx, args[1:], out, update.Options{})
	default:
		return fmt.Errorf("unknown autoupdate subcommand %q (expected next, health, report, clean-backup, or script)", args[0])
	}
}

func autoUpdateNext(ctx context.Context, args []string, out io.Writer) error {
	flags := flag.NewFlagSet("kura autoupdate next", flag.ContinueOnError)
	flags.SetOutput(out)
	layout := flags.String("layout", "auto", "auto, blue-green or single")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("use kura autoupdate next [--layout auto|blue-green|single]")
	}
	s, err := connect(ctx)
	if err != nil {
		return err
	}
	defer s.DB.Close()
	dec, err := s.AutoUpdateNext(ctx, time.Now(), *layout, update.Options{})
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(dec)
}

func autoUpdateHealth(ctx context.Context, args []string, out io.Writer) error {
	if len(args) != 0 {
		return errors.New("kura autoupdate health takes no arguments")
	}
	host, port, err := net.SplitHostPort(config.Addr())
	if err != nil {
		return err
	}
	if ip := net.ParseIP(host); host == "" || (ip != nil && ip.IsUnspecified()) {
		if ip != nil && ip.To4() == nil {
			host = "::1"
		} else {
			host = "127.0.0.1"
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+net.JoinHostPort(host, port)+"/_internal/autoupdate/health", nil)
	if err != nil {
		return err
	}
	// Never go through an HTTP proxy from the environment.
	client := &http.Client{Transport: &http.Transport{}}
	res, err := client.Do(req)
	if err != nil {
		_ = json.NewEncoder(out).Encode(struct {
			Ready         bool   `json:"ready"`
			WindowSeconds int    `json:"window_seconds"`
			Errors        int64  `json:"errors"`
			Total         int64  `json:"total"`
			Error         string `json:"error"`
		}{Ready: false, WindowSeconds: api.HealthWindowSeconds, Error: err.Error()})
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		msg := fmt.Sprintf("health endpoint answered %s", res.Status)
		_ = json.NewEncoder(out).Encode(struct {
			Ready         bool   `json:"ready"`
			WindowSeconds int    `json:"window_seconds"`
			Errors        int64  `json:"errors"`
			Total         int64  `json:"total"`
			Error         string `json:"error"`
		}{Ready: false, WindowSeconds: api.HealthWindowSeconds, Error: msg})
		return errors.New(msg)
	}
	var st api.HealthStatus
	if err := json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&st); err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(st)
}

func autoUpdateReport(ctx context.Context, args []string, out io.Writer) error {
	flags := flag.NewFlagSet("kura autoupdate report", flag.ContinueOnError)
	flags.SetOutput(out)
	state := flags.String("state", "", "started, installed, rolled-back or failed")
	ver := flags.String("version", "", "release version (e.g. 2.4.2)")
	detail := flags.String("detail", "", "short explanation")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *state == "" || *ver == "" {
		return errors.New("use kura autoupdate report --state started|installed|rolled-back|failed --version V [--detail TEXT]")
	}
	s, err := connect(ctx)
	if err != nil {
		return err
	}
	defer s.DB.Close()
	if err := s.RecordAutoUpdateReport(ctx, time.Now(), *state, *ver, *detail); err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(struct {
		OK bool `json:"ok"`
	}{OK: true})
}

func autoUpdateCleanBackup(args []string, out io.Writer) error {
	if len(args) != 0 {
		return errors.New("kura autoupdate clean-backup takes no arguments")
	}
	dataDir := strings.TrimSpace(os.Getenv("KURA_DATA_DIR"))
	if dataDir == "" {
		dataDir = "./data"
	}
	p := filepath.Join(dataDir, autoUpdateTempBackupName)
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return json.NewEncoder(out).Encode(struct {
		OK bool `json:"ok"`
	}{OK: true})
}

func autoUpdateScript(ctx context.Context, args []string, out io.Writer, opts update.Options) error {
	flags := flag.NewFlagSet("kura autoupdate script", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	ver := flags.String("version", "", "release version (e.g. 2.5.7)")
	name := flags.String("name", "", "autoupdate.sh or changeover.sh")
	sumOnly := flags.Bool("sum", false, "print only the verified SHA-256 checksum")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *ver == "" || *name == "" {
		return errors.New("use kura autoupdate script --version V --name autoupdate.sh|changeover.sh [--sum]")
	}
	if *sumOnly {
		sum, err := update.FetchScriptSum(ctx, opts, *ver, *name)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(out, sum)
		return err
	}
	data, _, err := update.FetchScript(ctx, opts, *ver, *name)
	if err != nil {
		return err
	}
	_, err = out.Write(data)
	return err
}
