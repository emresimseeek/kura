package contract

import (
	"slices"
	"strings"
	"testing"
)

func TestConversations(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	ada := w.register(t, w.ws, "Ada "+letters(4), "member")
	ben := w.register(t, w.ws, "Ben "+letters(4), "member")
	cleo := w.register(t, w.ws, "Cleo "+letters(4), "member")
	p := w.newProject(t, nil)
	other := w.newProject(t, nil)
	asker := w.program(t, ada, "asks")

	qID := str(asker.object(t, "POST", "/projects/"+str(p, "id")+"/questions", obj{
		"body": "Which port " + letters(4) + "?", "options": []string{"8080", "9090"}, "to_user_id": ben.id,
	}, "Question"), "id")

	// Success: recipient sees it in you, asker sees it in others, and can read a message conversation.
	benList := ben.object(t, "GET", "/workspaces/"+w.ws+"/conversations?tab=you", nil, "ConversationList")
	benIDs := pluck(objects(benList["items"]), "id")
	if !slices.Contains(benIDs, qID) {
		t.Fatalf("expected %s in ben you list, got %v", qID, benIDs)
	}
	is := ada.issue(t, p, nil)
	agentA, agentB := asker.id, ben.id
	if agentA > agentB {
		agentA, agentB = agentB, agentA
	}
	ben.object(t, "GET", "/conversations/m:"+str(is, "id")+":"+agentA+":"+agentB, nil, "ConversationMessagesPage")
	adaList := ada.object(t, "GET", "/workspaces/"+w.ws+"/conversations?tab=others", nil, "ConversationList")
	adaIDs := pluck(objects(adaList["items"]), "id")
	if !slices.Contains(adaIDs, qID) {
		t.Fatalf("expected %s in ada others list, got %v", qID, adaIDs)
	}

	// An admin of the workspace finds it by who asked whom. Members and agents do not get that tab.
	boss := w.register(t, w.ws, "Boss "+letters(4), "admin")
	all := "/workspaces/" + w.ws + "/conversations?tab=all&from=" + ada.id + "&to=" + ben.id
	if got := pluck(objects(boss.object(t, "GET", all, nil, "ConversationList")["items"]), "id"); !slices.Equal(got, []string{qID}) {
		t.Fatalf("the admin found %v, want %s", got, qID)
	}
	boss.object(t, "GET", "/questions/"+qID, nil, "Question")
	cleo.send(t, "GET", all, nil).refused(t, 403, "forbidden")
	w.program(t, boss, "looks").send(t, "GET", all, nil).refused(t, 403, "forbidden")
	cleo.send(t, "GET", "/questions/"+qID, nil).refused(t, 404, "not_found")

	// Wrong input.
	badTab := ben.send(t, "GET", "/workspaces/"+w.ws+"/conversations?tab=invalid", nil)
	badTab.refused(t, 422, "invalid")
	if !strings.Contains(string(badTab.body), "admins of the workspace") {
		t.Errorf("unknown tab refusal should note all is admin-only, got %s", badTab.body)
	}
	ben.send(t, "GET", "/workspaces/"+w.ws+"/conversations?limit=500", nil).refused(t, 422, "invalid")
	ben.send(t, "GET", "/workspaces/"+w.ws+"/conversations?before=not-valid", nil).refused(t, 422, "invalid")

	// No access: third person, limited key, unknown/forbidden conversation IDs answer 404.
	cleoList := cleo.object(t, "GET", "/workspaces/"+w.ws+"/conversations?tab=others", nil, "ConversationList")
	if slices.Contains(pluck(objects(cleoList["items"]), "id"), qID) {
		t.Fatalf("standalone question leaked to third person")
	}
	limited := ben.key(t, persona("limited"), obj{"scopes": []string{"read"}, "project_ids": []string{str(other, "id")}})
	limList := limited.object(t, "GET", "/workspaces/"+w.ws+"/conversations?tab=you", nil, "ConversationList")
	if slices.Contains(pluck(objects(limList["items"]), "id"), qID) {
		t.Fatalf("limited key saw question outside its projects")
	}
	cleo.send(t, "GET", "/conversations/m:missing:a:b", nil).refused(t, 404, "not_found")
	cleo.send(t, "GET", "/conversations/"+qID, nil).refused(t, 404, "not_found")
}
