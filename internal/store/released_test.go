package store_test

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/emresimseeek/kura/internal/config"
	"github.com/emresimseeek/kura/internal/service"
	"github.com/emresimseeek/kura/internal/service/servicetest"
	"github.com/emresimseeek/kura/internal/store"
	"github.com/emresimseeek/kura/internal/store/storetest"
)

// Servers have run the released migrations, so an edited one gives new servers
// other tables than old ones. A release adds the lines of its migrations:
//
//	cd internal/store/migrations && shasum -a 256 0010_git.sql >>../testdata/released_migrations.txt
func TestReleasedMigrations(t *testing.T) {
	list, err := os.ReadFile("testdata/released_migrations.txt")
	if err != nil {
		t.Fatal(err)
	}
	released, last := map[string]bool{}, ""
	for line := range strings.Lines(string(list)) {
		want, name, _ := strings.Cut(strings.TrimSpace(line), "  ")
		released[name], last = true, max(last, name)
		sql, err := os.ReadFile(filepath.Join("migrations", name))
		if err != nil {
			t.Error(err)
			continue
		}
		sum := sha256.Sum256(bytes.ReplaceAll(sql, []byte("\r\n"), []byte("\n")))
		if hex.EncodeToString(sum[:]) != want {
			t.Errorf("%s is released and must stay as it was. Put the change into a new migration", name)
		}
	}
	files, err := filepath.Glob("migrations/*.sql")
	if err != nil || len(files) < len(released) {
		t.Fatalf("%d migrations, %v", len(files), err)
	}
	for _, f := range files {
		if name := filepath.Base(f); name < last && !released[name] {
			t.Errorf("%s comes before the released %s, where old servers do not expect it", name, last)
		}
	}
}

// Data of released versions, written by scripts/release-dump.sh. Each has the
// last migration of its version.
var releases = []struct{ version, migration string }{
	{"1.2", "0007_fonts"},
	{"1.3", "0009_dates"},
	{"1.4", "0010_git"},
	{"1.5", "0011_git_issues"},
	{"1.6", "0012_control"},
	{"1.7", "0013_planning"},
	{"1.8", "0015_agent_programs"},
	{"1.9", "0016_waiting_statuses"},
	{"2.0", "0017_agent_program"},
	{"2.1", "0018_runners"},
	{"1.9.1", "0017_agent_program"},
	{"2.1.1", "0019_commit_author"},
	{"2.2.1", "0027_job_summary"},
	{"2.3.0", "0041_agents_merge_reviewed"},
	{"2.4.0", "0049_search_titles"},
	{"2.4.1", "0052_wake_routing"},
	{"2.4.2", "0056_release_news"},
	{"2.4.3", "0058_agent_releases"},
	{"2.4.5", "0059_job_unpushed_files"},
	{"2.4.6", "0060_release_tag_waits"},
	{"2.5.2", "0061_runner_push_heads"},
	{"2.5.3", "0063_wake_issue_holders"},
	{"2.5.4", "0065_question_receivers"},
	{"2.5.7", "0069_self_errors"},
	{"2.5.8", "0074_default_branch_red"},
	{"2.5.9", "0076_lead_stuck_causes"},
	{"2.6.0", "0090_automations"},
	{"2.6.1", "0094_lead_no_next_events"},
	{"2.6.3", "0098_lead_team_idle"},
	{"2.7.0", "0104_unread_agent_messages"},
	{"2.7.1", "0109_runner_push_relay"},
}

// TestUpgrade brings a filled server of each release to the present version. No
// table may lose or gain a row, and the main lists show all of theirs. What a
// migration does to the values in a row needs a test of its own.
func TestUpgrade(t *testing.T) {
	for _, r := range releases {
		for _, d := range []store.Dialect{store.SQLite, store.Postgres} {
			t.Run(r.version+"/"+string(d), func(t *testing.T) {
				t.Parallel()
				ctx, db := t.Context(), released(t, d, r.version, r.migration)
				before, err := db.CountedDump(ctx, io.Discard)
				if err != nil {
					t.Fatal(err)
				}
				if err := db.Migrate(ctx); err != nil {
					t.Fatal(err)
				}
				after, err := db.CountedDump(ctx, io.Discard)
				if err != nil {
					t.Fatal(err)
				}
				dropped := map[string]bool{"run_usage": true}
				for table, n := range before {
					if dropped[table] {
						if _, ok := after[table]; ok {
							t.Errorf("%s should have been dropped", table)
						}
						continue
					}
					if after[table] != n {
						t.Errorf("%s had %d rows and has %d", table, n, after[table])
					}
				}
				openLists(t, db, before)
			})
		}
	}
}

// released is a database as a server of that version left it.
func released(t *testing.T, d store.Dialect, version, migration string) *store.DB {
	t.Helper()
	name := "testdata/" + version + ".sqlite.db.gz"
	if d == store.Postgres {
		name = "testdata/" + version + ".postgres.jsonl.gz"
	}
	f, err := os.Open(name)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	content, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if d == store.Postgres {
		db := storetest.Empty(t, d)
		if err := db.MigrateTo(ctx, migration); err != nil {
			t.Fatal(err)
		}
		if err := db.Load(ctx, content, func(*store.Q) error { return nil }); err != nil {
			t.Fatal(err)
		}
		return db
	}
	raw, err := io.ReadAll(content)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "kura.db"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(ctx, "", dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if v, err := db.Version(ctx); v != migration || err != nil {
		t.Fatalf("the file has version %q, %v", v, err)
	}
	return db
}

// openLists looks at the main lists as the first account, which may see
// everything. rows are those of the tables.
func openLists(t *testing.T, db *store.DB, rows map[string]int64) {
	t.Helper()
	ctx := t.Context()
	s, err := service.New(db, config.Config{DataDir: t.TempDir(), BaseURL: "http://kura.test", SecretKey: bytes.Repeat([]byte{7}, 32)},
		slog.New(slog.NewTextHandler(io.Discard, nil)), "test")
	if err != nil {
		t.Fatal(err)
	}
	s.HTTP = servicetest.LocalHTTP(t)
	a := service.Actor{Kind: "human", IsAdmin: true, Via: "web", SessionID: "session"}
	if err := db.Q().Get(ctx, &a.UserID, `SELECT id FROM users WHERE is_admin`); err != nil {
		t.Fatal(err)
	}
	workspaces, err := s.Workspaces(ctx, a)
	if err != nil || len(workspaces) != 1 {
		t.Fatalf("%d workspaces, %v", len(workspaces), err)
	}
	ws := workspaces[0].ID

	seen := map[string]int{}
	saw := func(what string, n int, err error) {
		t.Helper()
		if err != nil {
			t.Errorf("%s: %v", what, err)
		}
		seen[what] += n
	}
	list, err := s.Issues(ctx, a, ws, service.IssueFilter{Limit: 5000})
	saw("issues", len(list.Items), err)
	for _, is := range list.Items {
		detail, err := s.Issue(ctx, a, is.ID)
		saw("issue_releases", len(detail.ReleaseIDs), err)
		comments, err := s.Comments(ctx, a, is.ID, "")
		saw("comments", len(comments), err)
	}
	projects, err := s.Projects(ctx, a, ws, false)
	saw("projects", len(projects), err)
	for _, p := range projects {
		detail, err := s.Project(ctx, a, p.ID)
		saw("statuses", len(detail.Statuses), err)
		saw("issue_types", len(detail.Types), nil)
		sprints, err := s.Sprints(ctx, a, p.ID)
		saw("sprints", len(sprints), err)
		out, err := s.Releases(ctx, a, p.ID)
		saw("releases", len(out), err)
	}
	spaces, err := s.Spaces(ctx, a, ws)
	saw("spaces", len(spaces), err)
	for _, sp := range spaces {
		pages, err := s.Pages(ctx, a, sp.ID, false)
		saw("pages", len(pages), err)
		for _, p := range pages {
			_, err := s.Page(ctx, a, p.ID)
			saw("pages", 0, err)
			comments, err := s.Comments(ctx, a, "", p.ID)
			saw("comments", len(comments), err)
		}
	}
	labels, err := s.Labels(ctx, a, ws)
	saw("labels", len(labels), err)
	members, err := s.Members(ctx, a, ws)
	saw("workspace_members", len(members), err)
	filters, err := s.Filters(ctx, a, ws)
	saw("saved_filters", len(filters), err)
	for table, n := range seen {
		if n == 0 || int64(n) != rows[table] {
			t.Errorf("the lists show %d of %d %s", n, rows[table], table)
		}
	}

	_, err = s.Home(ctx, a, ws)
	saw("home", 0, err)
	_, err = s.NeedsYou(ctx, a, ws)
	saw("needs you", 0, err)
	_, err = s.Notifications(ctx, a, service.NotificationQuery{})
	saw("notifications", 0, err)
	activity, err := s.Activity(ctx, a, ws, service.ActivityQuery{})
	if err != nil || len(activity) == 0 {
		t.Errorf("%d activities, %v", len(activity), err)
	}
	hits, err := s.Search(ctx, a, ws, service.SearchInput{Q: list.Items[0].Title})
	if err != nil || len(hits) == 0 {
		t.Errorf("%d hits for the first title, %v", len(hits), err)
	}
}

// readWhole are the tables that the last pinned release reads with SELECT *
// (including alias.*). A program refuses a column that it does not know, and
// during an update the last release still works on the new tables.
var readWhole = []string{
	"agent_mcp_servers", "agent_merge_wakes", "agent_pulls", "api_key_calls", "api_keys", "audit_log", "automation_rules", "automation_runs",
	"comments", "custom_fields", "default_branch_red_alerts", "events", "files",
	"git_change_issues", "git_changes", "git_comments", "git_issues", "git_releases", "git_repos", "invitations",
	"issue_standards", "issue_templates", "issue_types", "issue_urls", "labels", "lead_stuck_events", "pages", "projects",
	"releases", "runner_git_actions", "saved_filters", "sessions", "spaces", "sprints", "status_transitions", "statuses",
	"system_notices", "time_entries", "users", "webhook_deliveries", "webhooks", "workspaces",
}

// readWholeNext maps tables that the current code reads with SELECT * (or
// alias.* / table.*) to the migration (without .sql) that changed or added
// them after the last pinned release. Once that migration is pinned
// (last >= migration), the test asks to move the entry into readWhole even if
// a later migration altered the table again.
var readWholeNext = map[string]string{}

func TestLastReleaseCanReadNewTables(t *testing.T) {
	list, err := os.ReadFile("testdata/released_migrations.txt")
	if err != nil {
		t.Fatal(err)
	}
	last := ""
	for line := range strings.Lines(string(list)) {
		_, name, _ := strings.Cut(strings.TrimSpace(line), "  ")
		version, _, _ := strings.Cut(name, ".")
		last = max(last, version)
	}
	heads := func(t *testing.T, db *store.DB) map[string]string {
		t.Helper()
		var out strings.Builder
		if err := db.Dump(t.Context(), &out); err != nil {
			t.Fatal(err)
		}
		found := map[string]string{}
		for line := range strings.Lines(out.String()) {
			var head struct {
				Table   string
				Columns []string
			}
			if json.Unmarshal([]byte(line), &head) == nil && head.Table != "" {
				found[head.Table] = strings.Join(head.Columns, ", ")
			}
		}
		return found
	}
	for _, d := range []store.Dialect{store.SQLite, store.Postgres} {
		t.Run(string(d), func(t *testing.T) {
			ctx, db := t.Context(), storetest.Empty(t, d)
			if err := db.MigrateTo(ctx, last); err != nil {
				t.Fatal(err)
			}
			before := heads(t, db)
			if err := db.Migrate(ctx); err != nil {
				t.Fatal(err)
			}
			after := heads(t, db)
			for _, name := range readWhole {
				if before[name] == "" || before[name] != after[name] {
					t.Errorf("%s changed since %s, and the last release reads it with SELECT *. Put the new column into a table of its own\nbefore: %s\nafter:  %s",
						name, last, before[name], after[name])
				}
			}
			if d == store.SQLite {
				checkReadWhole(t, last, before, after)
			}
		})
	}
}

var (
	selectStarRe = regexp.MustCompile(`(?i)\bSELECT\s+(?:DISTINCT\s+)?\*\s+FROM\s+([a-z_][a-z0-9_]*)`)
	selectKwRe   = regexp.MustCompile(`(?i)\bSELECT\b`)
	qualStarRe   = regexp.MustCompile(`(?i)\b([a-z_][a-z0-9_]*)\.\*`)
	fromEndWords = []string{"WHERE", "GROUP", "ORDER", "LIMIT", "HAVING", "UNION", "EXCEPT", "INTERSECT", "WINDOW"}
)

func checkReadWhole(t *testing.T, last string, before, after map[string]string) {
	t.Helper()
	listed := make(map[string]bool, len(readWhole))
	for _, name := range readWhole {
		listed[name] = true
	}
	found := findReadWholeTables(t, after)
	for _, name := range slices.Sorted(maps.Keys(found)) {
		if listed[name] || readWholeNext[name] != "" {
			continue
		}
		t.Errorf("%s is read with SELECT * (%s) and is missing from readWhole (or readWholeNext if the last release does not read it whole and it changed since %s)", name, found[name], last)
	}
	for _, name := range slices.Sorted(maps.Keys(readWholeNext)) {
		since := readWholeNext[name]
		if _, ok := found[name]; !ok {
			t.Errorf("%s is in readWholeNext but no longer read with SELECT *; remove it from readWholeNext", name)
		} else if last >= since {
			t.Errorf("%s is in readWholeNext for %s, which is already pinned (last is %s); move it into readWhole", name, since, last)
		} else if before[name] != "" && before[name] == after[name] {
			t.Errorf("%s is in readWholeNext and did not change since %s; move it into readWhole", name, last)
		}
	}
}

// findReadWholeTables scans non-test Go files under cmd and internal for
// SELECT * FROM <table> and inline SELECT ... alias.* / table.* ... FROM/JOIN.
// Queries whose FROM clause lives in a separate constant are not followed.
func findReadWholeTables(t *testing.T, tables map[string]string) map[string]string {
	t.Helper()
	root := filepath.Join("..", "..")
	fset := token.NewFileSet()
	found := map[string]string{}
	aliasRes := map[string]*regexp.Regexp{}
	tableRes := map[string]*regexp.Regexp{}
	resolveQual := func(from, qual string) string {
		key := strings.ToLower(qual)
		re, ok := aliasRes[key]
		if !ok {
			q := regexp.QuoteMeta(key)
			re = regexp.MustCompile(`(?i)\b(?:FROM|JOIN)\s+([a-z_][a-z0-9_]*)\s+(?:AS\s+)?` + q + `\b`)
			aliasRes[key] = re
			tableRes[key] = regexp.MustCompile(`(?i)\b(?:FROM|JOIN)\s+(` + q + `)\b`)
		}
		if m := re.FindStringSubmatch(from); m != nil {
			return m[1]
		}
		if m := tableRes[key].FindStringSubmatch(from); m != nil {
			return m[1]
		}
		return ""
	}
	for _, dir := range []string{"cmd", "internal"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if d.Name() == "testdata" {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			file, err := parser.ParseFile(fset, path, nil, 0)
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			rel = filepath.ToSlash(rel)
			record := func(table string, pos token.Pos) {
				table = strings.ToLower(table)
				if tables[table] == "" {
					return
				}
				if _, ok := found[table]; !ok {
					found[table] = fmt.Sprintf("%s:%d", rel, fset.Position(pos).Line)
				}
			}
			scan := func(s string, pos token.Pos) {
				for _, m := range selectStarRe.FindAllStringSubmatch(s, -1) {
					record(m[1], pos)
				}
				for _, idx := range selectKwRe.FindAllStringIndex(s, -1) {
					cols, from, ok := splitSelect(s, idx[1])
					if !ok {
						continue
					}
					for _, m := range qualStarRe.FindAllStringSubmatch(cols, -1) {
						if table := resolveQual(from, m[1]); table != "" {
							record(table, pos)
						}
					}
				}
			}
			var walk func(n ast.Node) bool
			walk = func(n ast.Node) bool {
				switch x := n.(type) {
				case *ast.BinaryExpr:
					if x.Op == token.ADD && hasStringLit(x) {
						var b strings.Builder
						var extras []ast.Expr
						var flatten func(e ast.Expr)
						flatten = func(e ast.Expr) {
							if bin, ok := e.(*ast.BinaryExpr); ok && bin.Op == token.ADD {
								flatten(bin.X)
								flatten(bin.Y)
								return
							}
							if lit, ok := e.(*ast.BasicLit); ok && lit.Kind == token.STRING {
								if s, err := strconv.Unquote(lit.Value); err == nil {
									b.WriteString(s)
									return
								}
							}
							b.WriteByte(' ')
							extras = append(extras, e)
						}
						flatten(x)
						scan(b.String(), x.Pos())
						for _, e := range extras {
							ast.Inspect(e, walk)
						}
						return false
					}
				case *ast.BasicLit:
					if x.Kind == token.STRING {
						if s, err := strconv.Unquote(x.Value); err == nil {
							scan(s, x.Pos())
						}
					}
				}
				return true
			}
			ast.Inspect(file, walk)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return found
}

func splitSelect(s string, start int) (cols, from string, ok bool) {
	depth := 0
	inFrom := false
	var colsBuf, fromBuf strings.Builder
	write := func(b byte) {
		if inFrom {
			fromBuf.WriteByte(b)
		} else {
			colsBuf.WriteByte(b)
		}
	}
	for i := start; i < len(s); i++ {
		c := s[i]
		if c == '\'' {
			if depth == 0 {
				write(' ')
			}
			for i++; i < len(s); i++ {
				if s[i] == '\'' {
					if i+1 < len(s) && s[i+1] == '\'' {
						i++
						continue
					}
					break
				}
			}
			continue
		}
		switch c {
		case '(':
			if depth == 0 {
				write(' ')
			}
			depth++
			continue
		case ')':
			if depth == 0 {
				return colsBuf.String(), fromBuf.String(), inFrom
			}
			depth--
			continue
		case ';':
			if depth == 0 {
				return colsBuf.String(), fromBuf.String(), inFrom
			}
		}
		if depth != 0 {
			continue
		}
		if !inFrom {
			if matchesWord(s, i, "FROM") {
				inFrom = true
				fromBuf.WriteString("FROM")
				i += len("FROM") - 1
				continue
			}
			colsBuf.WriteByte(c)
			continue
		}
		if matchesAnyWord(s, i, fromEndWords) {
			break
		}
		fromBuf.WriteByte(c)
	}
	return colsBuf.String(), fromBuf.String(), inFrom
}

func isSQLIdent(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}

func matchesWord(s string, i int, word string) bool {
	end := i + len(word)
	if end > len(s) || !strings.EqualFold(s[i:end], word) {
		return false
	}
	if i > 0 && (isSQLIdent(s[i-1]) || s[i-1] == '.') {
		return false
	}
	return end == len(s) || !isSQLIdent(s[end])
}

func matchesAnyWord(s string, i int, words []string) bool {
	for _, w := range words {
		if matchesWord(s, i, w) {
			return true
		}
	}
	return false
}

func hasStringLit(e ast.Expr) bool {
	if bin, ok := e.(*ast.BinaryExpr); ok && bin.Op == token.ADD {
		return hasStringLit(bin.X) || hasStringLit(bin.Y)
	}
	lit, ok := e.(*ast.BasicLit)
	return ok && lit.Kind == token.STRING
}
