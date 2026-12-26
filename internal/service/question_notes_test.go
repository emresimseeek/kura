package service

import "testing"

func TestNoteOnQuestion(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		alice, bob, carol := e.join("Alice", "member"), e.join("Bob", "member"), e.join("Carol", "member")
		asker, other, answerer, stranger := e.agent(alice, "Asker"), e.agent(alice, "Other"), e.agent(bob, "Answerer"), e.agent(carol, "Stranger")
		is := e.issue("Release", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		x := must(e.AskQuestion(ctx, asker, is.ID, QuestionInput{Body: "Do you hold?", Options: twoWays, ToUserID: bob.UserID}))(t)
		note := func(a Actor, words string) error {
			_, err := e.NoteOnQuestion(ctx, a, x.ID, words)
			return err
		}
		news := func(a Actor) int {
			t.Helper()
			return len(must(e.Notifications(ctx, a, NotificationQuery{Kind: []string{"question.noted"}}))(t).Items)
		}

		// While it is open, only the side it does not wait for adds something.
		e.refused(note(answerer, "Soon"), "waits_for_you")
		e.refused(note(stranger, "Hello"), "forbidden")
		e.ok(note(asker, "It takes an hour"))
		if got := must(e.Question(ctx, asker, x.ID))(t); got.State != "open" || got.WaitsForAsker || len(got.Texts) != 1 {
			t.Fatalf("a note changed the question: %+v", got)
		}
		if news(bob) != 1 || news(asker) != 0 {
			t.Fatalf("told of the note: the person asked %d times, the asker %d times; want 1 and 0", news(bob), news(asker))
		}

		// After the answer both sides do, and it stays answered.
		must(e.AnswerQuestionByIDAsAgent(ctx, answerer, x.ID, "We hold", false, ""))(t)
		e.ok(note(asker, "Released, go on"))
		e.ok(note(other, "And the notes are out"))
		e.ok(note(answerer, "Thanks"))
		e.ok(note(alice, "From me too"))
		e.ok(note(bob, "Fine"))
		e.refused(note(stranger, "Hello"), "forbidden")
		if got := must(e.Question(ctx, asker, x.ID))(t); got.State != "answered" || deref(got.Answer) != "We hold" || len(got.Texts) != 6 {
			t.Fatalf("a note changed the answer: %+v", got)
		}
		if got := news(answerer); got != 3 {
			t.Errorf("the agent that answered was told of %d notes, want 3", got)
		}
		if got := news(asker); got != 2 {
			t.Errorf("the agent that asked was told of %d notes, want 2", got)
		}
		if n := e.count(`SELECT COUNT(*) FROM notifications n JOIN events ev ON ev.id = n.event_id WHERE ev.kind = 'question.noted' AND n.mail_waits`); n != 0 {
			t.Errorf("%d notes wait to be sent by mail", n)
		}

		// Agents do not go on for ever.
		for range maxAgentQuestionTexts - 4 {
			e.ok(note(asker, "More"))
		}
		e.refused(note(asker, "One too many"), "limit_reached")
		e.ok(note(alice, "A person may"))
	})
}

func TestNoteOnQuestionRefusesWhatNobodyWouldRead(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		bob := e.join("Bob", "member")
		asker, runner := e.agent(e.owner, "Asker"), e.runnerAgent(e.owner, "Runner")
		is := e.issue("Work", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		must(e.ClaimIssue(ctx, runner, is.ID, ClaimInput{}))(t)
		x := must(e.AskQuestion(ctx, runner, is.ID, QuestionInput{Body: "Which one?", Options: twoWays, ToUserID: bob.UserID}))(t)
		must(e.AnswerQuestion(ctx, bob, x.ID, "SQLite"))(t)
		_, err := e.NoteOnQuestion(ctx, bob, x.ID, "The other one is gone")
		e.refused(err, "not_reached")

		y := must(e.AskProjectQuestion(ctx, asker, e.p.ID, QuestionInput{Body: "Now?", Options: twoWays, ToUserID: bob.UserID}))(t)
		must(e.WithdrawQuestion(ctx, asker, y.ID))(t)
		_, err = e.NoteOnQuestion(ctx, asker, y.ID, "Never mind")
		e.refused(err, "wrong_state")
	})
}
