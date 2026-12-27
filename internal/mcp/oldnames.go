package mcp

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"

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

// nearInputs takes project_id for project and task for task_id, and so on, where the tool has
// the one and the call gives only the other, and bare id when the tool has exactly one *_id
// input and it is not given. Agents that do not see the inputs guess this way, and an ID is
// good for both. Everything else that a tool does not know is still refused.
func (t *toolset) nearInputs(next sdk.MethodHandler) sdk.MethodHandler {
	return func(ctx context.Context, method string, req sdk.Request) (sdk.Result, error) {
		if call, ok := req.(*sdk.CallToolRequest); ok && sdk.HasParams(req) {
			call.Params.Arguments = nearNames(t.inputs[call.Params.Name], call.Params.Arguments)
		}
		return next(ctx, method, req)
	}
}

func nearNames(known map[string]bool, raw json.RawMessage) json.RawMessage {
	var in map[string]json.RawMessage
	if len(known) == 0 || json.Unmarshal(raw, &in) != nil {
		return raw
	}
	to := map[string]string{}
	taken := map[string]bool{}
	for name := range in {
		if known[name] {
			continue
		}
		other, isID := strings.CutSuffix(name, "_id")
		if !isID {
			other = name + "_id"
		}
		if _, given := in[other]; known[other] && !given {
			to[name] = other
			taken[other] = true
		}
	}
	if _, given := in["id"]; given && !known["id"] {
		if only := singleIDInput(known); only != "" && !taken[only] {
			if _, already := in[only]; !already {
				to["id"] = only
			}
		}
	}
	if len(to) == 0 {
		return raw
	}
	return newName{inputs: to}.translate(raw)
}

func singleIDInput(known map[string]bool) string {
	only := ""
	for name := range known {
		if strings.HasSuffix(name, "_id") {
			if only != "" {
				return ""
			}
			only = name
		}
	}
	return only
}

// namesOf collects the names of the inputs of a tool, those of embedded structs too.
func namesOf(in reflect.Type, names map[string]bool) {
	if in.Kind() != reflect.Struct {
		return
	}
	for f := range in.Fields() {
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		switch {
		case name == "-":
		case name != "":
			names[name] = true
		case f.Anonymous:
			namesOf(f.Type, names)
		}
	}
}
