package usage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/emresimseeek/kura/internal/service"
)

// antigravity reads the SQLite conversation database of Google Antigravity (agy).
// https://antigravity.google/docs/hooks describes the hook input (camelCase on stdin,
// Stop event in ~/.gemini/config/hooks.json). The database itself has no description.
// As seen in 1.6.1:
//
//   - The database sits at <app data>/conversations/<conversationId>.db, while
//     transcriptPath is <app data>/brain/<conversationId>/.system_generated/logs/transcript_full.jsonl.
//   - gen_metadata(idx, data, size) holds one protobuf message per model request. Field 1.4
//     holds token counts (2 input without cache, 3 output including thinking, 5 cache read
//     when non-zero, 11 answer ID) and field 1.19 holds the model name. Field 1.17 repeats
//     request attempts; in 1.6.1 only single successful attempts matching 1.4 were seen, so
//     only 1.4 is read.
//   - steps(idx, step_type, status, metadata, step_payload) holds model answers (type 15,
//     metadata.35 matches 1.4.11) and completed tool calls (type 132, status 3), where MCP
//     tool outputs stand in step_payload.140.2.6 when its type URL is McpTool.
func antigravity(ctx context.Context, in io.Reader, _ string) (session, error) {
	var h struct {
		Event          string `json:"hookEventName"`
		ConversationID string `json:"conversationId"`
		TranscriptPath string `json:"transcriptPath"`
	}
	if err := json.NewDecoder(io.LimitReader(in, 16<<20)).Decode(&h); err != nil {
		return session{}, errors.New("standard input is not what a hook gets")
	}
	if h.ConversationID == "" || h.TranscriptPath == "" {
		return session{}, errNoRecord
	}
	dbPath, err := antigravityDBPath(h.ConversationID, h.TranscriptPath)
	if err != nil {
		return session{}, err
	}
	if _, err := os.Stat(dbPath); errors.Is(err, os.ErrNotExist) {
		return session{}, errNoRecord
	} else if err != nil {
		return session{}, err
	}
	return readAntigravityDB(ctx, h.ConversationID, dbPath)
}

func antigravityDBPath(convID, transcriptPath string) (string, error) {
	if convID == "." || convID == ".." || strings.ContainsAny(convID, `/\`) {
		return "", unknown("a conversation ID")
	}
	dir := filepath.Clean(transcriptPath)
	// The docs call it transcript.jsonl, and 1.6.1 also gives transcript_full.jsonl.
	if name := filepath.Base(dir); !strings.HasPrefix(name, "transcript") || filepath.Ext(name) != ".jsonl" {
		return "", unknown("the path of the transcript")
	}
	dir = filepath.Dir(dir)
	want := []string{"logs", ".system_generated", convID, "brain"}
	for _, w := range want {
		if filepath.Base(dir) != w {
			return "", unknown("the path of the transcript")
		}
		dir = filepath.Dir(dir)
	}
	return filepath.Join(dir, "conversations", convID+".db"), nil
}

const (
	agyStepAnswer   = 15
	agyStepToolCall = 132
	agyStatusDone   = 3
	agyMcpToolType  = "type.googleapis.com/exa.cortex.core.tools.McpTool"
)

func sqliteFileURI(slashPath string) string {
	if !strings.HasPrefix(slashPath, "/") {
		slashPath = "/" + slashPath
	}
	u := url.URL{
		Scheme:   "file",
		Path:     slashPath,
		RawQuery: "mode=ro&_pragma=busy_timeout(2000)",
	}
	return u.String()
}

func readAntigravityDB(ctx context.Context, convID, dbPath string) (session, error) {
	abs, err := filepath.Abs(dbPath)
	if err != nil {
		return session{}, err
	}
	db, err := sql.Open("sqlite", sqliteFileURI(filepath.ToSlash(abs)))
	if err != nil {
		return session{}, err
	}
	defer db.Close()

	answers, err := readAntigravityMeta(ctx, db)
	if err != nil {
		return session{}, err
	}
	stepTimes, toolEvents, began, err := readAntigravitySteps(ctx, db)
	if err != nil {
		return session{}, err
	}

	type orderedEvent struct {
		stepIdx int64
		sub     int
		ev      event
	}
	var all []orderedEvent
	for i, a := range answers {
		var stepIdx int64
		var sub int
		var at time.Time
		if st, ok := stepTimes[a.answerID]; ok {
			stepIdx, at = st.idx, st.at
		} else if a.hasLastStep {
			stepIdx, sub = a.lastStepIdx, 1+i
		} else {
			stepIdx, sub = 1<<60, i
		}
		all = append(all, orderedEvent{
			stepIdx: stepIdx,
			sub:     sub,
			ev:      event{at: at, answer: &service.UsageLine{Model: a.model, Tokens: a.tokens}},
		})
	}
	for _, te := range toolEvents {
		all = append(all, orderedEvent{stepIdx: te.idx, sub: 0, ev: te.ev})
	}
	slices.SortStableFunc(all, func(x, y orderedEvent) int {
		if x.stepIdx != y.stepIdx {
			if x.stepIdx < y.stepIdx {
				return -1
			}
			return 1
		}
		return x.sub - y.sub
	})

	rec := &record{began: began, events: make([]event, len(all))}
	for i, o := range all {
		rec.events[i] = o.ev
	}
	return session{id: convID, records: []*record{rec}}, nil
}

type agyAnswer struct {
	answerID    string
	model       string
	tokens      service.Tokens
	hasLastStep bool
	lastStepIdx int64
}

func readAntigravityMeta(ctx context.Context, db *sql.DB) ([]agyAnswer, error) {
	rows, err := db.QueryContext(ctx, `SELECT data FROM gen_metadata ORDER BY idx`)
	if err != nil {
		if strings.Contains(err.Error(), "no such table") {
			return nil, unknown("missing gen_metadata table")
		}
		return nil, fmt.Errorf("cannot read the record: %w", err)
	}
	defer rows.Close()
	var out []agyAnswer
	for rows.Next() {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var data []byte
		if err := rows.Scan(&data); err != nil {
			return nil, unknown("gen_metadata row")
		}
		a, err := parseAgyGenMeta(data)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func parseAgyGenMeta(data []byte) (agyAnswer, error) {
	var inner []byte
	err := protoWalk(data, func(num uint64, wire uint8, val uint64, raw []byte) error {
		if num == 1 && wire == 2 {
			inner = raw
		}
		return nil
	})
	if err != nil || len(inner) == 0 {
		return agyAnswer{}, unknown("gen_metadata protobuf")
	}
	var out agyAnswer
	var usageRaw []byte
	err = protoWalk(inner, func(num uint64, wire uint8, val uint64, raw []byte) error {
		switch num {
		case 4:
			if wire != 2 {
				return unknown("gen_metadata usage")
			}
			usageRaw = raw
		case 19:
			if wire != 2 {
				return unknown("gen_metadata model")
			}
			out.model = string(raw)
		case 20:
			if wire == 2 {
				k, v, err := parseProtoKV(raw)
				if err != nil {
					return err
				}
				if k == "last_step_index" {
					if idx, err := strconv.ParseInt(v, 10, 64); err == nil && idx >= 0 {
						out.hasLastStep, out.lastStepIdx = true, idx
					}
				}
			}
		}
		return nil
	})
	if err != nil || len(usageRaw) == 0 || out.model == "" {
		return agyAnswer{}, unknown("gen_metadata fields")
	}
	var hasInput, hasOutput bool
	err = protoWalk(usageRaw, func(num uint64, wire uint8, val uint64, raw []byte) error {
		switch num {
		case 2:
			if wire != 0 {
				return unknown("tokens input")
			}
			hasInput, out.tokens.Input = true, int64(val)
		case 3:
			if wire != 0 {
				return unknown("tokens output")
			}
			hasOutput, out.tokens.Output = true, int64(val)
		case 5:
			if wire != 0 {
				return unknown("tokens cache read")
			}
			out.tokens.CacheRead = int64(val)
		case 11:
			if wire != 2 {
				return unknown("answer ID")
			}
			out.answerID = string(raw)
		}
		return nil
	})
	if err != nil || !hasInput || !hasOutput || out.answerID == "" ||
		out.tokens.Input < 0 || out.tokens.Output < 0 || out.tokens.CacheRead < 0 {
		return agyAnswer{}, unknown("gen_metadata tokens")
	}
	return out, nil
}

type agyStepTime struct {
	idx int64
	at  time.Time
}

type agyToolEvent struct {
	idx int64
	ev  event
}

func readAntigravitySteps(ctx context.Context, db *sql.DB) (map[string]agyStepTime, []agyToolEvent, time.Time, error) {
	rows, err := db.QueryContext(ctx, `SELECT idx, step_type, status, metadata, step_payload FROM steps ORDER BY idx`)
	if err != nil {
		if strings.Contains(err.Error(), "no such table") {
			return nil, nil, time.Time{}, unknown("missing steps table")
		}
		return nil, nil, time.Time{}, fmt.Errorf("cannot read the record: %w", err)
	}
	defer rows.Close()
	stepTimes := map[string]agyStepTime{}
	var toolEvents []agyToolEvent
	var began time.Time
	for rows.Next() {
		if err := ctx.Err(); err != nil {
			return nil, nil, time.Time{}, err
		}
		var idx, stepType, status int64
		var metadata, payload []byte
		if err := rows.Scan(&idx, &stepType, &status, &metadata, &payload); err != nil {
			return nil, nil, time.Time{}, unknown("steps row")
		}
		created, completed, answerID, err := parseAgyStepMeta(metadata)
		if err != nil {
			return nil, nil, time.Time{}, err
		}
		if began.IsZero() && !created.IsZero() {
			began = created
		}
		switch stepType {
		case agyStepAnswer:
			if answerID != "" {
				stepTimes[answerID] = agyStepTime{idx: idx, at: created}
			}
		case agyStepToolCall:
			if status != agyStatusDone || len(payload) == 0 {
				continue
			}
			s, err := parseAgyToolResult(payload)
			if err != nil {
				return nil, nil, time.Time{}, err
			}
			if s != nil {
				at := completed
				if at.IsZero() {
					at = created
				}
				toolEvents = append(toolEvents, agyToolEvent{idx: idx, ev: event{at: at, said: s}})
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, nil, time.Time{}, err
	}
	return stepTimes, toolEvents, began, nil
}

func parseAgyStepMeta(meta []byte) (created, completed time.Time, answerID string, err error) {
	if len(meta) == 0 {
		return
	}
	err = protoWalk(meta, func(num uint64, wire uint8, val uint64, raw []byte) error {
		switch num {
		case 1:
			if wire == 2 {
				t, err := parseProtoTime(raw)
				if err != nil {
					return err
				}
				created = t
			}
		case 8:
			if wire == 2 {
				t, err := parseProtoTime(raw)
				if err != nil {
					return err
				}
				completed = t
			}
		case 35:
			if wire == 2 {
				answerID = string(raw)
			}
		}
		return nil
	})
	return
}

func parseAgyToolResult(payload []byte) (*said, error) {
	var f140 []byte
	err := protoWalk(payload, func(num uint64, wire uint8, val uint64, raw []byte) error {
		if num == 140 && wire == 2 {
			f140 = raw
		}
		return nil
	})
	if err != nil || len(f140) == 0 {
		return nil, err
	}
	var f2 []byte
	err = protoWalk(f140, func(num uint64, wire uint8, val uint64, raw []byte) error {
		if num == 2 && wire == 2 {
			f2 = raw
		}
		return nil
	})
	if err != nil || len(f2) == 0 {
		return nil, err
	}
	var anyMsg []byte
	err = protoWalk(f2, func(num uint64, wire uint8, val uint64, raw []byte) error {
		if num == 6 && wire == 2 {
			anyMsg = raw
		}
		return nil
	})
	if err != nil || len(anyMsg) == 0 {
		return nil, err
	}
	var typeURL string
	var mcpRaw []byte
	err = protoWalk(anyMsg, func(num uint64, wire uint8, val uint64, raw []byte) error {
		switch num {
		case 1:
			if wire == 2 {
				typeURL = string(raw)
			}
		case 2:
			if wire == 2 {
				mcpRaw = raw
			}
		}
		return nil
	})
	if err != nil || typeURL != agyMcpToolType || len(mcpRaw) == 0 {
		return nil, err
	}
	var server, tool, result string
	var callRaw []byte
	err = protoWalk(mcpRaw, func(num uint64, wire uint8, val uint64, raw []byte) error {
		switch num {
		case 1:
			if wire == 2 {
				server = string(raw)
			}
		case 2:
			if wire == 2 {
				callRaw = raw
			}
		case 3:
			if wire == 2 {
				result = string(raw)
			}
		}
		return nil
	})
	if err != nil || len(callRaw) == 0 {
		return nil, err
	}
	err = protoWalk(callRaw, func(num uint64, wire uint8, val uint64, raw []byte) error {
		if num == 2 && wire == 2 {
			tool = string(raw)
		}
		return nil
	})
	if err != nil || server == "" || tool == "" {
		return nil, err
	}
	return heard("mcp_"+server+"_"+tool, result), nil
}

// Minimal strict protobuf wire-format decoder.

func protoWalk(b []byte, fn func(num uint64, wire uint8, val uint64, raw []byte) error) error {
	i := 0
	for i < len(b) {
		tag, n := protoVarint(b[i:])
		if n <= 0 {
			return unknown("invalid protobuf varint")
		}
		i += n
		num, wire := tag>>3, uint8(tag&7)
		if num == 0 {
			return unknown("invalid protobuf field number")
		}
		var val uint64
		var raw []byte
		switch wire {
		case 0: // varint
			v, m := protoVarint(b[i:])
			if m <= 0 {
				return unknown("truncated protobuf varint")
			}
			val, i = v, i+m
		case 1: // 64-bit
			if len(b)-i < 8 {
				return unknown("truncated protobuf 64-bit field")
			}
			raw, i = b[i:i+8], i+8
		case 2: // length-delimited
			l, m := protoVarint(b[i:])
			if m <= 0 || l > uint64(len(b)-i-m) {
				return unknown("truncated protobuf bytes field")
			}
			i += m
			raw, i = b[i:i+int(l)], i+int(l)
		case 5: // 32-bit
			if len(b)-i < 4 {
				return unknown("truncated protobuf 32-bit field")
			}
			raw, i = b[i:i+4], i+4
		default:
			return unknown("unsupported protobuf wire type")
		}
		if err := fn(num, wire, val, raw); err != nil {
			return err
		}
	}
	return nil
}

func protoVarint(b []byte) (uint64, int) {
	var v uint64
	var shift uint
	for i, c := range b {
		if i >= 10 || (i == 9 && c > 1) {
			return 0, -1
		}
		v |= uint64(c&0x7f) << shift
		if c < 0x80 {
			return v, i + 1
		}
		shift += 7
	}
	return 0, 0
}

func parseProtoKV(b []byte) (key, val string, err error) {
	err = protoWalk(b, func(num uint64, wire uint8, _ uint64, raw []byte) error {
		switch num {
		case 1:
			if wire == 2 {
				key = string(raw)
			}
		case 2:
			if wire == 2 {
				val = string(raw)
			}
		}
		return nil
	})
	return
}

func parseProtoTime(b []byte) (time.Time, error) {
	var secs, nanos int64
	err := protoWalk(b, func(num uint64, wire uint8, val uint64, _ []byte) error {
		switch num {
		case 1:
			if wire == 0 {
				secs = int64(val)
			}
		case 2:
			if wire == 0 {
				nanos = int64(val)
			}
		}
		return nil
	})
	if err != nil {
		return time.Time{}, err
	}
	return time.Unix(secs, nanos).UTC(), nil
}
