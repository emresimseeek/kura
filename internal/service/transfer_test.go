package service

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/emresimseeek/kura/internal/github/githubtest"
	"github.com/emresimseeek/kura/internal/store/storetest"
)

// TestImportCredits covers whose name the work in an imported file gets.
func TestImportCredits(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		vic, mia := e.join("Vic Victim", "admin"), e.join("Mia Member", "member")
		is := must(e.CreateIssue(ctx, vic, e.p.ID, IssueInput{Title: ptr("Of Vic")}))(t)
		must(e.AddComment(ctx, vic, is.ID, "", "I agree to pay", ""))(t)
		must(e.AddComment(ctx, mia, is.ID, "", "Of Mia", ""))(t)
		must(e.AddTime(ctx, vic, is.ID, TimeInput{Seconds: ptr(int64(3600))}))(t)
		must(e.AddIssueURL(ctx, vic, is.ID, IssueURLInput{URL: "https://example.com"}))(t)
		must(e.LinkIssue(ctx, vic, is.ID, "blocks", e.issue("Other", IssueInput{}).ID))(t)
		page := must(e.CreatePage(ctx, vic, e.space(e.p.ID), NewPageInput{Title: "Page", Body: ptr("One")}))(t)
		must(e.UpdatePage(ctx, vic, page.ID, PageInput{Body: ptr("Two"), Note: ptr("Second")}))(t)

		const mark = "Vic Victim"
		// rows counts the work in a project that belongs to somebody, or has a name.
		rows := func(projectID, column, value string) map[string]int {
			issues, pages := ` WHERE issue_id IN (SELECT id FROM issues WHERE project_id = ?) AND `,
				`(SELECT pg.id FROM pages pg JOIN spaces sp ON sp.id = pg.space_id WHERE sp.project_id = ?) AND `
			out := map[string]int{}
			for name, x := range map[string]struct{ from, person string }{
				"issues":    {"issues WHERE project_id = ? AND ", "reporter_id"},
				"comments":  {"comments" + issues, "author_id"},
				"time":      {"time_entries" + issues, "user_id"},
				"revisions": {"page_revisions WHERE page_id IN " + pages, "author_id"},
				"links":     {"issue_links WHERE source_id IN (SELECT id FROM issues WHERE project_id = ?) AND ", "created_by"},
				"urls":      {"issue_urls" + issues, "created_by"},
				"pages":     {"pages WHERE id IN " + pages, "updated_by"},
			} {
				c := column
				if c == "person" {
					c = x.person
				} else if name == "links" || name == "urls" || name == "pages" {
					continue // These keep no name.
				}
				if n := e.count(`SELECT COUNT(*) FROM `+x.from+c+` = ?`, projectID, value); n > 0 {
					out[name] = n
				}
			}
			return out
		}
		equal := func(what string, got, want map[string]int) {
			t.Helper()
			if len(got) != len(want) {
				t.Errorf("%s: %v, want %v", what, got, want)
			}
			for k, n := range want {
				if got[k] != n {
					t.Errorf("%s: %v, want %v", what, got, want)
					return
				}
			}
		}
		everything := map[string]int{"issues": 1, "comments": 1, "time": 1, "revisions": 2, "links": 1, "urls": 1, "pages": 1}
		named := map[string]int{"issues": 1, "comments": 1, "time": 1, "revisions": 2}
		none := map[string]int{}
		equal("the original", rows(e.p.ID, "person", vic.UserID), everything)

		file := []byte(e.export(e.p.ID))
		imported := func(a Actor, key string) ImportResult {
			t.Helper()
			return must(e.Import(ctx, a, e.ws.ID, ImportInput{Data: file, Key: key}))(t)
		}
		// Neither a member nor a key can put words into somebody's mouth, not even
		// the key of a manager.
		for key, a := range map[string]Actor{"SESS": mia, "MKEY": e.key(mia, "", nil), "OKEY": e.key(e.owner, "", nil), "AGENT": e.agent(e.owner, "Bot")} {
			res := imported(a, key)
			equal(key+" credited", rows(res.ProjectID, "person", vic.UserID), none)
			equal(key+" named", rows(res.ProjectID, "imported_name", mark), named)
			if len(res.Failed) != 1 {
				t.Errorf("%s: %+v", key, res.Failed)
			}
			if own := rows(res.ProjectID, "person", mia.UserID)["comments"]; (own == 1) != (a.UserID == mia.UserID) {
				t.Errorf("%s: %d comments of Mia", key, own)
			}
		}

		// What people and agents get to see says so.
		res := imported(mia, "SHOWN")
		shown := must(e.Issue(ctx, vic, "SHOWN-1"))(t)
		if shown.ReporterID != nil || deref(shown.ImportedName) != mark {
			t.Errorf("reporter: %v %v", shown.ReporterID, shown.ImportedName)
		}
		if c := must(e.Comments(ctx, vic, shown.ID, ""))(t)[0]; c.AuthorID != nil || deref(c.Imported) != mark {
			t.Errorf("comment: %+v", c)
		}
		if x := must(e.TimeEntries(ctx, vic, shown.ID))(t)[0]; x.UserID != nil || deref(x.Imported) != mark {
			t.Errorf("time: %+v", x)
		}
		copied := must(e.Pages(ctx, vic, e.space(res.ProjectID), false))(t)[0]
		if p := must(e.Page(ctx, vic, copied.ID))(t); p.UpdatedBy != nil || deref(p.Imported) != mark {
			t.Errorf("page: %+v", p)
		}
		if r := must(e.PageRevisions(ctx, vic, copied.ID))(t)[0]; r.AuthorID != nil || deref(r.Imported) != mark {
			t.Errorf("revision: %+v", r)
		}
		if h := must(e.History(ctx, vic, shown.ID, "", "", 50))(t); len(h) != 1 || deref(h[0].ActorID) != mia.UserID || h[0].Via != "import" {
			t.Errorf("history: %+v", h)
		}

		// Whoever manages the workspace moves everything, and names that were text
		// stay text.
		all := imported(e.owner, "FULL")
		equal("a manager credits", rows(all.ProjectID, "person", vic.UserID), everything)
		if len(all.Failed) != 0 || e.count(`SELECT COUNT(*) FROM comments WHERE imported_name IS NOT NULL AND issue_id IN (SELECT id FROM issues WHERE project_id = ?)`, all.ProjectID) != 0 {
			t.Errorf("a manager: %+v", all.Failed)
		}
		file = []byte(e.export(res.ProjectID))
		again := imported(e.owner, "AGAIN")
		equal("a second import", rows(again.ProjectID, "imported_name", mark), named)
		equal("a second import credits", rows(again.ProjectID, "person", vic.UserID), none)

		// A deleted comment with replies keeps no name.
		first := must(e.Comments(ctx, e.owner, shown.ID, ""))(t)[0]
		must(e.AddComment(ctx, mia, shown.ID, "", "A reply", first.ID))(t)
		e.ok(e.DeleteComment(ctx, e.owner, first.ID))
		if c := must(e.Comments(ctx, vic, shown.ID, ""))(t)[0]; c.Imported != nil || c.Body != "" {
			t.Errorf("a deleted comment: %+v", c)
		}
	})
}

// TestImportedWorkMoves covers the way around the rule for credits: importing
// where one manages, and moving the project to where one does not.
func TestImportedWorkMoves(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		eve, vic := e.join("Eve", "member"), e.join("Vic Victim", "member")
		own := must(e.CreateWorkspace(ctx, eve, WorkspaceInput{Name: ptr("Of Eve")}))(t)
		e.sql(`INSERT INTO workspace_members (workspace_id, user_id, role, joined_at) VALUES (?, ?, 'viewer', 1)`, own.ID, vic.UserID)
		is := e.issue("Pay", IssueInput{})
		must(e.AddComment(ctx, vic, is.ID, "", "I agree to pay", ""))(t)
		file := []byte(e.export(e.p.ID))
		move := func(a Actor, id, to string) error {
			return skip(e.MoveProject(ctx, a, id, MoveProjectInput{WorkspaceID: to}))
		}
		project := func(key string) ProjectDetail {
			t.Helper()
			return must(e.CreateProject(ctx, eve, own.ID, ProjectInput{Name: ptr("Of Eve " + key), Key: &key}))(t)
		}
		space := func(where string, args ...any) string {
			t.Helper()
			var id string
			e.ok(e.DB.Q().Get(ctx, &id, `SELECT id FROM spaces WHERE `+where, args...))
			return id
		}

		// Work that people did there moves as before, and so does what only Eve did.
		plain := project("PLAIN")
		theirs := must(e.CreateIssue(ctx, eve, plain.ID, IssueInput{Title: ptr("Real")}))(t)
		e.sql(`INSERT INTO comments (id, issue_id, author_id, body, created_at) VALUES ('real', ?, ?, 'Really mine', 1)`, theirs.ID, vic.UserID)
		e.ok(move(eve, plain.ID, e.ws.ID))
		if c := must(e.Comments(ctx, vic, theirs.ID, ""))(t); len(c) != 1 || deref(c[0].AuthorID) != vic.UserID {
			t.Errorf("a real comment: %+v", c)
		}

		forged := must(e.Import(ctx, eve, own.ID, ImportInput{Data: file, Key: "FORGED"}))(t)
		e.refused(move(eve, forged.ProjectID, e.ws.ID), "imported_work")
		// Somebody who manages both can.
		max := e.join("Max", "admin")
		e.sql(`INSERT INTO workspace_members (workspace_id, user_id, role, joined_at) VALUES (?, ?, 'admin', 1)`, own.ID, max.UserID)

		// Neither an issue nor a page takes it to an innocent project, not even by
		// way of the shared wiki or a third workspace.
		var id string
		e.ok(e.DB.Q().Get(ctx, &id, `SELECT id FROM issues WHERE project_id = ?`, forged.ProjectID))
		byIssue, byPage := project("ISSUE"), project("PAGE")
		must(e.TransferIssue(ctx, eve, id, TransferInput{ProjectID: byIssue.ID}))(t)
		e.refused(move(eve, byIssue.ID, e.ws.ID), "imported_work")
		page := must(e.CreatePage(ctx, eve, space(`project_id = ?`, forged.ProjectID), NewPageInput{Title: "Page"}))(t)
		for _, to := range []string{space(`workspace_id = ? AND project_id IS NULL`, own.ID), space(`project_id = ?`, byPage.ID)} {
			must(e.MovePage(ctx, eve, page.ID, MovePageInput{SpaceID: &to}))(t)
		}
		e.refused(move(eve, byPage.ID, e.ws.ID), "imported_work")
		third := must(e.CreateWorkspace(ctx, eve, WorkspaceInput{Name: ptr("Third")}))(t)
		e.ok(move(eve, forged.ProjectID, third.ID))
		e.refused(move(eve, forged.ProjectID, e.ws.ID), "imported_work")

		e.ok(move(max, byIssue.ID, e.ws.ID))
	})
}

// TestImportAgentWork covers what an export carries about the work of agents.
func TestImportAgentWork(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		is, other := e.issue("One", IssueInput{}), e.issue("Two", IssueInput{})
		answer := must(e.AddComment(ctx, e.owner, is.ID, "", "Blue", ""))(t)
		e.sql(`UPDATE projects SET agent_quiet_minutes = 120, agent_take_back = TRUE, agent_text = 'Run the checks',
			parent_done = 'finish', archive_after_days = 30, sprints_auto = TRUE, sprints_auto_by = ? WHERE id = ?`, e.owner.UserID, e.p.ID)
		e.sql(`UPDATE issue_types SET plan_first_at = 4 WHERE id = ?`, is.TypeID)
		e.sql(`UPDATE statuses SET waits_for_person = TRUE WHERE id = ?`, e.p.status("In Review"))
		by := &e.owner.UserID
		q := e.DB.Q()
		e.ok(insertHandover(ctx, q, Handover{ID: "h", IssueID: is.ID, AuthorID: by, Done: "Half, see " + other.Key, Location: "branch x", CreatedAt: 5}))
		options := toJSON([]string{"Red", "Blue"})
		e.ok(insertQuestion(ctx, q, Question{ID: "q1", IssueID: &is.ID, Kind: kindQuestion, AskedBy: by, Body: "Which color?", OptionsRaw: options, State: "answered",
			Answer: ptr("Blue"), AnsweredBy: by, CommentID: &answer.ID, Holds: true, CreatedAt: 5, ClosedAt: ptr(int64(6))}))
		e.ok(insertQuestion(ctx, q, Question{ID: "q2", IssueID: &is.ID, Kind: kindQuestion, AskedBy: by, Body: "And now?", OptionsRaw: options, State: "open", Holds: true, CreatedAt: 7}))
		// An approved plan has no answer in words.
		e.ok(insertQuestion(ctx, q, Question{ID: "q3", IssueID: &is.ID, Kind: kindPlan, AskedBy: by, Body: "First this, then that", OptionsRaw: "[]", State: "answered",
			Answer: ptr(""), Approved: ptr(true), AnsweredBy: by, Holds: true, CreatedAt: 8, ClosedAt: ptr(int64(9))}))
		file := []byte(e.export(e.p.ID))

		res := must(e.Import(ctx, e.owner, e.ws.ID, ImportInput{Data: file, Key: "COPY"}))(t)
		p := must(e.Project(ctx, e.owner, res.ProjectID))(t)
		if p.AgentQuietMinutes != 120 || !p.AgentTakeBack || p.AgentText != "Run the checks" || len(res.Failed) != 0 {
			t.Errorf("project: %+v %+v", p.Project, res.Failed)
		}
		if p.ParentDone != parentFinish || p.ArchiveAfterDays != 30 || !p.SprintsAuto || deref(p.SprintsAutoBy) != e.owner.UserID {
			t.Errorf("what the project does by itself: %+v", p.Project)
		}
		for _, st := range p.Statuses {
			if st.WaitsForPerson != (st.Name == "In Review") {
				t.Errorf("status %s: %v", st.Name, st.WaitsForPerson)
			}
		}
		wrong := bytes.ReplaceAll(file, []byte(`"waits_for_person":false`), []byte(`"waits_for_person":true`))
		e.refused(skip(e.Import(ctx, e.owner, e.ws.ID, ImportInput{Data: wrong, Key: "WRONG"})), "invalid")
		copied := must(e.Issue(ctx, e.owner, "COPY-1"))(t)
		var notes []Handover
		e.ok(q.Select(ctx, &notes, `SELECT `+handoverColumns+` FROM handovers WHERE issue_id = ?`, copied.ID))
		if len(notes) != 1 || notes[0].Done != "Half, see COPY-2" || notes[0].Location != "branch x" || deref(notes[0].AuthorID) != *by || notes[0].CreatedAt != 5 {
			t.Errorf("handover notes: %+v", notes)
		}
		asked := must(selectQuestions(ctx, q, `WHERE issue_id = ? ORDER BY id`, copied.ID))(t)
		if len(asked) != 3 {
			t.Fatalf("questions: %+v", asked)
		}
		if x := asked[2]; x.Kind != kindPlan || x.State != "answered" || x.Approved == nil || !*x.Approved || deref(x.AnsweredBy) != *by || x.Body != "First this, then that" {
			t.Errorf("the approved plan: %+v", x)
		}
		if e.count(`SELECT COUNT(*) FROM issue_types WHERE project_id = ? AND id = ? AND plan_first_at IS NOT NULL`, p.ID, copied.TypeID) != 1 {
			t.Error("the type does not ask for a plan in the copy")
		}
		if x := asked[0]; x.State != "answered" || deref(x.Answer) != "Blue" || len(x.Options) != 2 || deref(x.AnsweredBy) != *by ||
			e.count(`SELECT COUNT(*) FROM comments WHERE id = ? AND issue_id = ?`, x.CommentID, copied.ID) != 1 {
			t.Errorf("the answered question: %+v", x)
		}
		// Nobody waits for the answer in the copy.
		if x := asked[1]; x.State != "closed" || x.Answer != nil || x.ClosedAt == nil {
			t.Errorf("the open question: %+v", x)
		}

		// Agents follow the text, so no key writes it.
		res = must(e.Import(ctx, e.agent(e.owner, "Bot"), e.ws.ID, ImportInput{Data: file, Key: "BOT"}))(t)
		if e.count(`SELECT COUNT(*) FROM projects WHERE id = ? AND agent_text = '' AND agent_quiet_minutes = 120`, res.ProjectID) != 1 {
			t.Error("a key wrote the text for agents")
		}
		// And no key approves a plan, whoever the file says did.
		plans := must(selectQuestions(ctx, q, `WHERE kind = 'plan' AND issue_id IN (SELECT id FROM issues WHERE project_id = ?)`, res.ProjectID))(t)
		if len(plans) != 1 || plans[0].State != "closed" || plans[0].Approved != nil || plans[0].AnsweredName != nil || plans[0].Body == "" ||
			!slices.ContainsFunc(res.Failed, func(f ImportFailure) bool { return strings.Contains(f.Detail, "approved plans were closed") }) {
			t.Errorf("a key brought the plan %+v, failed %+v", plans, res.Failed)
		}
	})
}

// Files from before 1.3 have the switch for dates as an empty standard of every type.
func TestSwitchedDates(t *testing.T) {
	both := []string{"start_date", "due_date"}
	standard := func(kind, body string, from *int64, fields ...string) dumpStandard {
		return dumpStandard{kind, Standard{Body: body, Fields: fields, AsksFrom: from}}
	}
	early, late := ptr(int64(5)), ptr(int64(7))
	for _, tc := range []struct {
		name      string
		dates, on string
		standards []dumpStandard
		want      *int64
	}{
		{"the switch", "", "on", []dumpStandard{standard("task", "", early, both...), standard("bug", "", late, "due_date", "start_date")}, late},
		{"with an empty one for subtasks", "", "on", []dumpStandard{standard("task", "", early, both...), standard("bug", "", early, both...), standard("part", "", early)}, early},
		{"a type without", "", "on", []dumpStandard{standard("task", "", early, both...)}, nil},
		{"a text", "", "on", []dumpStandard{standard("task", "", early, both...), standard("bug", "## Cause", early, both...)}, nil},
		{"another field", "", "on", []dumpStandard{standard("task", "", early, both...), standard("bug", "", early, "start_date", "priority")}, nil},
		{"for old issues too", "", "on", []dumpStandard{standard("task", "", nil, both...), standard("bug", "", nil, both...)}, nil},
		{"standards are off", "", "off", []dumpStandard{standard("task", "", early, both...), standard("bug", "", early, both...)}, nil},
		{"a newer file", "inherit", "on", []dumpStandard{standard("task", "", early, both...), standard("bug", "", early, both...)}, nil},
	} {
		d := dump{Standards: tc.standards, Types: []IssueType{{ID: "task", Level: "standard"}, {ID: "bug", Level: "standard"}, {ID: "part", Level: "subtask"}}}
		d.Project.Dates, d.Project.Standards = tc.dates, tc.on
		if got := d.switchedDates(); !same(got, tc.want) {
			t.Errorf("%s: %s, want %s", tc.name, toJSON(got), toJSON(tc.want))
		}
	}
}

// A project from 1.2 that asked for dates asks for nothing but dates afterwards.
func TestImportSwitchedDates(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		var file map[string]any
		e.ok(json.Unmarshal([]byte(e.export(e.p.ID)), &file))
		project := file["project"].(map[string]any)
		delete(project, "dates")
		delete(project, "dates_since")
		project["standards"] = "on"
		var standards []map[string]any
		for _, kind := range e.p.Types {
			if kind.Level != "subtask" {
				standards = append(standards, map[string]any{"type_id": kind.ID, "body": "", "sections": []any{}, "fields": []string{"start_date", "due_date"}, "asks_from": 5})
			}
		}
		file["standards"] = standards
		for _, shared := range []bool{false, true} {
			e.standards(shared)
			res := must(e.Import(ctx, e.owner, e.ws.ID, ImportInput{Data: []byte(toJSON(file)), Key: map[bool]string{false: "ONE", true: "TWO"}[shared]}))(t)
			p := must(e.Project(ctx, e.owner, res.ProjectID))(t)
			if p.Dates != "on" || toJSON(p.DatesFrom) != "5" || p.StandardsEnabled || !slices.Equal(p.RequiredFields[p.kind("Task")], dateFields) {
				t.Errorf("standards of the workspace %t: %s", shared, toJSON(p.Project))
			}
			for _, st := range must(e.ProjectStandards(ctx, e.owner, p.ID))(t) {
				if deref(st.Source) == "project" {
					t.Errorf("standards of the workspace %t: an empty standard hides the text", shared)
				}
			}
		}
	})
}

// An export says where a release is public, and nothing about how Kura gets there. An
// import connects nothing.
func TestExportWithGitHub(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake, app, repo := newLife()
		r := e.follow(fake, app, repo, fake.Now(), "off")
		r.look()
		repo.Release(githubtest.Release{Tag: "v1.1.0-rc.1", Prerelease: true})
		repo.Release(githubtest.Release{Tag: "v1.2.0", Draft: true})
		r.look()
		must(e.CreateRelease(ctx, e.owner, e.p.ID, ReleaseInput{Name: ptr("Planned here")}))(t)

		file := e.export(e.p.ID)
		var d dump
		e.ok(json.Unmarshal([]byte(file), &d))
		public := map[string]string{}
		for _, one := range d.Releases {
			if g := one.GitHub; g != nil {
				public[one.Name] = fmt.Sprint(g.Tag, " ", g.Prerelease, " ", strings.HasPrefix(g.URL, "https://github.com/nova-works/rocket/"), " ", g.PublishedAt != nil)
			}
		}
		if len(public) != 1 || public["v1.1.0-rc.1"] != "v1.1.0-rc.1 true true true" {
			t.Errorf("public are %v", public)
		}
		var sealed string
		e.ok(e.DB.Q().Get(ctx, &sealed, `SELECT secret FROM git_accounts`))
		for _, secret := range []string{sealed, app.Secret(), r.id, r.link, "git_accounts", "external_id"} {
			if strings.Contains(file, secret) {
				t.Errorf("the export has %q", secret)
			}
		}

		res := must(e.Import(ctx, e.owner, e.ws.ID, ImportInput{Data: []byte(file), Key: "COPY"}))(t)
		if n := e.count(`SELECT COUNT(*) FROM project_repos WHERE project_id = ?`, res.ProjectID); n != 0 {
			t.Errorf("the copy has %d repositories", n)
		}
		for _, one := range must(e.Releases(ctx, e.owner, res.ProjectID))(t) {
			if one.Git != nil || one.NotesFrom != "own" {
				t.Errorf("the copy of %s follows GitHub: %s", one.Name, toJSON(one))
			}
		}
	})
}

// Whose words an issue has, and where its work goes on, is still so in the copy.
func TestImportKeepsWhatHoldsBack(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx, fake := t.Context(), e.withGitHub()
		repo, app := fake.NewRepo("nova-works/rocket", false), fake.NewApp("nova-works")
		_, _, link := e.connected(app, app.Install(repo), repo)
		theirs, copied, own := e.issue("Theirs", IssueInput{}), e.issue("Copied", IssueInput{}), e.issue("Own", IssueInput{})
		e.known(link, gitIssue{Number: 7, IssueID: &theirs.ID, Outside: true})
		e.sql(`UPDATE issues SET outside = TRUE WHERE id = ?`, copied.ID)
		first, second, third := e.issue("First", IssueInput{}), e.issue("Second", IssueInput{}), e.issue("Third", IssueInput{})
		must(e.CloseDuplicate(ctx, e.owner, first.ID, "duplicates", second.ID))(t)
		must(e.CloseDuplicate(ctx, e.owner, second.ID, "duplicates", third.ID))(t)

		must(e.Import(ctx, e.owner, e.ws.ID, ImportInput{Data: []byte(e.export(e.p.ID)), Key: "COPY"}))(t)
		bot := e.agent(e.owner, "Bot")
		in := func(is IssueDetail) string { return strings.Replace(is.Key, e.p.Key, "COPY", 1) }
		for _, is := range []IssueDetail{theirs, copied} {
			e.refused(skip(e.ClaimIssue(ctx, bot, in(is), ClaimInput{})), "approval_needed")
		}
		must(e.ClaimIssue(ctx, bot, in(own), ClaimInput{}))(t)
		if e.count(`SELECT COUNT(*) FROM git_issues`) != 1 {
			t.Error("the copy is connected to GitHub")
		}
		e.refused(skip(e.CloseDuplicate(ctx, e.owner, in(third), "duplicates", in(first))), "duplicate_circle")
	})
}

// TestImportIssueTemplates covers that a template of a file points only at things of the file.
func TestImportIssueTemplates(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		gus := e.join("Gus Gone", "member")
		label := must(e.CreateLabel(ctx, e.owner, e.ws.ID, LabelInput{Name: ptr("ops")}))(t)
		who := must(e.CreateField(ctx, e.owner, e.p.ID, FieldInput{Name: ptr("Owner"), Type: ptr("user")}))(t)
		top := e.issue("Ship it", IssueInput{Description: ptr("As in " + e.p.Key + "-1 by [@Olga](/u/" + e.owner.UserID + ")"), Priority: ptr("high"), Estimate: ptr(2.0),
			AssigneeID: &e.owner.UserID, LabelIDs: &[]string{label.ID}, Fields: map[string]any{who.ID: e.owner.UserID}})
		first := e.issue("Tag it", IssueInput{ParentID: &top.ID, AssigneeID: &gus.UserID})
		e.issue("Look at it", IssueInput{ParentID: &first.ID, TypeID: ptr(e.p.kind("Subtask"))})
		must(e.SaveIssueTemplate(ctx, e.owner, top.ID, "Release"))(t)
		small := must(e.SaveIssueTemplate(ctx, e.owner, e.issue("Small", IssueInput{}).ID, "Small"))(t)
		must(e.UpdateIssueTemplate(ctx, e.owner, small.ID, IssueTemplateInput{IsDefault: ptr(true)}))(t)
		must(e.UpdateIssue(ctx, e.owner, top.ID, IssueInput{LabelIDs: &[]string{}}))(t)
		e.ok(e.RemoveMember(ctx, e.owner, e.ws.ID, gus.UserID))
		file := e.export(e.p.ID)
		// Somewhere else no label is there yet.
		e.ok(e.DeleteLabel(ctx, e.owner, label.ID))

		res := must(e.Import(ctx, e.owner, e.ws.ID, ImportInput{Data: []byte(file), Key: "COPY"}))(t)
		p := must(e.Project(ctx, e.owner, res.ProjectID))(t)
		templates := must(e.IssueTemplates(ctx, e.owner, p.ID))(t)
		if templateNames(templates) != "Release, Small" || templates[0].IsDefault || !templates[1].IsDefault {
			t.Fatalf("the templates are %+v", templates)
		}
		labels := must(e.Labels(ctx, e.owner, e.ws.ID))(t)
		i := slices.IndexFunc(labels, func(l Label) bool { return l.Name == "ops" })
		x := templates[0]
		if i < 0 || !slices.Equal(x.LabelIDs, []string{labels[i].ID}) || x.TypeID != p.kind("Task") || deref(x.AssigneeID) != e.owner.UserID || x.Priority != "high" || x.Estimate == nil || *x.Estimate != 2 ||
			x.Description != "As in COPY-1 by [@Olga](/u/"+e.owner.UserID+")" || x.Fields[p.Fields[0].ID] != e.owner.UserID || !slices.Equal(x.SubIssues, []string{"Tag it", "Look at it"}) ||
			toJSON(x.LeftOut) != `[{"field":"assignee","name":"Gus Gone"}]` {
			t.Errorf("the template is %+v", x)
		}
		made := must(e.CreateIssueFrom(ctx, e.owner, p.ID, NewIssueInput{Template: "Release"}))(t)
		if len(made.SubIssues) != 2 || deref(e.load(made.SubIssues[1].ID).ParentID) != made.SubIssues[0].ID {
			t.Errorf("made %+v", made.SubIssues)
		}

		// A key chooses no default, and says so.
		res = must(e.Import(ctx, e.key(e.owner, "", nil), e.ws.ID, ImportInput{Data: []byte(file), Key: "KEY"}))(t)
		if e.count(`SELECT COUNT(*) FROM issue_templates WHERE project_id = ?`, res.ProjectID) != 2 || e.count(`SELECT COUNT(*) FROM issue_templates WHERE project_id = ? AND is_default`, res.ProjectID) != 0 ||
			!slices.ContainsFunc(res.Failed, func(f ImportFailure) bool { return strings.Contains(f.Detail, "default issue template") }) {
			t.Errorf("a key: %+v", res.Failed)
		}

		var d dump
		e.ok(json.Unmarshal([]byte(file), &d))
		changed := func(key string, change func(d *dump)) error {
			var other dump
			e.ok(json.Unmarshal([]byte(file), &other))
			change(&other)
			_, err := e.Import(ctx, e.owner, e.ws.ID, ImportInput{Data: []byte(toJSON(other)), Key: key})
			return err
		}
		// IDs that are not in the file say nothing, also when they are those of something here.
		e.ok(changed("FORGED", func(d *dump) {
			d.People = nil
			is := &d.IssueTemplates[0].Issue
			is.Type.ID, is.Labels[0].ID, is.Description = e.p.kind("Epic")+"x", labels[i].ID, "![Shot](/api/v1/files/1)"
		}))
		forged := must(e.IssueTemplates(ctx, e.owner, must(e.Issue(ctx, e.owner, "FORGED-1"))(t).ProjectID))(t)[0]
		if forged.AssigneeID != nil || len(forged.LabelIDs)+len(forged.Fields) != 0 || forged.Description != "Shot" ||
			toJSON(forged.LeftOut) != `[{"field":"type","name":"Task"},{"field":"assignee","name":"Olga Owner"},{"field":"label","name":"ops"},{"field":"field","name":"Owner"},{"field":"assignee","name":"Gus Gone"}]` {
			t.Errorf("a forged one is %+v", forged)
		}
		for name, change := range map[string]func(d *dump){
			"a circle":              func(d *dump) { d.IssueTemplates[0].SubIssues[0].Above = 1 },
			"a default with issues": func(d *dump) { d.IssueTemplates[0].IsDefault, d.IssueTemplates[1].IsDefault = true, false },
			"two defaults":          func(d *dump) { d.IssueTemplates[0].IsDefault, d.IssueTemplates[0].SubIssues = true, nil },
			"no level":              func(d *dump) { d.IssueTemplates[1].Issue.Type.Level = "" },
			"twice the same name":   func(d *dump) { d.IssueTemplates[1].Name = "RELEASE" },
			"too much text":         func(d *dump) { d.IssueTemplates[0].Issue.Description = strings.Repeat("x", maxTemplateText) },
			"too many":              func(d *dump) { d.IssueTemplates = make([]dumpIssueTmpl, maxTemplates+1) },
		} {
			if err := changed("BAD", change); err == nil {
				t.Errorf("a file with %s is taken", name)
			} else {
				e.refused(err, "invalid")
			}
		}
	})
}

// TestExportPageStates covers what a file says about pages that people confirmed or replaced.
func TestExportPageStates(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		space := e.space(e.p.ID)
		page := func(space, title, state string) string {
			return must(e.CreatePage(ctx, e.owner, space, NewPageInput{Title: title, Body: &title, State: &state}))(t).ID
		}
		old, next, last := page(space, "Old", "published"), page(space, "Next", "published"), page(space, "Last", "published")
		away := page(e.space(e.project("Other", "OTH").ID), "Away", "published")
		must(e.ConfirmPage(ctx, e.owner, old, 1))(t)
		must(e.UpdatePage(ctx, e.owner, old, PageInput{Body: ptr("Changed"), ReplacedBy: &next}))(t)
		must(e.UpdatePage(ctx, e.owner, last, PageInput{ReplacedBy: &away}))(t)

		read := func(file string) map[string]dumpPage {
			var d dump
			e.ok(json.Unmarshal([]byte(file), &d))
			out := map[string]dumpPage{}
			for _, p := range d.Pages {
				out[p.Title] = p
			}
			return out
		}
		file := e.export(e.p.ID)
		pages := read(file)
		if c := pages["Old"].Confirmed; c == nil || deref(c.By) != e.owner.UserID || c.Revision != 1 || !c.Changed || deref(pages["Old"].ReplacedBy) != next {
			t.Errorf("the replaced page is %+v, %+v", pages["Old"], c)
		}
		// The other wiki is not in the file.
		if strings.Contains(file, away) || pages["Last"].ReplacedBy != nil || pages["Next"].Confirmed != nil {
			t.Errorf("the others are %+v", pages)
		}

		res := must(e.Import(ctx, e.owner, e.ws.ID, ImportInput{Data: []byte(file), Key: "COPY"}))(t)
		for _, p := range must(e.Pages(ctx, e.owner, e.space(res.ProjectID), false))(t) {
			if p.Confirmed != nil {
				t.Errorf("%s is confirmed, but nobody did that here", p.Title)
			}
			if r := p.ReplacedBy; (r != nil) != (p.Title == "Old") || r != nil && (*r.Title != "Next" || *r.ID == next) {
				t.Errorf("%s is replaced by %+v", p.Title, r)
			}
		}
		circle := strings.Replace(file, `"replaced_by":null`, `"replaced_by":"`+old+`"`, -1)
		e.refused(skip(e.Import(ctx, e.owner, e.ws.ID, ImportInput{Data: []byte(circle), Key: "BAD"})), "invalid")

		// Who sees no drafts does not learn from the file that there is one.
		must(e.UpdatePage(ctx, e.owner, next, PageInput{State: ptr("draft")}))(t)
		var out strings.Builder
		e.ok(must(e.ExportProject(ctx, e.join("Vic Viewer", "viewer"), e.p.ID, "json"))(t).Write(&out))
		if strings.Contains(out.String(), next) {
			t.Error("a viewer gets the ID of a draft")
		}
	})
}

func TestImportQuestionPassedOnByAgent(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		bot := e.agent(e.owner, "PassBot")
		is := e.issue("Passed question", IssueInput{})
		e.ok(insertQuestion(ctx, e.DB.Q(), Question{
			ID: "q-pass", IssueID: &is.ID, Kind: kindQuestion, AskedBy: &e.owner.UserID,
			Body: "Which path?", OptionsRaw: toJSON([]string{"A", "B"}), State: "open",
			ForPerson: true, PassedOnBy: &bot.UserID, Holds: true, CreatedAt: 10,
		}))
		file := []byte(e.export(e.p.ID))

		// Import into a separate database where PassBot does not exist.
		db2 := storetest.Empty(t, e.DB.Dialect)
		e.ok(db2.Migrate(ctx))
		s2 := newService(t, db2)
		e2 := &env{Service: s2, t: t}
		e2.owner = e2.person("Other Owner")
		e2.ws = must(s2.CreateWorkspace(ctx, e2.owner, WorkspaceInput{Name: ptr("Other WS")}))(t)
		res := must(s2.Import(ctx, e2.owner, e2.ws.ID, ImportInput{Data: file, Key: "IMP"}))(t)
		for _, fl := range res.Failed {
			if strings.Contains(fl.Detail, "PassBot") {
				t.Fatalf("unexpected failure for passed-on agent: %+v", res.Failed)
			}
		}
		copied := must(s2.Issue(ctx, e2.owner, "IMP-1"))(t)
		asked := must(selectQuestions(ctx, db2.Q(), `WHERE issue_id = ?`, copied.ID))(t)
		if len(asked) != 1 {
			t.Fatalf("expected 1 question, got %+v", asked)
		}
		if !asked[0].ForPerson || asked[0].PassedOnBy != nil {
			t.Fatalf("expected for_person=true and passed_on_by=nil on import into another DB, got %+v", asked[0])
		}
	})
}

func TestImportOpenQuestionWithoutOptions(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		nora := e.join("Nora", "member")
		is := e.issue("Open question", IssueInput{})
		// Named receiver missing in target workspace.
		e.ok(insertQuestion(ctx, e.DB.Q(), Question{
			ID: "q-open-to", IssueID: &is.ID, Kind: kindQuestion, AskedBy: &e.owner.UserID,
			Body: "Anything missing?", OptionsRaw: "[]", State: "open",
			ForPerson: true, ToUserID: &nora.UserID, Holds: true, CreatedAt: 10,
		}))
		// Receiver deleted before export (to_user_id is null).
		e.ok(insertQuestion(ctx, e.DB.Q(), Question{
			ID: "q-open-deleted", IssueID: &is.ID, Kind: kindQuestion, AskedBy: &e.owner.UserID,
			Body: "Anything else?", OptionsRaw: "[]", State: "answered",
			Answer: ptr("Nothing"), AnsweredName: ptr("Gone"), ForPerson: true, Holds: false, CreatedAt: 11, ClosedAt: ptr(int64(12)),
		}))
		file := []byte(e.export(e.p.ID))

		db2 := storetest.Empty(t, e.DB.Dialect)
		e.ok(db2.Migrate(ctx))
		s2 := newService(t, db2)
		e2 := &env{Service: s2, t: t}
		e2.owner = e2.person("Other Owner")
		e2.ws = must(s2.CreateWorkspace(ctx, e2.owner, WorkspaceInput{Name: ptr("Other WS")}))(t)
		res := must(s2.Import(ctx, e2.owner, e2.ws.ID, ImportInput{Data: file, Key: "IMP"}))(t)
		for _, fl := range res.Failed {
			if !strings.Contains(fl.Detail, "was not found among the people with access, so only the name was kept") {
				t.Fatalf("unexpected import failure: %+v", res.Failed)
			}
		}
		copied := must(s2.Issue(ctx, e2.owner, "IMP-1"))(t)
		asked := must(selectQuestions(ctx, db2.Q(), `WHERE issue_id = ? ORDER BY created_at`, copied.ID))(t)
		if len(asked) != 2 {
			t.Fatalf("expected 2 questions, got %+v", asked)
		}
		for _, q := range asked {
			if q.Options == nil || len(q.Options) != 0 || q.OptionsRaw != "[]" {
				t.Errorf("question %q options = %#v raw=%q, want []", q.Body, q.Options, q.OptionsRaw)
			}
		}
		if asked[0].ToUserID != nil || !asked[0].ForPerson {
			t.Errorf("expected to_user_id=nil and for_person=true, got %+v", asked[0])
		}
	})
}

func TestExportImportQuestionReceivers(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		bob := e.join("Bob", "member")
		is := e.issue("Multi receiver export", IssueInput{})
		e.ok(insertQuestion(ctx, e.DB.Q(), Question{
			ID: "q-multi-exp", IssueID: &is.ID, Kind: kindQuestion, AskedBy: &e.owner.UserID,
			Body: "Agree?", OptionsRaw: "[]", State: "answered", Answer: ptr("Yes"),
			AnsweredBy: &bob.UserID, ForPerson: true, ToUserID: &bob.UserID, WaitFor: waitForOne,
			Holds: false, CreatedAt: 10, ClosedAt: ptr(int64(12)),
		}))
		e.ok(insertQuestionReceiver(ctx, e.DB.Q(), QuestionReceiver{
			QuestionID: "q-multi-exp", UserID: &bob.UserID, Position: 0,
			SeenAt: ptr(int64(11)), SeenBy: &bob.UserID, Answer: ptr("Yes"),
			AnsweredBy: &bob.UserID, AnsweredAt: ptr(int64(12)),
		}))
		e.ok(insertQuestionReceiver(ctx, e.DB.Q(), QuestionReceiver{
			QuestionID: "q-multi-exp", UserID: nil, Position: 1,
			SeenAt: ptr(int64(11)),
		}))
		file := []byte(e.export(e.p.ID))

		db2 := storetest.Empty(t, e.DB.Dialect)
		e.ok(db2.Migrate(ctx))
		s2 := newService(t, db2)
		e2 := &env{Service: s2, t: t}
		e2.owner = e2.person("Other Owner")
		e2.ws = must(s2.CreateWorkspace(ctx, e2.owner, WorkspaceInput{Name: ptr("Other WS")}))(t)
		bob2 := e2.join("Bob", "member")
		_ = bob2
		must(s2.Import(ctx, e2.owner, e2.ws.ID, ImportInput{Data: file, Key: "MRX"}))(t)
		copied := must(s2.Issue(ctx, e2.owner, "MRX-1"))(t)
		asked := must(selectQuestions(ctx, db2.Q(), `WHERE issue_id = ?`, copied.ID))(t)
		if len(asked) != 1 || asked[0].WaitFor != waitForOne || len(asked[0].Receivers) != 2 {
			t.Fatalf("imported question = %+v, want wait_for=one and 2 receivers", asked)
		}
		if deref(asked[0].Receivers[0].Answer) != "Yes" || asked[0].Receivers[0].AnsweredAt == nil || asked[0].Receivers[1].UserID != nil {
			t.Fatalf("imported receivers = %+v", asked[0].Receivers)
		}
	})
}
