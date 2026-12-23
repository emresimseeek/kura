// Command github runs Kura beside an invented GitHub, for browser tests and to look at
// the screens. It takes the same settings as kura serve, and with port 0 any free one.
// The first line it prints is its address. GET /test/token gives a token for the invented
// GitHub.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/emresimseeek/kura/internal/api"
	"github.com/emresimseeek/kura/internal/config"
	"github.com/emresimseeek/kura/internal/github/githubtest"
	"github.com/emresimseeek/kura/internal/jobs"
	"github.com/emresimseeek/kura/internal/service"
	"github.com/emresimseeek/kura/internal/store"
	"github.com/emresimseeek/kura/web"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := serve(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "github:", err)
		os.Exit(1)
	}
}

func serve(ctx context.Context) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	listener, err := net.Listen("tcp", cfg.Addr)
	if err != nil {
		return err
	}
	defer listener.Close()
	cfg.BaseURL = "http://" + listener.Addr().String()
	db, err := store.Open(ctx, cfg.DatabaseURL, cfg.DataDir)
	if err != nil {
		return err
	}
	defer db.Close()
	s, err := service.New(db, cfg, slog.New(slog.NewTextHandler(os.Stderr, nil)), "test")
	if err != nil {
		return err
	}
	if err := db.Migrate(ctx); err != nil {
		return err
	}
	fake, token := world()
	s.HTTP = fake.Client()

	handler := api.New(s, web.Files())
	handler.Mux.HandleFunc("GET /test/token", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, token) })
	work, stopWork := context.WithCancel(ctx)
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		jobs.Run(work, s)
	}()
	defer func() {
		stopWork()
		<-ended
	}()
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 10 * time.Second}
	failed := make(chan error, 1)
	go func() { failed <- server.Serve(listener) }()
	fmt.Println(cfg.BaseURL)
	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}
	handler.Shutdown()
	timeout, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := server.Shutdown(timeout); err != nil && !errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return nil
}

// world is a small shop with two versions out, work since then, and a few open issues. Its issues have the
// key ROC.
func world() (fake *githubtest.Fake, token string) {
	fake = githubtest.New()
	repo := fake.NewRepo("nova-works/rocket", false)
	merge := func(in githubtest.Pull) {
		fake.Pass(5 * time.Hour)
		repo.Merge(repo.Open(in), "squash")
	}
	merge(githubtest.Pull{Title: "ROC-1 Show the stock on the page of a product", Branch: "stock"})
	repo.Commit("main", "ada", "Smaller pictures on the start page")
	repo.Release(githubtest.Release{Tag: "v1.0.0", Title: "v1.0.0", Notes: "The first version for everybody.\n\n- The stock stands on the page of a product.\n- Pictures load faster."})

	fake.Pass(9 * 24 * time.Hour)
	merge(githubtest.Pull{Title: "Search finds products by their number", Branch: "roc-2-search-by-number"})
	merge(githubtest.Pull{Title: "Keep the cart after signing in", Branch: "keep-cart", Author: "lin"})
	repo.Release(githubtest.Release{Tag: "v1.1.0", Title: "v1.1.0: Find it by number", Notes: "## Added\n\n- Search finds products by their number.\n\n## Fixed\n\n- The cart is still there after signing in."})

	fake.Pass(12 * 24 * time.Hour)
	merge(githubtest.Pull{Title: "ROC-3 Pay with an invoice", Branch: "invoice"})
	merge(githubtest.Pull{Title: "Update the client for payments to 4.2.0", Branch: "bot/payments-4.2.0", Author: "updates[bot]"})
	merge(githubtest.Pull{Title: "Totals are rounded once, not for every line", Branch: "rounding", Author: "lin"})
	merge(githubtest.Pull{Title: "Update the build image to 24.04.3", Branch: "bot/image-24.04.3", Author: "updates[bot]"})
	fake.Pass(3 * time.Hour)
	repo.Commit("main", "ada", "Say on the receipt which address was used\n\nPeople asked for it often.")
	merge(githubtest.Pull{Title: "ROC-3 ROC-4 Orders can be exported as a table", Branch: "export"})
	repo.Open(githubtest.Pull{Title: "ROC-5 Remember the last filter", Branch: "last-filter", Author: "lin"})

	// Two of the issues are by somebody who may not write to the repository.
	repo.OpenIssue(githubtest.Issue{Title: "Pay in two parts", Text: "Many shops ask for it.", Labels: []string{"payments"}})
	repo.OpenIssue(githubtest.Issue{Title: "Dark theme for the till", Text: "The till is too bright in the evening.", Author: "mirelle"})
	repo.OpenIssue(githubtest.Issue{Title: "Where is my order", Text: "It did not come yet.", Author: "mirelle"})
	return fake, fake.Token("nova-works", repo)
}
