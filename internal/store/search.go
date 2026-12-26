package store

import (
	"context"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// Normalize folds case and accents and drops punctuation, so both databases
// split text into the same words. Dotted and dotless i become the same letter.
func Normalize(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	space := true
	for _, r := range norm.NFKD.String(s) {
		r, accent := folded(r)
		if accent {
			continue
		}
		if r != 0 {
			b.WriteRune(r)
			space = false
		} else if !space {
			b.WriteByte(' ')
			space = true
		}
	}
	return strings.TrimSpace(b.String())
}

// folded returns the letter or digit that stands for r in the index, or 0 for
// what parts words. An accent does neither.
func folded(r rune) (out rune, accent bool) {
	switch {
	case r == 'ı' || r == 'İ':
		return 'i', false
	case unicode.Is(unicode.Mn, r):
		return 0, true
	case unicode.IsLetter(r) || unicode.IsDigit(r):
		return unicode.ToLower(r), false
	}
	return 0, false
}

// EachWord calls yield with every word of s as Normalize writes it, and with
// the bytes of s it stands for. The word is only valid during the call.
func EachWord(s string, yield func(word []byte, start, end int)) {
	var word, letters []byte
	start, end := 0, 0
	flush := func() {
		if len(word) > 0 {
			yield(word, start, end)
			word = word[:0]
		}
	}
	for i, r := range s {
		// Most letters need no tables. Texts can be long.
		if r < utf8.RuneSelf {
			if 'A' <= r && r <= 'Z' {
				r += 'a' - 'A'
			}
			if 'a' <= r && r <= 'z' || '0' <= r && r <= '9' {
				if len(word) == 0 {
					start = i
				}
				word, end = append(word, byte(r)), i+1
			} else {
				flush()
			}
			continue
		}
		size := utf8.RuneLen(r)
		letters = norm.NFKD.AppendString(letters[:0], string(r))
		for _, l := range string(letters) {
			l, accent := folded(l)
			switch {
			case accent:
				if len(word) > 0 {
					end = i + size
				}
			case l == 0:
				flush()
			default:
				if len(word) == 0 {
					start = i
				}
				word, end = utf8.AppendRune(word, l), i+size
			}
		}
	}
	flush()
}

type SearchDoc struct {
	Kind, ID, WorkspaceID      string
	ProjectID, IssueID, PageID *string
	Title, Body                string
	// SortAt is the last text change time in Unix milliseconds; defaults to Now().
	SortAt int64
}

// maxSearchBody keeps one document below PostgreSQL's tsvector size limit.
const maxSearchBody = 200_000

func (q *Q) IndexDoc(ctx context.Context, d SearchDoc) error {
	title, body := Normalize(d.Title), Normalize(d.Body)
	if len(body) > maxSearchBody {
		body = strings.ToValidUTF8(body[:maxSearchBody], "")
	}
	sortAt := d.SortAt
	if sortAt <= 0 {
		sortAt = Now()
	}
	if q.Dialect == Postgres {
		if err := q.Exec(ctx, `INSERT INTO search_documents (kind, id, workspace_id, project_id, issue_id, page_id, title, body, sort_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (kind, id) DO UPDATE SET
				workspace_id = excluded.workspace_id,
				project_id = excluded.project_id,
				sort_at = CASE WHEN search_documents.title <> excluded.title OR search_documents.body <> excluded.body
					THEN excluded.sort_at ELSE search_documents.sort_at END,
				title = excluded.title,
				body = excluded.body
			WHERE search_documents.workspace_id <> excluded.workspace_id
				OR search_documents.project_id IS DISTINCT FROM excluded.project_id
				OR search_documents.title <> excluded.title
				OR search_documents.body <> excluded.body`,
			d.Kind, d.ID, d.WorkspaceID, d.ProjectID, d.IssueID, d.PageID, title, body, sortAt); err != nil {
			return err
		}
		return q.recordDocWords(ctx, title, body)
	}
	// On SQLite, replace the row only when title or body changes so it gets a
	// new highest seq (FTS5 rowid). Metadata-only updates keep seq and sort_at
	// and skip the title/body FTS5 update trigger.
	var existing struct {
		WorkspaceID string  `db:"workspace_id"`
		ProjectID   *string `db:"project_id"`
		Title       string  `db:"title"`
		Body        string  `db:"body"`
	}
	err := q.Get(ctx, &existing, `SELECT workspace_id, project_id, title, body FROM search_documents WHERE kind = ? AND id = ?`, d.Kind, d.ID)
	if NotFound(err) {
		if err := q.Exec(ctx, `INSERT INTO search_documents (kind, id, workspace_id, project_id, issue_id, page_id, title, body, sort_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			d.Kind, d.ID, d.WorkspaceID, d.ProjectID, d.IssueID, d.PageID, title, body, sortAt); err != nil {
			return err
		}
		return q.recordDocWords(ctx, title, body)
	}
	if err != nil {
		return err
	}
	if existing.Title == title && existing.Body == body {
		sameProject := (existing.ProjectID == nil && d.ProjectID == nil) ||
			(existing.ProjectID != nil && d.ProjectID != nil && *existing.ProjectID == *d.ProjectID)
		if existing.WorkspaceID == d.WorkspaceID && sameProject {
			return nil
		}
		return q.Exec(ctx, `UPDATE search_documents SET workspace_id = ?, project_id = ? WHERE kind = ? AND id = ?`,
			d.WorkspaceID, d.ProjectID, d.Kind, d.ID)
	}
	if err := q.Exec(ctx, `DELETE FROM search_documents WHERE kind = ? AND id = ?`, d.Kind, d.ID); err != nil {
		return err
	}
	if err := q.Exec(ctx, `INSERT INTO search_documents (kind, id, workspace_id, project_id, issue_id, page_id, title, body, sort_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		d.Kind, d.ID, d.WorkspaceID, d.ProjectID, d.IssueID, d.PageID, title, body, sortAt); err != nil {
		return err
	}
	return q.recordDocWords(ctx, title, body)
}

func (q *Q) UnindexDoc(ctx context.Context, kind, id string) error {
	return q.Exec(ctx, `DELETE FROM search_documents WHERE kind = ? AND id = ?`, kind, id)
}

// SearchWords returns the words that a search for input looks for. A text has
// to have a word that starts with each of them.
func SearchWords(input string) []string {
	words := strings.Fields(Normalize(input))
	return words[:min(len(words), 12)]
}

// SearchClause returns SQL for matching search_documents d by word prefixes,
// with its argument and an ORDER BY expression. ok is false for empty input.
func (q *Q) SearchClause(input string) (join, where, order string, arg any, ok bool) {
	words := SearchWords(input)
	if len(words) == 0 {
		return "", "", "", nil, false
	}
	if q.Dialect == SQLite {
		for i, w := range words {
			words[i] = `"` + w + `"*`
		}
		return `JOIN search_fts ON search_fts.rowid = d.rowid`, `search_fts MATCH ?`,
			`bm25(search_fts, 8.0, 1.0)`, strings.Join(words, " "), true
	}
	for i, w := range words {
		words[i] = w + ":*"
	}
	return `CROSS JOIN (SELECT to_tsquery('simple', ?) AS query) sq`, `d.tsv @@ sq.query`,
		`ts_rank(d.tsv, sq.query) DESC`, strings.Join(words, " & "), true
}

// TitleClause returns SQL for matching search_documents d whose title has at least one of
// the words, with its argument. They are written as Normalize does, and one that ends in *
// stands for all that start so. ok is false without words.
func (q *Q) TitleClause(words []string) (join, where string, arg any, ok bool) {
	if len(words) == 0 {
		return "", "", nil, false
	}
	terms := make([]string, len(words))
	for i, w := range words {
		start, open := strings.CutSuffix(w, "*")
		switch {
		case q.Dialect == SQLite && open:
			terms[i] = `"` + start + `"*`
		case q.Dialect == SQLite:
			terms[i] = `"` + start + `"`
		case open:
			terms[i] = start + ":*A"
		default:
			terms[i] = start + ":A"
		}
	}
	if q.Dialect == SQLite {
		return `JOIN search_fts ON search_fts.rowid = d.rowid`, `search_fts MATCH ?`, "title : (" + strings.Join(terms, " OR ") + ")", true
	}
	return `CROSS JOIN (SELECT to_tsquery('simple', ?) AS query) sq`, `d.tsv @@ sq.query`, strings.Join(terms, " | "), true
}

// SearchTerm is one normalized word for matching in search_documents. When
// Prefix is true, it matches words starting with Word; otherwise it matches
// Word exactly.
type SearchTerm struct {
	Word   string
	Prefix bool
}

func (q *Q) formatTerm(t SearchTerm, titleOnly bool) string {
	if q.Dialect == SQLite {
		if t.Prefix {
			return `"` + t.Word + `"*`
		}
		return `"` + t.Word + `"`
	}
	switch {
	case t.Prefix && titleOnly:
		return t.Word + ":*A"
	case titleOnly:
		return t.Word + ":A"
	case t.Prefix:
		return t.Word + ":*"
	default:
		return t.Word
	}
}

// MatchTermsClause returns SQL for matching search_documents d where every
// inner group of alternatives is satisfied (AND of ORs). ok is false when any
// group is empty or groups is empty.
func (q *Q) MatchTermsClause(groups [][]SearchTerm) (join, where string, arg any, ok bool) {
	if len(groups) == 0 {
		return "", "", nil, false
	}
	parts := make([]string, len(groups))
	sep, andOp := " OR ", " AND "
	if q.Dialect == Postgres {
		sep, andOp = " | ", " & "
	}
	for i, g := range groups {
		if len(g) == 0 {
			return "", "", nil, false
		}
		terms := make([]string, len(g))
		for j, t := range g {
			if t.Word == "" {
				return "", "", nil, false
			}
			terms[j] = q.formatTerm(t, false)
		}
		if len(terms) == 1 {
			parts[i] = terms[0]
		} else {
			parts[i] = "(" + strings.Join(terms, sep) + ")"
		}
	}
	expr := strings.Join(parts, andOp)
	if q.Dialect == SQLite {
		return `JOIN search_fts ON search_fts.rowid = d.rowid`, `search_fts MATCH ?`, expr, true
	}
	return `CROSS JOIN (SELECT to_tsquery('simple', ?) AS query) sq`, `d.tsv @@ sq.query`, expr, true
}

// TitleTermsClause returns SQL for matching search_documents d where every
// inner group is satisfied somewhere in the document and at least one term from
// any group matches in the title.
func (q *Q) TitleTermsClause(groups [][]SearchTerm) (join, where string, arg any, ok bool) {
	if len(groups) == 0 {
		return "", "", nil, false
	}
	allParts := make([]string, len(groups))
	var titleTerms []string
	sep, andOp := " OR ", " AND "
	if q.Dialect == Postgres {
		sep, andOp = " | ", " & "
	}
	for i, g := range groups {
		if len(g) == 0 {
			return "", "", nil, false
		}
		terms := make([]string, len(g))
		for j, t := range g {
			if t.Word == "" {
				return "", "", nil, false
			}
			terms[j] = q.formatTerm(t, false)
			titleTerms = append(titleTerms, q.formatTerm(t, true))
		}
		if len(terms) == 1 {
			allParts[i] = terms[0]
		} else {
			allParts[i] = "(" + strings.Join(terms, sep) + ")"
		}
	}
	var expr string
	if q.Dialect == SQLite {
		expr = "title : (" + strings.Join(titleTerms, sep) + ")"
		if len(groups) > 1 {
			expr = "(" + strings.Join(allParts, andOp) + ") AND " + expr
		}
		return `JOIN search_fts ON search_fts.rowid = d.rowid`, `search_fts MATCH ?`, expr, true
	}
	expr = strings.Join(titleTerms, sep)
	if len(groups) > 1 {
		expr = "(" + strings.Join(allParts, andOp) + ") & (" + expr + ")"
	}
	return `CROSS JOIN (SELECT to_tsquery('simple', ?) AS query) sq`, `d.tsv @@ sq.query`, expr, true
}

// TitleRankExpr returns a SQL CASE expression and its arguments ranking
// documents whose title matches all groups (0) ahead of partial title
// matches (1) and text-only or comment matches (2). Uses one FTS5 subquery or
// tsquery parameter per check so large candidate groups stay flat and bounded.
func (q *Q) TitleRankExpr(groups [][]SearchTerm) (string, []any) {
	if len(groups) == 0 {
		return "1", nil
	}
	allParts := make([]string, len(groups))
	var anyTerms []string
	sep, andOp := " OR ", " AND "
	if q.Dialect == Postgres {
		sep, andOp = " | ", " & "
	}
	for i, g := range groups {
		if len(g) == 0 {
			return "1", nil
		}
		terms := make([]string, len(g))
		for j, t := range g {
			if t.Word == "" {
				return "1", nil
			}
			ft := q.formatTerm(t, true)
			terms[j] = ft
			if len(groups) > 1 {
				anyTerms = append(anyTerms, ft)
			}
		}
		if len(terms) == 1 {
			allParts[i] = terms[0]
		} else {
			allParts[i] = "(" + strings.Join(terms, sep) + ")"
		}
	}
	if q.Dialect == SQLite {
		if len(groups) == 1 {
			arg := allParts[0]
			if len(groups[0]) == 1 {
				arg = "(" + arg + ")"
			}
			return `CASE WHEN d.kind <> 'comment' AND d.seq IN (SELECT rowid FROM search_fts WHERE search_fts MATCH ?) THEN 0 ELSE 1 END`, []any{"title : " + arg}
		}
		allArg := "title : (" + strings.Join(allParts, andOp) + ")"
		anyArg := "title : (" + strings.Join(anyTerms, sep) + ")"
		return `CASE WHEN d.kind <> 'comment' AND d.seq IN (SELECT rowid FROM search_fts WHERE search_fts MATCH ?) THEN 0 WHEN d.kind <> 'comment' AND d.seq IN (SELECT rowid FROM search_fts WHERE search_fts MATCH ?) THEN 1 ELSE 2 END`, []any{allArg, anyArg}
	}
	allArg := strings.Join(allParts, andOp)
	if len(groups) == 1 {
		return `CASE WHEN d.kind <> 'comment' AND d.tsv @@ to_tsquery('simple', ?) THEN 0 ELSE 1 END`, []any{allArg}
	}
	anyArg := strings.Join(anyTerms, sep)
	return `CASE WHEN d.kind <> 'comment' AND d.tsv @@ to_tsquery('simple', ?) THEN 0 WHEN d.kind <> 'comment' AND d.tsv @@ to_tsquery('simple', ?) THEN 1 ELSE 2 END`, []any{allArg, anyArg}
}

// TitleSearchClause returns SQL for matching search_documents d where every word
// prefix of input appears in the document and at least one appears in its title.
// ok is false for empty input.
func (q *Q) TitleSearchClause(input string) (join, where string, arg any, ok bool) {
	words := SearchWords(input)
	if len(words) == 0 {
		return "", "", nil, false
	}
	allTerms := make([]string, len(words))
	titleTerms := make([]string, len(words))
	if q.Dialect == SQLite {
		for i, w := range words {
			term := `"` + w + `"*`
			allTerms[i], titleTerms[i] = term, term
		}
		expr := "title : (" + strings.Join(titleTerms, " OR ") + ")"
		if len(words) > 1 {
			expr = "(" + strings.Join(allTerms, " AND ") + ") AND " + expr
		}
		return `JOIN search_fts ON search_fts.rowid = d.rowid`, `search_fts MATCH ?`, expr, true
	}
	for i, w := range words {
		allTerms[i] = w + ":*"
		titleTerms[i] = w + ":*A"
	}
	expr := strings.Join(titleTerms, " | ")
	if len(words) > 1 {
		expr = "(" + strings.Join(allTerms, " & ") + ") & (" + expr + ")"
	}
	return `CROSS JOIN (SELECT to_tsquery('simple', ?) AS query) sq`, `d.tsv @@ sq.query`, expr, true
}
