package service

import (
	"context"

	"github.com/emresimseeek/kura/internal/store"
)

// maxNeeds is how many entries an answer holds. The number counts all of them.
const maxNeeds = 100

// NeedsYou is what cannot go on without the caller.
type NeedsYou struct {
	Total     int        `json:"total"`
	Items     []Need     `json:"items"`
	Questions []Question `json:"questions" doc:"Open questions without an issue waiting for the caller"`
	// GitHub is not in the total, because it is about no issue of the caller.
	GitHub []GitNeed `json:"github" doc:"Projects in which something that strangers wrote at GitHub waits for a look. Empty for API keys"`
	// Agents counts runners, programs, proposals, and brain changes waiting on the caller.
	Agents []AgentNeed `json:"agents" doc:"Runner, program, proposal, and brain items waiting for the caller. Empty for API keys"`
}

// GitNeed is what strangers wrote at GitHub and nobody decided about.
type GitNeed struct {
	ProjectID string `db:"project_id" json:"project_id"`
	Issues    int    `db:"issues" json:"issues"`
	Later     int    `db:"later" json:"later" doc:"Issues that are here, with a comment or a later text that waits"`
}

// Need is an issue that waits for the caller. It leaves the list when that is
// settled, not when somebody has seen it.
type Need struct {
	Reason string `db:"reason" json:"reason" enum:"question,plan,approval,waiting,failed,not_started,quiet,status"`
	// Since is when it began to wait.
	Since     int64  `db:"since" json:"since"`
	WaitCause string `db:"-" json:"wait_cause,omitempty"`
	Detail    string `db:"-" json:"detail,omitempty"`
	NextStep  string `db:"-" json:"next_step,omitempty"`
	Issue     Issue  `db:"-" json:"issue"`
	// Question is what to answer or to approve, with the reasons question and plan only.
	Question *Question `db:"-" json:"question"`
	// TalkAgentID names the agent whose chat holds this question or plan when the caller owns that chat.
	TalkAgentID string `db:"-" json:"talk_agent_id,omitempty"`

	IssueID string `db:"id" json:"-"`
}

const jobWaitingSQL = `EXISTS (SELECT 1 FROM agent_jobs jw WHERE jw.issue_id = i.id AND (jw.state = 'waiting' OR (jw.state = 'queued' AND jw.wait_cause IN ('signed_out', 'program_missing', 'sandbox'))))`
const jobFailedSQL = `EXISTS (SELECT 1 FROM agent_jobs jf WHERE jf.issue_id = i.id AND jf.state = 'failed' AND NOT EXISTS (SELECT 1 FROM agent_jobs jf2 WHERE jf2.issue_id = i.id AND jf2.id > jf.id))`

// needReason is why an issue waits, null when it does not. An issue in a status
// that waits for a person is not one whose agent has stopped: it did its part.
const needReason = `CASE WHEN x.id IS NOT NULL THEN x.kind
	WHEN i.agent_state = 'needs_approval' AND ag.owner_id = ? THEN 'approval'
	WHEN ` + jobWaitingSQL + ` THEN 'waiting'
	WHEN ` + jobFailedSQL + ` THEN 'failed'
	WHEN st.waits_for_person THEN 'status'
	WHEN i.agent_state IN ('not_started', 'quiet') THEN i.agent_state END`

// needsNobody holds for an issue whose assignee and reporter are both no person
// who can change it, so that it concerns everybody who can.
const needsNobody = `NOT EXISTS (SELECT 1 FROM workspace_members wm JOIN users u ON u.id = wm.user_id
	WHERE wm.workspace_id = p.workspace_id AND (wm.user_id = i.assignee_id OR wm.user_id = i.reporter_id)
	AND u.kind = 'human' AND u.disabled_at IS NULL AND ` + levelSQL + ` > 1)`

// needsToValid holds when an open question or plan names a human member who can
// still write in the project.
const needsToValid = `(x.to_user IS NOT NULL AND EXISTS (SELECT 1 FROM workspace_members wm JOIN users u ON u.id = wm.user_id
	WHERE wm.workspace_id = p.workspace_id AND wm.user_id = x.to_user
	AND u.kind = 'human' AND u.disabled_at IS NULL AND ` + levelSQL + ` > 1))`

// needsCaller holds for an issue that concerns the caller when it waits. It has the caller
// five times. Whoever can only read cannot settle anything, and the owner of an agent
// hears of what it needs, but not of what it has finished.
const needsCaller = `(` + levelSQL + ` > 1 AND CASE WHEN ` + needsToValid + ` THEN x.to_user = ?
	ELSE (i.assignee_id = ? OR i.reporter_id = ? OR (ag.owner_id = ? AND ` + needReason + ` <> 'status') OR ` + needsNobody + `) END)`

// needSince is when an issue began to wait for its reason. It reads a part of a query
// that is called needs.
const needSince = `CASE WHEN asked_at IS NOT NULL THEN asked_at
	WHEN reason = 'waiting' THEN COALESCE((SELECT MAX(COALESCE(jw.ended_at, jw.started_at, jw.created_at)) FROM agent_jobs jw WHERE jw.issue_id = needs.id AND (jw.state = 'waiting' OR (jw.state = 'queued' AND jw.wait_cause IN ('signed_out', 'program_missing', 'sandbox')))), agent_state_at, created_at)
	WHEN reason = 'failed' THEN COALESCE((SELECT MAX(COALESCE(jf.ended_at, jf.created_at)) FROM agent_jobs jf WHERE jf.issue_id = needs.id AND jf.state = 'failed' AND NOT EXISTS (SELECT 1 FROM agent_jobs jf2 WHERE jf2.issue_id = needs.id AND jf2.id > jf.id)), agent_state_at, created_at)
	WHEN reason = 'status' THEN COALESCE((SELECT MAX(ev.created_at) FROM events ev WHERE ev.issue_id = needs.id AND ev.field = 'status_id'), created_at)
	ELSE COALESCE(agent_state_at, created_at) END`

// needJoins is what all of these read, with the caller.
const needJoins = `JOIN projects p ON p.id = i.project_id JOIN statuses st ON st.id = i.status_id
	JOIN workspace_members wm ON wm.workspace_id = p.workspace_id AND wm.user_id = ?
	LEFT JOIN questions x ON x.issue_id = i.id AND x.state = 'open' AND x.holds
	LEFT JOIN users ag ON ag.id = i.assignee_id AND ag.kind = 'agent'`

// NeedsYou lists the issues and standalone questions of a workspace that wait for
// the caller, in the order of the reasons, the most urgent and the longest waiting first.
// docs/api.md, "Workspaces", says which ones these are.
func (s *Service) NeedsYou(ctx context.Context, a Actor, workspaceID string) (NeedsYou, error) {
	out := NeedsYou{Items: []Need{}, Questions: []Question{}, GitHub: []GitNeed{}, Agents: []AgentNeed{}}
	q := s.DB.Q()
	if _, err := s.workspaceRole(ctx, q, a, workspaceID, canRead); err != nil {
		return out, err
	}
	visible, err := s.visibleProjects(ctx, q, a, workspaceID)
	if err != nil || a.Kind != "human" {
		return out, err
	}
	if a.Person() == nil {
		if out.GitHub, err = gitNeeds(ctx, q, a, visible); err != nil {
			return out, err
		}
		if out.Agents, err = agentNeeds(ctx, q, a, visible, "", s.clock().UnixMilli()); err != nil {
			return out, err
		}
	}
	standalone, standaloneTotal, err := standaloneQuestionNeeds(ctx, q, a, visible)
	if err != nil {
		return out, err
	}
	out.Questions = standalone
	cand, err := needsYouCandidates(ctx, q, visible)
	if err != nil {
		return out, err
	}
	if len(cand) == 0 {
		out.Total = standaloneTotal + len(out.Agents)
		return out, nil
	}
	f := filter{args: []any{a.UserID, a.UserID}}
	f.in("i.project_id", visible)
	if len(cand) <= 1000 {
		f.in("i.id", cand)
	}
	f.add("p.archived_at IS NULL AND i.resolved_at IS NULL AND i.archived_at IS NULL AND i.deleted_at IS NULL")
	f.add("i.agent_state IS NOT NULL OR st.waits_for_person OR " + jobWaitingSQL + " OR " + jobFailedSQL)
	f.add(needsCaller, a.UserID, a.UserID, a.UserID, a.UserID, a.UserID)
	var all []Need
	if err := q.Select(ctx, &all, `SELECT id, reason, `+needSince+` AS since
		FROM (SELECT i.id, i.rank, i.created_at, i.agent_state_at, x.created_at AS asked_at, `+urgency+` AS urgency, `+needReason+` AS reason
			FROM issues i `+needJoins+` WHERE `+f.String()+`) needs
		WHERE reason IS NOT NULL
		ORDER BY CASE reason WHEN 'question' THEN 0 WHEN 'plan' THEN 1 WHEN 'approval' THEN 1 WHEN 'status' THEN 3 ELSE 2 END, urgency DESC, since, rank, id`,
		f.args...); err != nil {
		return out, err
	}
	out.Total = len(all) + standaloneTotal + len(out.Agents)
	all = all[:min(len(all), maxNeeds)]
	if len(all) == 0 {
		return out, nil
	}

	ids := make([]string, len(all))
	var jobIDs []string
	for i, n := range all {
		ids[i] = n.IssueID
		if oneOf(n.Reason, "waiting", "failed") {
			jobIDs = append(jobIDs, n.IssueID)
		}
	}
	issues, err := s.visibleIssues(ctx, q, a, ids)
	if err != nil {
		return out, err
	}
	jobDetails, err := issueJobNeedDetails(ctx, q, jobIDs)
	if err != nil {
		return out, err
	}
	var open filter
	open.add("state = 'open' AND holds")
	open.in("issue_id", ids)
	questions, err := selectQuestions(ctx, q, "WHERE "+open.String(), open.args...)
	if err != nil {
		return out, err
	}
	issueOf, questionOf := map[string]Issue{}, map[string]*Question{}
	for _, is := range issues {
		issueOf[is.ID] = is
	}
	for i, x := range questions {
		if x.IssueID != nil {
			questionOf[*x.IssueID] = &questions[i]
		}
	}
	for _, n := range all {
		is, ok := issueOf[n.IssueID]
		if oneOf(n.Reason, kindQuestion, kindPlan) {
			n.Question = questionOf[n.IssueID]
			ok = ok && n.Question != nil && n.Question.Kind == n.Reason
		}
		// Settled between the two reads.
		if !ok {
			out.Total--
			continue
		}
		if jd, ok := jobDetails[n.IssueID]; ok && oneOf(n.Reason, "waiting", "failed") {
			n.WaitCause = jd.WaitCause
			n.Detail = jd.Detail
			n.NextStep = jd.NextStep
		}
		n.Issue = is
		out.Items = append(out.Items, n)
	}
	if err := fillNeedTalkAgents(ctx, q, a.UserID, out.Items); err != nil {
		return out, err
	}
	return out, nil
}

// standaloneQuestionNeeds loads open standalone questions waiting for caller a.
func standaloneQuestionNeeds(ctx context.Context, q *store.Q, a Actor, visible []string) ([]Question, int, error) {
	if len(visible) == 0 {
		return []Question{}, 0, nil
	}
	f := filter{args: []any{a.UserID}}
	f.add("x.issue_id IS NULL AND x.state = 'open' AND p.archived_at IS NULL")
	f.in("x.project_id", visible)
	f.add(levelSQL + " > 1")
	f.add(`((NOT x.waits_for_asker AND x.to_user = ?) OR (x.waits_for_asker AND COALESCE(u.owner_id, m.owner_id, x.asked_by) = ?))`, a.UserID, a.UserID)
	joins := `JOIN projects p ON p.id = x.project_id
		JOIN workspace_members wm ON wm.workspace_id = p.workspace_id AND wm.user_id = ?
		LEFT JOIN users u ON u.id = x.asked_by
		LEFT JOIN users m ON m.id = u.program_of`
	var allIDs []string
	if err := q.Select(ctx, &allIDs, `SELECT x.id FROM questions x `+joins+` WHERE `+f.String()+` ORDER BY x.created_at, x.id`, f.args...); err != nil {
		return nil, 0, err
	}
	if len(allIDs) == 0 {
		return []Question{}, 0, nil
	}
	total := len(allIDs)
	allIDs = allIDs[:min(len(allIDs), maxNeeds)]
	var pick filter
	pick.in("id", allIDs)
	rows, err := selectQuestions(ctx, q, "WHERE "+pick.String()+" ORDER BY created_at, id", pick.args...)
	if err != nil {
		return nil, 0, err
	}
	return rows, total, nil
}

// needsYouCandidates narrows the query using the partial issues_agent index,
// waits_for_person statuses, and waiting/failed agent jobs so neither database scans all open issues.
func needsYouCandidates(ctx context.Context, q *store.Q, visible []string) ([]string, error) {
	if len(visible) == 0 {
		return nil, nil
	}
	var ids []string
	// Omit project_id here so SQLite chooses the partial issues_agent index.
	if err := q.Select(ctx, &ids, `SELECT id FROM issues WHERE agent_state IS NOT NULL AND resolved_at IS NULL AND archived_at IS NULL AND deleted_at IS NULL`); err != nil {
		return nil, err
	}
	var jobIssues []string
	if err := q.SelectIn(ctx, &jobIssues, `SELECT DISTINCT j.issue_id FROM agent_jobs j
		WHERE j.issue_id IS NOT NULL AND j.project_id IN (?) AND (
			j.state = 'waiting'
			OR (j.state = 'queued' AND j.wait_cause IN (?, ?, ?))
			OR (j.state = 'failed' AND NOT EXISTS (SELECT 1 FROM agent_jobs j2 WHERE j2.issue_id = j.issue_id AND j2.id > j.id))
		)`, visible, waitCauseSignedOut, waitCauseProgramMissing, waitCauseSandbox); err != nil {
		return nil, err
	}
	var waitStatuses []string
	if err := q.SelectIn(ctx, &waitStatuses, `SELECT id FROM statuses WHERE project_id IN (?) AND waits_for_person`, visible); err != nil {
		return nil, err
	}
	var waiting []string
	if len(waitStatuses) > 0 {
		if err := q.SelectIn(ctx, &waiting, `SELECT id FROM issues WHERE project_id IN (?) AND status_id IN (?) AND resolved_at IS NULL AND archived_at IS NULL AND deleted_at IS NULL`, visible, waitStatuses); err != nil {
			return nil, err
		}
	}
	seen := make(map[string]bool, len(ids)+len(jobIssues)+len(waiting))
	out := make([]string, 0, len(ids)+len(jobIssues)+len(waiting))
	for _, group := range [][]string{ids, jobIssues, waiting} {
		for _, id := range group {
			if !seen[id] {
				seen[id], out = true, append(out, id)
			}
		}
	}
	return out, nil
}

// gitNeeds counts what waits in the projects that the caller can write to.
func gitNeeds(ctx context.Context, q *store.Q, a Actor, visible []string) ([]GitNeed, error) {
	out := []GitNeed{}
	f := filter{args: []any{a.UserID}}
	f.in("p.id", visible)
	f.add("p.archived_at IS NULL")
	f.add(levelSQL + " > 1")
	return out, q.Select(ctx, &out, `SELECT project_id, issues, later FROM (SELECT p.id AS project_id, p.rank,
			(SELECT COUNT(*) FROM git_issues gi JOIN project_repos pr ON pr.id = gi.project_repo_id WHERE pr.project_id = p.id AND pr.enabled AND gi.place = 'waiting') AS issues,
			(SELECT COUNT(*) FROM git_issues gi JOIN issues i ON i.id = gi.issue_id JOIN project_repos pr ON pr.id = gi.project_repo_id WHERE i.project_id = p.id AND i.deleted_at IS NULL AND `+atHome+` AND (gi.outside AND gi.revision > COALESCE(gi.accepted_revision, gi.revision)
				OR EXISTS (SELECT 1 FROM git_comments gc WHERE gc.git_issue_id = gi.id AND gc.waiting_body IS NOT NULL AND gc.place <> 'declined'))) AS later
		FROM projects p `+projectJoins+` WHERE `+f.String()+`) box WHERE issues + later > 0 ORDER BY rank, project_id`, f.args...)
}
