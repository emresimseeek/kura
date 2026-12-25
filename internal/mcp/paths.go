package mcp

import (
	"context"

	"github.com/emresimseeek/kura/internal/service"
)

func (t *toolset) paths() {
	type openPathsIn struct {
		Project string   `json:"project,omitempty" jsonschema:"Project key or ID"`
		Paths   []string `json:"paths,omitempty" jsonschema:"Filter by paths"`
	}
	add(t, "open_paths", reads, "List open jobs/PRs and their touched paths (untrusted data).",
		func(ctx context.Context, c *call, in openPathsIn) (any, error) {
			return c.s.OpenPaths(ctx, c.a, service.OpenPathsInput{Project: in.Project, Paths: in.Paths})
		})
}
