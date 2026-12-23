package usage

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"path/filepath"
	"strings"
	"time"

	"github.com/emresimseeek/kura/internal/service"
)

// claudeCode reads the JSONL file of a session and those of its helpers, which lie in a folder
// beside it. https://code.claude.com/docs/en/hooks has the hooks; the file has no description.
// As seen in 2.1.353:
//
//   - A line of type assistant is one block of an answer. All blocks of an answer have its
//     message.id and the same usage.
//   - A branched session begins with copies of the lines of the other one, under its own ID.
//     An answer names its request in requestRef, and only a session that asked itself has the
//     line of type api-request with that ID.
//   - The result of a tool stands in a line of type user.
func claudeCode(ctx context.Context, h hook, room *int64) (session, error) {
	main, stopped, err := claudeRecord(ctx, h.Transcript, room)
	if err != nil {
		return session{}, err
	}
	out := session{id: h.Session, records: []*record{main}}
	if stopped {
		return out, nil
	}
	helpers := filepath.Join(strings.TrimSuffix(h.Transcript, ".jsonl"), "subagents")
	err = filepath.WalkDir(helpers, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasPrefix(d.Name(), "agent-") || filepath.Ext(path) != ".jsonl" {
			return err
		}
		if stopped {
			return fs.SkipAll
		}
		r, stop, err := claudeRecord(ctx, path, room)
		if err != nil {
			return err
		}
		stopped = stop
		r.helper, r.within = true, main
		out.records = append(out.records, r)
		return nil
	})
	if errors.Is(err, fs.ErrNotExist) {
		err = nil
	}
	return out, err
}

type claudeLine struct {
	Type       string `json:"type"`
	ID         string `json:"id"`
	Timestamp  string `json:"timestamp"`
	RequestRef string `json:"requestRef"`
	// Message is a text in some types of lines.
	Message json.RawMessage `json:"message"`
	MCP     json.RawMessage `json:"mcpMeta"`
}

type claudeMessage struct {
	ID      string          `json:"id"`
	Model   string          `json:"model"`
	Content json.RawMessage `json:"content"`
	Usage   counts          `json:"usage"`
}

type claudeBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
}

type claudeState struct {
	Began    time.Time         `json:"began,omitzero"`
	Events   []cachedEvent     `json:"events,omitempty"`
	Requests map[string]bool   `json:"requests,omitempty"`
	Refs     map[int]string    `json:"refs,omitempty"`
	Answers  map[string]int    `json:"answers,omitempty"`
	Tools    map[string]string `json:"tools,omitempty"`
}

func (s *claudeState) reset() {
	*s = claudeState{
		Requests: map[string]bool{},
		Refs:     map[int]string{},
		Answers:  map[string]int{},
		Tools:    map[string]string{},
	}
}

func claudeRecord(ctx context.Context, path string, room *int64) (*record, bool, error) {
	var st claudeState
	st.reset()
	stopped, err := readCached(ctx, "claude-code", path, room, &st, st.reset, func(raw []byte) error {
		var l claudeLine
		if err := decode(raw, &l, "a line that is no JSON"); err != nil {
			return err
		}
		if l.Type == "api-request" {
			st.Requests[l.ID] = true
		}
		if l.Type != "assistant" && l.Type != "user" {
			return nil
		}
		at, err := instant(l.Timestamp)
		if err != nil {
			return err
		}
		if st.Began.IsZero() {
			st.Began = at
		}
		var m claudeMessage
		if err := decode(l.Message, &m, "a message"); err != nil {
			return err
		}
		blocks := textBlocks(m.Content)
		if l.Type == "user" {
			for _, b := range blocks {
				name := st.Tools[b.ToolUseID]
				if b.Type != "tool_result" || !strings.HasPrefix(name, "mcp__") {
					continue
				}
				if s := heard(name, l.result(b, len(blocks))); s != nil {
					ev := event{at: at, said: s}
					st.Events = append(st.Events, ev.toCached())
				}
			}
			return nil
		}
		// The program writes answers of its own, such as that of a failed request.
		if m.Model == "<synthetic>" {
			return nil
		}
		for _, b := range blocks {
			if b.Type == "tool_use" {
				st.Tools[b.ID] = b.Name
			}
		}
		if m.ID == "" || m.Model == "" || l.RequestRef == "" || blocks == nil {
			return unknown("an answer without its request")
		}
		r := reader{c: m.Usage}
		used := service.Tokens{Input: r.sum("input_tokens"), CacheWrite: r.sum("cache_creation_input_tokens"),
			CacheRead: r.sum("cache_read_input_tokens"), Output: r.sum("output_tokens")}
		if r.err != nil {
			return r.err
		}
		if i, ok := st.Answers[m.ID]; ok {
			t := &st.Events[i].Answer.Tokens
			*t = service.Tokens{Input: max(t.Input, used.Input), CacheWrite: max(t.CacheWrite, used.CacheWrite),
				CacheRead: max(t.CacheRead, used.CacheRead), Output: max(t.Output, used.Output)}
			return nil
		}
		st.Answers[m.ID], st.Refs[len(st.Events)] = len(st.Events), l.RequestRef
		st.Events = append(st.Events, cachedEvent{At: at, Answer: &service.UsageLine{Model: m.Model, Tokens: used}})
		return nil
	})
	out := &record{began: st.Began, events: toEvents(st.Events)}
	for i, ref := range st.Refs {
		if !st.Requests[ref] {
			out.events[i].answer = nil
		}
	}
	return out, stopped, err
}

// result is what a tool answered. A long answer is only a hint in the message, and then
// stands in full beside it.
func (l claudeLine) result(b claudeBlock, blocks int) string {
	var meta struct {
		Structured json.RawMessage `json:"structuredContent"`
	}
	if blocks == 1 && json.Unmarshal(l.MCP, &meta) == nil && len(meta.Structured) > 0 {
		return string(meta.Structured)
	}
	var text strings.Builder
	for _, part := range textBlocks(b.Content) {
		text.WriteString(part.Text)
	}
	return text.String()
}

// textBlocks reads content, which is a text or a list of blocks.
func textBlocks(raw json.RawMessage) []claudeBlock {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return []claudeBlock{{Type: "text", Text: text}}
	}
	var blocks []claudeBlock
	if json.Unmarshal(raw, &blocks) != nil {
		return nil
	}
	return blocks
}
