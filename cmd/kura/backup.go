package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"time"

	"github.com/emresimseeek/kura/internal/config"
	"github.com/emresimseeek/kura/internal/service"
)

func backupCommand(ctx context.Context, args []string, out io.Writer) error {
	if len(args) != 1 {
		return errors.New("use kura backup ARCHIVE, for example kura backup kura.tar.gz")
	}
	// A backup is what one makes before an update, so it must not start one.
	s, err := connect(ctx)
	if err != nil {
		return err
	}
	defer s.DB.Close()
	done, err := s.Backup(ctx, args[0])
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "Wrote %s with %d files, %.1f MB.\n", args[0], done.Files, float64(done.Bytes)/1e6)
	if done.Missing > 0 {
		fmt.Fprintf(out, "Warning: %d uploaded files are missing in the file storage.\n", done.Missing)
	}
	fmt.Fprintln(out, "The secret key is not part of it. Keep secret.key or KURA_SECRET_KEY in another safe place.")
	return nil
}

func restoreCommand(ctx context.Context, args []string, out io.Writer) error {
	flags := flag.NewFlagSet("kura restore", flag.ContinueOnError)
	flags.SetOutput(out)
	newKey := flags.Bool("new-key", false, "accept a backup whose secret key is lost")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 1 {
		return errors.New("use kura restore [--new-key] ARCHIVE")
	}
	s, err := connect(ctx)
	if err != nil {
		return err
	}
	defer s.DB.Close()
	err = s.Restore(ctx, flags.Arg(0), *newKey)
	if errors.Is(err, service.ErrOtherKey) {
		return fmt.Errorf("%w.\nPut the old key into %s or KURA_SECRET_KEY and try again.\n"+
			"If it is lost, use --new-key: two-factor sign-in and webhooks are then switched off", err, filepath.Join(s.Cfg.DataDir, "secret.key"))
	}
	if err != nil {
		return err
	}
	fmt.Fprintln(out, "The backup was restored. Everybody has to sign in again.")
	return nil
}

// healthCommand asks the running server. It does not load the settings, which
// could create a secret key.
func healthCommand(ctx context.Context) error {
	host, port, err := net.SplitHostPort(config.Addr())
	if err != nil {
		return err
	}
	if ip := net.ParseIP(host); host == "" || ip != nil && ip.IsUnspecified() {
		host = "localhost"
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+net.JoinHostPort(host, port)+"/api/v1/instance", nil)
	if err != nil {
		return err
	}
	// Never through a proxy from the environment.
	client := &http.Client{Transport: &http.Transport{}}
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("the server answered %s", res.Status)
	}
	return nil
}
