package service

import (
	"context"

	"github.com/emresimseeek/kura/internal/store"
)

type File struct {
	ID          string  `db:"id" json:"id"`
	WorkspaceID *string `db:"workspace_id" json:"-"`
	IssueID     *string `db:"issue_id" json:"issue_id"`
	PageID      *string `db:"page_id" json:"page_id"`
	UploadedBy  *string `db:"uploaded_by" json:"uploaded_by"`
	Name        string  `db:"name" json:"name"`
	MimeType    string  `db:"mime_type" json:"mime_type"`
	Size        int64   `db:"size" json:"size"`
	SHA256      string  `db:"sha256" json:"-"`
	CreatedAt   int64   `db:"created_at" json:"created_at"`
	URL         string  `db:"-" json:"url"`
}

// filesOf lists the files of an issue or page; column is issue_id or page_id.
func filesOf(ctx context.Context, q *store.Q, column, id string) ([]File, error) {
	var out []File
	err := q.Select(ctx, &out, "SELECT * FROM files WHERE "+column+" = ? ORDER BY id", id)
	for i := range out {
		out[i].URL = "/api/v1/files/" + out[i].ID
	}
	return orEmpty(out), err
}
