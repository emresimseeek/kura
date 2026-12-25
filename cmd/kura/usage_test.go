package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

type unreadReader struct {
	read bool
}

func (r *unreadReader) Read([]byte) (int, error) {
	r.read = true
	return 0, errors.New("stdin must not be read")
}

func TestUsageNoOp(t *testing.T) {
	for _, args := range [][]string{
		{"usage"},
		{"usage", "claude-code"},
		{"usage", "codex", "--dry-run"},
		{"usage", "opencode", "sess-1"},
	} {
		in := &unreadReader{}
		var out bytes.Buffer
		if err := run(t.Context(), args, in, &out); err != nil {
			t.Errorf("%v: unexpected error %v", args, err)
		}
		if in.read {
			t.Errorf("%v: read from stdin", args)
		}
		if out.Len() != 0 {
			t.Errorf("%v: wrote %q", args, out.String())
		}
	}
	if strings.Contains(helpText, "usage ") {
		t.Errorf("helpText still lists usage command:\n%s", helpText)
	}
}
