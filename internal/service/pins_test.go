package service

import (
	"strings"
	"testing"
)

func (e *env) filter(name string, query map[string]string, in FilterInput) SavedFilter {
	e.t.Helper()
	in.Name, in.Query = &name, &query
	return must(e.CreateFilter(e.t.Context(), e.owner, e.ws.ID, in))(e.t)
}

func (e *env) pins(a Actor) string {
	e.t.Helper()
	var names []string
	for _, f := range must(e.PinnedFilters(e.t.Context(), a, e.ws.ID))(e.t) {
		names = append(names, f.Name)
	}
	return strings.Join(names, " ")
}

func TestPinnedFilters(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx, shared := t.Context(), FilterInput{IsShared: ptr(true)}
		atlas := e.project("Atlas", "ATL")
		e.issue("Open", IssueInput{Priority: ptr("high")})
		e.issue("Finished", IssueInput{Priority: ptr("high"), StatusID: ptr(e.p.status("Done"))})
		must(e.CreateIssue(ctx, e.owner, atlas.ID, IssueInput{Title: ptr("Elsewhere"), Priority: ptr("high")}))(t)

		for _, x := range []struct {
			query map[string]string
			in    FilterInput
			want  int
		}{
			{map[string]string{"priority": "high"}, shared, 2},
			{map[string]string{"priority": "high"}, FilterInput{ProjectID: &e.p.ID}, 1},
			{map[string]string{"priority": "high", "project_id": atlas.ID, "view": "list"}, shared, 1},
			{map[string]string{"category": "done"}, shared, 1},
			{map[string]string{"status_id": e.p.status("Done")}, FilterInput{ProjectID: &e.p.ID}, 1},
		} {
			f := e.filter("Counted", x.query, x.in)
			e.ok(e.PinFilter(ctx, e.owner, f.ID, PinInput{}))
			got := must(e.PinnedFilters(ctx, e.owner, e.ws.ID))(t)
			if n := got[0].Count; len(got) != 1 || (n == nil) != (x.want < 0) || (n != nil && *n != x.want) {
				t.Errorf("%v finds %+v, want %d", x.query, got, x.want)
			}
			e.ok(e.UnpinFilter(ctx, e.owner, f.ID))
		}
		badDueID := "pinned-filter-bad-due"
		must(0, e.DB.Q().Exec(ctx, `INSERT INTO saved_filters (id, workspace_id, project_id, owner_id, name, query, is_shared, created_at, updated_at)
			VALUES (?, ?, NULL, ?, ?, ?, ?, ?, ?)`, badDueID, e.ws.ID, e.owner.UserID, "BadDue", `{"due_from":"no day"}`, true, 1, 1))(t)
		e.ok(e.PinFilter(ctx, e.owner, badDueID, PinInput{}))
		if got := must(e.PinnedFilters(ctx, e.owner, e.ws.ID))(t); len(got) != 1 || got[0].ID != badDueID || got[0].Count != nil {
			t.Errorf("bad due_from filter finds %+v, want null count", got)
		}
		e.ok(e.UnpinFilter(ctx, e.owner, badDueID))

		// The order is that of the person, and a pin concerns nobody else.
		a, b, c := e.filter("a", nil, shared), e.filter("b", nil, shared), e.filter("c", nil, FilterInput{ProjectID: &atlas.ID, IsShared: ptr(true)})
		for _, f := range []SavedFilter{a, b, c, a} {
			e.ok(e.PinFilter(ctx, e.owner, f.ID, PinInput{}))
		}
		e.ok(e.PinFilter(ctx, e.owner, c.ID, PinInput{AfterID: ptr("")}))
		e.ok(e.PinFilter(ctx, e.owner, a.ID, PinInput{AfterID: &b.ID}))
		member := e.join("Mia Member", "viewer")
		e.ok(e.PinFilter(ctx, member, b.ID, PinInput{}))
		e.refused(e.PinFilter(ctx, member, a.ID, PinInput{AfterID: &c.ID}), "not_found")
		if mine, theirs := e.pins(e.owner), e.pins(member); mine != "c b a" || theirs != "b" {
			t.Errorf("the owner has %q, the member %q", mine, theirs)
		}

		// What cannot be seen is not listed: another project, private again, archived.
		if got := e.pins(e.key(e.owner, "", nil, atlas.ID)); got != "c" {
			t.Errorf("a limited key sees %q", got)
		}
		must(e.UpdateFilter(ctx, e.owner, b.ID, FilterInput{IsShared: ptr(false)}))(t)
		if got := e.pins(member); got != "" {
			t.Errorf("the member still has %q", got)
		}
		e.refused(e.PinFilter(ctx, member, b.ID, PinInput{}), "not_found")
		must(e.UpdateProject(ctx, e.owner, atlas.ID, ProjectInput{Archived: ptr(true)}))(t)
		if got := e.pins(e.owner); got != "b a" {
			t.Errorf("with an archived project: %q", got)
		}

		for range maxPinned - 2 {
			e.ok(e.PinFilter(ctx, e.owner, e.filter("more", nil, FilterInput{}).ID, PinInput{}))
		}
		e.refused(e.PinFilter(ctx, e.owner, e.filter("one too many", nil, FilterInput{}).ID, PinInput{}), "invalid")
		e.ok(e.PinFilter(ctx, e.owner, a.ID, PinInput{AfterID: ptr("")}))
	})
}

func TestSavedFilterValidationAndRefusals(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		atlas := e.project("Atlas", "ATL")
		secret := e.project("Secret", "SEC")
		must(e.UpdateProject(ctx, e.owner, secret.ID, ProjectInput{Visibility: ptr("private")}))(t)
		secretStatus := must(e.CreateStatus(ctx, e.owner, secret.ID, StatusInput{Name: ptr("HiddenStep"), Category: ptr("todo")}))(t)

		mia := e.join("Mia Member", "member")
		viewer := e.join("Vera Viewer", "viewer")
		limited := e.join("Leo Limited", "member", e.p.ID)

		arch := must(e.CreateLabel(ctx, e.owner, e.ws.ID, LabelInput{Name: ptr("architecture")}))(t)
		bug := must(e.CreateLabel(ctx, e.owner, e.ws.ID, LabelInput{Name: ptr("Bug")}))(t)
		sp := must(e.CreateSprint(ctx, e.owner, e.p.ID, SprintInput{Name: ptr("Alpha"), StartDate: ptr("2026-02-01"), EndDate: ptr("2026-02-14")}))(t)
		rel := must(e.CreateRelease(ctx, e.owner, e.p.ID, ReleaseInput{Name: ptr("v1.0")}))(t)
		atlasSp := must(e.CreateSprint(ctx, e.owner, atlas.ID, SprintInput{Name: ptr("Beta"), StartDate: ptr("2026-02-01"), EndDate: ptr("2026-02-14")}))(t)
		atlasRel := must(e.CreateRelease(ctx, e.owner, atlas.ID, ReleaseInput{Name: ptr("v2.0")}))(t)
		secretSp := must(e.CreateSprint(ctx, e.owner, secret.ID, SprintInput{Name: ptr("HiddenSprint"), StartDate: ptr("2026-02-01"), EndDate: ptr("2026-02-14")}))(t)
		secretRel := must(e.CreateRelease(ctx, e.owner, secret.ID, ReleaseInput{Name: ptr("v9.0")}))(t)
		parent := e.issue("Epic", IssueInput{})
		secretIssue := must(e.CreateIssue(ctx, e.owner, secret.ID, IssueInput{Title: ptr("TopSecret")}))(t)

		// Unknown key and empty field prefix are refused with valid keys and aliases.
		_, err := e.CreateFilter(ctx, e.owner, e.ws.ID, FilterInput{Name: ptr("Bad"), Query: &map[string]string{"bogus": "x"}})
		e.refused(err, "invalid")
		for _, want := range []string{"label_id", "field.<id>", "view", "group_by", "aliases:", "label"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("unknown key error %q missing %q", err.Error(), want)
			}
		}
		for _, omitted := range []string{"limit", "offset"} {
			if filterQueryKeys[omitted] {
				t.Errorf("%q is still in filterQueryKeys", omitted)
			}
			if strings.Contains(err.Error(), omitted) {
				t.Errorf("unknown key error %q still offers %q", err.Error(), omitted)
			}
		}
		_, err = e.CreateFilter(ctx, e.owner, e.ws.ID, FilterInput{Name: ptr("EmptyField"), Query: &map[string]string{"field.": "x"}})
		e.refused(err, "invalid")

		// Alias and canonical key together are refused.
		_, err = e.CreateFilter(ctx, e.owner, e.ws.ID, FilterInput{Name: ptr("Both"), Query: &map[string]string{"label": "architecture", "label_id": arch.ID}})
		e.refused(err, "invalid")

		// Sprint and release names need a project; active/none do not.
		_, err = e.CreateFilter(ctx, e.owner, e.ws.ID, FilterInput{Name: ptr("NoProjSprint"), Query: &map[string]string{"sprint": "Alpha"}})
		e.refused(err, "invalid")
		_, err = e.CreateFilter(ctx, e.owner, e.ws.ID, FilterInput{Name: ptr("NoProjRelease"), Query: &map[string]string{"release": "1.0"}})
		e.refused(err, "invalid")

		// Sprint and release IDs work without a project, across two projects, or with an excluded project;
		// IDs of a hidden project are refused with the same message as a missing project.
		byID := e.filter("SprintReleaseID", map[string]string{"sprint_id": sp.ID, "release_id": rel.ID}, FilterInput{})
		if byID.Query["sprint_id"] != sp.ID || byID.Query["release_id"] != rel.ID {
			t.Errorf("single sprint/release ID without project = %v", byID.Query)
		}
		twoProj := e.filter("TwoProjects", map[string]string{
			"project_id": e.p.ID + "," + atlas.ID,
			"sprint_id":  sp.ID + "," + atlasSp.ID,
			"release_id": rel.ID + "," + atlasRel.ID,
		}, FilterInput{})
		if twoProj.Query["sprint_id"] != sp.ID+","+atlasSp.ID || twoProj.Query["release_id"] != rel.ID+","+atlasRel.ID {
			t.Errorf("two-project sprint/release IDs = %v", twoProj.Query)
		}
		excluded := e.filter("ExcludedProject", map[string]string{
			"project_id": "!" + e.p.ID,
			"sprint_id":  atlasSp.ID,
			"release_id": atlasRel.ID,
		}, FilterInput{})
		if excluded.Query["sprint_id"] != atlasSp.ID || excluded.Query["release_id"] != atlasRel.ID {
			t.Errorf("excluded-project sprint/release IDs = %v", excluded.Query)
		}
		_, err = e.CreateFilter(ctx, mia, e.ws.ID, FilterInput{Name: ptr("HiddenSpID"), Query: &map[string]string{"sprint_id": secretSp.ID}})
		e.refused(err, "invalid")
		if !strings.Contains(err.Error(), "Say which project the sprint is in") {
			t.Errorf("hidden sprint ID error = %q, want ask-for-project refusal", err.Error())
		}
		_, err = e.CreateFilter(ctx, mia, e.ws.ID, FilterInput{Name: ptr("HiddenRelID"), Query: &map[string]string{"release_id": secretRel.ID}})
		e.refused(err, "invalid")
		if !strings.Contains(err.Error(), "Say which project the release is in") {
			t.Errorf("hidden release ID error = %q, want ask-for-project refusal", err.Error())
		}

		wsSpecial := e.filter("Special", map[string]string{
			"sprint":   "active",
			"release":  "none",
			"assignee": "!me,none",
			"reporter": "me",
			"parent":   "none",
			"view":     "board",
			"group_by": "priority",
		}, FilterInput{IsShared: ptr(true)})
		for k, want := range map[string]string{
			"sprint_id":   "active",
			"release_id":  "none",
			"assignee_id": "!me,none",
			"reporter_id": "me",
			"parent_id":   "none",
			"view":        "board",
			"group_by":    "priority",
		} {
			if wsSpecial.Query[k] != want {
				t.Errorf("wsSpecial.Query[%q] = %q, want %q (all: %v)", k, wsSpecial.Query[k], want, wsSpecial.Query)
			}
		}

		// Project in query enables sprint/release name lookup and resolves aliases to IDs.
		resolved := e.filter("Resolved", map[string]string{
			"project":       e.p.Key,
			"label":         "!architecture, Bug",
			"status":        "Todo",
			"type":          "Task",
			"assignee":      mia.Name,
			"sprint":        "Alpha",
			"release":       "1.0",
			"parent":        parent.Key,
			"field.custom1": "val",
		}, FilterInput{})
		for k, want := range map[string]string{
			"project_id":    e.p.ID,
			"label_id":      "!" + arch.ID + "," + bug.ID,
			"status_id":     e.p.status("Todo"),
			"type_id":       e.p.kind("Task"),
			"assignee_id":   mia.UserID,
			"sprint_id":     sp.ID,
			"release_id":    rel.ID,
			"parent_id":     parent.ID,
			"field.custom1": "val",
		} {
			if resolved.Query[k] != want {
				t.Errorf("resolved.Query[%q] = %q, want %q (all: %v)", k, resolved.Query[k], want, resolved.Query)
			}
		}
		for _, alias := range []string{"project", "label", "status", "type", "assignee", "sprint", "release", "parent"} {
			if _, ok := resolved.Query[alias]; ok {
				t.Errorf("alias %q remained in stored query: %v", alias, resolved.Query)
			}
		}

		// Workspace-wide status matches across visible projects (not hidden private project).
		multi := must(e.CreateFilter(ctx, mia, e.ws.ID, FilterInput{Name: ptr("MultiStatus"), Query: &map[string]string{"status": "Todo"}}))(t)
		if !strings.Contains(multi.Query["status_id"], e.p.status("Todo")) || !strings.Contains(multi.Query["status_id"], atlas.status("Todo")) {
			t.Errorf("multi status_id = %q, want both visible projects", multi.Query["status_id"])
		}
		if strings.Contains(multi.Query["status_id"], secret.status("Todo")) {
			t.Errorf("multi status_id leaked private project status: %q", multi.Query["status_id"])
		}

		// Hidden projects, statuses, parents, and emails are not resolved or named in refusals.
		for _, tc := range []struct {
			name  string
			actor Actor
			in    FilterInput
			leak  string
			after string
		}{
			{"private project", limited, FilterInput{Name: ptr("P"), ProjectID: &e.p.ID, Query: &map[string]string{"project": "Secret"}}, "SEC", "Available:"},
			{"private status", mia, FilterInput{Name: ptr("S"), Query: &map[string]string{"status": "HiddenStep"}}, "HiddenStep", "Available:"},
			{"private status ID", mia, FilterInput{Name: ptr("SI"), Query: &map[string]string{"status_id": secretStatus.ID}}, "HiddenStep", ""},
			{"private parent", mia, FilterInput{Name: ptr("Pa"), Query: &map[string]string{"parent": secretIssue.Key}}, "TopSecret", ""},
			{"viewer hidden email", viewer, FilterInput{Name: ptr("E"), Query: &map[string]string{"assignee": "mia-member@example.com"}}, "mia-member@example.com", "Available:"},
		} {
			_, err := e.CreateFilter(ctx, tc.actor, e.ws.ID, tc.in)
			e.refused(err, "invalid")
			msg := err.Error()
			if tc.after != "" {
				_, msg, _ = strings.Cut(msg, tc.after)
			}
			if strings.Contains(msg, tc.leak) {
				t.Errorf("%s leaked %q in %q", tc.name, tc.leak, err.Error())
			}
		}

		// A former member who appears in visible issues can still be filtered by ID (not by name or in Available).
		former := e.join("Faye Former", "member")
		must(e.CreateIssue(ctx, former, e.p.ID, IssueInput{Title: ptr("ByFormer"), AssigneeID: ptr(former.UserID)}))(t)
		e.ok(e.RemoveMember(ctx, e.owner, e.ws.ID, former.UserID))
		hiddenProject := e.project("HiddenOnly", "HID")
		hiddenFormer := e.join("Hugo Hidden", "member")
		must(e.CreateIssue(ctx, hiddenFormer, hiddenProject.ID, IssueInput{Title: ptr("ByHiddenFormer")}))(t)
		must(e.UpdateProject(ctx, e.owner, hiddenProject.ID, ProjectInput{Visibility: ptr("private")}))(t)
		e.ok(e.RemoveMember(ctx, e.owner, e.ws.ID, hiddenFormer.UserID))
		byFormer := e.filter("FormerMemberID", map[string]string{"reporter_id": former.UserID, "assignee_id": former.UserID}, FilterInput{})
		if byFormer.Query["reporter_id"] != former.UserID || byFormer.Query["assignee_id"] != former.UserID {
			t.Errorf("former member ID filter = %v", byFormer.Query)
		}
		_, err = e.CreateFilter(ctx, mia, e.ws.ID, FilterInput{Name: ptr("FormerByName"), Query: &map[string]string{"reporter": "Faye Former"}})
		e.refused(err, "invalid")
		if _, after, _ := strings.Cut(err.Error(), "Available:"); strings.Contains(after, "Faye Former") {
			t.Errorf("former member name appeared in Available: %q", err.Error())
		}
		_, err = e.CreateFilter(ctx, mia, e.ws.ID, FilterInput{Name: ptr("HiddenFormerID"), Query: &map[string]string{"reporter_id": hiddenFormer.UserID}})
		e.refused(err, "invalid")
		if strings.Contains(err.Error(), "Hugo Hidden") {
			t.Errorf("hidden former member leaked in %q", err.Error())
		}

		// Non-ID values: category, priority, agent_state, updated_since, ready,
		// archived, deleted, blocked, due_date, start_date, standard, sort, order, and dates.
		cased := e.filter("Cased", map[string]string{
			"priority":      "High",
			"category":      "!In_Progress, Todo",
			"agent_state":   "Working, NONE",
			"ready":         " True ",
			"deleted":       " False ",
			"blocked":       " True ",
			"due_date":      " NONE ",
			"start_date":    " Any ",
			"standard":      " Incomplete ",
			"sort":          " Priority ",
			"order":         " DESC ",
			"due_from":      " 2026-01-31 ",
			"due_to":        " 2026-02-28 ",
			"start_from":    " 2026-01-01 ",
			"start_to":      " 2026-01-15 ",
			"created_from":  " 2026-01-02 ",
			"created_to":    " 2026-01-20 ",
			"finished_from": " 2026-01-03 ",
			"finished_to":   " 2026-01-25 ",
		}, FilterInput{})
		for k, want := range map[string]string{
			"priority":      "high",
			"category":      "!in_progress,todo",
			"agent_state":   "working,none",
			"ready":         "true",
			"deleted":       "false",
			"blocked":       "true",
			"due_date":      "none",
			"start_date":    "any",
			"standard":      "incomplete",
			"sort":          "priority",
			"order":         "desc",
			"due_from":      "2026-01-31",
			"due_to":        "2026-02-28",
			"start_from":    "2026-01-01",
			"start_to":      "2026-01-15",
			"created_from":  "2026-01-02",
			"created_to":    "2026-01-20",
			"finished_from": "2026-01-03",
			"finished_to":   "2026-01-25",
		} {
			if cased.Query[k] != want {
				t.Errorf("cased.Query[%q] = %q, want %q (all: %v)", k, cased.Query[k], want, cased.Query)
			}
		}
		spaced := e.filter("SpacedPriority", map[string]string{"priority": "urgent, High"}, FilterInput{})
		if spaced.Query["priority"] != "urgent,high" {
			t.Errorf("spaced priority = %q, want %q", spaced.Query["priority"], "urgent,high")
		}
		refusals := []struct {
			name  string
			key   string
			value string
			want  string
		}{
			{"missing project", "project_id", "no-such-project", "There is no project"},
			{"missing status", "status_id", "no-such-status", "There is no status"},
			{"missing type", "type_id", "no-such-type", "There is no type"},
			{"missing assignee", "assignee_id", "no-such-person", "There is no person"},
			{"missing reporter", "reporter_id", "no-such-person", "There is no person"},
			{"missing label", "label_id", "no-such-label", "There is no label"},
			{"sprint without project", "sprint_id", "no-such-sprint", "Say which project the sprint is in"},
			{"release without project", "release_id", "no-such-release", "Say which project the release is in"},
			{"missing parent", "parent_id", "no-such-parent", "There is no parent task"},
			{"unknown priority", "priority", "critical", "none, low, medium, high, urgent"},
			{"unknown category", "category", "open", "backlog, todo, in_progress, done"},
			{"unknown agent_state", "agent_state", "idle", "needs_approval, queued, working, not_started, quiet, waiting, stopped, none"},
			{"bad updated_since text", "updated_since", "not-a-time", "2026-01-31T14:00:00Z"},
			{"bad updated_since date", "updated_since", "2026-01-31", "2026-01-31T14:00:00Z"},
			{"bad updated_since zero", "updated_since", "0", "positive Unix milliseconds"},
			{"bad updated_since negative", "updated_since", "-5", "positive Unix milliseconds"},
			{"bad updated_since pre-epoch", "updated_since", "1960-01-01T00:00:00Z", "positive Unix milliseconds"},
			{"bad activity_since text", "activity_since", "not-a-time", "2026-01-31T14:00:00Z"},
			{"bad activity_since date", "activity_since", "2026-01-31", "2026-01-31T14:00:00Z"},
			{"bad activity_since zero", "activity_since", "0", "positive Unix milliseconds"},
			{"bad activity_since negative", "activity_since", "-5", "positive Unix milliseconds"},
			{"bad activity_since pre-epoch", "activity_since", "1960-01-01T00:00:00Z", "positive Unix milliseconds"},
			{"bad ready", "ready", "yes", "ready is true or false"},
			{"bad archived", "archived", "yes", "true, false"},
			{"bad deleted", "deleted", "yes", "true, false"},
			{"bad blocked", "blocked", "yes", "true, false"},
			{"bad due_date", "due_date", "2026-01-31", "none, any"},
			{"bad start_date", "start_date", "2026-01-31", "none, any"},
			{"bad standard", "standard", "open", "incomplete, complete"},
			{"bad sort", "sort", "bogus", "rank, created, updated, due, priority, title, number"},
			{"bad order", "order", "up", "asc, desc"},
			{"bad due_from", "due_from", "no day", "due_from must be a date like 2026-01-31"},
			{"bad due_to", "due_to", "2026-02-30", "due_to must be a date like 2026-01-31"},
			{"bad start_from", "start_from", "2026/01/31", "start_from must be a date like 2026-01-31"},
			{"bad start_to", "start_to", "no day", "start_to must be a date like 2026-01-31"},
			{"bad created_from", "created_from", "no day", "created_from must be a date like 2026-01-31"},
			{"bad created_to", "created_to", "no day", "created_to must be a date like 2026-01-31"},
			{"bad finished_from", "finished_from", "no day", "finished_from must be a date like 2026-01-31"},
			{"bad finished_to", "finished_to", "no day", "finished_to must be a date like 2026-01-31"},
			{"limit refused", "limit", "10", "Unknown filter key"},
			{"offset refused", "offset", "5", "Unknown filter key"},
		}
		testedRefusalKeys := map[string]bool{}
		for _, tc := range refusals {
			testedRefusalKeys[tc.key] = true
			q := map[string]string{tc.key: tc.value}
			_, err := e.CreateFilter(ctx, e.owner, e.ws.ID, FilterInput{Name: ptr(tc.name), Query: &q})
			e.refused(err, "invalid")
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("%s error = %q, want %q", tc.name, err.Error(), tc.want)
			}
		}
		freeTextKeys := map[string]bool{
			"q":        true,
			"key":      true,
			"view":     true,
			"group_by": true,
		}
		for k := range filterQueryKeys {
			if !testedRefusalKeys[k] && !freeTextKeys[k] {
				t.Errorf("filterQueryKeys key %q is neither in the refusal table nor in freeTextKeys", k)
			}
		}

		// archived " True " is stored as "true" and finds only archived issues.
		archivedIssue := e.issue("ArchivedOnly", IssueInput{})
		must(e.UpdateIssue(ctx, e.owner, archivedIssue.ID, IssueInput{Archived: ptr(true)}))(t)
		archivedFilter := e.filter("ArchivedFilter", map[string]string{"archived": " True "}, FilterInput{ProjectID: &e.p.ID})
		if archivedFilter.Query["archived"] != "true" {
			t.Errorf("archived = %q, want %q", archivedFilter.Query["archived"], "true")
		}
		parsedArchived := ParseIssueFilter(archivedFilter.Query)
		parsedArchived.ProjectID = []string{e.p.ID}
		archivedList := must(e.Issues(ctx, e.owner, e.ws.ID, parsedArchived))(t)
		if archivedList.Total != 1 || len(archivedList.Items) != 1 || archivedList.Items[0].ID != archivedIssue.ID {
			t.Errorf("archived issue list = %+v, want only %s", archivedList.Items, archivedIssue.ID)
		}
		e.ok(e.PinFilter(ctx, e.owner, archivedFilter.ID, PinInput{}))
		archivedPins := must(e.PinnedFilters(ctx, e.owner, e.ws.ID))(t)
		if len(archivedPins) != 1 || archivedPins[0].Count == nil || *archivedPins[0].Count != 1 {
			t.Errorf("archived pinned filter count = %+v, want 1", archivedPins)
		}
		e.ok(e.UnpinFilter(ctx, e.owner, archivedFilter.ID))

		// updated_since accepts RFC3339 or positive milliseconds, stores milliseconds, and filters issues.
		const cutoffTime = "2026-01-31T14:00:00Z"
		const cutoffMS = "1769868000000"
		e.issue("BeforeCutoff", IssueInput{})
		afterCutoff := e.issue("AfterCutoff", IssueInput{})
		must(0, e.DB.Q().Exec(ctx, `UPDATE issues SET updated_at = ? WHERE project_id = ?`, 1769867999999, e.p.ID))(t)
		must(0, e.DB.Q().Exec(ctx, `UPDATE issues SET updated_at = ? WHERE id = ?`, 1769868000000, afterCutoff.ID))(t)
		sinceTime := e.filter("SinceTime", map[string]string{"updated_since": cutoffTime}, FilterInput{ProjectID: &e.p.ID})
		if sinceTime.Query["updated_since"] != cutoffMS {
			t.Errorf("updated_since from RFC3339 = %q, want %q", sinceTime.Query["updated_since"], cutoffMS)
		}
		sinceMS := e.filter("SinceMS", map[string]string{"updated_since": cutoffMS}, FilterInput{ProjectID: &e.p.ID})
		if sinceMS.Query["updated_since"] != cutoffMS {
			t.Errorf("updated_since from ms = %q, want %q", sinceMS.Query["updated_since"], cutoffMS)
		}
		e.ok(e.PinFilter(ctx, e.owner, sinceTime.ID, PinInput{}))
		sincePins := must(e.PinnedFilters(ctx, e.owner, e.ws.ID))(t)
		if len(sincePins) != 1 || sincePins[0].Count == nil || *sincePins[0].Count != 1 {
			t.Errorf("updated_since pinned filter count = %+v, want 1", sincePins)
		}
		parsedSince := ParseIssueFilter(sinceTime.Query)
		parsedSince.ProjectID = []string{e.p.ID}
		sinceList := must(e.Issues(ctx, e.owner, e.ws.ID, parsedSince))(t)
		if sinceList.Total != 1 || len(sinceList.Items) != 1 || sinceList.Items[0].ID != afterCutoff.ID {
			t.Errorf("updated_since issue list = %+v, want only %s", sinceList.Items, afterCutoff.ID)
		}
		e.ok(e.UnpinFilter(ctx, e.owner, sinceTime.ID))

		// activity_since accepts RFC3339 or positive milliseconds, stores milliseconds, and includes comments.
		actIssue := e.issue("CommentOnly", IssueInput{})
		must(0, e.DB.Q().Exec(ctx, `UPDATE issues SET updated_at = ? WHERE project_id = ?`, 1769867999999, e.p.ID))(t)
		must(0, e.DB.Q().Exec(ctx, `UPDATE issues SET updated_at = ? WHERE id = ?`, 1769868000000, afterCutoff.ID))(t)
		must(0, e.DB.Q().Exec(ctx, `UPDATE events SET created_at = ? WHERE project_id = ?`, 1769867999999, e.p.ID))(t)
		must(e.AddComment(ctx, e.owner, actIssue.ID, "", "Ping", ""))(t)
		actFilter := e.filter("ActSince", map[string]string{"activity_since": cutoffTime}, FilterInput{ProjectID: &e.p.ID})
		if actFilter.Query["activity_since"] != cutoffMS {
			t.Errorf("activity_since from RFC3339 = %q, want %q", actFilter.Query["activity_since"], cutoffMS)
		}
		actMS := e.filter("ActSinceMS", map[string]string{"activity_since": cutoffMS}, FilterInput{ProjectID: &e.p.ID})
		if actMS.Query["activity_since"] != cutoffMS {
			t.Errorf("activity_since from ms = %q, want %q", actMS.Query["activity_since"], cutoffMS)
		}
		parsedAct := ParseIssueFilter(actFilter.Query)
		parsedAct.ProjectID = []string{e.p.ID}
		actList := must(e.Issues(ctx, e.owner, e.ws.ID, parsedAct))(t)
		if actList.Total != 2 {
			t.Errorf("activity_since issue list = %+v, want %s and %s", actList.Items, afterCutoff.ID, actIssue.ID)
		}

		// A filter stored earlier with a wrong key, bad value, or limit/offset still lists, counts, and accepts a rename.
		e.issue("High", IssueInput{Priority: ptr("high")})
		legacyID := "legacy-filter-1"
		const legacyQuery = `{"label":"architecture","unknown":"1","priority":"high"}`
		must(0, e.DB.Q().Exec(ctx, `INSERT INTO saved_filters (id, workspace_id, project_id, owner_id, name, query, is_shared, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, legacyID, e.ws.ID, e.p.ID, e.owner.UserID, "Legacy", legacyQuery, true, 1, 1))(t)
		legacyBadPriorityID := "legacy-filter-bad-priority"
		const legacyBadPriorityQuery = `{"priority":"Bogus"}`
		must(0, e.DB.Q().Exec(ctx, `INSERT INTO saved_filters (id, workspace_id, project_id, owner_id, name, query, is_shared, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, legacyBadPriorityID, e.ws.ID, e.p.ID, e.owner.UserID, "LegacyBadPriority", legacyBadPriorityQuery, true, 1, 1))(t)
		legacyLimitID := "legacy-filter-limit-offset"
		const legacyLimitQuery = `{"limit":"10","offset":"5","priority":"high"}`
		must(0, e.DB.Q().Exec(ctx, `INSERT INTO saved_filters (id, workspace_id, project_id, owner_id, name, query, is_shared, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, legacyLimitID, e.ws.ID, e.p.ID, e.owner.UserID, "LegacyLimit", legacyLimitQuery, true, 1, 1))(t)
		listed := must(e.Filters(ctx, e.owner, e.ws.ID))(t)
		idx, badIdx, limitIdx := -1, -1, -1
		for i, f := range listed {
			if f.ID == legacyID {
				idx = i
			}
			if f.ID == legacyBadPriorityID {
				badIdx = i
			}
			if f.ID == legacyLimitID {
				limitIdx = i
			}
		}
		if idx < 0 || listed[idx].Query["unknown"] != "1" || listed[idx].Query["label"] != "architecture" {
			t.Fatalf("legacy filter not listed intact: %+v", listed)
		}
		if badIdx < 0 || listed[badIdx].Query["priority"] != "Bogus" {
			t.Fatalf("legacy bad-priority filter not listed intact: %+v", listed)
		}
		if limitIdx < 0 || listed[limitIdx].Query["limit"] != "10" || listed[limitIdx].Query["offset"] != "5" {
			t.Fatalf("legacy limit/offset filter not listed intact: %+v", listed)
		}
		e.ok(e.PinFilter(ctx, e.owner, legacyID, PinInput{}))
		pins := must(e.PinnedFilters(ctx, e.owner, e.ws.ID))(t)
		if len(pins) != 1 || pins[0].Count == nil || *pins[0].Count != 1 {
			t.Errorf("legacy pinned filter count = %+v, want 1", pins)
		}
		e.ok(e.UnpinFilter(ctx, e.owner, legacyID))
		e.ok(e.PinFilter(ctx, e.owner, legacyLimitID, PinInput{}))
		limitPins := must(e.PinnedFilters(ctx, e.owner, e.ws.ID))(t)
		if len(limitPins) != 1 || limitPins[0].Count == nil || *limitPins[0].Count != 1 {
			t.Errorf("legacy limit/offset pinned filter count = %+v, want 1", limitPins)
		}
		renamed := must(e.UpdateFilter(ctx, e.owner, legacyID, FilterInput{Name: ptr("Legacy Renamed")}))(t)
		if renamed.Name != "Legacy Renamed" || renamed.Query["unknown"] != "1" {
			t.Errorf("renamed legacy filter = %+v", renamed)
		}
		renamedBad := must(e.UpdateFilter(ctx, e.owner, legacyBadPriorityID, FilterInput{Name: ptr("Legacy Bad Priority Renamed")}))(t)
		if renamedBad.Name != "Legacy Bad Priority Renamed" || renamedBad.Query["priority"] != "Bogus" {
			t.Errorf("renamed legacy bad-priority filter = %+v", renamedBad)
		}
		renamedLimit := must(e.UpdateFilter(ctx, e.owner, legacyLimitID, FilterInput{Name: ptr("Legacy Limit Renamed")}))(t)
		if renamedLimit.Name != "Legacy Limit Renamed" || renamedLimit.Query["limit"] != "10" || renamedLimit.Query["offset"] != "5" {
			t.Errorf("renamed legacy limit/offset filter = %+v", renamedLimit)
		}

		// Notification unknown kind refusal lists all sorted notificationEvents keys.
		_, err = e.Notifications(ctx, e.owner, NotificationQuery{Kind: []string{"nope"}})
		e.refused(err, "invalid")
		wantKinds := "agent.messaged, assigned, commented, due, mentioned, question.answered, question.asked_back, question.closed, question.corrected, question.noted, question.plan_decided, status"
		if !strings.Contains(err.Error(), wantKinds) {
			t.Errorf("unknown kind error = %q, want sorted list %q", err.Error(), wantKinds)
		}

		// Conversation unknown tab refusal says all is admin-only.
		_, err = e.Conversations(ctx, e.owner, e.ws.ID, ConversationQuery{Tab: "nope"})
		e.refused(err, "invalid")
		if !strings.Contains(err.Error(), "admins of the workspace") {
			t.Errorf("unknown tab error = %q, want admin-only note", err.Error())
		}
	})
}
