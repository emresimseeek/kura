package api

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"maps"
	"mime/multipart"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/danielgtaylor/huma/v2"

	"github.com/emresimseeek/kura/internal/config"
	"github.com/emresimseeek/kura/internal/github/githubtest"
	"github.com/emresimseeek/kura/internal/service"
	"github.com/emresimseeek/kura/internal/service/servicetest"
	"github.com/emresimseeek/kura/internal/store"
	"github.com/emresimseeek/kura/internal/store/storetest"
)

func TestMain(m *testing.M) { os.Exit(storetest.Main(m)) }

const password = "correct horse battery"

func ptr[T any](v T) *T { return &v }

// world is a server with one thing of every kind, made by owner.
type world struct {
	t *testing.T
	*Server
	owner  service.Actor
	ws, p  string
	ids    map[string]string // By the part of the path that comes before the ID.
	params map[string]string
	tokens map[string]string // Sessions by name.
}

func each(t *testing.T, fn func(w *world)) {
	storetest.Each(t, func(t *testing.T, db *store.DB) {
		cfg := config.Config{DataDir: t.TempDir(), BaseURL: "http://kura.test", MaxUploadBytes: 1 << 20,
			SecretKey: bytes.Repeat([]byte{7}, 32), AllowPrivateWebhooks: true}
		s, err := service.New(db, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), "test")
		if err != nil {
			t.Fatal(err)
		}
		s.HTTP = servicetest.LocalHTTP(t)
		s.SetReady()
		w := &world{t: t, Server: New(s, fstest.MapFS{"index.html": {Data: []byte("app")}}), tokens: map[string]string{}}
		t.Cleanup(w.Shutdown)
		w.build()
		fn(w)
	})
}

func must[T any](v T, err error) func(t *testing.T) T {
	return func(t *testing.T) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

func (w *world) person(name string) service.Actor {
	w.t.Helper()
	ctx, email := w.t.Context(), strings.ToLower(name)+"@example.com"
	must(w.s.AddUser(ctx, name, email, password, false))(w.t)
	_, token, err := w.s.Login(ctx, service.LoginInput{Email: email, Password: password}, "192.0.2.1", "")
	w.tokens[name] = token
	must(token, err)(w.t)
	return must(w.s.SessionActor(ctx, token, "192.0.2.1"))(w.t)
}

func (w *world) sql(query string, args ...any) {
	w.t.Helper()
	if err := w.s.DB.Q().Exec(w.t.Context(), query, args...); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) build() {
	t, s, ctx := w.t, w.s, w.t.Context()
	_, token, err := s.Setup(ctx, service.SetupInput{Name: "Olga", Email: "olga@example.com", Password: password, Workspace: "Nova", Locale: "en"}, "192.0.2.1", "")
	w.tokens["Olga"] = must(token, err)(t)
	w.owner = must(s.SessionActor(ctx, token, "192.0.2.1"))(t)
	a := w.owner
	w.ws = must(s.Workspaces(ctx, a))(t)[0].ID
	p := must(s.CreateProject(ctx, a, w.ws, service.ProjectInput{Name: ptr("Nova"), Key: ptr("NOVA")}))(t)
	w.p = p.ID
	w.person("Oscar") // Belongs to no workspace.
	viewer, member := w.person("Vera"), w.person("Mia")
	w.sql(`INSERT INTO workspace_members (workspace_id, user_id, role, joined_at) VALUES (?, ?, 'viewer', 1), (?, ?, 'member', 1)`, w.ws, viewer.UserID, w.ws, member.UserID)
	must(s.SetProjectMember(ctx, a, p.ID, member.UserID, "member"))(t)

	one := must(s.CreateIssue(ctx, a, p.ID, service.IssueInput{Title: ptr("One")}))(t)
	two := must(s.CreateIssue(ctx, a, p.ID, service.IssueInput{Title: ptr("Two")}))(t)
	var space string
	for _, sp := range must(s.Spaces(ctx, a, w.ws))(t) {
		if sp.ProjectID != nil {
			space = sp.ID
		}
	}
	body := service.StandardInput{Body: ptr("## Cause\n")}
	hook, _, err := s.CreateWebhook(ctx, a, w.ws, service.WebhookInput{Name: ptr("Hook"), URL: ptr("http://127.0.0.1:9/"), EventKinds: &[]string{"issue.created"}})
	must(hook, err)(t)
	must(s.CreateIssue(ctx, a, p.ID, service.IssueInput{Title: ptr("Sent")}))(t)
	var delivery string
	must(0, s.DB.Q().Get(ctx, &delivery, `SELECT id FROM webhook_deliveries`))(t)
	invited, invite, err := s.Invite(ctx, a, w.ws, service.InvitationInput{Email: "new@example.com", Role: "viewer"})
	must(invited, err)(t)
	key, _, err := s.CreateAPIKey(ctx, a, service.APIKeyInput{Name: "Key"})
	must(key, err)(t)
	bot := must(s.CreateAgent(ctx, a, w.ws, "Bot"))(t)
	_, secret, err := s.CreateAPIKey(ctx, a, service.APIKeyInput{UserID: bot.User.ID, Name: "Key of Bot"})
	asking := must(s.KeyActor(ctx, must(secret, err)(t), "api", ""))(t)
	asked := must(s.CreateIssue(ctx, a, p.ID, service.IssueInput{Title: ptr("Asked"), AssigneeID: &bot.User.ID}))(t)
	fake := githubtest.New()
	s.HTTP = fake.Client()
	repo := fake.NewRepo("nova-works/rocket", true)
	account := must(s.AddGitToken(ctx, a, w.ws, service.GitTokenInput{Token: fake.Token("ada", repo)}))(t)
	w.ids = map[string]string{
		"workspaces": w.ws, "projects": p.ID, "issues": one.ID, "spaces": space, "users": a.UserID, "invitations": invited.ID,
		"api-keys": key.ID, "sessions": a.SessionID, "statuses": p.Statuses[0].ID, "types": p.Types[1].ID, "webhooks": hook.ID, "deliveries": delivery,
		"pages":       must(s.CreatePage(ctx, a, space, service.NewPageInput{Title: "Page"}))(t).ID,
		"html-pages":  must(s.CreatePage(ctx, a, space, service.NewPageInput{Title: "HTML", Kind: ptr("html"), Body: ptr("<p>Hi</p>")}))(t).ID,
		"comments":    must(s.AddComment(ctx, a, one.ID, "", "A comment", ""))(t).ID,
		"files":       must(s.AddFile(ctx, a, one.ID, "", "a.txt", strings.NewReader("x")))(t).ID,
		"labels":      must(s.CreateLabel(ctx, a, w.ws, service.LabelInput{Name: ptr("Label")}))(t).ID,
		"issue-links": must(s.LinkIssue(ctx, a, one.ID, "blocks", two.ID))(t).ID,
		"issue-urls":  must(s.AddIssueURL(ctx, a, one.ID, service.IssueURLInput{URL: "https://example.com"}))(t).ID,
		"time":        must(s.StartTimer(ctx, a, one.ID, ""))(t).ID,
		"sprints":     must(s.CreateSprint(ctx, a, p.ID, service.SprintInput{Name: ptr("Sprint")}))(t).ID,
		"releases":    must(s.CreateRelease(ctx, a, p.ID, service.ReleaseInput{Name: ptr("1.0")}))(t).ID,
		"filters":     must(s.CreateFilter(ctx, a, w.ws, service.FilterInput{Name: ptr("Mine"), Query: &map[string]string{}, IsShared: ptr(true)}))(t).ID,
		"fields":      must(s.CreateField(ctx, a, p.ID, service.FieldInput{Name: ptr("Field"), Type: ptr("text")}))(t).ID,
		"standards":   must(s.CreateStandard(ctx, a, w.ws, service.WorkspaceStandardInput{TypeName: ptr("Incident"), StandardInput: body}))(t).ID,
		"templates":   must(s.CreateTemplate(ctx, a, w.ws, service.TemplateInput{Name: ptr("Report"), Body: ptr("text")}))(t).ID,
		"agents":      bot.User.ID,
		"questions":   must(s.AskQuestion(ctx, asking, asked.ID, service.QuestionInput{Body: "Which one?", Options: []string{"This", "That"}}))(t).ID,

		"git-accounts":  account.ID,
		"project-repos": must(s.ConnectProjectRepo(ctx, a, p.ID, service.ProjectRepoInput{AccountID: account.ID, ExternalID: repo.ID()}))(t).ID,
	}
	pairCode := must(s.CreateRunnerCode(ctx, a))(t)
	paired := must(s.PairRunner(ctx, service.PairRunnerInput{Code: pairCode.Code, Name: "Box", Platform: "darwin/arm64", Version: "2.1"}, "192.0.2.1"))(t)
	w.ids["runners"] = paired.Runner.ID
	w.ids["jobs"] = store.NewID()
	w.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, created_at) VALUES (?, ?, ?, ?, ?, 'codex', 'assigned', 'queued', 0, 1)`, w.ids["jobs"], bot.User.ID, one.ID, p.ID, paired.Runner.ID)
	w.ids["changes"] = store.NewID()
	w.sql(`INSERT INTO git_changes (id, repo_id, number, title, url, state, changed_at, created_at) SELECT ?, repo_id, 1, 'Faster lists', 'https://example.com/pull/1', 'open', 1, 1 FROM project_repos`, w.ids["changes"])
	w.sql(`INSERT INTO git_change_issues (change_id, issue_id, found_in, created_at) VALUES (?, ?, 'title', 1)`, w.ids["changes"], one.ID)
	const known = `INSERT INTO git_issues (id, project_repo_id, external_id, number, url, place, issue_id, title, outside, state, changed_at, created_at) VALUES (?, ?, ?, ?, 'https://example.com/issues/1', ?, ?, 'Dark window', TRUE, 'open', 1, 1)`
	taken := store.NewID()
	w.ids["github-issues"], w.ids["github-comments"] = store.NewID(), store.NewID()
	w.sql(known, w.ids["github-issues"], w.ids["project-repos"], 1, 1, "waiting", nil)
	w.sql(known, taken, w.ids["project-repos"], 2, 2, "taken", one.ID)
	w.sql(`INSERT INTO git_comments (id, git_issue_id, external_id, url, place, waiting_body, outside, changed_at, created_at) VALUES (?, ?, 1, 'https://example.com/issues/2', 'waiting', 'Me too', TRUE, 1, 1)`, w.ids["github-comments"], taken)
	w.ids["issue-templates"] = store.NewID()
	w.sql(`INSERT INTO issue_templates (id, project_id, name, name_key, title, rank, created_at, updated_at) VALUES (?, ?, 'Bug', 'bug', 'A bug', 'a', 1, 1)`, w.ids["issue-templates"], p.ID)
	w.ids["error-sources"] = store.NewID()
	w.sql(`INSERT INTO error_sources (id, project_id, name, token_hash, token_prefix, created_by, created_at) VALUES (?, ?, 'Prod', 'err-hash', 'kura_err_abc', ?, 1)`, w.ids["error-sources"], p.ID, a.UserID)
	w.ids["mcp-servers"] = store.NewID()
	w.sql(`INSERT INTO agent_mcp_servers (id, owner_id, name, url, key_sealed, enabled, created_at, updated_at) VALUES (?, ?, 'docs', 'https://example.com/mcp', '', TRUE, 1, 1)`, w.ids["mcp-servers"], a.UserID)
	w.ids["worktrees"] = store.NewID()
	w.sql(`INSERT INTO runner_worktree_actions (id, runner_id, issue_key, branch, commits, action, state, requested_by, created_at, updated_at) VALUES (?, ?, ?, 'kura/NOVA-1', 1, 'push', 'queued', ?, 1, 1)`, w.ids["worktrees"], paired.Runner.ID, one.Key, a.UserID)
	w.ids["git-actions"] = store.NewID()
	nodeID, talkID, proposalID, plannedID, allowID, noteID, pinID, changeID := store.NewID(), store.NewID(), store.NewID(), store.NewID(), store.NewID(), store.NewID(), store.NewID(), store.NewID()
	w.sql(`INSERT INTO team_nodes (id, project_id, team_of, role, agent_id, position, added_by, created_at, updated_at) VALUES (?, ?, ?, 'Lead', ?, 0, ?, 1, 1)`, nodeID, p.ID, a.UserID, bot.User.ID, a.UserID)
	w.sql(`INSERT INTO project_talks (id, project_id, agent_id, session, runner_id, program, created_at, updated_at) VALUES (?, ?, ?, '', ?, 'codex', 1, 1)
		ON CONFLICT (project_id, agent_id) DO UPDATE SET runner_id = excluded.runner_id, program = excluded.program`, talkID, p.ID, bot.User.ID, paired.Runner.ID)
	w.sql(`INSERT INTO agent_proposals (id, project_id, proposed_by, role, program, state, node_id, created_at) VALUES (?, ?, ?, 'QA', 'codex', 'open', ?, 1)`, proposalID, p.ID, bot.User.ID, nodeID)
	w.sql(`INSERT INTO planned_work (id, project_id, title, agent_id, created_by, time_zone, run_time, next_run_date, next_run_at, enabled, created_at, updated_at) VALUES (?, ?, 'Daily', ?, ?, 'UTC', '09:00', '2030-01-01', 1, TRUE, 1, 1)`, plannedID, p.ID, bot.User.ID, a.UserID)
	w.sql(`INSERT INTO project_leak_allows (id, project_id, pattern, created_by, created_at) VALUES (?, ?, 'testdata/fake.txt', ?, 1)`, allowID, p.ID, a.UserID)
	w.sql(`INSERT INTO brain_pages (id, agent_id, project_id, kind, title, body, revision, created_by, updated_by, created_at, updated_at) VALUES (?, ?, ?, 'note', 'Note', 'Body', 1, ?, ?, 1, 1)`, noteID, bot.User.ID, p.ID, a.UserID, a.UserID)
	w.sql(`INSERT INTO brain_pins (id, agent_id, project_id, rule, pinned_by, created_at) VALUES (?, ?, ?, 'Rule', ?, 1)`, pinID, bot.User.ID, p.ID, a.UserID)
	w.sql(`INSERT INTO brain_changes (id, agent_id, project_id, job_id, issue_id, page_id, target, action, status, title, reason, after_title, after_body, after_revision, author_id, created_at) VALUES (?, ?, ?, ?, ?, ?, 'note', 'add', 'pending', 'Note', 'Learned', 'Note', 'Body', 1, ?, 1)`, changeID, bot.User.ID, p.ID, w.ids["jobs"], one.ID, noteID, bot.User.ID)
	convComment := store.NewID()
	convA, convB := a.UserID, bot.User.ID
	if convB < convA {
		convA, convB = convB, convA
	}
	w.sql(`INSERT INTO comments (id, issue_id, author_id, agent_message, to_agent_id, message_waits, body, created_at) VALUES (?, ?, ?, TRUE, ?, TRUE, 'Check this', 1)`, convComment, one.ID, a.UserID, bot.User.ID)
	w.sql(`INSERT INTO agent_conversations (issue_id, agent_a, agent_b, project_id, last_comment_id, last_from_id, last_to_id, last_at, waits_since) VALUES (?, ?, ?, ?, ?, ?, ?, 1, 1)`, one.ID, convA, convB, p.ID, convComment, a.UserID, bot.User.ID)
	w.ids["conversations"] = "m:" + one.ID + ":" + convA + ":" + convB
	addressID := store.NewID()
	w.sql(`INSERT INTO project_repo_addresses (id, project_id, address, created_by, created_at) VALUES (?, ?, 'acme/app', ?, 1)`, addressID, p.ID, a.UserID)
	ruleID := store.NewID()
	w.sql(`INSERT INTO automation_rules (id, project_id, name, trigger_on, trigger_spec, actions_spec, max_per_hour, runs_as, created_at, updated_at) VALUES (?, ?, 'Rule', 'issue.created', '{"on":"issue.created"}', '[{"do":"comment","text":"Hello"}]', 60, ?, 1, 1)`, ruleID, p.ID, a.UserID)
	w.ids["import-connections"] = store.NewID()
	w.sql(`INSERT INTO import_connections (id, workspace_id, kind, address, account, token, token_version, created_by, created_at, updated_at) VALUES (?, ?, 'jira_cloud', 'https://jira.example.com', 'bot@example.com', NULL, 1, ?, 1, 1)`, w.ids["import-connections"], w.ws, a.UserID)
	w.ids["imports"] = store.NewID()
	w.sql(`INSERT INTO imports (id, workspace_id, connection_id, source, source_site, source_key, mode, state, progress_at, outside, started_by, started_via, created_at, updated_at) VALUES (?, ?, ?, 'jira_cloud', 'https://jira.example.com', 'APP', 'dry_run', 'done', 1, TRUE, ?, 'web', 1, 1)`, w.ids["imports"], w.ws, w.ids["import-connections"], a.UserID)
	w.params = map[string]string{"issue": one.ID, "automation_id": ruleID, "user_id": member.UserID, "type_id": p.Types[1].ID, "key_id": key.ID, "session_id": a.SessionID,
		"n": "1", "number": "1", "provider": "google", "account": account.ID, "token": invite[strings.LastIndex(invite, "/")+1:],
		"address_id": addressID, "changeID": changeID, "noteID": noteID, "pinID": pinID, "name": "APP_ENV", "allowId": allowID,
		"work_id": plannedID, "attempt": "1", "repo": account.ID, "proposal_id": proposalID, "agent_id": bot.User.ID, "node_id": nodeID, "key": one.Key, "release": w.ids["releases"], "page": w.ids["pages"], "file": w.ids["files"]}
}

// endpoint is an operation with an address and a body that would be accepted.
type endpoint struct {
	method, path, url string
	body              []byte
	kind              string
}

func (ep endpoint) String() string { return ep.method + " " + ep.path }

// forGitHub tells whether GitHub calls it or sends a browser there. A signature takes
// the place of a session, and a page that of an error. git_test.go has them.
func (ep endpoint) forGitHub() bool { return strings.HasPrefix(ep.path, "/git/github/") }

func (ep endpoint) forRunner() bool { return strings.HasPrefix(ep.path, "/runner/") }

// forWake tells whether a narrow wake key calls it. wake_test.go checks every other caller.
func (ep endpoint) forWake() bool { return ep.path == "/wake/poll" || ep.path == "/wake/wrote" }

func (ep endpoint) forErrors() bool {
	return ep.path == "/errors" || strings.HasPrefix(ep.path, "/errors/")
}

// ownReminder tells whether it sets or removes a reminder of the caller. Like watching, that
// is for everybody who can read, and nobody else sees it.
func (ep endpoint) ownReminder() bool {
	return slices.Contains([]string{"PUT /issues/{issue}/reminder", "DELETE /issues/{issue}/reminder", "PUT /pages/{id}/reminder", "DELETE /pages/{id}/reminder"}, ep.String())
}

func (w *world) endpoints() []endpoint {
	doc := w.API.OpenAPI()
	var out []endpoint
	for _, path := range slices.Sorted(maps.Keys(doc.Paths)) {
		item := doc.Paths[path]
		short := strings.TrimPrefix(path, prefix)
		if short == "/live" {
			continue // Never ends.
		}
		before, url := "", ""
		for part := range strings.SplitSeq(strings.TrimPrefix(short, "/"), "/") {
			if name, ok := strings.CutPrefix(part, "{"); ok {
				name, end, _ := strings.Cut(name, "}")
				id := w.params[name]
				if name == "id" {
					id = w.ids[before]
				}
				if id == "" {
					w.t.Errorf("the test has no ID for %s", path)
				}
				url += "/" + id + end
				continue
			}
			before = part
			url += "/" + part
		}
		if strings.HasSuffix(short, "/export") {
			url += "?format=json"
		}
		for method, op := range map[string]*huma.Operation{"GET": item.Get, "POST": item.Post, "PATCH": item.Patch, "PUT": item.Put, "DELETE": item.Delete} {
			if op == nil {
				continue
			}
			ep := endpoint{method: method, path: short, url: prefix + url}
			if ep.String() == "GET /projects/{id}/issues/archive-done" {
				ep.url += "?after_days=7"
			}
			if ep.String() == "GET /oauth/request" {
				reg := must(w.s.RegisterOAuthClient(service.OAuthRegisterInput{ClientName: "Claude Code", RedirectURIs: []string{"http://127.0.0.1:4100/cb"}}, "192.0.2.1"))(w.t)
				ep.url += "?client_id=" + reg.ClientID + "&redirect_uri=http%3A%2F%2F127.0.0.1%3A4100%2Fcb&response_type=code&code_challenge=" + oauthPKCE(strings.Repeat("v", 43)) + "&code_challenge_method=S256"
			}
			if op.RequestBody != nil {
				raw, err := json.Marshal(example(doc.Components.Schemas, op.RequestBody.Content["application/json"].Schema))
				must(raw, err)(w.t)
				ep.body, ep.kind = raw, "application/json"
			} else if method == "POST" && (strings.HasSuffix(short, "/files") || strings.HasSuffix(short, "/avatar") || strings.HasSuffix(short, "/import")) {
				var raw bytes.Buffer
				form := multipart.NewWriter(&raw)
				must(must(form.CreateFormFile("file", "a.png"))(w.t).Write([]byte("\x89PNG\r\n\x1a\n")))(w.t)
				form.Close()
				ep.body, ep.kind = raw.Bytes(), form.FormDataContentType()
			}
			out = append(out, ep)
		}
	}
	if len(out) < 150 {
		w.t.Fatalf("only %d endpoints", len(out))
	}
	return out
}

// example gives a value with everything that is required, and a name.
func example(all huma.Registry, s *huma.Schema) any {
	if s.Ref != "" {
		s = all.SchemaFromRef(s.Ref)
	}
	if len(s.Enum) > 0 {
		return s.Enum[0]
	}
	switch s.Type {
	case huma.TypeObject:
		out := map[string]any{}
		for name, p := range s.Properties {
			if name == "url" {
				out[name] = "https://example.com"
			} else if name == "name" || slices.Contains(s.Required, name) {
				out[name] = example(all, p)
			}
		}
		return out
	case huma.TypeArray:
		if s.MinItems != nil && *s.MinItems > 0 {
			return slices.Repeat([]any{example(all, s.Items)}, *s.MinItems)
		}
		return []any{}
	case huma.TypeBoolean:
		return true
	case huma.TypeInteger, huma.TypeNumber:
		return 1
	}
	return "example text"
}

// call sends a request with the given headers.
func (w *world) call(ep endpoint, headers map[string]string) (int, string) {
	r := httptest.NewRequestWithContext(w.t.Context(), ep.method, "http://kura.test"+ep.url, bytes.NewReader(ep.body))
	if ep.kind != "" {
		r.Header.Set("Content-Type", ep.kind)
	}
	for name, value := range headers {
		r.Header.Set(name, value)
	}
	out := httptest.NewRecorder()
	w.ServeHTTP(out, r)
	return out.Code, out.Body.String()
}

func (w *world) session(name string) map[string]string {
	return map[string]string{"Cookie": sessionCookie + "=" + w.tokens[name]}
}

func (w *world) key(scopes ...string) map[string]string {
	w.t.Helper()
	_, token, err := w.s.CreateAPIKey(w.t.Context(), w.owner, service.APIKeyInput{Name: "Key", Scopes: scopes})
	return map[string]string{"Authorization": "Bearer " + must(token, err)(w.t)}
}

// data is everything in the database but the times of the last visit.
func (w *world) data() string {
	w.t.Helper()
	w.sql(`UPDATE sessions SET last_seen_at = 1, expires_at = 9000000000000`)
	w.sql(`UPDATE api_keys SET last_used_at = 1`)
	var out strings.Builder
	must(0, w.s.DB.Dump(w.t.Context(), &out))(w.t)
	lines := slices.Collect(strings.Lines(out.String()))
	slices.Sort(lines)
	return strings.Join(lines, "")
}

func (w *world) unchanged(who string, fn func()) {
	w.t.Helper()
	before := w.data()
	fn()
	if after := w.data(); after != before {
		old := strings.Split(before, "\n")
		for line := range strings.SplitSeq(after, "\n") {
			if !slices.Contains(old, line) {
				w.t.Errorf("%s changed or added %.200s", who, line)
			}
		}
		if len(after) < len(before) {
			w.t.Errorf("%s removed something", who)
		}
	}
}

// together calls fn for every endpoint, eight at a time. None of them may
// change anything, so their order does not matter, and the data shows it at the end.
func together(all []endpoint, fn func(ep endpoint)) {
	var wg sync.WaitGroup
	turns := make(chan struct{}, 8)
	for _, ep := range all {
		turns <- struct{}{}
		wg.Go(func() {
			defer func() { <-turns }()
			fn(ep)
		})
	}
	wg.Wait()
}

func TestEveryEndpointRefuses(t *testing.T) {
	each(t, func(w *world) {
		all := w.endpoints()
		w.unchanged("nobody", func() {
			together(all, func(ep endpoint) {
				open := strings.HasPrefix(ep.path, "/auth/") || strings.HasPrefix(ep.path, "/public/") || strings.HasPrefix(ep.path, "/calendar/") || ep.forGitHub() ||
					slices.Contains([]string{"GET /instance", "GET /ready", "POST /setup", "GET /invitations/{token}", "POST /uploads/{token}", "GET /downloads/{token}", "POST /runner/pair"}, ep.String())
				if status, body := w.call(ep, nil); !open && status != 401 {
					w.t.Errorf("nobody: %s answers %d %.150s", ep, status, body)
				} else if strings.HasPrefix(ep.path, "/public/") && status != 404 {
					w.t.Errorf("a project that is not public: %s answers %d", ep, status)
				}
			})
		})
		w.unchanged("an outsider", func() {
			together(all, func(ep endpoint) {
				if !strings.Contains(ep.path, "{") || strings.HasPrefix(ep.path, "/auth/") || strings.HasPrefix(ep.path, "/invitations/{token}") || strings.HasPrefix(ep.path, "/uploads/") || strings.HasPrefix(ep.path, "/downloads/") || ep.forGitHub() || ep.forRunner() || ep.forWake() || ep.forErrors() {
					return
				}
				if status, body := w.call(ep, w.session("Oscar")); status != 403 && status != 404 && ep.path != "/me/notification-settings/workspaces/{id}" {
					w.t.Errorf("an outsider: %s answers %d %.150s", ep, status, body)
				}
			})
		})
		w.unchanged("a viewer", func() {
			together(all, func(ep endpoint) {
				if ep.method == "GET" || !strings.Contains(ep.path, "{") || strings.HasPrefix(ep.path, "/auth/") || strings.HasPrefix(ep.path, "/me/") ||
					strings.HasSuffix(ep.path, "/watch") || strings.HasSuffix(ep.path, "/pin") || strings.HasSuffix(ep.path, "/visit") || ep.ownReminder() || strings.HasPrefix(ep.path, "/invitations/{token}") || strings.HasPrefix(ep.path, "/uploads/") || ep.path == "/workspaces/{id}/filters" || ep.forGitHub() || ep.forRunner() || ep.forWake() || ep.forErrors() {
					return
				}
				if status, body := w.call(ep, w.session("Vera")); status != 403 && status != 404 {
					w.t.Errorf("a viewer: %s answers %d %.150s", ep, status, body)
				}
			})
		})
		read, write := w.key("read"), w.key("read", "write")
		w.unchanged("a read key", func() {
			together(all, func(ep endpoint) {
				if ep.method == "GET" || strings.HasPrefix(ep.path, "/auth/") || ep.path == "/setup" || strings.HasPrefix(ep.path, "/uploads/") || ep.forGitHub() || ep.forRunner() || ep.forWake() || ep.forErrors() {
					return
				}
				if status, body := w.call(ep, read); status != 403 && status != 404 {
					w.t.Errorf("a read key: %s answers %d %.150s", ep, status, body)
				}
			})
		})
		w.unchanged("a key without delete", func() {
			together(all, func(ep endpoint) {
				if ep.method != "DELETE" || strings.HasSuffix(ep.path, "/watch") || strings.HasSuffix(ep.path, "/pin") || ep.path == "/pages/{id}/issues/{issue}" {
					return
				}
				if status, body := w.call(ep, write); status != 403 && status != 404 {
					w.t.Errorf("a key without delete: %s answers %d %.150s", ep, status, body)
				}
			})
		})
	})
}

func TestRequests(t *testing.T) {
	each(t, func(w *world) {
		me := endpoint{method: "PATCH", url: prefix + "/me", body: []byte(`{"name":"Changed"}`), kind: "application/json"}
		with := func(more ...string) map[string]string {
			h := w.session("Olga")
			for i := 0; i < len(more); i += 2 {
				h[more[i]] = more[i+1]
			}
			return h
		}
		w.unchanged("another site", func() {
			for _, h := range []map[string]string{with("Sec-Fetch-Site", "cross-site"), with("Sec-Fetch-Site", "same-site"), with("Origin", "http://evil.test")} {
				if status, body := w.call(me, h); status != 403 || !strings.Contains(body, "bad_origin") {
					w.t.Errorf("a request from another site: %d %s", status, body)
				}
			}
			for _, h := range []map[string]string{{"Authorization": "Bearer kura_wrong"}, {"Authorization": "Basic eDp5"}, with("Authorization", "Bearer wrong")} {
				if status, _ := w.call(me, h); status != 401 {
					w.t.Errorf("a wrong key: %d", status)
				}
			}
			big := me
			big.body = []byte(`{"name":"` + strings.Repeat("x", maxJSON) + `"}`)
			if status, body := w.call(big, w.session("Olga")); status != 413 || !strings.Contains(body, "too_large") {
				w.t.Errorf("a large request: %d %.100s", status, body)
			}
			bad := me
			bad.body = []byte(`{"name":`)
			if status, _ := w.call(bad, w.session("Olga")); status < 400 || status > 499 {
				w.t.Errorf("broken JSON: %d", status)
			}
		})
		if status, body := w.call(me, with("Sec-Fetch-Site", "same-origin")); status != 200 || !strings.Contains(body, "Changed") {
			w.t.Errorf("a request from our pages: %d %s", status, body)
		}
		if status, body := w.call(endpoint{method: "GET", url: "/projects/some/page"}, nil); status != 200 || body != "app" {
			w.t.Errorf("a page of the app: %d %s", status, body)
		}
		if status, _ := w.call(endpoint{method: "GET", url: "/api/v1/nothing"}, nil); status != 404 {
			w.t.Errorf("an unknown endpoint: %d", status)
		}
		// GET for the owner works everywhere and never fails on the server. Only the
		// form of GitHub needs a repository (none in this world), listing Jira
		// projects needs a saved connection token (none in this world), and an
		// import report needs a started import (this world seeds a dry run).
		noForm, noImportToken, noImportReport := 0, 0, 0
		for _, ep := range w.endpoints() {
			if ep.method != "GET" || strings.HasPrefix(ep.path, "/auth/") || strings.HasPrefix(ep.path, "/public/") || strings.HasPrefix(ep.path, "/calendar/") || strings.HasPrefix(ep.path, "/downloads/") || ep.forGitHub() || ep.forRunner() {
				continue
			}
			status, body := w.call(ep, w.session("Olga"))
			if ep.path == "/releases/{id}/github-form" {
				noForm++
				if status != 409 || !strings.Contains(body, `"code":"not_connected"`) {
					w.t.Errorf("the form without a repository: %d %.150s", status, body)
				}
				continue
			}
			if ep.path == "/import-connections/{id}/projects" {
				noImportToken++
				if status != 409 || !strings.Contains(body, `"code":"import_token_missing"`) {
					w.t.Errorf("Jira projects without a token: %d %.150s", status, body)
				}
				continue
			}
			if ep.path == "/imports/{id}/report" {
				noImportReport++
				if status != 409 || !strings.Contains(body, `"code":"wrong_state"`) {
					w.t.Errorf("import report on a dry run: %d %.150s", status, body)
				}
				continue
			}
			if status != 200 {
				w.t.Errorf("the owner: %s answers %d %.150s", ep, status, body)
			}
		}
		if noForm != 1 {
			w.t.Errorf("the form of GitHub was asked for %d times", noForm)
		}
		if noImportToken != 1 {
			w.t.Errorf("Jira projects was asked for %d times", noImportToken)
		}
		if noImportReport != 1 {
			w.t.Errorf("import report was asked for %d times", noImportReport)
		}
	})
}

// TestChangeHeader covers who hears under which ID a change can be taken back.
func TestChangeHeader(t *testing.T) {
	each(t, func(w *world) {
		is := must(w.s.CreateIssue(t.Context(), w.owner, w.p, service.IssueInput{Title: ptr("Three")}))(w.t)
		change := func(headers map[string]string, body string) string {
			w.t.Helper()
			r := httptest.NewRequest("PATCH", prefix+"/issues/"+is.ID, strings.NewReader(body))
			r.Header.Set("Content-Type", "application/json")
			for k, v := range headers {
				r.Header.Set(k, v)
			}
			answer := httptest.NewRecorder()
			w.ServeHTTP(answer, r)
			if answer.Code != 200 {
				w.t.Fatalf("%s: %d %.150s", body, answer.Code, answer.Body)
			}
			return answer.Header().Get("Kura-Change")
		}
		if id := change(w.session("Olga"), `{"priority":"high"}`); id == "" {
			w.t.Error("a change of the owner has no ID")
		}
		if id := change(w.session("Olga"), `{"title":"Four"}`); id != "" {
			w.t.Errorf("a new title has the ID %s", id)
		}
		if id := change(w.key("read", "write"), `{"priority":"low"}`); id != "" {
			w.t.Errorf("a change with a key has the ID %s", id)
		}
	})
}

func TestStrictTransportSecurity(t *testing.T) {
	each(t, func(w *world) {
		header := func(base, path string) string {
			w.s.Cfg.BaseURL = base
			rec := httptest.NewRecorder()
			w.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
			return rec.Header().Get("Strict-Transport-Security")
		}
		for _, path := range []string{"/", prefix + "/instance"} {
			if got := header("http://kura.test", path); got != "" {
				t.Errorf("http %s sent HSTS %q", path, got)
			}
			if got := header("https://kura.test", path); got != "max-age=31536000" {
				t.Errorf("https %s sent HSTS %q, want %q", path, got, "max-age=31536000")
			}
		}
	})
}
