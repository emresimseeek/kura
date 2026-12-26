package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"strings"

	"github.com/emresimseeek/kura/internal/store"
)

const (
	benchWorkspaceSlug = "bench"
	allUserEmail       = "all@bench.example"
	smallUserEmail     = "small@bench.example"

	commonWord  = "cobble"
	mediumWord  = "lantern"
	rareWord    = "alabaster"
	missingWord = "nohitzzqxy"

	// Word frequencies, as shares of all documents:
	// common ~75%, medium ~1.44% (common+medium ~1.08%), rare ~0.034%,
	// and each of the six words ~2.3% (1-(1-0.023)^6 ~= 13% when OR'd).
	probCommon = 0.75
	probMedium = 0.0144
	probRare   = 0.00034
	probSix    = 0.023

	titleWords = 6
	totalWords = 78
	vocabSize  = 19_000

	// Fixed base time so repeated runs with the same seed produce identical rows.
	baseTimeMS = int64(1796083200000) // 2026-12-01T00:00:00Z
	spanMS     = int64(730 * 24 * 60 * 60 * 1000)
)

var sixWords = []string{"meadow", "quarry", "ripple", "timber", "willow", "beacon"}

type fixture struct {
	workspaceID     string
	allUserID       string
	smallUserID     string
	smallProjectKey string
	keyQuery        string
	projects        int
	totalDocs       int
	issues          int
	pages           int
	comments        int
	smallDocs       int
}

type projectState struct {
	id         string
	key        string
	spaceID    string
	typeID     string
	openStatus string
	doneStatus string
	nextIssue  int64
	issueIDs   []string
	pageIDs    []string
	rareCount  int
	docCount   int
}

type issueRow struct {
	id, projectID, typeID, statusID string
	number                          int64
	title, body, priority, rank     string
	resolvedAt                      *int64
	createdAt, updatedAt            int64
}

type pageRow struct {
	id, spaceID, title, body, rank string
	createdAt, updatedAt           int64
}

type commentRow struct {
	id              string
	issueID, pageID *string
	authorID, body  string
	createdAt       int64
}

type searchRow struct {
	kind, id, workspaceID      string
	projectID, issueID, pageID *string
	title, body                string
	sortAt                     int64
}

func detID(tag byte, n uint64) string {
	return fmt.Sprintf("0190%04x-%04x-7%03x-8000-%012x", uint16(tag), uint16(n>>48), uint16((n>>36)&0x0fff), n&0x0000ffffffffffff)
}

func buildVocab() []string {
	reserved := map[string]bool{
		commonWord:  true,
		mediumWord:  true,
		rareWord:    true,
		missingWord: true,
	}
	for _, w := range sixWords {
		reserved[w] = true
	}
	onsets := []string{"b", "c", "d", "f", "g", "h", "j", "k", "l", "m", "n", "p", "r", "s", "t", "v", "w", "z", "br", "cr", "dr", "fl", "gl", "gr", "pl", "pr", "st", "tr"}
	vowels := []string{"a", "e", "i", "o", "u"}
	codas := []string{"b", "d", "g", "k", "l", "m", "n", "p", "r", "s", "t", "x", "ck", "nd", "nt", "rd", "rm", "rn", "rt", "st"}
	seen := make(map[string]bool, vocabSize)
	vocab := make([]string, 0, vocabSize)
	for i := 0; len(vocab) < vocabSize; i++ {
		o1 := onsets[i%len(onsets)]
		v1 := vowels[(i/len(onsets))%len(vowels)]
		c1 := codas[(i/(len(onsets)*len(vowels)))%len(codas)]
		o2 := onsets[(i/(len(onsets)*len(vowels)*len(codas)))%len(onsets)]
		v2 := vowels[(i/(len(onsets)*len(vowels)*len(codas)*len(onsets)))%len(vowels)]
		w := o1 + v1 + c1 + o2 + v2
		if reserved[w] || seen[w] {
			continue
		}
		seen[w] = true
		vocab = append(vocab, w)
	}
	return vocab
}

func generateText(rng *rand.Rand, vocab []string, forceRare bool) (title, body string) {
	words := make([]string, 0, totalWords)
	if rng.Float64() < probCommon {
		words = append(words, commonWord)
	}
	if rng.Float64() < probMedium {
		words = append(words, mediumWord)
	}
	if forceRare || rng.Float64() < probRare {
		words = append(words, rareWord)
	}
	for _, w := range sixWords {
		if rng.Float64() < probSix {
			words = append(words, w)
		}
	}
	for len(words) < totalWords {
		words = append(words, vocab[rng.IntN(len(vocab))])
	}
	words = words[:totalWords]
	rng.Shuffle(len(words), func(i, j int) { words[i], words[j] = words[j], words[i] })
	return strings.Join(words[:titleWords], " "), strings.Join(words[titleWords:], " ")
}

func listTables(ctx context.Context, db *store.DB) (map[string]bool, error) {
	var names []string
	var err error
	if db.Dialect == store.SQLite {
		err = db.Q().Select(ctx, &names, `SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%'`)
	} else {
		err = db.Q().Select(ctx, &names, `SELECT table_name FROM information_schema.tables WHERE table_schema = ANY (current_schemas(false)) AND table_type = 'BASE TABLE'`)
	}
	if err != nil {
		return nil, err
	}
	tables := make(map[string]bool, len(names))
	for _, n := range names {
		tables[n] = true
	}
	return tables, nil
}

func checkEmptyAccounts(ctx context.Context, q *store.Q) error {
	var wsCount, userCount int
	if err := q.Get(ctx, &wsCount, `SELECT COUNT(*) FROM workspaces`); err != nil {
		return err
	}
	if err := q.Get(ctx, &userCount, `SELECT COUNT(*) FROM users`); err != nil {
		return err
	}
	if wsCount > 0 || userCount > 0 {
		return errors.New("database already contains workspaces or users; use an empty database or pass -reuse")
	}
	return nil
}

func checkOnlyBenchData(ctx context.Context, q *store.Q) error {
	var otherWS, otherUsers int
	if err := q.Get(ctx, &otherWS, `SELECT COUNT(*) FROM workspaces WHERE slug <> ?`, benchWorkspaceSlug); err != nil {
		return err
	}
	if err := q.Get(ctx, &otherUsers, `SELECT COUNT(*) FROM users WHERE email IS NULL OR email NOT IN (?, ?)`, allUserEmail, smallUserEmail); err != nil {
		return err
	}
	if otherWS > 0 || otherUsers > 0 {
		return errors.New("database contains non-benchmark workspaces or users; refusing -reuse")
	}
	return nil
}

func checkDatabaseBeforeMigrate(ctx context.Context, db *store.DB, reuse bool) error {
	tables, err := listTables(ctx, db)
	if err != nil {
		return fmt.Errorf("inspect tables: %w", err)
	}
	if reuse {
		if len(tables) == 0 {
			return errors.New("database is empty; run without -reuse to seed a new benchmark database")
		}
		if !tables["workspaces"] || !tables["users"] || !tables["search_documents"] {
			return errors.New("database does not contain a benchmark fixture; pass a searchbench database with -reuse")
		}
		return checkOnlyBenchData(ctx, db.Q())
	}
	if len(tables) == 0 {
		return nil
	}
	if !tables["workspaces"] || !tables["users"] {
		return errors.New("database already has tables; use an empty database")
	}
	return checkEmptyAccounts(ctx, db.Q())
}

func seedFixture(ctx context.Context, db *store.DB, o options, progress io.Writer) (fixture, error) {
	if err := checkEmptyAccounts(ctx, db.Q()); err != nil {
		return fixture{}, err
	}

	rng := rand.New(rand.NewPCG(o.seed, 0x5345415243484243))
	vocab := buildVocab()
	wsID := detID('w', 1)
	allID := detID('u', 1)
	smallID := detID('u', 2)
	startTime := baseTimeMS - spanMS

	projects := make([]projectState, o.projects)
	for i := range o.projects {
		projects[i] = projectState{
			id:         detID('p', uint64(i+1)),
			key:        fmt.Sprintf("P%02d", i+1),
			spaceID:    detID('s', uint64(i+1)),
			typeID:     detID('t', uint64(i+1)),
			openStatus: detID('o', uint64(i+1)),
			doneStatus: detID('d', uint64(i+1)),
		}
	}

	err := db.Tx(ctx, func(q *store.Q) error {
		if err := q.Insert(ctx, "workspaces", "id, slug, name, created_at, updated_at",
			wsID, benchWorkspaceSlug, "Search Benchmark", startTime, startTime); err != nil {
			return err
		}
		if err := q.Insert(ctx, "users", "id, kind, email, name, created_at, updated_at",
			allID, "human", allUserEmail, "All Reader", startTime, startTime); err != nil {
			return err
		}
		if err := q.Insert(ctx, "users", "id, kind, email, name, created_at, updated_at",
			smallID, "human", smallUserEmail, "Small Reader", startTime, startTime); err != nil {
			return err
		}
		if err := q.Insert(ctx, "workspace_members", "workspace_id, user_id, role, limited, joined_at",
			wsID, allID, "owner", false, startTime); err != nil {
			return err
		}
		if err := q.Insert(ctx, "workspace_members", "workspace_id, user_id, role, limited, joined_at",
			wsID, smallID, "viewer", true, startTime); err != nil {
			return err
		}
		for i, p := range projects {
			rank := fmt.Sprintf("a%04d", i+1)
			if err := q.Insert(ctx, "projects", "id, workspace_id, key, name, visibility, rank, created_at, updated_at",
				p.id, wsID, p.key, "Project "+p.key, "workspace", rank, startTime, startTime); err != nil {
				return err
			}
			if err := q.Insert(ctx, "issue_types", "id, project_id, name, level, rank",
				p.typeID, p.id, "Task", "standard", "a1"); err != nil {
				return err
			}
			if err := q.Insert(ctx, "statuses", "id, project_id, name, slug, category, rank",
				p.openStatus, p.id, "Open", "open", "todo", "a1"); err != nil {
				return err
			}
			if err := q.Insert(ctx, "statuses", "id, project_id, name, slug, category, rank",
				p.doneStatus, p.id, "Done", "done", "done", "a2"); err != nil {
				return err
			}
			if err := q.Insert(ctx, "spaces", "id, workspace_id, project_id, name, created_at, updated_at",
				p.spaceID, wsID, p.id, "Wiki "+p.key, startTime, startTime); err != nil {
				return err
			}
		}
		return q.Insert(ctx, "project_members", "project_id, user_id, role",
			projects[0].id, smallID, "viewer")
	})
	if err != nil {
		return fixture{}, err
	}

	// Small project gets 1% of documents, scattered uniformly across timestamps.
	smallTarget := max(10, o.docs/100)
	if smallTarget > o.docs {
		smallTarget = o.docs
	}
	step := spanMS / int64(o.docs)
	if step == 0 {
		step = 1
	}

	priorities := []string{"none", "low", "medium", "high", "urgent"}
	issues := make([]issueRow, 0, o.batch)
	pages := make([]pageRow, 0, o.batch)
	comments := make([]commentRow, 0, o.batch)
	searchDocs := make([]searchRow, 0, o.batch)

	meta := fixture{
		workspaceID:     wsID,
		allUserID:       allID,
		smallUserID:     smallID,
		smallProjectKey: projects[0].key,
		projects:        o.projects,
		totalDocs:       o.docs,
	}

	flush := func() error {
		if len(searchDocs) == 0 {
			return nil
		}
		err := db.Tx(ctx, func(q *store.Q) error {
			if err := insertIssues(ctx, q, issues); err != nil {
				return err
			}
			if err := insertPages(ctx, q, pages); err != nil {
				return err
			}
			if err := insertComments(ctx, q, comments); err != nil {
				return err
			}
			return insertSearchDocs(ctx, q, searchDocs)
		})
		issues = issues[:0]
		pages = pages[:0]
		comments = comments[:0]
		searchDocs = searchDocs[:0]
		return err
	}

	var issueSeq, pageSeq, commentSeq uint64
	reportEvery := max(o.docs/10, 10_000)

	for i := range o.docs {
		// Assign project index so smallTarget docs belong to projects[0] across the full range.
		var pIdx int
		remaining := o.docs - i
		smallLeft := smallTarget - projects[0].docCount
		if smallLeft > 0 && (smallLeft >= remaining || rng.IntN(remaining) < smallLeft) {
			pIdx = 0
		} else {
			pIdx = 1 + rng.IntN(o.projects-1)
		}
		p := &projects[pIdx]
		p.docCount++

		ts := startTime + int64(i)*step
		updatedAt := ts
		if rng.IntN(5) == 0 {
			extra := rng.Int64N(max(baseTimeMS-ts, 1))
			updatedAt = ts + extra
		}

		// Ensure each project gets an issue first and a page second so comments have parents.
		var kind string
		switch {
		case len(p.issueIDs) == 0:
			kind = "issue"
		case len(p.pageIDs) == 0:
			kind = "page"
		default:
			r := rng.IntN(10)
			switch {
			case r < 4:
				kind = "issue"
			case r < 5:
				kind = "page"
			default:
				kind = "comment"
			}
		}

		forceRare := pIdx == 0 && kind == "issue" && p.rareCount == 0 && projects[0].docCount >= smallTarget/2
		title, body := generateText(rng, vocab, forceRare)
		if strings.Contains(title, rareWord) || strings.Contains(body, rareWord) {
			p.rareCount++
		}

		projID := p.id
		switch kind {
		case "issue":
			issueSeq++
			p.nextIssue++
			id := detID('i', issueSeq)
			statusID := p.openStatus
			var resolvedAt *int64
			if rng.IntN(3) == 0 {
				statusID = p.doneStatus
				rAt := updatedAt
				resolvedAt = &rAt
			}
			issues = append(issues, issueRow{
				id: id, projectID: projID, typeID: p.typeID, statusID: statusID,
				number: p.nextIssue, title: title, body: body,
				priority:   priorities[rng.IntN(len(priorities))],
				rank:       fmt.Sprintf("a%08x", issueSeq),
				resolvedAt: resolvedAt, createdAt: ts, updatedAt: updatedAt,
			})
			searchDocs = append(searchDocs, searchRow{
				kind: "issue", id: id, workspaceID: wsID, projectID: &projID, issueID: &id,
				title: title, body: body, sortAt: updatedAt,
			})
			p.issueIDs = append(p.issueIDs, id)
			meta.issues++
			if pIdx == 0 && p.nextIssue == 1 {
				meta.keyQuery = fmt.Sprintf("%s-%d", p.key, p.nextIssue)
			}
		case "page":
			pageSeq++
			id := detID('g', pageSeq)
			pages = append(pages, pageRow{
				id: id, spaceID: p.spaceID, title: title, body: body,
				rank: fmt.Sprintf("a%08x", pageSeq), createdAt: ts, updatedAt: updatedAt,
			})
			searchDocs = append(searchDocs, searchRow{
				kind: "page", id: id, workspaceID: wsID, projectID: &projID, pageID: &id,
				title: title, body: body, sortAt: updatedAt,
			})
			p.pageIDs = append(p.pageIDs, id)
			meta.pages++
		case "comment":
			commentSeq++
			id := detID('c', commentSeq)
			commentBody := title + " " + body
			var issueID, pageID *string
			if rng.IntN(10) < 9 {
				target := p.issueIDs[rng.IntN(len(p.issueIDs))]
				issueID = &target
			} else {
				target := p.pageIDs[rng.IntN(len(p.pageIDs))]
				pageID = &target
			}
			comments = append(comments, commentRow{
				id: id, issueID: issueID, pageID: pageID, authorID: allID, body: commentBody, createdAt: ts,
			})
			searchDocs = append(searchDocs, searchRow{
				kind: "comment", id: id, workspaceID: wsID, projectID: &projID, issueID: issueID, pageID: pageID,
				title: "", body: commentBody, sortAt: ts,
			})
			meta.comments++
		}

		if len(searchDocs) >= o.batch {
			if err := flush(); err != nil {
				return fixture{}, err
			}
			if (i+1)%reportEvery == 0 && progress != nil {
				fmt.Fprintf(progress, "seeded %d/%d documents\n", i+1, o.docs)
			}
		}
	}
	if err := flush(); err != nil {
		return fixture{}, err
	}
	meta.smallDocs = projects[0].docCount
	if meta.keyQuery == "" {
		meta.keyQuery = projects[0].key + "-1"
	}
	return meta, nil
}

func loadFixture(ctx context.Context, db *store.DB) (fixture, error) {
	q := db.Q()
	var meta fixture
	if err := q.Get(ctx, &meta.workspaceID, `SELECT id FROM workspaces WHERE slug = ?`, benchWorkspaceSlug); err != nil {
		return meta, fmt.Errorf("benchmark workspace not found: %w", err)
	}
	if err := q.Get(ctx, &meta.allUserID, `SELECT id FROM users WHERE email = ?`, allUserEmail); err != nil {
		return meta, err
	}
	if err := q.Get(ctx, &meta.smallUserID, `SELECT id FROM users WHERE email = ?`, smallUserEmail); err != nil {
		return meta, err
	}
	var smallProjectID string
	if err := q.Get(ctx, &smallProjectID, `SELECT project_id FROM project_members WHERE user_id = ? LIMIT 1`, meta.smallUserID); err != nil {
		return meta, err
	}
	if err := q.Get(ctx, &meta.smallProjectKey, `SELECT key FROM projects WHERE id = ?`, smallProjectID); err != nil {
		return meta, err
	}
	if err := q.Get(ctx, &meta.projects, `SELECT COUNT(*) FROM projects WHERE workspace_id = ?`, meta.workspaceID); err != nil {
		return meta, err
	}
	var counts []struct {
		Kind string `db:"kind"`
		N    int    `db:"n"`
	}
	if err := q.Select(ctx, &counts, `SELECT kind, COUNT(*) AS n FROM search_documents WHERE workspace_id = ? GROUP BY kind`, meta.workspaceID); err != nil {
		return meta, err
	}
	for _, c := range counts {
		meta.totalDocs += c.N
		switch c.Kind {
		case "issue":
			meta.issues = c.N
		case "page":
			meta.pages = c.N
		case "comment":
			meta.comments = c.N
		}
	}
	if err := q.Get(ctx, &meta.smallDocs, `SELECT COUNT(*) FROM search_documents WHERE workspace_id = ? AND project_id = ?`, meta.workspaceID, smallProjectID); err != nil {
		return meta, err
	}
	meta.keyQuery = meta.smallProjectKey + "-1"
	return meta, nil
}

func insertIssues(ctx context.Context, q *store.Q, rows []issueRow) error {
	if len(rows) == 0 {
		return nil
	}
	const cols = 13
	var b strings.Builder
	b.WriteString(`INSERT INTO issues (id, project_id, number, type_id, status_id, title, description, priority, rank, revision, resolved_at, created_at, updated_at) VALUES `)
	args := make([]any, 0, len(rows)*cols)
	for i, r := range rows {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(`(?,?,?,?,?,?,?,?,?,?,?,?,?)`)
		args = append(args, r.id, r.projectID, r.number, r.typeID, r.statusID, r.title, r.body, r.priority, r.rank, 1, r.resolvedAt, r.createdAt, r.updatedAt)
	}
	return q.Exec(ctx, b.String(), args...)
}

func insertPages(ctx context.Context, q *store.Q, rows []pageRow) error {
	if len(rows) == 0 {
		return nil
	}
	const cols = 9
	var b strings.Builder
	b.WriteString(`INSERT INTO pages (id, space_id, title, body, state, rank, revision, created_at, updated_at) VALUES `)
	args := make([]any, 0, len(rows)*cols)
	for i, r := range rows {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(`(?,?,?,?,?,?,?,?,?)`)
		args = append(args, r.id, r.spaceID, r.title, r.body, "published", r.rank, 1, r.createdAt, r.updatedAt)
	}
	return q.Exec(ctx, b.String(), args...)
}

func insertComments(ctx context.Context, q *store.Q, rows []commentRow) error {
	if len(rows) == 0 {
		return nil
	}
	const cols = 6
	var b strings.Builder
	b.WriteString(`INSERT INTO comments (id, issue_id, page_id, author_id, body, created_at) VALUES `)
	args := make([]any, 0, len(rows)*cols)
	for i, r := range rows {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(`(?,?,?,?,?,?)`)
		args = append(args, r.id, r.issueID, r.pageID, r.authorID, r.body, r.createdAt)
	}
	return q.Exec(ctx, b.String(), args...)
}

func insertSearchDocs(ctx context.Context, q *store.Q, rows []searchRow) error {
	if len(rows) == 0 {
		return nil
	}
	const cols = 9
	var b strings.Builder
	b.WriteString(`INSERT INTO search_documents (kind, id, workspace_id, project_id, issue_id, page_id, title, body, sort_at) VALUES `)
	args := make([]any, 0, len(rows)*cols)
	for i, r := range rows {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(`(?,?,?,?,?,?,?,?,?)`)
		args = append(args, r.kind, r.id, r.workspaceID, r.projectID, r.issueID, r.pageID, r.title, r.body, r.sortAt)
	}
	return q.Exec(ctx, b.String(), args...)
}
