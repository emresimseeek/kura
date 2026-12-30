package api

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/emresimseeek/kura/internal/config"
	"github.com/emresimseeek/kura/internal/github/githubtest"
	"github.com/emresimseeek/kura/internal/service"
	"github.com/emresimseeek/kura/internal/service/servicetest"
	"github.com/emresimseeek/kura/internal/store"
	"github.com/emresimseeek/kura/internal/store/storetest"
)

type outsideAPIEnv struct {
	w                  *world
	jobHeaders         map[string]string
	ownID, ownKey      string
	allowedPage        string
	ownFile            string
	foreignID          string
	foreignKey         string
	foreignPage        string
	foreignHTMLPage    string
	foreignWorkerRel   string
	foreignShortCode   string
	leadForeignComment string
	leadForeignTime    string
	otherProjID        string
	otherIssueID       string
	otherUserID        string
	otherProgID        string
	workerID           string
}

func outsideAPIWorld(t *testing.T) *outsideAPIEnv {
	t.Helper()
	ctx := t.Context()
	db := storetest.Empty(t, store.SQLite)
	must(0, db.Migrate(ctx))(t)
	cfg := config.Config{DataDir: t.TempDir(), BaseURL: "http://kura.test", MaxUploadBytes: 1 << 20,
		SecretKey: bytes.Repeat([]byte{7}, 32), AllowPrivateWebhooks: true}
	s := must(service.New(db, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), "test"))(t)
	fake := githubtest.New()
	s.HTTP = fake.Client()
	s.SetReady()
	w := &world{t: t, Server: New(s, fstest.MapFS{"index.html": {Data: []byte("app")}}), tokens: map[string]string{}}
	t.Cleanup(w.Shutdown)
	_ = servicetest.LocalHTTP

	_, token, err := s.Setup(ctx, service.SetupInput{Name: "Olga", Email: "olga@example.com", Password: password, Workspace: "Nova", Locale: "en"}, "192.0.2.1", "")
	w.tokens["Olga"] = must(token, err)(t)
	owner := must(s.SessionActor(ctx, token, "192.0.2.1"))(t)
	w.sql(`UPDATE users SET is_admin = TRUE WHERE id = ?`, owner.UserID)
	owner.IsAdmin = true
	w.owner = owner
	w.ws = must(s.Workspaces(ctx, owner))(t)[0].ID

	p := must(s.CreateProject(ctx, owner, w.ws, service.ProjectInput{
		Name:           ptr("Nova"),
		Key:            ptr("NOVA"),
		SprintsEnabled: ptr(true),
		AgentsRun:      ptr(true),
		AgentsRights:   ptr("full"),
		AgentsMerge:    ptr("top_agent"),
	}))(t)
	w.p = p.ID
	must(s.SetProjectMember(ctx, owner, p.ID, owner.UserID, "lead"))(t)
	must(s.UpdateProject(ctx, owner, p.ID, service.ProjectInput{AgentsReviewerID: ptr(owner.UserID)}))(t)
	must(s.SetSettings(ctx, owner, service.SettingsInput{ReportsProjectID: &p.ID}))(t)

	var space string
	for _, sp := range must(s.Spaces(ctx, owner, w.ws))(t) {
		if sp.ProjectID != nil && *sp.ProjectID == p.ID {
			space = sp.ID
		}
	}

	otherProj := must(s.CreateProject(ctx, owner, w.ws, service.ProjectInput{Name: ptr("OUTSIDE_CANARY_OTHER_PROJ"), Key: ptr("OTH")}))(t)
	otherIssue := must(s.CreateIssue(ctx, owner, otherProj.ID, service.IssueInput{Title: ptr("OUTSIDE_CANARY_OTHER_ISSUE"), Description: ptr("OUTSIDE_CANARY_OTHER_ISSUE_DESC")}))(t)

	otherUser := must(s.AddUser(ctx, "OUTSIDE_CANARY_PERSON", "canary.person@example.com", password, false))(t)
	w.sql(`INSERT INTO workspace_members (workspace_id, user_id, role, joined_at) VALUES (?, ?, 'member', 1)`, w.ws, otherUser.ID)
	must(s.SetProjectMember(ctx, owner, p.ID, otherUser.ID, "member"))(t)
	otherActor := service.Actor{UserID: otherUser.ID, Name: otherUser.Name, Kind: "human", Via: "web", SessionID: "other-sess"}
	otherProg := must(s.CreateAgent(ctx, otherActor, w.ws, "OUTSIDE_CANARY_OTHER_PROG"))(t)
	must(s.SetProjectMember(ctx, owner, p.ID, otherProg.User.ID, "member"))(t)

	lead := must(s.CreateAgent(ctx, owner, w.ws, "Lead"))(t)
	worker := must(s.CreateAgent(ctx, owner, w.ws, "Worker"))(t)
	must(s.SetProjectMember(ctx, owner, p.ID, lead.User.ID, "member"))(t)
	must(s.SetProjectMember(ctx, owner, p.ID, worker.User.ID, "member"))(t)
	workerActor := service.Actor{UserID: worker.User.ID, Name: worker.User.Name, Kind: "agent", Via: "api", Scopes: []string{service.ScopeRead, service.ScopeWrite}}

	pairCode := must(s.CreateRunnerCode(ctx, owner))(t)
	paired := must(s.PairRunner(ctx, service.PairRunnerInput{Code: pairCode.Code, Name: "Box", Platform: "darwin/arm64", Version: "2.1"}, "192.0.2.1"))(t)
	ra := must(s.RunnerActor(ctx, paired.Token, "192.0.2.1"))(t)
	for _, id := range []string{lead.User.ID, worker.User.ID} {
		must(s.SetAgentSetup(ctx, owner, id, service.AgentSetupInput{
			RunnerID: &paired.Runner.ID, Program: "codex", Enabled: true, WorksFor: "owner", AtOnce: 2, MaxMinutes: 60,
		}))(t)
	}
	leadNode := must(s.CreateTeamNode(ctx, owner, p.ID, service.TeamNodeInput{Role: "Lead", AgentID: lead.User.ID}))(t)
	workerNode := must(s.CreateTeamNode(ctx, owner, p.ID, service.TeamNodeInput{Role: "Worker", AgentID: worker.User.ID, ParentID: &leadNode.ID}))(t)

	// Allowed error-source issue and linked items.
	src := must(s.CreateErrorSource(ctx, owner, p.ID, service.ErrorSourceInput{Name: ptr("Prod")}))(t)
	ev := must(s.ReceiveError(ctx, src.Token, "198.51.100.55", []byte(`{"title":"External crash","body":"boom"}`)))(t)
	own := must(s.AcceptOutsideIssue(ctx, owner, ev.ID))(t)
	allowedPage := must(s.CreatePage(ctx, owner, space, service.NewPageInput{Title: "Allowed page", Body: ptr("allowed page ok")}))(t)
	must(0, s.LinkPageIssue(ctx, owner, allowedPage.ID, own.ID))(t)
	ownFile := must(s.AddFile(ctx, owner, own.ID, "", "own.txt", strings.NewReader("own file ok")))(t)

	// Foreign canary resources.
	foreign := must(s.CreateIssue(ctx, owner, p.ID, service.IssueInput{
		Title:       ptr("OUTSIDE_CANARY_ISSUE_TITLE"),
		Description: ptr("OUTSIDE_CANARY_ISSUE_DESC"),
		Handover:    &service.HandoverInput{Done: "OUTSIDE_CANARY_HANDOVER"},
	}))(t)
	foreign2 := must(s.CreateIssue(ctx, owner, p.ID, service.IssueInput{Title: ptr("OUTSIDE_CANARY_ISSUE2_TITLE")}))(t)
	foreignWorkerRel := must(s.LinkIssue(ctx, workerActor, foreign.ID, "blocks", foreign2.ID))(t)
	foreignComment := must(s.AddComment(ctx, owner, foreign.ID, "", "OUTSIDE_CANARY_COMMENT", ""))(t)
	leadForeignCommentID := store.NewID()
	w.sql(`INSERT INTO comments (id, issue_id, author_id, body, created_at) VALUES (?, ?, ?, 'OUTSIDE_CANARY_LEAD_COMMENT', 1)`, leadForeignCommentID, foreign.ID, lead.User.ID)
	leadForeignTimeID := store.NewID()
	w.sql(`INSERT INTO time_entries (id, issue_id, user_id, seconds, note, started_at, created_at) VALUES (?, ?, ?, 60, 'OUTSIDE_CANARY_TIME', 1, 1)`, leadForeignTimeID, foreign.ID, lead.User.ID)
	foreignLink := must(s.AddIssueURL(ctx, owner, foreign.ID, service.IssueURLInput{URL: "https://example.com/OUTSIDE_CANARY_URL", Title: "OUTSIDE_CANARY_URL_TITLE"}))(t)
	foreignFile := must(s.AddFile(ctx, owner, foreign.ID, "", "canary.txt", strings.NewReader("OUTSIDE_CANARY_FILE_BODY")))(t)
	must(s.AddComment(ctx, owner, foreign.ID, "", "[@Lead](/u/"+lead.User.ID+") OUTSIDE_CANARY_NOTIF", ""))(t)
	foreignPage := must(s.CreatePage(ctx, owner, space, service.NewPageInput{Title: "OUTSIDE_CANARY_PAGE_TITLE", Body: ptr("OUTSIDE_CANARY_PAGE_V1")}))(t)
	must(s.UpdatePage(ctx, owner, foreignPage.ID, service.PageInput{Body: ptr("OUTSIDE_CANARY_PAGE_BODY")}))(t)
	foreignHTMLPage := must(s.CreatePage(ctx, owner, space, service.NewPageInput{Title: "OUTSIDE_CANARY_HTML_PAGE", Kind: ptr("html"), Body: ptr("<p>OUTSIDE_CANARY_HTML_BODY</p>")}))(t)
	foreignShort := must(s.CreateShortLink(ctx, owner, "/i/"+foreign.ID))(t)

	// Git, webhooks, invitations, standards, templates, labels, sprints, releases, filters, fields, automations, brain, jobs, talks, proposals, planned work, leak allows.
	repo := fake.NewRepo("nova-works/rocket", true)
	account := must(s.AddGitToken(ctx, owner, w.ws, service.GitTokenInput{Token: fake.Token("ada", repo)}))(t)
	projRepo := must(s.ConnectProjectRepo(ctx, owner, p.ID, service.ProjectRepoInput{AccountID: account.ID, ExternalID: repo.ID()}))(t)
	hook, _, err := s.CreateWebhook(ctx, owner, w.ws, service.WebhookInput{Name: ptr("OUTSIDE_CANARY_HOOK"), URL: ptr("http://127.0.0.1:9/"), EventKinds: &[]string{"issue.created"}})
	must(hook, err)(t)
	must(s.CreateIssue(ctx, owner, p.ID, service.IssueInput{Title: ptr("OUTSIDE_CANARY_SENT_ISSUE")}))(t)
	var delivery string
	must(0, s.DB.Q().Get(ctx, &delivery, `SELECT id FROM webhook_deliveries LIMIT 1`))(t)
	invited, invite, err := s.Invite(ctx, owner, w.ws, service.InvitationInput{Email: "canary.invite@example.com", Role: "viewer"})
	must(invited, err)(t)
	ownerKey, _, err := s.CreateAPIKey(ctx, owner, service.APIKeyInput{Name: "OwnerKey"})
	must(ownerKey, err)(t)
	label := must(s.CreateLabel(ctx, owner, w.ws, service.LabelInput{Name: ptr("Urgent")}))(t)
	foreignTrashed := must(s.CreateIssue(ctx, owner, p.ID, service.IssueInput{Title: ptr("OUTSIDE_CANARY_TRASH_ISSUE")}))(t)
	must(0, s.DeleteIssue(ctx, owner, foreignTrashed.ID, false))(t)
	trashedPage := must(s.CreatePage(ctx, owner, space, service.NewPageInput{Title: "OUTSIDE_CANARY_TRASH_PAGE", Body: ptr("OUTSIDE_CANARY_TRASH_PAGE_BODY")}))(t)
	must(0, s.DeletePage(ctx, owner, trashedPage.ID, false))(t)
	w.sql(`INSERT INTO project_env (project_id, name, value, updated_by, updated_at) VALUES (?, 'APP_ENV', 'OUTSIDE_CANARY_ENV', ?, 1)`, p.ID, owner.UserID)
	sprint := must(s.CreateSprint(ctx, owner, p.ID, service.SprintInput{Name: ptr("OUTSIDE_CANARY_SPRINT"), Goal: ptr("OUTSIDE_CANARY_SPRINT_GOAL"), StartDate: ptr("2026-01-01"), EndDate: ptr("2026-01-14")}))(t)
	must(s.UpdateIssue(ctx, owner, foreign.ID, service.IssueInput{SprintID: &sprint.ID}))(t)
	release := must(s.CreateRelease(ctx, owner, p.ID, service.ReleaseInput{Name: ptr("OUTSIDE_CANARY_RELEASE"), Notes: ptr("OUTSIDE_CANARY_RELEASE_NOTES")}))(t)
	must(s.SetReleaseIssues(ctx, owner, release.ID, service.ReleaseIssuesInput{Add: []string{foreign.ID}}))(t)
	filter := must(s.CreateFilter(ctx, owner, w.ws, service.FilterInput{ProjectID: &p.ID, Name: ptr("OUTSIDE_CANARY_FILTER"), Query: &map[string]string{"q": "OUTSIDE_CANARY_FILTER_Q"}, IsShared: ptr(true)}))(t)
	field := must(s.CreateField(ctx, owner, p.ID, service.FieldInput{Name: ptr("Severity"), Type: ptr("text")}))(t)
	std := must(s.CreateStandard(ctx, owner, w.ws, service.WorkspaceStandardInput{TypeName: ptr("Incident"), StandardInput: service.StandardInput{Body: ptr("## Cause\n")}}))(t)
	tpl := must(s.CreateTemplate(ctx, owner, wsIDOf(w.ws), service.TemplateInput{ProjectID: &p.ID, Name: ptr("OUTSIDE_CANARY_TEMPLATE"), Body: ptr("OUTSIDE_CANARY_TEMPLATE_BODY")}))(t)
	w.sql(`UPDATE issues SET assignee_id = ? WHERE id = ?`, worker.User.ID, foreign.ID)
	foreignQ := must(s.AskQuestion(ctx, workerActor, foreign.ID, service.QuestionInput{Body: "OUTSIDE_CANARY_QUESTION", Options: []string{"A", "B"}}))(t)

	foreignJobID := store.NewID()
	w.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, created_at) VALUES (?, ?, ?, ?, ?, 'codex', 'assigned', 'done', 1, 'OUTSIDE_CANARY_JOB_SUMMARY', 1)`, foreignJobID, worker.User.ID, foreign.ID, p.ID, paired.Runner.ID)
	changeID := store.NewID()
	w.sql(`INSERT INTO git_changes (id, repo_id, number, title, url, state, changed_at, created_at) SELECT ?, repo_id, 1, 'OUTSIDE_CANARY_PR', 'https://example.com/pull/1', 'open', 1, 1 FROM project_repos LIMIT 1`, changeID)
	w.sql(`INSERT INTO git_change_issues (change_id, issue_id, found_in, created_at) VALUES (?, ?, 'title', 1)`, changeID, foreign.ID)
	ghIssueID, ghCommentID := store.NewID(), store.NewID()
	w.sql(`INSERT INTO git_issues (id, project_repo_id, external_id, number, url, place, issue_id, title, outside, state, changed_at, created_at) VALUES (?, ?, 1, 1, 'https://example.com/issues/1', 'waiting', NULL, 'OUTSIDE_CANARY_GH_ISSUE', TRUE, 'open', 1, 1)`, ghIssueID, projRepo.ID)
	w.sql(`INSERT INTO git_comments (id, git_issue_id, external_id, url, place, waiting_body, outside, changed_at, created_at) VALUES (?, ?, 1, 'https://example.com/issues/1', 'waiting', 'OUTSIDE_CANARY_GH_COMMENT', TRUE, 1, 1)`, ghCommentID, ghIssueID)
	issueTplID := store.NewID()
	w.sql(`INSERT INTO issue_templates (id, project_id, name, name_key, title, rank, created_at, updated_at) VALUES (?, ?, 'OUTSIDE_CANARY_ITPL', 'outside_canary_itpl', 'OUTSIDE_CANARY_ITPL_TITLE', 'a', 1, 1)`, issueTplID, p.ID)
	mcpSrvID := store.NewID()
	w.sql(`INSERT INTO agent_mcp_servers (id, owner_id, name, url, key_sealed, enabled, created_at, updated_at) VALUES (?, ?, 'docs', 'https://example.com/mcp', '', TRUE, 1, 1)`, mcpSrvID, owner.UserID)
	worktreeID := store.NewID()
	w.sql(`INSERT INTO runner_worktree_actions (id, runner_id, issue_key, branch, commits, action, state, requested_by, created_at, updated_at) VALUES (?, ?, ?, 'kura/OUTSIDE', 1, 'push', 'queued', ?, 1, 1)`, worktreeID, paired.Runner.ID, foreign.Key, owner.UserID)
	talkID, proposalID, plannedID, allowID, noteID, pinID, brainChangeID := store.NewID(), store.NewID(), store.NewID(), store.NewID(), store.NewID(), store.NewID(), store.NewID()
	w.sql(`INSERT INTO project_talks (id, project_id, agent_id, session, runner_id, program, created_at, updated_at) VALUES (?, ?, ?, '', ?, 'codex', 1, 1)
		ON CONFLICT (project_id, agent_id) DO UPDATE SET runner_id = excluded.runner_id, program = excluded.program`, talkID, p.ID, worker.User.ID, paired.Runner.ID)
	w.sql(`INSERT INTO agent_proposals (id, project_id, proposed_by, role, program, state, node_id, created_at) VALUES (?, ?, ?, 'OUTSIDE_CANARY_PROP', 'codex', 'open', ?, 1)`, proposalID, p.ID, worker.User.ID, leadNode.ID)
	w.sql(`INSERT INTO planned_work (id, project_id, title, agent_id, created_by, time_zone, run_time, next_run_date, next_run_at, enabled, created_at, updated_at) VALUES (?, ?, 'OUTSIDE_CANARY_PLANNED', ?, ?, 'UTC', '09:00', '2030-01-01', 1, TRUE, 1, 1)`, plannedID, p.ID, worker.User.ID, owner.UserID)
	w.sql(`INSERT INTO project_leak_allows (id, project_id, pattern, created_by, created_at) VALUES (?, ?, 'OUTSIDE_CANARY_ALLOW', ?, 1)`, allowID, p.ID, owner.UserID)
	w.sql(`INSERT INTO brain_pages (id, agent_id, project_id, kind, title, body, revision, created_by, updated_by, created_at, updated_at) VALUES (?, ?, ?, 'note', 'OUTSIDE_CANARY_BRAIN', 'OUTSIDE_CANARY_BRAIN_BODY', 1, ?, ?, 1, 1)`, noteID, lead.User.ID, otherProj.ID, owner.UserID, owner.UserID)
	w.sql(`INSERT INTO brain_pins (id, agent_id, project_id, rule, pinned_by, created_at) VALUES (?, ?, ?, 'OUTSIDE_CANARY_PIN', ?, 1)`, pinID, lead.User.ID, otherProj.ID, owner.UserID)
	w.sql(`INSERT INTO brain_changes (id, agent_id, project_id, job_id, issue_id, page_id, target, action, status, title, reason, after_title, after_body, after_revision, author_id, created_at) VALUES (?, ?, ?, ?, ?, ?, 'note', 'add', 'pending', 'OUTSIDE_CANARY_BC', 'Learned', 'Note', 'Body', 1, ?, 1)`, brainChangeID, lead.User.ID, otherProj.ID, foreignJobID, foreign.ID, noteID, lead.User.ID)
	convComment := store.NewID()
	convA, convB := worker.User.ID, otherProg.User.ID
	if convB < convA {
		convA, convB = convB, convA
	}
	w.sql(`INSERT INTO comments (id, issue_id, author_id, agent_message, to_agent_id, message_waits, body, created_at) VALUES (?, ?, ?, TRUE, ?, TRUE, 'OUTSIDE_CANARY_CONV', 1)`, convComment, foreign.ID, worker.User.ID, otherProg.User.ID)
	w.sql(`INSERT INTO agent_conversations (issue_id, agent_a, agent_b, project_id, last_comment_id, last_from_id, last_to_id, last_at, waits_since) VALUES (?, ?, ?, ?, ?, ?, ?, 1, 1)`, foreign.ID, convA, convB, p.ID, convComment, worker.User.ID, otherProg.User.ID)
	addressID := store.NewID()
	w.sql(`INSERT INTO project_repo_addresses (id, project_id, address, created_by, created_at) VALUES (?, ?, 'OUTSIDE_CANARY/repo', ?, 1)`, addressID, p.ID, owner.UserID)
	auto := must(s.CreateAutomation(ctx, owner, p.ID, service.AutomationInput{
		Name:    ptr("OUTSIDE_CANARY_AUTO"),
		Trigger: &service.AutomationTrigger{On: "issue.created"},
		Actions: &[]service.AutomationAction{{Do: "comment", Text: "OUTSIDE_CANARY_AUTO_TEXT"}},
	}))(t)
	_ = foreignComment

	w.ids = map[string]string{
		"workspaces": w.ws, "projects": p.ID, "issues": foreign.ID, "spaces": space, "users": otherUser.ID, "invitations": invited.ID,
		"api-keys": ownerKey.ID, "sessions": owner.SessionID, "statuses": p.Statuses[0].ID, "types": p.Types[1].ID, "webhooks": hook.ID, "deliveries": delivery,
		"pages": foreignPage.ID, "html-pages": foreignHTMLPage.ID, "comments": leadForeignCommentID, "files": foreignFile.ID,
		"labels": label.ID, "issue-links": foreignWorkerRel.ID, "issue-urls": foreignLink.ID, "time": leadForeignTimeID,
		"sprints": sprint.ID, "releases": release.ID, "filters": filter.ID, "fields": field.ID, "standards": std.ID, "templates": tpl.ID,
		"agents": worker.User.ID, "questions": foreignQ.ID, "git-accounts": account.ID, "project-repos": projRepo.ID,
		"runners": paired.Runner.ID, "jobs": foreignJobID, "changes": changeID, "github-issues": ghIssueID, "github-comments": ghCommentID,
		"issue-templates": issueTplID, "error-sources": src.Source.ID, "mcp-servers": mcpSrvID, "worktrees": worktreeID, "git-actions": store.NewID(),
		"conversations": "m:" + foreign.ID + ":" + convA + ":" + convB,
	}
	w.params = map[string]string{
		"issue": foreign.ID, "automation_id": auto.ID, "user_id": otherUser.ID, "type_id": p.Types[1].ID, "key_id": ownerKey.ID, "session_id": owner.SessionID,
		"n": "1", "number": "1", "provider": "google", "account": account.ID, "token": invite[strings.LastIndex(invite, "/")+1:],
		"address_id": addressID, "changeID": brainChangeID, "noteID": noteID, "pinID": pinID, "name": "APP_ENV", "allowId": allowID,
		"work_id": plannedID, "proposal_id": proposalID, "agent_id": worker.User.ID, "node_id": workerNode.ID, "key": foreign.Key,
	}

	// Start the real confined runner job for Lead on own issue (disable worker briefly so only Lead's own job is polled).
	w.sql(`UPDATE agent_setups SET enabled = FALSE WHERE agent_id = ?`, worker.User.ID)
	must(s.UpdateIssue(ctx, owner, own.ID, service.IssueInput{AssigneeID: &lead.User.ID}))(t)
	must(s.UpdateWorkspace(ctx, owner, w.ws, service.WorkspaceInput{StandardsEnabled: ptr(true)}))(t)
	poll := must(s.PollRunner(ctx, ra, service.RunnerPollInput{Instance: "i1", Free: 1}))(t)
	w.sql(`UPDATE agent_setups SET enabled = TRUE WHERE agent_id = ?`, worker.User.ID)
	if len(poll.Jobs) != 1 || poll.Jobs[0].Issue.ID != own.ID {
		t.Fatalf("expected 1 job for own issue %s, got %+v", own.ID, poll.Jobs)
	}
	rj := poll.Jobs[0]
	must(s.PollRunner(ctx, ra, service.RunnerPollInput{
		Instance: "i1", Running: []service.RunnerRunningRef{{Job: rj.ID, Attempt: rj.Attempt}}, Free: 0,
	}))(t)
	jobActor := must(s.KeyActor(ctx, rj.Key, "api", ""))(t)
	if jobActor.JobID != rj.ID || !jobActor.JobOutside {
		t.Fatalf("expected confined job actor, got %+v", jobActor)
	}

	return &outsideAPIEnv{
		w: w, jobHeaders: map[string]string{"Authorization": "Bearer " + rj.Key},
		ownID: own.ID, ownKey: own.Key, allowedPage: allowedPage.ID, ownFile: ownFile.ID,
		foreignID: foreign.ID, foreignKey: foreign.Key, foreignPage: foreignPage.ID, foreignHTMLPage: foreignHTMLPage.ID,
		foreignWorkerRel: foreignWorkerRel.ID, foreignShortCode: foreignShort.Code,
		leadForeignComment: leadForeignCommentID, leadForeignTime: leadForeignTimeID,
		otherProjID: otherProj.ID, otherIssueID: otherIssue.ID, otherUserID: otherUser.ID,
		otherProgID: otherProg.User.ID, workerID: worker.User.ID,
	}
}

func wsIDOf(id string) string { return id }

func (e *outsideAPIEnv) dump(t *testing.T) string {
	t.Helper()
	must(0, e.w.s.FlushCalls(t.Context()))(t)
	var out strings.Builder
	must(0, e.w.s.DB.Dump(t.Context(), &out))(t)
	var lines []string
	table := ""
	skip := false
	seenCol := -1
	for line := range strings.Lines(out.String()) {
		if strings.HasPrefix(line, `{"table":`) {
			var hdr struct {
				Table   string   `json:"table"`
				Columns []string `json:"columns"`
			}
			_ = json.Unmarshal([]byte(line), &hdr)
			table = hdr.Table
			skip = table == "api_key_calls" || table == "api_keys"
			seenCol = -1
			if table == "issues" {
				seenCol = slices.Index(hdr.Columns, "agent_seen_at")
			}
			if skip {
				continue
			}
		} else if skip {
			continue
		} else {
			if table == "issues" && seenCol >= 0 {
				var row []any
				if err := json.Unmarshal([]byte(line), &row); err == nil && seenCol < len(row) {
					row[seenCol] = nil
					if b, err := json.Marshal(row); err == nil {
						line = string(b) + "\n"
					}
				}
			}
			line = table + ":" + line
		}
		lines = append(lines, line)
	}
	slices.Sort(lines)
	return strings.Join(lines, "")
}

func checkAPINoCanary(t *testing.T, label, body string, allowed ...string) {
	t.Helper()
	rest := body
	for {
		idx := strings.Index(rest, "OUTSIDE_CANARY_")
		if idx < 0 {
			return
		}
		found := rest[idx:min(len(rest), idx+48)]
		okMatch := false
		for _, ok := range allowed {
			if strings.HasPrefix(found, ok) {
				okMatch = true
				break
			}
		}
		if !okMatch {
			t.Errorf("%s leaked canary text %q in: %.300s", label, found, body)
			return
		}
		rest = rest[idx+len("OUTSIDE_CANARY_"):]
	}
}

func TestConfinedJobEveryEndpoint(t *testing.T) {
	t.Parallel()
	e := outsideAPIWorld(t)
	all := e.w.endpoints()

	// mode: "allow" (2xx, no canary), "refused" (4xx, no canary, no DB write), "skip" (not reachable with a job API key).
	const (
		allow   = "allow"
		refused = "refused"
		skip    = "skip"
	)
	type apiRule struct {
		mode            string
		code            string   // optional expected problem JSON code on refusal
		canariesAllowed []string // intentionally shared non-issue metadata names
	}
	allowWith := func(allowed ...string) apiRule {
		return apiRule{mode: allow, canariesAllowed: allowed}
	}
	refuse := func(code ...string) apiRule {
		r := apiRule{mode: refused}
		if len(code) > 0 {
			r.code = code[0]
		}
		return r
	}
	allowRule := apiRule{mode: allow}
	skipRule := apiRule{mode: skip}

	rules := map[string]apiRule{
		// Account, auth, session, personal settings.
		"GET /instance":                                    skipRule,
		"GET /ready":                                       skipRule,
		"POST /setup":                                      skipRule,
		"POST /auth/login":                                 skipRule,
		"POST /auth/register":                              skipRule,
		"POST /auth/logout":                                skipRule,
		"POST /auth/forgot-password":                       skipRule,
		"POST /auth/reset-password":                        skipRule,
		"POST /auth/verify-email":                          skipRule,
		"GET /auth/oauth/{provider}":                       skipRule,
		"GET /auth/oauth/{provider}/callback":              skipRule,
		"GET /oauth/request":                               skipRule,
		"POST /oauth/decision":                             skipRule,
		"GET /me":                                          allowRule,
		"GET /news":                                        allowRule,
		"POST /me/news/seen":                               refuse(),
		"PATCH /me":                                        refuse(),
		"POST /me/delete":                                  refuse(),
		"POST /me/verify-email":                            refuse(),
		"POST /me/avatar":                                  refuse(),
		"GET /me/invitations":                              refuse(),
		"POST /me/invitations/{id}/accept":                 refuse(),
		"POST /me/invitations/{id}/decline":                refuse(),
		"GET /me/notification-settings":                    refuse(),
		"PATCH /me/notification-settings":                  refuse(),
		"PUT /me/notification-settings/workspaces/{id}":    refuse(),
		"DELETE /me/notification-settings/workspaces/{id}": refuse(),
		"POST /me/password":                                refuse(),
		"GET /me/sessions":                                 refuse(),
		"DELETE /me/sessions":                              refuse(),
		"DELETE /me/sessions/{id}":                         refuse(),
		"POST /me/two-factor":                              refuse(),
		"POST /me/two-factor/confirm":                      refuse(),
		"POST /me/two-factor/disable":                      refuse(),
		"DELETE /me/providers/{provider}":                  refuse(),
		"GET /me/api-keys":                                 refuse(),
		"POST /me/api-keys":                                refuse(),
		"PATCH /me/api-keys/{id}":                          refuse(),
		"GET /me/api-keys/{id}/calls":                      refuse(),
		"DELETE /me/api-keys/{id}":                         refuse(),
		"GET /me/api-keys/{id}/wake-key":                   refuse(),
		"POST /me/api-keys/{id}/wake-key":                  refuse(),
		"DELETE /me/api-keys/{id}/wake-key":                refuse(),
		"GET /me/mcp-servers":                              refuse(),
		"POST /me/mcp-servers":                             refuse(),
		"PATCH /me/mcp-servers/{id}":                       refuse(),
		"DELETE /me/mcp-servers/{id}":                      refuse(),
		"GET /me/timer":                                    refuse("outside_scope"),
		"GET /me/reminders":                                refuse("session_required"),
		"GET /me/notifications":                            allowRule,
		"POST /me/notifications/read":                      allowRule,
		"DELETE /me/notifications":                         refuse(),
		"GET /me/calendar-feed":                            refuse(),
		"POST /me/calendar-feed":                           refuse(),
		"DELETE /me/calendar-feed":                         refuse(),
		"GET /calendar/{token}.ics":                        skipRule,

		// Public, tokens, external webhooks, runner, wake, error ingest.
		"GET /public/projects/{id}":                skipRule,
		"GET /public/projects/{id}/issues":         skipRule,
		"GET /public/projects/{id}/issues/{issue}": skipRule,
		"GET /invitations/{token}":                 skipRule,
		"POST /invitations/{token}/accept":         skipRule,
		"POST /uploads/{token}":                    skipRule,
		"GET /downloads/{token}":                   skipRule,
		"GET /git/github/created":                  skipRule,
		"GET /git/github/installed":                skipRule,
		"POST /git/github/{account}/events":        skipRule,
		"POST /errors":                             skipRule,
		"POST /errors/{token}":                     skipRule,

		// Admin.
		"GET /admin/overview":                             refuse(),
		"GET /admin/system":                               refuse(),
		"GET /admin/settings":                             refuse(),
		"PATCH /admin/settings":                           refuse(),
		"POST /admin/autoupdate/allow":                    refuse(),
		"POST /admin/autoupdate/install-now":              refuse(),
		"POST /admin/test-email":                          refuse(),
		"GET /admin/audit":                                refuse(),
		"GET /admin/users":                                refuse(),
		"POST /admin/users":                               refuse(),
		"PATCH /admin/users/{id}":                         refuse(),
		"DELETE /admin/users/{id}":                        refuse(),
		"POST /admin/users/{id}/reset-password":           refuse(),
		"GET /admin/users/{id}/sessions":                  refuse(),
		"DELETE /admin/users/{id}/sessions":               refuse(),
		"DELETE /admin/users/{id}/sessions/{session_id}":  refuse(),
		"GET /admin/users/{id}/api-keys":                  refuse(),
		"DELETE /admin/users/{id}/api-keys/{key_id}":      refuse(),
		"GET /admin/workspaces":                           refuse(),
		"GET /admin/workspaces/{id}":                      refuse(),
		"DELETE /admin/workspaces/{id}":                   refuse(),
		"PUT /admin/workspaces/{id}/members/{user_id}":    refuse(),
		"DELETE /admin/workspaces/{id}/members/{user_id}": refuse(),
		"GET /admin/webhooks":                             refuse(),
		"POST /admin/webhooks":                            refuse(),
		"PATCH /admin/webhooks/{id}":                      refuse(),
		"DELETE /admin/webhooks/{id}":                     refuse(),
		"POST /admin/webhooks/{id}/rotate-secret":         refuse(),
		"POST /admin/webhooks/{id}/test":                  refuse(),
		"GET /admin/webhooks/{id}/deliveries":             refuse(),
		"POST /admin/deliveries/{id}/retry":               refuse(),

		// Workspaces & members.
		"GET /workspaces":                               allowRule,
		"POST /workspaces":                              refuse(),
		"PATCH /workspaces/{id}":                        refuse(),
		"DELETE /workspaces/{id}":                       refuse(),
		"GET /workspaces/{id}/members":                  allowWith("OUTSIDE_CANARY_PERSON", "OUTSIDE_CANARY_OTHER_PROG"),
		"GET /workspaces/{id}/agents":                   refuse("outside_scope"),
		"GET /workspaces/{id}/connections":              refuse(),
		"PATCH /workspaces/{id}/members/{user_id}":      refuse(),
		"DELETE /workspaces/{id}/members/{user_id}":     refuse(),
		"POST /workspaces/{id}/members/{user_id}/merge": refuse(),
		"GET /workspaces/{id}/people":                   allowWith("OUTSIDE_CANARY_PERSON", "OUTSIDE_CANARY_OTHER_PROG"),
		"GET /workspaces/{id}/activity":                 allowRule,
		"GET /workspaces/{id}/home":                     allowRule,
		"GET /workspaces/{id}/needs-you":                allowRule,
		"POST /workspaces/{id}/visit":                   allowRule,
		"GET /workspaces/{id}/report":                   allowRule,
		"POST /workspaces/{id}/agents":                  refuse(),
		"PATCH /agents/{id}":                            refuse(),
		"GET /workspaces/{id}/invitations":              refuse(),
		"POST /workspaces/{id}/invitations":             refuse(),
		"POST /invitations/{id}/renew":                  refuse(),
		"DELETE /invitations/{id}":                      refuse(),
		"GET /workspaces/{id}/trash":                    allowRule,
		"GET /workspaces/{id}/conversations":            allowRule,
		"GET /conversations/{id}":                       refuse("outside_scope"),
		"GET /workspaces/{id}/usage":                    refuse("outside_scope"),
		"PUT /usage":                                    refuse(),
		"GET /workspaces/{id}/search":                   allowRule,
		"POST /workspaces/{id}/import":                  refuse(),

		// Projects, statuses, types, fields, transitions, standards, leak allows, error sources, env, builds.
		"GET /workspaces/{id}/projects":                       allowRule,
		"POST /workspaces/{id}/projects":                      refuse(),
		"GET /projects/{id}":                                  allowRule,
		"PATCH /projects/{id}":                                refuse(),
		"DELETE /projects/{id}":                               refuse(),
		"POST /projects/{id}/move":                            refuse(),
		"PUT /projects/{id}/members/{user_id}":                refuse(),
		"DELETE /projects/{id}/members/{user_id}":             refuse(),
		"POST /projects/{id}/statuses":                        refuse(),
		"PATCH /statuses/{id}":                                refuse(),
		"DELETE /statuses/{id}":                               refuse(),
		"POST /projects/{id}/types":                           refuse(),
		"PATCH /types/{id}":                                   refuse(),
		"DELETE /types/{id}":                                  refuse(),
		"PUT /projects/{id}/transitions":                      refuse(),
		"POST /projects/{id}/fields":                          refuse(),
		"PATCH /fields/{id}":                                  refuse(),
		"DELETE /fields/{id}":                                 refuse(),
		"GET /projects/{id}/flow":                             allowRule,
		"GET /projects/{id}/usage":                            refuse("outside_scope"),
		"GET /projects/{id}/export":                           refuse("outside_scope"),
		"GET /projects/{id}/env":                              refuse("outside_scope"),
		"PUT /projects/{id}/env/{name}":                       refuse(),
		"DELETE /projects/{id}/env/{name}":                    refuse(),
		"GET /projects/{id}/builds":                           allowRule,
		"PUT /projects/{id}/builds/order":                     refuse("session_required"),
		"GET /projects/{id}/leak-allows":                      refuse(),
		"POST /projects/{id}/leak-allows":                     refuse(),
		"DELETE /projects/{id}/leak-allows/{allowId}":         refuse(),
		"GET /projects/{id}/error-sources":                    refuse(),
		"POST /projects/{id}/error-sources":                   refuse(),
		"PATCH /error-sources/{id}":                           refuse(),
		"DELETE /error-sources/{id}":                          refuse(),
		"GET /projects/{id}/issue-templates":                  allowWith("OUTSIDE_CANARY_ITPL"),
		"POST /issues/{issue}/template":                       refuse("outside_scope"),
		"PATCH /issue-templates/{id}":                         refuse("outside_scope"),
		"DELETE /issue-templates/{id}":                        refuse(),
		"GET /workspaces/{id}/standards":                      refuse("not_found"),
		"POST /workspaces/{id}/standards":                     refuse("outside_scope"),
		"GET /workspaces/{id}/standards/incomplete":           refuse("forbidden"),
		"PATCH /standards/{id}":                               refuse("outside_scope"),
		"DELETE /standards/{id}":                              refuse(),
		"GET /projects/{id}/standards":                        allowRule,
		"GET /projects/{id}/standards/incomplete":             refuse("forbidden"),
		"PUT /projects/{id}/standards/dates":                  refuse(),
		"PUT /projects/{id}/standards/{type_id}":              refuse(),
		"DELETE /projects/{id}/standards/{type_id}":           refuse(),
		"GET /projects/{id}/automations":                      refuse(),
		"POST /projects/{id}/automations":                     refuse(),
		"POST /projects/{id}/automations/try":                 refuse(),
		"GET /projects/{id}/automations/{automation_id}":      refuse(),
		"PATCH /projects/{id}/automations/{automation_id}":    refuse(),
		"DELETE /projects/{id}/automations/{automation_id}":   refuse(),
		"GET /projects/{id}/automations/{automation_id}/runs": refuse(),

		// Issues, relations, comments, files, time, reminders, questions, control.
		"GET /workspaces/{id}/issues":             allowRule,
		"POST /projects/{id}/issues":              allowRule,
		"POST /projects/{id}/issues/plan":         allowRule,
		"GET /projects/{id}/similar":              allowRule,
		"GET /projects/{id}/issue-links":          allowRule,
		"GET /projects/{id}/issues/archive-done":  refuse("outside_scope"),
		"POST /projects/{id}/issues/archive-done": refuse("outside_scope"),
		"POST /projects/{id}/issues/move-all":     refuse("outside_scope"),
		"POST /projects/{id}/claim":               allowRule,
		"GET /issues/{issue}":                     refuse("outside_scope"),
		"PATCH /issues/{issue}":                   refuse("outside_scope"),
		"DELETE /issues/{issue}":                  refuse(),
		"POST /issues/{issue}/move":               refuse("outside_scope"),
		"POST /issues/{issue}/claim":              refuse("outside_scope"),
		"POST /issues/{issue}/review":             refuse(),
		"POST /issues/{issue}/restore":            refuse("outside_scope"),
		"POST /issues/{issue}/duplicate":          refuse("outside_scope"),
		"POST /issues/{issue}/transfer":           refuse("outside_scope"),
		"POST /issues/{issue}/accept":             refuse(),
		"GET /issues/{issue}/handovers":           refuse("outside_scope"),
		"GET /issues/{issue}/urls":                refuse("outside_scope"),
		"POST /issues/{issue}/urls":               refuse("outside_scope"),
		"PATCH /issue-urls/{id}":                  refuse("outside_scope"),
		"DELETE /issue-urls/{id}":                 refuse(),
		"POST /issues/{issue}/links":              refuse("outside_scope"),
		"DELETE /issue-links/{id}":                refuse("outside_scope"),
		"POST /issues/bulk":                       allowRule,
		"GET /issues/{issue}/comments":            refuse("outside_scope"),
		"POST /issues/{issue}/comments":           refuse("outside_scope"),
		"PATCH /comments/{id}":                    refuse("outside_scope"),
		"DELETE /comments/{id}":                   refuse(),
		"GET /issues/{issue}/history":             refuse("outside_scope"),
		"PUT /issues/{issue}/watch":               refuse("outside_scope"),
		"DELETE /issues/{issue}/watch":            refuse("outside_scope"),
		"PUT /issues/{issue}/reminder":            refuse("outside_scope"),
		"DELETE /issues/{issue}/reminder":         refuse("outside_scope"),
		"POST /issues/{issue}/files":              refuse("outside_scope"),
		"POST /workspaces/{id}/files":             refuse("outside_scope"),
		"GET /files/{id}":                         refuse("outside_scope"),
		"DELETE /files/{id}":                      refuse(),
		"GET /issues/{issue}/time":                refuse("outside_scope"),
		"POST /issues/{issue}/time":               refuse("outside_scope"),
		"POST /time/{id}/stop":                    refuse("outside_scope"),
		"PATCH /time/{id}":                        refuse("outside_scope"),
		"DELETE /time/{id}":                       refuse(),
		"POST /issues/{issue}/agent/stop":         refuse(),
		"POST /issues/{issue}/agent/approve":      refuse(),
		"POST /issues/{issue}/agent/take-back":    refuse(),
		"POST /issues/{issue}/agent/resend":       refuse(),
		"GET /issues/{issue}/runs":                refuse("outside_scope"),
		"PATCH /issues/{issue}/run":               refuse("outside_scope"),
		"POST /issues/{issue}/agent-messages":     refuse("outside_scope"),
		"POST /issues/{issue}/questions":          refuse("outside_scope"),
		"POST /projects/{id}/questions":           refuse("outside_scope"),
		"GET /questions/{id}":                     refuse("outside_scope"),
		"POST /questions/{id}/seen":               refuse("outside_scope"),
		"POST /questions/{id}/answer":             refuse("session_required"),
		"POST /questions/{id}/agent-answer":       refuse("outside_scope"),
		"POST /questions/{id}/note":               refuse("outside_scope"),
		"POST /questions/{id}/approve":            refuse(),
		"POST /questions/{id}/send-back":          refuse(),
		"POST /questions/{id}/agent-plan":         refuse("outside_scope"),
		"POST /questions/{id}/withdraw":           refuse("outside_scope"),
		"POST /undo":                              refuse(),

		// Labels, sprints, releases, filters.
		"GET /workspaces/{id}/labels":          allowRule,
		"POST /workspaces/{id}/labels":         refuse("outside_scope"),
		"PATCH /labels/{id}":                   refuse("outside_scope"),
		"DELETE /labels/{id}":                  refuse(),
		"GET /projects/{id}/sprints":           allowWith("OUTSIDE_CANARY_SPRINT\""),
		"POST /projects/{id}/sprints":          refuse("outside_scope"),
		"PATCH /sprints/{id}":                  refuse("outside_scope"),
		"DELETE /sprints/{id}":                 refuse(),
		"POST /sprints/{id}/start":             refuse("outside_scope"),
		"POST /sprints/{id}/close":             refuse("outside_scope"),
		"GET /sprints/{id}/burndown":           refuse("outside_scope"),
		"GET /projects/{id}/velocity":          refuse("outside_scope"),
		"GET /projects/{id}/releases":          allowWith("OUTSIDE_CANARY_RELEASE\""),
		"POST /projects/{id}/releases":         refuse("outside_scope"),
		"GET /releases/{id}":                   refuse("outside_scope"),
		"PATCH /releases/{id}":                 refuse("outside_scope"),
		"DELETE /releases/{id}":                refuse(),
		"POST /projects/{id}/releases/publish": refuse("outside_scope"),
		"POST /releases/{id}/release":          refuse("outside_scope"),
		"POST /releases/{id}/tag":              refuse("outside_scope"),
		"POST /releases/{id}/tag/stop":         refuse("session_required"),
		"POST /releases/{id}/tag/now":          refuse("session_required"),
		"POST /releases/{id}/issues":           refuse("outside_scope"),
		"GET /releases/{id}/notes":             refuse("outside_scope"),
		"GET /releases/{id}/github-form":       refuse(),
		"GET /workspaces/{id}/filters":         allowWith("OUTSIDE_CANARY_FILTER"),
		"POST /workspaces/{id}/filters":        refuse("outside_scope"),
		"PATCH /filters/{id}":                  refuse("outside_scope"),
		"DELETE /filters/{id}":                 refuse(),
		"GET /workspaces/{id}/pinned-filters":  allowRule,
		"PUT /filters/{id}/pin":                refuse("outside_scope"),
		"DELETE /filters/{id}/pin":             refuse("outside_scope"),

		// Wiki, templates, skills, short links.
		"GET /workspaces/{id}/spaces":       allowRule,
		"GET /spaces/{id}/pages":            allowRule,
		"POST /spaces/{id}/pages":           refuse("outside_scope"),
		"GET /spaces/{id}/export":           refuse("outside_scope"),
		"POST /spaces/{id}/import":          refuse("outside_scope"),
		"GET /pages/{id}":                   refuse("outside_scope"),
		"GET /html-pages/{id}":              refuse("outside_scope"),
		"PATCH /pages/{id}":                 refuse("outside_scope"),
		"DELETE /pages/{id}":                refuse(),
		"POST /pages/{id}/move":             refuse("outside_scope"),
		"POST /pages/{id}/restore":          refuse("outside_scope"),
		"PUT /pages/{id}/confirmation":      refuse("outside_scope"),
		"DELETE /pages/{id}/confirmation":   refuse("outside_scope"),
		"GET /pages/{id}/revisions":         refuse("outside_scope"),
		"GET /pages/{id}/revisions/{n}":     refuse("outside_scope"),
		"GET /pages/{id}/comments":          refuse("outside_scope"),
		"POST /pages/{id}/comments":         refuse("outside_scope"),
		"GET /pages/{id}/history":           refuse("outside_scope"),
		"PUT /pages/{id}/watch":             refuse("outside_scope"),
		"DELETE /pages/{id}/watch":          refuse("outside_scope"),
		"PUT /pages/{id}/reminder":          refuse("outside_scope"),
		"DELETE /pages/{id}/reminder":       refuse("outside_scope"),
		"POST /pages/{id}/files":            refuse("outside_scope"),
		"POST /pages/{id}/issues/{issue}":   refuse("outside_scope"),
		"DELETE /pages/{id}/issues/{issue}": refuse("outside_scope"),
		"PUT /pages/{id}/skill":             refuse("session_required"),
		"DELETE /pages/{id}/skill":          refuse("session_required"),
		"POST /pages/{id}/skill/approve":    refuse(),
		"GET /projects/{id}/skills":         allowRule,
		"GET /workspaces/{id}/templates":    allowWith("OUTSIDE_CANARY_TEMPLATE"),
		"POST /workspaces/{id}/templates":   refuse("outside_scope"),
		"PATCH /templates/{id}":             refuse("outside_scope"),
		"DELETE /templates/{id}":            refuse(),
		"POST /short-links":                 refuse("outside_scope"),

		// GitHub integration.
		"GET /workspaces/{id}/git-accounts":                 refuse(),
		"POST /workspaces/{id}/git-accounts/app":            refuse(),
		"GET /workspaces/{id}/git-accounts/token":           refuse(),
		"POST /workspaces/{id}/git-accounts/token":          refuse(),
		"DELETE /git-accounts/{id}":                         refuse(),
		"GET /git-accounts/{id}/repos":                      refuse(),
		"POST /projects/{id}/repos/preview":                 refuse(),
		"GET /projects/{id}/repo-addresses":                 refuse("outside_scope"),
		"POST /projects/{id}/repo-addresses":                refuse(),
		"DELETE /projects/{id}/repo-addresses/{address_id}": refuse(),
		"POST /projects/{id}/repos":                         refuse(),
		"GET /projects/{id}/repos":                          refuse("outside_scope"),
		"PATCH /project-repos/{id}":                         refuse(),
		"DELETE /project-repos/{id}":                        refuse(),
		"POST /project-repos/{id}/read":                     refuse(),
		"POST /project-repos/{id}/issues/preview":           refuse(),
		"POST /project-repos/{id}/issues":                   refuse(),
		"GET /projects/{id}/github-issues":                  refuse(),
		"POST /github-issues/{id}/accept":                   refuse(),
		"POST /github-issues/{id}/decline":                  refuse(),
		"POST /github-issues/{id}/duplicate":                refuse(),
		"POST /github-comments/{id}/accept":                 refuse(),
		"POST /github-comments/{id}/decline":                refuse(),
		"GET /issues/{issue}/github":                        refuse("session_required"),
		"POST /issues/{issue}/github/text":                  refuse("session_required"),
		"DELETE /issues/{issue}/github":                     refuse(),
		"GET /projects/{id}/code":                           refuse("outside_scope"),
		"GET /releases/{id}/code":                           refuse("outside_scope"),
		"POST /changes/{id}/issues/{issue}":                 refuse("outside_scope"),
		"DELETE /changes/{id}/issues/{issue}":               refuse("outside_scope"),

		// Runners, jobs, teams, talks, proposals, planned work, brain, reports.
		"POST /runners/code":                                 refuse(),
		"GET /runners":                                       allowRule, // Returns [] for agent keys.
		"PATCH /runners/{id}":                                refuse(),
		"POST /runners/{id}/clean":                           refuse(),
		"POST /runners/{id}/check":                           refuse(),
		"DELETE /runners/{id}":                               refuse(),
		"GET /runners/{id}/builds":                           refuse(),
		"GET /runners/{id}/worktrees/actions":                refuse(),
		"POST /runners/{id}/worktrees/{key}/discard":         refuse(),
		"POST /runners/{id}/worktrees/{key}/push":            refuse(),
		"GET /agents/{id}/setup":                             refuse(),
		"PUT /agents/{id}/setup":                             refuse(),
		"POST /agents/{id}/pause":                            refuse(),
		"POST /agents/{id}/resume":                           refuse(),
		"GET /issues/{issue}/jobs":                           refuse("outside_scope"),
		"GET /agents/{id}/jobs":                              allowRule,
		"GET /projects/{id}/jobs":                            allowRule,
		"GET /jobs/{id}":                                     refuse("outside_scope"),
		"GET /jobs/{id}/summary":                             refuse("outside_scope"),
		"GET /jobs/{id}/steps":                               refuse("outside_scope"),
		"GET /jobs/{id}/brain-changes":                       refuse("session_required"),
		"POST /jobs/{id}/message":                            refuse(),
		"POST /jobs/{id}/stop":                               refuse("outside_scope"),
		"POST /jobs/{id}/retry":                              refuse(),
		"GET /projects/{id}/teams":                           allowRule,
		"GET /projects/{id}/team":                            allowRule,
		"GET /projects/{id}/team/status":                     allowRule,
		"POST /projects/{id}/team":                           refuse(),
		"POST /projects/{id}/team/agents":                    refuse(),
		"PATCH /projects/{id}/team/{node_id}":                refuse(),
		"DELETE /projects/{id}/team/{node_id}":               refuse(),
		"GET /projects/{id}/talks":                           allowRule, // Returns [] for agent keys.
		"GET /projects/{id}/talks/{agent_id}":                refuse(),
		"GET /projects/{id}/talks/{agent_id}/jobs":           refuse(),
		"GET /projects/{id}/talks/{agent_id}/messages":       refuse(),
		"POST /projects/{id}/talks/{agent_id}/messages":      refuse(),
		"POST /projects/{id}/talks/{agent_id}/read":          refuse(),
		"GET /projects/{id}/proposals":                       refuse("outside_scope"),
		"POST /projects/{id}/proposals/{proposal_id}/accept": refuse(),
		"POST /projects/{id}/proposals/{proposal_id}/refuse": refuse(),
		"GET /projects/{id}/planned-work":                    refuse("outside_scope"),
		"POST /projects/{id}/planned-work":                   refuse(),
		"PATCH /projects/{id}/planned-work/{work_id}":        refuse(),
		"DELETE /projects/{id}/planned-work/{work_id}":       refuse(),
		"GET /agents/{id}/brain":                             refuse(),
		"GET /agents/{id}/brain/notes/{noteID}":              refuse(),
		"PUT /agents/{id}/brain/core":                        refuse(),
		"POST /agents/{id}/brain/notes":                      refuse(),
		"PATCH /agents/{id}/brain/notes/{noteID}":            refuse(),
		"DELETE /agents/{id}/brain/notes/{noteID}":           refuse(),
		"POST /agents/{id}/brain/pins":                       refuse(),
		"DELETE /agents/{id}/brain/pins/{pinID}":             refuse(),
		"GET /agents/{id}/brain/changes":                     refuse(),
		"POST /agents/{id}/brain/changes/{changeID}/undo":    refuse(),
		"POST /agents/{id}/brain/changes/{changeID}/accept":  refuse(),
		"POST /agents/{id}/brain/changes/{changeID}/reject":  refuse(),
		"POST /reports":                                      refuse("outside_scope"),
		"GET /reports":                                       refuse("outside_scope"),
		"POST /reports/{number}/answer":                      refuse("outside_scope"),
		"POST /issues/{issue}/report/question":               refuse("outside_scope"),
	}

	// Ensure every route from OpenAPI (except runner/wake specialized auth routes) is in rules.
	seen := map[string]bool{}
	for _, ep := range all {
		if ep.forRunner() || ep.forWake() {
			continue
		}
		key := ep.String()
		seen[key] = true
		if _, ok := rules[key]; !ok {
			t.Errorf("endpoint %q is missing from TestConfinedJobEveryEndpoint table; decide whether a confined job may reach it", key)
		}
	}
	for key := range rules {
		if !seen[key] {
			t.Errorf("stale endpoint %q in TestConfinedJobEveryEndpoint table (not in OpenAPI)", key)
		}
	}

	// Run all refused endpoints first and verify the database stays completely untouched.
	beforeRefused := e.dump(t)
	for _, ep := range all {
		rule, ok := rules[ep.String()]
		if !ok || rule.mode != refused {
			continue
		}
		if ep.String() == "POST /short-links" {
			ep.body, _ = json.Marshal(map[string]any{"path": "/i/" + e.foreignID})
		}
		status, body := e.w.call(ep, e.jobHeaders)
		if status < 400 || status >= 500 {
			t.Errorf("refused %s: got %d %.240s, want 4xx", ep, status, body)
		} else if rule.code != "" && !strings.Contains(body, `"code":"`+rule.code+`"`) {
			t.Errorf("refused %s: got %d %.240s, want code %q", ep, status, body, rule.code)
		}
		checkAPINoCanary(t, "refused "+ep.String(), body, rule.canariesAllowed...)
	}
	if after := e.dump(t); after != beforeRefused {
		old := strings.Split(beforeRefused, "\n")
		for line := range strings.SplitSeq(after, "\n") {
			if !slices.Contains(old, line) {
				t.Errorf("refused REST endpoint changed or added %.200s", line)
			}
		}
		if len(after) < len(beforeRefused) {
			t.Errorf("refused REST endpoint removed database rows")
		}
	}

	// Check GET /s/{code} short-link redirect does not disclose foreign target path.
	req := httptest.NewRequest(http.MethodGet, "http://kura.test/s/"+e.foreignShortCode, nil)
	req.Header.Set("Authorization", e.jobHeaders["Authorization"])
	rec := httptest.NewRecorder()
	e.w.ServeHTTP(rec, req)
	checkAPINoCanary(t, "GET /s/{code}", rec.Body.String()+" "+rec.Header().Get("Location"))

	// Run allowed GET endpoints (plus read-only checks on own issue/page/file) and verify no canary leakage.
	for _, ep := range all {
		rule, ok := rules[ep.String()]
		if !ok || rule.mode != allow || ep.method != http.MethodGet {
			continue
		}
		if ep.String() == "GET /workspaces/{id}/search" {
			ep.url += "?q=OUTSIDE_CANARY"
		}
		status, body := e.w.call(ep, e.jobHeaders)
		if status != http.StatusOK {
			t.Errorf("allowed %s: got %d %.240s, want 200", ep, status, body)
		}
		checkAPINoCanary(t, "allowed "+ep.String(), body, rule.canariesAllowed...)
	}
	for _, tc := range []struct {
		label string
		url   string
	}{
		{"own issue", prefix + "/issues/" + e.ownID},
		{"allowed page", prefix + "/pages/" + e.allowedPage},
		{"own file", prefix + "/files/" + e.ownFile},
	} {
		status, body := e.w.call(endpoint{method: http.MethodGet, url: tc.url}, e.jobHeaders)
		if status != http.StatusOK {
			t.Errorf("allowed %s: got %d %.240s", tc.label, status, body)
		}
		checkAPINoCanary(t, "allowed "+tc.label, body)
	}
	// Secondary check: POST /projects/{id}/issues with foreign parent_id must fail.
	badBody, _ := json.Marshal(map[string]any{"title": "Bad child", "parent_id": e.foreignID})
	status, body := e.w.call(endpoint{method: http.MethodPost, url: prefix + "/projects/" + e.w.p + "/issues", body: badBody, kind: "application/json"}, e.jobHeaders)
	if status != http.StatusForbidden || !strings.Contains(body, `"code":"outside_scope"`) {
		t.Errorf("POST /projects/{id}/issues with foreign parent_id: got %d %.240s, want 403 outside_scope", status, body)
	}
}
