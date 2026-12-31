package api

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/github/githubtest"
	"github.com/emresimseeek/kura/internal/runner/repo"
	"github.com/emresimseeek/kura/internal/service"
	"github.com/emresimseeek/kura/internal/service/servicetest"
)

// gitHost is github.com for git: one bare repository that the tokens of the fake open,
// for writing only one with contents: write.
type gitHost struct {
	bare string
	fake *githubtest.Fake
	// started and finished hear of every push that arrives, while a test listens.
	started, finished chan struct{}
}

func (g *gitHost) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	_, token, _ := r.BasicAuth()
	_, perms, _, known := g.fake.TokenInfo(token)
	advertise := strings.HasSuffix(r.URL.Path, "/info/refs")
	name := filepath.Base(r.URL.Path)
	if advertise {
		name = r.URL.Query().Get("service")
	}
	writes := name == "git-receive-pack"
	if !known || perms["contents"] == "" || writes && perms["contents"] != "write" {
		w.Header().Set("WWW-Authenticate", `Basic realm="git"`)
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	args := []string{strings.TrimPrefix(name, "git-"), "--stateless-rpc"}
	if advertise {
		args = append(args, "--advertise-refs")
	}
	cmd := exec.CommandContext(r.Context(), "git", append(args, g.bare)...)
	if !advertise {
		if writes {
			hear(g.started)
			defer hear(g.finished)
		}
		cmd.Stdin = r.Body
		if r.Header.Get("Content-Encoding") == "gzip" {
			unpacked, err := gzip.NewReader(r.Body)
			if err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			cmd.Stdin = unpacked
		}
	}
	out, err := cmd.Output()
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	kind := "result"
	if advertise {
		kind = "advertisement"
		header := "# service=" + name + "\n"
		out = append([]byte(fmt.Sprintf("%04x%s0000", len(header)+4, header)), out...)
	}
	w.Header().Set("Content-Type", "application/x-"+name+"-"+kind)
	_, _ = w.Write(out)
}

func hear(c chan struct{}) {
	select {
	case c <- struct{}{}:
	default:
	}
}

// toGitHub sends calls of the API to the fake and those of git to the git host.
type toGitHub struct {
	api, git http.RoundTripper
	host     string
}

func (g toGitHub) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Host != "github.com" {
		return g.api.RoundTrip(r)
	}
	out := r.Clone(r.Context())
	out.URL.Scheme, out.URL.Host, out.Host = "http", g.host, ""
	return g.git.RoundTrip(out)
}

// runGit runs git as a runner does: nothing of this machine, and token when asked.
func runGit(t *testing.T, dir, token string, args ...string) (string, error) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "HOME="+t.TempDir(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_TERMINAL_PROMPT=0", "no_proxy=*", "LC_ALL=C",
		"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.test", "GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.test",
		"KURA_TEST_TOKEN="+token, "GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=credential.helper",
		`GIT_CONFIG_VALUE_0=!f() { [ "$1" = get ] && printf 'username=x-access-token\npassword=%s\n' "$KURA_TEST_TOKEN"; }; f`)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func mustRunGit(t *testing.T, dir, token string, args ...string) string {
	t.Helper()
	out, err := runGit(t, dir, token, args...)
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(out)
}

// connectApp sets up a GitHub App with its installation as a person does, and returns
// the account.
func connectApp(w *world, fake *githubtest.Fake, repository *githubtest.Repo) string {
	t, ctx := w.t, w.t.Context()
	// An app signs in with the time of the server.
	fake.Pass(time.Since(fake.Now()))
	form, cookie, err := w.s.StartGitApp(ctx, w.owner, w.ws, service.GitAppInput{Organization: "orbit-labs"})
	must(form, err)(t)
	action := must(url.Parse(form.Action))(t)
	code, app := fake.Code("orbit-labs", form.Manifest)
	back := func(path string, headers map[string]string) url.Values {
		r := httptest.NewRequestWithContext(ctx, http.MethodGet, "http://kura.test"+gitPath+path, nil)
		for name, value := range headers {
			r.Header.Set(name, value)
		}
		out := httptest.NewRecorder()
		w.ServeHTTP(out, r)
		if out.Code != http.StatusFound {
			t.Fatalf("%s answers %d", path, out.Code)
		}
		return must(url.Parse(out.Header().Get("Location")))(t).Query()
	}
	olga := w.session("Olga")
	olga["Cookie"] += "; " + gitCookie + "=" + cookie
	installURL := back("created?state="+url.QueryEscape(action.Query().Get("state"))+"&code="+url.QueryEscape(code), olga)
	installation := app.Install(repository)
	done := back("installed?state="+url.QueryEscape(installURL.Get("state"))+"&installation_id="+strconv.FormatInt(installation, 10), w.session("Olga"))
	return done.Get("account")
}

// TestRunnerPushThroughServer pushes with git through the server to a repository, the
// way every runner brings its work to GitHub.
func TestRunnerPushThroughServer(t *testing.T) {
	each(t, func(w *world) {
		t, ctx := w.t, w.t.Context()
		fake := githubtest.New()
		repository := fake.NewRepo("orbit-labs/relay", true)

		host := &gitHost{bare: filepath.Join(t.TempDir(), "relay.git"), fake: fake, started: make(chan struct{}, 1), finished: make(chan struct{}, 1)}
		seed := t.TempDir()
		mustRunGit(t, seed, "", "init", "--bare", "--initial-branch=main", host.bare)
		mustRunGit(t, host.bare, "", "config", "receive.denyNonFastForwards", "true")
		mustRunGit(t, seed, "", "init", "--initial-branch=main", ".")
		mustRunGit(t, seed, "", "commit", "--allow-empty", "-m", "initial")
		mustRunGit(t, seed, "", "push", host.bare, "main")
		hostServer := httptest.NewServer(host)
		t.Cleanup(hostServer.Close)
		w.s.HTTP = &http.Client{Transport: toGitHub{api: fake.Client().Transport, git: servicetest.LocalHTTP(t).Transport, host: hostServer.Listener.Addr().String()}}

		served := make(chan struct{}, 1)
		kura := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/git-receive-pack") {
				defer hear(served)
			}
			w.ServeHTTP(rw, r)
		}))
		t.Cleanup(kura.Close)

		account := connectApp(w, fake, repository)
		project := must(w.s.CreateProject(ctx, w.owner, w.ws, service.ProjectInput{
			Name: ptr("Relay"), Key: ptr("REL"), AgentsRun: ptr(true), AgentsRights: ptr("pull_request"),
		}))(t)
		connected := must(w.s.ConnectProjectRepo(ctx, w.owner, project.ID, service.ProjectRepoInput{AccountID: account, ExternalID: repository.ID()}))(t)
		bot := must(w.s.CreateAgentWith(ctx, w.owner, w.ws, service.CreateAgentInput{Name: "RelayBot", Type: "runner"}))(t)
		pairing := must(w.s.CreateRunnerCode(ctx, w.owner))(t)
		paired := must(w.s.PairRunner(ctx, service.PairRunnerInput{Code: pairing.Code, Name: "RelayBox", Platform: "linux/amd64", Version: "2.7.1"}, "192.0.2.1"))(t)
		ra := must(w.s.RunnerActor(ctx, paired.Token, "192.0.2.1"))(t)
		must(w.s.SetAgentSetup(ctx, w.owner, bot.User.ID, service.AgentSetupInput{RunnerID: &paired.Runner.ID, Program: "codex", WorksFor: "owner", AtOnce: 2, Enabled: true}))(t)
		for _, title := range []string{"First", "Second"} {
			must(w.s.CreateIssue(ctx, w.owner, project.ID, service.IssueInput{Title: &title, AssigneeID: &bot.User.ID, RepoID: &connected.RepoID}))(t)
		}
		poll := must(w.s.PollRunner(ctx, ra, service.RunnerPollInput{Instance: "inst", Version: "2.7.1", Platform: "linux/amd64", Free: 2}))(t)
		if len(poll.Jobs) != 2 {
			t.Fatalf("expected 2 jobs, got %d", len(poll.Jobs))
		}
		job, other := poll.Jobs[0], poll.Jobs[1]
		branch := job.Repo.Branch

		// ask calls a route of the runner API that hands out access to git.
		ask := func(path, body string) (int, service.RunnerGitTokenOutput, string) {
			t.Helper()
			r := httptest.NewRequestWithContext(ctx, http.MethodPost, prefix+"/runner"+path, strings.NewReader(body))
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Authorization", "Bearer "+paired.Token)
			out := httptest.NewRecorder()
			w.ServeHTTP(out, r)
			var answer service.RunnerGitTokenOutput
			_ = json.Unmarshal(out.Body.Bytes(), &answer)
			return out.Code, answer, out.Body.String()
		}
		onlyReads := func(token string) {
			t.Helper()
			if _, perms, _, ok := fake.TokenInfo(token); !ok || perms["contents"] != "read" || len(perms) != 1 {
				t.Fatalf("the runner got a token with %v", perms)
			}
		}
		attempt := `{"attempt":` + strconv.FormatInt(job.Attempt, 10) + `,"for":"push"`
		status, access, body := ask("/jobs/"+job.ID+"/git", attempt+`,"through_server":true}`)
		if status != http.StatusOK || access.PushPath == "" {
			t.Fatalf("access to push: %d %s", status, body)
		}
		onlyReads(access.Token)
		remote := kura.URL + prefix + "/runner" + access.PushPath
		otherRemote := kura.URL + prefix + "/runner/jobs/" + other.ID + "/push/" + strconv.FormatInt(other.Attempt, 10) + "/repo.git"

		// The runner of today asks without through_server and is told to update.
		if status, _, body := ask("/jobs/"+job.ID+"/git", attempt+`}`); status != http.StatusForbidden || !strings.Contains(body, "runner_outdated") {
			t.Fatalf("an old runner: %d %s", status, body)
		}

		// First and second push by the code of the runner.
		runnerDir := t.TempDir()
		manager := must(repo.NewManager(filepath.Join(runnerDir, "repos"), filepath.Join(runnerDir, "work"), filepath.Join(runnerDir, "sync")))(t)
		must(0, manager.SetStateDir(filepath.Join(runnerDir, "state")))(t)
		cloneURL := hostServer.URL + "/" + repository.Name() + ".git"
		prepared := must(manager.Prepare(ctx, repo.PrepareRequest{
			RepoName: repository.Name(), CloneURL: cloneURL, DefaultBranch: "main", Branch: branch,
			IssueID: job.Issue.ID, IssueKey: job.Issue.Key, ReadToken: access.Token, ExpectNewBranch: true,
		}))(t)
		remoteHead := ""
		for _, file := range []string{"one.txt", "two.txt"} {
			must(0, os.WriteFile(filepath.Join(prepared.WorktreeDir, file), []byte(file), 0o600))(t)
			committed := must(manager.CommitTurn(ctx, repo.CommitRequest{
				RepoName: repository.Name(), DefaultBranch: "main", Branch: branch, IssueID: job.Issue.ID, IssueKey: job.Issue.Key,
				Message: "add " + file, AuthorName: "Bot", AuthorEmail: "bot@example.test",
			}))(t)
			pushed := must(manager.Push(ctx, repo.PushRequest{
				RepoName: repository.Name(), CloneURL: cloneURL, DefaultBranch: "main", Branch: branch,
				IssueID: job.Issue.ID, IssueKey: job.Issue.Key, BaseOID: prepared.BaseOID, ExpectedRemoteOID: remoteHead,
				PushToken: access.Token, Through: repo.PushAccess{URL: remote, Token: paired.Token},
			}))(t)
			remoteHead = committed.HeadOID
			if got := mustRunGit(t, host.bare, "", "rev-parse", "refs/heads/"+branch); !pushed.Pushed || got != committed.HeadOID {
				t.Fatalf("push of %s: %+v, the repository has %s", file, pushed, got)
			}
		}

		// A working copy for what a runner would not do.
		clone := filepath.Join(t.TempDir(), "clone")
		mustRunGit(t, seed, access.Token, "clone", "--branch", branch, cloneURL, clone)
		refs := func() string { return mustRunGit(t, host.bare, "", "for-each-ref") }
		commit := func(name string, size int) {
			t.Helper()
			data := make([]byte, size)
			_, _ = rand.Read(data)
			must(0, os.WriteFile(filepath.Join(clone, name), data, 0o600))(t)
			mustRunGit(t, clone, "", "add", name)
			mustRunGit(t, clone, "", "commit", "-m", name)
		}
		// refused pushes and expects the reason, no change, and nothing sent to GitHub.
		refused := func(remote, reason string, args ...string) {
			t.Helper()
			select {
			case <-host.started:
			default:
			}
			before := refs()
			out, err := runGit(t, clone, paired.Token, append([]string{"push", remote}, args...)...)
			if err == nil || !strings.Contains(out, reason) {
				t.Fatalf("push %v: want %q, got %v\n%s", args, reason, err, out)
			}
			if after := refs(); after != before {
				t.Fatalf("push %v changed the repository:\n%s", args, after)
			}
			select {
			case <-host.started:
				t.Fatalf("push %v reached GitHub", args)
			default:
			}
		}

		// More than git holds in its buffer: it asks first and then streams.
		commit("large.bin", 6<<20)
		mustRunGit(t, clone, paired.Token, "push", remote, "HEAD:refs/heads/"+branch)
		if got := mustRunGit(t, host.bare, "", "rev-parse", "refs/heads/"+branch); got != mustRunGit(t, clone, "", "rev-parse", "HEAD") {
			t.Fatalf("the large push did not arrive: %s", got)
		}

		commit("three.txt", 10)
		refused(remote, "Only the branch "+branch, "HEAD:refs/heads/elsewhere")
		refused(remote, "Only the branch "+branch, "HEAD:refs/heads/main")
		refused(remote, "Only the branch "+branch, "HEAD:refs/tags/v1.0.0")
		refused(remote, "Only the branch "+branch, "HEAD:refs/heads/"+other.Repo.Branch)
		refused(otherRemote, "Only the branch "+other.Repo.Branch, "HEAD:refs/heads/"+branch)
		refused(remote, "one branch only", "HEAD:refs/heads/"+branch, "HEAD:refs/heads/elsewhere")
		refused(remote, "Deleting a branch", ":refs/heads/"+branch)

		// GitHub itself refuses what is no fast forward, and its answer comes back.
		ahead := mustRunGit(t, clone, "", "rev-parse", "HEAD")
		mustRunGit(t, clone, "", "reset", "--hard", "origin/main")
		commit("aside.txt", 10)
		if out, err := runGit(t, clone, paired.Token, "push", "--force", remote, "HEAD:refs/heads/"+branch); err == nil || !strings.Contains(out, "non-fast-forward") {
			t.Fatalf("a push that is no fast forward: %v\n%s", err, out)
		}
		mustRunGit(t, clone, "", "reset", "--hard", ahead)

		// send posts a message of git-receive-pack as it stands.
		send := func(remote string, body io.Reader, encoding string) (*http.Response, error) {
			r := must(http.NewRequestWithContext(ctx, http.MethodPost, remote+"/git-receive-pack", body))(t)
			r.SetBasicAuth("x-access-token", paired.Token)
			r.Header.Set("Content-Type", "application/x-git-receive-pack-request")
			if encoding != "" {
				r.Header.Set("Content-Encoding", encoding)
			}
			return kura.Client().Do(r)
		}
		pkt := func(s string) string { return fmt.Sprintf("%04x%s", len(s)+4, s) }
		update := func(to, caps string) string {
			return pkt(mustRunGit(t, host.bare, "", "rev-parse", "refs/heads/"+branch)+" "+to+" refs/heads/"+branch+"\x00"+caps) + "0000"
		}
		pack := func() []byte {
			cmd := exec.Command("git", "pack-objects", "--stdout", "--revs", "--thin")
			cmd.Dir = clone
			cmd.Stdin = strings.NewReader("HEAD\n^" + mustRunGit(t, host.bare, "", "rev-parse", "refs/heads/"+branch) + "\n")
			return must(cmd.Output())(t)
		}

		// Lines that Kura does not know, and push options, go nowhere.
		for name, message := range map[string]string{
			"shallow":      pkt("shallow "+ahead) + update(ahead, "report-status"),
			"signed push":  pkt("push-cert\x00report-status") + "0000",
			"push options": update(ahead, "report-status push-options=1"),
		} {
			before := refs()
			res := must(send(remote, strings.NewReader(message), ""))(t)
			said := string(must(io.ReadAll(res.Body))(t))
			res.Body.Close()
			if res.StatusCode == http.StatusOK && !strings.Contains(said, "ng refs/heads/"+branch) || refs() != before {
				t.Fatalf("%s: %d %s", name, res.StatusCode, said)
			}
		}

		// A connection that breaks in the middle of the objects changes nothing.
		commit("cut.bin", 256<<10)
		objects := pack()
		select {
		case <-host.started:
		default:
		}
		select {
		case <-host.finished:
		default:
		}
		select {
		case <-served:
		default:
		}
		reader, writer := io.Pipe()
		head := mustRunGit(t, clone, "", "rev-parse", "HEAD")
		message := update(head, "report-status")
		go func() {
			_, _ = writer.Write(append([]byte(message), objects[:len(objects)/2]...))
			<-host.started
			_ = writer.CloseWithError(errors.New("cut"))
		}()
		before := refs()
		if res, err := send(remote, reader, ""); err == nil {
			res.Body.Close()
			t.Fatalf("the cut push was answered with %d", res.StatusCode)
		}
		<-host.finished
		<-served
		if refs() != before {
			t.Fatalf("a cut push changed the repository:\n%s", refs())
		}

		// The next one goes through, also when it comes packed with gzip.
		var packed bytes.Buffer
		zw := gzip.NewWriter(&packed)
		_, _ = zw.Write(append([]byte(update(head, "report-status")), objects...))
		must(0, zw.Close())(t)
		res := must(send(remote, &packed, "gzip"))(t)
		said := string(must(io.ReadAll(res.Body))(t))
		res.Body.Close()
		if got := mustRunGit(t, host.bare, "", "rev-parse", "refs/heads/"+branch); got != head {
			t.Fatalf("push with gzip: %d %s, the repository has %s", res.StatusCode, said, got)
		}

		// A push for a worktree goes the same way. It gets no token that writes, sent or not.
		actionID := "0198c000-0000-7000-8000-000000000001"
		w.sql(`INSERT INTO runner_worktree_actions (id, runner_id, issue_key, branch, commits, action, state, requested_by, created_at, updated_at)
			VALUES (?, ?, ?, ?, 1, 'push', 'queued', ?, ?, ?)`, actionID, paired.Runner.ID, job.Issue.Key, branch, w.owner.UserID, time.Now().UnixMilli(), time.Now().UnixMilli())
		oldWay := func() {
			t.Helper()
			if status, _, body := ask("/worktrees/"+actionID+"/git", `{}`); status != http.StatusForbidden || !strings.Contains(body, "runner_outdated") {
				t.Fatalf("an old runner with a worktree: %d %s", status, body)
			}
		}
		oldWay()
		must(w.s.PollRunner(ctx, ra, service.RunnerPollInput{Instance: "inst", Version: "2.7.1", Platform: "linux/amd64",
			Running: []service.RunnerRunningRef{{Job: job.ID, Attempt: job.Attempt}, {Job: other.ID, Attempt: other.Attempt}}}))(t)
		oldWay()
		if status, _, body := ask("/worktrees/"+actionID+"/git", `{"through_server":true}`); status != http.StatusUnprocessableEntity {
			t.Fatalf("a worktree without its repository: %d %s", status, body)
		}
		if status, _, body := ask("/worktrees/"+actionID+"/git", `{"through_server":true,"repo":"orbit-labs/other"}`); status != http.StatusConflict || !strings.Contains(body, "repo_mismatch") {
			t.Fatalf("a worktree of another repository: %d %s", status, body)
		}
		status, worktree, body := ask("/worktrees/"+actionID+"/git", `{"through_server":true,"repo":"`+repository.Name()+`"}`)
		if status != http.StatusOK || worktree.Repo != repository.Name() || worktree.PushPath != "/worktrees/"+actionID+"/push/"+connected.RepoID+"/repo.git" {
			t.Fatalf("access to push a worktree: %d %s", status, body)
		}
		onlyReads(worktree.Token)
		commit("four.txt", 10)
		mustRunGit(t, clone, paired.Token, "push", kura.URL+prefix+"/runner"+worktree.PushPath, "HEAD:refs/heads/"+branch)

		// The merge that brings the branch of a pull request up to date goes the same way.
		mustRunGit(t, seed, "", "commit", "--allow-empty", "-m", "the default branch moves")
		mustRunGit(t, seed, "", "push", host.bare, "main")
		unmerged := mustRunGit(t, host.bare, "", "rev-parse", "refs/heads/"+branch)
		moved := mustRunGit(t, host.bare, "", "rev-parse", "refs/heads/main")
		gitAction, now := "0198c000-0000-7000-8000-000000000002", time.Now().UnixMilli()
		w.sql(`INSERT INTO git_changes (id, repo_id, number, title, url, branch, base, head, state, changed_at, created_at)
			VALUES (?, ?, 7, 'Work', 'https://github.com/orbit-labs/relay/pull/7', ?, 'main', ?, 'open', ?, ?)`,
			"0198c000-0000-7000-8000-000000000003", connected.RepoID, branch, unmerged, now, now)
		w.sql(`INSERT INTO agent_job_pushes (issue_id, repo_id, pr_number, head_sha, agent_id, job_id, created_at) VALUES (?, ?, 7, ?, ?, ?, ?)`,
			job.Issue.ID, connected.RepoID, unmerged, bot.User.ID, job.ID, now)
		w.sql(`INSERT INTO runner_git_actions (id, runner_id, repo_id, project_id, issue_id, agent_id, pr_number, kind, branch, target_branch, expected_head, target_sha, state, not_before, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, 7, 'follow', ?, 'main', ?, ?, 'sent', ?, ?, ?)`,
			gitAction, paired.Runner.ID, connected.RepoID, project.ID, job.Issue.ID, bot.User.ID, branch, unmerged, moved, now, now, now)
		followed := must(manager.FollowMerge(ctx, repo.FollowRequest{
			RepoName: repository.Name(), CloneURL: cloneURL, DefaultBranch: "main", TargetBranch: "main", Branch: branch,
			IssueID: job.Issue.ID, IssueKey: job.Issue.Key, ExpectedHead: unmerged, AuthorName: "Bot", AuthorEmail: "bot@example.test",
			ReadToken: access.Token,
			GetPushAccess: func(context.Context) (repo.PushAccess, error) {
				status, merge, body := ask("/git-actions/"+gitAction+"/git", `{"for":"push","through_server":true}`)
				if status != http.StatusOK || merge.PushPath == "" {
					return repo.PushAccess{}, fmt.Errorf("access to push a merge: %d %s", status, body)
				}
				onlyReads(merge.Token)
				return repo.PushAccess{URL: kura.URL + prefix + "/runner" + merge.PushPath, Token: paired.Token}, nil
			},
		}))(t)
		if got := mustRunGit(t, host.bare, "", "rev-parse", "refs/heads/"+branch); followed.Status != "merged" || got != followed.HeadOID {
			t.Fatalf("the merge: %+v, the repository has %s", followed, got)
		}
		if parents := mustRunGit(t, host.bare, "", "log", "-1", "--format=%P", "refs/heads/"+branch); parents != unmerged+" "+moved {
			t.Fatalf("the merge has the parents %s", parents)
		}
		mustRunGit(t, clone, access.Token, "fetch", "origin", branch)
		mustRunGit(t, clone, "", "reset", "--hard", "FETCH_HEAD")

		// What an older server handed out keeps the old way, so that running work is not lost.
		w.sql(`DELETE FROM runner_worktree_action_relays`)
		w.sql(`UPDATE agent_jobs SET relay_attempt = 0 WHERE id = ?`, job.ID)
		for path, request := range map[string]string{"/jobs/" + job.ID + "/git": attempt + `}`, "/worktrees/" + actionID + "/git": `{}`} {
			status, older, body := ask(path, request)
			if _, perms, _, ok := fake.TokenInfo(older.Token); status != http.StatusOK || !ok || perms["contents"] != "write" || older.PushPath != "" {
				t.Fatalf("%s of an older server: %d %s %v", path, status, body, perms)
			}
		}

		commit("five.txt", 10)
		// Without the runner token, and with that of a person, there is no push.
		if out, err := runGit(t, clone, "kura_runner_wrong", "push", remote, "HEAD:refs/heads/"+branch); err == nil {
			t.Fatalf("a wrong token pushed:\n%s", out)
		}
		// An attempt that is over, rights that were taken, a job that ended, a paused agent.
		refused(strings.Replace(remote, "/push/"+strconv.FormatInt(job.Attempt, 10)+"/", "/push/99/", 1), "no longer running", "HEAD:refs/heads/"+branch)
		must(w.s.UpdateProject(ctx, w.owner, project.ID, service.ProjectInput{AgentsRights: ptr("local")}))(t)
		refused(remote, "Push tokens are not allowed", "HEAD:refs/heads/"+branch)
		must(w.s.UpdateProject(ctx, w.owner, project.ID, service.ProjectInput{AgentsRights: ptr("pull_request")}))(t)
		must(0, w.s.RunnerEnd(ctx, ra, other.ID, service.RunnerEndInput{Attempt: other.Attempt, Outcome: "done"}))(t)
		refused(otherRemote, "no longer running", "HEAD:refs/heads/"+other.Repo.Branch)
		must(w.s.PauseAgent(ctx, w.owner, bot.User.ID))(t)
		refused(remote, "no longer running", "HEAD:refs/heads/"+branch)
		// A job that ends between the two requests of a push is refused at the second.
		res = must(send(remote, strings.NewReader(update(mustRunGit(t, clone, "", "rev-parse", "HEAD"), "report-status")), ""))(t)
		said = string(must(io.ReadAll(res.Body))(t))
		res.Body.Close()
		if !strings.Contains(said, "ng refs/heads/"+branch) {
			t.Fatalf("the second request of an ended job: %d %s", res.StatusCode, said)
		}
		if header := res.Header.Get("Content-Type"); header != "application/x-git-receive-pack-result" {
			t.Fatalf("the refusal is %q", header)
		}

	})
}
