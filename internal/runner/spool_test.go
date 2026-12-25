package runner

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSpoolDropsOldestTextAndMarks(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "job.spool")
	sp, _, err := newStepSpool(path, 900, 100)
	if err != nil {
		t.Fatalf("newStepSpool: %v", err)
	}

	// Keep an error step near the start and flood text steps.
	if err := sp.Append(Step{Seq: 1, Kind: StepError, Title: "err", Body: "keep-me", At: 1000}); err != nil {
		t.Fatalf("append error: %v", err)
	}
	for seq := int64(2); seq <= 15; seq++ {
		if err := sp.Append(Step{Seq: seq, Kind: StepText, Title: "out", Body: strings.Repeat("a", 180), At: 1000 + seq}); err != nil {
			t.Fatalf("append %d: %v", seq, err)
		}
	}

	req, count, err := sp.NextBatch(1)
	if err != nil {
		t.Fatalf("NextBatch: %v", err)
	}
	if count == 0 || len(req.Steps) != count {
		t.Fatalf("expected non-empty batch, got %d", count)
	}

	var sawMarker, sawError, sawLast bool
	var prevSeq int64
	for _, s := range req.Steps {
		if s.Seq <= prevSeq {
			t.Fatalf("steps not strictly ascending: %d after %d", s.Seq, prevSeq)
		}
		prevSeq = s.Seq
		if s.Kind == StepStatus && s.Title == dropMarkerTitle {
			sawMarker = true
			if !strings.Contains(s.Body, "dropped") {
				t.Fatalf("unexpected marker body: %q", s.Body)
			}
		}
		if s.Kind == StepError && s.Body == "keep-me" {
			sawError = true
		}
		if s.Seq == 15 {
			sawLast = true
		}
	}
	if !sawMarker {
		t.Fatalf("expected drop marker in %+v", req.Steps)
	}
	if !sawError {
		t.Fatalf("expected error step to survive text eviction")
	}
	if !sawLast {
		t.Fatalf("expected newest step to survive eviction")
	}

	// Simulate crash with a torn trailing JSONL line and reload.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(`{"seq":99,"kind":"text"`)
	_ = f.Close()

	sp2, maxSeq, err := newStepSpool(path, 900, 100)
	if err != nil {
		t.Fatalf("reload spool: %v", err)
	}
	if maxSeq != 15 {
		t.Fatalf("expected maxSeq 15, got %d", maxSeq)
	}
	if sp2.Len() != count {
		t.Fatalf("expected reloaded len %d, got %d", count, sp2.Len())
	}

	if err := sp2.Ack(count); err != nil {
		t.Fatalf("Ack: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("expected spool file removed when empty, got err=%v", err)
	}
}

func TestSpoolBatchRespectsLimitsAndUTF8(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "big.spool")
	sp, _, err := newStepSpool(path, defaultSpoolBytes, defaultSpoolSteps)
	if err != nil {
		t.Fatalf("newStepSpool: %v", err)
	}

	bigBody := strings.Repeat("ğ", 2500) // 5000 bytes in UTF-8
	for seq := int64(1); seq <= 120; seq++ {
		if err := sp.Append(Step{Seq: seq, Kind: StepTool, Title: "tool", Body: bigBody, At: seq}); err != nil {
			t.Fatalf("append %d: %v", seq, err)
		}
	}

	req, count, err := sp.NextBatch(3)
	if err != nil {
		t.Fatalf("NextBatch: %v", err)
	}
	if count > maxBatchSteps {
		t.Fatalf("batch count %d exceeds %d", count, maxBatchSteps)
	}
	raw, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) > maxBatchBytes {
		t.Fatalf("batch bytes %d exceeds %d", len(raw), maxBatchBytes)
	}
	for _, s := range req.Steps {
		if len(s.Body) > maxStepBodyBytes {
			t.Fatalf("step body %d exceeds %d", len(s.Body), maxStepBodyBytes)
		}
		if !utf8.ValidString(s.Body) {
			t.Fatalf("step body contains invalid UTF-8")
		}
	}
}

func TestSpoolNonTextFallbackKeepsNewest(t *testing.T) {
	dir := t.TempDir()
	sp, _, err := newStepSpool(filepath.Join(dir, "tool.spool"), 4<<20, 5)
	if err != nil {
		t.Fatal(err)
	}
	for seq := int64(1); seq <= 10; seq++ {
		if err := sp.Append(Step{Seq: seq, Kind: StepTool, Title: "t", Body: "b", At: seq}); err != nil {
			t.Fatal(err)
		}
	}
	req, count, err := sp.NextBatch(1)
	if err != nil {
		t.Fatal(err)
	}
	if count > 5 {
		t.Fatalf("expected <= 5 steps, got %d", count)
	}
	if req.Steps[0].Kind != StepStatus || req.Steps[0].Title != dropMarkerTitle {
		t.Fatalf("expected marker first, got %+v", req.Steps[0])
	}
	if req.Steps[len(req.Steps)-1].Seq != 10 {
		t.Fatalf("expected newest step seq 10, got %d", req.Steps[len(req.Steps)-1].Seq)
	}
}
