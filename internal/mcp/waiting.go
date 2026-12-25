package mcp

import (
	"context"
	"slices"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// waitingQuestions tells a person's own agent (never a runner job) when open
// questions or plans wait for its owner: once in the instructions on connect
// (initialize or server/discover), and once as an extra text block after the
// next tool call result when new ones appear.
func (t *toolset) waitingQuestions(next sdk.MethodHandler) sdk.MethodHandler {
	return func(ctx context.Context, method string, req sdk.Request) (sdk.Result, error) {
		ri := requestOf(ctx)
		if ri.actor.JobID != "" || (method != "initialize" && method != "server/discover" && method != "tools/call") {
			return next(ctx, method, req)
		}
		res, err := next(ctx, method, req)
		if err != nil || res == nil {
			return res, err
		}
		switch out := res.(type) {
		case *sdk.InitializeResult:
			if method != "initialize" || out == nil {
				return res, nil
			}
			_, program := t.program(ri, req)
			notice := t.s.WaitingQuestionsNotice(ctx, ri.actor, ri.session, program)
			if notice == "" {
				return res, nil
			}
			cp := *out
			cp.Instructions = appendNotice(cp.Instructions, notice)
			return &cp, nil
		case *sdk.DiscoverResult:
			if method != "server/discover" || out == nil {
				return res, nil
			}
			_, program := t.program(ri, req)
			notice := t.s.WaitingQuestionsNotice(ctx, ri.actor, ri.session, program)
			if notice == "" {
				return res, nil
			}
			cp := *out
			cp.Instructions = appendNotice(cp.Instructions, notice)
			cp.Cacheable = sdk.Cacheable{}
			return &cp, nil
		case *sdk.CallToolResult:
			if method != "tools/call" || out == nil {
				return res, nil
			}
			_, program := t.program(ri, req)
			notice := t.s.WaitingQuestionsNotice(ctx, ri.actor, ri.session, program)
			if notice == "" {
				return res, nil
			}
			cp := *out
			cp.Content = append(slices.Clone(out.Content), &sdk.TextContent{Text: notice})
			return &cp, nil
		default:
			return res, nil
		}
	}
}

func appendNotice(base, notice string) string {
	if base == "" {
		return notice
	}
	return base + "\n\n" + notice
}
