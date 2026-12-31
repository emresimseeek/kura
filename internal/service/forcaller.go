package service

import (
	"context"

	"github.com/emresimseeek/kura/internal/store"
)

// forCaller fills in what a list needs of other tables, for issues that the caller can
// read: what blocks them, the epic above them, who works on them and what they wait for.
// It asks a fixed number of times, however many issues there are.
func (s *Service) forCaller(ctx context.Context, q *store.Q, a Actor, issues []Issue) error {
	if err := s.checkBlocked(ctx, q, a, issues); err != nil {
		return err
	}
	if err := setEpics(ctx, q, issues); err != nil {
		return err
	}
	return setWork(ctx, q, a, issues)
}

// setEpics finds the epic above each issue. An issue can have several others between.
func setEpics(ctx context.Context, q *store.Q, issues []Issue) error {
	var parents []string
	epicOf := map[string]*string{}
	for _, is := range issues {
		if id := deref(is.ParentID); id != "" {
			if _, known := epicOf[id]; !known {
				epicOf[id], parents = nil, append(parents, id)
			}
		}
	}
	if len(parents) == 0 {
		return nil
	}
	var f filter
	f.in("i.id", parents)
	var found []struct {
		Start string `db:"start_id"`
		Epic  string `db:"id"`
	}
	if err := q.Select(ctx, &found, `WITH RECURSIVE above (start_id, id, parent_id, type_id) AS (
			SELECT i.id, i.id, i.parent_id, i.type_id FROM issues i WHERE i.deleted_at IS NULL AND `+f.String()+`
			UNION ALL SELECT above.start_id, i.id, i.parent_id, i.type_id FROM above JOIN issues i ON i.id = above.parent_id WHERE i.deleted_at IS NULL)
		SELECT above.start_id, above.id FROM above JOIN issue_types t ON t.id = above.type_id WHERE t.level = 'epic'`, f.args...); err != nil {
		return err
	}
	for i := range found {
		epicOf[found[i].Start] = &found[i].Epic
	}
	for i := range issues {
		issues[i].EpicID = epicOf[deref(issues[i].ParentID)]
	}
	return nil
}

// setWork says since when an agent works on an issue, and why and since when it waits for a
// person. The reasons are those of NeedsYou. An approval is one here also for whoever
// cannot give it.
func setWork(ctx context.Context, q *store.Q, a Actor, issues []Issue) error {
	at := map[string]int{}
	var openIDs, ids []string
	seen := map[string]bool{}
	for i, is := range issues {
		if is.ResolvedAt == nil && is.ArchivedAt == nil && is.DeletedAt == nil {
			at[is.ID] = i
			openIDs = append(openIDs, is.ID)
			if is.AgentState != nil || is.StatusWaits {
				seen[is.ID] = true
				ids = append(ids, is.ID)
			}
		}
	}
	if len(openIDs) == 0 {
		return nil
	}
	var jobIssues []string
	if err := q.SelectIn(ctx, &jobIssues, `SELECT DISTINCT j.issue_id FROM agent_jobs j
		WHERE j.issue_id IN (?) AND (
			j.state = 'waiting'
			OR (j.state = 'queued' AND j.wait_cause IN (?, ?, ?))
			OR (j.state = 'failed' AND NOT EXISTS (SELECT 1 FROM agent_jobs j2 WHERE j2.issue_id = j.issue_id AND j2.id > j.id))
		)`, openIDs, waitCauseSignedOut, waitCauseProgramMissing, waitCauseSandbox); err != nil {
		return err
	}
	for _, id := range jobIssues {
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	var noNextIssues []string
	if err := q.SelectIn(ctx, &noNextIssues, `SELECT DISTINCT lnn.issue_id FROM lead_no_next_events lnn
		WHERE lnn.issue_id IN (?) AND lnn.escalated_at IS NOT NULL AND lnn.resolved_at IS NULL`, openIDs); err != nil {
		return err
	}
	for _, id := range noNextIssues {
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	f := filter{args: []any{a.UserID, a.UserID, a.UserID, a.UserID, a.UserID, a.UserID, a.UserID, a.UserID}}
	f.in("i.id", ids)
	f.add("p.archived_at IS NULL")
	var found []struct {
		ID        string  `db:"id"`
		Reason    *string `db:"reason"`
		Since     int64   `db:"since"`
		Mine      bool    `db:"mine"`
		StartedAt *int64  `db:"started_at"`
		Line      *string `db:"line"`
	}
	if err := q.Select(ctx, &found, `SELECT id, reason, `+needSince+` AS since, mine, started_at, line
		FROM (SELECT i.id, i.created_at, i.agent_state_at, x.created_at AS asked_at, r.started_at, r.line, COALESCE(`+needsCaller+`, FALSE) AS mine,
				`+needReason+` AS reason
			FROM issues i `+needJoins+` LEFT JOIN agent_runs r ON r.issue_id = i.id AND r.ended_at IS NULL
			WHERE `+f.String()+`) needs`, f.args...); err != nil {
		return err
	}
	for _, w := range found {
		is := &issues[at[w.ID]]
		is.RunStartedAt, is.RunLine = w.StartedAt, deref(w.Line)
		switch {
		case w.Reason != nil:
			is.WaitsFor, is.WaitsSince = w.Reason, &w.Since
			// An agent has no such list.
			is.WaitsForYou = w.Mine && a.Kind == "human"
		case deref(is.AgentState) == agentNeedsApproval:
			is.WaitsFor, is.WaitsSince = new("approval"), &w.Since
		}
	}
	return nil
}
