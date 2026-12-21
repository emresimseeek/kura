package main

import (
	"context"
	"errors"
	"io"
)

func importCommand(ctx context.Context, args []string, out io.Writer) error {
	return errors.New("import is not available yet")
}
