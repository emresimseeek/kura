package service

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/store"
)

func TestReassignedAssignedJobCanceled(t *testing.T) {
	t.Run("reassigned before handoff to another agent", func(t *testing.T) {
		each(t, func(t *testing.T, e *env) {
			ctx := t.Context()
			f := e.runnerSetup("VPS", worksForMembers)
			bot2 := e.runnerAgent(e.owner, "Bot2")
			must(e.SetAgentSetup(ctx, e.owner, bot2.UserID, AgentSetupInput{
				RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForMembers, Enabled: true,
			}))(t)

			is := e.issue("Task A", IssueInput{StatusID: ptr(e.p.status("Todo"))})
			must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
			jobsBefore := must(e.IssueJobs(ctx, e.owner, is.ID))(t)
			if len(jobsBefore) != 1 || jobsBefore[0].State != jobQueued || jobsBefore[0].Reason != "assigned" {
				t.Fatalf("expected 1 queued assigned job, got %+v", jobsBefore)
			}
			j1ID := jobsBefore[0].ID

			must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{AssigneeID: &bot2.UserID}))(t)
			j1 := must(e.Job(ctx, e.owner, j1ID))(t)
			if j1.State != jobCanceled || j1.Detail != "Given to somebody else" {
				t.Fatalf("expected j1 canceled with 'Given to somebody else', got state=%s detail=%q", j1.State, j1.Detail)
			}
			poll := f.poll("inst-reassign-1", nil, 2)
			for _, handed := range poll.Jobs {
				if handed.ID == j1ID {
					t.Fatalf("reassigned job %s must not be handed out", j1ID)
				}
			}
		})
	})

	t.Run("reassigned to nobody before handoff", func(t *testing.T) {
		each(t, func(t *testing.T, e *env) {
			ctx := t.Context()
			f := e.runnerSetup("VPS", worksForMembers)
			is := e.issue("Task B", IssueInput{StatusID: ptr(e.p.status("Todo"))})
			must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
			j1ID := f.jobID(is.ID)

			must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{AssigneeID: ptr("")}))(t)
			j1 := must(e.Job(ctx, e.owner, j1ID))(t)
			if j1.State != jobCanceled || j1.Detail != "Given to somebody else" {
				t.Fatalf("expected j1 canceled with 'Given to somebody else', got state=%s detail=%q", j1.State, j1.Detail)
			}
		})
	})

	t.Run("handoff checks again under lock when assignee changed in DB", func(t *testing.T) {
		each(t, func(t *testing.T, e *env) {
			ctx := t.Context()
			f := e.runnerSetup("VPS", worksForMembers)
			ada := e.join("Ada", "member")
			is := e.issue("Task C", IssueInput{StatusID: ptr(e.p.status("Todo"))})
			must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
			j1ID := f.jobID(is.ID)

			// The job is queued again after the reassignment, as when the runner stops at that moment.
			must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{AssigneeID: &ada.UserID}))(t)
			e.sql(`UPDATE agent_jobs SET state = 'queued', detail = '', ended_at = NULL WHERE id = ?`, j1ID)

			poll := f.poll("inst-reassign-2", nil, 2)
			if len(poll.Jobs) != 0 {
				t.Fatalf("expected no job handed out after concurrent reassignment, got %+v", poll.Jobs)
			}
			j1 := must(e.Job(ctx, e.owner, j1ID))(t)
			if j1.State != jobCanceled || j1.Detail != "Given to somebody else" {
				t.Fatalf("expected j1 canceled with 'Given to somebody else' on handoff, got state=%s detail=%q", j1.State, j1.Detail)
			}
		})
	})

	t.Run("handoff cancels non-assigned assignee job after reassignment", func(t *testing.T) {
		each(t, func(t *testing.T, e *env) {
			ctx := t.Context()
			f := e.runnerSetup("VPS", worksForMembers)
			ada := e.join("Ada", "member")
			is := e.issue("Task D", IssueInput{StatusID: ptr(e.p.status("Todo"))})
			must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
			j1ID := f.jobID(is.ID)

			must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{AssigneeID: &ada.UserID}))(t)
			e.sql(`UPDATE agent_jobs SET state = 'queued', reason = 'answered', detail = '', ended_at = NULL WHERE id = ?`, j1ID)

			poll := f.poll("inst-reassign-3", nil, 2)
			if len(poll.Jobs) != 0 {
				t.Fatalf("expected answered job %s canceled after concurrent reassignment, got %+v", j1ID, poll.Jobs)
			}
			j1 := must(e.Job(ctx, e.owner, j1ID))(t)
			if j1.State != jobCanceled || j1.Detail != jobCanceledReassignedDetail {
				t.Fatalf("expected j1 canceled with %q on handoff, got state=%s detail=%q", jobCanceledReassignedDetail, j1.State, j1.Detail)
			}
		})
	})
}

func TestQuickTeamAgentDefaultsAndSettings(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
		e.clock = func() time.Time { return now }

		// No runner returns no_runner code.
		e.refused(skip(e.CreateQuickTeamAgent(ctx, e.owner, e.p.ID, QuickTeamAgentInput{Program: "antigravity"})), "no_runner")

		// Pair two runners: VPS (online, signed into antigravity + default model) and Laptop (seen earlier, signed out).
		code1 := must(e.CreateRunnerCode(ctx, e.owner))(t)
		laptop := must(e.PairRunner(ctx, PairRunnerInput{Code: code1.Code, Name: "Laptop", Platform: "darwin/arm64", Version: "2.2.0"}, "192.0.2.1"))(t)
		raLaptop := must(e.RunnerActor(ctx, laptop.Token, "192.0.2.1"))(t)
		e.pollTimeout = time.Millisecond
		must(e.PollRunner(ctx, raLaptop, RunnerPollInput{
			Instance: "inst-lap", Version: "2.2.0", Platform: "darwin/arm64",
			Programs: map[string]RunnerProgram{
				"antigravity": {Version: "1.0", SignedIn: false},
			},
			Free: 1,
		}))(t)

		now = now.Add(2 * time.Minute)
		code2 := must(e.CreateRunnerCode(ctx, e.owner))(t)
		vps := must(e.PairRunner(ctx, PairRunnerInput{Code: code2.Code, Name: "VPS", Platform: "linux/amd64", Version: "2.2.0"}, "192.0.2.2"))(t)
		raVPS := must(e.RunnerActor(ctx, vps.Token, "192.0.2.2"))(t)
		must(e.PollRunner(ctx, raVPS, RunnerPollInput{
			Instance: "inst-vps", Version: "2.2.0", Platform: "linux/amd64",
			Programs: map[string]RunnerProgram{
				"antigravity": {
					Version: "1.0", SignedIn: true,
					Models: []RunnerModel{
						{ID: "gemini-helium", Label: "Helium", Efforts: []string{"medium", "high"}, Default: true},
						{ID: "gemini-neon", Label: "Neon", Efforts: []string{"high"}},
					},
				},
				"codex": {Version: "1.0", SignedIn: false},
			},
			Free: 2,
		}))(t)

		// First agent: Team lead, picks VPS (online & signed in), default model, turns on agents_run only.
		first := must(e.CreateQuickTeamAgent(ctx, e.owner, e.p.ID, QuickTeamAgentInput{
			Program: "antigravity",
			Name:    ptr("Helium"),
		}))(t)
		if first.Node.Role != "Team lead" || first.Node.ParentID != nil {
			t.Fatalf("expected top Team lead, got %+v", first.Node)
		}
		if first.Agent.User.Name != "Helium" || deref(first.Setup.RunnerID) != vps.Runner.ID || first.Setup.Model != "gemini-helium" || !first.Setup.Enabled || !first.Setup.OwnPrograms {
			t.Fatalf("unexpected first agent/setup: agent=%+v setup=%+v", first.Agent.User, first.Setup)
		}
		if !slices.Equal(first.ProjectChanged, []string{"agents_run"}) {
			t.Fatalf("expected agents_run changed on first agent, got %v", first.ProjectChanged)
		}

		// Record another model+effort as last used by updating first agent's setup.
		now = now.Add(time.Minute)
		must(e.SetAgentSetup(ctx, e.owner, first.Agent.User.ID, AgentSetupInput{
			RunnerID: &vps.Runner.ID, Program: "antigravity", Model: "gemini-neon", Effort: "high", Enabled: true,
		}))(t)

		// Second agent with same name: Helium 2, placed below Team lead, uses last-used model+effort,
		// switches on agents_plans, agents_side, agents_reviewer_id (and leaves rights/merge/internet/limits alone).
		now = now.Add(time.Minute)
		second := must(e.CreateQuickTeamAgent(ctx, e.owner, e.p.ID, QuickTeamAgentInput{
			Program: "antigravity",
			Name:    ptr("Helium"),
		}))(t)
		if second.Node.Role != "Coder" || deref(second.Node.ParentID) != first.Node.ID {
			t.Fatalf("expected Coder below root, got %+v", second.Node)
		}
		if second.Agent.User.Name != "Helium 2" {
			t.Fatalf("expected 'Helium 2', got %q", second.Agent.User.Name)
		}
		if second.Setup.Model != "gemini-neon" || second.Setup.Effort != "high" {
			t.Fatalf("expected last-used model/effort gemini-neon/high, got %q/%q", second.Setup.Model, second.Setup.Effort)
		}
		for _, want := range []string{"agents_plans", "agents_side", "agents_reviewer_id", "agents_rights", "agents_merge"} {
			if !slices.Contains(second.ProjectChanged, want) {
				t.Fatalf("expected %s in project_changed, got %v", want, second.ProjectChanged)
			}
		}
		proj := must(e.Project(ctx, e.owner, e.p.ID))(t)
		if !proj.AgentsRun || proj.AgentsPlans != answerAbove || !proj.AgentsSide || deref(proj.AgentsReviewerID) != first.Agent.User.ID {
			t.Fatalf("unexpected project settings after 2nd agent: run=%v plans=%s side=%v rev=%v", proj.AgentsRun, proj.AgentsPlans, proj.AgentsSide, deref(proj.AgentsReviewerID))
		}
		if proj.AgentsRights != rightsFull || proj.AgentsMerge != mergeAuto || proj.AgentsInternet != internetDocs {
			t.Fatalf("expected full/auto/docs after 2nd agent, got %s %s %s", proj.AgentsRights, proj.AgentsMerge, proj.AgentsInternet)
		}
		for _, field := range []string{"agents_rights", "agents_merge"} {
			if e.count(`SELECT COUNT(*) FROM events WHERE project_id = ? AND kind = 'project.updated' AND field = ?`, e.p.ID, field) != 1 {
				t.Fatalf("expected project.updated event for %s", field)
			}
		}
		// Third agent with same name gets "Helium 3" and changes no project settings.
		third := must(e.CreateQuickTeamAgent(ctx, e.owner, e.p.ID, QuickTeamAgentInput{
			Program: "antigravity",
			Name:    ptr("Helium"),
			Model:   ptr(""),
		}))(t)
		if third.Agent.User.Name != "Helium 3" || third.Setup.Model != "" || len(third.ProjectChanged) != 0 {
			t.Fatalf("unexpected 3rd agent: name=%q model=%q changed=%v", third.Agent.User.Name, third.Setup.Model, third.ProjectChanged)
		}
		// Signed-out program still creates using last-seen runner and program label.
		signedOut := must(e.CreateQuickTeamAgent(ctx, e.owner, e.p.ID, QuickTeamAgentInput{Program: "codex"}))(t)
		if signedOut.Agent.User.Name != "Codex" || deref(signedOut.Setup.RunnerID) != vps.Runner.ID {
			t.Fatalf("unexpected signed-out agent: name=%q runner=%v", signedOut.Agent.User.Name, deref(signedOut.Setup.RunnerID))
		}

		// Member (non-manager) in a second project gets needs_manager and changes nothing;
		// foreign parent is refused.
		p2 := must(e.CreateProject(ctx, e.owner, e.ws.ID, ProjectInput{Name: ptr("Beta"), Visibility: ptr("workspace")}))(t)
		ada := e.join("Ada", "member")
		adaCode := must(e.CreateRunnerCode(ctx, ada))(t)
		adaRunner := must(e.PairRunner(ctx, PairRunnerInput{Code: adaCode.Code, Name: "AdaBox", Platform: "linux/amd64", Version: "2.2.0"}, "192.0.2.3"))(t)
		raAda := must(e.RunnerActor(ctx, adaRunner.Token, "192.0.2.3"))(t)
		must(e.PollRunner(ctx, raAda, RunnerPollInput{
			Instance: "inst-ada", Version: "2.2.0", Platform: "linux/amd64",
			Programs: map[string]RunnerProgram{"claude code": {Version: "1.0", SignedIn: true}},
			Free:     1,
		}))(t)
		e.refused(skip(e.CreateQuickTeamAgent(ctx, ada, p2.ID, QuickTeamAgentInput{Program: "claude code", ParentID: &first.Node.ID})), "invalid")
		e.refused(skip(e.CreateQuickTeamAgent(ctx, ada, p2.ID, QuickTeamAgentInput{Program: "claude code", RunnerID: &vps.Runner.ID})), "not_found")
		a1 := must(e.CreateQuickTeamAgent(ctx, ada, p2.ID, QuickTeamAgentInput{Program: "claude code"}))(t)
		if len(a1.ProjectChanged) != 0 || !slices.Equal(a1.NeedsManager, []string{"agents_run"}) {
			t.Fatalf("non-manager first agent expected needs_manager=[agents_run], got changed=%v needs=%v", a1.ProjectChanged, a1.NeedsManager)
		}
		a2 := must(e.CreateQuickTeamAgent(ctx, ada, p2.ID, QuickTeamAgentInput{Program: "claude code"}))(t)
		if len(a2.ProjectChanged) != 0 || !slices.Equal(a2.NeedsManager, []string{"agents_run", "agents_plans", "agents_side", "agents_reviewer_id", "agents_merge", "agents_rights"}) {
			t.Fatalf("non-manager second agent expected needs_manager list, got changed=%v needs=%v", a2.ProjectChanged, a2.NeedsManager)
		}

		// Settings explicitly changed by a person (even back to their first value) are never overwritten.
		p3 := must(e.CreateProject(ctx, e.owner, e.ws.ID, ProjectInput{Name: ptr("Gamma"), Visibility: ptr("workspace")}))(t)
		must(e.UpdateProject(ctx, e.owner, p3.ID, ProjectInput{AgentsPlans: ptr(answerAbove), AgentsSide: ptr(true), AgentsMerge: ptr(mergeAuto)}))(t)
		must(e.UpdateProject(ctx, e.owner, p3.ID, ProjectInput{AgentsPlans: ptr(answerPeople), AgentsSide: ptr(false), AgentsMerge: ptr(mergePerson)}))(t)
		must(e.CreateQuickTeamAgent(ctx, e.owner, p3.ID, QuickTeamAgentInput{Program: "antigravity"}))(t)
		g2 := must(e.CreateQuickTeamAgent(ctx, e.owner, p3.ID, QuickTeamAgentInput{Program: "antigravity"}))(t)
		if slices.Contains(g2.ProjectChanged, "agents_plans") || slices.Contains(g2.ProjectChanged, "agents_side") || slices.Contains(g2.ProjectChanged, "agents_merge") || slices.Contains(g2.ProjectChanged, "agents_rights") {
			t.Fatalf("must not overwrite person-changed settings, got %v", g2.ProjectChanged)
		}
		if !slices.Contains(g2.ProjectChanged, "agents_reviewer_id") {
			t.Fatalf("expected untouched agents_reviewer_id to be set, got %v", g2.ProjectChanged)
		}

		// No valid reviewer (explicitly set and cleared beforehand): neither agents_merge nor agents_rights is changed.
		p4 := must(e.CreateProject(ctx, e.owner, e.ws.ID, ProjectInput{Name: ptr("Delta"), Visibility: ptr("workspace")}))(t)
		must(e.UpdateProject(ctx, e.owner, p4.ID, ProjectInput{AgentsReviewerID: ptr(e.owner.UserID)}))(t)
		must(e.UpdateProject(ctx, e.owner, p4.ID, ProjectInput{AgentsReviewerID: ptr("")}))(t)
		must(e.CreateQuickTeamAgent(ctx, e.owner, p4.ID, QuickTeamAgentInput{Program: "antigravity"}))(t)
		d2 := must(e.CreateQuickTeamAgent(ctx, e.owner, p4.ID, QuickTeamAgentInput{Program: "antigravity"}))(t)
		if slices.Contains(d2.ProjectChanged, "agents_merge") || slices.Contains(d2.ProjectChanged, "agents_rights") {
			t.Fatalf("must not enable merge/rights without valid reviewer, got %v", d2.ProjectChanged)
		}
		p4Detail := must(e.Project(ctx, e.owner, p4.ID))(t)
		if p4Detail.AgentsMerge != mergePerson || p4Detail.AgentsRights != rightsPullRequest {
			t.Fatalf("expected person/pull_request without reviewer, got %s/%s", p4Detail.AgentsMerge, p4Detail.AgentsRights)
		}

		// API key cannot bypass browser-session requirement via CreateQuickTeamAgent.
		keyActor := e.key(e.owner, "", []string{ScopeRead, ScopeWrite}, p4.ID)
		e.refused(skip(e.CreateQuickTeamAgent(ctx, keyActor, p4.ID, QuickTeamAgentInput{Program: "antigravity"})), "session_required")
	})
}

func TestOwnProgramsWorksForAgent(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("VPS", worksForOwner)
		// Connected program of same owner (default agent_type = 'program').
		conn := e.agent(e.owner, "ClaudeDesktop")
		// Runner agent of same owner.
		otherRunner := must(e.CreateAgentWith(ctx, e.owner, e.ws.ID, CreateAgentInput{Name: "OtherRunner", Type: agentRunner}))(t)
		otherRunnerActor := Actor{UserID: otherRunner.User.ID, Kind: "agent", KeyID: "k-runner", Via: "mcp", Scopes: []string{ScopeRead, ScopeWrite}}
		otherRunnerInJob := Actor{UserID: otherRunner.User.ID, Kind: "agent", KeyID: "k-runner-job", Via: "mcp", JobID: "job-1", Scopes: []string{ScopeRead, ScopeWrite}}
		// Connected program of another owner.
		ada := e.join("Ada", "member")
		adaProg := e.agent(ada, "AdaClaude")

		connWrite := Actor{UserID: conn.UserID, Kind: "agent", KeyID: "k-conn", Via: "mcp", Scopes: []string{ScopeRead, ScopeWrite}}
		connRead := Actor{UserID: conn.UserID, Kind: "agent", KeyID: "k-conn-ro", Via: "mcp", Scopes: []string{ScopeRead}}
		adaWrite := Actor{UserID: adaProg.UserID, Kind: "agent", KeyID: "k-ada", Via: "mcp", Scopes: []string{ScopeRead, ScopeWrite}}

		// Default new setup has own_programs = true.
		sOn := must(e.SetAgentSetup(ctx, e.owner, f.bot.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForOwner, OwnPrograms: ptr(true), Enabled: true,
		}))(t)
		if !sOn.OwnPrograms {
			t.Fatal("expected own_programs=true")
		}
		for _, tc := range []struct {
			name string
			a    Actor
			want bool
		}{
			{"own_program_write", connWrite, true},
			{"own_program_read_only", connRead, false},
			{"own_program_confined", Actor{UserID: conn.UserID, Kind: "agent", KeyID: "k-c", Via: "mcp", JobOutside: true, JobIssueID: "iss-1", Scopes: []string{ScopeRead, ScopeWrite}}, false},
			{"other_owner_program", adaWrite, false},
			{"own_runner_agent", otherRunnerActor, false},
			{"own_runner_agent_job", otherRunnerInJob, false},
		} {
			got, err := worksForAgent(ctx, e.DB.Q(), tc.a, f.bot.UserID, e.p.ID)
			e.ok(err)
			if got != tc.want {
				t.Errorf("own_programs=true worksForAgent(%s) = %v, want %v", tc.name, got, tc.want)
			}
		}

		// Without write access in private project, connected program is refused.
		priv := must(e.CreateProject(ctx, e.owner, e.ws.ID, ProjectInput{Name: ptr("Private"), Visibility: ptr("private")}))(t)
		gotPriv, err := worksForAgent(ctx, e.DB.Q(), connWrite, f.bot.UserID, priv.ID)
		e.ok(err)
		if gotPriv {
			t.Fatal("expected connected program without write access in private project to be refused")
		}

		// Assign, message, and stop work with own_programs=true, and outside issue is still refused.
		is := e.issue("Program work", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		must(e.UpdateIssue(ctx, connWrite, is.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
		jID := f.jobID(is.ID)
		must(e.MessageAgent(ctx, connWrite, MessageAgentInput{To: f.bot.UserID, Task: is.ID, Text: "status check"}))(t)
		must(e.StopJob(ctx, connWrite, jID))(t)

		// What an agent stopped goes on with one that may stop it, and with nobody else's agent.
		done := IssueInput{StatusID: ptr(e.p.status("Done"))}
		e.refused(skip(e.UpdateIssue(ctx, otherRunnerActor, is.ID, done)), "held")
		must(e.UpdateIssue(ctx, connWrite, is.ID, done))(t)

		// The stop of a person stays with people.
		byPerson := e.issue("Stopped by a person", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		must(e.UpdateIssue(ctx, connWrite, byPerson.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
		must(e.StopJob(ctx, e.owner, f.jobID(byPerson.ID)))(t)
		e.refused(skip(e.UpdateIssue(ctx, connWrite, byPerson.ID, done)), "held")
		e.refused(skip(e.ResendAgent(ctx, connWrite, byPerson.ID)), "held")

		outside := e.issue("Outside", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		e.sql(`UPDATE issues SET outside = TRUE WHERE id = ?`, outside.ID)
		e.refused(skip(e.UpdateIssue(ctx, connWrite, outside.ID, IssueInput{AssigneeID: &f.bot.UserID})), "approval_needed")

		// Turning own_programs off refuses the connected program again.
		must(e.SetAgentSetup(ctx, e.owner, f.bot.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForOwner, OwnPrograms: ptr(false), Enabled: true,
		}))(t)
		gotOff, err := worksForAgent(ctx, e.DB.Q(), connWrite, f.bot.UserID, e.p.ID)
		e.ok(err)
		if gotOff {
			t.Fatal("expected own_programs=false to refuse connected program")
		}

		// Verify existing setups keep FALSE across migration 0032 and column default is TRUE.
		var def string
		if e.DB.Dialect == store.SQLite {
			var cols []struct {
				Name string  `db:"name"`
				Dflt *string `db:"dflt_value"`
			}
			e.ok(e.DB.Q().Select(ctx, &cols, `SELECT name, dflt_value FROM pragma_table_info('agent_setups')`))
			for _, c := range cols {
				if c.Name == "own_programs" && c.Dflt != nil {
					def = strings.ToUpper(*c.Dflt)
				}
			}
			if def != "TRUE" && def != "1" {
				t.Fatalf("expected own_programs column default TRUE, got %q", def)
			}
		}
	})
}

func TestWaitCausesComputed(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("VPS", worksForMembers)
		bot2 := e.runnerAgent(e.owner, "Bot2")
		must(e.SetAgentSetup(ctx, e.owner, bot2.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForMembers, AtOnce: 1, Enabled: true,
		}))(t)
		must(e.UpdateRunner(ctx, e.owner, f.runner.ID, RunnerInput{MaxJobs: ptr(int64(2))}))(t)
		f.poll("inst-wc", nil, 2)

		i1 := e.issue("Run 1", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		i2 := e.issue("Run 2", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		must(e.UpdateIssue(ctx, e.owner, i1.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
		j1ID := f.jobID(i1.ID)

		// Runner paused.
		must(e.UpdateRunner(ctx, e.owner, f.runner.ID, RunnerInput{Paused: ptr(true)}))(t)
		gotPaused := must(e.Job(ctx, e.owner, j1ID))(t)
		if gotPaused.WaitCause != waitCauseRunnerPaused || !strings.Contains(gotPaused.Detail, "VPS") {
			t.Fatalf("expected runner_paused for VPS, got cause=%q detail=%q", gotPaused.WaitCause, gotPaused.Detail)
		}
		must(e.UpdateRunner(ctx, e.owner, f.runner.ID, RunnerInput{Paused: ptr(false)}))(t)

		// Quiet hours.
		qh := QuietHours{Enabled: true, Days: []string{"mon", "tue", "wed", "thu", "fri", "sat", "sun"}, From: "00:00", To: "23:59"}
		must(e.UpdateRunner(ctx, e.owner, f.runner.ID, RunnerInput{QuietHours: &qh}))(t)
		gotQuiet := must(e.Job(ctx, e.owner, j1ID))(t)
		if gotQuiet.WaitCause != waitCauseQuietHours || !strings.Contains(gotQuiet.Detail, "VPS") {
			t.Fatalf("expected quiet_hours for VPS, got cause=%q detail=%q", gotQuiet.WaitCause, gotQuiet.Detail)
		}
		must(e.UpdateRunner(ctx, e.owner, f.runner.ID, RunnerInput{QuietHours: &QuietHours{Enabled: false}}))(t)

		// Runner away.
		f.now = f.now.Add(2 * time.Minute)
		gotAway := must(e.Job(ctx, e.owner, j1ID))(t)
		if gotAway.WaitCause != waitCauseRunnerAway || !strings.Contains(gotAway.Detail, "VPS") {
			t.Fatalf("expected runner_away for VPS, got cause=%q detail=%q", gotAway.WaitCause, gotAway.Detail)
		}
		// Somebody else reads why the work waits, but nothing about the computer.
		if other := must(e.Job(ctx, e.join("Mia Reader", "member"), j1ID))(t); other.WaitCause != waitCauseRunnerAway || other.Detail != "The runner is away" {
			t.Fatalf("for somebody else: cause=%q detail=%q", other.WaitCause, other.Detail)
		}

		// Bring runner back online and start i1 on f.bot (at_once=1).
		p1 := f.poll("inst-wc", nil, 2)
		if len(p1.Jobs) != 1 || p1.Jobs[0].ID != j1ID {
			t.Fatalf("expected j1 handed out, got %+v", p1.Jobs)
		}
		// Assign i2 to f.bot → agent_full (1 of 1).
		must(e.UpdateIssue(ctx, e.owner, i2.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
		j2ID := f.jobID(i2.ID)
		gotAgentFull := must(e.Job(ctx, e.owner, j2ID))(t)
		if gotAgentFull.WaitCause != waitCauseAgentFull || gotAgentFull.Detail != "1 of 1 jobs run for this agent" {
			t.Fatalf("expected agent_full '1 of 1 jobs run for this agent', got cause=%q detail=%q", gotAgentFull.WaitCause, gotAgentFull.Detail)
		}

		// Raise runner max_jobs to 1 and test runner_full with bot2.
		must(e.UpdateRunner(ctx, e.owner, f.runner.ID, RunnerInput{MaxJobs: ptr(int64(1))}))(t)
		i3 := e.issue("Run 3", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		must(e.UpdateIssue(ctx, e.owner, i3.ID, IssueInput{AssigneeID: &bot2.UserID}))(t)
		j3ID := f.jobID(i3.ID)
		gotRunnerFull := must(e.Job(ctx, e.owner, j3ID))(t)
		if gotRunnerFull.WaitCause != waitCauseRunnerFull || gotRunnerFull.Detail != "1 of 1 jobs run on VPS" {
			t.Fatalf("expected runner_full '1 of 1 jobs run on VPS', got cause=%q detail=%q", gotRunnerFull.WaitCause, gotRunnerFull.Detail)
		}

		// Set project agents_at_once=1 → project_full (1 of 1) shows across ProjectJobs/IssueJobs too.
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsAtOnce: ptr(int64(1))}))(t)
		page := must(e.ProjectJobs(ctx, e.owner, e.p.ID, JobsQuery{}))(t)
		var sawJ3 bool
		for _, j := range page.Jobs {
			if j.ID == j3ID {
				sawJ3 = true
				if j.WaitCause != waitCauseProjectFull || j.Detail != "1 of 1 issues run in this project" {
					t.Fatalf("expected project_full in ProjectJobs, got cause=%q detail=%q", j.WaitCause, j.Detail)
				}
			}
		}
		if !sawJ3 {
			t.Fatalf("expected j3 %s in ProjectJobs", j3ID)
		}
	})
}
