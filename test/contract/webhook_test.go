package contract

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// receiver is a program that webhooks call.
type receiver struct {
	url    string
	status atomic.Int32
	calls  chan call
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
	r.status.Store(204)
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		raw, _ := io.ReadAll(req.Body)
		w.WriteHeader(int(r.status.Load()))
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

func (r *receiver) quiet(t *testing.T, after string) {
	t.Helper()
	select {
	case c := <-r.calls:
		t.Errorf("a delivery after %s: %s", after, c.raw)
	case <-time.After(1500 * time.Millisecond):
	}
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
	sameSet(t, "fields", texts(both["issue.updated"]["fields"]), []string{"title", "due_date", "priority"})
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
	release := author.object(t, "POST", "/projects/"+str(p, "id")+"/releases", obj{"name": "1.0"}, "Release")
	author.must(t, "PATCH", "/releases/"+str(release, "id"), obj{"state": "released"})
	same(t, "release_id", r.next(t, secret, "release.released").body["release_id"], release["id"])
	author.must(t, "DELETE", issuePath, nil)
	r.next(t, secret, "issue.deleted")

	// Test, rotation, a failure and its repetition.
	test := w.admin.object(t, "POST", path+"/test", nil, "Delivery")
	same(t, "event_id of a test", test["event_id"], nil)
	same(t, "X-Kura-Delivery", r.next(t, secret, "webhook.test").header.Get("X-Kura-Delivery"), test["id"])
	next := str(w.admin.object(t, "POST", path+"/rotate-secret", nil, "{secret}"), "secret")
	if next == secret {
		t.Error("the new secret is the old one")
	}
	secret = next
	r.status.Store(500)
	issue = author.issue(t, p, nil)
	failed := r.next(t, secret, "issue.created")
	id := failed.header.Get("X-Kura-Delivery")
	var delivery obj
	eventually(t, "the failure in the list", 5*time.Second, func() bool {
		delivery = find(w.admin.list(t, path+"/deliveries", "Delivery[]"), "id", id)
		return num(delivery, "status_code") == 500
	})
	same(t, "failed delivery", []any{num(delivery, "attempts"), delivery["delivered_at"], delivery["event_id"]}, []any{1, nil, failed.body["event_id"]})
	r.status.Store(204)
	w.admin.object(t, "POST", "/admin/deliveries/"+id+"/retry", nil, "Delivery")
	again := r.next(t, secret, "issue.created")
	if string(again.raw) != string(failed.raw) || again.header.Get("X-Kura-Delivery") != id {
		t.Error("a repeated delivery must be the same as the first")
	}
	eventually(t, "the success in the list", 5*time.Second, func() bool {
		return find(w.admin.list(t, path+"/deliveries", "Delivery[]"), "id", id)["delivered_at"] != nil
	})

	w.admin.must(t, "PATCH", path, obj{"enabled": false})
	author.must(t, "PATCH", "/issues/"+str(issue, "id"), obj{"title": "Unheard"})
	r.quiet(t, "switching the webhook off")

	for name, bad := range map[string]obj{"no kinds": {"event_kinds": []string{}}, "unknown kind": {"event_kinds": []string{"nonsense"}},
		"url": {"url": "ftp://example.com"}, "kind for an agent": {"agent_id": w.callers[agentKey].id, "event_kinds": []string{"issue.created"}}} {
		t.Run(name, func(t *testing.T) {
			w.admin.send(t, "POST", "/admin/webhooks", with(obj{"workspace_id": w.ws, "name": "Odd", "url": r.url}, bad)).refused(t, 422, "invalid")
		})
	}
	same(t, "kinds unless given", w.admin.object(t, "PATCH", path, obj{"event_kinds": []string{"agent.assigned"}}, "Webhook")["event_kinds"], []string{"agent.assigned"})
}

func TestAgentApproval(t *testing.T) {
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
	r.quiet(t, "an assignment that waits for approval")
	author.send(t, "POST", path+"/agent/approve", nil).refused(t, 403, "forbidden")
	agent.send(t, "POST", path+"/agent/approve", nil).refusedSomehow(t, 403)
	boss.send(t, "POST", path+"/agent/resend", nil).refused(t, 409, "wrong_state")
	same(t, "state after approval", boss.object(t, "POST", path+"/agent/approve", nil, "Issue")["agent_state"], "queued")
	r.next(t, secret, "agent.assigned")
	boss.send(t, "POST", path+"/agent/approve", nil).refused(t, 409, "wrong_state")

	same(t, "state after resending", author.object(t, "POST", path+"/agent/resend", nil, "Issue")["agent_state"], "queued")
	r.next(t, secret, "agent.assigned")
	agent.comment(t, path, "I am on it")
	same(t, "state after the agent did something", boss.getIssue(t, path[len("/issues/"):])["agent_state"], "working")
	r.quiet(t, "a comment of the agent itself")
	author.send(t, "POST", path+"/agent/resend", nil).refused(t, 409, "wrong_state")
	author.comment(t, path, "One more thing")
	r.next(t, secret, "comment.created")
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
}
