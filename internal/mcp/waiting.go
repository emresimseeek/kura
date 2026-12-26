package mcp

import (
	"context"
	"slices"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

type programKey struct{}

func programOf(ctx context.Context) string {
	if p, ok := ctx.Value(programKey{}).(string); ok && p != "" {
		return p
	}
	return requestOf(ctx).agent
}

// waitingQuestions tells a person's own agent (never a runner job) when open
// questions, plans, or unread inbox items wait and have not yet been told to
// this session (or held by another session).
func (t *toolset) waitingQuestions(next sdk.MethodHandler) sdk.MethodHandler {
	return func(ctx context.Context, method string, req sdk.Request) (sdk.Result, error) {
		ri := requestOf(ctx)
		if ri.actor.JobID != "" || (method != "initialize" && method != "server/discover" && method != "tools/call") {
			return next(ctx, method, req)
		}
		_, program := t.program(ri, req)
		if method == "tools/call" && program != "" {
			ctx = context.WithValue(ctx, programKey{}, program)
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
