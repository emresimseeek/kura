package mcp

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/emresimseeek/kura/internal/service"
)

func TestReportThroughTools(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		ctx := t.Context()
		status := func(name string) *string { id := must(statusID(w.p.Project, name))(t); return &id }
		must(w.UpdateStatus(ctx, w.owner, *status("In Review"), service.StatusInput{WaitsForPerson: ptr(true)}))(t)
		must(w.UpdateIssue(ctx, w.owner, "NOVA-1", service.IssueInput{StatusID: status("Done")}))(t)
		must(w.UpdateIssue(ctx, w.owner, "NOVA-2", service.IssueInput{StatusID: status("In Review")}))(t)
		must(w.CreateIssue(ctx, w.owner, w.p.ID, service.IssueInput{Title: ptr("Three")}))(t)
		c := connect(t, w.Service, w.owner, service.APIKeyInput{Scopes: []string{"read"}})
		get := func(args map[string]any) (out report) {
			t.Helper()
			text, ok := c.call("list_activity", args)
			var parts []struct{ Text string }
			if !ok || json.Unmarshal([]byte(text), &parts) != nil || json.Unmarshal([]byte(parts[0].Text), &out) != nil || len(out.Projects) != 1 {
				t.Fatalf("%v: %s", args, text)
			}
			return out
		}
		// The same as people see, whether a day or a time is given.
		since := at(must(w.DayStart(ctx, w.owner, must(w.Today(ctx, w.owner))(t)))(t) - 24*60*60*1000)
		for _, from := range []string{since, since[:10]} {
			ms := must(new(call{s: w.Service, a: w.owner}).sinceWhen(ctx, from))(t)
			want := must(w.Report(ctx, w.owner, w.ws, service.ReportQuery{Since: ms}))(t).Projects[0]
			got := get(map[string]any{"since": from})
			p := got.Projects[0]
			if p.Project != "NOVA Nova" || p.Counts != want.Counts || got.Cut != "" || len(p.Groups) != 3 ||
				p.Groups["finished"][0].Key != want.Groups.Finished[0].Key || p.Groups["review"][0].Key != "NOVA-2" || p.Groups["new"][0].Title != "Three" ||
				p.Groups["finished"][0].By != "Olga" || p.Groups["finished"][0].Comment.Text != "A comment" {
				t.Errorf("since %s: %+v, want %+v", from, got, want)
			}
		}
		// What asks for something has its place first.
		if got := get(map[string]any{"since": since, "project": "NOVA", "limit": 1}); len(got.Projects[0].Groups) != 1 || got.Projects[0].Groups["review"] == nil ||
			!strings.HasPrefix(got.Cut, "1 of 3 tasks") {
			t.Errorf("one task: %+v", got)
		}
		for _, args := range []map[string]any{{"since": "yesterday"}, {"since": since, "page_id": w.args["page_id"]}} {
			if text, ok := c.call("list_activity", args); ok || !strings.Contains(text, "invalid: ") {
				t.Errorf("%v: %s", args, text)
			}
		}
	})
}

// Whose words the last comment has, also without an account.
func TestLastCommentBy(t *testing.T) {
	people := map[string]string{"u": "Olga"}
	for want, m := range map[string]service.ReportComment{
		"Olga":                {AuthorID: ptr("u")},
		"Stranger (imported)": {Imported: ptr("Stranger")},
		"":                    {},
	} {
		if got := reportView(people, nil, service.ReportItem{Comment: &m}).Comment.By; got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

func TestDoing(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		bot := must(w.CreateAgent(t.Context(), w.owner, w.ws, "Bot"))(t)
		c := connect(t, w.Service, w.owner, service.APIKeyInput{UserID: bot.User.ID, Scopes: []string{"read", "write"}})
		use := func(name string, args map[string]any, good bool, want string) {
			t.Helper()
			args["task_id"] = "NOVA-1"
			if text, ok := c.call(name, args); ok != good || !strings.Contains(strings.ReplaceAll(text, `\"`, `"`), want) {
				t.Errorf("%s says %s, want %s", name, text, want)
			}
		}
		line := func(want string) {
			t.Helper()
			if run := must(w.Issue(t.Context(), w.owner, "NOVA-1"))(t).Run; run == nil || run.Line != want {
				t.Errorf("the run is %+v, want %q", run, want)
			}
		}
		use("update_task", map[string]any{"doing": "Reading"}, false, "Claim it first")
		// In the call that takes the task the run begins with it.
		use("update_task", map[string]any{"status": "In Progress", "doing": "Reading"}, true, `"status":"In Progress"`)
		line("Reading")
		use("update_task", map[string]any{"doing": "Writing"}, true, `{"doing":"Writing","key":"NOVA-1"}`)
		line("Writing")
		use("update_task", map[string]any{"doing": ""}, true, `"doing":""`)
		line("")
		use("update_task", map[string]any{"status": "Done", "doing": "Nothing"}, true, `"next":"doing was not kept: `)
	})
}
