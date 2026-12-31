package service

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/emresimseeek/kura/internal/store"
	"github.com/emresimseeek/kura/internal/store/storetest"
)

// fill uses every table of the database, with rows that are hard to carry over:
// parents younger than their children, all kinds of characters, numbers with and
// without a fraction, empty and absent values.
func (e *env) fill() {
	t, ctx := e.t, e.t.Context()
	person := must(e.AddUser(ctx, "Tina", "tina@example.com", password, false))(t)
	e.sql(`INSERT INTO workspace_members (workspace_id, user_id, role, joined_at) VALUES (?, ?, 'member', 1)`, e.ws.ID, person.ID)
	tina := must(e.login("tina@example.com", password, ""))(t)
	must(e.StartTwoFactor(ctx, tina, password))(t)
	limited := e.join("Lars Limited", "member", e.p.ID)
	must(e.SetProjectMember(ctx, e.owner, e.p.ID, limited.UserID, "lead"))(t)
	bot := e.agent(e.owner, "Bot")
	_, _, err := e.CreateAPIKey(ctx, e.owner, APIKeyInput{Name: "One project", ProjectIDs: []string{e.p.ID}})
	e.ok(err)
	_, _, err = e.Invite(ctx, e.owner, e.ws.ID, InvitationInput{Email: "new@example.com", Role: "viewer"})
	e.ok(err)
	e.hook(nowhere, "", "", "issue.created", "comment.created")
	must(e.CreateCalendarFeed(ctx, e.owner, e.p.ID))(t)

	label := must(e.CreateLabel(ctx, e.owner, e.ws.ID, LabelInput{Name: ptr("Çağrı ğüşiöç"), Color: ptr("teal")}))(t)
	number := must(e.CreateField(ctx, e.owner, e.p.ID, FieldInput{Name: ptr("Weight"), Type: ptr("number")}))(t)
	sprint := must(e.CreateSprint(ctx, e.owner, e.p.ID, SprintInput{Name: ptr("First")}))(t)
	release := must(e.CreateRelease(ctx, e.owner, e.p.ID, ReleaseInput{Name: ptr("1.0"), ReleaseDate: ptr(day(3))}))(t)
	must(e.SetTransitions(ctx, e.owner, e.p.ID, []TransitionInput{{ToStatusID: e.p.status("Done"), MinRole: "member"}, {ToStatusID: e.p.status("Todo")}}))(t)
	must(e.SetNotificationSettings(ctx, e.owner, NotificationSettingsInput{Email: ptr(true)}))(t)
	must(e.SetNotificationRule(ctx, e.owner, e.ws.ID, NotificationRuleInput{Enabled: true, ProjectIDs: []string{e.p.ID}}))(t)
	saved := must(e.CreateFilter(ctx, e.owner, e.ws.ID, FilterInput{Name: ptr("Mine"), Query: &map[string]string{"priority": "high"}, IsShared: ptr(true)}))(t)
	must(e.CreateStandard(ctx, e.owner, e.ws.ID, WorkspaceStandardInput{TypeName: ptr("Incident"), StandardInput: StandardInput{Body: ptr("## Cause\n")}}))(t)

	odd := "Tabs\there, \"quotes\", back\\slash, <b>&amp;</b>, a NUL \x00, \u2028 and 日本語 🎉 ? {bytewise} $1"
	first := e.issue("Searchable čaj "+odd, IssueInput{Description: ptr(odd), Estimate: ptr(2.5), LabelIDs: &[]string{label.ID}, SprintID: &sprint.ID,
		ReleaseIDs: &[]string{release.ID}, AssigneeID: &person.ID, Fields: map[string]any{number.ID: 0.1}, DueDate: ptr(day(-1)), Priority: ptr("high")})
	second := e.issue("Second", IssueInput{Estimate: ptr(3.0), Fields: map[string]any{number.ID: 12345678901.0}})
	// The parent is the youngest row.
	epic := e.issue("Epic", IssueInput{TypeID: ptr(e.p.kind("Epic"))})
	must(e.UpdateIssue(ctx, e.owner, first.ID, IssueInput{ParentID: &epic.ID}))(t)
	must(e.LinkIssue(ctx, e.owner, first.ID, "blocks", second.ID))(t)
	must(e.AddIssueURL(ctx, e.owner, first.ID, IssueURLInput{URL: "https://example.com/pull/1", Kind: "pull_request"}))(t)
	must(e.AddTime(ctx, e.owner, first.ID, TimeInput{Seconds: ptr(int64(90)), StartedAt: ptr(store.Now() - 100_000)}))(t)
	must(e.StartTimer(ctx, tina, second.ID, ""))(t)
	must(e.StartSprint(ctx, e.owner, sprint.ID, ptr(day(0)), ptr(day(14))))(t)
	question := must(e.AddComment(ctx, tina, first.ID, "", "A question about "+image(e.upload(tina, "picture")), ""))(t)
	must(e.AddComment(ctx, e.owner, first.ID, "", "An answer", question.ID))(t)
	must(e.AddComment(ctx, bot, first.ID, "", "From the agent", ""))(t)
	e.call(bot, "get_task", false, func(ctx context.Context) error { return skip(e.Issue(ctx, bot, first.ID)) })
	e.ok(e.FlushCalls(ctx))
	// More rows than fit in one statement.
	for i := range 130 {
		e.sql(`INSERT INTO labels (id, workspace_id, name) VALUES (?, ?, ?)`, store.NewID(), e.ws.ID, "Label "+string(rune('一'+i)))
	}

	space := e.space(e.p.ID)
	tpl := must(e.CreateTemplate(ctx, e.owner, e.ws.ID, TemplateInput{Name: ptr("Report"), Body: ptr("## Result\n")}))(t)
	child := must(e.CreatePage(ctx, e.owner, space, NewPageInput{Title: "Child", TemplateID: &tpl.ID}))(t)
	must(e.CreatePage(ctx, e.owner, space, NewPageInput{Title: "Report", Kind: ptr("html"), Body: ptr("<h1>Report</h1>")}))(t)
	parent := must(e.CreatePage(ctx, e.owner, space, NewPageInput{Title: "Parent", Body: ptr("See /pages/" + child.ID + " and " + first.Key)}))(t)
	must(e.MovePage(ctx, e.owner, child.ID, MovePageInput{ParentID: &parent.ID}))(t)
	must(e.UpdatePage(ctx, e.owner, child.ID, PageInput{Body: ptr("## Result\nDone\n"), Note: ptr("Result"), LabelIDs: &[]string{label.ID}}))(t)
	e.ok(e.LinkPageIssue(ctx, e.owner, parent.ID, first.ID))
	// Each of the two points to the other, so no order of the rows satisfies both.
	e.sql("UPDATE pages SET replaced_by = ? WHERE id = ?", child.ID, parent.ID)
	e.ok(e.DeleteIssue(ctx, e.owner, second.ID, false))
	other := e.project("Other", "OTHER")
	must(e.TransferIssue(ctx, e.owner, e.issue("Leaves", IssueInput{}).ID, TransferInput{ProjectID: other.ID}))(t)
	must(e.UpdateProject(ctx, e.owner, other.ID, ProjectInput{Key: ptr("STAR")}))(t)

	now := store.Now()
	account, repo, link, gitIssue, change, run := store.NewID(), store.NewID(), store.NewID(), store.NewID(), store.NewID(), store.NewID()
	runner, job, jobInput, gitAction, worktreeAction := store.NewID(), store.NewID(), store.NewID(), store.NewID(), store.NewID()
	oauthKey := store.NewID()
	e.sql(`INSERT INTO api_keys (id, user_id, kind, name, prefix, key_hash, scopes, limited, own_names, created_at) VALUES (?, ?, 'browser', 'Mac', 'oauth', 'oauth-no-key-hash', 'read,write', FALSE, FALSE, ?)`, oauthKey, bot.UserID, now)
	teamRoot, teamChild, talk, brainCore, brainNote := store.NewID(), store.NewID(), store.NewID(), store.NewID(), store.NewID()
	errSource, issueTpl, questionRow, reportID := store.NewID(), store.NewID(), store.NewID(), store.NewID()
	importConn, importRun := store.NewID(), store.NewID()
	// This row comes before that of the agent that it belongs to.
	e.sql(`INSERT INTO users (id, kind, owner_id, program_of, name, created_at, updated_at) VALUES ('0tool', 'agent', ?, ?, 'Tool', 1, 1)`, e.owner.UserID, bot.UserID)
	convA, convB := orderedPair("0tool", bot.UserID)
	for _, x := range []struct {
		table, columns string
		values         []any
	}{
		{"identities", "id, user_id, provider, subject, email, created_at", []any{store.NewID(), person.ID, "github", "42", "tina@example.com", now}},
		{"oidc_identities", "id, user_id, issuer, subject, email, created_at", []any{store.NewID(), person.ID, "https://id.example.com", "42", "tina@example.com", now}},
		{"password_resets", "token_hash, user_id, expires_at", []any{"a", person.ID, now}},
		{"email_verifications", "token_hash, user_id, email, expires_at", []any{"b", person.ID, "t@example.com", now}},
		{"recovery_codes", "id, user_id, code_hash", []any{store.NewID(), person.ID, "c"}},
		{"page_links", "from_page_id, to_page_id", []any{child.ID, parent.ID}},
		{"jobs", "id, kind, payload, run_at, created_at", []any{store.NewID(), "none", "{}", now, now}},
		{"notification_mails", "user_id, subject_id, mail_at", []any{person.ID, first.ID, now}},
		{"settings", "key, value", []any{"site_name", "Kura"}},
		{"handovers", "id, issue_id, author_id, done, watch_out, created_at", []any{store.NewID(), first.ID, bot.UserID, odd, "The clock", now}},
		{"questions", "id, issue_id, asked_by, body, options, created_at", []any{questionRow, first.ID, bot.UserID, "Which one?", `["Red","Blue"]`, now}},
		{"agent_runs", "id, issue_id, agent_id, program, started_at, line", []any{run, first.ID, bot.UserID, "Tool", now, odd}},
		{"agent_programs", "agent_id, program, label, user_id, created_at", []any{bot.UserID, "tool", "Tool", "0tool", now}},
		{"reminders", "id, user_id, issue_id, note, remind_at, created_at", []any{store.NewID(), e.owner.UserID, first.ID, odd, now, now}},
		{"issue_templates", "id, project_id, name, name_key, title, description, rank, created_at, updated_at", []any{issueTpl, e.p.ID, "Bug report", "bug report", "Bug", odd, "a", now, now}},
		{"visits", "user_id, workspace_id, active_at, away_from", []any{e.owner.UserID, e.ws.ID, now, now}},
		{"pinned_filters", "user_id, filter_id, rank, created_at", []any{e.owner.UserID, saved.ID, "a", now}},
		{"system_notices", "id, user_id, kind, details, created_at", []any{store.NewID(), e.owner.UserID, noticeBackupGood, `{"place":"disk"}`, now}},
		{"git_accounts", "id, workspace_id, kind, external_id, name, secret, state_at, created_at", []any{account, e.ws.ID, "token", 1, "nova-works", "sealed", now, now}},
		{"git_repos", "id, workspace_id, account_id, external_id, name, default_branch, next_read_at, created_at", []any{repo, e.ws.ID, account, 2, "nova-works/rocket", "main", now, now}},
		{"git_repo_names", "workspace_id, name, repo_id", []any{e.ws.ID, "nova-works/old", repo}},
		{"agent_outside_branches", "repo_id, branch, created_at", []any{repo, "kura/nova-1", now}},
		{"project_repos", "id, project_id, repo_id, enabled_at, merged_status_id, created_at", []any{link, e.p.ID, repo, now, "deleted", now}},
		{"project_repo_addresses", "id, project_id, address, created_by, created_at", []any{store.NewID(), e.p.ID, "gitlab.example.com/nova-works/rocket", e.owner.UserID, now}},
		{"git_people", "repo_id, external_id, login, writes, checked_at", []any{repo, 5, "ada", true, now}},
		{"git_issues", "id, project_repo_id, external_id, number, url, place, issue_id, title, body, author, outside, state, changed_at, created_at", []any{gitIssue, link, 6, 7, "https://github.com/nova-works/rocket/issues/7", "taken", first.ID, odd, odd, "ada", false, "open", now, now}},
		{"git_comments", "id, git_issue_id, external_id, url, place, waiting_body, author, outside, changed_at, created_at", []any{store.NewID(), gitIssue, 8, "https://github.com/nova-works/rocket/issues/7#issuecomment-8", "waiting", odd, "visitor", true, now, now}},
		{"git_releases", "id, project_repo_id, release_id, external_id, tag, notes, url, changed_at, created_at", []any{store.NewID(), link, release.ID, 3, "v1.0.0", odd, "https://github.com/nova-works/rocket", now, now}},
		{"git_changes", "id, repo_id, number, title, url, state, changed_at, created_at", []any{change, repo, 4, odd, "https://github.com/nova-works/rocket/pull/4", "merged", now, now}},
		{"git_change_issues", "change_id, issue_id, found_in, created_at", []any{change, first.ID, "title", now}},
		{"release_changes", "release_id, change_id", []any{release.ID, change}},
		{"unreleased_changes", "project_repo_id, change_id", []any{link, change}},
		{"runners", "id, user_id, name, token_hash, instance, old_instances, poll_seq, version, platform, programs, max_jobs, created_at, last_seen_at", []any{runner, e.owner.UserID, "Box", "runner-hash", "inst-1", `["inst-0"]`, 3, "2.1.0", "darwin/arm64", `{"codex":{"version":"1.0","signed_in":true,"detail":""}}`, 4, now, now}},
		{"runner_codes", "code_hash, user_id, expires_at", []any{"code-hash", e.owner.UserID, now + 60_000}},
		{"agent_setups", "agent_id, runner_id, program, model, effort, instructions, wakes, works_for, at_once, max_minutes, git_name, git_email, enabled", []any{bot.UserID, runner, "codex", "gpt-5", "high", odd, `{"assigned":true,"answered":true,"comment":true,"mentioned":true,"ci":true}`, "owner", 2, 120, "Bot", "bot@example.com", true}},
		{"agent_jobs", "id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, created_at", []any{job, bot.UserID, first.ID, e.p.ID, runner, "codex", "assigned", "queued", 0, odd, now}},
		{"agent_job_inputs", "id, job_id, kind, body, created_at, sent_at", []any{jobInput, job, "message", odd, now, now}},
		{"agent_job_steps", "job_id, seq, attempt, kind, title, body, at, ms", []any{job, 0, 1, "tool", "Read", odd, now, 12}},
		{"agent_sessions", "agent_id, issue_id, program, runner_id, session, updated_at, outside", []any{bot.UserID, first.ID, "codex", runner, "sess-1", now, true}},
		{"agent_job_pushes", "issue_id, repo_id, pr_number, head_sha, agent_id, job_id, created_at", []any{first.ID, repo, 4, "abc1234", bot.UserID, job, now}},
		{"agent_pr_events", "issue_id, repo_id, pr_number, head_sha, kind, event_key, job_id, created_at", []any{first.ID, repo, 4, "abc1234", "ci", "suite-1", job, now}},
		{"agent_merge_wakes", "repo_id, pr_number, head_sha, issue_id, job_id, attempts, refused_reason, refused_at, created_at, updated_at", []any{repo, 4, "abc1234", first.ID, job, 1, "", nil, now, now}},
		{"agent_job_usage", "job_id, attempt, model, helper, input, cache_write, cache_read, output, updated_at", []any{job, 1, "gpt-5", false, 100, 20, 50, 30, now}},
		{"team_nodes", "id, project_id, team_of, role, agent_id, parent_id, position, program, model, effort, instructions, added_by, created_at, updated_at", []any{teamRoot, e.p.ID, e.owner.UserID, "Lead", bot.UserID, nil, 0, "codex", "gpt-5", "high", odd, e.owner.UserID, now, now}},
		{"team_nodes", "id, project_id, team_of, role, agent_id, parent_id, position, program, model, effort, instructions, added_by, created_at, updated_at", []any{teamChild, e.p.ID, e.owner.UserID, "Helper", "0tool", teamRoot, 1, "opencode", nil, nil, nil, e.owner.UserID, now, now}},
		{"project_talks", "id, project_id, agent_id, session, runner_id, program, created_at, updated_at", []any{talk, e.p.ID, bot.UserID, "talk-sess-1", runner, "codex", now, now}},
		{"agent_proposals", "id, project_id, proposed_by, role, program, model, effort, instructions, reason, state, decided_by, decided_at, node_id, agent_id, created_at", []any{store.NewID(), e.p.ID, bot.UserID, "QA", "codex", "gpt-5", "medium", odd, "Testing", "open", nil, nil, teamRoot, nil, now}},
		{"planned_work", "id, project_id, template_id, title, description, agent_id, created_by, time_zone, run_time, recurrence, recurrence_day, next_run_date, next_run_at, last_issue_id, last_run_at, last_skipped_at, enabled, created_at, updated_at", []any{store.NewID(), e.p.ID, issueTpl, "Daily check", odd, bot.UserID, e.owner.UserID, "UTC", "09:00", "1d", 0, day(1), now + 86_400_000, first.ID, now, nil, true, now, now}},
		{"automation_rules", "id, project_id, name, enabled, trigger_on, trigger_spec, condition_spec, actions_spec, after_rules, max_per_hour, runs_as, key_id, created_by, off_reason, failures, next_run_at, next_run_date, recurrence_day, scan_from, last_run_at, revision, created_at, updated_at",
			[]any{"rule", e.p.ID, "Rule " + odd, true, "schedule", `{"on":"schedule","every":"1m"}`, `{"priority":"high"}`, `[{"do":"comment","text":"Hello"}]`, true, 60, bot.UserID, nil, e.owner.UserID, "Why", 2, now, day(1), 31, day(0), now, 3, now, now}},
		{"automation_runs", "id, rule_id, project_id, issue_id, cause, depth, state, attempts, run_at, reason, steps, created_at, finished_at", []any{"run", "rule", e.p.ID, first.ID, `{"on":"schedule"}`, 2, "done", 1, now, odd, `[]`, now, now}},
		{"agent_review_wakes", "issue_id, project_id, reviewer_id, rule_run_id, created_at, updated_at", []any{first.ID, e.p.ID, bot.UserID, "run", now, now}},
		{"automation_starts", "run_id, rule_id, issue_id, depth, counted, started_at", []any{"run", "rule", first.ID, 2, true, now}},
		{"brain_pages", "id, agent_id, project_id, kind, title, body, revision, created_by, updated_by, created_at, updated_at, deleted_at", []any{brainCore, bot.UserID, e.p.ID, "core", "Core", odd, 2, e.owner.UserID, bot.UserID, now, now, nil}},
		{"brain_pages", "id, agent_id, project_id, kind, title, body, revision, created_by, updated_by, created_at, updated_at, deleted_at", []any{brainNote, bot.UserID, nil, "note", "Note", odd, 1, bot.UserID, bot.UserID, now, now, nil}},
		{"brain_pins", "id, agent_id, project_id, rule, pinned_by, created_at", []any{store.NewID(), bot.UserID, e.p.ID, odd, e.owner.UserID, now}},
		{"brain_changes", "id, agent_id, project_id, job_id, issue_id, page_id, target, action, status, title, reason, before_title, before_body, after_title, after_body, before_revision, after_revision, author_id, decided_by, decided_at, created_at", []any{store.NewID(), bot.UserID, e.p.ID, job, first.ID, brainCore, "core", "core", "applied", "Core", "Learned", "Core", "old", "Core", odd, 1, 2, bot.UserID, e.owner.UserID, now, now}},
		{"issue_reviews", "id, issue_id, reviewer_id, author_id, job_id, head_sha, verdict, findings, comment_id, created_at", []any{store.NewID(), first.ID, e.owner.UserID, bot.UserID, job, "abc1234", "changes", `[{"where":"a.go:1","problem":"nil check"}]`, question.ID, now}},
		{"error_sources", "id, project_id, name, token_hash, token_prefix, enabled, max_per_hour, dropped_count, dropped_since, created_by, created_at, last_used_at", []any{errSource, e.p.ID, "Prod", "err-token-hash", "kura_err_abcd", true, 10, 2, now, e.owner.UserID, now, now}},
		{"error_issues", "issue_id, project_id, source_id, fingerprint, level, count, first_at, last_at, version", []any{first.ID, e.p.ID, errSource, "fp:deadbeef", "error", 3, now - 1000, now, "2.5.6"}},
		{"agent_mcp_servers", "id, owner_id, name, url, key_sealed, enabled, builtin, created_at, updated_at", []any{store.NewID(), e.owner.UserID, "docs", "https://example.com/mcp", "sealed-mcp-key", true, nil, now, now}},
		{"runner_program_states", "runner_id, program, signed_out, signed_out_at, signed_out_notified_at, signed_out_hits, signed_out_until, limit_until, limit_hits, limit_detail, updated_at", []any{runner, "codex", false, nil, nil, 0, nil, now + 60_000, 1, "rate limit", now}},
		{"agent_pulls", "repo_id, pr_number, issue_id, job_id, branch, opened_by_kura, node_id, head_sha, head_seen_at, ready_tried_head, merge_claimed_head, merge_claimed_at, merge_refused_head, merge_refused_reason, merged_by_rule, closed_noticed_at, created_at", []any{repo, 4, first.ID, job, "kura/NOVA-1", true, "PR_node_1", "abc1234", now, "", "", nil, "", "", "", nil, now}},
		{"agent_pull_outside_titles", "repo_id, pr_number", []any{repo, 4}},
		{"agent_pull_merges", "repo_id, pr_number, merge_method, merge_commit_sha, merged_head_sha", []any{repo, 4, "squash", "def5678", "abc1234"}},
		{"agent_builds", "id, job_id, issue_id, project_id, runner_id, command, state, sort_order, queued_at, started_at, ended_at, exit_code", []any{store.NewID(), job, first.ID, e.p.ID, runner, "go test ./...", "done", 0, now - 2000, now - 1500, now, 0}},
		{"project_env", "project_id, name, value, updated_by, updated_at", []any{e.p.ID, "APP_ENV", "test", e.owner.UserID, now}},
		{"project_leak_allows", "id, project_id, pattern, created_by, created_at", []any{store.NewID(), e.p.ID, "testdata/fake_key.txt", e.owner.UserID, now}},
		{"runner_worktree_actions", "id, runner_id, issue_key, branch, commits, action, state, detail, requested_by, created_at, updated_at", []any{worktreeAction, runner, first.Key, "kura/NOVA-1", 2, "push", "queued", "", e.owner.UserID, now, now}},
		{"runner_git_actions", "id, runner_id, repo_id, project_id, issue_id, agent_id, pr_number, kind, branch, target_branch, expected_head, target_sha, state, not_before, created_at, updated_at", []any{gitAction, runner, repo, e.p.ID, first.ID, bot.UserID, 4, "follow", "kura/NOVA-1", "main", "abc1234", "def5678", "queued", now, now, now}},
		{"runner_git_action_holds", "action_id, held_at", []any{gitAction, now}},
		{"runner_git_action_relays", "action_id", []any{gitAction}},
		{"runner_worktree_action_relays", "action_id", []any{worktreeAction}},
		{"work_paths", "id, project_id, repo_id, source_kind, source_id, path, updated_at", []any{store.NewID(), e.p.ID, repo, "job", job, "internal/service/backup.go", now}},
		{"work_path_notices", "project_id, later_job_id, other_job_id, paths_hash, created_at", []any{e.p.ID, job, job, "hash-1", now}},
		{"runner_model_limits", "runner_id, program, model, limit_until, limit_hits, limit_detail, updated_at", []any{runner, "codex", "gpt-5", now + 60_000, 1, "rate limit", now}},
		{"agent_limit_notices", "owner_id, kind, scope_id, notified_for, notified_at", []any{e.owner.UserID, "day_limit", bot.UserID, now + 86_400_000, now}},
		{"oauth_codes", "code_hash, user_id, workspace_id, scopes, client_id, client_name, client_program, redirect_uri, code_challenge, computer, expires_at, used_at, api_key_id, created_at", []any{"oauth-code-hash", e.owner.UserID, e.ws.ID, "read,write", "kura_oc_test", "Claude Code", "claude code", "http://127.0.0.1:8080/cb", strings.Repeat("a", 43), "Mac", now + 300_000, nil, oauthKey, now}},
		{"oauth_tokens", "token_hash, api_key_id, kind, client_id, expires_at, replaced_at, created_at", []any{"oauth-tok-hash", oauthKey, "refresh", "kura_oc_test", now + 60_000, nil, now}},
		{"talk_waiters", "id, talk_id, project_id, issue_id, asker_agent_id, asked_agent_id, target_job_id, question_input_id, comment_id, state, reason, created_at, closed_at, deadline_at, notice_sent_at", []any{store.NewID(), talk, e.p.ID, first.ID, bot.UserID, "0tool", job, nil, question.ID, "waiting", "", now, nil, now + 900_000, nil}},
		{"undelivered_agent_message_notices", "input_id, issue_id, old_agent_id, new_agent_id, sender_id, from_issue_id, from_issue, reason, created_at, delivered_at", []any{jobInput, first.ID, bot.UserID, nil, bot.UserID, first.ID, first.Key, "unassigned", now, nil}},
		{"talk_questions", "question_id, talk_id, project_id, issue_id, created_at", []any{questionRow, talk, e.p.ID, first.ID, now}},
		{"question_texts", "id, question_id, author_id, body, created_at", []any{store.NewID(), questionRow, e.owner.UserID, odd, now}},
		{"question_receivers", "question_id, user_id, position, seen_at, seen_by, answer, answered_by, answered_at, comment_id", []any{questionRow, e.owner.UserID, 0, now, e.owner.UserID, odd, e.owner.UserID, now, question.ID}},
		{"mailbox_items", "user_id, item, session, held_until, woken_at, tries, last_tried_at, tried_sessions, opened_at", []any{e.owner.UserID, questionRow + ":1", "sess-1", now + 60_000, now, 2, now, `["` + oauthKey + `\nsess-1"]`, now}},
		{"wake_keys", "id, connection_id, prefix, key_hash, last_used_at, created_at", []any{store.NewID(), oauthKey, "kura_wk_ab", "wake-hash", now, now}},
		{"wake_sessions", "connection_id, session_id, repo, last_active_at, last_polled_at", []any{oauthKey, "sess-1", "nova-works/rocket", now, now}},
		{"wake_conversation_sessions", "owner_id, question_id, issue_id, connection_id, session_id, updated_at", []any{e.owner.UserID, questionRow, nil, oauthKey, "sess-1", now}},
		{"wake_issue_holders", "issue_id, owner_id, connection_id, session_id, updated_at", []any{first.ID, e.owner.UserID, oauthKey, "sess-1", now}},
		{"file_tickets", "token_hash, kind, key_id, expires_at, file_id, workspace_id, project_id", []any{"file-ticket-hash", ticketDownload, oauthKey, now + 60_000, "file-1", e.ws.ID, e.p.ID}},
		{"release_news_seen", "user_id, version, seen_at", []any{e.owner.UserID, "2.4.2", now}},
		{"release_news_told", "scope_kind, scope_id, version, told_at", []any{newsScopeKey, oauthKey, "2.4.2", now}},
		{"agent_conversations", "issue_id, agent_a, agent_b, project_id, last_comment_id, last_from_id, last_to_id, last_at, waits_since", []any{first.ID, convA, convB, e.p.ID, question.ID, bot.UserID, "0tool", now, now}},
		{"project_lead_watch", "project_id, enabled, updated_at", []any{e.p.ID, false, now}},
		{"lead_waiting_wakes", "project_id, leader_agent_id, last_woken_at, job_id", []any{e.p.ID, bot.UserID, now, job}},
		{"lead_waiting_named", "project_id, leader_agent_id, issue_id, named_at", []any{e.p.ID, bot.UserID, first.ID, now}},
		{"lead_stuck_events", "id, project_id, issue_id, leader_agent_id, stuck_agent_id, cause, cause_key, cause_job_id, cause_kind, detail, woken_at, job_id, passed_on_at, escalated_at, resolved_at, created_at", []any{store.NewID(), e.p.ID, first.ID, bot.UserID, bot.UserID, "job_failed", "job:" + job, job, "failed", odd, now, job, nil, nil, nil, now}},
		{"lead_no_next_events", "id, project_id, issue_id, outside, missing, since_at, found_at, resolved_at, status_id, status_name, assignee_id, assignee_kind, step_agent_id, step_kind, seen_rounds, leader_agent_id, woken_at, job_id, escalated_at, last_job_id, last_job_state, last_job_reason, pr_repo_id, pr_number, pr_head_sha, pr_build_state, review_verdict, merge_wake_json, review_wake_json", []any{store.NewID(), e.p.ID, first.ID, false, "in review, no review job", now - 1_800_000, now, nil, e.p.status("In Review"), "In Review", bot.UserID, "agent", bot.UserID, "merge", 1, bot.UserID, now, job, nil, job, "done", "assigned", repo, 4, "abc1234", "passed", "ok", `{"repo_id":"` + repo + `","pr_number":4,"head_sha":"abc1234","attempts":1,"auto_tries":0,"created_at":1,"updated_at":1}`, ""}},
		{"lead_team_idle_agents", "project_id, team_of, agent_id, idle_since", []any{e.p.ID, e.owner.UserID, bot.UserID, now}},
		{"lead_team_idle_state", "project_id, team_of, leader_agent_id, episode_at, woken_at, last_woken_at, last_blocker_id, last_blocker_key, top_blocker_id, top_blocker_key, job_id, input_id, escalated_at, summary, hold_reason, hold_until, hold_by, hold_at, updated_at", []any{e.p.ID, e.owner.UserID, bot.UserID, now, now, now, first.ID, first.Key, first.ID, first.Key, job, "inp-idle", nil, odd, odd, now + 60_000, bot.UserID, now, now}},
		{"default_branch_red_alerts", "project_id, repo_id, branch, commit_sha, state, failed_checks, leader_agent_id, job_id, input_id, woken_at, resolved_at, created_at, updated_at", []any{e.p.ID, repo, "main", "abc1234", "woken", `[{"name":"test","url":"https://github.com/nova-works/rocket/commit/abc1234"}]`, bot.UserID, job, "inp-1", now, nil, now, now}},
		{"project_release_settings", "project_id, who, wait_minutes, updated_at", []any{e.p.ID, "top_agent", 15, now}},
		{"project_public_release_notes", "project_id, enabled, updated_at", []any{e.p.ID, true, now}},
		{"space_public_wiki", "space_id, enabled, updated_at", []any{space, true, now}},
		{"page_public", "page_id, with_children, updated_at", []any{child.ID, true, now}},
		{"release_ready_state", "release_id, project_id, dirty, is_ready, ready_seq, woken_seq, updated_at", []any{release.ID, e.p.ID, false, true, 1, 1, now}},
		{"release_ready_wakes", "id, release_id, project_id, job_id, woken_at", []any{store.NewID(), release.ID, e.p.ID, job, now}},
		{"release_stalls", "id, project_id, release_id, kind, open_issues_json, since_at, found_at, leader_agent_id, woken_at, job_id, ready_wake_id, escalated_at, resolved_at", []any{store.NewID(), e.p.ID, release.ID, releaseStallBlockedOpen, `[{"key":"NOVA-1","blockers":[{"key":"NOVA-2","project_id":"` + e.p.ID + `"}]}]`, now - 1_800_000, now, bot.UserID, now, job, nil, nil, nil}},
		{"release_tags", "release_id, project_id, repo_id, tag_name, commit_sha, default_branch, state, requested_by, requested_at, tag_at, claim_id, claimed_at, ended_by, ended_at, end_reason, end_note, tag_object_sha, tagged_at, lead_notice, lead_notice_at, ref_attempted, runs_checked_at, runs_settled, updated_at", []any{release.ID, e.p.ID, repo, "v1.0.0", "abc1234", "main", "announced", bot.UserID, now, now + 900_000, nil, nil, nil, nil, "", "", "", nil, "", nil, false, nil, false, now}},
		{"release_tag_waits", "release_id, project_id, repo_id, tag_name, commit_sha, default_branch, requested_by, requested_at, updated_at", []any{release.ID, e.p.ID, repo, "v1.0.0", "abc1234", "main", bot.UserID, now, now}},
		{"release_tag_failures", "release_id, run_id, workflow_id, project_id, repo_id, tag_name, commit_sha, run_url, failed_jobs, woken_at, job_id, needs_you, created_at", []any{release.ID, 42, 1, e.p.ID, repo, "v1.0.0", "abc1234", "https://github.com/nova-works/rocket/actions/runs/42", `["publish"]`, now, job, false, now}},
		{"short_links", "code, path, created_by, created_at", []any{"Ab12Cd3", "/i/" + first.ID, e.owner.UserID, now}},
		{"reports", "id, sender_id, owner_id, workspace_id, issue_id, number, kind, title, decline_kind, decline_reason, declined_at, declined_by, created_at, updated_at", []any{reportID, e.owner.UserID, e.owner.UserID, e.ws.ID, first.ID, 1, "broken", odd, "declined", "Out of scope", now, bot.UserID, now, now}},
		{"report_notices", "id, report_id, kind, ref_key, created_at", []any{store.NewID(), reportID, noticeReportDeclined, "1", now}},
		{"import_connections", "id, workspace_id, kind, address, account, token, token_expires_at, token_version, created_by, created_at, updated_at", []any{importConn, e.ws.ID, "test_source", "https://source.example.com", "importer@example.com", "sealed", now + 86_400_000, 1, e.owner.UserID, now, now}},
		{"imports", "id, workspace_id, connection_id, project_id, source, source_site, source_key, source_name, target_key, mode, state, mapping, place, counts, note_counts, progress_at, stop_reason, outside, started_by, started_key_id, started_via, token_version, created_at, updated_at", []any{importRun, e.ws.ID, importConn, e.p.ID, "test_source", "https://source.example.com", "SRC", "Source", e.p.Key, ImportModeImport, ImportStateStopped, "{}", `{"cursor":"1"}`, `{"issues":{"done":1,"total":2}}`, `{"note":1}`, now, ImportStopUser, true, e.owner.UserID, nil, "web", nil, now, now}},
		{"import_records", "id, project_id, source, site, kind, external_id, local_id, state, data, created_at, updated_at", []any{store.NewID(), e.p.ID, "test_source", "https://source.example.com", "issue", "SRC-1", first.ID, ImportRecordDone, `{"note":"ok"}`, now, now}},
		{"import_notes", "id, import_id, reason, external_id, detail, data, created_at", []any{store.NewID(), importRun, "skipped", "SRC-2", odd, `{"k":"v"}`, now}},
	} {
		if x.table == "team_nodes" || x.table == "brain_pages" || e.count(`SELECT COUNT(*) FROM `+x.table) == 0 {
			e.ok(e.DB.Q().Insert(ctx, x.table, x.columns, x.values...))
		}
	}
	e.sql(`INSERT INTO automation_events (event_id, rule_id, rule_name) SELECT id, 'rule', 'Rule' FROM events WHERE issue_id = ? ORDER BY id LIMIT 1`, first.ID)
	// These tables are older than the ones they point at.
	e.sql(`UPDATE issue_urls SET change_id = ? WHERE issue_id = ?`, change, first.ID)
	e.sql(`UPDATE issues SET repo_id = ?, created_by_job_id = ? WHERE id = ?`, repo, job, first.ID)
	e.sql(`UPDATE agent_jobs SET talk_id = ?, repo_id = ? WHERE id = ?`, talk, repo, job)
	e.sql(`UPDATE questions SET asked_talk = ? WHERE id = ?`, talk, questionRow)
}

// tables returns the rows of each table, sorted.
func tables(t *testing.T, db *store.DB) map[string][]string {
	t.Helper()
	var raw bytes.Buffer
	if err := db.Dump(t.Context(), &raw); err != nil {
		t.Fatal(err)
	}
	out, name := map[string][]string{}, ""
	for line := range strings.Lines(raw.String()) {
		var head struct{ Table string }
		if json.Unmarshal([]byte(line), &head) == nil {
			name = head.Table
			out[name] = []string{line}
			continue
		}
		out[name] = append(out[name], line)
	}
	for _, rows := range out {
		slices.Sort(rows[1:])
	}
	return out
}

func compare(t *testing.T, got, want map[string][]string) {
	t.Helper()
	if len(got) != len(want) {
		t.Errorf("%d tables instead of %d", len(got), len(want))
	}
	for name, rows := range want {
		if slices.Equal(got[name], rows) {
			continue
		}
		t.Errorf("%s: %d rows instead of %d", name, len(got[name])-1, len(rows)-1)
		for i, row := range rows {
			if i < len(got[name]) && got[name][i] != row {
				t.Errorf(" got %s want %s", got[name][i], row)
				break
			}
		}
	}
}

func others() []store.Dialect { return []store.Dialect{store.SQLite, store.Postgres} }

func TestDumpAndLoad(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		e.fill()
		want := tables(t, e.DB)
		for name, rows := range want {
			if len(rows) == 1 {
				t.Errorf("the test has no rows of %s", name)
			}
		}
		for _, d := range others() {
			t.Run("to "+string(d), func(t *testing.T) {
				t.Parallel()
				db := storetest.Empty(t, d)
				if err := db.Migrate(ctx); err != nil {
					t.Fatal(err)
				}
				var raw bytes.Buffer
				e.ok(e.DB.Dump(ctx, &raw))
				half := raw.String()[:raw.Len()/2]
				then := func(*store.Q) error { return nil }
				// Broken input leaves nothing behind.
				if err := db.Load(ctx, strings.NewReader(half), then); err == nil {
					t.Fatal("half a dump was loaded")
				}
				if err := db.Load(ctx, strings.NewReader(`{"table":"users; DROP TABLE users","columns":["id"]}`), then); err == nil {
					t.Fatal("an unknown table was accepted")
				}
				if err := db.Load(ctx, strings.NewReader(`{"table":"users","columns":["id) VALUES (1)--"]}`), then); err == nil {
					t.Fatal("an unknown column was accepted")
				}
				// The chat that a question and a job refer to is missing.
				head := `{"table":"project_talks"`
				before, talks, ok := strings.Cut(raw.String(), head)
				if !ok {
					t.Fatal("the dump has no chats")
				}
				columns, rows, _ := strings.Cut(talks, "\n")
				_, rest, _ := strings.Cut(rows, "\n{")
				if err := db.Load(ctx, strings.NewReader(before+head+columns+"\n{"+rest), then); err == nil {
					t.Fatal("a dump that lacks a row was loaded")
				} else if !strings.Contains(err.Error(), "agent_jobs") && !strings.Contains(err.Error(), "questions") {
					t.Fatalf("missing reference error does not name the table: %v", err)
				}
				if n := len(tables(t, db)["users"]); n != 1 {
					t.Fatalf("%d users after a refused dump", n-1)
				}
				type fkConstraint struct {
					Tab         string `db:"tab"`
					Name        string `db:"name"`
					Deferrable  bool   `db:"condeferrable"`
					InitDefered bool   `db:"condeferred"`
				}
				var beforeFKs []fkConstraint
				if d == store.Postgres {
					if err := db.Q().Select(ctx, &beforeFKs, `SELECT t.relname AS tab, c.conname AS name, c.condeferrable, c.condeferred
						FROM pg_constraint c JOIN pg_class t ON t.oid = c.conrelid
						WHERE c.contype = 'f' AND c.connamespace = quote_ident(current_schema())::regnamespace
						ORDER BY 1, 2`); err != nil {
						t.Fatal(err)
					}
				}
				for range 2 { // The second one replaces the first.
					if err := db.Load(ctx, bytes.NewReader(raw.Bytes()), then); err != nil {
						t.Fatal(err)
					}
				}
				if d == store.Postgres {
					var afterFKs []fkConstraint
					if err := db.Q().Select(ctx, &afterFKs, `SELECT t.relname AS tab, c.conname AS name, c.condeferrable, c.condeferred
						FROM pg_constraint c JOIN pg_class t ON t.oid = c.conrelid
						WHERE c.contype = 'f' AND c.connamespace = quote_ident(current_schema())::regnamespace
						ORDER BY 1, 2`); err != nil {
						t.Fatal(err)
					}
					if !slices.Equal(afterFKs, beforeFKs) {
						t.Fatalf("foreign key deferrability changed after Load")
					}
				}
				compare(t, tables(t, db), want)

				// The loaded data is alive: search, numbers and changes work.
				s := newService(t, db)
				hits := must(s.Search(ctx, e.owner, e.ws.ID, SearchInput{Q: "searchable caj"}))(t)
				if len(hits) != 1 {
					t.Errorf("search finds %d issues", len(hits))
				}
				is := must(s.CreateIssue(ctx, e.owner, e.p.ID, IssueInput{Title: ptr("After")}))(t)
				if is.Key != "NOVA-5" {
					t.Errorf("the next issue is %s", is.Key)
				}
			})
		}
	})
}

func TestBackupAndRestore(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		e.fill()
		must(e.AddFile(ctx, e.owner, "NOVA-1", "", "notes.txt", strings.NewReader("attached")))(t)
		target := filepath.Join(t.TempDir(), "kura.tar.gz")
		done := must(e.Backup(ctx, target))(t)
		if done.Files != e.blobs() || done.Missing != 0 || done.Bytes == 0 {
			t.Errorf("the backup says %+v", done)
		}
		want := tables(t, e.DB)
		for _, d := range others() {
			t.Run("to "+string(d), func(t *testing.T) {
				t.Parallel()
				// A new installation has no tables, and one that was started once has.
				for _, started := range []bool{false, true} {
					db := storetest.Empty(t, d)
					if started {
						if err := db.Migrate(ctx); err != nil {
							t.Fatal(err)
						}
					}
					s := newService(t, db)
					cut := filepath.Join(t.TempDir(), "cut.tar.gz")
					raw := must(os.ReadFile(target))(t)
					if err := os.WriteFile(cut, raw[:len(raw)-20], 0o600); err != nil {
						t.Fatal(err)
					}
					if err := s.Restore(ctx, cut, false); err == nil {
						t.Fatal("a damaged backup was restored")
					}
					if err := s.Restore(ctx, target, false); err != nil {
						t.Fatal(err)
					}
					got := tables(t, db)
					for _, name := range []string{"jobs", "sessions", "oauth_codes", "oauth_tokens", "password_resets", "email_verifications", "notification_mails", "runner_codes", "wake_sessions", "wake_conversation_sessions", "wake_issue_holders", "file_tickets"} {
						if len(got[name]) != 1 {
							t.Errorf("%d rows of %s came back", len(got[name])-1, name)
						}
						delete(got, name)
					}
					rest := map[string][]string{}
					for name, rows := range want {
						if _, ok := got[name]; ok && name != "settings" && name != "webhook_deliveries" {
							rest[name] = rows
						}
					}
					delete(got, "settings")
					delete(got, "webhook_deliveries")
					compare(t, got, rest)
					o := &env{Service: s, t: t, owner: e.owner, ws: e.ws, p: e.p}
					if n := o.count(`SELECT COUNT(*) FROM webhook_deliveries WHERE state = 'pending'`); n != 0 {
						t.Errorf("%d deliveries would be sent again", n)
					}
					for _, f := range o.load("NOVA-1").Files {
						if got := o.read(e.owner, f.ID); got != "attached" && got != "picture" {
							t.Errorf("the file %s: %s", f.Name, got)
						}
					}
					if err := s.Restore(ctx, target, false); err == nil {
						t.Error("a backup replaced an installation in use")
					}
				}
			})
		}
	})
}

// With another key the secrets cannot be read, so what depends on them is off.
func TestRestoreWithOtherKey(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		e.fill()
		admin := e.makeAdmin()
		oidcSrv := newSignInServer(t, e.clock)
		e.HTTP = &http.Client{Transport: oidcSrv}
		must(e.SaveAuthProvider(ctx, admin, "google", AuthProviderInput{ClientID: "g-id", ClientSecret: "g-secret"}))(t)
		must(e.SaveAuthProvider(ctx, admin, "github", AuthProviderInput{ClientID: "gh-id", ClientSecret: "gh-secret"}))(t)
		must(e.SaveAuthProvider(ctx, admin, "oidc", AuthProviderInput{Issuer: testIssuer, ClientID: "o-id", ClientSecret: "o-secret", Name: "Team ID"}))(t)
		e.sql(`UPDATE two_factor SET confirmed_at = 1`)
		target := filepath.Join(t.TempDir(), "kura.tar.gz")
		must(e.Backup(ctx, target))(t)
		cfg := e.Cfg
		cfg.DataDir, cfg.SecretKey = t.TempDir(), bytes.Repeat([]byte{8}, 32)
		db := storetest.Empty(t, e.DB.Dialect)
		s := must(New(db, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), "test"))(t)
		s.HTTP = &http.Client{Transport: oidcSrv}
		if err := s.Restore(ctx, target, false); err != ErrOtherKey {
			t.Fatalf("got %v", err)
		}
		if v := must(db.Version(ctx))(t); v != "" {
			t.Errorf("the refused restore left version %s", v)
		}
		if err := s.Restore(ctx, target, true); err != nil {
			t.Fatal(err)
		}
		o := &env{Service: s, t: t}
		if n := o.count(`SELECT COUNT(*) FROM webhooks WHERE enabled`) + o.count(`SELECT COUNT(*) FROM two_factor`) + o.count(`SELECT COUNT(*) FROM import_connections WHERE token IS NOT NULL`); n != 0 {
			t.Errorf("%d webhooks, second factors and import tokens are still present", n)
		}
		if n := o.count(`SELECT COUNT(*) FROM settings WHERE key IN ('auth_google_secret', 'auth_github_secret', 'auth_oidc_secret')`); n != 0 {
			t.Errorf("%d provider secrets are still present", n)
		}
		providers := must(s.AuthProviders(ctx, admin))(t)
		wantIDs := []string{"g-id", "gh-id", "o-id"}
		for i, p := range providers {
			if p.Source != "db" || p.Configured || p.Enabled || p.HasSecret || p.ClientID != wantIDs[i] {
				t.Errorf("restored provider %s = %+v", p.Provider, p)
			}
		}
		if providers[2].Issuer != testIssuer || providers[2].Name != "Team ID" {
			t.Errorf("restored oidc metadata = %+v", providers[2])
		}
		for _, tc := range []struct {
			name string
			in   AuthProviderInput
		}{
			{"google", AuthProviderInput{ClientID: "g-id", ClientSecret: "g-secret-new"}},
			{"github", AuthProviderInput{ClientID: "gh-id", ClientSecret: "gh-secret-new"}},
			{"oidc", AuthProviderInput{Issuer: testIssuer, ClientID: "o-id", ClientSecret: "o-secret-new", Name: "Team ID"}},
		} {
			saved := must(s.SaveAuthProvider(ctx, admin, tc.name, tc.in))(t)
			if !saved.Configured || !saved.Enabled || !saved.HasSecret {
				t.Errorf("re-entered %s = %+v", tc.name, saved)
			}
		}
		must(o.login("tina@example.com", password, ""))(t)
	})
}

func TestPruneNightly(t *testing.T) {
	names := []string{"kura-nightly-2020-01-03.tar.gz", "kura-nightly-2020-01-01.tar.gz", "kura-nightly-2020-01-02.tar.gz",
		"kura-backup-2020-01-01-101010.tar.gz", "kura-nightly-mine.tar.gz", "notes.txt"}
	first, second := "kura-nightly-2020-01-01.tar.gz", "kura-nightly-2020-01-02.tar.gz"
	for _, x := range []struct {
		keep int
		good string
		want []string
	}{
		{2, "", []string{first}}, {3, "", nil}, {4, "", nil},
		// The last one without a fault stays, also when it is old.
		{1, second, []string{first}}, {1, first, []string{second}}, {1, "kura-nightly-2020-01-03.tar.gz", []string{first, second}},
	} {
		var gone []string
		err := pruneNightly(slices.Clone(names), x.keep, x.good, func(name string) error {
			gone = append(gone, name)
			return nil
		})
		if err != nil || !slices.Equal(gone, x.want) {
			t.Errorf("keeping %d and %q removed %v, want %v: %v", x.keep, x.good, gone, x.want, err)
		}
	}
}

func TestRestore221WithRunUsage(t *testing.T) {
	ctx := t.Context()
	oldDB := storetest.Empty(t, store.SQLite)
	if err := oldDB.MigrateTo(ctx, "0027_job_summary"); err != nil {
		t.Fatal(err)
	}
	oldSvc := newService(t, oldDB)
	_, token, err := oldSvc.Setup(ctx, SetupInput{Name: "Nora", Email: "nora@example.com", Password: password, Workspace: "Nova", Locale: "en"}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	actor := must(oldSvc.SessionActor(ctx, token, ""))(t)
	ws := must(oldSvc.Workspaces(ctx, actor))(t)[0]
	now := store.Now()
	// The service of today writes columns that this old database does not have yet.
	if err := oldDB.Q().Exec(ctx, `INSERT INTO projects (id, workspace_id, key, name, rank, created_at, updated_at) VALUES ('proj-1', ?, 'NOVA', 'Nova', 'a', ?, ?)`, ws.ID, now, now); err != nil {
		t.Fatal(err)
	}
	if err := oldDB.Q().Exec(ctx, `INSERT INTO statuses (id, project_id, name, slug, category, rank) VALUES ('st-1', 'proj-1', 'Todo', 'todo', 'todo', 'a')`); err != nil {
		t.Fatal(err)
	}
	if err := oldDB.Q().Exec(ctx, `INSERT INTO issue_types (id, project_id, name, level, rank) VALUES ('tp-1', 'proj-1', 'Task', 'standard', 'a')`); err != nil {
		t.Fatal(err)
	}
	if err := oldDB.Q().Exec(ctx, `INSERT INTO issues (id, project_id, number, title, status_id, type_id, rank, created_at, updated_at)
		VALUES ('issue-1', 'proj-1', 1, 'Legacy run', 'st-1', 'tp-1', 'a', ?, ?)`, now, now); err != nil {
		t.Fatal(err)
	}
	if err := oldDB.Q().Exec(ctx, `INSERT INTO agent_runs (id, issue_id, started_at) VALUES ('run-1', 'issue-1', ?)`, now); err != nil {
		t.Fatal(err)
	}
	if err := oldDB.Q().Exec(ctx, `INSERT INTO run_usage (run_id, session, model, helper, input, output, updated_at) VALUES ('run-1', 'hash', 'm', FALSE, 12, 34, ?)`, now); err != nil {
		t.Fatal(err)
	}
	if err := oldDB.Q().Exec(ctx, `INSERT INTO agent_jobs (id, issue_id, project_id, reason, state, created_at) VALUES ('job-1', 'issue-1', 'proj-1', 'assigned', 'done', ?)`, now); err != nil {
		t.Fatal(err)
	}
	if err := oldDB.Q().Exec(ctx, `INSERT INTO agent_job_usage (job_id, attempt, model, helper, input, output, updated_at) VALUES ('job-1', 1, 'm', FALSE, 56, 78, ?)`, now); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(t.TempDir(), "backup-221.tar.gz")
	if _, err := oldSvc.Backup(ctx, archive); err != nil {
		t.Fatal(err)
	}

	targetDB := storetest.Empty(t, store.SQLite)
	cfg := oldSvc.Cfg
	cfg.DataDir = t.TempDir()
	targetSvc, err := New(targetDB, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), "test")
	if err != nil {
		t.Fatal(err)
	}
	if err := targetSvc.Restore(ctx, archive, false); err != nil {
		t.Fatalf("restore 2.2.1 backup with run_usage failed: %v", err)
	}
	if err := targetDB.Q().Exec(ctx, `SELECT 1 FROM run_usage`); err == nil {
		t.Fatal("run_usage table still exists after restore")
	}
	var n int
	if err := targetDB.Q().Get(ctx, &n, `SELECT COUNT(*) FROM agent_job_usage WHERE job_id = 'job-1' AND output = 78`); err != nil || n != 1 {
		t.Fatalf("agent_job_usage row missing after restore: %d, %v", n, err)
	}
}
