package service

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/github"
	"github.com/emresimseeek/kura/internal/github/githubtest"
)

func TestPRCommentsWakeCoalesceAndPermissions(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		e.HTTP = fake.Client()
		f := e.runnerSetup("Box", worksForMembers)
		e.clock = fake.Now

		repo := fake.NewRepo("nova-works/rocket", true)
		app := fake.NewApp("nova-works")
		app.SetEvents([]string{"push", "pull_request", "issue_comment", "check_suite", "issues", "release", "create"})
		instID := app.Install(repo)
		accountID, _, _ := e.connected(app, instID, repo)
		e.sql(`UPDATE git_accounts SET external_id = ? WHERE id = ?`, ownerIDs(e, accountID)[0], accountID)

		// Missing events are recorded and notified to workspace managers.
		_, err := e.checkGitAccount(ctx, accountID, false)
		e.ok(err)
		accounts := must(e.GitAccounts(ctx, e.owner, e.ws.ID))(t)
		if len(accounts) == 0 || len(accounts[0].MissingEvents) == 0 {
			t.Fatalf("expected missing_events on account, got %+v", accounts)
		}
		if e.count(`SELECT COUNT(*) FROM system_notices WHERE user_id = ? AND kind = ?`, e.owner.UserID, noticeGitEvents) != 1 {
			t.Fatal("expected one git.events notice")
		}

		// Link e.owner to GitHub user ID 42.
		e.sql(`INSERT INTO identities (id, user_id, provider, subject, created_at) VALUES ('id-gh-42', ?, 'github', '42', ?)`,
			e.owner.UserID, fake.Now().UnixMilli())

		is := e.issue("PR comment wake", IssueInput{AssigneeID: &f.bot.UserID})
		rj := f.handoffOne("inst-1")
		e.ok(e.RunnerSession(ctx, f.ra, rj.ID, RunnerSessionInput{Attempt: rj.Attempt, Session: "sess-pr"}))
		repo.Branch(rj.Repo.Branch, "main")
		head := repo.Commit(rj.Repo.Branch, "bot", "Init")
		pr := must(e.RunnerPullRequest(ctx, f.ra, rj.ID, RunnerPullRequestInput{
			Attempt: rj.Attempt, Branch: rj.Repo.Branch, Head: head, Title: is.Key + " Init", Body: "",
		}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: "done"}))

		// Bot and unlinked stranger comments are ignored.
		repo.Tell("issue_comment", map[string]any{
			"action": "created",
			"issue":  map[string]any{"number": pr.Number, "pull_request": map[string]any{}},
			"comment": map[string]any{
				"id": 1, "body": "bot noise",
				"user": map[string]any{"id": 99, "login": "kura[bot]", "type": "Bot"},
			},
		})
		repo.Tell("issue_comment", map[string]any{
			"action": "created",
			"issue":  map[string]any{"number": pr.Number, "pull_request": map[string]any{}},
			"comment": map[string]any{
				"id": 2, "body": "stranger noise",
				"user": map[string]any{"id": 777, "login": "stranger", "type": "User"},
			},
		})
		for _, m := range fake.Messages() {
			_, err := e.ReceiveGitMessage(ctx, "192.0.2.7", accountID, m.Event, m.Signature, m.Body)
			e.ok(err)
		}
		if e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND reason = 'pr_comment'`, is.ID) != 0 {
			t.Fatal("bot and unlinked comments must not wake agent")
		}

		// One review with 10 inline comments produces ONE wake in the same session.
		for i := 1; i <= 10; i++ {
			repo.Tell("pull_request_review_comment", map[string]any{
				"action":       "created",
				"pull_request": map[string]any{"number": pr.Number},
				"comment": map[string]any{
					"id": 100 + i, "pull_request_review_id": 55, "path": fmt.Sprintf("file%d.go", i), "line": i * 2,
					"body": fmt.Sprintf("comment %d", i),
					"user": map[string]any{"id": 42, "login": "ada", "type": "User"},
				},
			})
		}
		for _, m := range fake.Messages() {
			_, err := e.ReceiveGitMessage(ctx, "192.0.2.7", accountID, m.Event, m.Signature, m.Body)
			e.ok(err)
		}
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND reason = 'pr_comment'`, is.ID); n != 1 {
			t.Fatalf("expected 1 coalesced pr_comment job, got %d", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE kind = 'pr_comment'`); n != 1 {
			t.Fatalf("expected 1 coalesced pr_comment input, got %d", n)
		}
		// Before grace expires, nothing is handed out.
		if got := f.poll("inst-1", nil, 2); len(got.Jobs) != 0 {
			t.Fatalf("expected no job before collect window, got %d", len(got.Jobs))
		}
		fake.Pass(prCommentCollectWindow + time.Second)
		poll := f.poll("inst-1", nil, 2)
		if len(poll.Jobs) != 1 || poll.Jobs[0].Reason != jobReasonPRComment || poll.Jobs[0].Session != "sess-pr" {
			t.Fatalf("expected pr_comment wake in sess-pr, got %+v", poll.Jobs)
		}
		if len(poll.Inputs) != 1 || len(poll.Inputs[0].Items) != 1 || !strings.Contains(poll.Inputs[0].Items[0].Text, "file10.go:20") || !strings.Contains(poll.Inputs[0].Items[0].Text, "People of this project commented") {
			t.Fatalf("unexpected coalesced PR comment text: %+v", poll.Inputs)
		}
		_ = github.Events
	})
}
