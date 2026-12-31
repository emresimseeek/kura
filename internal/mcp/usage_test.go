package mcp

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/service"
	"github.com/emresimseeek/kura/internal/store"
)

func TestUsageReportThroughTools(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		ctx := t.Context()
		day := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
		acctID := store.NewID()
		repoID := store.NewID()
		changeID := store.NewID()
		jobID := store.NewID()
		var issueID string
		must(0, w.DB.Q().Get(ctx, &issueID, `SELECT id FROM issues WHERE project_id = ? AND number = 1`, w.p.ID))(t)
		must(0, w.DB.Q().Exec(ctx, `INSERT INTO git_accounts (id, workspace_id, kind, external_id, name, secret, state_at, created_at) VALUES (?, ?, 'token', 1, 'acme', 'sec', ?, ?)`, acctID, w.ws, day.UnixMilli(), day.UnixMilli()))(t)
		must(0, w.DB.Q().Exec(ctx, `INSERT INTO git_repos (id, workspace_id, account_id, external_id, name, default_branch, private, next_read_at, created_at) VALUES (?, ?, ?, 201, 'acme/app', 'main', FALSE, ?, ?)`, repoID, w.ws, acctID, day.UnixMilli(), day.UnixMilli()))(t)
		must(0, w.DB.Q().Exec(ctx, `INSERT INTO git_changes (id, repo_id, number, title, url, author, bot, outside, fork, branch, base, head, state, merged_at, changed_at, created_at)
			VALUES (?, ?, 42, 'PR', 'https://github.com/acme/app/pull/42', 'bot', TRUE, FALSE, FALSE, 'feat', 'main', 'abc', 'merged', ?, ?, ?)`,
			changeID, repoID, day.UnixMilli(), day.UnixMilli(), day.UnixMilli()))(t)
		must(0, w.DB.Q().Exec(ctx, `INSERT INTO git_change_issues (change_id, issue_id, found_in, moves, removed, created_at) VALUES (?, ?, 'hand', TRUE, FALSE, ?)`,
			changeID, issueID, day.UnixMilli()))(t)
		must(0, w.DB.Q().Exec(ctx, `INSERT INTO agent_jobs (id, issue_id, project_id, program, reason, state, attempt, created_at, started_at, ended_at)
			VALUES (?, ?, ?, 'codex', 'review', 'done', 1, ?, ?, ?)`,
			jobID, issueID, w.p.ID, day.Add(-time.Hour).UnixMilli(), day.Add(-time.Hour).UnixMilli(), day.UnixMilli()))(t)
		must(0, w.DB.Q().Exec(ctx, `INSERT INTO agent_job_usage (job_id, attempt, model, helper, input, cache_write, cache_read, output, updated_at)
			VALUES (?, 1, 'opus', FALSE, 100, 200, 3000, 50, ?)`,
			jobID, day.UnixMilli()))(t)

		c := connect(t, w.Service, w.owner, service.APIKeyInput{Scopes: []string{"read"}})
		text, ok := c.call("get_usage_report", map[string]any{"project": "NOVA", "since": "2026-12-29", "until": "2026-12-29"})
		if !ok {
			t.Fatalf("get_usage_report failed: %s", text)
		}
		var parts []struct{ Text string }
		var got pullUsageView
		if json.Unmarshal([]byte(text), &parts) != nil || json.Unmarshal([]byte(parts[0].Text), &got) != nil {
			t.Fatalf("bad json: %s", text)
		}
		if got.MergedPulls != 1 || got.ValidFrom != "2026-12-28" || got.ValidFromVersion != "2.5.4" || len(got.Pulls) != 1 || got.Pulls[0].Model != "opus" ||
			len(got.Pulls[0].Kinds) != 1 || got.Pulls[0].Kinds[0].Kind != "review" || got.Pulls[0].Kinds[0].CacheWrite != 200 {
			t.Fatalf("unexpected report: %+v", got)
		}
		if bad, ok := c.call("get_usage_report", map[string]any{"project": "NOVA", "until": "tomorrow"}); ok || !strings.Contains(bad, "invalid:") {
			t.Errorf("bad until: %s", bad)
		}
	})
}
