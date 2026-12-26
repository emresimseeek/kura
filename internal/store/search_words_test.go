package store_test

import (
	"bytes"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/emresimseeek/kura/internal/store"
	"github.com/emresimseeek/kura/internal/store/storetest"
)

func TestSearchWordRulesAndMatching(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.DB) {
		ctx, q := t.Context(), db.Q()
		for w, want := range map[string]bool{
			"abc":                        false,
			"abcd":                       true,
			"ab1d":                       false,
			"1234":                       false,
			strings.Repeat("a", 40):      true,
			strings.Repeat("a", 41):      false,
			store.Normalize("sürümleri"): true,
			store.Normalize("καλοκαιρι"): true,
			store.Normalize("αβγ"):       false,
			store.Normalize("nova213"):   false,
		} {
			if _, got := store.KeepSearchWord(w); got != want {
				t.Errorf("KeepSearchWord(%q) = %v, want %v", w, got, want)
			}
		}

		words := []string{
			"suru", "surum", "surumler", "surumsuz",
			"lantern", "search", "cobble", "alabaster", "alxbxster", "alabatser",
			"cafe", "cafes", "καλο", "καλα",
			"v2400", "abc",
		}
		if err := q.AddSearchWords(ctx, words); err != nil {
			t.Fatal(err)
		}
		// Add >1024 words of length 6 to exercise sorted-bucket merging and binary search.
		bulk := make([]string, 0, 1100)
		for i := range 1100 {
			var b [6]byte
			x := i
			for j := range 6 {
				b[j] = byte('a' + (x % 26))
				x /= 26
			}
			bulk = append(bulk, "q"+string(b[:5]))
		}
		if err := q.AddSearchWords(ctx, bulk); err != nil {
			t.Fatal(err)
		}
		snap, err := db.SyncSearchWords(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if got := snap.PrefixMatches("surumleri"); !slices.Equal(got, []string{"surumler", "surum", "suru"}) {
			t.Errorf("PrefixMatches(surumleri) = %v", got)
		}
		if got := snap.PrefixMatches("suru"); len(got) != 0 {
			t.Errorf("PrefixMatches(suru) = %v, want empty", got)
		}
		if got := snap.PrefixMatches("v2400abc"); len(got) != 0 {
			t.Errorf("PrefixMatches(v2400abc) = %v, want empty", got)
		}

		d1, d2 := snap.FuzzyMatches("lantrn", nil)
		if !slices.Equal(d1, []string{"lantern"}) || len(d2) != 0 {
			t.Errorf("FuzzyMatches(lantrn) = (%v, %v), want ([lantern], [])", d1, d2)
		}
		// Adjacent transposition counts as distance 1.
		d1, d2 = snap.FuzzyMatches("serach", nil)
		if !slices.Equal(d1, []string{"search"}) || len(d2) != 0 {
			t.Errorf("FuzzyMatches(serach) = (%v, %v), want ([search], [])", d1, d2)
		}
		// Distance 2 is rejected for 4..7 letter words.
		d1, d2 = snap.FuzzyMatches("ltxtrn", nil)
		if len(d1) != 0 || len(d2) != 0 {
			t.Errorf("FuzzyMatches(ltxtrn) = (%v, %v), want empty", d1, d2)
		}
		// 8+ letter words split distance 1 and distance 2.
		d1, d2 = snap.FuzzyMatches("alabaster", nil)
		if !slices.Equal(d1, []string{"alabatser"}) || !slices.Equal(d2, []string{"alxbxster"}) {
			t.Errorf("FuzzyMatches(alabaster) = (%v, %v)", d1, d2)
		}
		// Excluded words and words with digits/too short are skipped.
		d1, d2 = snap.FuzzyMatches("surumleri", map[string]struct{}{"surumler": {}})
		if slices.Contains(d1, "surumler") || slices.Contains(d2, "surumler") {
			t.Errorf("excluded prefix leaked into fuzzy matches: (%v, %v)", d1, d2)
		}
		if d1, d2 = snap.FuzzyMatches("v2401", nil); len(d1) != 0 || len(d2) != 0 {
			t.Errorf("digit word matched fuzzily: (%v, %v)", d1, d2)
		}
		if d1, d2 = snap.FuzzyMatches("abd", nil); len(d1) != 0 || len(d2) != 0 {
			t.Errorf("short word matched fuzzily: (%v, %v)", d1, d2)
		}
		// Non-ASCII Greek letters match with edit distance 1.
		d1, _ = snap.FuzzyMatches("καλε", nil)
		if !slices.Contains(d1, "καλα") || !slices.Contains(d1, "καλο") {
			t.Errorf("non-ASCII fuzzy matches = %v, want καλα and καλο", d1)
		}

		// MatchTermsClause exact vs prefix and TitleTermsClause.
		if err := q.Insert(ctx, "workspaces", "id, slug, name, created_at, updated_at", "w", "w", "W", 1, 1); err != nil {
			t.Fatal(err)
		}
		for id, doc := range map[string][2]string{
			"m1": {"surum guide", "notes"},
			"m2": {"surumsuz guide", "notes"},
			"m3": {"other", "surum body"},
		} {
			if err := q.IndexDoc(ctx, store.SearchDoc{Kind: "issue", ID: id, WorkspaceID: "w", Title: doc[0], Body: doc[1]}); err != nil {
				t.Fatal(err)
			}
		}
		join, where, arg, ok := q.MatchTermsClause([][]store.SearchTerm{{{Word: "surum", Prefix: false}}})
		if !ok {
			t.Fatal("MatchTermsClause ok=false")
		}
		var ids []string
		if err := q.Select(ctx, &ids, "SELECT d.id FROM search_documents d "+join+" WHERE "+where+" ORDER BY d.id", arg); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(ids, []string{"m1", "m3"}) {
			t.Errorf("exact MatchTermsClause = %v, want [m1 m3]", ids)
		}
		tJoin, tWhere, tArgs, ok := q.TitleTermsClause([][]store.SearchTerm{{{Word: "surum", Prefix: false}}})
		if !ok {
			t.Fatal("TitleTermsClause ok=false")
		}
		if err := q.Select(ctx, &ids, "SELECT d.id FROM search_documents d "+tJoin+" WHERE "+tWhere+" ORDER BY d.id", tArgs...); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(ids, []string{"m1"}) {
			t.Errorf("exact TitleTermsClause = %v, want [m1]", ids)
		}
	})
}

func TestSearchWordsRollbackAndSecondDBSync(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.DB) {
		ctx := t.Context()
		if err := db.Q().Insert(ctx, "workspaces", "id, slug, name, created_at, updated_at", "w", "w", "W", 1, 1); err != nil {
			t.Fatal(err)
		}
		// Rolled-back transaction must not leave words in search_words or in memory.
		_ = db.Tx(ctx, func(q *store.Q) error {
			if err := q.IndexDoc(ctx, store.SearchDoc{Kind: "issue", ID: "r1", WorkspaceID: "w", Title: "ghostrollback"}); err != nil {
				return err
			}
			return errors.New("rollback")
		})
		var n int
		if err := db.Q().Get(ctx, &n, `SELECT COUNT(*) FROM search_words WHERE word = 'ghostrollback'`); err != nil || n != 0 {
			t.Fatalf("rolled-back word persisted in DB: count=%d err=%v", n, err)
		}
		snap, err := db.SyncSearchWords(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if d1, d2 := snap.FuzzyMatches("ghostrollbak", nil); len(d1) != 0 || len(d2) != 0 {
			t.Fatalf("rolled-back word appeared in memory: (%v, %v)", d1, d2)
		}

		// Commit a word on db, then observe it from a separate DB handle (simulating a second process).
		if err := db.Tx(ctx, func(q *store.Q) error {
			return q.IndexDoc(ctx, store.SearchDoc{Kind: "issue", ID: "c1", WorkspaceID: "w", Title: "sharedlantern"})
		}); err != nil {
			t.Fatal(err)
		}
		if db.Dialect == store.SQLite {
			other, err := store.OpenFile(ctx, filepath.Join(filepath.Dir(db.Path), filepath.Base(db.Path)))
			if err != nil {
				t.Fatal(err)
			}
			defer other.Close()
			oSnap, err := other.SyncSearchWords(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if d1, _ := oSnap.FuzzyMatches("sharedlanter", nil); !slices.Equal(d1, []string{"sharedlantern"}) {
				t.Fatalf("second process did not sync sharedlantern: %v", d1)
			}
			// A subsequent word written by the second handle is picked up by the first.
			if err := other.Tx(ctx, func(q *store.Q) error {
				return q.IndexDoc(ctx, store.SearchDoc{Kind: "issue", ID: "c2", WorkspaceID: "w", Title: "twoprocessword"})
			}); err != nil {
				t.Fatal(err)
			}
			snap, err = db.SyncSearchWords(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if d1, _ := snap.FuzzyMatches("twoprocesswor", nil); !slices.Equal(d1, []string{"twoprocessword"}) {
				t.Fatalf("first process did not sync twoprocessword: %v", d1)
			}
		}
	})
}

func TestSearchWordsDumpAndLoad(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.DB) {
		ctx := t.Context()
		if err := db.Q().AddSearchWords(ctx, []string{"alpha", "beta", "gamma"}); err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		if err := db.Dump(ctx, &buf); err != nil {
			t.Fatal(err)
		}
		dst := storetest.Empty(t, db.Dialect)
		if err := dst.Migrate(ctx); err != nil {
			t.Fatal(err)
		}
		if err := dst.Load(ctx, bytes.NewReader(buf.Bytes()), func(*store.Q) error { return nil }); err != nil {
			t.Fatal(err)
		}
		// Inserting a new word after Load must succeed (verifies PG sequence reset too).
		if err := dst.Q().AddSearchWords(ctx, []string{"delta"}); err != nil {
			t.Fatalf("AddSearchWords after Load failed: %v", err)
		}
		var got []string
		if err := dst.Q().Select(ctx, &got, `SELECT word FROM search_words ORDER BY word`); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got, []string{"alpha", "beta", "delta", "gamma"}) {
			t.Fatalf("search_words after Load+insert = %v", got)
		}
		// Confirm seq stays strictly increasing across Load and new insert.
		var count int
		if err := dst.Q().Get(ctx, &count, `SELECT COUNT(DISTINCT seq) FROM search_words`); err != nil || count != 4 {
			t.Fatalf("distinct seq = %d (%v), want 4", count, err)
		}
	})
}

// TestSearchWordsWriteWhileJobsLockHeld ensures search_words uses a distinct
// PostgreSQL advisory lock key from TryJobsLock (727373).
func TestSearchWordsWriteWhileJobsLockHeld(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := storetest.Empty(t, store.Postgres)
	if err := db.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	lock, err := db.TryJobsLock(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if lock == nil {
		t.Fatal("expected TryJobsLock to succeed")
	}
	defer lock.Release()

	if err := db.Q().Insert(ctx, "workspaces", "id, slug, name, created_at, updated_at", "w", "w", "W", 1, 1); err != nil {
		t.Fatal(err)
	}
	if err := db.Tx(ctx, func(q *store.Q) error {
		return q.IndexDoc(ctx, store.SearchDoc{Kind: "issue", ID: "jl1", WorkspaceID: "w", Title: "locksafeunique"})
	}); err != nil {
		t.Fatalf("writing new search word while jobs lock is held failed: %v", err)
	}
	snap, err := db.SyncSearchWords(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if d1, _ := snap.FuzzyMatches("locksafeuniqu", nil); !slices.Equal(d1, []string{"locksafeunique"}) {
		t.Fatalf("expected locksafeunique in snapshot, got %v", d1)
	}
}

// TestSearchTwelveGroupsOfThousandWords checks that MatchTermsClause and
// TitleRankExpr handle 12 OR groups of 1,000 words each in a single query.
func TestSearchTwelveGroupsOfThousandWords(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.DB) {
		ctx, q := t.Context(), db.Q()
		if err := q.Insert(ctx, "workspaces", "id, slug, name, created_at, updated_at", "w", "w", "W", 1, 1); err != nil {
			t.Fatal(err)
		}
		groups := make([][]store.SearchTerm, 12)
		titleAll := make([]string, 12)
		bodyAll := make([]string, 12)
		for i := range 12 {
			g := make([]store.SearchTerm, 1000)
			for j := range 1000 {
				w := wordCode(i, j)
				g[j] = store.SearchTerm{Word: w, Prefix: false}
			}
			groups[i] = g
			titleAll[i] = g[999].Word
			bodyAll[i] = g[500].Word
		}
		for _, doc := range []struct{ id, title, body string }{
			{"alltitle", strings.Join(titleAll, " "), "none"},
			{"parttitle", titleAll[0], strings.Join(bodyAll[1:], " ")},
			{"bodyonly", "unrelated", strings.Join(bodyAll, " ")},
		} {
			if err := q.IndexDoc(ctx, store.SearchDoc{Kind: "issue", ID: doc.id, WorkspaceID: "w", Title: doc.title, Body: doc.body}); err != nil {
				t.Fatal(err)
			}
		}
		join, where, arg, ok := q.MatchTermsClause(groups)
		if !ok {
			t.Fatal("MatchTermsClause ok=false")
		}
		titleExpr, titleArgs := q.TitleRankExpr(groups)
		var rows []struct {
			ID        string `db:"id"`
			TitleRank int    `db:"title_rank"`
		}
		args := append(titleArgs, arg)
		if err := q.Select(ctx, &rows, `SELECT d.id, `+titleExpr+` AS title_rank FROM search_documents d `+join+` WHERE `+where+` ORDER BY title_rank, d.id`, args...); err != nil {
			t.Fatalf("12x1000 query failed: %v", err)
		}
		if len(rows) != 3 || rows[0].ID != "alltitle" || rows[0].TitleRank != 0 || rows[1].ID != "parttitle" || rows[1].TitleRank != 1 || rows[2].ID != "bodyonly" || rows[2].TitleRank != 2 {
			t.Fatalf("12x1000 rows = %+v", rows)
		}
	})
}

func wordCode(group, idx int) string {
	var b [8]byte
	b[0] = byte('a' + group)
	b[1] = byte('a' + (idx/26/26)%26)
	b[2] = byte('a' + (idx/26)%26)
	b[3] = byte('a' + idx%26)
	b[4], b[5], b[6], b[7] = 'k', 'm', 'p', 'z'
	return string(b[:])
}
