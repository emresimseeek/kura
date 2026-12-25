package service

import (
	"strings"
	"testing"
)

func TestProjectBuildSettingsAndEnv(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := e.t.Context()
		f := e.runnerSetup("BuildHost", worksForOwner)

		// Browser session required for build_minutes and build_setup.
		keyActor := Actor{UserID: e.owner.UserID, KeyID: "k1", Scopes: []string{ScopeRead, ScopeWrite}}
		if _, err := e.UpdateProject(ctx, keyActor, e.p.ID, ProjectInput{BuildMinutes: ptr(int64(15))}); err == nil {
			t.Fatal("expected API key refused for build_minutes")
		}
		if _, err := e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{BuildMinutes: ptr(int64(61))}); err == nil {
			t.Fatal("expected build_minutes > 60 refused")
		}
		d := must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{
			BuildMinutes: ptr(int64(15)),
			BuildSetup:   ptr("mise install\ngo mod download"),
		}))(t)
		if d.BuildMinutes != 15 || !strings.Contains(d.BuildSetup, "mise install") {
			t.Fatalf("unexpected build settings: %+v", d.Project)
		}
		if !d.BuildNoWorker {
			t.Fatal("expected build_no_worker true when runner has build_ready=false")
		}

		// Copy project carries build_minutes and build_setup.
		copied := must(e.CreateProjectFrom(ctx, e.owner, e.ws.ID, NewProjectInput{
			ProjectInput: ProjectInput{Name: ptr("Copy"), Key: ptr("CPY")},
			CopyFrom:     e.p.ID,
		}))(t)
		if copied.BuildMinutes != 15 || copied.BuildSetup != d.BuildSetup {
			t.Fatalf("copyproject dropped build settings: %+v", copied.Project)
		}

		// Update runner build_places (1..8).
		if _, err := e.UpdateRunner(ctx, e.owner, f.runner.ID, RunnerInput{BuildPlaces: ptr(int64(9))}); err == nil {
			t.Fatal("expected build_places > 8 refused")
		}
		r := must(e.UpdateRunner(ctx, e.owner, f.runner.ID, RunnerInput{BuildPlaces: ptr(int64(3))}))(t)
		if r.BuildPlaces != 3 {
			t.Fatalf("expected build_places 3, got %d", r.BuildPlaces)
		}

		// Dummy env requires manage + browser session for write, blocks secrets & reserved names.
		if _, err := e.SetProjectEnv(ctx, keyActor, e.p.ID, "APP_ENV", ProjectEnvInput{Value: "test"}); err == nil {
			t.Fatal("expected API key refused for project env write")
		}
		if _, err := e.SetProjectEnv(ctx, e.owner, e.p.ID, "PATH", ProjectEnvInput{Value: "/bin"}); err == nil {
			t.Fatal("expected reserved env name refused")
		}
		if _, err := e.SetProjectEnv(ctx, e.owner, e.p.ID, "DB_URL", ProjectEnvInput{Value: "postgres://u:p@prod.company.com/db"}); err == nil {
			t.Fatal("expected non-local DB URL refused")
		}
		must(e.SetProjectEnv(ctx, e.owner, e.p.ID, "APP_ENV", ProjectEnvInput{Value: "test"}))(t)
		must(e.SetProjectEnv(ctx, e.owner, e.p.ID, "TEST_DB", ProjectEnvInput{Value: "postgres://u:p@localhost:5432/t"}))(t)
		vars := must(e.ListProjectEnv(ctx, e.owner, e.p.ID))(t)
		if len(vars) != 2 || vars[0].Name != "APP_ENV" {
			t.Fatalf("unexpected env list: %+v", vars)
		}

		// Poll with build_ready=true updates runner and clears build_no_worker.
		must(e.PollRunner(ctx, f.ra, RunnerPollInput{
			Instance: "inst-1", Version: "2.1.0", Platform: "linux/arm64",
			Programs:   map[string]RunnerProgram{"codex": {Version: "1.0", SignedIn: true}},
			Free:       1,
			BuildReady: true,
		}))(t)
		d2 := must(e.Project(ctx, e.owner, e.p.ID))(t)
		if d2.BuildNoWorker {
			t.Fatal("expected build_no_worker false once runner reports build_ready=true")
		}

		// Handoff carries build settings + dummy env only when agents_build is on.
		is1 := e.issue("Build one", IssueInput{AssigneeID: &f.bot.UserID})
		is2 := e.issue("Build two", IssueInput{AssigneeID: &f.bot.UserID})
		pOut := f.poll("inst-1", nil, 2)
		if len(pOut.Jobs) == 0 {
			t.Fatal("expected job handed out")
		}
		j := pOut.Jobs[0]
		if j.Project.BuildMinutes != 15 || j.Project.BuildEnv["APP_ENV"] != "test" {
			t.Fatalf("missing build config on handoff: %+v", j.Project)
		}
		if !strings.Contains(j.Prompt, "Tests and builds only through run_build") {
			t.Fatalf("missing run_build prompt line: %q", j.Prompt)
		}
		if pOut.BuildPlaces != 3 {
			t.Fatalf("expected build_places 3 in poll output, got %d", pOut.BuildPlaces)
		}

		// Record builds & verify listing without output.
		code := int64(0)
		must(func() (struct{}, error) {
			return struct{}{}, e.RecordRunnerBuilds(ctx, f.ra, RunnerBuildsInput{Builds: []RunnerBuildReport{{
				ID: "b-1", JobID: j.ID, IssueID: j.Issue.ID, Command: "go test ./...",
				State: "waiting", SortOrder: 1, QueuedAt: f.now.UnixMilli(),
			}, {
				ID: "b-1", JobID: j.ID, IssueID: j.Issue.ID, Command: "go test ./...",
				State: "done", SortOrder: 0, QueuedAt: f.now.UnixMilli(), ExitCode: &code,
			}}})
		}())(t)
		rBuilds := must(e.RunnerBuilds(ctx, e.owner, f.runner.ID))(t)
		pBuilds := must(e.ProjectBuilds(ctx, e.owner, e.p.ID))(t)
		if len(rBuilds) != 1 || len(pBuilds) != 1 || pBuilds[0].State != "done" || pBuilds[0].ExitCode == nil || *pBuilds[0].ExitCode != 0 {
			t.Fatalf("unexpected builds: runner=%+v project=%+v", rBuilds, pBuilds)
		}

		// order_builds restricted to top team agent.
		if _, err := e.OrderBuilds(ctx, e.owner, e.p.ID, []string{is2.ID, is1.ID}); err == nil {
			t.Fatal("expected non-top caller refused for order_builds")
		}
		must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{Role: "Lead", AgentID: f.bot.UserID}))(t)
		ordered := must(e.OrderBuilds(ctx, f.bot, e.p.ID, []string{is2.ID, is1.ID}))(t)
		if len(ordered) != 2 || ordered[0] != is2.ID || ordered[1] != is1.ID {
			t.Fatalf("unexpected ordered IDs: %v", ordered)
		}
		// Delete env var.
		if err := e.DeleteProjectEnv(ctx, e.owner, e.p.ID, "APP_ENV"); err != nil {
			t.Fatalf("DeleteProjectEnv: %v", err)
		}
		if len(must(e.ListProjectEnv(ctx, e.owner, e.p.ID))(t)) != 1 {
			t.Fatal("expected 1 env var left after delete")
		}
	})
}
