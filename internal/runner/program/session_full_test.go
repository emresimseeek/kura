package program

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestSessionFullDetection(t *testing.T) {
	positives := []string{
		"prompt is too long: 210000 tokens > 200000 maximum",
		"invalid_request_error: context_length_exceeded",
		"This model's maximum context length is 128000 tokens.",
		"input token count exceeds the maximum number of tokens allowed",
	}
	for _, msg := range positives {
		if !isSessionFullText(msg) {
			t.Errorf("isSessionFullText(%q) = false, want true", msg)
		}
	}
	if isSessionFullText("syntax error on line 12") {
		t.Errorf("generic error matched session full")
	}
	if !isCodexSessionFull(codexTurnError{CodexErrorInfo: json.RawMessage(`"contextWindowExceeded"`)}) {
		t.Errorf("codex contextWindowExceeded did not match")
	}
	if !isACPSessionFull(&rpcError{Message: "context_length_exceeded"}) {
		t.Errorf("acp rpcError did not match")
	}
	if isACPSessionFull(errors.New("permission denied")) {
		t.Errorf("acp generic error matched")
	}
}
