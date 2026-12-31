package store_test

import (
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/store"
	"github.com/emresimseeek/kura/internal/store/storetest"
)

func TestMigrateFromEmpty(t *testing.T) {
	var heads []string
	for _, d := range []store.Dialect{store.SQLite, store.Postgres} {
		t.Run(string(d), func(t *testing.T) {
			ctx, db := t.Context(), storetest.Empty(t, d)
			if v, err := db.Version(ctx); v != "" || err != nil {
				t.Fatalf("an empty database has version %q, %v", v, err)
			}
			if err := db.MigrateTo(ctx, "0000_unknown"); err == nil {
				t.Fatal("an unknown version was accepted")
			}
			if err := db.MigrateTo(ctx, "0001_core"); err != nil {
				t.Fatal(err)
			}
			if v, err := db.Version(ctx); v != "0001_core" || err != nil {
				t.Fatalf("got version %q, %v", v, err)
			}
			if err := db.Q().Insert(ctx, "settings", "key, value", "kept", "yes"); err != nil {
				t.Fatal(err)
			}
			if err := db.Migrate(ctx); err != nil {
				t.Fatal(err)
			}
			v, err := db.Version(ctx)
			if v <= "0001_core" || err != nil {
				t.Fatalf("got version %q, %v", v, err)
			}
			var kept string
			if err := db.Q().Get(ctx, &kept, `SELECT value FROM settings WHERE key = 'kept'`); err != nil || kept != "yes" {
				t.Fatalf("got %q, %v", kept, err)
			}

			// Both databases have the same tables with the same columns.
			var out strings.Builder
			if err := db.Dump(ctx, &out); err != nil {
				t.Fatal(err)
			}
			var tables []string
			for line := range strings.Lines(out.String()) {
				if strings.HasPrefix(line, "{") {
					tables = append(tables, line)
				}
			}
			if heads == nil {
				heads = tables
			} else if !slices.Equal(heads, tables) {
				t.Errorf("the databases differ:\n%v\n%v", heads, tables)
			}

			if d == store.SQLite {
				found, _ := filepath.Glob(db.Path + ".before-*")
				if len(found) != 1 {
					t.Fatalf("copies made before the migration: %v", found)
				}
				old, err := store.OpenFile(ctx, found[0])
				if err != nil {
					t.Fatal(err)
				}
				defer old.Close()
				if v, err := old.Version(ctx); v != "0001_core" || err != nil {
					t.Errorf("the copy has version %q, %v", v, err)
				}
			}
			// Data of a newer Kura is left alone.
			if err := db.Q().Insert(ctx, "schema_migrations", "version, applied_at", "9999_future", 1); err != nil {
				t.Fatal(err)
			}
			if err := db.Dump(ctx, &out); err == nil {
				t.Error("a newer database was dumped")
			}
		})
	}
}

// Several servers may start at the same time on a new PostgreSQL database.
func TestMigrateTogether(t *testing.T) {
	db := storetest.Empty(t, store.Postgres)
	// Connected beforehand, so that they really start together.
	var ready sync.WaitGroup
	ready.Add(8)
	var all sync.WaitGroup
	for range 8 {
		all.Go(func() {
			if err := db.Tx(t.Context(), func(*store.Q) error { ready.Done(); ready.Wait(); return nil }); err != nil {
				t.Error(err)
			}
			if err := db.Migrate(t.Context()); err != nil {
				t.Error(err)
			}
		})
	}
	all.Wait()
}

// The driver ignores options that it does not know, so they are checked here.
func TestSQLiteOptions(t *testing.T) {
	db, err := store.Open(t.Context(), "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for name, want := range map[string]string{"foreign_keys": "1", "journal_mode": "wal", "synchronous": "1", "busy_timeout": "10000"} {
		var got string
		if err := db.Q().Get(t.Context(), &got, "PRAGMA "+name); err != nil || got != want {
			t.Errorf("%s is %q, want %q (%v)", name, got, want, err)
		}
	}
}

// Changing the states of an agent takes a new column, which must lose neither
// a state nor the rows that belong to an issue.
func TestMigrateAgentStates(t *testing.T) {
	for _, d := range []store.Dialect{store.SQLite, store.Postgres} {
		t.Run(string(d), func(t *testing.T) {
			t.Parallel()
			ctx, db := t.Context(), storetest.Empty(t, d)
			if err := db.MigrateTo(ctx, "0007_fonts"); err != nil {
				t.Fatal(err)
			}
			q := db.Q()
			insert := func(table, columns string, args ...any) {
				t.Helper()
				if err := q.Insert(ctx, table, columns, args...); err != nil {
					t.Fatal(err)
				}
			}
			insert("workspaces", "id, slug, name, created_at, updated_at", "w", "w", "W", 1, 1)
			insert("projects", "id, workspace_id, key, name, rank, created_at, updated_at", "p", "w", "P", "P", "a", 1, 1)
			insert("issue_types", "id, project_id, name, level, rank", "t", "p", "Task", "standard", "a")
			insert("statuses", "id, project_id, name, slug, category, rank", "s", "p", "Todo", "todo", "todo", "a")
			states := []string{"", "needs_approval", "queued", "working", "not_started"}
			for i, state := range states {
				var stored, parent any
				if state != "" {
					stored, parent = state, "i0"
				}
				id := "i" + strconv.Itoa(i)
				insert("issues", "id, project_id, number, type_id, status_id, parent_id, title, agent_state, rank, created_at, updated_at", id, "p", i+1, "t", "s", parent, state, stored, "a", 1, 1)
				insert("comments", "id, issue_id, body, created_at", "c"+id, id, "text", 1)
			}
			insert("issue_links", "id, source_id, target_id, kind, created_at", "l", "i1", "i2", "blocks", 1)

			if err := db.Migrate(ctx); err != nil {
				t.Fatal(err)
			}
			for what, query := range map[string]string{
				"issues with their state": `SELECT COUNT(*) FROM issues WHERE COALESCE(agent_state, '') = title AND agent_seen_at IS NULL`,
				"comments":                `SELECT COUNT(*) FROM comments`,
				"children, and the parent when the link is there": `SELECT COUNT(*) FROM issues WHERE parent_id = 'i0' OR id IN (SELECT 'i0' FROM issue_links)`,
			} {
				var n int
				if err := q.Get(ctx, &n, query); err != nil || n != len(states) {
					t.Errorf("%s: %d, %v", what, n, err)
				}
			}
			for _, state := range []string{"quiet", "waiting"} {
				if err := q.Exec(ctx, `UPDATE issues SET agent_state = ? WHERE id = 'i3'`, state); err != nil {
					t.Error(err)
				}
			}
			if err := q.Exec(ctx, `UPDATE issues SET agent_state = 'unknown' WHERE id = 'i3'`); !store.Broken(err) {
				t.Errorf("an unknown state: %v", err)
			}
		})
	}
}

// Work that an agent has when the update comes gets a run, and nothing else does.
func TestMigrateRuns(t *testing.T) {
	for _, d := range []store.Dialect{store.SQLite, store.Postgres} {
		t.Run(string(d), func(t *testing.T) {
			t.Parallel()
			ctx, db := t.Context(), storetest.Empty(t, d)
			if err := db.MigrateTo(ctx, "0011_git_issues"); err != nil {
				t.Fatal(err)
			}
			q := db.Q()
			insert := func(table, columns string, args ...any) {
				t.Helper()
				if err := q.Insert(ctx, table, columns, args...); err != nil {
					t.Fatal(err)
				}
			}
			insert("workspaces", "id, slug, name, created_at, updated_at", "w", "w", "W", 1, 1)
			insert("projects", "id, workspace_id, key, name, rank, created_at, updated_at", "p", "w", "P", "P", "a", 1, 1)
			insert("issue_types", "id, project_id, name, level, rank", "t", "p", "Task", "standard", "a")
			insert("statuses", "id, project_id, name, slug, category, rank, waits_for_person", "s", "p", "Doing", "doing", "in_progress", "a", false)
			insert("statuses", "id, project_id, name, slug, category, rank, waits_for_person", "r", "p", "Review", "review", "in_progress", "b", true)
			n := 0
			issue := func(id, status string, state, claimed, resolved any) {
				n++
				insert("issues", "id, project_id, number, type_id, status_id, title, agent_state, claimed_at, agent_seen_at, resolved_at, rank, created_at, updated_at",
					id, "p", n, "t", status, id, state, claimed, claimed, resolved, "a", 1, 1)
			}
			for _, state := range []string{"working", "waiting", "quiet"} {
				issue(state, "s", state, 5, nil)
			}
			issue("queued", "s", "queued", nil, nil)
			issue("free", "s", nil, nil, nil)
			issue("in review", "r", "working", 5, nil)
			issue("finished", "s", "working", 5, 6)
			insert("questions", "id, issue_id, body, options, state, answer, created_at, closed_at", "q", "waiting", "Red?", "[]", "answered", "Yes", 5, 6)

			if err := db.Migrate(ctx); err != nil {
				t.Fatal(err)
			}
			var runs []string
			if err := q.Select(ctx, &runs, `SELECT issue_id FROM agent_runs WHERE ended_at IS NULL AND started_at = 5 AND last_seen_at = 5 ORDER BY id`); err != nil ||
				!slices.Equal(runs, []string{"quiet", "waiting", "working"}) {
				t.Errorf("the open runs are %v, %v", runs, err)
			}
			for what, query := range map[string]string{
				"the states":        `SELECT COUNT(*) FROM issues WHERE agent_state IS NOT NULL`,
				"a project as ever": `SELECT COUNT(*) + 5 FROM projects WHERE parent_done = 'off' AND archive_after_days = 0 AND NOT sprints_auto`,
				"an old answer":     `SELECT COUNT(*) + 5 FROM questions WHERE kind = 'question' AND approved IS NULL`,
				"a type as ever":    `SELECT COUNT(*) + 5 FROM issue_types WHERE plan_first_at IS NULL`,
			} {
				var n int
				if err := q.Get(ctx, &n, query); err != nil || n != 6 {
					t.Errorf("%s: %d, %v", what, n, err)
				}
			}
			if err := q.Exec(ctx, `UPDATE issues SET agent_state = 'stopped' WHERE id = 'working'`); err != nil {
				t.Error(err)
			}
			for what, query := range map[string]string{
				"a second open run":           `INSERT INTO agent_runs (id, issue_id, started_at) VALUES ('x', 'quiet', 9)`,
				"a run that ended for no end": `UPDATE agent_runs SET ended_at = 9 WHERE id = 'quiet'`,
				"a question with a yes":       `UPDATE questions SET approved = TRUE`,
				"a plan without a word":       `UPDATE questions SET kind = 'plan'`,
			} {
				if err := q.Exec(ctx, query); !store.Broken(err) {
					t.Errorf("%s: %v", what, err)
				}
			}
			if err := q.Exec(ctx, `UPDATE questions SET kind = 'plan', approved = FALSE`); err != nil {
				t.Error(err)
			}
		})
	}
}

// What 0013 adds has its rules in the database, and leaves pages as they were.
func TestMigratePlanning(t *testing.T) {
	for _, d := range []store.Dialect{store.SQLite, store.Postgres} {
		t.Run(string(d), func(t *testing.T) {
			t.Parallel()
			ctx, db := t.Context(), storetest.Empty(t, d)
			if err := db.MigrateTo(ctx, "0012_control"); err != nil {
				t.Fatal(err)
			}
			q := db.Q()
			run := func(query string) {
				t.Helper()
				if err := q.Exec(ctx, query); err != nil {
					t.Fatalf("%s: %v", query, err)
				}
			}
			run(`INSERT INTO users (id, kind, name, email, created_at, updated_at) VALUES ('u', 'human', 'Ada', 'ada@example.com', 1, 1)`)
			run(`INSERT INTO workspaces (id, slug, name, created_at, updated_at) VALUES ('w', 'w', 'W', 1, 1)`)
			run(`INSERT INTO projects (id, workspace_id, key, name, rank, created_at, updated_at) VALUES ('p', 'w', 'P', 'P', 'a', 1, 1)`)
			run(`INSERT INTO spaces (id, workspace_id, project_id, name, created_at, updated_at) VALUES ('s', 'w', 'p', 'P', 1, 1)`)
			for _, id := range []string{"old", "new"} {
				run(`INSERT INTO pages (id, space_id, title, rank, created_at, updated_at) VALUES ('` + id + `', 's', 'Page', 'a', 1, 1)`)
			}
			if err := db.Migrate(ctx); err != nil {
				t.Fatal(err)
			}
			run(`UPDATE pages SET replaced_by = 'new', confirmed_at = 2, confirmed_by = 'u', confirmed_revision = 1 WHERE id = 'old'`)
			run(`INSERT INTO reminders (id, user_id, page_id, remind_at, created_at) VALUES ('r', 'u', 'old', 5, 1)`)
			run(`INSERT INTO reminders (id, user_id, page_id, remind_at, told_at, created_at) VALUES ('told', 'u', 'old', 2, 2, 1)`)
			run(`INSERT INTO issue_templates (id, project_id, name, name_key, title, is_default, rank, created_at, updated_at) VALUES ('t', 'p', 'Bug', 'bug', 'Bug', TRUE, 'a', 1, 1)`)
			for what, query := range map[string]string{
				"a second open reminder":        `INSERT INTO reminders (id, user_id, page_id, remind_at, created_at) VALUES ('x', 'u', 'old', 6, 1)`,
				"a reminder of nothing":         `INSERT INTO reminders (id, user_id, remind_at, created_at) VALUES ('x', 'u', 6, 1)`,
				"one read before it was told":   `UPDATE reminders SET read_at = 3 WHERE id = 'r'`,
				"a second default":              `INSERT INTO issue_templates (id, project_id, name, name_key, title, is_default, rank, created_at, updated_at) VALUES ('x', 'p', 'Task', 'task', 'Task', TRUE, 'b', 1, 1)`,
				"a second one of the same name": `INSERT INTO issue_templates (id, project_id, name, name_key, title, rank, created_at, updated_at) VALUES ('x', 'p', 'BUG', 'bug', 'Bug', 'b', 1, 1)`,
				"a default with sub-issues":     `UPDATE issue_templates SET children = '[{}]'`,
				"a page in place of itself":     `UPDATE pages SET replaced_by = 'new' WHERE id = 'new'`,
				"a confirmation of no version":  `UPDATE pages SET confirmed_revision = NULL WHERE id = 'old'`,
			} {
				if err := q.Exec(ctx, query); !store.Broken(err) {
					t.Errorf("%s: %v", what, err)
				}
			}
			run(`DELETE FROM pages WHERE id = 'new'`)
			run(`DELETE FROM users WHERE id = 'u'`)
			var n int
			if err := q.Get(ctx, &n, `SELECT COUNT(*) FROM pages WHERE id = 'old' AND replaced_by IS NULL AND confirmed_by IS NULL AND confirmed_at = 2`); err != nil || n != 1 {
				t.Errorf("the page still points at what is gone, %v", err)
			}
			if err := q.Get(ctx, &n, `SELECT COUNT(*) FROM reminders`); err != nil || n != 0 {
				t.Errorf("%d reminders of nobody, %v", n, err)
			}
		})
	}
}

// What 0015 adds has its rules in the database, and the old agents and keys fit them.
func TestMigrateAgentPrograms(t *testing.T) {
	for _, d := range []store.Dialect{store.SQLite, store.Postgres} {
		t.Run(string(d), func(t *testing.T) {
			t.Parallel()
			ctx, db := t.Context(), storetest.Empty(t, d)
			if err := db.MigrateTo(ctx, "0014_oidc_identities"); err != nil {
				t.Fatal(err)
			}
			q := db.Q()
			run := func(query string) {
				t.Helper()
				if err := q.Exec(ctx, query); err != nil {
					t.Fatalf("%s: %v", query, err)
				}
			}
			run(`INSERT INTO users (id, kind, name, email, created_at, updated_at) VALUES ('u', 'human', 'Ada', 'ada@example.com', 1, 1)`)
			run(`INSERT INTO users (id, kind, owner_id, name, created_at, updated_at) VALUES ('a', 'agent', 'u', 'Agent', 1, 1)`)
			run(`INSERT INTO api_keys (id, user_id, name, prefix, key_hash, scopes, created_at) VALUES ('k', 'a', 'Key', 'kura_', 'h', 'read', 1)`)
			if err := db.MigrateTo(ctx, "0015_agent_programs"); err != nil {
				t.Fatal(err)
			}
			run(`INSERT INTO users (id, kind, owner_id, program_of, name, created_at, updated_at) VALUES ('b', 'agent', 'u', 'a', 'Second', 1, 1)`)
			run(`INSERT INTO agent_programs (agent_id, program, user_id, created_at) VALUES ('a', 'first', 'a', 1), ('a', 'second', 'b', 1), ('a', 'third', 'b', 1)`)
			for what, query := range map[string]string{
				"a person below an agent":     `UPDATE users SET program_of = 'a' WHERE id = 'u'`,
				"an agent below itself":       `UPDATE users SET program_of = 'a' WHERE id = 'a'`,
				"one program in two accounts": `INSERT INTO agent_programs (agent_id, program, user_id, created_at) VALUES ('a', 'second', 'a', 1)`,
				"tokens of no run":            `INSERT INTO run_usage (run_id, session, model, helper, updated_at) VALUES ('x', 's', 'm', FALSE, 1)`,
			} {
				if err := q.Exec(ctx, query); !store.Broken(err) {
					t.Errorf("%s: %v", what, err)
				}
			}
			var n int
			if err := q.Get(ctx, &n, `SELECT COUNT(*) FROM api_keys WHERE own_names`); err != nil || n != 1 {
				t.Errorf("%d keys give names, %v", n, err)
			}
			run(`DELETE FROM users WHERE id = 'b'`)
			if err := q.Get(ctx, &n, `SELECT COUNT(*) FROM agent_programs`); err != nil || n != 1 {
				t.Errorf("%d programs are left, %v", n, err)
			}
		})
	}
}

// What an agent runs is found in its names, but only programs that Kura knows have a mark.
func TestMigrateProgramOfAgents(t *testing.T) {
	for _, d := range []store.Dialect{store.SQLite, store.Postgres} {
		t.Run(string(d), func(t *testing.T) {
			t.Parallel()
			ctx, db := t.Context(), storetest.Empty(t, d)
			if err := db.MigrateTo(ctx, "0016_waiting_statuses"); err != nil {
				t.Fatal(err)
			}
			q := db.Q()
			run := func(query string) {
				t.Helper()
				if err := q.Exec(ctx, query); err != nil {
					t.Fatalf("%s: %v", query, err)
				}
			}
			run(`INSERT INTO users (id, kind, name, email, created_at, updated_at) VALUES ('person', 'human', 'Codex', 'ada@example.com', 1, 1)`)
			run(`INSERT INTO users (id, kind, owner_id, name, created_at, updated_at) VALUES
				('named', 'agent', 'person', ' Claude Code', 1, 1), ('one', 'agent', 'person', 'Agent', 1, 1),
				('script', 'agent', 'person', 'Agent', 1, 1), ('several', 'agent', 'person', 'Agent', 1, 1)`)
			run(`INSERT INTO users (id, kind, owner_id, program_of, name, created_at, updated_at) VALUES
				('below', 'agent', 'person', 'one', 'My Cursor', 1, 1), ('check', 'agent', 'person', 'one', 'check', 1, 1)`)
			run(`INSERT INTO agent_programs (agent_id, program, user_id, created_at) VALUES
				('named', 'zed', 'named', 1), ('one', 'codex', 'one', 1), ('one', 'cursor', 'below', 1), ('one', 'check', 'check', 1),
				('script', 'probe', 'script', 1), ('several', 'codex', 'several', 1), ('several', 'zed', 'several', 1)`)
			if err := db.Migrate(ctx); err != nil {
				t.Fatal(err)
			}
			var rows []struct {
				ID      string `db:"id"`
				Program string `db:"program"`
			}
			if err := q.Select(ctx, &rows, `SELECT id, COALESCE(program, '') AS program FROM users ORDER BY id`); err != nil {
				t.Fatal(err)
			}
			got := map[string]string{}
			for _, r := range rows {
				got[r.ID] = r.Program
			}
			want := map[string]string{"person": "", "named": "claude code", "one": "codex", "below": "cursor", "check": "", "script": "", "several": ""}
			if !maps.Equal(got, want) {
				t.Errorf("the programs are %v, want %v", got, want)
			}
		})
	}
}

// The switch for dates used to write empty standards. Only those become the new
// switch, and nothing that a person wrote is touched.
func TestMigrateDates(t *testing.T) {
	const dates, gap = `["start_date","due_date"]`, `[{"kind":"field","name":"due_date"}]`
	for _, d := range []store.Dialect{store.SQLite, store.Postgres} {
		t.Run(string(d), func(t *testing.T) {
			t.Parallel()
			ctx, db := t.Context(), storetest.Empty(t, d)
			if err := db.MigrateTo(ctx, "0008_agents"); err != nil {
				t.Fatal(err)
			}
			q := db.Q()
			insert := func(table, columns string, args ...any) {
				t.Helper()
				if err := q.Insert(ctx, table, columns, args...); err != nil {
					t.Fatal(err)
				}
			}
			for _, w := range []string{"off", "on"} {
				insert("workspaces", "id, slug, name, standards_enabled, created_at, updated_at", w, w, w, w == "on", 1, 1)
				insert("issue_standards", "id, workspace_id, type_name, type_key, body, created_at, updated_at", w, w, "Task", "task", "## Why", 1, 1)
			}
			cases := []struct {
				id, workspace, body, fields string
				asks                        any
				created                     int
				// What is there afterwards, and how many standards of its own.
				dates, standards string
				own              int
			}{
				{"switched", "off", "", dates, 100, 100, "on", "inherit", 0},
				{"checks", "on", "", dates, 100, 100, "on", "off", 0},
				{"text", "off", "## Mine", dates, 100, 100, "inherit", "on", 2},
				{"more", "off", "", `["priority","start_date","due_date"]`, 100, 100, "inherit", "on", 2},
				{"all", "off", "", dates, nil, 100, "inherit", "on", 2},
				{"later", "off", "", dates, 300, 300, "inherit", "on", 2},
			}
			for _, c := range cases {
				insert("projects", "id, workspace_id, key, name, rank, standards, standards_from, created_at, updated_at", c.id, c.workspace, c.id, c.id, "a", "on", 101, 1, 1)
				insert("statuses", "id, project_id, name, slug, category, rank", c.id, c.id, "Todo", "todo", "todo", "a")
				insert("issue_types", "id, project_id, name, level, rank", c.id, c.id, "Task", "standard", "a")
				insert("issue_types", "id, project_id, name, level, rank", c.id+"-part", c.id, "Subtask", "subtask", "b")
				insert("issue_standards", "id, type_id, body, required_fields, asks_from, created_at, updated_at", c.id, c.id, c.body, c.fields, c.asks, c.created, c.created)
				insert("issue_standards", "id, type_id, body, asks_from, created_at, updated_at", c.id+"-part", c.id+"-part", "", 100, 100, 100)
				insert("issues", "id, project_id, number, type_id, status_id, title, standard_missing, rank, created_at, updated_at", c.id, c.id, 1, c.id, c.id, "New", gap, "a", 400, 1)
				insert("spaces", "id, workspace_id, project_id, name, created_at, updated_at", c.id, c.workspace, c.id, c.id, 1, 1)
				insert("pages", "id, space_id, title, body, standard_missing, rank, created_at, updated_at", c.id, c.id, "Plan", "", `[{"kind":"section","name":"Goal"}]`, "a", 1, 1)
			}
			if err := db.Migrate(ctx); err != nil {
				t.Fatal(err)
			}
			for _, c := range cases {
				var got struct {
					Dates     string
					Since     *int64
					Standards string
					Own       int
					Issues    int
					Pages     int
				}
				if err := q.Get(ctx, &got, `SELECT p.dates, p.dates_since AS since, p.standards,
					(SELECT COUNT(*) FROM issue_standards st JOIN issue_types t ON t.id = st.type_id WHERE t.project_id = p.id) AS own,
					(SELECT COUNT(*) FROM issues i WHERE i.project_id = p.id AND i.standard_missing IS NOT NULL) AS issues,
					(SELECT COUNT(*) FROM pages pg WHERE pg.space_id = p.id AND pg.standard_missing IS NOT NULL) AS pages
					FROM projects p WHERE p.id = ?`, c.id); err != nil {
					t.Fatal(err)
				}
				moved := c.dates == "on"
				if got.Dates != c.dates || got.Standards != c.standards || got.Own != c.own || got.Issues != 1 || (got.Pages == 0) != moved ||
					(got.Since != nil) != moved || (moved && *got.Since != 101) {
					t.Errorf("%s: %+v", c.id, got)
				}
			}
		})
	}
}

// Splitting the old shared project team into personal trees sets team_of to the agent owner,
// drops cross-owner parent links, collapses extra roots under the first by position then id,
// and keeps roles, purpose, duty, overrides, and agent_proposals.node_id intact.
func TestMigratePersonalTeams(t *testing.T) {
	for _, d := range []store.Dialect{store.SQLite, store.Postgres} {
		t.Run(string(d), func(t *testing.T) {
			t.Parallel()
			ctx, db := t.Context(), storetest.Empty(t, d)
			if err := db.MigrateTo(ctx, "0027_job_summary"); err != nil {
				t.Fatal(err)
			}
			q := db.Q()
			run := func(query string, args ...any) {
				t.Helper()
				if err := q.Exec(ctx, query, args...); err != nil {
					t.Fatalf("%s: %v", query, err)
				}
			}
			run(`INSERT INTO users (id, kind, name, email, created_at, updated_at) VALUES
				('nora', 'human', 'Nora', 'nora@example.com', 1, 1),
				('ada', 'human', 'Ada', 'ada@example.com', 1, 1),
				('mia', 'human', 'Mia', 'mia@example.com', 1, 1)`)
			run(`INSERT INTO users (id, kind, owner_id, name, created_at, updated_at) VALUES
				('a1', 'agent', 'ada', 'Ada Lead', 1, 1),
				('a2', 'agent', 'ada', 'Ada Worker', 1, 1),
				('n1', 'agent', 'nora', 'Nora One', 1, 1),
				('n2', 'agent', 'nora', 'Nora Two', 1, 1),
				('n3', 'agent', 'nora', 'Nora Three', 1, 1),
				('n4', 'agent', 'nora', 'Nora Four', 1, 1),
				('m1', 'agent', 'mia', 'Mia One', 1, 1),
				('m2', 'agent', 'mia', 'Mia Two', 1, 1)`)
			run(`INSERT INTO workspaces (id, slug, name, created_at, updated_at) VALUES ('w', 'w', 'W', 1, 1)`)
			run(`INSERT INTO projects (id, workspace_id, key, name, rank, created_at, updated_at) VALUES ('p', 'w', 'P', 'P', 'a', 1, 1)`)

			// Mixed 3-person tree:
			// a1 (ada, root, pos 0)
			//   n_b (nora, pos 1)
			//     m1 (mia, pos 0)
			//       n_a (nora, pos 0)  -> becomes Nora's root (pos 0 < pos 1)
			//     n_child (nora, pos 2) -> stays under n_b
			//   a2 (ada, pos 1)
			//     m2 (mia, pos 0)
			//     n_c (nora, pos 1)    -> tie on pos 1 with n_b; id 'n_b' < 'n_c' so n_b stays before n_c
			insertNode := func(id, role, agentID string, parent any, pos int, purpose, duty string, model, instr any) {
				run(`INSERT INTO team_nodes (id, project_id, role, agent_id, parent_id, position, purpose, duty, model, instructions, created_at, updated_at)
					VALUES (?, 'p', ?, ?, ?, ?, ?, ?, ?, ?, 1, 1)`, id, role, agentID, parent, pos, purpose, duty, model, instr)
			}
			insertNode("a1", "AdaTop", "a1", nil, 0, "Ada lead", "divides", "m-ada", "keep ada")
			insertNode("n_b", "NoraB", "n1", "a1", 1, "Nora mid", "auto", "m-n1", "keep n1")
			insertNode("m1", "MiaTop", "m1", "n_b", 0, "Mia lead", "works", "m-m1", "keep m1")
			insertNode("n_a", "NoraA", "n2", "m1", 0, "Nora first", "works", "m-n2", "keep n2")
			insertNode("n_child", "NoraChild", "n3", "n_b", 2, "Nora sub", "works", nil, nil)
			insertNode("a2", "AdaSub", "a2", "a1", 1, "Ada worker", "works", nil, nil)
			insertNode("m2", "MiaSub", "m2", "a2", 0, "Mia worker", "works", nil, nil)
			insertNode("n_c", "NoraC", "n4", "a2", 1, "Nora tied", "works", "m-n4", "keep n4")

			run(`INSERT INTO agent_proposals (id, project_id, proposed_by, role, program, state, node_id, created_at)
				VALUES ('prop1', 'p', 'a1', 'QA', 'codex', 'accepted', 'n_b', 1)`)

			if err := db.Migrate(ctx); err != nil {
				t.Fatal(err)
			}

			var rows []struct {
				ID           string  `db:"id"`
				TeamOf       string  `db:"team_of"`
				ParentID     *string `db:"parent_id"`
				Role         string  `db:"role"`
				Purpose      string  `db:"purpose"`
				Duty         string  `db:"duty"`
				Model        *string `db:"model"`
				Instructions *string `db:"instructions"`
			}
			if err := q.Select(ctx, &rows, `SELECT id, team_of, parent_id, role, purpose, duty, model, instructions FROM team_nodes ORDER BY id`); err != nil {
				t.Fatal(err)
			}
			if len(rows) != 8 {
				t.Fatalf("expected 8 rows kept, got %d", len(rows))
			}
			byID := map[string]struct {
				teamOf, parent, role, purpose, duty, model, instr string
			}{}
			for _, r := range rows {
				p, m, ins := "", "", ""
				if r.ParentID != nil {
					p = *r.ParentID
				}
				if r.Model != nil {
					m = *r.Model
				}
				if r.Instructions != nil {
					ins = *r.Instructions
				}
				byID[r.ID] = struct{ teamOf, parent, role, purpose, duty, model, instr string }{
					r.TeamOf, p, r.Role, r.Purpose, r.Duty, m, ins,
				}
			}
			want := map[string]struct {
				teamOf, parent, role, purpose, duty, model, instr string
			}{
				"a1":      {"ada", "", "AdaTop", "Ada lead", "divides", "m-ada", "keep ada"},
				"a2":      {"ada", "a1", "AdaSub", "Ada worker", "works", "", ""},
				"m1":      {"mia", "", "MiaTop", "Mia lead", "works", "m-m1", "keep m1"},
				"m2":      {"mia", "m1", "MiaSub", "Mia worker", "works", "", ""},
				"n_a":     {"nora", "", "NoraA", "Nora first", "works", "m-n2", "keep n2"},
				"n_b":     {"nora", "n_a", "NoraB", "Nora mid", "auto", "m-n1", "keep n1"},
				"n_c":     {"nora", "n_a", "NoraC", "Nora tied", "works", "m-n4", "keep n4"},
				"n_child": {"nora", "n_b", "NoraChild", "Nora sub", "works", "", ""},
			}
			for id, w := range want {
				if byID[id] != w {
					t.Errorf("node %s: got %+v, want %+v", id, byID[id], w)
				}
			}
			var propNode *string
			if err := q.Get(ctx, &propNode, `SELECT node_id FROM agent_proposals WHERE id = 'prop1'`); err != nil || propNode == nil || *propNode != "n_b" {
				t.Errorf("agent_proposals.node_id = %v, %v; want n_b", propNode, err)
			}
			// Unique root per (project_id, team_of) holds.
			if err := q.Exec(ctx, `INSERT INTO team_nodes (id, project_id, team_of, role, agent_id, parent_id, position, created_at, updated_at)
				VALUES ('dup_root', 'p', 'ada', 'Dup', 'm1', NULL, 0, 1, 1)`); !store.Broken(err) {
				t.Errorf("second root for ada should fail: %v", err)
			}
		})
	}
}

func TestDropRunUsage(t *testing.T) {
	for _, d := range []store.Dialect{store.SQLite, store.Postgres} {
		t.Run(string(d), func(t *testing.T) {
			t.Parallel()
			ctx, db := t.Context(), storetest.Empty(t, d)
			if err := db.MigrateTo(ctx, "0027_job_summary"); err != nil {
				t.Fatal(err)
			}
			q := db.Q()
			for _, query := range []string{
				`INSERT INTO workspaces (id, name, slug, created_at, updated_at) VALUES ('w', 'W', 'w', 1, 1)`,
				`INSERT INTO projects (id, workspace_id, key, name, rank, created_at, updated_at) VALUES ('p', 'w', 'P', 'P', 'a', 1, 1)`,
				`INSERT INTO statuses (id, project_id, name, slug, category, rank) VALUES ('s', 'p', 'Todo', 'todo', 'todo', 'a')`,
				`INSERT INTO issue_types (id, project_id, name, level, rank) VALUES ('t', 'p', 'Task', 'standard', 'a')`,
				`INSERT INTO issues (id, project_id, number, type_id, status_id, title, rank, created_at, updated_at) VALUES ('i', 'p', 1, 't', 's', 'One', 'a', 1, 1)`,
				`INSERT INTO agent_runs (id, issue_id, started_at) VALUES ('r', 'i', 1)`,
				`INSERT INTO run_usage (run_id, session, model, helper, output, updated_at) VALUES ('r', 'hash', 'm', FALSE, 42, 1)`,
				`INSERT INTO agent_jobs (id, issue_id, project_id, reason, state, created_at) VALUES ('j', 'i', 'p', 'assigned', 'done', 1)`,
				`INSERT INTO agent_job_usage (job_id, attempt, model, helper, input, output, updated_at) VALUES ('j', 1, 'm', FALSE, 10, 20, 1)`,
			} {
				if err := q.Exec(ctx, query); err != nil {
					t.Fatalf("%s: %v", query, err)
				}
			}
			if err := db.Migrate(ctx); err != nil {
				t.Fatal(err)
			}
			var n int
			if err := q.Get(ctx, &n, `SELECT COUNT(*) FROM agent_job_usage WHERE job_id = 'j' AND output = 20`); err != nil || n != 1 {
				t.Fatalf("agent_job_usage row lost: %d, %v", n, err)
			}
			if err := q.Exec(ctx, `SELECT 1 FROM run_usage`); err == nil {
				t.Fatal("run_usage table still exists after migration 0029")
			}
			if err := q.Get(ctx, &n, `SELECT COUNT(*) FROM schema_migrations WHERE version = '0029_drop_run_usage'`); err != nil || n != 1 {
				t.Fatalf("migration 0029 not recorded: %d, %v", n, err)
			}
		})
	}
}

func TestMigrateAgentTypes(t *testing.T) {
	for _, d := range []store.Dialect{store.SQLite, store.Postgres} {
		t.Run(string(d), func(t *testing.T) {
			t.Parallel()
			ctx, db := t.Context(), storetest.Empty(t, d)
			if err := db.MigrateTo(ctx, "0029_drop_run_usage"); err != nil {
				t.Fatal(err)
			}
			q := db.Q()
			for _, query := range []string{
				`INSERT INTO users (id, kind, email, name, created_at, updated_at) VALUES ('nora', 'human', 'nora@example.com', 'Nora', 1, 1)`,
				`INSERT INTO users (id, kind, owner_id, name, created_at, updated_at) VALUES ('setup', 'agent', 'nora', 'A', 1, 1), ('placed', 'agent', 'nora', 'B', 1, 1), ('key', 'agent', 'nora', 'C', 1, 1)`,
				`INSERT INTO users (id, kind, owner_id, program_of, name, created_at, updated_at) VALUES ('setup_name', 'agent', 'nora', 'setup', 'A2', 1, 1), ('key_name', 'agent', 'nora', 'key', 'C2', 1, 1)`,
				`INSERT INTO workspaces (id, name, slug, created_at, updated_at) VALUES ('w', 'W', 'w', 1, 1)`,
				`INSERT INTO projects (id, workspace_id, key, name, rank, created_at, updated_at) VALUES ('p', 'w', 'P', 'P', 'a', 1, 1)`,
				`INSERT INTO agent_setups (agent_id, program) VALUES ('setup', 'codex')`,
				`INSERT INTO team_nodes (id, project_id, team_of, role, agent_id, created_at, updated_at) VALUES ('n', 'p', 'nora', 'B', 'placed', 1, 1)`,
			} {
				if err := q.Exec(ctx, query); err != nil {
					t.Fatalf("%s: %v", query, err)
				}
			}
			if err := db.Migrate(ctx); err != nil {
				t.Fatal(err)
			}
			for id, want := range map[string]string{"nora": "", "setup": "runner", "setup_name": "runner", "placed": "runner", "key": "program", "key_name": "program"} {
				var got string
				if err := q.Get(ctx, &got, `SELECT COALESCE(agent_type, '') FROM users WHERE id = ?`, id); err != nil || got != want {
					t.Errorf("%s: agent_type = %q, %v; want %q", id, got, err, want)
				}
			}
		})
	}
}

func TestMigrateQuestionsMailbox(t *testing.T) {
	for _, d := range []store.Dialect{store.SQLite, store.Postgres} {
		t.Run(string(d), func(t *testing.T) {
			t.Parallel()
			ctx, db := t.Context(), storetest.Empty(t, d)
			if err := db.MigrateTo(ctx, "0038_talk_questions"); err != nil {
				t.Fatal(err)
			}
			q := db.Q()
			for _, query := range []string{
				`INSERT INTO users (id, kind, email, name, created_at, updated_at) VALUES ('nora', 'human', 'nora@example.com', 'Nora', 1, 1)`,
				`INSERT INTO users (id, kind, owner_id, agent_type, name, created_at, updated_at) VALUES ('bot', 'agent', 'nora', 'runner', 'Bot', 1, 1)`,
				`INSERT INTO workspaces (id, name, slug, created_at, updated_at) VALUES ('w', 'W', 'w', 1, 1)`,
				`INSERT INTO projects (id, workspace_id, key, name, rank, created_at, updated_at) VALUES ('p', 'w', 'P', 'P', 'a', 1, 1)`,
				`INSERT INTO statuses (id, project_id, name, slug, category, rank) VALUES ('s', 'p', 'Todo', 'todo', 'todo', 'a')`,
				`INSERT INTO issue_types (id, project_id, name, level, rank) VALUES ('t', 'p', 'Task', 'standard', 'a')`,
				`INSERT INTO issues (id, project_id, number, type_id, status_id, title, rank, created_at, updated_at) VALUES ('i1', 'p', 1, 't', 's', 'One', 'a', 1, 1)`,
				`INSERT INTO issues (id, project_id, number, type_id, status_id, title, rank, created_at, updated_at) VALUES ('i2', 'p', 2, 't', 's', 'Two', 'b', 1, 1)`,
				`INSERT INTO project_talks (id, project_id, agent_id, created_at, updated_at) VALUES ('talk1', 'p', 'bot', 1, 1)`,
				`INSERT INTO questions (id, issue_id, kind, asked_by, body, options, state, created_at) VALUES ('q-open', 'i1', 'question', 'bot', 'Open?', '["A","B"]', 'open', 10)`,
				`INSERT INTO questions (id, issue_id, kind, asked_by, body, options, state, answer, answered_by, created_at, closed_at) VALUES ('q-ans', 'i2', 'question', 'bot', 'Done?', '["A","B"]', 'answered', 'A', 'nora', 5, 6)`,
				`INSERT INTO talk_questions (question_id, talk_id, project_id, issue_id, created_at) VALUES ('q-open', 'talk1', 'p', 'i1', 10)`,
			} {
				if err := q.Exec(ctx, query); err != nil {
					t.Fatalf("%s: %v", query, err)
				}
			}
			if err := db.Migrate(ctx); err != nil {
				t.Fatal(err)
			}
			var checks []struct {
				name, sql string
				want      int
			}
			checks = append(checks,
				struct {
					name, sql string
					want      int
				}{"open question preserved with holds=true", `SELECT COUNT(*) FROM questions WHERE id = 'q-open' AND state = 'open' AND holds = TRUE AND waits_for_asker = FALSE AND project_id IS NULL`, 1},
				struct {
					name, sql string
					want      int
				}{"answered question preserved", `SELECT COUNT(*) FROM questions WHERE id = 'q-ans' AND state = 'answered' AND answer = 'A'`, 1},
				struct {
					name, sql string
					want      int
				}{"talk_questions row survived SQLite rebuild", `SELECT COUNT(*) FROM talk_questions WHERE question_id = 'q-open' AND talk_id = 'talk1' AND issue_id = 'i1'`, 1},
			)
			for _, c := range checks {
				var got int
				if err := q.Get(ctx, &got, c.sql); err != nil || got != c.want {
					t.Errorf("%s: got %d (%v), want %d", c.name, got, err, c.want)
				}
			}

			// Allowed inserts: standalone question, two non-holding open questions on i1, standalone talk_questions, mailbox_items.
			for _, good := range []string{
				`INSERT INTO questions (id, issue_id, project_id, kind, asked_by, to_user, body, options, state, for_person, holds, created_at) VALUES ('q-alone', NULL, 'p', 'question', 'bot', 'nora', 'Alone?', '["A","B"]', 'open', TRUE, FALSE, 11)`,
				`INSERT INTO questions (id, issue_id, project_id, kind, asked_by, to_user, body, options, state, for_person, holds, created_at) VALUES ('q-nh1', 'i1', NULL, 'question', 'bot', 'nora', 'NH1?', '["A","B"]', 'open', TRUE, FALSE, 12)`,
				`INSERT INTO questions (id, issue_id, project_id, kind, asked_by, to_user, body, options, state, for_person, holds, created_at) VALUES ('q-nh2', 'i1', NULL, 'question', 'bot', 'nora', 'NH2?', '["A","B"]', 'open', TRUE, FALSE, 13)`,
				`INSERT INTO talk_questions (question_id, talk_id, project_id, issue_id, created_at) VALUES ('q-alone', 'talk1', 'p', NULL, 11)`,
				`INSERT INTO question_texts (id, question_id, author_id, body, created_at) VALUES ('qt1', 'q-alone', 'nora', 'Which?', 12)`,
				`INSERT INTO mailbox_items (user_id, item, session, held_until, woken_at) VALUES ('nora', 'q-alone:0', 's1', 100, 50)`,
				`INSERT INTO mailbox_items (user_id, item, session, held_until, woken_at) VALUES ('nora', 'q-alone:1', 's1', 100, 60)`,
			} {
				if err := q.Exec(ctx, good); err != nil {
					t.Errorf("good SQL failed (%s): %v", good, err)
				}
			}

			// Rejected inserts/constraints.
			for name, bad := range map[string]string{
				"both issue and project":       `INSERT INTO questions (id, issue_id, project_id, kind, body, options, state, holds, created_at) VALUES ('b1', 'i1', 'p', 'question', '?', '[]', 'open', FALSE, 1)`,
				"neither issue nor project":    `INSERT INTO questions (id, issue_id, project_id, kind, body, options, state, holds, created_at) VALUES ('b2', NULL, NULL, 'question', '?', '[]', 'open', FALSE, 1)`,
				"standalone holds":             `INSERT INTO questions (id, issue_id, project_id, kind, body, options, state, holds, created_at) VALUES ('b3', NULL, 'p', 'question', '?', '[]', 'open', TRUE, 1)`,
				"standalone plan":              `INSERT INTO questions (id, issue_id, project_id, kind, body, options, state, holds, created_at) VALUES ('b4', NULL, 'p', 'plan', 'Plan', '[]', 'open', FALSE, 1)`,
				"second open holding question": `INSERT INTO questions (id, issue_id, project_id, kind, body, options, state, holds, created_at) VALUES ('b5', 'i1', NULL, 'question', '?', '[]', 'open', TRUE, 1)`,
				"waits_for_asker on answered":  `INSERT INTO questions (id, issue_id, project_id, kind, body, options, state, answer, holds, waits_for_asker, created_at, closed_at) VALUES ('b6', 'i2', NULL, 'question', '?', '[]', 'answered', 'Yes', FALSE, TRUE, 1, 2)`,
				"duplicate mailbox item":       `INSERT INTO mailbox_items (user_id, item, session, woken_at) VALUES ('nora', 'q-alone:0', 's2', 70)`,
			} {
				if err := q.Exec(ctx, bad); !store.Broken(err) {
					t.Errorf("%s: expected constraint error, got %v", name, err)
				}
			}
		})
	}
}

func TestMigration0065QuestionReceivers(t *testing.T) {
	for _, d := range []store.Dialect{store.SQLite, store.Postgres} {
		t.Run(string(d), func(t *testing.T) {
			t.Parallel()
			ctx, db := t.Context(), storetest.Empty(t, d)
			if err := db.MigrateTo(ctx, "0063_wake_issue_holders"); err != nil {
				t.Fatal(err)
			}
			q := db.Q()
			for _, sql := range []string{
				`INSERT INTO users (id, kind, email, name, created_at, updated_at) VALUES ('nora', 'human', 'nora@example.com', 'Nora', 1, 1)`,
				`INSERT INTO users (id, kind, email, name, created_at, updated_at) VALUES ('ben', 'human', 'ben@example.com', 'Ben', 1, 1)`,
				`INSERT INTO workspaces (id, name, slug, created_at, updated_at) VALUES ('w', 'W', 'w', 1, 1)`,
				`INSERT INTO projects (id, workspace_id, key, name, rank, created_at, updated_at) VALUES ('p', 'w', 'P', 'P', 'a', 1, 1)`,
				`INSERT INTO questions (id, issue_id, project_id, kind, asked_by, to_user, body, options, state, for_person, holds, created_at) VALUES ('q-old', NULL, 'p', 'question', 'nora', 'ben', 'Old?', '[]', 'open', TRUE, FALSE, 1)`,
				`INSERT INTO question_texts (id, question_id, author_id, body, created_at) VALUES ('qt-old', 'q-old', 'ben', 'Detail?', 2)`,
			} {
				if err := q.Exec(ctx, sql); err != nil {
					t.Fatalf("seed failed (%s): %v", sql, err)
				}
			}
			if err := db.Migrate(ctx); err != nil {
				t.Fatal(err)
			}
			var waitFor string
			if err := q.Get(ctx, &waitFor, `SELECT wait_for FROM questions WHERE id = 'q-old'`); err != nil || waitFor != "one" {
				t.Fatalf("old question wait_for = %q (%v), want one", waitFor, err)
			}
			var forAsker bool
			if err := q.Get(ctx, &forAsker, `SELECT for_asker FROM question_texts WHERE id = 'qt-old'`); err != nil || forAsker {
				t.Fatalf("old question_text for_asker = %v (%v), want false", forAsker, err)
			}
			var count int
			if err := q.Get(ctx, &count, `SELECT COUNT(*) FROM question_receivers WHERE question_id = 'q-old'`); err != nil || count != 0 {
				t.Fatalf("old question should have 0 receiver rows, got %d (%v)", count, err)
			}
			// Two rows including multiple NULL user_ids after deletion are allowed.
			for _, good := range []string{
				`INSERT INTO question_receivers (question_id, user_id, position, answer) VALUES ('q-old', NULL, 0, 'First')`,
				`INSERT INTO question_receivers (question_id, user_id, position, answer) VALUES ('q-old', NULL, 1, 'Second')`,
				`INSERT INTO question_receivers (question_id, user_id, position) VALUES ('q-old', 'ben', 2)`,
			} {
				if err := q.Exec(ctx, good); err != nil {
					t.Fatalf("good SQL failed (%s): %v", good, err)
				}
			}
			for name, bad := range map[string]string{
				"duplicate user":     `INSERT INTO question_receivers (question_id, user_id, position) VALUES ('q-old', 'ben', 3)`,
				"duplicate position": `INSERT INTO question_receivers (question_id, user_id, position) VALUES ('q-old', 'nora', 2)`,
				"invalid wait_for":   `INSERT INTO questions (id, issue_id, project_id, kind, body, options, state, holds, wait_for, created_at) VALUES ('q-bad', NULL, 'p', 'question', '?', '[]', 'open', FALSE, 'some', 2)`,
			} {
				if err := q.Exec(ctx, bad); !store.Broken(err) {
					t.Errorf("%s: expected constraint error, got %v", name, err)
				}
			}
		})
	}
}

// A message that lay unread on an ended job of a resolved issue for more than a day
// before the update is history: it must send nothing. Everything else stays unread.
func TestMigrateUnreadAgentMessages(t *testing.T) {
	for _, d := range []store.Dialect{store.SQLite, store.Postgres} {
		t.Run(string(d), func(t *testing.T) {
			t.Parallel()
			ctx, db := t.Context(), storetest.Empty(t, d)
			if err := db.MigrateTo(ctx, "0103_undelivered_agent_messages"); err != nil {
				t.Fatal(err)
			}
			q := db.Q()
			insert := func(table, columns string, args ...any) {
				t.Helper()
				if err := q.Insert(ctx, table, columns, args...); err != nil {
					t.Fatal(err)
				}
			}
			insert("workspaces", "id, slug, name, created_at, updated_at", "w", "w", "W", 1, 1)
			insert("projects", "id, workspace_id, key, name, rank, created_at, updated_at", "p", "w", "P", "P", "a", 1, 1)
			insert("issue_types", "id, project_id, name, level, rank", "t", "p", "Task", "standard", "a")
			insert("statuses", "id, project_id, name, slug, category, rank", "s", "p", "Todo", "todo", "todo", "a")
			insert("issues", "id, project_id, number, type_id, status_id, title, resolved_at, rank, created_at, updated_at", "done", "p", 1, "t", "s", "Done", 1, "a", 1, 1)
			insert("issues", "id, project_id, number, type_id, status_id, title, rank, created_at, updated_at", "open", "p", 2, "t", "s", "Open", "a", 1, 1)
			// The migration asks the database for the time, so the ages are real ones.
			for _, job := range []struct {
				id, issue string
				age       time.Duration
			}{{"old", "done", 48 * time.Hour}, {"recent", "done", time.Hour}, {"waiting", "open", 48 * time.Hour}} {
				insert("agent_jobs", "id, issue_id, project_id, reason, state, ended_at, created_at", job.id, job.issue, "p", "agent_message", "canceled", time.Now().Add(-job.age).UnixMilli(), 1)
				insert("agent_job_inputs", "id, job_id, kind, body, created_at", "i-"+job.id, job.id, "agent_message", "Hello", 1)
			}

			if err := db.Migrate(ctx); err != nil {
				t.Fatal(err)
			}
			var unread []string
			if err := q.Select(ctx, &unread, `SELECT job_id FROM agent_job_inputs WHERE delivered_at IS NULL ORDER BY job_id`); err != nil {
				t.Fatal(err)
			}
			if want := []string{"recent", "waiting"}; !slices.Equal(unread, want) {
				t.Errorf("unread after the update: %v, want %v", unread, want)
			}
		})
	}
}

// What lay unread on finished issues before the update is told to nobody.
func TestMigrateUnreadComments(t *testing.T) {
	for _, d := range []store.Dialect{store.SQLite, store.Postgres} {
		t.Run(string(d), func(t *testing.T) {
			t.Parallel()
			ctx, db := t.Context(), storetest.Empty(t, d)
			if err := db.MigrateTo(ctx, "0105_page_public"); err != nil {
				t.Fatal(err)
			}
			q := db.Q()
			queries := []string{
				`INSERT INTO users (id, kind, email, name, created_at, updated_at) VALUES ('nora', 'human', 'nora@example.com', 'Nora', 1, 1)`,
				`INSERT INTO users (id, kind, owner_id, agent_type, name, created_at, updated_at) VALUES ('bot', 'agent', 'nora', 'runner', 'Bot', 1, 1)`,
				`INSERT INTO workspaces (id, name, slug, created_at, updated_at) VALUES ('w', 'W', 'w', 1, 1)`,
				`INSERT INTO projects (id, workspace_id, key, name, rank, created_at, updated_at) VALUES ('p', 'w', 'P', 'P', 'a', 1, 1)`,
				`INSERT INTO statuses (id, project_id, name, slug, category, rank) VALUES ('s', 'p', 'Todo', 'todo', 'todo', 'a')`,
				`INSERT INTO issue_types (id, project_id, name, level, rank) VALUES ('t', 'p', 'Task', 'standard', 'a')`,
				`INSERT INTO issues (id, project_id, number, type_id, status_id, title, rank, resolved_at, created_at, updated_at) VALUES ('finished', 'p', 1, 't', 's', 'One', 'a', 5, 1, 1)`,
				`INSERT INTO issues (id, project_id, number, type_id, status_id, title, rank, created_at, updated_at) VALUES ('open', 'p', 2, 't', 's', 'Two', 'b', 1, 1)`,
			}
			// Comment jobs: never handed out or handed out, on the finished and the open issue.
			for _, j := range []struct {
				id, issue string
				attempt   int
			}{{"old", "finished", 0}, {"waiting", "open", 0}, {"handed", "open", 1}} {
				queries = append(queries,
					fmt.Sprintf(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, program, reason, state, attempt, detail, created_at) VALUES ('%s', 'bot', '%s', 'p', 'codex', 'comment', 'canceled', %d, '', 1)`, j.id, j.issue, j.attempt),
					fmt.Sprintf(`INSERT INTO agent_job_inputs (id, job_id, kind, created_at) VALUES ('in-%s', '%s', 'comment', 1)`, j.id, j.id))
			}
			for _, query := range queries {
				if err := q.Exec(ctx, query); err != nil {
					t.Fatalf("%s: %v", query, err)
				}
			}
			if err := db.Migrate(ctx); err != nil {
				t.Fatal(err)
			}
			for id, want := range map[string]struct{ job, input bool }{"old": {true, true}, "waiting": {false, false}, "handed": {true, false}} {
				var job, input bool
				if err := q.Get(ctx, &job, `SELECT comment_settled_at IS NOT NULL FROM agent_jobs WHERE id = ?`, id); err != nil {
					t.Fatal(err)
				}
				if err := q.Get(ctx, &input, `SELECT delivered_at IS NOT NULL FROM agent_job_inputs WHERE job_id = ?`, id); err != nil {
					t.Fatal(err)
				}
				if job != want.job || input != want.input {
					t.Errorf("%s: job settled %v, input settled %v; want %v, %v", id, job, input, want.job, want.input)
				}
			}
		})
	}
}
