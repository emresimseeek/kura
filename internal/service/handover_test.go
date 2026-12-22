package service

import (
	"strings"
	"testing"
)

func TestHandovers(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		is := e.issue("Long work", IssueInput{})
		if is.Handover != nil || is.HandoverCount != 0 {
			t.Errorf("a new issue has the note %+v", is.Handover)
		}
		agent := e.agent(e.owner, "Helper")
		write := func(a Actor, in HandoverInput) error {
			return skip(e.UpdateIssue(ctx, a, is.ID, IssueInput{Handover: &in}))
		}
		e.refused(write(agent, HandoverInput{Done: "  "}), "invalid")
		e.refused(write(agent, HandoverInput{Done: strings.Repeat("ş", maxHandoverPart+1)}), "invalid")
		e.ok(write(agent, HandoverInput{Done: strings.Repeat("ş", maxHandoverPart)}))
		// A note goes together with giving the issue back.
		got := must(e.UpdateIssue(ctx, agent, is.ID, IssueInput{AssigneeID: ptr(""), Handover: &HandoverInput{NotDone: "The rest", Location: " branch x "}}))(t)
		if h := got.Handover; got.HandoverCount != 2 || h == nil || h.NotDone != "The rest" || h.Location != "branch x" || h.Done != "" || deref(h.AuthorID) != agent.UserID {
			t.Errorf("the newest of %d is %+v", got.HandoverCount, got.Handover)
		}
		all := must(e.Handovers(ctx, e.owner, is.Key))(t)
		if len(all) != 2 || all[0].ID != got.Handover.ID || all[1].Done == "" {
			t.Errorf("all notes: %+v", all)
		}
		if e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND field = 'handover' AND new_value IS NULL`, is.ID) != 2 {
			t.Error("the history does not name both notes")
		}
		// When one part of a change is refused, there is no note either.
		e.refused(skip(e.UpdateIssue(ctx, agent, is.ID, IssueInput{Priority: ptr("huge"), Handover: &HandoverInput{Done: "All"}})), "invalid")
		e.refused(skip(e.BulkIssues(ctx, e.owner, BulkInput{IDs: []string{is.ID}, Change: &IssueInput{Handover: &HandoverInput{Done: "All"}}})), "invalid")
		e.refused(write(e.join("Vera Viewer", "viewer"), HandoverInput{Done: "All"}), "forbidden")
		if n := e.load(is.ID).HandoverCount; n != 2 {
			t.Errorf("there are %d notes", n)
		}
	})
}

func TestAround(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		is, open, closed := e.issue("One", IssueInput{}), e.issue("Open", IssueInput{Description: ptr("Şimdi değil")}), e.issue("Closed", IssueInput{Description: ptr("Over")})
		secret := e.project("Secret", "SEC")
		hidden := must(e.CreateIssue(ctx, e.owner, secret.ID, IssueInput{Title: ptr("Hidden"), Description: ptr("Nobody knows")}))(t)
		for _, other := range []string{open.ID, closed.ID, hidden.ID} {
			must(e.LinkIssue(ctx, e.owner, is.ID, "blocked_by", other))(t)
		}
		must(e.UpdateIssue(ctx, e.owner, closed.ID, IssueInput{StatusID: ptr(e.p.status("Done"))}))(t)
		page := must(e.CreatePage(ctx, e.owner, e.space(e.p.ID), NewPageInput{Title: "Plan", Body: ptr("Long text")}))(t)
		e.ok(e.LinkPageIssue(ctx, e.owner, page.ID, is.ID))
		blockers, pages, err := e.Around(ctx, e.key(e.owner, "", nil, e.p.ID), is.ID, 5)
		e.ok(err)
		if len(blockers) != 1 || blockers[open.ID] != "Şimdi" || len(pages) != 1 || pages[page.ID] != "Long " {
			t.Errorf("blockers %v, pages %v", blockers, pages)
		}
	})
}

// Agents follow the text of a project, so no key may write it, whoever it belongs to.
func TestAgentTextIsForPeople(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		in := ProjectInput{AgentText: ptr(" Run the checks ")}
		write := func(a Actor) error { return skip(e.UpdateProject(ctx, a, e.p.ID, in)) }
		e.refused(write(e.key(e.owner, "", []string{"read", "write", "delete"})), "session_required")
		agent := e.agent(e.owner, "Helper")
		e.refused(write(agent), "forbidden")
		must(e.SetProjectMember(ctx, e.owner, e.p.ID, agent.UserID, "lead"))(t)
		e.refused(write(agent), "session_required")
		e.refused(skip(e.CreateProject(ctx, e.key(e.owner, "", nil), e.ws.ID, ProjectInput{Name: ptr("New"), AgentText: in.AgentText})), "session_required")
		e.refused(write(e.join("Mia Member", "member")), "forbidden")
		e.ok(write(e.owner))
		e.refused(skip(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentText: ptr(strings.Repeat("a", maxAgentText+1))})), "invalid")
		if p := must(e.Project(ctx, e.join("Vera Viewer", "viewer"), e.p.ID))(t); p.AgentText != "Run the checks" {
			t.Errorf("the text is %q", p.AgentText)
		}
		if e.count(`SELECT COUNT(*) FROM events WHERE project_id = ? AND field = 'agent_text' AND new_value IS NULL`, e.p.ID) != 1 {
			t.Error("the history does not say that the text changed")
		}
	})
}
