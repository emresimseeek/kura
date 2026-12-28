package contract

import (
	"slices"
	"strings"
	"testing"
)

// program connects a program of c, which works in the name of c.
func (w *world) program(t *testing.T, c *client, name string) *client {
	t.Helper()
	agent := str(c.object(t, "POST", "/workspaces/"+w.ws+"/agents", obj{"name": name + " " + letters(4)}, "Member"), "user", "id")
	return c.key(t, persona(name), obj{"user_id": agent, "scopes": []string{"read", "write"}})
}

// waker is the hook of a program: its key can ask whether something waits, and nothing else.
func (w *world) waker(t *testing.T, owner, program *client) *client {
	t.Helper()
	keys := owner.list(t, "/me/api-keys?user_id="+program.id, "ApiKey[]")
	made := owner.object(t, "POST", "/me/api-keys/"+str(keys[0], "id")+"/wake-key", nil, "WakeKeyCreated")
	hook := program.srv.client("hook of " + program.name)
	hook.token = str(made, "token")
	return hook
}

// woken says what wakes the session now, without waiting for more.
func (c *client) woken(t *testing.T, session, repo string) []string {
	t.Helper()
	const shape = "{items: {id, kind: string, key?: string, project_id?: id, other_project?: string}[], count: int, questions: int, plans: int, news: int, replaced?: boolean}"
	body := obj{"session_id": session, "wait_seconds": 0}
	if repo != "" {
		body["repo"] = repo
	}
	return pluck(objects(c.object(t, "POST", "/wake/poll", body, shape)["items"]), "id")
}

// TestQuestionBetweenTwoPrograms goes the whole way of a question that has no issue:
// the program of one person asks another person, whose program asks back once, gets the
// reply and answers. The programs use nothing but the tools.
func TestQuestionBetweenTwoPrograms(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	ada, ben, cleo := w.register(t, w.ws, "Ada "+letters(4), "member"), w.register(t, w.ws, "Ben "+letters(4), "member"), w.register(t, w.ws, "Cleo "+letters(4), "member")
	p := w.newProject(t, nil)
	repo := "example.test/harbour/" + strings.ToLower(letters(6))
	w.admin.object(t, "POST", "/projects/"+str(p, "id")+"/repo-addresses", obj{"address": repo}, "ProjectRepoAddress")
	asker, answerer, stranger := w.program(t, ada, "asks"), w.program(t, ben, "answers"), w.program(t, cleo, "strange")
	a, b, c := asker.tools(t, "http"), answerer.tools(t, "http"), stranger.tools(t, "http")

	hookA, hookB, hookC := w.waker(t, ada, asker), w.waker(t, ben, answerer), w.waker(t, cleo, stranger)
	hookB.send(t, "GET", "/me", nil).refused(t, 401, "bad_key")

	secret := "Which harbour " + letters(6)
	id := str(a.use(t, "ask_question", obj{"project": str(p, "key"), "question": secret + "?", "options": []string{"North", "South"}, "to": "Example " + ben.name}), "question", "id")
	// The hook of the asker tells which session asked. It works in the folder of something else.
	const elsewhere = "example.test/other/repo"
	hookA.must(t, "POST", "/wake/wrote", obj{"session_id": "desk", "repo": elsewhere, "question_id": id})
	hookA.send(t, "POST", "/wake/wrote", obj{"session_id": "desk"}).refused(t, 422, "invalid")
	hookC.send(t, "POST", "/wake/wrote", obj{"session_id": "desk", "question_id": id}).refused(t, 404, "not_found")
	asker.send(t, "POST", "/wake/wrote", obj{"session_id": "desk", "question_id": id}).refused(t, 401, "bad_key")
	// Claim reporting binds only the connection that holds the issue.
	claimedIssue := w.admin.object(t, "POST", "/projects/"+str(p, "id")+"/issues", obj{"title": "Claimed " + letters(4)}, "IssueDetail & {sub_issues: {id, key, title, status_id}[], left_out: LeftOut[]}")
	claimedID := str(claimedIssue, "id")
	asker.must(t, "POST", "/issues/"+claimedID+"/claim", nil)
	hookA.must(t, "POST", "/wake/wrote", obj{"session_id": "holder", "repo": elsewhere, "task_id": claimedID, "claim": true})
	hookA.send(t, "POST", "/wake/wrote", obj{"session_id": "holder", "question_id": id, "claim": true}).refused(t, 422, "invalid")
	hookC.send(t, "POST", "/wake/wrote", obj{"session_id": "holder", "task_id": claimedID, "claim": true}).refused(t, 404, "not_found")
	asker.send(t, "POST", "/wake/wrote", obj{"session_id": "holder", "task_id": claimedID, "claim": true}).refused(t, 401, "bad_key")
	needs := func(who *client) []string {
		t.Helper()
		return append([]string{}, pluck(objects(who.object(t, "GET", "/workspaces/"+w.ws+"/needs-you", nil, "NeedsYou")["questions"]), "id")...)
	}
	same(t, "what waits for the named person", needs(ben), []string{id})
	same(t, "what waits for the asker", needs(ada), []string{})
	same(t, "what waits for a third member", needs(cleo), []string{})
	same(t, "what wakes without a repo", hookB.woken(t, "no-repo", ""), []string{})
	same(t, "what wakes an unrelated repo", hookB.woken(t, "wrong", elsewhere), []string{})
	same(t, "what wakes the other side", hookB.woken(t, "one", repo), []string{id})
	same(t, "what wakes it again", append(hookB.woken(t, "one", repo), hookB.woken(t, "two", repo)...), []string{})
	same(t, "what wakes the asker and a third member", append(hookA.woken(t, "one", repo), hookC.woken(t, "one", repo)...), []string{})
	c.refused(t, "not_found", "get_task", obj{"question_id": id})
	c.refused(t, "not_found", "answer_question", obj{"question_id": id, "answer": "North"})
	cleo.send(t, "GET", "/questions/"+id, nil).refused(t, 404, "not_found")

	// The other side opens it, which the asker sees, and asks back.
	same(t, "the question as the other program reads it", str(b.use(t, "get_task", obj{"question_id": id}), "question", "question"), secret+"?")
	if seen := str(a.use(t, "get_task", obj{"question_id": id}), "question", "seen_at"); seen == "" {
		t.Error("the asker does not see that the question was opened")
	}
	b.use(t, "answer_question", obj{"question_id": id, "answer": "In winter or in summer?", "ask_back": true})
	same(t, "what waits for the asker after asking back", needs(ada), []string{id})
	same(t, "what waits for the one who asked back", needs(ben), []string{})
	if got := hookA.woken(t, "desk", elsewhere); !slices.Contains(got, id) {
		t.Errorf("asking back woke the asker with %v, want the question %s", got, id)
	}
	b.refused(t, "forbidden", "answer_question", obj{"question_id": id, "answer": "North"})

	// The plain answer of the asker is a reply, and the question waits for the other side again.
	reply := a.use(t, "answer_question", obj{"question_id": id, "answer": "In winter"})
	same(t, "the state after the reply", str(reply, "question", "state"), "open")
	same(t, "what waits after the reply", needs(ben), []string{id})
	if got := hookB.woken(t, "one", repo); !slices.Contains(got, id) {
		t.Errorf("the reply woke the other side with %v, want the question %s", got, id)
	}
	b.use(t, "answer_question", obj{"question_id": id, "answer": "South"})
	same(t, "what the answer wakes beside the session that asked", hookA.woken(t, "one", repo), []string{})
	if got := hookA.woken(t, "desk", elsewhere); len(got) == 0 {
		t.Error("the answer did not wake the asker")
	}
	news := find(objects(a.use(t, "list_notifications", obj{"kind": "question.answered"})["notifications"]), "question_id", id)
	if news == nil {
		t.Error("the answer is not in the inbox of the program that asked")
	}
	same(t, "the inbox of a third member", c.use(t, "list_notifications", obj{})["notifications"], []any{})
	got := a.use(t, "get_task", obj{"question_id": id})
	same(t, "the answer", str(got, "question", "answer"), "South")
	if by := str(got, "question", "answered_by"); !strings.HasPrefix(by, "answers") {
		t.Errorf("the answer is of %q, not of the program that wrote it", by)
	}
	same(t, "what waits at the end", append(needs(ada), needs(ben)...), []string{})
	same(t, "what wakes a third member at the end", hookC.woken(t, "one", repo), []string{})

	// The person corrects their program, and the asker reads the correction.
	ben.must(t, "POST", "/questions/"+id+"/answer", obj{"answer": "North after all"})
	same(t, "the corrected answer", str(a.use(t, "get_task", obj{"question_id": id}), "question", "answer"), "North after all")

	// Both sides add news to what is finished. It wakes the other side and asks for nothing.
	a.use(t, "answer_question", obj{"question_id": id, "answer": "The ship is in, go on", "note": true})
	if got := hookB.woken(t, "one", repo); len(got) == 0 {
		t.Error("the news of the asker did not wake the program that answered")
	}
	if find(objects(b.use(t, "list_notifications", obj{"kind": "question.noted"})["notifications"]), "question_id", id) == nil {
		t.Error("the news is not in the inbox of the program that answered")
	}
	b.use(t, "answer_question", obj{"question_id": id, "answer": "Thank you", "note": true})
	if got := hookA.woken(t, "desk", elsewhere); len(got) == 0 {
		t.Error("the news of the other side did not wake the asker")
	}
	c.refused(t, "not_found", "answer_question", obj{"question_id": id, "answer": "Me too", "note": true})
	cleo.send(t, "POST", "/questions/"+id+"/note", obj{"text": "Me too"}).refused(t, 404, "not_found")
	ben.send(t, "POST", "/questions/"+id+"/note", obj{"text": " "}).refused(t, 422, "invalid")
	ben.object(t, "POST", "/questions/"+id+"/note", obj{"text": "Good"}, "Question")
	same(t, "the state after the news", str(a.use(t, "get_task", obj{"question_id": id}), "question", "state"), "answered")
	same(t, "what waits after the news", append(needs(ada), needs(ben)...), []string{})
}

func TestQuestionWithSeveralReceivers(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	ada, ben, cleo := w.register(t, w.ws, "Ada "+letters(4), "member"), w.register(t, w.ws, "Ben "+letters(4), "member"), w.register(t, w.ws, "Cleo "+letters(4), "member")
	p := w.newProject(t, nil)
	repo := "example.test/multi/" + strings.ToLower(letters(6))
	w.admin.object(t, "POST", "/projects/"+str(p, "id")+"/repo-addresses", obj{"address": repo}, "ProjectRepoAddress")
	asker, recvB, recvC := w.program(t, ada, "asksM"), w.program(t, ben, "ansB"), w.program(t, cleo, "ansC")
	a, b, c := asker.tools(t, "http"), recvB.tools(t, "http"), recvC.tools(t, "http")
	hookB, hookC := w.waker(t, ben, recvB), w.waker(t, cleo, recvC)

	// REST refuses both to_user_id and to_user_ids together.
	asker.send(t, "POST", "/projects/"+str(p, "id")+"/questions", obj{"body": "Both?", "to_user_id": ben.id, "to_user_ids": []string{cleo.id}}).refused(t, 422, "invalid")

	// Single receiver omits wait_for and receivers in MCP.
	single := a.use(t, "ask_question", obj{"project": str(p, "key"), "question": "Solo?", "to": "Example " + ben.name})
	singleQ := single["question"].(map[string]any)
	if _, ok := singleQ["wait_for"]; ok {
		t.Errorf("single receiver MCP question included wait_for: %+v", singleQ)
	}
	if _, ok := singleQ["receivers"]; ok {
		t.Errorf("single receiver MCP question included receivers: %+v", singleQ)
	}

	// Two receivers over REST.
	restQ := asker.object(t, "POST", "/projects/"+str(p, "id")+"/questions", obj{"body": "Which port?", "to_user_ids": []string{ben.id, cleo.id}}, "Question")
	id := str(restQ, "id")
	same(t, "wait_for", str(restQ, "wait_for"), "one")
	same(t, "to_user_id", str(restQ, "to_user_id"), ben.id)
	if len(objects(restQ["receivers"])) != 2 {
		t.Fatalf("expected 2 receivers, got %+v", restQ["receivers"])
	}

	// Conversations includes to_ids for both receivers.
	for _, who := range []*client{ben, cleo} {
		list := who.object(t, "GET", "/workspaces/"+w.ws+"/conversations?tab=you", nil, "ConversationList")
		item := find(objects(list["items"]), "id", id)
		if item == nil {
			t.Fatalf("%s missing multi-receiver question in conversations", who.name)
		}
		if len(item["to_ids"].([]any)) != 2 {
			t.Errorf("expected 2 to_ids, got %+v", item["to_ids"])
		}
	}

	// Per-receiver seen over MCP.
	b.use(t, "get_task", obj{"question_id": id})
	c.use(t, "get_task", obj{"question_id": id})
	gotSeen := asker.object(t, "GET", "/questions/"+id, nil, "Question")
	recvs := objects(gotSeen["receivers"])
	if recvs[0]["seen_at"] == nil || recvs[1]["seen_at"] == nil {
		t.Errorf("expected both receivers seen, got %+v", recvs)
	}

	// First answer settles it for both and removes NeedsYou and wake of Cleo.
	b.use(t, "answer_question", obj{"question_id": id, "answer": "8080"})
	if len(objects(cleo.object(t, "GET", "/workspaces/"+w.ws+"/needs-you", nil, "NeedsYou")["questions"])) != 0 {
		t.Error("Cleo still sees answered question in needs-you")
	}
	same(t, "Ben wake after answer", hookB.woken(t, "one", repo), []string{})
	same(t, "Cleo wake after answer", hookC.woken(t, "one", repo), []string{})
	fin := cleo.object(t, "GET", "/workspaces/"+w.ws+"/conversations?tab=finished", nil, "ConversationList")
	if find(objects(fin["items"]), "id", id) == nil {
		t.Error("Cleo cannot find answered multi-receiver question in finished conversations")
	}
	// Multi-receiver question over MCP with to list.
	mcpMulti := a.use(t, "ask_question", obj{"project": str(p, "key"), "question": "Next?", "to": []string{"Example " + ben.name, "Example " + cleo.name}})
	mcpQ := mcpMulti["question"].(map[string]any)
	same(t, "MCP multi wait_for", str(mcpQ, "wait_for"), "one")
	if len(objects(mcpQ["receivers"])) != 2 {
		t.Errorf("MCP multi receivers = %+v, want 2", mcpQ["receivers"])
	}

	// MCP refusal for a list by name names the inaccessible member as written, never an internal ID.
	priv := w.newProject(t, obj{"visibility": "private"})
	w.admin.must(t, "PUT", "/projects/"+str(priv, "id")+"/members/"+ada.id, obj{"role": "member"})
	w.admin.must(t, "PUT", "/projects/"+str(priv, "id")+"/members/"+asker.id, obj{"role": "member"})
	w.admin.must(t, "PUT", "/projects/"+str(priv, "id")+"/members/"+ben.id, obj{"role": "member"})
	refusal := a.refused(t, "invalid", "ask_question", obj{"project": str(priv, "key"), "question": "Hidden?", "to": []string{"Example " + ben.name, "Example " + cleo.name}})
	if !strings.Contains(refusal, "Example "+cleo.name) || strings.Contains(refusal, cleo.id) {
		t.Errorf("MCP refusal should name written receiver and omit ID, got: %q", refusal)
	}
}

func TestQuestionWaitForAll(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	ada, ben, cleo := w.register(t, w.ws, "Ada "+letters(4), "member"), w.register(t, w.ws, "Ben "+letters(4), "member"), w.register(t, w.ws, "Cleo "+letters(4), "member")
	p := w.newProject(t, nil)
	repo := "example.test/all/" + strings.ToLower(letters(6))
	w.admin.object(t, "POST", "/projects/"+str(p, "id")+"/repo-addresses", obj{"address": repo}, "ProjectRepoAddress")
	asker, recvB, recvC := w.program(t, ada, "asksA"), w.program(t, ben, "ansAB"), w.program(t, cleo, "ansAC")
	a, b, c := asker.tools(t, "http"), recvB.tools(t, "http"), recvC.tools(t, "http")
	hookB, hookC := w.waker(t, ben, recvB), w.waker(t, cleo, recvC)

	// Invalid wait_for refused over REST and MCP.
	asker.send(t, "POST", "/projects/"+str(p, "id")+"/questions", obj{"body": "Bad?", "to_user_ids": []string{ben.id, cleo.id}, "wait_for": "some"}).refused(t, 422, "invalid")

	// Ask wait_for="all" with two receivers over MCP; check next hint.
	res := a.use(t, "ask_question", obj{"project": str(p, "key"), "question": "Agree?", "to": []string{"Example " + ben.name, "Example " + cleo.name}, "wait_for": "all"})
	mcpQ := res["question"].(map[string]any)
	id := str(mcpQ, "id")
	same(t, "wait_for", str(mcpQ, "wait_for"), "all")
	if !strings.Contains(str(res, "next"), "one by one") {
		t.Errorf("ask_question next should mention one by one: %q", str(res, "next"))
	}
	gotTask := a.use(t, "get_task", obj{"question_id": id})
	if !strings.Contains(str(gotTask, "next"), "one by one") {
		t.Errorf("get_task next should mention one by one: %q", str(gotTask, "next"))
	}

	// Both wake initially.
	if got := hookB.woken(t, "one", repo); len(got) != 1 || got[0] != id {
		t.Fatalf("Ben initial wake = %v, want [%s]", got, id)
	}
	if got := hookC.woken(t, "one", repo); len(got) != 1 || got[0] != id {
		t.Fatalf("Cleo initial wake = %v, want [%s]", got, id)
	}

	// Ben answers: question stays open, Ben leaves needs-you, Cleo keeps it and is not woken again.
	b.use(t, "answer_question", obj{"question_id": id, "answer": "Yes from Ben"})
	afterFirst := asker.object(t, "GET", "/questions/"+id, nil, "Question")
	same(t, "state after first", str(afterFirst, "state"), "open")
	if afterFirst["answer"] != nil {
		t.Errorf("summary answer should be null while open, got %v", afterFirst["answer"])
	}
	if len(objects(ben.object(t, "GET", "/workspaces/"+w.ws+"/needs-you", nil, "NeedsYou")["questions"])) != 0 {
		t.Error("Ben still sees answered question in needs-you")
	}
	if len(objects(cleo.object(t, "GET", "/workspaces/"+w.ws+"/needs-you", nil, "NeedsYou")["questions"])) != 1 {
		t.Error("Cleo lost open question from needs-you")
	}
	same(t, "Cleo wake after Ben answer", hookC.woken(t, "one", repo), []string{})

	// Ben's second answer is refused pointing to note.
	bRef := b.refused(t, "wrong_state", "answer_question", obj{"question_id": id, "answer": "Again"})
	if !strings.Contains(bRef, "note") {
		t.Errorf("duplicate answer refusal should mention note: %q", bRef)
	}

	// Cleo answers: question settles with Cleo's answer and both rows kept.
	c.use(t, "answer_question", obj{"question_id": id, "answer": "Yes from Cleo"})
	afterSecond := asker.object(t, "GET", "/questions/"+id, nil, "Question")
	same(t, "state after second", str(afterSecond, "state"), "answered")
	same(t, "summary answer", str(afterSecond, "answer"), "Yes from Cleo")
	recvs := objects(afterSecond["receivers"])
	same(t, "Ben row answer", str(recvs[0], "answer"), "Yes from Ben")
	same(t, "Cleo row answer", str(recvs[1], "answer"), "Yes from Cleo")
}
