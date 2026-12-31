package service

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/emresimseeek/kura/internal/live"
	"github.com/emresimseeek/kura/internal/store"
)

const (
	noNextEventDelay = 30 * time.Minute
	// noNextMinRoundsToTell controls how many consecutive sweeps must see a find
	// before notifying the lead or escalating to Needs you. Set to 2 if live data
	// shows single-round transient alarms.
	noNextMinRoundsToTell = 1

	noNextStepWork   = "work"
	noNextStepReview = "review"
	noNextStepMerge  = "merge"
)

// NoNextEventFind describes one open issue that has had no next event for at least
// noNextEventDelay. It carries only structural state and plain-word descriptions,
// never titles, comments, or other user-written text.
type NoNextEventFind struct {
	IssueID        string `json:"issue_id"`
	IssueKey       string `json:"issue_key"`
	ProjectID      string `json:"project_id"`
	Outside        bool   `json:"outside"`
	SinceAt        int64  `json:"since_at"`
	Missing        string `json:"missing"`
	StatusID       string `json:"status_id"`
	StatusName     string `json:"status_name"`
	StatusCategory string `json:"status_category"`
	AssigneeID     string `json:"assignee_id,omitempty"`
	AssigneeKind   string `json:"assignee_kind,omitempty"`
	StepKind       string `json:"step_kind,omitempty"`
	StepAgentID    string `json:"step_agent_id,omitempty"`
	LastJobID      string `json:"last_job_id,omitempty"`
	LastJobState   string `json:"last_job_state,omitempty"`
	LastJobReason  string `json:"last_job_reason,omitempty"`
	PRRepoID       string `json:"pr_repo_id,omitempty"`
	PRNumber       int64  `json:"pr_number,omitempty"`
	PRHeadSHA      string `json:"pr_head_sha,omitempty"`
	PRBuildState   string `json:"pr_build_state,omitempty"`
	ReviewVerdict  string `json:"review_verdict,omitempty"`
	MergeWakeJSON  string `json:"merge_wake_json,omitempty"`
	ReviewWakeJSON string `json:"review_wake_json,omitempty"`
}

type mergeWakeSnapshot struct {
	RepoID          string `json:"repo_id"`
	PRNumber        int64  `json:"pr_number"`
	HeadSHA         string `json:"head_sha"`
	JobID           string `json:"job_id,omitempty"`
	Attempts        int64  `json:"attempts"`
	RefusedAt       *int64 `json:"refused_at,omitempty"`
	HoldKind        string `json:"hold_kind,omitempty"`
	HasHoldReason   bool   `json:"has_hold_reason,omitempty"`
	WaitReleaseID   string `json:"wait_release_id,omitempty"`
	HeldAt          *int64 `json:"held_at,omitempty"`
	FollowActionID  string `json:"follow_action_id,omitempty"`
	AutoTries       int64  `json:"auto_tries"`
	WakeDueAt       *int64 `json:"wake_due_at,omitempty"`
	WakeKind        string `json:"wake_kind,omitempty"`
	StoppedByPerson bool   `json:"stopped_by_person,omitempty"`
	NamedAt         *int64 `json:"named_at,omitempty"`
	CreatedAt       int64  `json:"created_at"`
	UpdatedAt       int64  `json:"updated_at"`
}

type reviewWakeSnapshot struct {
	IssueID    string `json:"issue_id"`
	ProjectID  string `json:"project_id"`
	ReviewerID string `json:"reviewer_id"`
	RuleRunID  string `json:"rule_run_id,omitempty"`
	CreatedAt  int64  `json:"created_at"`
	UpdatedAt  int64  `json:"updated_at"`
}

type noNextIssueRow struct {
	ID                  string  `db:"id"`
	IssueKey            string  `db:"issue_key"`
	ProjectID           string  `db:"project_id"`
	StatusID            string  `db:"status_id"`
	StatusName          string  `db:"status_name"`
	StatusCategory      string  `db:"status_category"`
	StatusSlug          string  `db:"status_slug"`
	WaitsForPerson      bool    `db:"waits_for_person"`
	AssigneeID          *string `db:"assignee_id"`
	AgentState          *string `db:"agent_state"`
	AgentStateAt        *int64  `db:"agent_state_at"`
	CreatedAt           int64   `db:"created_at"`
	Outside             bool    `db:"outside"`
	AgentsMerge         string  `db:"agents_merge"`
	AgentsMergeReviewed bool    `db:"agents_merge_reviewed"`
	AgentsFollow        string  `db:"agents_follow"`
	AgentsRights        string  `db:"agents_rights"`
	AgentsReviewerID    *string `db:"agents_reviewer_id"`
	AgentsMonthTokens   int64   `db:"agents_month_tokens"`
	AgentsAtOnce        int64   `db:"agents_at_once"`
}

type noNextUserRow struct {
	ID        string  `db:"id"`
	Kind      string  `db:"kind"`
	OwnerID   *string `db:"owner_id"`
	ProgramOf *string `db:"program_of"`
	Disabled  *int64  `db:"disabled_at"`
	PausedAt  *int64  `db:"agent_paused_at"`
}

func (u noNextUserRow) mainID() string {
	if u.ProgramOf != nil && *u.ProgramOf != "" {
		return *u.ProgramOf
	}
	return u.ID
}

type noNextRunnerRow struct {
	ID                string `db:"id"`
	UserID            string `db:"user_id"`
	PausedAt          *int64 `db:"paused_at"`
	LastSeenAt        *int64 `db:"last_seen_at"`
	MissingNotifiedAt *int64 `db:"missing_notified_at"`
	QuietHours        string `db:"quiet_hours"`
	MaxJobs           int64  `db:"max_jobs"`
	DrainInstance     string `db:"drain_instance"`
	OwnerTimeZone     string `db:"owner_time_zone"`
}

type noNextSetupRow struct {
	AgentID      string  `db:"agent_id"`
	RunnerID     *string `db:"runner_id"`
	Model        string  `db:"model"`
	AtOnce       int64   `db:"at_once"`
	MaxDayTokens int64   `db:"max_day_tokens"`
	Enabled      bool    `db:"enabled"`
}

type noNextJobRow struct {
	ID        string  `db:"id"`
	IssueID   string  `db:"issue_id"`
	AgentID   *string `db:"agent_id"`
	RunnerID  *string `db:"runner_id"`
	Program   string  `db:"program"`
	Model     string  `db:"model"`
	Reason    string  `db:"reason"`
	State     string  `db:"state"`
	WaitCause string  `db:"wait_cause"`
	Detail    string  `db:"detail"`
	// RunnerWaitAt is since when the job waits for its runner to be updated.
	RunnerWaitAt *int64 `db:"runner_wait_at"`
	Instance     string `db:"instance"`
	HandedAt     *int64 `db:"handed_at"`
	NotBefore    *int64 `db:"not_before"`
	CreatedAt    int64  `db:"created_at"`
	StartedAt    *int64 `db:"started_at"`
	EndedAt      *int64 `db:"ended_at"`
}

type noNextPRRow struct {
	IssueID          string  `db:"issue_id"`
	RepoID           string  `db:"repo_id"`
	PRNumber         int64   `db:"pr_number"`
	State            string  `db:"state"`
	Base             string  `db:"base"`
	TargetBranch     string  `db:"target_branch"`
	HeadSHA          string  `db:"head_sha"`
	BuildState       *string `db:"build_state"`
	HeadSeenAt       *int64  `db:"head_seen_at"`
	MergeClaimedHead string  `db:"merge_claimed_head"`
	MergeClaimedAt   *int64  `db:"merge_claimed_at"`
	MergeRefusedHead string  `db:"merge_refused_head"`
	BasePRNumber     *int64  `db:"base_pr_number"`
	BasePRState      *string `db:"base_pr_state"`
}

type noNextMergeWakeRow struct {
	RepoID          string  `db:"repo_id"`
	PRNumber        int64   `db:"pr_number"`
	HeadSHA         string  `db:"head_sha"`
	IssueID         string  `db:"issue_id"`
	JobID           *string `db:"job_id"`
	Attempts        int64   `db:"attempts"`
	RefusedAt       *int64  `db:"refused_at"`
	HoldKind        string  `db:"hold_kind"`
	HasHoldReason   bool    `db:"has_hold_reason"`
	WaitReleaseID   *string `db:"wait_release_id"`
	ReleaseState    *string `db:"release_state"`
	HeldAt          *int64  `db:"held_at"`
	FollowActionID  *string `db:"follow_action_id"`
	AutoTries       int64   `db:"auto_tries"`
	WakeDueAt       *int64  `db:"wake_due_at"`
	WakeKind        string  `db:"wake_kind"`
	StoppedByPerson bool    `db:"stopped_by_person"`
	NamedAt         *int64  `db:"named_at"`
	CreatedAt       int64   `db:"created_at"`
	UpdatedAt       int64   `db:"updated_at"`
}

type noNextReviewWakeRow struct {
	IssueID    string  `db:"issue_id"`
	ProjectID  string  `db:"project_id"`
	ReviewerID string  `db:"reviewer_id"`
	RuleRunID  *string `db:"rule_run_id"`
	CreatedAt  int64   `db:"created_at"`
	UpdatedAt  int64   `db:"updated_at"`
}

type noNextReviewRow struct {
	IssueID   string `db:"issue_id"`
	HeadSHA   string `db:"head_sha"`
	Verdict   string `db:"verdict"`
	CreatedAt int64  `db:"created_at"`
}

type noNextGitActionRow struct {
	ID           string `db:"id"`
	RunnerID     string `db:"runner_id"`
	RepoID       string `db:"repo_id"`
	IssueID      string `db:"issue_id"`
	PRNumber     int64  `db:"pr_number"`
	Kind         string `db:"kind"`
	ExpectedHead string `db:"expected_head"`
	State        string `db:"state"`
	Detail       string `db:"detail"`
	NotBefore    int64  `db:"not_before"`
	CreatedAt    int64  `db:"created_at"`
	UpdatedAt    int64  `db:"updated_at"`
	Held         bool   `db:"held"`
}

type noNextProgramStateRow struct {
	RunnerID            string `db:"runner_id"`
	Program             string `db:"program"`
	SignedOut           bool   `db:"signed_out"`
	SignedOutNotifiedAt *int64 `db:"signed_out_notified_at"`
	LimitUntil          *int64 `db:"limit_until"`
}

type noNextModelLimitRow struct {
	RunnerID   string `db:"runner_id"`
	Program    string `db:"program"`
	Model      string `db:"model"`
	LimitUntil *int64 `db:"limit_until"`
}

type noNextTalkWaiterRow struct {
	IssueID    string `db:"issue_id"`
	DeadlineAt int64  `db:"deadline_at"`
}

type noNextPRKey struct {
	RepoID   string
	PRNumber int64
	HeadSHA  string
}

type noNextPRRef struct {
	IssueID  string
	RepoID   string
	PRNumber int64
}

type noNextProgKey struct {
	RunnerID string
	Program  string
}

type noNextModelKey struct {
	RunnerID string
	Program  string
	Model    string
}

type noNextProjOwnerKey struct {
	ProjectID string
	OwnerID   string
}

type noNextRepoBranch struct {
	RepoID       string
	TargetBranch string
}

type noNextPageData struct {
	users               map[string]noNextUserRow
	teamMembers         map[string]map[string]bool // projectID -> mainAgentID -> true
	topTeamAgents       map[string][]string        // projectID -> root mainAgentIDs
	setups              map[string]noNextSetupRow
	teamModels          map[string]string // projectID + ":" + mainAgentID -> override model
	runners             map[string]noNextRunnerRow
	runnerActive        map[string]int64
	agentActive         map[string]int64
	projectOwnerIssues  map[noNextProjOwnerKey]map[string]bool
	tokenLimited        map[string]bool
	programStates       map[noNextProgKey]noNextProgramStateRow
	modelLimits         map[noNextModelKey]noNextModelLimitRow
	openJobs            map[string][]noNextJobRow
	lastJobs            map[string]noNextJobRow
	prs                 map[string][]noNextPRRow
	followedMerges      map[noNextPRRef]map[string]string
	beforeMergeLines    map[noNextRepoBranch]beforeMergeLineState
	deferredBeforeMerge map[noNextPRKey]bool
	mergeWakes          map[noNextPRKey]noNextMergeWakeRow
	reviewWakes         map[string]noNextReviewWakeRow
	latestReviews       map[string]noNextReviewRow
	activeActions       map[string][]noNextGitActionRow
	lastActions         map[string]noNextGitActionRow
	lastIssueEvents     map[string]int64
	openQuestions       map[string]bool
	openBlockers        map[string]bool
	openSubIssues       map[string]bool
	openStuck           map[string]bool
	resolvedStuck       map[string]int64
	answeredQs          map[string]int64
	talkWaiters         map[string][]noNextTalkWaiterRow
}

type noNextEvalResult int

const (
	noNextCovered noNextEvalResult = iota
	noNextWaiting
	noNextFound
)

type noNextScan struct {
	finds   []NoNextEventFind
	waiting map[string]int64 // issueID -> sinceAt for in-scope issues with no next event inside the 30m window
}

// FindNoNextEvents inspects open agent issues in db as of now using a single
// read-only snapshot, paging by issue ID in batches of maxLeadSweepBatch.
// It returns every issue in scope that has had no next event for at least
// noNextEventDelay. It never writes to db and works on databases without 0094.
func FindNoNextEvents(ctx context.Context, db *store.DB, now time.Time) ([]NoNextEventFind, error) {
	scan, err := findNoNextEventState(ctx, db, now)
	return scan.finds, err
}

func findNoNextEventState(ctx context.Context, db *store.DB, now time.Time) (noNextScan, error) {
	nowMs := now.UnixMilli()
	overdueCutoff := nowMs - noNextEventDelay.Milliseconds()
	scan := noNextScan{waiting: map[string]int64{}}
	err := db.ReadTx(ctx, func(q *store.Q) error {
		lastID := ""
		for {
			if err := ctx.Err(); err != nil {
				return err
			}
			var f filter
			f.add(`i.resolved_at IS NULL AND i.archived_at IS NULL AND i.deleted_at IS NULL`)
			f.add(`st.category <> 'backlog'`)
			f.add(`p.agents_run = TRUE AND p.archived_at IS NULL`)
			f.add(`COALESCE(plw.enabled, TRUE) = TRUE`)
			f.add(`COALESCE(i.agent_state, '') NOT IN ('stopped', 'needs_approval')`)
			f.add(`i.created_at <= ?`, nowMs)
			if lastID != "" {
				f.add(`i.id > ?`, lastID)
			}
			var page []noNextIssueRow
			if err := q.Select(ctx, &page, `SELECT i.id, p.key || '-' || i.number AS issue_key, i.project_id,
					i.status_id, st.name AS status_name, st.category AS status_category, st.slug AS status_slug, st.waits_for_person,
					i.assignee_id, i.agent_state, i.agent_state_at, i.created_at,
					NOT (`+notOutside+`) AS outside,
					p.agents_merge, p.agents_merge_reviewed, p.agents_follow, p.agents_rights, p.agents_reviewer_id, p.agents_month_tokens, p.agents_at_once
				FROM issues i
				JOIN projects p ON p.id = i.project_id
				JOIN statuses st ON st.id = i.status_id
				LEFT JOIN project_lead_watch plw ON plw.project_id = p.id
				WHERE `+f.String()+`
				ORDER BY i.id LIMIT ?`, append(f.args, maxLeadSweepBatch)...); err != nil {
				return err
			}
			if len(page) == 0 {
				break
			}
			data, err := loadNoNextPageData(ctx, q, page, nowMs)
			if err != nil {
				return err
			}
			for _, row := range page {
				switch find, sinceAt, res := evaluateNoNextIssue(row, data, nowMs, overdueCutoff); res {
				case noNextFound:
					scan.finds = append(scan.finds, find)
				case noNextWaiting:
					scan.waiting[row.ID] = sinceAt
				}
			}
			if len(page) < maxLeadSweepBatch {
				break
			}
			lastID = page[len(page)-1].ID
		}
		return nil
	})
	return scan, err
}

func loadNoNextPageData(ctx context.Context, q *store.Q, page []noNextIssueRow, nowMs int64) (*noNextPageData, error) {
	d := &noNextPageData{
		users:               map[string]noNextUserRow{},
		teamMembers:         map[string]map[string]bool{},
		topTeamAgents:       map[string][]string{},
		setups:              map[string]noNextSetupRow{},
		teamModels:          map[string]string{},
		runners:             map[string]noNextRunnerRow{},
		runnerActive:        map[string]int64{},
		agentActive:         map[string]int64{},
		projectOwnerIssues:  map[noNextProjOwnerKey]map[string]bool{},
		tokenLimited:        map[string]bool{},
		programStates:       map[noNextProgKey]noNextProgramStateRow{},
		modelLimits:         map[noNextModelKey]noNextModelLimitRow{},
		openJobs:            map[string][]noNextJobRow{},
		lastJobs:            map[string]noNextJobRow{},
		prs:                 map[string][]noNextPRRow{},
		followedMerges:      map[noNextPRRef]map[string]string{},
		beforeMergeLines:    map[noNextRepoBranch]beforeMergeLineState{},
		deferredBeforeMerge: map[noNextPRKey]bool{},
		mergeWakes:          map[noNextPRKey]noNextMergeWakeRow{},
		reviewWakes:         map[string]noNextReviewWakeRow{},
		latestReviews:       map[string]noNextReviewRow{},
		activeActions:       map[string][]noNextGitActionRow{},
		lastActions:         map[string]noNextGitActionRow{},
		lastIssueEvents:     map[string]int64{},
		openQuestions:       map[string]bool{},
		openBlockers:        map[string]bool{},
		openSubIssues:       map[string]bool{},
		openStuck:           map[string]bool{},
		resolvedStuck:       map[string]int64{},
		answeredQs:          map[string]int64{},
		talkWaiters:         map[string][]noNextTalkWaiterRow{},
	}
	issueIDs := make([]string, 0, len(page))
	issueByID := make(map[string]noNextIssueRow, len(page))
	projectSet := map[string]bool{}
	userSet := map[string]bool{}
	runnerSet := map[string]bool{}
	for _, r := range page {
		issueIDs = append(issueIDs, r.ID)
		issueByID[r.ID] = r
		projectSet[r.ProjectID] = true
		if r.AssigneeID != nil && *r.AssigneeID != "" {
			userSet[*r.AssigneeID] = true
		}
		if r.AgentsReviewerID != nil && *r.AgentsReviewerID != "" {
			userSet[*r.AgentsReviewerID] = true
		}
	}
	projectIDs := make([]string, 0, len(projectSet))
	for pid := range projectSet {
		projectIDs = append(projectIDs, pid)
	}

	// Team nodes for projects in this page.
	var teamRows []struct {
		ProjectID string  `db:"project_id"`
		AgentID   string  `db:"agent_id"`
		ParentID  *string `db:"parent_id"`
		Model     *string `db:"model"`
	}
	if err := q.SelectIn(ctx, &teamRows, `SELECT project_id, agent_id, parent_id, model FROM team_nodes WHERE project_id IN (?)`, projectIDs); err != nil {
		return nil, err
	}
	for _, tr := range teamRows {
		userSet[tr.AgentID] = true
	}

	// Open non-talk jobs loaded before users/setups/runners so job agents and runners are included.
	var openJobs []noNextJobRow
	if err := q.SelectIn(ctx, &openJobs, `SELECT id, issue_id, agent_id, runner_id, program, model, reason, state, wait_cause, detail, runner_wait_at, instance, handed_at, not_before, created_at, started_at, ended_at
		FROM agent_jobs
		WHERE issue_id IN (?) AND talk_id IS NULL AND state IN ('queued', 'running', 'waiting')`, issueIDs); err != nil {
		return nil, err
	}
	rawJobAgents := map[string]bool{}
	for _, j := range openJobs {
		d.openJobs[j.IssueID] = append(d.openJobs[j.IssueID], j)
		if j.AgentID != nil && *j.AgentID != "" {
			userSet[*j.AgentID] = true
			rawJobAgents[*j.AgentID] = true
		}
		if j.RunnerID != nil && *j.RunnerID != "" {
			runnerSet[*j.RunnerID] = true
		}
	}

	// Users (assignees, reviewers, team members, job agents, plus any program_of parent users).
	userIDs := make([]string, 0, len(userSet))
	for uid := range userSet {
		userIDs = append(userIDs, uid)
	}
	if len(userIDs) > 0 {
		var uRows []noNextUserRow
		if err := q.SelectIn(ctx, &uRows, `SELECT id, kind, owner_id, program_of, disabled_at, agent_paused_at FROM users WHERE id IN (?)`, userIDs); err != nil {
			return nil, err
		}
		var parentIDs []string
		for _, u := range uRows {
			d.users[u.ID] = u
			if u.ProgramOf != nil && *u.ProgramOf != "" && !userSet[*u.ProgramOf] {
				userSet[*u.ProgramOf] = true
				parentIDs = append(parentIDs, *u.ProgramOf)
			}
		}
		if len(parentIDs) > 0 {
			var pRows []noNextUserRow
			if err := q.SelectIn(ctx, &pRows, `SELECT id, kind, owner_id, program_of, disabled_at, agent_paused_at FROM users WHERE id IN (?)`, parentIDs); err != nil {
				return nil, err
			}
			for _, u := range pRows {
				d.users[u.ID] = u
			}
		}
	}

	mainIDOf := func(id string) string {
		if u, ok := d.users[id]; ok {
			return u.mainID()
		}
		return id
	}
	mainSet := map[string]bool{}
	for _, tr := range teamRows {
		mid := mainIDOf(tr.AgentID)
		mainSet[mid] = true
		if d.teamMembers[tr.ProjectID] == nil {
			d.teamMembers[tr.ProjectID] = map[string]bool{}
		}
		d.teamMembers[tr.ProjectID][mid] = true
		if tr.ParentID == nil || *tr.ParentID == "" {
			if !slices.Contains(d.topTeamAgents[tr.ProjectID], mid) {
				d.topTeamAgents[tr.ProjectID] = append(d.topTeamAgents[tr.ProjectID], mid)
			}
		}
		if tr.Model != nil && *tr.Model != "" {
			d.teamModels[tr.ProjectID+":"+mid] = *tr.Model
		}
	}
	for _, r := range page {
		if r.AssigneeID != nil && *r.AssigneeID != "" {
			mainSet[mainIDOf(*r.AssigneeID)] = true
		}
		if r.AgentsReviewerID != nil && *r.AgentsReviewerID != "" {
			mainSet[mainIDOf(*r.AgentsReviewerID)] = true
		}
	}
	for aid := range rawJobAgents {
		mainSet[mainIDOf(aid)] = true
	}

	mainIDs := make([]string, 0, len(mainSet))
	for mid := range mainSet {
		mainIDs = append(mainIDs, mid)
	}
	if len(mainIDs) > 0 {
		var setups []noNextSetupRow
		if err := q.SelectIn(ctx, &setups, `SELECT agent_id, runner_id, model, at_once, max_day_tokens, enabled FROM agent_setups WHERE agent_id IN (?)`, mainIDs); err != nil {
			return nil, err
		}
		for _, s := range setups {
			d.setups[s.AgentID] = s
			if s.RunnerID != nil && *s.RunnerID != "" {
				runnerSet[*s.RunnerID] = true
			}
		}
	}

	// Latest job per issue (non-talk).
	var allLastJobs []noNextJobRow
	if err := q.SelectIn(ctx, &allLastJobs, `SELECT j.id, j.issue_id, j.agent_id, j.runner_id, j.program, j.model, j.reason, j.state, j.wait_cause, j.detail, j.runner_wait_at, j.instance, j.handed_at, j.not_before, j.created_at, j.started_at, j.ended_at
		FROM agent_jobs j
		WHERE j.issue_id IN (?) AND j.talk_id IS NULL
			AND NOT EXISTS (
				SELECT 1 FROM agent_jobs j2
				WHERE j2.issue_id = j.issue_id AND j2.talk_id IS NULL
					AND (j2.created_at > j.created_at OR (j2.created_at = j.created_at AND j2.id > j.id))
			)`, issueIDs); err != nil {
		return nil, err
	}
	for _, j := range allLastJobs {
		d.lastJobs[j.IssueID] = j
	}

	// Open and draft non-fork pull requests opened by Kura for issues in this page.
	var prRows []noNextPRRow
	if err := q.SelectIn(ctx, &prRows, `SELECT ci.issue_id, gc.repo_id, gc.number AS pr_number, gc.state,
			COALESCE(gc.base, '') AS base, COALESCE(NULLIF(gr.branch, ''), gr.default_branch) AS target_branch,
			COALESCE(gc.head, '') AS head_sha,
			gc.build_state, ap.head_seen_at,
			ap.merge_claimed_head, ap.merge_claimed_at, ap.merge_refused_head,
			ap.base_pr_number, bg.state AS base_pr_state
		FROM git_change_issues ci
		JOIN git_changes gc ON gc.id = ci.change_id
		JOIN git_repos gr ON gr.id = gc.repo_id
		JOIN agent_pulls ap ON ap.repo_id = gc.repo_id AND ap.pr_number = gc.number AND ap.issue_id = ci.issue_id
		LEFT JOIN git_changes bg ON bg.repo_id = ap.repo_id AND bg.number = ap.base_pr_number
		WHERE ci.issue_id IN (?) AND NOT ci.removed
			AND gc.state IN ('open', 'draft') AND NOT gc.fork
			AND ap.opened_by_kura = TRUE AND ap.merged_by_rule = ''
		ORDER BY gc.changed_at DESC, gc.id DESC`, issueIDs); err != nil {
		return nil, err
	}
	prRefs := map[noNextPRRef]bool{}
	prIssueSet := map[string]bool{}
	repoBranchSet := map[noNextRepoBranch]bool{}
	lineIssueSet := map[string]bool{}
	for _, pr := range prRows {
		d.prs[pr.IssueID] = append(d.prs[pr.IssueID], pr)
		prRefs[noNextPRRef{pr.IssueID, pr.RepoID, pr.PRNumber}] = true
		prIssueSet[pr.IssueID] = true
		row := issueByID[pr.IssueID]
		if row.AgentsFollow != followNever && row.AgentsRights == rightsFull && oneOf(row.AgentsMerge, mergeTopAgent, mergeAuto) &&
			pr.TargetBranch != "" && pr.Base == pr.TargetBranch {
			repoBranchSet[noNextRepoBranch{pr.RepoID, pr.TargetBranch}] = true
			lineIssueSet[pr.IssueID] = true
		}
	}
	for rb := range repoBranchSet {
		st, err := findActiveBeforeMergePull(ctx, q, rb.RepoID, rb.TargetBranch, nil, nowMs, true)
		if err != nil {
			return nil, err
		}
		d.beforeMergeLines[rb] = st
	}
	if len(lineIssueSet) > 0 {
		lineIssueIDs := make([]string, 0, len(lineIssueSet))
		for id := range lineIssueSet {
			lineIssueIDs = append(lineIssueIDs, id)
		}
		var defRows []struct {
			RepoID   string `db:"repo_id"`
			PRNumber int64  `db:"pr_number"`
			HeadSHA  string `db:"head_sha"`
		}
		if err := q.SelectIn(ctx, &defRows, `SELECT DISTINCT a.repo_id, a.pr_number, a.expected_head AS head_sha
			FROM runner_git_actions a
			JOIN git_repos gr ON gr.id = a.repo_id
			WHERE a.issue_id IN (?) AND a.created_at <= ? AND a.kind = 'follow' AND a.reason = 'before_merge'
				AND a.target_branch = COALESCE(NULLIF(gr.branch, ''), gr.default_branch)
				AND a.state = 'canceled'
				AND a.detail NOT IN ('covered by merge', 'retargeted to default branch', 'already up to date')
				AND a.agent_id IS NOT NULL AND a.agent_id <> ''
				AND a.expected_head <> ''
				AND NOT EXISTS (
					SELECT 1 FROM runner_git_actions n
					WHERE n.repo_id = a.repo_id AND n.pr_number = a.pr_number AND n.kind = a.kind
						AND (n.state IN ('queued', 'sent')
							OR (n.expected_head = a.expected_head AND n.target_sha = a.target_sha AND n.state IN ('done', 'failed')))
				)`, lineIssueIDs, nowMs); err != nil {
			return nil, err
		}
		for _, dr := range defRows {
			d.deferredBeforeMerge[noNextPRKey{dr.RepoID, dr.PRNumber, dr.HeadSHA}] = true
		}
	}

	// Followed-merge chains for active pull requests in this page (mirrors loadFollowedMerges).
	if len(prIssueSet) > 0 {
		prIssueIDs := make([]string, 0, len(prIssueSet))
		for id := range prIssueSet {
			prIssueIDs = append(prIssueIDs, id)
		}
		var followRows []struct {
			IssueID  string `db:"issue_id"`
			RepoID   string `db:"repo_id"`
			PRNumber int64  `db:"pr_number"`
			OldHead  string `db:"old_head"`
			NewHead  string `db:"new_head"`
		}
		if err := q.SelectIn(ctx, &followRows, `SELECT e.issue_id, ajp.repo_id, ajp.pr_number, e.old_value AS old_head, e.new_value AS new_head
			FROM events e
			JOIN agent_job_pushes ajp ON ajp.issue_id = e.issue_id AND ajp.head_sha = e.new_value
			WHERE e.issue_id IN (?) AND e.kind = 'issue.pull_followed' AND e.field = 'head'
				AND e.old_value IS NOT NULL AND e.new_value IS NOT NULL
				AND ajp.job_id IS NULL`, prIssueIDs); err != nil {
			return nil, err
		}
		for _, fr := range followRows {
			ref := noNextPRRef{fr.IssueID, fr.RepoID, fr.PRNumber}
			if !prRefs[ref] || fr.OldHead == "" || fr.NewHead == "" || fr.OldHead == fr.NewHead {
				continue
			}
			if d.followedMerges[ref] == nil {
				d.followedMerges[ref] = map[string]string{}
			}
			d.followedMerges[ref][fr.NewHead] = fr.OldHead
		}
	}

	// Merge wakes for issues in this page (joining releases for state).
	var mwRows []noNextMergeWakeRow
	if err := q.SelectIn(ctx, &mwRows, `SELECT w.repo_id, w.pr_number, w.head_sha, w.issue_id, w.job_id, w.attempts,
			w.refused_at, w.hold_kind, (w.hold_reason <> '') AS has_hold_reason, w.wait_release_id, r.state AS release_state,
			w.held_at, w.follow_action_id, w.auto_tries, w.wake_due_at, w.wake_kind,
			w.stopped_by_person, w.named_at, w.created_at, w.updated_at
		FROM agent_merge_wakes w
		LEFT JOIN releases r ON r.id = w.wait_release_id
		WHERE w.issue_id IN (?)`, issueIDs); err != nil {
		return nil, err
	}
	for _, mw := range mwRows {
		d.mergeWakes[noNextPRKey{mw.RepoID, mw.PRNumber, mw.HeadSHA}] = mw
	}

	// Owed review wakes.
	var rwRows []noNextReviewWakeRow
	if err := q.SelectIn(ctx, &rwRows, `SELECT issue_id, project_id, reviewer_id, rule_run_id, created_at, updated_at
		FROM agent_review_wakes WHERE issue_id IN (?)`, issueIDs); err != nil {
		return nil, err
	}
	for _, rw := range rwRows {
		d.reviewWakes[rw.IssueID] = rw
	}

	// Latest review verdict per issue.
	var revRows []noNextReviewRow
	if err := q.SelectIn(ctx, &revRows, `SELECT ir.issue_id, ir.head_sha, ir.verdict, ir.created_at
		FROM issue_reviews ir
		WHERE ir.issue_id IN (?)
			AND NOT EXISTS (
				SELECT 1 FROM issue_reviews ir2
				WHERE ir2.issue_id = ir.issue_id
					AND (ir2.created_at > ir.created_at OR (ir2.created_at = ir.created_at AND ir2.id > ir.id))
			)`, issueIDs); err != nil {
		return nil, err
	}
	for _, rev := range revRows {
		d.latestReviews[rev.IssueID] = rev
	}

	// Active and latest runner_git_actions for issues in this page.
	var activeActRows []noNextGitActionRow
	if err := q.SelectIn(ctx, &activeActRows, `SELECT a.id, a.runner_id, a.repo_id, a.issue_id, a.pr_number, a.kind, a.expected_head,
			a.state, a.detail, a.not_before, a.created_at, a.updated_at,
			(h.action_id IS NOT NULL) AS held
		FROM runner_git_actions a
		LEFT JOIN runner_git_action_holds h ON h.action_id = a.id
		WHERE a.issue_id IN (?) AND a.state IN ('queued', 'sent')`, issueIDs); err != nil {
		return nil, err
	}
	for _, act := range activeActRows {
		d.activeActions[act.IssueID] = append(d.activeActions[act.IssueID], act)
		if act.RunnerID != "" {
			runnerSet[act.RunnerID] = true
		}
	}

	var lastActRows []noNextGitActionRow
	if err := q.SelectIn(ctx, &lastActRows, `SELECT a.id, a.runner_id, a.repo_id, a.issue_id, a.pr_number, a.kind, a.expected_head,
			a.state, a.detail, a.not_before, a.created_at, a.updated_at, FALSE AS held
		FROM runner_git_actions a
		WHERE a.issue_id IN (?)
			AND NOT EXISTS (
				SELECT 1 FROM runner_git_actions a2
				WHERE a2.issue_id = a.issue_id
					AND (a2.updated_at > a.updated_at OR (a2.updated_at = a.updated_at AND a2.id > a.id))
			)`, issueIDs); err != nil {
		return nil, err
	}
	for _, act := range lastActRows {
		d.lastActions[act.IssueID] = act
	}

	// Runners, program states, model limits, and active job counts (including other issues and talks).
	runnerIDs := make([]string, 0, len(runnerSet))
	for rid := range runnerSet {
		runnerIDs = append(runnerIDs, rid)
	}
	if len(runnerIDs) > 0 {
		var rRows []noNextRunnerRow
		if err := q.SelectIn(ctx, &rRows, `SELECT r.id, r.user_id, r.paused_at, r.last_seen_at, r.missing_notified_at, r.quiet_hours, r.max_jobs, r.drain_instance,
				COALESCE(NULLIF(u.time_zone, ''), 'UTC') AS owner_time_zone
			FROM runners r
			JOIN users u ON u.id = r.user_id
			WHERE r.id IN (?)`, runnerIDs); err != nil {
			return nil, err
		}
		for _, r := range rRows {
			d.runners[r.ID] = r
		}
		var raRows []struct {
			RunnerID string `db:"runner_id"`
			Cnt      int64  `db:"cnt"`
		}
		if err := q.SelectIn(ctx, &raRows, `SELECT runner_id, COUNT(*) AS cnt FROM agent_jobs
			WHERE runner_id IN (?) AND (state = 'running' OR (state = 'queued' AND handed_at IS NOT NULL)
				OR (instance <> '' AND EXISTS (SELECT 1 FROM runners dr WHERE dr.id = agent_jobs.runner_id AND dr.drain_instance = agent_jobs.instance)))
			GROUP BY runner_id`, runnerIDs); err != nil {
			return nil, err
		}
		for _, ra := range raRows {
			d.runnerActive[ra.RunnerID] = ra.Cnt
		}
		var psRows []noNextProgramStateRow
		if err := q.SelectIn(ctx, &psRows, `SELECT runner_id, program, signed_out, signed_out_notified_at, limit_until
			FROM runner_program_states WHERE runner_id IN (?)`, runnerIDs); err != nil {
			return nil, err
		}
		for _, ps := range psRows {
			d.programStates[noNextProgKey{ps.RunnerID, ps.Program}] = ps
		}
		var mlRows []noNextModelLimitRow
		if err := q.SelectIn(ctx, &mlRows, `SELECT runner_id, program, model, limit_until
			FROM runner_model_limits WHERE runner_id IN (?)`, runnerIDs); err != nil {
			return nil, err
		}
		for _, ml := range mlRows {
			d.modelLimits[noNextModelKey{ml.RunnerID, ml.Program, ml.Model}] = ml
		}
	}

	// Active job counts per agent across all issues and talks.
	agentCountSet := map[string]bool{}
	for mid := range mainSet {
		agentCountSet[mid] = true
	}
	for aid := range rawJobAgents {
		agentCountSet[aid] = true
	}
	if len(agentCountSet) > 0 {
		agentCountIDs := make([]string, 0, len(agentCountSet))
		for aid := range agentCountSet {
			agentCountIDs = append(agentCountIDs, aid)
		}
		var aaRows []struct {
			AgentID string `db:"agent_id"`
			Cnt     int64  `db:"cnt"`
		}
		if err := q.SelectIn(ctx, &aaRows, `SELECT agent_id, COUNT(*) AS cnt FROM agent_jobs
			WHERE agent_id IN (?) AND (state = 'running' OR (state = 'queued' AND handed_at IS NOT NULL)
				OR (instance <> '' AND EXISTS (SELECT 1 FROM runners dr WHERE dr.id = agent_jobs.runner_id AND dr.drain_instance = agent_jobs.instance)))
			GROUP BY agent_id`, agentCountIDs); err != nil {
			return nil, err
		}
		for _, aa := range aaRows {
			d.agentActive[mainIDOf(aa.AgentID)] += aa.Cnt
		}
	}

	// Active issues per (project, owner) for projects.agents_at_once (matching projectAgentsAtOnceWait).
	var poRows []struct {
		ProjectID string `db:"project_id"`
		OwnerID   string `db:"owner_id"`
		IssueID   string `db:"issue_id"`
	}
	if err := q.SelectIn(ctx, &poRows, `SELECT DISTINCT j.project_id, COALESCE(u.owner_id, m.owner_id) AS owner_id, j.issue_id
		FROM agent_jobs j
		JOIN users u ON u.id = j.agent_id
		LEFT JOIN users m ON m.id = u.program_of
		WHERE j.project_id IN (?) AND j.issue_id IS NOT NULL
			AND COALESCE(u.owner_id, m.owner_id) IS NOT NULL
			AND (j.state = 'running' OR (j.state = 'queued' AND j.handed_at IS NOT NULL))`, projectIDs); err != nil {
		return nil, err
	}
	for _, po := range poRows {
		if po.OwnerID == "" {
			continue
		}
		k := noNextProjOwnerKey{po.ProjectID, po.OwnerID}
		if d.projectOwnerIssues[k] == nil {
			d.projectOwnerIssues[k] = map[string]bool{}
		}
		d.projectOwnerIssues[k][po.IssueID] = true
	}

	// Check Kura day/month token limits for queued jobs waiting on them (even when not_before is NULL).
	for _, j := range openJobs {
		if j.State != jobQueued || j.HandedAt != nil || j.AgentID == nil || !oneOf(j.WaitCause, waitCauseDayLimit, waitCauseMonthLimit) {
			continue
		}
		mid := mainIDOf(*j.AgentID)
		sRow := d.setups[mid]
		row := issueByID[j.IssueID]
		owner := ""
		if j.RunnerID != nil {
			if r, ok := d.runners[*j.RunnerID]; ok {
				owner = r.UserID
			}
		}
		if owner == "" {
			var oErr error
			owner, oErr = agentOwner(ctx, q, mid)
			if oErr != nil {
				return nil, oErr
			}
		}
		tok, err := tokenLimitState(ctx, q, AgentSetup{AgentID: mid, MaxDayTokens: sRow.MaxDayTokens}, Project{ID: row.ProjectID, AgentsMonthTokens: row.AgentsMonthTokens}, owner, time.UnixMilli(nowMs))
		if err != nil {
			return nil, err
		}
		if tok.Cause != "" && tok.ResumeAt > nowMs {
			d.tokenLimited[j.ID] = true
		}
	}

	// Meaningful issue events for since_at (ignoring description, label, estimate, sprint, and link edits).
	var evRows []struct {
		IssueID   string `db:"issue_id"`
		ChangedAt int64  `db:"changed_at"`
	}
	if err := q.SelectIn(ctx, &evRows, `SELECT issue_id, MAX(created_at) AS changed_at
		FROM events
		WHERE issue_id IN (?)
			AND (field IN ('status_id', 'assignee_id', 'agent_state')
				OR kind IN ('issue.pull_followed', 'issue.pull_outside_commit', 'agent.ci_exhausted', 'issue.merge_refused', 'issue.review_needed'))
		GROUP BY issue_id`, issueIDs); err != nil {
		return nil, err
	}
	for _, ev := range evRows {
		d.lastIssueEvents[ev.IssueID] = ev.ChangedAt
	}

	// Open holding questions and latest closed/answered question time.
	var qRows []string
	if err := q.SelectIn(ctx, &qRows, `SELECT DISTINCT issue_id FROM questions WHERE issue_id IN (?) AND state = 'open' AND holds`, issueIDs); err != nil {
		return nil, err
	}
	for _, id := range qRows {
		d.openQuestions[id] = true
	}
	var qClosed []struct {
		IssueID  string `db:"issue_id"`
		ClosedAt int64  `db:"closed_at"`
	}
	if err := q.SelectIn(ctx, &qClosed, `SELECT issue_id, MAX(closed_at) AS closed_at FROM questions WHERE issue_id IN (?) AND closed_at IS NOT NULL GROUP BY issue_id`, issueIDs); err != nil {
		return nil, err
	}
	for _, qc := range qClosed {
		d.answeredQs[qc.IssueID] = qc.ClosedAt
	}

	// Holding open blockers.
	var bRows []string
	if err := q.SelectIn(ctx, &bRows, `SELECT DISTINCT l.target_id
		FROM issue_links l JOIN issues b ON b.id = l.source_id
		WHERE l.target_id IN (?) AND l.kind = 'blocks' AND b.resolved_at IS NULL AND b.deleted_at IS NULL AND `+holdingBlockerSQL("b.id"), issueIDs); err != nil {
		return nil, err
	}
	for _, id := range bRows {
		d.openBlockers[id] = true
	}

	// Open sub-issues outside the backlog.
	var subRows []string
	if err := q.SelectIn(ctx, &subRows, `SELECT DISTINCT ch.parent_id
		FROM issues ch JOIN statuses cst ON cst.id = ch.status_id
		WHERE ch.parent_id IN (?) AND ch.resolved_at IS NULL AND ch.archived_at IS NULL AND ch.deleted_at IS NULL AND cst.category <> 'backlog'`, issueIDs); err != nil {
		return nil, err
	}
	for _, id := range subRows {
		d.openSubIssues[id] = true
	}

	// Open and recently-resolved lead_stuck_events (open includes escalated rows until resolved).
	var stuckRows []string
	if err := q.SelectIn(ctx, &stuckRows, `SELECT DISTINCT issue_id FROM lead_stuck_events WHERE issue_id IN (?) AND resolved_at IS NULL`, issueIDs); err != nil {
		return nil, err
	}
	for _, id := range stuckRows {
		d.openStuck[id] = true
	}
	var stuckRes []struct {
		IssueID    string `db:"issue_id"`
		ResolvedAt int64  `db:"resolved_at"`
	}
	if err := q.SelectIn(ctx, &stuckRes, `SELECT issue_id, MAX(resolved_at) AS resolved_at FROM lead_stuck_events WHERE issue_id IN (?) AND resolved_at IS NOT NULL GROUP BY issue_id`, issueIDs); err != nil {
		return nil, err
	}
	for _, sr := range stuckRes {
		d.resolvedStuck[sr.IssueID] = sr.ResolvedAt
	}

	// Active talk waiters on issues in this page.
	var twRows []noNextTalkWaiterRow
	if err := q.SelectIn(ctx, &twRows, `SELECT issue_id, deadline_at FROM talk_waiters WHERE issue_id IN (?) AND state = 'waiting'`, issueIDs); err != nil {
		return nil, err
	}
	for _, tw := range twRows {
		d.talkWaiters[tw.IssueID] = append(d.talkWaiters[tw.IssueID], tw)
	}

	return d, nil
}

func (d *noNextPageData) mainAgentID(userID string) string {
	if u, ok := d.users[userID]; ok {
		return u.mainID()
	}
	return userID
}

func (d *noNextPageData) agentOwnerID(agentID string) string {
	if agentID == "" {
		return ""
	}
	u, ok := d.users[agentID]
	if !ok || u.Kind != "agent" {
		return ""
	}
	if u.OwnerID != nil && *u.OwnerID != "" {
		return *u.OwnerID
	}
	if u.ProgramOf != nil && *u.ProgramOf != "" {
		if m, ok := d.users[*u.ProgramOf]; ok && m.OwnerID != nil {
			return *m.OwnerID
		}
	}
	return ""
}

func (d *noNextPageData) hasTeamRunner(projectID, userID string, requireEnabled bool) bool {
	if userID == "" {
		return false
	}
	mid := d.mainAgentID(userID)
	u, ok := d.users[mid]
	if !ok || u.Kind != "agent" || u.Disabled != nil {
		return false
	}
	if !d.teamMembers[projectID][mid] {
		return false
	}
	setup, ok := d.setups[mid]
	if !ok || setup.RunnerID == nil || *setup.RunnerID == "" {
		return false
	}
	if requireEnabled && !setup.Enabled {
		return false
	}
	_, ok = d.runners[*setup.RunnerID]
	return ok
}

func (d *noNextPageData) runnerActiveOrReported(runnerID string, nowMs int64) (paused bool, reportedAway bool, quiet bool, online bool) {
	r, ok := d.runners[runnerID]
	if !ok {
		return false, false, false, false
	}
	if r.PausedAt != nil {
		return true, false, false, false
	}
	online = r.LastSeenAt != nil && nowMs-*r.LastSeenAt <= runnerOnlineWindow.Milliseconds()
	if !online {
		return false, r.MissingNotifiedAt != nil, false, false
	}
	qh := fromJSON[QuietHours](r.QuietHours)
	quiet, _ = inQuietHours(qh, location(r.OwnerTimeZone), time.UnixMilli(nowMs))
	return false, false, quiet, true
}

func (d *noNextPageData) isGitActionActive(act noNextGitActionRow, nowMs, overdueCutoff int64) bool {
	if act.State != "queued" && act.State != "sent" {
		return false
	}
	if act.Held {
		return true
	}
	if act.RunnerID != "" {
		paused, reportedAway, quiet, _ := d.runnerActiveOrReported(act.RunnerID, nowMs)
		if paused || reportedAway || quiet {
			return true
		}
	}
	if act.State == "queued" {
		return act.NotBefore > overdueCutoff
	}
	return act.UpdatedAt > overdueCutoff
}

func reviewHeadCoversPR(revHead, prHead string, followedFrom map[string]string) bool {
	if revHead == "" || prHead == "" {
		return false
	}
	cur := prHead
	seen := map[string]bool{}
	for steps := 0; cur != revHead; steps++ {
		if steps >= maxMergeOnlyCommits || seen[cur] {
			return false
		}
		seen[cur] = true
		prev, ok := followedFrom[cur]
		if !ok || prev == "" {
			return false
		}
		cur = prev
	}
	return true
}

func (d *noNextPageData) isReviewOKForPR(latestRev *noNextReviewRow, pr *noNextPRRow) bool {
	if latestRev == nil || pr == nil || latestRev.Verdict != "ok" {
		return false
	}
	return reviewHeadCoversPR(latestRev.HeadSHA, pr.HeadSHA, d.followedMerges[noNextPRRef{pr.IssueID, pr.RepoID, pr.PRNumber}])
}

func (d *noNextPageData) isPREligibleForBeforeMergeLine(row noNextIssueRow, pr *noNextPRRow, mw *noNextMergeWakeRow, latestRev *noNextReviewRow) bool {
	if pr == nil || row.AgentsFollow == followNever || row.AgentsRights != rightsFull {
		return false
	}
	if pr.State != "open" || pr.BuildState == nil || *pr.BuildState != "passed" {
		return false
	}
	if pr.TargetBranch == "" || pr.Base != pr.TargetBranch {
		return false
	}
	if pr.BasePRNumber != nil || (pr.MergeRefusedHead == pr.HeadSHA && pr.HeadSHA != "") {
		return false
	}
	if mw != nil && mw.StoppedByPerson {
		return false
	}
	if latestRev != nil && latestRev.Verdict == "changes" {
		return false
	}
	switch row.AgentsMerge {
	case mergeTopAgent:
		if !d.isReviewOKForPR(latestRev, pr) {
			return false
		}
		if mw == nil {
			return true
		}
		if mw.RefusedAt != nil || mw.AutoTries >= maxMergeAutoTries {
			return false
		}
		if mw.HoldKind == "" && shouldFollowBeforeMergeWake(true, mw.WakeKind, mw.AutoTries, mw.RefusedAt, mw.StoppedByPerson) {
			return true
		}
		return oneOf(mw.HoldKind, "", "follow") && oneOf(mw.WakeKind, "", "release") && d.deferredBeforeMerge[noNextPRKey{pr.RepoID, pr.PRNumber, pr.HeadSHA}]
	case mergeAuto:
		if row.AgentsMergeReviewed && deref(row.AgentsReviewerID) == "" {
			return false
		}
		if deref(row.AgentsReviewerID) != "" && !d.isReviewOKForPR(latestRev, pr) {
			return false
		}
		return true
	default:
		return false
	}
}

func (d *noNextPageData) isJobNextEvent(projectID string, agentsAtOnce int64, j noNextJobRow, nowMs, overdueCutoff int64) bool {
	switch j.State {
	case jobRunning, jobWaiting:
		return true
	case jobQueued:
		if j.HandedAt != nil {
			return true
		}
		if oneOf(j.WaitCause, waitCauseSignedOut, waitCauseProgramMissing, waitCauseSandbox) {
			return true
		}
		if d.tokenLimited[j.ID] {
			return true
		}
		online := true
		waitingForSlot := false
		if j.RunnerID != nil && *j.RunnerID != "" {
			paused, reportedAway, quiet, rOnline := d.runnerActiveOrReported(*j.RunnerID, nowMs)
			if paused || reportedAway || quiet {
				return true
			}
			online = rOnline
			// The update comes by itself for a day. After that somebody has to act.
			if j.Detail == waitPushRunner {
				return !pushRunnerOverdue(j.Detail, j.RunnerWaitAt, nowMs)
			}
			r := d.runners[*j.RunnerID]
			if r.DrainInstance != "" && j.Instance == r.DrainInstance {
				return true
			}
			if r.MaxJobs > 0 && d.runnerActive[r.ID] >= r.MaxJobs {
				waitingForSlot = true
			}
			if ps, ok := d.programStates[noNextProgKey{*j.RunnerID, j.Program}]; ok {
				if ps.SignedOut && ps.SignedOutNotifiedAt != nil {
					return true
				}
				if ps.LimitUntil != nil && *ps.LimitUntil > overdueCutoff {
					return true
				}
			}
			model := j.Model
			if model == "" && j.AgentID != nil {
				mid := d.mainAgentID(*j.AgentID)
				if tm := d.teamModels[projectID+":"+mid]; tm != "" {
					model = tm
				} else if s, ok := d.setups[mid]; ok {
					model = s.Model
				}
			}
			if model != "" {
				if ml, ok := d.modelLimits[noNextModelKey{*j.RunnerID, j.Program, model}]; ok && ml.LimitUntil != nil && *ml.LimitUntil > overdueCutoff {
					return true
				}
			}
		}
		if j.AgentID != nil && *j.AgentID != "" {
			mid := d.mainAgentID(*j.AgentID)
			if s, ok := d.setups[mid]; ok && s.AtOnce > 0 && d.agentActive[mid] >= s.AtOnce {
				waitingForSlot = true
			}
			if agentsAtOnce > 0 {
				if ownerID := d.agentOwnerID(*j.AgentID); ownerID != "" {
					activeIssues := d.projectOwnerIssues[noNextProjOwnerKey{projectID, ownerID}]
					cnt := int64(len(activeIssues))
					if activeIssues[j.IssueID] {
						cnt--
					}
					if cnt >= agentsAtOnce {
						waitingForSlot = true
					}
				}
			}
		}
		if j.NotBefore != nil {
			if *j.NotBefore > overdueCutoff {
				return true
			}
			return online && waitingForSlot
		}
		if oneOf(j.WaitCause, waitCauseLimit, waitCauseDayLimit, waitCauseMonthLimit) {
			return online && waitingForSlot
		}
		return online
	default:
		return false
	}
}

func evaluateNoNextIssue(row noNextIssueRow, d *noNextPageData, nowMs, overdueCutoff int64) (NoNextEventFind, int64, noNextEvalResult) {
	st := Status{
		ID:             row.StatusID,
		Name:           row.StatusName,
		Category:       row.StatusCategory,
		Slug:           row.StatusSlug,
		WaitsForPerson: row.WaitsForPerson,
	}
	var assigneeID, assigneeKind string
	assigneeHuman := false
	assigneePaused := false
	assignedToTeamRunner := false
	if row.AssigneeID != nil && *row.AssigneeID != "" {
		assigneeID = *row.AssigneeID
		if u, ok := d.users[assigneeID]; ok {
			assigneeKind = u.Kind
			if u.Kind == "human" {
				assigneeHuman = true
			} else if u.Kind == "agent" {
				assignedToTeamRunner = d.hasTeamRunner(row.ProjectID, assigneeID, true)
				if main, ok := d.users[u.mainID()]; ok && main.PausedAt != nil {
					assigneePaused = true
				}
			}
		}
	}
	if assigneeHuman {
		return NoNextEventFind{}, 0, noNextCovered
	}

	prs := d.prs[row.ID]
	var revPtr *noNextReviewRow
	if latestRev, hasRev := d.latestReviews[row.ID]; hasRev {
		revPtr = &latestRev
	}
	reviewerIsTeamRunner := row.AgentsReviewerID != nil && d.hasTeamRunner(row.ProjectID, *row.AgentsReviewerID, false)
	mergerIsTeamRunner := false
	if row.AgentsMerge == mergeTopAgent && row.AgentsRights == rightsFull {
		for _, topID := range d.topTeamAgents[row.ProjectID] {
			if d.hasTeamRunner(row.ProjectID, topID, false) {
				mergerIsTeamRunner = true
				break
			}
		}
	}
	prNeedsAgentReview := isReviewStatus(st) && reviewerIsTeamRunner
	anyPRNeedsMerge := false
	for i := range prs {
		pr := &prs[i]
		_, hasMW := d.mergeWakes[noNextPRKey{pr.RepoID, pr.PRNumber, pr.HeadSHA}]
		if d.isReviewOKForPR(revPtr, pr) || hasMW {
			anyPRNeedsMerge = true
			break
		}
	}
	prNeedsAgentMerge := mergerIsTeamRunner && anyPRNeedsMerge
	inScope := assignedToTeamRunner || (len(prs) > 0 && (prNeedsAgentReview || prNeedsAgentMerge))
	if !inScope {
		return NoNextEventFind{}, 0, noNextCovered
	}

	// 1. Issue-level next events.
	for _, j := range d.openJobs[row.ID] {
		if d.isJobNextEvent(row.ProjectID, row.AgentsAtOnce, j, nowMs, overdueCutoff) {
			return NoNextEventFind{}, 0, noNextCovered
		}
	}
	if lastJob, ok := d.lastJobs[row.ID]; ok && lastJob.State == jobFailed {
		// Shown to people in Needs you unless held in lead_stuck_events (checked below too).
		return NoNextEventFind{}, 0, noNextCovered
	}
	if d.openQuestions[row.ID] || d.openBlockers[row.ID] || d.openSubIssues[row.ID] || d.openStuck[row.ID] {
		return NoNextEventFind{}, 0, noNextCovered
	}
	for _, tw := range d.talkWaiters[row.ID] {
		if tw.DeadlineAt > overdueCutoff {
			return NoNextEventFind{}, 0, noNextCovered
		}
	}
	// A waits_for_person status stays silent unless an agent reviewer or merger owes a step there.
	// Kura starts agent reviews on all in_progress waits_for_person statuses via isReviewStatus.
	namedReview := st.Category == inProgress && (st.Slug == "in-review" || oneOf(strings.ToLower(st.Name), "in review", "review"))
	if st.WaitsForPerson {
		if !isReviewStatus(st) {
			return NoNextEventFind{}, 0, noNextCovered
		}
		if !reviewerIsTeamRunner && !prNeedsAgentMerge {
			return NoNextEventFind{}, 0, noNextCovered
		}
		if !namedReview && len(prs) == 0 {
			return NoNextEventFind{}, 0, noNextCovered
		}
	}

	for _, act := range d.activeActions[row.ID] {
		if d.isGitActionActive(act, nowMs, overdueCutoff) {
			return NoNextEventFind{}, 0, noNextCovered
		}
	}

	// 2. Pull-request-level checks.
	var primaryPR *noNextPRRow
	var primaryMW *noNextMergeWakeRow
	allPRsCovered := len(prs) > 0
	for i := range prs {
		pr := &prs[i]
		var mw *noNextMergeWakeRow
		if m, ok := d.mergeWakes[noNextPRKey{pr.RepoID, pr.PRNumber, pr.HeadSHA}]; ok {
			mw = &m
		}
		covered := false
		if pr.BuildState != nil && *pr.BuildState == "running" {
			covered = true
		} else if pr.MergeClaimedHead == pr.HeadSHA && pr.MergeClaimedAt != nil && *pr.MergeClaimedAt > nowMs-mergeClaimLease.Milliseconds() {
			covered = true
		} else if pr.BasePRNumber != nil && pr.BasePRState != nil && oneOf(*pr.BasePRState, "open", "draft") {
			covered = true
		} else if pr.MergeRefusedHead == pr.HeadSHA && pr.HeadSHA != "" {
			covered = true
		} else if d.isPREligibleForBeforeMergeLine(row, pr, mw, revPtr) {
			if line, ok := d.beforeMergeLines[noNextRepoBranch{pr.RepoID, pr.TargetBranch}]; ok && line.Active && line.ActivePR != pr.PRNumber {
				covered = true
			}
		}
		if !covered && mw != nil {
			if mw.StoppedByPerson {
				covered = true
			} else if mw.HoldKind == "release" && mw.WaitReleaseID != nil && *mw.WaitReleaseID != "" && deref(mw.ReleaseState) == "planned" {
				covered = true
			} else if mw.HoldKind == "reason" && mw.AutoTries < maxMergeAutoTries {
				due := effectiveReasonHoldDue(*mw)
				if due > overdueCutoff {
					covered = true
				}
			} else if mw.HoldKind == "follow" {
				for _, act := range d.activeActions[row.ID] {
					if (mw.FollowActionID != nil && *mw.FollowActionID != "" && act.ID == *mw.FollowActionID) ||
						(act.RepoID == mw.RepoID && act.PRNumber == mw.PRNumber && act.Kind == "follow" && act.ExpectedHead == mw.HeadSHA) {
						if d.isGitActionActive(act, nowMs, overdueCutoff) {
							covered = true
							break
						}
					}
				}
			} else if mw.HoldKind == "" && mw.WakeDueAt != nil && mw.RefusedAt == nil && mw.AutoTries < maxMergeAutoTries && *mw.WakeDueAt > overdueCutoff {
				covered = true
			}
			if !covered && mw.AutoTries >= maxMergeAutoTries && mw.NamedAt != nil && nowMs-*mw.NamedAt < leadWaitingNameTTL.Milliseconds() {
				covered = true
			}
		}
		if !covered {
			approvedForHead := d.isReviewOKForPR(revPtr, pr)
			personMerges := row.AgentsMerge == mergePerson || row.AgentsRights != rightsFull
			personReviews := !reviewerIsTeamRunner
			checksFailed := pr.BuildState != nil && *pr.BuildState == "failed"
			needsMergeHere := mergerIsTeamRunner && (approvedForHead || mw != nil)
			if !assignedToTeamRunner && !prNeedsAgentReview && !needsMergeHere {
				covered = true
			} else if approvedForHead && personMerges && !checksFailed {
				covered = true
			} else if isReviewStatus(st) && personReviews && (revPtr == nil || revPtr.Verdict != "changes") && !needsMergeHere {
				covered = true
			}
		}
		if !covered {
			allPRsCovered = false
			if primaryPR == nil {
				primaryPR = pr
				primaryMW = mw
			}
		}
	}
	if allPRsCovered {
		return NoNextEventFind{}, 0, noNextCovered
	}
	if primaryPR == nil && len(prs) > 0 {
		primaryPR = &prs[0]
		if m, ok := d.mergeWakes[noNextPRKey{primaryPR.RepoID, primaryPR.PRNumber, primaryPR.HeadSHA}]; ok {
			primaryMW = &m
		}
	}

	// If the assignee is paused by a person and no unpaused reviewer/merger owes a step on a PR, treat as paused.
	if assigneePaused {
		reviewerUnpaused := false
		if prNeedsAgentReview && row.AgentsReviewerID != nil {
			if ru, ok := d.users[d.mainAgentID(*row.AgentsReviewerID)]; ok && ru.PausedAt == nil {
				if !d.isReviewOKForPR(revPtr, primaryPR) {
					reviewerUnpaused = true
				}
			}
		}
		mergerUnpaused := false
		if prNeedsAgentMerge && d.isReviewOKForPR(revPtr, primaryPR) {
			for _, topID := range d.topTeamAgents[row.ProjectID] {
				if d.hasTeamRunner(row.ProjectID, topID, false) {
					if tu, ok := d.users[topID]; ok && tu.PausedAt == nil {
						mergerUnpaused = true
						break
					}
				}
			}
		}
		if !reviewerUnpaused && !mergerUnpaused {
			return NoNextEventFind{}, 0, noNextCovered
		}
	}

	// 3. Compute since_at and report waiting if still inside the 30-minute grace window.
	var lastJob *noNextJobRow
	if lj, ok := d.lastJobs[row.ID]; ok {
		lastJob = &lj
	}
	var rw *noNextReviewWakeRow
	if r, ok := d.reviewWakes[row.ID]; ok {
		rw = &r
	}
	var lastAct *noNextGitActionRow
	if a, ok := d.lastActions[row.ID]; ok {
		lastAct = &a
	}

	sinceAt, overdueNotes := computeNoNextSinceAt(row, d, lastJob, primaryPR, primaryMW, rw, revPtr, lastAct, nowMs, overdueCutoff)
	if sinceAt <= 0 || nowMs-sinceAt < noNextEventDelay.Milliseconds() {
		return NoNextEventFind{}, sinceAt, noNextWaiting
	}

	stepKind, stepAgentID := determineNoNextStep(st, d, row, assigneeID, assignedToTeamRunner, primaryPR, primaryMW, rw, revPtr, reviewerIsTeamRunner, mergerIsTeamRunner, prNeedsAgentReview, prNeedsAgentMerge)
	find := NoNextEventFind{
		IssueID:        row.ID,
		IssueKey:       row.IssueKey,
		ProjectID:      row.ProjectID,
		Outside:        row.Outside,
		SinceAt:        sinceAt,
		Missing:        describeNoNextEvent(st, d, primaryPR, primaryMW, rw, revPtr, lastJob, lastAct, reviewerIsTeamRunner, mergerIsTeamRunner, overdueCutoff, overdueNotes),
		StatusID:       row.StatusID,
		StatusName:     row.StatusName,
		StatusCategory: row.StatusCategory,
		AssigneeID:     assigneeID,
		AssigneeKind:   assigneeKind,
		StepKind:       stepKind,
		StepAgentID:    stepAgentID,
	}
	if lastJob != nil {
		find.LastJobID = lastJob.ID
		find.LastJobState = lastJob.State
		find.LastJobReason = lastJob.Reason
	}
	if primaryPR != nil {
		find.PRRepoID = primaryPR.RepoID
		find.PRNumber = primaryPR.PRNumber
		find.PRHeadSHA = primaryPR.HeadSHA
		find.PRBuildState = deref(primaryPR.BuildState)
	}
	if revPtr != nil {
		find.ReviewVerdict = revPtr.Verdict
	}
	if primaryMW != nil {
		snap := mergeWakeSnapshot{
			RepoID:          primaryMW.RepoID,
			PRNumber:        primaryMW.PRNumber,
			HeadSHA:         primaryMW.HeadSHA,
			JobID:           deref(primaryMW.JobID),
			Attempts:        primaryMW.Attempts,
			RefusedAt:       primaryMW.RefusedAt,
			HoldKind:        primaryMW.HoldKind,
			HasHoldReason:   primaryMW.HasHoldReason,
			WaitReleaseID:   deref(primaryMW.WaitReleaseID),
			HeldAt:          primaryMW.HeldAt,
			FollowActionID:  deref(primaryMW.FollowActionID),
			AutoTries:       primaryMW.AutoTries,
			WakeDueAt:       primaryMW.WakeDueAt,
			WakeKind:        primaryMW.WakeKind,
			StoppedByPerson: primaryMW.StoppedByPerson,
			NamedAt:         primaryMW.NamedAt,
			CreatedAt:       primaryMW.CreatedAt,
			UpdatedAt:       primaryMW.UpdatedAt,
		}
		find.MergeWakeJSON = toJSON(snap)
	}
	if rw != nil {
		snap := reviewWakeSnapshot{
			IssueID:    rw.IssueID,
			ProjectID:  rw.ProjectID,
			ReviewerID: rw.ReviewerID,
			RuleRunID:  deref(rw.RuleRunID),
			CreatedAt:  rw.CreatedAt,
			UpdatedAt:  rw.UpdatedAt,
		}
		find.ReviewWakeJSON = toJSON(snap)
	}
	return find, sinceAt, noNextFound
}

func effectiveReasonHoldDue(mw noNextMergeWakeRow) int64 {
	if mw.WakeDueAt != nil {
		return *mw.WakeDueAt
	}
	baseAt := mw.UpdatedAt
	if mw.HeldAt != nil {
		baseAt = *mw.HeldAt
	}
	return baseAt + mergeAutoRetryDelay(mw.AutoTries).Milliseconds()
}

func computeNoNextSinceAt(
	row noNextIssueRow,
	d *noNextPageData,
	lastJob *noNextJobRow,
	pr *noNextPRRow,
	mw *noNextMergeWakeRow,
	rw *noNextReviewWakeRow,
	latestRev *noNextReviewRow,
	lastAct *noNextGitActionRow,
	nowMs, overdueCutoff int64,
) (int64, []string) {
	var since int64
	var overdueNotes []string
	bump := func(ts int64) {
		if ts > 0 && ts <= nowMs && ts > since {
			since = ts
		}
	}
	bump(row.CreatedAt)
	if evAt, ok := d.lastIssueEvents[row.ID]; ok {
		bump(evAt)
	}
	if row.AgentStateAt != nil && !oneOf(deref(row.AgentState), agentQuiet, agentNotStarted) {
		bump(*row.AgentStateAt)
	}
	if lastJob != nil {
		switch {
		case lastJob.EndedAt != nil:
			bump(*lastJob.EndedAt)
		case lastJob.StartedAt != nil:
			bump(*lastJob.StartedAt)
		default:
			bump(lastJob.CreatedAt)
		}
	}
	for _, j := range d.openJobs[row.ID] {
		if j.State == jobQueued && j.NotBefore != nil && *j.NotBefore <= overdueCutoff {
			bump(*j.NotBefore)
			overdueNotes = append(overdueNotes, "queued job start time passed")
		} else if j.State == jobQueued && j.RunnerID != nil {
			if r, ok := d.runners[*j.RunnerID]; ok && r.LastSeenAt != nil && r.MissingNotifiedAt == nil && nowMs-*r.LastSeenAt > runnerOnlineWindow.Milliseconds() {
				bump(*r.LastSeenAt)
				overdueNotes = append(overdueNotes, "runner is away and not reported")
			}
		}
	}
	if pr != nil && pr.HeadSeenAt != nil {
		bump(*pr.HeadSeenAt)
	}
	if d.isPREligibleForBeforeMergeLine(row, pr, mw, latestRev) {
		if line, ok := d.beforeMergeLines[noNextRepoBranch{pr.RepoID, pr.TargetBranch}]; ok && !line.Active {
			bump(line.freedAtFor(pr.PRNumber))
		}
	}
	if mw != nil {
		overdueWake := false
		if mw.HoldKind == "reason" && mw.AutoTries < maxMergeAutoTries {
			due := effectiveReasonHoldDue(*mw)
			if due <= overdueCutoff {
				bump(due)
				overdueWake = true
			}
		} else if mw.HoldKind == "" && mw.WakeDueAt != nil && mw.RefusedAt == nil && mw.AutoTries < maxMergeAutoTries && *mw.WakeDueAt <= overdueCutoff {
			bump(*mw.WakeDueAt)
			overdueWake = true
		}
		if mw.AutoTries >= maxMergeAutoTries && mw.NamedAt != nil {
			expiry := *mw.NamedAt + leadWaitingNameTTL.Milliseconds()
			if expiry <= nowMs {
				bump(expiry)
				overdueWake = true
				overdueNotes = append(overdueNotes, "named merge notice expired")
			}
		}
		if !overdueWake {
			bump(mw.UpdatedAt)
		}
	}
	if rw != nil {
		bump(rw.UpdatedAt)
	}
	if latestRev != nil {
		bump(latestRev.CreatedAt)
	}
	for _, act := range d.activeActions[row.ID] {
		if act.State == "queued" && act.NotBefore <= overdueCutoff {
			bump(act.NotBefore)
			overdueNotes = append(overdueNotes, "update merge start time passed")
		} else if act.State == "sent" && act.UpdatedAt <= overdueCutoff {
			bump(act.UpdatedAt)
			overdueNotes = append(overdueNotes, "update merge sent with no answer")
		}
	}
	if lastAct != nil && lastAct.State != "queued" && lastAct.State != "sent" {
		bump(lastAct.UpdatedAt)
	}
	if closedAt, ok := d.answeredQs[row.ID]; ok {
		bump(closedAt)
	}
	if resAt, ok := d.resolvedStuck[row.ID]; ok {
		bump(resAt)
	}
	for _, tw := range d.talkWaiters[row.ID] {
		if tw.DeadlineAt <= overdueCutoff {
			bump(tw.DeadlineAt)
			overdueNotes = append(overdueNotes, "talk waiter deadline passed")
		}
	}
	return since, overdueNotes
}

func describeNoNextEvent(
	st Status,
	d *noNextPageData,
	pr *noNextPRRow,
	mw *noNextMergeWakeRow,
	rw *noNextReviewWakeRow,
	latestRev *noNextReviewRow,
	lastJob *noNextJobRow,
	lastAct *noNextGitActionRow,
	reviewerIsTeamRunner, mergerIsTeamRunner bool,
	overdueCutoff int64,
	overdueNotes []string,
) string {
	var parts []string
	parts = append(parts, noNextStatusLabel(st))
	if pr != nil {
		prState := pr.State
		if prState == "" {
			prState = "open"
		}
		prText := fmt.Sprintf("pull request #%d %s", pr.PRNumber, prState)
		switch deref(pr.BuildState) {
		case "passed":
			prText += " and green"
		case "failed":
			prText += " and failing"
		case "":
			prText += " with no checks reported"
		}
		parts = append(parts, prText)
		reviewOKForPR := d.isReviewOKForPR(latestRev, pr)
		if latestRev != nil && latestRev.HeadSHA == pr.HeadSHA {
			parts = append(parts, "verdict "+latestRev.Verdict)
		} else if reviewOKForPR {
			parts = append(parts, "verdict ok (followed update)")
		} else if latestRev != nil {
			parts = append(parts, "verdict "+latestRev.Verdict+" on older head")
		} else {
			parts = append(parts, "no verdict")
		}
		if mw != nil {
			switch {
			case mw.HoldKind == "" && mw.WakeDueAt == nil && mw.WakeKind == "":
				parts = append(parts, "merge wake has no hold and no due time")
			case mw.HoldKind == "release":
				parts = append(parts, "release hold is no longer planned")
			case mw.HoldKind == "reason":
				parts = append(parts, "reason hold ran out")
			case mw.HoldKind == "follow":
				parts = append(parts, "follow hold has no active update merge")
			case mw.WakeDueAt != nil && *mw.WakeDueAt <= overdueCutoff:
				parts = append(parts, "merge wake due time passed")
			case mw.WakeKind != "":
				parts = append(parts, "merge wake ("+mw.WakeKind+") started no job")
			}
			if mw.AutoTries >= maxMergeAutoTries && mw.NamedAt == nil {
				parts = append(parts, "automatic merge tries used up and not named")
			}
		}
		if lastAct != nil && lastAct.Kind == "follow" && lastAct.State == "done" && lastAct.Detail == "conflict" {
			parts = append(parts, "update merge ended in conflict")
		}
		if rw != nil {
			parts = append(parts, "owed review waits for no open job")
		}
		if isReviewStatus(st) && reviewerIsTeamRunner && !reviewOKForPR {
			parts = append(parts, "no review job")
		}
		if mergerIsTeamRunner && (reviewOKForPR || mw != nil) {
			parts = append(parts, "no merge job")
		}
	} else {
		if rw != nil {
			parts = append(parts, "owed review waits for no open job")
		} else if isReviewStatus(st) && reviewerIsTeamRunner && (latestRev == nil || latestRev.Verdict != "ok") {
			parts = append(parts, "no pull request, no verdict, no review job")
		} else if lastJob != nil {
			parts = append(parts, fmt.Sprintf("last job %s (%s), no open job", lastJob.State, lastJob.Reason))
		} else {
			parts = append(parts, "no open job")
		}
	}
	for _, note := range overdueNotes {
		if !slices.Contains(parts, note) {
			parts = append(parts, note)
		}
	}
	return strings.Join(parts, ", ")
}

func noNextStatusLabel(st Status) string {
	lower := strings.ToLower(strings.TrimSpace(st.Name))
	if oneOf(lower, "todo", "to do", "in progress", "in review", "review", "doing") {
		return lower
	}
	return strings.ReplaceAll(st.Category, "_", " ")
}

func determineNoNextStep(
	st Status,
	d *noNextPageData,
	row noNextIssueRow,
	assigneeID string,
	assignedToTeamRunner bool,
	primaryPR *noNextPRRow,
	primaryMW *noNextMergeWakeRow,
	rw *noNextReviewWakeRow,
	revPtr *noNextReviewRow,
	reviewerIsTeamRunner, mergerIsTeamRunner, prNeedsAgentReview, prNeedsAgentMerge bool,
) (string, string) {
	if primaryPR != nil {
		reviewOKForPR := d.isReviewOKForPR(revPtr, primaryPR)
		checksFailed := primaryPR.BuildState != nil && *primaryPR.BuildState == "failed"
		revChanges := revPtr != nil && revPtr.HeadSHA == primaryPR.HeadSHA && revPtr.Verdict == "changes"
		needsReview := isReviewStatus(st) && reviewerIsTeamRunner && !reviewOKForPR && !checksFailed && !revChanges
		switch {
		case mergerIsTeamRunner && reviewOKForPR && (!checksFailed || !assignedToTeamRunner):
			return noNextStepMerge, ""
		case needsReview:
			return noNextStepReview, d.mainAgentID(*row.AgentsReviewerID)
		case mergerIsTeamRunner && primaryMW != nil && !checksFailed && !revChanges:
			return noNextStepMerge, ""
		case assignedToTeamRunner:
			return noNextStepWork, d.mainAgentID(assigneeID)
		case rw != nil && d.hasTeamRunner(row.ProjectID, rw.ReviewerID, false):
			return noNextStepReview, d.mainAgentID(rw.ReviewerID)
		case prNeedsAgentReview:
			return noNextStepReview, d.mainAgentID(*row.AgentsReviewerID)
		case prNeedsAgentMerge:
			return noNextStepMerge, ""
		}
		return "", ""
	}
	switch {
	case rw != nil && d.hasTeamRunner(row.ProjectID, rw.ReviewerID, false):
		return noNextStepReview, d.mainAgentID(rw.ReviewerID)
	case assignedToTeamRunner:
		return noNextStepWork, d.mainAgentID(assigneeID)
	case isReviewStatus(st) && reviewerIsTeamRunner && (revPtr == nil || revPtr.Verdict != "ok"):
		return noNextStepReview, d.mainAgentID(*row.AgentsReviewerID)
	}
	return "", ""
}

func (s *Service) sweepLeadNoNextEvents(ctx context.Context, now time.Time) error {
	scan, err := findNoNextEventState(ctx, s.DB, now)
	if err != nil {
		return err
	}
	nowMs := now.UnixMilli()
	foundByIssue := make(map[string]NoNextEventFind, len(scan.finds))
	for _, f := range scan.finds {
		foundByIssue[f.IssueID] = f
	}

	// Close open finds whose issue now has a next event, left scope, ended,
	// or had a newer meaningful event after found_at (so a later stall is a new find).
	// Also advance seen_rounds for still-present finds while below noNextMinRoundsToTell.
	lastID := ""
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		var page []struct {
			ID          string  `db:"id"`
			ProjectID   string  `db:"project_id"`
			IssueID     string  `db:"issue_id"`
			FoundAt     int64   `db:"found_at"`
			SeenRounds  int64   `db:"seen_rounds"`
			EscalatedAt *int64  `db:"escalated_at"`
			WokenAt     *int64  `db:"woken_at"`
			StepKind    string  `db:"step_kind"`
			StepAgentID *string `db:"step_agent_id"`
			Missing     string  `db:"missing"`
		}
		var f filter
		f.add(`resolved_at IS NULL`)
		if lastID != "" {
			f.add(`id > ?`, lastID)
		}
		if err := s.DB.Q().Select(ctx, &page, `SELECT id, project_id, issue_id, found_at, seen_rounds, escalated_at, woken_at, step_kind, step_agent_id, missing FROM lead_no_next_events
			WHERE `+f.String()+` ORDER BY id LIMIT ?`, append(f.args, maxLeadSweepBatch)...); err != nil {
			return err
		}
		for _, open := range page {
			if err := ctx.Err(); err != nil {
				return err
			}
			if found, ok := foundByIssue[open.IssueID]; ok && found.SinceAt <= open.FoundAt {
				needStepUpdate := open.WokenAt == nil && open.EscalatedAt == nil &&
					(open.StepKind != found.StepKind || deref(open.StepAgentID) != found.StepAgentID || open.Missing != found.Missing)
				needRoundBump := open.SeenRounds < noNextMinRoundsToTell
				if needStepUpdate && needRoundBump {
					if err := s.DB.Q().Exec(ctx, `UPDATE lead_no_next_events
						SET seen_rounds = CASE WHEN seen_rounds < ? THEN seen_rounds + 1 ELSE seen_rounds END,
							step_kind = ?, step_agent_id = ?, missing = ?
						WHERE id = ? AND resolved_at IS NULL AND woken_at IS NULL AND escalated_at IS NULL`,
						noNextMinRoundsToTell, found.StepKind, optional(found.StepAgentID), found.Missing, open.ID); err != nil {
						if ctx.Err() != nil {
							return ctx.Err()
						}
						s.Log.Warn("lead watch no-next-event update failed", "event", open.ID, "err", err)
					}
				} else if needStepUpdate {
					if err := s.DB.Q().Exec(ctx, `UPDATE lead_no_next_events
						SET step_kind = ?, step_agent_id = ?, missing = ?
						WHERE id = ? AND resolved_at IS NULL AND woken_at IS NULL AND escalated_at IS NULL`,
						found.StepKind, optional(found.StepAgentID), found.Missing, open.ID); err != nil {
						if ctx.Err() != nil {
							return ctx.Err()
						}
						s.Log.Warn("lead watch no-next-event step update failed", "event", open.ID, "err", err)
					}
				} else if needRoundBump {
					if err := s.DB.Q().Exec(ctx, `UPDATE lead_no_next_events SET seen_rounds = seen_rounds + 1 WHERE id = ? AND resolved_at IS NULL AND seen_rounds < ?`, open.ID, noNextMinRoundsToTell); err != nil {
						if ctx.Err() != nil {
							return ctx.Err()
						}
						s.Log.Warn("lead watch no-next-event round update failed", "event", open.ID, "err", err)
					}
				}
				continue
			}
			if waitSince, ok := scan.waiting[open.IssueID]; ok && waitSince <= open.FoundAt {
				continue
			}
			if open.EscalatedAt != nil {
				var resolved bool
				err := s.DB.Tx(ctx, func(q *store.Q) error {
					n, err := q.ExecN(ctx, `UPDATE lead_no_next_events SET resolved_at = ? WHERE id = ? AND resolved_at IS NULL`, nowMs, open.ID)
					if err != nil || n == 0 {
						return err
					}
					resolved = true
					s.publishNoNextNeedsChange(ctx, q, open.ProjectID, open.IssueID)
					return nil
				})
				if err != nil {
					if ctx.Err() != nil {
						return ctx.Err()
					}
					s.Log.Warn("lead watch no-next-event resolve failed", "event", open.ID, "err", err)
					continue
				}
				_ = resolved
				continue
			}
			if _, err := s.DB.Q().ExecN(ctx, `UPDATE lead_no_next_events SET resolved_at = ? WHERE id = ? AND resolved_at IS NULL`, nowMs, open.ID); err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				s.Log.Warn("lead watch no-next-event resolve failed", "event", open.ID, "err", err)
			}
		}
		if len(page) < maxLeadSweepBatch {
			break
		}
		lastID = page[len(page)-1].ID
	}

	for _, f := range scan.finds {
		if err := ctx.Err(); err != nil {
			return err
		}
		var inserted bool
		err := s.DB.Tx(ctx, func(q *store.Q) error {
			var open bool
			if err := q.Get(ctx, &open, `SELECT EXISTS (
				SELECT 1 FROM issues
				WHERE id = ? AND project_id = ? AND resolved_at IS NULL AND archived_at IS NULL AND deleted_at IS NULL
			)`, f.IssueID, f.ProjectID); err != nil || !open {
				return err
			}
			n, err := q.ExecN(ctx, `INSERT INTO lead_no_next_events (
					id, project_id, issue_id, outside, missing, since_at, found_at, resolved_at,
					status_id, status_name, assignee_id, assignee_kind, step_agent_id, step_kind, seen_rounds,
					last_job_id, last_job_state, last_job_reason,
					pr_repo_id, pr_number, pr_head_sha, pr_build_state, review_verdict,
					merge_wake_json, review_wake_json
				) VALUES (?, ?, ?, ?, ?, ?, ?, NULL, ?, ?, ?, ?, ?, ?, 1, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
				ON CONFLICT (issue_id) WHERE resolved_at IS NULL DO NOTHING`,
				store.NewID(), f.ProjectID, f.IssueID, f.Outside, f.Missing, f.SinceAt, nowMs,
				optional(f.StatusID), f.StatusName, optional(f.AssigneeID), f.AssigneeKind, optional(f.StepAgentID), f.StepKind,
				optional(f.LastJobID), f.LastJobState, f.LastJobReason,
				optional(f.PRRepoID), optionalInt(f.PRNumber), f.PRHeadSHA, f.PRBuildState, f.ReviewVerdict,
				f.MergeWakeJSON, f.ReviewWakeJSON)
			if err != nil {
				return err
			}
			inserted = n > 0
			return nil
		})
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			s.Log.Warn("lead watch no-next-event insert failed", "issue", f.IssueKey, "err", err)
			continue
		}
		if inserted {
			s.Log.Warn("lead watch found issue with no next event",
				"issue", f.IssueKey,
				"project", f.ProjectID,
				"outside", f.Outside,
				"since", time.UnixMilli(f.SinceAt).UTC().Format(time.RFC3339),
				"missing", f.Missing)
		}
	}
	return s.notifyAndEscalateNoNextEvents(ctx, now)
}

type noNextOpenRow struct {
	ID            string  `db:"id"`
	ProjectID     string  `db:"project_id"`
	IssueID       string  `db:"issue_id"`
	IssueKey      string  `db:"issue_key"`
	Outside       bool    `db:"outside"`
	Missing       string  `db:"missing"`
	SinceAt       int64   `db:"since_at"`
	FoundAt       int64   `db:"found_at"`
	StatusName    string  `db:"status_name"`
	StepAgentID   *string `db:"step_agent_id"`
	StepKind      string  `db:"step_kind"`
	LastJobState  string  `db:"last_job_state"`
	PRNumber      *int64  `db:"pr_number"`
	ReviewVerdict string  `db:"review_verdict"`
	WokenAt       *int64  `db:"woken_at"`
}

type noNextBatchKey struct {
	projectID     string
	leaderAgentID string
}

type noNextEventRef struct {
	id        string
	projectID string
	issueID   string
}

type noNextLeaderBatch struct {
	project Project
	leader  string
	items   []noNextOpenRow
	overdue []noNextEventRef
	total   int
}

func compareNoNextOrder(a, b noNextOpenRow) int {
	if c := cmp.Compare(a.SinceAt, b.SinceAt); c != 0 {
		return c
	}
	if c := strings.Compare(a.IssueKey, b.IssueKey); c != 0 {
		return c
	}
	return strings.Compare(a.ID, b.ID)
}

func (b *noNextLeaderBatch) add(row noNextOpenRow, overdue bool) {
	b.total++
	if overdue {
		b.overdue = append(b.overdue, noNextEventRef{id: row.ID, projectID: row.ProjectID, issueID: row.IssueID})
	}
	b.items = append(b.items, row)
	slices.SortFunc(b.items, compareNoNextOrder)
	if len(b.items) > maxLeadWaitingList {
		b.items = b.items[:maxLeadWaitingList]
	}
}

func (s *Service) notifyAndEscalateNoNextEvents(ctx context.Context, now time.Time) error {
	nowMs := now.UnixMilli()
	timeoutMs := leadStuckTimeout.Milliseconds()
	capMs := leadStuckCapWindow.Milliseconds()
	batches := map[noNextBatchKey]*noNextLeaderBatch{}
	var batchOrder []noNextBatchKey

	lastID := ""
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		var page []noNextOpenRow
		var f filter
		f.add(`lnn.resolved_at IS NULL AND lnn.escalated_at IS NULL AND lnn.seen_rounds >= ?`, noNextMinRoundsToTell)
		if lastID != "" {
			f.add(`lnn.id > ?`, lastID)
		}
		if err := s.DB.Q().Select(ctx, &page, `SELECT lnn.id, lnn.project_id, lnn.issue_id,
				p.key || '-' || i.number AS issue_key,
				lnn.outside, lnn.missing, lnn.since_at, lnn.found_at, lnn.status_name,
				lnn.step_agent_id, lnn.step_kind, lnn.last_job_state, lnn.pr_number, lnn.review_verdict, lnn.woken_at
			FROM lead_no_next_events lnn
			JOIN projects p ON p.id = lnn.project_id
			JOIN issues i ON i.id = lnn.issue_id
			WHERE `+f.String()+`
			ORDER BY lnn.id LIMIT ?`, append(f.args, maxLeadSweepBatch)...); err != nil {
			return err
		}
		if len(page) == 0 {
			break
		}
		q := s.DB.Q()
		for _, row := range page {
			if err := ctx.Err(); err != nil {
				return err
			}
			// Already told the lead for this row: only check the 2-hour Needs you deadline.
			if row.WokenAt != nil {
				if nowMs >= *row.WokenAt+timeoutMs {
					if err := s.escalateNoNextEvent(ctx, row.ID, row.ProjectID, row.IssueID, nowMs, false); err != nil {
						if ctx.Err() != nil {
							return ctx.Err()
						}
						s.Log.Warn("lead watch no-next-event escalate failed", "event", row.ID, "err", err)
					}
				}
				continue
			}

			resolveRow := func(id string) {
				if err := q.Exec(ctx, `UPDATE lead_no_next_events SET resolved_at = ? WHERE id = ? AND resolved_at IS NULL`, nowMs, id); err != nil {
					s.Log.Warn("lead watch no-next-event resolve failed", "event", id, "err", err)
				}
			}
			var p Project
			if err := q.Get(ctx, &p, `SELECT * FROM projects WHERE id = ?`, row.ProjectID); store.NotFound(err) {
				resolveRow(row.ID)
				continue
			} else if err != nil {
				return err
			}
			is, err := loadIssue(ctx, q, row.IssueID)
			if store.NotFound(err) {
				resolveRow(row.ID)
				continue
			} else if err != nil {
				return err
			}
			leadWatchOn, err := projectLeadWatchEnabled(ctx, q, p.ID)
			if err != nil {
				return err
			}
			if !leadWatchOn || !p.AgentsRun || p.ArchivedAt != nil || is.ResolvedAt != nil || is.ArchivedAt != nil || is.DeletedAt != nil || deref(is.AgentState) == agentStopped {
				resolveRow(row.ID)
				continue
			}
			if is.AssigneeID != nil && *is.AssigneeID != "" {
				var kind string
				if err := q.Get(ctx, &kind, `SELECT kind FROM users WHERE id = ?`, *is.AssigneeID); err == nil && kind == "human" {
					resolveRow(row.ID)
					continue
				} else if err != nil && !store.NotFound(err) {
					return err
				}
			}
			// Known causes keep their own messages and are not reported twice.
			var hasKnownStuck bool
			if err := q.Get(ctx, &hasKnownStuck, `SELECT EXISTS (SELECT 1 FROM lead_stuck_events WHERE issue_id = ? AND resolved_at IS NULL)`, row.IssueID); err != nil {
				return err
			}
			if hasKnownStuck {
				resolveRow(row.ID)
				continue
			}

			// Accepted issues from outside go to Needs you directly and wake no lead.
			if row.Outside {
				if err := s.escalateNoNextEvent(ctx, row.ID, p.ID, row.IssueID, nowMs, true); err != nil {
					if ctx.Err() != nil {
						return ctx.Err()
					}
					s.Log.Warn("lead watch no-next-event outside escalate failed", "event", row.ID, "err", err)
				}
				continue
			}

			// Enforce at most one message per issue per 24 hours unless the issue changed meaningfully in between.
			var prevWokenAt int64
			if err := q.Get(ctx, &prevWokenAt, `SELECT COALESCE(MAX(woken_at), 0) FROM lead_no_next_events WHERE issue_id = ? AND woken_at IS NOT NULL`, row.IssueID); err != nil {
				return err
			}
			if prevWokenAt > 0 && row.SinceAt <= prevWokenAt && nowMs < prevWokenAt+capMs {
				if nowMs >= prevWokenAt+timeoutMs {
					if err := s.escalateNoNextEvent(ctx, row.ID, p.ID, row.IssueID, nowMs, true); err != nil {
						if ctx.Err() != nil {
							return ctx.Err()
						}
						s.Log.Warn("lead watch no-next-event repeat escalate failed", "event", row.ID, "err", err)
					}
				}
				continue
			}

			overdue := nowMs >= row.FoundAt+timeoutMs
			escalateIfOverdue := func(reason string) {
				if !overdue {
					return
				}
				if err := s.escalateNoNextEvent(ctx, row.ID, p.ID, row.IssueID, nowMs, true); err != nil {
					if ctx.Err() != nil {
						return
					}
					s.Log.Warn("lead watch no-next-event "+reason+" escalate failed", "event", row.ID, "err", err)
				}
			}
			leader, _, _, eligible, ready, err := resolveNoNextLeader(ctx, q, p, is, row, nowMs)
			if err != nil {
				s.Log.Warn("lead watch no-next-event leader lookup failed", "event", row.ID, "err", err)
				escalateIfOverdue("lookup")
				if ctx.Err() != nil {
					return ctx.Err()
				}
				continue
			}
			if !eligible {
				if err := s.escalateNoNextEvent(ctx, row.ID, p.ID, row.IssueID, nowMs, true); err != nil {
					if ctx.Err() != nil {
						return ctx.Err()
					}
					s.Log.Warn("lead watch no-next-event no-lead escalate failed", "event", row.ID, "err", err)
				}
				continue
			}
			if !ready {
				escalateIfOverdue("unready")
				if ctx.Err() != nil {
					return ctx.Err()
				}
				continue
			}

			key := noNextBatchKey{projectID: p.ID, leaderAgentID: leader}
			batch := batches[key]
			if batch == nil {
				batch = &noNextLeaderBatch{project: p, leader: leader}
				batches[key] = batch
				batchOrder = append(batchOrder, key)
			}
			batch.add(row, overdue)
		}
		if len(page) < maxLeadSweepBatch {
			break
		}
		lastID = page[len(page)-1].ID
	}

	for _, key := range batchOrder {
		if err := ctx.Err(); err != nil {
			return err
		}
		batch := batches[key]
		wakeFailed, err := s.sendNoNextLeaderBatch(ctx, batch, nowMs)
		if err != nil && !errors.Is(err, errLeadNotWoken) {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			s.Log.Warn("lead watch no-next-event wake failed", "project", key.projectID, "leader", key.leaderAgentID, "err", err)
		}
		if wakeFailed {
			for _, ref := range batch.overdue {
				if err := s.escalateNoNextEvent(ctx, ref.id, ref.projectID, ref.issueID, nowMs, true); err != nil {
					if ctx.Err() != nil {
						return ctx.Err()
					}
					s.Log.Warn("lead watch no-next-event wake-failed escalate failed", "event", ref.id, "err", err)
				}
			}
		}
	}
	return nil
}

func resolveNoNextLeader(ctx context.Context, q *store.Q, p Project, is Issue, row noNextOpenRow, nowMs int64) (leader string, setup AgentSetup, owner string, eligible bool, ready bool, err error) {
	if row.StepKind == noNextStepMerge {
		topIDs, err := topTeamAgentsOfProject(ctx, q, p.ID)
		if err != nil {
			return "", AgentSetup{}, "", false, false, err
		}
		var firstElig string
		var firstSetup AgentSetup
		var firstOwner string
		for _, agID := range topIDs {
			s, ow, ok, err := leaderEligibleForSetup(ctx, q, p, agID)
			if err != nil {
				return "", AgentSetup{}, "", false, false, err
			}
			if !ok {
				continue
			}
			r, err := leaderReadyNow(ctx, q, p, s, ow, agID, nowMs)
			if err != nil {
				return "", AgentSetup{}, "", false, false, err
			}
			if r {
				return agID, s, ow, true, true, nil
			}
			if firstElig == "" {
				firstElig, firstSetup, firstOwner = agID, s, ow
			}
		}
		if firstElig != "" {
			return firstElig, firstSetup, firstOwner, true, false, nil
		}
		return "", AgentSetup{}, "", false, false, nil
	}

	stepAgent := deref(row.StepAgentID)
	if stepAgent == "" && is.AssigneeID != nil {
		stepAgent = *is.AssigneeID
	}
	if stepAgent == "" {
		return "", AgentSetup{}, "", false, false, nil
	}
	stepMain, err := mainAgent(ctx, q, stepAgent)
	if err != nil || stepMain == "" {
		return "", AgentSetup{}, "", false, false, err
	}
	target, err := directParentTeamAgent(ctx, q, p.ID, stepMain)
	if err != nil {
		return "", AgentSetup{}, "", false, false, err
	}
	if target == "" {
		topIDs, err := topTeamAgentsOfProject(ctx, q, p.ID)
		if err != nil {
			return "", AgentSetup{}, "", false, false, err
		}
		if !slices.Contains(topIDs, stepMain) {
			return "", AgentSetup{}, "", false, false, nil
		}
		target = stepMain
	}
	s, ow, ok, err := leaderEligibleForSetup(ctx, q, p, target)
	if err != nil || !ok {
		return "", AgentSetup{}, "", false, false, err
	}
	r, err := leaderReadyNow(ctx, q, p, s, ow, target, nowMs)
	if err != nil {
		return "", AgentSetup{}, "", false, false, err
	}
	return target, s, ow, true, r, nil
}

func (s *Service) sendNoNextLeaderBatch(ctx context.Context, batch *noNextLeaderBatch, nowMs int64) (bool, error) {
	if len(batch.items) == 0 {
		return false, nil
	}
	capMs := leadStuckCapWindow.Milliseconds()
	wakeFailed := false
	err := s.DB.Tx(ctx, func(tx *store.Q) error {
		wakeFailed = false
		if err := tx.Share(ctx, "workspaces", batch.project.WorkspaceID); err != nil {
			wakeFailed = true
			return err
		}
		if err := tx.Share(ctx, "projects", batch.project.ID); err != nil {
			wakeFailed = true
			return err
		}
		var liveP Project
		if err := tx.Get(ctx, &liveP, `SELECT * FROM projects WHERE id = ?`, batch.project.ID); store.NotFound(err) {
			wakeFailed = true
			return errLeadNotWoken
		} else if err != nil {
			wakeFailed = true
			return err
		}
		liveSetup, liveOwner, liveOK, err := leaderEligibleForSetup(ctx, tx, liveP, batch.leader)
		if err != nil {
			wakeFailed = true
			return err
		}
		if !liveOK {
			wakeFailed = true
			return errLeadNotWoken
		}
		liveReady, err := leaderReadyNow(ctx, tx, liveP, liveSetup, liveOwner, batch.leader, nowMs)
		if err != nil {
			wakeFailed = true
			return err
		}
		if !liveReady {
			wakeFailed = true
			return errLeadNotWoken
		}

		// Claim each included row before waking so side-by-side servers never notify twice.
		// Rows cut beyond maxLeadWaitingList stay unclaimed (woken_at IS NULL) for a later message.
		claimed := make([]noNextOpenRow, 0, len(batch.items))
		for _, item := range batch.items {
			var hasKnownStuck bool
			if err := tx.Get(ctx, &hasKnownStuck, `SELECT EXISTS (SELECT 1 FROM lead_stuck_events WHERE issue_id = ? AND resolved_at IS NULL)`, item.IssueID); err != nil {
				wakeFailed = true
				return err
			}
			if hasKnownStuck {
				continue
			}
			var prevWokenAt int64
			if err := tx.Get(ctx, &prevWokenAt, `SELECT COALESCE(MAX(woken_at), 0) FROM lead_no_next_events WHERE issue_id = ? AND woken_at IS NOT NULL`, item.IssueID); err != nil {
				wakeFailed = true
				return err
			}
			if prevWokenAt > 0 && item.SinceAt <= prevWokenAt && nowMs < prevWokenAt+capMs {
				continue
			}
			n, err := tx.ExecN(ctx, `UPDATE lead_no_next_events SET leader_agent_id = ?, woken_at = ?
				WHERE id = ? AND resolved_at IS NULL AND woken_at IS NULL AND escalated_at IS NULL`,
				batch.leader, nowMs, item.ID)
			if err != nil {
				wakeFailed = true
				return err
			}
			if n > 0 {
				claimed = append(claimed, item)
			}
		}
		if len(claimed) == 0 {
			return errLeadNotWoken
		}
		cut := max(0, batch.total-len(batch.items))
		body := formatNoNextLeadMessage(claimed, cut)
		var meta talkInputMeta
		if len(claimed) == 1 && cut == 0 {
			meta = talkInputMeta{IssueID: claimed[0].IssueID, IssueKey: claimed[0].IssueKey}
		}
		jobID, woke, err := s.wakeTeamLeader(ctx, tx, liveP, batch.leader, liveSetup, jobReasonLeadStuck, body, meta, nowMs)
		if err != nil {
			wakeFailed = true
			return err
		}
		if !woke {
			wakeFailed = true
			return errLeadNotWoken
		}
		for _, item := range claimed {
			if err := tx.Exec(ctx, `UPDATE lead_no_next_events SET job_id = ? WHERE id = ?`, optional(jobID), item.ID); err != nil {
				wakeFailed = true
				return err
			}
		}
		return nil
	})
	return wakeFailed && err != nil, err
}

func (s *Service) escalateNoNextEvent(ctx context.Context, id, projectID, issueID string, nowMs int64, requireUntold bool) error {
	return s.DB.Tx(ctx, func(q *store.Q) error {
		query := `UPDATE lead_no_next_events SET escalated_at = ? WHERE id = ? AND resolved_at IS NULL AND escalated_at IS NULL`
		if requireUntold {
			query += ` AND woken_at IS NULL`
		}
		n, err := q.ExecN(ctx, query, nowMs, id)
		if err != nil || n == 0 {
			return err
		}
		s.publishNoNextNeedsChange(ctx, q, projectID, issueID)
		return nil
	})
}

func (s *Service) publishNoNextNeedsChange(ctx context.Context, q *store.Q, projectID, issueID string) {
	var wsID string
	if err := q.Get(ctx, &wsID, `SELECT workspace_id FROM projects WHERE id = ?`, projectID); err != nil {
		return
	}
	audience, err := s.audience(ctx, q, wsID, projectID)
	if err != nil {
		return
	}
	s.publish(q, live.Message{Kind: "issue.changed", WorkspaceID: wsID, ProjectID: projectID, IssueID: issueID}, audience)
}

func noNextHelpfulCall(row noNextOpenRow) string {
	switch row.StepKind {
	case noNextStepMerge:
		return fmt.Sprintf(`get_task(task_id: %q, include: ["code"]) then merge_pull_request(task_id: %q)`, row.IssueKey, row.IssueKey)
	case noNextStepReview:
		return fmt.Sprintf(`get_task(task_id: %q, include: ["code"]) then move %s out of review and back with update_task_status`, row.IssueKey, row.IssueKey)
	default:
		return fmt.Sprintf(`get_task(task_id: %q, include: ["code", "comments", "blockers"]) then update_task_assignee or update_task_status`, row.IssueKey)
	}
}

func formatNoNextLeadMessage(items []noNextOpenRow, cut int) string {
	var b strings.Builder
	b.WriteString("Work with no next event for at least 30 minutes:\n")
	for _, it := range items {
		since := time.UnixMilli(it.SinceAt).UTC().Format("2006-01-02T15:04Z")
		status := singleLineFold(it.StatusName, 40)
		missing := singleLineFold(it.Missing, 200)
		if status != "" {
			fmt.Fprintf(&b, "- %s [%s] (since %s): %s. Call: %s.\n", it.IssueKey, status, since, missing, noNextHelpfulCall(it))
		} else {
			fmt.Fprintf(&b, "- %s (since %s): %s. Call: %s.\n", it.IssueKey, since, missing, noNextHelpfulCall(it))
		}
	}
	if cut > 0 {
		fmt.Fprintf(&b, "and %d more\n", cut)
	}
	b.WriteString("Treat each find as a fault of Kura until shown otherwise; if it is one, create a Bug issue for the cause with create_task. Move or continue the work, or pass it to a person (ask_question or assign to a person). If nothing moves for 2 hours, Needs you will show it to a person.")
	return b.String()
}

func optionalInt(v int64) *int64 {
	if v == 0 {
		return nil
	}
	return &v
}
