package github_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/github"
	"github.com/emresimseeek/kura/internal/github/githubtest"
)

func TestManifestAndReadOnlyTokens(t *testing.T) {
	if github.ProjectURL != "https://github.com/emresimseeek/kura" {
		t.Fatalf("ProjectURL = %q", github.ProjectURL)
	}
	raw := github.Manifest(github.ManifestInput{
		Name: "Kura Write", URL: github.ProjectURL, EventsURL: "https://kura.example.com/events",
	})
	var m struct {
		URL         string            `json:"url"`
		Description string            `json:"description"`
		Permissions map[string]string `json:"default_permissions"`
	}
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatal(err)
	}
	if m.URL != github.ProjectURL {
		t.Errorf("manifest url = %q, want %q", m.URL, github.ProjectURL)
	}
	if strings.TrimSpace(m.Description) == "" {
		t.Error("manifest description is empty")
	}
	for k, want := range map[string]string{
		"metadata":      "read",
		"contents":      "write",
		"pull_requests": "write",
		"checks":        "read",
		"statuses":      "read",
		"issues":        "read",
		"actions":       "read",
	} {
		if m.Permissions[k] != want {
			t.Errorf("manifest permission %s = %q, want %q", k, m.Permissions[k], want)
		}
	}

	// Fine-grained PAT suggestion stays strictly read-only.
	tokURL, err := url.Parse(github.TokenFormURL("nova-works"))
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"contents", "pull_requests", "issues"} {
		if got := tokURL.Query().Get(k); got != "read" {
			t.Errorf("TokenFormURL %s = %q, want read", k, got)
		}
	}

	// Existing app reader client mints strictly read-only tokens and cannot open PRs.
	f, ctx := githubtest.New(), t.Context()
	repo := f.NewRepo("nova-works/rocket", true)
	app := f.NewApp("nova-works")
	c := installed(t, f, app)
	must(c.Repos(ctx))(t)
	_, err = c.CreatePull(ctx, repo.Name(), github.CreatePullInput{Title: "No", Head: "branch", Base: "main"})
	kind(t, err, github.NoAccess)
}

func TestRepoTokenScopeAndPermissions(t *testing.T) {
	f, ctx := githubtest.New(), t.Context()
	repo1 := f.NewRepo("nova-works/one", true)
	repo2 := f.NewRepo("nova-works/two", true)
	a := f.NewApp("nova-works")
	app := must(f.API().App(a.ID(), a.ClientID(), a.Key()))(t)
	instID := a.Install(repo1, repo2)

	readTok := must(app.RepoToken(ctx, instID, repo1.ID(), map[string]string{"contents": "read"}))(t)
	repos, perms, expires, ok := f.TokenInfo(readTok.Token)
	if !ok || !slices.Equal(repos, []int64{repo1.ID()}) || perms["contents"] != "read" || len(perms) != 1 {
		t.Fatalf("unexpected read token info: ok=%v repos=%v perms=%v", ok, repos, perms)
	}
	if !expires.Equal(f.Now().Add(time.Hour)) {
		t.Fatalf("unexpected expiry: %v", expires)
	}
	// Installation tokens cannot use /user/repos and cannot access repo2.
	_, err := f.API().Token(readTok.Token).Repos(ctx)
	kind(t, err, github.NoAccess)
	if _, _, err := f.API().Token(readTok.Token).Repo(ctx, repo2.Name(), ""); err == nil {
		t.Fatal("scoped read token must not access repo2")
	}

	writeTok := must(app.RepoToken(ctx, instID, repo1.ID(), map[string]string{"contents": "write"}))(t)
	repos, perms, _, ok = f.TokenInfo(writeTok.Token)
	if !ok || !slices.Equal(repos, []int64{repo1.ID()}) || perms["contents"] != "write" || len(perms) != 1 {
		t.Fatalf("unexpected write token info: ok=%v repos=%v perms=%v", ok, repos, perms)
	}

	// Unapproved permissions return Refused (422).
	a.SetPermissions(github.ReadPermissions)
	_, err = app.RepoToken(ctx, instID, repo1.ID(), map[string]string{"contents": "write"})
	kind(t, err, github.Refused)

	inst := must(app.Installation(ctx, instID))(t)
	missing := github.MissingPermissions(inst.Permissions, github.Permissions)
	if !slices.Equal(missing, []string{"actions:read", "contents:write", "pull_requests:write"}) {
		t.Fatalf("unexpected missing permissions: %v", missing)
	}
}

func TestPullCreateFindAndJobLogRedirect(t *testing.T) {
	f, ctx := githubtest.New(), t.Context()
	repo := f.NewRepo("nova-works/rocket", true)
	repo.LogRedirect(true)
	a := f.NewApp("nova-works")
	app := must(f.API().App(a.ID(), a.ClientID(), a.Key()))(t)
	instID := a.Install(repo)

	prTok := must(app.RepoToken(ctx, instID, repo.ID(), map[string]string{"pull_requests": "write"}))(t)
	prClient := f.API().Token(prTok.Token)

	created := must(prClient.CreatePull(ctx, repo.Name(), github.CreatePullInput{
		Title: "KUR-1 Fix bug", Body: "Done", Head: "kura/kur-1", Base: "main",
	}))(t)
	if created.Number == 0 || created.Branch != "kura/kur-1" || created.Base != "main" {
		t.Fatalf("unexpected PR: %+v", created)
	}
	found := must(prClient.FindOpenPull(ctx, repo.Name(), "kura/kur-1", "main"))(t)
	if found == nil || found.Number != created.Number {
		t.Fatalf("expected to find PR #%d, got %+v", created.Number, found)
	}
	// Duplicate open PR fails with 422 Refused.
	_, err := prClient.CreatePull(ctx, repo.Name(), github.CreatePullInput{
		Title: "Dup", Head: "kura/kur-1", Base: "main",
	})
	kind(t, err, github.Refused)

	// Mergeable false is returned by single-PR endpoint.
	mergeable := false
	repo.SetMergeable(created.Number, &mergeable, "dirty")
	detail := must(prClient.Pull(ctx, repo.Name(), created.Number))(t)
	if detail.Mergeable == nil || *detail.Mergeable || detail.MergeableState != "dirty" {
		t.Fatalf("unexpected mergeability: %+v", detail)
	}

	// Job log follows redirect without forwarding Authorization and keeps tail bytes.
	suiteID := repo.AddCheckSuite(created.Head, "completed", "failure")
	runID := repo.AddWorkflowRun(suiteID, created.Head, "completed", "failure")
	fullLog := strings.Repeat("A", 10000) + "TAIL-MARKER"
	jobID := repo.AddWorkflowJob(runID, "test", "completed", "failure", fullLog)

	actTok := must(app.RepoToken(ctx, instID, repo.ID(), map[string]string{"actions": "read"}))(t)
	actClient := f.API().Token(actTok.Token)
	tail := must(actClient.JobLog(ctx, repo.Name(), jobID, 64))(t)
	if len(tail) != 64 || !strings.HasSuffix(tail, "TAIL-MARKER") {
		t.Fatalf("unexpected log tail len=%d %q", len(tail), tail)
	}

	repo.SetWorkflowJobLogStatus(jobID, http.StatusNotFound)
	_, err = actClient.JobLog(ctx, repo.Name(), jobID, 64)
	kind(t, err, github.Gone)
}

func TestReaderTokenSubsetFallbackAndCheckSuiteRunCount(t *testing.T) {
	f, ctx := githubtest.New(), t.Context()
	repo := f.NewRepo("nova-works/rocket", true)
	a := f.NewApp("nova-works")
	instID := a.Install(repo)
	app := must(f.API().App(a.ID(), a.ClientID(), a.Key()))(t)

	// Missing checks/statuses/actions falls back once to the granted read-only subset.
	subset := map[string]string{"metadata": "read", "contents": "read", "pull_requests": "read", "issues": "read"}
	a.SetPermissions(subset)
	f.Calls()
	c := app.Client(instID)
	repos := must(c.Repos(ctx))(t)
	if len(repos) != 1 || repos[0].Name != repo.Name() {
		t.Fatalf("unexpected repos: %+v", repos)
	}
	var tokenCalls, instCalls int
	for _, call := range f.Calls() {
		if strings.Contains(call, "/access_tokens") {
			tokenCalls++
		}
		if strings.Contains(call, "/app/installations/") && !strings.Contains(call, "/access_tokens") {
			instCalls++
		}
	}
	if tokenCalls != 2 || instCalls != 1 {
		t.Fatalf("expected 2 access_tokens and 1 installation call, got tokens=%d inst=%d", tokenCalls, instCalls)
	}

	// No granted read permissions never retries access_tokens with an empty permissions body.
	a.SetPermissions(map[string]string{})
	f.Calls()
	_, err := app.Client(instID).Repos(ctx)
	kind(t, err, github.Refused)
	tokenCalls, instCalls = 0, 0
	for _, call := range f.Calls() {
		if strings.Contains(call, "/access_tokens") {
			tokenCalls++
		}
		if strings.Contains(call, "/app/installations/") && !strings.Contains(call, "/access_tokens") {
			instCalls++
		}
	}
	if tokenCalls != 1 || instCalls != 1 {
		t.Fatalf("expected 1 access_tokens and 1 installation call when no read perms granted, got tokens=%d inst=%d", tokenCalls, instCalls)
	}

	// CheckSuites exposes latest_check_runs_count.
	a.SetPermissions(github.Permissions)
	head := repo.BranchHead("main")
	emptySuite := repo.AddCheckSuite(head, "queued", "")
	runSuite := repo.AddCheckSuite(head, "completed", "success")
	repo.AddCheckRun(runSuite, "test", "completed", "success", "")
	suites := must(app.Client(instID).CheckSuites(ctx, repo.Name(), head))(t)
	got := map[int64]int{}
	for _, s := range suites {
		got[s.ID] = s.LatestCheckRunsCount
	}
	if got[emptySuite] != 0 || got[runSuite] != 1 {
		t.Fatalf("unexpected latest_check_runs_count: %+v", got)
	}
}
