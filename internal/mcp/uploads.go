package mcp

import (
	"context"
)

type prepareUploadInput struct {
	TaskID    string `json:"task_id,omitempty" jsonschema:"key/ID, or page_id; omit both for new text"`
	PageID    string `json:"page_id,omitempty"`
	Workspace string `json:"workspace,omitempty" jsonschema:"name/slug/ID; for new text or ambiguous key"`
	Name      string `json:"name" jsonschema:"file name with extension"`
	Size      int64  `json:"size" jsonschema:"exact bytes"`
}

type uploadTicket struct {
	UploadURL string `json:"upload_url"`
	ExpiresAt string `json:"expires_at"`
	Method    string `json:"method"`
	Next      string `json:"next"`
}

func (t *toolset) uploads() {
	add(t, "prepare_upload", adds, "Get a one-use upload URL; POST bytes with curl, then use returned markdown.",
		func(ctx context.Context, c *call, in prepareUploadInput) (any, error) {
			if in.TaskID != "" && in.PageID != "" {
				return nil, refuse("Give either task_id or page_id, not both")
			}
			var issueID, pageID, workspaceID string
			switch {
			case in.TaskID != "":
				d, _, err := c.task(ctx, TaskRef{TaskID: in.TaskID, Workspace: in.Workspace})
				if err != nil {
					return nil, err
				}
				issueID = d.ID
			case in.PageID != "":
				if in.Workspace != "" {
					w, err := c.workspace(ctx, in.Workspace)
					if err != nil {
						return nil, err
					}
					c.a.WorkspaceID = w.ID
				}
				p, err := c.s.Page(ctx, c.a, in.PageID)
				if err != nil {
					return nil, err
				}
				pageID = p.ID
			default:
				w, err := c.workspace(ctx, in.Workspace)
				if err != nil {
					return nil, err
				}
				workspaceID = w.ID
			}
			out, err := c.s.PrepareUpload(ctx, c.a, issueID, pageID, workspaceID, in.Name, in.Size)
			if err != nil {
				return nil, err
			}
			return uploadTicket{out.UploadURL, at(out.ExpiresAt), out.Method, out.Next}, nil
		})
}
