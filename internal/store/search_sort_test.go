package store_test

import (
	"bytes"
	"slices"
	"strings"
	"testing"

	"github.com/emresimseeek/kura/internal/store"
	"github.com/emresimseeek/kura/internal/store/storetest"
)

func TestMigrateSearchSort(t *testing.T) {
	for _, d := range []store.Dialect{store.SQLite, store.Postgres} {
		t.Run(string(d), func(t *testing.T) {
			t.Parallel()
			ctx, db := t.Context(), storetest.Empty(t, d)
			if err := db.MigrateTo(ctx, "0042_conversations"); err != nil {
				t.Fatal(err)
			}
			q := db.Q()
			for _, query := range []string{
				`INSERT INTO workspaces (id, slug, name, created_at, updated_at) VALUES ('w', 'w', 'W', 1, 1)`,
				`INSERT INTO projects (id, workspace_id, key, name, rank, created_at, updated_at) VALUES ('p1', 'w', 'P1', 'P1', 'a', 1, 1)`,
				`INSERT INTO projects (id, workspace_id, key, name, rank, created_at, updated_at) VALUES ('p2', 'w', 'P2', 'P2', 'b', 1, 1)`,
				`INSERT INTO issue_types (id, project_id, name, level, rank) VALUES ('t1', 'p1', 'Task', 'standard', 'a')`,
				`INSERT INTO statuses (id, project_id, name, slug, category, rank) VALUES ('s1', 'p1', 'Todo', 'todo', 'todo', 'a')`,
				`INSERT INTO spaces (id, workspace_id, project_id, name, created_at, updated_at) VALUES ('sp1', 'w', 'p1', 'Wiki', 1, 1)`,
				`INSERT INTO issues (id, project_id, number, type_id, status_id, title, rank, created_at, updated_at) VALUES ('i_new', 'p1', 1, 't1', 's1', 'New', 'a', 1, 500)`,
				`INSERT INTO issues (id, project_id, number, type_id, status_id, title, rank, created_at, updated_at) VALUES ('i_old', 'p1', 2, 't1', 's1', 'Old', 'b', 1, 100)`,
				`INSERT INTO issues (id, project_id, number, type_id, status_id, title, rank, created_at, updated_at) VALUES ('i_mid', 'p1', 3, 't1', 's1', 'Mid', 'c', 1, 300)`,
				`INSERT INTO pages (id, space_id, title, body, state, rank, revision, created_at, updated_at) VALUES ('pg1', 'sp1', 'Page', 'body', 'published', 'a', 1, 1, 200)`,
				`INSERT INTO comments (id, issue_id, body, created_at, edited_at) VALUES ('c_unedit', 'i_old', 'first', 400, NULL)`,
				`INSERT INTO comments (id, issue_id, body, created_at, edited_at) VALUES ('c_edit', 'i_old', 'second', 50, 600)`,
				// Insert out of timestamp order to verify the migration sorts SQLite seq.
				`INSERT INTO search_documents (kind, id, workspace_id, project_id, issue_id, page_id, title, body) VALUES ('issue', 'i_new', 'w', 'p1', 'i_new', NULL, 'new lantern', '')`,
				`INSERT INTO search_documents (kind, id, workspace_id, project_id, issue_id, page_id, title, body) VALUES ('issue', 'i_old', 'w', 'p1', 'i_old', NULL, 'old lantern', '')`,
				`INSERT INTO search_documents (kind, id, workspace_id, project_id, issue_id, page_id, title, body) VALUES ('comment', 'c_unedit', 'w', 'p1', 'i_old', NULL, '', 'unedit lantern')`,
				`INSERT INTO search_documents (kind, id, workspace_id, project_id, issue_id, page_id, title, body) VALUES ('page', 'pg1', 'w', 'p1', NULL, 'pg1', 'page lantern', '')`,
				`INSERT INTO search_documents (kind, id, workspace_id, project_id, issue_id, page_id, title, body) VALUES ('comment', 'c_edit', 'w', 'p1', 'i_old', NULL, '', 'edit lantern')`,
				`INSERT INTO search_documents (kind, id, workspace_id, project_id, issue_id, page_id, title, body) VALUES ('issue', 'i_mid', 'w', 'p1', 'i_mid', NULL, 'mid lantern', '')`,
			} {
				if err := q.Exec(ctx, query); err != nil {
					t.Fatalf("%s: %v", query, err)
				}
			}

			if err := db.Migrate(ctx); err != nil {
				t.Fatal(err)
			}

			wantOrder := []string{"i_old", "pg1", "i_mid", "c_unedit", "i_new", "c_edit"}
			wantSort := map[string]int64{
				"i_old": 100, "pg1": 200, "i_mid": 300, "c_unedit": 400, "i_new": 500, "c_edit": 600,
			}
			var gotRows []struct {
				ID     string `db:"id"`
				SortAt int64  `db:"sort_at"`
			}
			if err := q.Select(ctx, &gotRows, `SELECT id, sort_at FROM search_documents ORDER BY sort_at ASC, kind ASC, id ASC`); err != nil {
				t.Fatal(err)
			}
			var gotIDs []string
			for _, r := range gotRows {
				gotIDs = append(gotIDs, r.ID)
				if r.SortAt != wantSort[r.ID] {
					t.Errorf("%s sort_at = %d, want %d", r.ID, r.SortAt, wantSort[r.ID])
				}
			}
			if !slices.Equal(gotIDs, wantOrder) {
				t.Fatalf("sort_at order = %v, want %v", gotIDs, wantOrder)
			}

			// Duplicate (kind, id) must fail.
			if err := q.Exec(ctx, `INSERT INTO search_documents (kind, id, workspace_id, project_id, issue_id, page_id, title, body, sort_at) VALUES ('issue', 'i_old', 'w', 'p1', 'i_old', NULL, 'dup', '', 1)`); !store.Conflict(err) {
				t.Fatalf("duplicate (kind, id): expected conflict, got %v", err)
			}

			// Rolling-upgrade default: inserting without sort_at stores a live timestamp.
			before := store.Now() - 60_000
			if err := q.Exec(ctx, `INSERT INTO search_documents (kind, id, workspace_id, project_id, issue_id, page_id, title, body) VALUES ('issue', 'i_new', 'w', 'p1', 'i_new', NULL, 'dup', '')`); !store.Conflict(err) {
				t.Fatalf("expected conflict on existing row, got %v", err)
			}
			if err := q.Exec(ctx, `INSERT INTO issues (id, project_id, number, type_id, status_id, title, rank, created_at, updated_at) VALUES ('i_def', 'p1', 4, 't1', 's1', 'Def', 'd', 1, 1)`); err != nil {
				t.Fatal(err)
			}
			if err := q.Exec(ctx, `INSERT INTO search_documents (kind, id, workspace_id, project_id, issue_id, page_id, title, body) VALUES ('issue', 'i_def', 'w', 'p1', 'i_def', NULL, 'default row', '')`); err != nil {
				t.Fatal(err)
			}
			var defSort int64
			if err := q.Get(ctx, &defSort, `SELECT sort_at FROM search_documents WHERE kind = 'issue' AND id = 'i_def'`); err != nil {
				t.Fatal(err)
			}
			if defSort < before || defSort > store.Now()+60_000 {
				t.Fatalf("default sort_at = %d, expected near %d", defSort, store.Now())
			}
			if err := q.UnindexDoc(ctx, "issue", "i_def"); err != nil {
				t.Fatal(err)
			}

			p1, p2 := "p1", "p2"
			iOld := "i_old"
			if d == store.SQLite {
				var seqIDs []string
				if err := q.Select(ctx, &seqIDs, `SELECT id FROM search_documents ORDER BY seq ASC`); err != nil {
					t.Fatal(err)
				}
				if !slices.Equal(seqIDs, wantOrder) {
					t.Fatalf("SQLite seq order = %v, want %v", seqIDs, wantOrder)
				}

				// VACUUM must not renumber explicit INTEGER PRIMARY KEY seq values.
				type seqRow struct {
					ID  string `db:"id"`
					Seq int64  `db:"seq"`
				}
				var beforeVac, afterVac []seqRow
				if err := q.Select(ctx, &beforeVac, `SELECT id, seq FROM search_documents ORDER BY seq ASC`); err != nil {
					t.Fatal(err)
				}
				if err := q.Exec(ctx, `VACUUM`); err != nil {
					t.Fatal(err)
				}
				if err := q.Select(ctx, &afterVac, `SELECT id, seq FROM search_documents ORDER BY seq ASC`); err != nil {
					t.Fatal(err)
				}
				if !slices.Equal(beforeVac, afterVac) {
					t.Fatalf("VACUUM changed seq: before=%v after=%v", beforeVac, afterVac)
				}

				// Metadata updates must not fire search_documents_update (total_changes delta == 1).
				var triggerSQL string
				if err := q.Get(ctx, &triggerSQL, `SELECT sql FROM sqlite_master WHERE type = 'trigger' AND name = 'search_documents_update'`); err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(strings.ToUpper(triggerSQL), "UPDATE OF TITLE, BODY") {
					t.Fatalf("unexpected update trigger SQL: %s", triggerSQL)
				}
				if err := db.Tx(ctx, func(tx *store.Q) error {
					var cBefore, cAfter int
					if err := tx.Get(ctx, &cBefore, `SELECT total_changes()`); err != nil {
						return err
					}
					if err := tx.Exec(ctx, `UPDATE search_documents SET project_id = 'p2' WHERE kind = 'issue' AND id = 'i_old'`); err != nil {
						return err
					}
					if err := tx.Get(ctx, &cAfter, `SELECT total_changes()`); err != nil {
						return err
					}
					if cAfter-cBefore != 1 {
						t.Errorf("project_id update made %d row changes, want 1 (FTS trigger fired)", cAfter-cBefore)
					}
					return tx.Exec(ctx, `UPDATE search_documents SET project_id = 'p1' WHERE kind = 'issue' AND id = 'i_old'`)
				}); err != nil {
					t.Fatal(err)
				}

				// IndexDoc with unchanged title/body preserves seq and sort_at even when project_id changes.
				var oldSeq int64
				if err := q.Get(ctx, &oldSeq, `SELECT seq FROM search_documents WHERE kind = 'issue' AND id = 'i_old'`); err != nil {
					t.Fatal(err)
				}
				if err := q.IndexDoc(ctx, store.SearchDoc{Kind: "issue", ID: "i_old", WorkspaceID: "w", ProjectID: &p2, IssueID: &iOld, Title: "Old Lantern", SortAt: 9999}); err != nil {
					t.Fatal(err)
				}
				var gotMeta struct {
					Seq    int64 `db:"seq"`
					SortAt int64 `db:"sort_at"`
				}
				if err := q.Get(ctx, &gotMeta, `SELECT seq, sort_at FROM search_documents WHERE kind = 'issue' AND id = 'i_old'`); err != nil {
					t.Fatal(err)
				}
				if gotMeta.Seq != oldSeq || gotMeta.SortAt != 100 {
					t.Fatalf("metadata IndexDoc changed seq/sort_at: got %+v, want seq=%d sort_at=100", gotMeta, oldSeq)
				}

				// IndexDoc with changed title assigns a new highest seq, updates sort_at, and updates search_fts.
				var maxSeq int64
				if err := q.Get(ctx, &maxSeq, `SELECT MAX(seq) FROM search_documents`); err != nil {
					t.Fatal(err)
				}
				if err := q.IndexDoc(ctx, store.SearchDoc{Kind: "issue", ID: "i_old", WorkspaceID: "w", ProjectID: &p1, IssueID: &iOld, Title: "Fresh Beacon", SortAt: 1200}); err != nil {
					t.Fatal(err)
				}
				if err := q.Get(ctx, &gotMeta, `SELECT seq, sort_at FROM search_documents WHERE kind = 'issue' AND id = 'i_old'`); err != nil {
					t.Fatal(err)
				}
				if gotMeta.Seq <= maxSeq || gotMeta.SortAt != 1200 {
					t.Fatalf("text IndexDoc did not bump seq/sort_at: got %+v, prev maxSeq=%d", gotMeta, maxSeq)
				}
				if err := q.Exec(ctx, `INSERT INTO search_fts (search_fts) VALUES ('integrity-check')`); err != nil {
					t.Fatalf("search_fts integrity check failed: %v", err)
				}
				join, where, _, arg, _ := q.SearchClause("beacon")
				var found []string
				if err := q.Select(ctx, &found, `SELECT d.id FROM search_documents d `+join+` WHERE `+where+` ORDER BY search_fts.rowid DESC`, arg); err != nil {
					t.Fatal(err)
				}
				if !slices.Equal(found, []string{"i_old"}) {
					t.Fatalf("search after text update = %v, want [i_old]", found)
				}

				// Dump and Load preserve sort_at order in seq on SQLite.
				var dump bytes.Buffer
				if err := db.Dump(ctx, &dump); err != nil {
					t.Fatal(err)
				}
				restored := storetest.Empty(t, store.SQLite)
				if err := restored.Migrate(ctx); err != nil {
					t.Fatal(err)
				}
				if err := restored.Load(ctx, &dump, func(*store.Q) error { return nil }); err != nil {
					t.Fatal(err)
				}
				var loadedOrder []string
				if err := restored.Q().Select(ctx, &loadedOrder, `SELECT id FROM search_documents ORDER BY seq ASC`); err != nil {
					t.Fatal(err)
				}
				wantAfter := []string{"pg1", "i_mid", "c_unedit", "i_new", "c_edit", "i_old"}
				if !slices.Equal(loadedOrder, wantAfter) {
					t.Fatalf("restored SQLite seq order = %v, want %v", loadedOrder, wantAfter)
				}
			} else {
				var indexes []string
				if err := q.Select(ctx, &indexes, `SELECT indexname FROM pg_indexes WHERE schemaname = current_schema() AND tablename = 'search_documents' ORDER BY indexname`); err != nil {
					t.Fatal(err)
				}
				for _, need := range []string{"search_documents_project_sort", "search_documents_workspace_sort"} {
					if !slices.Contains(indexes, need) {
						t.Errorf("missing PostgreSQL index %s in %v", need, indexes)
					}
				}
				if err := q.IndexDoc(ctx, store.SearchDoc{Kind: "issue", ID: "i_old", WorkspaceID: "w", ProjectID: &p2, IssueID: &iOld, Title: "Old Lantern", SortAt: 9999}); err != nil {
					t.Fatal(err)
				}
				var gotSort int64
				if err := q.Get(ctx, &gotSort, `SELECT sort_at FROM search_documents WHERE kind = 'issue' AND id = 'i_old'`); err != nil {
					t.Fatal(err)
				}
				if gotSort != 100 {
					t.Fatalf("metadata IndexDoc changed sort_at to %d, want 100", gotSort)
				}
				if err := q.IndexDoc(ctx, store.SearchDoc{Kind: "issue", ID: "i_old", WorkspaceID: "w", ProjectID: &p1, IssueID: &iOld, Title: "Fresh Beacon", SortAt: 1200}); err != nil {
					t.Fatal(err)
				}
				if err := q.Get(ctx, &gotSort, `SELECT sort_at FROM search_documents WHERE kind = 'issue' AND id = 'i_old'`); err != nil {
					t.Fatal(err)
				}
				if gotSort != 1200 {
					t.Fatalf("text IndexDoc sort_at = %d, want 1200", gotSort)
				}
			}
		})
	}
}
