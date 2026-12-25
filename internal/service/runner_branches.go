package service

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/emresimseeek/kura/internal/store"
)

// RetryJobInput configures how a job is retried.
type RetryJobInput struct {
	Fresh bool `json:"fresh,omitempty" doc:"Start with a fresh session and a new branch (kura/<key>-2, -3, ...), leaving the old branch and pull request untouched"`
}

func projectFormerKeys(ctx context.Context, q *store.Q, projectID string) ([]string, error) {
	var keys []string
	if err := q.Select(ctx, &keys, `SELECT key FROM project_keys WHERE project_id = ? ORDER BY key`, projectID); err != nil {
		return nil, err
	}
	return keys, nil
}

func matchesIssueBranchKey(branch, key string) bool {
	base := "kura/" + strings.ToLower(key)
	if branch == base {
		return true
	}
	rest, ok := strings.CutPrefix(branch, base+"-")
	if !ok || rest == "" || rest[0] == '0' {
		return false
	}
	if len(rest) == 1 && rest[0] == '1' {
		return false
	}
	for i := 0; i < len(rest); i++ {
		if rest[i] < '0' || rest[i] > '9' {
			return false
		}
	}
	return true
}

func isValidIssueBranch(ctx context.Context, q *store.Q, p Project, issueNum int64, branch string) (bool, error) {
	if branch == "" {
		return false, nil
	}
	if matchesIssueBranchKey(branch, issueKey(p.Key, issueNum)) {
		return true, nil
	}
	former, err := projectFormerKeys(ctx, q, p.ID)
	if err != nil {
		return false, err
	}
	for _, fk := range former {
		if matchesIssueBranchKey(branch, issueKey(fk, issueNum)) {
			return true, nil
		}
	}
	return false, nil
}

// lastIssueBranch returns the branch that the newest job of an issue worked on in repoID, or "".
func lastIssueBranch(ctx context.Context, q *store.Q, projectID, issueID, repoID, issueK string) (string, error) {
	var branch string
	if err := q.Get(ctx, &branch, `SELECT branch FROM agent_jobs WHERE issue_id = ? AND branch LIKE 'kura/%' AND (repo_id IS NULL OR repo_id = ?)
		ORDER BY id DESC LIMIT 1`, issueID, repoID); store.NotFound(err) {
		return "", nil
	} else if err != nil {
		return "", err
	}
	_, num, _ := strings.Cut(issueK, "-")
	number, err := strconv.ParseInt(num, 10, 64)
	if err != nil {
		return "", nil
	}
	var p Project
	p.ID, p.Key = projectID, strings.TrimSuffix(issueK, "-"+num)
	if ok, err := isValidIssueBranch(ctx, q, p, number, branch); err != nil || !ok {
		return "", err
	}
	return branch, nil
}

func nextIssueBranch(ctx context.Context, q *store.Q, p Project, is Issue) (string, error) {
	base := "kura/" + strings.ToLower(issueKey(p.Key, is.Number))
	var existing []string
	if err := q.Select(ctx, &existing, `SELECT DISTINCT branch FROM agent_jobs WHERE issue_id = ? AND branch <> ''`, is.ID); err != nil {
		return "", err
	}
	var pulls []string
	if err := q.Select(ctx, &pulls, `SELECT DISTINCT branch FROM agent_pulls WHERE issue_id = ? AND branch <> ''`, is.ID); err != nil {
		return "", err
	}
	existing = append(existing, pulls...)
	var maxNum int64 = 1
	used := make(map[string]bool, len(existing))
	for _, b := range existing {
		used[b] = true
		if suf, ok := strings.CutPrefix(b, base+"-"); ok {
			if n, err := strconv.ParseInt(suf, 10, 64); err == nil && n > maxNum {
				maxNum = n
			}
		}
	}
	for n := maxNum + 1; ; n++ {
		cand := fmt.Sprintf("%s-%d", base, n)
		if !used[cand] {
			return cand, nil
		}
	}
}

// dropOtherIssueSessions clears all saved sessions for issueID when a different agent
// or program takes over, returning whether any older session was dropped.
func dropOtherIssueSessions(ctx context.Context, q *store.Q, issueID, agentID, program string) (bool, error) {
	var count int
	if err := q.Get(ctx, &count, `SELECT COUNT(*) FROM agent_sessions WHERE issue_id = ? AND (agent_id <> ? OR program <> ?)`,
		issueID, agentID, program); err != nil {
		return false, err
	}
	if count == 0 {
		return false, nil
	}
	if err := q.Exec(ctx, `DELETE FROM agent_sessions WHERE issue_id = ?`, issueID); err != nil {
		return false, err
	}
	return true, nil
}

// previousIssueActorNote returns a prompt note when a different agent, program,
// or model worked on issueID before jobID.
func previousIssueActorNote(ctx context.Context, q *store.Q, issueID, jobID, agentID, program, model, branch string) (string, error) {
	var prev struct {
		AgentID   *string `db:"agent_id"`
		Kind      string  `db:"kind"`
		Name      string  `db:"name"`
		OwnerName *string `db:"owner_name"`
		Program   string  `db:"program"`
		Model     string  `db:"model"`
		Branch    string  `db:"branch"`
	}
	err := q.Get(ctx, &prev, `SELECT j.agent_id, COALESCE(u.kind, '') AS kind, COALESCE(u.name, 'another agent') AS name,
		CASE WHEN u.kind = 'agent' THEN ow.name END AS owner_name, j.program, j.model, j.branch
		FROM agent_jobs j LEFT JOIN users u ON u.id = j.agent_id
		LEFT JOIN users m ON m.id = u.program_of
		LEFT JOIN users ow ON u.kind = 'agent' AND ow.id = COALESCE(u.owner_id, m.owner_id)
		WHERE j.issue_id = ? AND j.id <> ? AND j.reason <> 'review'
			AND (j.started_at IS NOT NULL OR j.handed_at IS NOT NULL)
		ORDER BY j.id DESC LIMIT 1`, issueID, jobID)
	if store.NotFound(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if deref(prev.AgentID) == agentID && prev.Program == program && (prev.Model == model || prev.Model == "") {
		return "", nil
	}
	who := strings.TrimSpace(PersonName(prev.Kind, prev.Name, prev.OwnerName))
	if who == "" {
		who = "another agent"
	}
	if prev.Program != "" {
		if prev.Program == program && prev.Model != model {
			who += " (" + choiceLabel(prev.Program, prev.Model, true) + ")"
		} else {
			who += " (" + prev.Program + ")"
		}
	}
	b := firstNonEmpty(branch, prev.Branch)
	if b != "" {
		return fmt.Sprintf("Previous work on this issue was done by %s. Commits already exist on branch %s; inspect them before changing files.", who, b), nil
	}
	return fmt.Sprintf("Previous work on this issue was done by %s.", who), nil
}
