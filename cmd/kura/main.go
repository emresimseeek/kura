// Command kura is the Kura server and its administration tool.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"runtime/debug"
	"sync"
	"syscall"
	"time"
	// The image and Windows have no time zones of their own.
	_ "time/tzdata"

	"github.com/emresimseeek/kura/internal/api"
	"github.com/emresimseeek/kura/internal/config"
	"github.com/emresimseeek/kura/internal/jobs"
	"github.com/emresimseeek/kura/internal/mcp"
	"github.com/emresimseeek/kura/internal/service"
	"github.com/emresimseeek/kura/internal/store"
	"github.com/emresimseeek/kura/web"
)

// version is set by the release build.
var version = ""

const helpText = `Kura is an issue tracker and wiki.

Usage: kura [command]

  serve                             run the server (default)
  migrate                           update the database and exit
  user create [--admin] EMAIL NAME  add an account
  user reset-password EMAIL         set a new password
  user disable-2fa EMAIL            turn two-factor sign-in off
  backup ARCHIVE                    write the database and files to one archive
  backup --to s3                    send the archive to the bucket for backups
  backup --list                     list the archives in that bucket
  backup --check ARCHIVE            read an archive back and tell if it is good
  backup --check --from s3 NAME     the same with an archive in the bucket
  restore [--new-key] ARCHIVE       fill an empty installation from a backup
  restore --from s3 NAME            the same with an archive in the bucket
  files copy --to s3|disk           copy all files to or from the S3 bucket
  health                            check that the server answers
  mcp                               serve MCP over stdio for a remote server
  runner                            run paired agent jobs on this machine
  runner pair [--name N] URL CODE   pair this machine with a Kura server
  runner install [--version V] P    install or update one agent program
  runner autostart on|off|status    start kura runner when you sign in
  runner status                     show pairing, disk use and program sign-ins
  build-worker                      run the isolated build worker container
  build-proxy                       run the build network allowlist proxy
  build-mcp                         serve local build MCP tools over stdio
  update [--check] [--version V]    update kura from a signed release
  update --auto on|off | --undo     toggle automatic updates or restore kura.old
  autoupdate next|health|report|script  manage host-driven server updates
  version                           print the version

Settings are read from the environment, see the documentation.
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdin, os.Stdout); err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, "kura:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, in io.Reader, out io.Writer) error {
	command := "serve"
	if len(args) > 0 {
		command, args = args[0], args[1:]
	}
	switch command {
	case "serve":
		return serve(ctx)
	case "migrate":
		s, err := open(ctx)
		if err != nil {
			return err
		}
		defer s.DB.Close()
		fmt.Fprintln(out, "The database is up to date.")
		return nil
	case "user":
		return userCommand(ctx, args, in, out)
	case "backup":
		return backupCommand(ctx, args, out)
	case "restore":
		return restoreCommand(ctx, args, out)
	case "files":
		return filesCommand(ctx, args, out)
	case "health":
		return healthCommand(ctx)
	case "mcp":
		return mcpCommand(ctx)
	case "runner":
		return runnerCommand(ctx, args, out)
	case "build-worker":
		return buildWorkerCommand(ctx)
	case "build-proxy":
		return buildProxyCommand(ctx)
	case "build-exec":
		return buildExecCommand(args)
	case "build-mcp":
		return buildMCPCommand(ctx)
	case "usage":
		// Deprecated no-op until 3.0 so old hooks never fail or disturb programs.
		return nil
	case "update":
		return updateCommand(ctx, args, out)
	case "autoupdate":
		return autoUpdateCommand(ctx, args, out)
	case "version", "--version":
		fmt.Fprintln(out, "kura", versionName())
		return nil
	case "help", "--help", "-h":
		fmt.Fprint(out, helpText)
		return nil
	}
	return fmt.Errorf("unknown command %q, see kura help", command)
}

func versionName() string {
	if version != "" {
		return version
	}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	return "dev"
}

// open connects and applies migrations. The caller closes the database.
func open(ctx context.Context) (*service.Service, error) {
	s, err := connect(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.DB.Migrate(ctx); err != nil {
		s.DB.Close()
		return nil, err
	}
	return s, nil
}

// connect reads the settings and opens the database as it is.
func connect(ctx context.Context) (*service.Service, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, err
	}
	db, err := store.Open(ctx, cfg.DatabaseURL, cfg.DataDir)
	if err != nil {
		return nil, err
	}
	s, err := service.New(db, cfg, slog.New(slog.NewTextHandler(os.Stderr, nil)), versionName())
	if err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func serve(ctx context.Context) error {
	stopMemoryLimit := startMemoryLimit()
	defer stopMemoryLimit()
	s, err := open(ctx)
	if err != nil {
		return err
	}
	defer s.DB.Close()
	if err := s.CheckFiles(ctx, 30*time.Second); err != nil {
		return fmt.Errorf("the file storage does not work: %w", err)
	}
	s.RemoveTempFiles()
	s.Log = slog.New(s.SelfErrorHandler(s.Log.Handler()))
	s.SetReady()

	handler := api.New(s, web.Files())
	handler.Mux.Handle("/mcp", mcp.Handler(s, api.ActorOf))
	server := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute,
		ErrorLog: slog.NewLogLogger(s.Log.Handler(), slog.LevelWarn),
	}
	// Nothing may start when the address is taken, perhaps by another Kura on
	// the same data.
	listener, err := net.Listen("tcp", s.Cfg.Addr)
	if err != nil {
		return err
	}
	defer lastCalls(s)
	// Background work must end before the database closes.
	work, stopWork := context.WithCancel(ctx)
	var running sync.WaitGroup
	defer running.Wait()
	defer stopWork()
	running.Go(func() { jobs.Run(work, s) })

	failed := make(chan error, 1)
	go func() { failed <- server.Serve(listener) }()
	s.Log.Info("Kura is running", "url", s.Cfg.BaseURL, "address", s.Cfg.Addr, "database", s.DB.Dialect, "version", s.Version)

	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}
	s.Log.Info("stopping")
	handler.Shutdown()
	timeout, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := server.Shutdown(timeout); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	handler.Goodbye()
	return nil
}

// lastCalls writes the calls of API keys that still wait when the server stops.
func lastCalls(s *service.Service) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.FlushCalls(ctx); err != nil {
		s.Log.Warn("the last calls of API keys were not recorded", "err", err)
	}
}
