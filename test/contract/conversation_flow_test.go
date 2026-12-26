package contract

import (
	"slices"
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

	// Wrong input.
	ben.send(t, "GET", "/workspaces/"+w.ws+"/conversations?tab=invalid", nil).refused(t, 422, "invalid")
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
