package mcp

import (
	"context"
	"encoding/json"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

type newName struct {
	name   string
	inputs map[string]string
}

// renamed are tools that are no longer in the list, because another one does the same. They
// still answer, for whoever has them in their instructions. inputs have their new names.
var renamed = map[string]newName{
	"get_task_by_ticket_id": {"get_task", map[string]string{"ticket_id": "task_id"}},
	"update_task_due_date":  {"update_task", nil},
}

// oldNames makes calls with an old name ones with the new.
func oldNames(next sdk.MethodHandler) sdk.MethodHandler {
	return func(ctx context.Context, method string, req sdk.Request) (sdk.Result, error) {
		if call, ok := req.(*sdk.CallToolRequest); ok && sdk.HasParams(req) {
			if to, ok := renamed[call.Params.Name]; ok {
				call.Params.Name = to.name
				call.Params.Arguments = to.translate(call.Params.Arguments)
			}
		}
		return next(ctx, method, req)
	}
}

// translate gives the inputs their new names. What it cannot read is left to the tool.
func (n newName) translate(raw json.RawMessage) json.RawMessage {
	var in map[string]json.RawMessage
	if len(n.inputs) == 0 || json.Unmarshal(raw, &in) != nil {
		return raw
	}
	for old, name := range n.inputs {
		if v, ok := in[old]; ok {
			delete(in, old)
			in[name] = v
		}
	}
	out, err := json.Marshal(in)
	if err != nil {
		return raw
	}
	return out
}
