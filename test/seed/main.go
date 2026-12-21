// Command seed fills an empty Kura with a made-up company through the public
// API described in docs/api.md.
//
//	KURA_SEED_PASSWORD=... go run ./test/seed -url http://127.0.0.1:8080
//
// Every account it creates shares one password. All data is invented.
package main

import (
	"context"
	"crypto/rand"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
)

const passwordEnv = "KURA_SEED_PASSWORD"

type options struct {
	url, adminName, adminEmail, workspace, password, loadProject string
	small                                                        bool
	extra, concurrency                                           int
	seed                                                         uint64
}

func parseOptions(args []string, stderr io.Writer) (options, error) {
	var o options
	fs := flag.NewFlagSet("seed", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&o.url, "url", "http://127.0.0.1:8080", "base URL of the Kura server")
	fs.StringVar(&o.adminName, "admin-name", "Nerissa Vell", "name of the first account")
	fs.StringVar(&o.adminEmail, "admin-email", "nerissa.vell@example.com", "email of the first account")
	fs.StringVar(&o.workspace, "workspace", "Tarnwick Goods", "workspace name")
	fs.BoolVar(&o.small, "small", false, "create a small data set for tests")
	fs.IntVar(&o.extra, "issues", 0, "add `N` plain issues to one project for load checks")
	fs.StringVar(&o.loadProject, "load-project", "OPS", "project key that receives the -issues")
	fs.IntVar(&o.concurrency, "concurrency", 8, "parallel requests for -issues (1-64)")
	fs.Uint64Var(&o.seed, "seed", 1, "seed for the random choices")
	if err := fs.Parse(args); err != nil {
		return o, err
	}
	if fs.NArg() > 0 {
		return o, fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	if o.extra < 0 || o.concurrency < 1 || o.concurrency > 64 {
		return o, fmt.Errorf("-issues must not be negative and -concurrency must be 1-64")
	}
	o.url = strings.TrimRight(o.url, "/")
	return o, nil
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	o, err := parseOptions(os.Args[1:], os.Stderr)
	if err == nil {
		o.password = os.Getenv(passwordEnv)
		err = run(ctx, o, os.Stdout)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "seed:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, o options, out io.Writer) error {
	data, err := loadContent(o.small)
	if err != nil {
		return err
	}
	if o.extra > 0 && data.project(o.loadProject) == nil {
		return fmt.Errorf("-load-project %q is not one of the seeded project keys", o.loadProject)
	}
	s, err := newSeeder(o, data, out)
	if err != nil {
		return err
	}
	return s.run(ctx)
}

// newPassword returns a random password of 26 base32 characters.
func newPassword() string { return rand.Text() }
