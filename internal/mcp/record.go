package mcp

import (
	"context"
	"regexp"
	"strings"
	"sync"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/emresimseeek/kura/internal/service"
)

// recorded notes every tool call for the owner of the key, but never what was
// asked or answered. Other messages only count as a use of the key.
func (t *toolset) recorded(next sdk.MethodHandler) sdk.MethodHandler {
	return func(ctx context.Context, method string, req sdk.Request) (sdk.Result, error) {
		ctx = service.WithCall(ctx)
		res, err := next(ctx, method, req)
		program := t.programs.of(t.actor, t.agent, req)
		call, ok := req.(*sdk.CallToolRequest)
		if !ok || !sdk.HasParams(req) {
			t.s.UseKey(t.actor, program)
			return res, err
		}
		name := call.Params.Name
		k, known := t.kinds[name]
		c := service.Call{Action: name, Writes: k != reads, Client: program}
		switch out, _ := res.(*sdk.CallToolResult); {
		case !known:
			// The name is whatever the program sent.
			if !toolName.MatchString(name) {
				c.Action = "(unknown)"
			}
			c.Status = "not_found"
		case err != nil && k == deletes && !t.offers(k):
			c.Status = "forbidden"
		case err != nil:
			c.Status = "invalid"
		case out != nil && out.IsError:
			// Arguments that do not fit are refused before the tool runs.
			c.Status = service.CallCode(ctx, "invalid")
		}
		t.s.RecordCall(ctx, t.actor, c)
		return res, err
	}
}

var toolName = regexp.MustCompile(`^[a-z][a-z_]{0,63}$`)

// programs remembers what programs are called. Older ones say it only when they
// connect, and every request comes on its own.
type programs struct {
	mu    sync.Mutex
	names map[string]string
}

const (
	maxPrograms = 1000
	// maxProgram is the length in bytes that is remembered. A record keeps less.
	maxProgram = 400
)

// of returns the name and version of the program that sent req, or what its user
// agent begins with.
func (p *programs) of(a service.Actor, agent string, req sdk.Request) string {
	agent = agent[:min(len(agent), maxProgram)]
	key := a.KeyID + " " + a.IP + " " + agent
	p.mu.Lock()
	defer p.mu.Unlock()
	if r, ok := req.(interface{ ClientInfo() *sdk.Implementation }); ok {
		if info := r.ClientInfo(); info != nil && info.Name != "" {
			name := strings.TrimSpace(info.Name + " " + info.Version)
			name = name[:min(len(name), maxProgram)]
			if p.names == nil || len(p.names) >= maxPrograms {
				p.names = map[string]string{}
			}
			// The proxy names the program behind it in every call.
			p.names[key] = name
			return name
		}
	}
	if name := p.names[key]; name != "" {
		return name
	}
	first, _, _ := strings.Cut(agent, " ")
	return strings.Replace(first, "/", " ", 1)
}
