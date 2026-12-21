package main

import (
	"context"
	"errors"
	"io"
)

func backupCommand(ctx context.Context, args []string, out io.Writer) error {
	return errors.New("backup is not available yet")
}
