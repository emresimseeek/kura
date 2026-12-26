package store_test

import (
	"math/rand/v2"
	"os"
	"sort"
	"strings"
	"testing"

	"github.com/emresimseeek/kura/internal/store"
	"github.com/emresimseeek/kura/internal/store/storetest"
)

func TestMain(m *testing.M) { os.Exit(storetest.Main(m)) }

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

// The words that are marked have to be those that were indexed.
func TestEachWordFollowsNormalize(t *testing.T) {
	for _, in := range []string{"İstanbul IŞIK ılık", "NOVA-12: Çağrı!", "cafe\u0301 ½ ﬁne 한국어 x²", "\u0301a\xffb", ""} {
		var words []string
		last := 0
		store.EachWord(in, func(word []byte, start, end int) {
			if start < 0 || end > len(in) || start >= end || end < last {
				t.Errorf("%q: %q stands at %d to %d", in, word, start, end)
			}
			last = end
			words = append(words, string(word))
		})
		if got, want := strings.Join(words, " "), store.Normalize(in); got != want {
			t.Errorf("EachWord(%q) = %q, want %q", in, got, want)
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
		// TitleSearchClause matches documents with all query words where at least one is in the title.
		for id, doc := range map[string][2]string{
			"t1": {"Lantern guide", "cobble steps"},
			"t2": {"Other guide", "cobble lantern"},
			"t3": {"Lantern only", "nothing else"},
		} {
			if err := q.IndexDoc(ctx, store.SearchDoc{Kind: "issue", ID: id, WorkspaceID: "w", Title: doc[0], Body: doc[1]}); err != nil {
				t.Fatal(err)
			}
		}
		for query, want := range map[string][]string{
			"lantern":        {"t1", "t3"},
			"cobble lantern": {"t1"},
		} {
			tJoin, tWhere, tArg, ok := q.TitleSearchClause(query)
			if !ok {
				t.Fatalf("TitleSearchClause(%q) ok=false", query)
			}
			var ids []string
			if err := q.Select(ctx, &ids, "SELECT d.id FROM search_documents d "+tJoin+" WHERE "+tWhere+" ORDER BY d.id", tArg); err != nil {
				t.Fatalf("TitleSearchClause(%q): %v", query, err)
			}
			if strings.Join(ids, ",") != strings.Join(want, ",") {
				t.Fatalf("TitleSearchClause(%q) = %v, want %v", query, ids, want)
			}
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
