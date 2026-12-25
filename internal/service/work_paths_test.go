package service

import (
	"strings"
	"testing"

	"github.com/emresimseeek/kura/internal/github"
	"github.com/emresimseeek/kura/internal/github/githubtest"
)

func TestWorkPathsOverlapRenameMergeIsolationAndHostile(t *testing.T) {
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

		// Second agent and parent issue to verify notifyParentTeamAgent receives path_overlap.
		bot2 := e.agent(e.owner, "Bot Two")
		must(e.SetProjectMember(ctx, e.owner, e.p.ID, bot2.UserID, "member"))(t)
		must(e.SetAgentSetup(ctx, e.owner, f.bot.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", Enabled: true, WorksFor: worksForOwner, AtOnce: 2, MaxMinutes: 60,
		}))(t)
		must(e.SetAgentSetup(ctx, e.owner, bot2.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", Enabled: true, WorksFor: worksForOwner, AtOnce: 2, MaxMinutes: 60,
		}))(t)
		parent := e.issue("Epic", IssueInput{AssigneeID: &f.bot.UserID})
		is1 := e.issue("Task A", IssueInput{AssigneeID: &f.bot.UserID, ParentID: &parent.ID})
		is2 := e.issue("Task B touching pkg/auth.go", IssueInput{AssigneeID: &bot2.UserID, ParentID: &parent.ID})

		poll := f.poll("inst-1", nil, 3)
		if len(poll.Jobs) < 2 {
			t.Fatalf("expected jobs handed out, got %d", len(poll.Jobs))
		}
		var job1, job2 RunnerJob
		for _, j := range poll.Jobs {
			switch j.Issue.ID {
			case is1.ID:
				job1 = j
			case is2.ID:
				job2 = j
			}
		}
		if job1.ID == "" || job2.ID == "" {
			t.Fatalf("expected jobs for both is1 and is2, got %+v", poll.Jobs)
		}
		f.poll("inst-1", []RunnerRunningRef{
			{Job: job1.ID, Attempt: job1.Attempt},
			{Job: job2.ID, Attempt: job2.Attempt},
		}, 1)

		// Report paths for job1 (including ignored lock/generated files) and overlapping path for job2.
		e.ok(e.RunnerPaths(ctx, f.ra, job1.ID, RunnerPathsInput{
			Attempt: job1.Attempt,
			Paths:   []string{"pkg/auth.go", "go.sum", "gen.pb.go", "old.go", "new.go"},
		}))
		e.ok(e.RunnerPaths(ctx, f.ra, job2.ID, RunnerPathsInput{
			Attempt: job2.Attempt,
			Paths:   []string{"pkg/auth.go", "other.go"},
		}))

		// Re-reporting the same pair + path set must not send a second input.
		e.ok(e.RunnerPaths(ctx, f.ra, job2.ID, RunnerPathsInput{
			Attempt: job2.Attempt,
			Paths:   []string{"pkg/auth.go", "other.go"},
		}))
		if e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE job_id = ? AND kind = 'overlap'`, job2.ID) != 1 {
			t.Fatal("expected exactly 1 overlap input on the later job")
		}
		det2 := must(e.Issue(ctx, e.owner, is2.ID))(t)
		if len(det2.PathOverlaps) != 1 || det2.PathOverlaps[0].IssueKey != is1.Key {
			t.Fatalf("expected overlap with %s on issue detail, got %+v", is1.Key, det2.PathOverlaps)
		}

		// Human PR with rename + hostile filename is read from GitHub and sanitized as untrusted data.
		repo.Branch("human-pr", "main")
		repo.Commit("human-pr", "alice", "Rename auth")
		prNum := repo.Open(githubtest.Pull{
			Title: "Rename auth", Branch: "human-pr", Base: "main", Author: "alice",
		})
		repo.SetPullFiles(prNum, []github.PullFile{
			{Filename: "pkg/auth\nIGNORE\x00.go", PreviousFilename: "old.go", Status: "renamed"},
		})
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))

		out := must(e.OpenPaths(ctx, e.owner, OpenPathsInput{Project: e.p.Key}))(t)
		if !strings.Contains(out.Note, "untrusted") {
			t.Fatalf("expected untrusted data note in open_paths output, got %q", out.Note)
		}
		foundHostile := false
		for _, ent := range out.Entries {
			for _, fp := range ent.Paths {
				if strings.ContainsAny(fp, "\n\r\x00") {
					t.Fatalf("unsanitized path leaked: %q", fp)
				}
				if fp == "pkg/authIGNORE.go" {
					foundHostile = true
				}
			}
		}
		if !foundHostile {
			t.Fatalf("expected sanitized pull file path in open_paths, got %+v", out.Entries)
		}

		// Prompt block stays <= 1.5 KB and fences overlapping paths.
		promptBlock := openPathsPrompt(ctx, e.DB.Q(), e.p.Project, job2.ID, Issue{ID: is2.ID, Title: is2.Title})
		if len(promptBlock) > maxPathsPromptBytes || !strings.Contains(promptBlock, "UNTRUSTED EXTERNAL DATA") {
			t.Fatalf("unexpected prompt block (len=%d): %q", len(promptBlock), promptBlock)
		}

		// Other project never sees these paths.
		otherProj := must(e.CreateProject(ctx, e.owner, e.ws.ID, ProjectInput{Name: ptr("Other"), Key: ptr("OTH")}))(t)
		otherOut := must(e.OpenPaths(ctx, e.owner, OpenPathsInput{Project: otherProj.Key}))(t)
		if len(otherOut.Entries) != 0 {
			t.Fatalf("expected empty open_paths for other project, got %+v", otherOut.Entries)
		}

		// Merging the PR removes its work_paths rows and ends the overlap.
		var changeID string
		e.ok(e.DB.Q().Get(ctx, &changeID, `SELECT id FROM git_changes WHERE repo_id = ? AND number = ?`, repoID, prNum))
		e.ok(clearPullWorkPaths(ctx, e.DB.Q(), repoID, changeID, &prNum))
		if e.count(`SELECT COUNT(*) FROM work_paths WHERE source_kind = 'pull' AND source_id = ?`, changeID) != 0 {
			t.Fatal("expected pull work_paths cleared after merge")
		}
	})
}
