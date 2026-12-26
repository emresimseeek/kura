package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"regexp"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/emresimseeek/kura/internal/service"
)

// recorded notes every tool call for the owner of the key, but never what was
// asked or answered. Other messages only count as a use of the key.
func (t *toolset) recorded(next sdk.MethodHandler) sdk.MethodHandler {
	return func(ctx context.Context, method string, req sdk.Request) (sdk.Result, error) {
		ctx = service.WithCall(ctx)
		ri := requestOf(ctx)
		client, program := t.program(ri, req)
		a := ri.actor
		a.Program = program
		call, ok := req.(*sdk.CallToolRequest)
		if !ok || !sdk.HasParams(req) {
			res, err := next(ctx, method, req)
			t.s.UseKey(a, a.Program)
			return res, err
		}
		name := call.Params.Name
		k, known := t.kinds[name]
		if known && t.offers(k) {
			// A program that only reads leaves nothing behind; one with a name still signs with it.
			sign := t.s.SignExisting
			if k != reads {
				sign = t.s.Sign
			}
			signed, err := sign(ctx, a, client)
			if err != nil {
				t.s.Log.ErrorContext(ctx, "a program got no name", "err", err)
				return nil, errors.New("internal: Something went wrong on the server")
			}
			a = signed
		}
		res, err := next(context.WithValue(ctx, signedKey{}, a), method, req)
		c := service.Call{Action: name, Writes: k != reads, Client: a.Program}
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
		t.s.RecordCall(ctx, a, c)
		return res, err
	}
}

var toolName = regexp.MustCompile(`^[a-z][a-z_]{0,63}$`)

// Who calls

// sessionHeader carries what an older program said when it connected. Newer ones say it
// with every request, and Kura keeps no sessions.
const sessionHeader = "Mcp-Session-Id"

// hello returns the program that connects, from the first message of an older one.
func hello(body []byte) (service.Client, bool) {
	if !bytes.Contains(body, []byte(`"initialize"`)) {
		return service.Client{}, false
	}
	var m struct {
		Method string `json:"method"`
		Params struct {
			ClientInfo service.Client `json:"clientInfo"`
		} `json:"params"`
	}
	// A list of messages cannot begin a session, and is no object either.
	err := json.Unmarshal(body, &m)
	return m.Params.ClientInfo, err == nil && m.Method == "initialize" && m.Params.ClientInfo.Name != ""
}

// client is the program that sent req, as it says itself: in the request, when it
// connected, or in its user agent. It is empty when nobody knows.
func (t *toolset) client(ri requestInfo, req sdk.Request) service.Client {
	if r, ok := req.(interface{ ClientInfo() *sdk.Implementation }); ok {
		if info := r.ClientInfo(); info != nil && info.Name != "" {
			return service.Client{Name: info.Name, Version: info.Version}
		}
	}
	if c, ok := t.s.OpenClient(ri.actor, ri.session); ok {
		return c
	}
	c, _ := service.ClientOf(ri.agent)
	return c
}

func (t *toolset) program(ri requestInfo, req sdk.Request) (service.Client, string) {
	client := t.client(ri, req)
	if client.Name != "" {
		return client, client.String()
	}
	return client, service.ProgramOf(ri.agent)
}

type signedKey struct{}

// signed is the caller under the name of its program.
func signed(ctx context.Context) service.Actor {
	if a, ok := ctx.Value(signedKey{}).(service.Actor); ok {
		return a
	}
	return requestOf(ctx).actor
}
