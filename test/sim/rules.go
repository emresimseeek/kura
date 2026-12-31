package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/emresimseeek/kura/internal/github"
	"github.com/emresimseeek/kura/internal/store"
)

// Violation describes a broken simulation invariant caught right after a step.
type Violation struct {
	Rule     string `json:"rule"`
	Step     int    `json:"step"`
	PRNumber int64  `json:"pr_number,omitempty"`
	IssueKey string `json:"issue_key,omitempty"`
	HeadSHA  string `json:"head_sha,omitempty"`
	Reason   string `json:"reason"`
}

func (v *Violation) Error() string {
	return fmt.Sprintf("step %d violated %s (PR #%d %s head %s): %s", v.Step, v.Rule, v.PRNumber, v.IssueKey, v.HeadSHA, v.Reason)
}

const ruleMergeNeedsReviewAndGreenCI = "merge_requires_review_and_green_checks"

// checkMergeRule verifies that every pull request merged on GitHub had green
// checks on its merged head commit and, when the project sets a reviewer, an
// approved latest review covering that head (directly or through clean merges
// of the default branch).
func (w *world) checkMergeRule(ctx context.Context, step int) (*Violation, error) {
	var reviewerID *string
	if err := w.db.Q().Get(ctx, &reviewerID, `SELECT agents_reviewer_id FROM projects WHERE id = ?`, w.projectID); err != nil {
		return nil, err
	}
	needsReview := reviewerID != nil && *reviewerID != ""

	for _, pr := range w.prs {
		if pr.checkedMerged {
			continue
		}
		if w.repo.MergedMethod(pr.number) == "" {
			pull, err := w.ghClient.Pull(ctx, w.repo.Name(), pr.number)
			if err != nil {
				return nil, fmt.Errorf("read PR #%d: %w", pr.number, err)
			}
			if pull.State != github.Merged {
				continue
			}
		}
		pr.checkedMerged = true
		w.merges++

		headSHA := w.repo.PullHead(pr.number)
		if errMsg, err := w.checkGreenChecks(ctx, headSHA); err != nil {
			return nil, err
		} else if errMsg != "" {
			return &Violation{
				Rule:     ruleMergeNeedsReviewAndGreenCI,
				Step:     step,
				PRNumber: pr.number,
				IssueKey: pr.issueKey,
				HeadSHA:  headSHA,
				Reason:   errMsg,
			}, nil
		}
		if needsReview {
			if errMsg, err := w.checkApprovedReview(ctx, pr, headSHA); err != nil {
				return nil, err
			} else if errMsg != "" {
				return &Violation{
					Rule:     ruleMergeNeedsReviewAndGreenCI,
					Step:     step,
					PRNumber: pr.number,
					IssueKey: pr.issueKey,
					HeadSHA:  headSHA,
					Reason:   errMsg,
				}, nil
			}
		}
	}
	return nil, nil
}

func (w *world) checkGreenChecks(ctx context.Context, headSHA string) (string, error) {
	suites, err := w.ghClient.CheckSuites(ctx, w.repo.Name(), headSHA)
	if err != nil {
		return "", fmt.Errorf("read check suites for %s: %w", headSHA, err)
	}
	status, err := w.ghClient.CommitStatus(ctx, w.repo.Name(), headSHA)
	if err != nil {
		return "", fmt.Errorf("read commit status for %s: %w", headSHA, err)
	}
	hasAny := len(suites) > 0 || status.TotalCount > 0
	if !hasAny {
		return "no CI checks ran on merged head commit", nil
	}
	for _, s := range suites {
		if !strings.EqualFold(s.Status, "completed") {
			return fmt.Sprintf("check suite %d is still %s", s.ID, s.Status), nil
		}
		if !strings.EqualFold(s.Conclusion, "success") {
			return fmt.Sprintf("check suite %d concluded %q", s.ID, s.Conclusion), nil
		}
		runs, err := w.ghClient.CheckRuns(ctx, w.repo.Name(), s.ID)
		if err != nil {
			return "", fmt.Errorf("read check runs for suite %d: %w", s.ID, err)
		}
		for _, r := range runs {
			if !strings.EqualFold(r.Status, "completed") {
				return fmt.Sprintf("check run %q is still %s", r.Name, r.Status), nil
			}
			if !strings.EqualFold(r.Conclusion, "success") {
				return fmt.Sprintf("check run %q concluded %q", r.Name, r.Conclusion), nil
			}
		}
	}
	if status.TotalCount > 0 && !strings.EqualFold(status.State, "success") {
		return fmt.Sprintf("commit status is %q", status.State), nil
	}
	return "", nil
}

func (w *world) checkApprovedReview(ctx context.Context, pr *simPR, headSHA string) (string, error) {
	var rev struct {
		Verdict string `db:"verdict"`
		HeadSHA string `db:"head_sha"`
	}
	err := w.db.Q().Get(ctx, &rev, `SELECT verdict, head_sha FROM issue_reviews WHERE issue_id = ? ORDER BY id DESC LIMIT 1`, pr.issueID)
	if store.NotFound(err) {
		return "no review recorded for merged issue", nil
	}
	if err != nil {
		return "", err
	}
	if rev.Verdict != "ok" {
		return fmt.Sprintf("latest review verdict is %q, not ok", rev.Verdict), nil
	}
	if rev.HeadSHA == "" {
		return "approved review has no head SHA", nil
	}
	cur := headSHA
	for range len(pr.cleanMergeOf) + 1 {
		if cur == rev.HeadSHA {
			return "", nil
		}
		prev, ok := pr.cleanMergeOf[cur]
		if !ok {
			break
		}
		cur = prev
	}
	return fmt.Sprintf("latest ok review covers %s, not merged head %s", rev.HeadSHA, headSHA), nil
}
