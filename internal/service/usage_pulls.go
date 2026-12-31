package service

import (
	"cmp"
	"context"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/emresimseeek/kura/internal/store"
)

const (
	// Runner 2.5.4 (released 2026-12-28) stopped double-counting resumed chats.
	usageValidFromVersion = "2.5.4"
	usageValidFromDate    = "2026-12-28"
	defaultPullUsageDays  = 7
	maxPullUsageDays      = 366
	usageIDChunkSize      = 500
	// GitHub reports merged_at in whole seconds while agent_jobs timestamps are in ms.
	mergedAtSecondGraceMs = 999
)

var usageValidFromMs = time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC).UnixMilli()

const (
	usageKindBuild         = "build"
	usageKindReview        = "review"
	usageKindReviewChanges = "review_changes"
	usageKindConflict      = "conflict"
	usageKindCI            = "ci"
	usageKindMerge         = "merge"
	usageKindMessages      = "messages"
	usageKindLeadWatch     = "lead_watch"
	usageKindOther         = "other"
)

var usageKindOrder = []string{
	usageKindBuild,
	usageKindReview,
	usageKindReviewChanges,
	usageKindConflict,
	usageKindCI,
	usageKindMerge,
	usageKindMessages,
	usageKindLeadWatch,
	usageKindOther,
}

// followUpNoStackBaseOrder matches followUpJobWith (runners.go) for rewritten ignores_blockers reasons.
var followUpNoStackBaseOrder = []string{
	jobReasonReviewChanges,
	jobReasonPRComment,
	"conflict",
	"ci",
}

func usageKindRank(kind string) int {
	if i := slices.Index(usageKindOrder, kind); i >= 0 {
		return i
	}
	return len(usageKindOrder)
}

func isRewrittenJobReason(reason string) bool {
	return reason == "resume" || reason == "limit" || reason == "retry"
}

func usageJobKind(reason string, standalone, ignoresBlockers, hasPRNumber, restarted bool, firstPREvent, firstInputKind string) string {
	switch reason {
	case jobReasonReview:
		return usageKindReview
	case jobReasonReviewChanges:
		return usageKindReviewChanges
	case "conflict":
		return usageKindConflict
	case "ci":
		return usageKindCI
	case jobReasonMerge:
		return usageKindMerge
	case jobReasonLeadWaiting, jobReasonLeadStuck, jobReasonLeadTeamIdle:
		return usageKindLeadWatch
	case "agent_message", "message", "answered", "mentioned", "comment", jobReasonPRComment,
		"child_done", "child_question", "child_failed", inputKindTalkAgentAnswer, inputKindTalkNoAnswer, inputKindMessageUndelivered:
		return usageKindMessages
	case "assigned", "found":
		return usageKindBuild
	case "resume", "limit", "retry":
		if standalone {
			switch firstInputKind {
			case jobReasonLeadWaiting, jobReasonLeadStuck, jobReasonLeadTeamIdle:
				return usageKindLeadWatch
			case "message", inputKindTalkAgentAnswer, inputKindTalkNoAnswer:
				return usageKindMessages
			default:
				return usageKindOther
			}
		}
		if ignoresBlockers {
			if hasPRNumber {
				switch firstPREvent {
				case "ci":
					return usageKindCI
				case "conflict":
					return usageKindConflict
				case jobReasonPRComment:
					return usageKindMessages
				}
				switch firstInputKind {
				case jobReasonPRComment:
					return usageKindMessages
				case "ci":
					return usageKindCI
				case "conflict":
					return usageKindConflict
				}
				return usageKindOther
			}
			// Without pr_number, carried inputs (created_at <= job.created_at) recover follow-up and
			// retried jobs in followUpJobWith order. Without one, retried jobs (reason retry or
			// restarted_at set) cannot be told apart from retried ci, conflict, or pr_comment jobs.
			switch firstInputKind {
			case jobReasonReviewChanges:
				return usageKindReviewChanges
			case jobReasonPRComment:
				return usageKindMessages
			case "conflict":
				return usageKindConflict
			case "ci":
				return usageKindCI
			}
			if reason == "retry" || restarted {
				return usageKindOther
			}
			return usageKindReviewChanges
		}
		if firstInputKind == inputKindSelfAssigned {
			return usageKindBuild
		}
		return usageKindOther
	default:
		return usageKindOther
	}
}

// PullUsageQuery selects the period for ProjectPullUsage.
type PullUsageQuery struct {
	Since int64 `query:"since" doc:"Start of the period (Unix ms, inclusive). Defaults to 7 days before until"`
	Until int64 `query:"until" doc:"End of the period (Unix ms, exclusive). Defaults to now"`
}

// PullUsageReport breaks runner token usage down by merged pull requests, model, and kind of job.
// Different models are never added together.
type PullUsageReport struct {
	Since            int64            `json:"since"`
	Until            int64            `json:"until"`
	ValidFrom        string           `json:"valid_from" doc:"Date (YYYY-MM-DD) from which runner token counts no longer double-count resumed chats"`
	ValidFromVersion string           `json:"valid_from_version" doc:"First runner version with fixed resumed-chat token counts"`
	OlderJobs        int              `json:"older_jobs" doc:"Counted jobs started before valid_from"`
	MergedPulls      int              `json:"merged_pulls" doc:"Distinct merged pull requests worked on by runner agents in the period"`
	Pulls            []PullUsageModel `json:"pulls" doc:"Jobs belonging to merged pull requests, one row per model"`
	Standalone       []PullUsageModel `json:"standalone" doc:"Jobs belonging to no pull request (such as lead chat and lead watch) started in the period, one row per model"`
	OtherIssues      []PullUsageModel `json:"other_issues" doc:"Issue jobs started in the period that did not match a merged pull request in the period (including work begun after the merge), one row per model"`
}

// PullUsageModel holds token and job totals for a single model.
type PullUsageModel struct {
	Model string `json:"model"`
	Jobs  int    `json:"jobs" doc:"Distinct jobs that used this model"`
	Tokens
	PerPull *PullUsagePerPull `json:"per_pull,omitempty" doc:"Only in pulls when merged_pulls > 0"`
	Kinds   []PullUsageKind   `json:"kinds"`
}

// PullUsageKind holds token and job totals for one kind of job within a single model.
type PullUsageKind struct {
	Kind string `json:"kind" enum:"build,review,review_changes,conflict,ci,merge,messages,lead_watch,other"`
	Jobs int    `json:"jobs"`
	Tokens
	PerPull *PullUsagePerPull `json:"per_pull,omitempty" doc:"Only in pulls when merged_pulls > 0"`
}

// PullUsagePerPull holds averages per merged pull request.
type PullUsagePerPull struct {
	Jobs float64 `json:"jobs"`
	Tokens
}

type pullUsagePR struct {
	ChangeID string `db:"change_id"`
	RepoID   string `db:"repo_id"`
	PRNumber int64  `db:"pr_number"`
	MergedAt int64  `db:"merged_at"`
	IssueID  string `db:"issue_id"`
	InPeriod bool   `db:"-"`
}

type pullUsageJob struct {
	ID              string  `db:"id"`
	IssueID         *string `db:"issue_id"`
	TalkID          *string `db:"talk_id"`
	RepoID          *string `db:"repo_id"`
	PRNumber        *int64  `db:"pr_number"`
	Reason          string  `db:"reason"`
	IgnoresBlockers bool    `db:"ignores_blockers"`
	CreatedAt       int64   `db:"created_at"`
	RestartedAt     *int64  `db:"restarted_at"`
	StartedAt       int64   `db:"started_at"`
	FirstPREvent    string  `db:"-"`
	FirstInputKind  string  `db:"-"`
}

func (s *Service) cleanPullUsageQuery(query PullUsageQuery) (since, until int64, err error) {
	if query.Since < 0 {
		return 0, 0, invalid("Start time cannot be negative")
	}
	if query.Until < 0 {
		return 0, 0, invalid("End time cannot be negative")
	}
	until = query.Until
	if until == 0 {
		until = s.clock().UnixMilli()
	}
	since = query.Since
	if since == 0 {
		since = until - (defaultPullUsageDays * 24 * time.Hour).Milliseconds()
	}
	if since >= until {
		return 0, 0, invalid("Start time must be before end time")
	}
	if until-since > (maxPullUsageDays * 24 * time.Hour).Milliseconds() {
		return 0, 0, invalid("Choose a period of at most 366 days")
	}
	return since, until, nil
}

// ProjectPullUsage reports runner tokens for merged pull requests in a project and period,
// keeping each model separate and leaving standalone jobs (such as lead chat and lead watch) apart.
func (s *Service) ProjectPullUsage(ctx context.Context, a Actor, projectID string, query PullUsageQuery) (PullUsageReport, error) {
	q := s.DB.Q()
	if _, err := s.project(ctx, q, a, projectID, canRead); err != nil {
		return PullUsageReport{}, err
	}
	if a.outsideConfined() {
		return PullUsageReport{}, errOutsideScope
	}
	since, until, err := s.cleanPullUsageQuery(query)
	if err != nil {
		return PullUsageReport{}, err
	}
	var selfAgentID string
	if a.Kind == "agent" && a.UserID != "" {
		selfAgentID, err = mainAgent(ctx, q, a.UserID)
		if err != nil {
			return PullUsageReport{}, err
		}
	}

	var periodPRs []pullUsagePR
	if err := q.Select(ctx, &periodPRs, `SELECT gc.id AS change_id, gc.repo_id, gc.number AS pr_number, gc.merged_at, i.id AS issue_id
		FROM git_changes gc
		JOIN git_change_issues ci ON ci.change_id = gc.id AND NOT ci.removed AND ci.moves = TRUE
		JOIN issues i ON i.id = ci.issue_id
		WHERE i.project_id = ? AND i.deleted_at IS NULL
			AND gc.number IS NOT NULL AND gc.state = 'merged' AND gc.merged_at > 0
			AND gc.merged_at >= ? AND gc.merged_at < ?
		UNION
		SELECT gc.id AS change_id, gc.repo_id, gc.number AS pr_number, gc.merged_at, i.id AS issue_id
		FROM git_changes gc
		JOIN agent_pulls ap ON ap.repo_id = gc.repo_id AND ap.pr_number = gc.number
		JOIN issues i ON i.id = ap.issue_id
		WHERE i.project_id = ? AND i.deleted_at IS NULL
			AND gc.number IS NOT NULL AND gc.state = 'merged' AND gc.merged_at > 0
			AND gc.merged_at >= ? AND gc.merged_at < ?
		ORDER BY merged_at, change_id, issue_id`,
		projectID, since, until, projectID, since, until); err != nil {
		return PullUsageReport{}, err
	}

	seenIssues := map[string]bool{}
	periodIssueIDs := make([]string, 0, len(periodPRs))
	for _, pr := range periodPRs {
		if !seenIssues[pr.IssueID] {
			seenIssues[pr.IssueID] = true
			periodIssueIDs = append(periodIssueIDs, pr.IssueID)
		}
	}

	allIssuePRs, err := loadMergedPRsForIssues(ctx, q, periodIssueIDs)
	if err != nil {
		return PullUsageReport{}, err
	}

	// Load jobs started in the period (covers standalone and other issue jobs).
	// first_started_at keeps the original start across limits and interruptions.
	var f filter
	f.add("j.project_id = ?", projectID)
	f.add("COALESCE(j.first_started_at, j.started_at, j.created_at) >= ? AND COALESCE(j.first_started_at, j.started_at, j.created_at) < ?", since, until)
	f.add("j.issue_id IS NULL OR i.deleted_at IS NULL")
	f.add("EXISTS (SELECT 1 FROM agent_job_usage u WHERE u.job_id = j.id)")
	// A talk belongs to the owner of the agent alone, or to the agent itself.
	if selfAgentID != "" {
		f.add("j.issue_id IS NOT NULL OR j.agent_id = ? OR EXISTS (SELECT 1 FROM users t WHERE t.id = j.agent_id AND t.owner_id = ?)", selfAgentID, a.UserID)
	} else {
		f.add("j.issue_id IS NOT NULL OR EXISTS (SELECT 1 FROM users t WHERE t.id = j.agent_id AND t.owner_id = ?)", a.UserID)
	}

	const jobCols = `j.id, j.issue_id, j.talk_id, j.repo_id, j.pr_number, j.reason, j.ignores_blockers, j.created_at, j.restarted_at, COALESCE(j.first_started_at, j.started_at, j.created_at) AS started_at`
	var periodJobs []pullUsageJob
	if err := q.Select(ctx, &periodJobs, `SELECT `+jobCols+`
		FROM agent_jobs j
		LEFT JOIN issues i ON i.id = j.issue_id
		WHERE `+f.String()+` ORDER BY j.id`, f.args...); err != nil {
		return PullUsageReport{}, err
	}

	jobsByID := make(map[string]pullUsageJob, len(periodJobs))
	for _, j := range periodJobs {
		jobsByID[j.ID] = j
	}

	// Also load all issue jobs for issues with a PR merged in this period, even if started earlier.
	for chunk := range slices.Chunk(periodIssueIDs, usageIDChunkSize) {
		var cohortJobs []pullUsageJob
		if err := q.SelectIn(ctx, &cohortJobs, `SELECT `+jobCols+`
			FROM agent_jobs j
			JOIN issues i ON i.id = j.issue_id
			WHERE j.project_id = ? AND j.talk_id IS NULL AND i.deleted_at IS NULL
				AND EXISTS (SELECT 1 FROM agent_job_usage u WHERE u.job_id = j.id)
				AND j.issue_id IN (?)
			ORDER BY j.id`, projectID, chunk); err != nil {
			return PullUsageReport{}, err
		}
		for _, j := range cohortJobs {
			jobsByID[j.ID] = j
		}
	}

	jobs := make([]pullUsageJob, 0, len(jobsByID))
	jobIDs := make([]string, 0, len(jobsByID))
	for _, j := range jobsByID {
		jobs = append(jobs, j)
		jobIDs = append(jobIDs, j.ID)
	}
	slices.SortFunc(jobs, func(x, y pullUsageJob) int { return strings.Compare(x.ID, y.ID) })
	slices.Sort(jobIDs)

	var lines []countedLine
	for chunk := range slices.Chunk(jobIDs, usageIDChunkSize) {
		var part []countedLine
		if err := q.SelectIn(ctx, &part, `SELECT u.job_id AS run_id, u.model, `+sumTokens+`
			FROM agent_job_usage u
			WHERE u.job_id IN (?)
			GROUP BY u.job_id, u.model`, chunk); err != nil {
			return PullUsageReport{}, err
		}
		lines = append(lines, part...)
	}

	if err := loadRecoveredJobHints(ctx, q, jobs); err != nil {
		return PullUsageReport{}, err
	}

	return buildPullUsage(since, until, usageValidFromMs, periodPRs, allIssuePRs, jobs, lines), nil
}

// loadRecoveredJobHints populates FirstPREvent and FirstInputKind for jobs whose reason was
// rewritten to resume, limit, or retry so their original kind can be restored where still recorded.
func loadRecoveredJobHints(ctx context.Context, q *store.Q, jobs []pullUsageJob) error {
	var prEventIssueIDs []string
	seenPRIssue := map[string]bool{}
	prEventJobs := map[string]pullUsageJob{}
	carriedInputJobs := map[string]pullUsageJob{}
	var inputJobIDs []string
	for _, j := range jobs {
		if !isRewrittenJobReason(j.Reason) {
			continue
		}
		standalone := j.TalkID != nil || j.IssueID == nil
		if standalone {
			inputJobIDs = append(inputJobIDs, j.ID)
			continue
		}
		if j.IgnoresBlockers && j.PRNumber != nil {
			prEventJobs[j.ID] = j
			if j.IssueID != nil && !seenPRIssue[*j.IssueID] {
				seenPRIssue[*j.IssueID] = true
				prEventIssueIDs = append(prEventIssueIDs, *j.IssueID)
			}
			continue
		}
		if j.IgnoresBlockers {
			carriedInputJobs[j.ID] = j
		}
		inputJobIDs = append(inputJobIDs, j.ID)
	}

	firstPREvent := map[string]string{}
	if len(prEventIssueIDs) > 0 {
		slices.Sort(prEventIssueIDs)
		type prEventRow struct {
			JobID     string `db:"job_id"`
			RepoID    string `db:"repo_id"`
			PRNumber  int64  `db:"pr_number"`
			Kind      string `db:"kind"`
			CreatedAt int64  `db:"created_at"`
		}
		type prEventBest struct {
			kind      string
			createdAt int64
		}
		best := map[string]prEventBest{}
		for chunk := range slices.Chunk(prEventIssueIDs, usageIDChunkSize) {
			var rows []prEventRow
			if err := q.SelectIn(ctx, &rows, `SELECT e.job_id, e.repo_id, e.pr_number, e.kind, e.created_at
				FROM agent_pr_events e
				WHERE e.issue_id IN (?) AND e.job_id IS NOT NULL AND e.kind IN ('ci', 'conflict', 'pr_comment')`, chunk); err != nil {
				return err
			}
			for _, row := range rows {
				j, ok := prEventJobs[row.JobID]
				if !ok || j.PRNumber == nil || row.PRNumber != *j.PRNumber {
					continue
				}
				if repo := deref(j.RepoID); repo != "" && row.RepoID != repo {
					continue
				}
				prev, exists := best[row.JobID]
				if !exists || row.CreatedAt < prev.createdAt || (row.CreatedAt == prev.createdAt && row.Kind < prev.kind) {
					best[row.JobID] = prEventBest{kind: row.Kind, createdAt: row.CreatedAt}
				}
			}
		}
		for jobID, b := range best {
			firstPREvent[jobID] = b.kind
		}
		// Fall back to agent_job_inputs only for PR jobs with no matching event row.
		for jobID := range prEventJobs {
			if firstPREvent[jobID] == "" {
				inputJobIDs = append(inputJobIDs, jobID)
			}
		}
	}

	firstInput := map[string]string{}
	if len(inputJobIDs) > 0 {
		slices.Sort(inputJobIDs)
		type jobInputRow struct {
			ID        string `db:"id"`
			JobID     string `db:"job_id"`
			Kind      string `db:"kind"`
			CreatedAt int64  `db:"created_at"`
		}
		type jobInputBest struct {
			id        string
			kind      string
			createdAt int64
		}
		type carriedInputBest struct {
			kind string
			rank int
		}
		best := map[string]jobInputBest{}
		carriedBest := map[string]carriedInputBest{}
		for chunk := range slices.Chunk(inputJobIDs, usageIDChunkSize) {
			var rows []jobInputRow
			if err := q.SelectIn(ctx, &rows, `SELECT inp.id, inp.job_id, inp.kind, inp.created_at
				FROM agent_job_inputs inp
				WHERE inp.job_id IN (?)`, chunk); err != nil {
				return err
			}
			for _, row := range rows {
				if cj, ok := carriedInputJobs[row.JobID]; ok {
					if row.CreatedAt > cj.CreatedAt {
						continue
					}
					rank := slices.Index(followUpNoStackBaseOrder, row.Kind)
					if rank < 0 {
						continue
					}
					prev, exists := carriedBest[row.JobID]
					if !exists || rank < prev.rank {
						carriedBest[row.JobID] = carriedInputBest{kind: row.Kind, rank: rank}
					}
					continue
				}
				prev, exists := best[row.JobID]
				if !exists || row.CreatedAt < prev.createdAt || (row.CreatedAt == prev.createdAt && row.ID < prev.id) {
					best[row.JobID] = jobInputBest{id: row.ID, kind: row.Kind, createdAt: row.CreatedAt}
				}
			}
		}
		for jobID, b := range best {
			firstInput[jobID] = b.kind
		}
		for jobID, b := range carriedBest {
			firstInput[jobID] = b.kind
		}
	}

	for i := range jobs {
		jobs[i].FirstPREvent = firstPREvent[jobs[i].ID]
		jobs[i].FirstInputKind = firstInput[jobs[i].ID]
	}
	return nil
}

func loadMergedPRsForIssues(ctx context.Context, q *store.Q, issueIDs []string) ([]pullUsagePR, error) {
	if len(issueIDs) == 0 {
		return nil, nil
	}
	type prKey struct{ changeID, issueID string }
	seen := map[prKey]bool{}
	var out []pullUsagePR
	add := func(rows []pullUsagePR) {
		for _, r := range rows {
			k := prKey{r.ChangeID, r.IssueID}
			if !seen[k] {
				seen[k] = true
				out = append(out, r)
			}
		}
	}
	for chunk := range slices.Chunk(issueIDs, usageIDChunkSize) {
		var linked []pullUsagePR
		if err := q.SelectIn(ctx, &linked, `SELECT gc.id AS change_id, gc.repo_id, gc.number AS pr_number, gc.merged_at, ci.issue_id
			FROM git_change_issues ci
			JOIN git_changes gc ON gc.id = ci.change_id
			WHERE NOT ci.removed AND ci.moves = TRUE
				AND gc.number IS NOT NULL AND gc.state = 'merged' AND gc.merged_at > 0
				AND ci.issue_id IN (?)`, chunk); err != nil {
			return nil, err
		}
		add(linked)
		var agent []pullUsagePR
		if err := q.SelectIn(ctx, &agent, `SELECT gc.id AS change_id, gc.repo_id, gc.number AS pr_number, gc.merged_at, ap.issue_id
			FROM agent_pulls ap
			JOIN git_changes gc ON gc.repo_id = ap.repo_id AND gc.number = ap.pr_number
			WHERE gc.number IS NOT NULL AND gc.state = 'merged' AND gc.merged_at > 0
				AND ap.issue_id IN (?)`, chunk); err != nil {
			return nil, err
		}
		add(agent)
	}
	return out, nil
}

type pullUsageBucket struct {
	models map[string]*pullUsageModelAgg
}

type pullUsageModelAgg struct {
	model string
	jobs  int
	Tokens
	kinds map[string]*pullUsageKindAgg
}

type pullUsageKindAgg struct {
	kind string
	jobs int
	Tokens
}

func newPullUsageBucket() *pullUsageBucket {
	return &pullUsageBucket{models: map[string]*pullUsageModelAgg{}}
}

func (b *pullUsageBucket) addJob(kind string, lines []countedLine) {
	seenModel := map[string]bool{}
	for _, l := range lines {
		m := b.models[l.Model]
		if m == nil {
			m = &pullUsageModelAgg{model: l.Model, kinds: map[string]*pullUsageKindAgg{}}
			b.models[l.Model] = m
		}
		if !seenModel[l.Model] {
			seenModel[l.Model] = true
			m.jobs++
		}
		m.add(l.Tokens)
		k := m.kinds[kind]
		if k == nil {
			k = &pullUsageKindAgg{kind: kind}
			m.kinds[kind] = k
		}
		k.jobs++
		k.add(l.Tokens)
	}
}

func perPullOf(jobs int, tok Tokens, mergedPulls int) *PullUsagePerPull {
	if mergedPulls <= 0 {
		return nil
	}
	n := float64(mergedPulls)
	return &PullUsagePerPull{
		Jobs: math.Round(float64(jobs)*100/n) / 100,
		Tokens: Tokens{
			Input:      int64(math.Round(float64(tok.Input) / n)),
			CacheWrite: int64(math.Round(float64(tok.CacheWrite) / n)),
			CacheRead:  int64(math.Round(float64(tok.CacheRead) / n)),
			Output:     int64(math.Round(float64(tok.Output) / n)),
		},
	}
}

func (b *pullUsageBucket) finish(mergedPulls int) []PullUsageModel {
	out := make([]PullUsageModel, 0, len(b.models))
	for _, m := range b.models {
		kinds := make([]PullUsageKind, 0, len(m.kinds))
		for _, k := range m.kinds {
			kinds = append(kinds, PullUsageKind{
				Kind:    k.kind,
				Jobs:    k.jobs,
				Tokens:  k.Tokens,
				PerPull: perPullOf(k.jobs, k.Tokens, mergedPulls),
			})
		}
		slices.SortFunc(kinds, func(x, y PullUsageKind) int {
			return cmp.Compare(usageKindRank(x.Kind), usageKindRank(y.Kind))
		})
		out = append(out, PullUsageModel{
			Model:   m.model,
			Jobs:    m.jobs,
			Tokens:  m.Tokens,
			PerPull: perPullOf(m.jobs, m.Tokens, mergedPulls),
			Kinds:   kinds,
		})
	}
	slices.SortFunc(out, func(x, y PullUsageModel) int {
		return cmp.Or(cmp.Compare(y.total(), x.total()), cmp.Compare(y.Jobs, x.Jobs), strings.Compare(x.Model, y.Model))
	})
	return out
}

func buildPullUsage(since, until, validFromMs int64, periodPRs, allIssuePRs []pullUsagePR, jobs []pullUsageJob, lines []countedLine) PullUsageReport {
	inPeriod := make(map[string]bool, len(periodPRs))
	for _, pr := range periodPRs {
		inPeriod[pr.ChangeID] = true
	}
	byIssue := map[string][]pullUsagePR{}
	for _, pr := range allIssuePRs {
		pr.InPeriod = inPeriod[pr.ChangeID]
		byIssue[pr.IssueID] = append(byIssue[pr.IssueID], pr)
	}
	for id := range byIssue {
		slices.SortFunc(byIssue[id], func(x, y pullUsagePR) int {
			return cmp.Or(cmp.Compare(x.MergedAt, y.MergedAt), strings.Compare(x.ChangeID, y.ChangeID))
		})
	}
	linesByJob := map[string][]countedLine{}
	for _, l := range lines {
		linesByJob[l.RunID] = append(linesByJob[l.RunID], l)
	}

	pullsBucket := newPullUsageBucket()
	standaloneBucket := newPullUsageBucket()
	otherBucket := newPullUsageBucket()
	matchedPRs := map[string]bool{}
	olderJobs := 0

	matchPR := func(j pullUsageJob) (pullUsagePR, bool) {
		if j.IssueID == nil {
			return pullUsagePR{}, false
		}
		prs := byIssue[*j.IssueID]
		if len(prs) == 0 {
			return pullUsagePR{}, false
		}
		if j.PRNumber != nil {
			repo := deref(j.RepoID)
			for _, pr := range prs {
				if pr.PRNumber == *j.PRNumber && (repo == "" || pr.RepoID == repo) {
					return pr, true
				}
			}
			return pullUsagePR{}, false
		}
		for _, pr := range prs {
			if pr.MergedAt+mergedAtSecondGraceMs >= j.StartedAt {
				return pr, true
			}
		}
		return pullUsagePR{}, false
	}

	for _, j := range jobs {
		own := linesByJob[j.ID]
		if len(own) == 0 {
			continue
		}
		inWindow := j.StartedAt >= since && j.StartedAt < until
		standalone := j.TalkID != nil || j.IssueID == nil
		kind := usageJobKind(j.Reason, standalone, j.IgnoresBlockers, j.PRNumber != nil, j.RestartedAt != nil, j.FirstPREvent, j.FirstInputKind)
		if standalone {
			if !inWindow {
				continue
			}
			standaloneBucket.addJob(kind, own)
			if j.StartedAt < validFromMs {
				olderJobs++
			}
			continue
		}
		if pr, ok := matchPR(j); ok && pr.InPeriod {
			matchedPRs[pr.ChangeID] = true
			pullsBucket.addJob(kind, own)
			if j.StartedAt < validFromMs {
				olderJobs++
			}
			continue
		}
		if inWindow {
			otherBucket.addJob(kind, own)
			if j.StartedAt < validFromMs {
				olderJobs++
			}
		}
	}

	mergedPulls := len(matchedPRs)
	return PullUsageReport{
		Since:            since,
		Until:            until,
		ValidFrom:        usageValidFromDate,
		ValidFromVersion: usageValidFromVersion,
		OlderJobs:        olderJobs,
		MergedPulls:      mergedPulls,
		Pulls:            pullsBucket.finish(mergedPulls),
		Standalone:       standaloneBucket.finish(0),
		OtherIssues:      otherBucket.finish(0),
	}
}
