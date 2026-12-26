package contract

import (
	"strings"
	"testing"
)

// program connects a program of c, which works in the name of c.
func (w *world) program(t *testing.T, c *client, name string) *client {
	t.Helper()
	agent := str(c.object(t, "POST", "/workspaces/"+w.ws+"/agents", obj{"name": name + " " + letters(4)}, "Member"), "user", "id")
	return c.key(t, persona(name), obj{"user_id": agent, "scopes": []string{"read", "write"}})
}

// TestQuestionBetweenTwoPrograms goes the whole way of a question that has no issue:
// the program of one person asks another person, whose program asks back once, gets the
// reply and answers. The programs use nothing but the tools.
func TestQuestionBetweenTwoPrograms(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	ada, ben, cleo := w.register(t, w.ws, "Ada "+letters(4), "member"), w.register(t, w.ws, "Ben "+letters(4), "member"), w.register(t, w.ws, "Cleo "+letters(4), "member")
	p := w.newProject(t, nil)
	asker, answerer, stranger := w.program(t, ada, "asks"), w.program(t, ben, "answers"), w.program(t, cleo, "strange")
	a, b, c := asker.tools(t, "http"), answerer.tools(t, "http"), stranger.tools(t, "http")

	secret := "Which harbour " + letters(6)
	id := str(a.use(t, "ask_question", obj{"project": str(p, "key"), "question": secret + "?", "options": []string{"North", "South"}, "to": "Example " + ben.name}), "question", "id")
	needs := func(who *client) []string {
		t.Helper()
		return append([]string{}, pluck(objects(who.object(t, "GET", "/workspaces/"+w.ws+"/needs-you", nil, "NeedsYou")["questions"]), "id")...)
	}
	same(t, "what waits for the named person", needs(ben), []string{id})
	same(t, "what waits for the asker", needs(ada), []string{})
	same(t, "what waits for a third member", needs(cleo), []string{})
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
	b.refused(t, "forbidden", "answer_question", obj{"question_id": id, "answer": "North"})

	// The plain answer of the asker is a reply, and the question waits for the other side again.
	reply := a.use(t, "answer_question", obj{"question_id": id, "answer": "In winter"})
	same(t, "the state after the reply", str(reply, "question", "state"), "open")
	same(t, "what waits after the reply", needs(ben), []string{id})
	b.use(t, "answer_question", obj{"question_id": id, "answer": "South"})
	got := a.use(t, "get_task", obj{"question_id": id})
	same(t, "the answer", str(got, "question", "answer"), "South")
	if by := str(got, "question", "answered_by"); !strings.HasPrefix(by, "answers") {
		t.Errorf("the answer is of %q, not of the program that wrote it", by)
	}
	same(t, "what waits at the end", append(needs(ada), needs(ben)...), []string{})

	// The person corrects their program, and the asker reads the correction.
	ben.must(t, "POST", "/questions/"+id+"/answer", obj{"answer": "North after all"})
	same(t, "the corrected answer", str(a.use(t, "get_task", obj{"question_id": id}), "question", "answer"), "North after all")
}
