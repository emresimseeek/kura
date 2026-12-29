package github_test

import (
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/emresimseeek/kura/internal/github"
	"github.com/emresimseeek/kura/internal/github/githubtest"
)

func TestEventsAndMissingEvents(t *testing.T) {
	for _, want := range []string{"pull_request_review", "pull_request_review_comment", "issue_comment"} {
		if !slices.Contains(github.Events, want) {
			t.Fatalf("Events missing %q: %v", want, github.Events)
		}
	}
	missing := github.MissingEvents([]string{"push", "pull_request"}, github.Events)
	if !slices.Contains(missing, "pull_request_review") || !slices.Contains(missing, "pull_request_review_comment") {
		t.Fatalf("unexpected missing events: %v", missing)
	}
}

func TestPreferredMergeMethod(t *testing.T) {
	cases := []struct {
		in   github.RepoMergeSettings
		want string
	}{
		{github.RepoMergeSettings{AllowSquashMerge: true, AllowMergeCommit: true, AllowRebaseMerge: true}, "squash"},
		{github.RepoMergeSettings{AllowMergeCommit: true, AllowRebaseMerge: true}, "merge"},
		{github.RepoMergeSettings{AllowRebaseMerge: true}, "rebase"},
		{github.RepoMergeSettings{}, ""},
	}
	for _, tc := range cases {
		if got := tc.in.PreferredMergeMethod(); got != tc.want {
			t.Fatalf("PreferredMergeMethod(%+v) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestParsePRCommentMessages(t *testing.T) {
	reviewBody, _ := json.Marshal(map[string]any{
		"action":       "submitted",
		"repository":   map[string]any{"id": 7},
		"pull_request": map[string]any{"number": 12},
		"review": map[string]any{
			"id": 99, "state": "changes_requested", "body": "Fix edge case",
			"user": map[string]any{"id": 42, "login": "ada", "type": "User"},
		},
	})
	m, err := github.ParseMessage("pull_request_review", reviewBody)
	if err != nil || m.PRComment == nil || m.PRComment.PRNumber != 12 || m.PRComment.ReviewID != 99 || m.PRComment.AuthorID != 42 || m.PRComment.State != "changes_requested" {
		t.Fatalf("unexpected review message: %+v err=%v", m, err)
	}

	inlineBody, _ := json.Marshal(map[string]any{
		"action":       "created",
		"repository":   map[string]any{"id": 7},
		"pull_request": map[string]any{"number": 12},
		"comment": map[string]any{
			"id": 101, "pull_request_review_id": 99, "path": "a/b.go", "original_line": 17, "body": "Check nil",
			"user": map[string]any{"id": 42, "login": "ada", "type": "User"},
		},
	})
	m, err = github.ParseMessage("pull_request_review_comment", inlineBody)
	if err != nil || m.PRComment == nil || m.PRComment.CommentID != 101 || m.PRComment.ReviewID != 99 || m.PRComment.Path != "a/b.go" || m.PRComment.Line != 17 {
		t.Fatalf("unexpected review comment message: %+v err=%v", m, err)
	}

	prIssueComment, _ := json.Marshal(map[string]any{
		"action":     "created",
		"repository": map[string]any{"id": 7},
		"issue":      map[string]any{"number": 12, "pull_request": map[string]any{}},
		"comment": map[string]any{
			"id": 202, "body": "Plain PR comment",
			"user": map[string]any{"id": 42, "login": "kura[bot]", "type": "Bot"},
		},
	})
	m, err = github.ParseMessage("issue_comment", prIssueComment)
	if err != nil || m.Issue != 0 || m.PRComment == nil || m.PRComment.PRNumber != 12 || !m.PRComment.AuthorBot {
		t.Fatalf("unexpected PR issue_comment message: %+v err=%v", m, err)
	}
}

func TestMergeDraftReadyAndCommits(t *testing.T) {
	ctx := t.Context()
	fake := githubtest.New()
	api := github.API{HTTP: fake.Client(), Now: fake.Now}
	repo := fake.NewRepo("nova-works/rocket", true)
	app := fake.NewApp("nova-works")
	instID := app.Install(repo)
	ga, err := api.App(app.ID(), app.ClientID(), app.Key())
	if err != nil {
		t.Fatal(err)
	}
	tok, err := ga.RepoToken(ctx, instID, repo.ID(), map[string]string{"pull_requests": "write", "contents": "write"})
	if err != nil {
		t.Fatal(err)
	}
	c := api.Token(tok.Token)
	repo.Branch("kura/nov-1", "main")
	head := repo.Commit("kura/nov-1", "bot", "Change")

	pr, err := c.CreatePull(ctx, repo.Name(), github.CreatePullInput{Title: "NOV-1", Head: "kura/nov-1", Base: "main", Draft: true})
	if err != nil || pr.State != github.Draft || !pr.Draft || pr.NodeID == "" {
		t.Fatalf("expected draft PR with node_id, got %+v err=%v", pr, err)
	}
	if err := c.MarkPullReady(ctx, pr.NodeID); err != nil {
		t.Fatalf("MarkPullReady: %v", err)
	}
	if repo.IsPullDraft(pr.Number) {
		t.Fatal("expected PR to be ready")
	}
	commits, truncated, err := c.PullCommits(ctx, repo.Name(), pr.Number, 100)
	if err != nil || truncated || len(commits) != 1 || commits[0].SHA != head {
		t.Fatalf("unexpected PullCommits: %+v truncated=%v err=%v", commits, truncated, err)
	}
	if _, err := c.MergePull(ctx, repo.Name(), pr.Number, github.MergePullInput{SHA: "0000000000000000000000000000000000000000", MergeMethod: "squash"}); github.KindOf(err) != github.Refused {
		t.Fatalf("expected wrong SHA merge refusal, got %v", err)
	}
	title := "NOV-1 (#1)"
	emptyMsg := ""
	res, err := c.MergePull(ctx, repo.Name(), pr.Number, github.MergePullInput{SHA: head, MergeMethod: "squash", CommitTitle: &title, CommitMessage: &emptyMsg})
	if err != nil || !res.Merged || repo.MergedMethod(pr.Number) != "squash" {
		t.Fatalf("unexpected merge result: %+v method=%q err=%v", res, repo.MergedMethod(pr.Number), err)
	}
	mc := repo.MergedCommit(pr.Number)
	if !mc.HasTitle || mc.Title != title || !mc.HasMessage || mc.Message != "" {
		t.Fatalf("unexpected merged commit: %+v", mc)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return fn(req) }

func TestMergePullJSONPresence(t *testing.T) {
	ctx := t.Context()
	fake := githubtest.New()
	repo := fake.NewRepo("nova-works/rocket", true)
	app := fake.NewApp("nova-works")
	instID := app.Install(repo)
	baseRT := fake.Client().Transport

	var bodies []map[string]json.RawMessage
	hc := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.Method == http.MethodPut && strings.HasSuffix(req.URL.Path, "/merge") {
			raw, err := io.ReadAll(req.Body)
			if err != nil {
				return nil, err
			}
			var m map[string]json.RawMessage
			if err := json.Unmarshal(raw, &m); err != nil {
				return nil, err
			}
			bodies = append(bodies, m)
			req.Body = io.NopCloser(strings.NewReader(string(raw)))
		}
		return baseRT.RoundTrip(req)
	})}
	api := github.API{HTTP: hc, Now: fake.Now}
	ga, err := api.App(app.ID(), app.ClientID(), app.Key())
	if err != nil {
		t.Fatal(err)
	}
	tok, err := ga.RepoToken(ctx, instID, repo.ID(), map[string]string{"pull_requests": "write", "contents": "write"})
	if err != nil {
		t.Fatal(err)
	}
	c := api.Token(tok.Token)

	openPR := func(branch string) (int64, string) {
		t.Helper()
		repo.Branch(branch, "main")
		head := repo.Commit(branch, "bot", "Change")
		pr, err := c.CreatePull(ctx, repo.Name(), github.CreatePullInput{Title: "feat: x", Head: branch, Base: "main"})
		if err != nil {
			t.Fatal(err)
		}
		return pr.Number, head
	}

	n1, h1 := openPR("kura/empty")
	title := "feat: x (#1)"
	empty := ""
	if _, err := c.MergePull(ctx, repo.Name(), n1, github.MergePullInput{SHA: h1, MergeMethod: "squash", CommitTitle: &title, CommitMessage: &empty}); err != nil {
		t.Fatal(err)
	}
	n2, h2 := openPR("kura/merge")
	if _, err := c.MergePull(ctx, repo.Name(), n2, github.MergePullInput{SHA: h2, MergeMethod: "merge"}); err != nil {
		t.Fatal(err)
	}
	n3, h3 := openPR("kura/rebase")
	if _, err := c.MergePull(ctx, repo.Name(), n3, github.MergePullInput{SHA: h3, MergeMethod: "rebase"}); err != nil {
		t.Fatal(err)
	}

	if len(bodies) != 3 {
		t.Fatalf("expected 3 merge requests, got %d", len(bodies))
	}
	if string(bodies[0]["commit_title"]) != `"feat: x (#1)"` || string(bodies[0]["commit_message"]) != `""` {
		t.Fatalf("squash must serialize commit_title and empty commit_message, got %v", bodies[0])
	}
	for i, name := range []string{"merge", "rebase"} {
		b := bodies[i+1]
		if _, ok := b["commit_title"]; ok {
			t.Fatalf("%s must omit commit_title, got %v", name, b)
		}
		if _, ok := b["commit_message"]; ok {
			t.Fatalf("%s must omit commit_message, got %v", name, b)
		}
	}
}
