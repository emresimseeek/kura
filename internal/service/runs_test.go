package service

import (
	"strings"
	"testing"
	"time"
)

// runs lists the results of the runs of an issue, the oldest first. One that goes on is "open".
func (e *env) runs(id string) string {
	e.t.Helper()
	var out []string
	for _, r := range must(e.Runs(e.t.Context(), e.owner, id))(e.t) {
		if (r.Result == nil) != (r.EndedAt == nil) || r.StartedAt == 0 || r.LastSeenAt == nil {
			e.t.Errorf("a run is %+v", r)
		}
		out = append([]string{firstNonEmpty(deref(r.Result), "open")}, out...)
	}
	return strings.Join(out, " ")
}

func TestRuns(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		one, two := e.agent(e.owner, "One"), e.agent(e.owner, "Two")
		review := must(e.UpdateStatus(ctx, e.owner, e.p.status("In Review"), StatusInput{WaitsForPerson: ptr(true)}))(t).ID
		testing := must(e.CreateStatus(ctx, e.owner, e.p.ID, StatusInput{Name: ptr("Testing"), Category: ptr("in_progress")}))(t).ID
		checking := must(e.CreateStatus(ctx, e.owner, e.p.ID, StatusInput{Name: ptr("Checking"), Category: ptr("in_progress")}))(t).ID
		progress, done := e.p.status("In Progress"), e.p.status("Done")

		// Each step says what the runs are after it.
		type step struct {
			do   func(id string) error
			want string
		}
		take := func(a Actor) func(string) error {
			return func(id string) error { return skip(e.ClaimIssue(ctx, a, id, ClaimInput{})) }
		}
		set := func(a Actor, in IssueInput) func(string) error {
			return func(id string) error { return skip(e.UpdateIssue(ctx, a, id, in)) }
		}
		say := func(a Actor) func(string) error {
			return func(id string) error { return skip(e.AddComment(ctx, a, id, "", "Something", "")) }
		}
		for name, steps := range map[string][]step{
			"taken and finished": {{say(one), ""}, {take(one), "open"}, {say(one), "open"}, {say(e.owner), "open"}, {set(one, IssueInput{StatusID: &done}), "done"},
				{set(e.owner, IssueInput{StatusID: &progress}), "done"}, {say(one), "done open"}},
			"review and back": {{take(one), "open"}, {set(one, IssueInput{StatusID: &review}), "review"}, {say(one), "review"},
				{set(e.owner, IssueInput{StatusID: &progress}), "review"}, {say(one), "review open"}, {set(e.owner, IssueInput{StatusID: &review}), "review review"}},
			"handed to a person for review": {{take(one), "open"}, {set(one, IssueInput{StatusID: &review, AssigneeID: &e.owner.UserID}), "review"}},
			"stopped, started again and given back": {{take(one), "open"},
				{func(id string) error { return skip(e.StopAgent(ctx, e.owner, id)) }, "stopped"},
				{set(one, IssueInput{Handover: &HandoverInput{Done: "Half"}}), "stopped"},
				{func(id string) error { return skip(e.ResendAgent(ctx, e.owner, id)) }, "stopped"},
				{take(one), "stopped open"}, {set(one, IssueInput{AssigneeID: ptr("")}), "stopped given_back"}},
			"waiting for an answer": {{take(one), "open"},
				{func(id string) error { return skip(e.AskQuestion(ctx, one, id, QuestionInput{Plan: "Read it"})) }, "open"},
				{func(id string) error { return skip(e.ApprovePlan(ctx, e.owner, e.load(id).Plan.ID, "")) }, "open"},
				{func(id string) error { return skip(e.TakeBackAgent(ctx, e.owner, id)) }, "taken_back"}},
			"given to another agent": {{take(one), "open"}, {set(e.owner, IssueInput{AssigneeID: &two.UserID}), "replaced"}, {say(two), "replaced open"},
				{set(one, IssueInput{AssigneeID: &one.UserID}), "replaced replaced open"}},
			"in a status that waits for a person from now on": {{take(one), "open"}, {set(one, IssueInput{StatusID: &checking}), "open"},
				{func(string) error {
					return skip(e.UpdateStatus(ctx, e.owner, checking, StatusInput{WaitsForPerson: ptr(true)}))
				}, "review"}},
			"in a status that is deleted": {{take(one), "open"}, {set(one, IssueInput{StatusID: &testing}), "open"},
				{func(string) error { return e.DeleteStatus(ctx, e.owner, testing, done) }, "done"}},
		} {
			is := e.issue(name, IssueInput{})
			for i, step := range steps {
				e.ok(step.do(is.ID))
				if got := e.runs(is.ID); got != step.want {
					t.Errorf("%s: after step %d the runs are %q, want %q", name, i+1, got, step.want)
				}
				if got, want := e.load(is.ID).RunCount, len(strings.Fields(step.want)); got != want {
					t.Errorf("%s: after step %d the issue counts %d runs, want %d", name, i+1, got, want)
				}
			}
		}
	})
}

// A run goes on while its agent is quiet. Whoever goes on then decides how it ends.
func TestRunAfterQuiet(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		bot := e.agent(e.owner, "Bot")
		second := e.key(e.owner, bot.UserID, nil)
		for _, tt := range []struct {
			what string
			do   func(id string) error
			want string
		}{
			{"the same session writes", func(id string) error { return skip(e.AddComment(ctx, bot, id, "", "Back", "")) }, "open"},
			{"a session with another key takes it", func(id string) error { return skip(e.ClaimIssue(ctx, second, id, ClaimInput{})) }, "replaced open"},
			{"a session with the same key takes it", func(id string) error { return skip(e.ClaimIssue(ctx, bot, id, ClaimInput{})) }, "replaced open"},
			{"a person asks once more", func(id string) error { return skip(e.ResendAgent(ctx, e.owner, id)) }, "replaced"},
			{"a person takes it back", func(id string) error { return skip(e.TakeBackAgent(ctx, e.owner, id)) }, "taken_back"},
		} {
			is := e.issue(tt.what, IssueInput{})
			must(e.ClaimIssue(ctx, bot, is.ID, ClaimInput{}))(t)
			// Two hours ago.
			e.sql(`UPDATE issues SET claimed_at = claimed_at - 7200000, agent_seen_at = agent_seen_at - 7200000 WHERE id = ?`, is.ID)
			e.sql(`UPDATE agent_runs SET started_at = started_at - 7200000, last_seen_at = last_seen_at - 7200000 WHERE issue_id = ?`, is.ID)
			e.ok(e.MarkQuietAgents(ctx, time.Now()))
			if got := e.state(is.ID) + " " + e.runs(is.ID); got != "quiet open" {
				t.Fatalf("%s: before it is %s", tt.what, got)
			}
			e.ok(tt.do(is.ID))
			if got := e.runs(is.ID); got != tt.want {
				t.Errorf("%s: the runs are %q, want %q", tt.what, got, tt.want)
			}
		}
	})
}

// What an agent says about itself.
func TestUpdateRun(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		bot, other := e.agent(e.owner, "Bot"), e.agent(e.owner, "Other")
		bot.Program = "runner 2.1"
		is := e.issue("Work", IssueInput{})
		say := func(a Actor, line string) error {
			return skip(e.UpdateRun(ctx, a, is.ID, RunInput{Line: &line}))
		}
		e.refused(say(bot, "Reading"), "wrong_state")
		must(e.ClaimIssue(ctx, bot, is.ID, ClaimInput{}))(t)
		e.refused(say(other, "Reading"), "held")
		e.refused(say(e.owner, "Reading"), "forbidden")
		e.refused(say(bot, strings.Repeat("ş", maxRunLine+1)), "invalid")
		for _, address := range []string{"http://runner.example/1", "https://", "https://me:secret@runner.example/1", "javascript:alert(1)", "https://runner.example/" + strings.Repeat("a", 2000)} {
			e.refused(skip(e.UpdateRun(ctx, bot, is.ID, RunInput{URL: &address})), "invalid")
		}

		events := e.count(`SELECT COUNT(*) FROM events`)
		must(e.UpdateRun(ctx, bot, is.ID, RunInput{URL: ptr("https://runner.example/1")}))(t)
		r := must(e.UpdateRun(ctx, bot, is.ID, RunInput{Line: ptr(" Writing\nthe tests\x1b ")}))(t)
		if r.Line != "Writing the tests" || r.LineAt == nil || r.URL != "https://runner.example/1" || r.Program != "runner 2.1" {
			t.Errorf("the run is %+v", r)
		}
		if got := e.load(is.ID).Run; got == nil || got.Line != r.Line {
			t.Errorf("the issue has the run %+v", got)
		}
		e.ok(say(bot, ""))
		if got := e.load(is.ID).Run; got.Line != "" || got.LineAt != nil || got.URL == "" {
			t.Errorf("without a line the run is %+v", got)
		}
		if n := e.count(`SELECT COUNT(*) FROM events`); n != events {
			t.Errorf("that made %d entries in the history", n-events)
		}
		e.stop(is.Issue, e.owner)
		e.refused(say(bot, "Going on"), "stopped")
	})
}

// A sign of life by reading reaches the run as well.
func TestRunIsSeen(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		bot := e.agent(e.owner, "Bot")
		is := e.issue("Work", IssueInput{})
		must(e.ClaimIssue(ctx, bot, is.ID, ClaimInput{}))(t)
		later := time.Now().Add(time.Hour).UnixMilli()
		e.ok(e.writeSign(ctx, sign{bot.UserID, is.ID}, later))
		e.ok(e.writeSign(ctx, sign{bot.UserID, is.ID}, later-1))
		if got := e.load(is.ID).Run; got == nil || got.LastSeenAt == nil || *got.LastSeenAt != later {
			t.Errorf("the run is %+v", got)
		}
	})
}

// Nothing says that an agent works, or is quiet, while its issue waits for a person.
func TestAgentRestsWhileAPersonLooks(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		bot := e.agent(e.owner, "Bot")
		review := must(e.UpdateStatus(ctx, e.owner, e.p.status("In Review"), StatusInput{WaitsForPerson: ptr(true)}))(t).ID
		progress := e.p.status("In Progress")
		is := e.issue("Checked by a person", IssueInput{})
		// The state in the answer, in a list and in the filters.
		shows := func(when string, answer IssueDetail, want string) {
			t.Helper()
			list := must(e.Issues(ctx, e.owner, e.ws.ID, IssueFilter{AgentState: []string{firstNonEmpty(want, "none")}}))(t)
			other := must(e.Issues(ctx, e.owner, e.ws.ID, IssueFilter{AgentState: []string{"!" + firstNonEmpty(want, "none")}}))(t)
			if got := deref(answer.AgentState); got != want || deref(e.load(is.ID).AgentState) != want || len(list.Items) != 1 || len(other.Items) != 0 {
				t.Errorf("%s: the answer has %q and the issue %q, want %q; found %d, and %d by the opposite", when, got, deref(e.load(is.ID).AgentState), want, len(list.Items), len(other.Items))
			} else if deref(list.Items[0].AgentState) != want {
				t.Errorf("%s: the list has %q, want %q", when, deref(list.Items[0].AgentState), want)
			}
		}
		set := func(a Actor, status string) IssueDetail {
			t.Helper()
			return must(e.UpdateIssue(ctx, a, is.ID, IssueInput{StatusID: &status}))(t)
		}
		shows("taken", must(e.ClaimIssue(ctx, bot, is.ID, ClaimInput{}))(t).Issue, agentWorking)
		shows("handed in", set(bot, review), "")
		must(e.AddComment(ctx, bot, is.ID, "", "One more word", ""))(t)
		shows("after a comment of the agent", e.load(is.ID), "")
		shows("sent back", set(e.owner, progress), agentWorking)
		set(bot, review)
		c := must(e.ClaimIssue(ctx, bot, is.ID, ClaimInput{}))(t)
		if shows("claimed once more", c.Issue, ""); c.AlreadyHeld == nil {
			t.Error("the agent had the issue all the time")
		}
		shows("taken up again", set(bot, progress), agentWorking)
		e.sql(`UPDATE issues SET agent_state = 'quiet'`)
		shows("quiet, and moved by a person", set(e.owner, review), "")
		// A stop holds there too, also when all work is stopped.
		if n := must(e.PauseAgent(ctx, e.owner, bot.UserID))(t).Issues; n != 1 {
			t.Errorf("stopped on %d issues", n)
		}
		shows("stopped", e.load(is.ID), agentStopped)
		shows("stopped and sent back", set(e.owner, progress), agentStopped)
	})
}
