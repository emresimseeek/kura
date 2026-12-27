package service

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/emresimseeek/kura/internal/github/githubtest"
	"github.com/emresimseeek/kura/internal/store"
)

func TestTellsHowChecked(t *testing.T) {
	r := newRule(ProjectStandard{Standard: Standard{Body: "## What to do\n\n## How it was checked\n\nWhat you ran and saw.\n", Done: []string{DoneChecked}}}, nil)
	for text, want := range map[string]bool{
		"":                        false,
		"## What to do\nBuild it": false,
		"## How it was checked\n": false,
		"## How it was checked\n\n- What you ran and saw.":                                              false,
		"## How it was checked\n\n- [ ] ":                                                               false,
		"## How it was checked\n\nOpened the page twice":                                                true,
		"### how it was checked?\nAll tests":                                                            true,
		"## Nasıl kontrol edildi\nSayfayı açtım":                                                        true,
		"## How it was checked\n\n## Notes\nLater":                                                      false,
		"## How it was checked\n\n### On the phone\nIt fits":                                            true,
		"How it was checked: by hand":                                                                   false,
		"```\n## How it was checked\nAll tests\n```":                                                    false,
		"## How it was checked\n\n## How it was checked\nAll tests":                                     true,
		"## How it was checked\n\n> [!NOTE]\n":                                                          false,
		"## How it was checked\n\n> [!NOTE]\n> All tests":                                               true,
		"<details>\n<summary>Proof</summary>\n\n## How it was checked\n\nAll tests\n\n</details>":       true,
		"<details>\n<summary>Proof</summary>\n\n## How it was checked\n\n</details>\n\nIt goes on here": false,
	} {
		if got := r.tellsHowChecked(text); got != want {
			t.Errorf("%q: %v", text, got)
		}
	}
}

func TestOpenBoxes(t *testing.T) {
	for text, want := range map[string]string{
		"No boxes":                "",
		"- [x] One\n- [X] Two":    "",
		"- [x] One\n- [ ] Two":    "1 box is still open",
		"1. [ ] One\n> - [ ] Two": "2 boxes are still open",
		"> [!TIP]\n> - [ ] One\n\n<details>\n<summary>More</summary>\n\n- [ ] Two\n\n</details>": "2 boxes are still open",
		"```\n- [ ] Only a sample\n```": "",
	} {
		var g StandardMissing
		if g.fillBoxes(text); g.Label != want {
			t.Errorf("%q: %q", text, g.Label)
		}
	}
}

func TestJudgeCode(t *testing.T) {
	failed, passed, running := ptr("failed"), ptr("passed"), ptr("running")
	pull := func(repo string, n int64, build *string) doneCode {
		return doneCode{RepoID: repo, Number: &n, BuildState: build}
	}
	for _, x := range []struct {
		name string
		// The newest first.
		merged []doneCode
		want   string
	}{
		{"nothing", nil, "No merged code yet"},
		{"passed", []doneCode{pull("a", 12, passed)}, ""},
		{"running", []doneCode{pull("a", 12, running)}, ""},
		{"no builds", []doneCode{pull("a", 12, nil)}, ""},
		{"failed", []doneCode{pull("a", 12, failed)}, "The build of #12 failed"},
		{"a commit failed", []doneCode{{RepoID: "a", SHA: ptr("0123456789abcdef"), BuildState: failed}}, "The build of 0123456 failed"},
		{"repaired", []doneCode{pull("a", 14, passed), pull("a", 12, failed)}, ""},
		{"broken later", []doneCode{pull("a", 14, failed), pull("a", 12, passed)}, "The build of #14 failed"},
		{"another repository repairs nothing", []doneCode{pull("b", 3, passed), pull("a", 12, failed)}, "The build of #12 failed"},
	} {
		var g StandardMissing
		if g.judge(x.merged); g.Label != x.want {
			t.Errorf("%s: %q", x.name, g.Label)
		}
	}
}

func TestWorkedOn(t *testing.T) {
	status := func(actor, was, is string) workStep {
		return workStep{Field: "status_id", Actor: actor, Was: was, Is: is}
	}
	assign := func(old, new string) workStep {
		return workStep{Field: "assignee_id", Actor: "boss", Old: old, New: new}
	}
	gaveUp := workStep{Field: "assignee_id", Actor: "bot", Old: "bot"}
	for _, x := range []struct {
		name               string
		steps              []workStep
		category, assignee string
		want               []string
	}{
		{"nothing happened", nil, "todo", "bot", nil},
		{"made in progress", nil, inProgress, "bot", []string{"bot"}},
		{"took it", []workStep{assign("", "bot"), status("bot", "todo", inProgress)}, inProgress, "bot", []string{"bot"}},
		{"gave it away", []workStep{assign("", "bot"), status("bot", "todo", inProgress), assign("bot", "ada")}, inProgress, "ada", []string{"bot", "ada"}},
		{"went to review first", []workStep{status("bot", "todo", inProgress), status("bot", inProgress, "todo"), assign("bot", "")}, "todo", "", []string{"bot"}},
		{"only planned", []workStep{assign("", "bot"), assign("bot", "ada"), status("ada", "todo", inProgress)}, inProgress, "ada", []string{"ada"}},
		{"gave it away before it was in progress", []workStep{assign("", "bot"), gaveUp}, "todo", "", []string{"bot"}},
		{"was made for it, and it gave it away", []workStep{gaveUp, assign("", "ada")}, "todo", "ada", []string{"bot"}},
		{"was made with an assignee", []workStep{status("boss", "todo", inProgress), assign("bot", "")}, inProgress, "", []string{"boss", "bot"}},
		{"was made done", []workStep{{Field: "issue.created", Actor: "bot"}, status("ada", "done", "todo")}, "todo", "", []string{"bot"}},
		{"was made open", []workStep{{Field: "issue.created", Actor: "bot"}, status("ada", "todo", "done")}, "done", "", nil},
		{"began without having it", []workStep{status("bot", "todo", inProgress)}, inProgress, "", []string{"bot"}},
		{"was made in progress", []workStep{{Field: "issue.created", Actor: "bot"}}, inProgress, "", []string{"bot"}},
		{"was made in review", []workStep{{Field: "issue.created", Actor: "bot"}, assign("", "ada")}, inReview, "ada", []string{"bot"}},
		{"was moved between columns in progress", []workStep{status("ada", inProgress, inProgress)}, inProgress, "bot", []string{"bot", "ada"}},
		{"was moved between columns for review", []workStep{status("ada", inReview, inReview)}, inReview, "", nil},
		{"got it in review and took it to work", []workStep{assign("", "ada"), status("ada", inReview, inProgress)}, inProgress, "ada", []string{"ada"}},
		// From before such moves told of the status.
		{"was moved out of review without a word", []workStep{status("bot", inProgress, inReview), {Field: "project_id", Actor: "ada"}, status("ada", inProgress, inReview)},
			inReview, "", []string{"bot", "ada"}},
	} {
		if got, _ := workedOn(x.steps, x.category, x.assignee); !slices.Equal(got, x.want) {
			t.Errorf("%s: %v", x.name, got)
		}
	}
}

func TestWorkedOnForAgents(t *testing.T) {
	status := func(actor, was, is string) workStep {
		return workStep{Field: "status_id", Actor: actor, Was: was, Is: is}
	}
	assign := func(actor, old, new string) workStep {
		return workStep{Field: "assignee_id", Actor: actor, Old: old, New: new}
	}
	agents := map[string]bool{"lead": true, "member": true}
	movedOn := []workStep{assign("boss", "", "member"), status("member", "todo", inProgress), status("lead", inProgress, inReview)}
	for _, x := range []struct {
		name               string
		steps              []workStep
		category, assignee string
		agents, movers     map[string]bool
		want               []string
	}{
		{"agent gives away in backlog", []workStep{assign("boss", "", "lead"), assign("lead", "lead", "member"), status("member", "backlog", inProgress)}, inProgress, "member", agents, nil, []string{"member"}},
		{"agent gives away in todo", []workStep{assign("boss", "", "lead"), assign("lead", "lead", "member"), status("member", "todo", inProgress)}, inProgress, "member", agents, nil, []string{"member"}},
		{"agent unassigns itself in todo", []workStep{assign("boss", "", "lead"), assign("lead", "lead", ""), assign("boss", "", "member")}, "todo", "member", agents, nil, nil},
		{"person gives away in backlog stays author", []workStep{assign("boss", "", "ada"), assign("ada", "ada", "member"), status("member", "backlog", inProgress)}, inProgress, "member", agents, nil, []string{"ada", "member"}},
		{"person gives away in todo stays author", []workStep{assign("boss", "", "ada"), assign("ada", "ada", "member"), status("member", "todo", inProgress)}, inProgress, "member", agents, nil, []string{"ada", "member"}},
		{"agent gives away in progress stays author", []workStep{assign("boss", "", "lead"), status("boss", "todo", inProgress), assign("lead", "lead", "member")}, inProgress, "member", agents, nil, []string{"boss", "lead", "member"}},
		{"agent had it in progress then gave away in todo", []workStep{assign("boss", "", "lead"), status("lead", "todo", inProgress), status("lead", inProgress, "todo"), assign("lead", "lead", "member")}, "todo", "member", agents, nil, []string{"lead"}},
		{"nil agents keeps strict rule for DoneOther", []workStep{assign("boss", "", "lead"), assign("lead", "lead", "member"), status("member", "todo", inProgress)}, inProgress, "member", nil, nil, []string{"lead", "member"}},
		{"agent moves on what another has", movedOn, inReview, "member", agents, agents, []string{"member"}},
		{"agent moves on what another has, and nobody knows who wrote it", movedOn, inReview, "member", agents, nil, []string{"member", "lead"}},
		{"agent moves on what nobody has", []workStep{status("lead", "todo", inReview)}, inReview, "", agents, agents, []string{"lead"}},
		{"agent moves on what it had in progress", []workStep{assign("boss", "", "lead"), status("lead", "todo", inProgress), assign("boss", "lead", "member"), status("lead", inProgress, inReview)}, inReview, "member", agents, agents, []string{"lead", "member"}},
		{"person moves on what an agent has", []workStep{assign("boss", "", "member"), status("member", "todo", inProgress), status("ada", inProgress, inReview)}, inReview, "member", agents, agents, []string{"member", "ada"}},
	} {
		if got, _ := workedOnFor(x.steps, x.category, x.assignee, x.agents, x.movers); !slices.Equal(got, x.want) {
			t.Errorf("%s: got %v, want %v", x.name, got, x.want)
		}
	}
}

// at is an issue after a request: who sent it, the stage and who has it then.
type at struct{ by, stage, who string }

// historyOf is what the history has of an issue that by made and that went on like this. For
// 1.7 the status always comes before the assignee.
func historyOf(first at, then []at, old bool) []workStep {
	steps := []workStep{{Field: "issue.created", Actor: first.by}}
	if first.who != "" {
		steps = append(steps, workStep{Field: "assignee_id", Actor: first.by, New: first.who})
	}
	was := first
	for _, is := range then {
		var now []workStep
		if is.stage != was.stage {
			now = append(now, workStep{Field: "status_id", Actor: is.by, Was: was.stage, Is: is.stage})
		}
		if is.who != was.who {
			now = append(now, workStep{Field: "assignee_id", Actor: is.by, Old: was.who, New: is.who})
		}
		if len(now) == 2 && was.stage == inReview && !old {
			slices.Reverse(now)
		}
		steps, was = append(steps, now...), is
	}
	return steps
}

// mayFinish asks the rule whether bot can finish that now and keep who has it.
func mayFinish(bot string, first at, then []at, old bool) bool {
	now := first
	if len(then) > 0 {
		now = then[len(then)-1]
	}
	who, reviewed := workedOn(historyOf(first, then, old), now.stage, now.who)
	return !slices.Contains(who, bot) && (reviewed || now.who != bot)
}

// couldFinish is the same with the rule of 1.7.0, which knew no review.
func couldFinish(bot string, first at, then []at) bool {
	worked := map[string]bool{}
	busy := func(stage string) bool { return stage == inProgress || stage == inReview }
	stage, who := first.stage, ""
	for _, st := range historyOf(first, then, true)[1:] {
		if busy(stage) {
			worked[who] = true
		}
		switch {
		case st.Field == "status_id":
			if stage = st.Is; busy(stage) {
				worked[st.Actor] = true
			}
		default:
			if st.Actor == st.Old {
				worked[st.Old] = true
			}
			who = st.New
		}
		if busy(stage) {
			worked[who] = true
		}
	}
	return !worked[bot] && who != bot
}

func eachWay(by, holders []string, n int, fn func(then []at)) {
	var moves []at
	for _, b := range by {
		for _, stage := range []string{"todo", inProgress, inReview} {
			for _, who := range holders {
				moves = append(moves, at{b, stage, who})
			}
		}
	}
	var next func(then []at)
	next = func(then []at) {
		fn(then)
		if len(then) < n {
			for _, m := range moves {
				next(append(slices.Clone(then), m))
			}
		}
	}
	next(nil)
}

// An agent on its own finds no way that it did not have in 1.7.0, and fewer than there were.
// The one that is left is an issue that nobody ever took.
func TestNoNewWayAroundOther(t *testing.T) {
	starts := []at{{"ada", "todo", ""}, {"ada", "todo", "bot"}}
	for _, stage := range []string{"todo", inProgress, inReview} {
		starts = append(starts, at{"bot", stage, ""}, at{"bot", stage, "bot"}, at{"bot", stage, "ada"})
	}
	before, now := 0, 0
	for _, first := range starts {
		eachWay([]string{"bot"}, []string{"", "bot", "ada"}, 3, func(then []at) {
			could, may := couldFinish("bot", first, then), mayFinish("bot", first, then, false)
			if could {
				before++
			}
			if !may {
				return
			}
			now++
			if !could {
				t.Errorf("new: %v %v", first, then)
			}
			for _, x := range append([]at{first}, then...) {
				if x.stage != "todo" || x.who == "bot" {
					t.Errorf("it had or moved %v %v", first, then)
					break
				}
			}
		})
	}
	if now >= before || now == 0 {
		t.Errorf("%d ways instead of %d", now, before)
	}
}

// With others at work too, whoever worked never finishes, and whoever only reviewed can. The
// history of 1.7 is read more strictly, never less.
func TestWhoReviewedCanFinish(t *testing.T) {
	for _, first := range []at{{"ada", "todo", ""}, {"ada", inProgress, "bot"}, {"bot", inReview, ""}} {
		eachWay([]string{"ada", "bot", "eve"}, []string{"", "bot", "eve"}, 3, func(then []at) {
			// What bot did, request by request.
			worked, sentBack := first.by == "bot" && first.stage != "todo" || first.who == "bot" && first.stage == inProgress, false
			was := first
			for _, is := range then {
				moved, mine := is.stage != was.stage, is.by == "bot"
				switch {
				// The history has the status first, so whoever loses an issue as it begins had it.
				case is.stage == inProgress && (is.who == "bot" || moved && was.stage != inReview && was.who == "bot"),
					moved && is.stage == inReview && (mine || was.who == "bot"),
					moved && is.stage == inProgress && mine && (was.stage != inReview || is.who == ""),
					mine && was.who == "bot" && is.who != "bot" && was.stage != inReview:
					worked = true
				case moved && is.stage == inProgress && mine:
					sentBack = true
				}
				sentBack = sentBack && is.stage != inReview
				worked = worked || sentBack && is.who == ""
				was = is
			}
			want := !worked && !sentBack && (was.stage == inReview || was.who != "bot")
			if got := mayFinish("bot", first, then, false); got != want {
				t.Fatalf("%v %v: %v, want %v", first, then, got, want)
			}
			if mayFinish("bot", first, then, true) && !want {
				t.Fatalf("%v %v: the history of 1.7 lets it through", first, then)
			}
		})
	}
}

// asks makes these the only rules for tasks of a project.
func (e *env) asks(p ProjectDetail, rules ...string) {
	e.t.Helper()
	must(e.SetProjectStandard(e.t.Context(), e.owner, p.ID, p.kind("Task"), StandardInput{Done: &rules, NewOnly: ptr(false)}))(e.t)
}

// wayToDone brings an issue in progress to an end. The error of one in many is returned
// like that of a single one.
type wayToDone struct {
	name string
	take func(ctx context.Context, e *env, a Actor, is IssueDetail, reason *string) error
}

// waysToDone needs a second project with the same rules.
func waysToDone(other ProjectDetail) []wayToDone {
	many := func(res BulkResult, err error) error {
		if err == nil && len(res.Failed) > 0 {
			return &Error{Status: 422, Code: res.Failed[0].Code, Message: res.Failed[0].Detail, Missing: res.Failed[0].Missing}
		}
		return err
	}
	return []wayToDone{
		{"a change", func(ctx context.Context, e *env, a Actor, is IssueDetail, reason *string) error {
			return skip(e.UpdateIssue(ctx, a, is.ID, IssueInput{StatusID: ptr(e.p.status("Done")), DoneReason: reason}))
		}},
		{"a change that takes it away first", func(ctx context.Context, e *env, a Actor, is IssueDetail, reason *string) error {
			return skip(e.UpdateIssue(ctx, a, is.ID, IssueInput{StatusID: ptr(e.p.status("Done")), AssigneeID: ptr(""), DoneReason: reason}))
		}},
		{"the board", func(ctx context.Context, e *env, a Actor, is IssueDetail, reason *string) error {
			return skip(e.MoveIssue(ctx, a, is.ID, MoveInput{StatusID: ptr(e.p.status("Done")), AfterID: ptr(""), DoneReason: reason}))
		}},
		{"bulk", func(ctx context.Context, e *env, a Actor, is IssueDetail, reason *string) error {
			return many(e.BulkIssues(ctx, a, BulkInput{IDs: []string{is.ID}, Change: &IssueInput{StatusID: ptr(e.p.status("Done")), DoneReason: reason}}))
		}},
		{"another project", func(ctx context.Context, e *env, a Actor, is IssueDetail, reason *string) error {
			return skip(e.TransferIssue(ctx, a, is.ID, TransferInput{ProjectID: other.ID, StatusID: ptr(other.status("Done")), DoneReason: reason}))
		}},
		{"all of a status", func(ctx context.Context, e *env, a Actor, is IssueDetail, reason *string) error {
			return many(e.MoveAll(ctx, a, e.p.ID, MoveAll{is.StatusID, e.p.status("Done"), reason}))
		}},
	}
}

// Whatever the way to done is, the rules hold for it, and a reason opens it for people.
func TestEveryWayToDone(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		e.standards(true)
		other := e.project("Other", "OTH")
		bot := e.agent(e.owner, "Bot")
		app, repo := githubtest.New().NewApp("nova-works"), githubtest.New().NewRepo("nova-works/rocket", true)
		_, repoID, _ := e.connected(app, 1, repo)
		e.sql(`INSERT INTO project_repos (id, project_id, repo_id, enabled_at, created_at, follows_releases) VALUES (?, ?, ?, 1, 1, FALSE)`, store.NewID(), other.ID, repoID)
		text := ptr("- [ ] Build it\n- [x] Think\n")
		for _, rule := range doneOrder {
			e.asks(e.p, rule)
			e.asks(other, rule)
			for _, way := range waysToDone(other) {
				is := e.issue(rule+", "+way.name, IssueInput{Description: text, StatusID: ptr(e.p.status("In Progress")), AssigneeID: &bot.UserID})
				lacks := func(err error) {
					t.Helper()
					if codeOf(err) != "done_unmet" || len(MissingOf(err)) != 1 || MissingOf(err)[0].Name != rule || MissingOf(err)[0].Kind != "done" {
						t.Errorf("%s by %s: %v", rule, way.name, err)
					}
				}
				lacks(way.take(ctx, e, bot, is, nil))
				if now := e.load(is.ID); now.ResolvedAt != nil || now.StatusID != is.StatusID || deref(now.AssigneeID) != bot.UserID {
					t.Errorf("%s by %s: a refusal left a trace", rule, way.name)
				}
				if err := way.take(ctx, e, bot, is, ptr("It is fine")); codeOf(err) != "session_required" {
					t.Errorf("%s by %s: a key went on with a reason: %v", rule, way.name, err)
				}
				reason, kept := ptr("  It is\nfine "), 1
				if rule == DoneOther {
					// A person needs none, and then it is not kept.
					kept = 0
				} else {
					lacks(way.take(ctx, e, e.owner, is, nil))
					lacks(way.take(ctx, e, e.owner, is, ptr(" ")))
				}
				if err := way.take(ctx, e, e.owner, is, reason); err != nil || e.load(is.ID).ResolvedAt == nil {
					t.Errorf("%s by %s: a person with a reason: %v", rule, way.name, err)
				}
				if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND field = 'done_reason' AND new_value = 'It is fine' AND actor_id = ?`, is.ID, e.owner.UserID); n != kept {
					t.Errorf("%s by %s: %d reasons in the history", rule, way.name, n)
				}
			}

			// A new one that is finished at once.
			made := func(a Actor, reason *string) error {
				return skip(e.CreateIssue(ctx, a, e.p.ID, IssueInput{Title: ptr("At once"), Description: text, StatusID: ptr(e.p.status("Done")), DoneReason: reason}))
			}
			if err := made(bot, nil); codeOf(err) != "done_unmet" || MissingOf(err)[0].Name != rule {
				t.Errorf("%s for a new one: %v", rule, err)
			}
			e.refused(made(bot, ptr("Fine")), "session_required")
			e.ok(made(e.owner, ptr("Fine")))
		}
	})
}

// An agent cannot leave the rules behind by making a task something else. People decide what
// an issue is.
func TestAnotherTypeIsNoWayToDone(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		e.standards(true)
		e.asks(e.p, DoneBoxes)
		bug, done := ptr(e.p.kind("Bug")), ptr(e.p.status("Done"))
		must(e.SetProjectStandard(ctx, e.owner, e.p.ID, *bug, StandardInput{}))(t)
		bot := e.agent(e.owner, "Bot")
		is := e.issue("Task", IssueInput{Description: ptr("- [ ] Build it")})
		e.refused(skip(e.UpdateIssue(ctx, bot, is.ID, IssueInput{TypeID: bug, StatusID: done})), "done_unmet")
		must(e.UpdateIssue(ctx, bot, is.ID, IssueInput{TypeID: bug}))(t)
		e.refused(skip(e.UpdateIssue(ctx, bot, is.ID, IssueInput{StatusID: done})), "done_unmet")
		must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{StatusID: done}))(t)

		other := e.issue("Really a bug", IssueInput{Description: ptr("- [ ] Build it")})
		must(e.UpdateIssue(ctx, e.owner, other.ID, IssueInput{TypeID: bug}))(t)
		must(e.UpdateIssue(ctx, bot, other.ID, IssueInput{StatusID: done}))(t)
	})
}

// Neither the project that an issue leaves nor the way back is one, and Kura finishes nothing
// for a key that a key had taken the rules from.
func TestAnotherProjectIsNoWayToDone(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		e.standards(true)
		e.asks(e.p, DoneBoxes)
		other, bot, open := e.project("Other", "OTH"), e.agent(e.owner, "Bot"), ptr("- [ ] Build it")
		for _, free := range []struct {
			in   ProjectDetail
			kind string
		}{{e.p, "Bug"}, {other, "Bug"}, {other, "Task"}} {
			must(e.SetProjectStandard(ctx, e.owner, free.in.ID, free.in.kind(free.kind), StandardInput{}))(t)
		}
		move := func(a Actor, id string, to ProjectDetail, status, kind string) error {
			return skip(e.TransferIssue(ctx, a, id, TransferInput{ProjectID: to.ID, StatusID: ptr(to.status(status)), TypeID: ptr(to.kind(kind))}))
		}
		finish := func(a Actor, id string, in ProjectDetail) error {
			return skip(e.UpdateIssue(ctx, a, id, IssueInput{StatusID: ptr(in.status("Done"))}))
		}

		is := e.issue("Straight there", IssueInput{Description: open})
		e.refused(move(bot, is.ID, other, "Done", "Task"), "done_unmet")
		e.ok(move(bot, is.ID, other, "Todo", "Bug"))
		e.refused(finish(bot, is.ID, other), "done_unmet")
		e.refused(move(bot, is.ID, e.p, "Done", "Bug"), "done_unmet")
		e.ok(move(bot, is.ID, e.p, "Todo", "Bug"))
		e.refused(finish(bot, is.ID, e.p), "done_unmet")
		must(e.UpdateIssue(ctx, bot, is.ID, IssueInput{Description: ptr("- [x] Build it")}))(t)
		e.ok(finish(bot, is.ID, e.p))

		// A person decided that it belongs there.
		is = e.issue("Moved by a person", IssueInput{Description: open})
		e.ok(move(e.owner, is.ID, other, "Todo", "Task"))
		e.ok(finish(bot, is.ID, other))
	})
}

// What was finished where nobody asked meets the rules when a key brings it under them.
func TestFinishedElsewhereIsNoWayToDone(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		e.standards(true)
		other := e.project("Other", "OTH")
		for _, free := range []struct {
			in   ProjectDetail
			kind string
		}{{e.p, "Bug"}, {other, "Bug"}, {other, "Task"}} {
			must(e.SetProjectStandard(ctx, e.owner, free.in.ID, free.in.kind(free.kind), StandardInput{}))(t)
		}
		e.asks(e.p, DoneBoxes, DoneOther)
		bot, second := e.agent(e.owner, "Bot"), e.agent(e.owner, "Second")
		away, back := TransferInput{ProjectID: other.ID, StatusID: ptr(other.status("Done"))}, TransferInput{ProjectID: e.p.ID, StatusID: ptr(e.p.status("Done"))}
		move := func(a Actor, id string, to TransferInput) error { return skip(e.TransferIssue(ctx, a, id, to)) }
		lacks := func(err error, rules ...string) {
			t.Helper()
			e.refused(err, "done_unmet")
			e.gaps(MissingOf(err), rules...)
		}
		there := func(status string) IssueDetail {
			t.Helper()
			return must(e.CreateIssue(ctx, bot, other.ID, IssueInput{Title: ptr("Made there"), Description: ptr("- [ ] Build it"), StatusID: ptr(other.status(status))}))(t)
		}

		// Made there as done, or finished there.
		is := there("Done")
		lacks(move(bot, is.ID, back), DoneBoxes, DoneOther)
		lacks(move(second, is.ID, TransferInput{ProjectID: e.p.ID}), DoneBoxes, DoneOther)
		e.ok(move(bot, is.ID, TransferInput{ProjectID: e.p.ID, StatusID: ptr(e.p.status("Todo"))}))
		is = there("In Progress")
		must(e.UpdateIssue(ctx, bot, is.ID, IssueInput{StatusID: away.StatusID}))(t)
		lacks(move(bot, is.ID, back), DoneBoxes, DoneOther)
		e.ok(move(e.owner, is.ID, back))

		// Finished here as a type without rules.
		is = must(e.CreateIssue(ctx, bot, e.p.ID, IssueInput{Title: ptr("A bug"), TypeID: ptr(e.p.kind("Bug")), StatusID: back.StatusID}))(t)
		lacks(skip(e.UpdateIssue(ctx, bot, is.ID, IssueInput{TypeID: ptr(e.p.kind("Task"))})), DoneOther)

		// Beginning it by a move is work like any other, and the history tells of it.
		is = e.issue("Begun there", IssueInput{})
		begin := TransferInput{ProjectID: other.ID, StatusID: ptr(other.status("In Progress"))}
		e.ok(move(bot, is.ID, begin))
		if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND field IN ('status_id', 'type_id') AND old_value = ? AND new_value = ?`, is.ID, is.StatusID, *begin.StatusID); n != 1 {
			t.Errorf("the history has %d changes of the status", n)
		}
		must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{AssigneeID: ptr("")}))(t)
		e.ok(move(bot, is.ID, TransferInput{ProjectID: e.p.ID}))
		lacks(skip(e.UpdateIssue(ctx, bot, is.ID, IssueInput{StatusID: back.StatusID})), DoneOther)

		// Whoever moves it does not matter when it was finished as it should be.
		for _, by := range []Actor{second, e.owner} {
			is = e.issue("Reviewed by "+by.Name, IssueInput{Description: ptr("- [x] Build it"), StatusID: ptr(e.p.status("In Progress")), AssigneeID: &bot.UserID})
			must(e.UpdateIssue(ctx, by, is.ID, IssueInput{StatusID: back.StatusID}))(t)
			e.ok(move(bot, is.ID, away))
			e.ok(move(bot, is.ID, back))
		}

		// The work of a duplicate goes on elsewhere, so it goes where it likes.
		is = e.issue("Duplicate", IssueInput{Description: ptr("- [ ] Build it")})
		must(e.CloseDuplicate(ctx, bot, is.ID, "duplicates", e.issue("Original", IssueInput{}).ID))(t)
		e.ok(move(bot, is.ID, away))
		e.ok(move(bot, is.ID, back))
	})
}

// Changing the workflow under issues finishes them too.
func TestStatusBecomesDone(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		e.standards(true)
		e.asks(e.p, DoneBoxes)
		review, done := e.p.status("In Review"), e.p.status("Done")
		is := e.issue("Open box", IssueInput{Description: ptr("- [ ] Build it"), StatusID: &review})
		for name, err := range map[string]error{
			"category": skip(e.UpdateStatus(ctx, e.owner, review, StatusInput{Category: ptr("done")})),
			"deleted":  e.DeleteStatus(ctx, e.owner, review, done),
		} {
			if codeOf(err) != "done_unmet" || !strings.HasPrefix(err.Error(), is.Key+": 1 box") {
				t.Errorf("%s: %v", name, err)
			}
		}
		if now := e.load(is.ID); now.StatusID != review || now.ResolvedAt != nil {
			t.Error("a refusal left a trace")
		}
		must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{Description: ptr("- [x] Build it")}))(t)
		must(e.UpdateStatus(ctx, e.owner, review, StatusInput{Category: ptr("done")}))(t)
		if e.load(is.ID).ResolvedAt == nil {
			t.Error("it is not finished")
		}
	})
}

// What is not asked for: anything while standards are off, older issues, what is done
// already, code without a repository, and the work of others.
func TestFreeWaysToDone(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		done, progress, text := ptr(e.p.status("Done")), ptr(e.p.status("In Progress")), ptr("- [ ] Build it")
		finish := func(a Actor, id string) error { return skip(e.UpdateIssue(ctx, a, id, IssueInput{StatusID: done})) }
		bot, second := e.agent(e.owner, "Bot"), e.agent(e.owner, "Second")
		must(e.SetProjectStandard(ctx, e.owner, e.p.ID, e.p.kind("Task"), StandardInput{Done: &[]string{DoneChecked, DoneBoxes}, NewOnly: ptr(true)}))(t)
		e.ok(finish(bot, e.issue("Standards are off", IssueInput{Description: text}).ID))
		old, over := e.issue("Old", IssueInput{Description: text}), e.issue("Over", IssueInput{Description: text, StatusID: done})
		e.aged()
		e.standards(true)
		e.ok(finish(bot, old.ID))
		must(e.UpdateIssue(ctx, bot, over.ID, IssueInput{Title: ptr("Still over")}))(t)

		e.asks(e.p, DoneCode)
		e.ok(finish(bot, e.issue("No repository", IssueInput{}).ID))

		e.asks(e.p, DoneOther)
		is := e.issue("Two agents", IssueInput{StatusID: progress, AssigneeID: &bot.UserID})
		must(e.UpdateIssue(ctx, bot, is.ID, IssueInput{StatusID: ptr(e.p.status("In Review")), AssigneeID: ptr("")}))(t)
		e.refused(finish(bot, is.ID), "done_unmet")
		e.ok(finish(second, is.ID))
		is = e.issue("Two agents again", IssueInput{StatusID: progress, AssigneeID: &bot.UserID})

		// The work of a duplicate goes on in the other issue.
		must(e.CloseDuplicate(ctx, bot, is.ID, "duplicates", old.ID))(t)

		// Everything that is missing is named at once, after what the standard misses.
		e.asks(e.p, DoneOther, DoneBoxes, DoneChecked)
		is = e.issue("Much", IssueInput{Description: text, StatusID: progress, AssigneeID: &bot.UserID})
		err := finish(bot, is.ID)
		e.refused(err, "done_unmet")
		e.gaps(MissingOf(err), DoneChecked, DoneBoxes, DoneOther)
		if err.Error() != "Say how it was checked. 1 box is still open. Somebody other than the agent has to finish it" {
			t.Error(err)
		}
		must(e.SetProjectStandard(ctx, e.owner, e.p.ID, e.p.kind("Task"), StandardInput{Done: &[]string{DoneBoxes}, Fields: &[]string{"estimate"}}))(t)
		e.lacks(finish(e.owner, is.ID), "estimate")
		// The same request can bring what is missing.
		must(e.UpdateIssue(ctx, bot, is.ID, IssueInput{Estimate: ptr(1.0), Description: ptr("- [x] Build it"), StatusID: done}))(t)
	})
}

// A merge finishes an issue only when nothing else is missing, and says so once.
func TestMergeMeetsTheRules(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		e.standards(true)
		fake, app, repo := newLife()
		r := e.follow(fake, app, repo, fake.Now(), "off").moving()
		bot := e.agent(e.owner, "Bot")
		merge := func(is IssueDetail, build string) {
			t.Helper()
			n := repo.Open(githubtest.Pull{Title: is.Key + " Work", Branch: strings.ToLower(is.Key)})
			if build != "" {
				repo.Build(strings.ToLower(is.Key), build)
			}
			r.look()
			repo.Merge(n, "squash")
			r.look()
		}
		sees := func(is IssueDetail, status, refused string) {
			t.Helper()
			now := r.load(is.ID)
			if got := r.status(is.ID); got != status || len(now.Code) != 1 || deref(now.Code[0].Refused) != refused {
				t.Errorf("%s is %s: %s", is.Title, got, toJSON(now.Code))
			}
		}

		e.asks(e.p, DoneCode, DoneBoxes)
		open := e.issue("Open box", IssueInput{Description: ptr("- [ ] Build it")})
		merge(open, "")
		sees(open, "In Progress", `Merged, but the issue could not go to "Done". 1 box is still open`)
		all := e.issue("Finished", IssueInput{Description: ptr("- [x] Build it")})
		merge(all, "SUCCESS")
		sees(all, "Done", "")
		broken := e.issue("Broken", IssueInput{})
		merge(broken, "FAILURE")
		sees(broken, "In Progress", `Merged, but the issue could not go to "Done". The build of #`+toJSON(*r.load(broken.ID).Code[0].Number)+" failed")

		// Beside an address people write what they like, so it proves nothing.
		claim := e.issue("Only said", IssueInput{})
		must(e.AddIssueURL(ctx, bot, claim.ID, IssueURLInput{URL: "https://git.example.com/nova-works/rocket/pull/3", Kind: "pull_request", State: ptr("merged")}))(t)
		err := skip(e.UpdateIssue(ctx, bot, claim.ID, IssueInput{StatusID: ptr(e.p.status("Done"))}))
		if e.refused(err, "done_unmet"); err.Error() != "No merged code yet" {
			t.Error(err)
		}

		// The same holds for code that a key links to an issue that it does not name, before
		// or after Kura knows it, and whether its own is there or not.
		stray := repo.Open(githubtest.Pull{Title: "Fix a typo", Branch: "typo"})
		repo.Merge(stray, "squash")
		address := IssueURLInput{URL: fmt.Sprintf("https://github.com/nova-works/rocket/pull/%d", stray)}
		done := func(a Actor, is IssueDetail) error {
			return skip(e.UpdateIssue(ctx, a, is.ID, IssueInput{StatusID: ptr(e.p.status("Done"))}))
		}
		anew := func() {
			t.Helper()
			e.sql(`UPDATE git_repos SET etags = '{}'`)
			r.look()
		}
		early, late := e.issue("Address first", IssueInput{}), e.issue("Address later", IssueInput{})
		must(e.AddIssueURL(ctx, bot, early.ID, address))(t)
		r.look()
		must(e.AddIssueURL(ctx, bot, late.ID, address))(t)
		must(e.AddIssueURL(ctx, bot, broken.ID, address))(t)
		anew()
		for _, is := range []IssueDetail{early, late, broken} {
			if now := r.load(is.ID); !slices.ContainsFunc(now.Code, func(c IssueCode) bool { return c.Title == "Fix a typo" }) {
				t.Errorf("%s does not show the code", is.Title)
			}
			e.refused(done(bot, is), "done_unmet")
		}
		// A person says that it is the right one, and then it is.
		must(e.AddIssueURL(ctx, e.owner, late.ID, address))(t)
		anew()
		e.ok(done(bot, late))

		// A type that an agent took away is not forgotten when Kura finishes the issue.
		e.asks(e.p, DoneBoxes)
		must(e.SetProjectStandard(ctx, e.owner, e.p.ID, e.p.kind("Bug"), StandardInput{}))(t)
		for _, x := range []struct {
			who           Actor
			status, notes string
		}{
			{bot, "In Progress", `Merged, but the issue could not go to "Done". 1 box is still open`},
			{e.owner, "Done", ""},
		} {
			is := e.issue("Now a bug by "+x.who.Name, IssueInput{Description: ptr("- [ ] Build it")})
			must(e.UpdateIssue(ctx, x.who, is.ID, IssueInput{TypeID: ptr(e.p.kind("Bug"))}))(t)
			merge(is, "")
			sees(is, x.status, x.notes)
		}

		// Nobody here looked at the work of an agent when its code was merged.
		e.asks(e.p, DoneOther)
		ofAgent, ofPerson := e.issue("Of an agent", IssueInput{AssigneeID: &bot.UserID}), e.issue("Of a person", IssueInput{AssigneeID: &e.owner.UserID})
		merge(ofAgent, "")
		sees(ofAgent, "In Progress", `Merged, but the issue could not go to "Done". Somebody other than the agent has to finish it`)
		merge(ofPerson, "")
		sees(ofPerson, "Done", "")
	})
}

// Whoever only reviewed an issue can finish it, however often it went back, and whoever worked
// on it cannot. Kura knows a review by the mark of its status: without it nothing is one.
// TestWhoReviewedCanFinish has all other ways; these need what the history really says.
func TestReviewerFinishes(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		e.standards(true)
		e.asks(e.p, DoneOther)
		worker, reviewer := e.agent(e.owner, "Worker"), e.agent(e.owner, "Reviewer")
		todo, progress, review, done := ptr(e.p.status("Todo")), ptr(e.p.status("In Progress")), ptr(e.p.status("In Review")), ptr(e.p.status("Done"))
		other := e.project("Other", "OTH")
		e.asks(other, DoneOther)
		type change struct {
			by     Actor
			status *string
			who    *string
		}
		nobody, w, r := ptr(""), &worker.UserID, &reviewer.UserID
		took, shown := change{worker, progress, w}, change{worker, review, nil}
		rounds := []struct {
			name string
			then []change
			// marked and plain say whether the reviewer can finish it with and without the mark.
			marked, plain bool
		}{
			{"never touched it", []change{took, shown}, true, true},
			{"got it in review", []change{took, shown, {e.owner, nil, r}}, true, false},
			{"sent it back once", []change{took, shown, {reviewer, progress, nil}, shown}, true, false},
			{"had it and sent it back in one change", []change{took, shown, {e.owner, nil, r}, {reviewer, progress, w}, {worker, review, r}}, true, false},
			{"had it and sent it back to be planned again", []change{took, shown, {e.owner, nil, r}, {reviewer, todo, w}, took, shown}, true, false},
			{"repaired it", []change{took, shown, {reviewer, progress, r}, {reviewer, review, nil}}, false, false},
		}
		for _, marked := range []bool{false, true} {
			must(e.UpdateStatus(ctx, e.owner, *review, StatusInput{WaitsForPerson: &marked}))(t)
			for _, x := range rounds {
				is := e.issue(x.name, IssueInput{})
				for _, c := range x.then {
					must(e.UpdateIssue(ctx, c.by, is.ID, IssueInput{StatusID: c.status, AssigneeID: c.who}))(t)
				}
				e.refused(skip(e.UpdateIssue(ctx, worker, is.ID, IssueInput{StatusID: done})), "done_unmet")
				err := skip(e.UpdateIssue(ctx, reviewer, is.ID, IssueInput{StatusID: done}))
				if may := marked && x.marked || !marked && x.plain; may != (err == nil) || err != nil && codeOf(err) != "done_unmet" {
					t.Errorf("whoever %s, with the mark %v: %v", x.name, marked, err)
				}
			}
		}

		// Giving it back is no work either.
		is := e.issue("Given back", IssueInput{})
		for _, c := range []change{took, shown, {e.owner, nil, r}} {
			must(e.UpdateIssue(ctx, c.by, is.ID, IssueInput{StatusID: c.status, AssigneeID: c.who}))(t)
		}
		must(e.ClaimIssue(ctx, reviewer, is.ID, ClaimInput{}))(t)
		must(e.TakeBackAgent(ctx, reviewer, is.ID))(t)
		must(e.ClaimIssue(ctx, worker, is.ID, ClaimInput{}))(t)
		must(e.UpdateIssue(ctx, worker, is.ID, IssueInput{StatusID: review}))(t)
		must(e.UpdateIssue(ctx, reviewer, is.ID, IssueInput{StatusID: done}))(t)

		// Whoever makes an issue in progress or in review does not finish it, whoever has it.
		for _, status := range []*string{progress, review} {
			for _, who := range []*string{nobody, w} {
				is := must(e.CreateIssue(ctx, reviewer, e.p.ID, IssueInput{Title: ptr("Made by hand"), StatusID: status, AssigneeID: who}))(t)
				e.refused(skip(e.UpdateIssue(ctx, reviewer, is.ID, IssueInput{StatusID: done})), "done_unmet")
			}
		}

		// Another project where it is in progress instead of in review is no way around, there
		// and back.
		is = e.issue("Moved", IssueInput{})
		for _, c := range []change{took, shown, {e.owner, nil, r}} {
			must(e.UpdateIssue(ctx, c.by, is.ID, IssueInput{StatusID: c.status, AssigneeID: c.who}))(t)
		}
		must(e.TransferIssue(ctx, reviewer, is.ID, TransferInput{ProjectID: other.ID, StatusID: ptr(other.status("In Progress"))}))(t)
		e.refused(skip(e.UpdateIssue(ctx, reviewer, is.ID, IssueInput{StatusID: ptr(other.status("Done"))})), "done_unmet")
		must(e.TransferIssue(ctx, reviewer, is.ID, TransferInput{ProjectID: e.p.ID, StatusID: review}))(t)
		e.refused(skip(e.UpdateIssue(ctx, reviewer, is.ID, IssueInput{StatusID: done})), "done_unmet")
	})
}

// Under DoneOther an agent cannot finish an issue that nobody ever took, even in the backlog
// or todo or by assigning somebody else in the same call.
func TestUntakenNeedsSomeone(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		e.standards(true)
		bot, second := e.agent(e.owner, "Bot"), e.agent(e.owner, "Second")
		done := ptr(e.p.status("Done"))

		// Without DoneOther an agent can finish an untaken issue.
		free := e.issue("No rule", IssueInput{Description: ptr("## What to do\nWork.\n\n## Done when\nDone.")})
		e.ok(skip(e.UpdateIssue(ctx, bot, free.ID, IssueInput{StatusID: done})))

		e.asks(e.p, DoneOther)
		for _, way := range []struct {
			name string
			take func(id string) error
		}{
			{"update", func(id string) error {
				return skip(e.UpdateIssue(ctx, bot, id, IssueInput{StatusID: done}))
			}},
			{"assign other in same call", func(id string) error {
				return skip(e.UpdateIssue(ctx, bot, id, IssueInput{StatusID: done, AssigneeID: &second.UserID}))
			}},
			{"bulk", func(id string) error {
				res, err := e.BulkIssues(ctx, bot, BulkInput{IDs: []string{id}, Change: &IssueInput{StatusID: done}})
				if err == nil && len(res.Failed) > 0 {
					return &Error{Status: 422, Code: res.Failed[0].Code, Message: res.Failed[0].Detail, Missing: res.Failed[0].Missing}
				}
				return err
			}},
		} {
			is := e.issue("Untaken "+way.name, IssueInput{})
			err := way.take(is.ID)
			if e.refused(err, "done_unmet"); err.Error() != otherUntaken {
				t.Errorf("%s: got %q, want %q", way.name, err.Error(), otherUntaken)
			}
			// Assigning itself in the same call is still its own work.
			if err := skip(e.UpdateIssue(ctx, bot, is.ID, IssueInput{StatusID: done, AssigneeID: &bot.UserID})); codeOf(err) != "done_unmet" || err.Error() != otherSelf {
				t.Errorf("%s (self): got %v, want %q", way.name, err, otherSelf)
			}
			// A person can finish it without anyone taking it.
			e.ok(skip(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{StatusID: done})))
		}

		// After somebody took it, another agent can finish it.
		taken := e.issue("Taken", IssueInput{})
		must(e.UpdateIssue(ctx, bot, taken.ID, IssueInput{StatusID: ptr(e.p.status("In Progress")), AssigneeID: &bot.UserID}))(t)
		must(e.UpdateIssue(ctx, bot, taken.ID, IssueInput{StatusID: ptr(e.p.status("In Review"))}))(t)
		e.ok(skip(e.UpdateIssue(ctx, second, taken.ID, IssueInput{StatusID: done})))
	})
}
