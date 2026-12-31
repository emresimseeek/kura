package service

import (
	"context"
	"errors"
	"maps"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/emresimseeek/kura/internal/recurrence"
	"github.com/emresimseeek/kura/internal/refs"
	"github.com/emresimseeek/kura/internal/store"
)

type Issue struct {
	ID           string   `db:"id" json:"id"`
	ProjectID    string   `db:"project_id" json:"project_id"`
	Number       int64    `db:"number" json:"number"`
	Key          string   `db:"key" json:"key"`
	TypeID       string   `db:"type_id" json:"type_id"`
	ParentID     *string  `db:"parent_id" json:"parent_id"`
	StatusID     string   `db:"status_id" json:"status_id"`
	SprintID     *string  `db:"sprint_id" json:"sprint_id"`
	RepoID       *string  `db:"repo_id" json:"repo_id" doc:"Connected repository chosen for runner jobs. null uses the automatic choice"`
	RepoNone     bool     `db:"repo_none" json:"repo_none" doc:"True when this issue intentionally uses no repository (research, wiki, decision)"`
	PlanPerson   bool     `db:"plan_person" json:"plan_person" doc:"When true, only a person may approve plans for this issue"`
	ActiveBranch string   `db:"active_branch" json:"active_branch" doc:"Branch of the newest job on this issue. Empty without one and in lists"`
	Title        string   `db:"title" json:"title"`
	Description  string   `db:"description" json:"-"`
	Priority     string   `db:"priority" json:"priority" enum:"none,low,medium,high,urgent"`
	AssigneeID   *string  `db:"assignee_id" json:"assignee_id"`
	ReporterID   *string  `db:"reporter_id" json:"reporter_id"`
	Imported     *string  `db:"imported_name" json:"-"`
	Estimate     *float64 `db:"estimate" json:"estimate"`
	StartDate    *string  `db:"start_date" json:"start_date"`
	DueDate      *string  `db:"due_date" json:"due_date"`
	Recurrence   *string  `db:"recurrence" json:"recurrence"`
	// RecurrenceDay is the day of the month that Recurrence is for, while the
	// issue is due on the last day of a shorter month.
	RecurrenceDay *int    `db:"recurrence_day" json:"-"`
	AgentState    *string `db:"agent_state" json:"agent_state" enum:"needs_approval,queued,working,not_started,quiet,waiting,stopped"`
	AgentStateAt  *int64  `db:"agent_state_at" json:"-"`
	AgentSeenAt   *int64  `db:"agent_seen_at" json:"agent_seen_at" doc:"The last sign of life of the agent that has the issue. null is unknown"`
	// ClaimedAt and ClaimedKeyID say since when an agent has the issue and with
	// which key, which can be gone.
	ClaimedAt      *int64  `db:"claimed_at" json:"-"`
	ClaimedKeyID   *string `db:"claimed_key_id" json:"-"`
	CreatedByJobID *string `db:"created_by_job_id" json:"-"`
	FromOutsideJob bool    `db:"from_outside_job" json:"-"`
	Rank           string  `db:"rank" json:"rank"`
	Revision       int64   `db:"revision" json:"revision"`
	ResolvedAt     *int64  `db:"resolved_at" json:"resolved_at"`
	ArchivedAt     *int64  `db:"archived_at" json:"archived_at"`
	DeletedAt      *int64  `db:"deleted_at" json:"deleted_at"`
	CreatedAt      int64   `db:"created_at" json:"created_at"`
	UpdatedAt      int64   `db:"updated_at" json:"updated_at"`

	LabelsRaw        string         `db:"labels_raw" json:"-"`
	LabelIDs         []string       `db:"-" json:"label_ids"`
	FieldsRaw        string         `db:"fields_raw" json:"-"`
	Fields           map[string]any `db:"-" json:"fields" doc:"Values by custom field ID"`
	CommentCount     int            `db:"comment_count" json:"comment_count"`
	Blocked          bool           `db:"blocked" json:"blocked"`
	ChildCount       int            `db:"child_count" json:"child_count"`
	ChildDoneCount   int            `db:"child_done_count" json:"child_done_count"`
	ChecklistTotal   int            `db:"checklist_total" json:"checklist_total"`
	ChecklistDone    int            `db:"checklist_done" json:"checklist_done"`
	PullRequestState *string        `db:"pull_request_state" json:"pull_request_state" enum:"open,draft,merged,closed"`
	BuildState       *string        `db:"build_state" json:"build_state" enum:"running,passed,failed" doc:"Of the same pull request while it is open. null when nobody knows"`
	StandardMissing  StandardGaps   `db:"standard_missing" json:"standard_missing" doc:"What the standard of the type asks for and the issue lacks"`
	// Started says that this change began the work, which set the start date.
	Started bool `db:"-" json:"-"`
	// OpenQuestion is what the agent waits for.
	OpenQuestion *string `db:"open_question" json:"open_question" enum:"question,plan" doc:"What an agent in the state waiting has handed in: a question that wants an answer, or a plan that wants approval"`
	// StatusWaits says that the status waits for a person.
	StatusWaits bool `db:"status_waits" json:"-"`

	// The rest depends on the caller or on other issues, and is filled in by forCaller.

	EpicID       *string `db:"-" json:"epic_id" doc:"The epic it is below, at any depth"`
	RunStartedAt *int64  `db:"-" json:"run_started_at" doc:"Since when an agent works on it. null when none does"`
	RunLine      string  `db:"-" json:"run_line" doc:"What that agent said last about what it does"`
	WaitsFor     *string `db:"-" json:"waits_for" enum:"question,plan,approval,not_started,quiet,status" doc:"Why it cannot go on without a person, with the words of needs-you"`
	WaitsSince   *int64  `db:"-" json:"waits_since"`
	WaitsForYou  bool    `db:"-" json:"waits_for_you" doc:"It is in needs-you of the caller"`
}

type IssueDetail struct {
	Issue
	Description  string      `json:"description"`
	ImportedName *string     `json:"imported_name" doc:"The reporter in an imported file, when reporter_id is null"`
	URLs         []IssueURL  `json:"urls"`
	Code         []IssueCode `json:"code" doc:"Pull requests and commits of connected repositories, the newest first"`
	ReleaseIDs   []string    `json:"release_ids"`
	Links        []IssueLink `json:"links"`
	Children     []Issue     `json:"children"`
	Parent       *Issue      `json:"parent"`
	Pages        []PageRef   `json:"pages"`
	Files        []File      `json:"files"`
	Watching     bool        `json:"watching"`
	SecondsSpent int64       `json:"seconds_spent"`
	SecondsTaken *int64      `json:"seconds_taken" doc:"From the first time in progress until it was resolved. Null while it is open and when the history does not tell"`
	// Handover is the newest note, and HandoverCount counts it and the earlier ones.
	Handover      *Handover `json:"handover"`
	HandoverCount int       `json:"handover_count"`
	// Question is the newest question or plan, whatever became of it.
	Question *Question `json:"question"`
	// Plan is the newest plan, which stays here when there are questions after it.
	Plan *Question `json:"plan" doc:"The newest plan that waits or that a person decided about, also when a question came after it. One that was taken back or closed is left out"`
	// Run is the one that goes on.
	Run *AgentRun `json:"run" doc:"The present run of the agent. null when none works on it"`
	// RunCount counts all runs, the present one too.
	RunCount int `json:"run_count"`
	// Stop tells who stopped the agent.
	Stop *AgentStop `json:"stop" doc:"Who stopped the agent. null unless agent_state is stopped"`
	// Job is the open runner job of the issue, or the newest one when none is open.
	Job *AgentJob `json:"job" doc:"The current or newest runner job for this issue. null when there is none"`
	// Review is the latest review verdict on the issue.
	Review *IssueReview `json:"review" doc:"The latest review verdict on this issue. null when none exists"`
	// DefaultRedChecks lists failing check names shared with the default branch head.
	DefaultRedChecks string `json:"default_red_checks,omitempty" doc:"Failing check names currently also red on the default branch head"`
	// MergeHold describes why an approved pull request's merge is held back or waiting for another attempt.
	MergeHold *IssueMergeHold `json:"merge_hold,omitempty" doc:"Active merge hold or retry state for an open approved pull request"`
	// PathOverlaps lists other open jobs or pull requests in this project touching the same files.
	PathOverlaps []IssuePathOverlap `json:"path_overlaps,omitempty" doc:"Other open jobs or pull requests touching the same files"`
	// Error is error aggregation metadata when this issue came from an error source.
	Error *IssueError `json:"error" doc:"Error tracking counts for an issue created from an error source. null otherwise"`
	// GitHub is where the issue came from.
	GitHub  *IssueGitHub `json:"github" doc:"The issue at GitHub that this one follows. null for one that was made here"`
	Outside bool         `json:"outside" doc:"Somebody without write rights at GitHub wrote this issue, or the one that it is a copy of"`
	// Report is who sent a report and when, only for non-confined readers of the receiving project.
	Report *IssueReport `json:"report" doc:"Who sent this report to Kura and when, for non-confined readers of the receiving project. null otherwise"`
	// TakenFrom is who had the issue until this change took it from them.
	TakenFrom string `json:"-"`
	// AssignedBy names who assigned the issue to the calling agent when that is
	// neither its owner nor itself.
	AssignedBy string `json:"-"`
}

type IssueLink struct {
	ID    string `json:"id"`
	Kind  string `json:"kind" enum:"blocks,blocked_by,relates,duplicates,duplicated_by"`
	Issue Issue  `json:"issue"`
}

func issueKey(projectKey string, number int64) string {
	return projectKey + "-" + strconv.FormatInt(number, 10)
}

// Loading

// parentColumn is null while the parent is in the trash. The stored value stays,
// so that restoring the parent brings the connection back.
const parentColumn = `CASE WHEN i.deleted_at IS NULL AND EXISTS (SELECT 1 FROM issues pa WHERE pa.id = i.parent_id AND pa.deleted_at IS NOT NULL)
	THEN NULL ELSE i.parent_id END`

// partColumns are what decode turns into LabelIDs and Fields.
const partColumns = `(SELECT COALESCE(string_agg(il.label_id, ','), '') FROM issue_labels il WHERE il.issue_id = i.id) AS labels_raw,
	(SELECT COALESCE(string_agg('"' || v.field_id || '":' || v.value, ','), '') FROM custom_field_values v WHERE v.issue_id = i.id) AS fields_raw`

// agentRests holds for an issue that waits for a person while its agent worked last.
// Its state stays stored, so that the agent goes on where it was when the issue leaves
// that status, but nobody is told that it works or is quiet meanwhile.
const agentRests = `(COALESCE(i.agent_state, '') IN ('working', 'quiet') AND EXISTS (SELECT 1 FROM statuses w WHERE w.id = i.status_id AND w.waits_for_person))`

// shown is the issue as an answer has it. The rules need the state that is stored.
func (is Issue) shown() Issue {
	if is.StatusWaits && oneOf(deref(is.AgentState), agentWorking, agentQuiet) {
		is.AgentState = nil
	}
	return is
}

const issueColumns = `i.id, i.project_id, i.number, p.key || '-' || i.number AS key, i.type_id, ` + parentColumn + ` AS parent_id, i.status_id, i.sprint_id, i.repo_id, i.repo_none, i.plan_person, i.title,
	i.priority, i.assignee_id, i.reporter_id, i.estimate, i.start_date, i.due_date, i.recurrence, i.recurrence_day, i.agent_state, i.agent_state_at, i.agent_seen_at, i.claimed_at, i.claimed_key_id, i.created_by_job_id,
	EXISTS (SELECT 1 FROM statuses w WHERE w.id = i.status_id AND w.waits_for_person) AS status_waits,
	CASE WHEN i.agent_state = 'waiting' THEN (SELECT x.kind FROM questions x WHERE x.issue_id = i.id AND x.state = 'open' AND x.holds) END AS open_question, i.rank, i.revision,
	i.resolved_at, i.archived_at, i.deleted_at, i.created_at, i.updated_at, i.checklist_total, i.checklist_done, i.standard_missing,
	` + partColumns + `,
	(SELECT u.state FROM issue_urls u WHERE u.issue_id = i.id AND u.kind = 'pull_request' ORDER BY u.id DESC LIMIT 1) AS pull_request_state,
	(SELECT gc.build_state FROM issue_urls u LEFT JOIN git_changes gc ON gc.id = u.change_id AND gc.state IN ('open', 'draft')
		AND EXISTS (SELECT 1 FROM project_repos pr WHERE pr.repo_id = gc.repo_id AND pr.project_id = i.project_id AND pr.enabled)
		WHERE u.issue_id = i.id AND u.kind = 'pull_request' ORDER BY u.id DESC LIMIT 1) AS build_state,
	(SELECT COUNT(*) FROM comments c WHERE c.issue_id = i.id AND c.body <> '') AS comment_count,
	(SELECT COUNT(*) FROM issues c WHERE c.parent_id = i.id AND c.deleted_at IS NULL) AS child_count,
	(SELECT COUNT(c.resolved_at) FROM issues c WHERE c.parent_id = i.id AND c.deleted_at IS NULL) AS child_done_count,
	-- Candidate flag only: checkBlocked (in forCaller) applies holdingBlockerSQL and visibility.
	EXISTS (SELECT 1 FROM issue_links l JOIN issues b ON b.id = l.source_id
		WHERE l.target_id = i.id AND l.kind = 'blocks' AND b.resolved_at IS NULL AND b.deleted_at IS NULL) AS blocked`

// selectIssues runs rest after "FROM issues i JOIN projects p", for an answer. It does not
// check access. Before an answer, forCaller has to look at the result.
func selectIssues(ctx context.Context, q *store.Q, rest string, args ...any) ([]Issue, error) {
	out := []Issue{}
	err := q.Select(ctx, &out, `SELECT `+issueColumns+` FROM issues i JOIN projects p ON p.id = i.project_id `+rest, args...)
	for i := range out {
		out[i].decode()
		out[i] = out[i].shown()
	}
	return out, err
}

func (is *Issue) decode() {
	is.LabelIDs = []string{}
	if is.LabelsRaw != "" {
		is.LabelIDs = strings.Split(is.LabelsRaw, ",")
		slices.Sort(is.LabelIDs)
	}
	is.Fields = fromJSON[map[string]any]("{" + is.FieldsRaw + "}")
}

// checkBlocked clears Blocked on issues that are only blocked by issues the
// caller cannot read.
func (s *Service) checkBlocked(ctx context.Context, q *store.Q, a Actor, issues []Issue) error {
	var ids []string
	for _, is := range issues {
		if is.Blocked {
			ids = append(ids, is.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	f := filter{args: []any{a.UserID}}
	f.in("l.target_id", ids)
	f.add("l.kind = 'blocks' AND i.resolved_at IS NULL AND i.deleted_at IS NULL AND " + holdingBlockerSQL("i.id"))
	f.add(levelSQL + " > 0")
	if a.limited() {
		f.in("p.id", a.Projects)
	}
	var blocked []string
	if err := q.Select(ctx, &blocked, `SELECT DISTINCT l.target_id FROM issue_links l JOIN issues i ON i.id = l.source_id
		JOIN projects p ON p.id = i.project_id `+projectJoins+` WHERE `+f.String(), f.args...); err != nil {
		return err
	}
	known := map[string]bool{}
	for _, id := range blocked {
		known[id] = true
	}
	for i := range issues {
		issues[i].Blocked = known[issues[i].ID]
	}
	return nil
}

// shownIssue loads an issue as the answer to a caller who may read it.
func (s *Service) shownIssue(ctx context.Context, q *store.Q, a Actor, id string) (Issue, error) {
	is, err := loadIssue(ctx, q, id)
	if err != nil {
		return is, err
	}
	one := []Issue{is.shown()}
	err = s.forCaller(ctx, q, a, one)
	return one[0], err
}

// loadIssue loads one issue with its description, without checking access.
func loadIssue(ctx context.Context, q *store.Q, id string) (Issue, error) {
	var is Issue
	err := q.Get(ctx, &is, `SELECT `+issueColumns+`, i.description, i.imported_name,
		COALESCE((SELECT j.branch FROM agent_jobs j WHERE j.issue_id = i.id AND j.branch <> '' ORDER BY j.id DESC LIMIT 1), '') AS active_branch
		FROM issues i JOIN projects p ON p.id = i.project_id WHERE i.id = ?`, id)
	is.decode()
	return is, orNotFound(err)
}

// visibleIssues loads the given issues that the caller can read. Issues in the
// trash are left out.
func (s *Service) visibleIssues(ctx context.Context, q *store.Q, a Actor, ids []string) ([]Issue, error) {
	if len(ids) == 0 {
		return []Issue{}, nil
	}
	f := filter{args: []any{a.UserID}}
	f.in("i.id", ids)
	f.add("i.deleted_at IS NULL")
	f.add(levelSQL + " > 0")
	if a.limited() {
		f.in("p.id", a.Projects)
	}
	if err := s.outsideIssueFilter(ctx, q, a, &f, "i.id"); err != nil {
		return nil, err
	}
	out, err := selectIssues(ctx, q, projectJoins+` WHERE `+f.String()+` ORDER BY i.rank, i.id`, f.args...)
	if err != nil {
		return nil, err
	}
	return out, s.forCaller(ctx, q, a, out)
}

// splitKey reads NOVA-12. ok is false for anything else, such as an ID.
func splitKey(ref string) (project string, number int64, ok bool) {
	project, digits, found := strings.Cut(strings.ToUpper(strings.TrimSpace(ref)), "-")
	if !found || !keyRe.MatchString(project) {
		return "", 0, false
	}
	number, err := strconv.ParseInt(digits, 10, 64)
	return project, number, err == nil && number > 0
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// parseSearchKey reads NOVA-12, 12 or #12 for search without widening splitKey,
// which also reads references in git, wiki and transfer code.
func parseSearchKey(ref string) (project string, number int64, ok bool) {
	trimmed := strings.TrimSpace(ref)
	if project, number, ok := splitKey(trimmed); ok {
		return project, number, true
	}
	digits := strings.TrimPrefix(trimmed, "#")
	if !isDigits(digits) {
		return "", 0, false
	}
	number, err := strconv.ParseInt(digits, 10, 64)
	if err != nil || number <= 0 {
		return "", 0, false
	}
	return "", number, true
}

// numberPrefixRanges returns inclusive ranges of positive int64 values strictly
// longer than n whose decimal digits start with n (for 21: 210..219, 2100..2199, ...).
func numberPrefixRanges(n int64) [][2]int64 {
	if n <= 0 {
		return nil
	}
	var ranges [][2]int64
	lo, hi := n, n
	for lo <= math.MaxInt64/10 {
		lo *= 10
		if hi > (math.MaxInt64-9)/10 {
			hi = math.MaxInt64
		} else {
			hi = hi*10 + 9
		}
		ranges = append(ranges, [2]int64{lo, hi})
	}
	return ranges
}

// issueID turns an ID or key into an ID. Keys are looked up in one workspace,
// or without workspaceID in the one the caller named, or else in all of theirs.
// Former keys of moved issues and renamed projects work too.
func (s *Service) issueID(ctx context.Context, q *store.Q, a Actor, workspaceID, ref string) (string, error) {
	if a.UserID == "" {
		return "", errSignIn
	}
	key, number, ok := splitKey(ref)
	if !ok {
		return ref, nil
	}
	f := filter{args: []any{a.UserID}}
	f.add(levelSQL + " > 0")
	f.add("p.key = ? OR p.id IN (SELECT k.project_id FROM project_keys k WHERE k.workspace_id = p.workspace_id AND k.key = ?)", key, key)
	if workspaceID = firstNonEmpty(workspaceID, a.WorkspaceID); workspaceID != "" {
		f.add("p.workspace_id = ?", workspaceID)
	}
	if a.limited() {
		f.in("p.id", a.Projects)
	}
	var projects []string
	if err := q.Select(ctx, &projects, `SELECT p.id FROM projects p `+projectJoins+` WHERE `+f.String(), f.args...); err != nil {
		return "", err
	}
	var found []string
	for _, p := range projects {
		var here []string
		if err := q.Select(ctx, &here, `SELECT id FROM issues WHERE project_id = ? AND number = ?
			UNION SELECT issue_id FROM issue_keys WHERE project_id = ? AND number = ?`, p, number, p, number); err != nil {
			return "", err
		}
		found = append(found, here...)
	}
	if len(found) > 1 {
		// An issue may have moved on to a project the caller cannot see.
		seen, err := s.readableIssues(ctx, q, a, found)
		if err != nil {
			return "", err
		}
		found = seen
	}
	switch len(found) {
	case 0:
		return "", errNotFound
	case 1:
		return found[0], nil
	}
	return "", fail(409, "ambiguous", "Several of your workspaces have an issue "+QuoteName(strings.ToUpper(strings.TrimSpace(ref)))+". Add workspace_id or use its ID")
}

// readableIssues returns those of the IDs that the caller can read.
func (s *Service) readableIssues(ctx context.Context, q *store.Q, a Actor, ids []string) ([]string, error) {
	f := filter{args: []any{a.UserID}}
	f.in("i.id", ids)
	f.add(levelSQL + " > 0")
	if a.limited() {
		f.in("p.id", a.Projects)
	}
	if err := s.outsideIssueFilter(ctx, q, a, &f, "i.id"); err != nil {
		return nil, err
	}
	var out []string
	err := q.Select(ctx, &out, `SELECT i.id FROM issues i JOIN projects p ON p.id = i.project_id `+projectJoins+` WHERE `+f.String()+` ORDER BY i.id`, f.args...)
	return out, err
}

// IssueKeys returns the current key for each readable, non-trashed issue in ids.
func (s *Service) IssueKeys(ctx context.Context, a Actor, ids []string) (map[string]string, error) {
	out := map[string]string{}
	if len(ids) == 0 {
		return out, nil
	}
	q := s.DB.Q()
	f := filter{args: []any{a.UserID}}
	f.in("i.id", ids)
	f.add("i.deleted_at IS NULL")
	f.add(levelSQL + " > 0")
	if a.limited() {
		f.in("p.id", a.Projects)
	}
	if err := s.outsideIssueFilter(ctx, q, a, &f, "i.id"); err != nil {
		return nil, err
	}
	var rows []struct {
		ID  string `db:"id"`
		Key string `db:"key"`
	}
	if err := q.Select(ctx, &rows, `SELECT i.id, p.key || '-' || i.number AS key
		FROM issues i JOIN projects p ON p.id = i.project_id `+projectJoins+` WHERE `+f.String(), f.args...); err != nil {
		return nil, err
	}
	for _, r := range rows {
		out[r.ID] = r.Key
	}
	return out, nil
}

// anyIssue loads an issue by ID or key, also from the trash. With canWrite an agent that was
// stopped on it is refused, so whatever changes an issue has to come through here.
func (s *Service) anyIssue(ctx context.Context, q *store.Q, a Actor, ref string, need level) (Issue, projectAccess, error) {
	id, err := s.issueID(ctx, q, a, "", ref)
	if err != nil {
		return Issue{}, projectAccess{}, err
	}
	projectID, err := projectOf(ctx, q, "issues", id)
	if err != nil {
		return Issue{}, projectAccess{}, err
	}
	acc, err := s.project(ctx, q, a, projectID, need)
	if !errors.Is(err, errNotFound) {
		// Also when it can be seen, but not changed.
		looksAt(ctx, acc.Project.WorkspaceID, projectID, id, "")
	}
	if err != nil {
		return Issue{}, projectAccess{}, err
	}
	if err := s.checkOutsideIssue(ctx, q, a, id); err != nil {
		return Issue{}, projectAccess{}, err
	}
	if need > canRead {
		if err := q.Share(ctx, "workspaces", acc.Project.WorkspaceID); err != nil {
			return Issue{}, projectAccess{}, err
		}
		if err := q.Lock(ctx, "issues", id); err != nil {
			return Issue{}, projectAccess{}, err
		}
	}
	is, err := loadIssue(ctx, q, id)
	if err == nil && is.ProjectID != projectID {
		// It moved after the check, and the caller may not reach its new project.
		err = errStale
	}
	if err == nil && need > canRead {
		err = is.heldBack(ctx, q, a)
	}
	return is, acc, err
}

// issue loads an issue by ID or key and checks access. With canWrite the row is
// locked until the transaction ends, and issues in the trash are refused.
func (s *Service) issue(ctx context.Context, q *store.Q, a Actor, ref string, need level) (Issue, projectAccess, error) {
	is, acc, err := s.anyIssue(ctx, q, a, ref, need)
	if err == nil && need > canRead && is.DeletedAt != nil {
		err = fail(409, "deleted", "The issue is in the trash. Restore it first")
	}
	return is, acc, err
}

func (s *Service) Issue(ctx context.Context, a Actor, ref string) (IssueDetail, error) {
	q := s.DB.Q()
	is, acc, err := s.issue(ctx, q, a, ref, canRead)
	if err != nil {
		return IssueDetail{}, err
	}
	d := IssueDetail{Description: is.Description, ImportedName: is.Imported, ReleaseIDs: []string{}, Code: []IssueCode{}}
	if d.URLs, err = issueURLs(ctx, q, is.ID); err != nil {
		return d, err
	}
	if d.Code, err = changesOf(ctx, q, is.ID); err != nil {
		return d, err
	}
	if err := markPullTitles(ctx, q, d.URLs, d.Code); err != nil {
		return d, err
	}
	if d.Outside, err = fromOutside(ctx, q, is.ID); err != nil {
		return d, err
	}
	if d.GitHub, err = issueGitHub(ctx, q, is.ID, a.Person() == nil && acc.Level >= canWrite); err != nil {
		return d, err
	}
	if !a.outsideConfined() {
		if d.Report, err = issueReport(ctx, q, is.ID); err != nil {
			return d, err
		}
	}
	if err := q.Select(ctx, &d.ReleaseIDs, `SELECT release_id FROM issue_releases WHERE issue_id = ? AND kind = 'fixes' ORDER BY release_id`, is.ID); err != nil {
		return d, err
	}
	if d.Links, err = s.issueLinks(ctx, q, a, is.ID); err != nil {
		return d, err
	}
	// The issue itself, its parent and its children are one project.
	var familyFilter filter
	familyFilter.add("i.id IN (?, ?) OR (i.parent_id = ? AND i.deleted_at IS NULL)", is.ID, deref(is.ParentID), is.ID)
	if err := s.outsideIssueFilter(ctx, q, a, &familyFilter, "i.id"); err != nil {
		return d, err
	}
	family, err := selectIssues(ctx, q, `WHERE `+familyFilter.String()+` ORDER BY i.rank, i.id`, familyFilter.args...)
	if err != nil {
		return d, err
	}
	if err := s.forCaller(ctx, q, a, family); err != nil {
		return d, err
	}
	d.Children = []Issue{}
	for _, one := range family {
		switch {
		case one.ID == is.ID:
			d.Issue = one
		case one.ID != deref(is.ParentID):
			d.Children = append(d.Children, one)
		case one.DeletedAt == nil:
			d.Parent = &one
		}
	}
	if d.Pages, err = s.issuePages(ctx, q, a, is.ID); err != nil {
		return d, err
	}
	if d.Files, err = filesOf(ctx, q, "issue_id", is.ID); err != nil {
		return d, err
	}
	var row struct {
		Watching  bool  `db:"watching"`
		Seconds   int64 `db:"seconds"`
		Handovers int   `db:"handovers"`
		Runs      int   `db:"runs"`
	}
	if err := q.Get(ctx, &row, `SELECT EXISTS (SELECT 1 FROM watchers WHERE issue_id = ? AND user_id = ?) AS watching,
		(SELECT COALESCE(SUM(seconds), 0) FROM time_entries WHERE issue_id = ?) AS seconds,
		(SELECT COUNT(*) FROM handovers WHERE issue_id = ?) AS handovers,
		(SELECT COUNT(*) FROM agent_runs WHERE issue_id = ?) AS runs`, is.ID, a.UserID, is.ID, is.ID, is.ID); err != nil {
		return d, err
	}
	d.Watching, d.SecondsSpent, d.HandoverCount, d.RunCount = row.Watching, row.Seconds, row.Handovers, row.Runs
	if d.HandoverCount > 0 {
		var newest Handover
		if err := q.Get(ctx, &newest, `SELECT `+handoverColumns+` FROM handovers WHERE issue_id = ? ORDER BY id DESC LIMIT 1`, is.ID); err != nil {
			return d, err
		}
		d.Handover = &newest
	}
	questions, err := selectQuestions(ctx, q, `WHERE issue_id = ? AND `+nonPersonReportQuestionWhereSQL("questions")+` ORDER BY CASE WHEN state = 'open' AND holds THEN 0 WHEN state = 'open' THEN 1 ELSE 2 END, id DESC LIMIT 1`, is.ID)
	if err != nil {
		return d, err
	}
	if len(questions) > 0 {
		d.Question = &questions[0]
	}
	plans, err := selectQuestions(ctx, q, `WHERE issue_id = ? AND kind = 'plan' AND state IN ('open', 'answered') ORDER BY id DESC LIMIT 1`, is.ID)
	if err != nil {
		return d, err
	}
	if len(plans) > 0 {
		d.Plan = &plans[0]
	}
	if err := s.attachQuestionDelivery(ctx, q, []*Question{d.Question, d.Plan}); err != nil {
		return d, err
	}
	if d.Run, err = openRun(ctx, q, is.ID); err != nil {
		return d, err
	}
	if d.Stop, err = stopOf(ctx, q, d.Issue); err != nil {
		return d, err
	}
	if d.Job, err = latestIssueJob(ctx, q, is.ID, a.UserID, s.clock().UnixMilli()); err != nil {
		return d, err
	}
	if d.Review, err = s.latestIssueReview(ctx, q, acc.Project, is.ID); err != nil {
		return d, err
	}
	// File names and checks can come from a private repository, so readers of a public project
	// do not get them, nor does a job that may not see the other issues.
	if acc.Level >= canWrite && !a.outsideConfined() {
		if d.PathOverlaps, err = issuePathOverlaps(ctx, q, acc.Project, is.ID); err != nil {
			return d, err
		}
	}
	if err := q.Get(ctx, &d.DefaultRedChecks, `SELECT ap.default_red_checks FROM agent_pulls ap
		JOIN git_changes gc ON gc.repo_id = ap.repo_id AND gc.number = ap.pr_number
		WHERE ap.issue_id = ? AND gc.state IN ('open', 'draft') AND ap.default_red_checks <> ''
		ORDER BY gc.changed_at DESC, ap.pr_number DESC LIMIT 1`, is.ID); err != nil && !store.NotFound(err) {
		return d, err
	}
	if d.MergeHold, err = loadIssueMergeHold(ctx, q, is.ID); err != nil {
		return d, err
	}
	if d.Error, err = latestIssueError(ctx, q, is.ID); err != nil {
		return d, err
	}
	d.SecondsTaken, err = secondsTaken(ctx, q, d.Issue)
	if err != nil {
		return d, err
	}
	d.AssignedBy, err = assignedBy(ctx, q, a, d.Issue)
	return d, err
}

// ProjectLink is a link between two issues of one project, as it is stored.
type ProjectLink struct {
	ID       string `db:"id" json:"id"`
	Kind     string `db:"kind" json:"kind" enum:"blocks,relates,duplicates"`
	SourceID string `db:"source_id" json:"source_id" doc:"The issue that blocks or duplicates the other"`
	TargetID string `db:"target_id" json:"target_id"`
}

// ProjectLinks lists the links whose two issues are both in the project.
func (s *Service) ProjectLinks(ctx context.Context, a Actor, projectID string) ([]ProjectLink, error) {
	q := s.DB.Q()
	if _, err := s.project(ctx, q, a, projectID, canRead); err != nil {
		return nil, err
	}
	var pf filter
	pf.add("b.project_id = ? AND i.project_id = ? AND b.deleted_at IS NULL AND i.deleted_at IS NULL", projectID, projectID)
	if err := s.outsideIssueFilter(ctx, q, a, &pf, "b.id"); err != nil {
		return nil, err
	}
	if err := s.outsideIssueFilter(ctx, q, a, &pf, "i.id"); err != nil {
		return nil, err
	}
	out := []ProjectLink{}
	err := q.Select(ctx, &out, `SELECT l.id, l.kind, l.source_id, l.target_id FROM issue_links l
		JOIN issues b ON b.id = l.source_id JOIN issues i ON i.id = l.target_id
		WHERE `+pf.String()+` ORDER BY l.id`, pf.args...)
	return out, err
}

// issueLinks lists links in both directions. Links to issues the caller cannot
// see are left out.
func (s *Service) issueLinks(ctx context.Context, q *store.Q, a Actor, issueID string) ([]IssueLink, error) {
	var rows []struct {
		ID     string `db:"id"`
		Source string `db:"source_id"`
		Target string `db:"target_id"`
		Kind   string `db:"kind"`
	}
	if err := q.Select(ctx, &rows, `SELECT id, source_id, target_id, kind FROM issue_links WHERE source_id = ? OR target_id = ? ORDER BY id`, issueID, issueID); err != nil {
		return nil, err
	}
	var ids []string
	for _, r := range rows {
		if r.Source == issueID {
			ids = append(ids, r.Target)
		} else {
			ids = append(ids, r.Source)
		}
	}
	issues, err := s.visibleIssues(ctx, q, a, ids)
	if err != nil {
		return nil, err
	}
	out := []IssueLink{}
	for n, r := range rows {
		i := slices.IndexFunc(issues, func(is Issue) bool { return is.ID == ids[n] })
		if i < 0 {
			continue
		}
		kind := r.Kind
		if r.Source != issueID {
			switch kind {
			case "blocks":
				kind = "blocked_by"
			case "duplicates":
				kind = "duplicated_by"
			}
		}
		out = append(out, IssueLink{ID: r.ID, Kind: kind, Issue: issues[i]})
	}
	return out, nil
}

// List

// IssueFilter selects issues. Values within one field are alternatives, and
// all fields must match. A leading ! turns the values of one field around.
type IssueFilter struct {
	ProjectID     []string `query:"project_id"`
	Key           []string `query:"key" maxItems:"100" doc:"Current or former keys. Finds archived issues too"`
	Q             string   `query:"q" doc:"Words from the title or description, or a key"`
	StatusID      []string `query:"status_id" doc:"A leading ! excludes the values, here and in the other lists of values"`
	Category      []string `query:"category" doc:"backlog, todo, in_progress or done"`
	TypeID        []string `query:"type_id"`
	Priority      []string `query:"priority" doc:"none, low, medium, high or urgent"`
	AssigneeID    []string `query:"assignee_id" doc:"User IDs, none or me"`
	LabelID       []string `query:"label_id"`
	SprintID      []string `query:"sprint_id" doc:"Sprint IDs, none or active"`
	ParentID      []string `query:"parent_id" doc:"Issue IDs or none"`
	ReleaseID     []string `query:"release_id" doc:"Release IDs or none"`
	DueFrom       string   `query:"due_from"`
	DueTo         string   `query:"due_to"`
	DueDate       string   `query:"due_date" enum:"none,any" doc:"Without or with a due date"`
	StartFrom     string   `query:"start_from"`
	StartTo       string   `query:"start_to"`
	StartDate     string   `query:"start_date" enum:"none,any" doc:"Without or with a start date"`
	Standard      string   `query:"standard" enum:"incomplete,complete"`
	Ready         bool     `query:"ready" doc:"Only issues that somebody can take now: planned, not blocked, without an assignee, complete, no epic, and not in a status that waits for a person"`
	Blocked       string   `query:"blocked" enum:"true,false" doc:"Whether an unresolved blocker the caller can read still holds it (no pull request yet, open/draft PR, or merged PR not yet in the default branch)"`
	AgentState    []string `query:"agent_state" doc:"needs_approval, queued, working, not_started, quiet, waiting, stopped or none"`
	UpdatedSince  int64    `query:"updated_since" doc:"Issues whose own fields changed at or after this Unix ms time"`
	ActivitySince int64    `query:"activity_since" doc:"Issues updated or with recorded activity (comments, agent messages, questions, handovers, reviews, links, files) at or after this Unix ms time"`
	CreatedFrom   string   `query:"created_from" doc:"A day, in the time zone of the caller"`
	CreatedTo     string   `query:"created_to" doc:"That day included"`
	FinishedFrom  string   `query:"finished_from"`
	FinishedTo    string   `query:"finished_to"`
	ReporterID    []string `query:"reporter_id" doc:"User IDs, none or me"`
	Archived      bool     `query:"archived" doc:"Only archived issues"`
	Deleted       bool     `query:"deleted" doc:"Only issues in the trash"`
	Sort          string   `query:"sort" enum:"rank,created,updated,due,priority,title,number"`
	Order         string   `query:"order" enum:"asc,desc"`
	Limit         int      `query:"limit" minimum:"0" maximum:"5000" doc:"200 when not given"`
	Offset        int      `query:"offset" minimum:"0"`

	// Fields holds the values of field.FIELD_ID by the ID, as they were sent,
	// and the others those of field_from, field_to and field_empty.
	Fields     map[string]string
	FieldFrom  map[string]string
	FieldTo    map[string]string
	FieldEmpty map[string]string
}

type IssueList struct {
	Items []Issue `json:"items"`
	Total int     `json:"total"`
}

const urgency = "CASE i.priority WHEN 'urgent' THEN 4 WHEN 'high' THEN 3 WHEN 'medium' THEN 2 WHEN 'low' THEN 1 ELSE 0 END"

// issueOrder returns the ORDER BY of a list. Issues without a due date come
// last in both directions.
func issueOrder(sort, order string) (string, error) {
	const place = "p.rank, p.id, i.rank, i.id"
	if order != "" && !oneOf(order, "asc", "desc") {
		return "", invalid("Unknown order")
	}
	by := ""
	switch firstNonEmpty(sort, "rank") {
	case "rank":
		if order == "desc" {
			return "p.rank DESC, p.id DESC, i.rank DESC, i.id DESC", nil
		}
		return place, nil
	case "created":
		by, order = "i.created_at", firstNonEmpty(order, "desc")
	case "updated":
		by, order = "i.updated_at", firstNonEmpty(order, "desc")
	case "due":
		by = "CASE WHEN i.due_date IS NULL THEN 1 ELSE 0 END, i.due_date"
	case "priority":
		by = urgency
		order = firstNonEmpty(order, "desc")
	case "title":
		by = "(SELECT d.title FROM search_documents d WHERE d.kind = 'issue' AND d.id = i.id)"
	case "number":
		by = "i.number"
	default:
		return "", invalid("Unknown sort order")
	}
	return by + " " + strings.ToUpper(firstNonEmpty(order, "asc")) + ", " + place, nil
}

// choice adds a filter with several values. build adds one condition for each
// alternative. With a leading ! the filter matches everything else, also what
// has no value at all.
func (f *filter) choice(values []string, build func(alt *filter, values []string) error) error {
	if len(values) == 0 {
		return nil
	}
	first, not := strings.CutPrefix(values[0], "!")
	var alt filter
	if err := build(&alt, append([]string{first}, values[1:]...)); err != nil {
		return err
	}
	sql := strings.Join(alt.parts, " OR ")
	if not {
		sql = "NOT COALESCE((" + sql + "), FALSE)"
	}
	f.add(sql, alt.args...)
	return nil
}

// column returns a build function for choice where "none" means no value.
func column(name string, none bool) func(alt *filter, values []string) error {
	return func(alt *filter, values []string) error {
		if none && slices.Contains(values, "none") {
			alt.add("(" + name + ") IS NULL")
			values = slices.DeleteFunc(slices.Clone(values), func(v string) bool { return v == "none" })
		}
		if len(values) > 0 {
			alt.in("("+name+")", values)
		}
		return nil
	}
}

// inTable returns a build function for issues that a table names with one of
// the values.
func inTable(table, name string) func(alt *filter, values []string) error {
	return func(alt *filter, values []string) error {
		var c filter
		c.in(name, values)
		alt.add("i.id IN (SELECT issue_id FROM "+table+" WHERE "+c.String()+")", c.args...)
		return nil
	}
}

// known refuses values that are not in the list, and then compares name.
func known(what, name string, allowed ...string) func(alt *filter, values []string) error {
	return func(alt *filter, values []string) error {
		for _, v := range values {
			if !oneOf(v, allowed...) {
				return invalid("Unknown " + what + " " + QuoteName(v))
			}
		}
		alt.in(name, values)
		return nil
	}
}

// conditions adds what in asks for, except the project and the trash.
func (in IssueFilter) conditions(ctx context.Context, q *store.Q, a Actor, f *filter, visible []string) error {
	person := func(name string) func(alt *filter, values []string) error {
		return func(alt *filter, values []string) error {
			for i, id := range values {
				if id == "me" {
					values[i] = a.UserID
				}
			}
			return column(name, true)(alt, values)
		}
	}
	for _, c := range []struct {
		values []string
		build  func(alt *filter, values []string) error
	}{
		{in.StatusID, column("i.status_id", false)},
		{in.Category, known("category", "(SELECT st.category FROM statuses st WHERE st.id = i.status_id)", "backlog", "todo", "in_progress", "done")},
		{in.TypeID, column("i.type_id", false)},
		{in.Priority, known("priority", "i.priority", "none", "low", "medium", "high", "urgent")},
		{in.AssigneeID, person("i.assignee_id")},
		{in.ReporterID, person("i.reporter_id")},
		{in.LabelID, inTable("issue_labels", "label_id")},
		{in.SprintID, func(alt *filter, values []string) error {
			if slices.Contains(values, "active") {
				alt.add("i.sprint_id IN (SELECT id FROM sprints WHERE state = 'active')")
				values = slices.DeleteFunc(values, func(v string) bool { return v == "active" })
			}
			if len(values) == 0 {
				return nil
			}
			return column("i.sprint_id", true)(alt, values)
		}},
		{in.ParentID, column(parentColumn, true)},
		{in.ReleaseID, func(alt *filter, values []string) error {
			if slices.Contains(values, "none") {
				alt.add("NOT EXISTS (SELECT 1 FROM issue_releases ir WHERE ir.issue_id = i.id)")
				values = slices.DeleteFunc(slices.Clone(values), func(v string) bool { return v == "none" })
			}
			if len(values) == 0 {
				return nil
			}
			return inTable("issue_releases", "release_id")(alt, values)
		}},
		{in.AgentState, func(alt *filter, values []string) error {
			if slices.Contains(values, "none") {
				alt.add("i.agent_state IS NULL OR " + agentRests)
				values = slices.DeleteFunc(slices.Clone(values), func(v string) bool { return v == "none" })
			}
			if len(values) == 0 {
				return nil
			}
			return known("state of an agent", "CASE WHEN "+agentRests+" THEN NULL ELSE i.agent_state END", agentStates...)(alt, values)
		}},
	} {
		if err := f.choice(c.values, c.build); err != nil {
			return err
		}
	}
	if err := in.fieldConditions(ctx, q, a, f, visible); err != nil {
		return err
	}
	for _, d := range []struct{ name, column, op, value string }{
		{"due_from", "i.due_date", ">=", in.DueFrom}, {"due_to", "i.due_date", "<=", in.DueTo},
		{"start_from", "i.start_date", ">=", in.StartFrom}, {"start_to", "i.start_date", "<=", in.StartTo},
	} {
		if d.value != "" {
			if err := date(d.name, d.value); err != nil {
				return err
			}
			f.add(d.column+" "+d.op+" ?", d.value)
		}
	}
	if err := in.momentConditions(ctx, q, a, f); err != nil {
		return err
	}
	for _, p := range []struct{ name, column, value, empty, filled string }{
		{"due_date", "i.due_date", in.DueDate, "none", "any"},
		{"start_date", "i.start_date", in.StartDate, "none", "any"},
		{"standard", "i.standard_missing", in.Standard, "complete", "incomplete"},
	} {
		switch p.value {
		case "":
		case p.empty:
			f.add(p.column + " IS NULL")
		case p.filled:
			f.add(p.column + " IS NOT NULL")
		default:
			return invalid("Unknown " + p.name + " " + QuoteName(p.value))
		}
	}
	if in.Ready {
		f.ready(visible)
		if a.Kind == "agent" {
			f.add(notOutside)
		}
	}
	switch in.Blocked {
	case "":
	case "true", "false":
		f.blocked(in.Blocked == "true", visible)
	default:
		return invalid("blocked is true or false")
	}
	if in.UpdatedSince > 0 {
		f.add("i.updated_at >= ?", in.UpdatedSince)
	}
	f.activitySince(in.ActivitySince, in.ProjectID, visible)
	return nil
}

// activitySince matches issues updated or with recorded issue events at or
// after since. Driving from indexed project ranges on issues and events keeps
// recent catch-up queries fast on large projects.
func (f *filter) activitySince(since int64, projectIDs, visible []string) {
	if since <= 0 {
		return
	}
	if len(visible) == 0 {
		f.add("1 = 0")
		return
	}
	projects := visible
	if len(projectIDs) > 0 && !strings.HasPrefix(projectIDs[0], "!") {
		projects = projectIDs
	}
	var iss, ev filter
	iss.in("i2.project_id", projects)
	iss.add("i2.updated_at >= ?", since)
	ev.in("ev.project_id", projects)
	ev.add("ev.issue_id IS NOT NULL AND ev.created_at >= ?", since)
	f.add("i.id IN (SELECT i2.id FROM issues i2 WHERE "+iss.String()+
		" UNION SELECT ev.issue_id FROM events ev WHERE "+ev.String()+")",
		slices.Concat(iss.args, ev.args)...)
}

// momentConditions adds the filters on days for what is stored as a moment. A day is the
// one of the caller, and both ends are included.
func (in IssueFilter) momentConditions(ctx context.Context, q *store.Q, a Actor, f *filter) error {
	var zone *time.Location
	for _, d := range []struct {
		name, value, condition string
		// limit is the first moment inside, or the first one after the day.
		limit func(day string, zone *time.Location) (time.Time, error)
	}{
		{"created_from", in.CreatedFrom, "i.created_at >= ?", startOf}, {"created_to", in.CreatedTo, "i.created_at < ?", endOf},
		{"finished_from", in.FinishedFrom, "i.resolved_at >= ?", startOf}, {"finished_to", in.FinishedTo, "i.resolved_at < ?", endOf},
	} {
		if d.value == "" {
			continue
		}
		if err := date(d.name, d.value); err != nil {
			return err
		}
		if zone == nil {
			name, err := zoneOf(ctx, q, a)
			if err != nil {
				return err
			}
			zone = location(name)
		}
		at, err := d.limit(d.value, zone)
		if err != nil {
			return err
		}
		f.add(d.condition, at.UnixMilli())
	}
	return nil
}

// ready leaves the issues that somebody can take now. An epic is a goal with
// tasks below it, so nobody takes it as work, and one that waits for a person is
// not for the next agent.
func (f *filter) ready(visible []string) {
	f.add(`i.assignee_id IS NULL AND i.archived_at IS NULL AND i.deleted_at IS NULL`)
	// Where the standard asks for an assignee, only whoever takes it can add that.
	f.add(`i.standard_missing IS NULL OR i.standard_missing = ?`, StandardGaps{{Kind: "field", Name: "assignee_id"}})
	f.add(`EXISTS (SELECT 1 FROM statuses st WHERE st.id = i.status_id AND st.category = 'todo' AND NOT st.waits_for_person)`)
	f.add(`(SELECT ty.level FROM issue_types ty WHERE ty.id = i.type_id) <> 'epic'`)
	f.blocked(false, visible)
}

// blocked compares like checkBlocked: issues in projects that the caller cannot
// see block nothing.
func (f *filter) blocked(want bool, visible []string) {
	var by filter
	by.in("b.project_id", visible)
	not := ""
	if !want {
		not = "NOT "
	}
	// SQLite keeps the order of a CROSS JOIN. With another one it reads all issues of the
	// project for every issue, because it finds them by their project.
	f.add(not+`EXISTS (SELECT 1 FROM issue_links l CROSS JOIN issues b
		WHERE b.id = l.source_id AND l.target_id = i.id AND l.kind = 'blocks' AND b.resolved_at IS NULL AND b.deleted_at IS NULL AND `+by.String()+` AND `+holdingBlockerSQL("b.id")+`)`, by.args...)
}

// fieldConditions adds the filters on custom fields. A field the caller cannot
// see matches nothing, and a field finds only issues of its project.
func (in IssueFilter) fieldConditions(ctx context.Context, q *store.Q, a Actor, f *filter, visible []string) error {
	ids := map[string]bool{}
	for _, m := range []map[string]string{in.Fields, in.FieldFrom, in.FieldTo, in.FieldEmpty} {
		for id := range m {
			ids[id] = true
		}
	}
	for _, id := range slices.Sorted(maps.Keys(ids)) {
		var field CustomField
		err := q.Get(ctx, &field, `SELECT * FROM custom_fields WHERE id = ?`, id)
		if store.NotFound(err) || (err == nil && !slices.Contains(visible, field.ProjectID)) {
			f.add("1 = 0")
			continue
		}
		if err != nil {
			return err
		}
		f.add("i.project_id = ?", field.ProjectID)
		if raw, ok := in.Fields[id]; ok {
			if err := f.choice(splitValues(raw), func(alt *filter, values []string) error {
				if field.Type == "user" {
					for i, v := range values {
						if v == "me" {
							values[i] = a.UserID
						}
					}
				}
				return field.matches(alt, values)
			}); err != nil {
				return err
			}
		}
		if v, ok := in.FieldFrom[id]; ok {
			if err := field.bound(f, ">=", v); err != nil {
				return err
			}
		}
		if v, ok := in.FieldTo[id]; ok {
			if err := field.bound(f, "<=", v); err != nil {
				return err
			}
		}
		if v, ok := in.FieldEmpty[id]; ok {
			const filled = "(SELECT v.issue_id FROM custom_field_values v WHERE v.field_id = ?)"
			switch v {
			case "true":
				f.add("i.id NOT IN "+filled, field.ID)
			case "false":
				f.add("i.id IN "+filled, field.ID)
			default:
				return invalid("field_empty is true or false")
			}
		}
	}
	return nil
}

// bound adds one end of a range, the end included.
func (f *CustomField) bound(to *filter, op, value string) error {
	column, arg := "v.value", any(nil)
	args := []any{f.ID}
	switch f.Type {
	case "number":
		n, err := f.number(value)
		if err != nil {
			return err
		}
		// Only values of this field are certain to be numbers, and PostgreSQL
		// keeps no order between the conditions.
		column, arg = "CASE WHEN v.field_id = ? THEN CAST(v.value AS DOUBLE PRECISION) END", n
		args = append(args, f.ID)
	case "date":
		if err := date(f.Name, value); err != nil {
			return err
		}
		arg = toJSON(value)
	default:
		return invalid(QuoteName(f.Name) + " has no range")
	}
	to.add("i.id IN (SELECT v.issue_id FROM custom_field_values v WHERE v.field_id = ? AND "+column+" "+op+" ?)", append(args, arg)...)
	return nil
}

func (f *CustomField) number(value string) (float64, error) {
	n, err := strconv.ParseFloat(value, 64)
	if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
		return 0, invalid(QuoteName(f.Name) + " is compared with a number")
	}
	return n, nil
}

// splitValues splits at commas, except those written as \,.
func splitValues(raw string) []string {
	var out []string
	var b strings.Builder
	for i := 0; i < len(raw); i++ {
		switch {
		case raw[i] == '\\' && i+1 < len(raw) && raw[i+1] == ',':
			b.WriteByte(',')
			i++
		case raw[i] == ',':
			out = append(out, b.String())
			b.Reset()
		default:
			b.WriteByte(raw[i])
		}
	}
	return append(out, b.String())
}

// likeText keeps the signs of LIKE from matching anything but themselves.
var likeText = strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`)

// matches adds a condition for issues whose value of the field is one of values.
func (f *CustomField) matches(alt *filter, values []string) error {
	var c filter
	missing := false
	for _, v := range values {
		switch f.Type {
		case "number":
			n, err := f.number(v)
			if err != nil {
				return err
			}
			c.add("v.value = ?", toJSON(n))
		case "checkbox":
			if !oneOf(v, "true", "false") {
				return invalid(QuoteName(f.Name) + " is true or false")
			}
			missing = missing || v == "false"
			c.add("v.value = ?", v)
		case "multi_select":
			// Quotes inside an option are escaped, so its JSON text is found
			// only where it is a whole entry of the list.
			c.add("REPLACE(v.value, ?, '') <> v.value", toJSON(v))
		case "text", "url":
			// The stored value is JSON text, so the part is written the same way.
			// Both sides go through LOWER, which the two databases limit differently.
			part := toJSON(v)
			c.add(`LOWER(v.value) LIKE LOWER(?) ESCAPE '\'`, "%"+likeText.Replace(part[1:len(part)-1])+"%")
		default:
			c.add("v.value = ?", toJSON(v))
		}
	}
	alt.add("i.id IN (SELECT v.issue_id FROM custom_field_values v WHERE v.field_id = ? AND ("+strings.Join(c.parts, " OR ")+"))", append([]any{f.ID}, c.args...)...)
	if missing {
		alt.add("i.project_id = ? AND i.id NOT IN (SELECT v.issue_id FROM custom_field_values v WHERE v.field_id = ?)", f.ProjectID, f.ID)
	}
	return nil
}

// issuesByKey finds issues of the given projects by current or former keys.
// Anything that is not a key is left out.
func issuesByKey(ctx context.Context, q *store.Q, projects, keys []string) ([]string, error) {
	numbers := map[string][]any{}
	for _, ref := range keys {
		if key, number, ok := splitKey(ref); ok {
			numbers[key] = append(numbers[key], number)
		}
	}
	if len(numbers) == 0 || len(projects) == 0 {
		return nil, nil
	}
	var current, former filter
	names := slices.Sorted(maps.Keys(numbers))
	current.in("id", projects)
	current.in("key", names)
	former.in("project_id", projects)
	former.in("key", names)
	var found []struct {
		ID  string `db:"id"`
		Key string `db:"key"`
	}
	if err := q.Select(ctx, &found, `SELECT id, key FROM projects WHERE `+current.String()+`
		UNION SELECT project_id, key FROM project_keys WHERE `+former.String(), append(current.args, former.args...)...); err != nil {
		return nil, err
	}
	var out []string
	for _, p := range found {
		n := numbers[p.Key]
		list := strings.TrimSuffix(strings.Repeat("?, ", len(n)), ", ")
		args := append([]any{p.ID}, n...)
		var here []string
		if err := q.Select(ctx, &here, `SELECT id FROM issues WHERE project_id = ? AND number IN (`+list+`)
			UNION SELECT issue_id FROM issue_keys WHERE project_id = ? AND number IN (`+list+`)`, append(args, args...)...); err != nil {
			return nil, err
		}
		out = append(out, here...)
	}
	return out, nil
}

// where returns the conditions on the issues i of the projects p that in asks
// for. visible holds the projects that the caller can see.
func (in IssueFilter) where(ctx context.Context, q *store.Q, a Actor, visible []string) (filter, error) {
	var f filter
	f.in("i.project_id", visible)
	if len(in.ProjectID) > 0 {
		if err := f.choice(in.ProjectID, func(alt *filter, ids []string) error {
			for _, id := range ids {
				if !slices.Contains(visible, id) {
					return errNotFound
				}
			}
			alt.in("i.project_id", ids)
			return nil
		}); err != nil {
			return f, err
		}
	}
	// Archived projects are shown only to those who ask for them.
	if len(in.Key) == 0 && (len(in.ProjectID) == 0 || strings.HasPrefix(in.ProjectID[0], "!")) {
		f.add("p.archived_at IS NULL")
	}
	if len(in.Key) > 0 {
		if len(in.Key) > 100 {
			return f, invalid("Ask for at most 100 keys at once")
		}
		ids, err := issuesByKey(ctx, q, visible, in.Key)
		if err != nil {
			return f, err
		}
		f.in("i.id", ids)
	}
	switch {
	case in.Deleted:
		f.add("i.deleted_at IS NOT NULL")
	case in.Archived:
		f.add("i.deleted_at IS NULL AND i.archived_at IS NOT NULL")
	case len(in.Key) > 0:
		f.add("i.deleted_at IS NULL")
	default:
		f.add("i.deleted_at IS NULL AND i.archived_at IS NULL")
	}
	if in.Q != "" {
		if err := f.search(ctx, q, visible, in.Q); err != nil {
			return f, err
		}
	}
	return f, in.conditions(ctx, q, a, &f, visible)
}

func (s *Service) Issues(ctx context.Context, a Actor, workspaceID string, in IssueFilter) (IssueList, error) {
	out := IssueList{Items: []Issue{}}
	q := s.DB.Q()
	if _, err := s.workspaceRole(ctx, q, a, workspaceID, canRead); err != nil {
		return out, err
	}
	visible, err := s.visibleProjects(ctx, q, a, workspaceID)
	if err != nil {
		return out, err
	}
	order, err := issueOrder(in.Sort, in.Order)
	if err != nil {
		return out, err
	}
	f, err := in.where(ctx, q, a, visible)
	if err != nil {
		return out, err
	}
	if err := s.outsideIssueFilter(ctx, q, a, &f, "i.id"); err != nil {
		return out, err
	}

	if in.Limit <= 0 {
		in.Limit = 200
	}
	in.Limit, in.Offset = min(in.Limit, 5000), max(in.Offset, 0)
	where := "WHERE " + f.String()
	// Which issues are on the page is settled first: SQLite would otherwise work
	// out all columns of every match before it sorts them.
	page := "WHERE i.id IN (SELECT i.id FROM issues i JOIN projects p ON p.id = i.project_id " + where + " ORDER BY " + order + " LIMIT ? OFFSET ?) ORDER BY " + order
	if out.Items, err = selectIssues(ctx, q, page, append(slices.Clone(f.args), in.Limit, in.Offset)...); err != nil {
		return out, err
	}
	if err := s.forCaller(ctx, q, a, out.Items); err != nil {
		return out, err
	}
	out.Total = in.Offset + len(out.Items)
	if len(out.Items) == in.Limit || (len(out.Items) == 0 && in.Offset > 0) {
		err = q.Get(ctx, &out.Total, `SELECT COUNT(*) FROM issues i JOIN projects p ON p.id = i.project_id `+where, f.args...)
	}
	return out, err
}

// issuesByNumber finds issues of the given projects by exact current or former number.
func issuesByNumber(ctx context.Context, q *store.Q, projects []string, number int64) ([]string, error) {
	if len(projects) == 0 {
		return nil, nil
	}
	var current, former filter
	current.in("project_id", projects)
	current.add("number = ?", number)
	former.in("project_id", projects)
	former.add("number = ?", number)
	var out []string
	err := q.Select(ctx, &out, `SELECT id FROM issues WHERE `+current.String()+`
		UNION SELECT issue_id FROM issue_keys WHERE `+former.String(), append(current.args, former.args...)...)
	return out, err
}

// search matches issues by the words of their text, by a current or former key, or by an exact number.
func (f *filter) search(ctx context.Context, q *store.Q, projects []string, input string) error {
	var alt filter
	if join, where, _, arg, ok := q.SearchClause(input); ok {
		alt.add("i.id IN (SELECT d.id FROM search_documents d "+join+" WHERE d.kind = 'issue' AND "+where+")", arg)
	}
	var ids []string
	var err error
	if project, number, ok := parseSearchKey(input); ok {
		if project != "" {
			ids, err = issuesByKey(ctx, q, projects, []string{input})
		} else {
			ids, err = issuesByNumber(ctx, q, projects, number)
		}
		if err != nil {
			return err
		}
	}
	if len(ids) > 0 {
		alt.in("i.id", ids)
	}
	if len(alt.parts) == 0 {
		alt.add("1 = 0")
	}
	f.add(strings.Join(alt.parts, " OR "), alt.args...)
	return nil
}

// Writing

// IssueInput creates or changes an issue. Absent fields stay as they are, and
// "" clears an optional one.
type IssueInput struct {
	Title       *string        `json:"title,omitempty"`
	Description *string        `json:"description,omitempty"`
	FileID      *string        `json:"file_id,omitempty" doc:"Uploaded .md/.markdown/.txt file to use as the description (single create/update only)"`
	TypeID      *string        `json:"type_id,omitempty"`
	StatusID    *string        `json:"status_id,omitempty"`
	Priority    *string        `json:"priority,omitempty" enum:"none,low,medium,high,urgent"`
	AssigneeID  *string        `json:"assignee_id,omitempty"`
	ParentID    *string        `json:"parent_id,omitempty"`
	SprintID    *string        `json:"sprint_id,omitempty"`
	RepoID      *string        `json:"repo_id,omitempty" doc:"Connected repository to use for runner jobs. 'none' disables repository use; empty clears it; managers only"`
	RepoNone    *bool          `json:"repo_none,omitempty" doc:"True when this issue uses no repository (research, wiki, decision); managers only"`
	PlanPerson  *bool          `json:"plan_person,omitempty" doc:"When true, only a person may approve plans for this issue; people only"`
	Estimate    *float64       `json:"estimate,omitempty" doc:"0 clears the estimate"`
	StartDate   *string        `json:"start_date,omitempty"`
	DueDate     *string        `json:"due_date,omitempty"`
	Recurrence  *string        `json:"recurrence,omitempty" doc:"A number and a unit: 1d, 2w, 1m, 1y. Weeks may name days: 1w:mon,thu"`
	LabelIDs    *[]string      `json:"label_ids,omitempty" doc:"Replaces the whole set"`
	AddLabels   *[]string      `json:"add_label_ids,omitempty" doc:"Not together with label_ids"`
	DropLabels  *[]string      `json:"remove_label_ids,omitempty" doc:"Not together with label_ids"`
	Fields      map[string]any `json:"fields,omitempty" doc:"Values by custom field ID"`
	ReleaseIDs  *[]string      `json:"release_ids,omitempty"`
	Archived    *bool          `json:"archived,omitempty"`
	Revision    *int64         `json:"revision,omitempty" doc:"A change of the title or description is refused with 409 when this is not current"`
	PageID      *string        `json:"page_id,omitempty" doc:"On create, the page this issue was made from"`
	Handover    *HandoverInput `json:"handover,omitempty" doc:"Adds a handover note for whoever goes on. Earlier ones stay"`
	// DoneReason goes on without what the standard asks for before done.
	DoneReason *string `json:"done_reason,omitempty" doc:"Why the issue is finished although done_unmet refused it. It is kept in the history. Not with an API key"`
	// FromGitHub is for the reader, whose text is that of GitHub.
	FromGitHub bool `json:"-"`
	// AsDuplicate finishes an issue whose work goes on in another one. What the project
	// asks for before work begins or ends does not stand in the way.
	AsDuplicate bool `json:"-"`
	// TakesBack is for Undo: the issue was like that before, so no rule is asked again and
	// nothing new follows from it.
	TakesBack *takenBack `json:"-"`
	// Parts changes the description of an issue that exists.
	Parts TextChange `json:"-"`
	// FromTemplate is for a new issue that nobody filled in. Like a copy it is never refused
	// for what it lacks: it waits in the backlog, without an agent.
	FromTemplate bool `json:"-"`
}

func issueTitle(v string) (string, error) {
	return line("Title", strings.Join(strings.Fields(v), " "), 1, 300)
}

// editIssue applies the plain fields of in to is and checks the rules. isNew
// skips transition rules. Nothing is saved.
func (s *Service) editIssue(ctx context.Context, q *store.Q, a Actor, acc projectAccess, is *Issue, in IssueInput, isNew bool) (err error) {
	before := *is
	if _, err := doneReason(a, in.DoneReason); err != nil {
		return err
	}
	if in.Title != nil {
		if is.Title, err = issueTitle(*in.Title); err != nil {
			return err
		}
	}
	if in.Description != nil {
		if is.Description, err = body(*in.Description); err != nil {
			return err
		}
		if is.Description, err = s.ownCopies(ctx, q, a, acc.Project.WorkspaceID, "issue_id", is.ID, is.Description); err != nil {
			return err
		}
	}
	if in.Priority != nil {
		if !oneOf(*in.Priority, "none", "low", "medium", "high", "urgent") {
			return invalid("Unknown priority")
		}
		is.Priority = *in.Priority
	}
	if in.Estimate != nil {
		if *in.Estimate < 0 || *in.Estimate > 1e6 || math.IsNaN(*in.Estimate) {
			return invalid("The estimate must be a positive number")
		}
		is.Estimate = in.Estimate
		if *in.Estimate == 0 {
			is.Estimate = nil
		}
	}
	for _, d := range []struct {
		name  string
		value *string
		dest  **string
	}{{"Start date", in.StartDate, &is.StartDate}, {"Due date", in.DueDate, &is.DueDate}} {
		if d.value == nil {
			continue
		}
		if *d.value != "" {
			if err := date(d.name, *d.value); err != nil {
				return err
			}
		}
		*d.dest = optional(*d.value)
	}
	if (in.StartDate != nil || in.DueDate != nil) && is.StartDate != nil && is.DueDate != nil && *is.StartDate > *is.DueDate {
		return invalid("The start date must not be after the due date")
	}
	if in.Recurrence != nil {
		if *in.Recurrence != "" && !recurrence.Valid(*in.Recurrence) {
			return invalid("Repeat must be a number and a unit, like 1d, 2w, 1m, 1y or 1w:mon,thu")
		}
		is.Recurrence = optional(*in.Recurrence)
	}
	if deref(is.Recurrence) != deref(before.Recurrence) || is.repeatsFrom() != before.repeatsFrom() {
		is.RecurrenceDay = nil
		if in.TakesBack != nil {
			is.RecurrenceDay = in.TakesBack.RecurrenceDay
		}
	}
	if in.Archived != nil && *in.Archived != (is.ArchivedAt != nil) {
		is.ArchivedAt = nil
		if *in.Archived {
			now := store.Now()
			is.ArchivedAt = &now
		}
	}
	if in.AssigneeID != nil && *in.AssigneeID != deref(is.AssigneeID) {
		if *in.AssigneeID != "" {
			people, err := s.audience(ctx, q, acc.Project.WorkspaceID, acc.Project.ID)
			if err != nil {
				return err
			}
			if !people[*in.AssigneeID] {
				return invalid("The assignee does not have access to this project")
			}
		}
		is.AssigneeID = optional(*in.AssigneeID)
	}
	if in.SprintID != nil && *in.SprintID != deref(is.SprintID) {
		if *in.SprintID != "" {
			var state string
			err := q.Get(ctx, &state, `SELECT state FROM sprints WHERE id = ? AND project_id = ?`, *in.SprintID, is.ProjectID)
			if store.NotFound(err) {
				return invalid("The sprint is not in this project")
			}
			if err != nil {
				return err
			}
			if state == "closed" {
				return invalid("The sprint is closed")
			}
		}
		is.SprintID = optional(*in.SprintID)
	}
	if in.RepoID != nil {
		raw := strings.TrimSpace(*in.RepoID)
		switch raw {
		case "none":
			if !is.RepoNone || is.RepoID != nil {
				if acc.Level < canManage {
					return errForbidden
				}
				is.RepoID = nil
				is.RepoNone = true
			}
		case "":
			if is.RepoID != nil || is.RepoNone {
				if acc.Level < canManage {
					return errForbidden
				}
				is.RepoID = nil
				is.RepoNone = false
			}
		default:
			if raw != deref(is.RepoID) || is.RepoNone {
				if acc.Level < canManage {
					return errForbidden
				}
				var connected bool
				if err := q.Get(ctx, &connected, `SELECT EXISTS (SELECT 1 FROM project_repos WHERE project_id = ? AND repo_id = ? AND enabled)`, is.ProjectID, raw); err != nil {
					return err
				}
				if !connected {
					return invalid("The repository is not connected to this project")
				}
				is.RepoID = optional(raw)
				is.RepoNone = false
			}
		}
	}
	if in.RepoNone != nil && *in.RepoNone != is.RepoNone {
		if acc.Level < canManage {
			return errForbidden
		}
		is.RepoNone = *in.RepoNone
		if is.RepoNone {
			is.RepoID = nil
		}
	}
	if in.PlanPerson != nil && *in.PlanPerson != is.PlanPerson {
		if err := a.Person(); err != nil {
			return err
		}
		is.PlanPerson = *in.PlanPerson
		if err := s.syncOpenPlanTalkEntry(ctx, q, acc.Project, *is); err != nil {
			return err
		}
	}
	if in.TypeID != nil {
		is.TypeID = *in.TypeID
	}
	if in.ParentID != nil {
		is.ParentID = nil
		if *in.ParentID != "" {
			id, err := s.issueID(ctx, q, a, acc.Project.WorkspaceID, *in.ParentID)
			if err != nil {
				if status, _, _ := StatusOf(err); status >= http.StatusInternalServerError {
					return err
				}
				if a.outsideConfined() {
					return errOutsideScope
				}
				return invalid("The parent is not in this project")
			}
			is.ParentID = &id
		}
		if a.outsideConfined() {
			if isNew {
				if is.ParentID != nil {
					if err := s.checkOutsideIssue(ctx, q, a, *is.ParentID); err != nil {
						return err
					}
				}
			} else if deref(is.ParentID) != deref(before.ParentID) {
				return errOutsideScope
			}
		}
	}
	if isNew || is.TypeID != before.TypeID || deref(is.ParentID) != deref(before.ParentID) {
		if err := checkParent(ctx, q, is); err != nil {
			return err
		}
	}
	if in.StatusID != nil {
		is.StatusID = *in.StatusID
	}
	if isNew || is.StatusID != before.StatusID {
		var category string
		err := q.Get(ctx, &category, `SELECT category FROM statuses WHERE id = ? AND project_id = ?`, is.StatusID, is.ProjectID)
		if store.NotFound(err) {
			return invalid("The status is not in this project")
		}
		if err != nil {
			return err
		}
		was := ""
		if !isNew {
			was = before.StatusID
			if in.TakesBack == nil {
				if err := checkTransition(ctx, q, acc, was, is.StatusID); err != nil {
					return err
				}
			}
			if err := mayBegin(ctx, q, a, before, category); err != nil {
				return err
			}
		}
		start := is.StartDate
		if err := s.enterStatus(ctx, q, a, is, was, category); err != nil {
			return err
		}
		if in.TakesBack != nil {
			is.StartDate, is.Started = start, false
			if before.ResolvedAt == nil && is.ResolvedAt != nil && in.TakesBack.ResolvedAt != nil {
				is.ResolvedAt = in.TakesBack.ResolvedAt
			}
		}
		if category == inProgress && !isNew && a.byProgram() && deref(in.DueDate) != "" {
			if err := s.canBeKept(ctx, q, a, was, *in.DueDate); err != nil {
				return err
			}
		}
		// Work that an agent starts is its own, so that others see who has it.
		// A rule of an agent does no work. It gives an issue to one only where starts are counted.
		if category == inProgress && a.Kind == "agent" && a.rule == nil && a.Via != "import" && is.AssigneeID == nil && in.AssigneeID == nil {
			is.AssigneeID = &a.UserID
		}
	}
	if in.Description != nil && is.Description != "" {
		// Files of the standard have other addresses in is by now.
		sent, err := body(*in.Description)
		if err != nil {
			return err
		}
		if untouched, err := isStartingText(ctx, q, is.TypeID, sent); err != nil {
			return err
		} else if untouched {
			is.Description = ""
		}
	}
	return nil
}

// canBeKept refuses a due date that has passed when work begins. was is the ID of
// the status that the issue comes from. Work can begin late, but a key that names a
// due date for it means one that can be kept.
func (s *Service) canBeKept(ctx context.Context, q *store.Q, a Actor, was, due string) error {
	before, err := statusCategory(ctx, q, was)
	if err != nil || before == inProgress {
		return err
	}
	zone, err := zoneOf(ctx, q, a)
	if err != nil {
		return err
	}
	if today := dayIn(s.clock(), zone); due < today {
		return invalid("Work starts today, " + today + ". The due date must not be before that")
	}
	return nil
}

// checkParent applies the rules between levels: an epic has no parent, a
// subtask needs one, and nothing is its own ancestor.
func checkParent(ctx context.Context, q *store.Q, is *Issue) error {
	var level string
	err := q.Get(ctx, &level, `SELECT level FROM issue_types WHERE id = ? AND project_id = ?`, is.TypeID, is.ProjectID)
	if store.NotFound(err) {
		return invalid("The issue type is not in this project")
	}
	if err != nil {
		return err
	}
	switch level {
	case "epic":
		if is.ParentID != nil {
			return invalid("An epic cannot have a parent")
		}
	case "subtask":
		if is.ParentID == nil {
			return invalid("A subtask needs a parent")
		}
		var children int
		if err := q.Get(ctx, &children, `SELECT COUNT(*) FROM issues WHERE parent_id = ? AND deleted_at IS NULL`, is.ID); err != nil {
			return err
		}
		if children > 0 {
			return invalid("An issue with children cannot become a subtask")
		}
	}
	if is.ParentID == nil {
		return nil
	}
	// Two moves at once could otherwise form a cycle that neither sees.
	if err := q.Lock(ctx, "projects", is.ProjectID); err != nil {
		return err
	}
	err = q.Get(ctx, &level, `SELECT t.level FROM issues i JOIN issue_types t ON t.id = i.type_id WHERE i.id = ? AND i.project_id = ? AND i.deleted_at IS NULL`, *is.ParentID, is.ProjectID)
	if store.NotFound(err) {
		return invalid("The parent is not in this project")
	}
	if err != nil {
		return err
	}
	if level == "subtask" {
		return invalid("A subtask cannot be a parent")
	}
	for next := is.ParentID; next != nil; {
		if *next == is.ID {
			return invalid("An issue cannot be below itself")
		}
		if err := q.Get(ctx, &next, `SELECT parent_id FROM issues WHERE id = ?`, *next); err != nil {
			return err
		}
	}
	return nil
}

// setIssueParts saves labels, releases and custom fields, and returns the
// changes. For a new issue it also fills in defaults and checks required fields.
func (s *Service) setIssueParts(ctx context.Context, q *store.Q, p Project, is Issue, in IssueInput, isNew bool) ([]Event, error) {
	var events []Event
	changed := func(field, before, after string) {
		if before != after {
			events = append(events, issueEvent(p, is.ID, "issue.updated").changed(field, optional(before), optional(after)))
		}
	}
	if in.AddLabels != nil || in.DropLabels != nil {
		if in.LabelIDs != nil {
			return nil, invalid("Send either label_ids or the labels to add and remove")
		}
		var labels []string
		if err := q.Select(ctx, &labels, `SELECT label_id FROM issue_labels WHERE issue_id = ?`, is.ID); err != nil {
			return nil, err
		}
		if in.AddLabels != nil {
			labels = append(labels, *in.AddLabels...)
		}
		if in.DropLabels != nil {
			labels = slices.DeleteFunc(labels, func(id string) bool { return slices.Contains(*in.DropLabels, id) })
		}
		in.LabelIDs = &labels
	}
	for _, set := range []struct {
		ids                                 *[]string
		field, current, leave, owner, table string
		columns, message                    string
		scope                               string
		tail                                []any
	}{
		{ids: in.LabelIDs, field: "label_ids", current: `SELECT label_id FROM issue_labels WHERE issue_id = ? ORDER BY label_id`,
			leave: `DELETE FROM issue_labels WHERE issue_id = ? AND label_id = ?`, owner: `SELECT id FROM labels WHERE workspace_id = ?`, scope: p.WorkspaceID,
			table: "issue_labels", columns: "issue_id, label_id", message: "A label is not in this workspace"},
		{ids: in.ReleaseIDs, field: "release_ids", current: `SELECT release_id FROM issue_releases WHERE issue_id = ? AND kind = 'fixes' ORDER BY release_id`,
			leave: `DELETE FROM issue_releases WHERE issue_id = ? AND release_id = ? AND kind = 'fixes'`, owner: `SELECT id FROM releases WHERE project_id = ?`, scope: p.ID,
			table: "issue_releases", columns: "issue_id, release_id, kind", tail: []any{"fixes"}, message: "A release is not in this project"},
	} {
		if set.ids == nil {
			continue
		}
		var before, allowed []string
		if err := q.Select(ctx, &before, set.current, is.ID); err != nil {
			return nil, err
		}
		if err := q.Select(ctx, &allowed, set.owner, set.scope); err != nil {
			return nil, err
		}
		after := slices.Compact(slices.Sorted(slices.Values(*set.ids)))
		if slices.Equal(before, after) {
			continue
		}
		// Those that stay keep their row, which may say how it came about.
		for _, id := range before {
			if slices.Contains(after, id) {
				continue
			}
			if err := q.Exec(ctx, set.leave, is.ID, id); err != nil {
				return nil, err
			}
		}
		for _, id := range after {
			if slices.Contains(before, id) {
				continue
			}
			if !slices.Contains(allowed, id) {
				return nil, invalid(set.message)
			}
			if err := q.Insert(ctx, set.table, set.columns, append([]any{is.ID, id}, set.tail...)...); err != nil {
				return nil, err
			}
		}
		changed(set.field, strings.Join(before, ","), strings.Join(after, ","))
	}
	if len(in.Fields) == 0 && !isNew {
		return events, nil
	}
	fields, err := projectFields(ctx, q, p.ID)
	if err != nil {
		return nil, err
	}
	left := maps.Clone(in.Fields)
	for _, f := range fields {
		value, given := in.Fields[f.ID]
		delete(left, f.ID)
		if isNew && !given && f.DefaultRaw != nil {
			value, given = f.DefaultValue, true
		}
		if f.Required && (given || isNew) && isEmptyValue(value) && !in.FromTemplate {
			return nil, invalid(QuoteName(f.Name) + " is required")
		}
		if !given {
			continue
		}
		var before []string
		if err := q.Select(ctx, &before, `SELECT value FROM custom_field_values WHERE issue_id = ? AND field_id = ?`, is.ID, f.ID); err != nil {
			return nil, err
		}
		after := ""
		if isEmptyValue(value) {
			err = q.Exec(ctx, `DELETE FROM custom_field_values WHERE issue_id = ? AND field_id = ?`, is.ID, f.ID)
		} else {
			if err := f.check(value); err != nil {
				return nil, err
			}
			if o := f.newlyHidden(fromJSON[any](firstNonEmpty(strings.Join(before, ""), "null")), value); o != "" && in.Fields[f.ID] != nil {
				return nil, invalid("The option " + QuoteName(o) + " of " + QuoteName(f.Name) + " is not offered any more")
			}
			if f.Type == "user" {
				if people, err := s.audience(ctx, q, p.WorkspaceID, p.ID); err != nil {
					return nil, err
				} else if !people[value.(string)] {
					return nil, invalid(QuoteName(f.Name) + " must be someone with access to this project")
				}
			}
			after = toJSON(value)
			err = q.Exec(ctx, `INSERT INTO custom_field_values (issue_id, field_id, value) VALUES (?, ?, ?)
				ON CONFLICT (issue_id, field_id) DO UPDATE SET value = excluded.value`, is.ID, f.ID, after)
		}
		if err != nil {
			return nil, err
		}
		changed("field:"+f.ID, strings.Join(before, ""), after)
	}
	if len(left) > 0 {
		return nil, invalid("A custom field is not in this project")
	}
	return events, nil
}

// issueChanges lists what differs between two versions of an issue. Texts are
// named but not copied into the history.
func issueChanges(p Project, before, after Issue) []Event {
	var events []Event
	add := func(field string, old, new *string) {
		if deref(old) != deref(new) {
			events = append(events, issueEvent(p, after.ID, "issue.updated").changed(field, old, new))
		}
	}
	number := func(f *float64) *string {
		if f == nil {
			return nil
		}
		return optional(strconv.FormatFloat(*f, 'f', -1, 64))
	}
	since := func(t *int64) *string {
		if t == nil {
			return nil
		}
		return optional(strconv.FormatInt(*t, 10))
	}
	add("title", &before.Title, &after.Title)
	if before.Description != after.Description {
		events = append(events, issueEvent(p, after.ID, "issue.updated").changed("description", nil, nil))
	}
	add("type_id", &before.TypeID, &after.TypeID)
	add("status_id", &before.StatusID, &after.StatusID)
	add("priority", &before.Priority, &after.Priority)
	add("assignee_id", before.AssigneeID, after.AssigneeID)
	add("parent_id", before.ParentID, after.ParentID)
	add("sprint_id", before.SprintID, after.SprintID)
	add("repo_id", before.RepoID, after.RepoID)
	if before.RepoNone != after.RepoNone {
		add("repo_none", new(strconv.FormatBool(before.RepoNone)), new(strconv.FormatBool(after.RepoNone)))
	}
	if before.PlanPerson != after.PlanPerson {
		add("plan_person", new(strconv.FormatBool(before.PlanPerson)), new(strconv.FormatBool(after.PlanPerson)))
	}
	add("estimate", number(before.Estimate), number(after.Estimate))
	if after.Started {
		events = append(events, startedEvent(p, after.ID, before.StartDate, after.StartDate))
	} else {
		add("start_date", before.StartDate, after.StartDate)
	}
	add("due_date", before.DueDate, after.DueDate)
	add("recurrence", before.Recurrence, after.Recurrence)
	add("archived_at", since(before.ArchivedAt), since(after.ArchivedAt))
	if kind := resolution(before.ResolvedAt != nil, after.ResolvedAt != nil); kind != "" {
		// It is empty for issue.resolved.
		events = append(events, issueEvent(p, after.ID, kind).changed("", since(before.ResolvedAt), nil))
	}
	return events
}

// insertIssue numbers, ranks and stores a new issue.
func insertIssue(ctx context.Context, q *store.Q, a Actor, p Project, is *Issue) error {
	now := store.Now()
	is.ID, is.ProjectID, is.Revision, is.CreatedAt, is.UpdatedAt = firstNonEmpty(is.ID, store.NewID()), p.ID, 1, now, now
	is.CreatedByJobID = optional(a.JobID)
	is.FromOutsideJob = is.FromOutsideJob || a.outsideConfined()
	err := q.Get(ctx, &is.Number, `UPDATE projects SET next_issue_number = next_issue_number + 1 WHERE id = ? RETURNING next_issue_number - 1`, p.ID)
	if err != nil {
		return err
	}
	is.Key = issueKey(p.Key, is.Number)
	if is.Rank, err = nextRank(ctx, q, "issues", "project_id = ?", p.ID); err != nil {
		return err
	}
	is.ChecklistTotal, is.ChecklistDone = refs.Checklist(is.Description)
	return q.Insert(ctx, "issues", `id, project_id, number, type_id, parent_id, status_id, sprint_id, repo_id, repo_none, plan_person, title, description, priority, assignee_id, reporter_id,
		estimate, start_date, due_date, recurrence, recurrence_day, rank, revision, resolved_at, archived_at, created_at, updated_at, checklist_total, checklist_done, created_by_job_id, from_outside_job`,
		is.ID, is.ProjectID, is.Number, is.TypeID, is.ParentID, is.StatusID, is.SprintID, is.RepoID, is.RepoNone, is.PlanPerson, is.Title, is.Description, is.Priority, is.AssigneeID, is.ReporterID,
		is.Estimate, is.StartDate, is.DueDate, is.Recurrence, is.RecurrenceDay, is.Rank, is.Revision, is.ResolvedAt, is.ArchivedAt, now, now, is.ChecklistTotal, is.ChecklistDone, is.CreatedByJobID, is.FromOutsideJob)
}

func indexIssue(ctx context.Context, q *store.Q, p Project, is Issue) error {
	return q.IndexDoc(ctx, store.SearchDoc{Kind: "issue", ID: is.ID, WorkspaceID: p.WorkspaceID, ProjectID: &p.ID, IssueID: &is.ID, Title: is.Title, Body: is.Description})
}

// openStatus is where new issues start: the first Todo status, or else the
// first one that is not done.
func openStatus(ctx context.Context, q *store.Q, projectID string) (string, error) {
	var id string
	err := q.Get(ctx, &id, `SELECT id FROM statuses WHERE project_id = ? AND category <> 'done'
		ORDER BY CASE WHEN category = 'todo' THEN 0 ELSE 1 END, rank LIMIT 1`, projectID)
	return id, err
}

func (s *Service) loadNewIssueFile(ctx context.Context, a Actor, projectID string, in *IssueInput) (*loadedTextFile, error) {
	fileID := deref(in.FileID)
	if fileID == "" {
		return nil, nil
	}
	if in.Description != nil {
		return nil, invalid("Give either description or file_id, not both")
	}
	acc, err := s.project(ctx, s.DB.Q(), a, projectID, canWrite)
	if err != nil {
		return nil, err
	}
	l, err := s.readTextFile(ctx, a, acc.Project.WorkspaceID, "", "", fileID, true)
	if err != nil {
		return nil, err
	}
	in.Description = &l.body
	return &l, nil
}

func (s *Service) CreateIssue(ctx context.Context, a Actor, projectID string, in IssueInput) (IssueDetail, error) {
	loaded, err := s.loadNewIssueFile(ctx, a, projectID, &in)
	if err != nil {
		return IssueDetail{}, err
	}
	var id string
	err = s.DB.Tx(ctx, func(q *store.Q) error {
		acc, err := s.project(ctx, q, a, projectID, canWrite)
		if err != nil {
			return err
		}
		if err := q.Share(ctx, "workspaces", acc.Project.WorkspaceID); err != nil {
			return err
		}
		if loaded != nil {
			if _, err := consumeTextFile(ctx, q, a, acc.Project.WorkspaceID, "", "", *loaded, true); err != nil {
				return err
			}
		}
		if err := reserveJobIssues(ctx, q, a, 1); err != nil {
			return err
		}
		is, err := s.newIssue(ctx, q, a, acc, in)
		id = is.ID
		return err
	})
	if err != nil {
		return IssueDetail{}, err
	}
	return s.Issue(ctx, a, id)
}

// newIssue makes an issue in a project loaded with canWrite, whose workspace is shared.
func (s *Service) newIssue(ctx context.Context, q *store.Q, a Actor, acc projectAccess, in IssueInput) (Issue, error) {
	if in.Title == nil {
		return Issue{}, errNoTitle
	}
	is, err := plainIssue(ctx, q, a, acc.Project, &in)
	if err != nil {
		return is, err
	}
	if in.StatusID == nil {
		if bid, bErr := s.foundBacklogStatus(ctx, q, a, acc.Project, deref(in.ParentID)); bErr != nil {
			return is, bErr
		} else if bid != "" {
			is.StatusID = bid
		}
	}
	if err := s.editIssue(ctx, q, a, acc, &is, in, true); err != nil {
		return is, err
	}
	if err := checkFoundIssueChange(ctx, q, a, acc.Project, Issue{}, is, true); err != nil {
		return is, err
	}
	return is, s.addIssue(ctx, q, a, acc.Project, &is, in)
}

var errNoTitle = invalid("Title is required")

// plainIssue is a new issue before anything of in is applied. An empty status or type in
// it means the first one that fits.
func plainIssue(ctx context.Context, q *store.Q, a Actor, p Project, in *IssueInput) (is Issue, err error) {
	is = Issue{ID: store.NewID(), ProjectID: p.ID, Priority: "none", ReporterID: &a.UserID}
	if deref(in.StatusID) == "" {
		in.StatusID = nil
		if is.StatusID, err = openStatus(ctx, q, p.ID); err != nil {
			return is, err
		}
	}
	if deref(in.TypeID) == "" {
		in.TypeID = nil
		err = q.Get(ctx, &is.TypeID, `SELECT id FROM issue_types WHERE project_id = ? AND level = 'standard' ORDER BY rank LIMIT 1`, p.ID)
	}
	return is, err
}

// addIssue stores a checked new issue with everything that follows from it.
func (s *Service) addIssue(ctx context.Context, q *store.Q, a Actor, p Project, is *Issue, in IssueInput) error {
	if err := planHolds(ctx, q, a, nil, *is); err != nil {
		return err
	}
	if err := insertIssue(ctx, q, a, p, is); err != nil {
		return err
	}
	if _, err := s.setIssueParts(ctx, q, p, *is, in, true); err != nil {
		return err
	}
	if in.Handover != nil {
		if _, err := addHandover(ctx, q, a, p, is.ID, *in.Handover); err != nil {
			return err
		}
	}
	if in.FromTemplate {
		if err := settleCopy(ctx, q, a, is); err != nil {
			return err
		}
	} else if err := startIssue(ctx, q, is, in.StatusID != nil); err != nil {
		return err
	}
	var why []Event
	if is.ResolvedAt != nil {
		var err error
		if why, err = s.meetDone(ctx, q, a, p, Issue{}, *is, in.DoneReason, ""); err != nil {
			return err
		}
	}
	if in.PageID != nil && *in.PageID != "" {
		pg, sp, err := s.page(ctx, q, a, *in.PageID, canRead)
		if err != nil {
			return err
		}
		if sp.WorkspaceID != p.WorkspaceID {
			return errNotFound
		}
		if err := q.Insert(ctx, "page_issues", "page_id, issue_id, origin, created_by, created_at", pg.ID, is.ID, "created_from", optional(a.UserID), store.Now()); err != nil {
			return err
		}
	}
	if err := indexIssue(ctx, q, p, *is); err != nil {
		return err
	}
	if err := s.linkPages(ctx, q, a, p.WorkspaceID, is.ID, "", is.Description); err != nil {
		return err
	}
	events := createdEvents(p, *is)
	events[0].Mentions = newMentions("", is.Description)
	if is.AssigneeID != nil {
		events = append(events, issueEvent(p, is.ID, "issue.updated").changed("assignee_id", nil, is.AssigneeID))
	}
	if is.ResolvedAt != nil {
		events = append(append(events, issueEvent(p, is.ID, "issue.resolved")), why...)
	}
	for _, userID := range []*string{is.ReporterID, is.AssigneeID} {
		if userID != nil {
			if err := s.watch(ctx, q, *userID, &is.ID, nil); err != nil {
				return err
			}
		}
	}
	var foundAgentID string
	if a.JobID != "" && p.AgentsFound == foundTodo && is.ResolvedAt == nil && is.ArchivedAt == nil {
		jc, ok, jcErr := loadActorJobContext(ctx, q, a.JobID)
		if jcErr != nil {
			return jcErr
		}
		if ok && jc.IssueID != nil && jc.AgentID != nil {
			sub, subErr := isParentChainTo(ctx, q, deref(is.ParentID), *jc.IssueID)
			if subErr != nil {
				return subErr
			}
			if !sub && len(is.StandardMissing) == 0 {
				cat, catErr := statusCategory(ctx, q, is.StatusID)
				if catErr != nil {
					return catErr
				}
				if cat != "backlog" {
					if is.AssigneeID == nil {
						is.AssigneeID = jc.AgentID
						if err := q.Exec(ctx, `UPDATE issues SET assignee_id = ? WHERE id = ?`, is.AssigneeID, is.ID); err != nil {
							return err
						}
					}
					if same, sameErr := sameAgent(ctx, q, deref(is.AssigneeID), *jc.AgentID); sameErr != nil {
						return sameErr
					} else if same {
						foundAgentID = *jc.AgentID
					}
				}
			}
		}
	}
	if err := s.record(ctx, q, a, events...); err != nil {
		return err
	}
	if foundAgentID != "" {
		if err := s.setAgentState(ctx, q, a, is, agentQueued); err != nil {
			return err
		}
		return s.queueFoundJob(ctx, q, p, *is, foundAgentID)
	}
	return s.assignAgent(ctx, q, a, p, is)
}

func (s *Service) UpdateIssue(ctx context.Context, a Actor, ref string, in IssueInput) (IssueDetail, error) {
	if in.FileID != nil && *in.FileID != "" && (in.Description != nil || len(in.Parts.Edits) > 0 || in.Parts.Section != nil) {
		return IssueDetail{}, invalid("Give only one of description, file_id, edits and section")
	}
	var loaded *loadedTextFile
	if fileID := deref(in.FileID); fileID != "" {
		is, acc, err := s.issue(ctx, s.DB.Q(), a, ref, canWrite)
		if err != nil {
			return IssueDetail{}, err
		}
		l, err := s.readTextFile(ctx, a, acc.Project.WorkspaceID, "", is.ID, fileID, true)
		if err != nil {
			return IssueDetail{}, err
		}
		loaded = &l
		in.Description = &loaded.body
	}
	var id, from string
	a.handsOver = in.onlyHandover()
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		is, acc, err := s.issueToChange(ctx, q, a, ref, in)
		if err != nil {
			return err
		}
		id = is.ID
		if in.Description, err = in.Parts.change(is.Description, is.Title, "description", in.Description, in.Revision, is.Revision); err != nil {
			return err
		}
		if loaded != nil {
			if _, err := consumeTextFile(ctx, q, a, acc.Project.WorkspaceID, "", is.ID, *loaded, true); err != nil {
				return err
			}
		}
		before := is.AssigneeID
		if err := s.changeIssue(ctx, q, a, acc, &is, in); err != nil {
			return err
		}
		from = takenFrom(a, before, is.AssigneeID)
		return nil
	})
	if err != nil {
		return IssueDetail{}, err
	}
	d, err := s.Issue(ctx, a, id)
	d.TakenFrom = from
	return d, err
}

// takenFrom is who lost an issue to somebody or nobody else, except the one who
// did it.
func takenFrom(a Actor, before, after *string) string {
	if deref(before) == deref(after) || deref(before) == a.UserID {
		return ""
	}
	return deref(before)
}

// issueToChange loads an issue for changeIssue. What checkParent looks at needs
// the lock of the project, and so does a new status: finishing can make the next issue
// of a series. That lock goes before the one of the issue.
func (s *Service) issueToChange(ctx context.Context, q *store.Q, a Actor, ref string, in IssueInput) (Issue, projectAccess, error) {
	if in.StatusID != nil || in.ParentID != nil || in.TypeID != nil {
		var err error
		if ref, err = s.lockOrder(ctx, q, a, ref); err != nil {
			return Issue{}, projectAccess{}, err
		}
	}
	return s.issue(ctx, q, a, ref, canWrite)
}

// changeIssue applies in to an issue loaded with canWrite. A change that
// changes nothing leaves no trace.
func (s *Service) changeIssue(ctx context.Context, q *store.Q, a Actor, acc projectAccess, is *Issue, in IssueInput) error {
	p, before := acc.Project, *is
	if err := s.editIssue(ctx, q, a, acc, is, in, false); err != nil {
		return err
	}
	if err := checkFoundIssueChange(ctx, q, a, p, before, *is, false); err != nil {
		return err
	}
	if is.StatusID != before.StatusID || deref(is.AssigneeID) != deref(before.AssigneeID) {
		if err := before.goesOn(ctx, q, a); err != nil {
			return err
		}
	}
	if !in.AsDuplicate && (is.StatusID != before.StatusID || is.TypeID != before.TypeID) {
		if err := planHolds(ctx, q, a, &before, *is); err != nil {
			return err
		}
	}
	rewritten := is.Title != before.Title || is.Description != before.Description
	// Ticking boxes says nothing new.
	if rewritten && (is.Title != before.Title || !refs.OnlyBoxesDiffer(before.Description, is.Description)) {
		if unmarked, err := writesUnmarked(ctx, q, a, is.ID); err != nil {
			return err
		} else if unmarked {
			return errOutsideText
		}
	}
	if rewritten && in.Revision != nil && *in.Revision != before.Revision {
		return errStale
	}
	resolved := before.ResolvedAt == nil && is.ResolvedAt != nil
	rule, day := is.Recurrence, is.RecurrenceDay
	if resolved && in.TakesBack == nil {
		// The rule moves on to the next copy, so reopening does not make another.
		is.Recurrence, is.RecurrenceDay = nil, nil
	}
	events := issueChanges(p, before, *is)
	if err := afterReview(ctx, q, before, events); err != nil {
		return err
	}
	repeats := resolved && in.TakesBack == nil && rule != nil
	if repeats && before.Recurrence == nil {
		// It came with the same change and is gone again.
		events = append(events, issueEvent(p, is.ID, "issue.updated").changed("recurrence", rule, nil))
	}
	if was, now := dayText(before.RecurrenceDay), dayText(is.RecurrenceDay); was != now && !repeats {
		events = append(events, issueEvent(p, is.ID, "issue.updated").changed(recurrenceDay, optional(was), optional(now)))
	}
	if in.TakesBack != nil {
		in.TakesBack.rejoin(events)
	}
	parts, err := s.setIssueParts(ctx, q, p, *is, in, false)
	if err != nil {
		return err
	}
	events = append(events, parts...)
	if in.Handover != nil {
		e, err := addHandover(ctx, q, a, p, is.ID, *in.Handover)
		if err != nil {
			return err
		}
		events = append(events, e)
	}
	if len(events) == 0 {
		return s.agentWorked(ctx, q, a, is)
	}
	if unmarked, err := writesUnmarked(ctx, q, a, is.ID); err != nil {
		return err
	} else if unmarked {
		if text, err := writesFreeText(ctx, q, events); err != nil {
			return err
		} else if text {
			return errOutsideText
		}
	}
	if in.AsDuplicate || in.TakesBack != nil {
		if _, err := issueGaps(ctx, q, is); err != nil {
			return err
		}
	} else if err := meetStandard(ctx, q, a, before, is); err != nil {
		return err
	}
	if rewritten {
		if !in.FromGitHub {
			if err := ownText(ctx, q, before, *is); err != nil {
				return err
			}
		}
		is.Revision++
		is.ChecklistTotal, is.ChecklistDone = refs.Checklist(is.Description)
	}
	if resolved && !in.AsDuplicate && in.TakesBack == nil {
		why, err := s.meetDone(ctx, q, a, p, before, *is, in.DoneReason, "")
		if err != nil {
			return err
		}
		events = append(events, why...)
	}
	if before.ResolvedAt != nil && is.TypeID != before.TypeID {
		if gaps, err := finishedGaps(ctx, q, a, p, before, *is); err != nil {
			return err
		} else if len(gaps) > 0 {
			return errDoneUnmet(gaps, "")
		}
	}
	is.UpdatedAt = store.Now()
	if err := q.Exec(ctx, `UPDATE issues SET type_id = ?, status_id = ?, sprint_id = ?, repo_id = ?, repo_none = ?, plan_person = ?, title = ?, description = ?, priority = ?, assignee_id = ?, estimate = ?,
		start_date = ?, due_date = ?, recurrence = ?, recurrence_day = ?, checklist_total = ?, checklist_done = ?, revision = ?, resolved_at = ?, archived_at = ?, standard_missing = ?, updated_at = ? WHERE id = ?`,
		is.TypeID, is.StatusID, is.SprintID, is.RepoID, is.RepoNone, is.PlanPerson, is.Title, is.Description, is.Priority, is.AssigneeID, is.Estimate,
		is.StartDate, is.DueDate, is.Recurrence, is.RecurrenceDay, is.ChecklistTotal, is.ChecklistDone, is.Revision, is.ResolvedAt, is.ArchivedAt, is.StandardMissing, is.UpdatedAt, is.ID); err != nil {
		return err
	}
	if before.ArchivedAt == nil && is.ArchivedAt != nil {
		if err := s.stopIssueTimers(ctx, q, a, "issue_id = ?", is.ID); err != nil {
			return err
		}
	}
	if in.ParentID != nil {
		// Not saved otherwise: a parent in the trash is left out of is.
		if err := q.Exec(ctx, `UPDATE issues SET parent_id = ? WHERE id = ?`, is.ParentID, is.ID); err != nil {
			return err
		}
	}
	if rewritten {
		if err := indexIssue(ctx, q, p, *is); err != nil {
			return err
		}
	}
	if is.Description != before.Description {
		if err := s.linkPages(ctx, q, a, p.WorkspaceID, is.ID, before.Description, is.Description); err != nil {
			return err
		}
		mentions := newMentions(before.Description, is.Description)
		joined, err := s.ticksFollow(ctx, q, a, p, before, *is)
		if err != nil {
			return err
		}
		if joined && len(mentions) == 0 {
			events = slices.DeleteFunc(events, func(e Event) bool { return e.Field == "description" })
		} else {
			events[0].Mentions = mentions
		}
	}
	var reopenedReport bool
	if before.ResolvedAt != nil && is.ResolvedAt == nil {
		if err := q.Get(ctx, &reopenedReport, `SELECT EXISTS (SELECT 1 FROM reports WHERE issue_id = ? AND declined_at IS NOT NULL)`, is.ID); err != nil {
			return err
		}
	}
	canUndo(events, repeats || in.AsDuplicate)
	if len(events) == 0 {
		err = s.announce(ctx, q, a, issueEvent(p, is.ID, "issue.updated"))
	} else {
		err = s.record(ctx, q, a, events...)
	}
	if err != nil {
		return err
	}
	given := deref(is.AssigneeID) != deref(before.AssigneeID)
	if given && is.AssigneeID != nil {
		if err := s.watch(ctx, q, *is.AssigneeID, &is.ID, nil); err != nil {
			return err
		}
		if a.Kind == "agent" {
			var kind string
			if err := q.Get(ctx, &kind, `SELECT kind FROM users WHERE id = ?`, *is.AssigneeID); err == nil && kind == "human" {
				if err := s.passOnStuckEventsByLead(ctx, q, a, p, *is, s.clock().UnixMilli()); err != nil {
					return err
				}
			} else if err != nil && !store.NotFound(err) {
				return err
			}
		}
	}
	switch {
	case in.TakesBack.holds(*is):
		err = s.holdAgain(ctx, q, a, p, is, *in.TakesBack.Held)
	case given:
		err = s.handoverAndAssign(ctx, q, a, p, is, before.AssigneeID)
	default:
		err = s.agentWorked(ctx, q, a, is)
	}
	if err != nil {
		return err
	}
	if is.Title != before.Title || is.Description != before.Description {
		if err := s.notifyRunningJobsOfIssue(ctx, q, a, is.ID, inputKindIssueChanged, issueEditCollectWindow); err != nil {
			return err
		}
	}
	if is.StatusID != before.StatusID {
		if err := followRun(ctx, q, a, *is); err != nil {
			return err
		}
		if err := s.refreshJobWait(ctx, q, is.ID); err != nil {
			return err
		}
		if fromSt, err := loadStatus(ctx, q, p.ID, before.StatusID); err == nil {
			if toSt, err := loadStatus(ctx, q, p.ID, is.StatusID); err == nil {
				if isReviewStatus(fromSt) && !isReviewStatus(toSt) {
					if err := clearAgentReviewWake(ctx, q, is.ID); err != nil {
						return err
					}
				}
				if toSt.Category == "backlog" && fromSt.Category != "backlog" {
					if err := s.notifyRunningJobsOfIssue(ctx, q, a, is.ID, inputKindIssueBacklog, 0); err != nil {
						return err
					}
				}
				if !reopenedReport && is.ResolvedAt == nil && toSt.Category == inProgress && fromSt.Category != inProgress {
					if err := s.notifyReportTakenUp(ctx, q, is.ID); err != nil {
						return err
					}
				}
			}
		}
		if err := s.afterStatusToReview(ctx, q, a, p, before, *is); err != nil {
			return err
		}
	}
	if (before.ResolvedAt == nil) != (is.ResolvedAt == nil) {
		if err := s.refreshBlockedJobs(ctx, q, is.ID); err != nil {
			return err
		}
	}
	if repeats {
		if err := s.repeatIssue(ctx, q, a, p, *is, *rule, day); err != nil {
			return err
		}
	}
	if resolved && in.TakesBack == nil && is.ParentID != nil {
		if err := s.childFinished(ctx, q, a, p, *is); err != nil {
			return err
		}
		told, err := s.notifyParentTeamAgentSent(ctx, q, p, *is, "child_done", "")
		if err != nil {
			return err
		}
		if told {
			if err := s.ruleStarted(ctx, q, a.withRule(ctx), *is.ParentID, false); err != nil {
				return err
			}
		}
	}
	// Ask git_repos last so childFinished and notifyParentTeamAgentSent never lock parent issues after git_repos.
	if resolved {
		if err := s.askGitReposForIssue(ctx, q, is.ID); err != nil {
			return err
		}
	}
	return nil
}

// ticksFollow reports whether a change of the description only ticks or clears
// boxes and goes on with a change of the same person, or of the same key, a
// moment ago. Then it is part of that entry in the history, unless a webhook has
// to hear of each.
func (s *Service) ticksFollow(ctx context.Context, q *store.Q, a Actor, p Project, before, after Issue) (bool, error) {
	if !refs.OnlyBoxesDiffer(before.Description, after.Description) {
		return false, nil
	}
	var last struct {
		ActorID   *string `db:"actor_id"`
		KeyID     *string `db:"api_key_id"`
		CreatedAt int64   `db:"created_at"`
	}
	err := q.Get(ctx, &last, `SELECT actor_id, api_key_id, created_at FROM events WHERE issue_id = ? AND kind = 'issue.updated' AND field = 'description' ORDER BY id DESC LIMIT 1`, after.ID)
	if store.NotFound(err) {
		return false, nil
	}
	if err != nil || deref(last.ActorID) != a.UserID || deref(last.KeyID) != a.KeyID || last.CreatedAt <= s.clock().UnixMilli()-quietWindow {
		return false, err
	}
	wanted, err := webhookWants(ctx, q, p.WorkspaceID, &p.ID, "issue.updated")
	return !wanted, err
}

// recurrenceDay is the field of the history for RecurrenceDay.
const recurrenceDay = "recurrence_day"

// dayText is a RecurrenceDay as the history writes it.
func dayText(day *int) string {
	if day == nil {
		return ""
	}
	return strconv.Itoa(*day)
}

// repeatsFrom is the date a rule counts from, or empty when that is today.
func (is Issue) repeatsFrom() string { return firstNonEmpty(deref(is.DueDate), deref(is.StartDate)) }

// repeatIssue creates the next copy of a recurring issue that was just done.
// day is its RecurrenceDay.
func (s *Service) repeatIssue(ctx context.Context, q *store.Q, a Actor, p Project, done Issue, rule string, day *int) error {
	if done.StartDate != nil {
		// A start that Kura set tells when this one began, not what was planned.
		var via string
		if err := q.Get(ctx, &via, `SELECT COALESCE((SELECT via FROM events WHERE issue_id = ? AND field = 'start_date' ORDER BY id DESC LIMIT 1), '')`, done.ID); err != nil {
			return err
		}
		if via == systemActor.Via {
			done.StartDate = nil
		}
	}
	zone, err := zoneOf(ctx, q, a)
	if err != nil {
		return err
	}
	today := dayIn(s.clock(), zone)
	from := firstNonEmpty(done.repeatsFrom(), today)
	if day == nil {
		day = new(int)
	}
	next, short, err := recurrence.Next(rule, from, *day, today)
	if err != nil {
		return nil // The series ends with the year 9999.
	}
	is := Issue{ID: store.NewID(), Title: done.Title, Description: done.Description, Priority: done.Priority, TypeID: done.TypeID, ParentID: done.ParentID,
		AssigneeID: done.AssigneeID, ReporterID: done.ReporterID, Estimate: done.Estimate, Recurrence: &rule, DueDate: &next}
	if done.StartDate != nil {
		// Keep the distance between the start and the due date.
		start, _ := time.Parse(time.DateOnly, *done.StartDate)
		old, _ := time.Parse(time.DateOnly, from)
		due, _ := time.Parse(time.DateOnly, next)
		is.StartDate = optional(start.AddDate(0, 0, int((due.Unix()-old.Unix())/86400)).Format(time.DateOnly))
		if done.DueDate == nil {
			is.DueDate = nil
		}
	}
	if short > 0 {
		is.RecurrenceDay = &short
	}
	if err := fillDates(ctx, q, &is); err != nil {
		return err
	}
	if is.StatusID, err = openStatus(ctx, q, p.ID); err != nil {
		return err
	}
	if err := s.copyIssue(ctx, q, a, p, done.ID, &is); err != nil {
		return err
	}
	// An agent is not started for the copy: finishing it would create the next
	// one at once, without end.
	return s.record(ctx, q, a, createdEvents(p, is)...)
}

// DuplicateIssue makes a copy beside the original. The caller reports it.
func (s *Service) DuplicateIssue(ctx context.Context, a Actor, ref string, title *string) (IssueDetail, error) {
	id := store.NewID()
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		ref, err := s.lockOrder(ctx, q, a, ref)
		if err != nil {
			return err
		}
		from, acc, err := s.issue(ctx, q, a, ref, canWrite)
		if err != nil {
			return err
		}
		is := Issue{ID: id, Title: from.Title, Description: from.Description, Priority: from.Priority, TypeID: from.TypeID, StatusID: from.StatusID,
			ParentID: from.ParentID, AssigneeID: from.AssigneeID, ReporterID: &a.UserID, Estimate: from.Estimate, StartDate: from.StartDate, DueDate: from.DueDate}
		if a.outsideConfined() && is.ParentID != nil {
			if err := s.checkOutsideIssue(ctx, q, a, *is.ParentID); err != nil {
				return err
			}
		}
		if title != nil && *title != "" {
			if is.Title, err = issueTitle(*title); err != nil {
				return err
			}
		}
		err = planHolds(ctx, q, a, nil, is)
		if _, code, _ := StatusOf(err); code == codePlanNeeded {
			// The copy has no plan, so it begins where a new issue does.
			if is.StatusID, err = openStatus(ctx, q, acc.Project.ID); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
		if err := s.copyIssue(ctx, q, a, acc.Project, from.ID, &is); err != nil {
			return err
		}
		events := createdEvents(acc.Project, is)
		if is.AssigneeID != nil {
			events = append(events, issueEvent(acc.Project, is.ID, "issue.updated").changed("assignee_id", nil, is.AssigneeID))
		}
		if is.ResolvedAt != nil {
			events = append(events, issueEvent(acc.Project, is.ID, "issue.resolved"))
		}
		return s.record(ctx, q, a, events...)
	})
	if err != nil {
		return IssueDetail{}, err
	}
	return s.Issue(ctx, a, id)
}

// copyIssue stores is as a copy of another issue in the same project, with its
// labels, custom fields and the files its description uses. An assignee who
// lost access is left out, and settleCopy decides where an incomplete copy
// starts. The caller records it.
func (s *Service) copyIssue(ctx context.Context, q *store.Q, a Actor, p Project, from string, is *Issue) error {
	if is.AssigneeID != nil {
		people, err := s.audience(ctx, q, p.WorkspaceID, p.ID)
		if err != nil {
			return err
		}
		if !people[*is.AssigneeID] {
			is.AssigneeID = nil
		}
	}
	category, err := statusCategory(ctx, q, is.StatusID)
	if err != nil {
		return err
	}
	if err := s.enterStatus(ctx, q, a, is, "", category); err != nil {
		return err
	}
	files, err := filesOf(ctx, q, "issue_id", from)
	if err != nil {
		return err
	}
	files = slices.DeleteFunc(files, func(f File) bool { return !strings.Contains(is.Description, filesPath+f.ID) })
	for i := range files {
		f := &files[i]
		old := f.ID
		f.ID, f.IssueID, f.CreatedAt = store.NewID(), &is.ID, store.Now()
		is.Description = strings.ReplaceAll(is.Description, filesPath+old, filesPath+f.ID)
	}
	var fromOutsideJob bool
	if err := q.Get(ctx, &fromOutsideJob, `SELECT from_outside_job FROM issues WHERE id = ?`, from); err != nil {
		return err
	}
	is.FromOutsideJob = is.FromOutsideJob || fromOutsideJob || a.outsideConfined()
	if err := insertIssue(ctx, q, a, p, is); err != nil {
		return err
	}
	if outside, err := fromOutside(ctx, q, from); err != nil {
		return err
	} else if outside {
		if err := q.Exec(ctx, `UPDATE issues SET outside = TRUE WHERE id = ?`, is.ID); err != nil {
			return err
		}
	}
	for _, f := range files {
		if err := insertFile(ctx, q, f); err != nil {
			return err
		}
	}
	for _, query := range []string{
		`INSERT INTO issue_labels (issue_id, label_id) SELECT CAST(? AS TEXT), label_id FROM issue_labels WHERE issue_id = ?`,
		`INSERT INTO custom_field_values (issue_id, field_id, value) SELECT CAST(? AS TEXT), field_id, value FROM custom_field_values WHERE issue_id = ?`,
	} {
		if err := q.Exec(ctx, query, is.ID, from); err != nil {
			return err
		}
	}
	if err := settleCopy(ctx, q, a, is); err != nil {
		return err
	}
	for _, userID := range []*string{is.ReporterID, is.AssigneeID} {
		if userID != nil {
			if err := s.watch(ctx, q, *userID, &is.ID, nil); err != nil {
				return err
			}
		}
	}
	if err := indexIssue(ctx, q, p, *is); err != nil {
		return err
	}
	return s.linkPages(ctx, q, a, p.WorkspaceID, is.ID, "", is.Description)
}

// Addresses

// IssueURL is an address outside of this server that belongs to an issue.
type IssueURL struct {
	ID        string  `db:"id" json:"id"`
	IssueID   string  `db:"issue_id" json:"issue_id"`
	Kind      string  `db:"kind" json:"kind" enum:"link,pull_request"`
	URL       string  `db:"url" json:"url"`
	Title     string  `db:"title" json:"title"`
	State     *string `db:"state" json:"state" enum:"open,draft,merged,closed"`
	CreatedBy *string `db:"created_by" json:"created_by"`
	CreatedAt int64   `db:"created_at" json:"created_at"`
	// ChangeID is the pull request or commit in git_changes behind the address. Title and
	// state of a pull request are then those of GitHub.
	ChangeID *string `db:"change_id" json:"-"`
	// ByKey says that an API key added it, which is no proof before done.
	ByKey bool `db:"by_key" json:"-"`
	// TitleOutside says that the title is shown as data, as that of its pull request is.
	TitleOutside bool `db:"-" json:"title_outside,omitempty"`
}

type IssueURLInput struct {
	URL   string  `json:"url" doc:"Starts with http or https"`
	Title string  `json:"title,omitempty"`
	Kind  string  `json:"kind,omitempty" enum:"link,pull_request" doc:"link when not given"`
	State *string `json:"state,omitempty" doc:"Only for pull requests: open, draft, merged or closed. open when not given"`
}

type IssueURLChange struct {
	Title *string `json:"title,omitempty"`
	State *string `json:"state,omitempty" doc:"Only for pull requests: open, draft, merged or closed"`
}

func issueURLs(ctx context.Context, q *store.Q, issueID string) ([]IssueURL, error) {
	out := []IssueURL{}
	err := q.Select(ctx, &out, `SELECT * FROM issue_urls WHERE issue_id = ? ORDER BY id`, issueID)
	return out, err
}

func (u *IssueURL) apply(in IssueURLChange) (err error) {
	if in.Title != nil {
		if u.Title, err = line("Title", *in.Title, 0, 300); err != nil {
			return err
		}
	}
	if in.State != nil && *in.State != "" {
		if u.Kind != "pull_request" {
			return invalid("Only pull requests have a state")
		}
		if !oneOf(*in.State, "open", "draft", "merged", "closed") {
			return invalid("Unknown state")
		}
		u.State = in.State
	}
	return nil
}

func (s *Service) IssueURLs(ctx context.Context, a Actor, ref string) ([]IssueURL, error) {
	q := s.DB.Q()
	is, _, err := s.issue(ctx, q, a, ref, canRead)
	if err != nil {
		return nil, err
	}
	urls, err := issueURLs(ctx, q, is.ID)
	if err != nil {
		return nil, err
	}
	return urls, markPullTitles(ctx, q, urls, nil)
}

// newIssueURL checks an address. The caller fills in the issue and the creator.
func newIssueURL(in IssueURLInput) (IssueURL, error) {
	u := IssueURL{ID: store.NewID(), Kind: firstNonEmpty(in.Kind, "link"), URL: strings.TrimSpace(in.URL), CreatedAt: store.Now()}
	if !oneOf(u.Kind, "link", "pull_request") {
		return u, invalid("Unknown kind of address")
	}
	at, err := url.Parse(u.URL)
	if err != nil || (at.Scheme != "http" && at.Scheme != "https") || at.Host == "" || len(u.URL) > 2000 {
		return u, invalid("The address must start with http:// or https://")
	}
	if u.Kind == "pull_request" {
		u.State = optional("open")
	}
	return u, u.apply(IssueURLChange{Title: &in.Title, State: in.State})
}

func insertIssueURL(ctx context.Context, q *store.Q, u IssueURL) error {
	return q.Insert(ctx, "issue_urls", "id, issue_id, kind, url, title, state, created_by, created_at, change_id, by_key",
		u.ID, u.IssueID, u.Kind, u.URL, u.Title, u.State, u.CreatedBy, u.CreatedAt, u.ChangeID, u.ByKey)
}

func (s *Service) AddIssueURL(ctx context.Context, a Actor, ref string, in IssueURLInput) (IssueURL, error) {
	u, err := newIssueURL(in)
	if err != nil {
		return u, err
	}
	u.CreatedBy, u.ByKey = &a.UserID, a.KeyID != ""
	err = s.DB.Tx(ctx, func(q *store.Q) error {
		is, acc, err := s.issue(ctx, q, a, ref, canWrite)
		if err != nil {
			return err
		}
		u.IssueID = is.ID
		if err := checkOutsideLink(ctx, q, a, is.ID, u); err != nil {
			return err
		}
		repo, c, err := s.recognize(ctx, q, a, is, &u)
		if err != nil {
			return err
		}
		all, err := issueURLs(ctx, q, is.ID)
		if err != nil {
			return err
		}
		if matches := matchingIssueURLs(all, u.URL, repo, c); len(matches) > 0 {
			winner, changed, err := mergeAndSaveIssueURL(ctx, q, matches, in, u, c)
			if err != nil {
				return err
			}
			u = winner
			if !changed {
				return nil
			}
			return s.urlsChanged(ctx, q, a, acc.Project, &is, &u.URL, &u.URL)
		}
		if c != nil {
			u.show(*c)
		}
		if err := insertIssueURL(ctx, q, u); err != nil {
			return err
		}
		return s.urlsChanged(ctx, q, a, acc.Project, &is, nil, &u.URL)
	})
	if err != nil {
		return u, err
	}
	added := []IssueURL{u}
	err = markPullTitles(ctx, s.DB.Q(), added, nil)
	return added[0], err
}

// urlsChanged follows every change of the addresses of an issue.
func (s *Service) urlsChanged(ctx context.Context, q *store.Q, a Actor, p Project, is *Issue, before, after *string) error {
	if err := q.Exec(ctx, `UPDATE issues SET updated_at = ? WHERE id = ?`, store.Now(), is.ID); err != nil {
		return err
	}
	if err := s.record(ctx, q, a, issueEvent(p, is.ID, "issue.updated").changed("urls", before, after)); err != nil {
		return err
	}
	return s.agentWorked(ctx, q, a, is)
}

// changeIssueURL loads an address with write access to its issue.
func (s *Service) changeIssueURL(ctx context.Context, a Actor, id string, change func(q *store.Q, p Project, is *Issue, u IssueURL) error) error {
	return s.DB.Tx(ctx, func(q *store.Q) error {
		var u IssueURL
		if err := q.Get(ctx, &u, `SELECT * FROM issue_urls WHERE id = ?`, id); err != nil {
			return orNotFound(err)
		}
		is, acc, err := s.issue(ctx, q, a, u.IssueID, canWrite)
		if err != nil {
			return err
		}
		return change(q, acc.Project, &is, u)
	})
}

func (s *Service) UpdateIssueURL(ctx context.Context, a Actor, id string, in IssueURLChange) (IssueURL, error) {
	var out IssueURL
	err := s.changeIssueURL(ctx, a, id, func(q *store.Q, p Project, is *Issue, u IssueURL) error {
		before := u
		if err := u.apply(in); err != nil {
			return err
		}
		out = u
		if u.Title == before.Title && deref(u.State) == deref(before.State) {
			return nil
		}
		if u.Title != before.Title {
			if unmarked, err := writesUnmarked(ctx, q, a, is.ID); err != nil {
				return err
			} else if unmarked {
				return errOutsideLink
			}
		}
		if err := q.Exec(ctx, `UPDATE issue_urls SET title = ?, state = ? WHERE id = ?`, u.Title, u.State, u.ID); err != nil {
			return err
		}
		if u.ChangeID != nil {
			// GitHub has the last word, so it is asked soon.
			if err := s.askAboutChange(ctx, q, *u.ChangeID); err != nil {
				return err
			}
		}
		return s.urlsChanged(ctx, q, a, p, is, &u.URL, &u.URL)
	})
	if err != nil {
		return out, err
	}
	shown := []IssueURL{out}
	err = markPullTitles(ctx, s.DB.Q(), shown, nil)
	return shown[0], err
}

func (s *Service) DeleteIssueURL(ctx context.Context, a Actor, id string) error {
	return s.changeIssueURL(ctx, a, id, func(q *store.Q, p Project, is *Issue, u IssueURL) error {
		if err := a.mayDelete(); err != nil {
			return err
		}
		if err := q.Exec(ctx, `DELETE FROM issue_urls WHERE id = ?`, u.ID); err != nil {
			return err
		}
		if u.ChangeID != nil {
			if err := removeLink(ctx, q, *u.ChangeID, is.ID); err != nil {
				return err
			}
		}
		return s.urlsChanged(ctx, q, a, p, is, &u.URL, nil)
	})
}

// Moving and removing

type MoveInput struct {
	StatusID *string `json:"status_id,omitempty"`
	AfterID  *string `json:"after_id,omitempty" doc:"The issue to follow, or an empty text for the front. Absent keeps the place"`
	SprintID *string `json:"sprint_id,omitempty"`
	// DoneReason is that of IssueInput.
	DoneReason *string `json:"done_reason,omitempty"`
}

// MoveIssue changes status, sprint and place in one step. The order is one list
// per project, so an issue directly follows its neighbour in every view.
func (s *Service) MoveIssue(ctx context.Context, a Actor, ref string, in MoveInput) (Issue, error) {
	var is Issue
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		var acc projectAccess
		var err error
		if in.AfterID != nil || in.StatusID != nil {
			if ref, err = s.lockOrder(ctx, q, a, ref); err != nil {
				return err
			}
		}
		if is, acc, err = s.issue(ctx, q, a, ref, canWrite); err != nil {
			return err
		}
		rank := ""
		if in.AfterID != nil {
			after := *in.AfterID
			if after != "" {
				after, err = s.issueID(ctx, q, a, acc.Project.WorkspaceID, after)
			}
			if err == nil {
				rank, err = rankAfter(ctx, q, "issues", is.ID, after, "project_id = ?", is.ProjectID)
			}
			// When the neighbour is gone, the issue keeps its place.
			if err != nil && !errors.Is(err, errNotFound) {
				return err
			}
		}
		if rank != "" {
			if err := q.Exec(ctx, `UPDATE issues SET rank = ? WHERE id = ?`, rank, is.ID); err != nil {
				return err
			}
			if err := s.announce(ctx, q, a, issueEvent(acc.Project, is.ID, "issue.moved")); err != nil {
				return err
			}
		}
		if err := s.changeIssue(ctx, q, a, acc, &is, IssueInput{StatusID: in.StatusID, SprintID: in.SprintID, DoneReason: in.DoneReason}); err != nil {
			return err
		}
		is, err = s.shownIssue(ctx, q, a, is.ID)
		return err
	})
	return is, err
}

// lockOrder makes other moves and new issues in the project of an issue wait,
// because two that find the same place would get the same rank. Call it before the
// issue is locked for every change that also needs its project or more than one issue:
// the project goes first, as when a sprint closes or a release changes. others are
// projects that the change needs too. It returns the ID.
func (s *Service) lockOrder(ctx context.Context, q *store.Q, a Actor, ref string, others ...string) (string, error) {
	is, acc, err := s.issue(ctx, q, a, ref, canRead)
	if err != nil {
		return "", err
	}
	if err := lockWork(ctx, q, acc.Project.WorkspaceID, append(others, is.ProjectID)...); err != nil {
		return "", err
	}
	now, err := projectOf(ctx, q, "issues", is.ID)
	if err == nil && now != is.ProjectID {
		// It moved before the lock, which is on the wrong project.
		err = errStale
	}
	return is.ID, err
}

// DeleteIssue moves an issue and its subtasks to the trash. With permanent it
// removes an issue that is already there, which needs project management rights.
func (s *Service) DeleteIssue(ctx context.Context, a Actor, ref string, permanent bool) error {
	return s.DB.Tx(ctx, func(q *store.Q) error {
		need := canWrite
		if permanent {
			need = canManage
		}
		ref, err := s.lockOrder(ctx, q, a, ref)
		if err != nil {
			return err
		}
		is, acc, err := s.anyIssue(ctx, q, a, ref, need)
		if err != nil {
			return err
		}
		if err := a.mayDelete(); err != nil {
			return err
		}
		if permanent {
			if is.DeletedAt == nil {
				return fail(409, "not_deleted", "Move the issue to the trash first")
			}
			var doomed []string
			if err := q.Select(ctx, &doomed, `SELECT id FROM issues WHERE id = ? OR (parent_id = ? AND type_id IN (SELECT id FROM issue_types WHERE project_id = ? AND level = 'subtask'))`,
				is.ID, is.ID, is.ProjectID); err != nil {
				return err
			}
			if err := s.cancelJobsOfIssues(ctx, q, a, doomed, "The issue was deleted"); err != nil {
				return err
			}
			var blockedTargets []string
			if len(doomed) > 0 {
				var f filter
				f.add("kind = 'blocks'")
				f.in("source_id", doomed)
				if err := q.Select(ctx, &blockedTargets, `SELECT DISTINCT target_id FROM issue_links WHERE `+f.String()+` ORDER BY target_id`, f.args...); err != nil {
					return err
				}
			}
			if err := q.Exec(ctx, `DELETE FROM issues WHERE id = ? OR (parent_id = ? AND type_id IN (SELECT id FROM issue_types WHERE project_id = ? AND level = 'subtask'))`,
				is.ID, is.ID, is.ProjectID); err != nil {
				return err
			}
			for _, tid := range blockedTargets {
				if !slices.Contains(doomed, tid) {
					if err := s.refreshJobWait(ctx, q, tid); err != nil {
						return err
					}
				}
			}
			// The history of the issue is gone with it, so this belongs to the project.
			return s.record(ctx, q, a, projectEvent(acc.Project, "issue.deleted").changed("", &is.Key, nil))
		}
		if is.DeletedAt != nil {
			return nil
		}
		return s.setDeleted(ctx, q, a, acc.Project, is, nil, "issue.deleted")
	})
}

// setDeleted moves an issue and its subtasks into the trash, or out of it when
// deletedAt is the time they went in together.
func (s *Service) setDeleted(ctx context.Context, q *store.Q, a Actor, p Project, is Issue, deletedAt *int64, kind string) error {
	f, now := filter{}, store.Now()
	var value *int64
	if deletedAt == nil {
		f.add("deleted_at IS NULL")
		value = &now
	} else {
		f.add("deleted_at = ?", *deletedAt)
	}
	f.add("id = ? OR (parent_id = ? AND type_id IN (SELECT id FROM issue_types WHERE project_id = ? AND level = 'subtask'))", is.ID, is.ID, p.ID)
	var ids []string
	if err := q.Select(ctx, &ids, `SELECT id FROM issues WHERE `+f.String(), f.args...); err != nil {
		return err
	}
	if err := heldBackOn(ctx, q, a, ids); err != nil {
		return err
	}
	if err := q.Exec(ctx, `UPDATE issues SET deleted_at = ?, updated_at = ? WHERE `+f.String(), append([]any{value, now}, f.args...)...); err != nil {
		return err
	}
	if value != nil {
		if err := s.cancelJobsOfIssues(ctx, q, a, ids, "The issue was moved to the trash"); err != nil {
			return err
		}
		for _, id := range ids {
			if err := s.stopIssueTimers(ctx, q, a, "issue_id = ?", id); err != nil {
				return err
			}
			if err := s.askGitReposForIssue(ctx, q, id); err != nil {
				return err
			}
		}
		if err := s.keepOriginals(ctx, q, a, ids); err != nil {
			return err
		}
	}
	events := make([]Event, len(ids))
	for i, id := range ids {
		if deletedAt != nil {
			if err := lookAtGitHub(ctx, q, id); err != nil {
				return err
			}
		}
		if err := s.refreshBlockedJobs(ctx, q, id); err != nil {
			return err
		}
		events[i] = issueEvent(p, id, kind)
	}
	return s.record(ctx, q, a, events...)
}

func (s *Service) RestoreIssue(ctx context.Context, a Actor, ref string) (Issue, error) {
	var is Issue
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		var acc projectAccess
		var err error
		if ref, err = s.lockOrder(ctx, q, a, ref); err != nil {
			return err
		}
		if is, acc, err = s.anyIssue(ctx, q, a, ref, canWrite); err != nil || is.DeletedAt == nil {
			return err
		}
		var orphan bool
		if err := q.Get(ctx, &orphan, `SELECT EXISTS (SELECT 1 FROM issues i JOIN issue_types t ON t.id = i.type_id LEFT JOIN issues parent ON parent.id = i.parent_id
			WHERE i.id = ? AND t.level = 'subtask' AND (parent.id IS NULL OR parent.deleted_at IS NOT NULL))`, is.ID); err != nil {
			return err
		}
		if orphan {
			return fail(409, "parent_deleted", "Restore the parent of this subtask first")
		}
		if err := s.setDeleted(ctx, q, a, acc.Project, is, is.DeletedAt, "issue.restored"); err != nil {
			return err
		}
		is, err = s.shownIssue(ctx, q, a, is.ID)
		return err
	})
	return is, err
}

// Agents

// setAgentState starts a state in which no agent holds the issue. For the others
// see agentAlive.
func (s *Service) setAgentState(ctx context.Context, q *store.Q, a Actor, is *Issue, state string) error {
	if deref(is.AgentState) == state {
		if state == "" {
			_, err := s.cancelReassignedJobs(ctx, q, a, is, nil)
			return err
		}
		return nil
	}
	is.AgentState = optional(state)
	if err := s.releaseAgent(ctx, q, a, is, releaseReasonFor(is, state)); err != nil {
		return err
	}
	if state == "" || state == agentNeedsApproval || state == agentStopped {
		if state == "" {
			if _, err := s.cancelReassignedJobs(ctx, q, a, is, nil); err != nil {
				return err
			}
		}
		jobState, detail := jobCanceled, jobCanceledNoHolderDetail
		if state == agentStopped {
			jobState, detail = jobStopped, "Stopped"
		} else if state == agentNeedsApproval {
			detail = "Waiting for approval"
		} else if is.ResolvedAt != nil {
			detail = jobCanceledResolvedDetail
		}
		return s.stopReassignedIssueJobs(ctx, q, a, is, jobState, detail)
	}
	return nil
}

func releaseReasonFor(is *Issue, state string) string {
	switch {
	case is.ResolvedAt != nil:
		return closedIssueFinished
	case state == agentStopped:
		return closedAgentStopped
	default:
		return closedIssueTaken
	}
}

// releaseAgent saves the state of is and forgets who held the issue. Holding questions
// (and all open questions when the issue finishes) are closed with reason.
func (s *Service) releaseAgent(ctx context.Context, q *store.Q, a Actor, is *Issue, reason string) error {
	now := store.Now()
	is.AgentStateAt, is.AgentSeenAt, is.ClaimedAt, is.ClaimedKeyID = &now, nil, nil, nil
	if err := q.Exec(ctx, `UPDATE issues SET agent_state = ?, agent_state_at = ?, agent_seen_at = NULL, claimed_at = NULL, claimed_key_id = NULL WHERE id = ?`,
		is.AgentState, now, is.ID); err != nil {
		return err
	}
	if err := q.Exec(ctx, `DELETE FROM wake_issue_holders WHERE issue_id = ?`, is.ID); err != nil {
		return err
	}
	if err := s.closeQuestionsAndPublish(ctx, q, reason, "id = ?", is.ID); err != nil {
		return err
	}
	return followRun(ctx, q, a, *is)
}

// assignAgent follows a change of assignee. Unless its owner assigned the agent,
// they may have to approve first, and always when an agent chose an issue whose text is
// by a stranger. An agent that takes an issue itself is already working.
func (s *Service) assignAgent(ctx context.Context, q *store.Q, a Actor, p Project, is *Issue) error {
	if is.AssigneeID == nil || is.ResolvedAt != nil {
		return s.setAgentState(ctx, q, a, is, "")
	}
	var u User
	if err := q.Get(ctx, &u, `SELECT * FROM users WHERE id = ?`, *is.AssigneeID); err != nil {
		return err
	}
	outside, err := fromOutside(ctx, q, is.ID)
	if err != nil {
		return err
	}
	if outside && u.Kind == "agent" {
		if isErr, err := unacceptedErrorIssue(ctx, q, is.ID); err != nil {
			return err
		} else if isErr {
			if a.Kind == "agent" {
				return errOutside
			}
			return s.askApproval(ctx, q, a, p, is)
		}
		if a.Kind == "agent" {
			if same, err := sameAgent(ctx, q, a.UserID, u.ID); err != nil {
				return err
			} else if !same {
				return errOutside
			}
		}
	}
	switch {
	case u.Kind != "agent":
		return s.setAgentState(ctx, q, a, is, "")
	}
	if _, err := s.cancelReassignedJobs(ctx, q, a, is, nil); err != nil {
		return err
	}
	if a.UserID != deref(u.OwnerID) && (p.AgentApproval || a.Kind == "agent" && outside) {
		return s.askApproval(ctx, q, a, p, is)
	}
	if a.Kind == "agent" {
		if same, err := sameAgent(ctx, q, a.UserID, u.ID); err != nil {
			return err
		} else if same {
			if active, err := callerHasActiveJobInProject(ctx, q, a, p.ID); err != nil {
				return err
			} else if active {
				if paused, err := isPaused(ctx, q, u.ID); err != nil {
					return err
				} else if paused {
					return s.stopWork(ctx, q, a, p, is, true)
				}
				if is.AgentState != nil {
					is.AgentState = nil
					if err := s.releaseAgent(ctx, q, a, is, closedIssueTaken); err != nil {
						return err
					}
				}
				return agentAlive(ctx, q, a, is)
			}
		}
	}
	if setup, owner, ok, err := hasRunnerSetup(ctx, q, u.ID, p); err != nil {
		return err
	} else if ok {
		actorLvl, err := actorProjectLevel(ctx, q, a.UserID, p.ID)
		if err != nil {
			return err
		}
		ok, err := mayStartAgentSetup(ctx, q, a, p.ID, setup, owner, actorLvl)
		if err != nil {
			return err
		}
		if !ok {
			return s.askApproval(ctx, q, a, p, is)
		}
	}
	if paused, err := isPaused(ctx, q, u.ID); err != nil {
		return err
	} else if paused {
		return s.stopWork(ctx, q, a, p, is, true)
	}
	if err := s.queueAgent(ctx, q, a, p, is, false); err != nil {
		return err
	}
	return s.agentWorked(ctx, q, a, is)
}

// askApproval makes the assigned agent wait until its owner approves.
func (s *Service) askApproval(ctx context.Context, q *store.Q, a Actor, p Project, is *Issue) error {
	if err := s.setAgentState(ctx, q, a, is, agentNeedsApproval); err != nil {
		return err
	}
	return s.record(ctx, q, a, issueEvent(p, is.ID, "agent.approval_needed").changed("", nil, is.AssigneeID))
}

// queueAgent asks the assigned agent to start, through a webhook. Without a
// matching webhook the request is only written to the history, and there is no
// state to show, unless somebody wants it to start again: then the issue waits
// for the agent to come and look. Approving and resending call it too.
func (s *Service) queueAgent(ctx context.Context, q *store.Q, a Actor, p Project, is *Issue, again bool) error {
	const kind = "agent.assigned"
	agent, err := mainAgent(ctx, q, *is.AssigneeID)
	if err != nil {
		return err
	}
	hooks, err := webhooksOf(ctx, q, p.WorkspaceID, &p.ID)
	if err != nil {
		return err
	}
	// A stop that has not arrived yet would end what begins now.
	if err := q.Exec(ctx, `DELETE FROM webhook_deliveries WHERE state = 'pending' AND event_id IN
		(SELECT id FROM events WHERE issue_id = ? AND kind = 'agent.stopped' AND new_value = ?)`, is.ID, is.AssigneeID); err != nil {
		return err
	}
	is.AgentState = nil
	hasRunner := false
	if setup, _, ok, err := hasRunnerSetup(ctx, q, *is.AssigneeID, p); err != nil {
		return err
	} else if ok && setup.Wakes.allows("assigned") && oneOf(a.Via, "web", "api", "mcp") {
		hasRunner = true
	}
	if hasRunner || slices.ContainsFunc(hooks, func(h hook) bool {
		return h.wants(kind) && (h.AgentID == nil || *h.AgentID == *is.AssigneeID || *h.AgentID == agent)
	}) {
		answer, err := s.mayWake(ctx, q, a, *is.AssigneeID, issueEvent(p, is.ID, kind))
		if err != nil {
			return err
		}
		switch answer {
		case wake:
			is.AgentState = optional(agentQueued)
		case wakeTooOften:
			// People see that it does not run and can resend.
			is.AgentState = optional(agentNotStarted)
		}
	} else if again {
		is.AgentState = optional(agentQueued)
	}
	// Always written, so resending restarts the clock for "not started".
	if err := s.releaseAgent(ctx, q, a, is, closedIssueTaken); err != nil {
		return err
	}
	return s.record(ctx, q, a, issueEvent(p, is.ID, kind).changed("", nil, is.AssigneeID))
}

// agentWorked updates the agent state after any write to an issue, such as a
// comment: the assigned agent holds the issue and shows as working, unless its
// owner has yet to approve, it waits for an answer or somebody stopped it, and done clears
// the state.
func (s *Service) agentWorked(ctx context.Context, q *store.Q, a Actor, is *Issue) error {
	if is.ResolvedAt != nil {
		var heldFollowUps []heldIssuesFollowUp
		var pendingJobs []AgentJob
		if err := q.Select(ctx, &pendingJobs, jobSelect+`WHERE j.issue_id = ? AND ((j.state = 'queued' AND j.handed_at IS NULL) OR j.state = 'waiting') AND j.key_id IS NOT NULL ORDER BY j.id`, is.ID); err != nil {
			return err
		}
		for _, j := range pendingJobs {
			if isOwnActiveJob(a, j) {
				continue
			}
			fu, err := s.collectHeldIssues(ctx, q, j)
			if err != nil {
				return err
			}
			if fu != nil {
				heldFollowUps = append(heldFollowUps, *fu)
			}
		}
		if len(heldFollowUps) > 0 {
			baseCtx := context.WithoutCancel(ctx)
			q.AfterCommit(func() {
				fuCtx, cancel := context.WithTimeout(baseCtx, heldFollowUpTimeout)
				defer cancel()
				for _, fu := range heldFollowUps {
					_ = s.followUpHeldIssues(fuCtx, fu)
				}
			})
		}
		if err := clearAgentReviewWake(ctx, q, is.ID); err != nil {
			return err
		}
		if err := s.setAgentState(ctx, q, a, is, ""); err != nil {
			return err
		}
		// Also close non-holding open questions when no agent held the issue.
		if err := s.closeQuestionsAndPublish(ctx, q, closedIssueFinished, "id = ?", is.ID); err != nil {
			return err
		}
		return s.stopJobsOfIssue(ctx, q, a, is.ID, "", jobCanceled, jobCanceledResolvedDetail)
	}
	if a.Kind == "agent" && a.rule == nil && a.UserID == deref(is.AssigneeID) && !oneOf(deref(is.AgentState), agentNeedsApproval, agentStopped) {
		return agentAlive(ctx, q, a, is)
	}
	return nil
}
