package service

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"

	"github.com/emresimseeek/kura/internal/browser"
	"github.com/emresimseeek/kura/internal/store"
)

const (
	maxScreenshotCommentLen = 1000
)

// RunnerScreenshotOutput is returned by POST /api/v1/runner/jobs/{id}/screenshot.
type RunnerScreenshotOutput struct {
	CommentID string `json:"comment_id"`
	FileID    string `json:"file_id"`
	FileURL   string `json:"file_url"`
	Markdown  string `json:"markdown"`
}

func runnerBrowserReady(ctx context.Context, q *store.Q, runnerID *string) (bool, error) {
	if runnerID == nil || *runnerID == "" {
		return false, nil
	}
	var ready bool
	if err := q.Get(ctx, &ready, `SELECT browser_ready FROM runners WHERE id = ?`, *runnerID); store.NotFound(err) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	return ready, nil
}

// RunnerScreenshot validates an uploaded PNG/JPEG screenshot by content and attaches it
// with the agent's comment text strictly to the issue owned by jobID using the job's own key rights.
func (s *Service) RunnerScreenshot(ctx context.Context, ra RunnerActor, jobID string, attempt int64, name, commentText, ip string, r io.Reader) (RunnerScreenshotOutput, error) {
	limit := min(s.Cfg.MaxUploadBytes, int64(browser.MaxUploadImageBytes))
	if limit <= 0 {
		limit = browser.MaxUploadImageBytes
	}
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return RunnerScreenshotOutput{}, invalid("Could not read screenshot bytes")
	}
	if int64(len(data)) > limit {
		return RunnerScreenshotOutput{}, fail(http.StatusRequestEntityTooLarge, "too_large", "The screenshot exceeds the upload size limit")
	}
	mimeType, _, _, err := browser.CheckImage(data, int(limit), browser.MaxUploadImageDim)
	if err != nil {
		return RunnerScreenshotOutput{}, invalid("Screenshot must be a valid PNG or JPEG image within size limits")
	}
	cleanName := strings.TrimSpace(name)
	if cleanName == "" {
		if mimeType == "image/png" {
			cleanName = "screenshot.png"
		} else {
			cleanName = "screenshot.jpg"
		}
	}
	if _, err := fileName(cleanName); err != nil {
		return RunnerScreenshotOutput{}, err
	}
	note := strings.TrimSpace(strings.ReplaceAll(commentText, "\r\n", "\n"))
	if len(note) > maxScreenshotCommentLen {
		return RunnerScreenshotOutput{}, invalid("Screenshot comment text is too long")
	}
	if note == "" {
		note = "Screenshot"
	}

	var (
		issueID  string
		keyID    string
		stopped  bool
		savedOut RunnerScreenshotOutput
	)
	err = s.DB.Tx(ctx, func(q *store.Q) error {
		j, err := s.lockRunnerJob(ctx, q, ra, jobID, &attempt, false)
		if err != nil {
			return err
		}
		if j.State != jobRunning {
			return errRunnerStopped
		}
		allowed, _, _, p, _, err := s.jobAccessOK(ctx, q, ra.RunnerID, ra.UserID, j)
		if err != nil {
			return err
		}
		if !allowed {
			if err := s.endJobRow(ctx, q, systemActor, j, jobCanceled, "Access or setup changed", true); err != nil {
				return err
			}
			stopped = true
			return nil
		}
		if j.TalkID != nil || j.IssueID == nil {
			return fail(http.StatusForbidden, "forbidden", "Screenshots are only allowed for issue jobs")
		}
		if readOnly, err := jobIsReadOnly(ctx, q, j); err != nil {
			return err
		} else if readOnly {
			return fail(http.StatusForbidden, "forbidden", "Screenshots are only allowed for jobs that write code")
		}
		if !p.AgentsBuild || !p.AgentsBrowser {
			return fail(http.StatusForbidden, "forbidden", "Browser tools are disabled for this project")
		}
		keyID = deref(j.KeyID)
		if keyID == "" {
			return fail(http.StatusForbidden, "forbidden", "Job has no active API key")
		}
		issueID = *j.IssueID
		return nil
	})
	if err != nil {
		return RunnerScreenshotOutput{}, err
	}
	if stopped {
		return RunnerScreenshotOutput{}, errRunnerStopped
	}

	// Resolve and enforce the exact rights of the job's own API key.
	agentActor, err := s.KeyActorByID(ctx, keyID, "api", ip)
	if err != nil {
		return RunnerScreenshotOutput{}, err
	}
	if !agentActor.allows(ScopeWrite) {
		return RunnerScreenshotOutput{}, errForbidden
	}
	check, err := s.checkDiskSpace()
	if err != nil {
		return RunnerScreenshotOutput{}, err
	}
	f, err := s.saveFileChecked(ctx, cleanName, bytes.NewReader(data), check)
	if err != nil {
		return RunnerScreenshotOutput{}, err
	}

	err = s.DB.Tx(ctx, func(q *store.Q) error {
		// Re-verify the job is still running and owns the exact same issue before attaching.
		j, err := s.lockRunnerJob(ctx, q, ra, jobID, &attempt, false)
		if err != nil {
			return err
		}
		if j.State != jobRunning || deref(j.IssueID) != issueID || deref(j.KeyID) != keyID {
			return errRunnerStopped
		}
		c, err := s.target(ctx, q, agentActor, issueID, "", canWrite)
		if err != nil {
			return err
		}
		f.WorkspaceID, f.IssueID, f.PageID, f.UploadedBy = &c.WorkspaceID, c.IssueID, c.PageID, &agentActor.UserID
		if err := insertFile(ctx, q, f); err != nil {
			return err
		}
		if err := s.record(ctx, q, agentActor, c.updated().changed("files", nil, &f.Name)); err != nil {
			return err
		}
		note = cleanAgentText(agentActor, note)
		md := f.Markdown()
		fullBody, err := commentBody(note + "\n\n" + md)
		if err != nil {
			return err
		}
		cm := Comment{
			ID:        store.NewID(),
			IssueID:   c.IssueID,
			PageID:    c.PageID,
			AuthorID:  &agentActor.UserID,
			Body:      fullBody,
			CreatedAt: store.Now(),
		}
		if err := s.insertComment(ctx, q, agentActor, c, cm, note); err != nil {
			return err
		}
		savedOut = RunnerScreenshotOutput{
			CommentID: cm.ID,
			FileID:    f.ID,
			FileURL:   f.URL,
			Markdown:  md,
		}
		return s.touched(ctx, q, agentActor, c)
	})
	if err != nil {
		return RunnerScreenshotOutput{}, err
	}
	return savedOut, nil
}
