package contract

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

// receiver is a program that webhooks call.
type receiver struct {
	url   string
	calls chan call
}

type call struct {
	header http.Header
	raw    []byte
	body   obj
}

func newReceiver(t *testing.T) *receiver {
	t.Helper()
	l, err := listen()
	if err != nil {
		t.Fatal(err)
	}
	r := &receiver{url: "http://" + l.Addr().String() + "/hook", calls: make(chan call, 100)}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		raw, _ := io.ReadAll(req.Body)
		w.WriteHeader(204)
		r.calls <- call{header: req.Header, raw: raw}
	})}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close() })
	return r
}

// next waits for a delivery of one of the kinds and checks its form and signature.
func (r *receiver) next(t *testing.T, secret string, kinds ...string) call {
	t.Helper()
	kind := strings.Join(kinds, " or ")
	select {
	case c := <-r.calls:
		check, err := theChecker()
		if err != nil {
			t.Fatal(err)
		}
		s, err := parseShape("WebhookBody")
		if err != nil {
			t.Fatal(err)
		}
		v, problems := check.checkJSON(c.raw, s)
		reportShape(t, "webhook "+kind, problems)
		c.body, _ = v.(obj)
		if !slices.Contains(kinds, str(c.body, "kind")) {
			t.Errorf("want a delivery of %s, got %v", kind, c.body["kind"])
		}
		same(t, "X-Kura-Event", c.header.Get("X-Kura-Event"), c.body["event_id"])
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write(c.raw)
		if got := c.header.Get("X-Kura-Signature"); got != "sha256="+hex.EncodeToString(mac.Sum(nil)) {
			t.Errorf("webhook %s: the signature does not belong to the body and the secret", kind)
		}
		if ct := c.header.Get("Content-Type"); ct != "application/json" {
			t.Errorf("webhook %s: content type %q", kind, ct)
		}
		return c
	case <-time.After(15 * time.Second):
		t.Fatalf("no delivery of %s within 15 seconds", kind)
	}
	return call{}
}

// webhook makes one and returns its path and secret. It is gone after the test.
func (w *world) webhook(t *testing.T, r *receiver, more obj) (path, secret string) {
	t.Helper()
	out := w.admin.object(t, "POST", "/admin/webhooks", with(obj{"workspace_id": w.ws, "name": "Example receiver", "url": r.url}, more), "Webhook & {secret}")
	path = "/admin/webhooks/" + str(out, "id")
	t.Cleanup(func() { w.admin.must(t, "DELETE", path, nil) })
	if secret = str(out, "secret"); !strings.HasPrefix(secret, "whsec_") {
		t.Error("want a secret that starts with whsec_")
	}
	return path, secret
}

func TestWebhooks(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	r := newReceiver(t)
	p, author := w.newProject(t, nil), w.callers[member]
	path, secret := w.webhook(t, r, obj{"project_id": p["id"], "event_kinds": []string{
		"issue.created", "issue.updated", "issue.status", "issue.deleted", "comment.created", "page.published", "page.updated", "release.released"}})

	issue := author.issue(t, p, nil)
	issuePath := "/issues/" + str(issue, "id")
	got := r.next(t, secret, "issue.created").body
	same(t, "body", []any{got["workspace_id"], got["project_id"], got["project_key"], got["issue_id"], got["issue_key"], got["actor"], got["assignee"],
		got["status_id"], got["status_category"], got["fields"], got["page_id"]},
		[]any{w.ws, p["id"], p["key"], issue["id"], issue["key"], author.id, nil, issue["status_id"], "todo", []string{}, nil})
	author.issue(t, w.other, nil) // another project, not asked for

	author.must(t, "PATCH", issuePath, obj{"title": "New", "due_date": "2031-01-01", "priority": "high", "status_id": status(p, "in_progress")})
	both := map[string]obj{}
	for range 2 {
		body := r.next(t, secret, "issue.updated", "issue.status").body
		both[str(body, "kind")] = body
	}
	if both["issue.updated"] == nil || both["issue.status"] == nil {
		t.Fatal("one change of fields and status must be one issue.updated and one issue.status")
	}
	sameSet(t, "fields", texts(both["issue.updated"]["fields"]), []string{"title", "start_date", "due_date", "priority"})
	same(t, "category after the change", both["issue.status"]["status_category"], "in_progress")

	comment := author.comment(t, issuePath, "Private words")
	c := r.next(t, secret, "comment.created")
	same(t, "comment_id", c.body["comment_id"], comment["id"])
	if strings.Contains(string(c.raw), "Private words") {
		t.Error("a delivery contains text of a person")
	}
	draft := author.page(t, p, obj{"state": "draft"})
	author.must(t, "PATCH", "/pages/"+str(draft, "id"), obj{"body": "More"})
	author.must(t, "PATCH", "/pages/"+str(draft, "id"), obj{"state": "published"})
	same(t, "page_id", r.next(t, secret, "page.published").body["page_id"], draft["id"]) // nothing about the draft before
	author.must(t, "PATCH", "/pages/"+str(draft, "id"), obj{"body": "Even more"})
	same(t, "fields of a page", r.next(t, secret, "page.updated").body["fields"], []string{"body"})
	release := author.object(t, "POST", "/projects/"+str(p, "id")+"/releases", obj{"name": "1.0"}, "Release & {skipped: string[]}")
	author.must(t, "PATCH", "/releases/"+str(release, "id"), obj{"state": "released"})
	same(t, "release_id", r.next(t, secret, "release.released").body["release_id"], release["id"])
	author.must(t, "DELETE", issuePath, nil)
	r.next(t, secret, "issue.deleted")

	// Test and rotation.
	test := w.admin.object(t, "POST", path+"/test", nil, "Delivery")
	same(t, "event_id of a test", test["event_id"], nil)
	same(t, "X-Kura-Delivery", r.next(t, secret, "webhook.test").header.Get("X-Kura-Delivery"), test["id"])
	next := str(w.admin.object(t, "POST", path+"/rotate-secret", nil, "{secret}"), "secret")
	if next == secret {
		t.Error("the new secret is the old one")
	}
	secret = next
	issue = author.issue(t, p, nil)
	r.next(t, secret, "issue.created")

	w.admin.must(t, "PATCH", path, obj{"enabled": false})
	author.must(t, "PATCH", "/issues/"+str(issue, "id"), obj{"title": "Unheard"})
	w.admin.must(t, "PATCH", path, obj{"enabled": true})
	issue = author.issue(t, p, nil)
	same(t, "the first issue after switching it on", r.next(t, secret, "issue.created").body["issue_id"], issue["id"])

	for name, bad := range map[string]obj{"no kinds": {"event_kinds": []string{}}, "unknown kind": {"event_kinds": []string{"nonsense"}},
		"url": {"url": "ftp://example.com"}, "kind for an agent": {"agent_id": w.callers[agentKey].id, "event_kinds": []string{"issue.created"}}} {
		t.Run(name, func(t *testing.T) {
			w.admin.send(t, "POST", "/admin/webhooks", with(obj{"workspace_id": w.ws, "name": "Odd", "url": r.url}, bad)).refused(t, 422, "invalid")
		})
	}
	same(t, "kinds unless given", w.admin.object(t, "PATCH", path, obj{"event_kinds": []string{"agent.assigned"}}, "Webhook")["event_kinds"], []string{"agent.assigned"})
}

func TestAgentApproval(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	r := newReceiver(t)
	agent, author, boss := w.callers[agentKey], w.callers[member], w.admin // The administrator owns the agent.
	p := w.newProject(t, obj{"agent_approval": true})
	assign := func(c *client) (obj, string) {
		t.Helper()
		issue := c.issue(t, p, obj{"assignee_id": agent.id})
		return issue, "/issues/" + str(issue, "id")
	}
	// Without a webhook there is nobody to wake.
	issue, path := assign(boss)
	same(t, "state without a webhook", issue["agent_state"], nil)
	boss.send(t, "POST", path+"/agent/resend", nil).refused(t, 409, "wrong_state")
	boss.send(t, "POST", path+"/agent/approve", nil).refused(t, 409, "wrong_state")

	_, secret := w.webhook(t, r, obj{"project_id": p["id"], "agent_id": agent.id, "event_kinds": []string{"agent.assigned", "comment.created", "mentioned"}})
	issue, path = assign(boss)
	same(t, "state when the owner assigned it", issue["agent_state"], "queued")
	same(t, "issue", r.next(t, secret, "agent.assigned").body["issue_id"], issue["id"])

	issue, path = assign(author)
	same(t, "state when somebody else assigned it", issue["agent_state"], "needs_approval")
	author.comment(t, path, "[@Example agent](/u/"+agent.id+"), please")
	author.send(t, "POST", path+"/agent/approve", nil).refused(t, 403, "forbidden")
	agent.send(t, "POST", path+"/agent/approve", nil).refusedSomehow(t, 403)
	boss.send(t, "POST", path+"/agent/resend", nil).refused(t, 409, "wrong_state")
	same(t, "state after approval", boss.object(t, "POST", path+"/agent/approve", nil, "Issue")["agent_state"], "queued")
	r.next(t, secret, "agent.assigned") // nothing before the approval
	boss.send(t, "POST", path+"/agent/approve", nil).refused(t, 409, "wrong_state")

	same(t, "state after resending", author.object(t, "POST", path+"/agent/resend", nil, "Issue")["agent_state"], "queued")
	r.next(t, secret, "agent.assigned")
	agent.comment(t, path, "I am on it")
	same(t, "state after the agent did something", boss.getIssue(t, path[len("/issues/"):])["agent_state"], "working")
	author.send(t, "POST", path+"/agent/resend", nil).refused(t, 409, "wrong_state")
	author.send(t, "POST", path+"/claim", nil).refused(t, 409, "held")
	same(t, "holder", agent.object(t, "POST", path+"/claim", nil, "Claim")["already_held"].(obj)["this_key"], true)
	more := author.comment(t, path, "One more thing")
	same(t, "comment", r.next(t, secret, "comment.created").body["comment_id"], more["id"]) // nothing about the agent's own
	boss.must(t, "PATCH", path, obj{"status_id": status(p, "done")})
	same(t, "state of a finished issue", boss.getIssue(t, path[len("/issues/"):])["agent_state"], nil)

	kinds := pluck(boss.list(t, path+"/history", "Event[]"), "kind")
	for _, kind := range []string{"agent.approval_needed", "agent.assigned"} {
		if !slices.Contains(kinds, kind) {
			t.Errorf("the history has no %s, only %v", kind, kinds)
		}
	}
	_, path = assign(author)
	author.must(t, "PATCH", path, obj{"assignee_id": ""})
	same(t, "state after declining", boss.getIssue(t, path[len("/issues/"):])["agent_state"], nil)
	agent.send(t, "POST", path+"/claim", nil).refused(t, 409, "approval_needed")
	author.send(t, "POST", path+"/agent/take-back", nil).refused(t, 409, "wrong_state")
	_, path = assign(author)
	same(t, "assignee after taking it back", author.object(t, "POST", path+"/agent/take-back", nil, "Issue")["assignee_id"], nil)
}

func TestQuestion(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	agent, person := w.callers[agentKey], w.callers[member]
	path, one := w.question(t)
	same(t, "state of the issue", person.getIssue(t, path[len("/issues/"):])["agent_state"], "waiting")
	person.send(t, "POST", path+"/questions", whichOne).refused(t, 403, "forbidden")
	agent.send(t, "POST", path+"/questions", whichOne).refused(t, 409, "question_open")
	agent.send(t, "POST", "/questions/"+one+"/answer", obj{"answer": "Red"}).refused(t, 403, "session_required")
	person.send(t, "POST", "/questions/"+one+"/withdraw", nil).refused(t, 403, "forbidden")
	answered := person.object(t, "POST", "/questions/"+one+"/answer", obj{"answer": "Green"}, "Question")
	same(t, "answer", []any{answered["state"], answered["answer"], answered["answered_by"]}, []any{"answered", "Green", person.id})
	person.send(t, "POST", "/questions/"+one+"/answer", obj{"answer": "Red"}).refused(t, 409, "wrong_state")
	issue := person.getIssue(t, path[len("/issues/"):])
	same(t, "the issue", []any{issue["agent_state"], issue["question"].(obj)["id"], issue["comment_count"]}, []any{"working", one, 1})
	two := agent.object(t, "POST", path+"/questions", whichOne, "Question")
	same(t, "taken back", agent.object(t, "POST", "/questions/"+str(two, "id")+"/withdraw", nil, "Question")["state"], "withdrawn")
	// Standalone question endpoints: ask without an issue, read, and mark seen.
	projID := str(w.proj, "id")
	alone := agent.object(t, "POST", "/projects/"+projID+"/questions", obj{"body": "Standalone?", "options": []string{"Red", "Blue"}, "to_user_id": person.id}, "Question")
	aloneID := str(alone, "id")
	same(t, "standalone question read", person.object(t, "GET", "/questions/"+aloneID, nil, "Question")["id"], aloneID)
	seen := person.object(t, "POST", "/questions/"+aloneID+"/seen", nil, "Question")
	if seen["seen_at"] == nil || seen["seen_by"] != person.id {
		t.Errorf("expected seen_at/seen_by set for %s, got %+v", person.id, seen)
	}
}

// TestPlanOfAgent covers an agent that has to hand in a plan first, with the tools that it uses.
func TestPlanOfAgent(t *testing.T) {
	w := getWorld(t)
	agent, person := w.callers[agentKey], w.callers[member]
	p := w.newProject(t, nil)
	kind := objects(p["types"])[slices.IndexFunc(objects(p["types"]), func(x obj) bool { return x["level"] == "standard" })]
	w.admin.must(t, "PATCH", "/types/"+str(kind, "id"), obj{"plan_first": true})
	ref := str(w.admin.issue(t, p, nil), "key")
	m := agent.tools(t, "http")
	state := func(tool string) any { return m.use(t, tool, obj{"task_id": ref})["plan"].(obj)["state"] }
	same(t, "before", state("get_task"), "needed")
	claimed := m.use(t, "claim_task", obj{"task_id": ref})["task"].(obj)
	same(t, "a claim", claimed["plan"].(obj)["state"], "needed")
	m.refused(t, "plan_needed", "update_task_status", obj{"task_id": ref, "status": "Done"})

	hand := func(text string) string {
		m.use(t, "ask_question", obj{"task_id": ref, "plan": text})
		same(t, "handed in", state("get_task"), "waiting")
		return str(person.getIssue(t, ref)["plan"].(obj), "id")
	}
	first := hand("1. Guess")
	agent.send(t, "POST", "/questions/"+first+"/approve", obj{}).refused(t, 403, "session_required")
	person.object(t, "POST", "/questions/"+first+"/send-back", obj{"text": "Measure first"}, "Question")
	back := m.use(t, "get_task", obj{"task_id": ref})["plan"].(obj)
	same(t, "sent back", []any{back["state"], back["plan"], back["answer"]}, []any{"sent_back", "1. Guess", "Measure first"})
	m.refused(t, "plan_needed", "update_task_status", obj{"task_id": ref, "status": "Done"})
	person.object(t, "POST", "/questions/"+hand("1. Measure")+"/approve", obj{}, "Question")
	same(t, "approved", state("get_task"), "approved")
	same(t, "what it does", m.use(t, "update_task", obj{"task_id": ref, "doing": "Measuring"})["doing"], "Measuring")
	m.use(t, "update_task_status", obj{"task_id": ref, "status": "Done"})
}

// TestStopThroughTools covers an agent that is stopped: it can read and leave a note.
func TestStopThroughTools(t *testing.T) {
	w := getWorld(t)
	agent, person := w.callers[agentKey], w.callers[member]
	ref := str(w.admin.issue(t, w.proj, nil), "key")
	m := agent.tools(t, "http")
	m.use(t, "claim_task", obj{"task_id": ref})
	person.object(t, "POST", "/issues/"+ref+"/agent/stop", nil, "Issue")
	if text := m.refused(t, "stopped", "update_task", obj{"task_id": ref, "title": "Mine"}); !strings.Contains(text, ref) || !strings.Contains(text, "handover") {
		t.Errorf("the refusal does not say what to do: %s", text)
	}
	m.refused(t, "stopped", "create_task_comment", obj{"task_id": ref, "body": "But"})
	m.refused(t, "stopped", "claim_task", obj{"task_id": ref})
	same(t, "who stopped it", []any{m.use(t, "get_task", obj{"task_id": ref})["stopped"].(obj)["by"], person.getIssue(t, ref)["stop"].(obj)["by"]},
		[]any{person.object(t, "GET", "/me", nil, answerOf("GET /me"))["name"], person.id})
	m.use(t, "update_task", obj{"task_id": ref, "handover": obj{"done": "Half"}})
	same(t, "a note", person.getIssue(t, ref)["stop"].(obj)["handover"], true)
}

// TestAgentRun covers what the program of an agent says about its work.
func TestAgentRun(t *testing.T) {
	w := getWorld(t)
	agent, person := w.callers[agentKey], w.callers[member]
	path := "/issues/" + str(w.admin.issue(t, w.proj, nil), "id")
	agent.must(t, "POST", path+"/claim", nil)
	run := agent.object(t, "PATCH", path+"/run", obj{"line": "Writing the tests", "url": "https://sessions.example.com/1"}, "AgentRun")
	same(t, "the line", []any{run["agent_id"], run["line"], run["url"], run["result"]}, []any{agent.id, "Writing the tests", "https://sessions.example.com/1", nil})
	person.send(t, "PATCH", path+"/run", obj{"line": "Mine"}).refused(t, 403, "forbidden")
	same(t, "the run of the issue", person.getIssue(t, path[len("/issues/"):])["run"].(obj)["id"], run["id"])
}

// TestTokensOfRun covers deprecated PUT /usage, which accepts valid requests without storing them.
func TestTokensOfRun(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	agent, person := w.callers[agentKey], w.callers[member]
	path, run := w.run(t)
	runs := func() obj { return person.list(t, path+"/runs", "AgentRun[]")[0] }
	same(t, "before a report", runs()["usage"], nil)
	const answer = "{saved: int, refused: id[]}"
	got := agent.object(t, "PUT", "/usage", usageOf(run, 1200), answer)
	same(t, "saved", num(got, "saved"), 0)
	same(t, "refused", got["refused"], []any{})
	same(t, "after deprecated PUT /usage", runs()["usage"], nil)
	wrong := usageOf(run, 1)
	wrong["session"] = "what I typed"
	agent.send(t, "PUT", "/usage", wrong).refused(t, 422, "invalid")
	wrong["session"] = strings.Repeat("a", 70_000)
	agent.send(t, "PUT", "/usage", wrong).refused(t, 413, "too_large")
}
