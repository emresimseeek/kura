package service

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/store"
)

var firstSession, secondSession = strings.Repeat("1a", 32), strings.Repeat("2b", 32)

// used is a line with some output of a model.
func used(model string, output int64) UsageLine {
	return UsageLine{Model: model, Tokens: Tokens{Input: 10, CacheWrite: 20, CacheRead: 3000, Output: output}}
}

func helped(l UsageLine) UsageLine {
	l.Helper = true
	return l
}

func reportOf(session, run string, lines ...UsageLine) UsageInput {
	return UsageInput{Session: session, Runs: []RunLines{{run, lines}}}
}

// The parts of a report split the same sum, and what nobody told is never a zero.
func TestUsageReport(t *testing.T) {
	at := func(text string) int64 { return moment(t, text).UnixMilli() }
	r := usageCount{flowReport: flowReport{zone: location("Europe/Istanbul"), weeks: []string{"2027-03-01", "2027-03-08"}},
		runs: []countedRun{
			// The week begins at 21:00 in UTC on the day before.
			{ID: "1", StartedAt: at("2027-03-07T20:59:59Z"), AgentID: ptr("a"), Agent: "Rocket", EpicID: ptr("e"), Epic: "Import"},
			{ID: "2", StartedAt: at("2027-03-07T21:00:00Z"), AgentID: ptr("b"), Agent: "Rocket"},
			{ID: "3", StartedAt: at("2027-03-09T12:00:00Z"), AgentID: ptr("c"), Agent: "Quiet", EpicID: ptr("e"), Epic: "Import"},
			{ID: "4", StartedAt: at("2027-03-09T12:00:00Z")},
		},
		lines: []countedLine{{"1", "large", used("", 100).Tokens}, {"1", "small", used("", 5).Tokens}, {"2", "large", used("", 400).Tokens}, {"gone", "large", used("", 9).Tokens}},
	}
	got := r.report()
	show := func(all []UsageShare) string {
		var out []string
		for _, x := range all {
			out = append(out, fmt.Sprintf("%s/%s %d of %d: %d", deref(x.ID), x.Name, x.Reported, x.Runs, x.Output))
		}
		return strings.Join(out, ", ")
	}
	for _, tt := range []struct{ what, got, want string }{
		{"runs", fmt.Sprint(got.Reported, " of ", got.Runs), "2 of 4"},
		{"weeks", fmt.Sprint(got.Weeks[0].Reported, got.Weeks[0].Runs, got.Weeks[0].Output, got.Weeks[1].Reported, got.Weeks[1].Runs, got.Weeks[1].Output), "1 1 105 1 3 400"},
		{"models", show(got.Models), "/large 2 of 2: 500, /small 1 of 1: 5"},
		{"agents", show(got.Agents), "b/Rocket 1 of 1: 400, a/Rocket 1 of 1: 105, / 0 of 1: 0, c/Quiet 0 of 1: 0"},
		{"epics", show(got.Epics), "/ 1 of 2: 400, e/Import 1 of 2: 105"},
	} {
		if tt.got != tt.want {
			t.Errorf("%s: %s, want %s", tt.what, tt.got, tt.want)
		}
	}
}

func TestUsageInput(t *testing.T) {
	many := func(n int) (out []UsageLine) {
		for i := range n {
			out = append(out, used(fmt.Sprint("model ", i), 1))
		}
		return out
	}
	runs := UsageInput{Session: firstSession}
	for i := range maxUsageRuns + 1 {
		runs.Runs = append(runs.Runs, RunLines{ID: fmt.Sprint(i)})
	}
	for name, in := range map[string]UsageInput{
		"no session":            reportOf("", "r"),
		"a session in the open": reportOf("my session", "r"),
		"no model":              reportOf(firstSession, "r", used(" ", 1)),
		"a long model":          reportOf(firstSession, "r", used(strings.Repeat("m", maxModelName+1), 1)),
		"less than nothing":     reportOf(firstSession, "r", used("m", -1)),
		"more than anybody has": reportOf(firstSession, "r", used("m", maxTokens+1)),
		"too many models":       reportOf(firstSession, "r", many(maxUsageModels+1)...),
		"too many runs":         runs,
		"one run twice":         {Session: firstSession, Runs: []RunLines{{ID: "r"}, {ID: "r"}}},
	} {
		if _, err := in.clean(); codeOf(err) != "invalid" {
			t.Errorf("%s: %v", name, err)
		}
	}
	got, err := UsageInput{Session: firstSession, Runs: []RunLines{
		{"b", []UsageLine{helped(used("a", 1)), used(" z\n1 ", maxTokens), {Model: "nothing"}, used("a", 1)}}, {ID: "a"}}}.clean()
	if err != nil || len(got) != 2 || got[0].ID != "a" || len(got[1].Lines) != 3 || got[1].Lines[1].Model != "z 1" || !got[1].Lines[2].Helper {
		t.Errorf("clean: %+v, %v", got, err)
	}
}

func TestSaveUsage(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		now := time.Now()
		e.clock = func() time.Time { return now }
		bot, other := e.agent(e.owner, "Bot"), e.agent(e.owner, "Other")
		is := e.issue("Work", IssueInput{})
		run := must(e.ClaimIssue(ctx, bot, is.ID, ClaimInput{}))(t).Issue.Run.ID
		usage := func() *RunUsage {
			t.Helper()
			return must(e.Runs(ctx, e.owner, is.ID))(t)[0].Usage
		}
		save := func(a Actor, in UsageInput, saved int) {
			t.Helper()
			got := must(e.SaveUsage(ctx, a, in))(t)
			if want := len(in.Runs) - saved; got.Saved != saved || len(got.Refused) != want {
				t.Errorf("saved is %+v, want %d and %d refused", got, saved, want)
			}
		}
		total := func(when string, want int64) {
			t.Helper()
			if u := usage(); u == nil || u.Output != want || u.Total != u.Input+u.CacheWrite+want {
				t.Errorf("%s: the run used %+v, want the output %d", when, u, want)
			}
		}
		if usage() != nil {
			t.Error("a run is said to have used something before anybody told")
		}
		save(bot, reportOf(firstSession, run), 1)
		save(bot, reportOf(firstSession, run, UsageLine{Model: "m"}), 1)
		if usage() != nil {
			t.Error("nothing was told, and the run shows it as nothing used")
		}

		events := e.count(`SELECT COUNT(*) FROM events`)
		live := e.Live.Subscribe(e.owner.UserID, 0)
		defer e.Live.Unsubscribe(live)
		told := func(when string, want int) {
			t.Helper()
			n := 0
			for ; len(live.C) > 0; n++ {
				if m := <-live.C; m.Kind != "issue.usage" || m.IssueID != is.ID {
					t.Errorf("%s: the message %+v", when, m)
				}
			}
			if n != want {
				t.Errorf("%s: %d messages, want %d", when, n, want)
			}
		}
		save(bot, reportOf(firstSession, run, used("m", 100)), 1)
		told("a report", 1)
		total("first", 100)
		save(bot, reportOf(firstSession, run, used("m", 250)), 1)
		save(bot, reportOf(firstSession, run, used("m", 250)), 1)
		total("a later report, twice", 250)
		save(bot, reportOf(firstSession, run, used("m", 100)), 1)
		total("one that was late", 250)
		told("three reports, one with news", 1)
		// Each number for itself.
		save(bot, reportOf(firstSession, run, UsageLine{Model: "m", Tokens: Tokens{Input: 11, Output: 1}}), 1)
		if u := usage(); u.Tokens != (Tokens{11, 20, 3000, 250}) {
			t.Errorf("the larger ones of two reports are %+v", u.Tokens)
		}
		save(bot, reportOf(secondSession, run, used("m", 50), helped(used("s", 5000)), used("l", 200)), 1)
		total("a second session", 5500)
		if u := usage(); len(u.Lines) != 3 || u.Lines[0].Model != "m" || u.Lines[1].Model != "l" || !u.Lines[2].Helper || u.Shared != 1 {
			t.Errorf("the lines are %+v", u)
		}
		if n := e.count(`SELECT COUNT(*) FROM events`); n != events {
			t.Errorf("that made %d entries in the history", n-events)
		}

		// Nobody else can say something about the run, and nobody learns why.
		readOnly := bot
		readOnly.Scopes = []string{ScopeRead}
		for _, a := range []Actor{e.owner, e.key(e.owner, "", nil), readOnly} {
			e.refused(skip(e.SaveUsage(ctx, a, reportOf(firstSession, run, used("m", 9000)))), "forbidden")
		}
		elsewhere := bot
		elsewhere.Limited, elsewhere.Projects = true, []string{store.NewID()}
		for name, a := range map[string]Actor{"another agent": other, "another key of the agent": e.key(e.owner, bot.UserID, nil), "a key that no longer reaches the project": elsewhere} {
			got := must(e.SaveUsage(ctx, a, UsageInput{Session: firstSession, Runs: []RunLines{{run, []UsageLine{used("m", 9000)}}, {"no such run", nil}}}))(t)
			if got.Saved != 0 || !slices.Equal(got.Refused, []string{run, "no such run"}) {
				t.Errorf("%s: %+v", name, got)
			}
		}
		total("after reports of others", 5500)

		// A stopped agent works no more, and can still say what it used.
		e.stop(is.Issue, e.owner)
		save(bot, reportOf(secondSession, run, used("l", 300)), 1)
		must(e.PauseAgent(ctx, e.owner, bot.UserID))(t)
		paused := bot
		paused.paused = true
		save(paused, reportOf(secondSession, run, used("l", 400)), 1)
		total("stopped", 5700)
		now = now.AddDate(0, 0, usageDays-1)
		save(bot, reportOf(secondSession, run, used("l", 500)), 1)
		now = now.AddDate(0, 0, 2)
		save(bot, reportOf(secondSession, run, used("l", 600)), 0)
		total("after 31 days", 5800)
	})
}

// A run keeps what it has when there is no room for more.
func TestUsageHasLimits(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		bot := e.agent(e.owner, "Bot")
		run := must(e.ClaimIssue(ctx, bot, e.issue("Work", IssueInput{}).ID, ClaimInput{}))(t).Issue.Run.ID
		saved := func(in UsageInput) int {
			t.Helper()
			return must(e.SaveUsage(ctx, bot, in))(t).Saved
		}
		for i := range maxUsageSessions {
			e.sql(`INSERT INTO run_usage (run_id, session, model, helper, output, updated_at) VALUES (?, ?, 'm', ?, 1, 1)`, run, fmt.Sprintf("%064x", i), false)
		}
		if saved(reportOf(firstSession, run, used("m", 1))) != 0 || saved(reportOf(fmt.Sprintf("%064x", 5), run, used("m", 1))) != 1 {
			t.Error("the number of sessions has no limit, or not the right one")
		}
		var lines []UsageLine
		for i := range maxUsageModels {
			lines = append(lines, used(fmt.Sprint("model ", i), 1))
		}
		if saved(reportOf(fmt.Sprintf("%064x", 5), run, lines...)) != 0 || saved(reportOf(fmt.Sprintf("%064x", 5), run, lines[1:]...)) != 1 {
			t.Error("the number of models has no limit, or not the right one")
		}
	})
}

// An answer names the run of the caller, and only that.
func TestOwnRuns(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		bot, other := e.agent(e.owner, "Bot"), e.agent(e.owner, "Other")
		name := must(e.Sign(ctx, bot, Client{Name: "codex-mcp-client"}))(t)
		name = must(e.Sign(ctx, name, Client{Name: "opencode"}))(t)
		if name.UserID == bot.UserID {
			t.Fatal("the second program has no name")
		}
		is := e.issue("Work", IssueInput{})
		first := must(e.ClaimIssue(ctx, bot, is.ID, ClaimInput{}))(t).Issue.Run.ID
		check := func(when string, a Actor, want string) {
			t.Helper()
			got := "none"
			if r, ok := must(e.OwnRuns(ctx, a, []string{is.ID, "none"}))(t)[is.ID]; ok {
				got = fmt.Sprint(r.ID == first, " ", r.Ended)
			}
			if got != want {
				t.Errorf("%s: %s, want %s", when, got, want)
			}
		}
		check("at work", bot, "true false")
		check("a person", e.owner, "none")
		check("another agent", other, "none")
		check("another name with the same key", name, "none")
		check("another key", e.key(e.owner, bot.UserID, nil), "none")
		must(e.UpdateIssue(ctx, bot, is.ID, IssueInput{AssigneeID: ptr("")}))(t)
		check("given back", bot, "true true")
		must(e.ClaimIssue(ctx, other, is.ID, ClaimInput{}))(t)
		check("somebody else goes on", bot, "none")
		check("the one who goes on", other, "false false")
	})
}

func TestUsageOfProjects(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		bot := e.agent(e.owner, "Bot")
		secret := e.project("Secret", "SEC")
		must(e.UpdateProject(ctx, e.owner, secret.ID, ProjectInput{Visibility: ptr("private")}))(t)
		must(e.SetProjectMember(ctx, e.owner, secret.ID, bot.UserID, "member"))(t)
		viewer := e.join("Vera", "viewer")
		// work is a run on an issue, with some output or without numbers.
		work := func(project, title string, in IssueInput, output int64) IssueDetail {
			t.Helper()
			in.Title = &title
			is := must(e.CreateIssue(ctx, e.owner, project, in))(t)
			run := must(e.ClaimIssue(ctx, bot, is.ID, ClaimInput{}))(t).Issue.Run.ID
			if output > 0 {
				must(e.SaveUsage(ctx, bot, reportOf(firstSession, run, used("m", output), helped(used("m", 1)))))(t)
			}
			return is
		}
		epic := e.issue("Import", IssueInput{TypeID: ptr(e.p.kind("Epic"))})
		story := work(e.p.ID, "Below the epic", IssueInput{ParentID: &epic.ID}, 100)
		work(e.p.ID, "Two below", IssueInput{ParentID: &story.ID, TypeID: ptr(e.p.kind("Subtask"))}, 200)
		work(e.p.ID, "Alone", IssueInput{}, 50)
		work(e.p.ID, "Nobody told", IssueInput{ParentID: &epic.ID}, 0)
		gone := work(e.p.ID, "In the trash", IssueInput{}, 5000)
		e.ok(e.DeleteIssue(ctx, e.owner, gone.ID, false))
		old := work(e.p.ID, "Long ago", IssueInput{}, 6000)
		e.sql(`UPDATE agent_runs SET started_at = ? WHERE issue_id = ?`, time.Now().AddDate(0, 0, -7*flowWeeks).UnixMilli(), old.ID)
		work(secret.ID, "Hidden", IssueInput{}, 1000)

		show := func(all []UsageShare) string {
			var out []string
			for _, x := range all {
				out = append(out, fmt.Sprintf("%s %d of %d: %d", x.Name, x.Reported, x.Runs, x.Output))
			}
			return strings.Join(out, ", ")
		}
		r := must(e.ProjectUsage(ctx, viewer, e.p.ID))(t)
		if len(r.Weeks) != flowWeeks || r.Weeks[flowWeeks-1].Output != 353 || r.Weeks[flowWeeks-1].Runs != 4 || r.Projects != nil {
			t.Errorf("the report is %+v", r)
		}
		if got := show(r.Models) + "; " + show(r.Agents) + "; " + show(r.Epics); got != "m 3 of 3: 353; Bot · Olga Owner 3 of 4: 353; Import 2 of 3: 302,  1 of 1: 51" {
			t.Errorf("the parts are %s", got)
		}
		for name, tt := range map[string]struct {
			a    Actor
			want string
		}{
			"the owner":                           {e.owner, "Secret 1 of 1: 1001, Nova 3 of 4: 353"},
			"somebody who cannot see one project": {viewer, "Nova 3 of 4: 353"},
			"a key for one project":               {e.key(e.owner, "", nil, secret.ID), "Secret 1 of 1: 1001"},
		} {
			got := must(e.WorkspaceUsage(ctx, tt.a, e.ws.ID))(t)
			if show(got.Projects) != tt.want || got.Epics != nil {
				t.Errorf("%s: %s, want %s", name, show(got.Projects), tt.want)
			}
		}
		e.refused(skip(e.ProjectUsage(ctx, viewer, secret.ID)), "not_found")
		e.refused(skip(e.WorkspaceUsage(ctx, e.person("Nobody"), e.ws.ID)), "not_found")
		// The session went through all of them.
		if u := must(e.Runs(ctx, viewer, story.ID))(t)[0].Usage; u == nil || u.Shared != 6 {
			t.Errorf("the run used %+v", u)
		}
	})
}
