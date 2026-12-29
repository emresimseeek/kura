package contract

import (
	"slices"
	"testing"
)

func TestEmailVerification(t *testing.T) {
	t.Parallel()
	box := newMailbox(t)
	s := ownServer(t, map[string]string{"KURA_SMTP_URL": "smtp://" + box.addr, "KURA_SMTP_FROM": "kura@example.com"})
	c := s.client("first person")
	same(t, "email_verified of a new account", c.setup(t, "ada@example.com")["email_verified"], false)
	nobody := s.client("nobody")
	verify := func(link string) {
		nobody.send(t, "POST", "/auth/verify-email", obj{"token": tokenIn(link)}).want(t, 204)
	}
	first := box.link(t, "ada@example.com", s.url+"/verify-email")
	c.send(t, "POST", "/me/verify-email", nil).want(t, 204)
	box.link(t, "ada@example.com", s.url+"/verify-email")
	verify(first)
	same(t, "email_verified", c.object(t, "GET", "/me", nil, "Account")["email_verified"], true)
	nobody.send(t, "POST", "/auth/verify-email", obj{"token": tokenIn(first)}).refused(t, 410, "expired")

	// A new address counts once its link is opened, and needs the password.
	c.send(t, "PATCH", "/me", obj{"email": "new@example.com"}).refused(t, 403, "bad_password")
	out := c.object(t, "PATCH", "/me", obj{"email": "new@example.com", "password": password}, "Account")
	same(t, "address before opening the link", []any{out["email"], out["pending_email"]}, []any{"ada@example.com", "new@example.com"})
	verify(box.link(t, "new@example.com", s.url+"/verify-email"))
	out = c.object(t, "GET", "/me", nil, "Account")
	same(t, "address after opening the link", []any{out["email"], out["pending_email"], out["email_verified"]}, []any{"new@example.com", nil, true})

	// Invitations are mailed, and with verification required nobody else gets in without it.
	ws := str(c.list(t, "/workspaces", "Workspace[]")[0], "id")
	c.object(t, "POST", "/workspaces/"+ws+"/invitations", obj{"email": "bob@example.com", "role": "member"}, "Invitation & {url}")
	invite := box.link(t, "bob@example.com", s.url+"/invite/")
	c.object(t, "PATCH", "/admin/settings", obj{"require_email_verification": true}, settings)
	bob := s.client("bob")
	bob.send(t, "POST", "/auth/register", obj{"name": "Bob", "email": "bob@example.com", "password": password, "invite": tokenIn(invite)}).refused(t, 403, "email_unverified")
	bob.login(t, "bob@example.com", password, "").refused(t, 403, "email_unverified")
	verify(box.link(t, "bob@example.com", s.url+"/verify-email"))
	bob.login(t, "bob@example.com", password, "").want(t, 200).decode(t, "Account")
	same(t, "workspaces of someone who registered with an invitation", pluck(bob.list(t, "/workspaces", "Workspace[]"), "id"), []string{ws})
}

func TestOwnInvitations(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	guest := w.register(t, w.ws2, "guest", "member")
	accepted, declined := w.spareWorkspace(t), w.ws
	w.invite(t, accepted, guest.email, "viewer")
	w.invite(t, declined, guest.email, "member")
	shape := answerOf("GET /me/invitations")
	same(t, "invitations before the address is verified", guest.list(t, "/me/invitations", shape), []obj(nil))
	w.admin.object(t, "PATCH", "/admin/users/"+guest.id, obj{"email_verified": true}, "AdminUser")
	list := guest.list(t, "/me/invitations", shape)
	if len(list) != 2 {
		t.Fatalf("want two invitations, got %d", len(list))
	}
	byName := func(name string) string { return str(find(list, "workspace_name", name), "id") }
	w.callers[member].send(t, "POST", "/me/invitations/"+byName("Example")+"/accept", nil).refused(t, 404, "not_found")
	out := guest.object(t, "POST", "/me/invitations/"+byName("Spare")+"/accept", nil, "Workspace")
	same(t, "accepted workspace", []any{out["id"], out["role"]}, []any{accepted, "viewer"})
	guest.send(t, "POST", "/me/invitations/"+byName("Example")+"/decline", nil).want(t, 204)
	same(t, "invitations left", guest.list(t, "/me/invitations", shape), []obj(nil))
	guest.send(t, "GET", "/workspaces/"+declined+"/members", nil).refused(t, 404, "not_found")
}

func TestDeleteAccount(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	c := w.register(t, w.ws, "person", "member")
	key := c.key(t, "key", obj{})
	issue := "/issues/" + str(c.issue(t, w.other, nil), "id")
	c.comment(t, issue, "Still here")
	c.send(t, "POST", "/me/delete", obj{"password": "wrong"}).refused(t, 403, "bad_password")

	// The only owner of a workspace has to hand it over first.
	ws := str(c.object(t, "POST", "/workspaces", obj{"name": "Mine"}, "Workspace"), "id")
	c.send(t, "POST", "/me/delete", obj{"password": password}).refused(t, 409, "last_owner")
	c.send(t, "DELETE", "/workspaces/"+ws, nil).want(t, 204)
	old := *c
	c.send(t, "POST", "/me/delete", obj{"password": password}).want(t, 204)
	if c.cookie != nil {
		t.Error("deleting the account did not clear the cookie")
	}
	if old.signedIn(t) {
		t.Error("the session of a deleted account still works")
	}
	key.send(t, "GET", "/me", nil).refused(t, 401, "bad_key")
	comments := w.admin.list(t, issue+"/comments", "Comment[]")
	same(t, "comment of a deleted account", []any{comments[0]["body"], comments[0]["author_id"]}, []any{"Still here", nil})
	w.admin.send(t, "POST", "/me/delete", obj{"password": password}).refused(t, 409, "last_admin")
}

func TestNotificationRules(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	c := w.register(t, w.ws, "person", "member")
	path := "/me/notification-settings/workspaces/" + w.ws
	ids := []string{str(w.other, "id")}
	rule := c.object(t, "PUT", path, obj{"enabled": true, "email": false, "project_ids": ids}, "NotificationRule")
	same(t, "rule", rule, obj{"workspace_id": w.ws, "enabled": true, "email": false, "project_ids": ids})
	same(t, "rules in the settings", c.object(t, "GET", "/me/notification-settings", nil, answerOf("GET /me/notification-settings"))["workspaces"], []any{rule})
	c.send(t, "PUT", path, obj{"enabled": true, "email": false, "project_ids": []string{str(w.proj, "id")}}).refused(t, 404, "not_found")

	// A rule that silences the workspace keeps the inbox empty.
	inbox := func() []obj {
		return objects(c.object(t, "GET", "/me/notifications?workspace_id="+w.ws, nil, answerOf("GET /me/notifications"))["items"])
	}
	c.object(t, "PUT", path, obj{"enabled": false, "email": false, "project_ids": nil}, "NotificationRule")
	w.admin.issue(t, w.other, obj{"assignee_id": c.id})
	if len(inbox()) > 0 {
		t.Error("a silenced workspace still notifies")
	}
	c.send(t, "DELETE", path, nil).want(t, 204)
	w.admin.issue(t, w.other, obj{"assignee_id": c.id})
	if len(inbox()) != 1 {
		t.Error("no notification after the rule was removed")
	}
}

// TestInbox: who is told, the filters, and reading and removing.
func TestInbox(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	c, author := w.register(t, w.ws, "person", "member"), w.callers[member]
	shape := answerOf("GET /me/notifications")
	inbox := func(query string) obj { return c.object(t, "GET", "/me/notifications"+query, nil, shape) }
	kinds := func(query string) []string {
		var out []string
		for _, n := range objects(inbox(query)["items"]) {
			out = append(out, str(n, "event", "kind"))
		}
		return out
	}
	issue := author.issue(t, w.other, obj{"assignee_id": c.id})
	path := "/issues/" + str(issue, "id")
	c.must(t, "PATCH", path, obj{"priority": "low"}) // nobody is told of their own actions
	mentionCM := author.comment(t, path, "Look here, [@Example person](/u/"+c.id+")")
	plainCM := author.comment(t, path, "And here")
	author.must(t, "PATCH", path, obj{"status_id": status(w.other, "done")})

	all := inbox("")
	same(t, "unread", num(all, "unread"), len(objects(all["items"])))
	same(t, "actor", str(objects(all["items"])[0], "actor", "id"), author.id)
	same(t, "key", objects(all["items"])[0]["key"], issue["key"])
	same(t, "kind=mentioned", kinds("?kind=mentioned"), []string{"mentioned"})
	same(t, "kind=commented", kinds("?kind=commented"), []string{"comment.created"})
	mentionedItem := objects(inbox("?kind=mentioned")["items"])[0]
	same(t, "mentioned comment_id", mentionedItem["comment_id"], mentionCM["id"])
	same(t, "mentioned comment_body", mentionedItem["comment_body"], "Look here, [@Example person](/u/"+c.id+")")
	commentedItem := objects(inbox("?kind=commented")["items"])[0]
	same(t, "commented comment_id", commentedItem["comment_id"], plainCM["id"])
	same(t, "commented comment_body", commentedItem["comment_body"], "And here")
	author.object(t, "PATCH", "/comments/"+str(plainCM, "id"), obj{"body": "Edited here"}, "Comment")
	editedItem := objects(inbox("?kind=commented")["items"])[0]
	same(t, "edited comment_body", editedItem["comment_body"], "Edited here")
	if editedItem["comment_edited_at"] == nil {
		t.Error("edited comment notification missing comment_edited_at")
	}
	author.send(t, "DELETE", "/comments/"+str(plainCM, "id"), nil).want(t, 204)
	deletedItem := objects(inbox("?kind=commented")["items"])[0]
	same(t, "deleted comment_deleted", deletedItem["comment_deleted"], true)
	if deletedItem["comment_body"] != nil {
		t.Errorf("deleted comment notification kept comment_body: %v", deletedItem["comment_body"])
	}
	byOther := inbox("?project_id=" + str(w.other, "id"))
	same(t, "project_id unread", num(byOther, "unread"), len(objects(all["items"])))
	byMissing := inbox("?project_id=nonexistent")
	same(t, "missing project_id unread", num(byMissing, "unread"), 0)
	same(t, "missing project_id items", len(objects(byMissing["items"])), 0)
	if got := kinds("?kind=assigned,status"); len(got) != 2 {
		t.Errorf("kind=assigned,status: want two, got %v", got)
	}
	n := len(objects(all["items"]))
	newest := objects(all["items"])[0]
	if got := objects(inbox("?before=" + str(newest, "id") + "&limit=1")["items"]); len(got) != 1 || got[0]["id"] != objects(all["items"])[1]["id"] {
		t.Error("before and limit do not give the second newest")
	}

	read := func(body obj) { t.Helper(); c.send(t, "POST", "/me/notifications/read", body).want(t, 204) }
	read(obj{"ids": []any{newest["id"]}})
	same(t, "unread after reading one", num(inbox("?unread=true"), "unread"), n-1)
	same(t, "items with unread=true", len(objects(inbox("?unread=true")["items"])), n-1)
	read(obj{"ids": []any{newest["id"]}, "read": false})
	same(t, "unread after marking it as unread", num(inbox(""), "unread"), n)
	w.admin.send(t, "DELETE", "/me/notifications?ids="+str(newest, "id"), nil).want(t, 204)
	same(t, "items after somebody else deleted one", len(objects(inbox("")["items"])), n)
	c.send(t, "DELETE", "/me/notifications?ids="+str(newest, "id"), nil).want(t, 204)
	if slices.Contains(pluck(objects(inbox("")["items"]), "id"), str(newest, "id")) {
		t.Error("a deleted notification is still there")
	}
	read(obj{"all": true})
	same(t, "unread after reading all", num(inbox(""), "unread"), 0)
	c.send(t, "DELETE", "/me/notifications", nil).want(t, 204)
	same(t, "items after deleting none in particular", len(objects(inbox("")["items"])), n-1)
	c.send(t, "DELETE", "/me/notifications?read=true", nil).want(t, 204)
	same(t, "items after deleting those already read", len(objects(inbox("")["items"])), 0)
	c.send(t, "GET", "/me/notifications?kind=nonsense", nil).refused(t, 422, "invalid")
}
