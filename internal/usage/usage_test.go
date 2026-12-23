package usage

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/service"
)

const (
	run1 = "00000000-0000-4000-8000-000000000001"
	run2 = "00000000-0000-4000-8000-000000000002"
	run3 = "00000000-0000-4000-8000-000000000003"
)

// The records in testdata are written by hand and tell the same story, with 1, 2, 4 and so on
// as the numbers of the answers, so that a sum shows which of them are in it: 1 before any run,
// 2 in the first one, 4 with another model in the second one, 8 by a helper that began in the
// first one, 16 after the second one ended, and 64 in the session that this one goes on from.
func line(model string, helper bool, n, cacheWrite int64) service.UsageLine {
	return service.UsageLine{Model: model, Helper: helper, Tokens: service.Tokens{Input: n, CacheWrite: cacheWrite * n, CacheRead: 100 * n, Output: 2 * n}}
}

func story(cacheWrite int64, own, helper bool) Report {
	var r Report
	if own {
		r.Loose = []service.UsageLine{line("model-a", false, 1, cacheWrite)}
		r.Runs = []service.RunLines{{ID: run1, Lines: []service.UsageLine{line("model-a", false, 2+16, cacheWrite)}},
			{ID: run2, Lines: []service.UsageLine{line("model-b", false, 4, cacheWrite)}}}
	}
	if helper && own {
		r.Runs[0].Lines = append(r.Runs[0].Lines, line("model-a", true, 8, cacheWrite))
	} else if helper {
		r.Runs = []service.RunLines{{ID: run1, Lines: []service.UsageLine{line("model-a", true, 8, cacheWrite)}}}
	}
	return r
}

func hookInput(t *testing.T, h hook) string {
	t.Helper()
	raw, err := json.Marshal(map[string]string{"hook_event_name": h.Event, "session_id": h.Session, "transcript_path": h.Transcript, "agent_transcript_path": h.AgentTranscript})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func file(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestRead(t *testing.T) {
	const geminiFile = "testdata/gemini-cli/chats/session-2026-01-05.jsonl"
	tests := []struct {
		name, program, in, id string
		want                  Report
		session               string
	}{
		{"claude-code", "claude-code", hookInput(t, hook{Session: "session", Transcript: "testdata/claude-code/session.jsonl"}), "", story(10, true, true), "session"},
		{"codex", "codex", hookInput(t, hook{Event: "Stop", Session: "thread-1", Transcript: "testdata/codex/thread.jsonl"}), "", story(10, true, false), "thread-1"},
		{"helper of codex", "codex", hookInput(t, hook{Event: "SubagentStop", Session: "thread-1", Transcript: "testdata/codex/thread.jsonl",
			AgentTranscript: "testdata/codex/helper.jsonl"}), "", story(10, false, true), "thread-2"},
		{"gemini-cli", "gemini-cli", hookInput(t, hook{Session: "session-1", Transcript: geminiFile}), "", story(0, true, true), "session-1"},
		{"opencode", "opencode", file(t, "testdata/opencode/session.json"), "ses-1", story(10, true, true), "ses-1"},
	}
	seen := map[string]bool{}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Read(t.Context(), tt.program, strings.NewReader(tt.in), tt.id)
			if err != nil {
				t.Fatal(err)
			}
			if len(got.Session) != 64 || strings.Contains(got.Session, tt.session) || seen[got.Session] {
				t.Errorf("session = %q, want a hash of its own", got.Session)
			}
			seen[got.Session] = true
			got.Session = ""
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got  %+v\nwant %+v", got, tt.want)
			}
		})
	}
}

// changed is a copy of a record with one text in it replaced, or with more at its end.
func changed(t *testing.T, path, old, new string) string {
	t.Helper()
	text := file(t, path)
	if old == "" {
		text += new
	} else if !strings.Contains(text, old) {
		t.Fatalf("%s has no %q", path, old)
	} else {
		text = strings.ReplaceAll(text, old, new)
	}
	out := filepath.Join(t.TempDir(), "changed.jsonl")
	if err := os.WriteFile(out, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return out
}

func readFile(t *testing.T, program, path string) (Report, error) {
	t.Helper()
	if program == "opencode" {
		return Read(t.Context(), program, strings.NewReader(file(t, path)), "ses-1")
	}
	return Read(t.Context(), program, strings.NewReader(hookInput(t, hook{Session: "s", Transcript: path})), "")
}

// A program may change its records at any time. Then nothing is known, and no number is made up.
func TestUnknownRecord(t *testing.T) {
	const (
		claudeFile = "testdata/claude-code/session.jsonl"
		codexFile  = "testdata/codex/thread.jsonl"
		geminiFile = "testdata/gemini-cli/chats/session-2026-01-05.jsonl"
		openFile   = "testdata/opencode/session.json"
	)
	tests := []struct{ name, program, path, old, new string }{
		{"no JSON", "claude-code", claudeFile, "", "what is this\n"},
		{"another name for a number", "claude-code", claudeFile, "cache_read_input_tokens", "cached"},
		{"a number as a text", "claude-code", claudeFile, `"output_tokens":2`, `"output_tokens":"2"`},
		{"a number below zero", "claude-code", claudeFile, `"output_tokens":2`, `"output_tokens":-2`},
		{"no request", "claude-code", claudeFile, "requestRef", "request"},
		{"no message ID", "claude-code", claudeFile, `"id":"msg-3"`, `"uid":"msg-3"`},
		{"no time", "claude-code", claudeFile, `"timestamp"`, `"at"`},

		{"no session", "codex", codexFile, "session_meta", "meta"},
		{"another name for a number", "codex", codexFile, "cached_input_tokens", "cached"},
		{"more from the cache than there is", "codex", codexFile, `"input_tokens":222`, `"input_tokens":22`},
		{"an answer is missing", "codex", codexFile, `"token_usage_record","payload":{"thread_id":"thread-1","model":"model-b"`, `"other","payload":{"thread_id":"thread-1","model":"model-b"`},
		{"counted the older way", "codex", "testdata/codex/older.jsonl", `"total_tokens":113`, `"total_tokens":114`},

		{"no session", "gemini-cli", geminiFile, "sessionId", "session"},
		{"another name for a number", "gemini-cli", geminiFile, `"cached"`, `"cache"`},
		{"no model", "gemini-cli", geminiFile, `"model":"model-b"`, `"name":"model-b"`},
		{"a line of no known form", "gemini-cli", geminiFile, "", `{"what":"is this"}` + "\n"},

		{"no JSON", "opencode", openFile, "", "what is this"},
		{"another name for a number", "opencode", openFile, `"reasoning"`, `"thinking"`},
		{"no cache", "opencode", openFile, `"cache"`, `"cached"`},
		{"no session", "opencode", openFile, `"info"`, `"about"`},
	}
	for _, tt := range tests {
		t.Run(tt.program+" "+tt.name, func(t *testing.T) {
			got, err := readFile(t, tt.program, changed(t, tt.path, tt.old, tt.new))
			if !errors.Is(err, ErrUnknown) || !reflect.DeepEqual(got, Report{}) {
				t.Errorf("got %+v and error %v, want nothing and an unknown form", got, err)
			}
		})
	}
}

// The program can still be writing the last line, and the next report has it.
func TestHalfLine(t *testing.T) {
	for program, path := range map[string]string{
		"claude-code": "testdata/claude-code/session.jsonl",
		"codex":       "testdata/codex/thread.jsonl",
		"gemini-cli":  "testdata/gemini-cli/chats/session-2026-01-05.jsonl",
	} {
		want, err := readFile(t, program, changed(t, path, "", ""))
		if err != nil {
			t.Fatal(program, err)
		}
		got, err := readFile(t, program, changed(t, path, "", `{"type":"assist`))
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %+v and error %v, want %+v", program, got, err, want)
		}
	}
}

func TestNothingToRead(t *testing.T) {
	tests := []struct{ name, program, in, id, want string }{
		{"unknown program", "other", "{}", "", "unknown program"},
		{"nothing", "codex", "", "", "not what a hook gets"},
		{"no file named", "codex", "{}", "", "names no record"},
		{"file is gone", "claude-code", `{"session_id":"s","transcript_path":"testdata/none.jsonl"}`, "", "names no record"},
		{"other session", "opencode", file(t, "testdata/opencode/session.json"), "ses-9", "no export of this session"},
		{"parent of the session", "opencode", file(t, "testdata/opencode/session.json"), "ses-2", "no helper of this one"},
		{"claimed by code", "opencode", file(t, "testdata/opencode/code.json"), "ses-3", `"codemode": false`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Read(t.Context(), tt.program, strings.NewReader(tt.in), tt.id)
			if err == nil || !strings.Contains(err.Error(), tt.want) || !reflect.DeepEqual(got, Report{}) {
				t.Errorf("got %+v and error %v, want %q", got, err, tt.want)
			}
		})
	}
}

func TestLines(t *testing.T) {
	long := strings.Repeat("x", 3<<20)
	path := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(path, []byte("a\n\n"+long+"\nb\nc"), 0o600); err != nil {
		t.Fatal(err)
	}
	var got []string
	collect := func(b []byte) error { got = append(got, strings.TrimSuffix(string(b), "\n")); return nil }
	room := int64(maxRecord)
	if err := lines(t.Context(), path, &room, collect); err != nil || !reflect.DeepEqual(got, []string{"a", long, "b"}) {
		t.Errorf("%d lines, error %v", len(got), err)
	}
	room = 1 << 20
	if err := lines(t.Context(), path, &room, collect); err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Errorf("error %v, want one about the size", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	room = maxRecord
	if err := lines(ctx, path, &room, collect); !errors.Is(err, context.Canceled) {
		t.Errorf("error %v, want canceled", err)
	}
	if _, err := Read(ctx, "opencode", io.LimitReader(strings.NewReader("{}"), 2), "s"); !errors.Is(err, context.Canceled) {
		t.Errorf("error %v, want canceled", err)
	}
}

// at makes the events of a record, one second apart. A number is an answer with that many
// tokens, and a text what a tool said.
func at(steps ...any) *record {
	r := &record{}
	for i, s := range steps {
		e := event{at: time.Unix(int64(i), 0)}
		switch s := s.(type) {
		case int:
			e.answer = &service.UsageLine{Model: "m", Tokens: service.Tokens{Input: int64(s)}}
		case *said:
			e.said = s
		}
		r.events = append(r.events, e)
	}
	return r
}

func TestSplit(t *testing.T) {
	claim := func(id string) *said { return &said{runs: []run{{id, false}}} }
	end := func(id string) *said { return &said{runs: []run{{id, true}}} }
	seen := func(id string, ended bool) *said { return &said{runs: []run{{id, ended}}, asked: true} }
	many := func(ids ...string) *said {
		s := &said{}
		for _, id := range ids {
			s.runs = append(s.runs, run{id, false})
		}
		return s
	}
	tests := []struct {
		name   string
		record *record
		// want are the tokens by run, those of none under "".
		want map[string]int64
	}{
		{"no run", at(1, 2), map[string]int64{"": 3}},
		{"one", at(1, claim("a"), 2, 4), map[string]int64{"": 1, "a": 6}},
		{"one after the other", at(claim("a"), 1, end("a"), 2, claim("b"), 4), map[string]int64{"a": 1, "": 2, "b": 4}},
		{"one inside the other", at(claim("a"), 1, claim("b"), 2, end("b"), 4, end("a"), 8), map[string]int64{"a": 5, "b": 2, "": 8}},
		{"the outer one ends first", at(claim("a"), 1, claim("b"), 2, end("a"), 4, end("b"), 8), map[string]int64{"a": 1, "b": 6, "": 8}},
		{"back to an earlier one", at(claim("a"), claim("b"), claim("a"), 1, end("a"), 2), map[string]int64{"a": 1, "b": 2}},
		{"an end without a beginning", at(1, end("a"), 2), map[string]int64{"": 3}},
		{"a look at the own task", at(seen("a", false), 1), map[string]int64{"a": 1}},
		{"a look at a done one", at(seen("a", true), 1), map[string]int64{"": 1}},
		{"a look at another one", at(claim("a"), seen("b", false), 1), map[string]int64{"a": 1}},
		{"a look tells that it was taken back", at(claim("a"), 1, seen("a", true), 2), map[string]int64{"a": 1, "": 2}},
		{"the one before goes on after a take-back", at(claim("a"), claim("b"), 1, seen("b", true), 2), map[string]int64{"b": 1, "a": 2}},
		{"a look at another one that is done", at(claim("a"), seen("b", true), 1), map[string]int64{"a": 1}},
		{"a change of many", at(claim("a"), many("a", "b"), 1), map[string]int64{"a": 1}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := sums(session{records: []*record{tt.record}}.split())
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}
	t.Run("helpers", func(t *testing.T) {
		main := at(claim("a"), claim("b"), 1)
		early := at(2, claim("c"), 4)
		early.helper, early.within, early.began = true, main, time.Unix(0, 5)
		of := at(8)
		of.helper, of.within, of.began = true, early, time.Unix(1, 5)
		want := map[string]int64{"b": 1, "a": 2, "c": 12}
		if got := sums(session{records: []*record{main, early, of}}.split()); !reflect.DeepEqual(got, want) {
			t.Errorf("got %v, want %v", got, want)
		}
	})
}

func sums(r Report) map[string]int64 {
	out := map[string]int64{}
	for _, l := range r.Loose {
		out[""] += l.Input
	}
	for _, run := range r.Runs {
		for _, l := range run.Lines {
			out[run.ID] += l.Input
		}
	}
	return out
}

func TestHeard(t *testing.T) {
	one := `{"run":{"id":"` + run1 + `","ended":false},"key":"NOVA-1"}`
	tests := []struct {
		name, tool, answer string
		want               *said
	}{
		{"claim", "mcp__kura__claim_task", one, &said{runs: []run{{run1, false}}}},
		{"other ways to write a tool", "kura_update_task_status", one, &said{runs: []run{{run1, false}}}},
		{"without a server", "claim_task", one, &said{runs: []run{{run1, false}}}},
		{"read", "mcp_kura_get_task", one, &said{runs: []run{{run1, false}}, asked: true}},
		{"cut off behind it", "claim_task", one[:len(one)-8], &said{runs: []run{{run1, false}}}},
		{"cut off in it", "claim_task", one[:30], nil},
		{"many", "update_tasks", `{"tasks":[{"run":{"id":"` + run1 + `","ended":true},"key":"NOVA-1"},{"run":{"id":"` + run3 + `","ended":false},"key":"NOVA-3"}]}`,
			&said{runs: []run{{run1, true}, {run3, false}}}},
		{"a list of others", "list_tasks", `{"tasks":[{"key":"NOVA-1","title":"x"}]}`, nil},
		{"in a text", "get_task", `{"key":"NOVA-1","description":"{\"run\":{\"id\":\"` + run1 + `\",\"ended\":false}}"}`, nil},
		{"not first", "get_task", `{"key":"NOVA-1","run":{"id":"` + run1 + `","ended":false}}`, nil},
		{"no ID", "claim_task", `{"run":{"id":"NOVA-1","ended":false}}`, nil},
		{"no end", "claim_task", `{"run":{"id":"` + run1 + `"}}`, nil},
		{"no run", "claim_task", `{"run":null,"key":"NOVA-1"}`, nil},
		{"another tool", "mcp__kura__get_page", one, nil},
		{"no JSON", "claim_task", "it is taken", nil},
	}
	for _, tt := range tests {
		if got := heard(tt.tool, tt.answer); !reflect.DeepEqual(got, tt.want) {
			t.Errorf("%s: got %+v, want %+v", tt.name, got, tt.want)
		}
	}
}

func TestModelName(t *testing.T) {
	for in, want := range map[string]string{
		"model-a":     "model-a",
		"lab/model-a": "lab/model-a",
		"arn:aws:bedrock:eu-west-1:123456789012:inference-profile/eu.model-a": "eu.model-a",
		"/home/ann/models/model-a.gguf":                                       "model-a.gguf",
		"~/models/model-a/":                                                   "model-a",
		`C:\models\model-a.gguf`:                                              "model-a.gguf",
		"file:///Users/ann/secret/model-a.gguf":                               "model-a.gguf",
		"file:/Users/ann/secret/model-a.gguf":                                 "model-a.gguf",
		"C:/Users/ann/model-a.gguf":                                           "model-a.gguf",
		"local//Users/ann/model-a.gguf":                                       "model-a.gguf",
		"model-a:7b":                                                          "model-a:7b",
		strings.Repeat("ş", 90):                                               strings.Repeat("ş", 80),
	} {
		if got := modelName(in); got != want {
			t.Errorf("modelName(%q) = %q, want %q", in, got, want)
		}
	}
}
