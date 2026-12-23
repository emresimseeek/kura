package usage

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"path/filepath"
	"strings"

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
	main, err := claudeRecord(ctx, h.Transcript, room)
	if err != nil {
		return session{}, err
	}
	out := session{id: h.Session, records: []*record{main}}
	helpers := filepath.Join(strings.TrimSuffix(h.Transcript, ".jsonl"), "subagents")
	err = filepath.WalkDir(helpers, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasPrefix(d.Name(), "agent-") || filepath.Ext(path) != ".jsonl" {
			return err
		}
		r, err := claudeRecord(ctx, path, room)
		if err != nil {
			return err
		}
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

func claudeRecord(ctx context.Context, path string, room *int64) (*record, error) {
	out := &record{}
	// requests are those that this session made, refs the one of each answer in out.events.
	requests, refs := map[string]bool{}, map[int]string{}
	answers, tools := map[string]int{}, map[string]string{}
	err := lines(ctx, path, room, func(raw []byte) error {
		var l claudeLine
		if err := decode(raw, &l, "a line that is no JSON"); err != nil {
			return err
		}
		if l.Type == "api-request" {
			requests[l.ID] = true
		}
		if l.Type != "assistant" && l.Type != "user" {
			return nil
		}
		at, err := instant(l.Timestamp)
		if err != nil {
			return err
		}
		if out.began.IsZero() {
			out.began = at
		}
		var m claudeMessage
		if err := decode(l.Message, &m, "a message"); err != nil {
			return err
		}
		blocks := textBlocks(m.Content)
		if l.Type == "user" {
			for _, b := range blocks {
				name := tools[b.ToolUseID]
				if b.Type != "tool_result" || !strings.HasPrefix(name, "mcp__") {
					continue
				}
				if s := heard(name, l.result(b, len(blocks))); s != nil {
					out.events = append(out.events, event{at: at, said: s})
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
				tools[b.ID] = b.Name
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
		if i, ok := answers[m.ID]; ok {
			t := &out.events[i].answer.Tokens
			*t = service.Tokens{Input: max(t.Input, used.Input), CacheWrite: max(t.CacheWrite, used.CacheWrite),
				CacheRead: max(t.CacheRead, used.CacheRead), Output: max(t.Output, used.Output)}
			return nil
		}
		answers[m.ID], refs[len(out.events)] = len(out.events), l.RequestRef
		out.events = append(out.events, event{at: at, answer: &service.UsageLine{Model: m.Model, Tokens: used}})
		return nil
	})
	for i, ref := range refs {
		if !requests[ref] {
			out.events[i].answer = nil
		}
	}
	return out, err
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
