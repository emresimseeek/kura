package mcp

import (
	"context"
	"slices"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/emresimseeek/kura/internal/service"
)

type programKey struct{}

func programOf(ctx context.Context) string {
	if p, ok := ctx.Value(programKey{}).(string); ok && p != "" {
		return p
	}
	return requestOf(ctx).agent
}

// waitingQuestions tells a person's own agent (never a runner job) after a tool
// call when open questions, plans, or unread inbox items of projects used by this
// session (or without a project) wait and have not yet been told or held. Nothing
// is appended at connect because no project is known yet. When no waiting notice
// is appended, it checks for a lost wake hook (a connection without a wake key
// while an older connection of the same agent and program has one), and else
// appends a one-time release news line for the connection (or for the runner
// agent, once across its jobs) if a newer version has agent notes.
func (t *toolset) waitingQuestions(next sdk.MethodHandler) sdk.MethodHandler {
	return func(ctx context.Context, method string, req sdk.Request) (sdk.Result, error) {
		ri := requestOf(ctx)
		if method != "tools/call" {
			return next(ctx, method, req)
		}
		var program string
		if ri.actor.JobID == "" {
			_, program = t.program(ri, req)
			if program != "" {
				ctx = context.WithValue(ctx, programKey{}, program)
			}
		}
		res, err := next(ctx, method, req)
		if err != nil || res == nil {
			return res, err
		}
		out, ok := res.(*sdk.CallToolResult)
		if !ok || out == nil {
			return res, nil
		}
		var notice string
		if ri.actor.JobID == "" {
			notice = t.s.WaitingQuestionsNotice(ctx, ri.actor, ri.session, program, service.CallProject(ctx))
		}
		if notice == "" && ri.actor.JobID == "" {
			notice = t.s.LostWakeHookNotice(ctx, ri.actor, program)
		}
		if notice == "" {
			notice = t.s.ReleaseNewsNotice(ctx, ri.actor)
		}
		if notice == "" {
			return res, nil
		}
		cp := *out
		cp.Content = append(slices.Clone(out.Content), &sdk.TextContent{Text: notice})
		return &cp, nil
	}
}
