package service

import (
	"strings"
	"testing"

	"github.com/emresimseeek/kura/internal/store"
)

// stop does to an issue what stopping its agent does.
func (e *env) stop(is Issue, by Actor) {
	e.t.Helper()
	now := store.Now()
	e.sql(`UPDATE issues SET agent_state = 'stopped', agent_state_at = ? WHERE id = ?`, now, is.ID)
	e.sql(`INSERT INTO events (id, workspace_id, project_id, issue_id, actor_id, via, kind, created_at) VALUES (?, ?, ?, ?, ?, 'web', 'agent.stopped', ?)`,
		"stop-"+is.ID, e.ws.ID, e.p.ID, is.ID, by.UserID, now)
}

func TestStoppedAgent(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		bot, other := e.agent(e.owner, "Bot"), e.agent(e.owner, "Other")
		is, next := e.issue("One", IssueInput{}), e.issue("Two", IssueInput{})
		must(e.ClaimIssue(ctx, bot, is.ID, ClaimInput{}))(t)
		e.stop(is.Issue, e.owner)
		if stop := e.load(is.ID).Stop; stop == nil || deref(stop.By) != e.owner.UserID || stop.Handover {
			t.Errorf("the stop reads %+v", stop)
		}

		for what, err := range map[string]error{
			"a field":     skip(e.UpdateIssue(ctx, bot, is.ID, IssueInput{Title: ptr("New")})),
			"a comment":   skip(e.AddComment(ctx, bot, is.ID, "", "Still here", "")),
			"a question":  skip(e.AskQuestion(ctx, bot, is.ID, QuestionInput{Body: "Why?"})),
			"a claim":     skip(e.ClaimIssue(ctx, bot, is.ID, ClaimInput{})),
			"giving back": skip(e.UpdateIssue(ctx, bot, is.ID, IssueInput{AssigneeID: ptr("")})),
			"a note with more": skip(e.UpdateIssue(ctx, bot, is.ID, IssueInput{Handover: &HandoverInput{Done: "Half"},
				StatusID: ptr(e.p.status("Done"))})),
		} {
			if e.refused(err, "stopped"); !strings.Contains(err.Error(), "stopped the work on "+is.Key+". Do not go on") {
				t.Errorf("%s is refused with %v", what, err)
			}
		}
		// Reading goes on, and so does work on another issue.
		must(e.Issue(ctx, bot, is.ID))(t)
		must(e.AddComment(ctx, bot, next.ID, "", "Hello", ""))(t)

		got := must(e.UpdateIssue(ctx, bot, is.ID, IssueInput{Handover: &HandoverInput{Done: "Half"}}))(t)
		if deref(got.AgentState) != agentStopped || got.Stop == nil || !got.Stop.Handover {
			t.Errorf("after the note the issue is %+v, %+v", got.AgentState, got.Stop)
		}

		// Only a person ends it, not the program of one and not another agent.
		script := e.key(e.owner, e.owner.UserID, nil)
		for _, a := range []Actor{other, script} {
			e.refused(skip(e.UpdateIssue(ctx, a, is.ID, IssueInput{AssigneeID: &other.UserID})), "stopped")
			e.refused(skip(e.UpdateIssue(ctx, a, is.ID, IssueInput{StatusID: ptr(e.p.status("Done"))})), "stopped")
			e.refused(skip(e.TakeBackAgent(ctx, a, is.ID)), "stopped")
		}
		must(e.UpdateIssue(ctx, script, is.ID, IssueInput{Priority: ptr("high")}))(t)
		must(e.TakeBackAgent(ctx, e.owner, is.ID))(t)
		if got := e.load(is.ID); got.AgentState != nil || got.AssigneeID != nil || got.Stop != nil {
			t.Errorf("taken back it is %+v", got.Issue)
		}
	})
}

func TestPausedAgent(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		bot := e.agent(e.owner, "Bot")
		is, stopped := e.issue("One", IssueInput{}), e.issue("Two", IssueInput{})
		must(e.ClaimIssue(ctx, bot, stopped.ID, ClaimInput{}))(t)
		e.stop(stopped.Issue, e.owner)
		bot.paused = true // As its key says from now on.

		note := IssueInput{Handover: &HandoverInput{Done: "Half"}}
		e.refused(skip(e.ClaimIssue(ctx, bot, is.ID, ClaimInput{})), "stopped")
		e.refused(skip(e.AddComment(ctx, bot, is.ID, "", "Hello", "")), "stopped")
		e.refused(skip(e.CreateIssue(ctx, bot, e.p.ID, IssueInput{Title: ptr("New")})), "stopped")
		e.refused(skip(e.UpdateIssue(ctx, bot, is.ID, note)), "stopped")
		must(e.UpdateIssue(ctx, bot, stopped.ID, note))(t)
		must(e.Issue(ctx, bot, is.ID))(t)
	})
}

func TestOnlyHandover(t *testing.T) {
	note := &HandoverInput{Done: "Half"}
	for want, in := range map[bool][]IssueInput{
		true:  {{Handover: note}},
		false: {{}, {Title: ptr("New")}, {Handover: note, Title: ptr("New")}, {Handover: note, StatusID: ptr("")}, {Handover: note, LabelIDs: &[]string{}}},
	} {
		for _, in := range in {
			if in.onlyHandover() != want {
				t.Errorf("%+v is only a note: %v", in, !want)
			}
		}
	}
}

func TestActionID(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		is := e.issue("One", IssueInput{})
		for _, tt := range []struct {
			what string
			undo bool
			in   IssueInput
		}{
			{"nothing", false, IssueInput{Priority: ptr(is.Priority)}},
			{"a title", false, IssueInput{Title: ptr("Two")}},
			{"a priority", true, IssueInput{Priority: ptr("high")}},
			{"a status", true, IssueInput{StatusID: ptr(e.p.status("In Progress"))}},
		} {
			ctx := WithAction(t.Context())
			must(e.UpdateIssue(ctx, e.owner, is.ID, tt.in))(t)
			id := ActionID(ctx)
			if (id != "") != tt.undo {
				t.Errorf("after %s the ID is %q", tt.what, id)
			}
			if n := e.count(`SELECT COUNT(*) FROM events WHERE action_id = ?`, id); (n > 0) != tt.undo {
				t.Errorf("after %s %d entries have the ID", tt.what, n)
			}
		}
		// Without a signed-in person, and for a change that failed, there is none.
		must(e.UpdateIssue(t.Context(), e.owner, is.ID, IssueInput{Priority: ptr("low")}))(t)
		ctx := WithAction(t.Context())
		e.refused(skip(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{Priority: ptr("urgent"), StatusID: ptr("nowhere")})), "invalid")
		if id := ActionID(ctx); id != "" {
			t.Errorf("a change that failed has the ID %s", id)
		}
	})
}
