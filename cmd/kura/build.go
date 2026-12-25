package main

import (
	"context"
	"log/slog"
	"os"
	"strings"

	"github.com/emresimseeek/kura/internal/buildmcp"
	"github.com/emresimseeek/kura/internal/buildproto"
	"github.com/emresimseeek/kura/internal/buildproxy"
	"github.com/emresimseeek/kura/internal/buildworker"
)

func buildWorkerCommand(ctx context.Context) error {
	dir := strings.TrimSpace(os.Getenv("KURA_BUILD_DIR"))
	if dir == "" {
		dir = "/work"
	}
	sock := strings.TrimSpace(os.Getenv("KURA_BUILD_SOCKET"))
	if sock == "" {
		sock = buildproto.DefaultWorkerSocket
	}
	w, err := buildworker.New(buildworker.Options{
		Dir:              dir,
		Socket:           sock,
		Version:          versionName(),
		Log:              slog.New(slog.NewTextHandler(os.Stderr, nil)),
		Unconfined:       strings.EqualFold(strings.TrimSpace(os.Getenv("KURA_BUILD_UNCONFINED")), "true"),
		BrowserNoSandbox: !strings.EqualFold(strings.TrimSpace(os.Getenv("KURA_BROWSER_SANDBOX")), "true"),
	})
	if err != nil {
		return err
	}
	return w.Run(ctx)
}

func buildProxyCommand(ctx context.Context) error {
	listen := strings.TrimSpace(os.Getenv("KURA_BUILD_PROXY_LISTEN"))
	if listen == "" {
		listen = buildproxy.DefaultListenAddr
	}
	ctrl := strings.TrimSpace(os.Getenv("KURA_BUILD_PROXY_CONTROL"))
	if ctrl == "" {
		ctrl = buildproxy.DefaultControlSocket
	}
	srv, err := buildproxy.New(buildproxy.Options{
		ListenAddr:    listen,
		ControlSocket: ctrl,
		Log:           slog.New(slog.NewTextHandler(os.Stderr, nil)),
	})
	if err != nil {
		return err
	}
	return srv.Run(ctx)
}

func buildExecCommand(args []string) error {
	return buildworker.ExecCommand(args)
}

func buildMCPCommand(ctx context.Context) error {
	return buildmcp.ServeEnv(ctx, versionName())
}
