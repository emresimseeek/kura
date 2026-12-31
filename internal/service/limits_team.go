package service

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/emresimseeek/kura/internal/recurrence"
	"github.com/emresimseeek/kura/internal/store"
)

// Default limits protect newcomers from runaway token spend; 0 disables a limit.
const (
	defaultMaxJobTokens       int64 = 3_000_000
	defaultMaxDayTokens       int64 = 15_000_000
	defaultProjectMonthTokens int64 = 100_000_000
	maxAgentTokenLimit        int64 = 1_000_000_000
	maxProjectTokenLimit      int64 = 10_000_000_000

	maxOpenProposals = 5
	maxProposalText  = 2_000
	maxTeamDepth     = 64
	maxPlannedWork   = 100
)

const (
	reviewCommitRunnerVersion = "2.6.0"
	ownHomeRunnerVersion      = "2.7.1"
	// serverPushRunnerVersion is the first runner that pushes through the server.
	serverPushRunnerVersion = "2.7.1"
	// pushRunnerPatience is how long a job waits for that runner before the wait counts
	// as a standstill: a runner that updates itself looks once a day.
	pushRunnerPatience = 25 * time.Hour

	waitOpenCodeOutside     = "Waiting: a job on text from outside does not run with OpenCode, which keeps the sign-in and the transcripts of all jobs in one database; give the agent another program in its settings"
	waitOldRunner           = "Waiting: the runner needs Kura 2.2 or newer for this job, update it"
	waitNeutralBranchRunner = "Waiting: the runner needs Kura 2.3 or newer for a neutral branch in a public repository, update it"
	waitReviewCommitRunner  = "Waiting: the runner needs Kura " + reviewCommitRunnerVersion + " or newer to review a pull request from a branch Kura did not create, update it"
	waitPushRunner          = "Waiting for the runner to be updated to " + serverPushRunnerVersion + ": run kura update there and restart it, or pull the new image of its container. Automatic updates take up to a day"
	waitDayLimit            = "Waiting: daily token limit reached"
	waitMonthLimit          = "Waiting: monthly token limit reached"
	waitQuietHours          = "Waiting for quiet hours to end"
)

var quietWeekdays = []string{"mon", "tue", "wed", "thu", "fri", "sat", "sun"}

func weekdayKey(d time.Weekday) string {
	return quietWeekdays[(int(d)+6)%7]
}

// QuietHours pauses starting new jobs on a runner during the configured window in the owner's time zone.
type QuietHours struct {
	Enabled bool     `json:"enabled"`
	Days    []string `json:"days,omitempty" doc:"Days of week: mon, tue, wed, thu, fri, sat, sun"`
	From    string   `json:"from,omitempty" doc:"Start time HH:MM in owner's time zone"`
	To      string   `json:"to,omitempty" doc:"End time HH:MM in owner's time zone (may wrap past midnight)"`
}

func parseClockMinutes(s string) (int, error) {
	if len(s) != 5 || s[2] != ':' {
		return 0, invalid("Quiet hours time must be HH:MM")
	}
	t, err := time.Parse("15:04", s)
	if err != nil {
		return 0, invalid("Quiet hours time must be HH:MM")
	}
	return t.Hour()*60 + t.Minute(), nil
}

func cleanQuietHours(in QuietHours) (QuietHours, error) {
	out := QuietHours{Enabled: in.Enabled, Days: []string{}, From: strings.TrimSpace(in.From), To: strings.TrimSpace(in.To)}
	if !out.Enabled && len(in.Days) == 0 && out.From == "" && out.To == "" {
		return out, nil
	}
	seen := map[string]bool{}
	for _, raw := range in.Days {
		d := strings.ToLower(strings.TrimSpace(raw))
		if !slices.Contains(quietWeekdays, d) {
			return out, invalid("Quiet hours days must be mon, tue, wed, thu, fri, sat or sun")
		}
		if !seen[d] {
			seen[d] = true
			out.Days = append(out.Days, d)
		}
	}
	if out.From != "" {
		if _, err := parseClockMinutes(out.From); err != nil {
			return out, err
		}
	}
	if out.To != "" {
		if _, err := parseClockMinutes(out.To); err != nil {
			return out, err
		}
	}
	if out.Enabled {
		if len(out.Days) == 0 {
			return out, invalid("Select at least one day for quiet hours")
		}
		if out.From == "" || out.To == "" {
			return out, invalid("Quiet hours require both from and to times")
		}
		fromMin, _ := parseClockMinutes(out.From)
		toMin, _ := parseClockMinutes(out.To)
		if fromMin == toMin {
			return out, invalid("Quiet hours from and to must differ")
		}
	}
	return out, nil
}

// inQuietHours reports whether now falls inside qh in zone, and when active returns the Unix milli timestamp when it ends.
func inQuietHours(qh QuietHours, zone *time.Location, now time.Time) (bool, int64) {
	if !qh.Enabled || len(qh.Days) == 0 || qh.From == "" || qh.To == "" {
		return false, 0
	}
	fromMin, err1 := parseClockMinutes(qh.From)
	toMin, err2 := parseClockMinutes(qh.To)
	if err1 != nil || err2 != nil || fromMin == toMin {
		return false, 0
	}
	if zone == nil {
		zone = time.UTC
	}
	local := now.In(zone)
	curMin := local.Hour()*60 + local.Minute()
	today := weekdayKey(local.Weekday())
	y, m, d := local.Date()
	toH, toM := toMin/60, toMin%60
	finish := func(dayOffset int) int64 {
		end := time.Date(y, m, d+dayOffset, toH, toM, 0, 0, zone)
		if end.UnixMilli() <= now.UnixMilli() {
			return now.Add(time.Minute).UnixMilli()
		}
		return end.UnixMilli()
	}
	if fromMin < toMin {
		if slices.Contains(qh.Days, today) && curMin >= fromMin && curMin < toMin {
			return true, finish(0)
		}
		return false, 0
	}
	// Overnight window (e.g. 22:00 to 07:00).
	if slices.Contains(qh.Days, today) && curMin >= fromMin {
		return true, finish(1)
	}
	yesterday := weekdayKey(local.AddDate(0, 0, -1).Weekday())
	if slices.Contains(qh.Days, yesterday) && curMin < toMin {
		return true, finish(0)
	}
	return false, 0
}

func runnerState(online, paused, quiet bool) string {
	switch {
	case paused:
		return "paused"
	case !online:
		return "offline"
	case quiet:
		return "quiet"
	default:
		return "online"
	}
}

// Token accounting and limits

// saveAgentJobUsage upserts cumulative usage totals for one job attempt monotonically.
// Sending the same or smaller counts changes nothing.
func saveAgentJobUsage(ctx context.Context, q *store.Q, jobID string, attempt int64, lines []UsageLine, now int64) (bool, error) {
	if len(lines) == 0 || attempt <= 0 {
		return false, nil
	}
	larger := func(col string) string {
		return fmt.Sprintf("%[1]s = CASE WHEN excluded.%[1]s > agent_job_usage.%[1]s THEN excluded.%[1]s ELSE agent_job_usage.%[1]s END", col)
	}
	var changed bool
	for _, l := range lines {
		n, err := q.ExecN(ctx, `INSERT INTO agent_job_usage (job_id, attempt, model, helper, input, cache_write, cache_read, output, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (job_id, attempt, model, helper) DO UPDATE SET `+larger("input")+`, `+larger("cache_write")+`, `+larger("cache_read")+`, `+larger("output")+`,
				updated_at = excluded.updated_at
			WHERE excluded.input > agent_job_usage.input OR excluded.cache_write > agent_job_usage.cache_write
				OR excluded.cache_read > agent_job_usage.cache_read OR excluded.output > agent_job_usage.output`,
			jobID, attempt, l.Model, l.Helper, l.Input, l.CacheWrite, l.CacheRead, l.Output, now)
		if err != nil {
			return false, err
		}
		if n > 0 {
			changed = true
		}
	}
	if changed {
		var totals struct {
			Counted int64 `db:"counted"`
			Cached  int64 `db:"cached"`
		}
		if err := q.Get(ctx, &totals, `SELECT COALESCE(CAST(SUM(input + cache_write + output) AS BIGINT), 0) AS counted,
			COALESCE(CAST(SUM(cache_read) AS BIGINT), 0) AS cached FROM agent_job_usage WHERE job_id = ?`, jobID); err != nil {
			return false, err
		}
		if err := q.Exec(ctx, `UPDATE agent_jobs SET tokens_used = ?, cache_read_tokens = ? WHERE id = ?`, totals.Counted, totals.Cached, jobID); err != nil {
			return false, err
		}
	}
	return changed, nil
}

func dayBounds(now time.Time, zone *time.Location) (startMs, nextMs int64) {
	if zone == nil {
		zone = time.UTC
	}
	l := now.In(zone)
	y, m, d := l.Date()
	start := time.Date(y, m, d, 0, 0, 0, 0, zone)
	next := time.Date(y, m, d+1, 0, 0, 0, 0, zone)
	return start.UnixMilli(), next.UnixMilli()
}

func monthBounds(now time.Time, zone *time.Location) (startMs, nextMs int64) {
	if zone == nil {
		zone = time.UTC
	}
	l := now.In(zone)
	y, m, _ := l.Date()
	start := time.Date(y, m, 1, 0, 0, 0, 0, zone)
	next := time.Date(y, m+1, 1, 0, 0, 0, 0, zone)
	return start.UnixMilli(), next.UnixMilli()
}

func ownerZone(ctx context.Context, q *store.Q, ownerID string) (*time.Location, error) {
	if ownerID == "" {
		return time.UTC, nil
	}
	var z string
	if err := q.Get(ctx, &z, `SELECT time_zone FROM users WHERE id = ?`, ownerID); store.NotFound(err) {
		return time.UTC, nil
	} else if err != nil {
		return nil, err
	}
	return location(z), nil
}

// projectZone returns the time zone used for a project's monthly token budget:
// sprints_auto_by when set, else the workspace owner/first admin, else UTC.
func projectZone(ctx context.Context, q *store.Q, projectID string) (*time.Location, error) {
	var z string
	err := q.Get(ctx, &z, `SELECT COALESCE(
		(SELECT u.time_zone FROM projects p JOIN users u ON u.id = p.sprints_auto_by WHERE p.id = ?),
		(SELECT u.time_zone FROM projects p JOIN workspace_members wm ON wm.workspace_id = p.workspace_id
			JOIN users u ON u.id = wm.user_id
			WHERE p.id = ? AND u.kind = 'human' AND wm.role IN ('owner', 'admin')
			ORDER BY CASE wm.role WHEN 'owner' THEN 0 ELSE 1 END, wm.joined_at, u.id LIMIT 1),
		'UTC')`, projectID, projectID)
	if store.NotFound(err) {
		return time.UTC, nil
	}
	if err != nil {
		return nil, err
	}
	return location(z), nil
}

// jobCountedTokens returns fresh input + cache writes + output across all attempts of jobID,
// also those with another program.
// Cached reads are stored separately and not counted against limits.
func jobCountedTokens(ctx context.Context, q *store.Q, jobID string) (int64, error) {
	var n int64
	err := q.Get(ctx, &n, `SELECT tokens_used FROM agent_jobs WHERE id = ?`, jobID)
	return n, err
}

func agentDayTokens(ctx context.Context, q *store.Q, agentID string, zone *time.Location, now time.Time) (int64, error) {
	startMs, _ := dayBounds(now, zone)
	var n int64
	err := q.Get(ctx, &n, `SELECT COALESCE(CAST(SUM(tokens_used) AS BIGINT), 0)
		FROM agent_jobs
		WHERE agent_id = ? AND COALESCE(started_at, created_at) >= ?`, agentID, startMs)
	return n, err
}

func projectMonthTokens(ctx context.Context, q *store.Q, projectID string, zone *time.Location, now time.Time) (int64, error) {
	startMs, _ := monthBounds(now, zone)
	var n int64
	err := q.Get(ctx, &n, `SELECT COALESCE(CAST(SUM(tokens_used) AS BIGINT), 0)
		FROM agent_jobs
		WHERE project_id = ? AND COALESCE(started_at, created_at) >= ?`, projectID, startMs)
	return n, err
}

// AgentLimitWait reports the limit or program block keeping an agent's queued jobs from starting.
// Used and Allowed are omitted for non-numeric causes and for viewers who do not own the agent.
type AgentLimitWait struct {
	Cause    string `json:"cause" enum:"day_limit,month_limit,limit,signed_out,program_missing,sandbox"`
	Used     *int64 `json:"used,omitempty"`
	Allowed  *int64 `json:"allowed,omitempty"`
	ResumeAt *int64 `json:"resume_at,omitempty"`
	Waiting  int    `json:"waiting"`
	Zone     string `json:"-"`
}

type tokenLimitCheck struct {
	Cause    string
	Detail   string
	Used     int64
	Allowed  int64
	ResumeAt int64
	Zone     string
}

type runningLimitCheck struct {
	Kind     string
	Detail   string
	Used     int64
	Allowed  int64
	ResumeAt int64
	Zone     string
}

func programLimitNoticeScope(runnerID, program, model string) string {
	if model == "" {
		return runnerID + ":" + program
	}
	return runnerID + ":" + program + "\x00" + model
}

func clearLimitNotice(ctx context.Context, q *store.Q, kind, scopeID string) error {
	if scopeID == "" {
		return nil
	}
	return q.Exec(ctx, `DELETE FROM agent_limit_notices WHERE kind = ? AND scope_id = ?`, kind, scopeID)
}

func tokenLimitState(ctx context.Context, q *store.Q, setup AgentSetup, p Project, owner string, now time.Time) (tokenLimitCheck, error) {
	if setup.MaxDayTokens > 0 {
		z, err := ownerZone(ctx, q, owner)
		if err != nil {
			return tokenLimitCheck{}, err
		}
		used, err := agentDayTokens(ctx, q, setup.AgentID, z, now)
		if err != nil {
			return tokenLimitCheck{}, err
		}
		if used >= setup.MaxDayTokens {
			_, nextMs := dayBounds(now, z)
			return tokenLimitCheck{
				Cause: waitCauseDayLimit, Detail: waitDayLimit,
				Used: used, Allowed: setup.MaxDayTokens, ResumeAt: nextMs, Zone: z.String(),
			}, nil
		}
	}
	if p.AgentsMonthTokens > 0 {
		z, err := projectZone(ctx, q, p.ID)
		if err != nil {
			return tokenLimitCheck{}, err
		}
		used, err := projectMonthTokens(ctx, q, p.ID, z, now)
		if err != nil {
			return tokenLimitCheck{}, err
		}
		if used >= p.AgentsMonthTokens {
			_, nextMs := monthBounds(now, z)
			return tokenLimitCheck{
				Cause: waitCauseMonthLimit, Detail: waitMonthLimit,
				Used: used, Allowed: p.AgentsMonthTokens, ResumeAt: nextMs, Zone: z.String(),
			}, nil
		}
	}
	return tokenLimitCheck{}, nil
}

// tokenLimitWait returns a wait reason and earliest rollover timestamp if starting a new job
// for setup in p would violate the agent's daily limit or the project's monthly limit.
func tokenLimitWait(ctx context.Context, q *store.Q, setup AgentSetup, p Project, owner string, now time.Time) (string, int64, error) {
	st, err := tokenLimitState(ctx, q, setup, p, owner, now)
	return st.Detail, st.ResumeAt, err
}

const (
	limitKindNone  = ""
	limitKindJob   = "job"
	limitKindDay   = "day"
	limitKindMonth = "month"
)

// checkRunningJobLimits checks job, agent-daily and project-monthly token caps after a usage update.
func checkRunningJobLimits(ctx context.Context, q *store.Q, j AgentJob, setup AgentSetup, p Project, owner string, now time.Time) (bool, string, error) {
	kind, detail, _, err := checkRunningJobLimitsKind(ctx, q, j, setup, p, owner, now)
	return kind != limitKindNone, detail, err
}

func checkRunningJobLimitsKind(ctx context.Context, q *store.Q, j AgentJob, setup AgentSetup, p Project, owner string, now time.Time) (string, string, int64, error) {
	st, err := checkRunningJobLimitsState(ctx, q, j, setup, p, owner, now)
	return st.Kind, st.Detail, st.ResumeAt, err
}

func checkRunningJobLimitsState(ctx context.Context, q *store.Q, j AgentJob, setup AgentSetup, p Project, owner string, now time.Time) (runningLimitCheck, error) {
	if setup.MaxJobTokens > 0 {
		used, err := jobCountedTokens(ctx, q, j.ID)
		if err != nil {
			return runningLimitCheck{}, err
		}
		if used >= setup.MaxJobTokens {
			return runningLimitCheck{
				Kind: limitKindJob, Detail: fmt.Sprintf("Job token limit reached (%d / %d)", used, setup.MaxJobTokens),
				Used: used, Allowed: setup.MaxJobTokens,
			}, nil
		}
	}
	if setup.MaxDayTokens > 0 && j.AgentID != nil {
		z, err := ownerZone(ctx, q, owner)
		if err != nil {
			return runningLimitCheck{}, err
		}
		used, err := agentDayTokens(ctx, q, *j.AgentID, z, now)
		if err != nil {
			return runningLimitCheck{}, err
		}
		if used >= setup.MaxDayTokens {
			_, nextMs := dayBounds(now, z)
			return runningLimitCheck{
				Kind: limitKindDay, Detail: fmt.Sprintf("Daily token limit reached for this agent (%d / %d)", used, setup.MaxDayTokens),
				Used: used, Allowed: setup.MaxDayTokens, ResumeAt: nextMs, Zone: z.String(),
			}, nil
		}
	}
	if p.AgentsMonthTokens > 0 {
		z, err := projectZone(ctx, q, p.ID)
		if err != nil {
			return runningLimitCheck{}, err
		}
		used, err := projectMonthTokens(ctx, q, p.ID, z, now)
		if err != nil {
			return runningLimitCheck{}, err
		}
		if used >= p.AgentsMonthTokens {
			_, nextMs := monthBounds(now, z)
			return runningLimitCheck{
				Kind: limitKindMonth, Detail: fmt.Sprintf("Monthly token limit reached for this project (%d / %d)", used, p.AgentsMonthTokens),
				Used: used, Allowed: p.AgentsMonthTokens, ResumeAt: nextMs, Zone: z.String(),
			}, nil
		}
	}
	return runningLimitCheck{}, nil
}

// resolveAgentLimitWait reuses tokenLimitState and chooseJobProgram to report whether an agent's
// queued jobs are currently held back by a token limit or program availability wait.
func resolveAgentLimitWait(ctx context.Context, q *store.Q, p Project, agentID string, nowMs int64, waitingCount int, sampleJob AgentJob, ignoreQueue bool) (*AgentLimitWait, string, error) {
	if agentID == "" || (!ignoreQueue && waitingCount <= 0) {
		return nil, "", nil
	}
	setup, err := loadSetup(ctx, q, agentID)
	if store.NotFound(err) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	if !setup.Enabled {
		return nil, "", nil
	}
	if err := applyTeamNodeOverrides(ctx, q, p.ID, agentID, &setup); err != nil {
		return nil, "", err
	}
	owner, err := agentOwner(ctx, q, agentID)
	if err != nil || owner == "" {
		return nil, "", err
	}
	tok, err := tokenLimitState(ctx, q, setup, p, owner, time.UnixMilli(nowMs))
	if err != nil {
		return nil, "", err
	}
	if tok.Cause != "" {
		used, allowed, resume := tok.Used, tok.Allowed, tok.ResumeAt
		return &AgentLimitWait{
			Cause: tok.Cause, Used: &used, Allowed: &allowed, ResumeAt: &resume, Waiting: waitingCount, Zone: tok.Zone,
		}, owner, nil
	}
	if setup.RunnerID == nil {
		return nil, owner, nil
	}
	runner, err := loadRunnerStateAt(ctx, q, *setup.RunnerID, nowMs)
	if errors.Is(err, errNotFound) {
		return nil, owner, nil
	}
	if err != nil {
		return nil, "", err
	}
	chosen, err := chooseJobProgram(ctx, q, runner, setup, sampleJob, nowMs)
	if err != nil {
		return nil, "", err
	}
	if chosen.WaitCause != "" {
		return &AgentLimitWait{
			Cause: chosen.WaitCause, ResumeAt: optionalTime(chosen.WakeAt), Waiting: waitingCount,
		}, owner, nil
	}
	return nil, owner, nil
}

func formatLimitWaitResume(ms int64, zone string) string {
	loc := time.UTC
	if zone != "" {
		loc = location(zone)
	}
	return time.UnixMilli(ms).In(loc).Format(time.RFC3339)
}

func limitWaitLabel(cause string) string {
	switch cause {
	case waitCauseDayLimit:
		return "daily token limit"
	case waitCauseMonthLimit:
		return "monthly token limit"
	case waitCauseLimit:
		return "usage limit"
	case waitCauseSignedOut:
		return "signed out"
	case waitCauseProgramMissing:
		return "program not installed"
	case waitCauseSandbox:
		return "sandbox unavailable"
	default:
		return cause
	}
}

func formatLimitWaitState(w AgentLimitWait, showNumbers bool) string {
	label := limitWaitLabel(w.Cause)
	var parts []string
	if showNumbers && w.Used != nil && w.Allowed != nil {
		parts = append(parts, fmt.Sprintf("%d/%d", *w.Used, *w.Allowed))
	}
	if w.ResumeAt != nil && *w.ResumeAt > 0 {
		parts = append(parts, "until "+formatLimitWaitResume(*w.ResumeAt, w.Zone))
	}
	if len(parts) == 0 {
		return label
	}
	return label + " (" + strings.Join(parts, ", ") + ")"
}

func formatLimitWaitNote(w AgentLimitWait, showNumbers bool) string {
	label := limitWaitLabel(w.Cause)
	if showNumbers && w.Used != nil && w.Allowed != nil {
		label = fmt.Sprintf("%s (%d/%d)", label, *w.Used, *w.Allowed)
	}
	if w.ResumeAt != nil && *w.ResumeAt > 0 {
		return fmt.Sprintf("Waits at %s; starts at %s.", label, formatLimitWaitResume(*w.ResumeAt, w.Zone))
	}
	return fmt.Sprintf("Waits at %s.", label)
}

// AgentLimitNote returns a short sentence when agentID is currently blocked by a token or program limit in projectID.
func (s *Service) AgentLimitNote(ctx context.Context, a Actor, projectID, agentID string) (string, error) {
	if projectID == "" || agentID == "" {
		return "", nil
	}
	q := s.DB.Q()
	acc, err := s.project(ctx, q, a, projectID, canRead)
	if err != nil {
		return "", err
	}
	mainID, err := mainAgent(ctx, q, agentID)
	if err != nil || mainID == "" {
		return "", err
	}
	lw, owner, err := resolveAgentLimitWait(ctx, q, acc.Project, mainID, s.clock().UnixMilli(), 0, AgentJob{}, true)
	if err != nil || lw == nil {
		return "", err
	}
	callerOwner := a.UserID
	if a.Kind == "agent" {
		callerOwner, err = agentOwner(ctx, q, a.UserID)
		if err != nil {
			return "", err
		}
	}
	return formatLimitWaitNote(*lw, callerOwner == owner), nil
}

// notifyAgentLimitWait records at most one owner inbox notice per limit episode when work waits.
func (s *Service) notifyAgentLimitWait(ctx context.Context, q *store.Q, projectID, agentID, ownerID, runnerID, runnerName, program, limitScope string, w AgentLimitWait, nowMs int64) error {
	if ownerID == "" || agentID == "" {
		return nil
	}
	var (
		n   int64
		err error
	)
	switch w.Cause {
	case waitCauseDayLimit:
		if w.ResumeAt == nil {
			return nil
		}
		n, err = q.ExecN(ctx, `INSERT INTO agent_limit_notices (owner_id, kind, scope_id, notified_for, notified_at)
			VALUES (?, ?, ?, ?, ?)
			ON CONFLICT (owner_id, kind, scope_id) DO UPDATE SET
				notified_for = excluded.notified_for,
				notified_at = excluded.notified_at
			WHERE agent_limit_notices.notified_for <> excluded.notified_for`,
			ownerID, w.Cause, agentID, *w.ResumeAt, nowMs)
	case waitCauseMonthLimit:
		if w.ResumeAt == nil {
			return nil
		}
		n, err = q.ExecN(ctx, `INSERT INTO agent_limit_notices (owner_id, kind, scope_id, notified_for, notified_at)
			VALUES (?, ?, ?, ?, ?)
			ON CONFLICT (owner_id, kind, scope_id) DO UPDATE SET
				notified_for = excluded.notified_for,
				notified_at = excluded.notified_at
			WHERE agent_limit_notices.notified_for <> excluded.notified_for`,
			ownerID, w.Cause, projectID, *w.ResumeAt, nowMs)
	case waitCauseLimit:
		scope := firstNonEmpty(limitScope, programLimitNoticeScope(runnerID, program, ""))
		var resume *int64
		if w.ResumeAt != nil && *w.ResumeAt > 0 {
			resume = w.ResumeAt
		}
		n, err = q.ExecN(ctx, `INSERT INTO agent_limit_notices (owner_id, kind, scope_id, notified_for, notified_at)
			VALUES (?, ?, ?, ?, ?)
			ON CONFLICT (owner_id, kind, scope_id) DO NOTHING`,
			ownerID, w.Cause, scope, resume, nowMs)
	default:
		return nil
	}
	if err != nil || n == 0 {
		return err
	}
	var waiting int
	if err := q.Get(ctx, &waiting, `SELECT COUNT(*) FROM agent_jobs WHERE project_id = ? AND agent_id = ? AND state = 'queued' AND handed_at IS NULL`, projectID, agentID); err != nil {
		return err
	}
	var agName string
	if err := q.Get(ctx, &agName, `SELECT name FROM users WHERE id = ?`, agentID); err != nil && !store.NotFound(err) {
		return err
	}
	details := map[string]any{
		"agent_id":   agentID,
		"agent":      agName,
		"project_id": projectID,
		"cause":      w.Cause,
		"waiting":    waiting,
	}
	if runnerID != "" {
		details["runner_id"] = runnerID
	}
	if runnerName != "" {
		details["runner"] = runnerName
	}
	if program != "" {
		details["program"] = program
	}
	if w.Used != nil && w.Allowed != nil {
		details["used"] = *w.Used
		details["allowed"] = *w.Allowed
	}
	if w.ResumeAt != nil && *w.ResumeAt > 0 {
		details["resume_at"] = *w.ResumeAt
	}
	return s.addNotice(ctx, q, ownerID, noticeRunnerLimit, details)
}

func (s *Service) wakeAgentLimitJobs(ctx context.Context, q *store.Q, agentID string) error {
	if err := clearLimitNotice(ctx, q, waitCauseDayLimit, agentID); err != nil {
		return err
	}
	var jobs []struct {
		ID        string  `db:"id"`
		IssueID   *string `db:"issue_id"`
		TalkID    *string `db:"talk_id"`
		ProjectID string  `db:"project_id"`
		RunnerID  *string `db:"runner_id"`
	}
	if err := q.Select(ctx, &jobs, `SELECT id, issue_id, talk_id, project_id, runner_id FROM agent_jobs
		WHERE agent_id = ? AND state = 'queued' AND (detail = ? OR wait_cause = ?)`, agentID, waitDayLimit, waitCauseDayLimit); err != nil {
		return err
	}
	for _, j := range jobs {
		if err := q.Exec(ctx, `UPDATE agent_jobs SET detail = '', wait_cause = '', not_before = NULL WHERE id = ?`, j.ID); err != nil {
			return err
		}
		if err := s.publishJobTarget(ctx, q, j.ID, j.IssueID, j.TalkID, j.ProjectID, "job.changed", nil); err != nil {
			return err
		}
		s.wakeRunners(q, deref(j.RunnerID))
	}
	return nil
}

// releaseProgramWaits lets the jobs of an agent choose their program anew, because its
// choice of programs changed. Otherwise they would sit out the limit of the former one.
func releaseProgramWaits(ctx context.Context, q *store.Q, agentID string) error {
	return q.Exec(ctx, `UPDATE agent_jobs SET wait_cause = '', detail = '', not_before = NULL
		WHERE agent_id = ? AND state = 'queued' AND handed_at IS NULL AND wait_cause IN (?, ?, ?)`,
		agentID, waitCauseLimit, waitCauseSignedOut, waitCauseProgramMissing)
}

func (s *Service) chooseProgramAnew(ctx context.Context, q *store.Q, agentIDs ...string) error {
	for _, id := range uniqueNonEmpty(agentIDs) {
		if err := releaseProgramWaits(ctx, q, id); err != nil {
			return err
		}
		setup, err := loadSetup(ctx, q, id)
		if store.NotFound(err) {
			continue
		}
		if err != nil {
			return err
		}
		s.wakeRunners(q, deref(setup.RunnerID))
	}
	return nil
}

func (s *Service) wakeProjectLimitJobs(ctx context.Context, q *store.Q, projectID string) error {
	if err := clearLimitNotice(ctx, q, waitCauseMonthLimit, projectID); err != nil {
		return err
	}
	var jobs []struct {
		ID       string  `db:"id"`
		IssueID  *string `db:"issue_id"`
		TalkID   *string `db:"talk_id"`
		RunnerID *string `db:"runner_id"`
	}
	if err := q.Select(ctx, &jobs, `SELECT id, issue_id, talk_id, runner_id FROM agent_jobs
		WHERE project_id = ? AND state = 'queued' AND (detail = ? OR wait_cause = ?)`, projectID, waitMonthLimit, waitCauseMonthLimit); err != nil {
		return err
	}
	for _, j := range jobs {
		if err := q.Exec(ctx, `UPDATE agent_jobs SET detail = '', wait_cause = '', not_before = NULL WHERE id = ?`, j.ID); err != nil {
			return err
		}
		if err := s.publishJobTarget(ctx, q, j.ID, j.IssueID, j.TalkID, projectID, "job.changed", nil); err != nil {
			return err
		}
		s.wakeRunners(q, deref(j.RunnerID))
	}
	return nil
}

// Team tree

type TeamNode struct {
	ID           string  `db:"id" json:"id"`
	ProjectID    string  `db:"project_id" json:"project_id"`
	TeamOf       string  `db:"team_of" json:"team_of"`
	Role         string  `db:"role" json:"role"`
	Purpose      string  `db:"purpose" json:"purpose"`
	Duty         string  `db:"duty" json:"duty" enum:"auto,divides,works"`
	AgentID      string  `db:"agent_id" json:"agent_id"`
	AgentKind    string  `db:"agent_kind" json:"-"`
	AgentName    string  `db:"agent_name" json:"agent_name"`
	OwnerID      string  `db:"owner_id" json:"owner_id"`
	OwnerName    *string `db:"owner_name" json:"-"`
	ParentID     *string `db:"parent_id" json:"parent_id"`
	Position     int64   `db:"position" json:"position"`
	Program      *string `db:"program" json:"program"`
	Model        *string `db:"model" json:"model"`
	Effort       *string `db:"effort" json:"effort"`
	Instructions *string `db:"instructions" json:"instructions"`
	AddedBy      *string `db:"added_by" json:"-"`
	CreatedAt    int64   `db:"created_at" json:"created_at"`
	UpdatedAt    int64   `db:"updated_at" json:"updated_at"`

	EffectiveProgram      string          `db:"effective_program" json:"effective_program"`
	EffectiveModel        string          `db:"effective_model" json:"effective_model"`
	EffectiveEffort       string          `db:"effective_effort" json:"effective_effort"`
	EffectiveInstructions string          `db:"effective_instructions" json:"effective_instructions"`
	EffectiveDuty         string          `db:"-" json:"effective_duty" enum:"divides,works"`
	HasChildren           bool            `db:"has_children" json:"has_children"`
	HasSetup              bool            `db:"has_setup" json:"has_setup"`
	SetupEnabled          bool            `db:"setup_enabled" json:"setup_enabled"`
	HasRunner             bool            `db:"has_runner" json:"has_runner"`
	ActiveJob             *AgentJob       `db:"-" json:"active_job,omitempty"`
	LimitWait             *AgentLimitWait `db:"-" json:"limit_wait,omitempty"`
	TokensToday           int64           `db:"-" json:"tokens_today"`
}

type TeamNodeInput struct {
	Role         string  `json:"role"`
	Purpose      string  `json:"purpose,omitempty"`
	Duty         string  `json:"duty,omitempty" enum:"auto,divides,works"`
	AgentID      string  `json:"agent_id"`
	ParentID     *string `json:"parent_id,omitempty"`
	Position     *int64  `json:"position,omitempty"`
	Program      *string `json:"program,omitempty" enum:"claude code,codex,antigravity,opencode"`
	Model        *string `json:"model,omitempty"`
	Effort       *string `json:"effort,omitempty"`
	Instructions *string `json:"instructions,omitempty"`
}

type TeamNodePatch struct {
	Role         *string `json:"role,omitempty"`
	Purpose      *string `json:"purpose,omitempty"`
	Duty         *string `json:"duty,omitempty" enum:"auto,divides,works"`
	AgentID      *string `json:"agent_id,omitempty"`
	ParentID     *string `json:"parent_id,omitempty" doc:"Empty string moves node to the top (root)"`
	Position     *int64  `json:"position,omitempty"`
	Program      *string `json:"program,omitempty" doc:"Empty string clears override"`
	Model        *string `json:"model,omitempty" doc:"Empty string clears override"`
	Effort       *string `json:"effort,omitempty" doc:"Empty string clears override"`
	Instructions *string `json:"instructions,omitempty" doc:"Empty string clears override"`
}

type ProjectTeamSummary struct {
	UserID     string `db:"user_id" json:"user_id"`
	Name       string `db:"name" json:"name"`
	AgentCount int64  `db:"agent_count" json:"agent_count"`
	Working    int64  `db:"working" json:"working"`
}

const teamNodeSelect = `SELECT n.id, n.project_id, n.team_of, n.role, n.purpose, n.duty, n.agent_id, u.kind AS agent_kind, u.name AS agent_name, COALESCE(u.owner_id, '') AS owner_id,
	CASE WHEN u.kind = 'agent' THEN ow.name END AS owner_name,
	n.parent_id, n.position, n.program, n.model, n.effort, n.instructions, n.added_by, n.created_at, n.updated_at,
	COALESCE(n.program, s.program, '') AS effective_program,
	COALESCE(n.model, s.model, '') AS effective_model,
	COALESCE(n.effort, s.effort, '') AS effective_effort,
	COALESCE(n.instructions, s.instructions, '') AS effective_instructions,
	EXISTS (SELECT 1 FROM team_nodes c WHERE c.parent_id = n.id AND c.project_id = n.project_id AND c.team_of = n.team_of) AS has_children,
	CASE WHEN s.agent_id IS NOT NULL THEN TRUE ELSE FALSE END AS has_setup,
	COALESCE(s.enabled, FALSE) AS setup_enabled,
	CASE WHEN s.runner_id IS NOT NULL THEN TRUE ELSE FALSE END AS has_runner
	FROM team_nodes n
	JOIN users u ON u.id = n.agent_id
	LEFT JOIN users m ON m.id = u.program_of
	LEFT JOIN users ow ON u.kind = 'agent' AND ow.id = COALESCE(u.owner_id, m.owner_id)
	LEFT JOIN agent_setups s ON s.agent_id = n.agent_id `

func loadTeamNode(ctx context.Context, q *store.Q, id string) (TeamNode, error) {
	var n TeamNode
	err := q.Get(ctx, &n, teamNodeSelect+`WHERE n.id = ?`, id)
	if err == nil {
		n.AgentName = PersonName(n.AgentKind, n.AgentName, n.OwnerName)
		n.EffectiveDuty = effectiveNodeDuty(n.Duty, n.HasChildren)
	}
	return n, orNotFound(err)
}

func sameOptStr(a, b *string) bool {
	return (a == nil) == (b == nil) && (a == nil || *a == *b)
}

// ProjectTeams lists the people who have at least one agent in this project's team tree,
// with the caller first and the rest ordered by name.
func (s *Service) ProjectTeams(ctx context.Context, a Actor, projectID string) ([]ProjectTeamSummary, error) {
	q := s.DB.Q()
	if _, err := s.project(ctx, q, a, projectID, canRead); err != nil {
		return nil, err
	}
	caller := a.UserID
	if a.Kind == "agent" {
		var err error
		caller, err = agentOwner(ctx, q, a.UserID)
		if err != nil {
			return nil, err
		}
	}
	out := []ProjectTeamSummary{}
	err := q.Select(ctx, &out, `SELECT n.team_of AS user_id, u.name,
		COUNT(*) AS agent_count,
		COUNT(DISTINCT CASE WHEN EXISTS (
			SELECT 1 FROM agent_jobs j
			WHERE j.project_id = n.project_id AND j.agent_id = n.agent_id AND j.state = 'running'
				AND (j.issue_id IS NOT NULL OR n.team_of = ?)
		) THEN n.agent_id END) AS working
		FROM team_nodes n
		JOIN users u ON u.id = n.team_of
		WHERE n.project_id = ?
		GROUP BY n.team_of, u.name
		ORDER BY CASE WHEN n.team_of = ? THEN 0 ELSE 1 END, LOWER(u.name), n.team_of`, caller, projectID, caller)
	return out, err
}

func (s *Service) TeamNodes(ctx context.Context, a Actor, projectID, of string) ([]TeamNode, error) {
	q := s.DB.Q()
	if _, err := s.project(ctx, q, a, projectID, canRead); err != nil {
		return nil, err
	}
	teamOf := strings.TrimSpace(of)
	if a.Kind == "agent" {
		owner, err := agentOwner(ctx, q, a.UserID)
		if err != nil {
			return nil, err
		}
		if teamOf == "" {
			teamOf = owner
		} else if teamOf != owner {
			return nil, errForbidden
		}
	} else if teamOf == "" {
		teamOf = a.UserID
	}
	out := []TeamNode{}
	if teamOf == "" {
		return out, nil
	}
	if err := q.Select(ctx, &out, teamNodeSelect+`WHERE n.project_id = ? AND n.team_of = ? ORDER BY CASE WHEN n.parent_id IS NULL THEN 0 ELSE 1 END, n.position, n.id`, projectID, teamOf); err != nil {
		return nil, err
	}
	if len(out) > 0 {
		ownerByAgent := make(map[string]string, len(out))
		for i := range out {
			out[i].AgentName = PersonName(out[i].AgentKind, out[i].AgentName, out[i].OwnerName)
			ownerByAgent[out[i].AgentID] = out[i].OwnerID
		}
		nowTime := s.clock()
		nowMs := nowTime.UnixMilli()
		var allowedIssues map[string]bool
		var allowedIDs []string
		if a.outsideConfined() {
			var err error
			allowedIssues, allowedIDs, err = s.outsideAllowedIssues(ctx, q, a)
			if err != nil {
				return nil, err
			}
		}
		var openJobs []AgentJob
		if err := q.Select(ctx, &openJobs, jobSelect+`WHERE j.project_id = ? AND j.agent_id IS NOT NULL AND j.state IN ('queued', 'running', 'waiting')
			ORDER BY CASE j.state WHEN 'running' THEN 0 WHEN 'waiting' THEN 1 ELSE 2 END, j.id DESC`, projectID); err != nil {
			return nil, err
		}
		if a.outsideConfined() {
			openJobs = slices.DeleteFunc(openJobs, func(j AgentJob) bool {
				return j.IssueID == nil || !allowedIssues[*j.IssueID]
			})
		}
		if err := fillJobs(ctx, q, openJobs, a.UserID, nowMs); err != nil {
			return nil, err
		}
		activeByAgent := make(map[string]*AgentJob, len(out))
		queuedCountByAgent := make(map[string]int, len(out))
		sampleQueuedByAgent := make(map[string]AgentJob, len(out))
		for i := range openJobs {
			aid := deref(openJobs[i].AgentID)
			if aid == "" {
				continue
			}
			// Talk jobs are visible only to the owner of the agent.
			if openJobs[i].IssueID == nil && ownerByAgent[aid] != a.UserID {
				continue
			}
			if openJobs[i].State == jobQueued && openJobs[i].HandedAt == nil {
				queuedCountByAgent[aid]++
				if _, has := sampleQueuedByAgent[aid]; !has {
					sampleQueuedByAgent[aid] = openJobs[i]
				}
			}
			if activeByAgent[aid] == nil {
				jobCopy := openJobs[i]
				activeByAgent[aid] = &jobCopy
			}
		}

		var proj Project
		hasProj := false
		for i := range out {
			aid := out[i].AgentID
			active := activeByAgent[aid]
			if !out[i].HasSetup || !out[i].SetupEnabled || !out[i].HasRunner || queuedCountByAgent[aid] == 0 || (active != nil && active.State == jobRunning) {
				continue
			}
			if !hasProj {
				if err := q.Get(ctx, &proj, `SELECT * FROM projects WHERE id = ?`, projectID); err != nil {
					return nil, err
				}
				hasProj = true
			}
			lw, _, err := resolveAgentLimitWait(ctx, q, proj, aid, nowMs, queuedCountByAgent[aid], sampleQueuedByAgent[aid], false)
			if err != nil {
				return nil, err
			}
			out[i].LimitWait = lw
		}

		zone := time.UTC
		if a.UserID != "" {
			var err error
			zone, err = ownerZone(ctx, q, a.UserID)
			if err != nil {
				return nil, err
			}
		}
		startMs, nextMs := dayBounds(nowTime, zone)
		var tokenRows []struct {
			AgentID string `db:"agent_id"`
			Tokens  int64  `db:"tokens"`
		}
		var err error
		if a.outsideConfined() {
			if len(allowedIDs) > 0 {
				var tf filter
				tf.in("j.issue_id", allowedIDs)
				args := slices.Concat([]any{projectID}, tf.args, []any{startMs, nextMs})
				err = q.Select(ctx, &tokenRows, `SELECT j.agent_id, COALESCE(CAST(SUM(j.tokens_used) AS BIGINT), 0) AS tokens
					FROM agent_jobs j
					WHERE j.project_id = ? AND j.agent_id IS NOT NULL AND `+tf.String()+`
						AND COALESCE(j.started_at, j.created_at) >= ? AND COALESCE(j.started_at, j.created_at) < ?
					GROUP BY j.agent_id`, args...)
			}
		} else if teamOf == a.UserID {
			err = q.Select(ctx, &tokenRows, `SELECT j.agent_id, COALESCE(CAST(SUM(j.tokens_used) AS BIGINT), 0) AS tokens
				FROM agent_jobs j
				WHERE j.project_id = ? AND j.agent_id IS NOT NULL
					AND COALESCE(j.started_at, j.created_at) >= ? AND COALESCE(j.started_at, j.created_at) < ?
					AND (j.issue_id IS NOT NULL OR EXISTS (SELECT 1 FROM users u WHERE u.id = j.agent_id AND u.owner_id = ?))
				GROUP BY j.agent_id`, projectID, startMs, nextMs, a.UserID)
		} else {
			err = q.Select(ctx, &tokenRows, `SELECT j.agent_id, COALESCE(CAST(SUM(j.tokens_used) AS BIGINT), 0) AS tokens
				FROM agent_jobs j
				WHERE j.project_id = ? AND j.agent_id IS NOT NULL AND j.issue_id IS NOT NULL
					AND COALESCE(j.started_at, j.created_at) >= ? AND COALESCE(j.started_at, j.created_at) < ?
				GROUP BY j.agent_id`, projectID, startMs, nextMs)
		}
		if err != nil {
			return nil, err
		}
		tokensByAgent := make(map[string]int64, len(tokenRows))
		for _, r := range tokenRows {
			tokensByAgent[r.AgentID] = r.Tokens
		}
		for i := range out {
			out[i].EffectiveDuty = effectiveNodeDuty(out[i].Duty, out[i].HasChildren)
			out[i].ActiveJob = activeByAgent[out[i].AgentID]
			out[i].TokensToday = tokensByAgent[out[i].AgentID]
		}
	}
	for i := range out {
		if out[i].OwnerID != a.UserID {
			out[i].Model = nil
			out[i].Effort = nil
			out[i].Instructions = nil
			out[i].EffectiveModel = ""
			out[i].EffectiveEffort = ""
			out[i].EffectiveInstructions = ""
			if out[i].LimitWait != nil {
				out[i].LimitWait.Used = nil
				out[i].LimitWait.Allowed = nil
			}
		}
	}
	return out, nil
}

func validateNodeOverrides(program, model, effort, instructions *string) (p, m, ef, ins *string, err error) {
	if program != nil && strings.TrimSpace(*program) != "" {
		v := strings.ToLower(strings.TrimSpace(*program))
		if !slices.Contains(runnerPrograms, v) {
			return nil, nil, nil, nil, invalid("Program must be one of claude code, codex, antigravity or opencode")
		}
		p = &v
	}
	if model != nil && strings.TrimSpace(*model) != "" {
		v, e := line("Model", *model, 0, 120)
		if e != nil {
			return nil, nil, nil, nil, e
		}
		m = &v
	}
	if effort != nil && strings.TrimSpace(*effort) != "" {
		v, e := line("Effort", *effort, 0, 40)
		if e != nil {
			return nil, nil, nil, nil, e
		}
		ef = &v
	}
	if instructions != nil && *instructions != "" {
		v, e := text("Instructions", strings.ReplaceAll(*instructions, "\r\n", "\n"), 0, maxRunnerInstructions)
		if e != nil {
			return nil, nil, nil, nil, e
		}
		ins = &v
	}
	return p, m, ef, ins, nil
}

func checkTeamAgentAllowed(ctx context.Context, q *store.Q, a Actor, projectID, agentID string) error {
	var ag struct {
		Kind       string  `db:"kind"`
		AgentType  string  `db:"agent_type"`
		ProgramOf  *string `db:"program_of"`
		DisabledAt *int64  `db:"disabled_at"`
		OwnerID    string  `db:"owner_id"`
	}
	err := q.Get(ctx, &ag, `SELECT kind, COALESCE(agent_type, '') AS agent_type, program_of, disabled_at, COALESCE(owner_id, '') AS owner_id FROM users WHERE id = ?`, agentID)
	if store.NotFound(err) || ag.Kind != "agent" || ag.ProgramOf != nil || ag.DisabledAt != nil {
		return invalid("Select an active agent")
	}
	if err != nil {
		return err
	}
	if ag.AgentType != agentRunner {
		return invalid("Select a runner agent")
	}
	if ag.OwnerID != a.UserID {
		return fail(http.StatusForbidden, "forbidden", "Your team may only contain agents that you own")
	}
	lvl, err := agentProjectLevel(ctx, q, agentID, projectID)
	if err != nil {
		return err
	}
	if lvl < canWrite {
		return invalid("This agent cannot write in the project")
	}
	return nil
}

func checkNoTeamCycle(ctx context.Context, q *store.Q, projectID, teamOf, nodeID string, newParentID *string) error {
	if newParentID == nil {
		return nil
	}
	cur := *newParentID
	if cur == nodeID && nodeID != "" {
		return invalid("A team node cannot report to itself")
	}
	seen := map[string]bool{}
	for steps := 0; cur != ""; steps++ {
		if steps >= maxTeamDepth || seen[cur] {
			return invalid("Team tree cannot contain a cycle")
		}
		seen[cur] = true
		if cur == nodeID && nodeID != "" {
			return invalid("Moving this node there would create a cycle")
		}
		var row struct {
			ProjectID string  `db:"project_id"`
			TeamOf    string  `db:"team_of"`
			ParentID  *string `db:"parent_id"`
		}
		err := q.Get(ctx, &row, `SELECT project_id, team_of, parent_id FROM team_nodes WHERE id = ?`, cur)
		if store.NotFound(err) || (err == nil && (row.ProjectID != projectID || row.TeamOf != teamOf)) {
			return invalid("Parent node does not belong to this team")
		}
		if err != nil {
			return err
		}
		cur = deref(row.ParentID)
	}
	return nil
}

func (s *Service) CreateTeamNode(ctx context.Context, a Actor, projectID string, in TeamNodeInput) (TeamNode, error) {
	var out TeamNode
	if err := a.Person(); err != nil {
		return out, err
	}
	role, err := line("Role", in.Role, 1, 80)
	if err != nil {
		return out, err
	}
	purpose, err := validateNodePurpose(in.Purpose)
	if err != nil {
		return out, err
	}
	duty, err := validateNodeDuty(in.Duty)
	if err != nil {
		return out, err
	}
	prog, model, effort, instructions, err := validateNodeOverrides(in.Program, in.Model, in.Effort, in.Instructions)
	if err != nil {
		return out, err
	}
	parentID := optional(deref(in.ParentID))
	agentID := strings.TrimSpace(in.AgentID)
	if agentID == "" {
		return out, invalid("agent_id is required")
	}
	err = s.DB.Tx(ctx, func(q *store.Q) error {
		acc, err := s.project(ctx, q, a, projectID, canWrite)
		if err != nil {
			return err
		}
		if err := lockWork(ctx, q, acc.Project.WorkspaceID, projectID); err != nil {
			return err
		}
		if acc.Project.ArchivedAt != nil {
			return fail(http.StatusConflict, "archived", "The project is archived")
		}
		if err := checkTeamAgentAllowed(ctx, q, a, projectID, agentID); err != nil {
			return err
		}
		if parentID == nil {
			var hasRoot bool
			if err := q.Get(ctx, &hasRoot, `SELECT EXISTS (SELECT 1 FROM team_nodes WHERE project_id = ? AND team_of = ? AND parent_id IS NULL)`, projectID, a.UserID); err != nil {
				return err
			}
			if hasRoot {
				return fail(http.StatusConflict, "exists", "Your team in this project already has a top node")
			}
		} else if err := checkNoTeamCycle(ctx, q, projectID, a.UserID, "", parentID); err != nil {
			return err
		}
		pos := int64(0)
		if in.Position != nil {
			pos = max(*in.Position, 0)
		} else if parentID != nil {
			var maxPos *int64
			if err := q.Get(ctx, &maxPos, `SELECT MAX(position) FROM team_nodes WHERE project_id = ? AND team_of = ? AND parent_id = ?`, projectID, a.UserID, *parentID); err != nil {
				return err
			}
			if maxPos != nil {
				pos = *maxPos + 1
			}
		}
		id, now := store.NewID(), s.clock().UnixMilli()
		if err := q.Insert(ctx, "team_nodes", "id, project_id, team_of, role, purpose, duty, agent_id, parent_id, position, program, model, effort, instructions, added_by, created_at, updated_at",
			id, projectID, a.UserID, role, purpose, duty, agentID, parentID, pos, prog, model, effort, instructions, a.UserID, now, now); err != nil {
			return orConflict(err, "This agent is already in your team for this project, or your team already has a top node")
		}
		if err := s.chooseProgramAnew(ctx, q, agentID); err != nil {
			return err
		}
		out, err = loadTeamNode(ctx, q, id)
		if err != nil {
			return err
		}
		return s.audit(ctx, q, a, "team.node_created", "project", projectID, map[string]any{"node_id": id, "agent_id": agentID, "role": role})
	})
	return out, err
}

func (s *Service) UpdateTeamNode(ctx context.Context, a Actor, projectID, nodeID string, in TeamNodePatch) (TeamNode, error) {
	var out TeamNode
	if err := a.Person(); err != nil {
		return out, err
	}
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		acc, err := s.project(ctx, q, a, projectID, canWrite)
		if err != nil {
			return err
		}
		if err := lockWork(ctx, q, acc.Project.WorkspaceID, projectID); err != nil {
			return err
		}
		cur, err := loadTeamNode(ctx, q, nodeID)
		if err != nil || cur.ProjectID != projectID {
			return errNotFound
		}
		if cur.TeamOf != a.UserID {
			return errForbidden
		}
		if acc.Project.ArchivedAt != nil {
			return fail(http.StatusConflict, "archived", "The project is archived")
		}
		role, purpose, duty, agentID, parentID, pos := cur.Role, cur.Purpose, cur.Duty, cur.AgentID, cur.ParentID, cur.Position
		prog, model, effort, instructions := cur.Program, cur.Model, cur.Effort, cur.Instructions
		if in.Role != nil {
			if role, err = line("Role", *in.Role, 1, 80); err != nil {
				return err
			}
		}
		if in.Purpose != nil {
			if purpose, err = validateNodePurpose(*in.Purpose); err != nil {
				return err
			}
		}
		if in.Duty != nil {
			if duty, err = validateNodeDuty(*in.Duty); err != nil {
				return err
			}
		}
		if in.AgentID != nil && strings.TrimSpace(*in.AgentID) != cur.AgentID {
			agentID = strings.TrimSpace(*in.AgentID)
			if err := checkTeamAgentAllowed(ctx, q, a, projectID, agentID); err != nil {
				return err
			}
		}
		if in.ParentID != nil {
			nextParent := optional(strings.TrimSpace(*in.ParentID))
			if nextParent == nil && cur.ParentID != nil {
				var otherRoot bool
				if err := q.Get(ctx, &otherRoot, `SELECT EXISTS (SELECT 1 FROM team_nodes WHERE project_id = ? AND team_of = ? AND parent_id IS NULL AND id <> ?)`, projectID, cur.TeamOf, nodeID); err != nil {
					return err
				}
				if otherRoot {
					return fail(http.StatusConflict, "exists", "Your team in this project already has a top node")
				}
			}
			if err := checkNoTeamCycle(ctx, q, projectID, cur.TeamOf, nodeID, nextParent); err != nil {
				return err
			}
			parentID = nextParent
		}
		if in.Position != nil {
			pos = max(*in.Position, 0)
		}
		if in.Program != nil || in.Model != nil || in.Effort != nil || in.Instructions != nil {
			vp, vm, ve, vi, err := validateNodeOverrides(in.Program, in.Model, in.Effort, in.Instructions)
			if err != nil {
				return err
			}
			if in.Program != nil {
				prog = vp
			}
			if in.Model != nil {
				model = vm
			}
			if in.Effort != nil {
				effort = ve
			}
			if in.Instructions != nil {
				instructions = vi
			}
		}
		now := s.clock().UnixMilli()
		if err := q.Exec(ctx, `UPDATE team_nodes SET role = ?, purpose = ?, duty = ?, agent_id = ?, parent_id = ?, position = ?, program = ?, model = ?, effort = ?, instructions = ?, updated_at = ? WHERE id = ?`,
			role, purpose, duty, agentID, parentID, pos, prog, model, effort, instructions, now, nodeID); err != nil {
			return orConflict(err, "This agent is already in your team for this project, or your team already has a top node")
		}
		if in.AgentID != nil || in.Program != nil || in.Model != nil {
			if err := s.chooseProgramAnew(ctx, q, cur.AgentID, agentID); err != nil {
				return err
			}
		}
		out, err = loadTeamNode(ctx, q, nodeID)
		if err != nil {
			return err
		}
		return s.audit(ctx, q, a, "team.node_updated", "project", projectID, map[string]any{"node_id": nodeID, "agent_id": agentID, "role": role})
	})
	return out, err
}

func (s *Service) DeleteTeamNode(ctx context.Context, a Actor, projectID, nodeID string) error {
	if err := a.Person(); err != nil {
		return err
	}
	return s.DB.Tx(ctx, func(q *store.Q) error {
		acc, err := s.project(ctx, q, a, projectID, canRead)
		if err != nil {
			return err
		}
		if err := lockWork(ctx, q, acc.Project.WorkspaceID, projectID); err != nil {
			return err
		}
		if acc.Project.ArchivedAt != nil {
			return fail(http.StatusConflict, "archived", "The project is archived")
		}
		cur, err := loadTeamNode(ctx, q, nodeID)
		if err != nil || cur.ProjectID != projectID {
			return errNotFound
		}
		if cur.TeamOf != a.UserID && acc.Level < canManage {
			return errForbidden
		}
		if err := removeTeamNodeRow(ctx, q, cur); err != nil {
			return err
		}
		if err := s.chooseProgramAnew(ctx, q, cur.AgentID); err != nil {
			return err
		}
		return s.audit(ctx, q, a, "team.node_deleted", "project", projectID, map[string]any{"node_id": nodeID, "agent_id": cur.AgentID})
	})
}

// removeTeamNodeRow deletes node and reparents its children cleanly without violating team_nodes_one_root.
func removeTeamNodeRow(ctx context.Context, q *store.Q, node TeamNode) error {
	var children []string
	if err := q.Select(ctx, &children, `SELECT id FROM team_nodes WHERE project_id = ? AND team_of = ? AND parent_id = ? ORDER BY position, id`, node.ProjectID, node.TeamOf, node.ID); err != nil {
		return err
	}
	if len(children) > 0 {
		if node.ParentID != nil {
			for _, cid := range children {
				if err := q.Exec(ctx, `UPDATE team_nodes SET parent_id = ? WHERE id = ?`, *node.ParentID, cid); err != nil {
					return err
				}
			}
		} else {
			// Attach remaining children under children[0], delete old root, then promote children[0].
			promoted := children[0]
			for _, cid := range children[1:] {
				if err := q.Exec(ctx, `UPDATE team_nodes SET parent_id = ? WHERE id = ?`, promoted, cid); err != nil {
					return err
				}
			}
			if err := q.Exec(ctx, `DELETE FROM team_nodes WHERE id = ?`, node.ID); err != nil {
				return err
			}
			return q.Exec(ctx, `UPDATE team_nodes SET parent_id = NULL WHERE id = ?`, promoted)
		}
	}
	return q.Exec(ctx, `DELETE FROM team_nodes WHERE id = ?`, node.ID)
}

// removeAgentFromTeams removes matching team nodes one at a time via removeTeamNodeRow,
// reloading each row so reparenting earlier removals never leaves stale parent_id values.
func removeAgentFromTeams(ctx context.Context, q *store.Q, where string, args ...any) error {
	for {
		var node TeamNode
		err := q.Get(ctx, &node, teamNodeSelect+`WHERE `+where+` ORDER BY CASE WHEN n.parent_id IS NULL THEN 1 ELSE 0 END, n.id LIMIT 1`, args...)
		if store.NotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := removeTeamNodeRow(ctx, q, node); err != nil {
			return err
		}
	}
}

// removeInaccessibleTeamNodes drops team nodes whose agent can no longer write in the project.
func removeInaccessibleTeamNodes(ctx context.Context, q *store.Q, where string, args ...any) error {
	var ids []string
	if err := q.Select(ctx, &ids, `SELECT n.id FROM team_nodes n WHERE `+where+` ORDER BY CASE WHEN n.parent_id IS NULL THEN 1 ELSE 0 END, n.id`, args...); err != nil {
		return err
	}
	for _, id := range ids {
		node, err := loadTeamNode(ctx, q, id)
		if store.NotFound(err) {
			continue
		}
		if err != nil {
			return err
		}
		lvl, err := agentProjectLevel(ctx, q, node.AgentID, node.ProjectID)
		if err != nil {
			return err
		}
		if lvl < canWrite || node.OwnerID != node.TeamOf {
			if err := removeTeamNodeRow(ctx, q, node); err != nil {
				return err
			}
		}
	}
	return nil
}

// withdrawAgentFromTeams removes agentID from project teams where another person added it
// when the owner withdraws permission via works_for.
func withdrawAgentFromTeams(ctx context.Context, q *store.Q, agentID, ownerID, newWorksFor string) error {
	if newWorksFor == worksForMembers {
		return nil
	}
	var rows []TeamNode
	if err := q.Select(ctx, &rows, teamNodeSelect+`WHERE n.agent_id = ? ORDER BY n.id`, agentID); err != nil {
		return err
	}
	for _, node := range rows {
		addedBy := deref(node.AddedBy)
		if addedBy == ownerID {
			continue
		}
		if newWorksFor == worksForOwner {
			if err := removeTeamNodeRow(ctx, q, node); err != nil {
				return err
			}
			continue
		}
		// worksForManagers: remove if whoever added it is no longer a manager of that project.
		if addedBy == "" {
			if err := removeTeamNodeRow(ctx, q, node); err != nil {
				return err
			}
			continue
		}
		lvl, err := actorProjectLevel(ctx, q, addedBy, node.ProjectID)
		if err != nil {
			return err
		}
		if lvl < canManage {
			if err := removeTeamNodeRow(ctx, q, node); err != nil {
				return err
			}
		}
	}
	return nil
}

// isTeamAncestor reports whether aboveAgentID is strictly above belowAgentID in the same personal team tree of projectID.
func isTeamAncestor(ctx context.Context, q *store.Q, projectID, aboveAgentID, belowAgentID string) (bool, error) {
	if projectID == "" || aboveAgentID == "" || belowAgentID == "" || aboveAgentID == belowAgentID {
		return false, nil
	}
	var start struct {
		ParentID *string `db:"parent_id"`
		TeamOf   string  `db:"team_of"`
	}
	err := q.Get(ctx, &start, `SELECT parent_id, team_of FROM team_nodes WHERE project_id = ? AND agent_id = ?`, projectID, belowAgentID)
	if store.NotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	seen := map[string]bool{}
	for cur := deref(start.ParentID); cur != ""; {
		if len(seen) >= maxTeamDepth || seen[cur] {
			return false, nil
		}
		seen[cur] = true
		var row struct {
			AgentID  string  `db:"agent_id"`
			ParentID *string `db:"parent_id"`
		}
		err := q.Get(ctx, &row, `SELECT agent_id, parent_id FROM team_nodes WHERE id = ? AND project_id = ? AND team_of = ?`, cur, projectID, start.TeamOf)
		if store.NotFound(err) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if row.AgentID == aboveAgentID {
			return true, nil
		}
		cur = deref(row.ParentID)
	}
	return false, nil
}

func isInProjectTeam(ctx context.Context, q *store.Q, projectID, agentID string) (bool, error) {
	var ok bool
	err := q.Get(ctx, &ok, `SELECT EXISTS (SELECT 1 FROM team_nodes WHERE project_id = ? AND agent_id = ?)`, projectID, agentID)
	return ok, err
}

func isTopTeamAgent(ctx context.Context, q *store.Q, projectID, agentID string) (bool, error) {
	var ok bool
	err := q.Get(ctx, &ok, `SELECT EXISTS (
		SELECT 1 FROM team_nodes n
		JOIN users u ON u.id = n.agent_id
		LEFT JOIN users m ON m.id = u.program_of
		WHERE n.project_id = ? AND n.agent_id = ? AND n.parent_id IS NULL AND n.team_of = COALESCE(u.owner_id, m.owner_id)
	)`, projectID, agentID)
	return ok, err
}

// areTeamSiblings reports whether both agents share the same non-null parent node in the same personal team tree of projectID.
func areTeamSiblings(ctx context.Context, q *store.Q, projectID, aAgentID, bAgentID string) (bool, error) {
	if projectID == "" || aAgentID == "" || bAgentID == "" || aAgentID == bAgentID {
		return false, nil
	}
	var ok bool
	err := q.Get(ctx, &ok, `SELECT EXISTS (
		SELECT 1 FROM team_nodes a JOIN team_nodes b
			ON a.project_id = b.project_id AND a.team_of = b.team_of AND a.parent_id IS NOT NULL AND a.parent_id = b.parent_id
		WHERE a.project_id = ? AND a.agent_id = ? AND b.agent_id = ?)`, projectID, aAgentID, bAgentID)
	return ok, err
}

// applyTeamNodeOverrides applies non-NULL node overrides for (projectID, agentID) onto setup.
func applyTeamNodeOverrides(ctx context.Context, q *store.Q, projectID, agentID string, setup *AgentSetup) error {
	var ov struct {
		Program      *string `db:"program"`
		Model        *string `db:"model"`
		Effort       *string `db:"effort"`
		Instructions *string `db:"instructions"`
	}
	err := q.Get(ctx, &ov, `SELECT program, model, effort, instructions FROM team_nodes WHERE project_id = ? AND agent_id = ?`, projectID, agentID)
	if store.NotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if ov.Program != nil {
		setup.Program = *ov.Program
	}
	if ov.Model != nil {
		setup.Model = *ov.Model
	}
	if ov.Effort != nil {
		setup.Effort = *ov.Effort
	}
	if ov.Instructions != nil {
		setup.Instructions = *ov.Instructions
	}
	return nil
}

// notifyParentTeamAgent wakes the parent issue's agent when a sub-issue finishes,
// needs a decision, or fails — only when the parent agent is above the child agent
// in the project's team tree. Multiple events collapse into one open job with several inputs.
func (s *Service) notifyParentTeamAgent(ctx context.Context, q *store.Q, p Project, child Issue, kind, detail string) error {
	_, err := s.notifyParentTeamAgentSent(ctx, q, p, child, kind, detail)
	return err
}

// notifyParentTeamAgentSent is notifyParentTeamAgent returning whether the parent agent was told.
func (s *Service) notifyParentTeamAgentSent(ctx context.Context, q *store.Q, p Project, child Issue, kind, detail string) (bool, error) {
	if child.ParentID == nil || !p.AgentsRun || p.ArchivedAt != nil {
		return false, nil
	}
	if outside, err := fromOutside(ctx, q, child.ID); err != nil || outside {
		return false, err
	}
	if err := q.Lock(ctx, "issues", *child.ParentID); err != nil {
		return false, err
	}
	parent, err := loadIssue(ctx, q, *child.ParentID)
	if store.NotFound(err) || err != nil {
		return false, err
	}
	if parent.ResolvedAt != nil || parent.ArchivedAt != nil || parent.DeletedAt != nil || parent.AssigneeID == nil {
		return false, nil
	}
	parentAgent, err := mainAgent(ctx, q, *parent.AssigneeID)
	if err != nil {
		return false, err
	}
	if parentAgent == "" || child.AssigneeID == nil {
		return false, nil
	}
	childAgent, err := mainAgent(ctx, q, *child.AssigneeID)
	if err != nil {
		return false, err
	}
	above, err := isTeamAncestor(ctx, q, p.ID, parentAgent, childAgent)
	if err != nil || !above {
		return false, err
	}
	setup, err := loadSetup(ctx, q, parentAgent)
	if store.NotFound(err) || (err == nil && (!setup.Enabled || setup.RunnerID == nil)) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if paused, err := isPaused(ctx, q, parentAgent); err != nil || paused {
		return false, err
	}
	owner, err := agentOwner(ctx, q, parentAgent)
	if err != nil || owner == "" {
		return false, err
	}
	var runnerOwner string
	if err := q.Get(ctx, &runnerOwner, `SELECT user_id FROM runners WHERE id = ?`, *setup.RunnerID); store.NotFound(err) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	if runnerOwner != owner {
		return false, nil
	}
	if lvl, err := agentProjectLevel(ctx, q, parentAgent, p.ID); err != nil || lvl < canWrite {
		return false, err
	}
	if outside, err := fromOutside(ctx, q, parent.ID); err != nil || outside {
		return false, err
	}
	childOwner, err := agentOwner(ctx, q, childAgent)
	if err != nil {
		return false, err
	}
	if setup.WorksFor == worksForOwner && childOwner != owner {
		return false, nil
	}
	if deref(parent.AgentState) == agentStopped || deref(parent.AgentState) == agentNeedsApproval {
		return false, nil
	}
	// Anti-loop safety cap (matches hooks.go wakesInARow).
	var recentCount int
	if err := q.Get(ctx, &recentCount, `SELECT COUNT(*) FROM agent_job_inputs inp
		JOIN agent_jobs j ON j.id = inp.job_id
		WHERE j.issue_id = ? AND j.agent_id = ? AND inp.kind IN ('child_done', 'child_question', 'child_failed') AND inp.created_at >= ?`,
		parent.ID, parentAgent, s.clock().Add(-time.Hour).UnixMilli()); err != nil {
		return false, err
	}
	if recentCount >= wakesInARow*2 {
		return false, nil
	}

	childKey := issueKey(p.Key, child.Number)
	body := childKey
	if detail != "" {
		cut := 120
		if kind == "child_failed" {
			cut = 300
		}
		body = childKey + " (" + cutRunes(detail, cut) + ")"
	}
	now := s.clock().UnixMilli()
	// Whoever is woken for a question of a confined job is woken by its words.
	var asked bool
	if kind == "child_question" {
		if err := q.Get(ctx, &asked, `SELECT EXISTS (SELECT 1 FROM questions WHERE issue_id = ? AND state = 'open' AND holds AND outside_job)`, child.ID); err != nil {
			return false, err
		}
	}
	if kind == "child_done" {
		var childJobs []AgentJob
		if err := q.Select(ctx, &childJobs, jobSelect+`WHERE j.issue_id = ? ORDER BY j.id DESC LIMIT 1`, child.ID); err != nil {
			return false, err
		}
		if len(childJobs) > 0 {
			parentViewer := Actor{
				UserID:   parentAgent,
				Kind:     "agent",
				AgentID:  parentAgent,
				Via:      "mcp",
				KeyID:    "parent-job",
				Limited:  true,
				Projects: []string{p.ID},
				Scopes:   []string{ScopeRead},
			}
			sum, err := s.buildJobSummary(ctx, q, parentViewer, childJobs[0], now)
			if err != nil {
				return false, err
			}
			if summaryText := FormatJobSummary(sum, maxJobSummaryTextBytes-len(body)-1); summaryText != "" {
				body += "\n" + summaryText
			}
		}
	}
	var open []AgentJob
	if err := q.Select(ctx, &open, jobSelect+`WHERE j.agent_id = ? AND j.issue_id = ? AND j.state IN ('queued', 'running', 'waiting') LIMIT 1`, parentAgent, parent.ID); err != nil {
		return false, err
	}
	if len(open) > 0 {
		if err := q.Insert(ctx, "agent_job_inputs", "id, job_id, kind, body, outside, outside_job, created_at", store.NewID(), open[0].ID, kind, body, asked, asked, now); err != nil {
			return false, err
		}
		if err := s.publishJobTarget(ctx, q, open[0].ID, open[0].IssueID, open[0].TalkID, p.ID, "job.changed", nil); err != nil {
			return false, err
		}
		if !isWaitDetailText(open[0].Detail) {
			s.wakeRunners(q, deref(open[0].RunnerID))
		}
		return true, nil
	}
	jobID := store.NewID()
	waitDetail, err := jobWaitReasonFor(ctx, q, jobID, parent.ID, parent.StatusID, parentAgent, kind, false)
	if err != nil {
		return false, err
	}
	if err := q.Insert(ctx, "agent_jobs", "id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, outside_issue, created_at",
		jobID, parentAgent, parent.ID, p.ID, setup.RunnerID, setup.Program, kind, jobQueued, 0, waitDetail, asked, now); err != nil {
		if store.Conflict(err) {
			return false, nil
		}
		return false, err
	}
	if err := q.Insert(ctx, "agent_job_inputs", "id, job_id, kind, body, outside, outside_job, created_at", store.NewID(), jobID, kind, body, asked, asked, now); err != nil {
		return false, err
	}
	if err := s.publishJobTarget(ctx, q, jobID, &parent.ID, nil, p.ID, "job.changed", nil); err != nil {
		return false, err
	}
	if waitDetail == "" {
		s.wakeRunners(q, deref(setup.RunnerID))
	}
	return true, nil
}

// subIssueSummary reports which sub-issues of parentID are finished, need a decision, failed, or remain open.
// Only issue keys are included so untrusted text is never injected into prompts or inputs.
func subIssueSummary(ctx context.Context, q *store.Q, parentID string) (string, error) {
	var rows []struct {
		Key        string  `db:"issue_key"`
		ResolvedAt *int64  `db:"resolved_at"`
		OpenQ      bool    `db:"open_q"`
		LastState  *string `db:"last_state"`
	}
	if err := q.Select(ctx, &rows, `SELECT p.key || '-' || i.number AS issue_key, i.resolved_at,
		EXISTS (SELECT 1 FROM questions q WHERE q.issue_id = i.id AND q.state = 'open' AND q.holds) AS open_q,
		(SELECT j.state FROM agent_jobs j WHERE j.issue_id = i.id ORDER BY j.id DESC LIMIT 1) AS last_state
		FROM issues i JOIN projects p ON p.id = i.project_id
		WHERE i.parent_id = ? AND i.deleted_at IS NULL AND i.archived_at IS NULL
		ORDER BY i.number, i.id`, parentID); err != nil || len(rows) == 0 {
		return "", err
	}
	var finished, decision, failed, open []string
	for _, r := range rows {
		switch {
		case r.ResolvedAt != nil:
			finished = append(finished, r.Key)
		case r.OpenQ:
			decision = append(decision, r.Key)
		case deref(r.LastState) == jobFailed:
			failed = append(failed, r.Key)
		default:
			open = append(open, r.Key)
		}
	}
	var parts []string
	if len(finished) > 0 {
		parts = append(parts, "Finished: "+strings.Join(finished, ", "))
	}
	if len(decision) > 0 {
		parts = append(parts, "Needs decision: "+strings.Join(decision, ", "))
	}
	if len(failed) > 0 {
		parts = append(parts, "Failed: "+strings.Join(failed, ", "))
	}
	if len(open) > 0 {
		parts = append(parts, "Still open: "+strings.Join(open, ", "))
	}
	if len(parts) == 0 {
		return "", nil
	}
	return strings.Join(parts, ". ") + ".", nil
}

// Project talks

type ProjectTalk struct {
	ID            string       `db:"id" json:"id"`
	ProjectID     string       `db:"project_id" json:"project_id"`
	AgentID       string       `db:"agent_id" json:"agent_id"`
	AgentKind     string       `db:"agent_kind" json:"-"`
	AgentName     string       `db:"agent_name" json:"agent_name"`
	OwnerName     *string      `db:"owner_name" json:"-"`
	Unread        bool         `db:"unread" json:"unread"`
	OpenQuestions int          `db:"-" json:"open_questions"`
	HasSetup      bool         `db:"has_setup" json:"has_setup"`
	CreatedAt     int64        `db:"created_at" json:"created_at"`
	UpdatedAt     int64        `db:"updated_at" json:"updated_at"`
	Job           *AgentJob    `db:"-" json:"job"`
	WaitingFor    []TalkWaiter `db:"-" json:"waiting_for"`
}

const projectTalkSelect = `SELECT t.id, t.project_id, t.agent_id, u.kind AS agent_kind, u.name AS agent_name,
	CASE WHEN u.kind = 'agent' THEN ow.name END AS owner_name, t.unread,
	CASE WHEN s.agent_id IS NOT NULL THEN TRUE ELSE FALSE END AS has_setup,
	t.created_at, t.updated_at
	FROM project_talks t JOIN users u ON u.id = t.agent_id
	LEFT JOIN users m ON m.id = u.program_of
	LEFT JOIN users ow ON u.kind = 'agent' AND ow.id = COALESCE(u.owner_id, m.owner_id)
	LEFT JOIN agent_setups s ON s.agent_id = t.agent_id `

type TalkMessage struct {
	ID          string    `db:"id" json:"id"`
	JobID       string    `db:"job_id" json:"job_id"`
	Kind        string    `db:"kind" json:"kind" enum:"message,answer,agent_answer,no_answer,question,plan"`
	AuthorID    *string   `db:"author_id" json:"author_id"`
	AgentID     *string   `db:"-" json:"agent_id,omitempty"`
	AgentName   string    `db:"-" json:"agent_name,omitempty"`
	IssueID     *string   `db:"-" json:"issue_id,omitempty"`
	IssueKey    string    `db:"-" json:"issue_key,omitempty"`
	Reason      string    `db:"-" json:"reason,omitempty" enum:",paused,no_runner,runner_away,job_ended,timeout"`
	Late        bool      `db:"-" json:"late,omitempty"`
	Body        string    `db:"body" json:"body"`
	Question    *Question `db:"-" json:"question,omitempty"`
	CreatedAt   int64     `db:"created_at" json:"created_at"`
	DeliveredAt *int64    `db:"delivered_at" json:"delivered_at"`
}

func loadTalk(ctx context.Context, q *store.Q, id string) (ProjectTalk, error) {
	var t ProjectTalk
	err := q.Get(ctx, &t, projectTalkSelect+`WHERE t.id = ?`, id)
	if err == nil {
		t.AgentName = PersonName(t.AgentKind, t.AgentName, t.OwnerName)
	}
	return t, orNotFound(err)
}

func loadTalkByAgent(ctx context.Context, q *store.Q, projectID, agentID string) (ProjectTalk, error) {
	var t ProjectTalk
	err := q.Get(ctx, &t, projectTalkSelect+`WHERE t.project_id = ? AND t.agent_id = ?`, projectID, agentID)
	if err == nil {
		t.AgentName = PersonName(t.AgentKind, t.AgentName, t.OwnerName)
	}
	return t, orNotFound(err)
}

func latestTalkJob(ctx context.Context, q *store.Q, talkID, viewer string, now int64) (*AgentJob, error) {
	var jobs []AgentJob
	if err := q.Select(ctx, &jobs, jobSelect+`WHERE j.talk_id = ? ORDER BY CASE WHEN j.state IN ('queued', 'running', 'waiting') THEN 0 ELSE 1 END, j.id DESC LIMIT 1`, talkID); err != nil {
		return nil, err
	}
	if len(jobs) == 0 {
		return nil, nil
	}
	if err := fillJobs(ctx, q, jobs, viewer, now); err != nil {
		return nil, err
	}
	return &jobs[0], nil
}

func canReadTalk(ctx context.Context, q *store.Q, a Actor, _ projectAccess, agentID string) error {
	if agentID != "" {
		owner, err := agentOwner(ctx, q, agentID)
		if err != nil {
			return err
		}
		if owner != "" && owner == a.UserID {
			return nil
		}
	}
	return errForbidden
}

func (s *Service) ProjectTalks(ctx context.Context, a Actor, projectID string) ([]ProjectTalk, error) {
	q := s.DB.Q()
	if _, err := s.project(ctx, q, a, projectID, canRead); err != nil {
		return nil, err
	}
	out := []ProjectTalk{}
	if err := q.Select(ctx, &out, projectTalkSelect+`WHERE t.project_id = ? AND u.owner_id = ? ORDER BY t.updated_at DESC, t.id`, projectID, a.UserID); err != nil {
		return nil, err
	}
	now := s.clock().UnixMilli()
	talkIDs := make([]string, len(out))
	for i := range out {
		talkIDs[i] = out[i].ID
	}
	waitersByTalk, err := loadTalkWaitersMap(ctx, q, talkIDs)
	if err != nil {
		return nil, err
	}
	openByTalk, err := loadTalkOpenQuestionsMap(ctx, q, talkIDs)
	if err != nil {
		return nil, err
	}
	for i := range out {
		out[i].AgentName = PersonName(out[i].AgentKind, out[i].AgentName, out[i].OwnerName)
		j, err := latestTalkJob(ctx, q, out[i].ID, a.UserID, now)
		if err != nil {
			return nil, err
		}
		out[i].Job = j
		out[i].WaitingFor = orEmpty(waitersByTalk[out[i].ID])
		out[i].OpenQuestions = openByTalk[out[i].ID]
	}
	return out, nil
}

func (s *Service) ProjectTalk(ctx context.Context, a Actor, projectID, agentID string) (ProjectTalk, error) {
	q := s.DB.Q()
	acc, err := s.project(ctx, q, a, projectID, canRead)
	if err != nil {
		return ProjectTalk{}, err
	}
	main, err := mainAgent(ctx, q, agentID)
	if err != nil {
		return ProjectTalk{}, err
	}
	if err := canReadTalk(ctx, q, a, acc, main); err != nil {
		return ProjectTalk{}, err
	}
	t, err := loadTalkByAgent(ctx, q, projectID, main)
	if err != nil {
		return ProjectTalk{}, err
	}
	t.Job, err = latestTalkJob(ctx, q, t.ID, a.UserID, s.clock().UnixMilli())
	if err != nil {
		return ProjectTalk{}, err
	}
	t.WaitingFor, err = loadTalkWaiters(ctx, q, t.ID)
	if err != nil {
		return ProjectTalk{}, err
	}
	openByTalk, err := loadTalkOpenQuestionsMap(ctx, q, []string{t.ID})
	t.OpenQuestions = openByTalk[t.ID]
	return t, err
}

func (s *Service) TalkJobs(ctx context.Context, a Actor, projectID, agentID string) ([]AgentJob, error) {
	q := s.DB.Q()
	acc, err := s.project(ctx, q, a, projectID, canRead)
	if err != nil {
		return nil, err
	}
	main, err := mainAgent(ctx, q, agentID)
	if err != nil {
		return nil, err
	}
	if err := canReadTalk(ctx, q, a, acc, main); err != nil {
		return nil, err
	}
	t, err := loadTalkByAgent(ctx, q, projectID, main)
	if errors.Is(err, errNotFound) {
		return noTalkYet[AgentJob](ctx, q, projectID, main)
	}
	if err != nil {
		return nil, err
	}
	out := []AgentJob{}
	now := s.clock().UnixMilli()
	if err := q.Select(ctx, &out, jobSelect+`WHERE j.talk_id = ? ORDER BY j.id DESC LIMIT 50`, t.ID); err != nil {
		return nil, err
	}
	if err := fillJobs(ctx, q, out, a.UserID, now); err != nil {
		return nil, err
	}
	return out, nil
}

// noTalkYet is the answer for an agent to whom nobody has written: an empty list when it
// belongs to the team.
func noTalkYet[T any](ctx context.Context, q *store.Q, projectID, agentID string) ([]T, error) {
	var inTeam bool
	if err := q.Get(ctx, &inTeam, `SELECT EXISTS (SELECT 1 FROM team_nodes WHERE project_id = ? AND agent_id = ?)`, projectID, agentID); err != nil {
		return nil, err
	}
	if !inTeam {
		return nil, errNotFound
	}
	return []T{}, nil
}

const inputKindTalkAnswer = "answer"

func firstNonEmptyLine(s string, maxRunes int) string {
	for _, raw := range strings.Split(s, "\n") {
		line := strings.TrimSpace(strings.TrimRight(raw, "\r"))
		if line != "" {
			return cutRunes(line, maxRunes)
		}
	}
	return ""
}

func extractTalkAnswerFromSteps(steps []JobStep) string {
	var before, after string
	var prevWasText bool
	var prevTextAt int64
	for _, st := range steps {
		if st.Kind == "tool" {
			if strings.TrimSpace(after) != "" {
				before = after
				after = ""
			}
			prevWasText = false
			continue
		}
		if st.Kind == "text" && st.Body != "" {
			if prevWasText && st.At == prevTextAt {
				after += st.Body
			} else {
				if strings.TrimSpace(after) != "" {
					after += "\n\n"
				}
				after += st.Body
			}
			prevWasText = true
			prevTextAt = st.At
			continue
		}
		prevWasText = false
	}
	if strings.TrimSpace(after) != "" {
		return strings.TrimSpace(after)
	}
	return strings.TrimSpace(before)
}

func (s *Service) talkAnswerForEndedJob(ctx context.Context, q *store.Q, jobID string, attempt int64, outcome, detail string) (string, error) {
	switch outcome {
	case jobDone:
		var steps []JobStep
		if attempt > 0 {
			if err := q.Select(ctx, &steps, `SELECT job_id, seq, attempt, kind, title, body, at, ms FROM agent_job_steps WHERE job_id = ? AND attempt = ? ORDER BY seq ASC`, jobID, attempt); err != nil {
				return "", err
			}
		}
		if len(steps) == 0 {
			if err := q.Select(ctx, &steps, `SELECT job_id, seq, attempt, kind, title, body, at, ms FROM agent_job_steps WHERE job_id = ? ORDER BY seq ASC`, jobID); err != nil {
				return "", err
			}
		}
		body := extractTalkAnswerFromSteps(steps)
		if body == "" && strings.TrimSpace(detail) != "" {
			body = strings.TrimSpace(detail)
		}
		return body, nil
	case "time":
		return "Failed: " + firstNonEmpty(strings.TrimSpace(detail), "Time limit reached"), nil
	case jobFailed:
		if strings.TrimSpace(detail) != "" {
			return "Failed: " + strings.TrimSpace(detail), nil
		}
		return "Failed", nil
	case jobStopped:
		d := strings.TrimSpace(detail)
		if d != "" && d != "Stopped" {
			return "Stopped: " + d, nil
		}
		return "Stopped", nil
	default:
		return "", nil
	}
}

func (s *Service) saveTalkJobAnswer(ctx context.Context, q *store.Q, j AgentJob, attempt int64, outcome, detail string, now int64) error {
	if j.TalkID == nil {
		return nil
	}
	var exists bool
	if err := q.Get(ctx, &exists, `SELECT EXISTS (SELECT 1 FROM agent_job_inputs WHERE job_id = ? AND kind = ?)`, j.ID, inputKindTalkAnswer); err != nil || exists {
		return err
	}
	body, err := s.talkAnswerForEndedJob(ctx, q, j.ID, attempt, outcome, detail)
	if err != nil || body == "" {
		return err
	}
	return q.Insert(ctx, "agent_job_inputs", "id, job_id, kind, author_id, body, created_at, delivered_at",
		store.NewID(), j.ID, inputKindTalkAnswer, nil, body, now, now)
}

func (s *Service) TalkMessages(ctx context.Context, a Actor, projectID, agentID, before string, limit int) ([]TalkMessage, error) {
	q := s.DB.Q()
	acc, err := s.project(ctx, q, a, projectID, canRead)
	if err != nil {
		return nil, err
	}
	main, err := mainAgent(ctx, q, agentID)
	if err != nil {
		return nil, err
	}
	if err := canReadTalk(ctx, q, a, acc, main); err != nil {
		return nil, err
	}
	t, err := loadTalkByAgent(ctx, q, projectID, main)
	if errors.Is(err, errNotFound) {
		return noTalkYet[TalkMessage](ctx, q, projectID, main)
	}
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 50
	}
	limit = min(limit, 200)

	var (
		hasAnchor bool
		anchorAt  int64
		anchorID  string
	)
	if before != "" {
		anchorID = before
		if jobID, ok := strings.CutPrefix(before, "ans-"); ok && jobID != "" {
			err := q.Get(ctx, &anchorAt, `SELECT COALESCE(ended_at, created_at) FROM agent_jobs WHERE id = ? AND talk_id = ?`, jobID, t.ID)
			if err == nil {
				hasAnchor = true
			} else if !store.NotFound(err) {
				return nil, err
			}
		} else if at, ok, err := talkQuestionCreatedAt(ctx, q, t.ID, before); err != nil {
			return nil, err
		} else if ok {
			anchorAt, hasAnchor = at, true
		} else {
			err := q.Get(ctx, &anchorAt, `SELECT inp.created_at FROM agent_job_inputs inp JOIN agent_jobs j ON j.id = inp.job_id
				WHERE inp.id = ? AND j.talk_id = ? AND inp.kind IN ('message', ?, ?, ?, ?, ?, ?)`, before, t.ID, inputKindTalkAnswer, inputKindTalkAgentAnswer, inputKindTalkNoAnswer, jobReasonLeadWaiting, jobReasonLeadStuck, jobReasonLeadTeamIdle)
			if err == nil {
				hasAnchor = true
			} else if !store.NotFound(err) {
				return nil, err
			}
		}
	}

	f := filter{}
	f.add("j.talk_id = ? AND inp.kind IN ('message', ?, ?, ?, ?, ?, ?)", t.ID, inputKindTalkAnswer, inputKindTalkAgentAnswer, inputKindTalkNoAnswer, jobReasonLeadWaiting, jobReasonLeadStuck, jobReasonLeadTeamIdle)
	if before != "" {
		if hasAnchor {
			f.add("(inp.created_at < ? OR (inp.created_at = ? AND inp.id < ?))", anchorAt, anchorAt, anchorID)
		} else {
			f.add("inp.id < ?", before)
		}
	}
	var rows []struct {
		TalkMessage
		AuthorKind      string  `db:"author_kind"`
		AuthorName      string  `db:"author_name"`
		AuthorOwnerName *string `db:"author_owner_name"`
		MetaRaw         string  `db:"meta"`
	}
	err = q.Select(ctx, &rows, `SELECT inp.id, inp.job_id, inp.kind, inp.author_id, inp.body, inp.created_at, inp.delivered_at,
		COALESCE(u.kind, '') AS author_kind, COALESCE(u.name, '') AS author_name,
		CASE WHEN u.kind = 'agent' THEN ow.name END AS author_owner_name, inp.meta
		FROM agent_job_inputs inp
		JOIN agent_jobs j ON j.id = inp.job_id
		LEFT JOIN users u ON u.id = inp.author_id
		LEFT JOIN users m ON m.id = u.program_of
		LEFT JOIN users ow ON u.kind = 'agent' AND ow.id = COALESCE(u.owner_id, m.owner_id)
		WHERE `+f.String()+` ORDER BY inp.created_at DESC, inp.id DESC LIMIT ?`, append(f.args, limit)...)
	if err != nil {
		return nil, err
	}
	issueIDs := []string{}
	for _, r := range rows {
		if oneOf(r.Kind, inputKindTalkAgentAnswer, inputKindTalkNoAnswer, jobReasonLeadWaiting, jobReasonLeadStuck, jobReasonLeadTeamIdle) {
			if tm := fromJSON[talkInputMeta](r.MetaRaw); tm.IssueID != "" {
				issueIDs = append(issueIDs, tm.IssueID)
			}
		}
	}
	issueKeys := map[string]string{}
	if len(issueIDs) > 0 {
		slices.Sort(issueIDs)
		issueIDs = slices.Compact(issueIDs)
		var kf filter
		kf.in("i.id", issueIDs)
		var kRows []struct {
			ID  string `db:"id"`
			Key string `db:"key"`
		}
		if err := q.Select(ctx, &kRows, `SELECT i.id, p.key || '-' || i.number AS key FROM issues i JOIN projects p ON p.id = i.project_id WHERE `+kf.String(), kf.args...); err != nil {
			return nil, err
		}
		for _, kr := range kRows {
			issueKeys[kr.ID] = kr.Key
		}
	}
	out := make([]TalkMessage, 0, len(rows))
	for _, r := range rows {
		msg := r.TalkMessage
		switch r.Kind {
		case inputKindTalkAgentAnswer:
			tm := fromJSON[talkInputMeta](r.MetaRaw)
			msg.Kind = "agent_answer"
			msg.AgentID = msg.AuthorID
			msg.AuthorID = nil
			msg.AgentName = PersonName(r.AuthorKind, r.AuthorName, r.AuthorOwnerName)
			if tm.IssueID != "" {
				id := tm.IssueID
				msg.IssueID = &id
				msg.IssueKey = firstNonEmpty(issueKeys[tm.IssueID], tm.IssueKey)
			} else {
				msg.IssueKey = tm.IssueKey
			}
			msg.Late = tm.Late
		case jobReasonLeadWaiting, jobReasonLeadStuck, jobReasonLeadTeamIdle:
			tm := fromJSON[talkInputMeta](r.MetaRaw)
			msg.Kind = "agent_answer"
			msg.AuthorID = nil
			msg.AgentName = "Kura"
			if tm.IssueID != "" {
				id := tm.IssueID
				msg.IssueID = &id
				msg.IssueKey = firstNonEmpty(issueKeys[tm.IssueID], tm.IssueKey)
			} else {
				msg.IssueKey = tm.IssueKey
			}
		case inputKindTalkNoAnswer:
			tm := fromJSON[talkInputMeta](r.MetaRaw)
			msg.Kind = "no_answer"
			msg.AgentID = msg.AuthorID
			msg.AuthorID = nil
			msg.AgentName = PersonName(r.AuthorKind, r.AuthorName, r.AuthorOwnerName)
			if tm.IssueID != "" {
				id := tm.IssueID
				msg.IssueID = &id
				msg.IssueKey = firstNonEmpty(issueKeys[tm.IssueID], tm.IssueKey)
			} else {
				msg.IssueKey = tm.IssueKey
			}
			msg.Reason = tm.Reason
		default:
			msg.Kind = r.Kind
		}
		out = append(out, msg)
	}

	// Include ended talk jobs from before answers were stored, while their steps still exist.
	var legacyJobs []struct {
		ID      string `db:"id"`
		Attempt int64  `db:"attempt"`
		State   string `db:"state"`
		Detail  string `db:"detail"`
		EndedAt int64  `db:"ended_at"`
	}
	lf := filter{}
	lf.add("j.talk_id = ? AND j.state IN ('done', 'failed', 'stopped')", t.ID)
	lf.add("NOT EXISTS (SELECT 1 FROM agent_job_inputs a WHERE a.job_id = j.id AND a.kind = ?)", inputKindTalkAnswer)
	if before != "" && hasAnchor {
		lf.add("COALESCE(j.ended_at, j.created_at) <= ?", anchorAt)
	}
	if err := q.Select(ctx, &legacyJobs, `SELECT j.id, j.attempt, j.state, j.detail, COALESCE(j.ended_at, j.created_at) AS ended_at
		FROM agent_jobs j
		WHERE `+lf.String()+`
		ORDER BY COALESCE(j.ended_at, j.created_at) DESC, j.id DESC LIMIT 200`, lf.args...); err != nil {
		return nil, err
	}
	for _, lj := range legacyJobs {
		msgID := "ans-" + lj.ID
		if before != "" {
			if hasAnchor {
				if lj.EndedAt > anchorAt || (lj.EndedAt == anchorAt && msgID >= anchorID) {
					continue
				}
			} else if msgID >= before {
				continue
			}
		}
		body, err := s.talkAnswerForEndedJob(ctx, q, lj.ID, lj.Attempt, lj.State, lj.Detail)
		if err != nil {
			return nil, err
		}
		if body == "" {
			continue
		}
		delivered := lj.EndedAt
		out = append(out, TalkMessage{
			ID:          msgID,
			JobID:       lj.ID,
			Kind:        inputKindTalkAnswer,
			AuthorID:    nil,
			Body:        body,
			CreatedAt:   lj.EndedAt,
			DeliveredAt: &delivered,
		})
	}
	qMsgs, err := loadTalkQuestionMessages(ctx, q, t.ID, before, hasAnchor, anchorAt, anchorID)
	if err != nil {
		return nil, err
	}
	out = append(out, qMsgs...)
	if len(legacyJobs) > 0 || len(qMsgs) > 0 {
		slices.SortFunc(out, func(a, b TalkMessage) int {
			if a.CreatedAt != b.CreatedAt {
				if a.CreatedAt > b.CreatedAt {
					return -1
				}
				return 1
			}
			return strings.Compare(b.ID, a.ID)
		})
		if len(out) > limit {
			out = out[:limit]
		}
	}
	return out, nil
}

func (s *Service) PostTalkMessage(ctx context.Context, a Actor, projectID, agentID, body string) (AgentJob, error) {
	var out AgentJob
	if err := a.Person(); err != nil {
		return out, err
	}
	msg, err := text("Message", strings.ReplaceAll(body, "\r\n", "\n"), 1, maxJobMessage)
	if err != nil {
		return out, err
	}
	err = s.DB.Tx(ctx, func(q *store.Q) error {
		acc, err := s.project(ctx, q, a, projectID, canWrite)
		if err != nil {
			return err
		}
		if err := lockWork(ctx, q, acc.Project.WorkspaceID, projectID); err != nil {
			return err
		}
		if acc.Project.ArchivedAt != nil {
			return fail(http.StatusConflict, "archived", "The project is archived")
		}
		if !acc.Project.AgentsRun {
			return fail(http.StatusConflict, "wrong_state", "Agents do not run automatically in this project")
		}
		main, err := mainAgent(ctx, q, agentID)
		if err != nil || main == "" {
			return errNotFound
		}
		setup, err := loadSetup(ctx, q, main)
		if store.NotFound(err) {
			return fail(http.StatusConflict, "wrong_state", "The agent has no runner setup")
		}
		if err != nil {
			return err
		}
		owner, err := agentOwner(ctx, q, main)
		if err != nil || owner == "" {
			return errNotFound
		}
		if owner != a.UserID {
			return errForbidden
		}
		ok, err := mayStartAgentSetup(ctx, q, a, projectID, setup, owner, acc.Level)
		if err != nil {
			return err
		}
		if !ok {
			return errForbidden
		}
		if err := s.checkCanStartTalk(ctx, q, setup, owner, acc.Project); err != nil {
			return err
		}
		now := s.clock().UnixMilli()
		var talkID string
		err = q.Get(ctx, &talkID, `SELECT id FROM project_talks WHERE project_id = ? AND agent_id = ?`, projectID, main)
		if store.NotFound(err) {
			talkID = store.NewID()
			if err := q.Insert(ctx, "project_talks", "id, project_id, agent_id, created_at, updated_at", talkID, projectID, main, now, now); err != nil {
				return err
			}
		} else if err != nil {
			return err
		} else {
			if err := q.Exec(ctx, `UPDATE project_talks SET unread = FALSE, updated_at = ? WHERE id = ?`, now, talkID); err != nil {
				return err
			}
		}
		if err := q.Lock(ctx, "project_talks", talkID); err != nil {
			return err
		}
		var open []AgentJob
		if err := q.Select(ctx, &open, jobSelect+`WHERE j.talk_id = ? AND j.agent_id = ? AND j.state IN ('queued', 'running', 'waiting') LIMIT 1`, talkID, main); err != nil {
			return err
		}
		var target AgentJob
		if len(open) > 0 {
			target = open[0]
			if target.State == jobQueued && target.HandedAt == nil {
				if err := q.Exec(ctx, `UPDATE agent_job_inputs SET available_at = NULL WHERE job_id = ? AND group_key = ? AND delivered_at IS NULL`,
					target.ID, talkAnswerGroupKey); err != nil {
					return err
				}
				if target.NotBefore != nil {
					if err := q.Exec(ctx, `UPDATE agent_jobs SET not_before = NULL WHERE id = ?`, target.ID); err != nil {
						return err
					}
					target.NotBefore = nil
				}
			}
		} else {
			newID := store.NewID()
			if err := q.Insert(ctx, "agent_jobs", "id, agent_id, issue_id, talk_id, project_id, runner_id, program, reason, state, attempt, detail, created_at",
				newID, main, nil, talkID, projectID, setup.RunnerID, setup.Program, "message", jobQueued, 0, "", now); err != nil {
				return orConflict(err, "Another job is already open for this talk")
			}
			// Carry over undelivered messages from the previous ended talk job.
			if err := q.Exec(ctx, `UPDATE agent_job_inputs SET job_id = ? WHERE job_id IN (SELECT id FROM agent_jobs WHERE talk_id = ? AND id <> ?) AND delivered_at IS NULL`,
				newID, talkID, newID); err != nil {
				return err
			}
			if target, err = loadJob(ctx, q, newID); err != nil {
				return err
			}
		}
		if err := q.Insert(ctx, "agent_job_inputs", "id, job_id, kind, author_id, body, created_at", store.NewID(), target.ID, "message", a.UserID, msg, now); err != nil {
			return err
		}
		if target.TalkTitle == "" {
			target.TalkTitle = firstNonEmptyLine(msg, 160)
		}
		if err := s.publishJobTarget(ctx, q, target.ID, nil, &talkID, projectID, "job.changed", nil); err != nil {
			return err
		}
		if !isWaitDetailText(target.Detail) {
			s.wakeRunners(q, deref(target.RunnerID))
		}
		single := []AgentJob{target}
		if err := fillJobs(ctx, q, single, a.UserID, now); err != nil {
			return err
		}
		out = single[0]
		return nil
	})
	return out, err
}

func (s *Service) checkCanStartTalk(ctx context.Context, q *store.Q, setup AgentSetup, owner string, p Project) error {
	if !setup.Enabled || setup.RunnerID == nil {
		return fail(http.StatusConflict, "wrong_state", "The agent setup is disabled or has no runner")
	}
	if !p.AgentsRun {
		return fail(http.StatusConflict, "wrong_state", "Agents do not run automatically in this project")
	}
	if p.ArchivedAt != nil {
		return fail(http.StatusConflict, "archived", "The project is archived")
	}
	paused, err := isPaused(ctx, q, setup.AgentID)
	if err != nil {
		return err
	}
	if paused {
		return errStillPaused
	}
	var ok bool
	if err := q.Get(ctx, &ok, `SELECT EXISTS (SELECT 1 FROM runners r JOIN users o ON o.id = r.user_id JOIN users ag ON ag.id = ?
		WHERE r.id = ? AND r.user_id = ? AND ag.disabled_at IS NULL AND o.disabled_at IS NULL)`, setup.AgentID, *setup.RunnerID, owner); err != nil {
		return err
	}
	if !ok {
		return fail(http.StatusConflict, "wrong_state", "The runner is not available")
	}
	lvl, err := agentProjectLevel(ctx, q, setup.AgentID, p.ID)
	if err != nil {
		return err
	}
	if lvl < canRead {
		return fail(http.StatusConflict, "wrong_state", "The agent or its owner cannot read this project")
	}
	return nil
}

// Agent proposals

type AgentProposal struct {
	ID                string  `db:"id" json:"id"`
	ProjectID         string  `db:"project_id" json:"project_id"`
	ProposedBy        *string `db:"proposed_by" json:"proposed_by"`
	Role              string  `db:"role" json:"role"`
	Program           string  `db:"program" json:"program" enum:"claude code,codex,antigravity,opencode"`
	Model             string  `db:"model" json:"model"`
	Effort            string  `db:"effort" json:"effort"`
	FallbackProgram   string  `db:"fallback_program" json:"fallback_program"`
	FallbackModel     string  `db:"fallback_model" json:"fallback_model"`
	FallbackEffort    string  `db:"fallback_effort" json:"fallback_effort"`
	FallbackSignedOut bool    `db:"fallback_signed_out" json:"fallback_signed_out"`
	RepairModel       string  `db:"repair_model" json:"repair_model"`
	RepairEffort      string  `db:"repair_effort" json:"repair_effort"`
	Instructions      string  `db:"instructions" json:"instructions"`
	Reason            string  `db:"reason" json:"reason"`
	State             string  `db:"state" json:"state" enum:"open,accepted,refused"`
	DecidedBy         *string `db:"decided_by" json:"decided_by"`
	DecidedAt         *int64  `db:"decided_at" json:"decided_at"`
	NodeID            *string `db:"node_id" json:"node_id"`
	AgentID           *string `db:"agent_id" json:"agent_id"`
	CreatedAt         int64   `db:"created_at" json:"created_at"`
	ProposedOwnerID   string  `db:"proposed_owner_id" json:"-"`
	AgentOwnerID      string  `db:"agent_owner_id" json:"-"`
}

type AgentProposalInput struct {
	Project           string `json:"project"`
	Role              string `json:"role"`
	Program           string `json:"program" enum:"claude code,codex,antigravity,opencode"`
	Model             string `json:"model,omitempty"`
	Effort            string `json:"effort,omitempty"`
	FallbackProgram   string `json:"fallback_program,omitempty" enum:",claude code,codex,antigravity,opencode"`
	FallbackModel     string `json:"fallback_model,omitempty"`
	FallbackEffort    string `json:"fallback_effort,omitempty"`
	FallbackSignedOut bool   `json:"fallback_signed_out,omitempty"`
	RepairModel       string `json:"repair_model,omitempty"`
	RepairEffort      string `json:"repair_effort,omitempty"`
	Instructions      string `json:"instructions,omitempty"`
	Reason            string `json:"reason,omitempty"`
}

type AcceptProposalInput struct {
	RunnerID          *string `json:"runner_id,omitempty"`
	Name              *string `json:"name,omitempty"`
	FallbackProgram   *string `json:"fallback_program,omitempty" enum:",claude code,codex,antigravity,opencode"`
	FallbackModel     *string `json:"fallback_model,omitempty"`
	FallbackEffort    *string `json:"fallback_effort,omitempty"`
	FallbackSignedOut *bool   `json:"fallback_signed_out,omitempty"`
	RepairModel       *string `json:"repair_model,omitempty"`
	RepairEffort      *string `json:"repair_effort,omitempty"`
	WorksFor          string  `json:"works_for,omitempty" enum:"owner,managers,members"`
	AtOnce            int64   `json:"at_once,omitempty"`
	MaxMinutes        int64   `json:"max_minutes,omitempty"`
	MaxJobTokens      *int64  `json:"max_job_tokens,omitempty"`
	MaxDayTokens      *int64  `json:"max_day_tokens,omitempty"`
	Enabled           *bool   `json:"enabled,omitempty"`
}

type AcceptedProposal struct {
	Proposal AgentProposal `json:"proposal"`
	Agent    Member        `json:"agent"`
	Setup    AgentSetup    `json:"setup"`
	Node     TeamNode      `json:"node"`
}

// QuickTeamAgentInput describes a runner agent created and placed in the project team in one step.
type QuickTeamAgentInput struct {
	Program  string  `json:"program" enum:"claude code,codex,antigravity,opencode"`
	Model    *string `json:"model,omitempty"`
	Effort   *string `json:"effort,omitempty"`
	Name     *string `json:"name,omitempty"`
	RunnerID *string `json:"runner_id,omitempty"`
	ParentID *string `json:"parent_id,omitempty"`
}

// QuickTeamAgentResult is returned by CreateQuickTeamAgent.
type QuickTeamAgentResult struct {
	Agent          Member     `json:"agent"`
	Setup          AgentSetup `json:"setup"`
	Node           TeamNode   `json:"node"`
	ProjectChanged []string   `json:"project_changed"`
	NeedsManager   []string   `json:"needs_manager,omitempty"`
}

type runnerTeamAgentSpec struct {
	Project         Project
	RunnerID        string
	AgentName       string
	Role            string
	Program         string
	Model           string
	Effort          string
	FallbackProgram string
	FallbackModel   string
	FallbackEffort  string
	FallbackSignOut bool
	RepairModel     string
	RepairEffort    string
	Instructions    string
	WorksFor        string
	AtOnce          int64
	MaxMinutes      int64
	MaxJobTokens    int64
	MaxDayTokens    int64
	Enabled         bool
	ParentID        *string
	ExplicitParent  bool
	Now             int64
}

func uniqueAgentName(base string, taken []string) string {
	used := make(map[string]bool, len(taken))
	for _, name := range taken {
		used[strings.ToLower(strings.TrimSpace(name))] = true
	}
	if !used[strings.ToLower(base)] {
		return base
	}
	for n := 2; ; n++ {
		suffix := fmt.Sprintf(" %d", n)
		trimmed := strings.TrimSpace(cutRunes(base, 80-utf8.RuneCountInString(suffix)))
		candidate := trimmed + suffix
		if !used[strings.ToLower(candidate)] {
			return candidate
		}
	}
}

func programSignedInOnRunner(r Runner, program string) bool {
	p, ok := r.Programs[program]
	return ok && p.Version != "" && p.SignedIn && !p.SignedOut
}

func defaultRunnerModel(r Runner, program string) string {
	p, ok := r.Programs[program]
	if !ok {
		return ""
	}
	for _, m := range p.Models {
		if m.Default && m.ID != "" {
			return m.ID
		}
	}
	return ""
}

func (s *Service) createRunnerTeamAgent(ctx context.Context, q *store.Q, a Actor, spec runnerTeamAgentSpec) (Member, AgentSetup, TeamNode, error) {
	agentID := store.NewID()
	if err := q.Insert(ctx, "users", "id, kind, agent_type, owner_id, program, name, created_at, updated_at",
		agentID, "agent", agentRunner, a.UserID, spec.Program, spec.AgentName, spec.Now, spec.Now); err != nil {
		return Member{}, AgentSetup{}, TeamNode{}, err
	}
	if err := q.Insert(ctx, "workspace_members", "workspace_id, user_id, role, joined_at",
		spec.Project.WorkspaceID, agentID, "member", spec.Now); err != nil {
		return Member{}, AgentSetup{}, TeamNode{}, err
	}
	if spec.Project.Visibility == "private" {
		if err := q.Insert(ctx, "project_members", "project_id, user_id, role", spec.Project.ID, agentID, "member"); err != nil {
			return Member{}, AgentSetup{}, TeamNode{}, err
		}
	}
	wakes := defaultWakes()
	if err := q.Insert(ctx, "agent_setups",
		"agent_id, runner_id, program, model, effort, fallback_program, fallback_model, fallback_effort, fallback_signed_out, repair_model, repair_effort, instructions, wakes, works_for, own_programs, at_once, max_minutes, max_job_tokens, max_day_tokens, git_name, git_email, enabled",
		agentID, spec.RunnerID, spec.Program, spec.Model, spec.Effort, spec.FallbackProgram, spec.FallbackModel, spec.FallbackEffort, spec.FallbackSignOut, spec.RepairModel, spec.RepairEffort, spec.Instructions, toJSON(wakes), spec.WorksFor, true, spec.AtOnce, spec.MaxMinutes, spec.MaxJobTokens, spec.MaxDayTokens, "", "", spec.Enabled); err != nil {
		return Member{}, AgentSetup{}, TeamNode{}, err
	}
	var parentID *string
	var pos int64
	if spec.ExplicitParent && spec.ParentID != nil {
		parentID = spec.ParentID
		if err := checkNoTeamCycle(ctx, q, spec.Project.ID, a.UserID, "", parentID); err != nil {
			return Member{}, AgentSetup{}, TeamNode{}, err
		}
	} else {
		var rootID string
		err := q.Get(ctx, &rootID, `SELECT id FROM team_nodes WHERE project_id = ? AND team_of = ? AND parent_id IS NULL`, spec.Project.ID, a.UserID)
		if err == nil {
			parentID = &rootID
		} else if !store.NotFound(err) {
			return Member{}, AgentSetup{}, TeamNode{}, err
		}
	}
	if parentID != nil {
		var maxPos *int64
		if err := q.Get(ctx, &maxPos, `SELECT MAX(position) FROM team_nodes WHERE project_id = ? AND team_of = ? AND parent_id = ?`, spec.Project.ID, a.UserID, *parentID); err != nil {
			return Member{}, AgentSetup{}, TeamNode{}, err
		}
		if maxPos != nil {
			pos = *maxPos + 1
		}
	}
	nodeID := store.NewID()
	if err := q.Insert(ctx, "team_nodes",
		"id, project_id, team_of, role, agent_id, parent_id, position, added_by, created_at, updated_at",
		nodeID, spec.Project.ID, a.UserID, spec.Role, agentID, parentID, pos, a.UserID, spec.Now, spec.Now); err != nil {
		return Member{}, AgentSetup{}, TeamNode{}, err
	}
	member, err := loadMember(ctx, q, spec.Project.WorkspaceID, agentID)
	if err != nil {
		return Member{}, AgentSetup{}, TeamNode{}, err
	}
	setup := AgentSetup{
		AgentID: agentID, RunnerID: &spec.RunnerID, Program: spec.Program, Model: spec.Model, Effort: spec.Effort,
		FallbackProgram: spec.FallbackProgram, FallbackModel: spec.FallbackModel, FallbackEffort: spec.FallbackEffort, FallbackSignedOut: spec.FallbackSignOut,
		RepairModel: spec.RepairModel, RepairEffort: spec.RepairEffort,
		Instructions: spec.Instructions, Wakes: wakes, WorksFor: spec.WorksFor, WorksForAgents: []string{}, OwnPrograms: true, AtOnce: spec.AtOnce, MaxMinutes: spec.MaxMinutes,
		MaxJobTokens: spec.MaxJobTokens, MaxDayTokens: spec.MaxDayTokens, Enabled: spec.Enabled,
	}
	node, err := loadTeamNode(ctx, q, nodeID)
	if err != nil {
		return Member{}, AgentSetup{}, TeamNode{}, err
	}
	return member, setup, node, nil
}

// applyTeamProjectDefaults switches on project agent settings that still have their first value
// and were never changed in project.updated events. Non-managers receive needs_manager instead.
func (s *Service) applyTeamProjectDefaults(ctx context.Context, q *store.Q, a Actor, acc projectAccess, isFirstAgent, isFirstBelow bool, rootAgentID string) ([]string, []string, error) {
	projectChanged := []string{}
	var needsManager []string
	if !isFirstAgent && !isFirstBelow {
		return projectChanged, needsManager, nil
	}
	var changedFields []string
	if err := q.Select(ctx, &changedFields, `SELECT DISTINCT field FROM events
		WHERE project_id = ? AND kind = 'project.updated'
			AND field IN ('agents_run', 'agents_plans', 'agents_side', 'agents_reviewer_id', 'agents_merge', 'agents_rights')`, acc.Project.ID); err != nil {
		return nil, nil, err
	}
	everChanged := make(map[string]bool, len(changedFields))
	for _, f := range changedFields {
		everChanged[f] = true
	}
	p := acc.Project
	before := p
	var revChanged, mergeChanged bool
	if !p.AgentsRun && !everChanged["agents_run"] {
		if acc.Level >= canManage {
			p.AgentsRun = true
			projectChanged = append(projectChanged, "agents_run")
		} else {
			needsManager = append(needsManager, "agents_run")
		}
	}
	if isFirstBelow {
		if p.AgentsPlans == answerPeople && !everChanged["agents_plans"] {
			if acc.Level >= canManage {
				p.AgentsPlans = answerAbove
				projectChanged = append(projectChanged, "agents_plans")
			} else {
				needsManager = append(needsManager, "agents_plans")
			}
		}
		if !p.AgentsSide && !everChanged["agents_side"] {
			if acc.Level >= canManage {
				p.AgentsSide = true
				projectChanged = append(projectChanged, "agents_side")
			} else {
				needsManager = append(needsManager, "agents_side")
			}
		}
		if p.AgentsReviewerID == nil && !everChanged["agents_reviewer_id"] && rootAgentID != "" {
			if acc.Level >= canManage {
				revID, setBy, err := s.validateReviewer(ctx, q, a, p.ID, rootAgentID, acc.Level)
				if err == nil && revID != nil {
					p.AgentsReviewerID, p.AgentsReviewerSetBy = revID, setBy
					revChanged = true
					projectChanged = append(projectChanged, "agents_reviewer_id")
				}
			} else {
				needsManager = append(needsManager, "agents_reviewer_id")
			}
		}
		if p.AgentsMergeReviewed && p.AgentsMerge == mergePerson && !everChanged["agents_merge"] {
			if acc.Level >= canManage && a.Person() == nil {
				validReviewer := revChanged
				if !validReviewer && p.AgentsReviewerID != nil && *p.AgentsReviewerID != "" {
					if revID, _, err := s.validateReviewer(ctx, q, a, p.ID, *p.AgentsReviewerID, acc.Level); err == nil && revID != nil {
						validReviewer = true
					}
				}
				canSetRights := p.AgentsRights == rightsFull || !everChanged["agents_rights"]
				if validReviewer && canSetRights {
					if p.AgentsRights != rightsFull {
						p.AgentsRights = rightsFull
						projectChanged = append(projectChanged, "agents_rights")
					}
					p.AgentsMerge = mergeAuto
					mergeChanged = true
					projectChanged = append(projectChanged, "agents_merge")
				}
			} else {
				needsManager = append(needsManager, "agents_merge")
				if p.AgentsRights != rightsFull && !everChanged["agents_rights"] {
					needsManager = append(needsManager, "agents_rights")
				}
			}
		}
	}
	if len(projectChanged) == 0 {
		return projectChanged, needsManager, nil
	}
	e := projectEvent(p, "project.updated")
	var events changes
	events.add(e, "agents_run", strconv.FormatBool(before.AgentsRun), strconv.FormatBool(p.AgentsRun))
	events.add(e, "agents_rights", before.AgentsRights, p.AgentsRights)
	events.add(e, "agents_merge", before.AgentsMerge, p.AgentsMerge)
	events.add(e, "agents_plans", before.AgentsPlans, p.AgentsPlans)
	events.add(e, "agents_side", strconv.FormatBool(before.AgentsSide), strconv.FormatBool(p.AgentsSide))
	if revChanged {
		events.add(e, "agents_reviewer_id", deref(before.AgentsReviewerID), deref(p.AgentsReviewerID))
	}
	now := s.clock().UnixMilli()
	if err := q.Exec(ctx, `UPDATE projects SET agents_run = ?, agents_rights = ?, agents_merge = ?, agents_plans = ?, agents_side = ?, agents_reviewer_id = ?, agents_reviewer_set_by = ?, updated_at = ? WHERE id = ?`,
		p.AgentsRun, p.AgentsRights, p.AgentsMerge, p.AgentsPlans, p.AgentsSide, p.AgentsReviewerID, p.AgentsReviewerSetBy, now, p.ID); err != nil {
		return nil, nil, err
	}
	if err := s.record(ctx, q, a, events...); err != nil {
		return nil, nil, err
	}
	if mergeChanged {
		if doneID, err := firstDoneStatusID(ctx, q, p.ID); err != nil {
			return nil, nil, err
		} else if doneID != "" {
			n, err := q.ExecN(ctx, `UPDATE project_repos SET merged_status_id = ? WHERE project_id = ? AND enabled AND merged_status_id IS NULL`, doneID, p.ID)
			if err != nil {
				return nil, nil, err
			}
			if n > 0 {
				if err := s.gitChanged(ctx, q, p.WorkspaceID, p.ID); err != nil {
					return nil, nil, err
				}
			}
		}
	}
	return projectChanged, needsManager, nil
}

// CreateQuickTeamAgent creates an enabled runner agent and places it in the caller's project team
// in a single transaction, using sensible defaults for runner, model, effort, name and role.
func (s *Service) CreateQuickTeamAgent(ctx context.Context, a Actor, projectID string, in QuickTeamAgentInput) (QuickTeamAgentResult, error) {
	var out QuickTeamAgentResult
	if err := a.Person(); err != nil {
		return out, err
	}
	program := strings.ToLower(strings.TrimSpace(in.Program))
	if !slices.Contains(runnerPrograms, program) {
		return out, invalid("Program must be one of claude code, codex, antigravity or opencode")
	}
	if in.Model != nil {
		m, err := line("Model", *in.Model, 0, 120)
		if err != nil {
			return out, err
		}
		in.Model = &m
	}
	if in.Effort != nil {
		ef, err := line("Effort", *in.Effort, 0, 40)
		if err != nil {
			return out, err
		}
		in.Effort = &ef
	}
	var explicitName string
	if in.Name != nil && strings.TrimSpace(*in.Name) != "" {
		var err error
		explicitName, err = line("Name", *in.Name, 1, 80)
		if err != nil {
			return out, err
		}
	}
	explicitParent := optional(strings.TrimSpace(deref(in.ParentID)))
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		acc, err := s.project(ctx, q, a, projectID, canWrite)
		if err != nil {
			return err
		}
		if err := lockWork(ctx, q, acc.Project.WorkspaceID, projectID); err != nil {
			return err
		}
		if acc.Project.ArchivedAt != nil {
			return fail(http.StatusConflict, "archived", "The project is archived")
		}
		now := s.clock().UnixMilli()
		var runners []Runner
		if err := q.Select(ctx, &runners, `SELECT r.id, r.user_id, r.name, r.version, r.restart_due, r.restart_version, r.platform, r.programs, r.max_jobs, r.build_places, r.build_ready, r.browser_ready, r.paused_at,
			r.quiet_hours, r.disk_used_bytes, r.disk_runner_bytes, r.disk_build_bytes, r.disk_free_bytes, r.disk_total_bytes, r.disk_low,
			r.disk_limit_gb, r.worktree_days, r.build_disk_limit_gb, r.build_copy_hours, r.min_free_gb, r.clean_request_id, r.clean_requested_at, r.clean_sent_seq,
			r.unpushed_worktrees, r.memory_bytes, r.missing_notified_at, r.in_container, r.created_at, r.last_seen_at,
			r.instance, r.instance_can_finish, r.drain_instance, r.drain_version, r.drain_poll_seq, r.drain_last_seen_at, r.old_instances, r.poll_seq, u.time_zone AS owner_time_zone, 0 AS running_jobs, 0 AS drain_running_jobs
			FROM runners r JOIN users u ON u.id = r.user_id WHERE r.user_id = ?`, a.UserID); err != nil {
			return err
		}
		for i := range runners {
			runners[i].fill(now)
		}
		if err := fillRunnerProgramStates(ctx, q, runners, now); err != nil {
			return err
		}
		var chosenRunner Runner
		if in.RunnerID != nil && strings.TrimSpace(*in.RunnerID) != "" {
			wantID := strings.TrimSpace(*in.RunnerID)
			found := false
			for _, r := range runners {
				if r.ID == wantID {
					chosenRunner = r
					found = true
					break
				}
			}
			if !found {
				return errNotFound
			}
		} else {
			if len(runners) == 0 {
				return fail(http.StatusConflict, "no_runner", "Connect a computer first")
			}
			lastSeen := func(v *int64) int64 {
				if v == nil {
					return 0
				}
				return *v
			}
			slices.SortFunc(runners, func(x, y Runner) int {
				xReady := x.Online && programSignedInOnRunner(x, program)
				yReady := y.Online && programSignedInOnRunner(y, program)
				if xReady != yReady {
					if xReady {
						return -1
					}
					return 1
				}
				if (x.PausedAt == nil) != (y.PausedAt == nil) {
					if x.PausedAt == nil {
						return -1
					}
					return 1
				}
				if c := cmp.Compare(lastSeen(y.LastSeenAt), lastSeen(x.LastSeenAt)); c != 0 {
					return c
				}
				return cmp.Compare(x.ID, y.ID)
			})
			chosenRunner = runners[0]
		}

		var model, effort string
		{
			var last struct {
				Model  string `db:"model"`
				Effort string `db:"effort"`
			}
			err := q.Get(ctx, &last, `SELECT s.model, s.effort FROM agent_setups s
				JOIN users u ON u.id = s.agent_id
				WHERE u.owner_id = ? AND u.kind = 'agent' AND u.program_of IS NULL AND s.program = ?
				ORDER BY u.updated_at DESC, u.created_at DESC, u.id DESC LIMIT 1`, a.UserID, program)
			known := err == nil
			if err != nil && !store.NotFound(err) {
				return err
			}
			switch {
			case in.Model != nil:
				model = *in.Model
			case known:
				model = last.Model
			default:
				model = defaultRunnerModel(chosenRunner, program)
			}
			// An effort belongs to a model.
			if known && model == last.Model {
				effort = last.Effort
			}
		}
		if in.Effort != nil {
			effort = *in.Effort
		}

		baseName := explicitName
		if baseName == "" {
			baseName = knownProgramLabel(program)
		}
		var taken []string
		if err := q.Select(ctx, &taken, `SELECT u.name FROM users u
			JOIN workspace_members wm ON wm.user_id = u.id
			WHERE wm.workspace_id = ? AND u.kind = 'agent' AND u.program_of IS NULL AND u.owner_id = ?`,
			acc.Project.WorkspaceID, a.UserID); err != nil {
			return err
		}
		agentName := uniqueAgentName(baseName, taken)

		var existing []struct {
			ID       string  `db:"id"`
			AgentID  string  `db:"agent_id"`
			ParentID *string `db:"parent_id"`
		}
		if err := q.Select(ctx, &existing, `SELECT id, agent_id, parent_id FROM team_nodes WHERE project_id = ? AND team_of = ?`, projectID, a.UserID); err != nil {
			return err
		}
		var hadRoot, hadChild bool
		var rootNodeID, rootAgentID string
		for _, n := range existing {
			if n.ParentID == nil {
				hadRoot = true
				rootNodeID = n.ID
				rootAgentID = n.AgentID
			} else {
				hadChild = true
			}
		}
		var parentID *string
		hasExplicitParent := explicitParent != nil
		if hasExplicitParent {
			parentID = explicitParent
			if err := checkNoTeamCycle(ctx, q, projectID, a.UserID, "", parentID); err != nil {
				return err
			}
		} else if hadRoot {
			parentID = &rootNodeID
		}
		role := "Coder"
		if parentID == nil {
			role = "Team lead"
		}

		member, setup, node, err := s.createRunnerTeamAgent(ctx, q, a, runnerTeamAgentSpec{
			Project:        acc.Project,
			RunnerID:       chosenRunner.ID,
			AgentName:      agentName,
			Role:           role,
			Program:        program,
			Model:          model,
			Effort:         effort,
			WorksFor:       worksForOwner,
			AtOnce:         defaultAtOnce,
			MaxMinutes:     defaultMaxMinutes,
			MaxJobTokens:   defaultMaxJobTokens,
			MaxDayTokens:   defaultMaxDayTokens,
			Enabled:        true,
			ParentID:       parentID,
			ExplicitParent: hasExplicitParent,
			Now:            now,
		})
		if err != nil {
			return err
		}
		isFirstAgent := !hadRoot && !hadChild && parentID == nil
		isFirstBelow := hadRoot && !hadChild && parentID != nil
		projectChanged, needsManager, err := s.applyTeamProjectDefaults(ctx, q, a, acc, isFirstAgent, isFirstBelow, rootAgentID)
		if err != nil {
			return err
		}
		out = QuickTeamAgentResult{
			Agent:          member,
			Setup:          setup,
			Node:           node,
			ProjectChanged: projectChanged,
			NeedsManager:   needsManager,
		}
		return s.audit(ctx, q, a, "team.node_created", "project", projectID, map[string]any{
			"node_id":         node.ID,
			"agent_id":        member.User.ID,
			"role":            role,
			"program":         program,
			"runner_id":       chosenRunner.ID,
			"project_changed": projectChanged,
		})
	})
	return out, err
}

const proposalSelect = `SELECT pr.id, pr.project_id, pr.proposed_by, pr.role, pr.program, pr.model, pr.effort, pr.fallback_program, pr.fallback_model, pr.fallback_effort, pr.fallback_signed_out, pr.repair_model, pr.repair_effort, pr.instructions, pr.reason,
	pr.state, pr.decided_by, pr.decided_at, pr.node_id, pr.agent_id, pr.created_at,
	COALESCE(up.owner_id, '') AS proposed_owner_id, COALESCE(ua.owner_id, '') AS agent_owner_id
	FROM agent_proposals pr
	LEFT JOIN users up ON up.id = pr.proposed_by
	LEFT JOIN users ua ON ua.id = pr.agent_id `

func loadProposal(ctx context.Context, q *store.Q, id string) (AgentProposal, error) {
	var p AgentProposal
	err := q.Get(ctx, &p, proposalSelect+`WHERE pr.id = ?`, id)
	return p, orNotFound(err)
}

// ProposeAgent creates an open team growth proposal. Only the top agent of a project's team tree
// with a write-scoped API key may propose new agents.
func (s *Service) ProposeAgent(ctx context.Context, a Actor, projectID string, in AgentProposalInput) (AgentProposal, error) {
	var out AgentProposal
	if a.outsideConfined() {
		return out, errOutsideScope
	}
	if a.Kind != "agent" || a.UserID == "" {
		return out, fail(http.StatusForbidden, "forbidden", "Only the top agent of a project team may propose a new agent")
	}
	if !a.allows(ScopeWrite) {
		return out, errForbidden
	}
	role, err := line("Role", in.Role, 1, 80)
	if err != nil {
		return out, err
	}
	program := strings.ToLower(strings.TrimSpace(in.Program))
	if !slices.Contains(runnerPrograms, program) {
		return out, invalid("Program must be one of claude code, codex, antigravity or opencode")
	}
	model, err := line("Model", in.Model, 0, 120)
	if err != nil {
		return out, err
	}
	effort, err := line("Effort", in.Effort, 0, 40)
	if err != nil {
		return out, err
	}
	fallbackProgram, fallbackModel, fallbackEffort, fallbackSignedOut, err := cleanFallbackFields(program, model, in.FallbackProgram, in.FallbackModel, in.FallbackEffort, in.FallbackSignedOut)
	if err != nil {
		return out, err
	}
	repairModel, repairEffort, err := cleanRepairFields(in.RepairModel, in.RepairEffort)
	if err != nil {
		return out, err
	}
	instructions, err := text("Instructions", strings.ReplaceAll(in.Instructions, "\r\n", "\n"), 0, maxRunnerInstructions)
	if err != nil {
		return out, err
	}
	reason, err := text("Reason", strings.ReplaceAll(in.Reason, "\r\n", "\n"), 0, maxProposalText)
	if err != nil {
		return out, err
	}
	err = s.DB.Tx(ctx, func(q *store.Q) error {
		acc, err := s.project(ctx, q, a, projectID, canWrite)
		if err != nil {
			return err
		}
		if err := lockWork(ctx, q, acc.Project.WorkspaceID, projectID); err != nil {
			return err
		}
		if acc.Project.ArchivedAt != nil {
			return fail(http.StatusConflict, "archived", "The project is archived")
		}
		callerMain, err := mainAgent(ctx, q, a.UserID)
		if err != nil {
			return err
		}
		top, err := isTopTeamAgent(ctx, q, projectID, callerMain)
		if err != nil {
			return err
		}
		if !top {
			return fail(http.StatusForbidden, "forbidden", "Only the top agent in the project's team tree may propose a new agent")
		}
		callerOwner, err := agentOwner(ctx, q, callerMain)
		if err != nil || callerOwner == "" {
			return err
		}
		var openCount int
		if err := q.Get(ctx, &openCount, `SELECT COUNT(*) FROM agent_proposals pr
			JOIN users u ON u.id = pr.proposed_by
			LEFT JOIN users m ON m.id = u.program_of
			WHERE pr.project_id = ? AND pr.state = 'open' AND COALESCE(u.owner_id, m.owner_id) = ?`, projectID, callerOwner); err != nil {
			return err
		}
		if openCount >= maxOpenProposals {
			return fail(http.StatusConflict, "wrong_state", "Your team already has 5 open agent proposals in this project")
		}
		id, now := store.NewID(), s.clock().UnixMilli()
		if err := q.Insert(ctx, "agent_proposals", "id, project_id, proposed_by, role, program, model, effort, fallback_program, fallback_model, fallback_effort, fallback_signed_out, repair_model, repair_effort, instructions, reason, state, created_at",
			id, projectID, callerMain, role, program, model, effort, fallbackProgram, fallbackModel, fallbackEffort, fallbackSignedOut, repairModel, repairEffort, instructions, reason, "open", now); err != nil {
			return err
		}
		out, err = loadProposal(ctx, q, id)
		if err != nil {
			return err
		}
		if err := s.record(ctx, q, a, Event{WorkspaceID: acc.Project.WorkspaceID, ProjectID: &projectID, Kind: "agent.proposal_created", OldValue: &callerMain, NewValue: &id}); err != nil {
			return err
		}
		return s.audit(ctx, q, a, "agent_proposal.created", "project", projectID, map[string]any{"proposal_id": id, "role": role, "program": program})
	})
	return out, err
}

func (s *Service) AgentProposals(ctx context.Context, a Actor, projectID, state string) ([]AgentProposal, error) {
	q := s.DB.Q()
	if _, err := s.project(ctx, q, a, projectID, canRead); err != nil {
		return nil, err
	}
	if a.outsideConfined() {
		return nil, errOutsideScope
	}
	owner := a.UserID
	if a.Kind == "agent" {
		var err error
		owner, err = agentOwner(ctx, q, a.UserID)
		if err != nil {
			return nil, err
		}
	}
	f := filter{}
	f.add("pr.project_id = ?", projectID)
	f.add("(COALESCE(up.owner_id, '') = ? OR COALESCE(ua.owner_id, '') = ?)", owner, owner)
	if state != "" {
		if !oneOf(state, "open", "accepted", "refused") {
			return nil, invalid("Unknown proposal state")
		}
		f.add("pr.state = ?", state)
	}
	out := []AgentProposal{}
	if err := q.Select(ctx, &out, proposalSelect+`WHERE `+f.String()+` ORDER BY pr.created_at DESC, pr.id DESC`, f.args...); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Service) AcceptAgentProposal(ctx context.Context, a Actor, projectID, proposalID string, in AcceptProposalInput) (AcceptedProposal, error) {
	var out AcceptedProposal
	if err := a.Person(); err != nil {
		return out, err
	}
	worksFor := cmp.Or(in.WorksFor, worksForOwner)
	if !oneOf(worksFor, worksForOwner, worksForManagers, worksForMembers) {
		return out, invalid("Unknown works_for value")
	}
	atOnce := in.AtOnce
	if atOnce == 0 {
		atOnce = defaultAtOnce
	}
	if atOnce < 1 || atOnce > maxAgentAtOnce {
		return out, invalid("at_once must be between 1 and 8")
	}
	maxMinutes := in.MaxMinutes
	if maxMinutes == 0 {
		maxMinutes = defaultMaxMinutes
	}
	if maxMinutes < 1 || maxMinutes > maxJobMinutesLimit {
		return out, invalid("max_minutes must be between 1 and 1440")
	}
	maxJobTokens := defaultMaxJobTokens
	if in.MaxJobTokens != nil {
		if *in.MaxJobTokens < 0 || *in.MaxJobTokens > maxAgentTokenLimit {
			return out, invalid("max_job_tokens must be between 0 and 1,000,000,000")
		}
		maxJobTokens = *in.MaxJobTokens
	}
	maxDayTokens := defaultMaxDayTokens
	if in.MaxDayTokens != nil {
		if *in.MaxDayTokens < 0 || *in.MaxDayTokens > maxAgentTokenLimit {
			return out, invalid("max_day_tokens must be between 0 and 1,000,000,000")
		}
		maxDayTokens = *in.MaxDayTokens
	}
	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		acc, err := s.project(ctx, q, a, projectID, canWrite)
		if err != nil {
			return err
		}
		if err := lockWork(ctx, q, acc.Project.WorkspaceID, projectID); err != nil {
			return err
		}
		if acc.Project.ArchivedAt != nil {
			return fail(http.StatusConflict, "archived", "The project is archived")
		}
		prop, err := loadProposal(ctx, q, proposalID)
		if err != nil || prop.ProjectID != projectID {
			return errNotFound
		}
		if prop.ProposedOwnerID != a.UserID {
			return errForbidden
		}
		if prop.State != "open" {
			return fail(http.StatusConflict, "wrong_state", "This proposal was already decided")
		}
		var runnerID string
		if in.RunnerID != nil && strings.TrimSpace(*in.RunnerID) != "" {
			runnerID = strings.TrimSpace(*in.RunnerID)
			var owner string
			err := q.Get(ctx, &owner, `SELECT user_id FROM runners WHERE id = ?`, runnerID)
			if store.NotFound(err) || (err == nil && owner != a.UserID) {
				return errNotFound
			}
			if err != nil {
				return err
			}
		} else {
			err := q.Get(ctx, &runnerID, `SELECT id FROM runners WHERE user_id = ?
				ORDER BY CASE WHEN paused_at IS NULL THEN 0 ELSE 1 END, COALESCE(last_seen_at, 0) DESC, id LIMIT 1`, a.UserID)
			if store.NotFound(err) {
				return invalid("Pair a runner first or pass runner_id")
			}
			if err != nil {
				return err
			}
		}
		agentName := prop.Role
		if in.Name != nil && strings.TrimSpace(*in.Name) != "" {
			agentName = *in.Name
		}
		agentName, err = line("Name", agentName, 1, 80)
		if err != nil {
			return err
		}
		rawFBProg, rawFBModel, rawFBEffort, rawFBSignedOut := prop.FallbackProgram, prop.FallbackModel, prop.FallbackEffort, prop.FallbackSignedOut
		if in.FallbackProgram != nil {
			rawFBProg = *in.FallbackProgram
		}
		if in.FallbackModel != nil {
			rawFBModel = *in.FallbackModel
		}
		if in.FallbackEffort != nil {
			rawFBEffort = *in.FallbackEffort
		}
		if in.FallbackSignedOut != nil {
			rawFBSignedOut = *in.FallbackSignedOut
		}
		fbProg, fbModel, fbEffort, fbSignedOut, err := cleanFallbackFields(prop.Program, prop.Model, rawFBProg, rawFBModel, rawFBEffort, rawFBSignedOut)
		if err != nil {
			return err
		}
		rawRepairModel, rawRepairEffort := prop.RepairModel, prop.RepairEffort
		if in.RepairModel != nil {
			rawRepairModel = *in.RepairModel
		}
		if in.RepairEffort != nil {
			rawRepairEffort = *in.RepairEffort
		}
		repairModel, repairEffort, err := cleanRepairFields(rawRepairModel, rawRepairEffort)
		if err != nil {
			return err
		}
		now := s.clock().UnixMilli()
		member, setup, node, err := s.createRunnerTeamAgent(ctx, q, a, runnerTeamAgentSpec{
			Project:         acc.Project,
			RunnerID:        runnerID,
			AgentName:       agentName,
			Role:            prop.Role,
			Program:         prop.Program,
			Model:           prop.Model,
			Effort:          prop.Effort,
			FallbackProgram: fbProg,
			FallbackModel:   fbModel,
			FallbackEffort:  fbEffort,
			FallbackSignOut: fbSignedOut,
			RepairModel:     repairModel,
			RepairEffort:    repairEffort,
			Instructions:    prop.Instructions,
			WorksFor:        worksFor,
			AtOnce:          atOnce,
			MaxMinutes:      maxMinutes,
			MaxJobTokens:    maxJobTokens,
			MaxDayTokens:    maxDayTokens,
			Enabled:         enabled,
			Now:             now,
		})
		if err != nil {
			return err
		}
		if err := q.Exec(ctx, `UPDATE agent_proposals SET state = 'accepted', decided_by = ?, decided_at = ?, node_id = ?, agent_id = ? WHERE id = ?`,
			a.UserID, now, node.ID, member.User.ID, proposalID); err != nil {
			return err
		}
		prop, err = loadProposal(ctx, q, proposalID)
		if err != nil {
			return err
		}
		out = AcceptedProposal{Proposal: prop, Agent: member, Setup: setup, Node: node}
		return s.audit(ctx, q, a, "agent_proposal.accepted", "project", projectID, map[string]any{"proposal_id": proposalID, "agent_id": member.User.ID, "node_id": node.ID})
	})
	return out, err
}

func (s *Service) RefuseAgentProposal(ctx context.Context, a Actor, projectID, proposalID string) (AgentProposal, error) {
	var out AgentProposal
	if err := a.Person(); err != nil {
		return out, err
	}
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		acc, err := s.project(ctx, q, a, projectID, canRead)
		if err != nil {
			return err
		}
		if err := lockWork(ctx, q, acc.Project.WorkspaceID, projectID); err != nil {
			return err
		}
		prop, err := loadProposal(ctx, q, proposalID)
		if err != nil || prop.ProjectID != projectID {
			return errNotFound
		}
		if prop.ProposedOwnerID == "" {
			if acc.Level < canManage {
				return errForbidden
			}
		} else if prop.ProposedOwnerID != a.UserID || acc.Level < canWrite {
			return errForbidden
		}
		if prop.State != "open" {
			return fail(http.StatusConflict, "wrong_state", "This proposal was already decided")
		}
		now := s.clock().UnixMilli()
		if err := q.Exec(ctx, `UPDATE agent_proposals SET state = 'refused', decided_by = ?, decided_at = ? WHERE id = ?`, a.UserID, now, proposalID); err != nil {
			return err
		}
		out, err = loadProposal(ctx, q, proposalID)
		if err != nil {
			return err
		}
		return s.audit(ctx, q, a, "agent_proposal.refused", "project", projectID, map[string]any{"proposal_id": proposalID})
	})
	return out, err
}

// Planned work

type PlannedWork struct {
	ID            string  `db:"id" json:"id"`
	ProjectID     string  `db:"project_id" json:"project_id"`
	TemplateID    *string `db:"template_id" json:"template_id"`
	Title         string  `db:"title" json:"title"`
	Description   string  `db:"description" json:"description"`
	AgentID       *string `db:"agent_id" json:"agent_id"`
	CreatedBy     *string `db:"created_by" json:"created_by"`
	TimeZone      string  `db:"time_zone" json:"time_zone"`
	RunTime       string  `db:"run_time" json:"run_time"`
	Recurrence    *string `db:"recurrence" json:"recurrence"`
	RecurrenceDay int64   `db:"recurrence_day" json:"-"`
	NextRunDate   string  `db:"next_run_date" json:"next_run_date"`
	NextRunAt     int64   `db:"next_run_at" json:"next_run_at"`
	LastIssueID   *string `db:"last_issue_id" json:"last_issue_id"`
	LastRunAt     *int64  `db:"last_run_at" json:"last_run_at"`
	LastSkippedAt *int64  `db:"last_skipped_at" json:"last_skipped_at"`
	Enabled       bool    `db:"enabled" json:"enabled"`
	CreatedAt     int64   `db:"created_at" json:"created_at"`
	UpdatedAt     int64   `db:"updated_at" json:"updated_at"`
}

type PlannedWorkInput struct {
	Template    *string `json:"template,omitempty" doc:"ID or name of an issue template in the project"`
	Title       string  `json:"title,omitempty"`
	Description string  `json:"description,omitempty"`
	AgentID     *string `json:"agent_id,omitempty"`
	Date        string  `json:"date" doc:"First run date YYYY-MM-DD in caller's time zone"`
	Time        string  `json:"time" doc:"Run time HH:MM in caller's time zone"`
	Recurrence  *string `json:"recurrence,omitempty" doc:"Optional recurrence rule (e.g. 1d, 1w:mon,thu, 1m)"`
	Enabled     *bool   `json:"enabled,omitempty"`
}

type PlannedWorkPatch struct {
	Template    *string `json:"template,omitempty" doc:"Empty string clears template"`
	Title       *string `json:"title,omitempty"`
	Description *string `json:"description,omitempty"`
	AgentID     *string `json:"agent_id,omitempty" doc:"Empty string clears agent"`
	Date        *string `json:"date,omitempty"`
	Time        *string `json:"time,omitempty"`
	Recurrence  *string `json:"recurrence,omitempty" doc:"Empty string switches to one-shot"`
	Enabled     *bool   `json:"enabled,omitempty"`
}

const plannedWorkCols = `id, project_id, template_id, title, description, agent_id, created_by, time_zone, run_time, recurrence, recurrence_day, next_run_date, next_run_at, last_issue_id, last_run_at, last_skipped_at, enabled, created_at, updated_at`

func loadPlannedWork(ctx context.Context, q *store.Q, id string) (PlannedWork, error) {
	var pw PlannedWork
	err := q.Get(ctx, &pw, `SELECT `+plannedWorkCols+` FROM planned_work WHERE id = ?`, id)
	return pw, orNotFound(err)
}

func resolveProjectTemplate(ctx context.Context, q *store.Q, projectID, ref string) (string, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", nil
	}
	var id string
	err := q.Get(ctx, &id, `SELECT id FROM issue_templates WHERE project_id = ? AND (id = ? OR name_key = ?) ORDER BY CASE WHEN id = ? THEN 0 ELSE 1 END LIMIT 1`,
		projectID, ref, typeKey(ref), ref)
	if store.NotFound(err) {
		return "", invalid("Issue template not found in this project")
	}
	return id, err
}

func (s *Service) PlannedWorks(ctx context.Context, a Actor, projectID string) ([]PlannedWork, error) {
	q := s.DB.Q()
	if _, err := s.project(ctx, q, a, projectID, canRead); err != nil {
		return nil, err
	}
	if a.outsideConfined() {
		return nil, errOutsideScope
	}
	out := []PlannedWork{}
	err := q.Select(ctx, &out, `SELECT `+plannedWorkCols+` FROM planned_work WHERE project_id = ? ORDER BY next_run_at ASC, id ASC`, projectID)
	return out, err
}

func (s *Service) CreatePlannedWork(ctx context.Context, a Actor, projectID string, in PlannedWorkInput) (PlannedWork, error) {
	var out PlannedWork
	if err := a.Person(); err != nil {
		return out, err
	}
	title, err := line("Title", in.Title, 0, maxTitle)
	if err != nil {
		return out, err
	}
	desc, err := body(in.Description)
	if err != nil {
		return out, err
	}
	rec := optional(strings.TrimSpace(deref(in.Recurrence)))
	if rec != nil && !recurrence.Valid(*rec) {
		return out, invalid("Recurrence must be 1 to 999 followed by d, w, m or y (weeks may add days like 1w:mon,thu)")
	}
	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	err = s.DB.Tx(ctx, func(q *store.Q) error {
		acc, err := s.project(ctx, q, a, projectID, canManage)
		if err != nil {
			return err
		}
		if err := lockWork(ctx, q, acc.Project.WorkspaceID, projectID); err != nil {
			return err
		}
		if acc.Project.ArchivedAt != nil {
			return fail(http.StatusConflict, "archived", "The project is archived")
		}
		var count int
		if err := q.Get(ctx, &count, `SELECT COUNT(*) FROM planned_work WHERE project_id = ?`, projectID); err != nil {
			return err
		}
		if count >= maxPlannedWork {
			return invalid("A project can have at most 100 planned work entries")
		}
		var tmplID *string
		if in.Template != nil && strings.TrimSpace(*in.Template) != "" {
			tid, err := resolveProjectTemplate(ctx, q, projectID, *in.Template)
			if err != nil {
				return err
			}
			tmplID = &tid
		}
		if tmplID == nil && title == "" {
			return invalid("Title or template is required")
		}
		var agentID *string
		if in.AgentID != nil && strings.TrimSpace(*in.AgentID) != "" {
			aid, err := mainAgent(ctx, q, strings.TrimSpace(*in.AgentID))
			if err != nil || aid == "" {
				return invalid("Agent not found")
			}
			if err := checkPlannedAgent(ctx, q, a, projectID, aid, acc.Level); err != nil {
				return err
			}
			agentID = &aid
		}
		zone, err := zoneOf(ctx, q, a)
		if err != nil {
			return err
		}
		if zone == "" {
			zone = "UTC"
		}
		runAt, err := clockIn(in.Date, in.Time, location(zone))
		if err != nil {
			return err
		}
		id, now := store.NewID(), s.clock().UnixMilli()
		if err := q.Insert(ctx, "planned_work", plannedWorkCols,
			id, projectID, tmplID, title, desc, agentID, a.UserID, zone, in.Time, rec, int64(0), in.Date, runAt.UnixMilli(), nil, nil, nil, enabled, now, now); err != nil {
			return err
		}
		out, err = loadPlannedWork(ctx, q, id)
		if err != nil {
			return err
		}
		return s.audit(ctx, q, a, "planned_work.created", "project", projectID, map[string]any{"planned_work_id": id, "enabled": enabled})
	})
	return out, err
}

func checkPlannedAgent(ctx context.Context, q *store.Q, a Actor, projectID, agentID string, actorLvl level) error {
	lvl, err := agentProjectLevel(ctx, q, agentID, projectID)
	if err != nil {
		return err
	}
	if lvl < canWrite {
		return invalid("This agent cannot write in the project")
	}
	setup, err := loadSetup(ctx, q, agentID)
	if store.NotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	owner, err := agentOwner(ctx, q, agentID)
	if err != nil {
		return err
	}
	ok, err := mayStartAgentSetup(ctx, q, a, projectID, setup, owner, actorLvl)
	if err != nil {
		return err
	}
	if !ok {
		return fail(http.StatusForbidden, "forbidden", "You are not allowed to start this agent")
	}
	return nil
}

func (s *Service) UpdatePlannedWork(ctx context.Context, a Actor, projectID, workID string, in PlannedWorkPatch) (PlannedWork, error) {
	var out PlannedWork
	if err := a.Person(); err != nil {
		return out, err
	}
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		acc, err := s.project(ctx, q, a, projectID, canManage)
		if err != nil {
			return err
		}
		if err := lockWork(ctx, q, acc.Project.WorkspaceID, projectID); err != nil {
			return err
		}
		pw, err := loadPlannedWork(ctx, q, workID)
		if err != nil || pw.ProjectID != projectID {
			return errNotFound
		}
		if in.Template != nil {
			if strings.TrimSpace(*in.Template) == "" {
				pw.TemplateID = nil
			} else {
				tid, err := resolveProjectTemplate(ctx, q, projectID, *in.Template)
				if err != nil {
					return err
				}
				pw.TemplateID = &tid
			}
		}
		if in.Title != nil {
			if pw.Title, err = line("Title", *in.Title, 0, maxTitle); err != nil {
				return err
			}
		}
		if pw.TemplateID == nil && pw.Title == "" {
			return invalid("Title or template is required")
		}
		if in.Description != nil {
			if pw.Description, err = body(*in.Description); err != nil {
				return err
			}
		}
		if in.AgentID != nil {
			if strings.TrimSpace(*in.AgentID) == "" {
				pw.AgentID = nil
			} else {
				aid, err := mainAgent(ctx, q, strings.TrimSpace(*in.AgentID))
				if err != nil || aid == "" {
					return invalid("Agent not found")
				}
				if err := checkPlannedAgent(ctx, q, a, projectID, aid, acc.Level); err != nil {
					return err
				}
				pw.AgentID = &aid
			}
		}
		if in.Recurrence != nil {
			r := optional(strings.TrimSpace(*in.Recurrence))
			if r != nil && !recurrence.Valid(*r) {
				return invalid("Recurrence must be 1 to 999 followed by d, w, m or y (weeks may add days like 1w:mon,thu)")
			}
			pw.Recurrence = r
			pw.RecurrenceDay = 0
		}
		if in.Date != nil || in.Time != nil {
			day := pw.NextRunDate
			clock := pw.RunTime
			if in.Date != nil {
				day = *in.Date
			}
			if in.Time != nil {
				clock = *in.Time
			}
			runAt, err := clockIn(day, clock, location(pw.TimeZone))
			if err != nil {
				return err
			}
			pw.NextRunDate, pw.RunTime, pw.NextRunAt = day, clock, runAt.UnixMilli()
		}
		if in.Enabled != nil {
			pw.Enabled = *in.Enabled
		}
		pw.UpdatedAt = s.clock().UnixMilli()
		if err := q.Exec(ctx, `UPDATE planned_work SET template_id = ?, title = ?, description = ?, agent_id = ?, run_time = ?, recurrence = ?, recurrence_day = ?, next_run_date = ?, next_run_at = ?, enabled = ?, updated_at = ? WHERE id = ?`,
			pw.TemplateID, pw.Title, pw.Description, pw.AgentID, pw.RunTime, pw.Recurrence, pw.RecurrenceDay, pw.NextRunDate, pw.NextRunAt, pw.Enabled, pw.UpdatedAt, workID); err != nil {
			return err
		}
		out, err = loadPlannedWork(ctx, q, workID)
		if err != nil {
			return err
		}
		return s.audit(ctx, q, a, "planned_work.updated", "project", projectID, map[string]any{"planned_work_id": workID, "enabled": pw.Enabled})
	})
	return out, err
}

func (s *Service) DeletePlannedWork(ctx context.Context, a Actor, projectID, workID string) error {
	if err := a.Person(); err != nil {
		return err
	}
	return s.DB.Tx(ctx, func(q *store.Q) error {
		acc, err := s.project(ctx, q, a, projectID, canManage)
		if err != nil {
			return err
		}
		if err := lockWork(ctx, q, acc.Project.WorkspaceID, projectID); err != nil {
			return err
		}
		pw, err := loadPlannedWork(ctx, q, workID)
		if err != nil || pw.ProjectID != projectID {
			return errNotFound
		}
		if err := q.Exec(ctx, `DELETE FROM planned_work WHERE id = ?`, workID); err != nil {
			return err
		}
		return s.audit(ctx, q, a, "planned_work.deleted", "project", projectID, map[string]any{"planned_work_id": workID})
	})
}

// RunPlannedWork creates due issues from planned_work entries, skipping any whose
// previous issue is still open. It advances the schedule atomically before calling CreateIssueFrom.
func (s *Service) RunPlannedWork(ctx context.Context, now time.Time) error {
	nowMs := now.UnixMilli()
	var due []struct {
		ID          string `db:"id"`
		ProjectID   string `db:"project_id"`
		WorkspaceID string `db:"workspace_id"`
	}
	if err := s.DB.Q().Select(ctx, &due, `SELECT pw.id, pw.project_id, p.workspace_id
		FROM planned_work pw JOIN projects p ON p.id = pw.project_id
		WHERE pw.enabled AND pw.next_run_at <= ? ORDER BY pw.next_run_at, pw.id`, nowMs); err != nil {
		return err
	}
	for _, item := range due {
		var (
			run     bool
			pw      PlannedWork
			creator Actor
		)
		err := s.DB.Tx(ctx, func(q *store.Q) error {
			if err := lockWork(ctx, q, item.WorkspaceID, item.ProjectID); err != nil {
				return err
			}
			var err error
			pw, err = loadPlannedWork(ctx, q, item.ID)
			if store.NotFound(err) || (err == nil && (!pw.Enabled || pw.NextRunAt > nowMs)) {
				return nil
			}
			if err != nil {
				return err
			}
			zone := location(pw.TimeZone)
			today := now.In(zone).Format(time.DateOnly)
			nextEnabled := false
			nextDate := pw.NextRunDate
			nextDay := pw.RecurrenceDay
			nextAt := pw.NextRunAt
			if pw.Recurrence != nil {
				nd, short, err := recurrence.Next(*pw.Recurrence, pw.NextRunDate, int(pw.RecurrenceDay), today)
				if err != nil {
					return q.Exec(ctx, `UPDATE planned_work SET enabled = FALSE, updated_at = ? WHERE id = ?`, nowMs, pw.ID)
				}
				at, err := clockIn(nd, pw.RunTime, zone)
				if err != nil {
					return q.Exec(ctx, `UPDATE planned_work SET enabled = FALSE, updated_at = ? WHERE id = ?`, nowMs, pw.ID)
				}
				nextEnabled, nextDate, nextDay, nextAt = true, nd, int64(short), at.UnixMilli()
			}
			if pw.LastIssueID != nil {
				var stillOpen bool
				if err := q.Get(ctx, &stillOpen, `SELECT EXISTS (SELECT 1 FROM issues WHERE id = ? AND resolved_at IS NULL AND archived_at IS NULL AND deleted_at IS NULL)`, *pw.LastIssueID); err != nil {
					return err
				}
				if stillOpen {
					return q.Exec(ctx, `UPDATE planned_work SET last_skipped_at = ?, enabled = ?, next_run_date = ?, recurrence_day = ?, next_run_at = ?, updated_at = ? WHERE id = ?`,
						nowMs, nextEnabled, nextDate, nextDay, nextAt, nowMs, pw.ID)
				}
			}
			var archived bool
			if err := q.Get(ctx, &archived, `SELECT archived_at IS NOT NULL FROM projects WHERE id = ?`, pw.ProjectID); err != nil {
				return err
			}
			if archived || pw.CreatedBy == nil {
				return q.Exec(ctx, `UPDATE planned_work SET enabled = FALSE, updated_at = ? WHERE id = ?`, nowMs, pw.ID)
			}
			var active bool
			if err := q.Get(ctx, &active, `SELECT EXISTS (SELECT 1 FROM users WHERE id = ? AND kind = 'human' AND disabled_at IS NULL)`, *pw.CreatedBy); err != nil {
				return err
			}
			if !active {
				return q.Exec(ctx, `UPDATE planned_work SET enabled = FALSE, updated_at = ? WHERE id = ?`, nowMs, pw.ID)
			}
			lvl, err := actorProjectLevel(ctx, q, *pw.CreatedBy, pw.ProjectID)
			if err != nil {
				return err
			}
			if lvl < canWrite {
				return q.Exec(ctx, `UPDATE planned_work SET enabled = FALSE, updated_at = ? WHERE id = ?`, nowMs, pw.ID)
			}
			creator = Actor{UserID: *pw.CreatedBy, Kind: "human", Via: "web", Zone: pw.TimeZone}
			if err := q.Exec(ctx, `UPDATE planned_work SET enabled = ?, next_run_date = ?, recurrence_day = ?, next_run_at = ?, updated_at = ? WHERE id = ?`,
				nextEnabled, nextDate, nextDay, nextAt, nowMs, pw.ID); err != nil {
				return err
			}
			run = true
			return nil
		})
		if err != nil {
			s.Log.Warn("planned work failed to advance schedule", "planned_work", item.ID, "project", item.ProjectID, "err", err)
			continue
		}
		if !run {
			continue
		}
		in := NewIssueInput{}
		if pw.TemplateID != nil {
			in.Template = *pw.TemplateID
		}
		if pw.Title != "" || pw.TemplateID == nil {
			in.Title = &pw.Title
		}
		if pw.Description != "" || pw.TemplateID == nil {
			in.Description = &pw.Description
		}
		if pw.AgentID != nil {
			in.AssigneeID = pw.AgentID
		}
		created, err := s.CreateIssueFrom(ctx, creator, pw.ProjectID, in)
		if err != nil {
			s.Log.Warn("planned work failed to create issue", "planned_work", pw.ID, "project", pw.ProjectID, "err", err)
			continue
		}
		if err := s.DB.Q().Exec(ctx, `UPDATE planned_work SET last_run_at = ?, last_issue_id = ?, updated_at = ? WHERE id = ?`, nowMs, created.ID, nowMs, pw.ID); err != nil {
			s.Log.Warn("planned work failed to record created issue", "planned_work", pw.ID, "project", pw.ProjectID, "issue", created.ID, "err", err)
			continue
		}
	}
	return nil
}
