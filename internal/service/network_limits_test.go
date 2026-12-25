package service

import (
	"slices"
	"strings"
	"testing"
)

func TestDocsInternetLevelAndBuildNetworkSettings(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("Box", worksForOwner)
		member := e.join("Ben Member", "member")
		_, tok, err := e.CreateAPIKey(ctx, e.owner, APIKeyInput{Name: "Key", Scopes: []string{ScopeRead, ScopeWrite}})
		e.ok(err)
		keyActor := must(e.KeyActor(ctx, tok, "api", ""))(t)

		// New projects default to agents_internet=docs and build_net_list=true.
		np := must(e.CreateProject(ctx, e.owner, e.p.WorkspaceID, ProjectInput{Name: ptr("Net"), Key: ptr("NET")}))(t)
		if np.AgentsInternet != internetDocs {
			t.Fatalf("expected default agents_internet=%q, got %q", internetDocs, np.AgentsInternet)
		}
		if !np.BuildNetList || len(np.BuildNetHosts) != 0 {
			t.Fatalf("expected build_net_list=true and empty hosts, got list=%v hosts=%v", np.BuildNetList, np.BuildNetHosts)
		}

		// Only signed-in managers may change build_net_list or build_net_hosts.
		hosts := []string{"PACKAGES.Example.COM", "mirror.example.org:443"}
		e.refused(skip(e.UpdateProject(ctx, member, np.ID, ProjectInput{BuildNetList: ptr(false)})), "forbidden")
		e.refused(skip(e.UpdateProject(ctx, keyActor, np.ID, ProjectInput{BuildNetList: ptr(false)})), "session_required")
		e.refused(skip(e.UpdateProject(ctx, keyActor, np.ID, ProjectInput{BuildNetHosts: &hosts})), "session_required")
		e.refused(skip(e.UpdateProject(ctx, member, np.ID, ProjectInput{BuildNetHosts: &hosts})), "forbidden")

		badScheme := []string{"https://example.com"}
		badPort := []string{"example.com:8080"}
		badIP := []string{"127.0.0.1"}
		e.refused(skip(e.UpdateProject(ctx, e.owner, np.ID, ProjectInput{BuildNetHosts: &badScheme})), "invalid")
		e.refused(skip(e.UpdateProject(ctx, e.owner, np.ID, ProjectInput{BuildNetHosts: &badPort})), "invalid")
		e.refused(skip(e.UpdateProject(ctx, e.owner, np.ID, ProjectInput{BuildNetHosts: &badIP})), "invalid")

		updated := must(e.UpdateProject(ctx, e.owner, np.ID, ProjectInput{BuildNetHosts: &hosts}))(t)
		wantHosts := []string{"packages.example.com", "mirror.example.org:443"}
		if !slices.Equal(updated.BuildNetHosts, wantHosts) {
			t.Fatalf("got build_net_hosts=%v, want %v", updated.BuildNetHosts, wantHosts)
		}

		// copy_from carries build_net_list and build_net_hosts.
		copied := must(e.CreateProjectFrom(ctx, e.owner, e.p.WorkspaceID, NewProjectInput{
			ProjectInput: ProjectInput{Name: ptr("Copy"), Key: ptr("CPY")},
			CopyFrom:     np.ID,
		}))(t)
		if !copied.BuildNetList || !slices.Equal(copied.BuildNetHosts, wantHosts) {
			t.Fatalf("copy did not keep build net settings: list=%v hosts=%v", copied.BuildNetList, copied.BuildNetHosts)
		}

		// docs handoff sends MCP servers and docs prompt line, and respects brain_after_web.
		must(e.UpdateMCPServer(ctx, e.owner, builtinContext7, AgentMCPServerPatch{Key: ptr("ctx7_docs_key")}))(t)
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{
			AgentsInternet: ptr(internetDocs),
			AgentsBuild:    ptr(true),
			BuildNetList:   ptr(true),
			BuildNetHosts:  &wantHosts,
		}))(t)
		_, rj, _ := f.startJob("Check docs level", IssueInput{})
		if rj.Project.Internet != internetDocs || len(rj.MCPServers) != 1 {
			t.Fatalf("unexpected docs handoff: internet=%q servers=%+v", rj.Project.Internet, rj.MCPServers)
		}
		if !rj.Project.BuildNetList || !slices.Equal(rj.Project.BuildNetHosts, wantHosts) {
			t.Fatalf("unexpected build net handoff: list=%v hosts=%v", rj.Project.BuildNetList, rj.Project.BuildNetHosts)
		}
		if !strings.Contains(rj.Prompt, "documentation MCP servers") {
			t.Fatalf("expected docs instruction in prompt for docs level: %s", rj.Prompt)
		}
		jobView := must(e.Job(ctx, e.owner, rj.ID))(t)
		if jobView.Brain.Outside {
			t.Fatal("docs without brain_after_web should not mark brain_outside")
		}
		e.ok(e.RunnerEnd(ctx, f.ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: "done"}))

		must(e.SetAgentSetup(ctx, e.owner, f.bot.UserID, AgentSetupInput{
			RunnerID:      &f.runner.ID,
			Program:       "codex",
			BrainAfterWeb: ptr(true),
			Enabled:       true,
		}))(t)
		_, rj2, _ := f.startJob("Docs with brain approval", IssueInput{})
		jobView2 := must(e.Job(ctx, e.owner, rj2.ID))(t)
		if !jobView2.Brain.Outside {
			t.Fatal("docs with brain_after_web=true should mark brain_outside")
		}
		e.ok(e.RunnerEnd(ctx, f.ra, rj2.ID, RunnerEndInput{Attempt: rj2.Attempt, Outcome: "done"}))
	})
}
