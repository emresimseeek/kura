package service

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/emresimseeek/kura/internal/github"
	"github.com/emresimseeek/kura/internal/github/githubtest"
	"github.com/emresimseeek/kura/internal/store"
)

func (e *env) connectRepoToProject(projectID, accountID string, repo *githubtest.Repo, now int64) (repoID, projectRepoID string) {
	e.t.Helper()
	repoID, projectRepoID = store.NewID(), store.NewID()
	e.sql(`INSERT INTO git_repos (id, workspace_id, account_id, external_id, name, default_branch, next_read_at, created_at)
		VALUES (?, ?, ?, ?, ?, 'main', ?, ?)`,
		repoID, e.ws.ID, accountID, repo.ID(), repo.Name(), now, now)
	e.sql(`INSERT INTO project_repos (id, project_id, repo_id, follows_releases, enabled_at, created_at) VALUES (?, ?, ?, FALSE, ?, ?)`,
		projectRepoID, projectID, repoID, now, now)
	return repoID, projectRepoID
}

func (f *runnerFixture) handoffOne(instance string) RunnerJob {
	f.t.Helper()
	poll := f.poll(instance, nil, 2)
	if len(poll.Jobs) != 1 {
		f.t.Fatalf("expected 1 handed job, got %d (%+v)", len(poll.Jobs), poll.Jobs)
	}
	f.poll(instance, []RunnerRunningRef{{Job: poll.Jobs[0].ID, Attempt: poll.Jobs[0].Attempt}}, 1)
	return poll.Jobs[0]
}

func TestRunnerGitTokenAndPullRequest(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		e.HTTP = fake.Client()
		f := e.runnerSetup("Box", worksForOwner)
		e.clock = fake.Now

		repo := fake.NewRepo("nova-works/rocket", true)
		app := fake.NewApp("nova-works")
		instID := app.Install(repo)
		e.connected(app, instID, repo)

		is := e.issue("Add widget", IssueInput{AssigneeID: &f.bot.UserID})
		rj := f.handoffOne("inst-1")
		if rj.Repo == nil || rj.Repo.Name != repo.Name() || rj.Repo.Branch != "kura/"+strings.ToLower(is.Key) {
			t.Fatalf("unexpected repo in job: %+v", rj.Repo)
		}

		// Read and push tokens are single-repo, one hour, exact permission.
		readTok := must(e.RunnerGitToken(ctx, f.ra, rj.ID, RunnerGitTokenInput{Attempt: rj.Attempt, For: "read"}))(t)
		repos, perms, expires, ok := fake.TokenInfo(readTok.Token)
		if !ok || !slices.Equal(repos, []int64{repo.ID()}) || perms["contents"] != "read" || len(perms) != 1 {
			t.Fatalf("unexpected read token: ok=%v repos=%v perms=%v", ok, repos, perms)
		}
		if expires.UnixMilli() != readTok.ExpiresAt || !expires.Equal(fake.Now().Add(time.Hour)) {
			t.Fatalf("unexpected read expiry: %v vs %d", expires, readTok.ExpiresAt)
		}

		pushTok := must(e.RunnerGitToken(ctx, f.ra, rj.ID, RunnerGitTokenInput{Attempt: rj.Attempt, For: "push"}))(t)
		repos, perms, _, ok = fake.TokenInfo(pushTok.Token)
		if !ok || !slices.Equal(repos, []int64{repo.ID()}) || perms["contents"] != "write" || len(perms) != 1 {
			t.Fatalf("unexpected push token: ok=%v repos=%v perms=%v", ok, repos, perms)
		}

		// Wrong attempt is refused with 409 stopped.
		e.refused(skip(e.RunnerGitToken(ctx, f.ra, rj.ID, RunnerGitTokenInput{Attempt: rj.Attempt + 1, For: "read"})), codeStopped)

		// Wrong branch on pull-request is refused.
		repo.Branch(rj.Repo.Branch, "main")
		head := repo.Commit(rj.Repo.Branch, "bot", "Implement widget")
		e.refused(skip(e.RunnerPullRequest(ctx, f.ra, rj.ID, RunnerPullRequestInput{
			Attempt: rj.Attempt, Branch: "main", Head: head, Title: "Bad", Body: "",
		})), "invalid")

		// Opening PR creates and links it to the issue; repeating finds the same PR.
		pr1 := must(e.RunnerPullRequest(ctx, f.ra, rj.ID, RunnerPullRequestInput{
			Attempt: rj.Attempt, Branch: rj.Repo.Branch, Head: head, Title: is.Key + " Add widget", Body: "Summary",
		}))(t)
		pr2 := must(e.RunnerPullRequest(ctx, f.ra, rj.ID, RunnerPullRequestInput{
			Attempt: rj.Attempt, Branch: rj.Repo.Branch, Head: head, Title: is.Key + " Add widget", Body: "Summary",
		}))(t)
		if pr1.Number == 0 || pr1.Number != pr2.Number || pr1.URL != pr2.URL {
			t.Fatalf("expected idempotent PR: %+v vs %+v", pr1, pr2)
		}
		d := e.load(is.ID)
		if len(d.Code) != 1 || d.Code[0].Number == nil || *d.Code[0].Number != pr1.Number || d.Code[0].State != github.Draft {
			t.Fatalf("expected linked draft PR, got %+v", d.Code)
		}
		if len(d.URLs) != 1 || d.URLs[0].Kind != "pull_request" || d.URLs[0].URL != pr1.URL {
			t.Fatalf("expected issue PR URL, got %+v", d.URLs)
		}

		// Local rights forbid both push tokens and pull requests.
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsRights: ptr(rightsLocal)}))(t)
		e.refused(skip(e.RunnerGitToken(ctx, f.ra, rj.ID, RunnerGitTokenInput{Attempt: rj.Attempt, For: "push"})), "forbidden")
		e.refused(skip(e.RunnerPullRequest(ctx, f.ra, rj.ID, RunnerPullRequestInput{
			Attempt: rj.Attempt, Branch: rj.Repo.Branch, Head: head, Title: "Blocked", Body: "",
		})), "forbidden")
	})
}

func TestRunnerRepoSelectionAndTransfer(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		e.HTTP = fake.Client()
		f := e.runnerSetup("Box", worksForOwner)
		e.clock = fake.Now
		mia := e.join("Mia Member", "member")

		repo1 := fake.NewRepo("nova-works/first", true)
		repo2 := fake.NewRepo("nova-works/second", true)
		app := fake.NewApp("nova-works")
		instID := app.Install(repo1, repo2)
		accountID, repo1ID, _ := e.connected(app, instID, repo1)
		repo2ID, _ := e.connectRepoToProject(e.p.ID, accountID, repo2, fake.Now().UnixMilli()+1000)

		// With two connected repositories and no repo chosen, the job waits for a choice instead of guessing.
		is1 := e.issue("Ambiguous repo", IssueInput{AssigneeID: &f.bot.UserID})
		if p := f.poll("inst-1", nil, 2); len(p.Jobs) != 0 {
			t.Fatalf("expected 0 handed jobs when repo is ambiguous, got %+v", p.Jobs)
		}
		if j := must(e.Job(ctx, e.owner, f.jobID(is1.ID)))(t); j.State != jobWaiting {
			t.Fatalf("expected waiting job when repo is ambiguous, got %+v", j)
		}

		// Linked issue chooses the repository it is already linked to.
		is2 := e.issue("Linked second", IssueInput{})
		fake.Pass(time.Minute)
		num := repo2.Open(githubtest.Pull{Title: is2.Key + " Work", Branch: "work"})
		e.sql(`UPDATE git_repos SET next_read_at = 0 WHERE id = ?`, repo2ID)
		e.ok(e.ReadGitRepos(ctx))
		if d := e.load(is2.ID); len(d.Code) != 1 || d.Code[0].Number == nil || *d.Code[0].Number != num {
			t.Fatalf("expected PR link on %s, got %+v", is2.Key, d.Code)
		}
		must(e.UpdateIssue(ctx, e.owner, is2.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
		rj2 := f.handoffOne("inst-1")
		if rj2.Repo == nil || rj2.Repo.Name != repo2.Name() {
			t.Fatalf("expected linked repo %s, got %+v", repo2.Name(), rj2.Repo)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, rj2.ID, RunnerEndInput{Attempt: rj2.Attempt, Outcome: "done"}))

		// Non-manager cannot set repo_id; manager can override linked repo.
		e.refused(skip(e.UpdateIssue(ctx, mia, is2.ID, IssueInput{RepoID: &repo1ID})), "forbidden")
		updated := must(e.UpdateIssue(ctx, e.owner, is2.ID, IssueInput{RepoID: &repo1ID}))(t)
		if deref(updated.RepoID) != repo1ID {
			t.Fatalf("expected repo_id %s, got %v", repo1ID, updated.RepoID)
		}
		must(e.MessageJob(ctx, e.owner, rj2.ID, "Use first repo"))(t)
		rj3 := f.handoffOne("inst-1")
		if rj3.Repo == nil || rj3.Repo.Name != repo1.Name() {
			t.Fatalf("expected manager-selected repo %s, got %+v", repo1.Name(), rj3.Repo)
		}

		// Transferring to a project without repo1 clears issues.repo_id.
		other := e.project("Other", "OTH")
		moved := must(e.TransferIssue(ctx, e.owner, is2.ID, TransferInput{ProjectID: other.ID}))(t)
		if moved.RepoID != nil {
			t.Fatalf("expected repo_id cleared on transfer, got %v", *moved.RepoID)
		}
	})
}

func TestRunnerUnapprovedPermissionsWaitWithoutLoop(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		e.HTTP = fake.Client()
		f := e.runnerSetup("Box", worksForOwner)
		e.clock = fake.Now

		repo := fake.NewRepo("nova-works/rocket", true)
		app := fake.NewApp("nova-works")
		app.SetPermissions(github.ReadPermissions)
		instID := app.Install(repo)
		accountID, _, _ := e.connected(app, instID, repo)
		e.sql(`UPDATE git_accounts SET external_id = ? WHERE id = ?`, ownerIDs(e, accountID)[0], accountID)

		e.issue("Needs perms", IssueInput{AssigneeID: &f.bot.UserID})
		rj := f.handoffOne("inst-1")

		// Push token fails with 409 git_permissions, records missing_permissions + permissions_url, and waits job.
		e.refused(skip(e.RunnerGitToken(ctx, f.ra, rj.ID, RunnerGitTokenInput{Attempt: rj.Attempt, For: "push"})), codeGitPermissions)
		j := must(e.Job(ctx, e.owner, rj.ID))(t)
		if j.State != jobWaiting || !strings.Contains(j.Detail, waitPermissionsPrefix) {
			t.Fatalf("expected waiting permission job, got %+v", j)
		}
		accounts := must(e.GitAccounts(ctx, e.owner, e.ws.ID))(t)
		if len(accounts) != 1 || len(accounts[0].MissingPermissions) == 0 || accounts[0].PermissionsURL == nil {
			t.Fatalf("expected missing_permissions and permissions_url in GitAccounts, got %+v", accounts)
		}
		prepos := must(e.ProjectRepos(ctx, e.owner, e.p.ID))(t)
		if len(prepos) != 1 || len(prepos[0].MissingPermissions) == 0 || prepos[0].PermissionsURL == nil {
			t.Fatalf("expected missing_permissions and permissions_url in ProjectRepos, got %+v", prepos)
		}

		// No loop: a second issue's job goes straight to waiting without calling access_tokens.
		fake.Calls()
		is2 := e.issue("Second", IssueInput{AssigneeID: &f.bot.UserID})
		e.pollTimeout = 10 * time.Millisecond
		poll := f.poll("inst-1", nil, 2)
		if len(poll.Jobs) != 0 {
			t.Fatalf("expected 0 handed jobs while permissions missing, got %+v", poll.Jobs)
		}
		j2 := must(e.IssueJobs(ctx, e.owner, is2.ID))(t)[0]
		if j2.State != jobWaiting || !strings.Contains(j2.Detail, waitPermissionsPrefix) {
			t.Fatalf("expected second job waiting on permissions, got %+v", j2)
		}
		for _, call := range fake.Calls() {
			if strings.Contains(call, "access_tokens") {
				t.Fatalf("unexpected access_tokens loop call: %s", call)
			}
		}

		// Approving permissions clears missing_permissions and requeues only permission-waiting jobs in the same tx.
		isOther := e.issue("Signed out", IssueInput{AssigneeID: &f.bot.UserID})
		jOther := must(e.IssueJobs(ctx, e.owner, isOther.ID))(t)[0]
		e.sql(`UPDATE agent_jobs SET state = 'waiting', wait_cause = '', detail = 'Program is signed out', repo_id = ? WHERE id = ?`, deref(j2.RepoID), jOther.ID)

		app.SetPermissions(github.Permissions)
		state := must(e.checkGitAccount(ctx, accountID, false))(t)
		if state != "ok" {
			t.Fatalf("expected ok, got %q", state)
		}
		accounts = must(e.GitAccounts(ctx, e.owner, e.ws.ID))(t)
		if len(accounts[0].MissingPermissions) != 0 || accounts[0].PermissionsURL != nil {
			t.Fatalf("expected cleared missing_permissions, got %+v", accounts[0])
		}
		if got := must(e.Job(ctx, e.owner, rj.ID))(t); got.State != jobQueued || got.WaitCause != "" {
			t.Fatalf("expected permission-waiting job requeued, got %+v", got)
		}
		if got := must(e.Job(ctx, e.owner, j2.ID))(t); got.State != jobQueued || got.WaitCause != "" {
			t.Fatalf("expected second permission-waiting job requeued, got %+v", got)
		}
		if got := must(e.Job(ctx, e.owner, jOther.ID))(t); got.State != jobWaiting {
			t.Fatalf("expected non-permission waiting job to stay waiting, got %+v", got)
		}
	})
}

func TestRunnerRetryJobAfterPermissionsApproved(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		e.HTTP = fake.Client()
		f := e.runnerSetup("Box", worksForOwner)
		e.clock = fake.Now

		repo := fake.NewRepo("nova-works/rocket", true)
		app := fake.NewApp("nova-works")
		app.SetPermissions(github.ReadPermissions)
		instID := app.Install(repo)
		accountID, _, _ := e.connected(app, instID, repo)
		e.sql(`UPDATE git_accounts SET external_id = ? WHERE id = ?`, ownerIDs(e, accountID)[0], accountID)

		e.issue("Retry after perms", IssueInput{AssigneeID: &f.bot.UserID})
		rj := f.handoffOne("inst-1")
		e.refused(skip(e.RunnerGitToken(ctx, f.ra, rj.ID, RunnerGitTokenInput{Attempt: rj.Attempt, For: "push"})), codeGitPermissions)

		app.SetPermissions(github.Permissions)
		got := must(e.RetryJob(ctx, e.owner, rj.ID))(t)
		if got.State != jobQueued {
			t.Fatalf("expected RetryJob to return queued job after auto-requeue, got %+v", got)
		}
	})
}

func TestRunnerCIWakeLimitAndGreenReview(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		e.HTTP = fake.Client()
		f := e.runnerSetup("Box", worksForOwner)
		e.clock = fake.Now
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsCIAttempts: ptr(int64(2))}))(t)

		repo := fake.NewRepo("nova-works/rocket", true)
		repo.LogRedirect(true)
		app := fake.NewApp("nova-works")
		instID := app.Install(repo)
		e.connected(app, instID, repo)

		is := e.issue("Fix CI", IssueInput{AssigneeID: &f.bot.UserID})
		rj := f.handoffOne("inst-1")
		e.ok(e.RunnerSession(ctx, f.ra, rj.ID, RunnerSessionInput{Attempt: rj.Attempt, Session: "sess-1"}))
		repo.Branch(rj.Repo.Branch, "main")
		head1 := repo.Commit(rj.Repo.Branch, "bot", "First try")
		pr := must(e.RunnerPullRequest(ctx, f.ra, rj.ID, RunnerPullRequestInput{
			Attempt: rj.Attempt, Branch: rj.Repo.Branch, Head: head1, Title: is.Key + " Fix CI", Body: "",
		}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: "done"}))

		// Attempt 1: two failed suites on head1 count as one attempt; second suite becomes an input on the same job.
		suite1 := repo.AddCheckSuite(head1, "completed", "failure")
		repo.AddCheckRun(suite1, "unit\x07tests", "completed", "failure", "")
		wrun1 := repo.AddWorkflowRun(suite1, head1, "completed", "failure")
		noisyLog := strings.Repeat("prefix\n", 2000) + "\x1b[31mFAIL\x1b[0m\x00\u202eEND-OF-LOG"
		repo.AddWorkflowJob(wrun1, "unit tests", "completed", "failure", noisyLog)
		suite1b := repo.AddCheckSuite(head1, "completed", "failure")
		repo.AddCheckRun(suite1b, "lint", "completed", "failure", "")

		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		// Duplicate read must not create a second job or attempt.
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))

		p1 := f.poll("inst-1", nil, 2)
		if len(p1.Jobs) != 1 {
			t.Fatalf("expected 1 job for two failed suites on same head, got %d", len(p1.Jobs))
		}
		ci1 := p1.Jobs[0]
		p1In := f.poll("inst-1", []RunnerRunningRef{{Job: ci1.ID, Attempt: ci1.Attempt}}, 1)
		if len(p1In.Inputs) != 1 || len(p1In.Inputs[0].Items) != 1 || p1In.Inputs[0].Items[0].Kind != "ci" {
			t.Fatalf("expected second failed suite on same head as input of same job, got %+v", p1In.Inputs)
		}
		e.ok(e.RunnerInputs(ctx, f.ra, ci1.ID, RunnerInputsAck{Attempt: &ci1.Attempt, Delivered: []string{p1In.Inputs[0].Items[0].ID}}))
		if ci1.Reason != "ci" || ci1.Session != "sess-1" {
			t.Fatalf("expected ci wake in sess-1, got reason=%q session=%q", ci1.Reason, ci1.Session)
		}
		if !strings.Contains(ci1.Prompt, "UNTRUSTED EXTERNAL DATA") || !strings.Contains(ci1.Prompt, "END-OF-LOG") || strings.Contains(ci1.Prompt, "\x1b[31m") || strings.Contains(ci1.Prompt, "\u202e") || strings.Contains(ci1.Prompt, "\x00") {
			t.Fatalf("unexpected sanitized CI prompt: %q", ci1.Prompt)
		}
		// Extract log block between tags and ensure <= 8 KB valid UTF-8.
		if start := strings.Index(ci1.Prompt, "<untrusted_ci_log_"); start >= 0 {
			openEnd := strings.Index(ci1.Prompt[start:], ">\n") + start + 2
			closeStart := strings.Index(ci1.Prompt[openEnd:], "\n</untrusted_ci_log_") + openEnd
			logPart := ci1.Prompt[openEnd:closeStart]
			if len(logPart) > maxCILogBytes || !utf8.ValidString(logPart) {
				t.Fatalf("CI log exceeded limit or invalid UTF-8: len=%d", len(logPart))
			}
		} else {
			t.Fatalf("missing untrusted log fence in prompt: %q", ci1.Prompt)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, ci1.ID, RunnerEndInput{Attempt: ci1.Attempt, Outcome: "done"}))

		// Unknown mergeability (null) must not wake the agent.
		repo.SetMergeable(pr.Number, nil, "unknown")
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		if jobs := must(e.IssueJobs(ctx, e.owner, is.ID))(t); len(jobs) != 2 {
			t.Fatalf("null mergeable must not wake agent, got %d jobs: %+v", len(jobs), jobs)
		}

		// Merge conflict on head1 shares the same attempt (still 1 distinct head) and sets merge_default = true.
		mergeableFalse := false
		repo.SetMergeable(pr.Number, &mergeableFalse, "dirty")
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		conf := f.handoffOne("inst-1")
		if conf.Reason != "conflict" || conf.Session != "sess-1" || conf.Repo == nil || !conf.Repo.MergeDefault {
			t.Fatalf("expected conflict wake with merge_default=true, got %+v", conf)
		}
		if strings.Contains(conf.Prompt, "The runner merges the default branch") || !strings.Contains(conf.Prompt, "no MERGE_HEAD") || !strings.Contains(conf.Prompt, "let the runner commit") {
			t.Fatalf("unexpected conflict job prompt: %q", conf.Prompt)
		}
		if got := inputText("conflict", is.Key, "", ""); strings.Contains(got, "Merge the default branch") || !strings.Contains(got, "no MERGE_HEAD") {
			t.Fatalf("unexpected conflict input text: %q", got)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, conf.ID, RunnerEndInput{Attempt: conf.Attempt, Outcome: "done"}))

		// Attempt 2: failure on head2 is still within limit (2 distinct heads: head1, head2).
		repo.SetMergeable(pr.Number, nil, "unknown")
		head2 := repo.Commit(rj.Repo.Branch, "bot", "Second try")
		repo.SetPullHead(pr.Number, head2)
		e.sql(`INSERT INTO agent_job_pushes (issue_id, repo_id, pr_number, head_sha, agent_id, created_at)
			SELECT ?, id, ?, ?, ?, ? FROM git_repos WHERE external_id = ?`, is.ID, pr.Number, head2, f.bot.UserID, fake.Now().UnixMilli(), repo.ID())
		suite2 := repo.AddCheckSuite(head2, "completed", "failure")
		repo.AddCheckRun(suite2, "ci", "completed", "failure", "")
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		ci2 := f.handoffOne("inst-1")
		e.ok(e.RunnerEnd(ctx, f.ra, ci2.ID, RunnerEndInput{Attempt: ci2.Attempt, Outcome: "done"}))

		// Attempt 3 on head3 exceeds limit (2): issue and job wait for a person.
		head3 := repo.Commit(rj.Repo.Branch, "bot", "Third try")
		repo.SetPullHead(pr.Number, head3)
		e.sql(`INSERT INTO agent_job_pushes (issue_id, repo_id, pr_number, head_sha, agent_id, created_at)
			SELECT ?, id, ?, ?, ?, ? FROM git_repos WHERE external_id = ?`, is.ID, pr.Number, head3, f.bot.UserID, fake.Now().UnixMilli(), repo.ID())
		suite3 := repo.AddCheckSuite(head3, "completed", "failure")
		repo.AddCheckRun(suite3, "ci", "completed", "failure", "")
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))

		d := e.load(is.ID)
		if deref(d.AgentState) != agentWaiting {
			t.Fatalf("expected issue agent_state=waiting after limit, got %v", d.AgentState)
		}
		jobs := must(e.IssueJobs(ctx, e.owner, is.ID))(t)
		if jobs[0].State != jobWaiting || !strings.Contains(jobs[0].Detail, "2/2") {
			t.Fatalf("expected waiting job mentioning 2/2 limit, got %+v", jobs[0])
		}

		// Retrying resets the automatic CI attempt count.
		retried := must(e.RetryJob(ctx, e.owner, jobs[0].ID))(t)
		if retried.State != jobQueued {
			t.Fatalf("expected retried job queued, got %+v", retried)
		}
		rjRetry := f.handoffOne("inst-1")
		e.ok(e.RunnerEnd(ctx, f.ra, rjRetry.ID, RunnerEndInput{Attempt: rjRetry.Attempt, Outcome: "done"}))
		head4 := repo.Commit(rj.Repo.Branch, "bot", "Fourth try after retry")
		repo.SetPullHead(pr.Number, head4)
		e.sql(`INSERT INTO agent_job_pushes (issue_id, repo_id, pr_number, head_sha, agent_id, created_at)
			SELECT ?, id, ?, ?, ?, ? FROM git_repos WHERE external_id = ?`, is.ID, pr.Number, head4, f.bot.UserID, fake.Now().UnixMilli(), repo.ID())
		suite4 := repo.AddCheckSuite(head4, "completed", "failure")
		repo.AddCheckRun(suite4, "ci", "completed", "failure", "")
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		ciAfterRetry := f.handoffOne("inst-1")
		if ciAfterRetry.Reason != "ci" {
			t.Fatalf("expected fresh ci wake after retry reset, got %+v", ciAfterRetry)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, ciAfterRetry.ID, RunnerEndInput{Attempt: ciAfterRetry.Attempt, Outcome: "done"}))

		// Non-agent-pushed head commit never wakes the agent.
		jobs = must(e.IssueJobs(ctx, e.owner, is.ID))(t)
		humanHead := repo.Commit(rj.Repo.Branch, "ada", "Human commit")
		repo.SetPullHead(pr.Number, humanHead)
		humanSuite := repo.AddCheckSuite(humanHead, "completed", "failure")
		repo.AddCheckRun(humanSuite, "ci", "completed", "failure", "")
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		if len(must(e.IssueJobs(ctx, e.owner, is.ID))(t)) != len(jobs) {
			t.Fatal("human commit must not create a job")
		}
	})
}

func TestRunnerGreenCIMovesToReviewOnceAndIgnoresForkAndMissingLog(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		e.HTTP = fake.Client()
		f := e.runnerSetup("Box", worksForOwner)
		e.clock = fake.Now

		repo := fake.NewRepo("nova-works/rocket", true)
		app := fake.NewApp("nova-works")
		instID := app.Install(repo)
		e.connected(app, instID, repo)

		// Green CI moves issue to In Review once per head.
		is := e.issue("Green PR", IssueInput{AssigneeID: &f.bot.UserID})
		inProgress, review := e.p.status("In Progress"), e.p.status("In Review")
		must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{StatusID: &inProgress}))(t)

		rj := f.handoffOne("inst-1")
		repo.Branch(rj.Repo.Branch, "main")
		head := repo.Commit(rj.Repo.Branch, "bot", "Good change")
		must(e.RunnerPullRequest(ctx, f.ra, rj.ID, RunnerPullRequestInput{
			Attempt: rj.Attempt, Branch: rj.Repo.Branch, Head: head, Title: is.Key + " Green PR", Body: "",
		}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: "done"}))

		// Pending suite with runs must not move to review.
		pendingSuite := repo.AddCheckSuite(head, "in_progress", "")
		repo.AddCheckRun(pendingSuite, "ci", "in_progress", "", "")
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		if e.load(is.ID).StatusID != inProgress {
			t.Fatal("pending CI must not move issue to review")
		}

		// Completed green suite + passing rollup -> moves to In Review.
		is2 := e.issue("Green PR 2", IssueInput{AssigneeID: &f.bot.UserID})
		must(e.UpdateIssue(ctx, e.owner, is2.ID, IssueInput{StatusID: &inProgress}))(t)
		rj2 := f.handoffOne("inst-1")
		repo.Branch(rj2.Repo.Branch, "main")
		head2 := repo.Commit(rj2.Repo.Branch, "bot", "Passing change")
		must(e.RunnerPullRequest(ctx, f.ra, rj2.ID, RunnerPullRequestInput{
			Attempt: rj2.Attempt, Branch: rj2.Repo.Branch, Head: head2, Title: is2.Key + " Green PR 2", Body: "",
		}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, rj2.ID, RunnerEndInput{Attempt: rj2.Attempt, Outcome: "done"}))

		greenSuite := repo.AddCheckSuite(head2, "completed", "success")
		repo.AddCheckRun(greenSuite, "ci", "completed", "success", "")
		repo.Build(head2, "SUCCESS")
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		if e.load(is2.ID).StatusID != review {
			t.Fatalf("expected In Review after green CI, got %s", e.load(is2.ID).StatusID)
		}
		// Moving back to In Progress without a new commit must not move again on repeated green read.
		must(e.UpdateIssue(ctx, e.owner, is2.ID, IssueInput{StatusID: &inProgress}))(t)
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		if e.load(is2.ID).StatusID != inProgress {
			t.Fatal("repeated green CI on same head moved issue to review twice")
		}

		// Missing actions:read degrades gracefully to name + URL only.
		app.SetPermissions(map[string]string{
			"metadata": "read", "contents": "write", "pull_requests": "write", "checks": "read", "statuses": "read", "issues": "read",
		})
		is3 := e.issue("No log perm", IssueInput{AssigneeID: &f.bot.UserID})
		rj3 := f.handoffOne("inst-1")
		repo.Branch(rj3.Repo.Branch, "main")
		head3 := repo.Commit(rj3.Repo.Branch, "bot", "Try")
		must(e.RunnerPullRequest(ctx, f.ra, rj3.ID, RunnerPullRequestInput{
			Attempt: rj3.Attempt, Branch: rj3.Repo.Branch, Head: head3, Title: is3.Key + " No log perm", Body: "",
		}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, rj3.ID, RunnerEndInput{Attempt: rj3.Attempt, Outcome: "done"}))

		suite3 := repo.AddCheckSuite(head3, "completed", "failure")
		repo.AddCheckRun(suite3, "lint", "completed", "failure", "https://github.com/nova-works/rocket/runs/99")
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))

		ci3 := f.handoffOne("inst-1")
		if !strings.Contains(ci3.Prompt, "Check: lint") || !strings.Contains(ci3.Prompt, "https://github.com/nova-works/rocket/runs/99") || !strings.Contains(ci3.Prompt, "Log: unavailable.") {
			t.Fatalf("expected name+url without log, got %q", ci3.Prompt)
		}

		// Fork PR (even by a MEMBER) must never wake the agent.
		is4 := e.issue("Fork PR", IssueInput{})
		forkNum := repo.Open(githubtest.Pull{Title: is4.Key + " Fork", Branch: "fork-branch", Fork: true, Association: "MEMBER"})
		forkHead := repo.PullHead(forkNum)
		e.sql(`INSERT INTO agent_job_pushes (issue_id, repo_id, pr_number, head_sha, agent_id, created_at)
			SELECT ?, id, ?, ?, ?, ? FROM git_repos WHERE external_id = ?`, is4.ID, forkNum, forkHead, f.bot.UserID, fake.Now().UnixMilli(), repo.ID())
		forkSuite := repo.AddCheckSuite(forkHead, "completed", "failure")
		repo.AddCheckRun(forkSuite, "ci", "completed", "failure", "")
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		if jobs := must(e.IssueJobs(ctx, e.owner, is4.ID))(t); len(jobs) != 0 {
			t.Fatalf("fork PR must never wake agent, got %+v", jobs)
		}
	})
}

func TestRunnerCILimitLeavesRunningJobAndResetsOnMessage(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		e.HTTP = fake.Client()
		f := e.runnerSetup("Box", worksForOwner)
		e.clock = fake.Now
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsCIAttempts: ptr(int64(1))}))(t)

		repo := fake.NewRepo("nova-works/rocket", true)
		app := fake.NewApp("nova-works")
		instID := app.Install(repo)
		e.connected(app, instID, repo)

		is := e.issue("Running limit", IssueInput{AssigneeID: &f.bot.UserID})
		rj := f.handoffOne("inst-1")
		repo.Branch(rj.Repo.Branch, "main")
		head1 := repo.Commit(rj.Repo.Branch, "bot", "Try 1")
		pr := must(e.RunnerPullRequest(ctx, f.ra, rj.ID, RunnerPullRequestInput{
			Attempt: rj.Attempt, Branch: rj.Repo.Branch, Head: head1, Title: is.Key + " Running limit", Body: "",
		}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: "done"}))

		suite1 := repo.AddCheckSuite(head1, "completed", "failure")
		repo.AddCheckRun(suite1, "ci", "completed", "failure", "")
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		running := f.handoffOne("inst-1")

		// While running, a failure on a second head records a limit event without ending the running job.
		head2 := repo.Commit(rj.Repo.Branch, "bot", "Try 2")
		repo.SetPullHead(pr.Number, head2)
		e.sql(`INSERT INTO agent_job_pushes (issue_id, repo_id, pr_number, head_sha, agent_id, created_at)
			SELECT ?, id, ?, ?, ?, ? FROM git_repos WHERE external_id = ?`, is.ID, pr.Number, head2, f.bot.UserID, fake.Now().UnixMilli(), repo.ID())
		suite2 := repo.AddCheckSuite(head2, "completed", "failure")
		repo.AddCheckRun(suite2, "ci", "completed", "failure", "")
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))

		if got := must(e.Job(ctx, e.owner, running.ID))(t); got.State != jobRunning {
			t.Fatalf("limit must not end running job, got %+v", got)
		}
		if deref(e.load(is.ID).AgentState) == agentWaiting {
			t.Fatal("issue must not be set waiting while a job is running")
		}
		if e.count(`SELECT COUNT(*) FROM agent_pr_events WHERE issue_id = ? AND kind = 'limit'`, is.ID) != 1 {
			t.Fatal("expected limit event recorded while job is running")
		}

		// Finish running job and send a human message; count resets for the next head failure.
		e.ok(e.RunnerEnd(ctx, f.ra, running.ID, RunnerEndInput{Attempt: running.Attempt, Outcome: "done"}))
		must(e.MessageJob(ctx, e.owner, running.ID, "Keep going"))(t)
		msgJob := f.handoffOne("inst-1")
		inMsg := f.poll("inst-1", []RunnerRunningRef{{Job: msgJob.ID, Attempt: msgJob.Attempt}}, 0)
		for _, g := range inMsg.Inputs {
			var ids []string
			for _, it := range g.Items {
				ids = append(ids, it.ID)
			}
			e.ok(e.RunnerInputs(ctx, f.ra, g.Job, RunnerInputsAck{Delivered: ids}))
		}
		e.ok(e.RunnerEnd(ctx, f.ra, msgJob.ID, RunnerEndInput{Attempt: msgJob.Attempt, Outcome: "done"}))

		head3 := repo.Commit(rj.Repo.Branch, "bot", "Try 3")
		repo.SetPullHead(pr.Number, head3)
		e.sql(`INSERT INTO agent_job_pushes (issue_id, repo_id, pr_number, head_sha, agent_id, created_at)
			SELECT ?, id, ?, ?, ?, ? FROM git_repos WHERE external_id = ?`, is.ID, pr.Number, head3, f.bot.UserID, fake.Now().UnixMilli(), repo.ID())
		suite3 := repo.AddCheckSuite(head3, "completed", "failure")
		repo.AddCheckRun(suite3, "ci", "completed", "failure", "")
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		ciAfterMsg := f.handoffOne("inst-1")
		if ciAfterMsg.Reason != "ci" {
			t.Fatalf("expected fresh ci wake after human message reset, got %+v", ciAfterMsg)
		}
	})
}

func TestRunnerCheckSuitesEmptyCancelledAndRollup(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		e.HTTP = fake.Client()
		f := e.runnerSetup("Box", worksForOwner)
		e.clock = fake.Now

		repo := fake.NewRepo("nova-works/rocket", true)
		app := fake.NewApp("nova-works")
		instID := app.Install(repo)
		e.connected(app, instID, repo)
		inProgress, review := e.p.status("In Progress"), e.p.status("In Review")

		makePR := func(title string) (IssueDetail, string, int64) {
			is := e.issue(title, IssueInput{AssigneeID: &f.bot.UserID})
			must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{StatusID: &inProgress}))(t)
			rj := f.handoffOne("inst-1")
			repo.Branch(rj.Repo.Branch, "main")
			head := repo.Commit(rj.Repo.Branch, "bot", title)
			pr := must(e.RunnerPullRequest(ctx, f.ra, rj.ID, RunnerPullRequestInput{
				Attempt: rj.Attempt, Branch: rj.Repo.Branch, Head: head, Title: is.Key + " " + title, Body: "",
			}))(t)
			e.ok(e.RunnerEnd(ctx, f.ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: "done"}))
			return is, head, pr.Number
		}

		// Empty queued suite (latest_check_runs_count == 0) is ignored when rollup passes.
		isEmpty, headEmpty, _ := makePR("Empty suite")
		repo.AddCheckSuite(headEmpty, "queued", "")
		repo.Build(headEmpty, "SUCCESS")

		// Cancelled and stale suites are neither green nor failed and never overwrite build_state to running.
		isCancel, headCancel, prCancel := makePR("Cancelled suite")
		cancelSuite := repo.AddCheckSuite(headCancel, "completed", "cancelled")
		repo.AddCheckRun(cancelSuite, "ci", "completed", "cancelled", "")
		repo.Build(headCancel, "SUCCESS")

		isStale, headStale, prStale := makePR("Stale suite")
		staleSuite := repo.AddCheckSuite(headStale, "completed", "stale")
		repo.AddCheckRun(staleSuite, "ci", "completed", "stale", "")
		repo.Build(headStale, "SUCCESS")

		// Passing suite with pending rollup keeps build_state=running and stays In Progress.
		isRollup, headRollup, prRollup := makePR("Pending rollup")
		passSuite := repo.AddCheckSuite(headRollup, "completed", "success")
		repo.AddCheckRun(passSuite, "ci", "completed", "success", "")
		repo.Build(headRollup, "PENDING")

		// No suites at all with passing rollup (e.g. commit status CI) moves to In Review.
		isStatusOnly, headStatusOnly, _ := makePR("Status only")
		repo.Build(headStatusOnly, "SUCCESS")

		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))

		if e.load(isEmpty.ID).StatusID != review {
			t.Fatal("empty queued suite must be ignored when rollup passes")
		}
		if e.load(isStatusOnly.ID).StatusID != review {
			t.Fatal("passing rollup without check suites must move to review")
		}
		if e.load(isCancel.ID).StatusID != inProgress || len(must(e.IssueJobs(ctx, e.owner, isCancel.ID))(t)) != 1 {
			t.Fatal("cancelled suite must neither move to review nor wake agent")
		}
		if e.load(isStale.ID).StatusID != inProgress || len(must(e.IssueJobs(ctx, e.owner, isStale.ID))(t)) != 1 {
			t.Fatal("stale suite must neither move to review nor wake agent")
		}
		if e.load(isRollup.ID).StatusID != inProgress {
			t.Fatal("pending rollup must not move issue to review even when check suites pass")
		}
		var stateCancel, stateStale, stateRollup string
		e.ok(e.DB.Q().Get(ctx, &stateCancel, `SELECT build_state FROM git_changes WHERE number = ?`, prCancel))
		e.ok(e.DB.Q().Get(ctx, &stateStale, `SELECT build_state FROM git_changes WHERE number = ?`, prStale))
		e.ok(e.DB.Q().Get(ctx, &stateRollup, `SELECT build_state FROM git_changes WHERE number = ?`, prRollup))
		if stateCancel != "passed" || stateStale != "passed" || stateRollup != "running" {
			t.Fatalf("checkAgentPulls must not overwrite rollup build_state: cancel=%q stale=%q rollup=%q", stateCancel, stateStale, stateRollup)
		}
	})
}

type failingPathTransport struct {
	base   http.RoundTripper
	substr string
	status int
}

func (rt failingPathTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if strings.Contains(req.URL.Path, rt.substr) && req.Method == http.MethodGet {
		return &http.Response{
			StatusCode: rt.status,
			Status:     fmt.Sprintf("%d Error", rt.status),
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       http.NoBody,
			Request:    req,
		}, nil
	}
	return rt.base.RoundTrip(req)
}

func TestCancelledSuiteSupersededReviewAndMerge(t *testing.T) {
	countActionsRuns := func(calls []string) int {
		n := 0
		for _, c := range calls {
			if strings.Contains(c, "/actions/runs") && !strings.Contains(c, "/jobs") {
				n++
			}
		}
		return n
	}

	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		e.HTTP = fake.Client()
		f := e.runnerSetup("Box", worksForOwner)
		e.clock = fake.Now

		repo := fake.NewRepo("nova-works/rocket", true)
		app := fake.NewApp("nova-works")
		instID := app.Install(repo)
		accountID, _, _ := e.connected(app, instID, repo)
		inProgress, review := e.p.status("In Progress"), e.p.status("In Review")

		makePR := func(title string) (IssueDetail, string, string, int64) {
			is := e.issue(title, IssueInput{AssigneeID: &f.bot.UserID})
			must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{StatusID: &inProgress}))(t)
			rj := f.handoffOne("inst-1")
			repo.Branch(rj.Repo.Branch, "main")
			head := repo.Commit(rj.Repo.Branch, "bot", title)
			pr := must(e.RunnerPullRequest(ctx, f.ra, rj.ID, RunnerPullRequestInput{
				Attempt: rj.Attempt, Branch: rj.Repo.Branch, Head: head, Title: is.Key + " " + title, Body: "",
			}))(t)
			e.ok(e.RunnerEnd(ctx, f.ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: "done"}))
			return is, rj.Repo.Branch, head, pr.Number
		}

		// 1. No GitHub Actions canceled suite -> zero /actions/runs calls.
		isGreen, _, headGreen, prGreen := makePR("Plain green")
		sGreen := repo.AddCheckSuite(headGreen, "completed", "success")
		repo.AddCheckRun(sGreen, "ci", "completed", "success", "")
		repo.Build(headGreen, "SUCCESS")

		isOtherApp, branchOther, headOther, prOther := makePR("Other app cancelled")
		sOtherCancel := repo.AddCheckSuite(headOther, "completed", "cancelled")
		repo.SetCheckSuiteApp(sOtherCancel, "other-ci")
		repo.AddCheckRun(sOtherCancel, "ext", "completed", "cancelled", "")
		sOtherPass := repo.AddCheckSuite(headOther, "completed", "success")
		repo.AddCheckRun(sOtherPass, "Guard", "completed", "success", "")
		repo.AddWorkflowRunFor(sOtherPass, 42, "Guard", "pull_request", branchOther, headOther, "completed", "success")
		repo.Build(headOther, "SUCCESS")

		isStale, _, headStale, prStale := makePR("Stale only")
		sStale := repo.AddCheckSuite(headStale, "completed", "stale")
		repo.AddCheckRun(sStale, "ci", "completed", "stale", "")
		repo.Build(headStale, "SUCCESS")

		fake.Calls()
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		if got := countActionsRuns(fake.Calls()); got != 0 {
			t.Fatalf("expected 0 /actions/runs calls without a canceled github-actions suite, got %d", got)
		}
		if e.load(isGreen.ID).StatusID != review {
			t.Fatal("plain green PR must move to review")
		}
		if e.load(isOtherApp.ID).StatusID != inProgress {
			t.Fatal("canceled suite from another app must not be covered")
		}
		if e.load(isStale.ID).StatusID != inProgress {
			t.Fatal("stale suite must stay in progress")
		}

		// Close earlier PRs so later checks isolate /actions/runs counts cleanly.
		repo.Close(prGreen)
		repo.Close(prOther)
		repo.Close(prStale)
		e.sql(`UPDATE git_changes SET state = 'closed' WHERE number IS NOT NULL`)

		// 2. Two canceled runs + newer passing run of same workflow: moves to review, promotes draft, 1 /actions/runs call.
		isCov, branchCov, headCov, prCov := makePR("Covered cancelled")
		sCov1 := repo.AddCheckSuite(headCov, "completed", "cancelled")
		repo.AddCheckRun(sCov1, "Guard", "completed", "cancelled", "")
		repo.AddWorkflowRunFor(sCov1, 42, "Guard", "pull_request", branchCov, headCov, "completed", "cancelled")
		sCov2 := repo.AddCheckSuite(headCov, "completed", "cancelled")
		repo.AddCheckRun(sCov2, "Guard", "completed", "cancelled", "")
		repo.AddWorkflowRunFor(sCov2, 42, "Guard", "pull_request", branchCov, headCov, "completed", "cancelled")
		sCov3 := repo.AddCheckSuite(headCov, "completed", "success")
		repo.AddCheckRun(sCov3, "Guard", "completed", "success", "")
		repo.AddWorkflowRunFor(sCov3, 42, "Guard", "pull_request", branchCov, headCov, "completed", "success")
		repo.Build(headCov, "SUCCESS")

		// 3. Different workflow_id with same name never covers canceled run.
		isDiffWF, branchDiffWF, headDiffWF, prDiffWF := makePR("Different workflow")
		sDiff1 := repo.AddCheckSuite(headDiffWF, "completed", "cancelled")
		repo.AddCheckRun(sDiff1, "Guard", "completed", "cancelled", "")
		repo.AddWorkflowRunFor(sDiff1, 42, "Guard", "pull_request", branchDiffWF, headDiffWF, "completed", "cancelled")
		sDiff2 := repo.AddCheckSuite(headDiffWF, "completed", "success")
		repo.AddCheckRun(sDiff2, "Guard", "completed", "success", "")
		repo.AddWorkflowRunFor(sDiff2, 99, "Guard", "pull_request", branchDiffWF, headDiffWF, "completed", "success")
		repo.Build(headDiffWF, "SUCCESS")

		// 4. Older passing run followed by newer canceled run holds PR back.
		isOlderPass, branchOlderPass, headOlderPass, _ := makePR("Older pass")
		sOld1 := repo.AddCheckSuite(headOlderPass, "completed", "success")
		repo.AddCheckRun(sOld1, "Guard", "completed", "success", "")
		repo.AddWorkflowRunFor(sOld1, 42, "Guard", "pull_request", branchOlderPass, headOlderPass, "completed", "success")
		sOld2 := repo.AddCheckSuite(headOlderPass, "completed", "cancelled")
		repo.AddCheckRun(sOld2, "Guard", "completed", "cancelled", "")
		repo.AddWorkflowRunFor(sOld2, 42, "Guard", "pull_request", branchOlderPass, headOlderPass, "completed", "cancelled")
		repo.Build(headOlderPass, "SUCCESS")

		// 5. Re-run of older run canceled after passing run holds PR back.
		isRerun, branchRerun, headRerun, _ := makePR("Rerun cancelled")
		sRR1 := repo.AddCheckSuite(headRerun, "completed", "cancelled")
		repo.AddCheckRun(sRR1, "Guard", "completed", "cancelled", "")
		rr1 := repo.AddWorkflowRunFor(sRR1, 42, "Guard", "pull_request", branchRerun, headRerun, "completed", "cancelled")
		sRR2 := repo.AddCheckSuite(headRerun, "completed", "success")
		repo.AddCheckRun(sRR2, "Guard", "completed", "success", "")
		repo.AddWorkflowRunFor(sRR2, 42, "Guard", "pull_request", branchRerun, headRerun, "completed", "success")
		repo.RerunWorkflowRun(rr1, "completed", "cancelled")
		repo.Build(headRerun, "SUCCESS")

		// 6. Newer running suite keeps PR in progress.
		isRunning, branchRunning, headRunning, _ := makePR("Newer running")
		sRun1 := repo.AddCheckSuite(headRunning, "completed", "cancelled")
		repo.AddCheckRun(sRun1, "Guard", "completed", "cancelled", "")
		repo.AddWorkflowRunFor(sRun1, 42, "Guard", "pull_request", branchRunning, headRunning, "completed", "cancelled")
		sRun2 := repo.AddCheckSuite(headRunning, "completed", "success")
		repo.AddCheckRun(sRun2, "Guard", "completed", "success", "")
		repo.AddWorkflowRunFor(sRun2, 42, "Guard", "pull_request", branchRunning, headRunning, "completed", "success")
		sRun3 := repo.AddCheckSuite(headRunning, "in_progress", "")
		repo.AddCheckRun(sRun3, "Guard", "in_progress", "", "")
		repo.AddWorkflowRunFor(sRun3, 42, "Guard", "pull_request", branchRunning, headRunning, "in_progress", "")
		repo.Build(headRunning, "SUCCESS")

		// 7. Newer failed suite still wakes the agent as today.
		isFail, branchFail, headFail, _ := makePR("Newer failed")
		sFail1 := repo.AddCheckSuite(headFail, "completed", "cancelled")
		repo.AddCheckRun(sFail1, "Guard", "completed", "cancelled", "")
		repo.AddWorkflowRunFor(sFail1, 42, "Guard", "pull_request", branchFail, headFail, "completed", "cancelled")
		sFail2 := repo.AddCheckSuite(headFail, "completed", "success")
		repo.AddCheckRun(sFail2, "Guard", "completed", "success", "")
		repo.AddWorkflowRunFor(sFail2, 42, "Guard", "pull_request", branchFail, headFail, "completed", "success")
		sFail3 := repo.AddCheckSuite(headFail, "completed", "failure")
		repo.AddCheckRun(sFail3, "Guard", "completed", "failure", "")
		repo.AddWorkflowRunFor(sFail3, 42, "Guard", "pull_request", branchFail, headFail, "completed", "failure")
		repo.Build(headFail, "SUCCESS")

		fake.Calls()
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		// 5 non-failing PRs with canceled suites make 1 call each; isFail skips head_sha lookup and makes 1 call for its failure log.
		if got := countActionsRuns(fake.Calls()); got != 6 {
			t.Fatalf("expected 6 /actions/runs calls (5 canceled-check lookups + 1 failure log lookup), got %d", got)
		}
		if e.load(isCov.ID).StatusID != review || repo.IsPullDraft(prCov) {
			t.Fatalf("covered canceled suites must move PR to review and mark ready: status=%s draft=%v", e.load(isCov.ID).StatusID, repo.IsPullDraft(prCov))
		}
		if e.load(isDiffWF.ID).StatusID != inProgress || !repo.IsPullDraft(prDiffWF) {
			t.Fatal("different workflow must not cover canceled suite")
		}
		if e.load(isOlderPass.ID).StatusID != inProgress {
			t.Fatal("older passing run must not cover newer canceled suite")
		}
		if e.load(isRerun.ID).StatusID != inProgress {
			t.Fatal("re-run of older run canceled after pass must hold PR back")
		}
		if e.load(isRunning.ID).StatusID != inProgress {
			t.Fatal("newer running suite must keep PR in progress")
		}
		if jobs := must(e.IssueJobs(ctx, e.owner, isFail.ID))(t); len(jobs) != 2 || jobs[0].Reason != "ci" {
			t.Fatalf("expected ci wake for newer failed suite, got %+v", jobs)
		}

		// 8. MergeIssuePullRequest agrees with checkAgentPulls on covered vs different-workflow canceled suites.
		e.sql(`UPDATE agent_jobs SET state = 'canceled' WHERE issue_id = ? AND state = 'queued'`, isFail.ID)
		lead := e.runnerAgent(e.owner, "LeadBot")
		e.sql(`INSERT INTO agent_setups (agent_id, runner_id, program, enabled) VALUES (?, ?, 'codex', TRUE)`, lead.UserID, f.runner.ID)
		must(e.SetProjectMember(ctx, e.owner, e.p.ID, lead.UserID, "member"))(t)
		e.sql(`INSERT INTO team_nodes (id, project_id, team_of, role, agent_id, parent_id, created_at, updated_at) VALUES (?, ?, ?, 'Lead', ?, NULL, ?, ?)`,
			storeID(), e.p.ID, e.owner.UserID, lead.UserID, fake.Now().UnixMilli(), fake.Now().UnixMilli())
		e.sql(`INSERT INTO team_nodes (id, project_id, team_of, role, agent_id, parent_id, created_at, updated_at)
			SELECT ?, ?, team_of, 'Worker', ?, id, ?, ? FROM team_nodes WHERE project_id = ? AND team_of = ? AND parent_id IS NULL`,
			storeID(), e.p.ID, f.bot.UserID, fake.Now().UnixMilli(), fake.Now().UnixMilli(), e.p.ID, e.owner.UserID)
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{
			AgentsRights: ptr(rightsFull),
			AgentsMerge:  ptr(mergeTopAgent),
		}))(t)
		e.sql(`UPDATE projects SET agents_merge_reviewed = FALSE WHERE id = ?`, e.p.ID)
		repo.EditPull(prDiffWF, isDiffWF.Key+" Different workflow", "", false)
		must(e.PostTalkMessage(ctx, e.owner, e.p.ID, lead.UserID, "Check merge"))(t)
		rjLead := f.handoffOne("inst-1")
		inLead := f.poll("inst-1", []RunnerRunningRef{{Job: rjLead.ID, Attempt: rjLead.Attempt}}, 0)
		for _, g := range inLead.Inputs {
			var ids []string
			for _, it := range g.Items {
				ids = append(ids, it.ID)
			}
			e.ok(e.RunnerInputs(ctx, f.ra, g.Job, RunnerInputsAck{Delivered: ids}))
		}
		e.sql(`UPDATE agent_jobs SET key_id = 'k-lead-cancel' WHERE id = ?`, rjLead.ID)
		leadActor := Actor{UserID: lead.UserID, Kind: "agent", KeyID: "k-lead-cancel", JobID: rjLead.ID, Via: "mcp", Scopes: []string{ScopeRead, ScopeWrite}}
		e.refused(skip(e.MergeIssuePullRequest(ctx, leadActor, isDiffWF.ID)), "wrong_state")
		res := must(e.MergeIssuePullRequest(ctx, leadActor, isCov.ID))(t)
		if res.Number != prCov || repo.MergedMethod(prCov) == "" {
			t.Fatalf("expected MergeIssuePullRequest to agree and merge covered PR, got %+v method=%q", res, repo.MergedMethod(prCov))
		}
		e.ok(e.RunnerEnd(ctx, f.ra, rjLead.ID, RunnerEndInput{Attempt: rjLead.Attempt, Outcome: "done"}))

		// 9. Transient 500 on /actions/runs holds PR back without failing the repo read.
		e.sql(`UPDATE git_changes SET state = 'closed' WHERE number IS NOT NULL`)
		isErr, branchErr, headErr, prErr := makePR("Actions 500")
		sErr1 := repo.AddCheckSuite(headErr, "completed", "cancelled")
		repo.AddCheckRun(sErr1, "Guard", "completed", "cancelled", "")
		repo.AddWorkflowRunFor(sErr1, 42, "Guard", "pull_request", branchErr, headErr, "completed", "cancelled")
		sErr2 := repo.AddCheckSuite(headErr, "completed", "success")
		repo.AddCheckRun(sErr2, "Guard", "completed", "success", "")
		repo.AddWorkflowRunFor(sErr2, 42, "Guard", "pull_request", branchErr, headErr, "completed", "success")
		repo.Build(headErr, "SUCCESS")

		baseClient := e.HTTP
		e.HTTP = &http.Client{Transport: failingPathTransport{base: baseClient.Transport, substr: "/actions/runs", status: http.StatusInternalServerError}}
		e.dropGitClient(accountID)
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		if e.load(isErr.ID).StatusID != inProgress || !repo.IsPullDraft(prErr) {
			t.Fatal("transient /actions/runs failure must hold PR back")
		}
		e.HTTP = baseClient
		e.dropGitClient(accountID)

		// 10. Missing actions:read degrades cleanly, records missing permission, and skips /actions/runs afterwards.
		app.SetPermissions(map[string]string{
			"metadata": "read", "contents": "write", "pull_requests": "write", "checks": "read", "statuses": "read", "issues": "read",
		})
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		if e.load(isErr.ID).StatusID != inProgress {
			t.Fatal("missing actions:read must keep canceled suite holding PR back")
		}
		accounts := must(e.GitAccounts(ctx, e.owner, e.ws.ID))(t)
		if !slices.Contains(accounts[0].MissingPermissions, "actions:read") {
			t.Fatalf("expected actions:read recorded in missing permissions, got %+v", accounts[0].MissingPermissions)
		}
		fake.Calls()
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		if got := countActionsRuns(fake.Calls()); got != 0 {
			t.Fatalf("expected 0 /actions/runs calls once actions:read is known missing, got %d", got)
		}
	})
}

type failingPRTransport struct {
	base   http.RoundTripper
	failPR int64
}

func (rt failingPRTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if strings.HasSuffix(req.URL.Path, fmt.Sprintf("/pulls/%d", rt.failPR)) && req.Method == http.MethodGet {
		return &http.Response{
			StatusCode: http.StatusInternalServerError,
			Status:     "500 Internal Server Error",
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       http.NoBody,
			Request:    req,
		}, nil
	}
	return rt.base.RoundTrip(req)
}

func TestRunnerCheckAgentPullsContinuesAfterPRFailure(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		e.HTTP = fake.Client()
		f := e.runnerSetup("Box", worksForOwner)
		e.clock = fake.Now

		repo := fake.NewRepo("nova-works/rocket", true)
		app := fake.NewApp("nova-works")
		instID := app.Install(repo)
		e.connected(app, instID, repo)
		inProgress, review := e.p.status("In Progress"), e.p.status("In Review")

		makePR := func(title string) (IssueDetail, string, int64) {
			is := e.issue(title, IssueInput{AssigneeID: &f.bot.UserID})
			must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{StatusID: &inProgress}))(t)
			rj := f.handoffOne("inst-1")
			repo.Branch(rj.Repo.Branch, "main")
			head := repo.Commit(rj.Repo.Branch, "bot", title)
			pr := must(e.RunnerPullRequest(ctx, f.ra, rj.ID, RunnerPullRequestInput{
				Attempt: rj.Attempt, Branch: rj.Repo.Branch, Head: head, Title: is.Key + " " + title, Body: "",
			}))(t)
			e.ok(e.RunnerEnd(ctx, f.ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: "done"}))
			return is, head, pr.Number
		}

		isFail, headFail, prFail := makePR("Failing PR")
		isOK, headOK, _ := makePR("Healthy PR")
		repo.Build(headFail, "SUCCESS")
		repo.Build(headOK, "SUCCESS")

		base := e.HTTP.Transport
		if base == nil {
			base = http.DefaultTransport
		}
		e.HTTP = &http.Client{Transport: failingPRTransport{base: base, failPR: prFail}}
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))

		if e.load(isFail.ID).StatusID != inProgress {
			t.Fatal("PR whose GET failed should remain In Progress")
		}
		if e.load(isOK.ID).StatusID != review {
			t.Fatal("failing PR must not prevent healthy PR from advancing in the same visit")
		}
	})
}

type failingUsersTransport struct {
	base http.RoundTripper
	fail bool
}

func (rt *failingUsersTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if rt.fail && req.Method == http.MethodGet && strings.HasPrefix(req.URL.Path, "/users/") {
		return &http.Response{
			StatusCode: http.StatusInternalServerError,
			Status:     "500 Internal Server Error",
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       http.NoBody,
			Request:    req,
		}, nil
	}
	return rt.base.RoundTrip(req)
}

func hasUserLookupCall(calls []string) bool {
	return slices.ContainsFunc(calls, func(c string) bool {
		return strings.HasPrefix(c, "GET /users/")
	})
}

func TestGitAppRenamed(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		e.HTTP = fake.Client()
		e.clock = fake.Now
		repo := fake.NewRepo("nova-works/rocket", true)
		app := fake.NewApp("nova-works")
		accountID, _, _ := e.connected(app, app.Install(repo), repo)
		owner := must(must(e.gitApp(ctx, accountID))(t).Installations(ctx))(t)[0].Account.ID
		e.sql(`UPDATE git_accounts SET external_id = ?, bot_user_id = 1 WHERE id = ?`, owner, accountID)

		app.Rename("nova-agents")
		e.ok(e.WatchGitAccounts(ctx))
		var got struct {
			Slug string `db:"app_slug"`
			Bot  *int64 `db:"bot_user_id"`
		}
		e.ok(e.DB.Q().Get(ctx, &got, `SELECT app_slug, bot_user_id FROM git_accounts WHERE id = ?`, accountID))
		if got.Slug != "nova-agents" || got.Bot != nil {
			t.Fatalf("got %+v", got)
		}
		accounts := must(e.GitAccounts(ctx, e.owner, e.p.WorkspaceID))(t)
		if accounts[0].State != "ok" || deref(accounts[0].URL) != github.AppURL("nova-agents") {
			t.Fatalf("got %+v", accounts[0])
		}
	})
}

func TestRunnerBotEmailAndRetry(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		e.HTTP = fake.Client()
		f := e.runnerSetup("Box", worksForOwner)
		e.clock = fake.Now

		repo := fake.NewRepo("nova-works/rocket", true)
		app := fake.NewApp("nova-works")
		instID := app.Install(repo)
		accountID, _, _ := e.connected(app, instID, repo)
		wantEmail := github.BotEmail(app.BotUserID(), app.Slug())

		// Empty git_email and git_name: first handoff looks up <slug>[bot], stores bot_user_id, and returns it.
		must(e.SetAgentSetup(ctx, e.owner, f.bot.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForOwner, MaxMinutes: 60,
			GitName: "", GitEmail: "", Enabled: true,
		}))(t)
		fake.Calls()
		e.issue("First bot job", IssueInput{AssigneeID: &f.bot.UserID})
		rj1 := f.handoffOne("inst-1")
		if rj1.Agent.GitEmail != wantEmail || rj1.Agent.GitName != "" || rj1.Agent.Name != "RunnerBot" {
			t.Fatalf("unexpected first job identity: %+v (want email %q)", rj1.Agent, wantEmail)
		}
		if !hasUserLookupCall(fake.Calls()) {
			t.Fatal("expected GET /users/<slug>[bot] lookup on first handoff")
		}
		var stored *int64
		e.ok(e.DB.Q().Get(ctx, &stored, `SELECT bot_user_id FROM git_accounts WHERE id = ?`, accountID))
		if stored == nil || *stored != app.BotUserID() {
			t.Fatalf("expected stored bot_user_id=%d, got %v", app.BotUserID(), stored)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, rj1.ID, RunnerEndInput{Attempt: rj1.Attempt, Outcome: "done"}))

		// Second handoff reuses the stored bot_user_id without calling GitHub again.
		e.issue("Second bot job", IssueInput{AssigneeID: &f.bot.UserID})
		rj2 := f.handoffOne("inst-1")
		if rj2.Agent.GitEmail != wantEmail {
			t.Fatalf("expected cached bot email %q, got %q", wantEmail, rj2.Agent.GitEmail)
		}
		if calls := fake.Calls(); hasUserLookupCall(calls) {
			t.Fatalf("expected no repeated user lookup, got calls %v", calls)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, rj2.ID, RunnerEndInput{Attempt: rj2.Attempt, Outcome: "done"}))

		// Own git_email always wins and skips lookup even when bot_user_id is cleared.
		e.sql(`UPDATE git_accounts SET bot_user_id = NULL WHERE id = ?`, accountID)
		must(e.SetAgentSetup(ctx, e.owner, f.bot.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForOwner, MaxMinutes: 60,
			GitName: "Custom Name", GitEmail: "own@example.com", Enabled: true,
		}))(t)
		e.issue("Own email job", IssueInput{AssigneeID: &f.bot.UserID})
		rj3 := f.handoffOne("inst-1")
		if rj3.Agent.GitEmail != "own@example.com" || rj3.Agent.GitName != "Custom Name" {
			t.Fatalf("expected own identity to win, got %+v", rj3.Agent)
		}
		if calls := fake.Calls(); hasUserLookupCall(calls) {
			t.Fatalf("expected no user lookup when own email is set, got calls %v", calls)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, rj3.ID, RunnerEndInput{Attempt: rj3.Attempt, Outcome: "done"}))

		// Failed lookup does not stop the job or mark the account broken; it retries after backoff.
		must(e.SetAgentSetup(ctx, e.owner, f.bot.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForOwner, MaxMinutes: 60,
			GitName: "", GitEmail: "", Enabled: true,
		}))(t)
		rt := &failingUsersTransport{base: fake.Client().Transport, fail: true}
		e.HTTP = &http.Client{Transport: rt}
		e.dropGitClient(accountID)
		e.issue("Failed lookup job", IssueInput{AssigneeID: &f.bot.UserID})
		rj4 := f.handoffOne("inst-1")
		if rj4.Agent.GitEmail != "" {
			t.Fatalf("expected empty email after failed lookup, got %q", rj4.Agent.GitEmail)
		}
		var state string
		e.ok(e.DB.Q().Get(ctx, &state, `SELECT state FROM git_accounts WHERE id = ?`, accountID))
		if state != "ok" {
			t.Fatalf("expected account state to stay ok after lookup failure, got %q", state)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, rj4.ID, RunnerEndInput{Attempt: rj4.Attempt, Outcome: "done"}))

		// Retry happens after cooldown once GitHub answers again.
		rt.fail = false
		fake.Calls()
		e.issue("Within backoff job", IssueInput{AssigneeID: &f.bot.UserID})
		rj5 := f.handoffOne("inst-1")
		if rj5.Agent.GitEmail != "" || hasUserLookupCall(fake.Calls()) {
			t.Fatalf("expected backoff to skip lookup, got email=%q", rj5.Agent.GitEmail)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, rj5.ID, RunnerEndInput{Attempt: rj5.Attempt, Outcome: "done"}))

		fake.Pass(botLookupRetry)
		e.issue("After backoff job", IssueInput{AssigneeID: &f.bot.UserID})
		rj6 := f.handoffOne("inst-1")
		if rj6.Agent.GitEmail != wantEmail {
			t.Fatalf("expected bot email after retry, got %q (want %q)", rj6.Agent.GitEmail, wantEmail)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, rj6.ID, RunnerEndInput{Attempt: rj6.Attempt, Outcome: "done"}))

		// Token account keeps empty email and makes no user lookup.
		tokAcc := store.NewID()
		now := fake.Now().UnixMilli()
		e.sql(`INSERT INTO git_accounts (id, workspace_id, kind, external_id, name, secret, state_at, created_at)
			VALUES (?, ?, 'token', 99, 'tok-owner', ?, ?, ?)`,
			tokAcc, e.ws.ID, e.sealGitKey(tokAcc, "github_pat_test"), now, now)
		e.sql(`UPDATE git_repos SET account_id = ? WHERE external_id = ?`, tokAcc, repo.ID())
		e.sql(`DELETE FROM git_accounts WHERE id = ?`, accountID)
		fake.Calls()
		e.issue("Token repo job", IssueInput{AssigneeID: &f.bot.UserID})
		rj7 := f.handoffOne("inst-1")
		if rj7.Agent.GitEmail != "" || hasUserLookupCall(fake.Calls()) {
			t.Fatalf("expected empty email and no lookup for token account, got %q", rj7.Agent.GitEmail)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, rj7.ID, RunnerEndInput{Attempt: rj7.Attempt, Outcome: "done"}))

		// Project without repository keeps empty email.
		e.sql(`DELETE FROM project_repos WHERE project_id = ?`, e.p.ID)
		e.issue("No repo job", IssueInput{AssigneeID: &f.bot.UserID})
		rj8 := f.handoffOne("inst-1")
		if rj8.Agent.GitEmail != "" {
			t.Fatalf("expected empty email without repository, got %q", rj8.Agent.GitEmail)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, rj8.ID, RunnerEndInput{Attempt: rj8.Attempt, Outcome: "done"}))
	})
}

func TestProjectAgentsCoauthorPermissionsAndHandoff(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("Box", worksForOwner)
		mia := e.join("Mia Member", "member")
		ownerKey := e.key(e.owner, "", []string{ScopeRead, ScopeWrite})

		// Default is false.
		pd := must(e.Project(ctx, e.owner, e.p.ID))(t)
		if pd.AgentsCoauthor {
			t.Fatal("expected agents_coauthor default false")
		}
		e.issue("Coauthor off job", IssueInput{AssigneeID: &f.bot.UserID})
		rjOff := f.handoffOne("inst-1")
		if rjOff.Project.Coauthor {
			t.Fatal("expected job project.coauthor false when setting is off")
		}
		agentKey := must(f.KeyActor(ctx, rjOff.Key, "mcp", ""))(t)

		// Non-manager, agent key, and user API key may not change agents_coauthor.
		e.refused(skip(e.UpdateProject(ctx, mia, e.p.ID, ProjectInput{AgentsCoauthor: ptr(true)})), "forbidden")
		e.refused(skip(e.UpdateProject(ctx, agentKey, e.p.ID, ProjectInput{AgentsCoauthor: ptr(true)})), "forbidden")
		e.refused(skip(e.UpdateProject(ctx, ownerKey, e.p.ID, ProjectInput{AgentsCoauthor: ptr(true)})), "session_required")
		e.refused(skip(e.CreateProject(ctx, ownerKey, e.ws.ID, ProjectInput{Name: ptr("Denied"), Key: ptr("DNY"), AgentsCoauthor: ptr(true)})), "session_required")
		e.ok(e.RunnerEnd(ctx, f.ra, rjOff.ID, RunnerEndInput{Attempt: rjOff.Attempt, Outcome: "done"}))

		// Signed-in manager can turn it on; copy_from preserves it; handoff carries it.
		updated := must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsCoauthor: ptr(true)}))(t)
		if !updated.AgentsCoauthor {
			t.Fatal("expected agents_coauthor true after manager update")
		}
		var auditCount int
		e.ok(e.DB.Q().Get(ctx, &auditCount, `SELECT COUNT(*) FROM events WHERE project_id = ? AND field = 'agents_coauthor' AND new_value = 'true'`, e.p.ID))
		if auditCount != 1 {
			t.Fatalf("expected 1 agents_coauthor event, got %d", auditCount)
		}
		copied := must(e.CreateProjectFrom(ctx, e.owner, e.ws.ID, NewProjectInput{
			ProjectInput: ProjectInput{Name: ptr("Copied"), Key: ptr("CPY")},
			CopyFrom:     e.p.ID,
		}))(t)
		if !copied.AgentsCoauthor {
			t.Fatal("expected copy_from to preserve agents_coauthor")
		}

		e.issue("Coauthor on job", IssueInput{AssigneeID: &f.bot.UserID})
		rjOn := f.handoffOne("inst-1")
		if !rjOn.Project.Coauthor {
			t.Fatal("expected job project.coauthor true when setting is on")
		}
	})
}

func TestRunnerPullRequestTextUpdateWaitingAndPaths(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		e.HTTP = fake.Client()
		f := e.runnerSetup("Box", worksForOwner)
		e.clock = fake.Now

		repo := fake.NewRepo("nova-works/rocket", true)
		app := fake.NewApp("nova-works")
		instID := app.Install(repo)
		_, repoID, _ := e.connected(app, instID, repo)

		// Internal issue description and prompt instructions.
		is := e.issue("Fix widget", IssueInput{
			AssigneeID:  &f.bot.UserID,
			Description: ptr("Fixes rendering in file:///data/runner/work/NOVA-1-0123456789ab/web/widget.tsx.\n\n" + strings.Repeat("Detail sentence. ", 60)),
		})
		rj := f.handoffOne("inst-1")
		if rj.Issue.Outside {
			t.Fatal("expected internal issue outside=false")
		}
		if strings.Contains(rj.Issue.Description, "file://") || strings.Contains(rj.Issue.Description, "/data/runner/") {
			t.Fatalf("expected runner path stripped from job issue description, got %q", rj.Issue.Description)
		}
		if len([]rune(rj.Issue.Description)) > 610 {
			t.Fatalf("expected shortened job issue description, got %d runes", len([]rune(rj.Issue.Description)))
		}
		for _, want := range []string{"PR-Title:", "PR-Body:", "End-PR"} {
			if !strings.Contains(rj.Prompt, want) {
				t.Fatalf("expected prompt to contain %q:\n%s", want, rj.Prompt)
			}
		}

		// Create PR via RunnerPullRequest: rewrites runner paths and appends Refs <KEY>.
		repo.Branch(rj.Repo.Branch, "main")
		head1 := repo.Commit(rj.Repo.Branch, "bot", "Initial widget fix")
		explicitTrue := true
		explicitFalse := false
		pr := must(e.RunnerPullRequest(ctx, f.ra, rj.ID, RunnerPullRequestInput{
			Attempt:  rj.Attempt,
			Branch:   rj.Repo.Branch,
			Head:     head1,
			Title:    "fix(ui): repair [widget.tsx](file:///data/runner/work/NOVA-1-0123456789ab/web/widget.tsx)",
			Body:     "Updated file:///data/runner/work/NOVA-1-0123456789ab/web/widget.tsx#L12.",
			Explicit: &explicitTrue,
		}))(t)
		if got := repo.PullTitle(pr.Number); got != "fix(ui): repair web/widget.tsx" {
			t.Fatalf("unexpected PR title: %q", got)
		}
		wantBody := "Updated web/widget.tsx:12."
		if got := repo.PullBody(pr.Number); got != wantBody {
			t.Fatalf("unexpected PR body:\ngot:  %q\nwant: %q", got, wantBody)
		}

		// Explicit=false must not overwrite an existing Kura-opened PR.
		must(e.RunnerPullRequest(ctx, f.ra, rj.ID, RunnerPullRequestInput{
			Attempt:  rj.Attempt,
			Branch:   rj.Repo.Branch,
			Head:     head1,
			Title:    "Fallback title",
			Body:     "Fallback body",
			Explicit: &explicitFalse,
		}))(t)
		if repo.PullTitle(pr.Number) != "fix(ui): repair web/widget.tsx" || repo.PullBody(pr.Number) != wantBody {
			t.Fatalf("explicit=false overwrote existing PR: title=%q body=%q", repo.PullTitle(pr.Number), repo.PullBody(pr.Number))
		}

		// Explicit=true updates untouched title and body on GitHub.
		must(e.RunnerPullRequest(ctx, f.ra, rj.ID, RunnerPullRequestInput{
			Attempt:  rj.Attempt,
			Branch:   rj.Repo.Branch,
			Head:     head1,
			Title:    "fix(ui): repair widget layout",
			Body:     "Repaired widget alignment.\n\nFixes " + is.Key,
			Explicit: &explicitTrue,
		}))(t)
		if got := repo.PullTitle(pr.Number); got != "fix(ui): repair widget layout" {
			t.Fatalf("expected updated PR title, got %q", got)
		}
		if got := repo.PullBody(pr.Number); got != "Repaired widget alignment.\n\nFixes "+is.Key {
			t.Fatalf("expected updated PR body without duplicate Refs, got %q", got)
		}

		// Human edits only the body: next explicit update edits title but keeps the human body.
		repo.EditPull(pr.Number, repo.PullTitle(pr.Number), "Human-edited PR body.", repo.IsPullDraft(pr.Number))
		must(e.RunnerPullRequest(ctx, f.ra, rj.ID, RunnerPullRequestInput{
			Attempt:  rj.Attempt,
			Branch:   rj.Repo.Branch,
			Head:     head1,
			Title:    "fix(ui): tighten widget layout",
			Body:     "Agent overwrite attempt",
			Explicit: &explicitTrue,
		}))(t)
		if got := repo.PullTitle(pr.Number); got != "fix(ui): tighten widget layout" {
			t.Fatalf("expected untouched title updated, got %q", got)
		}
		if got := repo.PullBody(pr.Number); got != "Human-edited PR body." {
			t.Fatalf("human-edited body was overwritten: %q", got)
		}

		// Legacy PR with empty hashes is never overwritten.
		e.sql(`UPDATE agent_pulls SET kura_title_hash = '', kura_body_hash = '' WHERE repo_id = ? AND pr_number = ?`, repoID, pr.Number)
		must(e.RunnerPullRequest(ctx, f.ra, rj.ID, RunnerPullRequestInput{
			Attempt:  rj.Attempt,
			Branch:   rj.Repo.Branch,
			Head:     head1,
			Title:    "Should not overwrite legacy",
			Body:     "Should not overwrite legacy",
			Explicit: &explicitTrue,
		}))(t)
		if got := repo.PullTitle(pr.Number); got != "fix(ui): tighten widget layout" {
			t.Fatalf("legacy PR title overwritten: %q", got)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: "done"}))

		// Open question: draft PR says answer is pending and stays draft even when CI is green.
		isQ := e.issue("Needs answer", IssueInput{AssigneeID: &f.bot.UserID})
		rjQ := f.handoffOne("inst-1")
		jobKeyQ := must(f.KeyActor(ctx, rjQ.Key, "mcp", ""))(t)
		q := must(e.AskQuestion(ctx, jobKeyQ, isQ.ID, QuestionInput{
			Body:    "Check file:///data/runner/work/NOVA-2-0123456789ab/a.go?",
			Options: []string{"Yes", "No"},
		}))(t)
		if strings.Contains(q.Body, "file://") || strings.Contains(q.Body, "/data/runner/") {
			t.Fatalf("expected runner path stripped from question body, got %q", q.Body)
		}
		repo.Branch(rjQ.Repo.Branch, "main")
		headQ := repo.Commit(rjQ.Repo.Branch, "bot", "WIP")
		prQ := must(e.RunnerPullRequest(ctx, f.ra, rjQ.ID, RunnerPullRequestInput{
			Attempt:  rjQ.Attempt,
			Branch:   rjQ.Repo.Branch,
			Head:     headQ,
			Title:    "fix: wip",
			Body:     "Internal question text must not leak.",
			Explicit: &explicitTrue,
		}))(t)
		if !repo.IsPullDraft(prQ.Number) {
			t.Fatal("expected PR created while waiting for answer to stay draft")
		}
		if got := repo.PullBody(prQ.Number); got != "Waiting for an answer before this pull request is finished." {
			t.Fatalf("unexpected waiting draft body: %q", got)
		}
		sQ := repo.AddCheckSuite(headQ, "completed", "success")
		repo.AddCheckRun(sQ, "ci", "completed", "success", "")
		repo.Build(headQ, "SUCCESS")
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		if !repo.IsPullDraft(prQ.Number) {
			t.Fatal("draft PR must not be promoted while question is open")
		}

		// After answering, updating explicit text replaces waiting draft and green CI promotes it.
		must(e.AnswerQuestion(ctx, e.owner, q.ID, "Yes"))(t)
		polledQ := f.poll("inst-1", []RunnerRunningRef{{Job: rjQ.ID, Attempt: rjQ.Attempt}}, 0)
		for _, ji := range polledQ.Inputs {
			if ji.Job == rjQ.ID && len(ji.Items) > 0 {
				var ids []string
				for _, it := range ji.Items {
					ids = append(ids, it.ID)
				}
				e.ok(e.RunnerInputs(ctx, f.ra, rjQ.ID, RunnerInputsAck{Attempt: &rjQ.Attempt, Delivered: ids}))
			}
		}
		// Without a text of the agent the sentence about waiting still has to go.
		must(e.RunnerPullRequest(ctx, f.ra, rjQ.ID, RunnerPullRequestInput{
			Attempt: rjQ.Attempt,
			Branch:  rjQ.Repo.Branch,
			Head:    headQ,
			Title:   "fix: wip",
			Body:    "Short text from the issue.",
		}))(t)
		if got := repo.PullBody(prQ.Number); got != "Short text from the issue." {
			t.Fatalf("waiting text stayed after the answer: %q", got)
		}
		must(e.RunnerPullRequest(ctx, f.ra, rjQ.ID, RunnerPullRequestInput{
			Attempt:  rjQ.Attempt,
			Branch:   rjQ.Repo.Branch,
			Head:     headQ,
			Title:    "fix: wip",
			Body:     "Finished after answer.",
			Explicit: &explicitTrue,
		}))(t)
		if got := repo.PullBody(prQ.Number); got != "Finished after answer." {
			t.Fatalf("expected waiting draft updated after answer, got %q", got)
		}
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		if repo.IsPullDraft(prQ.Number) {
			t.Fatal("expected draft PR promoted once question answered and CI green")
		}

		// Repo refusing drafts refuses creating a PR while a question is open.
		repo.SetNoDrafts(true)
		e.ok(e.RunnerEnd(ctx, f.ra, rjQ.ID, RunnerEndInput{Attempt: rjQ.Attempt, Outcome: "done"}))
		isNoDraft := e.issue("No drafts open question", IssueInput{AssigneeID: &f.bot.UserID})
		rjND := f.handoffOne("inst-1")
		jobKeyND := must(f.KeyActor(ctx, rjND.Key, "mcp", ""))(t)
		must(e.AskQuestion(ctx, jobKeyND, isNoDraft.ID, QuestionInput{Body: "Which API?", Options: []string{"REST", "GraphQL"}}))(t)
		repo.Branch(rjND.Repo.Branch, "main")
		headND := repo.Commit(rjND.Repo.Branch, "bot", "WIP")
		e.refused(skip(e.RunnerPullRequest(ctx, f.ra, rjND.ID, RunnerPullRequestInput{
			Attempt: rjND.Attempt, Branch: rjND.Repo.Branch, Head: headND, Title: "fix: wip", Body: "body",
		})), "wrong_state")

		// Agent comments & handovers strip runner paths; human comments stay intact.
		cmAgent := must(e.AddComment(ctx, jobKeyND, isNoDraft.ID, "", "Look at [a.go](file:///data/runner/work/NOVA-3-0123456789ab/internal/a.go#L5).", ""))(t)
		if cmAgent.Body != "Look at internal/a.go:5." {
			t.Fatalf("expected agent comment stripped, got %q", cmAgent.Body)
		}
		cmUpd := must(e.UpdateComment(ctx, jobKeyND, cmAgent.ID, CommentInput{Body: ptr("Edited /data/runner/work/NOVA-3-0123456789ab/internal/b.go")}))(t)
		if cmUpd.Body != "Edited internal/b.go" {
			t.Fatalf("expected updated agent comment stripped, got %q", cmUpd.Body)
		}
		must(e.UpdateIssue(ctx, jobKeyND, isNoDraft.ID, IssueInput{Handover: &HandoverInput{Done: "Changed file:///data/runner/work/NOVA-3-0123456789ab/internal/c.go"}}))(t)
		if ho := e.load(isNoDraft.ID).Handover; ho == nil || ho.Done != "Changed internal/c.go" {
			t.Fatalf("expected handover path stripped, got %+v", ho)
		}
		humanRaw := "Bug shows `file:///data/runner/work/NOVA-3-0123456789ab/internal/a.go`."
		cmHuman := must(e.AddComment(ctx, e.owner, isNoDraft.ID, "", humanRaw, ""))(t)
		if cmHuman.Body != humanRaw {
			t.Fatalf("expected human comment untouched, got %q", cmHuman.Body)
		}
		polledND := f.poll("inst-1", []RunnerRunningRef{{Job: rjND.ID, Attempt: rjND.Attempt}}, 0)
		for _, ji := range polledND.Inputs {
			if ji.Job == rjND.ID && len(ji.Items) > 0 {
				var ids []string
				for _, it := range ji.Items {
					ids = append(ids, it.ID)
				}
				e.ok(e.RunnerInputs(ctx, f.ra, rjND.ID, RunnerInputsAck{Attempt: &rjND.Attempt, Delivered: ids}))
			}
		}
		e.ok(e.RunnerEnd(ctx, f.ra, rjND.ID, RunnerEndInput{Attempt: rjND.Attempt, Outcome: "done"}))

		// Outside issue fallback description is cleaned and marked Outside=true.
		isOut := e.issue("Outside bug", IssueInput{
			AssigneeID:  &f.bot.UserID,
			Description: ptr("<!-- hi --><b>Boom</b> ![p](https://evil.test/p.png) @bob https://spam.test file:///data/runner/work/NOVA-4-0123456789ab/x.go"),
		})
		e.sql(`UPDATE issues SET outside = TRUE WHERE id = ?`, isOut.ID)
		rjOut := f.handoffOne("inst-1")
		if rjOut.Issue.ID != isOut.ID {
			t.Fatalf("expected outside issue %s, got %s", isOut.ID, rjOut.Issue.ID)
		}
		if !rjOut.Issue.Outside {
			t.Fatal("expected outside issue Outside=true")
		}
		for _, bad := range []string{"<!--", "<b>", "https://evil.test", "https://spam.test", "@bob", "file://", "/data/runner/"} {
			if strings.Contains(rjOut.Issue.Description, bad) {
				t.Fatalf("outside job description leaked %q: %q", bad, rjOut.Issue.Description)
			}
		}
	})
}

func TestFallbackPRDescriptionNotifiesNobody(t *testing.T) {
	for _, outside := range []bool{false, true} {
		if got := fallbackPRDescription("Asked by @ada, mail a@b.test", outside); got != "Asked by ada, mail a@b.test" {
			t.Errorf("outside %v: got %q", outside, got)
		}
	}
}

func TestSameMergeFiles(t *testing.T) {
	base := github.CommitFile{
		SHA: "blob1", Filename: "a.go", Status: "modified",
		Additions: 1, Deletions: 1, Changes: 2,
		Patch: "@@ -10,3 +10,3 @@ func run()\n ctx\n-old\n+new",
	}
	shifted := base
	shifted.SHA = "blob2"
	shifted.Patch = "@@ -22,3 +25,3 @@ func run()\n ctx\n-old\n+new"
	conflict := base
	conflict.SHA = "blob3"
	conflict.Patch = "@@ -10,3 +10,3 @@ func run()\n ctx\n-ours\n+new"
	resolvedToBase := base
	resolvedToBase.Patch = "@@ -10,3 +10,3 @@ func run()\n ctx\n-branch\n+new"
	binary := github.CommitFile{SHA: "bin1", Filename: "img.png", Status: "added", Additions: 0, Deletions: 0, Changes: 0}
	binaryChanged := binary
	binaryChanged.SHA = "bin2"
	renamed := github.CommitFile{SHA: "ren1", Filename: "new.go", PreviousFilename: "old.go", Status: "renamed"}
	renamedDiff := renamed
	renamedDiff.PreviousFilename = "other.go"
	extra := github.CommitFile{SHA: "x1", Filename: "extra.go", Status: "added", Additions: 1, Changes: 1}
	tooMany := make([]github.CommitFile, maxCompareFiles)
	for i := range tooMany {
		tooMany[i] = github.CommitFile{SHA: fmt.Sprintf("s%d", i), Filename: fmt.Sprintf("f%d.go", i), Status: "added"}
	}
	for _, x := range []struct {
		name  string
		merge []github.CommitFile
		base  []github.CommitFile
		want  bool
	}{
		{"empty", []github.CommitFile{}, []github.CommitFile{}, true},
		{"matching disjoint", []github.CommitFile{base}, []github.CommitFile{base}, true},
		{"shifted hunk headers", []github.CommitFile{shifted}, []github.CommitFile{base}, true},
		{"conflict resolution patch", []github.CommitFile{conflict}, []github.CommitFile{base}, false},
		{"conflict resolved to base with same sha", []github.CommitFile{resolvedToBase}, []github.CommitFile{base}, false},
		{"dropped base change", []github.CommitFile{}, []github.CommitFile{base}, false},
		{"extra file in merge", []github.CommitFile{base, extra}, []github.CommitFile{base}, false},
		{"binary same sha", []github.CommitFile{binary}, []github.CommitFile{binary}, false},
		{"binary diff sha", []github.CommitFile{binaryChanged}, []github.CommitFile{binary}, false},
		{"rename prev mismatch", []github.CommitFile{renamedDiff}, []github.CommitFile{renamed}, false},
		{"duplicate filename in merge", []github.CommitFile{base, base}, []github.CommitFile{base, extra}, false},
		{"nil merge files", nil, []github.CommitFile{}, false},
		{"nil base files", []github.CommitFile{}, nil, false},
		{"truncated files", tooMany, tooMany, false},
	} {
		if got := sameMergeFiles(x.merge, x.base); got != x.want {
			t.Errorf("%s: got %v, want %v", x.name, got, x.want)
		}
	}
}

type failPathTransport struct {
	base   http.RoundTripper
	sub    string
	suffix bool
	status int
}

func (rt failPathTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	match := strings.Contains(req.URL.Path, rt.sub)
	if rt.suffix {
		match = strings.HasSuffix(req.URL.Path, rt.sub)
	}
	if match && req.Method == http.MethodGet {
		return &http.Response{
			StatusCode: rt.status,
			Status:     fmt.Sprintf("%d Error", rt.status),
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       http.NoBody,
			Request:    req,
		}, nil
	}
	return rt.base.RoundTrip(req)
}

func TestGreenCIAfterChangesRequiresNewWork(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		e.HTTP = fake.Client()
		f := e.runnerSetup("Box", worksForOwner)
		e.clock = fake.Now
		reviewer := e.runnerAgent(e.owner, "ReviewerBot")
		must(e.SetAgentSetup(ctx, e.owner, reviewer.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForOwner, MaxMinutes: 60, Enabled: true,
		}))(t)
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{
			AgentsReviewerID: &reviewer.UserID, AgentsReviewRounds: ptr(int64(3)), AgentsFollow: ptr(followNever),
		}))(t)

		repo := fake.NewRepo("nova-works/rocket", true)
		app := fake.NewApp("nova-works")
		instID := app.Install(repo)
		accID, repoID, _ := e.connected(app, instID, repo)
		inProgress, review := e.p.status("In Progress"), e.p.status("In Review")

		passCI := func(sha string) {
			t.Helper()
			s := repo.AddCheckSuite(sha, "completed", "success")
			repo.AddCheckRun(s, "ci", "completed", "success", "")
			repo.Build(sha, "SUCCESS")
			e.sql(`UPDATE git_repos SET next_read_at = 0`)
			e.ok(e.ReadGitRepos(ctx))
		}
		recordPush := func(isID string, prNum int64, sha string, jobID *string) {
			t.Helper()
			e.sql(`INSERT INTO agent_job_pushes (issue_id, repo_id, pr_number, head_sha, agent_id, job_id, created_at)
				VALUES (?, ?, ?, ?, ?, ?, ?)`, isID, repoID, prNum, sha, f.bot.UserID, jobID, fake.Now().UnixMilli())
		}
		openWithChanges := func(title string) (IssueDetail, int64, string, string) {
			t.Helper()
			is := e.issue(title, IssueInput{AssigneeID: &f.bot.UserID})
			rj := f.handoffOne("inst-1")
			repo.Branch(rj.Repo.Branch, "main")
			head1 := repo.CommitWithFiles(rj.Repo.Branch, "bot", title, github.CommitFile{SHA: "w1", Filename: "work.go", Status: "modified", Additions: 1, Changes: 1, Patch: "@@ -1 +1 @@\n-a\n+b"})
			pr := must(e.RunnerPullRequest(ctx, f.ra, rj.ID, RunnerPullRequestInput{
				Attempt: rj.Attempt, Branch: rj.Repo.Branch, Head: head1, Title: is.Key + " " + title, Body: "",
			}))(t)
			e.ok(e.RunnerEnd(ctx, f.ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: "done"}))
			passCI(head1)
			if e.load(is.ID).StatusID != review {
				t.Fatalf("%s: expected move to review on initial green CI", title)
			}
			revJob := f.handoffOne("inst-1")
			revKey := ""
			e.ok(e.DB.Q().Get(ctx, &revKey, `SELECT key_id FROM agent_jobs WHERE id = ?`, revJob.ID))
			revActor := Actor{UserID: reviewer.UserID, Kind: "agent", KeyID: revKey, JobID: revJob.ID, Via: "mcp", Scopes: []string{ScopeRead, ScopeWrite}}
			must(e.ReviewIssue(ctx, revActor, is.ID, ReviewInput{
				Verdict:  "changes",
				Findings: []ReviewFinding{{Where: "work.go:1", Problem: "fix it"}},
			}))(t)
			e.ok(e.RunnerEnd(ctx, f.ra, revJob.ID, RunnerEndInput{Attempt: revJob.Attempt, Outcome: "done"}))
			// Finish the woke review_changes job so subsequent polls only show new review jobs.
			fixJob := f.handoffOne("inst-1")
			e.ok(e.RunnerEnd(ctx, f.ra, fixJob.ID, RunnerEndInput{Attempt: fixJob.Attempt, Outcome: "done"}))
			return is, pr.Number, rj.Repo.Branch, head1
		}
		reviewJobCount := func(isID string) int {
			return e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND reason = 'review'`, isID)
		}

		// Main scenario: same commit, clean base merge, clean runner follow merge, then one real commit.
		is, prNum, branch, h1 := openWithChanges("Main flow")
		if e.load(is.ID).StatusID != inProgress || reviewJobCount(is.ID) != 1 {
			t.Fatalf("expected In Progress and 1 review job after changes")
		}
		// 1. Same commit with green CI (even without agent_pr_events row): no review, no round counted.
		e.sql(`DELETE FROM agent_pr_events WHERE issue_id = ? AND kind = 'review'`, is.ID)
		passCI(h1)
		if e.load(is.ID).StatusID != inProgress || reviewJobCount(is.ID) != 1 || e.count(`SELECT COUNT(*) FROM issue_reviews WHERE issue_id = ?`, is.ID) != 1 {
			t.Fatalf("same commit after changes must not reopen review")
		}
		// 2. Clean manual merge of main: no review, no round counted.
		mainFile := github.CommitFile{SHA: "m1", Filename: "main.go", Status: "modified", Additions: 1, Changes: 1, Patch: "@@ -1 +1 @@\n-x\n+y"}
		repo.CommitWithFiles("main", "alice", "Advance main", mainFile)
		m1 := repo.MergeBranch(branch, "main", "bot", "Merge main")
		repo.SetPullHead(prNum, m1)
		recordPush(is.ID, prNum, m1, nil)
		passCI(m1)
		if e.load(is.ID).StatusID != inProgress || reviewJobCount(is.ID) != 1 || e.count(`SELECT COUNT(*) FROM issue_reviews WHERE issue_id = ?`, is.ID) != 1 {
			t.Fatalf("clean base merge after changes must not reopen review")
		}
		// 3. Clean runner follow merge (issue.pull_followed event): no review, no round counted.
		repo.CommitWithFiles("main", "alice", "Advance main again", github.CommitFile{SHA: "m2", Filename: "other.go", Status: "added", Additions: 1, Changes: 1})
		mFollow := repo.MergeBranch(branch, "main", "bot", "Merge main")
		repo.SetPullHead(prNum, mFollow)
		recordPush(is.ID, prNum, mFollow, nil)
		e.sql(`INSERT INTO events (id, workspace_id, project_id, issue_id, via, kind, field, old_value, new_value, created_at)
			VALUES (?, ?, ?, ?, 'system', 'issue.pull_followed', 'head', ?, ?, ?)`, store.NewID(), e.ws.ID, e.p.ID, is.ID, m1, mFollow, fake.Now().UnixMilli())
		passCI(mFollow)
		if e.load(is.ID).StatusID != inProgress || reviewJobCount(is.ID) != 1 || e.count(`SELECT COUNT(*) FROM issue_reviews WHERE issue_id = ?`, is.ID) != 1 {
			t.Fatalf("clean follow merge after changes must not reopen review")
		}
		// 4. One new commit of work opens ONE review.
		h2 := repo.CommitWithFiles(branch, "bot", "Real fix", github.CommitFile{SHA: "w2", Filename: "work.go", Status: "modified", Additions: 1, Deletions: 1, Changes: 2, Patch: "@@ -1 +1 @@\n-b\n+c"})
		repo.SetPullHead(prNum, h2)
		recordPush(is.ID, prNum, h2, nil)
		passCI(h2)
		if e.load(is.ID).StatusID != review || reviewJobCount(is.ID) != 2 {
			t.Fatalf("one new commit after changes must open one review, status=%s jobs=%d", e.load(is.ID).StatusID, reviewJobCount(is.ID))
		}
		rj2 := f.handoffOne("inst-1")
		e.ok(e.RunnerEnd(ctx, f.ra, rj2.ID, RunnerEndInput{Attempt: rj2.Attempt, Outcome: "done"}))

		// Conflict-resolved merge counts as new work.
		isConf, prConf, brConf, _ := openWithChanges("Conflict merge")
		repo.CommitWithFiles("main", "alice", "Base edit", mainFile)
		resolved := mainFile
		resolved.SHA = "resolved-sha"
		resolved.Patch = "@@ -1 +1 @@\n-ours\n+combined"
		mConf := repo.MergeBranch(brConf, "main", "bot", "Merge main with conflict resolution", resolved)
		repo.SetPullHead(prConf, mConf)
		recordPush(isConf.ID, prConf, mConf, nil)
		passCI(mConf)
		if e.load(isConf.ID).StatusID != review || reviewJobCount(isConf.ID) != 2 {
			t.Fatalf("conflict-resolved merge must open review")
		}
		rjConf := f.handoffOne("inst-1")
		e.ok(e.RunnerEnd(ctx, f.ra, rjConf.ID, RunnerEndInput{Attempt: rjConf.Attempt, Outcome: "done"}))

		// Conflict resolved to base version (same blob SHA and counts, different removed line) counts as new work.
		isToBase, prToBase, brToBase, _ := openWithChanges("Conflict resolved to base")
		repo.CommitWithFiles("main", "alice", "Base edit same blob", mainFile)
		toBase := mainFile
		toBase.Patch = "@@ -1 +1 @@\n-b\n+y"
		mToBase := repo.MergeBranch(brToBase, "main", "bot", "Merge main taking base", toBase)
		repo.SetPullHead(prToBase, mToBase)
		recordPush(isToBase.ID, prToBase, mToBase, nil)
		passCI(mToBase)
		if e.load(isToBase.ID).StatusID != review || reviewJobCount(isToBase.ID) != 2 {
			t.Fatalf("conflict resolved to base version must open review")
		}
		rjToBase := f.handoffOne("inst-1")
		e.ok(e.RunnerEnd(ctx, f.ra, rjToBase.ID, RunnerEndInput{Attempt: rjToBase.Attempt, Outcome: "done"}))

		// Merge of a non-base branch counts as new work.
		isSide, prSide, brSide, _ := openWithChanges("Side branch merge")
		repo.Branch("side", "main")
		repo.CommitWithFiles("side", "alice", "Side change", github.CommitFile{SHA: "sd1", Filename: "side.go", Status: "added", Additions: 1, Changes: 1})
		mSide := repo.MergeBranch(brSide, "side", "bot", "Merge side")
		repo.SetPullHead(prSide, mSide)
		recordPush(isSide.ID, prSide, mSide, nil)
		passCI(mSide)
		if e.load(isSide.ID).StatusID != review || reviewJobCount(isSide.ID) != 2 {
			t.Fatalf("merge of non-base branch must open review")
		}
		rjSide := f.handoffOne("inst-1")
		e.ok(e.RunnerEnd(ctx, f.ra, rjSide.ID, RunnerEndInput{Attempt: rjSide.Attempt, Outcome: "done"}))

		// Octopus merge (3 parents) counts as new work.
		isOct, prOct, brOct, hOct := openWithChanges("Octopus merge")
		mainOct := repo.Commit("main", "alice", "Oct base")
		repo.Branch("side2", "main")
		sideOct := repo.Commit("side2", "alice", "Oct side")
		mOct := repo.MultiParentCommit(brOct, "bot", "Octopus", hOct, mainOct, sideOct)
		repo.SetPullHead(prOct, mOct)
		recordPush(isOct.ID, prOct, mOct, nil)
		passCI(mOct)
		if e.load(isOct.ID).StatusID != review || reviewJobCount(isOct.ID) != 2 {
			t.Fatalf("octopus merge must open review")
		}
		rjOct := f.handoffOne("inst-1")
		e.ok(e.RunnerEnd(ctx, f.ra, rjOct.ID, RunnerEndInput{Attempt: rjOct.Attempt, Outcome: "done"}))

		// Too many merges (> maxMergeOnlyCommits) counts as new work.
		isMany, prMany, brMany, _ := openWithChanges("Too many merges")
		var lastMany string
		for i := 0; i <= maxMergeOnlyCommits; i++ {
			repo.Commit("main", "alice", fmt.Sprintf("Main %d", i))
			lastMany = repo.MergeBranch(brMany, "main", "bot", fmt.Sprintf("Merge %d", i))
		}
		repo.SetPullHead(prMany, lastMany)
		recordPush(isMany.ID, prMany, lastMany, nil)
		passCI(lastMany)
		if e.load(isMany.ID).StatusID != review || reviewJobCount(isMany.ID) != 2 {
			t.Fatalf("more than %d merges must be treated as new work", maxMergeOnlyCommits)
		}
		rjMany := f.handoffOne("inst-1")
		e.ok(e.RunnerEnd(ctx, f.ra, rjMany.ID, RunnerEndInput{Attempt: rjMany.Attempt, Outcome: "done"}))

		// Work commit followed by clean base merge opens review.
		isWM, prWM, brWM, _ := openWithChanges("Work then merge")
		repo.CommitWithFiles(brWM, "bot", "Fix before merge", github.CommitFile{SHA: "w3", Filename: "work.go", Status: "modified", Additions: 1, Changes: 1})
		repo.Commit("main", "alice", "Main move")
		mWM := repo.MergeBranch(brWM, "main", "bot", "Merge main")
		repo.SetPullHead(prWM, mWM)
		recordPush(isWM.ID, prWM, mWM, nil)
		passCI(mWM)
		if e.load(isWM.ID).StatusID != review || reviewJobCount(isWM.ID) != 2 {
			t.Fatalf("work commit followed by base merge must open review")
		}
		rjWM := f.handoffOne("inst-1")
		e.ok(e.RunnerEnd(ctx, f.ra, rjWM.ID, RunnerEndInput{Attempt: rjWM.Attempt, Outcome: "done"}))

		// GitHub error (500 on /commits/) and gone old head (404 on /compare/) both count as new work.
		for _, tc := range []struct {
			name   string
			sub    string
			status int
		}{
			{"github 500 on commit", "/commits/", http.StatusInternalServerError},
			{"github 404 on compare", "/compare/", http.StatusNotFound},
		} {
			isErr, prErr, brErr, _ := openWithChanges(tc.name)
			repo.Commit("main", "alice", "Move for "+tc.name)
			mErr := repo.MergeBranch(brErr, "main", "bot", "Merge main")
			repo.SetPullHead(prErr, mErr)
			recordPush(isErr.ID, prErr, mErr, nil)
			baseClient := fake.Client()
			// Only fail /commits/{mErr} or /compare/ so Pull and CheckSuites still succeed.
			sub := tc.sub
			suffix := false
			if sub == "/commits/" {
				sub = "/commits/" + mErr
				suffix = true
			}
			e.HTTP = &http.Client{Transport: failPathTransport{base: baseClient.Transport, sub: sub, suffix: suffix, status: tc.status}}
			e.dropGitClient(accID)
			passCI(mErr)
			e.HTTP = baseClient
			e.dropGitClient(accID)
			if e.load(isErr.ID).StatusID != review || reviewJobCount(isErr.ID) != 2 {
				t.Fatalf("%s must be treated as new work", tc.name)
			}
			rjErr := f.handoffOne("inst-1")
			e.ok(e.RunnerEnd(ctx, f.ra, rjErr.ID, RunnerEndInput{Attempt: rjErr.Attempt, Outcome: "done"}))
		}
	})
}

func TestOutsidePullHeadCleanMergeAndForeignCommit(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		e.HTTP = fake.Client()
		f := e.runnerSetup("Box", worksForOwner)
		e.clock = fake.Now
		reviewer := e.runnerAgent(e.owner, "ReviewerBot")
		must(e.SetAgentSetup(ctx, e.owner, reviewer.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForOwner, MaxMinutes: 60, Enabled: true,
		}))(t)
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{
			AgentsReviewerID: &reviewer.UserID, AgentsReviewRounds: ptr(int64(3)), AgentsFollow: ptr(followNever),
		}))(t)

		repo := fake.NewRepo("nova-works/rocket", true)
		app := fake.NewApp("nova-works")
		instID := app.Install(repo)
		accID, repoID, _ := e.connected(app, instID, repo)
		todo, inProgress, review := e.p.status("Todo"), e.p.status("In Progress"), e.p.status("In Review")

		passCI := func(sha string) {
			t.Helper()
			s := repo.AddCheckSuite(sha, "completed", "success")
			repo.AddCheckRun(s, "ci", "completed", "success", "")
			repo.Build(sha, "SUCCESS")
			e.sql(`UPDATE git_repos SET next_read_at = 0`)
			e.ok(e.ReadGitRepos(ctx))
		}
		readAgain := func() {
			t.Helper()
			e.sql(`UPDATE git_repos SET next_read_at = 0`)
			e.ok(e.ReadGitRepos(ctx))
		}
		openPR := func(title string, statusID string) (IssueDetail, int64, string, string) {
			t.Helper()
			is := e.issue(title, IssueInput{AssigneeID: &f.bot.UserID, StatusID: &statusID})
			rj := f.handoffOne("inst-1")
			repo.Branch(rj.Repo.Branch, "main")
			h1 := repo.CommitWithFiles(rj.Repo.Branch, "bot", title, github.CommitFile{SHA: "w-" + store.NewID()[:6], Filename: "work.go", Status: "modified", Additions: 1, Changes: 1, Patch: "@@ -1 +1 @@\n-a\n+b"})
			pr := must(e.RunnerPullRequest(ctx, f.ra, rj.ID, RunnerPullRequestInput{
				Attempt: rj.Attempt, Branch: rj.Repo.Branch, Head: h1, Title: is.Key + " " + title, Body: "",
			}))(t)
			e.ok(e.RunnerEnd(ctx, f.ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: "done"}))
			return is, pr.Number, rj.Repo.Branch, h1
		}
		reviewJobs := func(isID string) int {
			return e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND reason = 'review'`, isID)
		}
		outsideEvents := func(isID string) int {
			return e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'issue.pull_outside_commit'`, isID)
		}
		finishReview := func() RunnerJob {
			t.Helper()
			rj := f.handoffOne("inst-1")
			e.ok(e.RunnerEnd(ctx, f.ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: "done"}))
			return rj
		}
		submitReview := func(isID, verdict string) {
			t.Helper()
			rj := f.handoffOne("inst-1")
			revKey := ""
			e.ok(e.DB.Q().Get(ctx, &revKey, `SELECT key_id FROM agent_jobs WHERE id = ?`, rj.ID))
			revActor := Actor{UserID: reviewer.UserID, Kind: "agent", KeyID: revKey, JobID: rj.ID, Via: "mcp", Scopes: []string{ScopeRead, ScopeWrite}}
			in := ReviewInput{Verdict: verdict}
			if verdict == "changes" {
				in.Findings = []ReviewFinding{{Where: "work.go:1", Problem: "fix it"}}
			}
			must(e.ReviewIssue(ctx, revActor, isID, in))(t)
			e.ok(e.RunnerEnd(ctx, f.ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: "done"}))
			if verdict == "changes" {
				fix := f.handoffOne("inst-1")
				e.ok(e.RunnerEnd(ctx, f.ra, fix.ID, RunnerEndInput{Attempt: fix.Attempt, Outcome: "done"}))
			}
		}

		mainFile := github.CommitFile{SHA: "m-main", Filename: "main.go", Status: "modified", Additions: 1, Changes: 1, Patch: "@@ -1 +1 @@\n-x\n+y"}

		// 1. Clean merge of the default branch by somebody else moves Todo -> In Review once and starts review.
		isClean, prClean, brClean, _ := openPR("Clean outside merge", todo)
		repo.CommitWithFiles("main", "alice", "Advance main", mainFile)
		mClean := repo.MergeBranch(brClean, "main", "alice", "Update branch")
		repo.SetPullHead(prClean, mClean)
		passCI(mClean)
		readAgain()
		if e.load(isClean.ID).StatusID != review || reviewJobs(isClean.ID) != 1 {
			t.Fatalf("clean outside merge must move to review once, status=%s jobs=%d", e.load(isClean.ID).StatusID, reviewJobs(isClean.ID))
		}
		if outsideEvents(isClean.ID) != 0 {
			t.Fatalf("clean outside merge must not record pull_outside_commit")
		}
		if e.count(`SELECT COUNT(*) FROM agent_job_pushes WHERE repo_id = ? AND pr_number = ? AND head_sha = ?`, repoID, prClean, mClean) != 0 {
			t.Fatal("clean outside merge must not be added to agent_job_pushes")
		}
		finishReview()

		// 2a. Merge with other changes stays put and records one message with short SHA and no mail.
		isDirty, prDirty, brDirty, _ := openPR("Dirty outside merge", inProgress)
		repo.CommitWithFiles("main", "alice", "Main edit", mainFile)
		resolved := mainFile
		resolved.SHA = "m-resolved"
		resolved.Patch = "@@ -1 +1 @@\n-ours\n+combined"
		mDirty := repo.MergeBranch(brDirty, "main", "alice", "Merge with edits", resolved)
		repo.SetPullHead(prDirty, mDirty)
		passCI(mDirty)
		readAgain()
		readAgain()
		if e.load(isDirty.ID).StatusID != inProgress || reviewJobs(isDirty.ID) != 0 {
			t.Fatalf("dirty outside merge must not move or start review, status=%s jobs=%d", e.load(isDirty.ID).StatusID, reviewJobs(isDirty.ID))
		}
		if outsideEvents(isDirty.ID) != 1 {
			t.Fatalf("expected 1 pull_outside_commit event after repeated rounds, got %d", outsideEvents(isDirty.ID))
		}
		var dirtyText, dirtyOld string
		e.ok(e.DB.Q().Get(ctx, &dirtyOld, `SELECT old_value FROM events WHERE issue_id = ? AND kind = 'issue.pull_outside_commit'`, isDirty.ID))
		e.ok(e.DB.Q().Get(ctx, &dirtyText, `SELECT new_value FROM events WHERE issue_id = ? AND kind = 'issue.pull_outside_commit'`, isDirty.ID))
		if dirtyOld != mDirty || !strings.Contains(dirtyText, shortSHA(mDirty)) || !strings.Contains(dirtyText, fmt.Sprintf("PR #%d", prDirty)) {
			t.Fatalf("unexpected pull_outside_commit event: old=%q new=%q", dirtyOld, dirtyText)
		}
		if e.count(`SELECT COUNT(*) FROM notifications n JOIN events ev ON ev.id = n.event_id WHERE ev.issue_id = ? AND ev.kind = 'issue.pull_outside_commit'`, isDirty.ID) != 0 {
			t.Fatal("pull_outside_commit must not create notifications or mail")
		}

		// 2b. Normal commit by somebody else stays put and records one message even after several rounds.
		isNorm, prNorm, brNorm, _ := openPR("Normal outside commit", inProgress)
		hNorm := repo.CommitWithFiles(brNorm, "alice", "Human tweak", github.CommitFile{SHA: "h-norm", Filename: "tweak.go", Status: "added", Additions: 1, Changes: 1})
		repo.SetPullHead(prNorm, hNorm)
		passCI(hNorm)
		readAgain()
		readAgain()
		if e.load(isNorm.ID).StatusID != inProgress || reviewJobs(isNorm.ID) != 0 {
			t.Fatalf("normal outside commit must not move or start review, status=%s jobs=%d", e.load(isNorm.ID).StatusID, reviewJobs(isNorm.ID))
		}
		if outsideEvents(isNorm.ID) != 1 {
			t.Fatalf("expected 1 pull_outside_commit event for normal commit, got %d", outsideEvents(isNorm.ID))
		}
		if e.count(`SELECT COUNT(*) FROM notification_mails WHERE subject_id = ?`, isNorm.ID) != 0 {
			t.Fatal("pull_outside_commit must not queue mail")
		}

		// 3a. Agent's push seen before agent_job_pushes is written (job still running): no message.
		isRace := e.issue("Running job push race", IssueInput{AssigneeID: &f.bot.UserID, StatusID: &inProgress})
		rjRace := f.handoffOne("inst-1")
		repo.Branch(rjRace.Repo.Branch, "main")
		hRace1 := repo.CommitWithFiles(rjRace.Repo.Branch, "bot", "First push", github.CommitFile{SHA: "r1", Filename: "a.go", Status: "added", Additions: 1, Changes: 1})
		prRace := must(e.RunnerPullRequest(ctx, f.ra, rjRace.ID, RunnerPullRequestInput{
			Attempt: rjRace.Attempt, Branch: rjRace.Repo.Branch, Head: hRace1, Title: isRace.Key + " Race", Body: "",
		}))(t)
		hRace2 := repo.CommitWithFiles(rjRace.Repo.Branch, "bot", "Second push not reported yet", github.CommitFile{SHA: "r2", Filename: "b.go", Status: "added", Additions: 1, Changes: 1})
		repo.SetPullHead(prRace.Number, hRace2)
		passCI(hRace2)
		if outsideEvents(isRace.ID) != 0 || e.load(isRace.ID).StatusID != inProgress {
			t.Fatalf("push seen while author job is running must say nothing: events=%d status=%s", outsideEvents(isRace.ID), e.load(isRace.ID).StatusID)
		}
		must(e.RunnerPullRequest(ctx, f.ra, rjRace.ID, RunnerPullRequestInput{
			Attempt: rjRace.Attempt, Branch: rjRace.Repo.Branch, Head: hRace2, Title: isRace.Key + " Race", Body: "",
		}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, rjRace.ID, RunnerEndInput{Attempt: rjRace.Attempt, Outcome: "done"}))
		readAgain()
		if outsideEvents(isRace.ID) != 0 || e.load(isRace.ID).StatusID != review {
			t.Fatalf("expected review after author reports push, events=%d status=%s", outsideEvents(isRace.ID), e.load(isRace.ID).StatusID)
		}
		finishReview()

		// 3b. Kura's own follow merge seen while runner_git_actions is 'sent': no message.
		isAct, prAct, brAct, hAct := openPR("Sent follow action race", inProgress)
		mainAct := repo.CommitWithFiles("main", "alice", "Main for follow", github.CommitFile{SHA: "mf", Filename: "f.go", Status: "added", Additions: 1, Changes: 1, Patch: "@@ -0,0 +1 @@\n+package f"})
		actID := store.NewID()
		now := fake.Now().UnixMilli()
		e.sql(`INSERT INTO runner_git_actions (id, runner_id, repo_id, project_id, issue_id, agent_id, pr_number, kind, branch, target_branch, expected_head, target_sha, state, not_before, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, 'follow', ?, 'main', ?, ?, 'sent', ?, ?, ?)`,
			actID, f.runner.ID, repoID, e.p.ID, isAct.ID, f.bot.UserID, prAct, brAct, hAct, mainAct, now, now, now)
		mAct := repo.MergeBranch(brAct, "main", "bot", "Merge main")
		repo.SetPullHead(prAct, mAct)
		passCI(mAct)
		if outsideEvents(isAct.ID) != 0 || e.load(isAct.ID).StatusID != inProgress {
			t.Fatalf("follow merge seen while git action is sent must say nothing: events=%d status=%s", outsideEvents(isAct.ID), e.load(isAct.ID).StatusID)
		}
		e.ok(e.RunnerGitActionResult(ctx, f.ra, actID, RunnerGitActionResultInput{
			Status: "merged", HeadOID: mAct, TargetOID: mainAct,
		}))
		readAgain()
		if outsideEvents(isAct.ID) != 0 || e.load(isAct.ID).StatusID != review {
			t.Fatalf("expected review after follow action reports merged, events=%d status=%s", outsideEvents(isAct.ID), e.load(isAct.ID).StatusID)
		}
		finishReview()

		// 3c. Kura's own worktree push action seen while 'sent' and after RunnerWorktreeActionResult('done', head_sha).
		isWT, prWT, brWT, hWT1 := openPR("Worktree push action", inProgress)
		passCI(hWT1)
		submitReview(isWT.ID, "ok")
		wtActID := store.NewID()
		wtNow := fake.Now().UnixMilli()
		e.sql(`INSERT INTO runner_worktree_actions (id, runner_id, issue_key, branch, commits, action, state, detail, requested_by, created_at, updated_at)
			VALUES (?, ?, ?, ?, 1, 'push', 'sent', '', ?, ?, ?)`,
			wtActID, f.runner.ID, isWT.Key, brWT, e.owner.UserID, wtNow, wtNow)
		hWT2 := repo.CommitWithFiles(brWT, "bot", "Leftover commit", github.CommitFile{SHA: "wt2", Filename: "wt.go", Status: "added", Additions: 1, Changes: 1, Patch: "@@ -0,0 +1 @@\n+package wt"})
		repo.SetPullHead(prWT, hWT2)
		passCI(hWT2)
		if outsideEvents(isWT.ID) != 0 || reviewJobs(isWT.ID) != 1 {
			t.Fatalf("worktree push seen while sent must stay quiet: events=%d reviews=%d", outsideEvents(isWT.ID), reviewJobs(isWT.ID))
		}
		e.ok(e.RunnerWorktreeActionResult(ctx, f.ra, wtActID, RunnerWorktreeActionResultInput{
			OK: true, Detail: "Pushed " + brWT, HeadSHA: hWT2,
		}))
		readAgain()
		if outsideEvents(isWT.ID) != 0 {
			t.Fatalf("worktree push head reported by RunnerWorktreeActionResult must not record pull_outside_commit, got %d", outsideEvents(isWT.ID))
		}
		if e.count(`SELECT COUNT(*) FROM agent_job_pushes WHERE repo_id = ? AND pr_number = ? AND head_sha = ?`, repoID, prWT, hWT2) != 0 {
			t.Fatal("worktree push head must not be added to agent_job_pushes")
		}
		if e.load(isWT.ID).StatusID != review || reviewJobs(isWT.ID) != 2 {
			t.Fatalf("worktree push head must continue to a fresh review: status=%s reviews=%d", e.load(isWT.ID).StatusID, reviewJobs(isWT.ID))
		}
		finishReview()

		// 3d. Clean merge of main on top of a finished worktree push goes on to checks and review
		//     without issue.pull_outside_commit and is not merged automatically.
		wtAutoProj := e.project("Worktree Merge Auto", "WTAUTO")
		waNow := fake.Now().UnixMilli()
		e.sql(`INSERT INTO project_repos (id, project_id, repo_id, follows_releases, enabled_at, created_at) VALUES (?, ?, ?, FALSE, ?, ?)`,
			store.NewID(), wtAutoProj.ID, repoID, waNow, waNow)
		var waTodo, waReview string
		for _, st := range wtAutoProj.Statuses {
			switch st.Name {
			case "Todo":
				waTodo = st.ID
			case "In Review":
				waReview = st.ID
			}
		}
		must(e.UpdateProject(ctx, e.owner, wtAutoProj.ID, ProjectInput{
			AgentsRun: ptr(true), AgentsRights: ptr(rightsFull), AgentsMerge: ptr(mergeAuto),
			AgentsReviewerID: &reviewer.UserID, AgentsReviewRounds: ptr(int64(3)), AgentsFollow: ptr(followNever),
		}))(t)
		isWAM := must(e.CreateIssue(ctx, e.owner, wtAutoProj.ID, IssueInput{
			Title: ptr("Clean merge over worktree push"), AssigneeID: &f.bot.UserID, StatusID: &waTodo,
		}))(t)
		rjWAM := f.handoffOne("inst-1")
		repo.Branch(rjWAM.Repo.Branch, "main")
		hWAM1 := repo.CommitWithFiles(rjWAM.Repo.Branch, "bot", "Initial worktree auto commit", github.CommitFile{SHA: "wam1", Filename: "wam.go", Status: "added", Additions: 1, Changes: 1, Patch: "@@ -0,0 +1 @@\n+package wam"})
		prWAM := must(e.RunnerPullRequest(ctx, f.ra, rjWAM.ID, RunnerPullRequestInput{
			Attempt: rjWAM.Attempt, Branch: rjWAM.Repo.Branch, Head: hWAM1, Title: isWAM.Key + " WT merge", Body: "",
		}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, rjWAM.ID, RunnerEndInput{Attempt: rjWAM.Attempt, Outcome: "done"}))
		wtActWAM := store.NewID()
		wtNowWAM := fake.Now().UnixMilli()
		e.sql(`INSERT INTO runner_worktree_actions (id, runner_id, issue_key, branch, commits, action, state, detail, requested_by, created_at, updated_at)
			VALUES (?, ?, ?, ?, 1, 'push', 'sent', '', ?, ?, ?)`,
			wtActWAM, f.runner.ID, isWAM.Key, rjWAM.Repo.Branch, e.owner.UserID, wtNowWAM, wtNowWAM)
		hWAM2 := repo.CommitWithFiles(rjWAM.Repo.Branch, "bot", "Worktree leftover", github.CommitFile{SHA: "wam2", Filename: "wam2.go", Status: "added", Additions: 1, Changes: 1, Patch: "@@ -0,0 +1 @@\n+package wam2"})
		repo.SetPullHead(prWAM.Number, hWAM2)
		e.ok(e.RunnerWorktreeActionResult(ctx, f.ra, wtActWAM, RunnerWorktreeActionResultInput{
			OK: true, Detail: "Pushed " + rjWAM.Repo.Branch, HeadSHA: hWAM2,
		}))
		repo.CommitWithFiles("main", "alice", "Main after worktree push", github.CommitFile{SHA: "mwam", Filename: "mwam.go", Status: "added", Additions: 1, Changes: 1, Patch: "@@ -0,0 +1 @@\n+package mwam"})
		mWAM := repo.MergeBranch(rjWAM.Repo.Branch, "main", "alice", "Update branch")
		repo.SetPullHead(prWAM.Number, mWAM)
		passCI(mWAM)
		readAgain()
		if outsideEvents(isWAM.ID) != 0 {
			t.Fatalf("clean merge over worktree push must not record pull_outside_commit, got %d", outsideEvents(isWAM.ID))
		}
		if e.count(`SELECT COUNT(*) FROM agent_job_pushes WHERE repo_id = ? AND pr_number = ? AND head_sha IN (?, ?)`, repoID, prWAM.Number, hWAM2, mWAM) != 0 {
			t.Fatal("worktree push head and clean merge over it must not be added to agent_job_pushes")
		}
		if e.load(isWAM.ID).StatusID != waReview || reviewJobs(isWAM.ID) != 1 {
			t.Fatalf("clean merge over worktree push must move to review once: status=%s reviews=%d", e.load(isWAM.ID).StatusID, reviewJobs(isWAM.ID))
		}
		submitReview(isWAM.ID, "ok")
		readAgain()
		if repo.MergedMethod(prWAM.Number) != "" {
			t.Fatalf("clean merge over worktree push must not auto-merge, merged with %q", repo.MergedMethod(prWAM.Number))
		}
		if e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'issue.merge_refused'`, isWAM.ID) != 1 {
			t.Fatal("expected one issue.merge_refused event for clean merge over worktree push")
		}

		// 3e. After a finished worktree push, a foreign commit pinned as head_sha on a review job
		//     on the same runner must still be recorded once and must not go on.
		isPin, prPin, brPin, _ := openPR("Foreign commit pinned by review", inProgress)
		wtActPin := store.NewID()
		wtNowPin := fake.Now().UnixMilli()
		e.sql(`INSERT INTO runner_worktree_actions (id, runner_id, issue_key, branch, commits, action, state, detail, requested_by, created_at, updated_at)
			VALUES (?, ?, ?, ?, 1, 'push', 'sent', '', ?, ?, ?)`,
			wtActPin, f.runner.ID, isPin.Key, brPin, e.owner.UserID, wtNowPin, wtNowPin)
		hPinWT := repo.CommitWithFiles(brPin, "bot", "WT commit", github.CommitFile{SHA: "pinwt", Filename: "pinwt.go", Status: "added", Additions: 1, Changes: 1, Patch: "@@ -0,0 +1 @@\n+package pinwt"})
		repo.SetPullHead(prPin, hPinWT)
		e.ok(e.RunnerWorktreeActionResult(ctx, f.ra, wtActPin, RunnerWorktreeActionResultInput{
			OK: true, Detail: "Pushed " + brPin, HeadSHA: hPinWT,
		}))
		passCI(hPinWT)
		if reviewJobs(isPin.ID) != 1 {
			t.Fatalf("expected review job queued for worktree push, got %d", reviewJobs(isPin.ID))
		}
		hPinForeign := repo.CommitWithFiles(brPin, "alice", "Foreign commit", github.CommitFile{SHA: "pinf", Filename: "foreign.go", Status: "added", Additions: 1, Changes: 1, Patch: "@@ -0,0 +1 @@\n+package foreign"})
		repo.SetPullHead(prPin, hPinForeign)
		e.sql(`UPDATE git_changes SET head = ? WHERE repo_id = ? AND number = ?`, hPinForeign, repoID, prPin)
		revPin := f.handoffOne("inst-1")
		e.ok(e.RunnerEnd(ctx, f.ra, revPin.ID, RunnerEndInput{Attempt: revPin.Attempt, Outcome: "done"}))
		var revPinHead, revPinPushed string
		e.ok(e.DB.Q().Get(ctx, &revPinHead, `SELECT head_sha FROM agent_jobs WHERE id = ?`, revPin.ID))
		e.ok(e.DB.Q().Get(ctx, &revPinPushed, `SELECT pushed_head_sha FROM agent_jobs WHERE id = ?`, revPin.ID))
		if revPinHead != hPinForeign || revPinPushed != "" {
			t.Fatalf("expected review job head_sha=%s pushed_head_sha='', got head_sha=%s pushed_head_sha=%q", hPinForeign, revPinHead, revPinPushed)
		}
		must(e.UpdateIssue(ctx, e.owner, isPin.ID, IssueInput{StatusID: &inProgress}))(t)
		passCI(hPinForeign)
		readAgain()
		if outsideEvents(isPin.ID) != 1 {
			t.Fatalf("foreign commit pinned by review job must record pull_outside_commit once, got %d", outsideEvents(isPin.ID))
		}
		var pinOld string
		e.ok(e.DB.Q().Get(ctx, &pinOld, `SELECT old_value FROM events WHERE issue_id = ? AND kind = 'issue.pull_outside_commit'`, isPin.ID))
		if pinOld != hPinForeign {
			t.Fatalf("expected pull_outside_commit old_value=%s, got %s", hPinForeign, pinOld)
		}
		if e.load(isPin.ID).StatusID != inProgress || reviewJobs(isPin.ID) != 1 {
			t.Fatalf("foreign commit pinned by review job must not advance: status=%s reviews=%d", e.load(isPin.ID).StatusID, reviewJobs(isPin.ID))
		}
		if e.count(`SELECT COUNT(*) FROM agent_pr_events WHERE repo_id = ? AND pr_number = ? AND head_sha = ?`, repoID, prPin, hPinForeign) != 0 {
			t.Fatal("foreign commit pinned by review job must not create agent_pr_events")
		}

		// 3f. An author job that ended with pushed_head_sha of its push (without RunnerPullRequest)
		//     must not record issue.pull_outside_commit, including when StopAgentJob ran first.
		isEnd, prEnd, brEnd, hEnd1 := openPR("Author end without PR report", inProgress)
		passCI(hEnd1)
		revEnd := f.handoffOne("inst-1")
		var revEndKey string
		e.ok(e.DB.Q().Get(ctx, &revEndKey, `SELECT key_id FROM agent_jobs WHERE id = ?`, revEnd.ID))
		must(e.ReviewIssue(ctx, Actor{UserID: reviewer.UserID, Kind: "agent", KeyID: revEndKey, JobID: revEnd.ID, Via: "mcp", Scopes: []string{ScopeRead, ScopeWrite}}, isEnd.ID, ReviewInput{
			Verdict: "changes", Findings: []ReviewFinding{{Where: "work.go:1", Problem: "adjust"}},
		}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, revEnd.ID, RunnerEndInput{Attempt: revEnd.Attempt, Outcome: "done"}))
		rjEnd := f.handoffOne("inst-1")
		hEnd2 := repo.CommitWithFiles(brEnd, "bot", "Pushed without openPR", github.CommitFile{SHA: "end2", Filename: "end2.go", Status: "added", Additions: 1, Changes: 1, Patch: "@@ -0,0 +1 @@\n+package end2"})
		repo.SetPullHead(prEnd, hEnd2)
		e.refused(e.RunnerEnd(ctx, f.ra, rjEnd.ID, RunnerEndInput{Attempt: rjEnd.Attempt, Outcome: "done", PushedHeadSHA: "not-a-sha"}), "invalid")
		e.ok(e.RunnerEnd(ctx, f.ra, rjEnd.ID, RunnerEndInput{Attempt: rjEnd.Attempt, Outcome: "done", HeadSHA: hEnd2, PushedHeadSHA: hEnd2}))
		var endPushed string
		e.ok(e.DB.Q().Get(ctx, &endPushed, `SELECT pushed_head_sha FROM agent_jobs WHERE id = ?`, rjEnd.ID))
		if endPushed != hEnd2 {
			t.Fatalf("expected author job pushed_head_sha=%s, got %q", hEnd2, endPushed)
		}
		passCI(hEnd2)
		readAgain()
		if outsideEvents(isEnd.ID) != 0 {
			t.Fatalf("author job end pushed_head_sha without RunnerPullRequest must not record pull_outside_commit, got %d", outsideEvents(isEnd.ID))
		}
		if e.count(`SELECT COUNT(*) FROM agent_job_pushes WHERE repo_id = ? AND pr_number = ? AND head_sha = ?`, repoID, prEnd, hEnd2) != 0 {
			t.Fatal("author job end pushed_head_sha must not be added to agent_job_pushes")
		}

		isStop, prStop, brStop, hStop1 := openPR("Stopped author end without PR report", inProgress)
		passCI(hStop1)
		revStop := f.handoffOne("inst-1")
		var revStopKey string
		e.ok(e.DB.Q().Get(ctx, &revStopKey, `SELECT key_id FROM agent_jobs WHERE id = ?`, revStop.ID))
		must(e.ReviewIssue(ctx, Actor{UserID: reviewer.UserID, Kind: "agent", KeyID: revStopKey, JobID: revStop.ID, Via: "mcp", Scopes: []string{ScopeRead, ScopeWrite}}, isStop.ID, ReviewInput{
			Verdict: "changes", Findings: []ReviewFinding{{Where: "work.go:1", Problem: "adjust"}},
		}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, revStop.ID, RunnerEndInput{Attempt: revStop.Attempt, Outcome: "done"}))
		rjStop := f.handoffOne("inst-1")
		hStop2 := repo.CommitWithFiles(brStop, "bot", "Pushed before stop", github.CommitFile{SHA: "stop2", Filename: "stop2.go", Status: "added", Additions: 1, Changes: 1, Patch: "@@ -0,0 +1 @@\n+package stop2"})
		repo.SetPullHead(prStop, hStop2)
		if _, _, err := e.StopAgentJob(ctx, e.owner, isStop.ID, rjStop.ID); err != nil {
			t.Fatalf("StopAgentJob: %v", err)
		}
		e.refused(e.RunnerEnd(ctx, f.ra, rjStop.ID, RunnerEndInput{Attempt: rjStop.Attempt, Outcome: "stopped", HeadSHA: hStop2, PushedHeadSHA: hStop2}), codeStopped)
		var stopPushed string
		e.ok(e.DB.Q().Get(ctx, &stopPushed, `SELECT pushed_head_sha FROM agent_jobs WHERE id = ?`, rjStop.ID))
		if stopPushed != hStop2 {
			t.Fatalf("expected stopped job pushed_head_sha=%s, got %q", hStop2, stopPushed)
		}
		passCI(hStop2)
		readAgain()
		if outsideEvents(isStop.ID) != 0 {
			t.Fatalf("stopped author job end pushed_head_sha without RunnerPullRequest must not record pull_outside_commit, got %d", outsideEvents(isStop.ID))
		}
		if e.count(`SELECT COUNT(*) FROM agent_job_pushes WHERE repo_id = ? AND pr_number = ? AND head_sha = ?`, repoID, prStop, hStop2) != 0 {
			t.Fatal("stopped author job end pushed_head_sha must not be added to agent_job_pushes")
		}

		// 3g. A foreign commit arriving while an author job is open, reported only as head_sha
		//     (no pushed_head_sha, e.g. fetched/fast-forwarded or older runner), must record
		//     issue.pull_outside_commit exactly once and must not move the issue on.
		isOnly, prOnly, brOnly, hOnly1 := openPR("Foreign commit reported as head_sha only", inProgress)
		passCI(hOnly1)
		revOnly := f.handoffOne("inst-1")
		var revOnlyKey string
		e.ok(e.DB.Q().Get(ctx, &revOnlyKey, `SELECT key_id FROM agent_jobs WHERE id = ?`, revOnly.ID))
		must(e.ReviewIssue(ctx, Actor{UserID: reviewer.UserID, Kind: "agent", KeyID: revOnlyKey, JobID: revOnly.ID, Via: "mcp", Scopes: []string{ScopeRead, ScopeWrite}}, isOnly.ID, ReviewInput{
			Verdict: "changes", Findings: []ReviewFinding{{Where: "work.go:1", Problem: "adjust"}},
		}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, revOnly.ID, RunnerEndInput{Attempt: revOnly.Attempt, Outcome: "done"}))
		rjOnly := f.handoffOne("inst-1")
		hOnlyForeign := repo.CommitWithFiles(brOnly, "alice", "Foreign while author open", github.CommitFile{SHA: "onlyf", Filename: "onlyf.go", Status: "added", Additions: 1, Changes: 1, Patch: "@@ -0,0 +1 @@\n+package onlyf"})
		repo.SetPullHead(prOnly, hOnlyForeign)
		passCI(hOnlyForeign)
		if outsideEvents(isOnly.ID) != 0 {
			t.Fatalf("expected no pull_outside_commit while author job is open, got %d", outsideEvents(isOnly.ID))
		}
		e.ok(e.RunnerEnd(ctx, f.ra, rjOnly.ID, RunnerEndInput{Attempt: rjOnly.Attempt, Outcome: "done", HeadSHA: hOnlyForeign}))
		var onlyHead, onlyPushed string
		e.ok(e.DB.Q().Get(ctx, &onlyHead, `SELECT head_sha FROM agent_jobs WHERE id = ?`, rjOnly.ID))
		e.ok(e.DB.Q().Get(ctx, &onlyPushed, `SELECT pushed_head_sha FROM agent_jobs WHERE id = ?`, rjOnly.ID))
		if onlyHead != hOnlyForeign || onlyPushed != "" {
			t.Fatalf("expected head_sha=%s pushed_head_sha='', got head_sha=%s pushed_head_sha=%q", hOnlyForeign, onlyHead, onlyPushed)
		}
		readAgain()
		readAgain()
		if outsideEvents(isOnly.ID) != 1 {
			t.Fatalf("foreign commit reported only as head_sha must record pull_outside_commit once, got %d", outsideEvents(isOnly.ID))
		}
		var onlyOld string
		e.ok(e.DB.Q().Get(ctx, &onlyOld, `SELECT old_value FROM events WHERE issue_id = ? AND kind = 'issue.pull_outside_commit'`, isOnly.ID))
		if onlyOld != hOnlyForeign {
			t.Fatalf("expected pull_outside_commit old_value=%s, got %s", hOnlyForeign, onlyOld)
		}
		if e.load(isOnly.ID).StatusID != inProgress || reviewJobs(isOnly.ID) != 1 {
			t.Fatalf("foreign commit reported only as head_sha must not advance: status=%s reviews=%d", e.load(isOnly.ID).StatusID, reviewJobs(isOnly.ID))
		}
		if e.count(`SELECT COUNT(*) FROM agent_pr_events WHERE repo_id = ? AND pr_number = ? AND head_sha = ?`, repoID, prOnly, hOnlyForeign) != 0 {
			t.Fatal("foreign commit reported only as head_sha must not create agent_pr_events")
		}

		// 4. Earlier ok review followed by outside clean merge keeps ok review without re-queuing;
		//    earlier changes review followed by outside clean merge does not reopen review.
		isOK, prOK, brOK, hOK := openPR("Approved then outside merge", inProgress)
		passCI(hOK)
		submitReview(isOK.ID, "ok")
		repo.CommitWithFiles("main", "alice", "Main after ok", github.CommitFile{SHA: "mok", Filename: "ok.go", Status: "added", Additions: 1, Changes: 1, Patch: "@@ -0,0 +1 @@\n+package ok"})
		mOK := repo.MergeBranch(brOK, "main", "alice", "Update approved branch")
		repo.SetPullHead(prOK, mOK)
		passCI(mOK)
		if reviewJobs(isOK.ID) != 1 || e.load(isOK.ID).StatusID != review || outsideEvents(isOK.ID) != 0 {
			t.Fatalf("outside clean merge after ok must preserve review: jobs=%d status=%s events=%d", reviewJobs(isOK.ID), e.load(isOK.ID).StatusID, outsideEvents(isOK.ID))
		}

		isCh, prCh, brCh, hCh := openPR("Changes then outside merge", inProgress)
		passCI(hCh)
		submitReview(isCh.ID, "changes")
		repo.CommitWithFiles("main", "alice", "Main after changes", github.CommitFile{SHA: "mch", Filename: "ch.go", Status: "added", Additions: 1, Changes: 1, Patch: "@@ -0,0 +1 @@\n+package ch"})
		mCh := repo.MergeBranch(brCh, "main", "alice", "Update changes branch")
		repo.SetPullHead(prCh, mCh)
		passCI(mCh)
		if reviewJobs(isCh.ID) != 1 || e.load(isCh.ID).StatusID != inProgress || outsideEvents(isCh.ID) != 0 {
			t.Fatalf("outside clean merge after changes must not reopen review: jobs=%d status=%s events=%d", reviewJobs(isCh.ID), e.load(isCh.ID).StatusID, outsideEvents(isCh.ID))
		}

		// 5. Rate limit / auth error from hasNewWorkSinceChanges retries next round without accusing.
		isRL, prRL, brRL, _ := openPR("Rate limited outside merge", inProgress)
		repo.CommitWithFiles("main", "alice", "Main for rate limit", github.CommitFile{SHA: "mrl", Filename: "rl.go", Status: "added", Additions: 1, Changes: 1, Patch: "@@ -0,0 +1 @@\n+package rl"})
		mRL := repo.MergeBranch(brRL, "main", "alice", "Update branch")
		repo.SetPullHead(prRL, mRL)
		baseClient := fake.Client()
		e.HTTP = &http.Client{Transport: failPathTransport{base: baseClient.Transport, sub: "/commits/" + mRL, suffix: true, status: http.StatusTooManyRequests}}
		e.dropGitClient(accID)
		passCI(mRL)
		if outsideEvents(isRL.ID) != 0 || e.load(isRL.ID).StatusID != inProgress {
			t.Fatalf("rate-limited check must retry next round without accusing: events=%d status=%s", outsideEvents(isRL.ID), e.load(isRL.ID).StatusID)
		}
		e.HTTP = baseClient
		e.dropGitClient(accID)
		readAgain()
		if outsideEvents(isRL.ID) != 0 || e.load(isRL.ID).StatusID != review {
			t.Fatalf("expected review on next round after rate limit clears: events=%d status=%s", outsideEvents(isRL.ID), e.load(isRL.ID).StatusID)
		}
		finishReview()

		// 6. Outside clean merge without a reviewer must never auto-merge.
		noRevProj := e.project("No Reviewer Auto", "NOREV")
		nrNow := fake.Now().UnixMilli()
		e.sql(`INSERT INTO project_repos (id, project_id, repo_id, follows_releases, enabled_at, created_at) VALUES (?, ?, ?, FALSE, ?, ?)`,
			store.NewID(), noRevProj.ID, repoID, nrNow, nrNow)
		var noRevTodo string
		for _, st := range noRevProj.Statuses {
			if st.Name == "Todo" {
				noRevTodo = st.ID
			}
		}
		e.sql(`UPDATE projects SET agents_run = TRUE, agents_rights = ?, agents_merge = ?, agents_merge_reviewed = FALSE, agents_follow = ? WHERE id = ?`,
			rightsFull, mergeAuto, followNever, noRevProj.ID)
		isNoRev := must(e.CreateIssue(ctx, e.owner, noRevProj.ID, IssueInput{
			Title: ptr("Outside clean merge no reviewer"), AssigneeID: &f.bot.UserID, StatusID: &noRevTodo,
		}))(t)
		rjNoRev := f.handoffOne("inst-1")
		repo.Branch(rjNoRev.Repo.Branch, "main")
		hNoRev := repo.CommitWithFiles(rjNoRev.Repo.Branch, "bot", "Auto merge candidate", github.CommitFile{SHA: "nr1", Filename: "nr.go", Status: "added", Additions: 1, Changes: 1, Patch: "@@ -0,0 +1 @@\n+package nr"})
		prNoRev := must(e.RunnerPullRequest(ctx, f.ra, rjNoRev.ID, RunnerPullRequestInput{
			Attempt: rjNoRev.Attempt, Branch: rjNoRev.Repo.Branch, Head: hNoRev, Title: isNoRev.Key + " No rev", Body: "",
		}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, rjNoRev.ID, RunnerEndInput{Attempt: rjNoRev.Attempt, Outcome: "done"}))
		repo.CommitWithFiles("main", "alice", "Main for no-rev", github.CommitFile{SHA: "mnr", Filename: "mnr.go", Status: "added", Additions: 1, Changes: 1, Patch: "@@ -0,0 +1 @@\n+package mnr"})
		mNoRev := repo.MergeBranch(rjNoRev.Repo.Branch, "main", "alice", "Update branch")
		repo.SetPullHead(prNoRev.Number, mNoRev)
		passCI(mNoRev)
		if repo.MergedMethod(prNoRev.Number) != "" {
			t.Fatalf("outside clean merge without a reviewer must not auto-merge, merged with %q", repo.MergedMethod(prNoRev.Number))
		}
		if outsideEvents(isNoRev.ID) != 0 {
			t.Fatalf("clean outside merge without reviewer must not record pull_outside_commit")
		}
		if e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'issue.merge_refused'`, isNoRev.ID) != 1 {
			t.Fatal("expected one issue.merge_refused event for outside clean merge commit")
		}

		// 7. Approved outside clean merge with agents_follow != 'never' and default branch moved again
		//    must record issue.merge_refused once instead of stalling silently on queueFollowAction refusal.
		followProj := e.project("Follow Auto", "FLWAUTO")
		faNow := fake.Now().UnixMilli()
		e.sql(`INSERT INTO project_repos (id, project_id, repo_id, follows_releases, enabled_at, created_at) VALUES (?, ?, ?, FALSE, ?, ?)`,
			store.NewID(), followProj.ID, repoID, faNow, faNow)
		var faTodo string
		for _, st := range followProj.Statuses {
			if st.Name == "Todo" {
				faTodo = st.ID
			}
		}
		must(e.UpdateProject(ctx, e.owner, followProj.ID, ProjectInput{
			AgentsRun: ptr(true), AgentsRights: ptr(rightsFull), AgentsMerge: ptr(mergeAuto),
			AgentsReviewerID: &reviewer.UserID, AgentsReviewRounds: ptr(int64(3)), AgentsFollow: ptr(followNeeded),
		}))(t)
		isFA := must(e.CreateIssue(ctx, e.owner, followProj.ID, IssueInput{
			Title: ptr("Outside clean merge behind main"), AssigneeID: &f.bot.UserID, StatusID: &faTodo,
		}))(t)
		rjFA := f.handoffOne("inst-1")
		repo.Branch(rjFA.Repo.Branch, "main")
		hFA := repo.CommitWithFiles(rjFA.Repo.Branch, "bot", "Follow auto candidate", github.CommitFile{SHA: "fa1", Filename: "fa.go", Status: "added", Additions: 1, Changes: 1, Patch: "@@ -0,0 +1 @@\n+package fa"})
		prFA := must(e.RunnerPullRequest(ctx, f.ra, rjFA.ID, RunnerPullRequestInput{
			Attempt: rjFA.Attempt, Branch: rjFA.Repo.Branch, Head: hFA, Title: isFA.Key + " Follow auto", Body: "",
		}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, rjFA.ID, RunnerEndInput{Attempt: rjFA.Attempt, Outcome: "done"}))
		repo.CommitWithFiles("main", "alice", "Main before outside merge", github.CommitFile{SHA: "mfa1", Filename: "mfa1.go", Status: "added", Additions: 1, Changes: 1, Patch: "@@ -0,0 +1 @@\n+package mfa1"})
		mFA := repo.MergeBranch(rjFA.Repo.Branch, "main", "alice", "Update branch")
		repo.SetPullHead(prFA.Number, mFA)
		// Default branch moves again before checks turn green.
		repo.CommitWithFiles("main", "alice", "Main after outside merge", github.CommitFile{SHA: "mfa2", Filename: "mfa2.go", Status: "added", Additions: 1, Changes: 1, Patch: "@@ -0,0 +1 @@\n+package mfa2"})
		passCI(mFA)
		submitReview(isFA.ID, "ok")
		readAgain()
		readAgain()
		if repo.MergedMethod(prFA.Number) != "" {
			t.Fatalf("behind outside clean merge must not auto-merge, merged with %q", repo.MergedMethod(prFA.Number))
		}
		if outsideEvents(isFA.ID) != 0 {
			t.Fatalf("clean outside merge must not record pull_outside_commit, got %d", outsideEvents(isFA.ID))
		}
		if e.count(`SELECT COUNT(*) FROM runner_git_actions WHERE repo_id = ? AND pr_number = ?`, repoID, prFA.Number) != 0 {
			t.Fatal("must not queue follow action on outside clean merge head")
		}
		if e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'issue.merge_refused'`, isFA.ID) != 1 {
			t.Fatalf("expected one issue.merge_refused event when behind follow is refused, got %d",
				e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'issue.merge_refused'`, isFA.ID))
		}
		var refusedReason string
		e.ok(e.DB.Q().Get(ctx, &refusedReason, `SELECT new_value FROM events WHERE issue_id = ? AND kind = 'issue.merge_refused'`, isFA.ID))
		if refusedReason != mergeRefusedOutsideCommit {
			t.Fatalf("unexpected merge refusal reason: %q", refusedReason)
		}
	})
}

func TestPublicRepoNeutralBranchEndToEnd(t *testing.T) {
	if !lacksNeutralBranch("2.2.1") || !lacksNeutralBranch("2.2.0") {
		t.Fatal("expected 2.2.x runners to lack neutral branch support")
	}
	for _, v := range []string{"2.3.0", "2.3.0-rc.1", "dev"} {
		if lacksNeutralBranch(v) {
			t.Fatalf("expected version %q to support neutral branches", v)
		}
	}

	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		e.HTTP = fake.Client()
		f := e.runnerSetup("Box", worksForOwner)
		e.clock = fake.Now
		must(e.SetAgentSetup(ctx, e.owner, f.bot.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", Model: "gpt-5", Effort: "high",
			Instructions: "Follow repository rules.", WorksFor: worksForOwner, AtOnce: 2, MaxMinutes: 60,
			GitName: "Runner Bot", GitEmail: "bot@example.com", Enabled: true,
		}))(t)

		repo := fake.NewRepo("nova-works/open-app", false)
		app := fake.NewApp("nova-works")
		instID := app.Install(repo)
		_, repoID, prID := e.connected(app, instID, repo)
		e.sql(`UPDATE git_repos SET private = FALSE WHERE id = ?`, repoID)
		doneID := e.p.status("Done")
		e.sql(`UPDATE project_repos SET merged_status_id = ? WHERE id = ?`, doneID, prID)
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsRights: ptr(rightsFull)}))(t)

		pollV := func(version string, free int) RunnerPollOutput {
			return must(e.PollRunner(ctx, f.ra, RunnerPollInput{
				Instance: "inst-pub", Version: version, Platform: "darwin/arm64",
				Programs: map[string]RunnerProgram{"codex": {Version: "1.0", SignedIn: true}},
				Free:     free,
			}))(t)
		}

		// Two issues with the same title get two distinct neutral branches without the board key.
		is1 := e.issue("Add widget", IssueInput{AssigneeID: &f.bot.UserID})
		is2 := e.issue("Add widget", IssueInput{AssigneeID: &f.bot.UserID})

		// A 2.2.1 runner must not receive jobs needing a neutral branch and never falls back to the key.
		pOld := pollV("2.2.1", 2)
		if len(pOld.Jobs) != 0 {
			t.Fatalf("expected 2.2.1 runner not to receive neutral-branch jobs, got %+v", pOld.Jobs)
		}
		if got := must(e.Job(ctx, e.owner, f.jobID(is1.ID)))(t); got.Detail != waitNeutralBranchRunner || got.Branch != neutralIssueBranch(is1.ID) {
			t.Fatalf("unexpected waiting job for 2.2.1 runner: detail=%q branch=%q", got.Detail, got.Branch)
		}

		// Updating to 2.3.0 hands out both jobs with neutral branches, private=false, expect_new_branch=true.
		pNew := pollV("2.3.0", 2)
		if len(pNew.Jobs) != 2 {
			t.Fatalf("expected 2 jobs handed out on 2.3.0, got %d", len(pNew.Jobs))
		}
		jobsByIssue := map[string]RunnerJob{}
		for _, j := range pNew.Jobs {
			jobsByIssue[j.Issue.ID] = j
		}
		rj1, rj2 := jobsByIssue[is1.ID], jobsByIssue[is2.ID]
		if rj1.Repo == nil || rj2.Repo == nil {
			t.Fatalf("expected repos on handed jobs: %+v %+v", rj1.Repo, rj2.Repo)
		}
		if rj1.Repo.Branch == rj2.Repo.Branch {
			t.Fatalf("two issues with same title got same branch %q", rj1.Repo.Branch)
		}
		if rj1.Repo.Branch != neutralIssueBranch(is1.ID) || strings.Contains(strings.ToUpper(rj1.Repo.Branch), e.p.Key) {
			t.Fatalf("unexpected neutral branch for issue 1: %q", rj1.Repo.Branch)
		}
		if rj1.Repo.Private == nil || *rj1.Repo.Private || !rj1.Repo.ExpectNewBranch {
			t.Fatalf("expected private=false and expect_new_branch=true, got %+v", rj1.Repo)
		}

		// Refused for PR creation: default branch, another issue's branch, invented name.
		repo.Branch(rj1.Repo.Branch, "main")
		head1 := repo.Commit(rj1.Repo.Branch, "bot", "Add widget support")
		for _, badBranch := range []string{"main", rj2.Repo.Branch, "feat/invented"} {
			e.refused(skip(e.RunnerPullRequest(ctx, f.ra, rj1.ID, RunnerPullRequestInput{
				Attempt: rj1.Attempt, Branch: badBranch, Head: head1, Title: "Bad", Body: "",
			})), "invalid")
		}

		// Opening PR with no board key links to issue, survives ReadGitRepos, shows builds, and merge finishes issue.
		pr1 := must(e.RunnerPullRequest(ctx, f.ra, rj1.ID, RunnerPullRequestInput{
			Attempt: rj1.Attempt, Branch: rj1.Repo.Branch, Head: head1, Title: "Add widget support", Body: "Adds the widget.",
		}))(t)
		repo.EditPull(pr1.Number, "Add widget support", "Adds the widget.", false)
		repo.Build(head1, "SUCCESS")
		suite1 := repo.AddCheckSuite(head1, "completed", "success")
		repo.AddCheckRun(suite1, "ci", "completed", "success", "https://example.test/ci")
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))

		d1 := e.load(is1.ID)
		if len(d1.Code) != 1 || d1.Code[0].Number == nil || *d1.Code[0].Number != pr1.Number {
			t.Fatalf("expected PR link kept after ReadGitRepos without key, got %+v", d1.Code)
		}
		if d1.Code[0].BuildState == nil || *d1.Code[0].BuildState != "passed" {
			t.Fatalf("expected build state shown on linked PR, got %+v", d1.Code[0])
		}

		// Refused for merge check: default branch, another issue's branch, invented name.
		var pRow Project
		if err := e.DB.Q().Get(ctx, &pRow, `SELECT * FROM projects WHERE id = ?`, e.p.ID); err != nil {
			t.Fatal(err)
		}
		pRow.AgentsMergeReviewed = false
		is1Row := must(loadIssue(ctx, e.DB.Q(), is1.ID))(t)
		mergeable := true
		for _, badBranch := range []string{"main", rj2.Repo.Branch, "feat/invented"} {
			badPR := github.PullDetail{
				Pull:           github.Pull{Number: pr1.Number, State: github.Open, Branch: badBranch, Base: "main", Head: head1},
				Mergeable:      &mergeable,
				MergeableState: "clean",
			}
			ok, _, _, err := e.checkPullMergeConditions(ctx, e.DB.Q(), nil, pRow, is1Row, repoID, "main", badPR, true, true, true, "")
			if err != nil || ok {
				t.Fatalf("expected merge check to refuse branch %q (ok=%v err=%v)", badBranch, ok, err)
			}
		}
		// End the author job before checking that an open PR on the neutral branch is mergeable.
		e.ok(e.RunnerEnd(ctx, f.ra, rj1.ID, RunnerEndInput{Attempt: rj1.Attempt, Outcome: "done"}))
		goodPR := github.PullDetail{
			Pull:           github.Pull{Number: pr1.Number, State: github.Open, Branch: rj1.Repo.Branch, Base: "main", Head: head1},
			Mergeable:      &mergeable,
			MergeableState: "clean",
		}
		if ok, reason, _, err := e.checkPullMergeConditions(ctx, e.DB.Q(), nil, pRow, is1Row, repoID, "main", goodPR, true, true, true, ""); err != nil || !ok {
			t.Fatalf("expected merge check to accept neutral branch %q: ok=%v reason=%q err=%v", rj1.Repo.Branch, ok, reason, err)
		}

		// Neutral-branch git actions stay queued for 2.2.1 runners.
		actID := store.NewID()
		now := e.clock().UnixMilli()
		e.sql(`INSERT INTO runner_git_actions (id, runner_id, repo_id, project_id, issue_id, agent_id, pr_number, kind, branch, target_branch, expected_head, target_sha, state, not_before, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, 'follow', ?, 'main', ?, 'def5678', 'queued', ?, ?, ?)`,
			actID, f.runner.ID, repoID, e.p.ID, is1.ID, f.bot.UserID, pr1.Number, rj1.Repo.Branch, head1, now, now, now)
		if pActOld := pollV("2.2.1", 0); len(pActOld.GitActions) != 0 {
			t.Fatalf("expected 2.2.1 runner not to claim neutral-branch git action, got %+v", pActOld.GitActions)
		}
		e.sql(`DELETE FROM runner_git_actions WHERE id = ?`, actID)

		// Merging the PR moves the issue to Done even without any key in branch, title, or text.
		repo.Merge(pr1.Number, "squash")
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		if e.load(is1.ID).StatusID != doneID {
			t.Fatalf("expected merged neutral-branch PR to finish issue")
		}

		// Fresh retries on public repo get -2, then -3.
		e.ok(e.RunnerEnd(ctx, f.ra, rj2.ID, RunnerEndInput{Attempt: rj2.Attempt, Outcome: "failed"}))
		retry2 := must(e.RetryJobWith(ctx, e.owner, rj2.ID, RetryJobInput{Fresh: true}))(t)
		if retry2.Branch != rj2.Repo.Branch+"-2" {
			t.Fatalf("expected first fresh retry branch %q, got %q", rj2.Repo.Branch+"-2", retry2.Branch)
		}
		pR2 := pollV("2.3.0", 1)
		if len(pR2.Jobs) != 1 || pR2.Jobs[0].Repo.Branch != rj2.Repo.Branch+"-2" {
			t.Fatalf("unexpected fresh retry handoff: %+v", pR2.Jobs)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, pR2.Jobs[0].ID, RunnerEndInput{Attempt: pR2.Jobs[0].Attempt, Outcome: "failed"}))
		retry3 := must(e.RetryJobWith(ctx, e.owner, pR2.Jobs[0].ID, RetryJobInput{Fresh: true}))(t)
		if retry3.Branch != rj2.Repo.Branch+"-3" {
			t.Fatalf("expected second fresh retry branch %q, got %q", rj2.Repo.Branch+"-3", retry3.Branch)
		}

		// Existing kura/<key> branch from 2.2.1 keeps its name in a public repo and works on 2.2.1.
		legacy := e.issue("Legacy branch", IssueInput{AssigneeID: &f.bot.UserID})
		legacyBranch := "kura/" + strings.ToLower(legacy.Key)
		e.sql(`UPDATE agent_jobs SET repo_id = ?, branch = ? WHERE issue_id = ?`, repoID, legacyBranch, legacy.ID)
		pLegacy := pollV("2.2.1", 1)
		if len(pLegacy.Jobs) != 1 || pLegacy.Jobs[0].Issue.ID != legacy.ID || pLegacy.Jobs[0].Repo.Branch != legacyBranch {
			t.Fatalf("expected legacy kura/<key> job to run on 2.2.1: %+v", pLegacy.Jobs)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, pLegacy.Jobs[0].ID, RunnerEndInput{Attempt: pLegacy.Jobs[0].Attempt, Outcome: "done"}))

		// Renaming project key keeps both legacy and neutral branches working.
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{Key: ptr("STAR")}))(t)
		if got, err := lastIssueBranch(ctx, e.DB.Q(), legacy.ID, repoID, "main"); err != nil || got != legacyBranch {
			t.Fatalf("project key rename lost legacy branch: %q err=%v", got, err)
		}
		if got, err := lastIssueBranch(ctx, e.DB.Q(), is2.ID, repoID, "main"); err != nil || got != rj2.Repo.Branch+"-3" {
			t.Fatalf("project key rename lost neutral branch: %q err=%v", got, err)
		}

		// Moving issues to another project keeps both legacy and neutral branches working.
		otherProj := e.project("Second", "BETA")
		e.sql(`INSERT INTO project_repos (id, project_id, repo_id, follows_releases, enabled_at, created_at) VALUES (?, ?, ?, FALSE, ?, ?)`,
			store.NewID(), otherProj.ID, repoID, now, now)
		must(e.TransferIssue(ctx, e.owner, legacy.ID, TransferInput{ProjectID: otherProj.ID}))(t)
		must(e.TransferIssue(ctx, e.owner, is2.ID, TransferInput{ProjectID: otherProj.ID}))(t)
		if got, err := lastIssueBranch(ctx, e.DB.Q(), legacy.ID, repoID, "main"); err != nil || got != legacyBranch {
			t.Fatalf("moving issue lost legacy branch: %q err=%v", got, err)
		}
		if got, err := lastIssueBranch(ctx, e.DB.Q(), is2.ID, repoID, "main"); err != nil || got != rj2.Repo.Branch+"-3" {
			t.Fatalf("moving issue lost neutral branch: %q err=%v", got, err)
		}
		if ok, err := isValidIssueBranch(ctx, e.DB.Q(), legacy.ID, repoID, "main", legacyBranch); err != nil || !ok {
			t.Fatalf("moved legacy branch must remain valid: ok=%v err=%v", ok, err)
		}
		if ok, err := isValidIssueBranch(ctx, e.DB.Q(), is2.ID, repoID, "main", rj2.Repo.Branch+"-3"); err != nil || !ok {
			t.Fatalf("moved neutral branch must remain valid: ok=%v err=%v", ok, err)
		}
	})
}

func TestCIJobAttemptLimitLeavesStartedQueuedJobAlone(t *testing.T) {
	for _, kind := range []string{"limit", "interrupt", "signed_out"} {
		t.Run(kind, func(t *testing.T) {
			each(t, func(t *testing.T, e *env) {
				ctx := t.Context()
				fake := githubtest.New()
				e.HTTP = fake.Client()
				f := e.runnerSetup("Box", worksForOwner)
				e.clock = fake.Now
				must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsCIAttempts: ptr(int64(1))}))(t)

				repo := fake.NewRepo("nova-works/rocket-"+kind, true)
				repo.LogRedirect(true)
				app := fake.NewApp("nova-works")
				instID := app.Install(repo)
				e.connected(app, instID, repo)

				is := e.issue("CI limit with started queued job "+kind, IssueInput{AssigneeID: &f.bot.UserID})
				curInst := "inst-1"
				rj := f.handoffOne(curInst)
				repo.Branch(rj.Repo.Branch, "main")
				head1 := repo.Commit(rj.Repo.Branch, "bot", "First try")
				pr := must(e.RunnerPullRequest(ctx, f.ra, rj.ID, RunnerPullRequestInput{
					Attempt: rj.Attempt, Branch: rj.Repo.Branch, Head: head1, Title: is.Key + " First try", Body: "",
				}))(t)
				e.ok(e.RunnerEnd(ctx, f.ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: "done"}))

				// First CI failure (1/1) creates the ci job.
				suite1 := repo.AddCheckSuite(head1, "completed", "failure")
				repo.AddCheckRun(suite1, "ci", "completed", "failure", "")
				e.sql(`UPDATE git_repos SET next_read_at = 0`)
				e.ok(e.ReadGitRepos(ctx))

				ci := f.handoffOne(curInst)
				if ci.Reason != "ci" || ci.Attempt != 1 {
					t.Fatalf("expected ci job on attempt 1, got %+v", ci)
				}
				f.poll(curInst, []RunnerRunningRef{{Job: ci.ID, Attempt: ci.Attempt}}, 0)

				// Commit a newer head before the ci job gets requeued.
				head2 := repo.Commit(rj.Repo.Branch, "bot", "Second try")
				repo.SetPullHead(pr.Number, head2)
				e.sql(`INSERT INTO agent_job_pushes (issue_id, repo_id, pr_number, head_sha, agent_id, created_at)
					SELECT ?, id, ?, ?, ?, ? FROM git_repos WHERE external_id = ?`, is.ID, pr.Number, head2, f.bot.UserID, fake.Now().UnixMilli(), repo.ID())

				wantReason := "limit"
				switch kind {
				case "limit":
					until := fake.Now().Add(time.Hour).UnixMilli()
					e.ok(e.RunnerEnd(ctx, f.ra, ci.ID, RunnerEndInput{Attempt: ci.Attempt, Outcome: "limit", Detail: "usage cap", Until: &until}))
				case "interrupt":
					wantReason = "resume"
					curInst = "inst-2"
					f.poll(curInst, nil, 0)
				case "signed_out":
					wantReason = "ci"
					e.ok(e.RunnerEnd(ctx, f.ra, ci.ID, RunnerEndInput{Attempt: ci.Attempt, Outcome: "signed_out", Detail: "signed out"}))
				}

				var mid struct {
					State           string `db:"state"`
					Reason          string `db:"reason"`
					IgnoresBlockers bool   `db:"ignores_blockers"`
					Attempt         int64  `db:"attempt"`
					HandedAt        *int64 `db:"handed_at"`
				}
				e.ok(e.DB.Q().Get(ctx, &mid, `SELECT state, reason, ignores_blockers, attempt, handed_at FROM agent_jobs WHERE id = ?`, ci.ID))
				if mid.State != jobQueued || mid.Reason != wantReason || !mid.IgnoresBlockers || mid.Attempt != 1 || mid.HandedAt != nil {
					t.Fatalf("%s: expected queued unhanded job with reason=%s ignores_blockers=true attempt=1, got %+v", kind, wantReason, mid)
				}

				// CI fails on the newer head while attempts (1/1) are used up: keep the queued job and record a limit event.
				suite2 := repo.AddCheckSuite(head2, "completed", "failure")
				repo.AddCheckRun(suite2, "ci", "completed", "failure", "")
				e.sql(`UPDATE git_repos SET next_read_at = 0`)
				e.ok(e.ReadGitRepos(ctx))

				var after struct {
					State  string `db:"state"`
					Reason string `db:"reason"`
					Detail string `db:"detail"`
				}
				e.ok(e.DB.Q().Get(ctx, &after, `SELECT state, reason, detail FROM agent_jobs WHERE id = ?`, ci.ID))
				if after.State != jobQueued || after.Reason != wantReason {
					t.Fatalf("%s: expected queued job untouched by CI attempt limit, got %+v", kind, after)
				}
				if n := e.count(`SELECT COUNT(*) FROM agent_pr_events WHERE issue_id = ? AND head_sha = ? AND kind = 'limit' AND job_id = ?`, is.ID, head2, ci.ID); n != 1 {
					t.Fatalf("%s: expected 1 limit event recorded for head2, got %d", kind, n)
				}
			})
		})
	}
}
