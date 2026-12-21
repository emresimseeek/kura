package main

import (
	"context"
	"errors"
	"os"

	"github.com/emresimseeek/kura/internal/mcp"
)

// mcpCommand serves the tools over stdio for a remote Kura. Only the protocol
// may be written to standard output.
func mcpCommand(ctx context.Context) error {
	address, key := os.Getenv("KURA_URL"), os.Getenv("KURA_API_KEY")
	if address == "" || key == "" {
		return errors.New("set KURA_URL to the address of your Kura and KURA_API_KEY to an API key")
	}
	return mcp.Proxy(ctx, address, key, versionName())
}
