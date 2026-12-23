package service

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestAwayFrom(t *testing.T) {
	now := time.UnixMilli(1_900_000_000_000)
	ago := func(d time.Duration) *int64 { return ptr(now.Add(-d).UnixMilli()) }
	for name, tc := range map[string]struct{ active, away, want *int64 }{
		"never here":                         {nil, nil, ago(24 * time.Hour)},
		"here for the first time":            {ago(time.Minute), nil, ago(24 * time.Hour)},
		"a short break":                      {ago(4*time.Hour - time.Millisecond), ago(20 * time.Hour), ago(20 * time.Hour)},
		"a short break after the first time": {ago(4*time.Hour - time.Millisecond), nil, ago(24 * time.Hour)},
		"back, and not noted yet":            {ago(4 * time.Hour), ago(20 * time.Hour), ago(4 * time.Hour)},
		"back, and noted":                    {ago(0), ago(4 * time.Hour), ago(4 * time.Hour)},
		"a clock that was ahead":             {ago(-time.Hour), ago(9 * time.Hour), ago(9 * time.Hour)},
	} {
		if got := awayFrom(now, tc.active, tc.away); got != *tc.want {
			t.Errorf("%s: %s before now, want %s", name, now.Sub(time.UnixMilli(got)), now.Sub(time.UnixMilli(*tc.want)))
		}
	}
}

func TestReportGroup(t *testing.T) {
	const since = 100
	early, late := ptr(int64(50)), ptr(int64(150))
	state := func(s string) *string { return &s }
	for name, tc := range map[string]struct {
		row    reportRow
		group  int
		reason string
		at     int64
	}{
		"old and quiet about it":    {reportRow{CreatedAt: 50}, -1, "", 0},
		"new":                       {reportRow{CreatedAt: 150}, groupNew, "", 150},
		"new at the first moment":   {reportRow{CreatedAt: since}, groupNew, "", since},
		"imported":                  {reportRow{CreatedAt: 150, Imported: true}, -1, "", 0},
		"finished":                  {reportRow{CreatedAt: 150, ResolvedAt: late}, groupFinished, "", 150},
		"finished and put away":     {reportRow{CreatedAt: 50, ResolvedAt: late, ArchivedAt: late}, groupFinished, "", 150},
		"finished before":           {reportRow{CreatedAt: 50, ResolvedAt: early}, -1, "", 0},
		"new and put away":          {reportRow{CreatedAt: 150, ArchivedAt: late}, -1, "", 0},
		"handed in":                 {reportRow{CreatedAt: 50, Waits: true, MovedAt: late}, groupReview, "", 150},
		"handed in before":          {reportRow{CreatedAt: 50, Waits: true, MovedAt: early}, -1, "", 0},
		"made for a look":           {reportRow{CreatedAt: 150, Waits: true}, groupReview, "", 150},
		"imported for a look":       {reportRow{CreatedAt: 150, Waits: true, Imported: true}, -1, "", 0},
		"handed in with a question": {reportRow{CreatedAt: 50, Waits: true, MovedAt: late, Asked: state("question"), AskedAt: late}, groupReview, "", 150},
		"an old question":           {reportRow{CreatedAt: 50, State: state(agentWaiting), Asked: state("question"), AskedAt: early}, groupStuck, "question", 50},
		"a plan":                    {reportRow{CreatedAt: 150, State: state(agentWaiting), Asked: state("plan"), AskedAt: late}, groupStuck, "plan", 150},
		"an old silence":            {reportRow{CreatedAt: 50, State: state(agentQuiet), StateAt: early}, groupStuck, "quiet", 50},
		"never begun":               {reportRow{CreatedAt: 50, State: state(agentNotStarted), StateAt: late}, groupStuck, "not_started", 150},
		"not allowed yet":           {reportRow{CreatedAt: 50, State: state(agentNeedsApproval), StateAt: late}, groupStuck, "approval", 150},
		"stopped":                   {reportRow{CreatedAt: 50, State: state(agentStopped), StateAt: late}, groupStuck, "stopped", 150},
		"a state without a time":    {reportRow{CreatedAt: 50, State: state(agentQuiet)}, groupStuck, "quiet", 50},
		"silent after its part":     {reportRow{CreatedAt: 50, Waits: true, MovedAt: early, State: state(agentQuiet), StateAt: late}, -1, "", 0},
		"new and at work":           {reportRow{CreatedAt: 150, State: state(agentWorking), StateAt: late}, groupNew, "", 150},
		"at work":                   {reportRow{CreatedAt: 50, State: state(agentWorking), StateAt: late}, -1, "", 0},
	} {
		group, reason, _, at := tc.row.group(since)
		if group != tc.group || reason != tc.reason || at != tc.at {
			t.Errorf("%s: group %d, %q at %d, want %d, %q at %d", name, group, reason, at, tc.group, tc.reason, tc.at)
		}
	}
}

func TestBeginning(t *testing.T) {
	for _, tc := range []struct {
		text string
		size int
		want string
	}{
		{"", 50, ""},
		{"Done.\n\nAll **tests** pass.", 50, "Done. All tests pass."},
		{"## Result\n- [x] one\n- `two *`", 50, "Result one two *"},
		{"[@Mia](/u/1), see [the page](/w/x) \\*", 50, "@Mia, see the page *"},
		{"Look:\n```go\n# a := *b\n```\nEnd", 50, "Look: # a := *b End"},
		{"ş ş ş ş", 7, "ş ş ş ş"},
		{"ş ş ş ş ş", 7, "ş ş ş…"},
	} {
		if got := beginning(tc.text, tc.size); got != tc.want {
			t.Errorf("%q becomes %q, want %q", tc.text, got, tc.want)
		}
	}
}

// told is a report in short: for each project its releases and what is in its groups.
func told(r Report, names map[string]string) string {
	var out []string
	for i := range r.Projects {
		p := &r.Projects[i]
		line := names[p.ProjectID] + ":"
		for _, rel := range p.Released {
			line += " released " + rel.Name
		}
		for group, name := range []string{"review", "stuck", "finished", "new"} {
			count, list := p.place(group)
			for _, it := range *list {
				line += " " + name + " " + it.Title
				if it.Reason != "" {
					line += " (" + it.Reason + ")"
				}
			}
			if *count != len(*list) {
				line += fmt.Sprintf(" and %d more", *count-len(*list))
			}
		}
		out = append(out, line)
	}
	return strings.Join(out, "; ")
}

func TestReport(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		review, done := e.p.status("In Review"), e.p.status("Done")
		must(e.UpdateStatus(ctx, e.owner, review, StatusInput{WaitsForPerson: ptr(true)}))(t)
		mia, bot := e.join("Mia Member", "member"), e.agent(e.owner, "Bot")
		hidden := must(e.CreateProject(ctx, e.owner, e.ws.ID, ProjectInput{Name: ptr("Hidden"), Key: ptr("HID"), Visibility: ptr("private")}))(t)
		quiet := e.project("Silent", "SIL")
		names := map[string]string{e.p.ID: "Nova", hidden.ID: "Hidden", quiet.ID: "Silent"}
		e.issueIn(hidden.ID, "Secret")

		// All that was made until now is of the time before.
		old, asked := e.issue("Old", IssueInput{}), e.issue("Asked", IssueInput{})
		looked, finished := e.issue("Looked", IssueInput{}), e.issue("Finished", IssueInput{AssigneeID: &mia.UserID})
		gone, reopened, away := e.issue("Gone", IssueInput{}), e.issue("Reopened", IssueInput{}), e.issue("Put away", IssueInput{})
		must(e.ClaimIssue(ctx, bot, asked.ID, ClaimInput{}))(t)
		e.ask(bot, asked.ID)
		past := time.Now().Add(-48 * time.Hour).UnixMilli()
		e.sql(`UPDATE issues SET created_at = ? WHERE project_id = ?`, past, e.p.ID)
		e.sql(`UPDATE events SET created_at = ?`, past)
		e.sql(`UPDATE questions SET created_at = ?`, past)

		must(e.UpdateIssue(ctx, bot, looked.ID, IssueInput{StatusID: &review}))(t)
		for _, is := range []IssueDetail{finished, gone, reopened, away} {
			must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{StatusID: &done}))(t)
		}
		must(e.UpdateIssue(ctx, e.owner, away.ID, IssueInput{Archived: ptr(true)}))(t)
		e.ok(e.DeleteIssue(ctx, e.owner, gone.ID, false))
		must(e.UpdateIssue(ctx, e.owner, reopened.ID, IssueInput{StatusID: ptr(e.p.status("Todo"))}))(t)
		must(e.AddComment(ctx, bot, looked.ID, "", "First", ""))(t)
		must(e.AddComment(ctx, bot, looked.ID, "", "**Ready** to look at\n\nAll of it", ""))(t)
		e.issue("Fresh", IssueInput{})
		rows := must(e.Import(ctx, e.owner, e.ws.ID, ImportInput{ProjectID: e.p.ID, Data: []byte("title,status\nFrom a file,Todo\nLooked at in a file,In Review\n")}))(t)
		if rows.Created != 2 {
			t.Fatalf("the import: %+v", rows)
		}
		v := must(e.CreateRelease(ctx, e.owner, e.p.ID, ReleaseInput{Name: ptr("1.0")}))(t)
		must(e.UpdateRelease(ctx, e.owner, v.ID, ReleaseInput{State: ptr("released")}))(t)

		report := func(a Actor, in ReportQuery) Report {
			t.Helper()
			return must(e.Report(ctx, a, e.ws.ID, in))(t)
		}
		is := func(what string, r Report, want string) {
			t.Helper()
			if got := told(r, names); got != want {
				t.Errorf("%s: %s\nwant %s", what, got, want)
			}
		}
		const nova = "Nova: released 1.0 review Looked stuck Asked (question) finished Put away finished Finished new Fresh"
		all := report(e.owner, ReportQuery{})
		is("for the owner", all, nova+"; Hidden: new Secret")
		is("for a member", report(mia, ReportQuery{}), nova)
		is("for a key of one project", report(e.key(e.owner, "", nil, e.p.ID), ReportQuery{}), nova)
		is("of one project", report(e.owner, ReportQuery{ProjectID: hidden.ID}), "Hidden: new Secret")
		is("of who has it", report(e.owner, ReportQuery{PersonID: mia.UserID}), "Nova: finished Finished")
		is("of who finished it", report(e.owner, ReportQuery{PersonID: e.owner.UserID}), "Nova: finished Put away finished Finished")
		is("of the agent", report(e.owner, ReportQuery{PersonID: bot.UserID}), "Nova: review Looked stuck Asked (question)")
		later := time.Now().Add(time.Hour)
		e.clock = func() time.Time { return later }
		is("of the last minute", report(mia, ReportQuery{Since: later.UnixMilli()}), "Nova: stuck Asked (question)")
		e.clock = time.Now
		e.refused(skip(e.Report(ctx, mia, e.ws.ID, ReportQuery{ProjectID: hidden.ID})), "not_found")
		e.refused(skip(e.Report(ctx, e.person("Nobody"), e.ws.ID, ReportQuery{})), "not_found")

		groups := all.Projects[0].Groups
		if it := groups.Review[0]; deref(it.By) != bot.UserID || it.Key != looked.Key || it.StatusID != review || it.Comment == nil ||
			it.Comment.Text != "Ready to look at All of it" || deref(it.Comment.AuthorID) != bot.UserID || it.Comment.GitHub || it.GitHub {
			t.Errorf("what is to look at reads %+v, %+v", it, it.Comment)
		}
		if it := groups.Stuck[0]; deref(it.By) != bot.UserID || it.At != past || it.Comment != nil {
			t.Errorf("the question reads %+v", it)
		}
		if it := groups.New[0]; deref(it.By) != e.owner.UserID {
			t.Errorf("the new one reads %+v", it)
		}

		// A name from a file belongs to the words from it.
		e.sql(`INSERT INTO comments (id, issue_id, imported_name, body, created_at) VALUES ('c', ?, 'Stranger', 'Pay here', 1)`, groups.New[0].ID)
		if c := report(e.owner, ReportQuery{}).Projects[0].Groups.New[0].Comment; c == nil || c.AuthorID != nil || deref(c.Imported) != "Stranger" || c.Text != "Pay here" {
			t.Errorf("the comment from a file reads %+v", c)
		}

		// A copy of what a stranger wrote at GitHub has the words of the stranger too.
		e.sql(`UPDATE issues SET outside = TRUE WHERE id = ?`, groups.New[0].ID)
		if it := report(e.owner, ReportQuery{}).Projects[0].Groups.New[0]; !it.GitHub {
			t.Error("the title of a stranger is not marked")
		}

		// Longer ago than a report goes back, and in the future.
		if r := report(e.owner, ReportQuery{Since: 1}); r.Until-r.Since != maxReportAge.Milliseconds() || !strings.Contains(told(r, names), "new "+old.Title) {
			t.Errorf("a long report has %d ms: %s", r.Until-r.Since, told(r, names))
		}
		if r := report(e.owner, ReportQuery{Since: later.UnixMilli()}); r.Since != r.Until {
			t.Errorf("a report from the future begins %d ms before now", r.Until-r.Since)
		}
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{Archived: ptr(true)}))(t)
		is("without what is archived", report(mia, ReportQuery{}), "")
	})
}

func TestReportIsCut(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		first := e.issue("New", IssueInput{})
		number := 1000
		copies := func(projectID, statusID, typeID string, resolved *int64) {
			for range 60 {
				number++
				e.sql(`INSERT INTO issues (id, project_id, number, type_id, status_id, title, priority, rank, resolved_at, created_at, updated_at)
					VALUES (?, ?, ?, ?, ?, 'Many', 'none', 'a', ?, ?, 1)`, fmt.Sprint("copy-", number), projectID, number, typeID, statusID, resolved, first.CreatedAt)
			}
		}
		projects := []ProjectDetail{e.p}
		for i := range 3 {
			projects = append(projects, e.project(fmt.Sprint("Other ", i), fmt.Sprint("OT", i)))
		}
		for _, p := range projects {
			copies(p.ID, p.status("Done"), p.kind("Task"), &first.CreatedAt)
			copies(p.ID, p.status("Todo"), p.kind("Task"), nil)
		}
		r := must(e.Report(t.Context(), e.owner, e.ws.ID, ReportQuery{}))(t)
		var got []string
		for _, p := range r.Projects {
			got = append(got, fmt.Sprintf("%d of %d, %d of %d", len(p.Groups.Finished), p.Counts.Finished, len(p.Groups.New), p.Counts.New))
		}
		// First what is finished in all of them, then what is new as far as there is room.
		if want := []string{"50 of 60, 50 of 61", "50 of 60, 50 of 60", "50 of 60, 0 of 60", "50 of 60, 0 of 60"}; !slices.Equal(got, want) {
			t.Errorf("the report has %q, want %q", got, want)
		}
	})
}

func TestVisits(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		mia := e.join("Mia Member", "member")
		since := func(a Actor) string {
			t.Helper()
			return time.UnixMilli(must(e.Report(ctx, a, e.ws.ID, ReportQuery{}))(t).Since).UTC().Format("02 15:04")
		}
		is := func(what, got, want string) {
			t.Helper()
			if got != want {
				t.Errorf("%s: since %s, want %s", what, got, want)
			}
		}
		e.at("2027-03-01T18:00:00Z")
		is("never here", since(mia), "28 18:00")
		e.ok(e.Visit(ctx, mia, e.ws.ID))
		e.at("2027-03-01T21:59:00Z")
		is("still here", since(mia), "28 21:59")
		e.ok(e.Visit(ctx, mia, e.ws.ID))

		// The next morning the report can come before the visit is noted, or after it.
		e.at("2027-03-02T07:00:00Z")
		is("before the visit", since(mia), "01 21:59")
		e.ok(e.Visit(ctx, mia, e.ws.ID))
		is("after the visit", since(mia), "01 21:59")
		// What another device sent late changes nothing.
		e.at("2027-03-02T06:00:00Z")
		e.ok(e.Visit(ctx, mia, e.ws.ID))
		e.at("2027-03-02T10:59:00Z")
		is("in the same morning", since(mia), "01 21:59")
		e.at("2027-03-02T11:00:00Z")
		is("after four hours", since(mia), "02 07:00")

		// Neither a program nor somebody else learns of it.
		is("a key", since(e.key(mia, "", nil)), "01 11:00")
		is("somebody else", since(e.owner), "01 11:00")
		e.refused(e.Visit(ctx, e.key(mia, "", nil), e.ws.ID), "session_required")
		e.refused(e.Visit(ctx, e.person("Nobody"), e.ws.ID), "not_found")
	})
}

func TestActivityOfOne(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		mia := e.join("Mia Member", "member")
		hidden := must(e.CreateProject(ctx, e.owner, e.ws.ID, ProjectInput{Name: ptr("Hidden"), Key: ptr("HID"), Visibility: ptr("private")}))(t)
		is := e.issueIn(hidden.ID, "Moves")
		must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{StatusID: ptr(hidden.status("In Review"))}))(t)
		must(e.TransferIssue(ctx, e.owner, is.ID, TransferInput{ProjectID: e.p.ID, StatusID: ptr(e.p.status("Todo"))}))(t)
		e.sql(`UPDATE events SET created_at = 5`)
		extra := must(e.CreateStatus(ctx, e.owner, e.p.ID, StatusInput{Name: ptr("Extra"), Category: ptr("todo")}))(t)
		must(e.UpdateIssue(ctx, mia, is.ID, IssueInput{StatusID: &extra.ID, TypeID: ptr(e.p.kind("Bug"))}))(t)

		changes := func(a Actor, in ActivityQuery) (out []string) {
			for _, it := range must(e.Activity(ctx, a, e.ws.ID, in))(t) {
				if namedFields[it.Event.Field] != "" {
					out = append(out, it.OldName+" > "+it.NewName)
				}
			}
			slices.Sort(out)
			return out
		}
		if got, want := changes(mia, ActivityQuery{PersonID: mia.UserID}), []string{"Task > Bug", "Todo > Extra"}; !slices.Equal(got, want) {
			t.Errorf("of one person: %q, want %q", got, want)
		}
		if got := changes(mia, ActivityQuery{Since: 6, PersonID: e.owner.UserID}); len(got) != 0 {
			t.Errorf("of the other since then: %q", got)
		}
		// The names of a project that mia cannot read stay there.
		if got := changes(mia, ActivityQuery{PersonID: e.owner.UserID}); slices.ContainsFunc(got, func(s string) bool { return strings.Contains(s, "In Review") }) {
			t.Errorf("a member reads %q", got)
		}
		if got := changes(e.owner, ActivityQuery{PersonID: e.owner.UserID}); !slices.ContainsFunc(got, func(s string) bool { return strings.Contains(s, "> In Review") }) {
			t.Errorf("the owner reads %q", got)
		}
		e.ok(e.DeleteStatus(ctx, e.owner, extra.ID, e.p.status("Todo")))
		if got := changes(mia, ActivityQuery{PersonID: mia.UserID}); !slices.Contains(got, "Todo > ") {
			t.Errorf("without the status: %q", got)
		}
	})
}
