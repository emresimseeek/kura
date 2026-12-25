package service

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/emresimseeek/kura/internal/store"
)

func entry(title string, in PlannedIssue) PlannedIssue {
	in.Title = &title
	return in
}

func TestCheckPlan(t *testing.T) {
	for _, c := range []struct {
		name string
		plan []PlannedIssue
		// want are parts of the refusal, in this order. Without them the plan is fine.
		want []string
	}{
		{"in order", []PlannedIssue{{Ref: "a"}, {Ref: "b", Parent: ptr("a"), BlockedBy: []string{"c", "a", "a"}}, {Ref: "c", Parent: ptr("none")}, {Parent: ptr("")}}, nil},
		{"the same ref", []PlannedIssue{{Ref: "a"}, {Ref: " a "}}, []string{`Entry 2 (ref "a"): Another entry has the same ref`}},
		{"reserved", []PlannedIssue{{Ref: "None"}}, []string{"Choose another one"}},
		{"parent below", []PlannedIssue{{Parent: ptr("b")}, {Ref: "b", Parent: ptr("b")}}, []string{`Entry 1: Its parent "b" has to stand above`, `Entry 2 (ref "b"): Its parent "b"`}},
		{"parent_id", []PlannedIssue{{IssueInput: IssueInput{ParentID: ptr("NOVA-1")}}}, []string{"Use parent"}},
		{"itself", []PlannedIssue{{Ref: "a", BlockedBy: []string{"a"}}}, []string{"block itself"}},
		{"a circle beside others", []PlannedIssue{
			entry("First", PlannedIssue{Ref: "a", BlockedBy: []string{"b"}}), {Ref: "b", BlockedBy: []string{"c"}}, {Ref: "c", BlockedBy: []string{"b", "d"}}, {Ref: "d"},
		}, []string{`These block each other in a circle: Entry 2 (ref "b"), Entry 3 (ref "c")`}},
		{"all at once", []PlannedIssue{{Ref: "a", Problem: "There is no type Bugg."}, {Ref: "a", BlockedBy: []string{"a"}}},
			[]string{`Entry 1 (ref "a"): There is no type Bugg` + "\n", `Entry 2 (ref "a"): Another`}},
	} {
		err := checkPlan(IssuePlanInput{Plan: c.plan}).err()
		if (err == nil) != (c.want == nil) {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		rest := fmt.Sprint(err)
		for _, part := range c.want {
			var found bool
			if _, rest, found = strings.Cut(rest, part); !found {
				t.Errorf("%s: %v has no %q in its place", c.name, err, part)
			}
		}
	}
}

func TestPlanHash(t *testing.T) {
	plan := func(title string) IssuePlanInput {
		return IssuePlanInput{Issue: IssueInput{Title: ptr("Import"), Fields: map[string]any{"b": 1, "a": 2}}, Plan: []PlannedIssue{entry(title, PlannedIssue{})}}
	}
	a := Actor{UserID: "one"}
	same := planHash(a, "nova", plan("The API"))
	if planHash(Actor{UserID: "one", KeyID: "other"}, "nova", plan("The API")) != same {
		t.Error("the same call has another hash")
	}
	for name, other := range map[string]string{"title": planHash(a, "nova", plan("The api")), "project": planHash(a, "luna", plan("The API")),
		"account": planHash(Actor{UserID: "two"}, "nova", plan("The API"))} {
		if other == same {
			t.Errorf("another %s has the same hash", name)
		}
	}
}

func (e *env) everything() string {
	e.t.Helper()
	return fmt.Sprint(e.count(`SELECT COUNT(*) FROM issues`), e.count(`SELECT COUNT(*) FROM issue_links`), e.count(`SELECT COUNT(*) FROM events`),
		e.count(`SELECT COUNT(*) FROM notifications`), e.count(`SELECT COUNT(*) FROM search_documents`), e.count(`SELECT next_issue_number FROM projects WHERE id = ?`, e.p.ID))
}

func TestCreateIssuePlan(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		mia, bot, robo := e.join("Mia Member", "member"), e.agent(e.owner, "Bot"), e.agent(e.owner, "Robo")
		old := e.issue("Old", IssueInput{})
		everywhere, _ := e.hook(nowhere, "", "", "issue.created", "agent.assigned", "mentioned")
		roboHook, _ := e.hook(nowhere, "", robo.UserID, "agent.assigned", "mentioned")
		in := func() IssuePlanInput {
			return IssuePlanInput{Issue: IssueInput{Title: ptr("Import"), TypeID: ptr(e.p.kind("Epic"))}, Plan: []PlannedIssue{
				entry("The API", PlannedIssue{Ref: "api", IssueInput: IssueInput{AssigneeID: &mia.UserID, Description: ptr("For [@Mia](/u/" + mia.UserID + ")")}, BlockedBy: []string{"page", old.Key}}),
				entry("Its tests", PlannedIssue{Parent: ptr("api"), IssueInput: IssueInput{TypeID: ptr(e.p.kind("Subtask")), AssigneeID: &mia.UserID}}),
				entry("The page", PlannedIssue{Ref: "page", IssueInput: IssueInput{AssigneeID: &robo.UserID}}),
				entry("Alone", PlannedIssue{Parent: ptr("none"), BlockedBy: []string{old.ID}}),
				entry("Below the old one", PlannedIssue{Parent: &old.Key}),
			}}
		}

		out := must(e.CreateIssuePlan(ctx, bot, e.p.ID, in()))(t)
		if out.AlreadyCreated || len(out.Issues) != 6 || out.Issues[0].Key != "NOVA-2" || out.Issues[1].Ref != "api" || out.Issues[5].Key != "NOVA-7" {
			t.Fatalf("made %+v", out)
		}
		parents := ""
		for _, is := range out.Issues {
			d := e.load(is.ID)
			parent := "-"
			if d.Parent != nil {
				parent = d.Parent.Key
			}
			blockers := 0
			for _, l := range d.Links {
				if l.Kind == "blocked_by" {
					blockers++
				}
			}
			parents += fmt.Sprintf("%s:%d ", parent, blockers)
		}
		if parents != "-:0 NOVA-2:2 NOVA-3:0 NOVA-2:0 -:1 NOVA-1:0 " {
			t.Errorf("parents and blockers are %s", parents)
		}
		if n := e.count(`SELECT COUNT(*) FROM notifications WHERE user_id = ?`, mia.UserID); n != 1 {
			t.Errorf("Mia hears of it %d times", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM events WHERE kind = 'issue.planned' AND issue_id = ? AND new_value = '6'`, out.Issues[0].ID); n != 1 {
			t.Errorf("%d events for the whole", n)
		}
		if got := kinds(e.queued(everywhere)); got != "agent.assigned "+strings.TrimSpace(strings.Repeat("issue.created ", 6)) {
			t.Errorf("the webhook hears %s", got)
		}
		if got := kinds(e.queued(roboHook)); got != "agent.assigned" {
			t.Errorf("the agent hears %s", got)
		}

		before := e.everything()
		again := must(e.CreateIssuePlan(ctx, bot, e.p.ID, in()))(t)
		if !again.AlreadyCreated || toJSON(again.Issues) != toJSON(out.Issues) || e.everything() != before {
			t.Errorf("again: %+v", again)
		}
		// One that is gone is left out, and with the main one finished the plan is over.
		e.ok(e.DeleteIssue(ctx, e.owner, out.Issues[4].ID, false))
		if again = must(e.CreateIssuePlan(ctx, bot, e.p.ID, in()))(t); len(again.Issues) != 5 || again.Issues[4].Key != "NOVA-7" {
			t.Errorf("without one: %+v", again)
		}
		other := in()
		other.Plan[3].Title = ptr("Alone!")
		if must(e.CreateIssuePlan(ctx, bot, e.p.ID, other))(t).AlreadyCreated || must(e.CreateIssuePlan(ctx, robo, e.p.ID, in()))(t).AlreadyCreated {
			t.Error("another plan or account got the old issues")
		}
		must(e.UpdateIssue(ctx, e.owner, out.Issues[0].ID, IssueInput{StatusID: ptr(e.p.status("Done"))}))(t)
		third := must(e.CreateIssuePlan(ctx, bot, e.p.ID, in()))(t)
		if third.AlreadyCreated || third.Issues[0].Key == "NOVA-2" {
			t.Errorf("after the end: %+v", third)
		}
		if again = must(e.CreateIssuePlan(ctx, bot, e.p.ID, in()))(t); toJSON(again.Issues) != toJSON(third.Issues) {
			t.Errorf("the newer one again: %+v", again)
		}
	})
}

func TestPlanIsRefusedWhole(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		hidden := e.project("Hidden", "HID")
		must(e.UpdateProject(ctx, e.owner, hidden.ID, ProjectInput{Visibility: ptr("private")}))(t)
		secret := e.issueIn(hidden.ID, "Secret")
		mia := e.join("Mia Member", "member")
		subtask := ptr(e.p.kind("Subtask"))
		before := e.everything()
		_, err := e.CreateIssuePlan(ctx, mia, e.p.ID, IssuePlanInput{Issue: IssueInput{Title: ptr("Import")}, Plan: []PlannedIssue{
			entry("Fine", PlannedIssue{Ref: "fine"}),
			entry("Nobody has this", PlannedIssue{Ref: "odd", IssueInput: IssueInput{Priority: ptr("soon")}, BlockedBy: []string{secret.Key, "fine"}}),
			entry("Below", PlannedIssue{Parent: ptr("odd")}),
			entry("Further below", PlannedIssue{Parent: ptr("typo")}),
			{},
			entry("Last", PlannedIssue{Parent: ptr("none"), IssueInput: IssueInput{TypeID: subtask}}),
		}})
		e.refused(err, "invalid")
		want := "Nothing was created.\n" +
			"Entry 2 (ref \"odd\", \"Nobody has this\"): Its blocker \"" + secret.Key + "\" is neither the ref of an entry nor an issue of this workspace. Unknown priority\n" +
			"Entry 4 (\"Further below\"): Its parent \"typo\" is neither the ref of an entry nor an issue of this project\n" +
			"Entry 5: Title is required\n" +
			"Entry 6 (\"Last\"): A subtask needs a parent\n" +
			"Not fully checked, because what is above was refused: entry 3"
		if err.Error() != want {
			t.Errorf("got\n%s\nwant\n%s", err, want)
		}
		_, err = e.CreateIssuePlan(ctx, mia, e.p.ID, IssuePlanInput{Issue: IssueInput{Title: ptr("Import"), TypeID: subtask}, Plan: []PlannedIssue{entry("One", PlannedIssue{})}})
		if fmt.Sprint(err) != "Nothing was created.\nMain issue: A subtask needs a parent\nNot fully checked, because what is above was refused: entry 1" {
			t.Errorf("the main one: %v", err)
		}
		if after := e.everything(); after != before {
			t.Errorf("%s is left, before it was %s", after, before)
		}
		e.refused(skip(e.CreateIssuePlan(ctx, mia, hidden.ID, IssuePlanInput{Plan: make([]PlannedIssue, 1)})), "not_found")
		e.refused(skip(e.CreateIssuePlan(ctx, e.join("Vera", "viewer"), e.p.ID, IssuePlanInput{Plan: make([]PlannedIssue, 1)})), "forbidden")
		e.refused(skip(e.CreateIssuePlan(ctx, mia, e.p.ID, IssuePlanInput{Plan: make([]PlannedIssue, maxPlanIssues+1)})), "invalid")
		// Before anything is looked up, for all entries together and repeated ones too.
		half := PlannedIssue{BlockedBy: slices.Repeat([]string{"NOVA-999"}, maxPlanBlockers/2)}
		in := IssuePlanInput{Issue: IssueInput{Title: ptr("Import")}, Plan: []PlannedIssue{entry("One", half), entry("Two", half)}}
		if err := skip(e.CreateIssuePlan(ctx, mia, e.p.ID, in)); err == nil || !strings.HasPrefix(err.Error(), "Nothing was created.") {
			t.Errorf("as many as there can be: %v", err)
		}
		in.Plan[1].BlockedBy = append(in.Plan[1].BlockedBy, "NOVA-999")
		if err := skip(e.CreateIssuePlan(ctx, mia, e.p.ID, in)); codeOf(err) != "invalid" || !strings.Contains(err.Error(), "at most 500 blocked_by") {
			t.Errorf("one more: %v", err)
		}
	})
}

// One answer has every input that is wrong, also in an entry that was refused before.
func TestPlanNamesEveryFault(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		size := must(e.CreateField(ctx, e.owner, e.p.ID, FieldInput{Name: ptr("Size"), Type: ptr("number")}))(t)
		team := must(e.CreateField(ctx, e.owner, e.p.ID, FieldInput{Name: ptr("Team"), Type: ptr("text"), Required: ptr(true)}))(t)
		fine := map[string]any{team.ID: "Web"}
		before := e.everything()
		_, err := e.CreateIssuePlan(ctx, e.owner, e.p.ID, IssuePlanInput{
			Issue: IssueInput{Title: ptr("Import"), Fields: fine},
			Plan: []PlannedIssue{
				entry("A", PlannedIssue{Ref: "a", Problem: "There is no label zz.", IssueInput: IssueInput{Priority: ptr("huge"), DueDate: ptr("tomorrow"), Estimate: ptr(-1.0),
					StatusID: ptr("nowhere"), LabelIDs: &[]string{"none"}, Fields: map[string]any{size.ID: "big"}}}),
				entry("", PlannedIssue{Problem: "There is no input x", IssueInput: IssueInput{StartDate: ptr("2031-05-02"), DueDate: ptr("2031-05-01"), Fields: fine}}),
				entry("B", PlannedIssue{Parent: ptr("typo"), IssueInput: IssueInput{TypeID: ptr(e.p.kind("Subtask")), Recurrence: ptr("often"), Fields: fine}}),
				entry("C", PlannedIssue{Parent: ptr("a"), Problem: "There is no person Bob", IssueInput: IssueInput{Priority: ptr("huge"), Fields: fine}}),
			}})
		e.refused(err, "invalid")
		want := []string{"Nothing was created.",
			`Entry 1 (ref "a", "A"): There is no label zz. Unknown priority. The estimate must be a positive number. Due date must be a date like 2026-01-31. ` +
				`The status is not in this project. A label is not in this workspace. "Size" has a value that does not fit its type. Team is required`,
			`Entry 2: There is no input x. Title is required. The start date must not be after the due date`,
			`Entry 3 ("B"): Its parent "typo" is neither the ref of an entry nor an issue of this project. Repeat must be a number and a unit, like 1d, 2w, 1m, 1y or 1w:mon,thu`,
			`Entry 4 ("C"): There is no person Bob. Unknown priority`,
			`Not fully checked, because what is above was refused: entry 4`}
		if got := strings.Split(err.Error(), "\n"); !slices.Equal(got, want) {
			t.Errorf("got\n%s\nwant\n%s", err, strings.Join(want, "\n"))
		}
		if after := e.everything(); after != before {
			t.Errorf("%s is left, before it was %s", after, before)
		}
	})
}

// The second of two calls waits, and gets what the first one made.
func TestSamePlanAtOnce(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		if e.DB.Dialect != store.Postgres {
			t.Skip("SQLite has one writer at a time")
		}
		ctx := t.Context()
		in := func() IssuePlanInput {
			return IssuePlanInput{Issue: IssueInput{Title: ptr("Import")}, Plan: []PlannedIssue{entry("One", PlannedIssue{})}}
		}
		result := make(chan error, 1)
		var first, second IssuePlan
		e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
			acc, err := e.Service.project(ctx, q, e.owner, e.p.ID, canWrite)
			if err != nil {
				return err
			}
			if err := lockWork(ctx, q, e.ws.ID, e.p.ID); err != nil {
				return err
			}
			go func(ctx context.Context) {
				var err error
				second, err = e.CreateIssuePlan(ctx, e.owner, e.p.ID, in())
				result <- err
			}(ctx)
			if err := e.someoneWaits(ctx, result); err != nil {
				return err
			}
			first, err = e.createPlan(ctx, q, e.owner, acc, planHash(e.owner, e.p.ID, in()), in())
			return err
		}))
		e.ok(<-result)
		if first.AlreadyCreated || !second.AlreadyCreated || toJSON(first.Issues) != toJSON(second.Issues) {
			t.Errorf("first %+v, second %+v", first, second)
		}
	})
}

// The owner of an agent that has to be approved hears of the whole once as well.
func TestPlanAsksOwnerOnce(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		must(e.UpdateProject(t.Context(), e.owner, e.p.ID, ProjectInput{AgentApproval: ptr(true)}))(t)
		bot := e.agent(e.owner, "Bot")
		mine := func(title string) PlannedIssue {
			return entry(title, PlannedIssue{IssueInput: IssueInput{AssigneeID: &bot.UserID}})
		}
		must(e.CreateIssuePlan(t.Context(), bot, e.p.ID, IssuePlanInput{Issue: IssueInput{Title: ptr("Import")}, Plan: []PlannedIssue{mine("One"), mine("Two")}}))(t)
		if n := e.count(`SELECT COUNT(*) FROM notifications WHERE user_id = ?`, e.owner.UserID); n != 1 {
			t.Errorf("the owner hears of it %d times", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM issues WHERE agent_state = 'needs_approval'`); n != 2 {
			t.Errorf("%d wait for approval", n)
		}
	})
}
