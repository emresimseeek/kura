package service

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/store"
	"github.com/emresimseeek/kura/internal/store/storetest"
)

var firstSession = strings.Repeat("1a", 32)

// used is a line with some output of a model.
func used(model string, output int64) UsageLine {
	return UsageLine{Model: model, Tokens: Tokens{Input: 10, CacheWrite: 20, CacheRead: 3000, Output: output}}
}

func helped(l UsageLine) UsageLine {
	l.Helper = true
	return l
}

func reportOf(session, run string, lines ...UsageLine) UsageInput {
	return UsageInput{Session: session, Runs: []RunLines{{run, lines}}}
}

func TestUsageReport(t *testing.T) {
	at := func(text string) int64 { return moment(t, text).UnixMilli() }
	r := usageCount{
		flowReport: flowReport{zone: location("Europe/Istanbul"), weeks: []string{"2027-03-01", "2027-03-08"}},
		runs: []countedRun{
			// The week begins at 21:00 in UTC on the day before.
			{ID: "1", StartedAt: at("2027-03-07T20:59:59Z"), AgentID: ptr("a"), Agent: "Nora", EpicID: ptr("e"), Epic: "Import"},
			{ID: "2", StartedAt: at("2027-03-07T21:00:00Z"), AgentID: ptr("b"), Agent: "Ada"},
			{ID: "talk", StartedAt: at("2027-03-09T12:00:00Z"), IsTalk: true, AgentID: ptr("a"), Agent: "Nora"},
			{ID: "empty", StartedAt: at("2027-03-09T12:00:00Z"), AgentID: ptr("c"), Agent: "Mia"},
		},
		lines: []countedLine{
			{"1", "model-a", used("", 100).Tokens},
			{"1", "model-b", used("", 5).Tokens},
			{"2", "model-a", used("", 400).Tokens},
			{"talk", "model-b", used("", 50).Tokens},
			{"gone", "model-a", used("", 9).Tokens},
		},
	}
	got := r.report()
	show := func(all []UsageShare) string {
		var out []string
		for _, x := range all {
			out = append(out, fmt.Sprintf("%s/%s %d: %d", deref(x.ID), x.Name, x.Runs, x.Output))
		}
		return strings.Join(out, ", ")
	}
	for _, tt := range []struct{ what, got, want string }{
		{"runs", fmt.Sprint(got.Runs), "3"},
		{"weeks", fmt.Sprint(got.Weeks[0].Runs, got.Weeks[0].Output, got.Weeks[1].Runs, got.Weeks[1].Output), "1 105 2 450"},
		{"models", show(got.Models), "/model-a 2: 500, /model-b 2: 55"},
		{"agents", show(got.Agents), "b/Ada 1: 400, a/Nora 2: 155"},
		{"epics", show(got.Epics), "/ 1: 400, e/Import 1: 105"},
	} {
		if tt.got != tt.want {
			t.Errorf("%s: %s, want %s", tt.what, tt.got, tt.want)
		}
	}
}

func TestUsageInput(t *testing.T) {
	many := func(n int) (out []UsageLine) {
		for i := range n {
			out = append(out, used(fmt.Sprint("model ", i), 1))
		}
		return out
	}
	runs := UsageInput{Session: firstSession}
	for i := range maxUsageRuns + 1 {
		runs.Runs = append(runs.Runs, RunLines{ID: fmt.Sprint(i)})
	}
	for name, in := range map[string]UsageInput{
		"no session":            reportOf("", "r"),
		"a session in the open": reportOf("my session", "r"),
		"no model":              reportOf(firstSession, "r", used(" ", 1)),
		"a long model":          reportOf(firstSession, "r", used(strings.Repeat("m", maxModelName+1), 1)),
		"less than nothing":     reportOf(firstSession, "r", used("m", -1)),
		"more than anybody has": reportOf(firstSession, "r", used("m", maxTokens+1)),
		"too many models":       reportOf(firstSession, "r", many(maxUsageModels+1)...),
		"too many runs":         runs,
		"one run twice":         {Session: firstSession, Runs: []RunLines{{ID: "r"}, {ID: "r"}}},
	} {
		if _, err := in.clean(); codeOf(err) != "invalid" {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestSaveUsageDeprecated(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		bot := e.agent(e.owner, "Bot")
		is := e.issue("Work", IssueInput{})
		run := must(e.ClaimIssue(ctx, bot, is.ID, ClaimInput{}))(t).Issue.Run.ID

		readOnly := bot
		readOnly.Scopes = []string{ScopeRead}
		for _, a := range []Actor{e.owner, e.key(e.owner, "", nil), readOnly} {
			e.refused(skip(e.SaveUsage(ctx, a, reportOf(firstSession, run, used("m", 9000)))), "forbidden")
		}
		live := e.Live.Subscribe(e.owner.UserID, 0)
		defer e.Live.Unsubscribe(live)

		got := must(e.SaveUsage(ctx, bot, reportOf(firstSession, run, used("m", 250))))(t)
		if got.Saved != 0 || len(got.Refused) != 0 {
			t.Fatalf("got %+v, want {Saved:0 Refused:[]}", got)
		}
		if u := must(e.Runs(ctx, e.owner, is.ID))(t)[0].Usage; u != nil {
			t.Fatalf("deprecated SaveUsage populated run usage: %+v", u)
		}
		if len(live.C) != 0 {
			t.Fatalf("deprecated SaveUsage emitted %d live events", len(live.C))
		}
	})
}

func TestUsageOfJobsAndRuns(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		now := time.Now()
		e.clock = func() time.Time { return now }
		nora := e.agent(e.owner, "NoraBot")
		ada := e.agent(e.owner, "AdaBot")
		secret := e.project("Secret", "SEC")
		must(e.UpdateProject(ctx, e.owner, secret.ID, ProjectInput{Visibility: ptr("private")}))(t)
		must(e.SetProjectMember(ctx, e.owner, secret.ID, ada.UserID, "member"))(t)
		viewer := e.join("Mia", "viewer")

		insertJob := func(projectID, agentID string, issueID *string, startedAt int64, keyID *string, rows ...struct {
			attempt int64
			line    UsageLine
		}) string {
			t.Helper()
			jobID := store.NewID()
			var talkID *string
			if issueID == nil {
				tid := store.NewID()
				talkID = &tid
				var existing string
				err := e.DB.Q().Get(ctx, &existing, `SELECT id FROM project_talks WHERE project_id = ? AND agent_id = ?`, projectID, agentID)
				if store.NotFound(err) {
					e.sql(`INSERT INTO project_talks (id, project_id, agent_id, created_at, updated_at) VALUES (?, ?, ?, ?, ?)`, tid, projectID, agentID, startedAt, startedAt)
				} else {
					e.ok(err)
					talkID = &existing
				}
			}
			e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, talk_id, project_id, program, reason, state, attempt, key_id, created_at, started_at, ended_at)
				VALUES (?, ?, ?, ?, ?, 'codex', 'assigned', 'done', 1, ?, ?, ?, ?)`,
				jobID, agentID, issueID, talkID, projectID, keyID, startedAt, startedAt, startedAt+1000)
			e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
				for _, r := range rows {
					if _, err := saveAgentJobUsage(ctx, q, jobID, r.attempt, []UsageLine{r.line}, startedAt+500); err != nil {
						return err
					}
				}
				return nil
			}))
			return jobID
		}
		entry := func(attempt int64, line UsageLine) struct {
			attempt int64
			line    UsageLine
		} {
			return struct {
				attempt int64
				line    UsageLine
			}{attempt, line}
		}

		epic := e.issue("Import", IssueInput{TypeID: ptr(e.p.kind("Epic"))})
		story := must(e.CreateIssue(ctx, e.owner, e.p.ID, IssueInput{Title: ptr("Below epic"), ParentID: &epic.ID}))(t)
		sub := must(e.CreateIssue(ctx, e.owner, e.p.ID, IssueInput{Title: ptr("Subtask"), ParentID: &story.ID, TypeID: ptr(e.p.kind("Subtask"))}))(t)
		alone := e.issue("Alone", IssueInput{})
		mcpIssue := e.issue("MCP work", IssueInput{})
		gone := e.issue("Trashed", IssueInput{})
		old := e.issue("Old", IssueInput{})
		hidden := must(e.CreateIssue(ctx, e.owner, secret.ID, IssueInput{Title: ptr("Hidden")}))(t)

		// Runner job with helper and fallback model across two attempts, linked to a run.
		runnerKeyID := must(e.ClaimIssue(ctx, nora, story.ID, ClaimInput{}))(t).Issue.Run.APIKeyID
		insertJob(e.p.ID, nora.UserID, &story.ID, now.UnixMilli(), runnerKeyID,
			entry(1, used("model-a", 100)),
			entry(1, helped(used("model-a", 10))),
			entry(2, used("model-b", 40)),
		)
		// Subtask under epic by second agent.
		insertJob(e.p.ID, ada.UserID, &sub.ID, now.UnixMilli(), nil, entry(1, used("model-b", 200)))
		// Issue without epic.
		insertJob(e.p.ID, ada.UserID, &alone.ID, now.UnixMilli(), nil, entry(1, used("model-a", 50)))
		// Talk job counts toward project, agent, model, week — not epics.
		insertJob(e.p.ID, nora.UserID, nil, now.UnixMilli(), nil, entry(1, used("model-a", 70)))
		// Trashed issue excluded.
		insertJob(e.p.ID, nora.UserID, &gone.ID, now.UnixMilli(), nil, entry(1, used("model-a", 5000)))
		e.ok(e.DeleteIssue(ctx, e.owner, gone.ID, false))
		// Old job outside 12-week window excluded.
		insertJob(e.p.ID, nora.UserID, &old.ID, now.AddDate(0, 0, -7*flowWeeks).UnixMilli(), nil, entry(1, used("model-a", 6000)))
		// Private project job.
		insertJob(secret.ID, ada.UserID, &hidden.ID, now.UnixMilli(), nil, entry(1, used("model-a", 1000)))
		// MCP run has no matching runner job.
		must(e.ClaimIssue(ctx, ada, mcpIssue.ID, ClaimInput{}))(t)

		show := func(all []UsageShare) string {
			var out []string
			for _, x := range all {
				out = append(out, fmt.Sprintf("%s %d: %d", x.Name, x.Runs, x.Output))
			}
			return strings.Join(out, ", ")
		}
		r := must(e.ProjectUsage(ctx, e.owner, e.p.ID))(t)
		if r.Runs != 4 || len(r.Weeks) != flowWeeks || r.Weeks[flowWeeks-1].Runs != 4 || r.Weeks[flowWeeks-1].Output != 470 || r.Projects != nil {
			t.Fatalf("unexpected project usage: %+v", r)
		}
		// Sorted by total() = input + cache_write + output: model-a 350 > model-b 300.
		if got := show(r.Models); got != "model-a 3: 230, model-b 2: 240" {
			t.Errorf("models: %s", got)
		}
		// Sorted by total(): NoraBot 340 > AdaBot 310.
		if got := show(r.Agents); got != "NoraBot · Olga Owner 2: 220, AdaBot · Olga Owner 2: 250" {
			t.Errorf("agents: %s", got)
		}
		// Talk job is absent from Epics (not even in "Without an epic").
		if got := show(r.Epics); got != "Import 2: 350,  1: 50" {
			t.Errorf("epics: %s", got)
		}
		// Other people do not see what a talk used: it belongs to the owner of the agent.
		others := must(e.ProjectUsage(ctx, viewer, e.p.ID))(t)
		if got := show(others.Agents); others.Runs != 3 || got != "AdaBot · Olga Owner 2: 250, NoraBot · Olga Owner 1: 150" {
			t.Errorf("for somebody else: %d runs, %s", others.Runs, got)
		}
		for name, tt := range map[string]struct {
			a    Actor
			want string
		}{
			"the owner":                           {e.owner, "Secret 1: 1000, Nova 4: 470"},
			"somebody who cannot see one project": {viewer, "Nova 3: 400"},
			"a key for one project":               {e.key(e.owner, "", nil, secret.ID), "Secret 1: 1000"},
		} {
			got := must(e.WorkspaceUsage(ctx, tt.a, e.ws.ID))(t)
			if show(got.Projects) != tt.want || got.Epics != nil {
				t.Errorf("%s: %s, want %s", name, show(got.Projects), tt.want)
			}
		}
		e.refused(skip(e.ProjectUsage(ctx, viewer, secret.ID)), "not_found")
		e.refused(skip(e.WorkspaceUsage(ctx, e.person("Nobody"), e.ws.ID)), "not_found")

		// Runner-linked run shows the full job usage (both attempts + helper).
		storyUsage := must(e.Runs(ctx, viewer, story.ID))(t)[0].Usage
		if storyUsage == nil || storyUsage.Output != 150 || storyUsage.Input != 30 || storyUsage.CacheWrite != 60 || storyUsage.Total != 240 || len(storyUsage.Lines) != 3 {
			t.Fatalf("story run usage: %+v", storyUsage)
		}
		// MCP run shows no tokens.
		if u := must(e.Runs(ctx, viewer, mcpIssue.ID))(t)[0].Usage; u != nil {
			t.Fatalf("MCP run unexpectedly had usage: %+v", u)
		}
	})
}

func TestLimitRetryAndLiveHelperUsageCountedOnce(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		now := time.Now()
		e.clock = func() time.Time { return now }
		bot := e.agent(e.owner, "Bot")
		is := e.issue("Limit retry", IssueInput{})
		jobID := store.NewID()
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, program, reason, state, attempt, created_at, started_at)
			VALUES (?, ?, ?, ?, 'claude code', 'assigned', 'running', 1, ?, ?)`,
			jobID, bot.UserID, is.ID, e.p.ID, now.UnixMilli(), now.UnixMilli())

		// Attempt 1 sends a live snapshot keeping subagent tokens under helper=true, then
		// finalizes attempt 1 with updated counts (still helper=true for the subagent),
		// hits limit, and attempt 2 resumes and reports only its own delta.
		e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
			if _, err := saveAgentJobUsage(ctx, q, jobID, 1, []UsageLine{
				{Model: "claude-main", Tokens: Tokens{Input: 100, Output: 1}},
				{Model: "claude-main", Helper: true, Tokens: Tokens{Input: 40, Output: 1}},
			}, now.UnixMilli()); err != nil {
				return err
			}
			if _, err := saveAgentJobUsage(ctx, q, jobID, 1, []UsageLine{
				{Model: "claude-main", Tokens: Tokens{Input: 100, Output: 30}},
				{Model: "claude-main", Helper: true, Tokens: Tokens{Input: 40, Output: 20}},
			}, now.UnixMilli()+100); err != nil {
				return err
			}
			_, err := saveAgentJobUsage(ctx, q, jobID, 2, []UsageLine{
				{Model: "claude-main", Tokens: Tokens{Input: 50, Output: 10}},
			}, now.UnixMilli()+200)
			return err
		}))

		got, err := jobCountedTokens(ctx, e.DB.Q(), jobID)
		e.ok(err)
		// (100+30) + (40+20) + (50+10) = 250.
		if got != 250 {
			t.Fatalf("jobCountedTokens = %d, want 250", got)
		}
	})
}

func TestMigrationExcludesPreFixLimitTokens(t *testing.T) {
	for _, d := range []store.Dialect{store.SQLite, store.Postgres} {
		t.Run(string(d), func(t *testing.T) {
			ctx := t.Context()
			db := storetest.Empty(t, d)
			if err := db.MigrateTo(ctx, "0064_lead_blocker_wait"); err != nil {
				t.Fatal(err)
			}
			now := time.Now().UTC()
			nowMs := now.UnixMilli()
			nextMonthMs := now.AddDate(0, 1, 0).UnixMilli()
			wsID, projID, stID, typeID, ownerID, agentID := store.NewID(), store.NewID(), store.NewID(), store.NewID(), store.NewID(), store.NewID()
			oldClaudeJob, oldCodexJob, oldOpenCodeJob, queuedJob := store.NewID(), store.NewID(), store.NewID(), store.NewID()
			isID := store.NewID()

			exec := func(sql string, args ...any) {
				t.Helper()
				if err := db.Q().Exec(ctx, sql, args...); err != nil {
					t.Fatalf("%s: %v", sql, err)
				}
			}
			exec(`INSERT INTO users (id, kind, name, email, time_zone, created_at, updated_at) VALUES (?, 'human', 'Owner', 'owner@example.com', 'UTC', ?, ?)`, ownerID, nowMs, nowMs)
			exec(`INSERT INTO users (id, kind, name, owner_id, time_zone, created_at, updated_at) VALUES (?, 'agent', 'Bot', ?, 'UTC', ?, ?)`, agentID, ownerID, nowMs, nowMs)
			exec(`INSERT INTO workspaces (id, slug, name, created_at, updated_at) VALUES (?, 'nova-works', 'Nova Works', ?, ?)`, wsID, nowMs, nowMs)
			exec(`INSERT INTO projects (id, workspace_id, key, name, rank, agents_month_tokens, created_at, updated_at) VALUES (?, ?, 'NOVA', 'Nova', 'a', 1000000, ?, ?)`, projID, wsID, nowMs, nowMs)
			exec(`INSERT INTO agent_setups (agent_id, program, max_day_tokens, max_job_tokens, enabled) VALUES (?, 'claude code', 500000, 3000000, TRUE)`, agentID)
			exec(`INSERT INTO statuses (id, project_id, name, slug, category, rank) VALUES (?, ?, 'Todo', 'todo', 'todo', 'a')`, stID, projID)
			exec(`INSERT INTO issue_types (id, project_id, name, level, rank) VALUES (?, ?, 'Task', 'standard', 'a')`, typeID, projID)
			exec(`INSERT INTO issues (id, project_id, number, title, status_id, type_id, rank, created_at, updated_at) VALUES (?, ?, 1, 'Work', ?, ?, 'a', ?, ?)`, isID, projID, stID, typeID, nowMs, nowMs)

			// Pre-fix Claude Code and Codex jobs exceed both the daily and monthly limits.
			exec(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, program, reason, state, attempt, tokens_used, created_at, started_at, ended_at)
				VALUES (?, ?, ?, ?, 'claude code', 'talk', 'done', 1, 900000, ?, ?, ?)`, oldClaudeJob, agentID, isID, projID, nowMs, nowMs, nowMs)
			exec(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, program, reason, state, attempt, tokens_used, created_at, started_at, ended_at)
				VALUES (?, ?, ?, ?, 'codex', 'assigned', 'done', 1, 300000, ?, ?, ?)`, oldCodexJob, agentID, isID, projID, nowMs, nowMs, nowMs)
			exec(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, program, reason, state, attempt, tokens_used, created_at, started_at, ended_at)
				VALUES (?, ?, ?, ?, 'opencode', 'assigned', 'done', 1, 200, ?, ?, ?)`, oldOpenCodeJob, agentID, isID, projID, nowMs, nowMs, nowMs)
			exec(`INSERT INTO agent_job_usage (job_id, attempt, model, helper, input, output, updated_at) VALUES (?, 1, 'claude-main', FALSE, 899000, 1000, ?)`, oldClaudeJob, nowMs)
			exec(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, program, reason, state, attempt, detail, wait_cause, not_before, created_at)
				VALUES (?, ?, ?, ?, 'claude code', 'assigned', 'queued', 0, ?, ?, ?, ?)`, queuedJob, agentID, isID, projID, waitMonthLimit, waitCauseMonthLimit, nextMonthMs, nowMs)

			if err := db.Migrate(ctx); err != nil {
				t.Fatal(err)
			}

			q := db.Q()
			day, err := agentDayTokens(ctx, q, agentID, time.UTC, now)
			if err != nil {
				t.Fatal(err)
			}
			month, err := projectMonthTokens(ctx, q, projID, time.UTC, now)
			if err != nil {
				t.Fatal(err)
			}
			if day != 200 || month != 200 {
				t.Fatalf("after migration: day=%d month=%d, want 200, 200 (only opencode)", day, month)
			}

			setup, err := loadSetup(ctx, q, agentID)
			if err != nil {
				t.Fatal(err)
			}
			var p Project
			if err := q.Get(ctx, &p, `SELECT id, agents_month_tokens FROM projects WHERE id = ?`, projID); err != nil {
				t.Fatal(err)
			}
			st, err := tokenLimitState(ctx, q, setup, p, ownerID, now)
			if err != nil {
				t.Fatal(err)
			}
			if st.Cause != "" {
				t.Fatalf("expected limit cleared after migration, got %+v", st)
			}

			var queued struct {
				Detail    string `db:"detail"`
				WaitCause string `db:"wait_cause"`
				NotBefore *int64 `db:"not_before"`
			}
			if err := q.Get(ctx, &queued, `SELECT detail, wait_cause, not_before FROM agent_jobs WHERE id = ?`, queuedJob); err != nil {
				t.Fatal(err)
			}
			if queued.Detail != "" || queued.WaitCause != "" || queued.NotBefore != nil {
				t.Fatalf("expected queued limit wait cleared, got %+v", queued)
			}

			// Historical rows stay intact.
			if got, err := jobCountedTokens(ctx, q, oldClaudeJob); err != nil || got != 900000 {
				t.Fatalf("historical claude job tokens = %d, err=%v; want 900000", got, err)
			}

			// New Claude Code jobs created after the migration count normally (DEFAULT TRUE).
			newClaudeJob := store.NewID()
			exec(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, program, reason, state, attempt, tokens_used, created_at, started_at)
				VALUES (?, ?, ?, ?, 'claude code', 'talk', 'done', 1, 500, ?, ?)`, newClaudeJob, agentID, isID, projID, nowMs, nowMs)
			day, err = agentDayTokens(ctx, q, agentID, time.UTC, now)
			if err != nil || day != 700 {
				t.Fatalf("after new job: day=%d, err=%v; want 700", day, err)
			}
			month, err = projectMonthTokens(ctx, q, projID, time.UTC, now)
			if err != nil || month != 700 {
				t.Fatalf("after new job: month=%d, err=%v; want 700", month, err)
			}
		})
	}
}
