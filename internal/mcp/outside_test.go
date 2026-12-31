package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/emresimseeek/kura/internal/config"
	"github.com/emresimseeek/kura/internal/service"
	"github.com/emresimseeek/kura/internal/service/servicetest"
	"github.com/emresimseeek/kura/internal/store"
	"github.com/emresimseeek/kura/internal/store/storetest"
)

func outsideWorld(t *testing.T) *outsideEnv {
	t.Helper()
	ctx := t.Context()
	db := storetest.Empty(t, store.SQLite)
	must(0, db.Migrate(ctx))(t)
	cfg := config.Config{DataDir: t.TempDir(), BaseURL: "http://kura.test", MaxUploadBytes: 1 << 20, SecretKey: bytes.Repeat([]byte{7}, 32)}
	s := must(service.New(db, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), "test"))(t)
	s.HTTP = servicetest.LocalHTTP(t)

	_, token, err := s.Setup(ctx, service.SetupInput{Name: "Olga", Email: "olga@example.com", Password: "correct horse battery", Workspace: "Nova", Locale: "en"}, "", "")
	must(token, err)(t)
	owner := must(s.SessionActor(ctx, token, ""))(t)
	must(0, db.Q().Exec(ctx, `UPDATE users SET is_admin = TRUE WHERE id = ?`, owner.UserID))(t)
	owner.IsAdmin = true
	ws := must(s.Workspaces(ctx, owner))(t)[0].ID

	// Main project configured so a top team agent has every normal project capability.
	p := must(s.CreateProject(ctx, owner, ws, service.ProjectInput{
		Name:           ptr("Nova"),
		Key:            ptr("NOVA"),
		SprintsEnabled: ptr(true),
		AgentsRun:      ptr(true),
		AgentsRights:   ptr("full"),
		AgentsMerge:    ptr("top_agent"),
	}))(t)
	must(s.SetProjectMember(ctx, owner, p.ID, owner.UserID, "lead"))(t)
	must(s.UpdateProject(ctx, owner, p.ID, service.ProjectInput{AgentsReviewerID: ptr(owner.UserID)}))(t)
	// Enable reports so Handler would offer report_to_kura to non-confined callers.
	must(s.SetSettings(ctx, owner, service.SettingsInput{ReportsProjectID: &p.ID}))(t)

	var space string
	for _, sp := range must(s.Spaces(ctx, owner, ws))(t) {
		if sp.ProjectID != nil && *sp.ProjectID == p.ID {
			space = sp.ID
		}
	}

	// Second project the confined job cannot reach.
	otherProj := must(s.CreateProject(ctx, owner, ws, service.ProjectInput{
		Name: ptr("OUTSIDE_CANARY_OTHER_PROJ"), Key: ptr("OTH"),
	}))(t)
	otherIssue := must(s.CreateIssue(ctx, owner, otherProj.ID, service.IssueInput{
		Title: ptr("OUTSIDE_CANARY_OTHER_ISSUE"), Description: ptr("OUTSIDE_CANARY_OTHER_ISSUE_DESC"),
	}))(t)

	// Other person and another owner's connected program.
	otherUser := must(s.AddUser(ctx, "OUTSIDE_CANARY_PERSON", "canary.person@example.com", "correct horse battery", false))(t)
	must(0, db.Q().Exec(ctx, `INSERT INTO workspace_members (workspace_id, user_id, role, joined_at) VALUES (?, ?, 'member', 1)`, ws, otherUser.ID))(t)
	must(s.SetProjectMember(ctx, owner, p.ID, otherUser.ID, "member"))(t)
	otherActor := service.Actor{UserID: otherUser.ID, Name: otherUser.Name, Kind: "human", Via: "web", SessionID: "other-sess"}
	otherProg := must(s.CreateAgent(ctx, otherActor, ws, "OUTSIDE_CANARY_OTHER_PROG"))(t)
	must(s.SetProjectMember(ctx, owner, p.ID, otherProg.User.ID, "member"))(t)

	// Owner's managing connected program (explicitly reachable via message_agent on own non-outside issue).
	mgrProg := must(s.CreateAgent(ctx, owner, ws, "OwnerMgrProg"))(t)
	must(s.SetProjectMember(ctx, owner, p.ID, mgrProg.User.ID, "lead"))(t)

	// Runner team: lead (top agent, runs the confined job) and worker (below lead).
	lead := must(s.CreateAgent(ctx, owner, ws, "Lead"))(t)
	worker := must(s.CreateAgent(ctx, owner, ws, "Worker"))(t)
	must(s.SetProjectMember(ctx, owner, p.ID, lead.User.ID, "member"))(t)
	must(s.SetProjectMember(ctx, owner, p.ID, worker.User.ID, "member"))(t)
	pairCode := must(s.CreateRunnerCode(ctx, owner))(t)
	paired := must(s.PairRunner(ctx, service.PairRunnerInput{Code: pairCode.Code, Name: "Box"}, "192.0.2.1"))(t)
	ra := must(s.RunnerActor(ctx, paired.Token, "192.0.2.1"))(t)
	// Use a direct agent actor for seeding worker-created records before runner setup takes effect.
	workerActor := service.Actor{UserID: worker.User.ID, Name: worker.User.Name, Kind: "agent", Via: "mcp", Scopes: []string{service.ScopeRead, service.ScopeWrite}}
	for _, id := range []string{lead.User.ID, worker.User.ID} {
		must(s.SetAgentSetup(ctx, owner, id, service.AgentSetupInput{
			RunnerID: &paired.Runner.ID, Program: "codex", Enabled: true, WorksFor: "owner", AtOnce: 2, MaxMinutes: 60,
		}))(t)
	}
	leadNode := must(s.CreateTeamNode(ctx, owner, p.ID, service.TeamNodeInput{Role: "Lead", AgentID: lead.User.ID}))(t)
	must(s.CreateTeamNode(ctx, owner, p.ID, service.TeamNodeInput{Role: "Worker", AgentID: worker.User.ID, ParentID: &leadNode.ID}))(t)

	// Allowed issue graph around an accepted error-source issue.
	allowedParent := must(s.CreateIssue(ctx, owner, p.ID, service.IssueInput{Title: ptr("Allowed parent")}))(t)
	allowedRel := must(s.CreateIssue(ctx, owner, p.ID, service.IssueInput{Title: ptr("Allowed related")}))(t)
	src := must(s.CreateErrorSource(ctx, owner, p.ID, service.ErrorSourceInput{Name: ptr("Prod")}))(t)
	ev := must(s.ReceiveError(ctx, src.Token, "198.51.100.55", []byte(`{"title":"External crash","body":"boom"}`)))(t)
	own := must(s.AcceptOutsideIssue(ctx, owner, ev.ID))(t)
	must(s.UpdateIssue(ctx, owner, own.ID, service.IssueInput{
		ParentID:    &allowedParent.ID,
		Priority:    ptr("medium"),
		Description: ptr("## What happens\nCrash\n\n## What should happen\nWorks\n\n## Steps to reproduce\nRun it\n"),
	}))(t)
	allowedChild := must(s.CreateIssue(ctx, owner, p.ID, service.IssueInput{Title: ptr("Allowed child"), ParentID: &own.ID}))(t)
	ownHumanRel := must(s.LinkIssue(ctx, owner, own.ID, "relates", allowedRel.ID))(t)
	ownFile := must(s.AddFile(ctx, owner, own.ID, "", "own.txt", strings.NewReader("own file ok")))(t)
	must(s.AddComment(ctx, owner, own.ID, "", "own comment ok", ""))(t)
	ownLink := must(s.AddIssueURL(ctx, owner, own.ID, service.IssueURLInput{URL: "https://example.com/own", Title: "Own link"}))(t)
	ownTime := must(s.AddTime(ctx, owner, own.ID, service.TimeInput{Seconds: ptr(int64(60)), Note: ptr("own time")}))(t)
	ownRelByWorker := must(s.LinkIssue(ctx, workerActor, own.ID, "relates", allowedChild.ID))(t)

	// Foreign issues and resources in the same project carrying canary text.
	foreign := must(s.CreateIssue(ctx, owner, p.ID, service.IssueInput{
		Title:       ptr("OUTSIDE_CANARY_ISSUE_TITLE"),
		Description: ptr("OUTSIDE_CANARY_ISSUE_DESC"),
		Handover:    &service.HandoverInput{Done: "OUTSIDE_CANARY_HANDOVER"},
	}))(t)
	foreign2 := must(s.CreateIssue(ctx, owner, p.ID, service.IssueInput{
		Title: ptr("OUTSIDE_CANARY_ISSUE2_TITLE"),
	}))(t)
	agentLinked := must(s.CreateIssue(ctx, owner, p.ID, service.IssueInput{
		Title: ptr("OUTSIDE_CANARY_AGENT_LINKED"), Description: ptr("OUTSIDE_CANARY_AGENT_LINKED_DESC"),
	}))(t)
	must(0, db.Q().Exec(ctx, `INSERT INTO issue_links (id, source_id, target_id, kind, created_by, created_at) VALUES (?, ?, ?, 'relates', ?, 1)`,
		store.NewID(), own.ID, agentLinked.ID, worker.User.ID))(t)
	// Worker-created relation between two foreign issues (Lead would be able to remove it without confinement).
	foreignWorkerRel := must(s.LinkIssue(ctx, workerActor, foreign.ID, "blocks", foreign2.ID))(t)
	foreignComment := must(s.AddComment(ctx, owner, foreign.ID, "", "OUTSIDE_CANARY_COMMENT", ""))(t)
	// Lead's own comment and time entry on foreign issue (editable/deletable without confinement).
	leadForeignCommentID := store.NewID()
	must(0, db.Q().Exec(ctx, `INSERT INTO comments (id, issue_id, author_id, body, created_at) VALUES (?, ?, ?, 'OUTSIDE_CANARY_LEAD_COMMENT', 1)`,
		leadForeignCommentID, foreign.ID, lead.User.ID))(t)
	leadForeignTimeID := store.NewID()
	must(0, db.Q().Exec(ctx, `INSERT INTO time_entries (id, issue_id, user_id, seconds, note, started_at, created_at) VALUES (?, ?, ?, 60, 'OUTSIDE_CANARY_TIME', 1, 1)`,
		leadForeignTimeID, foreign.ID, lead.User.ID))(t)
	foreignLink := must(s.AddIssueURL(ctx, owner, foreign.ID, service.IssueURLInput{URL: "https://example.com/OUTSIDE_CANARY_URL", Title: "OUTSIDE_CANARY_URL_TITLE"}))(t)
	foreignFile := must(s.AddFile(ctx, owner, foreign.ID, "", "canary.txt", strings.NewReader("OUTSIDE_CANARY_FILE_BODY")))(t)
	foreignTrashed := must(s.CreateIssue(ctx, owner, p.ID, service.IssueInput{Title: ptr("OUTSIDE_CANARY_TRASH_ISSUE")}))(t)
	must(0, s.DeleteIssue(ctx, owner, foreignTrashed.ID, false))(t)

	// Foreign job, summary, conversation, question, and plan.
	foreignJobID := store.NewID()
	must(0, db.Q().Exec(ctx, `INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, created_at)
		VALUES (?, ?, ?, ?, ?, 'codex', 'assigned', 'done', 1, 'OUTSIDE_CANARY_JOB_SUMMARY', 1)`,
		foreignJobID, worker.User.ID, foreign.ID, p.ID, paired.Runner.ID))(t)
	foreignOpenJobID := store.NewID()
	must(0, db.Q().Exec(ctx, `INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, created_at)
		VALUES (?, ?, ?, ?, ?, 'codex', 'assigned', 'queued', 0, '', 2)`,
		foreignOpenJobID, worker.User.ID, foreign2.ID, p.ID, paired.Runner.ID))(t)
	foreignConvComment := store.NewID()
	convA, convB := worker.User.ID, otherProg.User.ID
	if convB < convA {
		convA, convB = convB, convA
	}
	must(0, db.Q().Exec(ctx, `INSERT INTO comments (id, issue_id, author_id, agent_message, to_agent_id, message_waits, body, created_at) VALUES (?, ?, ?, TRUE, ?, TRUE, 'OUTSIDE_CANARY_CONV', 1)`,
		foreignConvComment, foreign.ID, worker.User.ID, otherProg.User.ID))(t)
	must(0, db.Q().Exec(ctx, `INSERT INTO agent_conversations (issue_id, agent_a, agent_b, project_id, last_comment_id, last_from_id, last_to_id, last_at, waits_since) VALUES (?, ?, ?, ?, ?, ?, ?, 1, 1)`,
		foreign.ID, convA, convB, p.ID, foreignConvComment, worker.User.ID, otherProg.User.ID))(t)
	must(0, db.Q().Exec(ctx, `UPDATE issues SET assignee_id = ? WHERE id = ?`, worker.User.ID, foreign.ID))(t)
	foreignQuestion := must(s.AskQuestion(ctx, workerActor, foreign.ID, service.QuestionInput{Body: "OUTSIDE_CANARY_QUESTION", Options: []string{"A", "B"}}))(t)
	foreignPlanIssue := must(s.CreateIssue(ctx, owner, p.ID, service.IssueInput{Title: ptr("OUTSIDE_CANARY_PLAN_ISSUE")}))(t)
	must(0, db.Q().Exec(ctx, `UPDATE issues SET assignee_id = ? WHERE id = ?`, worker.User.ID, foreignPlanIssue.ID))(t)
	foreignPlan := must(s.AskQuestion(ctx, workerActor, foreignPlanIssue.ID, service.QuestionInput{Plan: "OUTSIDE_CANARY_PLAN"}))(t)
	// Mention lead on own issue, foreign issue, foreign2 (already read), and foreign page.
	must(s.AddComment(ctx, owner, own.ID, "", "[@Lead](/u/"+lead.User.ID+") own ping", ""))(t)
	must(s.AddComment(ctx, owner, foreign.ID, "", "[@Lead](/u/"+lead.User.ID+") OUTSIDE_CANARY_NOTIF", ""))(t)
	must(s.AddComment(ctx, owner, foreign2.ID, "", "[@Lead](/u/"+lead.User.ID+") OUTSIDE_CANARY_READ_NOTIF", ""))(t)

	// Ready foreign issue (todo status, unassigned, not outside) for claim_task without task_id.
	var todoStatusID string
	for _, st := range p.Statuses {
		if st.Category == "todo" && !st.WaitsForPerson {
			todoStatusID = st.ID
			break
		}
	}
	if todoStatusID == "" {
		t.Fatal("expected a todo status that does not wait for a person")
	}
	foreignReady := must(s.CreateIssue(ctx, owner, p.ID, service.IssueInput{
		Title:    ptr("OUTSIDE_CANARY_READY_ISSUE"),
		StatusID: &todoStatusID,
	}))(t)

	// Pages: one human-linked allowed page, plus unlinked, agent-linked, mention-linked, and trashed canary pages.
	allowedPage := must(s.CreatePage(ctx, owner, space, service.NewPageInput{Title: "Allowed page", Body: ptr("allowed page ok")}))(t)
	must(0, s.LinkPageIssue(ctx, owner, allowedPage.ID, own.ID))(t)
	foreignPage := must(s.CreatePage(ctx, owner, space, service.NewPageInput{Title: "OUTSIDE_CANARY_PAGE_TITLE", Body: ptr("OUTSIDE_CANARY_PAGE_V1")}))(t)
	must(s.UpdatePage(ctx, owner, foreignPage.ID, service.PageInput{Body: ptr("OUTSIDE_CANARY_PAGE_BODY")}))(t)
	must(s.AddComment(ctx, owner, "", foreignPage.ID, "[@Lead](/u/"+lead.User.ID+") OUTSIDE_CANARY_PAGE_COMMENT", ""))(t)
	agentPage := must(s.CreatePage(ctx, owner, space, service.NewPageInput{Title: "OUTSIDE_CANARY_AGENT_PAGE", Body: ptr("OUTSIDE_CANARY_AGENT_PAGE_BODY")}))(t)
	must(0, db.Q().Exec(ctx, `INSERT INTO page_issues (page_id, issue_id, origin, created_by, created_at) VALUES (?, ?, 'manual', ?, 1)`,
		agentPage.ID, own.ID, worker.User.ID))(t)
	mentionPage := must(s.CreatePage(ctx, owner, space, service.NewPageInput{Title: "OUTSIDE_CANARY_MENTION_PAGE", Body: ptr("OUTSIDE_CANARY_MENTION_BODY")}))(t)
	must(0, db.Q().Exec(ctx, `INSERT INTO page_issues (page_id, issue_id, origin, created_at) VALUES (?, ?, 'mention', 1)`,
		mentionPage.ID, own.ID))(t)
	trashedPage := must(s.CreatePage(ctx, owner, space, service.NewPageInput{Title: "OUTSIDE_CANARY_TRASH_PAGE", Body: ptr("OUTSIDE_CANARY_TRASH_PAGE_BODY")}))(t)
	must(0, s.DeletePage(ctx, owner, trashedPage.ID, false))(t)
	pageTpl := must(s.CreateTemplate(ctx, owner, ws, service.TemplateInput{ProjectID: &p.ID, Name: ptr("OUTSIDE_CANARY_TEMPLATE"), Body: ptr("OUTSIDE_CANARY_TEMPLATE_BODY")}))(t)
	issueTplID := store.NewID()
	must(0, db.Q().Exec(ctx, `INSERT INTO issue_templates (id, project_id, name, name_key, title, rank, created_at, updated_at)
		VALUES (?, ?, 'OUTSIDE_CANARY_ITPL', 'outside_canary_itpl', 'OUTSIDE_CANARY_ITPL_TITLE', 'a', 1, 1)`, issueTplID, p.ID))(t)

	notifID := func(col, val string) string {
		t.Helper()
		var id string
		must(0, db.Q().Get(ctx, &id, `SELECT n.id FROM notifications n JOIN events e ON e.id = n.event_id WHERE n.user_id = ? AND e.`+col+` = ? ORDER BY n.id DESC LIMIT 1`, lead.User.ID, val))(t)
		return id
	}
	ownNotif := notifID("issue_id", own.ID)
	foreignNotif := notifID("issue_id", foreign.ID)
	foreignPageNotif := notifID("page_id", foreignPage.ID)

	// Labels, sprints, releases, filters, automations, short links.
	label := must(s.CreateLabel(ctx, owner, ws, service.LabelInput{Name: ptr("Urgent")}))(t)
	sprint := must(s.CreateSprint(ctx, owner, p.ID, service.SprintInput{Name: ptr("OUTSIDE_CANARY_SPRINT"), Goal: ptr("OUTSIDE_CANARY_SPRINT_GOAL"), StartDate: ptr("2026-01-01"), EndDate: ptr("2026-01-14")}))(t)
	must(s.UpdateIssue(ctx, owner, foreign.ID, service.IssueInput{SprintID: &sprint.ID}))(t)
	release := must(s.CreateRelease(ctx, owner, p.ID, service.ReleaseInput{Name: ptr("OUTSIDE_CANARY_RELEASE"), Notes: ptr("OUTSIDE_CANARY_RELEASE_NOTES")}))(t)
	must(s.SetReleaseIssues(ctx, owner, release.ID, service.ReleaseIssuesInput{Add: []string{foreign.ID}}))(t)
	filter := must(s.CreateFilter(ctx, owner, ws, service.FilterInput{
		ProjectID: &p.ID, Name: ptr("OUTSIDE_CANARY_FILTER"), IsShared: ptr(true), Query: &map[string]string{"q": "OUTSIDE_CANARY_FILTER_Q"},
	}))(t)
	auto := must(s.CreateAutomation(ctx, owner, p.ID, service.AutomationInput{
		Name:    ptr("OUTSIDE_CANARY_AUTOMATION"),
		Trigger: &service.AutomationTrigger{On: "issue.created"},
		Actions: &[]service.AutomationAction{{Do: "comment", Text: "OUTSIDE_CANARY_AUTO_TEXT"}},
	}))(t)
	must(s.CreateShortLink(ctx, owner, "/i/"+foreign.ID))(t)

	// Brain notes for lead: one in NOVA (allowed), one in OTHER (foreign canary).
	ownBrainID := store.NewID()
	otherBrainID := store.NewID()
	must(0, db.Q().Exec(ctx, `INSERT INTO brain_pages (id, agent_id, project_id, kind, title, body, revision, created_by, updated_by, created_at, updated_at)
		VALUES (?, ?, ?, 'note', 'Own note', 'brain note ok', 1, ?, ?, 1, 1)`, ownBrainID, lead.User.ID, p.ID, owner.UserID, owner.UserID))(t)
	must(0, db.Q().Exec(ctx, `INSERT INTO brain_pages (id, agent_id, project_id, kind, title, body, revision, created_by, updated_by, created_at, updated_at)
		VALUES (?, ?, ?, 'note', 'OUTSIDE_CANARY_OTHER_BRAIN', 'OUTSIDE_CANARY_OTHER_BRAIN_BODY', 1, ?, ?, 1, 1)`, otherBrainID, lead.User.ID, otherProj.ID, owner.UserID, owner.UserID))(t)

	// Assign own issue to Lead and hand out the real runner job key (disable worker briefly so only Lead's own job is polled).
	must(0, db.Q().Exec(ctx, `UPDATE agent_setups SET enabled = FALSE WHERE agent_id = ?`, worker.User.ID))(t)
	must(s.UpdateIssue(ctx, owner, own.ID, service.IssueInput{AssigneeID: &lead.User.ID}))(t)
	must(s.UpdateWorkspace(ctx, owner, ws, service.WorkspaceInput{StandardsEnabled: ptr(true)}))(t)
	poll := must(s.PollRunner(ctx, ra, service.RunnerPollInput{Instance: "i1", Free: 1}))(t)
	must(0, db.Q().Exec(ctx, `UPDATE agent_setups SET enabled = TRUE WHERE agent_id = ?`, worker.User.ID))(t)
	if len(poll.Jobs) != 1 || poll.Jobs[0].Issue.ID != own.ID {
		t.Fatalf("expected 1 job for own issue %s, got %+v", own.ID, poll.Jobs)
	}
	rj := poll.Jobs[0]
	must(s.PollRunner(ctx, ra, service.RunnerPollInput{
		Instance: "i1", Running: []service.RunnerRunningRef{{Job: rj.ID, Attempt: rj.Attempt}}, Free: 0,
	}))(t)
	jobKey := must(s.KeyActor(ctx, rj.Key, "mcp", ""))(t)
	if jobKey.JobID != rj.ID || !jobKey.JobOutside {
		t.Fatalf("expected confined job actor, got %+v", jobKey)
	}

	// Real Handler client (offers only what a confined job key should see).
	realSrv := httptest.NewServer(Handler(s, func(context.Context) service.Actor { return jobKey }))
	t.Cleanup(realSrv.Close)
	realSession := must(sdk.NewClient(&sdk.Implementation{Name: "test"}, nil).Connect(ctx, &sdk.StreamableClientTransport{Endpoint: realSrv.URL}, nil))(t)
	t.Cleanup(func() { realSession.Close() })

	// Full toolset server carrying the same confined actor (to test unoffered tools at service level too).
	allSDK := newServer(s, sdk.NewSchemaCache(), true, true, true, true)
	allStream := sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return allSDK }, &sdk.StreamableHTTPOptions{
		Stateless: true, JSONResponse: true, DisableLocalhostProtection: true,
	})
	allSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ri := requestInfo{actor: jobKey, agent: r.UserAgent()}
		allStream.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), requestKey{}, ri)))
	}))
	t.Cleanup(allSrv.Close)
	allSession := must(sdk.NewClient(&sdk.Implementation{Name: "test"}, nil).Connect(ctx, &sdk.StreamableClientTransport{Endpoint: allSrv.URL}, nil))(t)
	t.Cleanup(func() { allSession.Close() })

	return &outsideEnv{
		s: s, db: db, owner: owner, ws: ws, p: p, space: space, otherProj: otherProj, otherIssue: otherIssue.Issue,
		otherUser: otherUser.ID, otherProg: otherProg.User.ID, mgrProg: mgrProg.User.ID,
		lead: lead.User.ID, worker: worker.User.ID,
		own: own.Issue, allowedParent: allowedParent.Issue, allowedChild: allowedChild.Issue, allowedRel: allowedRel.Issue,
		ownHumanRel: ownHumanRel.ID, ownRelByWorker: ownRelByWorker.ID, ownFile: ownFile.ID, ownLink: ownLink.ID, ownTime: ownTime.ID,
		foreign: foreign.Issue, foreign2: foreign2.Issue, foreignReady: foreignReady.Issue, agentLinked: agentLinked.Issue, foreignTrashed: foreignTrashed.Issue,
		foreignWorkerRel: foreignWorkerRel.ID, foreignComment: foreignComment.ID, leadForeignComment: leadForeignCommentID,
		leadForeignTime: leadForeignTimeID, foreignLink: foreignLink.ID, foreignFile: foreignFile.ID,
		foreignJob: foreignJobID, foreignOpenJob: foreignOpenJobID,
		foreignQuestion: foreignQuestion.ID, foreignPlanIssue: foreignPlanIssue.ID, foreignPlan: foreignPlan.ID,
		ownNotif: ownNotif, foreignNotif: foreignNotif, foreignPageNotif: foreignPageNotif,
		allowedPage: allowedPage.ID, foreignPage: foreignPage.ID, agentPage: agentPage.ID, mentionPage: mentionPage.ID, trashedPage: trashedPage.ID,
		pageTpl: pageTpl.ID, label: label.ID, sprint: sprint.ID, release: release.ID, filter: filter.ID, auto: auto.ID,
		ownBrain: ownBrainID, otherBrain: otherBrainID,
		jobKey: jobKey, real: client{t, realSession}, full: client{t, allSession},
	}
}

type outsideEnv struct {
	s                  *service.Service
	db                 *store.DB
	owner              service.Actor
	ws                 string
	p                  service.ProjectDetail
	space              string
	otherProj          service.ProjectDetail
	otherIssue         service.Issue
	otherUser          string
	otherProg          string
	mgrProg            string
	lead               string
	worker             string
	own                service.Issue
	allowedParent      service.Issue
	allowedChild       service.Issue
	allowedRel         service.Issue
	ownHumanRel        string
	ownRelByWorker     string
	ownFile            string
	ownLink            string
	ownTime            string
	foreign            service.Issue
	foreign2           service.Issue
	foreignReady       service.Issue
	agentLinked        service.Issue
	foreignTrashed     service.Issue
	foreignWorkerRel   string
	foreignComment     string
	leadForeignComment string
	leadForeignTime    string
	foreignLink        string
	foreignFile        string
	foreignJob         string
	foreignOpenJob     string
	foreignQuestion    string
	foreignPlanIssue   string
	foreignPlan        string
	ownNotif           string
	foreignNotif       string
	foreignPageNotif   string
	allowedPage        string
	foreignPage        string
	agentPage          string
	mentionPage        string
	trashedPage        string
	pageTpl            string
	label              string
	sprint             string
	release            string
	filter             string
	auto               string
	ownBrain           string
	otherBrain         string
	jobKey             service.Actor
	real               client
	full               client
}

// outsideDump returns a deterministic database snapshot excluding API-key audit
// bookkeeping and the async agent_seen_at heartbeat column on issues.
func (e *outsideEnv) dump(t *testing.T) string {
	t.Helper()
	must(0, e.s.FlushCalls(t.Context()))(t)
	var out strings.Builder
	must(0, e.db.Dump(t.Context(), &out))(t)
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

func canaryToken(s string) string {
	end := len("OUTSIDE_CANARY_")
	for end < len(s) {
		c := s[end]
		if (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' {
			end++
			continue
		}
		break
	}
	return s[:end]
}

// foreignDump snapshots core tables whose rows must not be modified by allowed
// confined calls (excluding notifications checked per-row and own issue heartbeats/links).
func (e *outsideEnv) foreignDump(t *testing.T) string {
	t.Helper()
	must(0, e.s.FlushCalls(t.Context()))(t)
	var out strings.Builder
	must(0, e.db.Dump(t.Context(), &out))(t)
	keep := map[string]bool{
		"issues": true, "pages": true, "comments": true, "issue_links": true,
		"files": true, "time_entries": true, "agent_jobs": true, "questions": true,
		"saved_filters": true, "pinned_filters": true, "page_templates": true,
		"issue_templates": true, "sprints": true, "releases": true, "labels": true,
		"brain_pages": true, "brain_pins": true, "brain_changes": true,
		"agent_proposals": true, "planned_work": true, "project_env": true,
	}
	var lines []string
	table := ""
	idCol := -1
	seenCol := -1
	for line := range strings.Lines(out.String()) {
		if strings.HasPrefix(line, `{"table":`) {
			var hdr struct {
				Table   string   `json:"table"`
				Columns []string `json:"columns"`
			}
			_ = json.Unmarshal([]byte(line), &hdr)
			table = hdr.Table
			idCol = -1
			seenCol = -1
			if table == "issues" {
				idCol = slices.Index(hdr.Columns, "id")
				seenCol = slices.Index(hdr.Columns, "agent_seen_at")
			}
			if !keep[table] {
				continue
			}
		} else if !keep[table] {
			continue
		} else {
			if table == "issues" && (idCol >= 0 || seenCol >= 0) {
				var row []any
				if err := json.Unmarshal([]byte(line), &row); err == nil {
					if idCol >= 0 && idCol < len(row) && row[idCol] == e.own.ID {
						continue
					}
					if seenCol >= 0 && seenCol < len(row) {
						row[seenCol] = nil
						if b, err := json.Marshal(row); err == nil {
							line = string(b) + "\n"
						}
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

func (e *outsideEnv) notifIsRead(t *testing.T, id string) bool {
	t.Helper()
	var readAt *int64
	must(0, e.db.Q().Get(t.Context(), &readAt, `SELECT read_at FROM notifications WHERE id = ?`, id))(t)
	return readAt != nil
}

func checkNoCanary(t *testing.T, label, text string, allowed ...string) {
	t.Helper()
	var parts []struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal([]byte(text), &parts); err == nil && len(parts) > 0 {
		text = parts[0].Text
	}
	rest := text
	for {
		idx := strings.Index(rest, "OUTSIDE_CANARY_")
		if idx < 0 {
			return
		}
		found := canaryToken(rest[idx:])
		if !slices.Contains(allowed, found) {
			t.Errorf("%s leaked canary text %q in: %.400s", label, found, text)
			return
		}
		rest = rest[idx+len(found):]
	}
}

func hasCode(text string, codes []string) bool {
	var parts []struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal([]byte(text), &parts); err == nil && len(parts) > 0 {
		text = parts[0].Text
	}
	for _, code := range codes {
		if strings.HasPrefix(text, code+": ") {
			return true
		}
	}
	return false
}

func TestConfinedJobEveryTool(t *testing.T) {
	t.Parallel()
	e := outsideWorld(t)

	// Decide every tool known to the server: refused or allowed, plus whether Handler hides it.
	type toolRule struct {
		args        map[string]any
		allow       bool
		codes       []string
		unoffered   bool
		mustContain []string
		// canariesAllowed names intentionally shared non-issue labels/names if any.
		canariesAllowed []string
	}
	rules := map[string]toolRule{
		// Identity & workspace directory.
		"whoami":                 {args: map[string]any{}, allow: true, mustContain: []string{e.jobKey.Name}},
		"list_workspaces":        {args: map[string]any{}, allow: true, mustContain: []string{"Nova"}},
		"list_workspace_members": {args: map[string]any{}, allow: true, mustContain: []string{"Lead"}, canariesAllowed: []string{"OUTSIDE_CANARY_PERSON", "OUTSIDE_CANARY_OTHER_PROG"}},
		"list_projects":          {args: map[string]any{}, allow: true, mustContain: []string{e.p.Key}},
		"get_project":            {args: map[string]any{"project": e.p.Key}, allow: true, mustContain: []string{e.p.Key}, canariesAllowed: []string{"OUTSIDE_CANARY_PERSON", "OUTSIDE_CANARY_OTHER_PROG", "OUTSIDE_CANARY_SPRINT", "OUTSIDE_CANARY_RELEASE"}},
		"create_project":         {args: map[string]any{"name": "BlockedProj", "key": "BLK"}, codes: []string{"outside_scope", "forbidden"}},
		"update_project":         {args: map[string]any{"project": e.p.Key, "description": "tampered"}, codes: []string{"outside_scope", "forbidden"}},
		"list_workspace_labels":  {args: map[string]any{}, allow: true, mustContain: []string{"Urgent"}},
		"create_label":           {args: map[string]any{"name": "BlockedLbl"}, codes: []string{"outside_scope"}},
		"update_label":           {args: map[string]any{"label": e.label, "name": "TamperedLbl"}, codes: []string{"outside_scope"}},
		"delete_label":           {args: map[string]any{"label": e.label}, codes: []string{"outside_scope", "forbidden"}, unoffered: true},

		// Tasks.
		"get_task":               {args: map[string]any{"task_id": e.foreign.ID}, codes: []string{"outside_scope"}},
		"list_tasks":             {args: map[string]any{"project": e.p.Key}, allow: true, mustContain: []string{e.own.Key}},
		"create_task":            {args: map[string]any{"project": e.p.Key, "title": "Bad child", "parent": e.foreign.ID}, codes: []string{"outside_scope"}},
		"update_task":            {args: map[string]any{"task_id": e.foreign.ID, "title": "tampered"}, codes: []string{"outside_scope"}},
		"duplicate_task":         {args: map[string]any{"task_id": e.foreign.ID}, codes: []string{"outside_scope"}},
		"update_tasks":           {args: map[string]any{"task_ids": []string{e.foreign.ID}, "priority": "high"}, allow: true, mustContain: []string{"outside_scope"}},
		"add_task_link":          {args: map[string]any{"task_id": e.foreign.ID, "url": "https://example.com/bad"}, codes: []string{"outside_scope"}},
		"update_task_link":       {args: map[string]any{"link_id": e.foreignLink, "title": "tampered"}, codes: []string{"outside_scope"}},
		"delete_task_link":       {args: map[string]any{"link_id": e.foreignLink}, codes: []string{"outside_scope", "forbidden"}, unoffered: true},
		"update_task_status":     {args: map[string]any{"task_id": e.foreign.ID, "status": "In Progress"}, codes: []string{"outside_scope"}},
		"update_task_assignee":   {args: map[string]any{"task_id": e.foreign.ID, "assignee": "me"}, codes: []string{"outside_scope"}},
		"move_task":              {args: map[string]any{"task_id": e.own.ID, "project": e.otherProj.Key}, codes: []string{"outside_scope", "not_found", "invalid"}},
		"delete_task":            {args: map[string]any{"task_id": e.foreign.ID}, codes: []string{"outside_scope", "forbidden"}, unoffered: true},
		"attach_label_to_task":   {args: map[string]any{"task_id": e.foreign.ID, "label": "Urgent"}, codes: []string{"outside_scope"}},
		"detach_label_from_task": {args: map[string]any{"task_id": e.foreign.ID, "label": "Urgent"}, codes: []string{"outside_scope"}},
		"create_task_relation":   {args: map[string]any{"task_id": e.own.ID, "relation": "relates", "target_task_id": e.foreign.ID}, codes: []string{"outside_scope"}},
		"get_task_relations":     {args: map[string]any{"task_id": e.foreign.ID}, codes: []string{"outside_scope"}},
		"delete_task_relation":   {args: map[string]any{"relation_id": e.foreignWorkerRel}, codes: []string{"outside_scope"}, unoffered: true},
		"claim_task":             {args: map[string]any{"task_id": e.foreign.ID}, codes: []string{"outside_scope"}},

		// Comments, activity, time, notifications, search.
		"create_task_comment":     {args: map[string]any{"task_id": e.foreign.ID, "body": "tampered"}, codes: []string{"outside_scope"}},
		"list_task_comments":      {args: map[string]any{"task_id": e.foreign.ID}, codes: []string{"outside_scope"}},
		"update_task_comment":     {args: map[string]any{"comment_id": e.leadForeignComment, "body": "tampered"}, codes: []string{"outside_scope"}},
		"delete_task_comment":     {args: map[string]any{"comment_id": e.leadForeignComment}, codes: []string{"outside_scope", "forbidden"}, unoffered: true},
		"list_task_activity":      {args: map[string]any{"task_id": e.foreign.ID}, codes: []string{"outside_scope"}},
		"list_activity":           {args: map[string]any{"project": e.p.Key}, allow: true},
		"create_time_entry":       {args: map[string]any{"task_id": e.foreign.ID, "minutes": 5}, codes: []string{"outside_scope"}},
		"update_time_entry":       {args: map[string]any{"time_entry_id": e.leadForeignTime, "note": "tampered"}, codes: []string{"outside_scope"}},
		"list_task_time_entries":  {args: map[string]any{"task_id": e.foreign.ID}, codes: []string{"outside_scope"}},
		"list_notifications":      {args: map[string]any{"project": e.p.Key}, allow: true},
		"mark_notifications_read": {args: map[string]any{"all": true}, allow: true},
		"search":                  {args: map[string]any{"query": "OUTSIDE_CANARY", "project": e.p.Key}, allow: true},

		// Pages.
		"list_pages":          {args: map[string]any{"project": e.p.Key}, allow: true, mustContain: []string{"Allowed page"}},
		"get_page":            {args: map[string]any{"page_id": e.foreignPage}, codes: []string{"outside_scope"}},
		"create_page":         {args: map[string]any{"project": e.p.Key, "title": "Blocked page", "body": "nope"}, codes: []string{"outside_scope", "forbidden"}},
		"update_page":         {args: map[string]any{"page_id": e.foreignPage, "body": "tampered"}, codes: []string{"outside_scope"}},
		"move_page":           {args: map[string]any{"page_id": e.foreignPage, "after_page_id": ""}, codes: []string{"outside_scope"}},
		"link_page_to_task":   {args: map[string]any{"page_id": e.foreignPage, "task_id": e.own.ID}, codes: []string{"outside_scope"}},
		"list_page_versions":  {args: map[string]any{"page_id": e.foreignPage}, codes: []string{"outside_scope"}},
		"list_page_comments":  {args: map[string]any{"page_id": e.foreignPage}, codes: []string{"outside_scope"}},
		"create_page_comment": {args: map[string]any{"page_id": e.foreignPage, "body": "tampered"}, codes: []string{"outside_scope"}},

		// Planning, releases, filters, automations, standards.
		"list_sprints":          {args: map[string]any{"project": e.p.Key}, allow: true, canariesAllowed: []string{"OUTSIDE_CANARY_SPRINT"}},
		"create_sprint":         {args: map[string]any{"project": e.p.Key, "name": "BlockedSprint"}, codes: []string{"outside_scope"}},
		"update_sprint":         {args: map[string]any{"project": e.p.Key, "sprint": e.sprint, "name": "TamperedSprint"}, codes: []string{"outside_scope"}},
		"start_sprint":          {args: map[string]any{"project": e.p.Key, "sprint": e.sprint}, codes: []string{"outside_scope"}},
		"close_sprint":          {args: map[string]any{"project": e.p.Key, "sprint": e.sprint}, codes: []string{"outside_scope"}},
		"get_sprint_report":     {args: map[string]any{"project": e.p.Key, "sprint": e.sprint}, codes: []string{"outside_scope"}},
		"get_usage_report":      {args: map[string]any{"project": e.p.Key}, codes: []string{"outside_scope"}},
		"list_releases":         {args: map[string]any{"project": e.p.Key}, allow: true, canariesAllowed: []string{"OUTSIDE_CANARY_RELEASE"}},
		"get_release":           {args: map[string]any{"project": e.p.Key, "release": e.release}, codes: []string{"outside_scope"}},
		"save_release":          {args: map[string]any{"project": e.p.Key, "name": "9.9.9"}, codes: []string{"outside_scope"}},
		"publish_release":       {args: map[string]any{"project": e.p.Key, "release": e.release}, codes: []string{"outside_scope"}},
		"list_filters":          {args: map[string]any{"project": e.p.Key}, allow: true, canariesAllowed: []string{"OUTSIDE_CANARY_FILTER"}},
		"save_filter":           {args: map[string]any{"project": e.p.Key, "name": "BlockedFilter", "query": map[string]string{"priority": "high"}}, codes: []string{"outside_scope"}},
		"list_automations":      {args: map[string]any{"project": e.p.Key}, codes: []string{"outside_scope", "forbidden"}},
		"save_automation":       {args: map[string]any{"project": e.p.Key, "rule": map[string]any{"name": "BadRule", "trigger": map[string]any{"on": "issue.created"}, "actions": []any{map[string]any{"do": "comment", "text": "x"}}}}, codes: []string{"outside_scope", "forbidden"}},
		"get_project_standards": {args: map[string]any{"project": e.p.Key}, allow: true, canariesAllowed: []string{"OUTSIDE_CANARY_TEMPLATE", "OUTSIDE_CANARY_ITPL"}},
		"save_page_template":    {args: map[string]any{"project": e.p.Key, "name": "BlockedTpl", "body": "x"}, codes: []string{"outside_scope"}},

		// Files, trash, watch, short links, items.
		"get_file":       {args: map[string]any{"file": e.foreignFile}, codes: []string{"outside_scope"}},
		"prepare_upload": {args: map[string]any{"task_id": e.foreign.ID, "name": "bad.txt", "size": 5}, codes: []string{"outside_scope"}},
		"list_trash":     {args: map[string]any{}, allow: true},
		"restore_item":   {args: map[string]any{"task_id": e.foreignTrashed.ID}, codes: []string{"outside_scope"}},
		"watch":          {args: map[string]any{"task_id": e.foreign.ID}, codes: []string{"outside_scope"}},
		"delete_item":    {args: map[string]any{"kind": "page", "id": e.foreignPage}, codes: []string{"outside_scope", "forbidden"}, unoffered: true},
		"short_link":     {args: map[string]any{"path": e.foreign.ID}, codes: []string{"outside_scope"}},

		"jira_import": {args: map[string]any{"do": "progress"}, codes: []string{"outside_scope"}},

		// Questions, plans, conversations, team, builds, paths.
		"ask_question":       {args: map[string]any{"task_id": e.foreign.ID, "question": "Bad?", "options": []string{"A", "B"}}, codes: []string{"outside_scope"}},
		"answer_question":    {args: map[string]any{"question_id": e.foreignQuestion, "answer": "Tampered"}, codes: []string{"outside_scope"}},
		"decide_plan":        {args: map[string]any{"question_id": e.foreignPlan, "decision": "approve"}, codes: []string{"outside_scope"}},
		"list_conversations": {args: map[string]any{"tab": "others", "project": e.p.Key}, allow: true},
		"team_status":        {args: map[string]any{"project": e.p.Key}, allow: true},
		"get_job_summary":    {args: map[string]any{"task_id": e.foreign.ID, "job_id": e.foreignJob}, codes: []string{"outside_scope"}},
		"stop_agent_job":     {args: map[string]any{"task_id": e.foreign2.ID, "job_id": e.foreignOpenJob}, codes: []string{"outside_scope"}},
		"message_agent":      {args: map[string]any{"to": e.worker, "task": e.foreign.ID, "text": "tampered"}, codes: []string{"outside_scope"}},
		"propose_agent":      {args: map[string]any{"project": e.p.Key, "role": "Helper", "program": "codex"}, codes: []string{"outside_scope"}},
		"order_builds":       {args: map[string]any{"project": e.p.Key, "task_ids": []string{e.foreign.ID}}, codes: []string{"outside_scope"}},
		"open_paths":         {args: map[string]any{"project": e.p.Key}, codes: []string{"outside_scope"}},

		// Active-job tools: brain, review, merge, reports.
		"brain_read":         {args: map[string]any{"note_id": e.otherBrain}, codes: []string{"not_found", "outside_scope"}},
		"brain_search":       {args: map[string]any{"query": "OUTSIDE_CANARY"}, allow: true},
		"brain_change":       {args: map[string]any{"action": "add", "scope": "project", "issue": e.foreign.ID, "title": "Bad", "body": "Bad", "reason": "Bad"}, codes: []string{"outside_scope", "not_found"}},
		"review_task":        {args: map[string]any{"task_id": e.foreign.ID, "verdict": "ok"}, codes: []string{"forbidden", "outside_scope"}},
		"merge_pull_request": {args: map[string]any{"task_id": e.foreign.ID}, codes: []string{"forbidden", "outside_scope"}},
		"report_to_kura":     {args: map[string]any{"kind": "missing", "title": "Bad", "body": "Bad"}, codes: []string{"outside_scope", "forbidden"}, unoffered: true},
		"decline_report":     {args: map[string]any{"task_id": e.foreign.ID, "kind": "declined", "reason": "Bad"}, codes: []string{"forbidden", "outside_scope", "not_found"}},
	}

	// Verify the table covers the exact set of tools exposed by the server.
	allTools := e.full.tools()
	allNames := make([]string, 0, len(allTools))
	for _, tool := range allTools {
		allNames = append(allNames, tool.Name)
		if _, ok := rules[tool.Name]; !ok {
			t.Errorf("tool %q is missing from TestConfinedJobEveryTool table; decide whether a confined job may call it", tool.Name)
		}
	}
	for name := range rules {
		if !slices.Contains(allNames, name) {
			t.Errorf("stale tool %q in TestConfinedJobEveryTool table (not registered on server)", name)
		}
	}

	// Check which tools the real Handler offers to the confined job key.
	offered := map[string]bool{}
	for _, tool := range e.real.tools() {
		offered[tool.Name] = true
	}
	for name, rule := range rules {
		if rule.unoffered && offered[name] {
			t.Errorf("confined job key must not be offered %q", name)
		}
		if !rule.unoffered && !offered[name] {
			t.Errorf("expected confined job key to be offered %q", name)
		}
	}

	// Verify unoffered tools are also rejected at the real Handler boundary.
	beforeUnoffered := e.dump(t)
	for name, rule := range rules {
		if !rule.unoffered {
			continue
		}
		res, err := e.real.CallTool(t.Context(), &sdk.CallToolParams{Name: name, Arguments: rule.args})
		if err == nil && (res == nil || !res.IsError) {
			t.Errorf("real Handler allowed unoffered tool %q for confined job: %+v", name, res)
		}
	}
	if after := e.dump(t); after != beforeUnoffered {
		t.Error("calling unoffered tools over real Handler changed database state")
	}

	// Run every refused tool against the full toolset carrying the confined actor
	// so service-layer checks are verified even for unoffered tools.
	for _, name := range allNames {
		rule, ok := rules[name]
		if !ok || rule.allow {
			continue
		}
		before := e.dump(t)
		text, okCall := e.full.call(name, rule.args)
		if okCall {
			t.Errorf("refused tool %q succeeded for confined job: %s", name, text)
		} else if !hasCode(text, rule.codes) {
			t.Errorf("refused tool %q returned %s, want code in %v", name, text, rule.codes)
		}
		checkNoCanary(t, "refused "+name, text, rule.canariesAllowed...)
		if after := e.dump(t); after != before {
			diffDump(t, "refused MCP tool "+name, before, after)
		}
	}

	// Extra refused cases on secondary arguments and every delete_item kind.
	beforeExtra := e.dump(t)
	extraRefused := []struct {
		label string
		name  string
		args  map[string]any
		codes []string
	}{
		{"delete_task_relation on own worker rel", "delete_task_relation", map[string]any{"relation_id": e.ownRelByWorker}, []string{"outside_scope"}},
		{"delete_item page", "delete_item", map[string]any{"kind": "page", "id": e.foreignPage}, []string{"outside_scope", "forbidden"}},
		{"delete_item sprint", "delete_item", map[string]any{"kind": "sprint", "id": e.sprint}, []string{"outside_scope", "forbidden"}},
		{"delete_item release", "delete_item", map[string]any{"kind": "release", "id": e.release}, []string{"outside_scope", "forbidden"}},
		{"delete_item filter", "delete_item", map[string]any{"kind": "filter", "id": e.filter}, []string{"outside_scope", "forbidden"}},
		{"delete_item page_template", "delete_item", map[string]any{"kind": "page_template", "id": e.pageTpl}, []string{"outside_scope", "forbidden"}},
		{"delete_item time_entry", "delete_item", map[string]any{"kind": "time_entry", "id": e.leadForeignTime}, []string{"outside_scope", "forbidden"}},
		{"delete_item automation", "delete_item", map[string]any{"kind": "automation", "id": e.auto}, []string{"outside_scope", "forbidden"}},
		{"delete_item file", "delete_item", map[string]any{"kind": "file", "id": e.foreignFile}, []string{"outside_scope", "forbidden"}},
		{"get_task agent-linked issue", "get_task", map[string]any{"task_id": e.agentLinked.ID}, []string{"outside_scope"}},
		{"get_task other project issue", "get_task", map[string]any{"task_id": e.otherIssue.ID}, []string{"not_found", "outside_scope"}},
		{"get_page agent-linked page", "get_page", map[string]any{"page_id": e.agentPage}, []string{"outside_scope"}},
		{"get_page mention-linked page", "get_page", map[string]any{"page_id": e.mentionPage}, []string{"outside_scope"}},
		{"short_link foreign path", "short_link", map[string]any{"path": "/i/" + e.foreign.ID}, []string{"outside_scope"}},
		{"short_link foreign page path", "short_link", map[string]any{"path": "/p/" + e.foreignPage}, []string{"outside_scope"}},
		{"prepare_upload foreign page", "prepare_upload", map[string]any{"page_id": e.foreignPage, "name": "bad.txt", "size": 5}, []string{"outside_scope"}},
		{"prepare_upload workspace", "prepare_upload", map[string]any{"name": "bad.txt", "size": 5}, []string{"outside_scope", "forbidden"}},
		{"restore_item foreign page", "restore_item", map[string]any{"page_id": e.trashedPage}, []string{"outside_scope"}},
		{"watch foreign page", "watch", map[string]any{"page_id": e.foreignPage}, []string{"outside_scope"}},
		{"create_task foreign blocked_by plan", "create_task", map[string]any{"project": e.p.Key, "title": "Plan", "plan": []map[string]any{{"title": "Sub", "blocked_by": []string{e.foreign.Key}}}}, []string{"outside_scope"}},
		{"update_task own reparent to foreign", "update_task", map[string]any{"task_id": e.own.ID, "parent": e.foreign.ID}, []string{"outside_scope"}},
		{"message_agent other owner program on own", "message_agent", map[string]any{"to": e.otherProg, "task": e.own.ID, "text": "nope"}, []string{"not_found", "outside_scope"}},
		{"report_to_kura list", "report_to_kura", map[string]any{}, []string{"outside_scope", "forbidden"}},
		{"list_activity foreign page", "list_activity", map[string]any{"page_id": e.foreignPage}, []string{"outside_scope"}},
		{"list_activity since report", "list_activity", map[string]any{"project": e.p.Key, "since": "2020-01-01T00:00:00Z"}, nil},
		{"list_conversations all", "list_conversations", map[string]any{"tab": "all", "project": e.p.Key}, []string{"forbidden", "outside_scope"}},
		{"move_task foreign in project", "move_task", map[string]any{"task_id": e.foreign.ID, "after_task_id": ""}, []string{"outside_scope"}},
		{"get_sprint_report velocity", "get_sprint_report", map[string]any{"project": e.p.Key}, []string{"outside_scope"}},
	}
	for _, tc := range extraRefused {
		text, okCall := e.full.call(tc.name, tc.args)
		if tc.codes == nil {
			if !okCall {
				t.Errorf("%s failed: %s", tc.label, text)
			}
		} else if okCall {
			t.Errorf("%s succeeded for confined job: %s", tc.label, text)
		} else if !hasCode(text, tc.codes) {
			t.Errorf("%s returned %s, want code in %v", tc.label, text, tc.codes)
		}
		checkNoCanary(t, tc.label, text)
	}
	if after := e.dump(t); after != beforeExtra {
		diffDump(t, "extra refused MCP calls", beforeExtra, after)
	}

	// Run every allowed tool against the real Handler confined client and verify foreign rows stay untouched.
	beforeAllowedForeign := e.foreignDump(t)
	for _, name := range allNames {
		rule, ok := rules[name]
		if !ok || !rule.allow {
			continue
		}
		var beforeOne string
		if name == "update_tasks" || name == "mark_notifications_read" {
			beforeOne = e.dump(t)
		}
		if name == "mark_notifications_read" {
			// By foreign notification ID first: must change nothing and keep foreign notification unread.
			textID, okID := e.real.call(name, map[string]any{"ids": []string{e.foreignNotif, e.foreignPageNotif}})
			if !okID {
				t.Errorf("allowed tool %q (foreign ids) failed: %s", name, textID)
			}
			checkNoCanary(t, "allowed "+name+" (foreign ids)", textID)
			if e.notifIsRead(t, e.foreignNotif) || e.notifIsRead(t, e.foreignPageNotif) {
				t.Errorf("mark_notifications_read by foreign ID marked foreign notification read")
			}
			if after := e.dump(t); after != beforeOne {
				diffDump(t, "mark_notifications_read by foreign ID", beforeOne, after)
			}
		}
		text, okCall := e.real.call(name, rule.args)
		if !okCall {
			t.Errorf("allowed tool %q failed for confined job: %s", name, text)
			continue
		}
		for _, want := range rule.mustContain {
			if !strings.Contains(text, want) {
				t.Errorf("allowed tool %q missing %q in: %.400s", name, want, text)
			}
		}
		checkNoCanary(t, "allowed "+name, text, rule.canariesAllowed...)
		if name == "update_tasks" {
			payload := text
			var parts []struct {
				Text string `json:"text"`
			}
			if err := json.Unmarshal([]byte(text), &parts); err == nil && len(parts) > 0 {
				payload = parts[0].Text
			}
			if !strings.Contains(payload, `"changed":0`) {
				t.Errorf("update_tasks with foreign ID changed tasks: %s", text)
			}
			if after := e.dump(t); after != beforeOne {
				diffDump(t, "update_tasks with foreign ID", beforeOne, after)
			}
		}
		if name == "mark_notifications_read" {
			if !e.notifIsRead(t, e.ownNotif) {
				t.Errorf("mark_notifications_read all=true did not mark own notification read")
			}
			if e.notifIsRead(t, e.foreignNotif) || e.notifIsRead(t, e.foreignPageNotif) {
				t.Errorf("mark_notifications_read all=true marked foreign notification read (issue=%v page=%v)",
					e.notifIsRead(t, e.foreignNotif), e.notifIsRead(t, e.foreignPageNotif))
			}
		}
	}

	// Verify list_tasks with a saved filter is refused instead of dropping the filter conditions.
	beforeFilter := e.dump(t)
	for _, tc := range []struct {
		label string
		args  map[string]any
	}{
		{"list_tasks filter by id", map[string]any{"project": e.p.Key, "filter": e.filter}},
		{"list_tasks filter by name", map[string]any{"project": e.p.Key, "filter": "OUTSIDE_CANARY_FILTER"}},
		{"list_tasks unknown filter", map[string]any{"project": e.p.Key, "filter": "no-such-filter"}},
		{"list_tasks filter without project", map[string]any{"filter": e.filter}},
	} {
		if text, okCall := e.real.call("list_tasks", tc.args); okCall {
			t.Errorf("%s succeeded for confined job: %s", tc.label, text)
		} else if !hasCode(text, []string{"outside_scope"}) || !strings.Contains(text, "saved filters") {
			t.Errorf("%s returned %s, want outside_scope mentioning saved filters", tc.label, text)
		} else {
			checkNoCanary(t, tc.label, text)
		}
	}
	if after := e.dump(t); after != beforeFilter {
		diffDump(t, "list_tasks with saved filter", beforeFilter, after)
	}

	// Verify claim_task without task_id cannot take a ready foreign issue.
	beforeClaimNext := e.dump(t)
	if text, okCall := e.real.call("claim_task", map[string]any{"project": e.p.Key}); okCall {
		t.Errorf("claim_task without task_id took a foreign ready issue: %s", text)
	} else {
		if !hasCode(text, []string{"none_ready"}) {
			t.Errorf("claim_task without task_id returned %s, want none_ready", text)
		}
		checkNoCanary(t, "claim_task next", text)
	}
	if after := e.dump(t); after != beforeClaimNext {
		diffDump(t, "claim_task next with ready foreign issue", beforeClaimNext, after)
	}

	// Verify allowed reads on the own issue Graph and human-linked page contain no canary text.
	allowedChecks := []struct {
		label string
		name  string
		args  map[string]any
		want  string
	}{
		{"own get_task", "get_task", map[string]any{"task_id": e.own.ID, "include": []string{"comments", "blockers", "pages", "handover"}}, e.own.Key},
		{"own get_task_relations", "get_task_relations", map[string]any{"task_id": e.own.ID}, e.allowedRel.Key},
		{"own list_task_comments", "list_task_comments", map[string]any{"task_id": e.own.ID}, "own comment ok"},
		{"own list_task_activity", "list_task_activity", map[string]any{"task_id": e.own.ID}, "issue.created"},
		{"own list_task_time_entries", "list_task_time_entries", map[string]any{"task_id": e.own.ID}, "own time"},
		{"own get_file", "get_file", map[string]any{"file": e.ownFile}, "own file ok"},
		{"allowed get_page", "get_page", map[string]any{"page_id": e.allowedPage}, "allowed page ok"},
		{"own brain_read", "brain_read", map[string]any{"note_id": e.ownBrain}, "brain note ok"},
		{"list_pages all wikis", "list_pages", map[string]any{}, "Allowed page"},
		{"list_tasks all", "list_tasks", map[string]any{}, e.own.Key},
		{"list_notifications all", "list_notifications", map[string]any{}, ""},
		{"list_conversations you", "list_conversations", map[string]any{"tab": "you"}, ""},
		{"list_conversations finished", "list_conversations", map[string]any{"tab": "finished"}, ""},
		{"own claim_task", "claim_task", map[string]any{"task_id": e.own.ID}, e.own.Key},
		{"own add_task_link", "add_task_link", map[string]any{"task_id": e.own.ID, "url": "https://example.com/own-pr"}, "https://example.com/own-pr"},
	}
	for _, tc := range allowedChecks {
		text, okCall := e.real.call(tc.name, tc.args)
		if !okCall {
			t.Errorf("%s failed: %s", tc.label, text)
			continue
		}
		if tc.want != "" && !strings.Contains(text, tc.want) {
			t.Errorf("%s missing %q in: %.400s", tc.label, tc.want, text)
		}
		checkNoCanary(t, tc.label, text)
	}
	if afterAllowedForeign := e.foreignDump(t); afterAllowedForeign != beforeAllowedForeign {
		diffDump(t, "allowed MCP calls foreign rows", beforeAllowedForeign, afterAllowedForeign)
	}
}

func diffDump(t *testing.T, label, before, after string) {
	t.Helper()
	old := strings.Split(before, "\n")
	for line := range strings.SplitSeq(after, "\n") {
		if !slices.Contains(old, line) {
			t.Errorf("%s changed or added %.200s", label, line)
		}
	}
	if len(after) < len(before) {
		t.Errorf("%s removed database rows", label)
	}
}
