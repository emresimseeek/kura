package usage

import (
	"context"
	"encoding/json"
	"time"

	"github.com/emresimseeek/kura/internal/service"
)

// codex reads the rollout of a thread. https://developers.openai.com/codex/hooks has the hooks
// and says that the file is no fixed interface. Read in the source of 0.180.0
// (codex-rs/history/src/rollout_payload.rs, codex-rs/protocol/src/protocol.rs):
//
//   - The first line is the session_meta of the thread itself.
//   - token_usage_record is written once for each answer, since 0.160. The older token_count
//     repeats the last answer whenever limits change, so it cannot be added up.
//   - A forked thread begins with copies of the lines of the other one. A token_usage_record
//     keeps the thread that asked.
//   - input_tokens has what was read from the cache and what was written to it.
//
// A helper is a thread of its own. Its end gives a hook the record of whoever started it too.
func codex(ctx context.Context, h hook, room *int64) (session, error) {
	if h.Event != "SubagentStop" {
		id, r, _, err := codexRecord(ctx, h.Transcript, room)
		return session{id: id, records: []*record{r}}, err
	}
	if h.AgentTranscript == "" || h.Transcript == "" {
		return session{}, errNoRecord
	}
	_, parent, stopped, err := codexRecord(ctx, h.Transcript, room)
	if err != nil {
		return session{}, err
	}
	if stopped {
		return session{id: h.Session, records: []*record{}}, nil
	}
	id, r, _, err := codexRecord(ctx, h.AgentTranscript, room)
	if err != nil {
		return session{}, err
	}
	r.helper, r.within = true, parent
	return session{id: id, records: []*record{r}}, nil
}

type codexUsage struct {
	Thread string `json:"thread_id"`
	Model  string `json:"model"`
	Usage  counts `json:"usage"`
	// Sum is what the thread used so far, and shows when answers are missing in the file.
	Sum counts `json:"thread_token_usage"`
}

type codexResult struct {
	Content []struct {
		Text string `json:"text"`
	} `json:"content"`
}

func (r codexResult) text() string {
	if len(r.Content) == 0 {
		return ""
	}
	return r.Content[0].Text
}

type codexState struct {
	ID        string        `json:"id,omitempty"`
	Inherited bool          `json:"inherited,omitempty"`
	Helper    bool          `json:"helper,omitempty"`
	Began     time.Time     `json:"began,omitzero"`
	Model     string        `json:"model,omitempty"`
	Counted   bool          `json:"counted,omitempty"`
	Older     bool          `json:"older,omitempty"`
	Sum       int64         `json:"sum,omitempty"`
	First     int64         `json:"first,omitempty"`
	Last      int64         `json:"last,omitempty"`
	Events    []cachedEvent `json:"events,omitempty"`
}

func (s *codexState) reset() { *s = codexState{} }

func codexRecord(ctx context.Context, path string, room *int64) (id string, out *record, stopped bool, err error) {
	var st codexState
	stopped, err = readCached(ctx, "codex", path, room, &st, st.reset, func(raw []byte) error {
		var l struct {
			Timestamp string          `json:"timestamp"`
			Type      string          `json:"type"`
			Payload   json.RawMessage `json:"payload"`
		}
		if err := decode(raw, &l, "a line that is no JSON"); err != nil {
			return err
		}
		if st.ID == "" {
			var meta struct {
				ID     string `json:"id"`
				Fork   string `json:"forked_from_id"`
				Parent string `json:"parent_thread_id"`
			}
			if l.Type != "session_meta" || json.Unmarshal(l.Payload, &meta) != nil || meta.ID == "" {
				return unknown("a beginning without the session")
			}
			st.ID, st.Inherited, st.Helper = meta.ID, meta.Fork != "" || meta.Parent != "", meta.Parent != ""
			st.Began, err = instant(l.Timestamp)
			return err
		}
		at, err := instant(l.Timestamp)
		if err != nil {
			return err
		}
		switch l.Type {
		case "turn_context":
			var turn struct {
				Model string `json:"model"`
			}
			if err := decode(l.Payload, &turn, "a turn"); err != nil {
				return err
			}
			st.Model = turn.Model
		case "token_usage_record":
			var u codexUsage
			if err := decode(l.Payload, &u, "the tokens of an answer"); err != nil {
				return err
			}
			if u.Thread == "" {
				return unknown("tokens without a thread")
			}
			if u.Thread != st.ID {
				return nil
			}
			if u.Model == "" {
				u.Model = st.Model
			}
			r, all := reader{c: u.Usage}, reader{c: u.Sum}
			used := service.Tokens{CacheRead: r.sum("cached_input_tokens"), CacheWrite: r.optional("cache_write_input_tokens"), Output: r.sum("output_tokens")}
			used.Input = r.sum("input_tokens") - used.CacheRead - used.CacheWrite
			whole := r.sum("total_tokens")
			st.Last = all.sum("total_tokens")
			if r.err != nil || all.err != nil || used.Input < 0 || u.Model == "" {
				return unknown("the tokens of an answer")
			}
			if !st.Counted {
				st.Counted, st.First = true, st.Last-whole
			}
			st.Sum += whole
			st.Events = append(st.Events, cachedEvent{At: at, Answer: &service.UsageLine{Model: u.Model, Tokens: used}})
		case "event_msg":
			said, tokens, err := codexEvent(l.Payload)
			if err != nil {
				return err
			}
			st.Older = st.Older || tokens && !st.Counted
			if said != nil {
				ev := event{at: at, said: said}
				st.Events = append(st.Events, ev.toCached())
			}
		}
		return nil
	})
	out = &record{began: st.Began, helper: st.Helper, events: toEvents(st.Events)}
	id = st.ID
	switch {
	case err != nil:
	case id == "" && !stopped:
		err = unknown("an empty file")
	case !st.Inherited && (st.Older || st.First != 0):
		err = unknown("answers from before version 0.160")
	case st.Last-st.First != st.Sum:
		err = unknown("answers are missing")
	}
	return id, out, stopped, err
}

// codexEvent reads what a tool said, and whether tokens were counted the older way. A thread
// keeps the calls of its tools in one of two forms.
func codexEvent(raw json.RawMessage) (*said, bool, error) {
	var e struct {
		Type string `json:"type"`
		// Of mcp_tool_call_end.
		Invocation struct {
			Tool string `json:"tool"`
		} `json:"invocation"`
		Result json.RawMessage `json:"result"`
		// Of item_completed.
		Item json.RawMessage `json:"item"`
		// Of token_count.
		Info *struct {
			Last counts `json:"last_token_usage"`
		} `json:"info"`
	}
	var kind struct {
		Type string `json:"type"`
	}
	if err := decode(raw, &kind, "an event"); err != nil {
		return nil, false, err
	}
	switch kind.Type {
	case "mcp_tool_call_end", "item_completed", "token_count":
	default:
		return nil, false, nil
	}
	if err := decode(raw, &e, "the event "+kind.Type); err != nil {
		return nil, false, err
	}
	switch kind.Type {
	case "token_count":
		if e.Info == nil {
			return nil, false, nil
		}
		n, err := e.Info.Last.read("total_tokens")
		return nil, n > 0, err
	case "mcp_tool_call_end":
		var result struct {
			Ok codexResult `json:"Ok"`
		}
		if json.Unmarshal(e.Result, &result) != nil {
			return nil, false, unknown("the answer of a tool")
		}
		return heard(e.Invocation.Tool, result.Ok.text()), false, nil
	}
	var item struct {
		Type   string      `json:"type"`
		Tool   string      `json:"tool"`
		Result codexResult `json:"result"`
	}
	if json.Unmarshal(e.Item, &item) != nil || item.Type != "McpToolCall" {
		return nil, false, nil
	}
	return heard(item.Tool, item.Result.text()), false, nil
}
