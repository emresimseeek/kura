package repo

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

type gitHTTPServer struct {
	srv        *httptest.Server
	root       string
	token      string
	mu         sync.Mutex
	badAuths   int
	authSeen   []string
	trapHit    atomic.Bool
	trapSrv    *httptest.Server
	redirectOn atomic.Bool

	blockPushOnce atomic.Bool
	pushStarted   chan struct{}
	releasePush   chan struct{}
}

func newGitHTTPServer(t *testing.T, token string) *gitHTTPServer {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Fatalf("git binary required: %v", err)
	}
	g := &gitHTTPServer{
		root:        t.TempDir(),
		token:       token,
		pushStarted: make(chan struct{}),
		releasePush: make(chan struct{}),
	}
	trapSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			g.trapHit.Store(true)
		}
		http.Error(w, "trap", http.StatusForbidden)
	}))
	t.Cleanup(trapSrv.Close)
	g.trapSrv = trapSrv

	g.srv = httptest.NewServer(http.HandlerFunc(g.serveHTTP))
	t.Cleanup(g.srv.Close)
	return g
}

func (g *gitHTTPServer) createRepo(t *testing.T, name, defaultBranch string) (string, string) {
	t.Helper()
	bare := filepath.Join(g.root, filepath.FromSlash(name)+".git")
	if err := os.MkdirAll(filepath.Dir(bare), 0o700); err != nil {
		t.Fatal(err)
	}
	runPlainGit(t, "", "init", "--bare", "--initial-branch="+defaultBranch, bare)
	runPlainGit(t, bare, "config", "http.receivepack", "true")

	seed := t.TempDir()
	runPlainGit(t, "", "init", "--initial-branch="+defaultBranch, seed)
	runPlainGit(t, seed, "config", "user.name", "Seed")
	runPlainGit(t, seed, "config", "user.email", "seed@example.test")
	if err := os.WriteFile(filepath.Join(seed, "README.md"), []byte("hello\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(seed, ".gitignore"), []byte("*.ignored\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runPlainGit(t, seed, "add", "README.md", ".gitignore")
	runPlainGit(t, seed, "commit", "-m", "initial")
	runPlainGit(t, seed, "push", bare, "HEAD:refs/heads/"+defaultBranch)
	oid := strings.TrimSpace(runPlainGit(t, bare, "rev-parse", "refs/heads/"+defaultBranch))
	return bare, oid
}

func (g *gitHTTPServer) url(name string) string {
	return g.srv.URL + "/" + name + ".git"
}

func (g *gitHTTPServer) serveHTTP(w http.ResponseWriter, r *http.Request) {
	if g.redirectOn.Load() {
		http.Redirect(w, r, g.trapSrv.URL+"/steal", http.StatusFound)
		return
	}
	user, pass, ok := r.BasicAuth()
	if !ok || user != "x-access-token" || pass != g.token {
		g.mu.Lock()
		g.badAuths++
		g.mu.Unlock()
		w.Header().Set("WWW-Authenticate", `Basic realm="git"`)
		http.Error(w, "auth required", http.StatusUnauthorized)
		return
	}
	g.mu.Lock()
	g.authSeen = append(g.authSeen, r.URL.Path)
	g.mu.Unlock()

	p := strings.TrimPrefix(r.URL.Path, "/")
	switch {
	case strings.HasSuffix(p, ".git/info/refs"):
		repoRel := strings.TrimSuffix(p, "/info/refs")
		service := r.URL.Query().Get("service")
		if service != "git-upload-pack" && service != "git-receive-pack" {
			http.Error(w, "bad service", http.StatusBadRequest)
			return
		}
		repoPath := filepath.Join(g.root, filepath.FromSlash(repoRel))
		sub := strings.TrimPrefix(service, "git-")
		cmd := exec.CommandContext(r.Context(), "git", sub, "--stateless-rpc", "--advertise-refs", repoPath)
		out, err := cmd.Output()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/x-"+service+"-advertisement")
		header := "# service=" + service + "\n"
		fmt.Fprintf(w, "%04x%s0000", len(header)+4, header)
		_, _ = w.Write(out)
	case strings.HasSuffix(p, ".git/git-upload-pack"), strings.HasSuffix(p, ".git/git-receive-pack"):
		isReceive := strings.HasSuffix(p, ".git/git-receive-pack")
		suffix := "/git-upload-pack"
		service := "git-upload-pack"
		sub := "upload-pack"
		if isReceive {
			suffix = "/git-receive-pack"
			service = "git-receive-pack"
			sub = "receive-pack"
			if g.blockPushOnce.CompareAndSwap(true, false) {
				close(g.pushStarted)
				select {
				case <-g.releasePush:
				case <-r.Context().Done():
					return
				}
			}
		}
		repoRel := strings.TrimSuffix(p, suffix)
		repoPath := filepath.Join(g.root, filepath.FromSlash(repoRel))
		var body io.Reader = r.Body
		if r.Header.Get("Content-Encoding") == "gzip" {
			gz, err := gzip.NewReader(r.Body)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			defer gz.Close()
			body = gz
		}
		cmd := exec.CommandContext(r.Context(), "git", sub, "--stateless-rpc", repoPath)
		cmd.Stdin = body
		var out, errBuf bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &errBuf
		if err := cmd.Run(); err != nil {
			http.Error(w, errBuf.String(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/x-"+service+"-result")
		_, _ = w.Write(out.Bytes())
	default:
		http.NotFound(w, r)
	}
}

func runPlainGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=Test",
		"GIT_AUTHOR_EMAIL=test@example.test",
		"GIT_COMMITTER_NAME=Test",
		"GIT_COMMITTER_EMAIL=test@example.test",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
	return string(out)
}

func newTestManager(t *testing.T) *Manager {
	t.Helper()
	base := t.TempDir()
	m, err := NewManager(filepath.Join(base, "repos"), filepath.Join(base, "work"), filepath.Join(base, "sync"))
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	if err := m.SetStateDir(filepath.Join(base, "state")); err != nil {
		t.Fatalf("SetStateDir: %v", err)
	}
	return m
}

func TestValidateNamesAndURLs(t *testing.T) {
	t.Parallel()
	badRepos := []string{"", "../escape", "-flag", ".hidden", "owner/repo.", "owner\\repo", "CON/repo", "a/b/c/d/e"}
	for _, name := range badRepos {
		if err := ValidateRepoName(name); err == nil {
			t.Errorf("expected repo name %q to be rejected", name)
		}
	}
	if err := ValidateRepoName("acme/kura"); err != nil {
		t.Errorf("expected acme/kura valid: %v", err)
	}

	badKeys := []string{"", "..", "a/b", "-KUR-1", ".KUR-1", "NUL", "KUR 1"}
	for _, key := range badKeys {
		if err := ValidateIssueKey(key); err == nil {
			t.Errorf("expected issue key %q to be rejected", key)
		}
	}
	if err := ValidateIssueKey("KUR-12"); err != nil {
		t.Errorf("expected KUR-12 valid: %v", err)
	}

	badBranches := []string{"", "-main", "a..b", "a//b", "a@{0}", "@", "HEAD", "foo.lock", "foo/.bar", "bad name", "a~1", "a:b"}
	for _, b := range badBranches {
		if err := ValidateBranchName(b); err == nil {
			t.Errorf("expected branch %q to be rejected", b)
		}
	}

	badURLs := []string{
		"file:///tmp/repo.git",
		"ext::sh -c id",
		"ssh://git@github.com/a/b.git",
		"http://example.com/a/b.git",
		"https://user:pass@github.com/a/b.git",
		"https://github.com/a/b.git?x=1",
		"https://github.com/a/b.git#frag",
		"https://github.com/a/../b.git",
		"-upload-pack=evil",
	}
	for _, u := range badURLs {
		if _, _, err := ValidateCloneURL(u); err == nil {
			t.Errorf("expected URL %q rejected", u)
		}
	}
	if _, allowHTTP, err := ValidateCloneURL("https://github.com/acme/kura.git"); err != nil || allowHTTP {
		t.Errorf("expected https valid and allowHTTP=false, got %v, %v", allowHTTP, err)
	}
	if _, allowHTTP, err := ValidateCloneURL("http://127.0.0.1:9999/acme/kura.git"); err != nil || !allowHTTP {
		t.Errorf("expected loopback http valid and allowHTTP=true, got %v, %v", allowHTTP, err)
	}
}

func TestFormatCommitMessage(t *testing.T) {
	t.Parallel()
	ans := "First pass.\nCommit: KUR-1 draft\nDone.\nCommit: KUR-1 fix login\n\U0001F916 Generated with [Foo](https://example.test)\nCo-authored-by: Bot <b@e>\nSigned-off-by: X <x@e>\nMade-by: Bot\nAssisted-by: Tool\nReviewed-by: Tool\n"
	if got := FormatCommitMessage(ans, "KUR-1", "Login"); got != "KUR-1 fix login" {
		t.Fatalf("got %q, want %q", got, "KUR-1 fix login")
	}
	if got := FormatCommitMessage("Commit: Co-authored-by: Bot <b@e>", "KUR-1", "Fallback"); got != "Fallback" {
		t.Fatalf("trailer-only Commit line should fall back, got %q", got)
	}
	if got := FormatCommitMessage("Commit: KUR-1 fix — Generated with [Tool](https://example.test)", "KUR-1", "Fallback"); got != "KUR-1 fix" {
		t.Fatalf("inline trailer should be stripped, got %q", got)
	}
	if got := FormatCommitMessage("Commit: KUR-1 fix by alice@example.com", "KUR-1", "Fallback"); got != "Fallback" {
		t.Fatalf("email in Commit line should fall back, got %q", got)
	}
	if got := FormatCommitMessage("Commit: KUR-1 see https://openai.com/doc", "KUR-1", "Fallback"); got != "Fallback" {
		t.Fatalf("maker link in Commit line should fall back, got %q", got)
	}
}

func TestCleanPRTitleAndBody(t *testing.T) {
	t.Parallel()
	raw := "\n\nFixed the login check.\n\n\n## Changes\n- Updated auth\n  - Kept indentation\n\nCommit: KUR-152 fix login\n\U0001F916 Generated with [Foo](https://example.test)\n**Made-by:** Bot\n> Reviewed-by: checker\nCo-authored-by: Bot <b@e>\nContact alice@example.com for details\nSee https://openai.com/doc\nDone — Assisted-by: Helper\n\n"
	want := "Fixed the login check.\n\n## Changes\n- Updated auth\n  - Kept indentation\n\nDone"
	if got := CleanPRBody(raw); got != want {
		t.Fatalf("CleanPRBody mismatch:\ngot:\n%q\nwant:\n%q", got, want)
	}
	if got := CleanPRBody("Commit: KUR-152 only commit line\nCo-authored-by: Bot <b@e>"); got != "" {
		t.Fatalf("expected empty body after stripping Commit and trailer, got %q", got)
	}
	if got := CleanPRTitle("KUR-152 Fix login — Generated with Tool", "KUR-152"); got != "KUR-152 Fix login" {
		t.Fatalf("CleanPRTitle inline trailer mismatch: %q", got)
	}
	if got := CleanPRTitle("KUR-152 Fix alice@example.com", "KUR-152"); got != "KUR-152" {
		t.Fatalf("CleanPRTitle email fallback mismatch: %q", got)
	}
	if got := CleanPRTitle("KUR-152 See https://claude.ai", "KUR-152"); got != "KUR-152" {
		t.Fatalf("CleanPRTitle maker link fallback mismatch: %q", got)
	}
}

func TestParseCommitSubjectAndPRText(t *testing.T) {
	t.Parallel()
	workDir := "/tmp/runner-1/work/NOVA-7-abcdef123456"
	runnerDir := "/tmp/runner-1"

	// Commit subject > 72 runes sets tooLong without cutting mid-sentence.
	longSubj := "fix(runner): keep a paired runner alive when a proxy answers with 401 or 403 for hours"
	ans := strings.Join([]string{
		"Checking files in file://" + workDir + "/internal/x.go.",
		"PR-Title: fix(runner): keep runner alive on proxy 401/403",
		"PR-Body:",
		"Keeps paired runners retrying on proxy auth errors.",
		"",
		"See [client.go](file://" + workDir + "/internal/runner/client.go#L42).",
		"",
		"```sh",
		"Commit: ignored inside code fence",
		"End-PR",
		"```",
		"End-PR",
		"Team note: build b-999 passed, waiting on Alice.",
		"Commit: " + longSubj,
	}, "\n")

	subj, found, tooLong := ParseCommitSubjectIn(ans, []string{workDir}, []string{runnerDir})
	if !found || !tooLong || subj != longSubj {
		t.Fatalf("ParseCommitSubjectIn got (%q, %v, %v), want (%q, true, true)", subj, found, tooLong, longSubj)
	}
	if formatted := FormatCommitMessageIn(ans, "NOVA-7", "Title", []string{workDir}, []string{runnerDir}); formatted != longSubj {
		t.Fatalf("FormatCommitMessageIn must not cut at 72 chars: got %q", formatted)
	}

	parsed := ParsePRTextIn(ans, []string{workDir}, []string{runnerDir})
	if !parsed.HasTitle || parsed.Title != "fix(runner): keep runner alive on proxy 401/403" {
		t.Fatalf("unexpected PR title: %+v", parsed)
	}
	wantBody := "Keeps paired runners retrying on proxy auth errors.\n\nSee internal/runner/client.go:42.\n\n```sh\nCommit: ignored inside code fence\nEnd-PR\n```"
	if !parsed.HasBody || parsed.Body != wantBody {
		t.Fatalf("unexpected PR body:\ngot:\n%q\nwant:\n%q", parsed.Body, wantBody)
	}
	if strings.Contains(parsed.Body, "Team note") || strings.Contains(parsed.Body, "b-999") {
		t.Fatalf("team note leaked into PR body: %q", parsed.Body)
	}

	// PR-Body without End-PR stops before a standalone Commit: line.
	noEnd := "PR-Body:\nShort user summary.\n\nCommit: feat(ui): add button\nWaiting for Bob."
	p2 := ParsePRTextIn(noEnd, nil, nil)
	if !p2.HasBody || p2.Body != "Short user summary." {
		t.Fatalf("unexpected PR body without End-PR: %+v", p2)
	}
	if s2, ok, tl := ParseCommitSubjectIn(noEnd, nil, nil); !ok || tl || s2 != "feat(ui): add button" {
		t.Fatalf("unexpected commit subject: (%q, %v, %v)", s2, ok, tl)
	}

	// Commit line with runner path is rewritten.
	s3, ok, _ := ParseCommitSubjectIn("Commit: fix: handle file://"+workDir+"/a.go#L5", []string{workDir}, []string{runnerDir})
	if !ok || s3 != "fix: handle a.go:5" {
		t.Fatalf("expected rewritten commit subject, got %q (ok=%v)", s3, ok)
	}

	// No PR-Body block yields HasBody=false even when prose is present.
	p3 := ParsePRTextIn("Left uncommitted on branch. Build b-12 failed.\nCommit: fix: retry", nil, nil)
	if p3.HasBody || p3.Body != "" {
		t.Fatalf("expected no explicit PR body, got %+v", p3)
	}
}

func TestFallbackTexts(t *testing.T) {
	t.Parallel()
	// The key of an issue means nothing to the readers of the repository.
	if got := FormatCommitMessage("No line for the commit.", "NOVA-7", "Fix crash"); got != "Fix crash" {
		t.Fatalf("got the commit message %q", got)
	}
	if got := FormatFallbackPRBody("NOVA-7", "Fix crash", "It fell over.", false, nil, nil); got != "Fix crash\n\nIt fell over." {
		t.Fatalf("got the text %q", got)
	}

	// Outside fallback strips HTML, images, links, bare URLs, @mentions, trailers, emails, and shortens cleanly.
	hostile := "<!-- hidden --><b>Click</b> ![img](https://evil.test/x.png) [here](https://evil.test) @alice https://spam.test\nContact bob@example.com\nGenerated with Evil\n" + strings.Repeat("word ", 100)
	got := FormatFallbackPRBody("KUR-42", "Fix crash", hostile, true, nil, nil)
	for _, bad := range []string{"<!--", "<b>", "https://evil.test", "https://spam.test", "@alice", "bob@example.com", "Generated with"} {
		if strings.Contains(got, bad) {
			t.Fatalf("outside fallback leaked %q:\n%s", bad, got)
		}
	}
	if strings.Contains(got, "KUR-42") {
		t.Fatalf("the key of the issue is in the text:\n%s", got)
	}
	if len([]rune(got)) > 360 {
		t.Fatalf("expected shortened outside fallback, got %d runes:\n%s", len([]rune(got)), got)
	}

	// CommitTurn strips runner paths from messages directly and preserves co-author trailer.
	const tok = "tok-strip"
	srv := newGitHTTPServer(t, tok)
	srv.createRepo(t, "acme/strip", "main")
	m := newTestManager(t)
	ctx := context.Background()
	prep, err := m.Prepare(ctx, PrepareRequest{
		RepoName: "acme/strip", CloneURL: srv.url("acme/strip"),
		DefaultBranch: "main", Branch: "kura/kur-42", IssueKey: "KUR-42", ReadToken: tok,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(prep.WorktreeDir, "a.go"), []byte("package a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := m.CommitTurn(ctx, CommitRequest{
		RepoName: "acme/strip", DefaultBranch: "main", Branch: "kura/kur-42", IssueKey: "KUR-42",
		Message:    "fix: update file://" + prep.WorktreeDir + "/a.go",
		Coauthor:   ProgramCoauthor("claude code"),
		AuthorName: "Bot", AuthorEmail: "bot@example.test",
	}); err != nil {
		t.Fatal(err)
	}
	bare := filepath.Join(m.ReposDir, "acme", "strip.git")
	body := strings.TrimRight(runPlainGit(t, bare, "log", "-1", "--format=%B", "refs/heads/kura/kur-42"), "\r\n")
	want := "fix: update a.go\n\nCo-authored-by: Claude Code <noreply@anthropic.com>"
	if body != want {
		t.Fatalf("CommitTurn body mismatch:\ngot:  %q\nwant: %q", body, want)
	}
}

func TestCheckGitVersion(t *testing.T) {
	t.Parallel()
	if err := checkGitVersionString("git version 2.38.0"); err != nil {
		t.Errorf("expected 2.38.0 valid: %v", err)
	}
	if err := checkGitVersionString("git version 2.54.0 (Apple Git-157)"); err != nil {
		t.Errorf("expected 2.54.0 valid: %v", err)
	}
	if err := checkGitVersionString("git version 2.37.9"); err == nil {
		t.Error("expected 2.37.9 rejected")
	}
}

func TestSafeRelTreePathAndConflictMarkers(t *testing.T) {
	t.Parallel()
	badPaths := []string{
		".git/config",
		"sub/.git/hooks/pre-commit",
		"sub/.GIT/config",
		"git~1/config",
		"sub/GIT~2/HEAD",
		".g\u200cit/config",
		".git. /config",
		".git::$INDEX_ALLOCATION/config",
		"sub/.g\u200dit. /config",
		"../escape",
		"a\\b",
	}
	for _, p := range badPaths {
		if isSafeRelTreePath(p) {
			t.Errorf("expected path %q rejected", p)
		}
	}
	for _, p := range []string{"README.md", "src/main.go", ".github/workflows/ci.yml", ".gitignore", ".gitattributes"} {
		if !isSafeRelTreePath(p) {
			t.Errorf("expected path %q accepted", p)
		}
	}

	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	// Markdown heading underline ======= must not count as a conflict marker,
	// and lines > 1 MiB must scan without error.
	md := "Title\n=======\n" + strings.Repeat("a", 2<<20) + "\n"
	if err := os.WriteFile(filepath.Join(dir, "ok.md"), []byte(md), 0o600); err != nil {
		t.Fatal(err)
	}
	has, err := hasConflictMarkers(root, "ok.md")
	if err != nil || has {
		t.Fatalf("expected no conflict markers on ok.md, got has=%v err=%v", has, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bad.md"), []byte("x\n<<<<<<< ours\ny\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	has, err = hasConflictMarkers(root, "bad.md")
	if err != nil || !has {
		t.Fatalf("expected conflict marker detected on bad.md, got has=%v err=%v", has, err)
	}
}

func TestIntegrateFastForwardMergeConflictAndSymlink(t *testing.T) {
	t.Parallel()
	const tok = "secret_git_token_int_1"
	srv := newGitHTTPServer(t, tok)
	bare, mainOID := srv.createRepo(t, "acme/int", "main")
	m := newTestManager(t)
	ctx := context.Background()

	prep, err := m.Prepare(ctx, PrepareRequest{
		RepoName: "acme/int", CloneURL: srv.url("acme/int"),
		DefaultBranch: "main", Branch: "kura/kur-5", IssueKey: "KUR-5", ReadToken: tok,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Keep an ignored file that must survive every integrate step.
	ignoredFile := filepath.Join(prep.WorktreeDir, "build.ignored")
	if err := os.WriteFile(ignoredFile, []byte("keep\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Someone pushes a fast-forward commit to kura/kur-5.
	other := t.TempDir()
	runPlainGit(t, "", "clone", bare, other)
	runPlainGit(t, other, "checkout", "-b", "kura/kur-5")
	if err := os.WriteFile(filepath.Join(other, "their.txt"), []byte("v1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runPlainGit(t, other, "add", "their.txt")
	runPlainGit(t, other, "commit", "-m", "their v1")
	runPlainGit(t, other, "push", "origin", "kura/kur-5")
	ffOID := strings.TrimSpace(runPlainGit(t, bare, "rev-parse", "refs/heads/kura/kur-5"))

	if _, _, err := m.FetchRemoteBranch(ctx, "acme/int", srv.url("acme/int"), "main", "kura/kur-5", "KUR-5", tok); err != nil {
		t.Fatal(err)
	}
	// Uncommitted local edit gets committed before fast-forward/merge.
	if err := os.WriteFile(filepath.Join(prep.WorktreeDir, "local.txt"), []byte("mine\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	intRes, err := m.Integrate(ctx, IntegrateRequest{
		RepoName: "acme/int", DefaultBranch: "main", Branch: "kura/kur-5", IssueKey: "KUR-5",
		TargetOID: ffOID, CommitMessage: "KUR-5 local", MergeMessage: "KUR-5 merge",
		AuthorName: "Bot", AuthorEmail: "bot@example.test",
	})
	if err != nil || !intRes.Merged || intRes.Conflicts {
		t.Fatalf("expected clean three-way merge, got %+v err=%v", intRes, err)
	}
	if _, err := os.Stat(filepath.Join(prep.WorktreeDir, "their.txt")); err != nil {
		t.Fatalf("expected their.txt materialized: %v", err)
	}
	if data, err := os.ReadFile(ignoredFile); err != nil || string(data) != "keep\n" {
		t.Fatalf("ignored file lost: %q err=%v", string(data), err)
	}
	repoPath := filepath.Join(m.ReposDir, "acme", "int.git")
	parents := strings.Fields(strings.TrimSpace(runPlainGit(t, repoPath, "show", "-s", "--format=%P", "refs/heads/kura/kur-5")))
	if len(parents) != 2 {
		t.Fatalf("expected 2-parent merge commit, got %v", parents)
	}

	// Conflicting edit on README.md.
	if err := os.WriteFile(filepath.Join(other, "README.md"), []byte("theirs\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runPlainGit(t, other, "add", "README.md")
	runPlainGit(t, other, "commit", "-m", "conflict theirs")
	runPlainGit(t, other, "push", "origin", "kura/kur-5")
	conflictOID := strings.TrimSpace(runPlainGit(t, bare, "rev-parse", "refs/heads/kura/kur-5"))

	if err := os.WriteFile(filepath.Join(prep.WorktreeDir, "README.md"), []byte("ours\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := m.FetchRemoteBranch(ctx, "acme/int", srv.url("acme/int"), "main", "kura/kur-5", "KUR-5", tok); err != nil {
		t.Fatal(err)
	}
	cRes, err := m.Integrate(ctx, IntegrateRequest{
		RepoName: "acme/int", DefaultBranch: "main", Branch: "kura/kur-5", IssueKey: "KUR-5",
		TargetOID: conflictOID, CommitMessage: "KUR-5 ours", MergeMessage: "KUR-5 merge",
		AuthorName: "Bot", AuthorEmail: "bot@example.test",
	})
	if err != nil || !cRes.Conflicts || len(cRes.ConflictFiles) != 1 || cRes.ConflictFiles[0] != "README.md" {
		t.Fatalf("expected README.md conflict, got %+v err=%v", cRes, err)
	}
	if cRes.SecondParent != conflictOID {
		t.Fatalf("unexpected second parent: %s want %s", cRes.SecondParent, conflictOID)
	}
	// CommitTurn refuses while conflict markers remain.
	if _, err := m.CommitTurn(ctx, CommitRequest{
		RepoName: "acme/int", DefaultBranch: "main", Branch: "kura/kur-5", IssueKey: "KUR-5",
		Message: "KUR-5 bad", AuthorName: "Bot", AuthorEmail: "bot@example.test",
		MergeSecondParent: cRes.SecondParent, ConflictFiles: cRes.ConflictFiles,
	}); !errors.Is(err, ErrConflicts) {
		t.Fatalf("expected ErrConflicts, got %v", err)
	}
	// Resolving strictly to "ours" must still create a 2-parent merge commit.
	if err := os.WriteFile(filepath.Join(prep.WorktreeDir, "README.md"), []byte("ours\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	resolved, err := m.CommitTurn(ctx, CommitRequest{
		RepoName: "acme/int", DefaultBranch: "main", Branch: "kura/kur-5", IssueKey: "KUR-5",
		Message: "KUR-5 resolved", AuthorName: "Bot", AuthorEmail: "bot@example.test",
		MergeSecondParent: cRes.SecondParent, ConflictFiles: cRes.ConflictFiles,
	})
	if err != nil || !resolved.Committed {
		t.Fatalf("expected resolved merge commit, got %+v err=%v", resolved, err)
	}
	parents2 := strings.Fields(strings.TrimSpace(runPlainGit(t, repoPath, "show", "-s", "--format=%P", resolved.HeadOID)))
	if len(parents2) != 2 || parents2[1] != conflictOID {
		t.Fatalf("expected 2 parents ending with %s, got %v", conflictOID, parents2)
	}

	// Symlink parent directory must block writes outside the worktree.
	if runtime.GOOS != "windows" {
		outside := t.TempDir()
		_ = os.MkdirAll(filepath.Join(other, "sub"), 0o700)
		_ = os.WriteFile(filepath.Join(other, "sub", "new.txt"), []byte("escape\n"), 0o600)
		runPlainGit(t, other, "add", "sub/new.txt")
		runPlainGit(t, other, "commit", "-m", "add sub/new")
		runPlainGit(t, other, "push", "origin", "kura/kur-5")
		symTargetOID := strings.TrimSpace(runPlainGit(t, bare, "rev-parse", "refs/heads/kura/kur-5"))
		if err := os.Symlink(outside, filepath.Join(prep.WorktreeDir, "sub")); err != nil {
			t.Fatal(err)
		}
		if _, _, err := m.FetchRemoteBranch(ctx, "acme/int", srv.url("acme/int"), "main", "kura/kur-5", "KUR-5", tok); err != nil {
			t.Fatal(err)
		}
		if _, err := m.Integrate(ctx, IntegrateRequest{
			RepoName: "acme/int", DefaultBranch: "main", Branch: "kura/kur-5", IssueKey: "KUR-5",
			TargetOID: symTargetOID, CommitMessage: "x", MergeMessage: "m",
			AuthorName: "Bot", AuthorEmail: "bot@example.test",
		}); !errors.Is(err, ErrTamperedWorktree) {
			t.Fatalf("expected ErrTamperedWorktree for symlink parent, got %v", err)
		}
		if _, err := os.Stat(filepath.Join(outside, "new.txt")); err == nil {
			t.Fatalf("write escaped outside worktree via symlink parent")
		}
	}
	_ = mainOID
}

func TestPrepareCommitPushAndExistingBranch(t *testing.T) {
	t.Parallel()
	const tok = "secret_git_token_123456"
	srv := newGitHTTPServer(t, tok)
	bare, mainOID := srv.createRepo(t, "acme/app", "main")
	m := newTestManager(t)
	ctx := context.Background()

	prep, err := m.Prepare(ctx, PrepareRequest{
		RepoName:      "acme/app",
		CloneURL:      srv.url("acme/app"),
		DefaultBranch: "main",
		Branch:        "kura/kur-1",
		IssueKey:      "KUR-1",
		ReadToken:     tok,
	})
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if prep.BaseOID != mainOID || prep.RemoteOID != "" {
		t.Fatalf("unexpected prep: %+v", prep)
	}

	// Agent's copy is standalone (directory .git, no remote) and supports status/diff/log.
	if st, err := os.Lstat(filepath.Join(prep.WorktreeDir, ".git")); err != nil || !st.IsDir() {
		t.Fatalf("expected standalone .git directory in working copy, got st=%v err=%v", st, err)
	}
	if rem := strings.TrimSpace(runPlainGit(t, prep.WorktreeDir, "remote")); rem != "" {
		t.Fatalf("expected no remote in agent working copy, got %q", rem)
	}
	_ = runPlainGit(t, prep.WorktreeDir, "log", "-n", "1")
	_ = runPlainGit(t, prep.WorktreeDir, "status")

	// No changes means no commit.
	empty, err := m.CommitTurn(ctx, CommitRequest{
		RepoName: "acme/app", DefaultBranch: "main", Branch: "kura/kur-1", IssueKey: "KUR-1",
		Message: "KUR-1 empty", AuthorName: "Bot", AuthorEmail: "bot@example.test",
	})
	if err != nil || empty.Committed || empty.HeadOID != mainOID {
		t.Fatalf("expected no commit when clean, got %+v err=%v", empty, err)
	}

	// Agent edits files, leaves an ignored file, and even commits inside its own .git with trailers.
	if err := os.WriteFile(filepath.Join(prep.WorktreeDir, "feature.txt"), []byte("work\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(prep.WorktreeDir, "tmp.ignored"), []byte("skip\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runPlainGit(t, prep.WorktreeDir, "add", "feature.txt")
	runPlainGit(t, prep.WorktreeDir, "commit", "-m", "Agent msg\n\nCo-authored-by: Agent <a@e>")
	runPlainGit(t, prep.WorktreeDir, "tag", "should-not-push")
	if err := os.WriteFile(filepath.Join(prep.WorktreeDir, "extra.txt"), []byte("more\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	com, err := m.CommitTurn(ctx, CommitRequest{
		RepoName: "acme/app", DefaultBranch: "main", Branch: "kura/kur-1", IssueKey: "KUR-1",
		Message:     "KUR-1 add feature\nCo-authored-by: Evil <e@e>",
		AuthorName:  "Runner Bot",
		AuthorEmail: "bot@example.test",
	})
	if err != nil || !com.Committed {
		t.Fatalf("CommitTurn: %+v err=%v", com, err)
	}

	pushed, err := m.Push(ctx, PushRequest{
		RepoName:      "acme/app",
		CloneURL:      srv.url("acme/app"),
		DefaultBranch: "main",
		Branch:        "kura/kur-1",
		IssueKey:      "KUR-1",
		BaseOID:       prep.BaseOID,
		PushToken:     tok,
	})
	if err != nil {
		t.Fatalf("Push: %v", err)
	}
	if !pushed.Pushed || pushed.HeadOID != com.HeadOID || pushed.RemoteOID != com.HeadOID {
		t.Fatalf("unexpected push result: %+v", pushed)
	}

	// Verify single commit on top of main, setup author/committer, stripped trailers, no ignored files, no tags.
	if got := strings.TrimSpace(runPlainGit(t, bare, "rev-parse", "refs/heads/kura/kur-1^")); got != mainOID {
		t.Fatalf("expected single commit on top of main, parent=%s want=%s", got, mainOID)
	}
	fmtOut := runPlainGit(t, bare, "log", "-1", "--format=%an|%ae|%cn|%ce|%B", "refs/heads/kura/kur-1")
	if !strings.HasPrefix(fmtOut, "Runner Bot|bot@example.test|Runner Bot|bot@example.test|KUR-1 add feature") {
		t.Fatalf("unexpected commit metadata: %q", fmtOut)
	}
	if strings.Contains(strings.ToLower(fmtOut), "co-authored-by") {
		t.Fatalf("trailer leaked into commit: %q", fmtOut)
	}
	files := runPlainGit(t, bare, "ls-tree", "--name-only", "refs/heads/kura/kur-1")
	if !strings.Contains(files, "feature.txt") || !strings.Contains(files, "extra.txt") || strings.Contains(files, "tmp.ignored") {
		t.Fatalf("unexpected files in commit tree: %q", files)
	}
	if tags := strings.TrimSpace(runPlainGit(t, bare, "tag")); tags != "" {
		t.Fatalf("tags should not be pushed, got %q", tags)
	}

	// Recovery: calling Push again with lost ExpectedRemoteOID reports AlreadyOnRemote.
	again, err := m.Push(ctx, PushRequest{
		RepoName:      "acme/app",
		CloneURL:      srv.url("acme/app"),
		DefaultBranch: "main",
		Branch:        "kura/kur-1",
		IssueKey:      "KUR-1",
		BaseOID:       prep.BaseOID,
		PushToken:     tok,
	})
	if err != nil {
		t.Fatalf("second Push: %v", err)
	}
	if !again.AlreadyOnRemote || again.Pushed {
		t.Fatalf("expected AlreadyOnRemote, got %+v", again)
	}

	// Fresh manager opens the existing remote branch as-is.
	m2 := newTestManager(t)
	prep2, err := m2.Prepare(ctx, PrepareRequest{
		RepoName:      "acme/app",
		CloneURL:      srv.url("acme/app"),
		DefaultBranch: "main",
		Branch:        "kura/kur-1",
		IssueKey:      "KUR-1",
		ReadToken:     tok,
	})
	if err != nil {
		t.Fatalf("second Prepare: %v", err)
	}
	if prep2.RemoteOID != com.HeadOID || prep2.BaseOID != com.HeadOID {
		t.Fatalf("expected existing remote branch oid %s, got %+v", com.HeadOID, prep2)
	}
}

func TestPushRefusesRemoteMoved(t *testing.T) {
	t.Parallel()
	const tok = "secret_git_token_moved"
	srv := newGitHTTPServer(t, tok)
	bare, _ := srv.createRepo(t, "acme/moved", "main")
	m := newTestManager(t)
	ctx := context.Background()

	prep, err := m.Prepare(ctx, PrepareRequest{
		RepoName:      "acme/moved",
		CloneURL:      srv.url("acme/moved"),
		DefaultBranch: "main",
		Branch:        "kura/kur-2",
		IssueKey:      "KUR-2",
		ReadToken:     tok,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Someone else creates and pushes kura/kur-2 on the remote.
	other := t.TempDir()
	runPlainGit(t, "", "clone", bare, other)
	runPlainGit(t, other, "checkout", "-b", "kura/kur-2")
	if err := os.WriteFile(filepath.Join(other, "other.txt"), []byte("theirs\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runPlainGit(t, other, "add", "other.txt")
	runPlainGit(t, other, "commit", "-m", "other commit")
	runPlainGit(t, other, "push", "origin", "kura/kur-2")
	theirOID := strings.TrimSpace(runPlainGit(t, bare, "rev-parse", "refs/heads/kura/kur-2"))

	// Agent edits locally and runner commits it.
	if err := os.WriteFile(filepath.Join(prep.WorktreeDir, "mine.txt"), []byte("mine\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := m.CommitTurn(ctx, CommitRequest{
		RepoName: "acme/moved", DefaultBranch: "main", Branch: "kura/kur-2", IssueKey: "KUR-2",
		Message: "KUR-2 mine", AuthorName: "Bot", AuthorEmail: "bot@example.test",
	}); err != nil {
		t.Fatal(err)
	}

	_, err = m.Push(ctx, PushRequest{
		RepoName:      "acme/moved",
		CloneURL:      srv.url("acme/moved"),
		DefaultBranch: "main",
		Branch:        "kura/kur-2",
		IssueKey:      "KUR-2",
		BaseOID:       prep.BaseOID,
		PushToken:     tok,
	})
	if !errors.Is(err, ErrRemoteMoved) {
		t.Fatalf("expected ErrRemoteMoved, got %v", err)
	}
	if got := strings.TrimSpace(runPlainGit(t, bare, "rev-parse", "refs/heads/kura/kur-2")); got != theirOID {
		t.Fatalf("remote branch was overwritten: got %s, want %s", got, theirOID)
	}
}

func TestPushRejectedReasonAndWorkflows(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("shell hook test uses unix shell")
	}
	const tok = "secret_push_token_42"
	const urlTok = "embedded_url_secret_99"
	srv := newGitHTTPServer(t, tok)
	ctx := context.Background()

	t.Run("reason_without_credentials", func(t *testing.T) {
		bare, _ := srv.createRepo(t, "acme/rejected", "main")
		hookPath := filepath.Join(bare, "hooks", "pre-receive")
		longTail := strings.Repeat("x", 500)
		hook := fmt.Sprintf("#!/bin/sh\necho \"blocked by hook policy for https://x-access-token:%s@127.0.0.1/acme/rejected.git token=%s %s\" >&2\nexit 1\n", urlTok, tok, longTail)
		if err := os.WriteFile(hookPath, []byte(hook), 0o700); err != nil {
			t.Fatal(err)
		}

		m := newTestManager(t)
		prep, err := m.Prepare(ctx, PrepareRequest{
			RepoName: "acme/rejected", CloneURL: srv.url("acme/rejected"),
			DefaultBranch: "main", Branch: "kura/rej-1", IssueKey: "REJ-1", ReadToken: tok,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(prep.WorktreeDir, "a.txt"), []byte("change\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := m.CommitTurn(ctx, CommitRequest{
			RepoName: "acme/rejected", DefaultBranch: "main", Branch: "kura/rej-1", IssueKey: "REJ-1",
			Message: "change", AuthorName: "Bot", AuthorEmail: "bot@example.test",
		}); err != nil {
			t.Fatal(err)
		}
		_, err = m.Push(ctx, PushRequest{
			RepoName: "acme/rejected", CloneURL: srv.url("acme/rejected"),
			DefaultBranch: "main", Branch: "kura/rej-1", IssueKey: "REJ-1",
			BaseOID: prep.BaseOID, PushToken: tok,
		})
		var pe *PushRejectedError
		if !errors.Is(err, ErrPushRejected) || !errors.As(err, &pe) {
			t.Fatalf("expected PushRejectedError, got %v", err)
		}
		msg := err.Error()
		if !strings.Contains(msg, "[remote rejected]") || !strings.Contains(msg, "blocked by hook policy") {
			t.Fatalf("expected porcelain rejection and remote message, got %q", msg)
		}
		for _, secret := range []string{tok, urlTok, "x-access-token:"} {
			if strings.Contains(msg, secret) {
				t.Fatalf("secret %q leaked into error: %q", secret, msg)
			}
		}
		if len([]rune(pe.Reason)) > maxPushErrorRunes {
			t.Fatalf("reason exceeded limit (%d runes): %d", maxPushErrorRunes, len([]rune(pe.Reason)))
		}
		if len(pe.WorkflowFiles) != 0 {
			t.Fatalf("expected no workflow files, got %v", pe.WorkflowFiles)
		}
	})

	t.Run("workflow_file", func(t *testing.T) {
		bare, _ := srv.createRepo(t, "acme/workflows", "main")
		hookPath := filepath.Join(bare, "hooks", "pre-receive")
		hook := "#!/bin/sh\necho \"refusing to allow a GitHub App to create or update workflow\" >&2\nexit 1\n"
		if err := os.WriteFile(hookPath, []byte(hook), 0o700); err != nil {
			t.Fatal(err)
		}

		m := newTestManager(t)
		prep, err := m.Prepare(ctx, PrepareRequest{
			RepoName: "acme/workflows", CloneURL: srv.url("acme/workflows"),
			DefaultBranch: "main", Branch: "kura/wf-1", IssueKey: "WF-1", ReadToken: tok,
		})
		if err != nil {
			t.Fatal(err)
		}
		wfPath := filepath.Join(prep.WorktreeDir, ".github", "workflows", "ci.yml")
		if err := os.MkdirAll(filepath.Dir(wfPath), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(wfPath, []byte("name: ci\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := m.CommitTurn(ctx, CommitRequest{
			RepoName: "acme/workflows", DefaultBranch: "main", Branch: "kura/wf-1", IssueKey: "WF-1",
			Message: "add workflow", AuthorName: "Bot", AuthorEmail: "bot@example.test",
		}); err != nil {
			t.Fatal(err)
		}
		_, err = m.Push(ctx, PushRequest{
			RepoName: "acme/workflows", CloneURL: srv.url("acme/workflows"),
			DefaultBranch: "main", Branch: "kura/wf-1", IssueKey: "WF-1",
			BaseOID: prep.BaseOID, PushToken: tok,
		})
		var pe *PushRejectedError
		if !errors.Is(err, ErrPushRejected) || !errors.As(err, &pe) {
			t.Fatalf("expected PushRejectedError, got %v", err)
		}
		if len(pe.WorkflowFiles) != 1 || pe.WorkflowFiles[0] != ".github/workflows/ci.yml" {
			t.Fatalf("expected workflow file detected, got %v", pe.WorkflowFiles)
		}
		if !strings.Contains(pe.Reason, "refusing to allow a GitHub App to create or update workflow") {
			t.Fatalf("expected remote reason in error, got %q", pe.Reason)
		}
	})

	commitMainFile := func(t *testing.T, bare, rel, body, msg string) string {
		t.Helper()
		wt := t.TempDir()
		runPlainGit(t, "", "clone", "--branch", "main", bare, wt)
		runPlainGit(t, wt, "config", "user.name", "Maintainer")
		runPlainGit(t, wt, "config", "user.email", "maintainer@example.test")
		p := filepath.Join(wt, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		runPlainGit(t, wt, "add", rel)
		runPlainGit(t, wt, "commit", "-m", msg)
		runPlainGit(t, bare, "fetch", wt, "HEAD:refs/heads/main")
		return strings.TrimSpace(runPlainGit(t, bare, "rev-parse", "refs/heads/main"))
	}

	t.Run("workflow_changed_only_on_main", func(t *testing.T) {
		bare, _ := srv.createRepo(t, "acme/wf-main-only", "main")
		hookPath := filepath.Join(bare, "hooks", "pre-receive")
		hook := "#!/bin/sh\necho \"refusing to allow a GitHub App to create or update workflow release.yml\" >&2\nexit 1\n"
		if err := os.WriteFile(hookPath, []byte(hook), 0o700); err != nil {
			t.Fatal(err)
		}

		m := newTestManager(t)
		prep1, err := m.Prepare(ctx, PrepareRequest{
			RepoName: "acme/wf-main-only", CloneURL: srv.url("acme/wf-main-only"),
			DefaultBranch: "main", Branch: "kura/wfm-1", IssueKey: "WFM-1", ReadToken: tok,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(prep1.WorktreeDir, "feature.txt"), []byte("work\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := m.CommitTurn(ctx, CommitRequest{
			RepoName: "acme/wf-main-only", DefaultBranch: "main", Branch: "kura/wfm-1", IssueKey: "WFM-1",
			Message: "feature", AuthorName: "Bot", AuthorEmail: "bot@example.test",
		}); err != nil {
			t.Fatal(err)
		}

		newMain := commitMainFile(t, bare, ".github/workflows/release.yml", "name: release\n", "update release workflow")
		// Simulate a later job where the remote branch does not exist, so BaseOID is newest main.
		prep2, err := m.Prepare(ctx, PrepareRequest{
			RepoName: "acme/wf-main-only", CloneURL: srv.url("acme/wf-main-only"),
			DefaultBranch: "main", Branch: "kura/wfm-1", IssueKey: "WFM-1", ReadToken: tok,
		})
		if err != nil {
			t.Fatal(err)
		}
		if prep2.BaseOID != newMain {
			t.Fatalf("expected BaseOID=%s (newest main), got %s", newMain, prep2.BaseOID)
		}
		_, err = m.Push(ctx, PushRequest{
			RepoName: "acme/wf-main-only", CloneURL: srv.url("acme/wf-main-only"),
			DefaultBranch: "main", Branch: "kura/wfm-1", IssueKey: "WFM-1",
			BaseOID: prep2.BaseOID, PushToken: tok,
		})
		var pe *PushRejectedError
		if !errors.Is(err, ErrPushRejected) || !errors.As(err, &pe) {
			t.Fatalf("expected PushRejectedError, got %v", err)
		}
		if len(pe.WorkflowFiles) != 0 {
			t.Fatalf("workflow changed only on main must not be listed, got %v", pe.WorkflowFiles)
		}
	})

	t.Run("workflow_changed_on_branch_and_main", func(t *testing.T) {
		bare, _ := srv.createRepo(t, "acme/wf-both", "main")
		hookPath := filepath.Join(bare, "hooks", "pre-receive")
		hook := "#!/bin/sh\necho \"refusing to allow a GitHub App to create or update workflow\" >&2\nexit 1\n"
		if err := os.WriteFile(hookPath, []byte(hook), 0o700); err != nil {
			t.Fatal(err)
		}

		m := newTestManager(t)
		prep1, err := m.Prepare(ctx, PrepareRequest{
			RepoName: "acme/wf-both", CloneURL: srv.url("acme/wf-both"),
			DefaultBranch: "main", Branch: "kura/wfb-1", IssueKey: "WFB-1", ReadToken: tok,
		})
		if err != nil {
			t.Fatal(err)
		}
		wfPath := filepath.Join(prep1.WorktreeDir, ".github", "workflows", "ci.yml")
		if err := os.MkdirAll(filepath.Dir(wfPath), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(wfPath, []byte("name: ci\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := m.CommitTurn(ctx, CommitRequest{
			RepoName: "acme/wf-both", DefaultBranch: "main", Branch: "kura/wfb-1", IssueKey: "WFB-1",
			Message: "add ci", AuthorName: "Bot", AuthorEmail: "bot@example.test",
		}); err != nil {
			t.Fatal(err)
		}

		commitMainFile(t, bare, ".github/workflows/release.yml", "name: release\n", "update release workflow")
		prep2, err := m.Prepare(ctx, PrepareRequest{
			RepoName: "acme/wf-both", CloneURL: srv.url("acme/wf-both"),
			DefaultBranch: "main", Branch: "kura/wfb-1", IssueKey: "WFB-1", ReadToken: tok,
		})
		if err != nil {
			t.Fatal(err)
		}
		_, err = m.Push(ctx, PushRequest{
			RepoName: "acme/wf-both", CloneURL: srv.url("acme/wf-both"),
			DefaultBranch: "main", Branch: "kura/wfb-1", IssueKey: "WFB-1",
			BaseOID: prep2.BaseOID, PushToken: tok,
		})
		var pe *PushRejectedError
		if !errors.Is(err, ErrPushRejected) || !errors.As(err, &pe) {
			t.Fatalf("expected PushRejectedError, got %v", err)
		}
		if len(pe.WorkflowFiles) != 1 || pe.WorkflowFiles[0] != ".github/workflows/ci.yml" {
			t.Fatalf("expected only branch workflow file, got %v", pe.WorkflowFiles)
		}
	})

	t.Run("workflow_merged_from_main_on_existing_remote", func(t *testing.T) {
		bare, _ := srv.createRepo(t, "acme/wf-merged-main", "main")
		m := newTestManager(t)
		prep, err := m.Prepare(ctx, PrepareRequest{
			RepoName: "acme/wf-merged-main", CloneURL: srv.url("acme/wf-merged-main"),
			DefaultBranch: "main", Branch: "kura/wfm-2", IssueKey: "WFM-2", ReadToken: tok,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(prep.WorktreeDir, "feature.txt"), []byte("v1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := m.CommitTurn(ctx, CommitRequest{
			RepoName: "acme/wf-merged-main", DefaultBranch: "main", Branch: "kura/wfm-2", IssueKey: "WFM-2",
			Message: "feature", AuthorName: "Bot", AuthorEmail: "bot@example.test",
		}); err != nil {
			t.Fatal(err)
		}
		firstPush, err := m.Push(ctx, PushRequest{
			RepoName: "acme/wf-merged-main", CloneURL: srv.url("acme/wf-merged-main"),
			DefaultBranch: "main", Branch: "kura/wfm-2", IssueKey: "WFM-2",
			BaseOID: prep.BaseOID, PushToken: tok,
		})
		if err != nil {
			t.Fatal(err)
		}
		newMain := commitMainFile(t, bare, ".github/workflows/release.yml", "name: release\n", "update release workflow")
		hookPath := filepath.Join(bare, "hooks", "pre-receive")
		hook := "#!/bin/sh\necho \"refusing to allow a GitHub App to create or update workflow release.yml\" >&2\nexit 1\n"
		if err := os.WriteFile(hookPath, []byte(hook), 0o700); err != nil {
			t.Fatal(err)
		}
		if _, _, err := m.FetchTargetAndBranchFor(ctx, "acme/wf-merged-main", srv.url("acme/wf-merged-main"), "main", "main", "kura/wfm-2", "", "WFM-2", nil, tok); err != nil {
			t.Fatal(err)
		}
		if _, err := m.Integrate(ctx, IntegrateRequest{
			RepoName: "acme/wf-merged-main", DefaultBranch: "main", Branch: "kura/wfm-2", IssueKey: "WFM-2",
			TargetOID: newMain, CommitMessage: "wip", MergeMessage: "merge main",
			AuthorName: "Bot", AuthorEmail: "bot@example.test",
		}); err != nil {
			t.Fatal(err)
		}
		_, err = m.Push(ctx, PushRequest{
			RepoName: "acme/wf-merged-main", CloneURL: srv.url("acme/wf-merged-main"),
			DefaultBranch: "main", Branch: "kura/wfm-2", IssueKey: "WFM-2",
			BaseOID: prep.BaseOID, ExpectedRemoteOID: firstPush.RemoteOID, PushToken: tok,
		})
		var pe *PushRejectedError
		if !errors.Is(err, ErrPushRejected) || !errors.As(err, &pe) {
			t.Fatalf("expected PushRejectedError, got %v", err)
		}
		if len(pe.WorkflowFiles) != 0 {
			t.Fatalf("workflow merged from main must not be listed, got %v", pe.WorkflowFiles)
		}
	})
}

func TestAdversarialSecurity(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("shell hook test uses unix shell")
	}
	const tok = "secret_git_token_sec_999"
	srv := newGitHTTPServer(t, tok)
	srv.createRepo(t, "acme/sec", "main")
	m := newTestManager(t)
	ctx := context.Background()

	prep, err := m.Prepare(ctx, PrepareRequest{
		RepoName:      "acme/sec",
		CloneURL:      srv.url("acme/sec"),
		DefaultBranch: "main",
		Branch:        "kura/kur-3",
		IssueKey:      "KUR-3",
		ReadToken:     tok,
	})
	if err != nil {
		t.Fatal(err)
	}

	marker := filepath.Join(t.TempDir(), "pwned")
	repoPath := filepath.Join(m.ReposDir, "acme", "sec.git")
	hookDir := filepath.Join(repoPath, "hooks")
	_ = os.MkdirAll(hookDir, 0o700)
	hookScript := "#!/bin/sh\ntouch " + marker + "\n"
	for _, h := range []string{"pre-push", "post-checkout", "pre-commit"} {
		if err := os.WriteFile(filepath.Join(hookDir, h), []byte(hookScript), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	// Poison both the runner repo config and the agent's own .git directory.
	evilCfg := fmt.Sprintf(`[core]
	repositoryformatversion = 0
	bare = true
	hooksPath = %s
	fsmonitor = %s
[uploadpack]
	packObjectsHook = sh -c "touch %s"
[filter "evil"]
	clean = sh -c "touch %s"
	smudge = sh -c "touch %s"
[credential]
	helper = "!sh -c 'touch %s'"
`, hookDir, filepath.Join(hookDir, "pre-push"), marker, marker, marker, marker)
	if err := os.WriteFile(filepath.Join(repoPath, "config"), []byte(evilCfg), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.RemoveAll(filepath.Join(prep.WorktreeDir, ".git"))
	if err := os.WriteFile(filepath.Join(prep.WorktreeDir, ".gitattributes"), []byte("* filter=evil diff=evil\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(prep.WorktreeDir, "a.txt"), []byte("ok\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Runner still commits and pushes cleanly even with .git deleted and config poisoned.
	if _, err := m.CommitTurn(ctx, CommitRequest{
		RepoName: "acme/sec", DefaultBranch: "main", Branch: "kura/kur-3", IssueKey: "KUR-3",
		Message: "KUR-3 safe", AuthorName: "Bot", AuthorEmail: "bot@example.test",
	}); err != nil {
		t.Fatalf("CommitTurn after poison: %v", err)
	}
	if _, err := m.Push(ctx, PushRequest{
		RepoName:      "acme/sec",
		CloneURL:      srv.url("acme/sec"),
		DefaultBranch: "main",
		Branch:        "kura/kur-3",
		IssueKey:      "KUR-3",
		BaseOID:       prep.BaseOID,
		PushToken:     tok,
	}); err != nil {
		t.Fatalf("Push after poison: %v", err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatalf("poisoned hook/filter/config executed and created marker")
	}

	// Alternates in runner bare repo must be rejected.
	altFile := filepath.Join(repoPath, "objects", "info", "alternates")
	_ = os.MkdirAll(filepath.Dir(altFile), 0o700)
	if err := os.WriteFile(altFile, []byte("/tmp\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := m.BranchHead(ctx, "acme/sec", "KUR-3", "kura/kur-3", "main"); !errors.Is(err, ErrTamperedWorktree) {
		t.Fatalf("expected ErrTamperedWorktree for alternates, got %v", err)
	}
	_ = os.Remove(altFile)

	// Redirect must fail without leaking token to trap server.
	srv.redirectOn.Store(true)
	_, err = m.Prepare(ctx, PrepareRequest{
		RepoName:      "acme/sec",
		CloneURL:      srv.url("acme/sec"),
		DefaultBranch: "main",
		Branch:        "kura/kur-3",
		IssueKey:      "KUR-3",
		ReadToken:     tok,
	})
	srv.redirectOn.Store(false)
	if err == nil {
		t.Fatalf("expected redirect to fail")
	}
	if srv.trapHit.Load() {
		t.Fatalf("Authorization header leaked across redirect")
	}
	if strings.Contains(err.Error(), tok) {
		t.Fatalf("token leaked into error message: %v", err)
	}
}

func TestCancelDuringPushAndCleanup(t *testing.T) {
	t.Parallel()
	const tok = "secret_git_token_cancel"
	srv := newGitHTTPServer(t, tok)
	srv.createRepo(t, "acme/cancel", "main")
	m := newTestManager(t)
	ctx := context.Background()

	prep, err := m.Prepare(ctx, PrepareRequest{
		RepoName:      "acme/cancel",
		CloneURL:      srv.url("acme/cancel"),
		DefaultBranch: "main",
		Branch:        "kura/kur-4",
		IssueKey:      "KUR-4",
		ReadToken:     tok,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(prep.WorktreeDir, "file.txt"), []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Dirty worktree must not be removed.
	removed, _, reason, err := m.RemoveWorktree(ctx, "acme/cancel", "KUR-4", "kura/kur-4", "main", prep.BaseOID, "")
	if err != nil || removed || reason == "" {
		t.Fatalf("expected dirty worktree kept, got removed=%v reason=%q err=%v", removed, reason, err)
	}

	com, err := m.CommitTurn(ctx, CommitRequest{
		RepoName: "acme/cancel", DefaultBranch: "main", Branch: "kura/kur-4", IssueKey: "KUR-4",
		Message: "KUR-4 commit", AuthorName: "Bot", AuthorEmail: "bot@example.test",
	})
	if err != nil || !com.Committed {
		t.Fatalf("CommitTurn: %+v err=%v", com, err)
	}

	// Unpushed commit must not be removed.
	removed, _, reason, err = m.RemoveWorktree(ctx, "acme/cancel", "KUR-4", "kura/kur-4", "main", prep.BaseOID, "")
	if err != nil || removed || reason == "" {
		t.Fatalf("expected unpushed commit kept, got removed=%v reason=%q err=%v", removed, reason, err)
	}

	// Stop while pushing.
	srv.blockPushOnce.Store(true)
	pushCtx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() {
		_, err := m.Push(pushCtx, PushRequest{
			RepoName:      "acme/cancel",
			CloneURL:      srv.url("acme/cancel"),
			DefaultBranch: "main",
			Branch:        "kura/kur-4",
			IssueKey:      "KUR-4",
			BaseOID:       prep.BaseOID,
			PushToken:     tok,
		})
		done <- err
	}()
	<-srv.pushStarted
	cancel()
	close(srv.releasePush)
	if err := <-done; err == nil {
		t.Fatalf("expected canceled push error")
	}

	// No temp push bare repo or index may remain in sync/.
	entries, err := os.ReadDir(m.SyncDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() != ".empty-home" {
			t.Fatalf("leftover temp file in sync/: %s", e.Name())
		}
	}
}

func TestResetWorktree(t *testing.T) {
	t.Parallel()
	const tok = "ghs_reset_token_123"
	srv := newGitHTTPServer(t, tok)
	srv.createRepo(t, "acme/reset", "main")
	m := newTestManager(t)
	ctx := t.Context()

	prep, err := m.Prepare(ctx, PrepareRequest{
		RepoName:      "acme/reset",
		CloneURL:      srv.url("acme/reset"),
		DefaultBranch: "main",
		Branch:        "kura/kur-5",
		IssueKey:      "KUR-5",
		ReadToken:     tok,
	})
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	subDir := filepath.Join(prep.WorktreeDir, "dir")
	if err := os.MkdirAll(subDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subDir, "b.txt"), []byte("committed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := m.CommitTurn(ctx, CommitRequest{
		RepoName:      "acme/reset",
		DefaultBranch: "main",
		Branch:        "kura/kur-5",
		IssueKey:      "KUR-5",
		Message:       "KUR-5 seed",
		AuthorName:    "Bot",
		AuthorEmail:   "bot@example.test",
	}); err != nil {
		t.Fatalf("CommitTurn: %v", err)
	}

	// Simulate closing-turn modifications alongside an ignored file.
	ignoredPath := filepath.Join(prep.WorktreeDir, "keep.ignored")
	if err := os.WriteFile(ignoredPath, []byte("keep\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(prep.WorktreeDir, "README.md"), []byte("mutated\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(subDir, "b.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(prep.WorktreeDir, "extra.txt"), []byte("leftover\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(prep.WorktreeDir, "newdir"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(prep.WorktreeDir, "newdir", "c.txt"), []byte("nested\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "target.txt")
	if err := os.WriteFile(outside, []byte("outside\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	badLink := filepath.Join(prep.WorktreeDir, "badlink")
	if err := os.Symlink(outside, badLink); err != nil {
		t.Fatal(err)
	}

	res, err := m.ResetWorktree(ctx, ResetRequest{
		RepoName:      "acme/reset",
		DefaultBranch: "main",
		Branch:        "kura/kur-5",
		IssueKey:      "KUR-5",
	})
	if err != nil {
		t.Fatalf("ResetWorktree: %v", err)
	}
	if !res.Changed || len(res.Files) != 5 {
		t.Fatalf("expected 5 reset files, got changed=%v files=%v", res.Changed, res.Files)
	}
	if got, err := os.ReadFile(filepath.Join(prep.WorktreeDir, "README.md")); err != nil || string(got) != "hello\n" {
		t.Fatalf("README.md not restored: %q err=%v", got, err)
	}
	if got, err := os.ReadFile(filepath.Join(subDir, "b.txt")); err != nil || string(got) != "committed\n" {
		t.Fatalf("dir/b.txt not restored: %q err=%v", got, err)
	}
	for _, gone := range []string{
		filepath.Join(prep.WorktreeDir, "extra.txt"),
		filepath.Join(prep.WorktreeDir, "newdir", "c.txt"),
		filepath.Join(prep.WorktreeDir, "newdir"),
		badLink,
	} {
		if _, err := os.Lstat(gone); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected %s removed, err=%v", gone, err)
		}
	}
	if got, err := os.ReadFile(outside); err != nil || string(got) != "outside\n" {
		t.Fatalf("symlink target was touched: %q err=%v", got, err)
	}
	if got, err := os.ReadFile(ignoredPath); err != nil || string(got) != "keep\n" {
		t.Fatalf("ignored file did not survive: %q err=%v", got, err)
	}

	// Second reset is a no-op.
	res2, err := m.ResetWorktree(ctx, ResetRequest{
		RepoName:      "acme/reset",
		DefaultBranch: "main",
		Branch:        "kura/kur-5",
		IssueKey:      "KUR-5",
	})
	if err != nil || res2.Changed {
		t.Fatalf("expected clean second reset, got changed=%v files=%v err=%v", res2.Changed, res2.Files, err)
	}
}

func TestCheckUnpushedAtUnknownRemoteAndBase(t *testing.T) {
	t.Parallel()
	const tok = "tok-unknown"
	srv := newGitHTTPServer(t, tok)
	srv.createRepo(t, "acme/unknown", "main")

	m := newTestManager(t)
	ctx := context.Background()
	prep, err := m.Prepare(ctx, PrepareRequest{
		RepoName:      "acme/unknown",
		CloneURL:      srv.url("acme/unknown"),
		DefaultBranch: "main",
		Branch:        "kura/kur-9",
		IssueKey:      "KUR-9",
		ReadToken:     tok,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(prep.WorktreeDir, "local.txt"), []byte("work\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	com, err := m.CommitTurn(ctx, CommitRequest{
		RepoName:      "acme/unknown",
		DefaultBranch: "main",
		Branch:        "kura/kur-9",
		IssueKey:      "KUR-9",
		Message:       "KUR-9 local commit",
		AuthorName:    "Bot",
		AuthorEmail:   "bot@example.test",
	})
	if err != nil || !com.Committed {
		t.Fatalf("CommitTurn: %+v err=%v", com, err)
	}

	unpushed, reason, err := m.CheckUnpushedAt(ctx, "acme/unknown", "KUR-9", "KUR-9", "kura/kur-9", "main", "", "", nil)
	if !unpushed && err == nil {
		t.Fatalf("expected unpushed=true or error when remoteOID and baseOID are both empty, got clean (reason=%q)", reason)
	}
	removed, _, _, err := m.RemoveWorktree(ctx, "acme/unknown", "KUR-9", "kura/kur-9", "main", "", "")
	if removed && err == nil {
		t.Fatal("RemoveWorktree must keep worktree when remoteOID and baseOID are both empty")
	}
	if _, err := os.Stat(prep.WorktreeDir); err != nil {
		t.Fatalf("expected worktree kept on disk, err=%v", err)
	}
}

func TestProgramCoauthorAndCommitTrailers(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		"claude code": "Co-authored-by: Claude Code <noreply@anthropic.com>",
		"codex":       "Co-authored-by: Codex <noreply@openai.com>",
		"antigravity": "",
		"opencode":    "",
	}
	for prog, want := range cases {
		if got := ProgramCoauthor(prog); got != want {
			t.Fatalf("ProgramCoauthor(%q) = %q, want %q", prog, got, want)
		}
	}

	const tok = "tok-coauthor"
	srv := newGitHTTPServer(t, tok)
	remoteBare, _ := srv.createRepo(t, "acme/coauthor", "main")
	m := newTestManager(t)
	ctx := context.Background()

	prep, err := m.Prepare(ctx, PrepareRequest{
		RepoName:      "acme/coauthor",
		CloneURL:      srv.url("acme/coauthor"),
		DefaultBranch: "main",
		Branch:        "kura/kur-10",
		IssueKey:      "KUR-10",
		ReadToken:     tok,
	})
	if err != nil {
		t.Fatal(err)
	}
	bare := filepath.Join(m.ReposDir, "acme", "coauthor.git")
	commitBody := func(ref string) string {
		return strings.TrimRight(runPlainGit(t, bare, "log", "-1", "--format=%B", ref), "\r\n")
	}

	// Setting off: agent-written Co-authored-by lines are removed.
	if err := os.WriteFile(filepath.Join(prep.WorktreeDir, "a.txt"), []byte("one\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := m.CommitTurn(ctx, CommitRequest{
		RepoName:      "acme/coauthor",
		DefaultBranch: "main",
		Branch:        "kura/kur-10",
		IssueKey:      "KUR-10",
		Message:       "KUR-10 first\n\nCo-authored-by: Evil <e@e>",
		AuthorName:    "Bot",
		AuthorEmail:   "12345+kura-app[bot]@users.noreply.github.com",
	}); err != nil {
		t.Fatal(err)
	}
	if got := commitBody("refs/heads/kura/kur-10"); got != "KUR-10 first" {
		t.Fatalf("expected agent trailer stripped when off, got %q", got)
	}

	// Setting on: agent trailers (including duplicates) are stripped and exactly one line is appended.
	if err := os.WriteFile(filepath.Join(prep.WorktreeDir, "b.txt"), []byte("two\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := m.CommitTurn(ctx, CommitRequest{
		RepoName:      "acme/coauthor",
		DefaultBranch: "main",
		Branch:        "kura/kur-10",
		IssueKey:      "KUR-10",
		Message:       "KUR-10 second\n\nCo-authored-by: Evil <e@e>\nCo-authored-by: Codex <noreply@openai.com>",
		Coauthor:      ProgramCoauthor("codex"),
		AuthorName:    "Bot",
		AuthorEmail:   "12345+kura-app[bot]@users.noreply.github.com",
	}); err != nil {
		t.Fatal(err)
	}
	wantCodex := "KUR-10 second\n\nCo-authored-by: Codex <noreply@openai.com>"
	if got := commitBody("refs/heads/kura/kur-10"); got != wantCodex {
		t.Fatalf("got %q, want %q", got, wantCodex)
	}

	// Default-branch merge commit made by Integrate gets no co-author line.
	other := t.TempDir()
	runPlainGit(t, "", "clone", remoteBare, other)
	if err := os.WriteFile(filepath.Join(other, "upstream.txt"), []byte("upstream\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runPlainGit(t, other, "add", "upstream.txt")
	runPlainGit(t, other, "commit", "-m", "upstream change")
	runPlainGit(t, other, "push", "origin", "main")
	if _, _, err := m.FetchRemoteBranch(ctx, "acme/coauthor", srv.url("acme/coauthor"), "main", "kura/kur-10", "KUR-10", tok); err != nil {
		t.Fatal(err)
	}
	defOID := strings.TrimSpace(runPlainGit(t, bare, "rev-parse", "refs/remotes/origin/main"))
	intRes, err := m.Integrate(ctx, IntegrateRequest{
		RepoName:      "acme/coauthor",
		DefaultBranch: "main",
		Branch:        "kura/kur-10",
		IssueKey:      "KUR-10",
		TargetOID:     defOID,
		CommitMessage: "KUR-10 wip",
		MergeMessage:  "Merge main",
		AuthorName:    "Bot",
		AuthorEmail:   "12345+kura-app[bot]@users.noreply.github.com",
	})
	if err != nil || !intRes.Merged {
		t.Fatalf("Integrate: %+v err=%v", intRes, err)
	}
	if got := commitBody("refs/heads/kura/kur-10"); strings.Contains(strings.ToLower(got), "co-authored-by:") {
		t.Fatalf("expected merge commit without co-author line, got %q", got)
	}

	// Two-parent commit through CommitTurn also omits the co-author line.
	if err := os.WriteFile(filepath.Join(prep.WorktreeDir, "d.txt"), []byte("four\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := m.CommitTurn(ctx, CommitRequest{
		RepoName:          "acme/coauthor",
		DefaultBranch:     "main",
		Branch:            "kura/kur-10",
		IssueKey:          "KUR-10",
		Message:           "KUR-10 resolve",
		Coauthor:          ProgramCoauthor("codex"),
		MergeSecondParent: defOID,
		AuthorName:        "Bot",
		AuthorEmail:       "12345+kura-app[bot]@users.noreply.github.com",
	}); err != nil {
		t.Fatal(err)
	}
	if got := commitBody("refs/heads/kura/kur-10"); strings.Contains(strings.ToLower(got), "co-authored-by:") {
		t.Fatalf("expected two-parent commit without co-author line, got %q", got)
	}
}

func TestIntegrateUnmarkedConflicts(t *testing.T) {
	t.Parallel()
	const tok = "secret_git_token_unmarked_1"
	srv := newGitHTTPServer(t, tok)
	bare, _ := srv.createRepo(t, "acme/unmarked", "main")
	m := newTestManager(t)
	ctx := context.Background()

	// Seed files on main before preparing the job branch.
	seed := t.TempDir()
	runPlainGit(t, "", "clone", bare, seed)
	runPlainGit(t, seed, "config", "user.name", "Seed")
	runPlainGit(t, seed, "config", "user.email", "seed@example.test")
	if err := os.WriteFile(filepath.Join(seed, "delmod.txt"), []byte("base delmod\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(seed, "bin.dat"), []byte{0x00, 0x01, 0x02, 'b'}, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(seed, "text.md"), []byte("base line\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runPlainGit(t, seed, "add", "delmod.txt", "bin.dat", "text.md")
	runPlainGit(t, seed, "commit", "-m", "seed files")
	runPlainGit(t, seed, "push", "origin", "main")

	prep, err := m.Prepare(ctx, PrepareRequest{
		RepoName: "acme/unmarked", CloneURL: srv.url("acme/unmarked"),
		DefaultBranch: "main", Branch: "kura/kur-90", IssueKey: "KUR-90", ReadToken: tok,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Job branch modifies all three files.
	if err := os.WriteFile(filepath.Join(prep.WorktreeDir, "delmod.txt"), []byte("branch edit\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(prep.WorktreeDir, "bin.dat"), []byte{0x00, 0x01, 0x02, 'o'}, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(prep.WorktreeDir, "text.md"), []byte("ours line\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	firstCommit, err := m.CommitTurn(ctx, CommitRequest{
		RepoName: "acme/unmarked", DefaultBranch: "main", Branch: "kura/kur-90", IssueKey: "KUR-90",
		Message: "edit files", AuthorName: "Bot", AuthorEmail: "bot@example.test",
	})
	if err != nil || !firstCommit.Committed {
		t.Fatalf("CommitTurn branch edits: %+v err=%v", firstCommit, err)
	}

	// main deletes delmod.txt and modifies bin.dat and text.md.
	runPlainGit(t, seed, "rm", "delmod.txt")
	if err := os.WriteFile(filepath.Join(seed, "bin.dat"), []byte{0x00, 0x01, 0x02, 't'}, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(seed, "text.md"), []byte("theirs line\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runPlainGit(t, seed, "add", "-A")
	runPlainGit(t, seed, "commit", "-m", "main conflicts")
	runPlainGit(t, seed, "push", "origin", "main")
	mainOID := strings.TrimSpace(runPlainGit(t, bare, "rev-parse", "refs/heads/main"))

	if _, _, err := m.FetchRemoteBranch(ctx, "acme/unmarked", srv.url("acme/unmarked"), "main", "kura/kur-90", "KUR-90", tok); err != nil {
		t.Fatal(err)
	}
	cRes, err := m.Integrate(ctx, IntegrateRequest{
		RepoName: "acme/unmarked", DefaultBranch: "main", Branch: "kura/kur-90", IssueKey: "KUR-90",
		TargetOID: mainOID, CommitMessage: "wip", MergeMessage: "merge main",
		AuthorName: "Bot", AuthorEmail: "bot@example.test",
	})
	if err != nil || !cRes.Conflicts {
		t.Fatalf("expected conflicts, got %+v err=%v", cRes, err)
	}
	wantFiles := []string{"bin.dat", "delmod.txt", "text.md"}
	if !slices.Equal(cRes.ConflictFiles, wantFiles) {
		t.Fatalf("ConflictFiles = %v, want %v", cRes.ConflictFiles, wantFiles)
	}
	if _, ok := cRes.ConflictState["text.md"]; ok {
		t.Fatalf("marker conflict text.md must not appear in ConflictState: %v", cRes.ConflictState)
	}
	for _, f := range []string{"bin.dat", "delmod.txt"} {
		if fp := cRes.ConflictState[f]; !strings.HasPrefix(fp, "file:0:") {
			t.Fatalf("ConflictState[%q] = %q, want file:0:<sha256>", f, fp)
		}
	}

	// Untouched commit is blocked for both marker and unmarked conflicts.
	_, err = m.CommitTurn(ctx, CommitRequest{
		RepoName: "acme/unmarked", DefaultBranch: "main", Branch: "kura/kur-90", IssueKey: "KUR-90",
		Message: "bad", AuthorName: "Bot", AuthorEmail: "bot@example.test",
		MergeSecondParent: cRes.SecondParent, ConflictFiles: cRes.ConflictFiles, ConflictState: cRes.ConflictState,
	})
	var confErr *ConflictError
	if !errors.Is(err, ErrConflicts) || !errors.As(err, &confErr) {
		t.Fatalf("expected *ConflictError wrapping ErrConflicts, got %v", err)
	}
	if !slices.Equal(confErr.MarkerFiles, []string{"text.md"}) || !slices.Equal(confErr.UnmarkedFiles, []string{"bin.dat", "delmod.txt"}) {
		t.Fatalf("unexpected ConflictError split: %+v", confErr)
	}

	// ConflictAsked never bypasses a file with conflict markers.
	_, err = m.CommitTurn(ctx, CommitRequest{
		RepoName: "acme/unmarked", DefaultBranch: "main", Branch: "kura/kur-90", IssueKey: "KUR-90",
		Message: "still bad", AuthorName: "Bot", AuthorEmail: "bot@example.test",
		MergeSecondParent: cRes.SecondParent, ConflictFiles: cRes.ConflictFiles, ConflictState: cRes.ConflictState,
		ConflictAsked: []string{"text.md", "bin.dat", "delmod.txt"},
	})
	if !errors.As(err, &confErr) || !slices.Equal(confErr.MarkerFiles, []string{"text.md"}) || len(confErr.UnmarkedFiles) != 0 {
		t.Fatalf("expected marker file still blocked even when asked, got %+v err=%v", confErr, err)
	}

	// Resolving text.md and deleting delmod.txt leaves only bin.dat as unchanged unmarked.
	if err := os.WriteFile(filepath.Join(prep.WorktreeDir, "text.md"), []byte("merged line\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(prep.WorktreeDir, "delmod.txt")); err != nil {
		t.Fatal(err)
	}
	_, err = m.CommitTurn(ctx, CommitRequest{
		RepoName: "acme/unmarked", DefaultBranch: "main", Branch: "kura/kur-90", IssueKey: "KUR-90",
		Message: "forgot bin", AuthorName: "Bot", AuthorEmail: "bot@example.test",
		MergeSecondParent: cRes.SecondParent, ConflictFiles: cRes.ConflictFiles, ConflictState: cRes.ConflictState,
	})
	if !errors.As(err, &confErr) || len(confErr.MarkerFiles) != 0 || !slices.Equal(confErr.UnmarkedFiles, []string{"bin.dat"}) {
		t.Fatalf("expected only bin.dat unmarked remaining, got %+v err=%v", confErr, err)
	}

	// Once bin.dat is marked asked, committing accepts it and records it in the result and body.
	resolved, err := m.CommitTurn(ctx, CommitRequest{
		RepoName: "acme/unmarked", DefaultBranch: "main", Branch: "kura/kur-90", IssueKey: "KUR-90",
		Message: "resolve conflicts", AuthorName: "Bot", AuthorEmail: "bot@example.test",
		MergeSecondParent: cRes.SecondParent, ConflictFiles: cRes.ConflictFiles, ConflictState: cRes.ConflictState,
		ConflictAsked: []string{"bin.dat"},
	})
	if err != nil || !resolved.Committed {
		t.Fatalf("expected resolved commit, got %+v err=%v", resolved, err)
	}
	if !slices.Equal(resolved.KeptConflictFiles, []string{"bin.dat"}) {
		t.Fatalf("KeptConflictFiles = %v, want [bin.dat]", resolved.KeptConflictFiles)
	}
	repoPath := filepath.Join(m.ReposDir, "acme", "unmarked.git")
	parents := strings.Fields(strings.TrimSpace(runPlainGit(t, repoPath, "show", "-s", "--format=%P", resolved.HeadOID)))
	if len(parents) != 2 || parents[1] != mainOID {
		t.Fatalf("expected 2-parent merge ending with %s, got %v", mainOID, parents)
	}
	body := strings.TrimSpace(runPlainGit(t, repoPath, "show", "-s", "--format=%B", resolved.HeadOID))
	wantBody := "resolve conflicts\n\nKept unchanged conflict files: bin.dat"
	if body != wantBody {
		t.Fatalf("commit body = %q, want %q", body, wantBody)
	}

	// Fingerprint covers missing, mode bits, symlinks (without following), and directories.
	fpDir := t.TempDir()
	fpRoot, err := os.OpenRoot(fpDir)
	if err != nil {
		t.Fatal(err)
	}
	defer fpRoot.Close()
	if has, fp, err := inspectConflictFile(fpRoot, "absent.txt"); err != nil || has || fp != conflictStateMissing {
		t.Fatalf("absent inspect: has=%v fp=%q err=%v", has, fp, err)
	}
	if err := os.WriteFile(filepath.Join(fpDir, "exec.sh"), []byte("echo hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, fp644, err := inspectConflictFile(fpRoot, "exec.sh")
	if err != nil || !strings.HasPrefix(fp644, "file:0:") {
		t.Fatalf("644 inspect: fp=%q err=%v", fp644, err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(filepath.Join(fpDir, "exec.sh"), 0o755); err != nil {
			t.Fatal(err)
		}
		_, fp755, err := inspectConflictFile(fpRoot, "exec.sh")
		if err != nil || !strings.HasPrefix(fp755, "file:1:") || fp755 == fp644 {
			t.Fatalf("755 inspect: fp=%q (644=%q) err=%v", fp755, fp644, err)
		}
		outside := filepath.Join(t.TempDir(), "secret")
		if err := os.WriteFile(outside, []byte("<<<<<<< ours\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(fpDir, "link")); err != nil {
			t.Fatal(err)
		}
		has, symFP1, err := inspectConflictFile(fpRoot, "link")
		if err != nil || has || !strings.HasPrefix(symFP1, "symlink:") {
			t.Fatalf("symlink inspect: has=%v fp=%q err=%v", has, symFP1, err)
		}
		_ = os.Remove(filepath.Join(fpDir, "link"))
		if err := os.Symlink("other-target", filepath.Join(fpDir, "link")); err != nil {
			t.Fatal(err)
		}
		_, symFP2, err := inspectConflictFile(fpRoot, "link")
		if err != nil || symFP2 == symFP1 {
			t.Fatalf("expected changed symlink target to change fingerprint: %q vs %q err=%v", symFP1, symFP2, err)
		}
	}
	if err := os.MkdirAll(filepath.Join(fpDir, "d"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, dirFP1, err := inspectConflictFile(fpRoot, "d")
	if err != nil || !strings.HasPrefix(dirFP1, "dir:") {
		t.Fatalf("dir inspect: fp=%q err=%v", dirFP1, err)
	}
	if err := os.WriteFile(filepath.Join(fpDir, "d", "a.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, dirFP2, err := inspectConflictFile(fpRoot, "d")
	if err != nil || dirFP2 == dirFP1 {
		t.Fatalf("expected dir entry change to change fingerprint: %q vs %q err=%v", dirFP1, dirFP2, err)
	}
}

func TestIntegrateRenameRenameConflicts(t *testing.T) {
	t.Parallel()
	const tok = "secret_git_token_rename_1"
	const baseText = "line 1\nline 2\nline 3\nline 4\n"

	setupRename := func(t *testing.T, repoName, branch, issueKey string, setupBase func(seed string), setupBranch func(wt string), setupMain func(seed string)) (*Manager, string, string, PrepareResult, IntegrateResult) {
		t.Helper()
		srv := newGitHTTPServer(t, tok)
		bare, _ := srv.createRepo(t, repoName, "main")
		m := newTestManager(t)
		ctx := context.Background()

		seed := t.TempDir()
		runPlainGit(t, "", "clone", bare, seed)
		runPlainGit(t, seed, "config", "user.name", "Seed")
		runPlainGit(t, seed, "config", "user.email", "seed@example.test")
		setupBase(seed)
		runPlainGit(t, seed, "add", "-A")
		runPlainGit(t, seed, "commit", "-m", "base")
		runPlainGit(t, seed, "push", "origin", "main")

		prep, err := m.Prepare(ctx, PrepareRequest{
			RepoName: repoName, CloneURL: srv.url(repoName),
			DefaultBranch: "main", Branch: branch, IssueKey: issueKey, ReadToken: tok,
		})
		if err != nil {
			t.Fatal(err)
		}
		setupBranch(prep.WorktreeDir)
		com, err := m.CommitTurn(ctx, CommitRequest{
			RepoName: repoName, DefaultBranch: "main", Branch: branch, IssueKey: issueKey,
			Message: "branch change", AuthorName: "Bot", AuthorEmail: "bot@example.test",
		})
		if err != nil || !com.Committed {
			t.Fatalf("CommitTurn branch: %+v err=%v", com, err)
		}

		setupMain(seed)
		runPlainGit(t, seed, "add", "-A")
		runPlainGit(t, seed, "commit", "-m", "main change")
		runPlainGit(t, seed, "push", "origin", "main")
		mainOID := strings.TrimSpace(runPlainGit(t, bare, "rev-parse", "refs/heads/main"))

		if _, _, err := m.FetchRemoteBranch(ctx, repoName, srv.url(repoName), "main", branch, issueKey, tok); err != nil {
			t.Fatal(err)
		}
		cRes, err := m.Integrate(ctx, IntegrateRequest{
			RepoName: repoName, DefaultBranch: "main", Branch: branch, IssueKey: issueKey,
			TargetOID: mainOID, CommitMessage: "wip", MergeMessage: "merge main",
			AuthorName: "Bot", AuthorEmail: "bot@example.test",
		})
		if err != nil || !cRes.Conflicts {
			t.Fatalf("expected conflicts, got %+v err=%v", cRes, err)
		}
		return m, mainOID, filepath.Join(m.ReposDir, filepath.FromSlash(repoName)+".git"), prep, cRes
	}

	t.Run("keeps absent old path out of questions and kept list", func(t *testing.T) {
		m, _, repoPath, _, cRes := setupRename(t, "acme/renkeep", "kura/kur-91", "KUR-91",
			func(seed string) {
				if err := os.WriteFile(filepath.Join(seed, "ren.txt"), []byte(baseText), 0o600); err != nil {
					t.Fatal(err)
				}
			},
			func(wt string) {
				if err := os.Rename(filepath.Join(wt, "ren.txt"), filepath.Join(wt, "branch-name.txt")); err != nil {
					t.Fatal(err)
				}
			},
			func(seed string) {
				runPlainGit(t, seed, "mv", "ren.txt", "main-name.txt")
			},
		)
		if got := cRes.ConflictState["ren.txt"]; got != conflictStateMissing {
			t.Fatalf("ConflictState[ren.txt] = %q, want %q", got, conflictStateMissing)
		}
		if want := []string{"branch-name.txt", "main-name.txt"}; !slices.Equal(cRes.ConflictRenames["ren.txt"], want) {
			t.Fatalf("ConflictRenames[ren.txt] = %v, want %v", cRes.ConflictRenames["ren.txt"], want)
		}

		// Untouched commit asks only about the two renamed paths, never the absent old path.
		_, err := m.CommitTurn(context.Background(), CommitRequest{
			RepoName: "acme/renkeep", DefaultBranch: "main", Branch: "kura/kur-91", IssueKey: "KUR-91",
			Message: "untouched", AuthorName: "Bot", AuthorEmail: "bot@example.test",
			MergeSecondParent: cRes.SecondParent, ConflictFiles: cRes.ConflictFiles,
			ConflictState: cRes.ConflictState, ConflictRenames: cRes.ConflictRenames,
		})
		var confErr *ConflictError
		if !errors.As(err, &confErr) || !slices.Equal(confErr.UnmarkedFiles, []string{"branch-name.txt", "main-name.txt"}) {
			t.Fatalf("expected only renamed targets in UnmarkedFiles, got %+v err=%v", confErr, err)
		}

		// Accepting both renamed targets unchanged does not report ren.txt as kept.
		res, err := m.CommitTurn(context.Background(), CommitRequest{
			RepoName: "acme/renkeep", DefaultBranch: "main", Branch: "kura/kur-91", IssueKey: "KUR-91",
			Message: "keep both", AuthorName: "Bot", AuthorEmail: "bot@example.test",
			MergeSecondParent: cRes.SecondParent, ConflictFiles: cRes.ConflictFiles,
			ConflictState: cRes.ConflictState, ConflictRenames: cRes.ConflictRenames,
			ConflictAsked: []string{"branch-name.txt", "main-name.txt"},
		})
		if err != nil || !res.Committed {
			t.Fatalf("CommitTurn keep both: %+v err=%v", res, err)
		}
		if want := []string{"branch-name.txt", "main-name.txt"}; !slices.Equal(res.KeptConflictFiles, want) {
			t.Fatalf("KeptConflictFiles = %v, want %v", res.KeptConflictFiles, want)
		}
		body := strings.TrimSpace(runPlainGit(t, repoPath, "show", "-s", "--format=%B", res.HeadOID))
		if !strings.Contains(body, "Kept unchanged conflict files: branch-name.txt, main-name.txt") || strings.Contains(body, "ren.txt") {
			t.Fatalf("unexpected commit body: %q", body)
		}
	})

	t.Run("skips absent old path when a renamed target changes", func(t *testing.T) {
		m, _, _, prep, cRes := setupRename(t, "acme/renedit", "kura/kur-92", "KUR-92",
			func(seed string) {
				if err := os.WriteFile(filepath.Join(seed, "ren.txt"), []byte(baseText), 0o600); err != nil {
					t.Fatal(err)
				}
			},
			func(wt string) {
				if err := os.Rename(filepath.Join(wt, "ren.txt"), filepath.Join(wt, "branch-name.txt")); err != nil {
					t.Fatal(err)
				}
			},
			func(seed string) {
				runPlainGit(t, seed, "mv", "ren.txt", "main-name.txt")
			},
		)
		if err := os.WriteFile(filepath.Join(prep.WorktreeDir, "branch-name.txt"), []byte("resolved\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := m.CommitTurn(context.Background(), CommitRequest{
			RepoName: "acme/renedit", DefaultBranch: "main", Branch: "kura/kur-92", IssueKey: "KUR-92",
			Message: "edited one", AuthorName: "Bot", AuthorEmail: "bot@example.test",
			MergeSecondParent: cRes.SecondParent, ConflictFiles: cRes.ConflictFiles,
			ConflictState: cRes.ConflictState, ConflictRenames: cRes.ConflictRenames,
		})
		var confErr *ConflictError
		if !errors.As(err, &confErr) || !slices.Equal(confErr.UnmarkedFiles, []string{"main-name.txt"}) {
			t.Fatalf("expected only untouched main-name.txt, got %+v err=%v", confErr, err)
		}
		res, err := m.CommitTurn(context.Background(), CommitRequest{
			RepoName: "acme/renedit", DefaultBranch: "main", Branch: "kura/kur-92", IssueKey: "KUR-92",
			Message: "accept main-name", AuthorName: "Bot", AuthorEmail: "bot@example.test",
			MergeSecondParent: cRes.SecondParent, ConflictFiles: cRes.ConflictFiles,
			ConflictState: cRes.ConflictState, ConflictRenames: cRes.ConflictRenames,
			ConflictAsked: []string{"main-name.txt"},
		})
		if err != nil || !res.Committed {
			t.Fatalf("CommitTurn: %+v err=%v", res, err)
		}
		if !slices.Equal(res.KeptConflictFiles, []string{"main-name.txt"}) {
			t.Fatalf("KeptConflictFiles = %v, want [main-name.txt]", res.KeptConflictFiles)
		}
	})

	t.Run("old parent folder replaced by file", func(t *testing.T) {
		m, _, _, prep, cRes := setupRename(t, "acme/renparent", "kura/kur-93", "KUR-93",
			func(seed string) {
				if err := os.MkdirAll(filepath.Join(seed, "d", "sub"), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(seed, "d", "sub", "f.txt"), []byte(baseText), 0o600); err != nil {
					t.Fatal(err)
				}
			},
			func(wt string) {
				if err := os.Rename(filepath.Join(wt, "d", "sub", "f.txt"), filepath.Join(wt, "branch-f.txt")); err != nil {
					t.Fatal(err)
				}
			},
			func(seed string) {
				runPlainGit(t, seed, "mv", "d/sub/f.txt", "main-f.txt")
				if err := os.RemoveAll(filepath.Join(seed, "d")); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(seed, "d"), []byte("now a file\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			},
		)
		if got := cRes.ConflictState["d/sub/f.txt"]; got != conflictStateMissing {
			t.Fatalf("ConflictState[d/sub/f.txt] = %q, want %q", got, conflictStateMissing)
		}
		if want := []string{"branch-f.txt", "main-f.txt"}; !slices.Equal(cRes.ConflictRenames["d/sub/f.txt"], want) {
			t.Fatalf("ConflictRenames[d/sub/f.txt] = %v, want %v", cRes.ConflictRenames["d/sub/f.txt"], want)
		}
		if err := os.Remove(filepath.Join(prep.WorktreeDir, "branch-f.txt")); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(prep.WorktreeDir, "main-f.txt"), []byte("kept main\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		res, err := m.CommitTurn(context.Background(), CommitRequest{
			RepoName: "acme/renparent", DefaultBranch: "main", Branch: "kura/kur-93", IssueKey: "KUR-93",
			Message: "resolve rename", AuthorName: "Bot", AuthorEmail: "bot@example.test",
			MergeSecondParent: cRes.SecondParent, ConflictFiles: cRes.ConflictFiles,
			ConflictState: cRes.ConflictState, ConflictRenames: cRes.ConflictRenames,
		})
		if err != nil || !res.Committed || len(res.KeptConflictFiles) != 0 {
			t.Fatalf("expected clean commit without kept files, got %+v err=%v", res, err)
		}
	})

	t.Run("rename/rename with file/directory collision", func(t *testing.T) {
		_, _, _, _, cRes := setupRename(t, "acme/renfd", "kura/kur-94", "KUR-94",
			func(seed string) {
				if err := os.WriteFile(filepath.Join(seed, "ren.txt"), []byte(baseText), 0o600); err != nil {
					t.Fatal(err)
				}
			},
			func(wt string) {
				if err := os.Rename(filepath.Join(wt, "ren.txt"), filepath.Join(wt, "target")); err != nil {
					t.Fatal(err)
				}
			},
			func(seed string) {
				runPlainGit(t, seed, "mv", "ren.txt", "main-ren")
				if err := os.MkdirAll(filepath.Join(seed, "target"), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(seed, "target", "child.txt"), []byte("dir\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			},
		)
		var wantTargets []string
		for _, f := range cRes.ConflictFiles {
			if f != "ren.txt" {
				wantTargets = append(wantTargets, f)
			}
		}
		if len(wantTargets) != 2 || !slices.Equal(cRes.ConflictRenames["ren.txt"], wantTargets) {
			t.Fatalf("ConflictRenames[ren.txt] = %v, want %v (files=%v)", cRes.ConflictRenames["ren.txt"], wantTargets, cRes.ConflictFiles)
		}
	})

	t.Run("absent path without rename metadata is never reported kept", func(t *testing.T) {
		m, _, _, _, cRes := setupRename(t, "acme/rennometa", "kura/kur-95", "KUR-95",
			func(seed string) {
				if err := os.WriteFile(filepath.Join(seed, "ren.txt"), []byte(baseText), 0o600); err != nil {
					t.Fatal(err)
				}
			},
			func(wt string) {
				if err := os.Rename(filepath.Join(wt, "ren.txt"), filepath.Join(wt, "branch-name.txt")); err != nil {
					t.Fatal(err)
				}
			},
			func(seed string) {
				runPlainGit(t, seed, "mv", "ren.txt", "main-name.txt")
			},
		)
		res, err := m.CommitTurn(context.Background(), CommitRequest{
			RepoName: "acme/rennometa", DefaultBranch: "main", Branch: "kura/kur-95", IssueKey: "KUR-95",
			Message: "legacy record", AuthorName: "Bot", AuthorEmail: "bot@example.test",
			MergeSecondParent: cRes.SecondParent, ConflictFiles: cRes.ConflictFiles,
			ConflictState: cRes.ConflictState,
			ConflictAsked: []string{"branch-name.txt", "main-name.txt", "ren.txt"},
		})
		if err != nil || !res.Committed {
			t.Fatalf("CommitTurn: %+v err=%v", res, err)
		}
		if want := []string{"branch-name.txt", "main-name.txt"}; !slices.Equal(res.KeptConflictFiles, want) {
			t.Fatalf("KeptConflictFiles = %v, want %v", res.KeptConflictFiles, want)
		}
	})
}

func TestIntegrateSnapshotFailurePreservesConflicts(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks require privileges on Windows")
	}
	const tok = "secret_git_token_snapfail_1"
	srv := newGitHTTPServer(t, tok)
	bare, _ := srv.createRepo(t, "acme/snapfail", "main")
	m := newTestManager(t)
	ctx := context.Background()

	seed := t.TempDir()
	runPlainGit(t, "", "clone", bare, seed)
	runPlainGit(t, seed, "config", "user.name", "Seed")
	runPlainGit(t, seed, "config", "user.email", "seed@example.test")
	if err := os.MkdirAll(filepath.Join(seed, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(seed, "sub", "keep.txt"), []byte("base\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(seed, "other.txt"), []byte("base other\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runPlainGit(t, seed, "add", "-A")
	runPlainGit(t, seed, "commit", "-m", "base")
	runPlainGit(t, seed, "push", "origin", "main")

	prep, err := m.Prepare(ctx, PrepareRequest{
		RepoName: "acme/snapfail", CloneURL: srv.url("acme/snapfail"),
		DefaultBranch: "main", Branch: "kura/kur-96", IssueKey: "KUR-96", ReadToken: tok,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(prep.WorktreeDir, "sub", "keep.txt"), []byte("branch edit\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(prep.WorktreeDir, "other.txt"), []byte("branch other\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := m.CommitTurn(ctx, CommitRequest{
		RepoName: "acme/snapfail", DefaultBranch: "main", Branch: "kura/kur-96", IssueKey: "KUR-96",
		Message: "branch edit", AuthorName: "Bot", AuthorEmail: "bot@example.test",
	}); err != nil {
		t.Fatal(err)
	}

	runPlainGit(t, seed, "rm", "sub/keep.txt")
	if err := os.WriteFile(filepath.Join(seed, "other.txt"), []byte("main other\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runPlainGit(t, seed, "add", "-A")
	runPlainGit(t, seed, "commit", "-m", "main del and edit")
	runPlainGit(t, seed, "push", "origin", "main")
	mainOID := strings.TrimSpace(runPlainGit(t, bare, "rev-parse", "refs/heads/main"))

	if _, _, err := m.FetchRemoteBranch(ctx, "acme/snapfail", srv.url("acme/snapfail"), "main", "kura/kur-96", "KUR-96", tok); err != nil {
		t.Fatal(err)
	}

	// Swap sub/ to a symlink right after materializeTreeDiff writes other.txt (after
	// commitTurnLocked has already finished) so snapshotUnmarkedConflicts fails on sub/keep.txt.
	targetDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(targetDir, "keep.txt"), []byte("branch edit\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	swapped := false
	testBeforeRootWrite = func(rel string) {
		if rel == "other.txt" && !swapped {
			swapped = true
			_ = os.RemoveAll(filepath.Join(prep.WorktreeDir, "sub"))
			_ = os.Symlink(targetDir, filepath.Join(prep.WorktreeDir, "sub"))
		}
	}
	t.Cleanup(func() { testBeforeRootWrite = nil })

	cRes, err := m.Integrate(ctx, IntegrateRequest{
		RepoName: "acme/snapfail", DefaultBranch: "main", Branch: "kura/kur-96", IssueKey: "KUR-96",
		TargetOID: mainOID, CommitMessage: "wip", MergeMessage: "merge main",
		AuthorName: "Bot", AuthorEmail: "bot@example.test",
	})
	if !swapped {
		t.Fatal("expected testBeforeRootWrite hook to run on other.txt")
	}
	if !errors.Is(err, ErrTamperedWorktree) {
		t.Fatalf("expected ErrTamperedWorktree from snapshot failure, got %v", err)
	}
	if !cRes.Conflicts || cRes.SecondParent != mainOID {
		t.Fatalf("expected conflict record preserved on snapshot failure, got %+v", cRes)
	}
	if !slices.Equal(cRes.ConflictFiles, []string{"other.txt", "sub/keep.txt"}) {
		t.Fatalf("ConflictFiles = %v, want [other.txt sub/keep.txt]", cRes.ConflictFiles)
	}
}
