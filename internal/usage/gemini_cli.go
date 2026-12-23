package usage

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/emresimseeek/kura/internal/service"
)

// geminiCLI reads the JSONL file of a session and those of its helpers, which lie in a folder
// beside it with the ID of the session as its name. The hooks are described in docs/hooks of
// the program. Read in the source of 2026-12-22 (packages/core/src/services/chatRecordingService.ts):
//
//   - The first line is about the session. Every message stands there anew when it changes, so
//     the last line with its ID holds, or the last one that has tokens.
//   - Going back in the conversation adds a line and deletes nothing, and what was used before
//     that stays used.
//   - input has what was read from the cache, but not the results of tools at the side of the model.
func geminiCLI(ctx context.Context, h hook, room *int64) (session, error) {
	id, main, stopped, err := geminiRecord(ctx, h.Transcript, room)
	if err != nil {
		return session{}, err
	}
	out := session{id: id, records: []*record{main}}
	if stopped {
		return out, nil
	}
	if err := geminiHelpers(ctx, filepath.Dir(h.Transcript), id, main, &out, room); err != nil {
		return session{}, err
	}
	return out, nil
}

var geminiID = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

func geminiHelpers(ctx context.Context, chats, id string, within *record, out *session, room *int64) error {
	if !geminiID.MatchString(id) || len(out.records) > 10_000 {
		return nil
	}
	files, err := os.ReadDir(filepath.Join(chats, id))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	for _, f := range files {
		if f.IsDir() || filepath.Ext(f.Name()) != ".jsonl" {
			continue
		}
		of, r, stopped, err := geminiRecord(ctx, filepath.Join(chats, id, f.Name()), room)
		if err != nil {
			return err
		}
		r.helper, r.within = true, within
		out.records = append(out.records, r)
		if stopped {
			return nil
		}
		if of == id {
			continue
		}
		if err := geminiHelpers(ctx, chats, of, r, out, room); err != nil {
			return err
		}
	}
	return nil
}

type geminiMessage struct {
	ID        string `json:"id"`
	Timestamp string `json:"timestamp"`
	Type      string `json:"type"`
	Model     string `json:"model"`
	Tokens    counts `json:"tokens"`
	ToolCalls []struct {
		ID     string `json:"id"`
		Name   string `json:"name"`
		Status string `json:"status"`
		// Result is a list of parts, or a text.
		Result json.RawMessage `json:"result"`
	} `json:"toolCalls"`
}

type geminiState struct {
	ID      string          `json:"id,omitempty"`
	Began   time.Time       `json:"began,omitzero"`
	Answers map[string]int  `json:"answers,omitempty"`
	Calls   map[string]bool `json:"calls,omitempty"`
	Events  []cachedEvent   `json:"events,omitempty"`
}

func (s *geminiState) reset() {
	*s = geminiState{
		Answers: map[string]int{},
		Calls:   map[string]bool{},
	}
}

func geminiRecord(ctx context.Context, path string, room *int64) (id string, out *record, stopped bool, err error) {
	var st geminiState
	st.reset()
	message := func(raw json.RawMessage) error {
		var m geminiMessage
		if err := decode(raw, &m, "a message"); err != nil {
			return err
		}
		if m.Type != "gemini" {
			return nil
		}
		at, err := instant(m.Timestamp)
		if err != nil {
			return err
		}
		if m.Tokens != nil {
			r := reader{c: m.Tokens}
			used := service.Tokens{CacheRead: r.sum("cached"), Output: r.sum("output") + r.optional("thoughts")}
			used.Input = r.sum("input") - used.CacheRead + r.optional("tool")
			if r.err != nil || used.Input < 0 || m.Model == "" || m.ID == "" {
				return unknown("the tokens of an answer")
			}
			if i, ok := st.Answers[m.ID]; ok {
				st.Events[i].Answer.Tokens = used
			} else {
				st.Answers[m.ID] = len(st.Events)
				st.Events = append(st.Events, cachedEvent{At: at, Answer: &service.UsageLine{Model: m.Model, Tokens: used}})
			}
		}
		for _, c := range m.ToolCalls {
			if c.Status != "success" || st.Calls[c.ID] || !strings.HasPrefix(c.Name, "mcp_") {
				continue
			}
			if s := heard(c.Name, geminiResult(c.Result)); s != nil {
				st.Calls[c.ID] = true
				ev := event{at: at, said: s}
				st.Events = append(st.Events, ev.toCached())
			}
		}
		return nil
	}
	stopped, err = readCached(ctx, "gemini-cli", path, room, &st, st.reset, func(raw []byte) error {
		var l struct {
			ID      string           `json:"id"`
			Session string           `json:"sessionId"`
			Start   string           `json:"startTime"`
			Type    string           `json:"type"`
			Set     *json.RawMessage `json:"$set"`
			Patch   *json.RawMessage `json:"$patch"`
			Rewind  *string          `json:"$rewindTo"`
		}
		if err := decode(raw, &l, "a line that is no JSON"); err != nil {
			return err
		}
		switch {
		case st.ID == "":
			if l.Session == "" {
				return unknown("a beginning without the session")
			}
			st.ID = l.Session
			st.Began, err = instant(l.Start)
			return err
		case l.Set != nil:
			var set struct {
				Messages []json.RawMessage `json:"messages"`
			}
			if err := decode(*l.Set, &set, "a change of the session"); err != nil {
				return err
			}
			for _, m := range set.Messages {
				if err := message(m); err != nil {
					return err
				}
			}
			return nil
		case l.Patch != nil, l.Rewind != nil, l.Session != "":
			return nil
		case l.ID == "" || l.Type == "":
			return unknown("a line that is no message")
		}
		return message(raw)
	})
	id = st.ID
	out = &record{began: st.Began, events: toEvents(st.Events)}
	if err == nil && id == "" && !stopped {
		err = unknown("an empty file")
	}
	return id, out, stopped, err
}

// geminiResult is the text that a tool answered, without the mark that the program puts
// around what comes from outside.
func geminiResult(raw json.RawMessage) string {
	var parts []struct {
		Response struct {
			Response struct {
				Output string `json:"output"`
			} `json:"response"`
		} `json:"functionResponse"`
	}
	if json.Unmarshal(raw, &parts) != nil || len(parts) == 0 {
		return ""
	}
	text := parts[0].Response.Response.Output
	if strings.HasPrefix(text, "<untrusted_context") {
		_, text, _ = strings.Cut(text, "\n")
	}
	return text
}
