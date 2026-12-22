package store_test

import (
	"context"
	"math/rand/v2"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/store"
	"github.com/emresimseeek/kura/internal/store/storetest"
)

func TestRankBetween(t *testing.T) {
	ranks := []string{}
	rng := rand.New(rand.NewPCG(1, 2))
	for range 3000 {
		i := rng.IntN(len(ranks) + 1)
		var a, b string
		if i > 0 {
			a = ranks[i-1]
		}
		if i < len(ranks) {
			b = ranks[i]
		}
		r, err := store.RankBetween(a, b)
		if err != nil {
			t.Fatalf("between %q and %q: %v", a, b, err)
		}
		if r <= a || (b != "" && r >= b) || r[len(r)-1] == '0' {
			t.Fatalf("bad rank %q between %q and %q", r, a, b)
		}
		ranks = append(ranks[:i], append([]string{r}, ranks[i:]...)...)
	}
	if !sort.StringsAreSorted(ranks) {
		t.Fatal("ranks are not sorted")
	}
	first, last, longest := "V", "V", 0
	for range 10_000 {
		after, err1 := store.RankBetween(last, "")
		before, err2 := store.RankBetween("", first)
		if err1 != nil || err2 != nil || after <= last || before >= first {
			t.Fatalf("%q after %q, %q before %q", after, last, before, first)
		}
		first, last, longest = before, after, max(longest, len(before), len(after))
	}
	if longest > 6 {
		t.Fatalf("adding at the ends made a rank of %d bytes", longest)
	}
	if _, err := store.RankBetween("b", "a"); err == nil {
		t.Fatal("reversed bounds were accepted")
	}
}

func TestNormalize(t *testing.T) {
	for in, want := range map[string]string{
		"İstanbul IŞIK ılık": "istanbul isik ilik",
		"NOVA-12: Çağrı!":    "nova 12 cagri",
		"  ":                 "",
	} {
		if got := store.Normalize(in); got != want {
			t.Errorf("Normalize(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSearchAndCascade(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.DB) {
		ctx, q := t.Context(), db.Q()
		if err := q.Insert(ctx, "workspaces", "id, slug, name, created_at, updated_at", "w", "w", "W", 1, 1); err != nil {
			t.Fatal(err)
		}
		for id, title := range map[string]string{"a": "Işık açılmıyor", "b": "Other text"} {
			if err := q.IndexDoc(ctx, store.SearchDoc{Kind: "issue", ID: id, WorkspaceID: "w", Title: title}); err != nil {
				t.Fatal(err)
			}
		}
		find := func(text string) []string {
			join, where, order, arg, _ := q.SearchClause(text)
			var ids []string
			if err := q.Select(ctx, &ids, "SELECT d.id FROM search_documents d "+join+" WHERE "+where+" ORDER BY "+order, arg); err != nil {
				t.Fatal(err)
			}
			return ids
		}
		if got := find("isik ACIL"); len(got) != 1 || got[0] != "a" {
			t.Fatalf("found %v", got)
		}
		if err := q.IndexDoc(ctx, store.SearchDoc{Kind: "issue", ID: "a", WorkspaceID: "w", Title: "Changed"}); err != nil {
			t.Fatal(err)
		}
		if len(find("isik")) != 0 || len(find("changed")) != 1 {
			t.Fatal("index was not updated")
		}
		if err := q.Exec(ctx, "DELETE FROM workspaces WHERE id = ?", "w"); err != nil {
			t.Fatal(err)
		}
		if len(find("changed")) != 0 {
			t.Fatal("cascade left search rows")
		}
		if err := db.Migrate(ctx); err != nil {
			t.Fatalf("second migrate: %v", err)
		}
	})
}

func TestConflict(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.DB) {
		q := db.Q()
		if err := q.Insert(t.Context(), "settings", "key, value", "k", "1"); err != nil {
			t.Fatal(err)
		}
		if err := q.Insert(t.Context(), "settings", "key, value", "k", "2"); !store.Conflict(err) {
			t.Fatalf("got %v", err)
		}
	})
}

// PostgreSQL closes all connections when it restarts. The next statements must
// not fail for that.
func TestClosedConnections(t *testing.T) {
	db := storetest.Empty(t, store.Postgres)
	ctx := t.Context()
	closeOthers := func(q *store.Q) error {
		return q.Exec(ctx, `SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = current_database() AND pid <> pg_backend_pid()`)
	}
	for range 3 {
		// Several connections, of which one closes the others and then itself.
		var busy sync.WaitGroup
		for range 8 {
			busy.Go(func() {
				if err := db.Q().Exec(ctx, `SELECT pg_sleep(0.05)`); err != nil {
					t.Error(err)
				}
			})
		}
		busy.Wait()
		if err := db.Tx(ctx, closeOthers); err != nil {
			t.Fatal(err)
		}
		_ = db.Q().Exec(ctx, `SELECT pg_terminate_backend(pg_backend_pid())`)
		time.Sleep(50 * time.Millisecond)
		for range 4 {
			var n int
			if err := db.Q().Get(ctx, &n, `SELECT 1`); err != nil {
				t.Errorf("a query failed: %v", err)
			}
			if err := db.Tx(ctx, func(q *store.Q) error { return q.Get(ctx, &n, `SELECT 1`) }); err != nil {
				t.Errorf("a transaction failed: %v", err)
			}
		}
	}
}

// Requests that nobody canceled do not pay for those that were.
func TestCanceledRequests(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.DB) {
		if db.Dialect != store.Postgres {
			t.Skip("canceling closes no connection")
		}
		var all sync.WaitGroup
		for i := range 40 {
			all.Go(func() {
				for range 20 {
					ctx, cancel := context.WithTimeout(t.Context(), time.Duration(5+i)*time.Millisecond)
					_ = db.Q().Exec(ctx, "SELECT pg_sleep(1)")
					cancel()
				}
			})
		}
		for range 10 {
			all.Go(func() {
				for range 20 {
					if err := db.Q().Exec(t.Context(), "SELECT 1"); err != nil {
						t.Error(err)
						return
					}
				}
			})
		}
		all.Wait()
	})
}
