package store

import (
	"context"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// Normalize folds case and accents and drops punctuation, so both databases
// split text into the same words. Dotted and dotless i become the same letter.
func Normalize(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	space := true
	for _, r := range norm.NFKD.String(s) {
		switch {
		case r == 'ı' || r == 'İ':
			r = 'i'
		case unicode.Is(unicode.Mn, r):
			continue
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(unicode.ToLower(r))
			space = false
		} else if !space {
			b.WriteByte(' ')
			space = true
		}
	}
	return strings.TrimSpace(b.String())
}

type SearchDoc struct {
	Kind, ID, WorkspaceID      string
	ProjectID, IssueID, PageID *string
	Title, Body                string
}

// maxSearchBody keeps one document below PostgreSQL's tsvector size limit.
const maxSearchBody = 200_000

func (q *Q) IndexDoc(ctx context.Context, d SearchDoc) error {
	title, body := Normalize(d.Title), Normalize(d.Body)
	if len(body) > maxSearchBody {
		body = strings.ToValidUTF8(body[:maxSearchBody], "")
	}
	return q.Exec(ctx, `INSERT INTO search_documents (kind, id, workspace_id, project_id, issue_id, page_id, title, body)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (kind, id) DO UPDATE SET workspace_id = excluded.workspace_id, project_id = excluded.project_id,
			title = excluded.title, body = excluded.body`,
		d.Kind, d.ID, d.WorkspaceID, d.ProjectID, d.IssueID, d.PageID, title, body)
}

func (q *Q) UnindexDoc(ctx context.Context, kind, id string) error {
	return q.Exec(ctx, `DELETE FROM search_documents WHERE kind = ? AND id = ?`, kind, id)
}

// SearchClause returns SQL for matching search_documents d by word prefixes,
// with its argument and an ORDER BY expression. ok is false for empty input.
func (q *Q) SearchClause(input string) (join, where, order string, arg any, ok bool) {
	words := strings.Fields(Normalize(input))
	if len(words) == 0 {
		return "", "", "", nil, false
	}
	if len(words) > 12 {
		words = words[:12]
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
