package service

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/github/githubtest"
	"github.com/emresimseeek/kura/internal/store"
)

func TestStackStartsOnGreenBlockerLimitsDepthAndStopsOnClose(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		e.HTTP = fake.Client()
		f := e.runnerSetup("Box", worksForOwner)
		e.clock = fake.Now

		// Default off: blocked issue waits even when blocker PR is green.
		proj := must(e.Project(ctx, e.owner, e.p.ID))(t)
		if proj.AgentsStack {
			t.Fatal("expected agents_stack off by default")
		}

		repo := fake.NewRepo("nova-works/rocket", true)
		app := fake.NewApp("nova-works")
		instID := app.Install(repo)
		_, repoID, _ := e.connected(app, instID, repo)

		is1 := e.issue("Step 1", IssueInput{AssigneeID: &f.bot.UserID})
		rj1 := f.handoffOne("inst-1")
		repo.Branch(rj1.Repo.Branch, "main")
		h1 := repo.Commit(rj1.Repo.Branch, "bot", "Step 1")
		pr1 := must(e.RunnerPullRequest(ctx, f.ra, rj1.ID, RunnerPullRequestInput{
			Attempt: rj1.Attempt, Branch: rj1.Repo.Branch, Head: h1, Title: is1.Key + " Step 1", Body: "Done",
		}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, rj1.ID, RunnerEndInput{Attempt: rj1.Attempt, Outcome: "done"}))
		s1 := repo.AddCheckSuite(h1, "completed", "success")
		repo.AddCheckRun(s1, "ci", "completed", "success", "")
		repo.Build(h1, "SUCCESS")
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))

		is2 := e.issue("Step 2", IssueInput{AssigneeID: &f.bot.UserID})
		e.sql(`INSERT INTO issue_links (id, kind, source_id, target_id, created_at) VALUES (?, 'blocks', ?, ?, ?)`,
			"lnk-1-2", is1.ID, is2.ID, fake.Now().UnixMilli())
		e.ok(e.refreshIssueWaitTx(ctx, is2.ID))
		if pOff := f.poll("inst-1", nil, 1); len(pOff.Jobs) != 0 {
			t.Fatal("expected blocked issue to wait when agents_stack is off")
		}

		// Enable agents_stack on a legacy project (auto-merge without reviewer).
		e.sql(`UPDATE projects SET agents_merge_reviewed = FALSE WHERE id = ?`, e.p.ID)
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{
			AgentsStack:  ptr(true),
			AgentsRights: ptr(rightsFull),
			AgentsMerge:  ptr(mergeAuto),
		}))(t)
		e.ok(e.refreshIssueWaitTx(ctx, is2.ID))
		rj2 := f.handoffOne("inst-1")
		if rj2.Issue.ID != is2.ID || rj2.Repo == nil || rj2.Repo.BaseBranch != rj1.Repo.Branch {
			t.Fatalf("expected step 2 stacked on %s, got %+v", rj1.Repo.Branch, rj2.Repo)
		}
		repo.Branch(rj2.Repo.Branch, rj1.Repo.Branch)
		h2 := repo.Commit(rj2.Repo.Branch, "bot", "Step 2")
		pr2 := must(e.RunnerPullRequest(ctx, f.ra, rj2.ID, RunnerPullRequestInput{
			Attempt: rj2.Attempt, Branch: rj2.Repo.Branch, Head: h2, Title: is2.Key + " Step 2", Body: "Done",
		}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, rj2.ID, RunnerEndInput{Attempt: rj2.Attempt, Outcome: "done"}))
		s2 := repo.AddCheckSuite(h2, "completed", "success")
		repo.AddCheckRun(s2, "ci", "completed", "success", "")
		repo.Build(h2, "SUCCESS")
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))

		// Step 2 must NEVER merge before step 1.
		if repo.MergedMethod(pr2.Number) != "" {
			t.Fatal("expected stacked PR #2 not to merge before blocker PR #1")
		}

		// Step 3 starts on step 2 (depth 3 allowed); step 4 waits (max 3 steps).
		is3 := e.issue("Step 3", IssueInput{AssigneeID: &f.bot.UserID})
		e.sql(`INSERT INTO issue_links (id, kind, source_id, target_id, created_at) VALUES (?, 'blocks', ?, ?, ?)`,
			"lnk-2-3", is2.ID, is3.ID, fake.Now().UnixMilli())
		e.ok(e.refreshIssueWaitTx(ctx, is3.ID))
		rj3 := f.handoffOne("inst-1")
		if rj3.Issue.ID != is3.ID || rj3.Repo == nil || rj3.Repo.BaseBranch != rj2.Repo.Branch {
			t.Fatalf("expected step 3 stacked on %s, got %+v", rj2.Repo.Branch, rj3.Repo)
		}
		repo.Branch(rj3.Repo.Branch, rj2.Repo.Branch)
		h3 := repo.Commit(rj3.Repo.Branch, "bot", "Step 3")
		must(e.RunnerPullRequest(ctx, f.ra, rj3.ID, RunnerPullRequestInput{
			Attempt: rj3.Attempt, Branch: rj3.Repo.Branch, Head: h3, Title: is3.Key + " Step 3", Body: "Done",
		}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, rj3.ID, RunnerEndInput{Attempt: rj3.Attempt, Outcome: "done"}))
		s3 := repo.AddCheckSuite(h3, "completed", "success")
		repo.AddCheckRun(s3, "ci", "completed", "success", "")
		repo.Build(h3, "SUCCESS")
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))

		is4 := e.issue("Step 4", IssueInput{AssigneeID: &f.bot.UserID})
		e.sql(`INSERT INTO issue_links (id, kind, source_id, target_id, created_at) VALUES (?, 'blocks', ?, ?, ?)`,
			"lnk-3-4", is3.ID, is4.ID, fake.Now().UnixMilli())
		e.ok(e.refreshIssueWaitTx(ctx, is4.ID))
		if p4 := f.poll("inst-1", nil, 1); len(p4.Jobs) != 0 {
			t.Fatalf("expected step 4 to wait beyond maxStackDepth=3, got %+v", p4.Jobs)
		}

		// Closing blocker PR #1 without merging stops upper PR #2 and emits issue.stack_base_closed.
		e.sql(`UPDATE git_changes SET state = 'closed' WHERE repo_id = ? AND number = ?`, repoID, pr1.Number)
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		if e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'issue.stack_base_closed'`, is2.ID) != 1 {
			t.Fatal("expected issue.stack_base_closed on upper issue")
		}
		if det2 := must(e.Issue(ctx, e.owner, is2.ID))(t); det2.AgentState == nil || !strings.EqualFold(*det2.AgentState, agentWaiting) {
			t.Fatalf("expected upper issue agent_state=waiting after blocker closed, got %v", det2.AgentState)
		}
	})
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

func TestStackRetargetAcceptedRefusedAndConflictOnce(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		var patchAccepted bool
		var patchCalls []string
		baseRT := fake.Client().Transport
		e.HTTP = &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.Method == http.MethodPatch && strings.Contains(r.URL.Path, "/pulls/") {
					var body struct {
						Base string `json:"base"`
					}
					raw, _ := io.ReadAll(r.Body)
					_ = json.Unmarshal(raw, &body)
					patchCalls = append(patchCalls, r.URL.Path+"="+body.Base)
					if !patchAccepted {
						return &http.Response{
							StatusCode: http.StatusUnprocessableEntity,
							Header:     http.Header{"Content-Type": {"application/json"}},
							Body:       io.NopCloser(strings.NewReader(`{"message":"base update refused"}`)),
						}, nil
					}
					resp := fmt.Sprintf(`{"number":%s,"base":{"ref":%q}}`, r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:], body.Base)
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": {"application/json"}},
						Body:       io.NopCloser(bytes.NewBufferString(resp)),
					}, nil
				}
				return baseRT.RoundTrip(r)
			}),
		}
		f := e.runnerSetup("Box", worksForOwner)
		e.clock = fake.Now
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsStack: ptr(true), AgentsRights: ptr(rightsPullRequest)}))(t)

		repo := fake.NewRepo("nova-works/rocket", true)
		app := fake.NewApp("nova-works")
		instID := app.Install(repo)
		_, repoID, _ := e.connected(app, instID, repo)

		is1 := e.issue("Lower", IssueInput{AssigneeID: &f.bot.UserID})
		rj1 := f.handoffOne("inst-1")
		repo.Branch(rj1.Repo.Branch, "main")
		h1 := repo.Commit(rj1.Repo.Branch, "bot", "Lower")
		pr1 := must(e.RunnerPullRequest(ctx, f.ra, rj1.ID, RunnerPullRequestInput{
			Attempt: rj1.Attempt, Branch: rj1.Repo.Branch, Head: h1, Title: is1.Key + " Lower", Body: "Done",
		}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, rj1.ID, RunnerEndInput{Attempt: rj1.Attempt, Outcome: "done"}))
		s1 := repo.AddCheckSuite(h1, "completed", "success")
		repo.AddCheckRun(s1, "ci", "completed", "success", "")
		repo.Build(h1, "SUCCESS")
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))

		is2 := e.issue("Upper", IssueInput{AssigneeID: &f.bot.UserID})
		e.sql(`INSERT INTO issue_links (id, kind, source_id, target_id, created_at) VALUES ('lnk-r1', 'blocks', ?, ?, ?)`, is1.ID, is2.ID, fake.Now().UnixMilli())
		e.ok(e.refreshIssueWaitTx(ctx, is2.ID))
		rj2 := f.handoffOne("inst-1")
		repo.Branch(rj2.Repo.Branch, rj1.Repo.Branch)
		h2 := repo.Commit(rj2.Repo.Branch, "bot", "Upper")
		pr2 := must(e.RunnerPullRequest(ctx, f.ra, rj2.ID, RunnerPullRequestInput{
			Attempt: rj2.Attempt, Branch: rj2.Repo.Branch, Head: h2, Title: is2.Key + " Upper", Body: "Done",
		}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, rj2.ID, RunnerEndInput{Attempt: rj2.Attempt, Outcome: "done"}))

		// Merge lower PR into main -> retarget queued.
		repo.Merge(pr1.Number, "squash")
		mainAfter := repo.BranchHead("main")
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))

		// Conflict for (h2, mainAfter) wakes the agent and queues no second action for the same pair.
		pConf := f.poll("inst-1", nil, 1)
		if len(pConf.GitActions) != 1 || pConf.GitActions[0].Kind != "retarget" {
			t.Fatalf("expected 1 retarget action, got %+v", pConf.GitActions)
		}
		e.ok(e.RunnerGitActionResult(ctx, f.ra, pConf.GitActions[0].ID, RunnerGitActionResultInput{
			Status: "conflict", HeadOID: h2, TargetOID: mainAfter, ConflictFiles: []string{"a.go"},
		}))
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		if n := e.count(`SELECT COUNT(*) FROM runner_git_actions WHERE pr_number = ? AND kind = 'retarget'`, pr2.Number); n != 1 {
			t.Fatalf("expected no second retarget action after conflict for same head/target, got %d", n)
		}

		// Force a retarget action for "merged" when GitHub refuses -> base_* stays intact.
		e.sql(`DELETE FROM runner_git_actions WHERE pr_number = ?`, pr2.Number)
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		pRef := f.poll("inst-1", nil, 1)
		if len(pRef.GitActions) != 1 {
			t.Fatalf("expected retarget action, got %+v", pRef.GitActions)
		}
		mergedH2 := repo.Commit(rj2.Repo.Branch, "bot", "Merge main")
		repo.SetPullHead(pr2.Number, mergedH2)
		patchAccepted = false
		e.ok(e.RunnerGitActionResult(ctx, f.ra, pRef.GitActions[0].ID, RunnerGitActionResultInput{
			Status: "merged", HeadOID: mergedH2, TargetOID: mainAfter,
		}))
		if len(patchCalls) != 1 || !strings.HasSuffix(patchCalls[0], "/pulls/"+strconv.FormatInt(pr2.Number, 10)+"=main") {
			t.Fatalf("expected PATCH base=main attempt, got %+v", patchCalls)
		}
		if e.count(`SELECT COUNT(*) FROM agent_pulls WHERE repo_id = ? AND pr_number = ? AND base_pr_number IS NOT NULL`, repoID, pr2.Number) != 1 {
			t.Fatal("expected base_* kept when GitHub refused UpdatePullBase")
		}

		// Next visit tries again; when GitHub accepts up_to_date retarget, base_* clears and git_changes.base becomes main.
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		pAcc := f.poll("inst-1", nil, 1)
		if len(pAcc.GitActions) != 1 || pAcc.GitActions[0].Kind != "retarget" {
			t.Fatalf("expected retarget retried after refusal, got %+v", pAcc.GitActions)
		}
		patchAccepted = true
		e.ok(e.RunnerGitActionResult(ctx, f.ra, pAcc.GitActions[0].ID, RunnerGitActionResultInput{
			Status: "up_to_date", HeadOID: mergedH2, TargetOID: mainAfter,
		}))
		if len(patchCalls) != 2 {
			t.Fatalf("expected 2 PATCH calls, got %+v", patchCalls)
		}
		if e.count(`SELECT COUNT(*) FROM agent_pulls WHERE repo_id = ? AND pr_number = ? AND base_pr_number IS NULL AND base_branch = '' AND base_head_sha = ''`, repoID, pr2.Number) != 1 {
			t.Fatal("expected base_* cleared after GitHub accepted retarget")
		}
		if e.count(`SELECT COUNT(*) FROM git_changes WHERE repo_id = ? AND number = ? AND base = 'main'`, repoID, pr2.Number) != 1 {
			t.Fatal("expected git_changes.base updated to main after GitHub accepted retarget")
		}
	})
}

func TestLaterBlockerDoesNotBecomeTheBaseOfAnOpenPullRequest(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		e.HTTP = fake.Client()
		f := e.runnerSetup("Box", worksForOwner)
		e.clock = fake.Now
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsStack: ptr(true), AgentsRights: ptr(rightsPullRequest)}))(t)
		repo := fake.NewRepo("nova-works/rocket", true)
		app := fake.NewApp("nova-works")
		e.connected(app, app.Install(repo), repo)

		open := func(title string) (IssueDetail, RunnerJob) {
			is := e.issue(title, IssueInput{AssigneeID: &f.bot.UserID})
			rj := f.handoffOne("inst-1")
			repo.Branch(rj.Repo.Branch, "main")
			head := repo.Commit(rj.Repo.Branch, "bot", title)
			must(e.RunnerPullRequest(ctx, f.ra, rj.ID, RunnerPullRequestInput{
				Attempt: rj.Attempt, Branch: rj.Repo.Branch, Head: head, Title: title, Body: "Done",
			}))(t)
			e.ok(e.RunnerEnd(ctx, f.ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: "done"}))
			repo.AddCheckRun(repo.AddCheckSuite(head, "completed", "success"), "ci", "completed", "success", "")
			repo.Build(head, "SUCCESS")
			return is, rj
		}
		blocker, _ := open("Repairs the build")
		is, first := open("Has a pull request")
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		must(e.LinkIssue(ctx, e.owner, blocker.ID, "blocks", is.ID))(t)

		must(e.AddComment(ctx, e.owner, is.ID, "", "Please take the main branch in", ""))(t)
		next := f.handoffOne("inst-1")
		if next.Issue.ID != is.ID || next.Repo.Branch != first.Repo.Branch || next.Repo.BaseBranch != "" {
			t.Fatalf("expected the branch %q to stay on main, got issue=%s branch=%q base=%q", first.Repo.Branch, next.Issue.Key, next.Repo.Branch, next.Repo.BaseBranch)
		}
	})
}

func TestPullRequestWhenTheBaseWasMergedAndDeleted(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		refuseAll := false
		wire := fake.Client().Transport
		e.HTTP = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if refuseAll && r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/pulls") {
				return &http.Response{StatusCode: http.StatusUnprocessableEntity, Header: http.Header{"Content-Type": {"application/json"}},
					Body: io.NopCloser(strings.NewReader(`{"message":"Validation Failed"}`))}, nil
			}
			return wire.RoundTrip(r)
		})}
		f := e.runnerSetup("Box", worksForOwner)
		e.clock = fake.Now
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsStack: ptr(true), AgentsRights: ptr(rightsPullRequest)}))(t)
		repo := fake.NewRepo("nova-works/rocket", true)
		app := fake.NewApp("nova-works")
		_, repoID, _ := e.connected(app, app.Install(repo), repo)

		is1 := e.issue("Lower", IssueInput{AssigneeID: &f.bot.UserID})
		rj1 := f.handoffOne("inst-1")
		repo.Branch(rj1.Repo.Branch, "main")
		h1 := repo.Commit(rj1.Repo.Branch, "bot", "Lower")
		pr1 := must(e.RunnerPullRequest(ctx, f.ra, rj1.ID, RunnerPullRequestInput{
			Attempt: rj1.Attempt, Branch: rj1.Repo.Branch, Head: h1, Title: "Lower", Body: "Done",
		}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, rj1.ID, RunnerEndInput{Attempt: rj1.Attempt, Outcome: "done"}))
		suite := repo.AddCheckSuite(h1, "completed", "success")
		repo.AddCheckRun(suite, "ci", "completed", "success", "")
		repo.Build(h1, "SUCCESS")
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))

		is2 := e.issue("Upper", IssueInput{AssigneeID: &f.bot.UserID})
		e.sql(`INSERT INTO issue_links (id, kind, source_id, target_id, created_at) VALUES ('lnk-gone', 'blocks', ?, ?, ?)`, is1.ID, is2.ID, fake.Now().UnixMilli())
		e.ok(e.refreshIssueWaitTx(ctx, is2.ID))
		rj2 := f.handoffOne("inst-1")
		if rj2.Repo.BaseBranch != rj1.Repo.Branch {
			t.Fatalf("expected the second job on top of the first, got base %q", rj2.Repo.BaseBranch)
		}
		repo.Branch(rj2.Repo.Branch, rj1.Repo.Branch)
		h2 := repo.Commit(rj2.Repo.Branch, "bot", "Upper")
		in := RunnerPullRequestInput{Attempt: rj2.Attempt, Branch: rj2.Repo.Branch, Head: h2, Title: "Upper", Body: "Done"}

		// The lower one is merged while the second agent works.
		repo.Merge(pr1.Number, "squash")
		repo.DeleteBranch(rj1.Repo.Branch)

		refuseAll = true
		e.refused(skip(e.RunnerPullRequest(ctx, f.ra, rj2.ID, in)), "git_refused")
		refuseAll = false

		pr2 := must(e.RunnerPullRequest(ctx, f.ra, rj2.ID, in))(t)
		if n := e.count(`SELECT COUNT(*) FROM git_changes WHERE repo_id = ? AND number = ? AND base = 'main'`, repoID, pr2.Number); n != 1 {
			t.Fatal("expected the pull request on main")
		}
		if n := e.count(`SELECT COUNT(*) FROM agent_pulls WHERE repo_id = ? AND pr_number = ? AND base_pr_number IS NULL`, repoID, pr2.Number); n != 1 {
			t.Fatal("expected no pull request below it any more")
		}
	})
}

func TestRunnerPullRequestKeepsRecordedBaseAndCrossRepoWait(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		e.HTTP = fake.Client()
		f := e.runnerSetup("Box", worksForOwner)
		e.clock = fake.Now
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsStack: ptr(true)}))(t)

		repo1 := fake.NewRepo("nova-works/rocket", true)
		repo2 := fake.NewRepo("nova-works/engine", true)
		app := fake.NewApp("nova-works")
		inst1 := app.Install(repo1, repo2)
		accountID, repo1ID, _ := e.connected(app, inst1, repo1)
		repo2ID := store.NewID()
		now := fake.Now().UnixMilli()
		e.sql(`INSERT INTO git_repos (id, workspace_id, account_id, external_id, name, default_branch, next_read_at, created_at) VALUES (?, ?, ?, ?, ?, 'main', ?, ?)`,
			repo2ID, e.ws.ID, accountID, repo2.ID(), repo2.Name(), now, now)
		e.sql(`INSERT INTO project_repos (id, project_id, repo_id, follows_releases, enabled_at, created_at) VALUES (?, ?, ?, FALSE, ?, ?)`, store.NewID(), e.p.ID, repo2ID, now, now)

		// Lower PR lives in repo1.
		is1 := e.issue("Lower R1", IssueInput{AssigneeID: &f.bot.UserID})
		must(e.UpdateIssue(ctx, e.owner, is1.ID, IssueInput{RepoID: &repo1ID}))(t)
		rj1 := f.handoffOne("inst-1")
		repo1.Branch(rj1.Repo.Branch, "main")
		h1 := repo1.Commit(rj1.Repo.Branch, "bot", "Lower")
		must(e.RunnerPullRequest(ctx, f.ra, rj1.ID, RunnerPullRequestInput{
			Attempt: rj1.Attempt, Branch: rj1.Repo.Branch, Head: h1, Title: is1.Key + " Lower", Body: "Done",
		}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, rj1.ID, RunnerEndInput{Attempt: rj1.Attempt, Outcome: "done"}))
		s1 := repo1.AddCheckSuite(h1, "completed", "success")
		repo1.AddCheckRun(s1, "ci", "completed", "success", "")
		repo1.Build(h1, "SUCCESS")
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))

		// Blocker's PR is in repo1 while blocked issue targets repo2 -> stackBlockerFor waits.
		isOther := e.issue("Blocked R2", IssueInput{AssigneeID: &f.bot.UserID})
		must(e.UpdateIssue(ctx, e.owner, isOther.ID, IssueInput{RepoID: &repo2ID}))(t)
		e.sql(`INSERT INTO issue_links (id, kind, source_id, target_id, created_at) VALUES ('lnk-xrepo', 'blocks', ?, ?, ?)`, is1.ID, isOther.ID, fake.Now().UnixMilli())
		e.ok(e.refreshIssueWaitTx(ctx, isOther.ID))
		if p := f.poll("inst-1", nil, 1); len(p.Jobs) != 0 {
			t.Fatalf("expected cross-repo blocked issue to wait, got %+v", p.Jobs)
		}

		// Same repo stacked issue opens PR on rj1.Repo.Branch; even if agent_jobs base changes,
		// RunnerPullRequest uses the recorded base of the open PR in agent_pulls.
		is2 := e.issue("Upper R1", IssueInput{AssigneeID: &f.bot.UserID})
		must(e.UpdateIssue(ctx, e.owner, is2.ID, IssueInput{RepoID: &repo1ID}))(t)
		e.sql(`INSERT INTO issue_links (id, kind, source_id, target_id, created_at) VALUES ('lnk-srepo', 'blocks', ?, ?, ?)`, is1.ID, is2.ID, fake.Now().UnixMilli())
		e.ok(e.refreshIssueWaitTx(ctx, is2.ID))
		rj2 := f.handoffOne("inst-1")
		repo1.Branch(rj2.Repo.Branch, rj1.Repo.Branch)
		h2 := repo1.Commit(rj2.Repo.Branch, "bot", "Upper")
		pr2 := must(e.RunnerPullRequest(ctx, f.ra, rj2.ID, RunnerPullRequestInput{
			Attempt: rj2.Attempt, Branch: rj2.Repo.Branch, Head: h2, Title: is2.Key + " Upper", Body: "Done",
		}))(t)
		var gotBase string
		e.ok(e.DB.Q().Get(ctx, &gotBase, `SELECT base FROM git_changes WHERE repo_id = ? AND number = ?`, repo1ID, pr2.Number))
		if gotBase != rj1.Repo.Branch {
			t.Fatalf("expected initial PR base %s, got %s", rj1.Repo.Branch, gotBase)
		}
		// Change recorded open PR base in DB to custom-base and clear job base_branch ->
		// RunnerPullRequest sends custom-base when opening/updating the PR.
		repo1.Branch("custom-base", "main")
		e.sql(`UPDATE agent_pulls SET base_branch = 'custom-base' WHERE repo_id = ? AND pr_number = ?`, repo1ID, pr2.Number)
		e.sql(`UPDATE agent_jobs SET base_branch = '', base_pr_number = NULL, base_head_sha = '' WHERE id = ?`, rj2.ID)
		e.sql(`UPDATE git_changes SET state = 'open' WHERE repo_id = ? AND number = ?`, repo1ID, pr2.Number)
		pr2Again := must(e.RunnerPullRequest(ctx, f.ra, rj2.ID, RunnerPullRequestInput{
			Attempt: rj2.Attempt, Branch: rj2.Repo.Branch, Head: h2, Title: is2.Key + " Upper", Body: "Updated",
		}))(t)
		var gotBaseAgain string
		e.ok(e.DB.Q().Get(ctx, &gotBaseAgain, `SELECT base FROM git_changes WHERE repo_id = ? AND number = ?`, repo1ID, pr2Again.Number))
		if gotBaseAgain != "custom-base" {
			t.Fatalf("expected RunnerPullRequest to use recorded base custom-base, got %q", gotBaseAgain)
		}
		if e.count(`SELECT COUNT(*) FROM agent_pulls WHERE repo_id = ? AND pr_number = ? AND base_branch = 'custom-base'`, repo1ID, pr2Again.Number) != 1 {
			t.Fatal("expected recorded base_branch kept on RunnerPullRequest")
		}
	})
}

func TestStackSecondHandoffKeepsFirstBaseHeadSHA(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		e.HTTP = fake.Client()
		f := e.runnerSetup("Box", worksForOwner)
		e.clock = fake.Now
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsStack: ptr(true)}))(t)

		repo := fake.NewRepo("nova-works/rocket", true)
		app := fake.NewApp("nova-works")
		instID := app.Install(repo)
		e.connected(app, instID, repo)

		is1 := e.issue("Base PR", IssueInput{AssigneeID: &f.bot.UserID})
		rj1 := f.handoffOne("inst-1")
		repo.Branch(rj1.Repo.Branch, "main")
		h1 := repo.Commit(rj1.Repo.Branch, "bot", "Base 1")
		pr1 := must(e.RunnerPullRequest(ctx, f.ra, rj1.ID, RunnerPullRequestInput{
			Attempt: rj1.Attempt, Branch: rj1.Repo.Branch, Head: h1, Title: is1.Key + " Base", Body: "Done",
		}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, rj1.ID, RunnerEndInput{Attempt: rj1.Attempt, Outcome: "done"}))
		s1 := repo.AddCheckSuite(h1, "completed", "success")
		repo.AddCheckRun(s1, "ci", "completed", "success", "")
		repo.Build(h1, "SUCCESS")
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))

		is2 := e.issue("Stacked", IssueInput{AssigneeID: &f.bot.UserID})
		e.sql(`INSERT INTO issue_links (id, kind, source_id, target_id, created_at) VALUES ('lnk-h', 'blocks', ?, ?, ?)`, is1.ID, is2.ID, fake.Now().UnixMilli())
		e.ok(e.refreshIssueWaitTx(ctx, is2.ID))

		// First handoff records h1.
		rj2 := f.handoffOne("inst-1")
		var baseSHA1 string
		e.ok(e.DB.Q().Get(ctx, &baseSHA1, `SELECT base_head_sha FROM agent_jobs WHERE id = ?`, rj2.ID))
		if baseSHA1 != h1 {
			t.Fatalf("expected initial base_head_sha %s, got %s", h1, baseSHA1)
		}

		// Lower PR moves to h1b before the second handoff (e.g. lost ack / redeliver).
		h1b := repo.Commit(rj1.Repo.Branch, "bot", "Base 2")
		repo.SetPullHead(pr1.Number, h1b)
		s1b := repo.AddCheckSuite(h1b, "completed", "success")
		repo.AddCheckRun(s1b, "ci", "completed", "success", "")
		repo.Build(h1b, "SUCCESS")
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))

		p2 := f.poll("inst-1", nil, 1)
		if len(p2.Jobs) != 1 || p2.Jobs[0].ID != rj2.ID {
			t.Fatalf("expected same stacked job redelivered, got %+v", p2.Jobs)
		}
		var baseSHA2 string
		e.ok(e.DB.Q().Get(ctx, &baseSHA2, `SELECT base_head_sha FROM agent_jobs WHERE id = ?`, rj2.ID))
		if baseSHA2 != h1 {
			t.Fatalf("expected base_head_sha to stay %s after lower PR moved to %s, got %s", h1, h1b, baseSHA2)
		}
	})
}

func TestStackAndFollowFailureRetryBounds(t *testing.T) {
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

		// Follow failure: red suite + behind + runner answers failed -> next look queues ci wake and no second follow for same commits.
		is := e.issue("Follow fail", IssueInput{AssigneeID: &f.bot.UserID})
		rj := f.handoffOne("inst-1")
		repo.Branch(rj.Repo.Branch, "main")
		h1 := repo.Commit(rj.Repo.Branch, "bot", "Change")
		pr := must(e.RunnerPullRequest(ctx, f.ra, rj.ID, RunnerPullRequestInput{
			Attempt: rj.Attempt, Branch: rj.Repo.Branch, Head: h1, Title: is.Key + " Follow fail", Body: "Done",
		}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: "done"}))
		main2 := repo.Commit("main", "alice", "Move main 2")
		sRed := repo.AddCheckSuite(h1, "completed", "failure")
		repo.AddCheckRun(sRed, "ci", "completed", "failure", "")
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		fake.Pass(followDebounce + time.Second)
		p1 := f.poll("inst-1", nil, 1)
		if len(p1.GitActions) != 1 || p1.GitActions[0].TargetSHA != main2 {
			t.Fatalf("expected follow action for %s, got %+v", main2, p1.GitActions)
		}
		e.ok(e.RunnerGitActionResult(ctx, f.ra, p1.GitActions[0].ID, RunnerGitActionResultInput{Status: "failed", Detail: "git error"}))

		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		if e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND reason = 'ci' AND state = 'queued'`, is.ID) != 1 {
			t.Fatal("expected ci wake after follow action failed")
		}
		if e.count(`SELECT COUNT(*) FROM runner_git_actions WHERE pr_number = ? AND kind = 'follow' AND target_sha = ?`, pr.Number, main2) != 1 {
			t.Fatal("expected no second follow action for same commits")
		}

		// A new head of the default branch queues follow again (with a fresh failing suite under agents_follow=needed).
		e.sql(`DELETE FROM agent_jobs WHERE issue_id = ? AND state = 'queued'`, is.ID)
		main3 := repo.Commit("main", "alice", "Move main 3")
		sRed2 := repo.AddCheckSuite(h1, "completed", "failure")
		repo.AddCheckRun(sRed2, "ci", "completed", "failure", "")
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		if e.count(`SELECT COUNT(*) FROM runner_git_actions WHERE pr_number = ? AND kind = 'follow' AND target_sha = ? AND state = 'queued'`, pr.Number, main3) != 1 {
			t.Fatal("expected follow queued again for new default head")
		}

		// A stack action is tried maxStackTries (3) times then stops.
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsStack: ptr(true)}))(t)
		e.sql(`DELETE FROM runner_git_actions`)
		sIs := e.issue("Stack retry", IssueInput{AssigneeID: &f.bot.UserID})
		sRJ := f.handoffOne("inst-1")
		repo.Branch(sRJ.Repo.Branch, "main")
		sh := repo.Commit(sRJ.Repo.Branch, "bot", "Stack")
		spr := must(e.RunnerPullRequest(ctx, f.ra, sRJ.ID, RunnerPullRequestInput{
			Attempt: sRJ.Attempt, Branch: sRJ.Repo.Branch, Head: sh, Title: sIs.Key + " Stack", Body: "Done",
		}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, sRJ.ID, RunnerEndInput{Attempt: sRJ.Attempt, Outcome: "done"}))
		proj := must(e.Project(ctx, e.owner, e.p.ID))(t).Project
		var gr gitRepo
		e.ok(e.DB.Q().Get(ctx, &gr, `SELECT * FROM git_repos WHERE id = ?`, repoID))
		iss := must(e.Issue(ctx, e.owner, sIs.ID))(t).Issue
		for try := range maxStackTries {
			var queued bool
			e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
				var err error
				queued, err = e.queueStackAction(ctx, q, proj, iss, gr, spr.Number, sRJ.Repo.Branch, "retarget", "main", sh, main3, h1, f.bot.UserID, true)
				return err
			}))
			if !queued {
				t.Fatalf("expected stack try %d to queue", try+1)
			}
			p := f.poll("inst-1", nil, 1)
			if len(p.GitActions) != 1 {
				t.Fatalf("expected stack action on try %d, got %+v", try+1, p.GitActions)
			}
			e.ok(e.RunnerGitActionResult(ctx, f.ra, p.GitActions[0].ID, RunnerGitActionResultInput{Status: "failed", Detail: "transient"}))
		}
		var queued4 bool
		e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
			var err error
			queued4, err = e.queueStackAction(ctx, q, proj, iss, gr, spr.Number, sRJ.Repo.Branch, "retarget", "main", sh, main3, h1, f.bot.UserID, true)
			return err
		}))
		if queued4 {
			t.Fatal("expected stack action refused after 3 failed tries")
		}
	})
}

func TestStackLowerMergedIntoNonDefaultWaits(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		e.HTTP = fake.Client()
		f := e.runnerSetup("Box", worksForOwner)
		e.clock = fake.Now
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsStack: ptr(true)}))(t)

		repo := fake.NewRepo("nova-works/rocket", true)
		app := fake.NewApp("nova-works")
		instID := app.Install(repo)
		e.connected(app, instID, repo)

		// Step 1 PR targets main (not merged yet).
		is1 := e.issue("Step 1", IssueInput{AssigneeID: &f.bot.UserID})
		rj1 := f.handoffOne("inst-1")
		repo.Branch(rj1.Repo.Branch, "main")
		h1 := repo.Commit(rj1.Repo.Branch, "bot", "Step 1")
		pr1 := must(e.RunnerPullRequest(ctx, f.ra, rj1.ID, RunnerPullRequestInput{
			Attempt: rj1.Attempt, Branch: rj1.Repo.Branch, Head: h1, Title: is1.Key + " Step 1", Body: "Done",
		}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, rj1.ID, RunnerEndInput{Attempt: rj1.Attempt, Outcome: "done"}))
		s1 := repo.AddCheckSuite(h1, "completed", "success")
		repo.AddCheckRun(s1, "ci", "completed", "success", "")
		repo.Build(h1, "SUCCESS")
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))

		// Step 2 PR stacked on Step 1.
		is2 := e.issue("Step 2", IssueInput{AssigneeID: &f.bot.UserID})
		e.sql(`INSERT INTO issue_links (id, kind, source_id, target_id, created_at) VALUES ('lnk-m1', 'blocks', ?, ?, ?)`, is1.ID, is2.ID, fake.Now().UnixMilli())
		e.ok(e.refreshIssueWaitTx(ctx, is2.ID))
		rj2 := f.handoffOne("inst-1")
		repo.Branch(rj2.Repo.Branch, rj1.Repo.Branch)
		h2 := repo.Commit(rj2.Repo.Branch, "bot", "Step 2")
		pr2 := must(e.RunnerPullRequest(ctx, f.ra, rj2.ID, RunnerPullRequestInput{
			Attempt: rj2.Attempt, Branch: rj2.Repo.Branch, Head: h2, Title: is2.Key + " Step 2", Body: "Done",
		}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, rj2.ID, RunnerEndInput{Attempt: rj2.Attempt, Outcome: "done"}))
		s2 := repo.AddCheckSuite(h2, "completed", "success")
		repo.AddCheckRun(s2, "ci", "completed", "success", "")
		repo.Build(h2, "SUCCESS")
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))

		// Step 3 PR stacked on Step 2.
		is3 := e.issue("Step 3", IssueInput{AssigneeID: &f.bot.UserID})
		e.sql(`INSERT INTO issue_links (id, kind, source_id, target_id, created_at) VALUES ('lnk-m2', 'blocks', ?, ?, ?)`, is2.ID, is3.ID, fake.Now().UnixMilli())
		e.ok(e.refreshIssueWaitTx(ctx, is3.ID))
		rj3 := f.handoffOne("inst-1")
		repo.Branch(rj3.Repo.Branch, rj2.Repo.Branch)
		h3 := repo.Commit(rj3.Repo.Branch, "bot", "Step 3")
		pr3 := must(e.RunnerPullRequest(ctx, f.ra, rj3.ID, RunnerPullRequestInput{
			Attempt: rj3.Attempt, Branch: rj3.Repo.Branch, Head: h3, Title: is3.Key + " Step 3", Body: "Done",
		}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, rj3.ID, RunnerEndInput{Attempt: rj3.Attempt, Outcome: "done"}))

		// Step 2 is merged into Step 1's branch (not main) -> Step 3 must NOT retarget yet.
		repo.Merge(pr2.Number, "squash")
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		if e.count(`SELECT COUNT(*) FROM runner_git_actions WHERE pr_number = ? AND kind = 'retarget'`, pr3.Number) != 0 {
			t.Fatal("expected Step 3 not to retarget before Step 1 reaches main")
		}

		// Once Step 1 merges into main, Step 3 retargets.
		repo.Merge(pr1.Number, "squash")
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		if e.count(`SELECT COUNT(*) FROM runner_git_actions WHERE pr_number = ? AND kind = 'retarget' AND state = 'queued'`, pr3.Number) != 1 {
			t.Fatal("expected Step 3 to retarget once Step 1 merged into main")
		}
	})
}
