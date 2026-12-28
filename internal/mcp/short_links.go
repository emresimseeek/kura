package mcp

import (
	"context"
	"net/http"
	"strings"

	"github.com/emresimseeek/kura/internal/service"
)

func (t *toolset) shortLinks() {
	type in struct {
		Path      string `json:"path" jsonschema:"path, key or ID"`
		Workspace string `json:"workspace,omitempty"`
	}
	add(t, "short_link", adds, "Short /s/ link for a path, key or ID.",
		func(ctx context.Context, c *call, arg in) (any, error) {
			ref := strings.TrimSpace(arg.Path)
			if ref != "" && !strings.HasPrefix(ref, "/") && !strings.Contains(ref, "://") && !strings.ContainsRune(ref, '\\') {
				if arg.Workspace != "" {
					w, err := c.workspace(ctx, arg.Workspace)
					if err != nil {
						return nil, err
					}
					c.a.WorkspaceID = w.ID
				}
				if is, err := c.s.Issue(ctx, c.a, ref); err == nil {
					ref = "/i/" + is.ID
				} else if status, _, _ := service.StatusOf(err); status != http.StatusNotFound {
					return nil, err
				} else if pg, err := c.s.Page(ctx, c.a, ref); err == nil {
					ref = "/p/" + pg.ID
				} else {
					return nil, err
				}
			}
			return c.s.CreateShortLink(ctx, c.a, ref)
		})
}
