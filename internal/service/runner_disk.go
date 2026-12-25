package service

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/emresimseeek/kura/internal/buildproto"
	"github.com/emresimseeek/kura/internal/store"
)

const (
	defaultDiskLimitGB      int64 = 20
	maxDiskLimitGB          int64 = 1000
	defaultWorktreeDays     int64 = 3
	maxWorktreeDays         int64 = 365
	defaultBuildDiskLimitGB int64 = buildproto.DefaultBuildDiskLimitGB
	maxBuildDiskLimitGB     int64 = buildproto.MaxBuildDiskLimitGB
	defaultBuildCopyHours   int64 = buildproto.DefaultBuildCopyHours
	maxBuildCopyHours       int64 = buildproto.MaxBuildCopyHours
	defaultMinFreeGB        int64 = buildproto.DefaultMinFreeGB
	maxMinFreeGB            int64 = buildproto.MaxMinFreeGB

	cleanRequestCooldown = time.Minute
	cleanRequestLifetime = 10 * time.Minute
)

// OptInt distinguishes an omitted JSON field (Set: false), an explicit null
// (Set: true, Value: nil), and a concrete integer (Set: true, Value: &v).
type OptInt struct {
	Set   bool
	Value *int64
}

// SetOptInt returns an OptInt that sets the value v.
func SetOptInt(v int64) OptInt { return OptInt{Set: true, Value: &v} }

// ClearOptInt returns an OptInt that explicitly clears the field back to null.
func ClearOptInt() OptInt { return OptInt{Set: true} }

// RunnerDiskInput patches optional disk settings on a runner.
type RunnerDiskInput struct {
	DiskLimitGB      OptInt
	WorktreeDays     OptInt
	BuildDiskLimitGB OptInt
	BuildCopyHours   OptInt
	MinFreeGB        OptInt
}

func (in *RunnerDiskInput) hasAny() bool {
	return in != nil && (in.DiskLimitGB.Set || in.WorktreeDays.Set || in.BuildDiskLimitGB.Set || in.BuildCopyHours.Set || in.MinFreeGB.Set)
}

// RunnerDiskDefaults reports the built-in defaults applied when a setting is null.
type RunnerDiskDefaults struct {
	DiskLimitGB      int64 `json:"disk_limit_gb"`
	WorktreeDays     int64 `json:"worktree_days"`
	BuildDiskLimitGB int64 `json:"build_disk_limit_gb"`
	BuildCopyHours   int64 `json:"build_copy_hours"`
	MinFreeGB        int64 `json:"min_free_gb"`
}

// RunnerDisk holds the configured overrides, built-in defaults, and last cleanup request.
type RunnerDisk struct {
	DiskLimitGB      *int64             `json:"disk_limit_gb"`
	WorktreeDays     *int64             `json:"worktree_days"`
	BuildDiskLimitGB *int64             `json:"build_disk_limit_gb"`
	BuildCopyHours   *int64             `json:"build_copy_hours"`
	MinFreeGB        *int64             `json:"min_free_gb"`
	Defaults         RunnerDiskDefaults `json:"defaults"`
	CleanRequestID   string             `json:"clean_request_id,omitempty"`
	CleanRequestedAt *int64             `json:"clean_requested_at,omitempty"`
}

// RunnerDiskSettings is always delivered in POST /runner/poll responses.
type RunnerDiskSettings struct {
	DiskLimitGB      *int64 `json:"disk_limit_gb,omitempty"`
	WorktreeDays     *int64 `json:"worktree_days,omitempty"`
	BuildDiskLimitGB *int64 `json:"build_disk_limit_gb,omitempty"`
	BuildCopyHours   *int64 `json:"build_copy_hours,omitempty"`
	MinFreeGB        *int64 `json:"min_free_gb,omitempty"`
	CleanNow         bool   `json:"clean_now,omitempty"`
	CleanRequestID   string `json:"clean_request_id,omitempty"`
}

func defaultRunnerDiskDefaults() RunnerDiskDefaults {
	return RunnerDiskDefaults{
		DiskLimitGB:      defaultDiskLimitGB,
		WorktreeDays:     defaultWorktreeDays,
		BuildDiskLimitGB: defaultBuildDiskLimitGB,
		BuildCopyHours:   defaultBuildCopyHours,
		MinFreeGB:        defaultMinFreeGB,
	}
}

func (r *Runner) fillDisk() {
	r.Disk = RunnerDisk{
		DiskLimitGB:      copyInt64Ptr(r.DiskLimitGB),
		WorktreeDays:     copyInt64Ptr(r.WorktreeDays),
		BuildDiskLimitGB: copyInt64Ptr(r.BuildDiskLimitGB),
		BuildCopyHours:   copyInt64Ptr(r.BuildCopyHours),
		MinFreeGB:        copyInt64Ptr(r.MinFreeGB),
		Defaults:         defaultRunnerDiskDefaults(),
		CleanRequestID:   r.CleanRequestID,
		CleanRequestedAt: copyInt64Ptr(r.CleanRequestedAt),
	}
}

func (r *Runner) pollDiskSettings(cleanID string) *RunnerDiskSettings {
	ds := &RunnerDiskSettings{
		DiskLimitGB:      copyInt64Ptr(r.DiskLimitGB),
		WorktreeDays:     copyInt64Ptr(r.WorktreeDays),
		BuildDiskLimitGB: copyInt64Ptr(r.BuildDiskLimitGB),
		BuildCopyHours:   copyInt64Ptr(r.BuildCopyHours),
		MinFreeGB:        copyInt64Ptr(r.MinFreeGB),
	}
	if cleanID != "" {
		ds.CleanNow = true
		ds.CleanRequestID = cleanID
	}
	return ds
}

func copyInt64Ptr(p *int64) *int64 {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func sameOptInt64(a, b *int64) bool {
	return (a == nil) == (b == nil) && (a == nil || *a == *b)
}

func runnerDiskLimitsEqual(a, b *RunnerDiskSettings) bool {
	if a == nil || b == nil {
		return a == b
	}
	return sameOptInt64(a.DiskLimitGB, b.DiskLimitGB) &&
		sameOptInt64(a.WorktreeDays, b.WorktreeDays) &&
		sameOptInt64(a.BuildDiskLimitGB, b.BuildDiskLimitGB) &&
		sameOptInt64(a.BuildCopyHours, b.BuildCopyHours) &&
		sameOptInt64(a.MinFreeGB, b.MinFreeGB)
}

func applyDiskField(label string, in OptInt, maxV int64, dst **int64) error {
	if !in.Set {
		return nil
	}
	if in.Value == nil {
		*dst = nil
		return nil
	}
	if *in.Value < 1 || *in.Value > maxV {
		return invalid(fmt.Sprintf("%s must be between 1 and %d", label, maxV))
	}
	v := *in.Value
	*dst = &v
	return nil
}

func applyRunnerDiskInput(r *Runner, in *RunnerDiskInput) error {
	if in == nil {
		return nil
	}
	for _, f := range []struct {
		label string
		in    OptInt
		max   int64
		dst   **int64
	}{
		{"Agent disk limit (GB)", in.DiskLimitGB, maxDiskLimitGB, &r.DiskLimitGB},
		{"Keep finished work (days)", in.WorktreeDays, maxWorktreeDays, &r.WorktreeDays},
		{"Build disk limit (GB)", in.BuildDiskLimitGB, maxBuildDiskLimitGB, &r.BuildDiskLimitGB},
		{"Keep build copies (hours)", in.BuildCopyHours, maxBuildCopyHours, &r.BuildCopyHours},
		{"Minimum free space (GB)", in.MinFreeGB, maxMinFreeGB, &r.MinFreeGB},
	} {
		if err := applyDiskField(f.label, f.in, f.max, f.dst); err != nil {
			return err
		}
	}
	return nil
}

// CleanRunner records a one-shot disk cleanup request for an online runner owned by a.
func (s *Service) CleanRunner(ctx context.Context, a Actor, id string) (Runner, error) {
	var out Runner
	if err := a.Person(); err != nil {
		return out, err
	}
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		if err := q.Lock(ctx, "runners", id); err != nil {
			return err
		}
		r, err := s.loadRunner(ctx, q, id)
		if err != nil {
			return err
		}
		if r.UserID != a.UserID {
			return errNotFound
		}
		if !r.Online {
			return fail(http.StatusConflict, "wrong_state", "This runner is offline; start it before cleaning its disk")
		}
		now := s.clock().UnixMilli()
		if r.CleanRequestedAt != nil && now-*r.CleanRequestedAt < cleanRequestCooldown.Milliseconds() {
			return fail(http.StatusTooManyRequests, "rate_limited", "Disk cleanup was requested less than a minute ago. Wait a minute and try again.")
		}
		reqID := store.NewID()
		if err := q.Exec(ctx, `UPDATE runners SET clean_request_id = ?, clean_requested_at = ?, clean_sent_seq = 0 WHERE id = ?`, reqID, now, id); err != nil {
			return err
		}
		r.CleanRequestID = reqID
		r.CleanRequestedAt = &now
		r.CleanSentSeq = 0
		r.fill(now)
		out = r
		s.wakeRunners(q, id)
		return s.audit(ctx, q, a, "runner.clean_requested", "runner", id, map[string]any{"clean_request_id": reqID})
	})
	return out, err
}

// preparePollClean decides whether this poll should deliver a pending clean request,
// clearing requests that have expired (10 min) or were already delivered on an earlier poll.
func preparePollClean(ctx context.Context, q *store.Q, runner Runner, seq, now int64) (string, error) {
	if runner.CleanRequestID == "" {
		return "", nil
	}
	expired := runner.CleanRequestedAt == nil || now-*runner.CleanRequestedAt >= cleanRequestLifetime.Milliseconds()
	alreadyDelivered := runner.CleanSentSeq > 0 && runner.CleanSentSeq < seq
	if expired || alreadyDelivered {
		if err := q.Exec(ctx, `UPDATE runners SET clean_request_id = '', clean_sent_seq = 0 WHERE id = ?`, runner.ID); err != nil {
			return "", err
		}
		return "", nil
	}
	return runner.CleanRequestID, nil
}

// markPollCleanSent records which poll sequence received cleanID so the next poll clears it.
// If a newer poll superseded seq while pollStep ran, stale is returned true and nothing changes.
func (s *Service) markPollCleanSent(ctx context.Context, runnerID, cleanID string, seq int64) (bool, error) {
	stale := false
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		if err := q.Lock(ctx, "runners", runnerID); err != nil {
			return err
		}
		var cur struct {
			PollSeq        int64  `db:"poll_seq"`
			CleanRequestID string `db:"clean_request_id"`
		}
		if err := q.Get(ctx, &cur, `SELECT poll_seq, clean_request_id FROM runners WHERE id = ?`, runnerID); store.NotFound(err) {
			stale = true
			return nil
		} else if err != nil {
			return err
		}
		if cur.PollSeq != seq {
			stale = true
			return nil
		}
		if cur.CleanRequestID == cleanID {
			return q.Exec(ctx, `UPDATE runners SET clean_sent_seq = ? WHERE id = ?`, seq, runnerID)
		}
		return nil
	})
	return stale, err
}
