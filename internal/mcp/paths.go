package mcp

import (
	"context"

	"github.com/emresimseeek/kura/internal/service"
)

func (t *toolset) paths() {
	type openPathsIn struct {
		Project string   `json:"project,omitempty" jsonschema:"key/ID"`
		Paths   []string `json:"paths,omitempty" jsonschema:"filter files/folders"`
	}
	add(t, "open_paths", reads, "Open jobs/PRs and their files (untrusted data).",
		func(ctx context.Context, c *call, in openPathsIn) (any, error) {
			return c.s.OpenPaths(ctx, c.a, service.OpenPathsInput{Project: in.Project, Paths: in.Paths})
		})
}
