// Package usage reads the record that a program keeps of its own session, and tells Kura how
// many tokens each run in it used. The programs are free to change these records, so a reader
// takes only what it knows: when something does not fit, nothing is sent. Numbers that are
// missing can be seen in Kura, wrong ones cannot.
//
// Only numbers leave the computer: names of models, IDs of runs and the session as a hash.
package usage

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/emresimseeek/kura/internal/service"
)

// maxRecord is how much of the records of one session is read, helpers included.
const maxRecord = 512 << 20

// ErrUnknown is a record that is not as a reader expects it.
var ErrUnknown = errors.New("the record of this session has a form that this version of Kura does not know")

func unknown(what string) error { return fmt.Errorf("%w (%s)", ErrUnknown, what) }

var errNoRecord = errors.New("the program names no record of this session")

var errRoomFull = errors.New("read budget reached")

// readers has a program by what it is called on the command line. Each takes standard input
// and, where the program needs it, the ID of the session.
var readers = map[string]func(ctx context.Context, in io.Reader, id string) (session, error){
	"antigravity": antigravity,
	"claude-code": fromHook(claudeCode),
	"codex":       fromHook(codex),
	"gemini-cli":  fromHook(geminiCLI),
	"opencode":    openCode,
}

// Programs are those that can be read, by name.
func Programs() []string { return slices.Sorted(maps.Keys(readers)) }

// NeedsSession says whether the ID of the session has to be on the command line.
func NeedsSession(program string) bool { return program == "opencode" }

// Report is what the record of one session says.
type Report struct {
	// Session is a hash, because the ID could be looked up on the computer.
	Session string
	// Runs has the sums so far, in the order in which the runs were named.
	Runs []service.RunLines
	// Loose is what was used while no run was going on. It is never sent.
	Loose []service.UsageLine
}

// Read makes the report of a session of the program.
func Read(ctx context.Context, program string, in io.Reader, id string) (Report, error) {
	read, ok := readers[program]
	if !ok {
		return Report{}, fmt.Errorf("unknown program %q, use one of %s", program, strings.Join(Programs(), ", "))
	}
	s, err := read(ctx, in, id)
	if err != nil {
		return Report{}, err
	}
	if s.id == "" {
		return Report{}, unknown("a session without an ID")
	}
	out := s.split()
	sum := sha256.Sum256([]byte(program + ":" + s.id))
	out.Session = hex.EncodeToString(sum[:])
	return out, nil
}

// hook is what programs give their hooks on standard input.
type hook struct {
	Event      string `json:"hook_event_name"`
	Session    string `json:"session_id"`
	Transcript string `json:"transcript_path"`
	// AgentTranscript is the record of a helper that ended.
	AgentTranscript string `json:"agent_transcript_path"`
}

func fromHook(read func(ctx context.Context, h hook, room *int64) (session, error)) func(context.Context, io.Reader, string) (session, error) {
	return func(ctx context.Context, in io.Reader, _ string) (session, error) {
		var h hook
		if err := json.NewDecoder(io.LimitReader(in, 16<<20)).Decode(&h); err != nil {
			return session{}, errors.New("standard input is not what a hook gets")
		}
		if h.Transcript == "" && h.AgentTranscript == "" {
			return session{}, errNoRecord
		}
		room := int64(maxRecord)
		return read(ctx, h, &room)
	}
}

// lines gives fn every line of a file. What stands behind the last line break is left out,
// because the program can still be writing it.
func lines(ctx context.Context, path string, room *int64, fn func(line []byte) error) error {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return errNoRecord
	} else if err != nil {
		return err
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 1<<20)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		line, err := wholeLine(r, room)
		if errors.Is(err, errRoomFull) {
			return fmt.Errorf("the record of this session is larger than %d MiB", maxRecord>>20)
		} else if errors.Is(err, io.EOF) {
			return nil
		} else if err != nil {
			return err
		}
		if len(strings.TrimSpace(string(line[:min(len(line), 8)]))) == 0 {
			continue
		}
		if err := fn(line); err != nil {
			return err
		}
	}
}

func wholeLine(r *bufio.Reader, room *int64) ([]byte, error) {
	var long []byte
	for {
		part, err := r.ReadSlice('\n')
		if *room -= int64(len(part)); *room < 0 {
			return nil, errRoomFull
		}
		switch {
		case errors.Is(err, bufio.ErrBufferFull):
			long = append(long, part...)
			continue
		case err != nil:
			return nil, err
		case long == nil:
			return part, nil
		}
		return append(long, part...), nil
	}
}

// decode reads a value, or says what could not be read.
func decode(raw []byte, into any, what string) error {
	if err := json.Unmarshal(raw, into); err != nil {
		return unknown(what)
	}
	return nil
}

// counts are numbers by the name that a program gives them.
type counts map[string]json.RawMessage

// read adds the numbers with these names. One that is missing is an error, because it may
// only have a new name. null is none.
func (c counts) read(names ...string) (sum int64, err error) {
	for _, name := range names {
		raw, ok := c[name]
		var n *int64
		if !ok || json.Unmarshal(raw, &n) != nil || n != nil && *n < 0 {
			return 0, unknown("tokens without " + name)
		}
		if n != nil {
			sum += *n
		}
	}
	return sum, nil
}

// optional is read for a name that is not always there.
func (c counts) optional(name string) (int64, error) {
	if _, ok := c[name]; !ok {
		return 0, nil
	}
	return c.read(name)
}

// reader collects numbers and keeps the first error.
type reader struct {
	c   counts
	err error
}

func (r *reader) sum(names ...string) int64 {
	n, err := r.c.read(names...)
	r.err = errors.Join(r.err, err)
	return n
}

func (r *reader) optional(name string) int64 {
	n, err := r.c.optional(name)
	r.err = errors.Join(r.err, err)
	return n
}

// instant reads the time of a line.
func instant(v string) (time.Time, error) {
	t, err := time.Parse(time.RFC3339, v)
	if err != nil {
		return t, unknown("a time")
	}
	return t, nil
}
