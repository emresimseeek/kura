package runner

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"
)

const (
	maxStepTitleBytes = 512
	maxStepBodyBytes  = 4096
	maxBatchSteps     = 100
	maxBatchBytes     = 256 << 10
	defaultSpoolBytes = 4 << 20
	defaultSpoolSteps = 2000

	dropMarkerTitle = "Earlier output dropped"
)

// stepSpool stores unsent steps in memory and in a bounded JSONL file on disk.
// When the limit is reached, the oldest text steps are dropped and replaced by
// a single marker step, never dropping job completion data (stored separately).
type stepSpool struct {
	mu           sync.Mutex
	path         string
	maxBytes     int
	maxSteps     int
	steps        []Step
	totalBytes   int
	droppedCount int
	droppedOther bool
	markerSeq    int64
}

func newStepSpool(path string, maxBytes, maxSteps int) (*stepSpool, int64, error) {
	if maxBytes <= 0 {
		maxBytes = defaultSpoolBytes
	}
	if maxSteps <= 0 {
		maxSteps = defaultSpoolSteps
	}
	s := &stepSpool{
		path:     path,
		maxBytes: maxBytes,
		maxSteps: maxSteps,
	}
	maxSeq, err := s.load()
	return s, maxSeq, err
}

func (s *stepSpool) load() (int64, error) {
	raw, err := readFileNoSymlink(s.path, int64(s.maxBytes)*2)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	var maxSeq int64
	sc := bufio.NewScanner(bytes.NewReader(raw))
	sc.Buffer(make([]byte, 0, 16<<10), 64<<10)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var step Step
		if err := json.Unmarshal(line, &step); err != nil {
			// Ignore a torn trailing line from an abrupt crash.
			continue
		}
		if step.Seq > maxSeq {
			maxSeq = step.Seq
		}
		if step.Kind == StepStatus && step.Title == dropMarkerTitle && s.markerSeq == 0 {
			s.markerSeq = step.Seq
			var n int
			var kind string
			if _, scanErr := fmt.Sscanf(step.Body, "%d older %s", &n, &kind); scanErr == nil && n > 0 {
				s.droppedCount = n
				if kind == "steps" {
					s.droppedOther = true
				}
			}
		}
		s.steps = append(s.steps, step)
		s.totalBytes += len(line) + 1
	}
	return maxSeq, nil
}

// Append normalizes and persists a step, dropping oldest text steps if bounded limits are exceeded.
func (s *stepSpool) Append(step Step) error {
	step.Title = singleLine(step.Title, maxStepTitleBytes)
	step.Body = truncateUTF8(step.Body, maxStepBodyBytes)

	line, err := json.Marshal(step)
	if err != nil {
		return err
	}
	lineLen := len(line) + 1

	s.mu.Lock()
	defer s.mu.Unlock()

	s.steps = append(s.steps, step)
	s.totalBytes += lineLen

	evicted := s.compactLocked()
	if evicted {
		return s.rewriteLocked()
	}
	return s.appendLineLocked(line)
}

func (s *stepSpool) compactLocked() bool {
	evicted := false
	for (s.totalBytes > s.maxBytes || len(s.steps) > s.maxSteps) && len(s.steps) > 1 {
		idx := s.victimIndexLocked()
		if idx < 0 {
			break
		}
		victim := s.steps[idx]
		if victim.Kind != StepText {
			s.droppedOther = true
		}
		s.droppedCount++
		if s.markerSeq == 0 || victim.Seq < s.markerSeq {
			s.markerSeq = victim.Seq
		}
		vSize := stepJSONSize(victim)
		s.totalBytes -= vSize
		// Replace the first dropped position with the marker, or update the existing marker.
		s.steps = append(s.steps[:idx], s.steps[idx+1:]...)
		s.upsertMarkerLocked(victim.At)
		evicted = true
	}
	return evicted
}

// victimIndexLocked prefers the oldest text step, never drops the marker or the newest step.
func (s *stepSpool) victimIndexLocked() int {
	last := len(s.steps) - 1
	for i := 0; i < last; i++ {
		if s.steps[i].Kind == StepText {
			return i
		}
	}
	for i := 0; i < last; i++ {
		if s.steps[i].Kind == StepStatus && s.steps[i].Title == dropMarkerTitle {
			continue
		}
		return i
	}
	return -1
}

func (s *stepSpool) upsertMarkerLocked(at int64) {
	label := "older text steps"
	if s.droppedOther {
		label = "older steps"
	}
	body := fmt.Sprintf("%d %s were dropped while offline.", s.droppedCount, label)
	marker := Step{
		Seq:   s.markerSeq,
		Kind:  StepStatus,
		Title: dropMarkerTitle,
		Body:  body,
		At:    at,
	}
	for i := range s.steps {
		if s.steps[i].Kind == StepStatus && s.steps[i].Title == dropMarkerTitle {
			s.totalBytes -= stepJSONSize(s.steps[i])
			s.steps[i] = marker
			s.totalBytes += stepJSONSize(marker)
			return
		}
	}
	// Insert keeping ascending seq order.
	pos := 0
	for pos < len(s.steps) && s.steps[pos].Seq < marker.Seq {
		pos++
	}
	s.steps = append(s.steps, Step{})
	copy(s.steps[pos+1:], s.steps[pos:])
	s.steps[pos] = marker
	s.totalBytes += stepJSONSize(marker)
}

func stepJSONSize(step Step) int {
	raw, err := json.Marshal(step)
	if err != nil {
		return len(step.Title) + len(step.Body) + 64
	}
	return len(raw) + 1
}

func (s *stepSpool) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.steps)
}

// NextBatch returns up to 100 steps fitting within 256 KiB as JSON.
func (s *stepSpool) NextBatch(attempt int) (StepsRequest, int, error) {
	return s.NextBatchMax(attempt, maxBatchSteps)
}

// NextBatchMax returns up to maxSteps (clamped to 1..100) fitting within 256 KiB as JSON.
func (s *stepSpool) NextBatchMax(attempt, maxSteps int) (StepsRequest, int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if len(s.steps) == 0 {
		return StepsRequest{}, 0, nil
	}
	if maxSteps <= 0 || maxSteps > maxBatchSteps {
		maxSteps = maxBatchSteps
	}
	limit := min(len(s.steps), maxSteps)
	batch := make([]Step, 0, limit)
	est := 64
	for i := 0; i < limit; i++ {
		sz := stepJSONSize(s.steps[i]) + 1
		if len(batch) > 0 && est+sz > maxBatchBytes {
			break
		}
		batch = append(batch, s.steps[i])
		est += sz
	}
	req := StepsRequest{Attempt: attempt, Steps: batch}
	// Verify exact encoded payload size never exceeds server limit.
	for len(req.Steps) > 1 {
		raw, err := json.Marshal(req)
		if err != nil {
			return StepsRequest{}, 0, err
		}
		if len(raw) <= maxBatchBytes {
			break
		}
		req.Steps = req.Steps[:len(req.Steps)-1]
	}
	return req, len(req.Steps), nil
}

// DropFrontWithMarker drops the single front step after a permanent server refusal,
// replacing it with a drop marker unless the front step is already a marker.
func (s *stepSpool) DropFrontWithMarker(at int64) (Step, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if len(s.steps) == 0 {
		return Step{}, nil
	}
	victim := s.steps[0]
	s.totalBytes -= stepJSONSize(victim)
	s.steps = append([]Step(nil), s.steps[1:]...)
	if victim.Kind == StepStatus && victim.Title == dropMarkerTitle {
		s.markerSeq = 0
		s.droppedCount = 0
		s.droppedOther = false
	} else {
		if victim.Kind != StepText {
			s.droppedOther = true
		}
		s.droppedCount++
		if s.markerSeq == 0 || victim.Seq < s.markerSeq {
			s.markerSeq = victim.Seq
		}
		s.upsertMarkerLocked(at)
	}
	if s.totalBytes < 0 {
		s.totalBytes = 0
	}
	return victim, s.rewriteLocked()
}

// Ack removes n acknowledged steps from the front of the spool.
func (s *stepSpool) Ack(n int) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if n <= 0 {
		return nil
	}
	if n >= len(s.steps) {
		s.steps = nil
		s.totalBytes = 0
		s.markerSeq = 0
		s.droppedCount = 0
		s.droppedOther = false
		if err := os.Remove(s.path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	for i := 0; i < n; i++ {
		if s.steps[i].Kind == StepStatus && s.steps[i].Title == dropMarkerTitle {
			s.markerSeq = 0
			s.droppedCount = 0
			s.droppedOther = false
		}
		s.totalBytes -= stepJSONSize(s.steps[i])
	}
	s.steps = append([]Step(nil), s.steps[n:]...)
	if s.totalBytes < 0 {
		s.totalBytes = 0
	}
	return s.rewriteLocked()
}

func (s *stepSpool) Remove() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.steps = nil
	s.totalBytes = 0
	s.markerSeq = 0
	s.droppedCount = 0
	s.droppedOther = false
	_ = os.Remove(s.path)
}

func (s *stepSpool) appendLineLocked(line []byte) error {
	if s.path == "" {
		return nil
	}
	f, err := os.OpenFile(s.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	_, writeErr := f.Write(append(line, '\n'))
	closeErr := f.Close()
	if writeErr != nil {
		return writeErr
	}
	return closeErr
}

func (s *stepSpool) rewriteLocked() error {
	if s.path == "" {
		return nil
	}
	if len(s.steps) == 0 {
		if err := os.Remove(s.path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	var buf bytes.Buffer
	buf.Grow(s.totalBytes)
	for _, step := range s.steps {
		line, err := json.Marshal(step)
		if err != nil {
			return err
		}
		buf.Write(line)
		buf.WriteByte('\n')
	}
	return writeFileAtomic(s.path, buf.Bytes(), 0o600)
}
