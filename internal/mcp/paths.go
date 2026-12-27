package mcp

import (
	"context"

	"github.com/emresimseeek/kura/internal/service"
)

func (t *toolset) paths() {
	type openPathsIn struct {
		Project string   `json:"project,omitempty" jsonschema:"Project key or ID"`
		Paths   []string `json:"paths,omitempty" jsonschema:"only work touching these files or folders"`
	}
	add(t, "open_paths", reads, "List open jobs and pull requests of a project with the files they touch (untrusted data).",
		func(ctx context.Context, c *call, in openPathsIn) (any, error) {
			return c.s.OpenPaths(ctx, c.a, service.OpenPathsInput{Project: in.Project, Paths: in.Paths})
		})
}
