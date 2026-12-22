package service

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/store"
	"github.com/emresimseeek/kura/internal/webhook"
)

func (e *env) admin() Actor {
	a := e.owner
	a.IsAdmin = true
	return a
}

// hook makes a webhook and returns its ID and secret. The address is never
// called unless something delivers.
func (e *env) hook(url, projectID, agentID string, kinds ...string) (id, secret string) {
	e.t.Helper()
	w, secret, err := e.CreateWebhook(e.t.Context(), e.admin(), e.ws.ID, WebhookInput{Name: ptr("Hook"), URL: &url, ProjectID: &projectID, AgentID: &agentID, EventKinds: &kinds})
	e.ok(err)
	return w.ID, secret
}

// queued takes the deliveries that wait for a webhook.
func (e *env) queued(hook string) []webhookPayload {
	e.t.Helper()
	var raw []string
	e.ok(e.DB.Q().Select(e.t.Context(), &raw, `SELECT payload FROM webhook_deliveries WHERE webhook_id = ? ORDER BY id`, hook))
	e.sql(`DELETE FROM webhook_deliveries WHERE webhook_id = ?`, hook)
	out := make([]webhookPayload, len(raw))
	for i, r := range raw {
		out[i] = fromJSON[webhookPayload](r)
	}
	return out
}

func kinds(all []webhookPayload) string {
	var out []string
	for _, p := range all {
		out = append(out, p.Kind)
	}
	slices.Sort(out)
	return strings.Join(out, " ")
}

const nowhere = "http://127.0.0.1:9/hook"

func TestWebhookChoice(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		member := e.join("Mia Member", "member")
		other := e.project("Atlas", "ATL")
		bot := e.agent(e.owner, "Bot")
		all, _ := e.hook(nowhere, e.p.ID, "", hookKinds...)
		elsewhere, _ := e.hook(nowhere, other.ID, "", hookKinds...)
		assigned, _ := e.hook(nowhere, "", "", "agent.assigned")

		sp := e.space(e.p.ID)
		var is IssueDetail
		var pg PageDetail
		var sprint Sprint
		var release Release
		var comment Comment
		for _, step := range []struct {
			name, want string
			run        func() error
		}{
			{"create", "issue.created", func() (err error) {
				is, err = e.CreateIssue(ctx, e.owner, e.p.ID, IssueInput{Title: ptr("Secret title")})
				return err
			}},
			{"two fields", "issue.updated", func() error {
				return skip(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{Title: ptr("New"), DueDate: ptr(day(20))}))
			}},
			{"no change", "", func() error { return skip(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{Title: ptr("New")})) }},
			{"new place", "", func() error { return skip(e.MoveIssue(ctx, e.owner, is.ID, MoveInput{AfterID: ptr("")})) }},
			{"assign and move", "issue.assigned issue.status", func() error {
				return skip(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{AssigneeID: &member.UserID, StatusID: ptr(e.p.status("In Progress"))}))
			}},
			{"assign an agent", "agent.assigned issue.assigned", func() error {
				return skip(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{AssigneeID: &bot.UserID}))
			}},
			{"agent assigns itself", "issue.assigned issue.created", func() error {
				return skip(e.CreateIssue(ctx, bot, e.p.ID, IssueInput{Title: ptr("Own"), AssigneeID: &bot.UserID}))
			}},
			{"comment", "comment.created mentioned", func() (err error) {
				comment, err = e.AddComment(ctx, e.owner, is.ID, "", "Hello [@Mia](/u/"+member.UserID+")", "")
				return err
			}},
			{"comment changed", "", func() error {
				return skip(e.UpdateComment(ctx, e.owner, comment.ID, CommentInput{Body: ptr("Bye [@Mia](/u/" + member.UserID + ")")}))
			}},
			{"trash", "issue.deleted", func() error { return e.DeleteIssue(ctx, e.owner, is.ID, false) }},
			{"restore", "issue.updated", func() error { return skip(e.RestoreIssue(ctx, e.owner, is.ID)) }},
			{"draft", "", func() (err error) {
				pg, err = e.CreatePage(ctx, e.owner, sp, NewPageInput{Title: "Draft", State: ptr("draft"), Body: ptr("[@Mia](/u/" + member.UserID + ")")})
				return err
			}},
			{"draft comment", "", func() error { return skip(e.AddComment(ctx, e.owner, "", pg.ID, "Hm", "")) }},
			{"publish", "page.published", func() error { return skip(e.UpdatePage(ctx, e.owner, pg.ID, PageInput{State: ptr("published")})) }},
			{"page text", "page.updated", func() error { return skip(e.UpdatePage(ctx, e.owner, pg.ID, PageInput{Body: ptr("Text")})) }},
			{"page icon", "", func() error { return skip(e.UpdatePage(ctx, e.owner, pg.ID, PageInput{Icon: ptr("star")})) }},
			{"page trash", "page.deleted", func() error { return e.DeletePage(ctx, e.owner, pg.ID, false) }},
			{"sprint", "", func() (err error) {
				sprint, err = e.CreateSprint(ctx, e.owner, e.p.ID, SprintInput{Name: ptr("S"), StartDate: ptr(day(0)), EndDate: ptr(day(1))})
				return err
			}},
			{"sprint starts", "sprint.started", func() error { return skip(e.StartSprint(ctx, e.owner, sprint.ID, nil, nil)) }},
			{"sprint closes", "sprint.closed", func() error { return skip(e.CloseSprint(ctx, e.owner, sprint.ID, "")) }},
			{"release", "", func() (err error) {
				release, err = e.CreateRelease(ctx, e.owner, e.p.ID, ReleaseInput{Name: ptr("v1")})
				return err
			}},
			{"released", "release.released", func() error {
				return skip(e.UpdateRelease(ctx, e.owner, release.ID, ReleaseInput{State: ptr("released")}))
			}},
			{"another project", "", func() error { return skip(e.CreateIssue(ctx, e.owner, other.ID, IssueInput{Title: ptr("x")})) }},
		} {
			if err := step.run(); err != nil {
				t.Fatalf("%s: %v", step.name, err)
			}
			got := e.queued(all)
			if kinds(got) != step.want {
				t.Errorf("%s sent %q, want %q", step.name, kinds(got), step.want)
			}
			for _, p := range got {
				raw := toJSON(p)
				if strings.Contains(raw, "Secret") || strings.Contains(raw, "Hello") {
					t.Errorf("%s tells what people wrote: %s", step.name, raw)
				}
				if p.ProjectKey != "NOVA" || p.WorkspaceID != e.ws.ID || p.Fields == nil {
					t.Errorf("%s: payload %s", step.name, raw)
				}
				if step.name == "two fields" && !slices.Equal(p.Fields, []string{"title", "due_date"}) {
					t.Errorf("fields %v", p.Fields)
				}
				if p.Kind == "agent.assigned" && (deref(p.Assignee) != bot.UserID || deref(p.Actor) != e.owner.UserID || p.IssueKey != is.Key) {
					t.Errorf("payload %s", raw)
				}
			}
		}
		if got := kinds(e.queued(elsewhere)); got != "issue.created" {
			t.Errorf("the webhook of the other project got %q", got)
		}
		if got := kinds(e.queued(assigned)); got != "agent.assigned" {
			t.Errorf("the webhook of the workspace got %q", got)
		}
		// Nothing leaves for one that is turned off.
		must(e.UpdateWebhook(ctx, e.admin(), all, WebhookInput{Enabled: ptr(false)}))(t)
		e.issue("Quiet", IssueInput{})
		if got := e.queued(all); len(got) != 0 {
			t.Error("a webhook that is off got something")
		}
	})
}

func TestWebhookRules(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		bot := e.agent(e.owner, "Bot")
		create := func(in WebhookInput) error {
			in.Name = ptr("Hook")
			_, _, err := e.CreateWebhook(ctx, e.admin(), e.ws.ID, in)
			return err
		}
		e.refused(create(WebhookInput{URL: ptr(nowhere), EventKinds: &[]string{}}), "invalid")
		e.refused(create(WebhookInput{URL: ptr(nowhere), EventKinds: &[]string{"x"}}), "invalid")
		e.refused(create(WebhookInput{URL: ptr(nowhere), AgentID: &bot.UserID, EventKinds: &[]string{"issue.created"}}), "invalid")
		e.refused(create(WebhookInput{URL: ptr(nowhere), AgentID: &e.owner.UserID}), "invalid")
		id, _ := e.hook(nowhere, "", "", "issue.created")
		e.refused(skip(e.UpdateWebhook(ctx, e.admin(), id, WebhookInput{AgentID: &bot.UserID})), "invalid")
		e.Cfg.AllowPrivateWebhooks = false
		e.refused(create(WebhookInput{URL: ptr(nowhere)}), "invalid")
		e.refused(skip(e.Webhooks(ctx, e.owner)), "forbidden")
	})
}

func TestWebhookDelivery(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		type request struct {
			webhookPayload
			event, delivery string
			signed          bool
		}
		var mu sync.Mutex
		var got []request
		secret, status := "", 200
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			mu.Lock()
			defer mu.Unlock()
			one := request{event: r.Header.Get("X-Kura-Event"), delivery: r.Header.Get("X-Kura-Delivery"),
				signed: r.Header.Get("X-Kura-Signature") == webhook.Sign(secret, body)}
			_ = json.Unmarshal(body, &one)
			got = append(got, one)
			w.WriteHeader(status)
		}))
		defer srv.Close()
		take := func() []request {
			t.Helper()
			e.ok(e.DeliverDue(ctx))
			mu.Lock()
			defer mu.Unlock()
			out := got
			got = nil
			return out
		}
		id, key := e.hook(srv.URL, "", "", "issue.created", "issue.updated")
		secret = key

		one, two := e.issue("One", IssueInput{}), e.issue("Two", IssueInput{})
		sent := take()
		if len(sent) != 2 || !sent[0].signed || sent[0].event != sent[0].EventID || sent[0].IssueKey != one.Key || sent[1].IssueKey != two.Key {
			t.Fatalf("sent %+v", sent)
		}
		if len(take()) != 0 {
			t.Error("a delivery was repeated")
		}

		// While the first change of an issue fails, later ones wait behind it.
		status = 500
		must(e.UpdateIssue(ctx, e.owner, one.ID, IssueInput{Title: ptr("One, changed")}))(t)
		first := take()
		if len(first) != 1 {
			t.Fatalf("%d requests to a broken receiver", len(first))
		}
		status = 204
		must(e.UpdateIssue(ctx, e.owner, one.ID, IssueInput{Title: ptr("One, again")}))(t)
		must(e.UpdateIssue(ctx, e.owner, two.ID, IssueInput{Title: ptr("Two, changed")}))(t)
		if sent = take(); len(sent) != 1 || sent[0].IssueKey != two.Key {
			t.Fatalf("sent %+v, want only the other issue", sent)
		}
		e.sql(`UPDATE webhook_deliveries SET next_attempt_at = 1 WHERE state = 'pending'`)
		if sent = take(); len(sent) != 2 || sent[0].event != first[0].event || sent[0].delivery != first[0].delivery || sent[1].SentAt < sent[0].SentAt {
			t.Fatalf("sent %+v, want both in order", sent)
		}

		// It gives up after the last retry, and a person can send it again.
		status = 500
		e.issue("Three", IssueInput{})
		tries := 0
		for range maxAttempts + 2 {
			tries += len(take())
			e.sql(`UPDATE webhook_deliveries SET next_attempt_at = 1 WHERE state = 'pending'`)
		}
		if tries != maxAttempts {
			t.Errorf("%d tries, want %d", tries, maxAttempts)
		}
		list := must(e.Deliveries(ctx, e.admin(), id, DeliveryQuery{}))(t)
		if list[0].State != "failed" || *list[0].StatusCode != 500 || list[0].LastError == "" {
			t.Errorf("the failed delivery is %+v", list[0])
		}
		status = 200
		must(e.RetryDelivery(ctx, e.admin(), list[0].ID))(t)
		if len(take()) != 1 {
			t.Error("the retry was not sent")
		}

		// A new secret counts at once.
		secret = must(e.RotateWebhookSecret(ctx, e.admin(), id))(t)
		d := must(e.TestWebhook(ctx, e.admin(), id))(t)
		if d.State != "delivered" || d.EventID != nil || len(got) != 1 || !got[0].signed || got[0].Kind != "webhook.test" {
			t.Errorf("the test answered %+v and sent %+v", d, got)
		}
	})
}

func TestAgentTakesWhatItStarts(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		one, two := e.agent(e.owner, "One"), e.agent(e.owner, "Two")
		progress := ptr(e.p.status("In Progress"))
		expect := func(what, id, want string) {
			t.Helper()
			if got := deref(e.load(id).AssigneeID); got != want {
				t.Errorf("%s: assigned to %q, want %q", what, got, want)
			}
		}
		is := e.issue("Work", IssueInput{})
		must(e.UpdateIssue(ctx, one, is.ID, IssueInput{Priority: ptr("high")}))(t)
		expect("another change", is.ID, "")
		must(e.MoveIssue(ctx, one, is.ID, MoveInput{StatusID: progress}))(t)
		expect("starting", is.ID, one.UserID)
		if got := deref(e.load(is.ID).AgentState); got != "working" {
			t.Errorf("agent state %q, want working", got)
		}
		must(e.MoveIssue(ctx, one, is.ID, MoveInput{StatusID: ptr(e.p.status("Todo"))}))(t)
		must(e.MoveIssue(ctx, two, is.ID, MoveInput{StatusID: progress}))(t)
		expect("starting what another has", is.ID, one.UserID)

		free := e.issue("Free", IssueInput{})
		must(e.UpdateIssue(ctx, one, free.ID, IssueInput{StatusID: progress, AssigneeID: ptr("")}))(t)
		expect("starting for nobody", free.ID, "")
		person := e.issue("Person", IssueInput{})
		must(e.MoveIssue(ctx, e.owner, person.ID, MoveInput{StatusID: progress}))(t)
		expect("started by a person", person.ID, "")

		expect("created as started", must(e.CreateIssue(ctx, one, e.p.ID, IssueInput{Title: ptr("New"), StatusID: progress}))(t).ID, one.UserID)
		expect("created as planned", must(e.CreateIssue(ctx, one, e.p.ID, IssueInput{Title: ptr("Later")}))(t).ID, "")
	})
}

func TestAgentHooks(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		mia := e.join("Mia Member", "member")
		one, two := e.agent(e.owner, "One"), e.agent(e.owner, "Two")
		hook, _ := e.hook(nowhere, "", one.UserID, wakeKinds...)
		name := func(a Actor) string { return "[@" + a.Name + "](/u/" + a.UserID + ")" }
		expect := func(what, want string, err error) {
			t.Helper()
			e.ok(err)
			if got := kinds(e.queued(hook)); got != want {
				t.Errorf("%s: sent %q, want %q", what, got, want)
			}
		}
		state := func(id, want string) {
			t.Helper()
			if got := deref(e.load(id).AgentState); got != want {
				t.Errorf("agent state %q, want %q", got, want)
			}
		}
		is := e.issue("Work", IssueInput{})
		expect("creating", "", nil)
		expect("assigning another agent", "", skip(e.UpdateIssue(ctx, mia, is.ID, IssueInput{AssigneeID: &two.UserID})))
		state(is.ID, "")
		// The strongest reason goes, and only once.
		expect("assigning with a mention", "agent.assigned", skip(e.UpdateIssue(ctx, mia, is.ID, IssueInput{AssigneeID: &one.UserID, Description: ptr("Ask " + name(one))})))
		state(is.ID, "queued")
		expect("a comment by a person", "comment.created", skip(e.AddComment(ctx, mia, is.ID, "", "Hi", "")))
		expect("a comment that names it", "mentioned", skip(e.AddComment(ctx, mia, is.ID, "", name(one), "")))
		expect("a comment by another agent", "", skip(e.AddComment(ctx, two, is.ID, "", "Hi", "")))
		expect("a mention by another agent", "mentioned", skip(e.AddComment(ctx, two, is.ID, "", name(one), "")))
		state(is.ID, "queued")
		expect("its own comment", "", skip(e.AddComment(ctx, one, is.ID, "", "On it "+name(one), "")))
		state(is.ID, "working")
		expect("an unrelated issue", "", skip(e.CreateIssue(ctx, mia, e.p.ID, IssueInput{Title: ptr("x")})))
		expect("a copy", "", skip(e.DuplicateIssue(ctx, mia, is.ID, nil)))
		expect("finishing", "", skip(e.MoveIssue(ctx, mia, is.ID, MoveInput{StatusID: ptr(e.p.status("Done"))})))
		state(is.ID, "")
		expect("a comment on something done", "comment.created", skip(e.AddComment(ctx, mia, is.ID, "", "Again?", "")))

		// It hears nothing about what it cannot read.
		private := e.project("Vault", "VLT")
		must(e.UpdateProject(ctx, e.owner, private.ID, ProjectInput{Visibility: ptr("private")}))(t)
		expect("a mention in a private project", "", skip(e.CreateIssue(ctx, e.owner, private.ID, IssueInput{Title: ptr("x"), Description: ptr(name(one))})))

		// Not started, and resent by a person.
		late := e.issue("Late", IssueInput{AssigneeID: &one.UserID})
		e.sql(`UPDATE issues SET agent_state_at = 1`)
		e.ok(e.MarkIdleAgents(ctx))
		state(late.ID, "not_started")
		expect("the first request", "agent.assigned", nil)
		expect("resending", "agent.assigned", skip(e.ResendAgent(ctx, mia, late.ID)))
		state(late.ID, "queued")
		e.refused(skip(e.ApproveAgent(ctx, e.owner, late.ID)), "wrong_state")

		// With approval only its owner lets it start.
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentApproval: ptr(true)}))(t)
		w := must(e.CreateIssue(ctx, mia, e.p.ID, IssueInput{Title: ptr("Ask first"), AssigneeID: &one.UserID, Description: ptr(name(one))}))(t)
		expect("assigning where approval is needed", "", nil)
		state(w.ID, "needs_approval")
		expect("a comment before approval", "", skip(e.AddComment(ctx, mia, w.ID, "", "Go on", "")))
		must(e.AddComment(ctx, one, w.ID, "", "May I?", ""))(t)
		state(w.ID, "needs_approval")
		e.refused(skip(e.ApproveAgent(ctx, mia, w.ID)), "forbidden")
		e.refused(skip(e.ResendAgent(ctx, mia, w.ID)), "wrong_state")
		expect("approving", "agent.assigned", skip(e.ApproveAgent(ctx, e.owner, w.ID)))
		expect("a comment after approval", "comment.created", skip(e.AddComment(ctx, mia, w.ID, "", "Go on", "")))
		must(e.UpdateIssue(ctx, one, late.ID, IssueInput{AssigneeID: ptr("")}))(t)
		e.queued(hook)
		must(e.UpdateIssue(ctx, one, late.ID, IssueInput{AssigneeID: &one.UserID}))(t)
		state(late.ID, "needs_approval")

		// A disabled one stays asleep.
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentApproval: ptr(false)}))(t)
		e.sql(`UPDATE users SET disabled_at = 1 WHERE id = ?`, one.UserID)
		expect("a disabled agent", "", skip(e.AddComment(ctx, mia, w.ID, "", "Hello", "")))
	})
}

// Two agents that keep naming or assigning each other come to a stop.
func TestAgentLoops(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		one, two := e.agent(e.owner, "One"), e.agent(e.owner, "Two")
		first, _ := e.hook(nowhere, "", one.UserID, wakeKinds...)
		second, _ := e.hook(nowhere, "", two.UserID, wakeKinds...)
		is := e.issue("Ping", IssueInput{})
		name := func(a Actor) string { return "[@x](/u/" + a.UserID + ")" }
		talk := func(rounds int) (a, b int) {
			for range rounds {
				must(e.AddComment(ctx, one, is.ID, "", name(two), ""))(t)
				must(e.AddComment(ctx, two, is.ID, "", name(one), ""))(t)
			}
			return len(e.queued(first)), len(e.queued(second))
		}
		if a, b := talk(wakesInARow + 5); a != wakesInARow || b != wakesInARow {
			t.Errorf("woken %d and %d times, want %d", a, b, wakesInARow)
		}
		// An assignment beyond that shows as not started, and people can resend.
		must(e.UpdateIssue(ctx, one, is.ID, IssueInput{AssigneeID: &two.UserID}))(t)
		if got := deref(e.load(is.ID).AgentState); got != "not_started" || len(e.queued(second)) != 0 {
			t.Errorf("the assignment is %q", got)
		}
		must(e.ResendAgent(ctx, e.owner, is.ID))(t)
		if len(e.queued(second)) != 1 {
			t.Error("a person could not wake it")
		}
		time.Sleep(2 * time.Millisecond)
		// A person did something in the app, so the count starts anew.
		if a, _ := talk(3); a != 3 {
			t.Errorf("woken %d times after a person came by", a)
		}
		// New issues do not get around the limit for a whole workspace.
		woken := 0
		for i := range wakesPerHour + 5 {
			must(e.CreateIssue(ctx, one, e.p.ID, IssueInput{Title: ptr(fmt.Sprint("Task ", i)), AssigneeID: &two.UserID}))(t)
			woken += len(e.queued(second))
		}
		if woken >= wakesPerHour {
			t.Errorf("woken %d times by new issues", woken)
		}
	})
}

func TestDueReminders(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		mia := e.join("Mia Member", "member")
		hook, _ := e.hook(nowhere, "", "", "issue.due", "issue.overdue")
		inbox := func(a Actor, want int) {
			t.Helper()
			if got := must(e.Notifications(ctx, a, NotificationQuery{Kind: []string{"due"}}))(t); len(got.Items) != want {
				t.Errorf("%d reminders, want %d", len(got.Items), want)
			}
		}
		is := e.issue("Soon", IssueInput{DueDate: ptr(time.Now().UTC().Format(time.DateOnly)), AssigneeID: &mia.UserID})
		e.issue("Later", IssueInput{DueDate: ptr(day(9)), AssigneeID: &mia.UserID})
		// Two servers at once, as in the moment when one takes over from the other.
		if n := race(4, func() error { return e.RemindDue(ctx) }); n != 4 {
			t.Errorf("%d of 4 runs succeeded", n)
		}
		e.ok(e.RemindDue(ctx))
		inbox(mia, 1)
		if n := e.count(`SELECT COUNT(*) FROM events WHERE kind = 'issue.due'`); n != 1 {
			t.Errorf("%d entries about one issue that is due", n)
		}
		must(e.MoveIssue(ctx, e.owner, is.ID, MoveInput{StatusID: ptr(e.p.status("Done"))}))(t)
		e.sql(`UPDATE settings SET value = '0' WHERE key = 'reminded_until'`)
		late := e.issue("Late", IssueInput{DueDate: ptr(time.Now().UTC().AddDate(0, 0, -1).Format(time.DateOnly)), AssigneeID: &mia.UserID})
		for range 2 {
			e.ok(e.RemindDue(ctx))
		}
		inbox(mia, 2)
		n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'issue.overdue'`, late.ID)
		if n != 1 {
			t.Errorf("%d entries about one overdue issue", n)
		}
		seen := map[string]int{}
		for _, p := range e.queued(hook) {
			seen[p.EventID+p.Kind]++
		}
		for id, n := range seen {
			if n != 1 {
				t.Errorf("%s was sent %d times", id, n)
			}
		}
		if len(seen) == 0 {
			t.Error("the webhook heard nothing")
		}
	})
}

// Nobody hears of their own actions, and nobody of what they cannot see.
func TestNotifications(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		e.Cfg.SMTPURL = "smtp://127.0.0.1:1"
		mia, vera := e.join("Mia Member", "member"), e.join("Vera Viewer", "viewer")
		hidden := e.join("Lara Limited", "member", e.project("Atlas", "ATL").ID)
		must(e.SetNotificationSettings(ctx, mia, NotificationSettingsInput{Email: ptr(true)}))(t)
		named := ""
		for _, a := range []Actor{mia, vera, hidden, e.owner} {
			named += "[@x](/u/" + a.UserID + ") "
		}
		is := e.issue("One", IssueInput{Description: ptr(named)})
		must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{Description: ptr(named + "more")}))(t)
		must(e.AddComment(ctx, mia, is.ID, "", "Thanks", ""))(t)
		for _, x := range []struct {
			who  Actor
			want string
		}{{mia, "mentioned"}, {vera, "comment.created mentioned"}, {hidden, ""}, {e.owner, "comment.created"}} {
			var got []string
			for _, n := range must(e.Notifications(ctx, x.who, NotificationQuery{}))(t).Items {
				got = append(got, n.Event.Kind)
			}
			if s := strings.Join(got, " "); s != x.want {
				t.Errorf("%s has %q, want %q", x.who.Name, s, x.want)
			}
		}
		if mails := e.mails(); len(mails) != 1 || mails[0].To != "mia-member@example.com" || !strings.Contains(mails[0].Text, is.ID) {
			t.Errorf("mails: %+v", mails)
		}
		e.ok(e.MarkNotifications(ctx, vera, nil, true, true))
		if got := must(e.Notifications(ctx, vera, NotificationQuery{Unread: true}))(t); got.Unread != 0 || len(got.Items) != 0 {
			t.Errorf("after reading: %+v", got)
		}
	})
}

// Repeated changes by one person are one unread entry, and one mail an hour.
func TestNotificationsJoin(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		e.Cfg.SMTPURL = "smtp://127.0.0.1:1"
		mia, ben := e.join("Mia Member", "member"), e.join("Ben Builder", "member")
		must(e.SetNotificationSettings(ctx, mia, NotificationSettingsInput{Email: ptr(true)}))(t)
		inbox := func(want ...string) []Notification {
			t.Helper()
			list := must(e.Notifications(ctx, mia, NotificationQuery{Unread: true}))(t)
			var got []string
			for _, n := range list.Items {
				got = append(got, n.Event.notificationKind()+" by "+n.Actor.Name)
			}
			if !slices.Equal(got, want) || list.Unread != len(want) {
				t.Errorf("inbox: %q (%d unread), want %q", got, list.Unread, want)
			}
			return list.Items
		}
		// mails checks the first line of each mail that is due.
		mails := func(want ...string) {
			t.Helper()
			var got []string
			for _, m := range e.mails() {
				got = append(got, strings.Split(m.Text, "\n\n")[0])
			}
			if !slices.Equal(got, want) {
				t.Errorf("mails: %q, want %q", got, want)
			}
		}
		hourLater := func() {
			e.sql(`UPDATE jobs SET run_at = run_at - 3600000`)
			e.sql(`UPDATE notification_mails SET mail_at = mail_at - 3600000`)
		}
		const mentioned, commented, status = "You were mentioned.", "There is a new comment.", "The status changed."
		named := ptr("[@x](/u/" + mia.UserID + ")")

		pg := must(e.CreatePage(ctx, e.owner, e.space(e.p.ID), NewPageInput{Title: "Guide"}))(t)
		e.ok(e.SetWatching(ctx, mia, "", pg.ID, true))
		edit := func(a Actor) {
			t.Helper()
			must(e.UpdatePage(ctx, a, pg.ID, PageInput{Body: ptr("Nobody here")}))(t)
			must(e.UpdatePage(ctx, a, pg.ID, PageInput{Body: named}))(t)
		}
		for i := range 5 {
			must(e.UpdatePage(ctx, e.owner, pg.ID, PageInput{Body: ptr(fmt.Sprint("Text ", i))}))(t)
		}
		inbox()
		for range 5 {
			edit(e.owner)
		}
		first := inbox("mentioned by Olga Owner")
		mails(mentioned)
		edit(e.owner)
		if again := inbox("mentioned by Olga Owner"); again[0].ID <= first[0].ID || again[0].Event.ID == first[0].Event.ID {
			t.Error("the entry was not updated")
		}
		edit(ben)
		must(e.AddComment(ctx, ben, "", pg.ID, "One", ""))(t)
		must(e.AddComment(ctx, ben, "", pg.ID, "Two", ""))(t)
		inbox("commented by Ben Builder", "commented by Ben Builder", "mentioned by Ben Builder", "mentioned by Olga Owner")
		mails()
		hourLater()
		mails(mentioned + "\n" + commented)

		// What was read is not mailed any more, and later news are entries of their own.
		edit(e.owner)
		e.ok(e.MarkNotifications(ctx, mia, nil, true, true))
		hourLater()
		mails()
		edit(e.owner)
		inbox("mentioned by Olga Owner")
		mails(mentioned)

		// Nobody is mailed about what they cannot see any more.
		edit(e.owner)
		must(e.UpdateMember(ctx, e.owner, e.ws.ID, mia.UserID, MemberInput{Limited: ptr(true), ProjectIDs: &[]string{}}))(t)
		hourLater()
		mails()
		must(e.UpdateMember(ctx, e.owner, e.ws.ID, mia.UserID, MemberInput{Limited: ptr(false)}))(t)
		e.ok(e.DeleteNotifications(ctx, mia, nil, false, true))

		is := e.issue("One", IssueInput{AssigneeID: &mia.UserID, Description: named})
		inbox("assigned by Olga Owner", "mentioned by Olga Owner")
		mails("You were mentioned.\nThis was assigned to you.")
		for range 3 {
			for _, name := range []string{"In Progress", "Done"} {
				must(e.MoveIssue(ctx, e.owner, is.ID, MoveInput{StatusID: ptr(e.p.status(name))}))(t)
			}
			must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{AssigneeID: ptr("")}))(t)
			must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{AssigneeID: &mia.UserID}))(t)
		}
		must(e.MoveIssue(ctx, ben, is.ID, MoveInput{StatusID: ptr(e.p.status("Todo"))}))(t)
		items := inbox("status by Ben Builder", "assigned by Olga Owner", "status by Olga Owner", "mentioned by Olga Owner")
		if len(items) == 4 && deref(items[2].Event.NewValue) != e.p.status("Done") {
			t.Error("the entry does not have the newest status")
		}
		// Another issue does not wait for this one.
		must(e.UpdateIssue(ctx, e.owner, e.issue("Two", IssueInput{}).ID, IssueInput{AssigneeID: &mia.UserID}))(t)
		mails("This was assigned to you.")
		hourLater()
		mails(status + "\nThis was assigned to you.")
	})
}

// Changing, reading and mailing at the same time do not get in each other's way.
func TestNotificationsAtOnce(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		e.Cfg.SMTPURL = "smtp://127.0.0.1:1"
		mia, ben := e.join("Mia Member", "member"), e.join("Ben Builder", "member")
		for _, a := range []Actor{mia, ben} {
			must(e.SetNotificationSettings(ctx, a, NotificationSettingsInput{Email: ptr(true)}))(t)
		}
		one, two := e.issue("One", IssueInput{AssigneeID: &mia.UserID}), e.issue("Two", IssueInput{AssigneeID: &ben.UserID})
		for _, id := range []string{one.ID, two.ID} {
			e.ok(e.SetWatching(ctx, mia, id, "", true))
			e.ok(e.SetWatching(ctx, ben, id, "", true))
		}
		rounds := 20
		if e.DB.Dialect == store.Postgres {
			rounds = 200 // only here do they run side by side
		}
		var all sync.WaitGroup
		each := func(fn func(i int) error) {
			all.Go(func() {
				for i := range rounds {
					if err := fn(i); err != nil {
						t.Error(err)
						return
					}
				}
			})
		}
		for _, id := range []string{one.ID, two.ID} {
			each(func(i int) error {
				status, assignee := e.p.status("Done"), mia.UserID
				if i%2 == 0 {
					status, assignee = e.p.status("Todo"), ben.UserID
				}
				_, err := e.UpdateIssue(ctx, e.owner, id, IssueInput{StatusID: &status, AssigneeID: &assignee})
				return err
			})
			each(func(int) error { return e.mailWaiting(ctx, plannedMail{mia.UserID, id}) })
			each(func(int) error { return e.mailWaiting(ctx, plannedMail{ben.UserID, id}) })
		}
		each(func(i int) error { return e.MarkNotifications(ctx, mia, nil, true, i%2 == 0) })
		each(func(int) error { return e.DeleteNotifications(ctx, ben, nil, true, false) })
		all.Wait()
	})
}

func TestIDAt(t *testing.T) {
	before := store.IDAt(store.Now())
	if id := store.NewID(); id < before || id > store.IDAt(store.Now()+1000) {
		t.Errorf("%s does not come after %s", id, before)
	}
}
