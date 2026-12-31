// Command sim runs a simulated agent team against the real internal/service on
// SQLite or PostgreSQL with githubtest as GitHub and a deterministic clock, ID
// stream, and PRNG.
//
//	go run ./test/sim -seed 1
//	go run ./test/sim -for 30s
//	go run ./test/sim -events scenario.json
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"time"
)

type options struct {
	seed       int64
	duration   time.Duration
	steps      int
	issues     int
	workers    int
	dialect    string
	mergeMode  string
	followMode string
	eventsPath string
	outPath    string
	shrink     bool
	dump       bool
	verbose    bool
}

func parseOptions(args []string, stderr io.Writer) (options, error) {
	var o options
	fs := flag.NewFlagSet("sim", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Int64Var(&o.seed, "seed", 1, "starting seed for deterministic runs")
	fs.DurationVar(&o.duration, "for", 0, "run consecutive seeds until this time limit elapses (0 runs one seed)")
	fs.IntVar(&o.steps, "steps", 100, "events per seed run")
	fs.IntVar(&o.issues, "issues", 3, "number of issues in the simulated project")
	fs.IntVar(&o.workers, "workers", 2, "number of worker agents besides the lead")
	fs.StringVar(&o.dialect, "db", dialectSQLite, "database dialect: sqlite or postgres (postgres reads KURA_TEST_POSTGRES_URL)")
	fs.StringVar(&o.mergeMode, "merge", "", "merge mode override: top_agent or auto (empty picks from seed)")
	fs.StringVar(&o.followMode, "follow", "", "follow mode override: never or always (empty picks from seed)")
	fs.StringVar(&o.eventsPath, "events", "", "replay a Scenario JSON file instead of generating from -seed (- for stdin)")
	fs.StringVar(&o.outPath, "out", "", "write the executed (or shortened on failure) Scenario JSON to a file (- for stdout)")
	fs.BoolVar(&o.shrink, "shrink", true, "shorten failing scenarios to the fewest events")
	fs.BoolVar(&o.dump, "dump", false, "print final database hashes")
	fs.BoolVar(&o.verbose, "v", false, "print every executed step")
	if err := fs.Parse(args); err != nil {
		return o, err
	}
	if fs.NArg() > 0 {
		return o, fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	if o.steps < 1 || o.issues < 1 || o.workers < 1 {
		return o, fmt.Errorf("invalid flags: require -steps>=1, -issues>=1, -workers>=1")
	}
	if o.dialect != dialectSQLite && o.dialect != dialectPostgres {
		return o, fmt.Errorf("-db must be sqlite or postgres")
	}
	if o.mergeMode != "" && o.mergeMode != "top_agent" && o.mergeMode != "auto" {
		return o, fmt.Errorf("-merge must be top_agent or auto")
	}
	if o.followMode != "" && o.followMode != "never" && o.followMode != "always" {
		return o, fmt.Errorf("-follow must be never or always")
	}
	if o.duration > 0 && o.eventsPath != "" {
		return o, fmt.Errorf("-for cannot be combined with -events")
	}
	return o, nil
}

func main() {
	os.Exit(runMain(os.Args[1:], os.Stdout, os.Stderr))
}

func runMain(args []string, stdout, stderr io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	defer cleanupPGTemplate()
	o, err := parseOptions(args, stderr)
	if err == nil {
		err = runCLI(ctx, o, stdout)
	}
	if err != nil {
		fmt.Fprintln(stderr, "sim:", err)
		return 1
	}
	return 0
}

func runCLI(ctx context.Context, o options, out io.Writer) error {
	handleFailure := func(res RunResult) error {
		printRun(out, res, o.dump, o.verbose)
		finalRes := res
		if o.shrink && res.Violation != nil {
			shrunk, attempts, err := Shrink(ctx, res.Scenario, res, res.Violation.Rule, RunScenario)
			if err != nil {
				return fmt.Errorf("shrink failed: %w (original: %s)", err, res.Violation)
			}
			finalRes = shrunk
			fmt.Fprintf(out, "shortened %d -> %d events (%d attempts)\n", len(res.Scenario.Events), len(shrunk.Scenario.Events), attempts)
			fmt.Fprintf(out, "shortened violation: %s\n", shrunk.Violation)
			fmt.Fprintln(out, FormatGoTest(shrunk.Scenario, shrunk.Violation))
		}
		if o.outPath != "" {
			if err := SaveScenario(o.outPath, finalRes.Scenario); err != nil {
				return err
			}
		}
		if o.eventsPath == "" {
			fmt.Fprintf(out, "replay: %s\n", replayCommand(res.Scenario.Config))
		}
		return finalRes.Violation
	}

	if o.eventsPath != "" {
		sc, err := LoadScenario(o.eventsPath)
		if err != nil {
			return err
		}
		if o.dialect != dialectSQLite || sc.Config.Dialect == "" {
			sc.Config.Dialect = o.dialect
		}
		res, err := RunScenario(ctx, sc)
		if err != nil {
			return err
		}
		if res.Violation != nil {
			return handleFailure(res)
		}
		printRun(out, res, o.dump, o.verbose)
		if o.outPath != "" {
			if err := SaveScenario(o.outPath, res.Scenario); err != nil {
				return err
			}
		}
		return nil
	}

	if o.duration <= 0 {
		cfg := Config{
			Seed:       o.seed,
			Dialect:    o.dialect,
			MergeMode:  o.mergeMode,
			FollowMode: o.followMode,
			Issues:     o.issues,
			Workers:    o.workers,
			Steps:      o.steps,
		}
		res, err := RunSeed(ctx, cfg)
		if err != nil {
			return err
		}
		if res.Violation != nil {
			return handleFailure(res)
		}
		printRun(out, res, o.dump, o.verbose)
		if o.outPath != "" {
			if err := SaveScenario(o.outPath, res.Scenario); err != nil {
				return err
			}
		}
		return nil
	}

	start := time.Now()
	var runs, totalEvents, totalMerges int
	for seed := o.seed; ; seed++ {
		if runs > 0 && time.Since(start) >= o.duration {
			break
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		cfg := Config{
			Seed:       seed,
			Dialect:    o.dialect,
			MergeMode:  o.mergeMode,
			FollowMode: o.followMode,
			Issues:     o.issues,
			Workers:    o.workers,
			Steps:      o.steps,
		}
		res, err := RunSeed(ctx, cfg)
		if err != nil {
			return fmt.Errorf("seed %d: %w", seed, err)
		}
		runs++
		totalEvents += res.EventsRun
		totalMerges += res.Merges
		if res.Violation != nil {
			return fmt.Errorf("seed %d failed: %w", seed, handleFailure(res))
		}
	}
	elapsed := time.Since(start)
	epm := 0.0
	if elapsed > 0 {
		epm = float64(totalEvents) / elapsed.Minutes()
	}
	fmt.Fprintf(out, "ok runs=%d seeds=%d..%d events=%d merges=%d elapsed=%s events_per_min=%.0f\n",
		runs, o.seed, o.seed+int64(runs)-1, totalEvents, totalMerges, elapsed.Round(time.Millisecond), epm)
	return nil
}

func replayCommand(cfg Config) string {
	cmd := fmt.Sprintf("go run ./test/sim -seed %d -steps %d -issues %d -workers %d -merge %s -follow %s",
		cfg.Seed, cfg.Steps, cfg.Issues, cfg.Workers, cfg.MergeMode, cfg.FollowMode)
	if cfg.Dialect == dialectPostgres {
		cmd += " -db postgres"
	}
	return cmd
}

func printRun(out io.Writer, res RunResult, dump, verbose bool) {
	if verbose {
		for _, rec := range res.Records {
			b, _ := json.Marshal(rec.Event)
			if rec.Detail != "" {
				fmt.Fprintf(out, "%3d %d %s -> %s (%s)\n", rec.Step, rec.AtMS, b, rec.Result, rec.Detail)
			} else {
				fmt.Fprintf(out, "%3d %d %s -> %s\n", rec.Step, rec.AtMS, b, rec.Result)
			}
		}
	}
	status := "ok"
	if res.Violation != nil {
		status = "FAIL"
	}
	fmt.Fprintf(out, "%s seed=%d merge=%s follow=%s events=%d merges=%d elapsed=%s events_per_min=%.0f\n",
		status, res.Scenario.Config.Seed, res.Scenario.Config.MergeMode, res.Scenario.Config.FollowMode,
		res.EventsRun, res.Merges, res.Elapsed.Round(time.Millisecond), res.EventsPerMin())
	if dump {
		fmt.Fprintf(out, "full_hash=%s\nportable_hash=%s\n", res.FullHash, res.PortableHash)
	}
	if res.Violation != nil {
		fmt.Fprintf(out, "violation: %s\n", res.Violation)
	}
}
