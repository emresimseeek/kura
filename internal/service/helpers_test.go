package service

import (
	"bytes"
	"io"
	"log/slog"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/config"
	"github.com/emresimseeek/kura/internal/service/servicetest"
	"github.com/emresimseeek/kura/internal/store"
	"github.com/emresimseeek/kura/internal/store/storetest"
)

func TestMain(m *testing.M) { os.Exit(storetest.Main(m)) }

// env is a server with one workspace and one project, both made by owner.
type env struct {
	*Service
	t     *testing.T
	owner Actor
	ws    Workspace
	p     ProjectDetail
}

func ptr[T any](v T) *T { return &v }

// each runs fn on every database.
func each(t *testing.T, fn func(t *testing.T, e *env)) {
	t.Helper()
	storetest.Each(t, func(t *testing.T, db *store.DB) {
		s := newService(t, db)
		e := &env{Service: s, t: t}
		e.owner = e.person("Olga Owner")
		e.ws = must(s.CreateWorkspace(t.Context(), e.owner, WorkspaceInput{Name: ptr("Nova Works")}))(t)
		e.p = e.project("Nova", "NOVA")
		fn(t, e)
	})
}

func newService(t *testing.T, db *store.DB) *Service {
	t.Helper()
	cfg := config.Config{DataDir: t.TempDir(), BaseURL: "http://kura.test", MaxUploadBytes: 1 << 20,
		SecretKey: bytes.Repeat([]byte{7}, 32), AllowPrivateWebhooks: true, BackupKeep: 3}
	s, err := New(db, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), "test")
	if err != nil {
		t.Fatal(err)
	}
	// Hashes are strong because they are slow. TestPasswordCost has the real ones.
	s.hashMemory = 64
	s.HTTP = servicetest.LocalHTTP(t)
	return s
}

// must unwraps a result: must(call())(t).
func must[T any](v T, err error) func(t *testing.T) T {
	return func(t *testing.T) T {
		t.Helper()
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		return v
	}
}

func (e *env) ok(err error) {
	e.t.Helper()
	if err != nil {
		e.t.Fatalf("unexpected error: %v", err)
	}
}

// refused checks that err has the given code.
func (e *env) refused(err error, code string) {
	e.t.Helper()
	if got := codeOf(err); got != code {
		e.t.Fatalf("got %q (%v), want %q", got, err, code)
	}
}

func codeOf(err error) string {
	if err == nil {
		return ""
	}
	_, code, _ := StatusOf(err)
	return code
}

func (e *env) person(name string) Actor {
	e.t.Helper()
	var u User
	e.ok(e.DB.Tx(e.t.Context(), func(q *store.Q) (err error) {
		u, err = createUser(e.t.Context(), q, newUser{Name: name, Email: slugify(name) + "@example.com", Verified: true})
		return err
	}))
	return Actor{UserID: u.ID, Name: name, Kind: "human", Via: "web", SessionID: "session"}
}

// join adds someone to the workspace. With projects they are limited to these.
func (e *env) join(name, role string, projects ...string) Actor {
	e.t.Helper()
	a := e.person(name)
	e.sql(`INSERT INTO workspace_members (workspace_id, user_id, role, joined_at) VALUES (?, ?, ?, 1)`, e.ws.ID, a.UserID, role)
	if len(projects) > 0 {
		must(e.UpdateMember(e.t.Context(), e.owner, e.ws.ID, a.UserID, MemberInput{Limited: ptr(true), ProjectIDs: &projects}))(e.t)
	}
	return a
}

func (e *env) sql(query string, args ...any) {
	e.t.Helper()
	e.ok(e.DB.Q().Exec(e.t.Context(), query, args...))
}

func (e *env) count(query string, args ...any) int {
	e.t.Helper()
	var n int
	e.ok(e.DB.Q().Get(e.t.Context(), &n, query, args...))
	return n
}

func (e *env) project(name, key string) ProjectDetail {
	e.t.Helper()
	return must(e.CreateProject(e.t.Context(), e.owner, e.ws.ID, ProjectInput{Name: &name, Key: &key}))(e.t)
}

// key makes an API key for owner, or with agent for an agent of owner.
func (e *env) key(owner Actor, agent string, scopes []string, projects ...string) Actor {
	e.t.Helper()
	_, token, err := e.CreateAPIKey(e.t.Context(), owner, APIKeyInput{UserID: agent, Name: "Key", Scopes: scopes, ProjectIDs: projects})
	e.ok(err)
	return must(e.KeyActor(e.t.Context(), token, "api", ""))(e.t)
}

// agent makes a connected program agent of owner with a key that may write.
func (e *env) agent(owner Actor, name string) Actor {
	e.t.Helper()
	m := must(e.CreateAgent(e.t.Context(), owner, e.ws.ID, name))(e.t)
	return e.key(owner, m.User.ID, nil)
}

// runnerAgent makes a runner agent of owner with a legacy key for tests that call APIs as the agent.
func (e *env) runnerAgent(owner Actor, name string) Actor {
	e.t.Helper()
	m := must(e.CreateAgentWith(e.t.Context(), owner, e.ws.ID, CreateAgentInput{Name: name, Type: agentRunner}))(e.t)
	tok := newAPIKey()
	e.sql(`INSERT INTO api_keys (id, user_id, name, prefix, key_hash, scopes, limited, own_names, hidden, created_at)
		VALUES (?, ?, 'Key', ?, ?, 'read,write', FALSE, TRUE, FALSE, ?)`,
		store.NewID(), m.User.ID, tok[:10], hashToken(tok), store.Now())
	return must(e.KeyActor(e.t.Context(), tok, "api", ""))(e.t)
}

func (e *env) issue(title string, in IssueInput) IssueDetail {
	e.t.Helper()
	in.Title = &title
	return must(e.CreateIssue(e.t.Context(), e.owner, e.p.ID, in))(e.t)
}

func (e *env) load(id string) IssueDetail {
	e.t.Helper()
	return must(e.Issue(e.t.Context(), e.owner, id))(e.t)
}

func (p ProjectDetail) status(name string) string {
	return p.Statuses[slices.IndexFunc(p.Statuses, func(s Status) bool { return s.Name == name })].ID
}

func (p ProjectDetail) kind(name string) string {
	return p.Types[slices.IndexFunc(p.Types, func(t IssueType) bool { return t.Name == name })].ID
}

func (e *env) space(projectID string) string {
	e.t.Helper()
	for _, sp := range must(e.Spaces(e.t.Context(), e.owner, e.ws.ID))(e.t) {
		if deref(sp.ProjectID) == projectID {
			return sp.ID
		}
	}
	e.t.Fatal("no such space")
	return ""
}

func (e *env) standards(on bool) {
	e.t.Helper()
	must(e.UpdateWorkspace(e.t.Context(), e.owner, e.ws.ID, WorkspaceInput{StandardsEnabled: &on}))(e.t)
}

// started keeps the days of a test together when it runs into midnight.
var started = time.Now()

// day is counted in UTC, which is the zone of new accounts.
func day(offset int) string { return started.UTC().AddDate(0, 0, offset).Format(time.DateOnly) }

// endSilentReview ends a review job without a verdict and takes back the second review Kura starts
// for it, for tests that are about something else.
func (e *env) endSilentReview(ra RunnerActor, job RunnerJob) {
	e.t.Helper()
	e.ok(e.RunnerEnd(e.t.Context(), ra, job.ID, RunnerEndInput{Attempt: job.Attempt, Outcome: "done"}))
	e.sql(`DELETE FROM agent_jobs WHERE state = 'queued' AND prompt_extra = ?`, reviewRetryNote)
}
