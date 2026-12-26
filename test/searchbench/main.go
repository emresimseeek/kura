// Command searchbench fills a SQLite or PostgreSQL database with deterministic
// invented documents and measures Service.SearchPage across query shapes,
// access scopes, and concurrency levels.
//
//	go run ./test/searchbench -docs 100000
//	go run ./test/searchbench -url postgres://... -docs 1000000
package main

import (
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"github.com/emresimseeek/kura/internal/config"
	"github.com/emresimseeek/kura/internal/service"
	"github.com/emresimseeek/kura/internal/store"
)

type options struct {
	databaseURL string
	dir         string
	keep        bool
	reuse       bool
	analyze     bool
	docs        int
	projects    int
	seed        uint64
	runs        int
	warmup      int
	concurrent  int
	limit       int
	batch       int
}

func parseOptions(args []string, stderr io.Writer) (options, error) {
	var o options
	fs := flag.NewFlagSet("searchbench", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&o.databaseURL, "url", "", "PostgreSQL connection URL (empty uses SQLite)")
	fs.StringVar(&o.dir, "dir", "", "SQLite data directory (empty uses a temporary directory)")
	fs.BoolVar(&o.keep, "keep", false, "keep the SQLite data directory after the run")
	fs.BoolVar(&o.reuse, "reuse", false, "measure an already populated benchmark database without inserting rows")
	fs.BoolVar(&o.analyze, "analyze", true, "run ANALYZE on PostgreSQL after inserting rows")
	fs.IntVar(&o.docs, "docs", 100_000, "number of searchable documents to insert")
	fs.IntVar(&o.projects, "projects", 20, "number of projects (at least 2)")
	fs.Uint64Var(&o.seed, "seed", 1, "seed for deterministic data generation")
	fs.IntVar(&o.runs, "runs", 5, "measured rounds per case and concurrency")
	fs.IntVar(&o.warmup, "warmup", 1, "unmeasured warm-up calls per case and scope")
	fs.IntVar(&o.concurrent, "concurrent", 10, "parallel searches for the concurrent sweep")
	fs.IntVar(&o.limit, "limit", 50, "page size passed to Service.SearchPage (1-200)")
	fs.IntVar(&o.batch, "batch", 500, "rows per insert transaction (1-2000)")
	if err := fs.Parse(args); err != nil {
		return o, err
	}
	if fs.NArg() > 0 {
		return o, fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	if o.docs < 10 || o.projects < 2 || o.runs < 1 || o.warmup < 0 || o.concurrent < 1 || o.limit < 1 || o.limit > 200 || o.batch < 1 || o.batch > 2000 {
		return o, errors.New("invalid flags: require -docs>=10, -projects>=2, -runs>=1, -warmup>=0, -concurrent>=1, 1<=-limit<=200, 1<=-batch<=2000")
	}
	if o.reuse && o.databaseURL == "" && o.dir == "" {
		return o, errors.New("-reuse with SQLite requires -dir")
	}
	return o, nil
}

type benchCase struct {
	name  string
	query string
}

type benchScope struct {
	name  string
	actor service.Actor
}

type benchResult struct {
	caseName string
	scope    string
	conc     int
	hits     int
	total    string
	median   time.Duration
	slowest  time.Duration
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	o, err := parseOptions(os.Args[1:], os.Stderr)
	if err == nil {
		err = run(ctx, o, os.Stdout, os.Stderr)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "searchbench:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, o options, out, errOut io.Writer) error {
	dir := o.dir
	tempDir := false
	if o.databaseURL == "" && dir == "" {
		var err error
		if dir, err = os.MkdirTemp("", "kura-searchbench-"); err != nil {
			return err
		}
		tempDir = true
	}
	if tempDir && !o.keep {
		defer os.RemoveAll(dir)
	}
	if dir != "" {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	}

	if o.reuse && o.databaseURL == "" {
		if _, err := os.Stat(filepath.Join(dir, "kura.db")); err != nil {
			return fmt.Errorf("reuse fixture: %w", err)
		}
	}

	db, err := store.Open(ctx, o.databaseURL, dir)
	if err != nil {
		return err
	}
	defer db.Close()

	// Check existing databases before Migrate can change their schema.
	if err := checkDatabaseBeforeMigrate(ctx, db, o.reuse); err != nil {
		return err
	}
	if !o.reuse {
		if err := db.Migrate(ctx); err != nil {
			return fmt.Errorf("migrate: %w", err)
		}
	}

	version, err := dbVersion(ctx, db)
	if err != nil {
		return fmt.Errorf("database version: %w", err)
	}

	var meta fixture
	var loadDur, wordsDur time.Duration
	if o.reuse {
		if meta, err = loadFixture(ctx, db); err != nil {
			return fmt.Errorf("reuse fixture: %w", err)
		}
	} else {
		start := time.Now()
		if meta, err = seedFixture(ctx, db, o, errOut); err != nil {
			return fmt.Errorf("seed: %w", err)
		}
		// Kura never runs ANALYZE on SQLite, and running it when issues.parent_id
		// is all NULL makes SQLite skip issues_parent and full-scan issues.
		if o.analyze && db.Dialect == store.Postgres {
			if err := db.Q().Exec(ctx, `ANALYZE search_documents, issues, pages, comments, spaces, projects, statuses, workspace_members, project_members`); err != nil {
				return fmt.Errorf("analyze: %w", err)
			}
		}
		loadDur = time.Since(start)
	}

	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return err
	}
	cfg := config.Config{DataDir: dir, DatabaseURL: o.databaseURL, SecretKey: secret}
	if cfg.DataDir == "" {
		cfg.DataDir = os.TempDir()
	}
	svc, err := service.New(db, cfg, slog.New(slog.DiscardHandler), "searchbench")
	if err != nil {
		return fmt.Errorf("service: %w", err)
	}

	// Fill search_words after seeding (or when reusing a pre-0046 database) so
	// tolerant benchmark cases run against the full vocabulary.
	if hasWords, err := hasTable(ctx, db, "search_words"); err != nil {
		return fmt.Errorf("inspect search_words: %w", err)
	} else if hasWords {
		wt := time.Now()
		if err := svc.BackfillSearchWords(ctx); err != nil {
			return fmt.Errorf("backfill search_words: %w", err)
		}
		if !o.reuse {
			if o.analyze && db.Dialect == store.Postgres {
				if err := db.Q().Exec(ctx, `ANALYZE search_words`); err != nil {
					return fmt.Errorf("analyze search_words: %w", err)
				}
			}
			wordsDur = time.Since(wt)
		}
	}

	twelveNoisy, err := twelveNoisyQuery()
	if err != nil {
		return fmt.Errorf("twelve noisy query: %w", err)
	}
	cases := []benchCase{
		{name: "common", query: commonWord},
		{name: "common+medium", query: commonWord + " " + mediumWord},
		{name: "medium", query: mediumWord},
		{name: "rare", query: rareWord},
		{name: "six words", query: strings.Join(sixWords, " ")},
		{name: "no match", query: missingWord},
		{name: "typo medium", query: "lantrn"},
		{name: "typo rare", query: "alabatser"},
		{name: "typo rare d2", query: "alxbxster"},
		{name: "ending rare", query: "alabasters"},
		{name: "or fallback", query: rareWord + " " + missingWord},
		{name: "twelve noisy", query: twelveNoisy},
		{name: "key", query: meta.keyQuery},
	}
	scopes := []benchScope{
		{name: "all", actor: service.Actor{UserID: meta.allUserID, Kind: "human", Via: "web"}},
		{name: "small", actor: service.Actor{UserID: meta.smallUserID, Kind: "human", Via: "web"}},
	}
	concs := []int{1}
	if o.concurrent > 1 {
		concs = append(concs, o.concurrent)
	}

	var results []benchResult
	for _, sc := range scopes {
		for _, bc := range cases {
			in := service.SearchInput{Q: bc.query}
			var lastList service.SearchList
			for range o.warmup {
				if lastList, err = svc.SearchPage(ctx, sc.actor, meta.workspaceID, in, o.limit, 0); err != nil {
					return fmt.Errorf("warmup %s/%s: %w", sc.name, bc.name, err)
				}
			}
			for _, c := range concs {
				durs, list, err := measure(ctx, svc, sc.actor, meta.workspaceID, in, o.limit, c, o.runs)
				if err != nil {
					return fmt.Errorf("measure %s/%s/c%d: %w", sc.name, bc.name, c, err)
				}
				if o.warmup == 0 {
					lastList = list
				}
				slices.Sort(durs)
				results = append(results, benchResult{
					caseName: bc.name,
					scope:    sc.name,
					conc:     c,
					hits:     len(lastList.Items),
					total:    lastList.TotalText(),
					median:   medianDuration(durs),
					slowest:  durs[len(durs)-1],
				})
			}
		}
	}

	fmt.Fprintf(out, "database: %s %s\n", db.Dialect, version)
	fmt.Fprintf(out, "documents: %d (issues: %d, pages: %d, comments: %d)\n", meta.totalDocs, meta.issues, meta.pages, meta.comments)
	fmt.Fprintf(out, "projects: %d (small project %s: %d docs)\n", meta.projects, meta.smallProjectKey, meta.smallDocs)
	if o.reuse {
		fmt.Fprintf(out, "runs: %d, warmup: %d, limit: %d\n", o.runs, o.warmup, o.limit)
	} else {
		fmt.Fprintf(out, "seed: %d, runs: %d, warmup: %d, limit: %d\n", o.seed, o.runs, o.warmup, o.limit)
	}
	if !o.reuse {
		fmt.Fprintf(out, "load time: %s\n", formatDuration(loadDur))
		if wordsDur > 0 {
			fmt.Fprintf(out, "search_words backfill: %s\n", formatDuration(wordsDur))
		}
	}
	if o.databaseURL == "" && o.keep {
		fmt.Fprintf(out, "sqlite dir: %s\n", dir)
	}
	fmt.Fprintln(out)

	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "CASE\tSCOPE\tCONC\tHITS\tTOTAL\tMEDIAN\tSLOWEST")
	for _, r := range results {
		fmt.Fprintf(tw, "%s\t%s\t%d\t%d\t%s\t%s\t%s\n",
			r.caseName, r.scope, r.conc, r.hits, r.total, formatDuration(r.median), formatDuration(r.slowest))
	}
	return tw.Flush()
}

func measure(ctx context.Context, svc *service.Service, actor service.Actor, workspaceID string, in service.SearchInput, limit, conc, runs int) ([]time.Duration, service.SearchList, error) {
	durs := make([]time.Duration, 0, conc*runs)
	var sample service.SearchList
	for round := range runs {
		if conc == 1 {
			start := time.Now()
			list, err := svc.SearchPage(ctx, actor, workspaceID, in, limit, 0)
			if err != nil {
				return nil, sample, err
			}
			durs = append(durs, time.Since(start))
			if round == 0 {
				sample = list
			}
			continue
		}

		roundDurs := make([]time.Duration, conc)
		errs := make([]error, conc)
		startGate := make(chan struct{})
		var ready sync.WaitGroup
		var done sync.WaitGroup
		ready.Add(conc)
		done.Add(conc)
		for i := range conc {
			go func(idx int) {
				defer done.Done()
				ready.Done()
				<-startGate
				t0 := time.Now()
				list, err := svc.SearchPage(ctx, actor, workspaceID, in, limit, 0)
				roundDurs[idx] = time.Since(t0)
				errs[idx] = err
				if round == 0 && idx == 0 && err == nil {
					sample = list
				}
			}(i)
		}
		ready.Wait()
		close(startGate)
		done.Wait()
		for _, err := range errs {
			if err != nil {
				return nil, sample, err
			}
		}
		durs = append(durs, roundDurs...)
	}
	return durs, sample, nil
}

func medianDuration(sorted []time.Duration) time.Duration {
	n := len(sorted)
	if n == 0 {
		return 0
	}
	mid := n / 2
	if n%2 == 1 {
		return sorted[mid]
	}
	return (sorted[mid-1] + sorted[mid]) / 2
}

func formatDuration(d time.Duration) string {
	ms := float64(d) / float64(time.Millisecond)
	return fmt.Sprintf("%.2f ms", ms)
}

// twelveNoisyQuery builds 12 eight-letter words by adding "s" to evenly
// spaced seven-letter words from buildVocab (max vocab length is 7), so each
// word misses exact matching and expands to many edit-distance-2 neighbors.
func twelveNoisyQuery() (string, error) {
	vocab := buildVocab()
	var seven []string
	for _, w := range vocab {
		if len(w) == 7 {
			seven = append(seven, w)
		}
	}
	if len(seven) < 12 {
		return "", fmt.Errorf("expected at least 12 seven-letter words in vocab, got %d", len(seven))
	}
	chosen := make([]string, 0, 12)
	step := len(seven) / 12
	for i := 0; i < len(seven) && len(chosen) < 12; i += step {
		chosen = append(chosen, seven[i]+"s")
	}
	if len(chosen) != 12 {
		return "", fmt.Errorf("expected 12 noisy words, got %d", len(chosen))
	}
	return strings.Join(chosen, " "), nil
}

func hasTable(ctx context.Context, db *store.DB, name string) (bool, error) {
	tables, err := listTables(ctx, db)
	if err != nil {
		return false, err
	}
	return tables[name], nil
}

func dbVersion(ctx context.Context, db *store.DB) (string, error) {
	var v string
	if db.Dialect == store.SQLite {
		err := db.Q().Get(ctx, &v, `SELECT sqlite_version()`)
		return v, err
	}
	err := db.Q().Get(ctx, &v, `SHOW server_version`)
	return v, err
}
