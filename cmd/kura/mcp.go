package main

import (
	"context"
	"errors"
	"net/url"
	"os"
	"strings"

	"github.com/emresimseeek/kura/internal/mcp"
	"github.com/emresimseeek/kura/internal/update"
)

// mcpCommand serves the tools over stdio for a remote Kura or external MCP server.
// Only the protocol may be written to standard output.
func mcpCommand(ctx context.Context) error {
	ver := versionName()
	update.ConfirmRunning("", ver, "")
	spawn := func(serverURL string) func(string) {
		return func(serverVer string) {
			update.MaybeSpawnAutoUpdate(update.AutoCheckOptions{
				RunningVersion: ver,
				ServerURL:      serverURL,
				ServerVersion:  serverVer,
			})
		}
	}
	if exact := os.Getenv("KURA_MCP_URL"); exact != "" {
		base := os.Getenv("KURA_URL")
		if base == "" {
			base = mcpBaseURL(exact)
		}
		return mcp.ProxyExactWithVersion(ctx, exact, os.Getenv("KURA_API_KEY"), ver, spawn(base))
	}
	address, key := os.Getenv("KURA_URL"), os.Getenv("KURA_API_KEY")
	if address == "" || key == "" {
		return errors.New("set KURA_URL to the address of your Kura and KURA_API_KEY to an API key")
	}
	return mcp.ProxyWithVersion(ctx, address, key, ver, spawn(address))
}

func mcpBaseURL(endpoint string) string {
	u, err := url.Parse(strings.TrimSpace(endpoint))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return ""
	}
	u.Path = strings.TrimSuffix(strings.TrimRight(u.Path, "/"), "/mcp")
	u.RawPath, u.RawQuery, u.Fragment = "", "", ""
	return u.String()
}
