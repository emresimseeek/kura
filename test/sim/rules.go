package main

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/emresimseeek/kura/internal/github"
	"github.com/emresimseeek/kura/internal/service"
	"github.com/emresimseeek/kura/internal/store"
)

// Violation describes a broken simulation invariant caught right after a step.
type Violation struct {
	Rule      string `json:"rule"`
	Step      int    `json:"step"`
	PRNumber  int64  `json:"pr_number,omitempty"`
	IssueKey  string `json:"issue_key,omitempty"`
	HeadSHA   string `json:"head_sha,omitempty"`
	JobID     string `json:"job_id,omitempty"`
	MessageID string `json:"message_id,omitempty"`
	Reason    string `json:"reason"`
}

func (v *Violation) Error() string {
	var where []string
	if v.PRNumber > 0 {
		where = append(where, fmt.Sprintf("PR #%d", v.PRNumber))
	}
	if v.IssueKey != "" {
		where = append(where, v.IssueKey)
	}
	if v.HeadSHA != "" {
		where = append(where, "head "+v.HeadSHA)
	}
	if v.JobID != "" {
		where = append(where, "job "+v.JobID)
	}
	if v.MessageID != "" {
		where = append(where, "msg "+v.MessageID)
	}
	if len(where) > 0 {
		return fmt.Sprintf("step %d violated %s (%s): %s", v.Step, v.Rule, strings.Join(where, " "), v.Reason)
	}
	return fmt.Sprintf("step %d violated %s: %s", v.Step, v.Rule, v.Reason)
}

const (
	ruleNoNextEvent                = "no_next_event"
	ruleNoDuplicateRun             = "no_duplicate_run"
	ruleMergeNeedsReviewAndGreenCI = "merge_requires_review_and_green_checks"
	ruleMessageLost                = "message_lost"
)

// checkAllRules verifies the three simulator rules after each step:
// 1. nothing runs twice and nothing merges without its review and green checks;
// 2. every message arrives, or its sender hears why;
// 3. every open piece of work has a next event (by service.FindNoNextEvents).
func (w *world) checkAllRules(ctx context.Context, step int) (*Violation, error) {
	if w.pendingViolation != nil {
		v := w.pendingViolation
		v.Step = step
		w.pendingViolation = nil
		return v, nil
	}
	if v, err := w.checkNoDuplicateRun(ctx, step); err != nil || v != nil {
		return v, err
	}
	if v, err := w.checkMergeRule(ctx, step); err != nil || v != nil {
		return v, err
	}
	if v, err := w.checkMessages(ctx, step); err != nil || v != nil {
		return v, err
	}
	return w.checkNoNextEvent(ctx, step)
}

// checkNoNextEvent calls the real lead-watch check from KUR-473 directly.
func (w *world) checkNoNextEvent(ctx context.Context, step int) (*Violation, error) {
	finds, err := service.FindNoNextEvents(ctx, w.db, w.fake.Now())
	if err != nil {
		return nil, err
	}
	if len(finds) == 0 {
		return nil, nil
	}
	slices.SortFunc(finds, func(a, b service.NoNextEventFind) int {
		if c := cmp.Compare(a.SinceAt, b.SinceAt); c != 0 {
			return c
		}
		if c := strings.Compare(a.IssueKey, b.IssueKey); c != 0 {
			return c
		}
		return strings.Compare(a.IssueID, b.IssueID)
	})
	f := finds[0]
	return &Violation{
		Rule:     ruleNoNextEvent,
		Step:     step,
		PRNumber: f.PRNumber,
		IssueKey: f.IssueKey,
		HeadSHA:  f.PRHeadSHA,
		Reason:   fmt.Sprintf("since %d: %s", f.SinceAt, f.Missing),
	}, nil
}

// checkNoDuplicateRun verifies that no issue, talk, agent job key, or git
// action is executed twice at the same time.
func (w *world) checkNoDuplicateRun(ctx context.Context, step int) (*Violation, error) {
	seenJob := map[string]bool{}
	seenIssue := map[string]string{}
	for _, j := range w.running {
		if seenJob[j.ID] {
			return &Violation{
				Rule:     ruleNoDuplicateRun,
				Step:     step,
				IssueKey: j.Issue.Key,
				JobID:    j.ID,
				Reason:   "runner holds the same job twice",
			}, nil
		}
		seenJob[j.ID] = true
		if j.Issue.ID != "" {
			if prev, dup := seenIssue[j.Issue.ID]; dup {
				return &Violation{
					Rule:     ruleNoDuplicateRun,
					Step:     step,
					IssueKey: j.Issue.Key,
					JobID:    j.ID,
					Reason:   fmt.Sprintf("runner holds two active jobs on the same issue (%s and %s)", prev, j.ID),
				}, nil
			}
			seenIssue[j.Issue.ID] = j.ID
		}
	}

	var dupIssue struct {
		IssueID string `db:"issue_id"`
		Cnt     int64  `db:"cnt"`
	}
	err := w.db.Q().Get(ctx, &dupIssue, `SELECT issue_id, COUNT(*) AS cnt FROM agent_jobs
		WHERE issue_id IS NOT NULL AND talk_id IS NULL
			AND (state = 'running' OR (state = 'queued' AND handed_at IS NOT NULL))
		GROUP BY issue_id HAVING COUNT(*) > 1 ORDER BY issue_id LIMIT 1`)
	if err == nil {
		return &Violation{
			Rule:     ruleNoDuplicateRun,
			Step:     step,
			IssueKey: w.issueKey(dupIssue.IssueID),
			Reason:   fmt.Sprintf("%d active non-talk jobs on the same issue", dupIssue.Cnt),
		}, nil
	} else if !store.NotFound(err) {
		return nil, err
	}

	var dupAgentIssue struct {
		AgentID string `db:"agent_id"`
		IssueID string `db:"issue_id"`
		Cnt     int64  `db:"cnt"`
	}
	err = w.db.Q().Get(ctx, &dupAgentIssue, `SELECT agent_id, issue_id, COUNT(*) AS cnt FROM agent_jobs
		WHERE agent_id IS NOT NULL AND issue_id IS NOT NULL AND talk_id IS NULL
			AND state IN ('queued', 'running', 'waiting')
		GROUP BY agent_id, issue_id HAVING COUNT(*) > 1 ORDER BY issue_id, agent_id LIMIT 1`)
	if err == nil {
		return &Violation{
			Rule:     ruleNoDuplicateRun,
			Step:     step,
			IssueKey: w.issueKey(dupAgentIssue.IssueID),
			Reason:   fmt.Sprintf("%d open jobs for the same agent on the same issue", dupAgentIssue.Cnt),
		}, nil
	} else if !store.NotFound(err) {
		return nil, err
	}

	var dupTalk struct {
		TalkID string `db:"talk_id"`
		Cnt    int64  `db:"cnt"`
	}
	err = w.db.Q().Get(ctx, &dupTalk, `SELECT talk_id, COUNT(*) AS cnt FROM agent_jobs
		WHERE talk_id IS NOT NULL
			AND (state = 'running' OR (state = 'queued' AND handed_at IS NOT NULL))
		GROUP BY talk_id HAVING COUNT(*) > 1 ORDER BY talk_id LIMIT 1`)
	if err == nil {
		return &Violation{
			Rule:   ruleNoDuplicateRun,
			Step:   step,
			Reason: fmt.Sprintf("%d active jobs on talk %s", dupTalk.Cnt, dupTalk.TalkID),
		}, nil
	} else if !store.NotFound(err) {
		return nil, err
	}

	var dupAgentTalk struct {
		AgentID string `db:"agent_id"`
		TalkID  string `db:"talk_id"`
		Cnt     int64  `db:"cnt"`
	}
	err = w.db.Q().Get(ctx, &dupAgentTalk, `SELECT agent_id, talk_id, COUNT(*) AS cnt FROM agent_jobs
		WHERE agent_id IS NOT NULL AND talk_id IS NOT NULL
			AND state IN ('queued', 'running', 'waiting')
		GROUP BY agent_id, talk_id HAVING COUNT(*) > 1 ORDER BY talk_id, agent_id LIMIT 1`)
	if err == nil {
		return &Violation{
			Rule:   ruleNoDuplicateRun,
			Step:   step,
			Reason: fmt.Sprintf("%d open jobs for the same agent on talk %s", dupAgentTalk.Cnt, dupAgentTalk.TalkID),
		}, nil
	} else if !store.NotFound(err) {
		return nil, err
	}

	var dupKey struct {
		KeyID string `db:"key_id"`
		Cnt   int64  `db:"cnt"`
	}
	err = w.db.Q().Get(ctx, &dupKey, `SELECT key_id, COUNT(*) AS cnt FROM agent_jobs
		WHERE key_id IS NOT NULL AND (state = 'running' OR (state = 'queued' AND handed_at IS NOT NULL))
		GROUP BY key_id HAVING COUNT(*) > 1 ORDER BY key_id LIMIT 1`)
	if err == nil {
		return &Violation{
			Rule:   ruleNoDuplicateRun,
			Step:   step,
			Reason: fmt.Sprintf("key %s is shared by %d active jobs", dupKey.KeyID, dupKey.Cnt),
		}, nil
	} else if !store.NotFound(err) {
		return nil, err
	}

	var dupAction struct {
		RepoID   string `db:"repo_id"`
		PRNumber int64  `db:"pr_number"`
		Kind     string `db:"kind"`
		Cnt      int64  `db:"cnt"`
	}
	err = w.db.Q().Get(ctx, &dupAction, `SELECT repo_id, pr_number, kind, COUNT(*) AS cnt FROM runner_git_actions
		WHERE state = 'sent'
		GROUP BY repo_id, pr_number, kind HAVING COUNT(*) > 1 ORDER BY repo_id, pr_number, kind LIMIT 1`)
	if err == nil {
		return &Violation{
			Rule:     ruleNoDuplicateRun,
			Step:     step,
			PRNumber: dupAction.PRNumber,
			Reason:   fmt.Sprintf("%d sent %s git actions running simultaneously for PR #%d", dupAction.Cnt, dupAction.Kind, dupAction.PRNumber),
		}, nil
	} else if !store.NotFound(err) {
		return nil, err
	}
	return nil, nil
}

// syncPRsFromDB discovers pull requests opened by Kura even when a server crash
// dropped the response to RunnerPullRequest before w.prs was updated.
func (w *world) syncPRsFromDB(ctx context.Context) error {
	var rows []struct {
		PRNumber int64  `db:"pr_number"`
		IssueID  string `db:"issue_id"`
		AuthorID string `db:"author_id"`
	}
	if err := w.db.Q().Select(ctx, &rows, `SELECT p.pr_number, p.issue_id, COALESCE(j.agent_id, '') AS author_id
		FROM agent_pulls p LEFT JOIN agent_jobs j ON j.id = p.job_id
		WHERE p.repo_id = ? AND p.opened_by_kura = TRUE ORDER BY p.pr_number`, w.repoID); err != nil {
		return err
	}
	changed := false
	for _, r := range rows {
		if _, ok := w.prByIssue[r.IssueID]; ok {
			continue
		}
		var pull github.PullDetail
		var err error
		w.fake.WithoutFaults(func() {
			pull, err = w.ghClient.Pull(ctx, w.repo.Name(), r.PRNumber)
		})
		if err != nil {
			continue
		}
		pr := &simPR{
			number:       r.PRNumber,
			issueID:      r.IssueID,
			issueKey:     w.issueKey(r.IssueID),
			branch:       pull.Branch,
			headSHA:      pull.Head,
			authorID:     r.AuthorID,
			cleanMergeOf: map[string]string{},
			ciSuites:     map[string]int64{},
			ciRuns:       map[string]int64{},
		}
		// Restore clean follow-merge edges recorded in events so a server crash
		// right after a follow merge never causes a false stale-review alarm.
		var follows []struct {
			OldHead string `db:"old_head"`
			NewHead string `db:"new_head"`
		}
		if err := w.db.Q().Select(ctx, &follows, `SELECT e.old_value AS old_head, e.new_value AS new_head
			FROM events e
			JOIN agent_job_pushes ajp ON ajp.issue_id = e.issue_id AND ajp.head_sha = e.new_value
			WHERE e.issue_id = ? AND e.kind = 'issue.pull_followed' AND e.field = 'head'
				AND e.old_value IS NOT NULL AND e.new_value IS NOT NULL AND ajp.job_id IS NULL
				AND ajp.repo_id = ? AND ajp.pr_number = ?`, r.IssueID, w.repoID, r.PRNumber); err != nil {
			return err
		}
		for _, f := range follows {
			if f.OldHead != "" && f.NewHead != "" && f.OldHead != f.NewHead {
				pr.cleanMergeOf[f.NewHead] = f.OldHead
			}
		}
		w.prs = append(w.prs, pr)
		w.prByIssue[r.IssueID] = pr
		changed = true
	}
	if changed {
		slices.SortFunc(w.prs, func(a, b *simPR) int {
			return cmp.Compare(a.number, b.number)
		})
	}
	return nil
}

// checkMergeRule verifies that every pull request merged on GitHub had green
// checks on its merged head commit and, when the project sets a reviewer, an
// approved latest review covering that head (directly or through clean merges
// of the default branch).
func (w *world) checkMergeRule(ctx context.Context, step int) (*Violation, error) {
	if err := w.syncPRsFromDB(ctx); err != nil {
		return nil, err
	}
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
			var pull github.PullDetail
			var err error
			w.fake.WithoutFaults(func() {
				pull, err = w.ghClient.Pull(ctx, w.repo.Name(), pr.number)
			})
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
	var (
		errMsg string
		err    error
	)
	w.fake.WithoutFaults(func() {
		errMsg, err = w.checkGreenChecksDirect(ctx, headSHA)
	})
	return errMsg, err
}

func (w *world) checkGreenChecksDirect(ctx context.Context, headSHA string) (string, error) {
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
	err := w.db.Q().Get(ctx, &rev, `SELECT verdict, head_sha FROM issue_reviews WHERE issue_id = ? ORDER BY created_at DESC, id DESC LIMIT 1`, pr.issueID)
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

// lateReport is the longest Kura waits for a runner's report before it says itself
// that a message the runner was sent was not read.
const lateReport = 15 * time.Minute

// undeliveredNotice says where the notice stands that Kura owes the sender of a message
// it gave up on: pending until a sweep has sent it, silent when it counts as sent but
// left no event. Both are false when Kura owes none.
func (w *world) undeliveredNotice(ctx context.Context, m sentMessage) (pending, silent bool, err error) {
	var sent, told bool
	err = w.db.Q().Get(ctx, &sent, `SELECT delivered_at IS NOT NULL FROM undelivered_agent_message_notices WHERE input_id = ?`, m.inputID)
	if store.NotFound(err) {
		return false, false, nil
	}
	if err != nil || !sent {
		return err == nil, false, err
	}
	err = w.db.Q().Get(ctx, &told, `SELECT EXISTS (SELECT 1 FROM events
		WHERE issue_id = ? AND kind = 'agent.message_undelivered' AND new_value = ? AND created_at >= ?)`,
		m.issueID, m.fromAgentID, m.sentAtMS)
	return false, err == nil && !told, err
}

// commentWaits reports whether the job of an unread comment says that it waits, where
// a retry or the next session reads it: a paused, failed or timed out job.
func commentWaits(kind, state, detail string) bool {
	if kind != "comment" && kind != "mentioned" {
		return false
	}
	if !strings.Contains(detail, "message waiting") && !strings.Contains(detail, "messages waiting") {
		return false
	}
	return state == "failed" || state == "stopped" && strings.HasPrefix(detail, "The agent was paused")
}

// checkMessages verifies that every accepted inter-agent message is delivered,
// still waiting on an active/queued job, or else its sender heard why it failed.
func (w *world) checkMessages(ctx context.Context, step int) (*Violation, error) {
	for i := range w.sentMessages {
		m := &w.sentMessages[i]
		if m.resolved {
			continue
		}
		var row struct {
			JobID       string `db:"job_id"`
			DeliveredAt *int64 `db:"delivered_at"`
			SentAt      *int64 `db:"sent_at"`
			JobState    string `db:"job_state"`
			JobDetail   string `db:"job_detail"`
			EndedAt     *int64 `db:"ended_at"`
		}
		read := func() error {
			return w.db.Q().Get(ctx, &row, `SELECT inp.job_id, inp.delivered_at, inp.sent_at, j.state AS job_state, j.detail AS job_detail, j.ended_at
				FROM agent_job_inputs inp
				JOIN agent_jobs j ON j.id = inp.job_id
				WHERE inp.id = ?`, m.inputID)
		}
		err := read()
		if store.NotFound(err) {
			heard, hErr := w.senderHeardWhy(ctx, *m)
			if hErr != nil {
				return nil, hErr
			}
			if heard {
				m.resolved = true
				continue
			}
			return &Violation{
				Rule:      ruleMessageLost,
				Step:      step,
				IssueKey:  m.issueKey,
				JobID:     m.jobID,
				MessageID: m.commentID,
				Reason:    "queued agent message input disappeared before delivery and sender was not told",
			}, nil
		}
		if err != nil {
			return nil, err
		}
		m.jobID = row.JobID
		// The runner got this one and may have read it: its report decides, and Kura's
		// sweep after a wait. A server sweeps every minute, so sweep before judging.
		if m.inputKind == "agent_message" && row.DeliveredAt == nil && row.SentAt != nil && row.EndedAt != nil &&
			(row.JobState == "canceled" || row.JobState == "stopped") {
			now := w.fake.Now()
			if now.UnixMilli()-*row.EndedAt < lateReport.Milliseconds() {
				continue
			}
			if err := w.svc.SweepUndeliveredAgentMessages(ctx, now); err != nil {
				return nil, err
			}
			if err := read(); err != nil {
				return nil, err
			}
			m.jobID = row.JobID
		}
		if row.DeliveredAt != nil {
			// Kura marks a message it cannot deliver as handled and owes the sender a notice.
			pending, silent, err := w.undeliveredNotice(ctx, *m)
			if err != nil {
				return nil, err
			}
			if pending {
				continue
			}
			if silent {
				return &Violation{
					Rule:      ruleMessageLost,
					Step:      step,
					IssueKey:  m.issueKey,
					JobID:     row.JobID,
					MessageID: m.commentID,
					Reason:    "message was given up as undeliverable without telling the sender",
				}, nil
			}
			m.resolved = true
			continue
		}
		if row.JobState == "queued" || row.JobState == "running" || row.JobState == "waiting" {
			continue
		}
		handedOver := (m.inputKind == "comment" || m.inputKind == "mentioned") &&
			row.JobState == "canceled" && row.JobDetail == "Given to somebody else"
		if (handedOver || commentWaits(m.inputKind, row.JobState, row.JobDetail)) && m.commentID != "" {
			// Session-bound comment/mentioned notices stay on the ended job (on
			// reassignment per internal/service/job_handover.go) because the comment
			// remains on the issue for the next session.
			var commentExists bool
			if cErr := w.db.Q().Get(ctx, &commentExists, `SELECT EXISTS (SELECT 1 FROM comments WHERE id = ?)`, m.commentID); cErr != nil {
				return nil, cErr
			}
			if commentExists {
				m.resolved = true
				continue
			}
		}
		heard, hErr := w.senderHeardWhy(ctx, *m)
		if hErr != nil {
			return nil, hErr
		}
		if heard {
			m.resolved = true
			continue
		}
		detail := row.JobState
		if row.JobDetail != "" {
			detail += " (" + row.JobDetail + ")"
		}
		return &Violation{
			Rule:      ruleMessageLost,
			Step:      step,
			IssueKey:  m.issueKey,
			JobID:     row.JobID,
			MessageID: m.commentID,
			Reason:    fmt.Sprintf("undelivered message left on %s job without notifying sender", detail),
		}, nil
	}
	return nil, nil
}

func (w *world) senderHeardWhy(ctx context.Context, m sentMessage) (bool, error) {
	if !m.fromHuman {
		var inputs []struct {
			Kind    string `db:"kind"`
			Body    string `db:"body"`
			MetaRaw string `db:"meta"`
			TalkID  string `db:"talk_id"`
		}
		if err := w.db.Q().Select(ctx, &inputs, `SELECT inp.kind, inp.body, inp.meta, COALESCE(j.talk_id, '') AS talk_id
			FROM agent_job_inputs inp
			JOIN agent_jobs j ON j.id = inp.job_id
			WHERE j.agent_id = ? AND inp.id <> ? AND inp.created_at >= ?
				AND inp.kind IN ('talk_no_answer', 'comment', 'message')`,
			m.fromAgentID, m.inputID, m.sentAtMS); err != nil {
			return false, err
		}
		for _, inp := range inputs {
			switch inp.Kind {
			case "talk_no_answer":
				var meta struct {
					WaiterID string `json:"waiter_id"`
				}
				if inp.MetaRaw == "" || json.Unmarshal([]byte(inp.MetaRaw), &meta) != nil || meta.WaiterID == "" {
					continue
				}
				var matched bool
				err := w.db.Q().Get(ctx, &matched, `SELECT EXISTS (
					SELECT 1 FROM talk_waiters w
					WHERE w.id = ? AND w.asker_agent_id = ?
						AND (? = '' OR w.talk_id = ?)
						AND (
							w.question_input_id = ?
							OR (? <> '' AND w.comment_id = ?)
							OR (? <> '' AND w.target_job_id = ? AND w.issue_id = ? AND (? = '' OR w.asked_agent_id = ?))
						)
				)`, meta.WaiterID, m.fromAgentID, inp.TalkID, inp.TalkID,
					m.inputID,
					m.commentID, m.commentID,
					m.jobID, m.jobID, m.issueID, m.toAgentID, m.toAgentID)
				if err != nil {
					return false, err
				}
				if matched {
					return true, nil
				}
			case "comment", "message":
				// Never match an empty commentID (LIKE '%%' would match every body).
				if m.commentID != "" && strings.Contains(inp.Body, m.commentID) {
					return true, nil
				}
			}
		}
	}
	if m.toAgentID != "" && m.jobID != "" {
		var hasNotif bool
		err := w.db.Q().Get(ctx, &hasNotif, `SELECT EXISTS (
			SELECT 1 FROM notifications n
			JOIN events e ON e.id = n.event_id
			JOIN agent_jobs j ON j.id = ?
			WHERE n.user_id = ? AND e.issue_id = ? AND n.created_at >= ?
				AND e.kind = 'agent.stopped'
				AND COALESCE(e.new_value, '') = ?
				AND j.state = 'stopped'
				AND ((? <> '' AND e.id > ?) OR (? = '' AND e.created_at > ?))
		)`, m.jobID, m.fromAgentID, m.issueID, m.sentAtMS, m.toAgentID, m.sentEventID, m.sentEventID, m.sentEventID, m.sentAtMS)
		if err != nil {
			return false, err
		}
		if hasNotif {
			return true, nil
		}
	}
	return false, nil
}
