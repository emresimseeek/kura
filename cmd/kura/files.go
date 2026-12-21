package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"

	"github.com/emresimseeek/kura/internal/config"
	"github.com/emresimseeek/kura/internal/files"
)

var errFilesUsage = errors.New("use kura files copy --to s3, or kura files copy --to disk")

// filesCommand moves an installation between the data folder and a bucket. It
// needs no database, so the server can keep running.
func filesCommand(ctx context.Context, args []string, out io.Writer) error {
	if len(args) == 0 || args[0] != "copy" {
		return errFilesUsage
	}
	flags := flag.NewFlagSet("kura files copy", flag.ContinueOnError)
	flags.SetOutput(out)
	target := flags.String("to", "", "s3 or disk")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if flags.NArg() != 0 || (*target != "s3" && *target != "disk") {
		return errFilesUsage
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	if !cfg.S3.Enabled() {
		return errors.New("set the KURA_S3_ settings of the bucket first")
	}
	from := files.New(cfg.FilesDir())
	to, err := files.NewS3(cfg.FilesDir(), files.S3(cfg.S3))
	if err != nil {
		return err
	}
	source, destination := "folder "+cfg.FilesDir(), "bucket "+cfg.S3.Bucket
	if *target == "disk" {
		from, to, source, destination = to, from, destination, source
	}
	if err := to.Check(ctx); err != nil {
		return err
	}
	fmt.Fprintf(out, "Copying from the %s to the %s.\n", source, destination)
	done, err := files.Copy(ctx, from, to)
	fmt.Fprintf(out, "Copied %d files, %.1f MB. %d were there already.\n", done.Copied, float64(done.Bytes)/1e6, done.Present)
	for _, sha := range done.Damaged {
		fmt.Fprintf(out, "Not copied, the content is damaged: %s\n", sha)
	}
	if err != nil {
		return fmt.Errorf("not all files were copied, run the command again: %w", err)
	}
	if len(done.Damaged) > 0 {
		return fmt.Errorf("%d damaged files were not copied", len(done.Damaged))
	}
	fmt.Fprintf(out, "Nothing was deleted from the %s.\n", source)
	return nil
}
