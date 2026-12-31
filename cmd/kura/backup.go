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

var (
	errBackupUsage  = errors.New("use kura backup ARCHIVE, for example kura backup kura.tar.gz, or kura backup --to s3, or kura backup --list, or kura backup --check [--from s3] ARCHIVE")
	errRestoreUsage = errors.New("use kura restore [--new-key] ARCHIVE, or kura restore [--new-key] --from s3 NAME")
)

func backupCommand(ctx context.Context, args []string, out io.Writer) error {
	flags := flag.NewFlagSet("kura backup", flag.ContinueOnError)
	flags.SetOutput(out)
	to := flags.String("to", "", "s3 sends the archive to the bucket for backups")
	list := flags.Bool("list", false, "list the archives in the bucket for backups")
	check := flags.Bool("check", false, "read an archive back and tell whether it can be restored")
	from := flags.String("from", "", "with --check, s3 reads the archive from the bucket for backups")
	if err := flags.Parse(args); err != nil {
		return err
	}
	toFile := *to == "" && !*list && !*check && *from == "" && flags.NArg() == 1
	toS3 := *to == "s3" && !*list && !*check && *from == "" && flags.NArg() == 0
	onlyList := *to == "" && *list && !*check && *from == "" && flags.NArg() == 0
	onlyCheck := *to == "" && !*list && *check && (*from == "" || *from == "s3") && flags.NArg() == 1
	if !toFile && !toS3 && !onlyList && !onlyCheck {
		return errBackupUsage
	}
	// A backup is what one makes before an update, so it must not start one.
	s, err := connect(ctx)
	if err != nil {
		return err
	}
	defer s.DB.Close()
	if onlyList {
		return listBackups(ctx, s, out)
	}
	if onlyCheck {
		return checkBackup(ctx, s, flags.Arg(0), *from == "s3", out)
	}
	var done service.BackupResult
	name := flags.Arg(0)
	if toS3 {
		name, done, err = s.BackupToS3(ctx)
	} else {
		done, err = s.Backup(ctx, name)
	}
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "Wrote %s with %d files, %.1f MB.\n", name, done.Files, float64(done.Bytes)/1e6)
	if done.Missing > 0 {
		fmt.Fprintf(out, "Warning: %d uploaded files are missing in the file storage.\n", done.Missing)
	}
	fmt.Fprintln(out, "The archive is not encrypted, so keep it private.")
	fmt.Fprintln(out, "The secret key is not part of it. Keep secret.key or KURA_SECRET_KEY in another safe place.")
	return nil
}

func checkBackup(ctx context.Context, s *service.Service, name string, inBucket bool, out io.Writer) error {
	check := s.CheckBackup
	if inBucket {
		check = s.CheckBackupInS3
	}
	c, err := check(ctx, name)
	if err != nil {
		return err
	}
	if c.MadeAt != 0 {
		fmt.Fprintf(out, "%s was made by Kura %s on %s.\n", c.Archive, c.Kura, time.UnixMilli(c.MadeAt).Format("2006-01-02 15:04"))
	}
	switch c.State {
	case "damaged":
		return fmt.Errorf("%s has a fault: %s", c.Archive, c.Error)
	case "unchecked":
		return fmt.Errorf("%s could not be checked: %s", c.Archive, c.Error)
	}
	fmt.Fprintf(out, "It was read to its end without a fault: %d issues, %d pages and %d files, the trash included.\n", c.Issues, c.Pages, c.Files)
	for _, what := range c.Skipped {
		fmt.Fprintln(out, "Not checked:", notChecked[what])
	}
	if c.OtherKey {
		fmt.Fprintln(out, "It was made with another secret key than the one of this installation. A restore needs that key.")
	}
	return nil
}

var notChecked = map[string]string{
	"load": "the dump of the database was read, but not loaded into a database.",
	"rows": "the archive does not say how many rows each table has to have. Those of Kura 1.3 and later do.",
}

func listBackups(ctx context.Context, s *service.Service, out io.Writer) error {
	list, err := s.BackupList(ctx)
	if err != nil {
		return err
	}
	if len(list) == 0 {
		fmt.Fprintf(out, "There are no backups in the bucket %s.\n", s.Cfg.BackupS3.Bucket)
	}
	for _, a := range list {
		fmt.Fprintf(out, "%s  %.1f MB\n", a.Name, float64(a.Size)/1e6)
	}
	return nil
}

func restoreCommand(ctx context.Context, args []string, out io.Writer) error {
	flags := flag.NewFlagSet("kura restore", flag.ContinueOnError)
	flags.SetOutput(out)
	newKey := flags.Bool("new-key", false, "accept a backup whose secret key is lost")
	from := flags.String("from", "", "s3 reads the archive from the bucket for backups")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 1 || (*from != "" && *from != "s3") {
		return errRestoreUsage
	}
	s, err := connect(ctx)
	if err != nil {
		return err
	}
	defer s.DB.Close()
	if *from == "s3" {
		err = s.RestoreFromS3(ctx, flags.Arg(0), *newKey)
	} else {
		err = s.Restore(ctx, flags.Arg(0), *newKey)
	}
	if errors.Is(err, service.ErrOtherKey) {
		return fmt.Errorf("%w.\nPut the old key into %s or KURA_SECRET_KEY and try again.\n"+
			"If it is lost, use --new-key: two-factor sign-in and webhooks are then switched off, and sign-in providers set up on the screen need their client secrets entered again", err, filepath.Join(s.Cfg.DataDir, "secret.key"))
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
