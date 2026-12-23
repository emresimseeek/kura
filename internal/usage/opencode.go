package usage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/emresimseeek/kura/internal/service"
)

// openCode reads what `opencode session export` prints: the session with this ID and, before or
// behind it, those of its helpers. https://opencode.ai/docs/build/api describes the form, and
// packages/schema/src/session-message.ts of the program the messages. As seen in 2.6.6:
//
//   - input has nothing of the cache in it, and output nothing of the thinking.
//   - A forked session begins with copies of the messages of the other one, with new IDs but
//     the old times. The program itself leaves out those from before the session.
//   - The model calls the tools of an MCP server by code that it writes, unless the settings
//     say otherwise. Then the record has only what that code returned.
func openCode(ctx context.Context, in io.Reader, id string) (session, error) {
	limited := &io.LimitedReader{R: in, N: maxRecord}
	d := json.NewDecoder(limited)
	all, parents := map[string]*record{}, map[string]string{}
	var order []string
	for {
		if err := ctx.Err(); err != nil {
			return session{}, err
		}
		var e openCodeExport
		if err := d.Decode(&e); errors.Is(err, io.EOF) {
			break
		} else if err != nil && limited.N <= 0 {
			return session{}, fmt.Errorf("the record of this session is larger than %d MiB", maxRecord>>20)
		} else if err != nil || e.Info.ID == "" || e.Info.Time.Created == 0 {
			return session{}, unknown("no export of a session")
		}
		if all[e.Info.ID] != nil {
			continue
		}
		r, err := e.record()
		if err != nil {
			return session{}, err
		}
		all[e.Info.ID], parents[e.Info.ID] = r, e.Info.Parent
		order = append(order, e.Info.ID)
	}
	if all[id] == nil {
		return session{}, errors.New("standard input has no export of this session")
	}
	out := session{id: id}
	for _, one := range order {
		// A helper can have helpers of its own.
		up := one
		for range order {
			if up == id {
				break
			}
			up = parents[up]
		}
		if up != id {
			return session{}, errors.New("standard input has a session that is no helper of this one")
		}
		r := all[one]
		r.helper = parents[one] != ""
		if one != id {
			r.within = all[parents[one]]
		}
		out.records = append(out.records, r)
	}
	return out, nil
}

type openCodeExport struct {
	Info struct {
		ID     string `json:"id"`
		Parent string `json:"parentID"`
		Fork   *struct {
			Session string `json:"sessionID"`
		} `json:"fork"`
		Time openCodeTime `json:"time"`
	} `json:"info"`
	Messages []struct {
		Type  string       `json:"type"`
		Time  openCodeTime `json:"time"`
		Model struct {
			ID string `json:"id"`
		} `json:"model"`
		Tokens  counts          `json:"tokens"`
		Content json.RawMessage `json:"content"`
	} `json:"messages"`
}

// openCodeTime are milliseconds.
type openCodeTime struct {
	Created   int64 `json:"created"`
	Completed int64 `json:"completed"`
}

type openCodePart struct {
	Type  string `json:"type"`
	Name  string `json:"name"`
	State struct {
		Status  string `json:"status"`
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
		Metadata struct {
			// Calls are the tools that the code of execute called.
			Calls []openCodeCall `json:"toolCalls"`
		} `json:"metadata"`
	} `json:"state"`
	Time openCodeTime `json:"time"`
}

type openCodeCall struct {
	Tool   string `json:"tool"`
	Status string `json:"status"`
}

func (e openCodeExport) record() (*record, error) {
	out := &record{began: time.UnixMilli(e.Info.Time.Created)}
	var model string
	for _, m := range e.Messages {
		if m.Type != "assistant" && m.Type != "compaction" {
			continue
		}
		if m.Model.ID != "" {
			model = m.Model.ID
		}
		copied := e.Info.Fork != nil && m.Time.Created < e.Info.Time.Created
		if m.Tokens != nil && !copied {
			var cache counts
			if json.Unmarshal(m.Tokens["cache"], &cache) != nil || model == "" {
				return nil, unknown("the tokens of an answer")
			}
			r, c := reader{c: m.Tokens}, reader{c: cache}
			used := service.Tokens{Input: r.sum("input"), CacheWrite: c.sum("write"), CacheRead: c.sum("read"), Output: r.sum("output", "reasoning")}
			if err := errors.Join(r.err, c.err); err != nil {
				return nil, unknown("the tokens of an answer")
			}
			out.events = append(out.events, event{at: time.UnixMilli(m.Time.Created), answer: &service.UsageLine{Model: model, Tokens: used}})
		}
		if m.Type != "assistant" {
			continue
		}
		var parts []openCodePart
		if err := decode(m.Content, &parts, "an answer"); err != nil {
			return nil, err
		}
		for _, p := range parts {
			if p.Type != "tool" || p.State.Status != "completed" || len(p.State.Content) == 0 {
				continue
			}
			said, err := p.said()
			if err != nil {
				return nil, err
			}
			if said != nil {
				out.events = append(out.events, event{at: time.UnixMilli(p.Time.Completed), said: said})
			}
		}
	}
	return out, nil
}

func (p openCodePart) said() (*said, error) {
	text := p.State.Content[0].Text
	if p.Name != "execute" {
		return heard(p.Name, text), nil
	}
	var tool string
	claimed := false
	for _, c := range p.State.Metadata.Calls {
		if c.Status != "completed" || !isTaskTool(c.Tool) || claimed {
			continue
		}
		tool, claimed = c.Tool, strings.HasSuffix(c.Tool, "claim_task")
	}
	out := heard(tool, text)
	if out == nil && claimed {
		return nil, errors.New(`a task was claimed by code, and its run is not in the record. Set "codemode": false for the server of Kura in the settings of the program`)
	}
	return out, nil
}
