package service

import (
	"slices"
	"testing"
	"time"
)

// needs lists the reasons and titles of what waits for a. The lists of issues have to say
// the same about each issue.
func (e *env) needs(a Actor) []string {
	e.t.Helper()
	got := must(e.NeedsYou(e.t.Context(), a, e.ws.ID))(e.t)
	out := []string{}
	for _, n := range got.Items {
		if (n.Question != nil) != oneOf(n.Reason, "question", "plan") || n.Since == 0 {
			e.t.Errorf("%s has the question %v since %d", n.Issue.Title, n.Question, n.Since)
		}
		out = append(out, n.Reason+" "+n.Issue.Title)
	}
	if got.Total != len(out) {
		e.t.Errorf("%d of %d", len(out), got.Total)
	}
	listed := 0
	for _, is := range must(e.Issues(e.t.Context(), a, e.ws.ID, IssueFilter{}))(e.t).Items {
		if (is.WaitsFor == nil) != (is.WaitsSince == nil) || (is.WaitsForYou && is.WaitsFor == nil) {
			e.t.Errorf("%s waits for %q since %s", is.Title, deref(is.WaitsFor), toJSON(is.WaitsSince))
		}
		if !is.WaitsForYou {
			continue
		}
		listed++
		if !slices.ContainsFunc(got.Items, func(n Need) bool {
			return n.IssueID == is.ID && n.Reason == *is.WaitsFor && n.Since == *is.WaitsSince && n.Issue.WaitsForYou
		}) {
			e.t.Errorf("the list says that %s waits for %s, because of %s", is.Title, a.Name, *is.WaitsFor)
		}
	}
	if listed != got.Total {
		e.t.Errorf("for %s wait %d issues in the list, and %d in all", a.Name, listed, got.Total)
	}
	return out
}

func (e *env) needsAre(a Actor, want ...string) {
	e.t.Helper()
	if got := e.needs(a); !slices.Equal(got, want) {
		e.t.Errorf("for %s waits %q, want %q", a.Name, got, want)
	}
}

func TestNeedsYou(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		review := e.p.status("In Review")
		rep, mia, viewer := e.join("Rob Reporter", "member"), e.join("Mia Member", "member"), e.join("Vera Viewer", "viewer")
		bot := e.agent(e.owner, "Bot")
		make := func(a Actor, title, priority string, state string) string {
			is := must(e.CreateIssue(ctx, a, e.p.ID, IssueInput{Title: &title, Priority: &priority}))(t)
			if state != "" {
				must(e.ClaimIssue(ctx, bot, is.ID, ClaimInput{}))(t)
				e.sql(`UPDATE issues SET agent_state = ? WHERE id = ?`, state, is.ID)
			}
			return is.ID
		}

		// The owner of the agent and the reporter see what the agent needs.
		asked := make(rep, "Asked", "none", agentWorking)
		x := e.ask(bot, asked)
		approval := make(rep, "Approval", "none", agentNeedsApproval)
		make(rep, "Quiet", "low", agentQuiet)
		make(rep, "Idle", "high", agentNotStarted)
		make(rep, "Fine", "none", agentWorking)
		// Nobody but agents had to do with this one.
		alone := make(bot, "Alone", "none", agentQuiet)
		looked := make(rep, "Looked at", "none", agentQuiet)
		must(e.UpdateIssue(ctx, rep, looked, IssueInput{StatusID: &review}))(t)

		e.needsAre(e.owner, "question Asked", "approval Approval", "not_started Idle", "quiet Quiet", "quiet Alone", "quiet Looked at")
		e.needsAre(rep, "question Asked", "not_started Idle", "quiet Quiet", "quiet Alone", "quiet Looked at")
		e.needsAre(mia, "quiet Alone")
		e.needsAre(viewer)
		e.needsAre(bot)

		// A status that waits for a person takes the place of an agent that stopped.
		st := must(e.UpdateStatus(ctx, e.owner, review, StatusInput{WaitsForPerson: ptr(true)}))(t)
		if !st.WaitsForPerson {
			t.Error("the mark is not saved")
		}
		must(e.UpdateIssue(ctx, rep, approval, IssueInput{StatusID: &review}))(t)
		e.needsAre(e.owner, "question Asked", "approval Approval", "not_started Idle", "quiet Quiet", "quiet Alone")
		e.needsAre(rep, "question Asked", "not_started Idle", "quiet Quiet", "quiet Alone", "status Looked at", "status Approval")
		must(e.UpdateIssue(ctx, rep, looked, IssueInput{AssigneeID: &mia.UserID}))(t)
		e.needsAre(mia, "quiet Alone", "status Looked at")

		// Only what settles an entry takes it away.
		must(e.AnswerQuestion(ctx, rep, x.ID, "SQLite"))(t)
		must(e.TakeBackAgent(ctx, mia, alone))(t)
		must(e.UpdateIssue(ctx, mia, looked, IssueInput{StatusID: ptr(e.p.status("Done"))}))(t)
		e.needsAre(mia)
		e.needsAre(e.owner, "approval Approval", "not_started Idle", "quiet Quiet")

		// Nothing comes from where the key does not reach, or from an archive.
		atlas := e.project("Atlas", "ATL")
		e.needsAre(e.key(e.owner, "", nil, atlas.ID))
		e.needsAre(e.key(e.owner, "", []string{ScopeRead}, e.p.ID), "approval Approval", "not_started Idle", "quiet Quiet")
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{Archived: ptr(true)}))(t)
		e.needsAre(e.owner)
	})
}

func TestStatusThatWaits(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		review, done := e.p.status("In Review"), e.p.status("Done")
		e.refused(skip(e.UpdateStatus(ctx, e.owner, done, StatusInput{WaitsForPerson: ptr(true)})), "invalid")
		must(e.UpdateStatus(ctx, e.owner, review, StatusInput{WaitsForPerson: ptr(true)}))(t)
		if st := must(e.UpdateStatus(ctx, e.owner, review, StatusInput{Name: ptr("Review")}))(t); !st.WaitsForPerson {
			t.Error("another change takes the mark away")
		}

		// The agent has done its part, so it is not quiet, however long that takes.
		bot := e.agent(e.owner, "Bot")
		is := e.issue("Work", IssueInput{})
		must(e.ClaimIssue(ctx, bot, is.ID, ClaimInput{}))(t)
		must(e.UpdateIssue(ctx, bot, is.ID, IssueInput{StatusID: &review}))(t)
		e.sql(`UPDATE issues SET agent_seen_at = 1 WHERE id = ?`, is.ID)
		at := time.Now()
		e.ok(e.MarkQuietAgents(ctx, at.Add(24*time.Hour)))
		if got := e.state(is.ID); got != "" {
			t.Errorf("while a person looks at it the agent is %s", got)
		}
		if e.count(`SELECT COUNT(*) FROM issues WHERE id = ? AND agent_state = ?`, is.ID, agentWorking) != 1 {
			t.Error("while a person looks at it the agent became quiet")
		}
		// Back at work it has the whole time again.
		must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{StatusID: ptr(e.p.status("In Progress"))}))(t)
		e.ok(e.MarkQuietAgents(ctx, at.Add(30*time.Minute)))
		if got := e.state(is.ID); got != agentWorking {
			t.Errorf("just sent back the agent is %s", got)
		}
		e.ok(e.MarkQuietAgents(ctx, at.Add(2*time.Hour)))
		if got := e.state(is.ID); got != agentQuiet {
			t.Errorf("two hours later the agent is %s", got)
		}
		if st := must(e.UpdateStatus(ctx, e.owner, review, StatusInput{Category: ptr("done")}))(t); st.WaitsForPerson {
			t.Error("a done status waits for a person")
		}

		// What waits for a person is not for the next agent.
		todo := e.p.status("Todo")
		next := e.issue("Next", IssueInput{StatusID: &todo})
		must(e.UpdateStatus(ctx, e.owner, todo, StatusInput{WaitsForPerson: ptr(true)}))(t)
		e.refused(skip(e.ClaimNext(ctx, bot, e.p.ID, ClaimInput{})), "none_ready")
		must(e.UpdateStatus(ctx, e.owner, todo, StatusInput{WaitsForPerson: ptr(false)}))(t)
		if got := must(e.ClaimNext(ctx, bot, e.p.ID, ClaimInput{}))(t); got.Issue.ID != next.ID {
			t.Errorf("the next one is %s", got.Issue.Title)
		}
	})
}

// However an issue stops waiting for a person, its agent has the whole time
// again, and nothing is taken away in the moment it is seen as quiet.
func TestQuietAfterWaiting(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{TakeBack: ptr(true)}))(t)
		bot := e.agent(e.owner, "Bot")
		// The mark comes last, because it counts for all issues of the project.
		for _, gone := range []struct {
			name string
			end  func(id string) error
		}{
			{"status", func(id string) error { return e.DeleteStatus(ctx, e.owner, id, e.p.status("In Progress")) }},
			{"mark", func(id string) error {
				return skip(e.UpdateStatus(ctx, e.owner, id, StatusInput{WaitsForPerson: ptr(false)}))
			}},
		} {
			st := must(e.CreateStatus(ctx, e.owner, e.p.ID, StatusInput{Name: &gone.name, Category: ptr(inProgress), WaitsForPerson: ptr(true)}))(t)
			is := e.issue("Without the "+gone.name, IssueInput{})
			must(e.ClaimIssue(ctx, bot, is.ID, ClaimInput{}))(t)
			must(e.UpdateIssue(ctx, bot, is.ID, IssueInput{StatusID: &st.ID}))(t)
			e.sql(`UPDATE issues SET agent_seen_at = 1 WHERE id = ?`, is.ID)
			e.ok(gone.end(st.ID))
			at := time.Now()
			for _, step := range []struct {
				after time.Duration
				want  string
			}{{30 * time.Minute, agentWorking}, {5 * time.Hour, agentQuiet}, {5*time.Hour + 59*time.Minute, agentQuiet}, {6 * time.Hour, ""}} {
				e.ok(e.MarkQuietAgents(ctx, at.Add(step.after)))
				if got := e.state(is.ID); got != step.want {
					t.Errorf("%s after the %s was gone the agent is %q, want %q", step.after, gone.name, got, step.want)
				}
			}
		}
	})
}

func TestNeedsYouTwoWorkspaces(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		otherWS := must(e.CreateWorkspace(ctx, e.owner, WorkspaceInput{Name: ptr("North")}))(t)
		otherProj := must(e.CreateProject(ctx, e.owner, otherWS.ID, ProjectInput{Name: ptr("North App"), Key: ptr("NTH")}))(t)
		otherMember := must(e.CreateAgent(ctx, e.owner, otherWS.ID, "North Bot"))(t)
		otherBot := e.key(e.owner, otherMember.User.ID, nil)
		title := "Idle in North"
		otherIssue := must(e.CreateIssue(ctx, e.owner, otherProj.ID, IssueInput{Title: &title}))(t)
		must(e.ClaimIssue(ctx, otherBot, otherIssue.ID, ClaimInput{}))(t)
		// Clear the claim notification first; then transition to not_started via MarkIdleAgents.
		e.ok(e.MarkNotifications(ctx, e.owner, nil, true, true))
		e.sql(`UPDATE issues SET agent_state = ?, agent_state_at = 1 WHERE id = ?`, agentQueued, otherIssue.ID)
		e.ok(e.MarkIdleAgents(ctx))

		// Add a waiting GitHub issue in e.ws to confirm GitHub entries stay outside Total.
		e.sql(`INSERT INTO git_accounts (id, workspace_id, kind, external_id, name, secret, state_at, created_at) VALUES ('ga1', ?, 'token', 1, 'org', 's', 1, 1)`, e.ws.ID)
		e.sql(`INSERT INTO git_repos (id, workspace_id, account_id, external_id, name, default_branch, next_read_at, created_at) VALUES ('gr1', ?, 'ga1', 1, 'org/repo', 'main', 1, 1)`, e.ws.ID)
		e.sql(`INSERT INTO project_repos (id, project_id, repo_id, enabled_at, created_at) VALUES ('pr1', ?, 'gr1', 1, 1)`, e.p.ID)
		e.sql(`INSERT INTO git_issues (id, project_repo_id, external_id, number, url, place, title, outside, state, changed_at, created_at) VALUES ('gi1', 'pr1', 1, 1, 'https://example.com/i/1', 'waiting', 'Stray issue', TRUE, 'open', 1, 1)`)

		here := must(e.NeedsYou(ctx, e.owner, e.ws.ID))(t)
		if here.Total != 0 || len(here.Items) != 0 {
			t.Errorf("first workspace NeedsYou = total %d items %d, want 0", here.Total, len(here.Items))
		}
		if len(here.GitHub) != 1 || here.GitHub[0].Issues != 1 {
			t.Errorf("first workspace GitHub = %+v, want 1 waiting issue", here.GitHub)
		}

		there := must(e.NeedsYou(ctx, e.owner, otherWS.ID))(t)
		if there.Total != 1 || len(there.Items) != 1 || there.Items[0].Issue.ID != otherIssue.ID || there.Items[0].Reason != agentNotStarted {
			t.Errorf("other workspace NeedsYou = %+v, want only %s (%s)", there, otherIssue.ID, agentNotStarted)
		}

		// Confirm that MarkIdleAgents (not_started) does not produce an inbox notification in the other workspace.
		notifs := must(e.Notifications(ctx, e.owner, NotificationQuery{}))(t)
		if notifs.UnreadByWorkspace[otherWS.ID] != 0 {
			t.Errorf("expected no inbox notice for not_started in other workspace, got %v", notifs.UnreadByWorkspace)
		}
	})
}
