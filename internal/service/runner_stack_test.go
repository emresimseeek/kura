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

		// Keep PR #1 open (not auto-merged) so step 2 cannot merge before it, maxStackDepth=3
		// includes step 1, and closing PR #1 below genuinely closes an unmerged pull request.
		e.sql(`UPDATE agent_pulls SET opened_by_kura = FALSE WHERE repo_id = ? AND pr_number = ?`, repoID, pr1.Number)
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

func TestPullRequestSkippedWithoutOwnCommitsAndDetailedRefusal(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		var postPullCalls int
		customRefuse := false
		compareStatus := 0
		noCommitsRefuse := false
		leakedTok := "ghp_" + "AbCdEf0123456789xyz"
		wire := fake.Client().Transport
		e.HTTP = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if compareStatus != 0 && r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/compare/") {
				return &http.Response{
					StatusCode: compareStatus,
					Header:     http.Header{"Content-Type": {"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"message":"compare failed"}`)),
					Request:    r,
				}, nil
			}
			if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/pulls") {
				postPullCalls++
				if noCommitsRefuse {
					body := `{"message":"Validation Failed","errors":[{"resource":"PullRequest","code":"custom","message":"No commits between base and head"}]}`
					return &http.Response{
						StatusCode: http.StatusUnprocessableEntity,
						Header:     http.Header{"Content-Type": {"application/json"}},
						Body:       io.NopCloser(strings.NewReader(body)),
						Request:    r,
					}, nil
				}
				if customRefuse {
					body := `{"message":"Validation Failed","errors":[{"resource":"PullRequest","code":"custom","message":"Policy denied with ` + leakedTok + ` at https://private.example.invalid/repo"}]}`
					return &http.Response{
						StatusCode: http.StatusUnprocessableEntity,
						Header:     http.Header{"Content-Type": {"application/json"}},
						Body:       io.NopCloser(strings.NewReader(body)),
						Request:    r,
					}, nil
				}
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

		checkNoPR := func(title, baseRef string, before func(rj RunnerJob), wantPosts int) {
			t.Helper()
			is := e.issue(title, IssueInput{AssigneeID: &f.bot.UserID})
			e.sql(`INSERT INTO issue_links (id, kind, source_id, target_id, created_at) VALUES (?, 'blocks', ?, ?, ?)`,
				store.NewID(), is1.ID, is.ID, fake.Now().UnixMilli())
			e.ok(e.refreshIssueWaitTx(ctx, is.ID))
			rj := f.handoffOne("inst-1")
			if rj.Repo.BaseBranch != rj1.Repo.Branch {
				t.Fatalf("%s: expected base %q, got %q", title, rj1.Repo.Branch, rj.Repo.BaseBranch)
			}
			repo.Branch(rj.Repo.Branch, baseRef)
			if before != nil {
				before(rj)
			}
			postPullCalls = 0
			pr := must(e.RunnerPullRequest(ctx, f.ra, rj.ID, RunnerPullRequestInput{
				Attempt: rj.Attempt, Branch: rj.Repo.Branch, Head: repo.BranchHead(rj.Repo.Branch), Title: title, Body: "Done",
			}))(t)
			if pr.Number != 0 || pr.URL != "" || postPullCalls != wantPosts {
				t.Fatalf("%s: got pr=%+v posts=%d, want zero pr and %d posts", title, pr, postPullCalls, wantPosts)
			}
			e.ok(e.RunnerEnd(ctx, f.ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: "done"}))
			job := must(e.Job(ctx, e.owner, rj.ID))(t)
			if job.State != jobDone || job.Detail != emptyDoneDetailText {
				t.Fatalf("%s: got state=%q detail=%q, want done/%q", title, job.State, job.Detail, emptyDoneDetailText)
			}
			if n := e.count(`SELECT COUNT(*) FROM agent_pulls WHERE repo_id = ? AND issue_id = ?`, repoID, is.ID); n != 0 {
				t.Fatalf("%s: expected no agent_pulls row, got %d", title, n)
			}
			var resumeDetail string
			e.ok(e.DB.Q().Get(ctx, &resumeDetail, `SELECT detail FROM agent_jobs WHERE issue_id = ? AND state = 'queued' AND reason = 'resume'`, is.ID))
			if resumeDetail != waitBlockerDone {
				t.Fatalf("%s: expected resume waiting with %q, got %q", title, waitBlockerDone, resumeDetail)
			}
			// Clear the queued resume so merging pr1 later does not let these older jobs preempt isSameGone.
			e.sql(`DELETE FROM agent_jobs WHERE issue_id = ? AND state = 'queued' AND reason = 'resume'`, is.ID)
		}

		// Branch at main (behind the open blocker PR): no PR opened against blocker or main.
		checkNoPR("Behind blocker", "main", nil, 0)
		// Branch identical to the open blocker PR: must not fall back and open blocker's commits on main.
		checkNoPR("Same as blocker", rj1.Repo.Branch, nil, 0)
		// Compare 404 right after push and GitHub refuses with "No commits between": still {0, ""} without falling back.
		compareStatus = http.StatusNotFound
		noCommitsRefuse = true
		checkNoPR("Compare 404 and no commits refusal", rj1.Repo.Branch, nil, 1)
		compareStatus = 0
		noCommitsRefuse = false

		// Blocker merged and deleted while branch stayed at pre-merge main: fallback sees 0 commits ahead of main.
		checkNoPR("Blocker gone behind main", "main", func(RunnerJob) {
			repo.Merge(pr1.Number, "squash")
			repo.DeleteBranch(rj1.Repo.Branch)
		}, 1)

		// Branch identical to a fresh blocker whose PR is squash-merged and deleted during the job: fallback checks prBaseHead.
		is1b := e.issue("Lower 2", IssueInput{AssigneeID: &f.bot.UserID})
		rj1b := f.handoffOne("inst-1")
		repo.Branch(rj1b.Repo.Branch, "main")
		h1b := repo.Commit(rj1b.Repo.Branch, "bot", "Lower 2")
		pr1b := must(e.RunnerPullRequest(ctx, f.ra, rj1b.ID, RunnerPullRequestInput{
			Attempt: rj1b.Attempt, Branch: rj1b.Repo.Branch, Head: h1b, Title: "Lower 2", Body: "Done",
		}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, rj1b.ID, RunnerEndInput{Attempt: rj1b.Attempt, Outcome: "done"}))
		suite1b := repo.AddCheckSuite(h1b, "completed", "success")
		repo.AddCheckRun(suite1b, "ci", "completed", "success", "")
		repo.Build(h1b, "SUCCESS")
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))

		isSameGone := e.issue("Same as blocker, blocker gone", IssueInput{AssigneeID: &f.bot.UserID})
		e.sql(`INSERT INTO issue_links (id, kind, source_id, target_id, created_at) VALUES (?, 'blocks', ?, ?, ?)`,
			store.NewID(), is1b.ID, isSameGone.ID, fake.Now().UnixMilli())
		e.ok(e.refreshIssueWaitTx(ctx, isSameGone.ID))
		rjSameGone := f.handoffOne("inst-1")
		if rjSameGone.Repo.BaseBranch != rj1b.Repo.Branch {
			t.Fatalf("same-as-blocker-gone: expected base %q, got %q", rj1b.Repo.Branch, rjSameGone.Repo.BaseBranch)
		}
		repo.Branch(rjSameGone.Repo.Branch, rj1b.Repo.Branch)
		repo.Merge(pr1b.Number, "squash")
		repo.DeleteBranch(rj1b.Repo.Branch)
		postPullCalls = 0
		prSameGone := must(e.RunnerPullRequest(ctx, f.ra, rjSameGone.ID, RunnerPullRequestInput{
			Attempt: rjSameGone.Attempt, Branch: rjSameGone.Repo.Branch, Head: repo.BranchHead(rjSameGone.Repo.Branch), Title: isSameGone.Title, Body: "Done",
		}))(t)
		if prSameGone.Number != 0 || prSameGone.URL != "" || postPullCalls != 1 {
			t.Fatalf("same-as-blocker-gone: got pr=%+v posts=%d, want zero pr and 1 post", prSameGone, postPullCalls)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, rjSameGone.ID, RunnerEndInput{Attempt: rjSameGone.Attempt, Outcome: "done"}))
		if job := must(e.Job(ctx, e.owner, rjSameGone.ID))(t); job.State != jobDone || job.Detail != emptyDoneDetailText {
			t.Fatalf("same-as-blocker-gone: got state=%q detail=%q, want done/%q", job.State, job.Detail, emptyDoneDetailText)
		}
		if n := e.count(`SELECT COUNT(*) FROM agent_pulls WHERE repo_id = ? AND issue_id = ?`, repoID, isSameGone.ID); n != 0 {
			t.Fatalf("same-as-blocker-gone: expected no agent_pulls row, got %d", n)
		}

		// Temporary compare failure returns a retryable git_down/git_limited error instead of calling POST /pulls.
		isTmp := e.issue("Compare temporary failure", IssueInput{AssigneeID: &f.bot.UserID})
		rjTmp := f.handoffOne("inst-1")
		repo.Branch(rjTmp.Repo.Branch, "main")
		compareStatus = http.StatusInternalServerError
		postPullCalls = 0
		_, err := e.RunnerPullRequest(ctx, f.ra, rjTmp.ID, RunnerPullRequestInput{
			Attempt: rjTmp.Attempt, Branch: rjTmp.Repo.Branch, Head: repo.BranchHead(rjTmp.Repo.Branch), Title: isTmp.Title, Body: "Done",
		})
		e.refused(err, "git_down")
		if postPullCalls != 0 {
			t.Fatalf("compare 500: expected 0 POST /pulls calls, got %d", postPullCalls)
		}
		compareStatus = http.StatusTooManyRequests
		_, err = e.RunnerPullRequest(ctx, f.ra, rjTmp.ID, RunnerPullRequestInput{
			Attempt: rjTmp.Attempt, Branch: rjTmp.Repo.Branch, Head: repo.BranchHead(rjTmp.Repo.Branch), Title: isTmp.Title, Body: "Done",
		})
		e.refused(err, "git_limited")
		if postPullCalls != 0 {
			t.Fatalf("compare 429: expected 0 POST /pulls calls, got %d", postPullCalls)
		}
		compareStatus = 0
		// Once compare recovers, the empty branch returns {0, ""} without opening a PR.
		prTmp := must(e.RunnerPullRequest(ctx, f.ra, rjTmp.ID, RunnerPullRequestInput{
			Attempt: rjTmp.Attempt, Branch: rjTmp.Repo.Branch, Head: repo.BranchHead(rjTmp.Repo.Branch), Title: isTmp.Title, Body: "Done",
		}))(t)
		if prTmp.Number != 0 || prTmp.URL != "" || postPullCalls != 0 {
			t.Fatalf("compare recovered: got pr=%+v posts=%d, want zero pr and 0 posts", prTmp, postPullCalls)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, rjTmp.ID, RunnerEndInput{Attempt: rjTmp.Attempt, Outcome: "done"}))

		// Real refusal on a branch with its own commit still fails and includes scrubbed errors[].
		isReal := e.issue("Real refusal", IssueInput{AssigneeID: &f.bot.UserID})
		rjReal := f.handoffOne("inst-1")
		repo.Branch(rjReal.Repo.Branch, "main")
		hReal := repo.Commit(rjReal.Repo.Branch, "bot", "Real change")
		customRefuse = true
		_, err = e.RunnerPullRequest(ctx, f.ra, rjReal.ID, RunnerPullRequestInput{
			Attempt: rjReal.Attempt, Branch: rjReal.Repo.Branch, Head: hReal, Title: isReal.Title, Body: "Done",
		})
		e.refused(err, "git_refused")
		if !strings.Contains(err.Error(), "Validation Failed: Policy denied") {
			t.Fatalf("expected detailed refusal reason, got %q", err.Error())
		}
		if strings.Contains(err.Error(), leakedTok) || strings.Contains(err.Error(), "private.example.invalid") {
			t.Fatalf("refusal leaked secret or address: %q", err.Error())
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

func TestBlockerMergedPRsAndReasonExemptions(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		e.HTTP = fake.Client()
		f := e.runnerSetup("Box", worksForOwner)
		e.clock = fake.Now
		must(e.UpdateRunner(ctx, e.owner, f.runner.ID, RunnerInput{MaxJobs: ptr(int64(4))}))(t)
		must(e.SetAgentSetup(ctx, e.owner, f.bot.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForOwner, AtOnce: 4, MaxMinutes: 60, Enabled: true,
		}))(t)

		repo := fake.NewRepo("nova-works/rocket", true)
		app := fake.NewApp("nova-works")
		instID := app.Install(repo)
		_, repoID, _ := e.connected(app, instID, repo)
		reviewStatus := e.p.status("In Review")
		doneStatus := e.p.status("Done")

		mkAgentPR := func(title string) (IssueDetail, RunnerJob, RunnerPullRequestOutput) {
			is := e.issue(title, IssueInput{AssigneeID: &f.bot.UserID})
			rj := f.handoffOne("inst-1")
			repo.Branch(rj.Repo.Branch, "main")
			h := repo.Commit(rj.Repo.Branch, "bot", title)
			pr := must(e.RunnerPullRequest(ctx, f.ra, rj.ID, RunnerPullRequestInput{
				Attempt: rj.Attempt, Branch: rj.Repo.Branch, Head: h, Title: is.Key + " " + title, Body: "Done",
			}))(t)
			e.ok(e.RunnerEnd(ctx, f.ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: "done"}))
			return is, rj, pr
		}
		rawDetail := func(jobID string) string {
			var d string
			e.ok(e.DB.Q().Get(ctx, &d, `SELECT detail FROM agent_jobs WHERE id = ?`, jobID))
			return d
		}
		pollNow := func() RunnerPollOutput {
			in := RunnerPollInput{Instance: "inst-1", Version: "2.5.0", Platform: "darwin/arm64", Free: 4}
			_, seq, replaced, err := f.beginPoll(ctx, f.ra, in, "{}")
			e.ok(err)
			out, _, _, err := f.pollStep(ctx, f.ra, seq, replaced, in, nil)
			e.ok(err)
			return out
		}

		// 1. Blocker with merged PR still in "In Review" releases waiting first-start job after ReadGitRepos.
		bMerged, _, bMergedPR := mkAgentPR("Merged blocker")
		must(e.UpdateIssue(ctx, e.owner, bMerged.ID, IssueInput{StatusID: &reviewStatus}))(t)
		w1 := e.issue("Waits on merged", IssueInput{AssigneeID: &f.bot.UserID})
		must(e.LinkIssue(ctx, e.owner, bMerged.ID, "blocks", w1.ID))(t)
		if d := must(e.Job(ctx, e.owner, f.jobID(w1.ID)))(t).Detail; d != waitBlocker {
			t.Fatalf("expected w1 waiting while blocker PR open, got %q", d)
		}
		// Keep the runner online so e.Job returns the stored wait detail instead of "Runner Box is away".
		if got := pollNow(); len(got.Jobs) != 0 {
			t.Fatalf("expected w1 held while blocker PR open, got %+v", got.Jobs)
		}
		repo.Merge(bMergedPR.Number, "squash")
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		var w1Detail string
		e.ok(e.DB.Q().Get(ctx, &w1Detail, `SELECT detail FROM agent_jobs WHERE id = ?`, f.jobID(w1.ID)))
		if w1Detail != "" {
			t.Fatalf("expected w1 cleared once blocker PR merged (even in review), got %q", w1Detail)
		}
		rjW1 := f.handoffOne("inst-1")
		if rjW1.Issue.ID != w1.ID {
			t.Fatalf("expected w1 handed off after blocker PR merge, got %+v", rjW1.Issue)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, rjW1.ID, RunnerEndInput{Attempt: rjW1.Attempt, Outcome: "done"}))

		// 2. Blocker with one merged PR and one open PR still holds; unlinking open PR releases it, relinking holds again.
		bTwo, _, bTwoPR1 := mkAgentPR("Two PR blocker")
		nowMs := fake.Now().UnixMilli()
		bTwoPR2ID := store.NewID()
		e.sql(`INSERT INTO git_changes (id, repo_id, number, title, url, author, bot, outside, fork, branch, base, head, state, changed_at, created_at)
			VALUES (?, ?, 901, 'Second open PR', 'https://github.com/nova-works/rocket/pull/901', 'alice', FALSE, FALSE, FALSE, 'feat/two-2', 'main', 'aaa1111', 'open', ?, ?)`,
			bTwoPR2ID, repoID, nowMs, nowMs)
		e.sql(`INSERT INTO git_change_issues (change_id, issue_id, found_in, moves, created_at) VALUES (?, ?, 'hand', TRUE, ?)`,
			bTwoPR2ID, bTwo.ID, nowMs)
		repo.Merge(bTwoPR1.Number, "squash")
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		w2 := e.issue("Waits on two PRs", IssueInput{AssigneeID: &f.bot.UserID})
		must(e.LinkIssue(ctx, e.owner, bTwo.ID, "blocks", w2.ID))(t)
		if d := must(e.Job(ctx, e.owner, f.jobID(w2.ID)))(t).Detail; d != waitBlocker {
			t.Fatalf("expected w2 held while second PR is open, got %q", d)
		}
		// Unlinking the open PR leaves only the merged PR -> w2 becomes ready.
		e.ok(e.UnlinkChange(ctx, e.owner, bTwoPR2ID, bTwo.ID))
		if d := rawDetail(f.jobID(w2.ID)); d != "" {
			t.Fatalf("expected w2 ready after open PR unlinked, got %q", d)
		}
		// Relinking the open PR puts w2 back on waitBlocker.
		must(e.LinkChange(ctx, e.owner, bTwoPR2ID, bTwo.ID))(t)
		if d := rawDetail(f.jobID(w2.ID)); d != waitBlocker {
			t.Fatalf("expected w2 back on waitBlocker after open PR relinked, got %q", d)
		}

		// 3. Blocker without any PR and blocker with only closed (unmerged) PR still hold.
		bNoPR := e.issue("No PR blocker", IssueInput{})
		wNoPR := e.issue("Waits on no PR", IssueInput{AssigneeID: &f.bot.UserID})
		must(e.LinkIssue(ctx, e.owner, bNoPR.ID, "blocks", wNoPR.ID))(t)
		if d := rawDetail(f.jobID(wNoPR.ID)); d != waitBlocker {
			t.Fatalf("expected blocker without PR to hold, got %q", d)
		}
		bClosed := e.issue("Closed PR blocker", IssueInput{})
		bClosedID := store.NewID()
		e.sql(`INSERT INTO git_changes (id, repo_id, number, title, url, author, bot, outside, fork, branch, base, head, state, changed_at, created_at)
			VALUES (?, ?, 902, 'Closed PR', 'https://github.com/nova-works/rocket/pull/902', 'alice', FALSE, FALSE, FALSE, 'feat/closed', 'main', 'bbb1111', 'closed', ?, ?)`,
			bClosedID, repoID, nowMs, nowMs)
		e.sql(`INSERT INTO git_change_issues (change_id, issue_id, found_in, moves, created_at) VALUES (?, ?, 'hand', TRUE, ?)`,
			bClosedID, bClosed.ID, nowMs)
		wClosed := e.issue("Waits on closed PR", IssueInput{AssigneeID: &f.bot.UserID})
		must(e.LinkIssue(ctx, e.owner, bClosed.ID, "blocks", wClosed.ID))(t)
		if d := rawDetail(f.jobID(wClosed.ID)); d != waitBlocker {
			t.Fatalf("expected blocker with only closed PR to hold, got %q", d)
		}

		// 4. Human PR in git_change_issues: moves=false (mention) holds, moves=true merged releases, removed=true holds.
		bHuman := e.issue("Human PR blocker", IssueInput{})
		hPRID := store.NewID()
		e.sql(`INSERT INTO git_changes (id, repo_id, number, title, url, author, bot, outside, fork, branch, base, head, state, merged_at, changed_at, created_at)
			VALUES (?, ?, 903, 'Human merged PR', 'https://github.com/nova-works/rocket/pull/903', 'alice', FALSE, FALSE, FALSE, 'feat/human', 'main', 'ccc1111', 'merged', ?, ?, ?)`,
			hPRID, repoID, nowMs, nowMs, nowMs)
		e.sql(`INSERT INTO git_change_issues (change_id, issue_id, found_in, moves, removed, created_at) VALUES (?, ?, 'text', FALSE, FALSE, ?)`,
			hPRID, bHuman.ID, nowMs)
		wHuman := e.issue("Waits on human PR", IssueInput{AssigneeID: &f.bot.UserID})
		must(e.LinkIssue(ctx, e.owner, bHuman.ID, "blocks", wHuman.ID))(t)
		if d := rawDetail(f.jobID(wHuman.ID)); d != waitBlocker {
			t.Fatalf("expected mention-only (moves=false) merged PR to keep holding, got %q", d)
		}
		e.sql(`UPDATE git_change_issues SET moves = TRUE WHERE change_id = ? AND issue_id = ?`, hPRID, bHuman.ID)
		e.ok(e.refreshIssueWaitTx(ctx, wHuman.ID))
		if d := rawDetail(f.jobID(wHuman.ID)); d != "" {
			t.Fatalf("expected moving human merged PR to release blocker, got %q", d)
		}
		e.ok(e.UnlinkChange(ctx, e.owner, hPRID, bHuman.ID))
		if d := rawDetail(f.jobID(wHuman.ID)); d != waitBlocker {
			t.Fatalf("expected removed PR link to hold again, got %q", d)
		}

		// 5. Blocker merged into a non-default branch holds until the base PR lands on main, then refreshes automatically.
		bBase, _, bBasePR := mkAgentPR("Base PR")
		bUpper := e.issue("Stacked blocker", IssueInput{AssigneeID: &f.bot.UserID})
		rjUp := f.handoffOne("inst-1")
		repo.Branch(rjUp.Repo.Branch, "main")
		hUp := repo.Commit(rjUp.Repo.Branch, "bot", "Upper")
		bUpperPR := must(e.RunnerPullRequest(ctx, f.ra, rjUp.ID, RunnerPullRequestInput{
			Attempt: rjUp.Attempt, Branch: rjUp.Repo.Branch, Head: hUp, Title: bUpper.Key + " Upper", Body: "Done",
		}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, rjUp.ID, RunnerEndInput{Attempt: rjUp.Attempt, Outcome: "done"}))
		e.sql(`UPDATE git_changes SET base = ? WHERE repo_id = ? AND number = ?`,
			func() string {
				var br string
				e.ok(e.DB.Q().Get(ctx, &br, `SELECT branch FROM git_changes WHERE repo_id = ? AND number = ?`, repoID, bBasePR.Number))
				return br
			}(), repoID, bUpperPR.Number)
		repo.Merge(bUpperPR.Number, "squash")
		e.sql(`UPDATE git_changes SET state = 'merged', merged_at = ? WHERE repo_id = ? AND number = ?`, nowMs, repoID, bUpperPR.Number)
		wLanded := e.issue("Waits on landed stack", IssueInput{AssigneeID: &f.bot.UserID})
		must(e.LinkIssue(ctx, e.owner, bUpper.ID, "blocks", wLanded.ID))(t)
		if d := rawDetail(f.jobID(wLanded.ID)); d != waitBlocker {
			t.Fatalf("expected wLanded held while stacked blocker not yet in main, got %q", d)
		}
		// pollStep over-approximation may pick wLanded, but handoff must still refuse it!
		if got := pollNow(); len(got.Jobs) != 0 {
			for _, j := range got.Jobs {
				if j.Issue.ID == wLanded.ID {
					t.Fatalf("expected wLanded refused by handoff while not landed in main, got %+v", j)
				}
			}
		}
		_ = bBase
		repo.Merge(bBasePR.Number, "squash")
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		if d := rawDetail(f.jobID(wLanded.ID)); d != "" {
			t.Fatalf("expected wLanded cleared once base PR merged into main, got %q", d)
		}
		rjLanded := f.handoffOne("inst-1")
		if rjLanded.Issue.ID != wLanded.ID {
			t.Fatalf("expected wLanded handed off once stack landed in main, got %+v", rjLanded.Issue)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, rjLanded.ID, RunnerEndInput{Attempt: rjLanded.Attempt, Outcome: "done"}))

		// 6. Exempt reasons (review, review_changes, ci, conflict, pr_comment) and queued resume with such an input
		// never wait on an open blocker and never take its green branch as base when agents_stack is on.
		reviewer := e.runnerAgent(e.owner, "RevBot")
		must(e.SetAgentSetup(ctx, e.owner, reviewer.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForOwner, AtOnce: 4, MaxMinutes: 60, Enabled: true,
		}))(t)
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsStack: ptr(true), AgentsReviewerID: &reviewer.UserID}))(t)
		bGreen, bGreenRJ, bGreenPR := mkAgentPR("Green open blocker")
		sG := repo.AddCheckSuite(repo.BranchHead(bGreenRJ.Repo.Branch), "completed", "success")
		repo.AddCheckRun(sG, "ci", "completed", "success", "")
		repo.Build(repo.BranchHead(bGreenRJ.Repo.Branch), "SUCCESS")
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))

		for _, reason := range []string{jobReasonReview, jobReasonReviewChanges, "ci", "conflict", jobReasonPRComment} {
			isEx := e.issue("Exempt "+reason, IssueInput{})
			agID := f.bot.UserID
			if reason == jobReasonReview {
				agID = reviewer.UserID
			} else {
				e.sql(`UPDATE issues SET assignee_id = ? WHERE id = ?`, f.bot.UserID, isEx.ID)
			}
			must(e.LinkIssue(ctx, e.owner, bGreen.ID, "blocks", isEx.ID))(t)
			jID := "j-ex-" + reason
			e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, created_at)
				VALUES (?, ?, ?, ?, ?, 'codex', ?, 'queued', 0, '', ?)`,
				jID, agID, isEx.ID, e.p.ID, f.runner.ID, reason, nowMs)
			e.ok(e.refreshIssueWaitTx(ctx, isEx.ID))
			if d := rawDetail(jID); d != "" {
				t.Fatalf("expected reason %q not waiting on blocker, got %q", reason, d)
			}
			e.sql(`DELETE FROM agent_jobs WHERE state = 'queued' AND id <> ?`, jID)
			pEx := f.poll("inst-1", nil, 1)
			if len(pEx.Jobs) != 1 {
				var st, det, wc string
				_ = e.DB.Q().Get(ctx, &st, `SELECT state FROM agent_jobs WHERE id = ?`, jID)
				_ = e.DB.Q().Get(ctx, &det, `SELECT detail FROM agent_jobs WHERE id = ?`, jID)
				_ = e.DB.Q().Get(ctx, &wc, `SELECT wait_cause FROM agent_jobs WHERE id = ?`, jID)
				t.Fatalf("expected exempt reason %q job %s handed off, got %d (state=%s detail=%q wait_cause=%q)", reason, jID, len(pEx.Jobs), st, det, wc)
			}
			rjEx := pEx.Jobs[0]
			f.poll("inst-1", []RunnerRunningRef{{Job: rjEx.ID, Attempt: rjEx.Attempt}}, 1)
			if rjEx.ID != jID {
				t.Fatalf("expected exempt job %s handed off, got %s", jID, rjEx.ID)
			}
			if rjEx.Repo != nil && rjEx.Repo.BaseBranch != "" {
				t.Fatalf("expected exempt reason %q not to adopt blocker base branch, got %q", reason, rjEx.Repo.BaseBranch)
			}
			e.ok(e.RunnerEnd(ctx, f.ra, rjEx.ID, RunnerEndInput{Attempt: rjEx.Attempt, Outcome: "done"}))
		}

		// 6a. With agents_stack off and a PR-less holding blocker, exempt author jobs (ci, review_changes)
		// leave no queued resume when done, while a normal job, a resume that carried a conflict input,
		// and an exempt job blocked after starting still queue a waiting resume.
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsStack: ptr(false)}))(t)
		curMs := fake.Now().UnixMilli()
		for _, reason := range []string{"ci", jobReasonReviewChanges} {
			isNoPR := e.issue("NoPR exempt "+reason, IssueInput{})
			e.sql(`UPDATE issues SET assignee_id = ? WHERE id = ?`, f.bot.UserID, isNoPR.ID)
			must(e.LinkIssue(ctx, e.owner, bNoPR.ID, "blocks", isNoPR.ID))(t)
			jID := "j-ex-nop-" + reason
			e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, created_at)
				VALUES (?, ?, ?, ?, ?, 'codex', ?, 'queued', 0, '', ?)`,
				jID, f.bot.UserID, isNoPR.ID, e.p.ID, f.runner.ID, reason, curMs)
			e.ok(e.refreshIssueWaitTx(ctx, isNoPR.ID))
			if d := rawDetail(jID); d != "" {
				t.Fatalf("expected no-PR exempt %q not waiting on blocker, got %q", reason, d)
			}
			e.sql(`DELETE FROM agent_jobs WHERE state = 'queued' AND id <> ?`, jID)
			rj := f.handoffOne("inst-1")
			if rj.ID != jID {
				t.Fatalf("expected job %s handed off, got %s", jID, rj.ID)
			}
			e.ok(e.RunnerEnd(ctx, f.ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: "done"}))
			if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND state = 'queued' AND reason = 'resume'`, isNoPR.ID); n != 0 {
				t.Fatalf("expected no queued resume after exempt %q job finished, got %d", reason, n)
			}
			var agState string
			e.ok(e.DB.Q().Get(ctx, &agState, `SELECT COALESCE(agent_state, '') FROM issues WHERE id = ?`, isNoPR.ID))
			if agState == agentQueued {
				t.Fatalf("expected issue agent_state not left queued after exempt %q job finished", reason)
			}
		}

		// Real hand-over during an exempt ci job (blocked after the job started) still queues resume.
		isHandover := e.issue("Exempt blocked during run", IssueInput{})
		e.sql(`UPDATE issues SET assignee_id = ? WHERE id = ?`, f.bot.UserID, isHandover.ID)
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, created_at)
			VALUES ('j-ex-handover', ?, ?, ?, ?, 'codex', 'ci', 'queued', 0, '', ?)`,
			f.bot.UserID, isHandover.ID, e.p.ID, f.runner.ID, curMs)
		e.sql(`DELETE FROM agent_jobs WHERE state = 'queued' AND id <> 'j-ex-handover'`)
		rjHO := f.handoffOne("inst-1")
		if rjHO.ID != "j-ex-handover" {
			t.Fatalf("expected j-ex-handover handed off, got %s", rjHO.ID)
		}
		repo.Branch("tick-br", "main")
		repo.Commit("tick-br", "bot", "tick clock")
		must(e.LinkIssue(ctx, f.bot, bNoPR.ID, "blocks", isHandover.ID))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, rjHO.ID, RunnerEndInput{Attempt: rjHO.Attempt, Outcome: "done"}))
		var hoResumeDetail string
		if err := e.DB.Q().Get(ctx, &hoResumeDetail, `SELECT detail FROM agent_jobs WHERE issue_id = ? AND state = 'queued' AND reason = 'resume'`, isHandover.ID); err != nil || hoResumeDetail != waitBlocker {
			t.Fatalf("expected waiting resume after exempt job blocked during run, got detail=%q err=%v", hoResumeDetail, err)
		}

		// Normal job against PR-less blocker still queues a waiting resume.
		isNormNoPR := e.issue("Normal blocked by no-PR", IssueInput{AssigneeID: &f.bot.UserID})
		e.sql(`DELETE FROM agent_jobs WHERE state = 'queued' AND issue_id <> ?`, isNormNoPR.ID)
		rjNorm := f.handoffOne("inst-1")
		if rjNorm.Issue.ID != isNormNoPR.ID {
			t.Fatalf("expected normal job handed off, got %s", rjNorm.Issue.ID)
		}
		must(e.LinkIssue(ctx, e.owner, bNoPR.ID, "blocks", isNormNoPR.ID))(t)
		pNormAck := f.poll("inst-1", []RunnerRunningRef{{Job: rjNorm.ID, Attempt: rjNorm.Attempt}}, 1)
		for _, g := range pNormAck.Inputs {
			var ids []string
			for _, it := range g.Items {
				ids = append(ids, it.ID)
			}
			if len(ids) > 0 {
				e.ok(e.RunnerInputs(ctx, f.ra, g.Job, RunnerInputsAck{Delivered: ids}))
			}
		}
		e.ok(e.RunnerEnd(ctx, f.ra, rjNorm.ID, RunnerEndInput{Attempt: rjNorm.Attempt, Outcome: "done"}))
		var normResumeDetail string
		if err := e.DB.Q().Get(ctx, &normResumeDetail, `SELECT detail FROM agent_jobs WHERE issue_id = ? AND state = 'queued' AND reason = 'resume'`, isNormNoPR.ID); err != nil || normResumeDetail != waitBlocker {
			t.Fatalf("expected waiting resume after normal job finished, got detail=%q err=%v", normResumeDetail, err)
		}

		// A resume job that only carried an undelivered conflict input keeps its hand-over wait after finishing.
		isResNoPR := e.issue("Resume with conflict on no-PR", IssueInput{})
		e.sql(`UPDATE issues SET assignee_id = ? WHERE id = ?`, f.bot.UserID, isResNoPR.ID)
		must(e.LinkIssue(ctx, e.owner, bNoPR.ID, "blocks", isResNoPR.ID))(t)
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, created_at)
			VALUES ('j-res-inp-nop', ?, ?, ?, ?, 'codex', 'resume', 'queued', 0, ?, ?)`,
			f.bot.UserID, isResNoPR.ID, e.p.ID, f.runner.ID, waitBlocker, fake.Now().UnixMilli())
		e.sql(`INSERT INTO agent_job_inputs (id, job_id, kind, body, created_at) VALUES ('inp-conf-nop', 'j-res-inp-nop', 'conflict', 'Resolve', ?)`, fake.Now().UnixMilli())
		e.ok(e.refreshIssueWaitTx(ctx, isResNoPR.ID))
		if d := rawDetail("j-res-inp-nop"); d != "" {
			t.Fatalf("expected resume with conflict input cleared on no-PR blocker, got %q", d)
		}
		e.sql(`DELETE FROM agent_jobs WHERE state = 'queued' AND id <> 'j-res-inp-nop'`)
		rjResNoPR := f.handoffOne("inst-1")
		if rjResNoPR.ID != "j-res-inp-nop" || (rjResNoPR.Repo != nil && rjResNoPR.Repo.BaseBranch != "") {
			t.Fatalf("expected j-res-inp-nop started without blocker base, got id=%s repo=%+v", rjResNoPR.ID, rjResNoPR.Repo)
		}
		e.ok(e.RunnerInputs(ctx, f.ra, rjResNoPR.ID, RunnerInputsAck{Delivered: []string{"inp-conf-nop"}}))
		e.ok(e.RunnerEnd(ctx, f.ra, rjResNoPR.ID, RunnerEndInput{Attempt: rjResNoPR.Attempt, Outcome: "done"}))
		var keptResumeDetail string
		if err := e.DB.Q().Get(ctx, &keptResumeDetail, `SELECT detail FROM agent_jobs WHERE issue_id = ? AND state = 'queued' AND reason = 'resume'`, isResNoPR.ID); err != nil || keptResumeDetail != waitBlocker {
			t.Fatalf("expected resume carrying conflict input to keep its hand-over wait, got detail=%q err=%v", keptResumeDetail, err)
		}

		// 6b. Restore agents_stack=true: conflict and ci jobs on a PR stacked on a still-open lower PR
		// keep the recorded base branch (and number/head) instead of falling back to the default branch.
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsStack: ptr(true)}))(t)
		isStacked2 := e.issue("Stacked PR 2", IssueInput{AssigneeID: &f.bot.UserID})
		must(e.LinkIssue(ctx, e.owner, bGreen.ID, "blocks", isStacked2.ID))(t)
		e.sql(`DELETE FROM agent_jobs WHERE state = 'queued' AND issue_id <> ?`, isStacked2.ID)
		rjSt2 := f.handoffOne("inst-1")
		if rjSt2.Issue.ID != isStacked2.ID || rjSt2.Repo == nil || rjSt2.Repo.BaseBranch != bGreenRJ.Repo.Branch {
			t.Fatalf("expected stacked PR 2 to start on %s, got %+v", bGreenRJ.Repo.Branch, rjSt2.Repo)
		}
		repo.Branch(rjSt2.Repo.Branch, bGreenRJ.Repo.Branch)
		hSt2 := repo.Commit(rjSt2.Repo.Branch, "bot", "Stacked PR 2")
		must(e.RunnerPullRequest(ctx, f.ra, rjSt2.ID, RunnerPullRequestInput{
			Attempt: rjSt2.Attempt, Branch: rjSt2.Repo.Branch, Head: hSt2, Title: isStacked2.Key + " Stacked PR 2", Body: "Done",
		}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, rjSt2.ID, RunnerEndInput{Attempt: rjSt2.Attempt, Outcome: "done"}))
		for _, tc := range []struct {
			reason       string
			mergeDefault bool
		}{
			{"conflict", true},
			{"ci", false},
		} {
			jID := "j-st2-" + tc.reason
			e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, repo_id, branch, merge_default, created_at)
				VALUES (?, ?, ?, ?, ?, 'codex', ?, 'queued', 0, '', ?, ?, ?, ?)`,
				jID, f.bot.UserID, isStacked2.ID, e.p.ID, f.runner.ID, tc.reason, repoID, rjSt2.Repo.Branch, tc.mergeDefault, fake.Now().UnixMilli())
			e.sql(`DELETE FROM agent_jobs WHERE state = 'queued' AND id <> ?`, jID)
			rjFix := f.handoffOne("inst-1")
			if rjFix.ID != jID || rjFix.Repo == nil || rjFix.Repo.BaseBranch != bGreenRJ.Repo.Branch {
				t.Fatalf("expected stacked %q job to keep base branch %q, got id=%s repo=%+v", tc.reason, bGreenRJ.Repo.Branch, rjFix.ID, rjFix.Repo)
			}
			var savedBase string
			var savedNum *int64
			var savedHead string
			e.ok(e.DB.Q().Get(ctx, &savedBase, `SELECT base_branch FROM agent_jobs WHERE id = ?`, jID))
			e.ok(e.DB.Q().Get(ctx, &savedNum, `SELECT base_pr_number FROM agent_jobs WHERE id = ?`, jID))
			e.ok(e.DB.Q().Get(ctx, &savedHead, `SELECT base_head_sha FROM agent_jobs WHERE id = ?`, jID))
			if savedBase != bGreenRJ.Repo.Branch || savedNum == nil || *savedNum != bGreenPR.Number || savedHead == "" {
				t.Fatalf("expected saved base (%s, #%d, non-empty head) for %q, got (%q, %v, %q)", bGreenRJ.Repo.Branch, bGreenPR.Number, tc.reason, savedBase, savedNum, savedHead)
			}
			e.ok(e.RunnerEnd(ctx, f.ra, rjFix.ID, RunnerEndInput{Attempt: rjFix.Attempt, Outcome: "done"}))
			if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND state = 'queued' AND reason = 'resume'`, isStacked2.ID); n != 0 {
				t.Fatalf("expected no queued resume after stacked %q job finished, got %d", tc.reason, n)
			}
		}

		// 7. Hand-over resume job still waits while blocker holds, starts at merge, AND skips waiting if given a conflict input.
		bRes, _, bResPR := mkAgentPR("Resume blocker")
		isRes := e.issue("Resume work", IssueInput{AssigneeID: &f.bot.UserID})
		rjRes := f.handoffOne("inst-1")
		must(e.LinkIssue(ctx, e.owner, bRes.ID, "blocks", isRes.ID))(t)
		pResAck := f.poll("inst-1", []RunnerRunningRef{{Job: rjRes.ID, Attempt: rjRes.Attempt}}, 1)
		for _, g := range pResAck.Inputs {
			var ids []string
			for _, it := range g.Items {
				ids = append(ids, it.ID)
			}
			if len(ids) > 0 {
				e.ok(e.RunnerInputs(ctx, f.ra, g.Job, RunnerInputsAck{Delivered: ids}))
			}
		}
		e.ok(e.RunnerEnd(ctx, f.ra, rjRes.ID, RunnerEndInput{Attempt: rjRes.Attempt, Outcome: "done"}))
		var resumeJobID string
		e.ok(e.DB.Q().Get(ctx, &resumeJobID, `SELECT id FROM agent_jobs WHERE issue_id = ? AND state = 'queued' AND reason = 'resume'`, isRes.ID))
		if d := rawDetail(resumeJobID); d != waitBlocker {
			t.Fatalf("expected hand-over resume job waiting on blocker, got %q", d)
		}
		repo.Merge(bResPR.Number, "squash")
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		if d := rawDetail(resumeJobID); d != "" {
			t.Fatalf("expected resume job unblocked once blocker PR merged, got %q", d)
		}

		// Queued resume job receiving an undelivered conflict input ignores open blockers and skips blocker base.
		isInp := e.issue("Resume with conflict input", IssueInput{})
		e.sql(`UPDATE issues SET assignee_id = ? WHERE id = ?`, f.bot.UserID, isInp.ID)
		must(e.LinkIssue(ctx, e.owner, bGreen.ID, "blocks", isInp.ID))(t)
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, created_at)
			VALUES ('j-res-inp', ?, ?, ?, ?, 'codex', 'resume', 'queued', 0, ?, ?)`,
			f.bot.UserID, isInp.ID, e.p.ID, f.runner.ID, waitBlocker, nowMs)
		e.sql(`INSERT INTO agent_job_inputs (id, job_id, kind, body, created_at) VALUES ('inp-conf', 'j-res-inp', 'conflict', 'Resolve', ?)`, nowMs)
		e.ok(e.refreshIssueWaitTx(ctx, isInp.ID))
		if d := rawDetail("j-res-inp"); d != "" {
			t.Fatalf("expected resume job with undelivered conflict input cleared, got %q", d)
		}
		e.sql(`DELETE FROM agent_jobs WHERE state = 'queued' AND id <> 'j-res-inp'`)
		rjInp := f.handoffOne("inst-1")
		if rjInp.ID != "j-res-inp" || (rjInp.Repo != nil && rjInp.Repo.BaseBranch != "") {
			t.Fatalf("expected j-res-inp started without blocker base, got id=%s repo=%+v", rjInp.ID, rjInp.Repo)
		}
		e.ok(e.RunnerInputs(ctx, f.ra, rjInp.ID, RunnerInputsAck{Delivered: []string{"inp-conf"}}))
		e.ok(e.RunnerEnd(ctx, f.ra, rjInp.ID, RunnerEndInput{Attempt: rjInp.Attempt, Outcome: "done"}))

		// Clear the reviewer after step 6 so step 8 does not queue automatic review jobs alongside stack handoffs.
		e.sql(`UPDATE projects SET agents_reviewer_id = NULL WHERE id = ?`, e.p.ID)
		// 8. Stack depth walk ignores merged blockers, and multiple blockers ignore merged ones.
		isM1, _, m1PR := mkAgentPR("Stack merged root")
		repo.Merge(m1PR.Number, "squash")
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		// isM1 is merged but NOT resolved; isS2 is blocked by isM1 and has open green PR.
		isS2, s2RJ, _ := mkAgentPR("Stack step 2")
		sS2 := repo.AddCheckSuite(repo.BranchHead(s2RJ.Repo.Branch), "completed", "success")
		repo.AddCheckRun(sS2, "ci", "completed", "success", "")
		repo.Build(repo.BranchHead(s2RJ.Repo.Branch), "SUCCESS")
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		must(e.LinkIssue(ctx, e.owner, isM1.ID, "blocks", isS2.ID))(t)

		// isS3 blocked by BOTH isM1 (merged) and isS2 (open green) -> only isS2 holds -> stacks on isS2!
		isS3 := e.issue("Stack step 3", IssueInput{AssigneeID: &f.bot.UserID})
		must(e.LinkIssue(ctx, e.owner, isM1.ID, "blocks", isS3.ID))(t)
		must(e.LinkIssue(ctx, e.owner, isS2.ID, "blocks", isS3.ID))(t)
		e.ok(e.refreshIssueWaitTx(ctx, isS3.ID))
		rjS3 := f.handoffOne("inst-1")
		if rjS3.Issue.ID != isS3.ID || rjS3.Repo == nil || rjS3.Repo.BaseBranch != s2RJ.Repo.Branch {
			t.Fatalf("expected isS3 to ignore merged isM1 and stack on isS2 (%s), got %+v", s2RJ.Repo.Branch, rjS3.Repo)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, rjS3.ID, RunnerEndInput{Attempt: rjS3.Attempt, Outcome: "done"}))
		// Depth walk check: isM1 (merged) -> isS2 (open green) -> isS3d (open green) -> isS4d (open green) -> isS5d waits at depth 3.
		isS3d, s3dRJ, _ := mkAgentPR("Depth step 3")
		sS3d := repo.AddCheckSuite(repo.BranchHead(s3dRJ.Repo.Branch), "completed", "success")
		repo.AddCheckRun(sS3d, "ci", "completed", "success", "")
		repo.Build(repo.BranchHead(s3dRJ.Repo.Branch), "SUCCESS")
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		must(e.LinkIssue(ctx, e.owner, isS2.ID, "blocks", isS3d.ID))(t)
		isS4d := e.issue("Depth step 4", IssueInput{AssigneeID: &f.bot.UserID})
		must(e.LinkIssue(ctx, e.owner, isS3d.ID, "blocks", isS4d.ID))(t)
		e.ok(e.refreshIssueWaitTx(ctx, isS4d.ID))
		rjS4d := f.handoffOne("inst-1")
		if rjS4d.Issue.ID != isS4d.ID || rjS4d.Repo == nil || rjS4d.Repo.BaseBranch != s3dRJ.Repo.Branch {
			t.Fatalf("expected depth walk to skip merged isM1 so isS4d stacks on isS3d (%s), got %+v", s3dRJ.Repo.Branch, rjS4d.Repo)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, rjS4d.ID, RunnerEndInput{Attempt: rjS4d.Attempt, Outcome: "done"}))

		// 9. With agents_stack off and a PR-less holding blocker, exempt correction jobs keep their
		// exemption across runner loss (interrupts 0 -> 1), usage limit ends, and retries, and
		// leave no waiting resume when done.
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsStack: ptr(false)}))(t)
		curInst := "inst-1"
		curAt := fake.Now().UnixMilli()
		// (a) Runner loss (interrupts 0 -> 1) on running ci and conflict jobs.
		for _, reason := range []string{"ci", "conflict"} {
			isInt := e.issue("Interrupted "+reason, IssueInput{})
			e.sql(`UPDATE issues SET assignee_id = ? WHERE id = ?`, f.bot.UserID, isInt.ID)
			must(e.LinkIssue(ctx, e.owner, bNoPR.ID, "blocks", isInt.ID))(t)
			jID := "j-ex-int-" + reason
			e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, created_at)
				VALUES (?, ?, ?, ?, ?, 'codex', ?, 'queued', 0, '', ?)`,
				jID, f.bot.UserID, isInt.ID, e.p.ID, f.runner.ID, reason, curAt)
			e.sql(`DELETE FROM agent_jobs WHERE state = 'queued' AND id <> ?`, jID)
			rj := f.handoffOne(curInst)
			if rj.ID != jID {
				t.Fatalf("expected %s handed off, got %s", jID, rj.ID)
			}
			f.poll(curInst, []RunnerRunningRef{{Job: rj.ID, Attempt: rj.Attempt}}, 0)
			curInst = "inst-int-" + reason
			if pLost := f.poll(curInst, nil, 0); len(pLost.Jobs) != 0 {
				t.Fatalf("expected no handoff on Free=0 after replacing runner, got %+v", pLost.Jobs)
			}
			var got struct {
				State           string `db:"state"`
				Reason          string `db:"reason"`
				IgnoresBlockers bool   `db:"ignores_blockers"`
				Detail          string `db:"detail"`
				Interrupts      int64  `db:"interrupts"`
			}
			e.ok(e.DB.Q().Get(ctx, &got, `SELECT state, reason, ignores_blockers, detail, interrupts FROM agent_jobs WHERE id = ?`, jID))
			if got.State != jobQueued || got.Interrupts != 1 || got.Reason != "resume" || !got.IgnoresBlockers || got.Detail == waitBlocker {
				t.Fatalf("expected interrupted %q job queued with reason=resume, ignores_blockers=true, and no waitBlocker, got %+v", reason, got)
			}
			rj2 := f.handoffOne(curInst)
			if rj2.ID != jID || rj2.Attempt != 2 || rj2.Reason != "resume" {
				t.Fatalf("expected interrupted %q job re-handed out on attempt 2 with reason=resume, got %+v", reason, rj2)
			}
			e.ok(e.RunnerEnd(ctx, f.ra, rj2.ID, RunnerEndInput{Attempt: rj2.Attempt, Outcome: "done"}))
			if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND state = 'queued' AND reason = 'resume'`, isInt.ID); n != 0 {
				t.Fatalf("expected no waiting resume after interrupted %q job finished, got %d", reason, n)
			}
		}

		// A normal running job interrupted while blocked still becomes resume and waits on waitBlocker.
		isNormInt := e.issue("Normal interrupted while blocked", IssueInput{AssigneeID: &f.bot.UserID})
		e.sql(`DELETE FROM agent_jobs WHERE state = 'queued' AND issue_id <> ?`, isNormInt.ID)
		rjNI := f.handoffOne(curInst)
		if rjNI.Issue.ID != isNormInt.ID {
			t.Fatalf("expected normal job handed off, got %s", rjNI.Issue.ID)
		}
		must(e.LinkIssue(ctx, e.owner, bNoPR.ID, "blocks", isNormInt.ID))(t)
		f.poll(curInst, []RunnerRunningRef{{Job: rjNI.ID, Attempt: rjNI.Attempt}}, 0)
		curInst = "inst-int-norm"
		f.poll(curInst, nil, 0)
		var normInt struct {
			State           string `db:"state"`
			Reason          string `db:"reason"`
			IgnoresBlockers bool   `db:"ignores_blockers"`
			Detail          string `db:"detail"`
			Interrupts      int64  `db:"interrupts"`
		}
		e.ok(e.DB.Q().Get(ctx, &normInt, `SELECT state, reason, ignores_blockers, detail, interrupts FROM agent_jobs WHERE id = ?`, rjNI.ID))
		if normInt.State != jobQueued || normInt.Interrupts != 1 || normInt.Reason != "resume" || normInt.IgnoresBlockers || normInt.Detail != waitBlocker {
			t.Fatalf("expected interrupted normal job to become waiting resume without ignores_blockers, got %+v", normInt)
		}

		// (b) Usage limit end on running ci job sets reason=limit, keeps ignores_blockers, avoids waitBlocker, resumes, and leaves no waiting resume.
		isLim := e.issue("Limit end ci", IssueInput{})
		e.sql(`UPDATE issues SET assignee_id = ? WHERE id = ?`, f.bot.UserID, isLim.ID)
		must(e.LinkIssue(ctx, e.owner, bNoPR.ID, "blocks", isLim.ID))(t)
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, created_at)
			VALUES ('j-ex-lim-ci', ?, ?, ?, ?, 'codex', 'ci', 'queued', 0, '', ?)`,
			f.bot.UserID, isLim.ID, e.p.ID, f.runner.ID, fake.Now().UnixMilli())
		e.sql(`DELETE FROM agent_jobs WHERE state = 'queued' AND id <> 'j-ex-lim-ci'`)
		rjLim := f.handoffOne(curInst)
		if rjLim.ID != "j-ex-lim-ci" {
			t.Fatalf("expected j-ex-lim-ci handed off, got %s", rjLim.ID)
		}
		f.poll(curInst, []RunnerRunningRef{{Job: rjLim.ID, Attempt: rjLim.Attempt}}, 0)
		until := fake.Now().Add(time.Minute).UnixMilli()
		e.ok(e.RunnerEnd(ctx, f.ra, rjLim.ID, RunnerEndInput{Attempt: rjLim.Attempt, Outcome: "limit", Detail: "usage cap", Until: &until}))
		var limRow struct {
			State           string `db:"state"`
			Reason          string `db:"reason"`
			IgnoresBlockers bool   `db:"ignores_blockers"`
			Detail          string `db:"detail"`
			WaitCause       string `db:"wait_cause"`
		}
		e.ok(e.DB.Q().Get(ctx, &limRow, `SELECT state, reason, ignores_blockers, detail, wait_cause FROM agent_jobs WHERE id = 'j-ex-lim-ci'`))
		if limRow.State != jobQueued || limRow.Reason != "limit" || !limRow.IgnoresBlockers || limRow.WaitCause != waitCauseLimit || limRow.Detail == waitBlocker {
			t.Fatalf("expected limited ci job queued with reason=limit, ignores_blockers=true, and limit wait, got %+v", limRow)
		}
		repo.Branch("tick-lim", "main")
		repo.Commit("tick-lim", "bot", "tick 1")
		repo.Commit("tick-lim", "bot", "tick 2")
		e.ok(e.refreshIssueWaitTx(ctx, isLim.ID))
		if d := rawDetail("j-ex-lim-ci"); d == waitBlocker {
			t.Fatalf("expected limited ci job not waiting on blocker after refresh, got %q", d)
		}
		rjLim2 := f.handoffOne(curInst)
		if rjLim2.ID != "j-ex-lim-ci" || rjLim2.Attempt != 2 || rjLim2.Reason != "limit" {
			t.Fatalf("expected limited ci job re-handed out on attempt 2 with reason=limit, got %+v", rjLim2)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, rjLim2.ID, RunnerEndInput{Attempt: rjLim2.Attempt, Outcome: "done"}))
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND state = 'queued' AND reason = 'resume'`, isLim.ID); n != 0 {
			t.Fatalf("expected no waiting resume after limited ci job finished, got %d", n)
		}

		// (c) Retrying a failed or stopped correction job sets reason=retry, keeps ignores_blockers, and does not wait on blocker.
		for _, tc := range []struct {
			state  string
			reason string
		}{
			{jobFailed, jobReasonReviewChanges},
			{jobStopped, "ci"},
		} {
			isRet := e.issue("Retry "+tc.state+" "+tc.reason, IssueInput{})
			e.sql(`UPDATE issues SET assignee_id = ? WHERE id = ?`, f.bot.UserID, isRet.ID)
			must(e.LinkIssue(ctx, e.owner, bNoPR.ID, "blocks", isRet.ID))(t)
			jID := "j-ex-ret-" + tc.state + "-" + tc.reason
			e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, created_at)
				VALUES (?, ?, ?, ?, ?, 'codex', ?, ?, 1, 'boom', ?)`,
				jID, f.bot.UserID, isRet.ID, e.p.ID, f.runner.ID, tc.reason, tc.state, fake.Now().UnixMilli())
			e.sql(`DELETE FROM agent_jobs WHERE state = 'queued' AND issue_id <> ?`, isRet.ID)
			retried := must(e.RetryJob(ctx, e.owner, jID))(t)
			if retried.State != jobQueued || retried.Reason != "retry" {
				t.Fatalf("expected retried %s %q job queued with reason=retry, got %+v", tc.state, tc.reason, retried)
			}
			var retIgnores bool
			e.ok(e.DB.Q().Get(ctx, &retIgnores, `SELECT ignores_blockers FROM agent_jobs WHERE id = ?`, retried.ID))
			if !retIgnores {
				t.Fatalf("expected retried %s %q job to keep ignores_blockers=true", tc.state, tc.reason)
			}
			if d := rawDetail(retried.ID); d != "" {
				t.Fatalf("expected retried %s %q job not waiting on blocker, got %q", tc.state, tc.reason, d)
			}
			rjRet := f.handoffOne(curInst)
			if rjRet.ID != retried.ID || rjRet.Reason != "retry" {
				t.Fatalf("expected retried %s %q job handed off with reason=retry, got %+v", tc.state, tc.reason, rjRet)
			}
			e.ok(e.RunnerEnd(ctx, f.ra, rjRet.ID, RunnerEndInput{Attempt: rjRet.Attempt, Outcome: "done"}))
			if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND state = 'queued' AND reason = 'resume'`, isRet.ID); n != 0 {
				t.Fatalf("expected no waiting resume after retried %s %q job finished, got %d", tc.state, tc.reason, n)
			}
		}

		// (d) Agent sets blocked_by on its own issue during a ci or review_changes job, then the job is
		// interrupted or ended by a limit; attempt 2 ends done and still queues a waiting resume.
		repo.Branch("tick-ho", "main")
		for _, tc := range []struct {
			reason string
			kind   string
		}{
			{"ci", "interrupt"},
			{jobReasonReviewChanges, "limit"},
		} {
			isHO := e.issue("Self-blocked "+tc.reason+" "+tc.kind, IssueInput{})
			e.sql(`UPDATE issues SET assignee_id = ? WHERE id = ?`, f.bot.UserID, isHO.ID)
			jID := "j-ex-ho-" + tc.reason + "-" + tc.kind
			e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, ignores_blockers, state, attempt, detail, created_at)
				VALUES (?, ?, ?, ?, ?, 'codex', ?, TRUE, 'queued', 0, '', ?)`,
				jID, f.bot.UserID, isHO.ID, e.p.ID, f.runner.ID, tc.reason, fake.Now().UnixMilli())
			e.sql(`DELETE FROM agent_jobs WHERE state = 'queued' AND id <> ?`, jID)
			rj1 := f.handoffOne(curInst)
			if rj1.ID != jID {
				t.Fatalf("expected %s handed off, got %s", jID, rj1.ID)
			}
			f.poll(curInst, []RunnerRunningRef{{Job: rj1.ID, Attempt: rj1.Attempt}}, 0)
			repo.Commit("tick-ho", "bot", "after attempt 1 start")
			must(e.LinkIssue(ctx, f.bot, bNoPR.ID, "blocks", isHO.ID))(t)
			if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE job_id = ? AND kind = ?`, jID, inputKindIssueBlocked); n != 0 {
				t.Fatalf("expected agent LinkIssue not to insert issue_blocked input, got %d", n)
			}
			repo.Commit("tick-ho", "bot", "after agent link")
			wantReason := "resume"
			if tc.kind == "interrupt" {
				curInst = "inst-ho-" + tc.reason
				f.poll(curInst, nil, 0)
			} else {
				wantReason = "limit"
				limUntil := fake.Now().Add(time.Minute).UnixMilli()
				e.ok(e.RunnerEnd(ctx, f.ra, rj1.ID, RunnerEndInput{Attempt: rj1.Attempt, Outcome: "limit", Detail: "usage cap", Until: &limUntil}))
				repo.Commit("tick-ho", "bot", "expire limit 1")
				repo.Commit("tick-ho", "bot", "expire limit 2")
				e.ok(e.refreshIssueWaitTx(ctx, isHO.ID))
			}
			var mid struct {
				State           string `db:"state"`
				Reason          string `db:"reason"`
				IgnoresBlockers bool   `db:"ignores_blockers"`
				Detail          string `db:"detail"`
				StartedAt       *int64 `db:"started_at"`
				FirstStartedAt  *int64 `db:"first_started_at"`
			}
			e.ok(e.DB.Q().Get(ctx, &mid, `SELECT state, reason, ignores_blockers, detail, started_at, first_started_at FROM agent_jobs WHERE id = ?`, jID))
			if mid.State != jobQueued || mid.Reason != wantReason || !mid.IgnoresBlockers || mid.Detail == waitBlocker || mid.StartedAt != nil || mid.FirstStartedAt == nil {
				t.Fatalf("%s/%s: unexpected requeued state: %+v", tc.reason, tc.kind, mid)
			}
			rj2 := f.handoffOne(curInst)
			if rj2.ID != jID || rj2.Attempt != 2 || rj2.Reason != wantReason {
				t.Fatalf("%s/%s: expected attempt 2 with reason=%s, got %+v", tc.reason, tc.kind, wantReason, rj2)
			}
			f.poll(curInst, []RunnerRunningRef{{Job: rj2.ID, Attempt: rj2.Attempt}}, 0)
			e.ok(e.RunnerEnd(ctx, f.ra, rj2.ID, RunnerEndInput{Attempt: rj2.Attempt, Outcome: "done"}))
			var hoRes struct {
				Reason          string `db:"reason"`
				IgnoresBlockers bool   `db:"ignores_blockers"`
				Detail          string `db:"detail"`
			}
			if err := e.DB.Q().Get(ctx, &hoRes, `SELECT reason, ignores_blockers, detail FROM agent_jobs WHERE issue_id = ? AND state = 'queued'`, isHO.ID); err != nil {
				t.Fatalf("%s/%s: expected waiting resume queued after attempt 2 ended done, err=%v", tc.reason, tc.kind, err)
			}
			if hoRes.Reason != "resume" || hoRes.IgnoresBlockers || hoRes.Detail != waitBlocker {
				t.Fatalf("%s/%s: expected waiting resume without ignores_blockers, got %+v", tc.reason, tc.kind, hoRes)
			}
		}
		_ = doneStatus
	})
}

func TestMessageAgentKeepsReadyStackBase(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		e.HTTP = fake.Client()
		f := e.runnerSetup("StackMsgBox", worksForMembers)
		e.clock = fake.Now
		must(e.UpdateRunner(ctx, e.owner, f.runner.ID, RunnerInput{MaxJobs: ptr(int64(4))}))(t)
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsStack: ptr(true)}))(t)

		repo := fake.NewRepo("nova-works/stackmsg", true)
		app := fake.NewApp("nova-works")
		instID := app.Install(repo)
		_, _, _ = e.connected(app, instID, repo)

		top := f.bot
		worker := e.runnerAgent(e.owner, "StackWorker")
		must(e.SetAgentSetup(ctx, e.owner, top.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForMembers, AtOnce: 2, Enabled: true,
		}))(t)
		must(e.SetAgentSetup(ctx, e.owner, worker.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForMembers, AtOnce: 2, Enabled: true,
		}))(t)
		nTop := must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{Role: "Lead", AgentID: top.UserID}))(t)
		must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{Role: "Worker", AgentID: worker.UserID, ParentID: &nTop.ID}))(t)

		// Create blocker issue with an open green PR ready to stack on.
		blocker := e.issue("Stack blocker PR", IssueInput{AssigneeID: &worker.UserID})
		rjB := f.handoffOne("inst-stack-1")
		repo.Branch(rjB.Repo.Branch, "main")
		hB := repo.Commit(rjB.Repo.Branch, "bot", "blocker work")
		must(e.RunnerPullRequest(ctx, f.ra, rjB.ID, RunnerPullRequestInput{
			Attempt: rjB.Attempt, Branch: rjB.Repo.Branch, Head: hB, Title: blocker.Key + " Blocker", Body: "Ready",
		}))(t)
		sB := repo.AddCheckSuite(hB, "completed", "success")
		repo.AddCheckRun(sB, "ci", "completed", "success", "")
		repo.Build(hB, "SUCCESS")
		e.ok(e.RunnerEnd(ctx, f.ra, rjB.ID, RunnerEndInput{Attempt: rjB.Attempt, Outcome: "done"}))
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))

		topKey, _ := activeJobActor(t, e, f, top, e.p.ID)
		target := e.issue("Stacked msg target", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		must(e.LinkIssue(ctx, e.owner, blocker.ID, "blocks", target.ID))(t)

		// Direct agent_message job keeps the ready blocker stack base and old-runner guard.
		msgRes := must(e.MessageAgent(ctx, topKey, MessageAgentInput{To: worker.UserID, Task: target.ID, Text: "Ready to stack?"}))(t)
		if !msgRes.Queued {
			t.Fatalf("expected queued message job, got %+v", msgRes)
		}
		jobRow := must(e.Job(ctx, e.owner, msgRes.JobID))(t)
		proj := must(e.Project(ctx, e.owner, e.p.ID))(t).Project
		if oldWait, err := oldRunnerWait(ctx, e.DB.Q(), proj, jobRow); err != nil || oldWait != waitOldRunner {
			t.Fatalf("expected oldRunnerWait=%q for stacked agent_message, got %q err=%v", waitOldRunner, oldWait, err)
		}
		var topRunning []RunnerRunningRef
		e.ok(e.DB.Q().Select(ctx, &topRunning, `SELECT id AS job, attempt FROM agent_jobs
			WHERE runner_id = ? AND (state = 'running' OR (state = 'queued' AND handed_at IS NOT NULL)) ORDER BY id`, f.runner.ID))
		polled := f.poll("inst-collab", topRunning, 4)
		var rjMsg *RunnerJob
		for i := range polled.Jobs {
			if polled.Jobs[i].ID == msgRes.JobID {
				rjMsg = &polled.Jobs[i]
			}
		}
		if rjMsg == nil || rjMsg.Repo == nil || rjMsg.Repo.BaseBranch != rjB.Repo.Branch {
			t.Fatalf("expected agent_message job to keep stack base %s, got %+v", rjB.Repo.Branch, rjMsg)
		}
		// End without acking the agent_message input -> followUpJob creates a new agent_message job
		// with ignores_blockers=false that also keeps the ready blocker stack base.
		e.ok(e.RunnerEnd(ctx, f.ra, rjMsg.ID, RunnerEndInput{Attempt: rjMsg.Attempt, Outcome: "done"}))
		var follow struct {
			ID              string `db:"id"`
			Reason          string `db:"reason"`
			IgnoresBlockers bool   `db:"ignores_blockers"`
		}
		e.ok(e.DB.Q().Get(ctx, &follow, `SELECT id, reason, ignores_blockers FROM agent_jobs WHERE issue_id = ? AND state = 'queued'`, target.ID))
		if follow.Reason != "agent_message" || follow.IgnoresBlockers {
			t.Fatalf("expected follow-up agent_message with ignores_blockers=false, got %+v", follow)
		}
		polled2 := f.poll("inst-collab", topRunning, 4)
		var rjFollow *RunnerJob
		for i := range polled2.Jobs {
			if polled2.Jobs[i].ID == follow.ID {
				rjFollow = &polled2.Jobs[i]
			}
		}
		if rjFollow == nil || rjFollow.Repo == nil || rjFollow.Repo.BaseBranch != rjB.Repo.Branch {
			t.Fatalf("expected follow-up agent_message job to keep stack base %s, got %+v", rjB.Repo.Branch, rjFollow)
		}
	})
}

func TestStackResumeWaitsForBlockerToFinish(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		e.HTTP = fake.Client()
		f := e.runnerSetup("StackWaitDoneBox", worksForMembers)
		e.clock = fake.Now
		must(e.UpdateRunner(ctx, e.owner, f.runner.ID, RunnerInput{MaxJobs: ptr(int64(4))}))(t)
		// Disable automatic CI wake jobs so flipping a blocker's checks red/green below does not queue a ci job on the blocker.
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsStack: ptr(true), AgentsCIAttempts: ptr(int64(0))}))(t)

		repo := fake.NewRepo("nova-works/stackwait", true)
		app := fake.NewApp("nova-works")
		instID := app.Install(repo)
		_, _, _ = e.connected(app, instID, repo)

		lead := f.bot
		coder := e.runnerAgent(e.owner, "WaitDoneCoder")
		must(e.SetAgentSetup(ctx, e.owner, lead.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForMembers, AtOnce: 2, Enabled: true,
		}))(t)
		must(e.SetAgentSetup(ctx, e.owner, coder.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForMembers, AtOnce: 2, Enabled: true,
		}))(t)
		nLead := must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{Role: "Lead", AgentID: lead.UserID}))(t)
		must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{Role: "Coder", AgentID: coder.UserID, ParentID: &nLead.ID}))(t)

		setChecks := func(head, status, conclusion, wantBuildState string) {
			s := repo.AddCheckSuite(head, "completed", conclusion)
			repo.AddCheckRun(s, "ci", "completed", conclusion, "")
			repo.Build(head, status)
			e.sql(`UPDATE git_repos SET next_read_at = 0`)
			e.ok(e.ReadGitRepos(ctx))
			var gotState string
			e.ok(e.DB.Q().Get(ctx, &gotState, `SELECT COALESCE(build_state, '') FROM git_changes WHERE head = ? ORDER BY id DESC LIMIT 1`, head))
			if gotState != wantBuildState {
				t.Fatalf("expected build_state=%q for head %s, got %q", wantBuildState, head, gotState)
			}
		}
		ackInputs := func(groups []RunnerJobInputs) {
			for _, g := range groups {
				var ids []string
				for _, it := range g.Items {
					ids = append(ids, it.ID)
				}
				if len(ids) > 0 {
					e.ok(e.RunnerInputs(ctx, f.ra, g.Job, RunnerInputsAck{Delivered: ids}))
				}
			}
		}
		mkGreenBlocker := func(title string) (IssueDetail, string, RunnerPullRequestOutput) {
			b := e.issue(title, IssueInput{AssigneeID: &coder.UserID})
			rj := f.handoffOne("inst-1")
			if rj.Issue.ID != b.ID {
				t.Fatalf("expected blocker %s handed off, got %s", b.ID, rj.Issue.ID)
			}
			repo.Branch(rj.Repo.Branch, "main")
			h := repo.Commit(rj.Repo.Branch, "bot", title)
			pr := must(e.RunnerPullRequest(ctx, f.ra, rj.ID, RunnerPullRequestInput{
				Attempt: rj.Attempt, Branch: rj.Repo.Branch, Head: h, Title: b.Key + " " + title, Body: "Ready",
			}))(t)
			setChecks(h, "SUCCESS", "success", "passed")
			pAck := f.poll("inst-1", []RunnerRunningRef{{Job: rj.ID, Attempt: rj.Attempt}}, 4)
			ackInputs(pAck.Inputs)
			e.ok(e.RunnerEnd(ctx, f.ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: "done"}))
			return b, h, pr
		}
		pollNoJob := func(t *testing.T, targetID string) {
			t.Helper()
			p := f.poll("inst-1", nil, 4)
			for _, j := range p.Jobs {
				if j.Issue.ID == targetID {
					t.Fatalf("expected target job %s not handed off while waiting for blocker to finish, got %+v", targetID, j)
				}
			}
			if len(p.Jobs) != 0 {
				t.Fatalf("expected no job handed off while waiting for blocker to finish, got %+v", p.Jobs)
			}
		}
		rawJob := func(id string) AgentJob {
			var j AgentJob
			e.ok(e.DB.Q().Get(ctx, &j, jobSelect+`WHERE j.id = ?`, id))
			return j
		}
		rawDetail := func(id string) string {
			return rawJob(id).Detail
		}

		// Cases 1-3: done without changes, failed, and time without a PR while blocker PR is open and green.
		for _, tc := range []struct {
			name    string
			outcome string
		}{
			{name: "done", outcome: "done"},
			{name: "failed", outcome: "failed"},
			{name: "time", outcome: "time"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				blocker, bHead, bPR := mkGreenBlocker("Blocker " + tc.name)
				target := e.issue("Target "+tc.name, IssueInput{AssigneeID: &coder.UserID})
				must(e.LinkIssue(ctx, e.owner, blocker.ID, "blocks", target.ID))(t)
				startable := func() bool {
					t.Helper()
					pr := must(e.Project(ctx, e.owner, e.p.ID))(t).Project
					setup := must(loadSetup(ctx, e.DB.Q(), coder.UserID))(t)
					return must(agentHasRunningOrStartableJob(ctx, e.DB.Q(), pr, setup, coder.UserID, fake.Now().UnixMilli()))(t)
				}
				if tc.name == "done" && !startable() {
					t.Fatal("expected a job that may start on a green blocker to count as startable")
				}
				rj := f.handoffOne("inst-1")
				if rj.Issue.ID != target.ID || rj.Repo == nil || rj.Repo.BaseBranch == "" {
					t.Fatalf("expected %s target started on green blocker base, got %+v", tc.name, rj)
				}
				pAck := f.poll("inst-1", []RunnerRunningRef{{Job: rj.ID, Attempt: rj.Attempt}}, 4)
				ackInputs(pAck.Inputs)
				e.ok(e.RunnerEnd(ctx, f.ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: tc.outcome}))

				ended := rawJob(rj.ID)
				if tc.outcome == "done" {
					if ended.State != jobDone || ended.Detail != emptyDoneDetailText {
						t.Fatalf("expected ended done job with %q, got state=%s detail=%q", emptyDoneDetailText, ended.State, ended.Detail)
					}
				} else {
					if ended.State != jobFailed {
						t.Fatalf("expected ended %s job state=failed, got %s", tc.outcome, ended.State)
					}
					if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'agent.job_failed'`, target.ID); n != 0 {
						t.Fatalf("expected no agent.job_failed when resume queued for %s, got %d", tc.outcome, n)
					}
					if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ? AND cause = ?`, target.ID, stuckCauseJobFailed); n != 0 {
						t.Fatalf("expected no job_failed lead_stuck event when resume queued for %s, got %d", tc.outcome, n)
					}
				}

				var resumeID string
				e.ok(e.DB.Q().Get(ctx, &resumeID, `SELECT id FROM agent_jobs WHERE issue_id = ? AND state = 'queued' AND reason = 'resume'`, target.ID))
				if res := rawJob(resumeID); res.Detail != waitBlockerDone || res.IgnoresBlockers {
					t.Fatalf("expected queued resume with waitBlockerDone and ignores_blockers=false, got %+v", res)
				}
				if st := e.load(target.ID).AgentState; deref(st) != agentQueued {
					t.Fatalf("expected issue agent_state=%s, got %q", agentQueued, deref(st))
				}

				// Must not start immediately on the green blocker PR, nor loop when checks go green -> red -> green.
				pollNoJob(t, target.ID)
				setChecks(bHead, "FAILURE", "failure", "failed")
				if d := rawDetail(resumeID); d != waitBlockerDone {
					t.Fatalf("expected detail %q after blocker turned red, got %q", waitBlockerDone, d)
				}
				pollNoJob(t, target.ID)
				setChecks(bHead, "SUCCESS", "success", "passed")
				if d := rawDetail(resumeID); d != waitBlockerDone {
					t.Fatalf("expected detail %q after blocker turned green again, got %q", waitBlockerDone, d)
				}
				pollNoJob(t, target.ID)

				// In the done subtest, also verify wait-reason integrations while waiting on waitBlockerDone.
				if tc.name == "done" {
					// The idle check sees a free agent whose work is held by the blocker.
					if startable() {
						t.Fatal("expected an agent whose only job waits for its blocker to finish to count as idle")
					}
					idleProject := must(e.Project(ctx, e.owner, e.p.ID))(t).Project
					work := must(loadTeamIdleOpenWork(ctx, e.DB.Q(), idleProject, []string{coder.UserID}, fake.Now().UnixMilli()))(t)
					if len(work.Blockers) != 1 || work.Blockers[0].ID != blocker.ID || work.Blockers[0].HeldCount != 1 {
						t.Fatalf("expected the issue to count as held by its blocker, got %+v", work.Blockers)
					}
					// FindNoNextEvents stays silent even past 30m with the runner away.
					e.sql(`UPDATE runners SET last_seen_at = ? WHERE id = ?`, fake.Now().Add(-2*time.Hour).UnixMilli(), f.runner.ID)
					finds, err := FindNoNextEvents(ctx, e.DB, fake.Now())
					if err != nil {
						t.Fatalf("FindNoNextEvents: %v", err)
					}
					for _, find := range finds {
						if find.IssueID == target.ID {
							t.Fatalf("expected FindNoNextEvents to stay silent for waitBlockerDone, got %+v", find)
						}
					}
					// CheckMissingRunners does not notify runner away when only waitBlockerDone waits.
					e.ok(e.CheckMissingRunners(ctx, fake.Now()))
					if n := e.count(`SELECT COUNT(*) FROM notifications n JOIN events ev ON ev.id = n.event_id WHERE ev.kind = ?`, noticeRunnerAway); n != 0 {
						t.Fatalf("expected no runner_away notice for waitBlockerDone, got %d", n)
					}
					// Restore runner online so sweepLeadBlockerWait and message delivery see it live.
					e.sql(`UPDATE runners SET last_seen_at = ? WHERE id = ?`, fake.Now().UnixMilli(), f.runner.ID)
					e.sql(`UPDATE runners SET missing_notified_at = NULL WHERE id = ?`, f.runner.ID)

					// team_collab status text recognizes waitBlockerDone.
					pObj := must(e.Project(ctx, e.owner, e.p.ID))(t).Project
					resRow := rawJob(resumeID)
					note, err := e.messageJobWaitNote(ctx, e.DB.Q(), pObj, resRow, coder.UserID, e.owner.UserID, resRow.Detail, fake.Now().UnixMilli())
					if err != nil || !strings.Contains(note, "without a pull request") {
						t.Fatalf("expected waitBlockerDone explanation from messageJobWaitNote, got %q err=%v", note, err)
					}

					// loadLeadWaitingItems skips waitBlockerDone.
					items, total, err := loadLeadWaitingItems(ctx, e.DB.Q(), pObj, lead.UserID, 0, []string{coder.UserID}, map[string]string{coder.UserID: "WaitDoneCoder"})
					if err != nil || total != 0 || len(items) != 0 {
						t.Fatalf("expected loadLeadWaitingItems to skip waitBlockerDone, got total=%d items=%+v err=%v", total, items, err)
					}

					// sweepLeadBlockerWait wakes the lead after 5m when the coder is free.
					back := fake.Now().Add(-6 * time.Minute).UnixMilli()
					e.sql(`UPDATE agent_jobs SET created_at = ? WHERE id = ?`, back, resumeID)
					e.sql(`UPDATE issue_links SET created_at = ? WHERE source_id = ? AND target_id = ?`, back, blocker.ID, target.ID)
					e.ok(e.SweepLeadWatch(ctx, fake.Now()))
					if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ? AND cause = ?`, target.ID, stuckCauseBlockerWait); n != 1 {
						t.Fatalf("expected 1 blocker_wait lead_stuck event for waitBlockerDone, got %d", n)
					}
					// Clean up the lead_stuck wake job before checking target polling/message wake.
					e.sql(`DELETE FROM agent_jobs WHERE talk_id IS NOT NULL AND state = 'queued'`)

					// A direct message wakes the waitBlockerDone job; after it finishes done without a PR,
					// a new resume job waits with waitBlockerDone again.
					must(e.MessageJob(ctx, e.owner, resumeID, "Status check?"))(t)
					if d := rawDetail(resumeID); d != "" {
						t.Fatalf("expected direct message to clear waitBlockerDone, got %q", d)
					}
					rjMsg := f.handoffOne("inst-1")
					if rjMsg.ID != resumeID {
						t.Fatalf("expected woken job %s handed off, got %s", resumeID, rjMsg.ID)
					}
					pMsgAck := f.poll("inst-1", []RunnerRunningRef{{Job: rjMsg.ID, Attempt: rjMsg.Attempt}}, 4)
					ackInputs(pMsgAck.Inputs)
					e.ok(e.RunnerEnd(ctx, f.ra, rjMsg.ID, RunnerEndInput{Attempt: rjMsg.Attempt, Outcome: "done"}))
					e.ok(e.DB.Q().Get(ctx, &resumeID, `SELECT id FROM agent_jobs WHERE issue_id = ? AND state = 'queued' AND reason = 'resume'`, target.ID))
					if d := rawDetail(resumeID); d != waitBlockerDone {
						t.Fatalf("expected new resume job back on waitBlockerDone after message run, got %q", d)
					}
					pollNoJob(t, target.ID)
				}

				// Merging the blocker PR clears waitBlockerDone and starts the single resume job on the default branch.
				repo.Merge(bPR.Number, "squash")
				e.sql(`UPDATE git_repos SET next_read_at = 0`)
				e.ok(e.ReadGitRepos(ctx))
				if d := rawDetail(resumeID); d != "" {
					t.Fatalf("expected waitBlockerDone cleared after blocker merged, got %q", d)
				}
				rjRes := f.handoffOne("inst-1")
				if rjRes.ID != resumeID || (rjRes.Repo != nil && rjRes.Repo.BaseBranch != "") {
					t.Fatalf("expected resume job %s started without stack base, got id=%s repo=%+v", resumeID, rjRes.ID, rjRes.Repo)
				}
				pResAck := f.poll("inst-1", []RunnerRunningRef{{Job: rjRes.ID, Attempt: rjRes.Attempt}}, 4)
				ackInputs(pResAck.Inputs)
				e.ok(e.RunnerEnd(ctx, f.ra, rjRes.ID, RunnerEndInput{Attempt: rjRes.Attempt, Outcome: "done"}))
				if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND state = 'queued'`, target.ID); n != 0 {
					t.Fatalf("expected no extra resume after unblocked job ended done, got %d", n)
				}
			})
		}

		// Case 4: A job that ended with a stacked PR of its own (or on an issue with one) is not requeued.
		bStack, _, _ := mkGreenBlocker("Blocker for stacked PR")
		stacked := e.issue("Stacked child with PR", IssueInput{AssigneeID: &coder.UserID})
		must(e.LinkIssue(ctx, e.owner, bStack.ID, "blocks", stacked.ID))(t)
		rjSt := f.handoffOne("inst-1")
		repo.Branch(rjSt.Repo.Branch, rjSt.Repo.BaseBranch)
		hSt := repo.Commit(rjSt.Repo.Branch, "bot", "stacked change")
		must(e.RunnerPullRequest(ctx, f.ra, rjSt.ID, RunnerPullRequestInput{
			Attempt: rjSt.Attempt, Branch: rjSt.Repo.Branch, Head: hSt, Title: stacked.Key + " Stacked", Body: "Done",
		}))(t)
		pStAck := f.poll("inst-1", []RunnerRunningRef{{Job: rjSt.ID, Attempt: rjSt.Attempt}}, 4)
		ackInputs(pStAck.Inputs)
		e.ok(e.RunnerEnd(ctx, f.ra, rjSt.ID, RunnerEndInput{Attempt: rjSt.Attempt, Outcome: "done"}))
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND state = 'queued'`, stacked.ID); n != 0 {
			t.Fatalf("expected no resume after done job opened stacked PR, got %d", n)
		}
		// A later failing job on the same issue while its stacked PR is still open also queues no resume.
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, created_at)
			VALUES ('j-stacked-fail', ?, ?, ?, ?, 'codex', 'resume', 'queued', 0, '', ?)`,
			coder.UserID, stacked.ID, e.p.ID, f.runner.ID, fake.Now().UnixMilli())
		rjStFail := f.handoffOne("inst-1")
		if rjStFail.ID != "j-stacked-fail" {
			t.Fatalf("expected j-stacked-fail handed off, got %s", rjStFail.ID)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, rjStFail.ID, RunnerEndInput{Attempt: rjStFail.Attempt, Outcome: "failed", Detail: "transient"}))
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND state = 'queued'`, stacked.ID); n != 0 {
			t.Fatalf("expected no resume after failing job on issue with open stacked PR, got %d", n)
		}

		// Case 5: Undelivered noBlockerInputKinds input prevents queuing waitBlockerDone resume on failure.
		bMsg, _, _ := mkGreenBlocker("Blocker with msg input")
		msgTarget := e.issue("Target with unread msg", IssueInput{AssigneeID: &coder.UserID})
		must(e.LinkIssue(ctx, e.owner, bMsg.ID, "blocks", msgTarget.ID))(t)
		rjMT := f.handoffOne("inst-1")
		e.sql(`INSERT INTO agent_job_inputs (id, job_id, kind, body, created_at) VALUES ('inp-am-wd', ?, 'agent_message', 'Ping', ?)`,
			rjMT.ID, fake.Now().UnixMilli())
		e.ok(e.RunnerEnd(ctx, f.ra, rjMT.ID, RunnerEndInput{Attempt: rjMT.Attempt, Outcome: "failed", Detail: "boom"}))
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND state = 'queued' AND reason = 'resume'`, msgTarget.ID); n != 0 {
			t.Fatalf("expected no waitBlockerDone resume when unread agent_message waits, got %d", n)
		}

		// Case 6: Job owing work ends done without a PR, green blocker, unread agent_message:
		// follow-up becomes reason=resume, starts at once, and after it ends done without a PR
		// one resume job waits with waitBlockerDone and starts once the blocker is merged.
		bDoneMsg, _, bDoneMsgPR := mkGreenBlocker("Blocker with done msg input")
		doneMsgTarget := e.issue("Target done with unread msg", IssueInput{AssigneeID: &coder.UserID})
		must(e.LinkIssue(ctx, e.owner, bDoneMsg.ID, "blocks", doneMsgTarget.ID))(t)
		rjDM := f.handoffOne("inst-1")
		if rjDM.Issue.ID != doneMsgTarget.ID || rjDM.Repo == nil || rjDM.Repo.BaseBranch == "" {
			t.Fatalf("expected doneMsgTarget started on green blocker base, got %+v", rjDM)
		}
		pDMAck := f.poll("inst-1", []RunnerRunningRef{{Job: rjDM.ID, Attempt: rjDM.Attempt}}, 4)
		ackInputs(pDMAck.Inputs)
		e.sql(`INSERT INTO agent_job_inputs (id, job_id, kind, body, created_at) VALUES ('inp-am-done-wd', ?, 'agent_message', ?, ?)`,
			rjDM.ID, "Status?", fake.Now().UnixMilli())
		e.ok(e.RunnerEnd(ctx, f.ra, rjDM.ID, RunnerEndInput{Attempt: rjDM.Attempt, Outcome: "done"}))
		var followID string
		e.ok(e.DB.Q().Get(ctx, &followID, `SELECT id FROM agent_jobs WHERE issue_id = ? AND state = 'queued'`, doneMsgTarget.ID))
		followJob := rawJob(followID)
		if followJob.Reason != "resume" || followJob.Detail != "" || followJob.IgnoresBlockers {
			t.Fatalf("expected follow-up resume starting immediately without ignores_blockers, got %+v", followJob)
		}
		rjDMFollow := f.handoffOne("inst-1")
		if rjDMFollow.ID != followID || rjDMFollow.Repo == nil || rjDMFollow.Repo.BaseBranch == "" {
			t.Fatalf("expected follow-up resume %s handed off immediately on green blocker base, got %+v", followID, rjDMFollow)
		}
		pDMFAck := f.poll("inst-1", []RunnerRunningRef{{Job: rjDMFollow.ID, Attempt: rjDMFollow.Attempt}}, 4)
		ackInputs(pDMFAck.Inputs)
		e.ok(e.RunnerEnd(ctx, f.ra, rjDMFollow.ID, RunnerEndInput{Attempt: rjDMFollow.Attempt, Outcome: "done"}))
		var doneMsgResumeID string
		e.ok(e.DB.Q().Get(ctx, &doneMsgResumeID, `SELECT id FROM agent_jobs WHERE issue_id = ? AND state = 'queued' AND reason = 'resume'`, doneMsgTarget.ID))
		if res := rawJob(doneMsgResumeID); res.Detail != waitBlockerDone || res.IgnoresBlockers {
			t.Fatalf("expected one queued resume waiting with waitBlockerDone after done+agent_message follow-up, got %+v", res)
		}
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND state = 'queued'`, doneMsgTarget.ID); n != 1 {
			t.Fatalf("expected exactly 1 queued job for doneMsgTarget, got %d", n)
		}
		pollNoJob(t, doneMsgTarget.ID)
		repo.Merge(bDoneMsgPR.Number, "squash")
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		if d := rawDetail(doneMsgResumeID); d != "" {
			t.Fatalf("expected waitBlockerDone cleared after blocker merged, got %q", d)
		}
		rjDMAfter := f.handoffOne("inst-1")
		if rjDMAfter.ID != doneMsgResumeID || (rjDMAfter.Repo != nil && rjDMAfter.Repo.BaseBranch != "") {
			t.Fatalf("expected doneMsgResume %s started without stack base after merge, got %+v", doneMsgResumeID, rjDMAfter)
		}
		pDMAAck := f.poll("inst-1", []RunnerRunningRef{{Job: rjDMAfter.ID, Attempt: rjDMAfter.Attempt}}, 4)
		ackInputs(pDMAAck.Inputs)
		e.ok(e.RunnerEnd(ctx, f.ra, rjDMAfter.ID, RunnerEndInput{Attempt: rjDMAfter.Attempt, Outcome: "done"}))
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND state = 'queued'`, doneMsgTarget.ID); n != 0 {
			t.Fatalf("expected no extra queued job after doneMsgTarget completed, got %d", n)
		}

		// Case 7: Blocker's green PR references the blocked issue ('Refs KEY') or names both keys in its title:
		// done, failed, and time still queue the waitBlockerDone resume job.
		for _, tc := range []struct {
			name      string
			outcome   string
			titleBoth bool
			wantMoves bool
		}{
			{name: "refs_done", outcome: "done", wantMoves: false},
			{name: "refs_failed", outcome: "failed", wantMoves: false},
			{name: "refs_time", outcome: "time", wantMoves: false},
			{name: "title_both_done", outcome: "done", titleBoth: true, wantMoves: true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				target := e.issue("Target "+tc.name, IssueInput{})
				blocker := e.issue("Blocker "+tc.name, IssueInput{AssigneeID: &coder.UserID})
				rjB := f.handoffOne("inst-1")
				if rjB.Issue.ID != blocker.ID {
					t.Fatalf("expected blocker %s handed off, got %s", blocker.ID, rjB.Issue.ID)
				}
				repo.Branch(rjB.Repo.Branch, "main")
				hB := repo.Commit(rjB.Repo.Branch, "bot", "Blocker "+tc.name)
				prTitle := blocker.Key + " Blocker " + tc.name
				prBody := "Ready\n\nRefs " + target.Key
				if tc.titleBoth {
					prTitle = blocker.Key + " " + target.Key + " Blocker " + tc.name
					prBody = "Ready"
				}
				must(e.RunnerPullRequest(ctx, f.ra, rjB.ID, RunnerPullRequestInput{
					Attempt: rjB.Attempt, Branch: rjB.Repo.Branch, Head: hB, Title: prTitle, Body: prBody,
				}))(t)
				// Force storePull to re-run planChangeLinks so ReadGitRepos links the PR text/title keys.
				e.sql(`UPDATE git_changes SET changed_at = 0 WHERE head = ?`, hB)
				setChecks(hB, "SUCCESS", "success", "passed")
				pBAck := f.poll("inst-1", []RunnerRunningRef{{Job: rjB.ID, Attempt: rjB.Attempt}}, 4)
				ackInputs(pBAck.Inputs)
				e.ok(e.RunnerEnd(ctx, f.ra, rjB.ID, RunnerEndInput{Attempt: rjB.Attempt, Outcome: "done"}))

				var linkedMoves bool
				if err := e.DB.Q().Get(ctx, &linkedMoves, `SELECT ci.moves FROM git_change_issues ci JOIN git_changes gc ON gc.id = ci.change_id
					WHERE ci.issue_id = ? AND NOT ci.removed AND gc.head = ?`, target.ID, hB); err != nil {
					t.Fatalf("%s: expected git_change_issues row for %s on %s: %v", tc.name, target.Key, hB, err)
				}
				if linkedMoves != tc.wantMoves {
					t.Fatalf("%s: expected git_change_issues.moves=%v, got %v", tc.name, tc.wantMoves, linkedMoves)
				}

				must(e.LinkIssue(ctx, e.owner, blocker.ID, "blocks", target.ID))(t)
				must(e.UpdateIssue(ctx, e.owner, target.ID, IssueInput{AssigneeID: &coder.UserID}))(t)
				rjT := f.handoffOne("inst-1")
				if rjT.Issue.ID != target.ID || rjT.Repo == nil || rjT.Repo.BaseBranch == "" {
					t.Fatalf("%s: expected target started on green blocker base, got %+v", tc.name, rjT)
				}
				pTAck := f.poll("inst-1", []RunnerRunningRef{{Job: rjT.ID, Attempt: rjT.Attempt}}, 4)
				ackInputs(pTAck.Inputs)
				e.ok(e.RunnerEnd(ctx, f.ra, rjT.ID, RunnerEndInput{Attempt: rjT.Attempt, Outcome: tc.outcome}))

				var res AgentJob
				e.ok(e.DB.Q().Get(ctx, &res, jobSelect+`WHERE j.issue_id = ? AND j.state = 'queued' AND j.reason = 'resume'`, target.ID))
				if res.Detail != waitBlockerDone || res.IgnoresBlockers {
					t.Fatalf("%s: expected queued resume with waitBlockerDone and ignores_blockers=false, got %+v", tc.name, res)
				}
				pollNoJob(t, target.ID)
			})
		}
	})
}

func TestSquashMergeBasesRecordedAndSent(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		e.HTTP = fake.Client()
		f := e.runnerSetup("Box", worksForOwner)
		e.clock = fake.Now
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{
			AgentsStack: ptr(true), AgentsRights: ptr(rightsFull), AgentsMerge: ptr(mergeTopAgent), AgentsReviewerID: ptr(f.bot.UserID),
		}))(t)
		must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{Role: "Lead", AgentID: f.bot.UserID}))(t)

		repo := fake.NewRepo("nova-works/rocket", true)
		app := fake.NewApp("nova-works")
		instID := app.Install(repo)
		_, repoID, _ := e.connected(app, instID, repo)
		var gr gitRepo
		e.ok(e.DB.Q().Get(ctx, &gr, `SELECT * FROM git_repos WHERE id = ?`, repoID))
		proj := must(e.Project(ctx, e.owner, e.p.ID))(t).Project

		openAndPush := func(title string) (IssueDetail, RunnerJob, string, RunnerPullRequestOutput) {
			t.Helper()
			is := e.issue(title, IssueInput{AssigneeID: &f.bot.UserID})
			rj := f.handoffOne("inst-sq")
			repo.Branch(rj.Repo.Branch, "main")
			head := repo.Commit(rj.Repo.Branch, "bot", title)
			pr := must(e.RunnerPullRequest(ctx, f.ra, rj.ID, RunnerPullRequestInput{
				Attempt: rj.Attempt, Branch: rj.Repo.Branch, Head: head, Title: is.Key + " " + title, Body: "Done",
			}))(t)
			e.ok(e.RunnerEnd(ctx, f.ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: "done"}))
			return is, rj, head, pr
		}

		mergeWithMethod := func(is IssueDetail, prNum int64, squash, mergeCommit, rebase bool) (string, string) {
			t.Helper()
			repo.SetMergeMethods(squash, mergeCommit, rebase)
			tok := must(e.mintRepoToken(ctx, gr, map[string]string{"pull_requests": "write", "contents": "read"}))(t)
			if repo.IsPullDraft(prNum) {
				e.ok(e.github().Token(tok).MarkPullReady(ctx, repo.PullNodeID(prNum)))
			}
			pd := must(e.github().Token(tok).Pull(ctx, repo.Name(), prNum))(t)
			_, merged, err := e.claimAndMergePull(ctx, systemActor, mergeTopAgent, proj, is.Issue, gr, pd)
			e.ok(err)
			if !merged {
				t.Fatalf("expected PR #%d merged", prNum)
			}
			return pd.Head, repo.BranchHead("main")
		}

		// PR 1: squash-merged by Kura.
		is1, rj1, _, pr1 := openAndPush("Squashed PR")
		h1, s1 := mergeWithMethod(is1, pr1.Number, true, false, false)

		// PR 2: merge-commit merged by Kura (must NOT appear in squash_bases).
		is2, _, _, pr2 := openAndPush("Merge commit PR")
		h2, s2 := mergeWithMethod(is2, pr2.Number, false, true, false)

		// PR 3: rebase merged by Kura (must NOT appear in squash_bases).
		is3, _, _, pr3 := openAndPush("Rebase PR")
		h3, s3 := mergeWithMethod(is3, pr3.Number, false, false, true)

		var rows []struct {
			PRNumber       int64  `db:"pr_number"`
			MergeMethod    string `db:"merge_method"`
			MergeCommitSHA string `db:"merge_commit_sha"`
			MergedHeadSHA  string `db:"merged_head_sha"`
		}
		e.ok(e.DB.Q().Select(ctx, &rows, `SELECT pr_number, merge_method, merge_commit_sha, merged_head_sha FROM agent_pull_merges WHERE repo_id = ? ORDER BY pr_number`, repoID))
		if len(rows) != 3 {
			t.Fatalf("expected 3 agent_pull_merges rows, got %+v", rows)
		}
		want := []struct {
			pr     int64
			method string
			head   string
			commit string
		}{
			{pr1.Number, "squash", h1, s1},
			{pr2.Number, "merge", h2, s2},
			{pr3.Number, "rebase", h3, s3},
		}
		for i, w := range want {
			if rows[i].PRNumber != w.pr || rows[i].MergeMethod != w.method || rows[i].MergedHeadSHA != w.head || rows[i].MergeCommitSHA != w.commit {
				t.Fatalf("row %d = %+v, want %+v", i, rows[i], w)
			}
		}

		// Write job receives ONLY the squash-merged PR in squash_bases.
		_ = e.issue("Writer", IssueInput{AssigneeID: &f.bot.UserID})
		rjW := f.handoffOne("inst-sq")
		if rjW.Repo == nil || len(rjW.Repo.SquashBases) != 1 {
			t.Fatalf("expected 1 squash base on write job, got %+v", rjW.Repo)
		}
		got := rjW.Repo.SquashBases[0]
		if got.PRNumber != pr1.Number || got.HeadSHA != h1 || got.SquashSHA != s1 {
			t.Fatalf("write job squash base = %+v, want PR #%d (%s -> %s)", got, pr1.Number, h1, s1)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, rjW.ID, RunnerEndInput{Attempt: rjW.Attempt, Outcome: "done"}))

		// Review and merge jobs omit squash_bases.
		for _, reason := range []string{jobReasonReview, jobReasonMerge} {
			isX := e.issue("Skip "+reason, IssueInput{StatusID: ptr(e.p.status("In Review"))})
			e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, repo_id, branch, created_at)
				VALUES (?, ?, ?, ?, ?, 'codex', ?, 'queued', 0, '', ?, ?, ?)`,
				"j-skip-"+reason, f.bot.UserID, isX.ID, e.p.ID, f.runner.ID, reason, repoID, "kura/"+strings.ToLower(isX.Key), fake.Now().UnixMilli())
			rjX := f.handoffOne("inst-sq")
			if rjX.Repo != nil && len(rjX.Repo.SquashBases) != 0 {
				t.Fatalf("expected no squash_bases on %s job, got %+v", reason, rjX.Repo.SquashBases)
			}
			e.ok(e.RunnerEnd(ctx, f.ra, rjX.ID, RunnerEndInput{Attempt: rjX.Attempt, Outcome: "done"}))
		}

		// Retarget action carries squash_bases and clears old_base_sha; follow of an open lower PR omits squash_bases.
		isUpper := e.issue("Stacked", IssueInput{AssigneeID: &f.bot.UserID})
		rjU := f.handoffOne("inst-sq")
		repo.Branch(rjU.Repo.Branch, rj1.Repo.Branch)
		hU := repo.Commit(rjU.Repo.Branch, "bot", "Upper")
		prU := must(e.RunnerPullRequest(ctx, f.ra, rjU.ID, RunnerPullRequestInput{
			Attempt: rjU.Attempt, Branch: rjU.Repo.Branch, Head: hU, Title: isUpper.Key + " Upper", Body: "Done",
		}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, rjU.ID, RunnerEndInput{Attempt: rjU.Attempt, Outcome: "done"}))
		e.sql(`UPDATE agent_pulls SET base_branch = ?, base_pr_number = ?, base_head_sha = ? WHERE repo_id = ? AND pr_number = ?`,
			rj1.Repo.Branch, pr1.Number, h1, repoID, prU.Number)

		e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
			_, err := e.queueStackAction(ctx, q, proj, isUpper.Issue, gr, prU.Number, rjU.Repo.Branch, "retarget", "main", hU, s3, h1, f.bot.UserID, true)
			return err
		}))
		pRet := f.poll("inst-sq", nil, 1)
		if len(pRet.GitActions) != 1 || pRet.GitActions[0].Kind != "retarget" {
			t.Fatalf("expected 1 retarget action, got %+v", pRet.GitActions)
		}
		if pRet.GitActions[0].OldBaseSHA != "" {
			t.Fatalf("expected retarget old_base_sha cleared, got %q", pRet.GitActions[0].OldBaseSHA)
		}
		if len(pRet.GitActions[0].SquashBases) != 1 || pRet.GitActions[0].SquashBases[0].PRNumber != pr1.Number {
			t.Fatalf("expected retarget squash_bases with PR #%d, got %+v", pr1.Number, pRet.GitActions[0].SquashBases)
		}
		e.ok(e.RunnerGitActionResult(ctx, f.ra, pRet.GitActions[0].ID, RunnerGitActionResultInput{Status: "up_to_date", HeadOID: hU, TargetOID: s3}))

		// Follow targeting an open lower PR branch (not main) omits squash_bases.
		e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
			_, err := e.queueStackAction(ctx, q, proj, isUpper.Issue, gr, prU.Number, rjU.Repo.Branch, "follow", rj1.Repo.Branch, hU, h1, "", f.bot.UserID, true)
			return err
		}))
		pFol := f.poll("inst-sq", nil, 1)
		if len(pFol.GitActions) != 1 || pFol.GitActions[0].Kind != "follow" {
			t.Fatalf("expected 1 follow action, got %+v", pFol.GitActions)
		}
		if len(pFol.GitActions[0].SquashBases) != 0 {
			t.Fatalf("expected no squash_bases on follow of open lower PR, got %+v", pFol.GitActions[0].SquashBases)
		}
	})
}
