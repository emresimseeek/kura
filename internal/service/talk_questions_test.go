package service

import (
	"slices"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/live"
)

func takeTalkChanged(sub *live.Subscriber) []live.Message {
	var out []live.Message
	for {
		select {
		case msg := <-sub.C:
			if msg.Kind == "talk.changed" {
				out = append(out, msg)
			}
		default:
			return out
		}
	}
}

func questionMsgs(msgs []TalkMessage) []TalkMessage {
	var out []TalkMessage
	for _, m := range msgs {
		if m.Kind == kindQuestion || m.Kind == kindPlan {
			out = append(out, m)
		}
	}
	return out
}

func TestTalkQuestionsRoutingNoJobAndAccess(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("TalkQBox", worksForOwner)
		must(e.UpdateRunner(ctx, e.owner, f.runner.ID, RunnerInput{MaxJobs: ptr(int64(10))}))(t)
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsAnswer: ptr(answerAbove), AgentsPlans: ptr(answerAbove)}))(t)

		rep := e.join("Rob Reporter", "member")
		otherMember := e.join("Mia Member", "member")
		viewer := e.join("Vera Viewer", "viewer")
		otherAdmin := e.join("Al Admin", "admin")

		lead := f.bot
		childA := e.runnerAgent(e.owner, "ChildA")
		childB := e.runnerAgent(e.owner, "ChildB")
		for _, bot := range []Actor{childA, childB} {
			must(e.SetAgentSetup(ctx, e.owner, bot.UserID, AgentSetupInput{
				RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForOwner, Enabled: true,
			}))(t)
		}
		nLead := must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{Role: "Lead", AgentID: lead.UserID}))(t)
		must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{Role: "Worker A", AgentID: childA.UserID, ParentID: &nLead.ID}))(t)
		must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{Role: "Worker B", AgentID: childB.UserID, ParentID: &nLead.ID}))(t)

		leadKey, _ := activeJobActor(t, e, f, lead, e.p.ID)
		jobsBefore := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE talk_id IS NOT NULL AND agent_id = ?`, lead.UserID)

		ownerSub := e.Live.Subscribe(e.owner.UserID, 0)
		repSub := e.Live.Subscribe(rep.UserID, 0)
		otherSub := e.Live.Subscribe(otherMember.UserID, 0)
		viewerSub := e.Live.Subscribe(viewer.UserID, 0)
		adminSub := e.Live.Subscribe(otherAdmin.UserID, 0)
		defer func() {
			for _, sub := range []*live.Subscriber{ownerSub, repSub, otherSub, viewerSub, adminSub} {
				e.Live.Unsubscribe(sub)
			}
		}()

		// 1. Agent below another: non-for_person question stays out of Lead's chat until passed on.
		isA := must(e.CreateIssue(ctx, rep, e.p.ID, IssueInput{Title: ptr("Task A")}))(t)
		must(e.UpdateIssue(ctx, e.owner, isA.ID, IssueInput{AssigneeID: &childA.UserID}))(t)
		qA := must(e.AskQuestion(ctx, childA, isA.ID, QuestionInput{
			Body:        "Which cache?\n\n![diagram](/api/v1/files/f1)",
			Explanation: "Redis is faster",
			Options:     []string{"Redis", "Memory"},
		}))(t)
		if msgs := questionMsgs(must(e.TalkMessages(ctx, e.owner, e.p.ID, lead.UserID, "", 50))(t)); len(msgs) != 0 {
			t.Fatalf("expected non-for_person child question out of lead chat, got %+v", msgs)
		}

		// Passing on places the question into Lead's chat without starting a Lead job.
		passedA := must(e.AnswerQuestionAsAgent(ctx, leadKey, isA.ID, "Needs owner call", true, ""))(t)
		if !passedA.ForPerson || deref(passedA.PassedOnBy) != lead.UserID {
			t.Fatalf("unexpected passed question: %+v", passedA)
		}
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE talk_id IS NOT NULL AND agent_id = ?`, lead.UserID); n != jobsBefore {
			t.Fatalf("expected no new talk jobs created for showing question, got %d (was %d)", n, jobsBefore)
		}
		if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE body LIKE '%Which cache?%'`); n != 0 {
			t.Fatalf("question text must never be copied into agent_job_inputs, got %d", n)
		}

		// Owner receives talk.changed; reporter, other member, viewer, and non-owner admin receive none.
		ownerEvents := takeTalkChanged(ownerSub)
		if len(ownerEvents) != 1 || ownerEvents[0].ProjectID != e.p.ID {
			t.Fatalf("expected 1 talk.changed for owner, got %+v", ownerEvents)
		}
		for name, sub := range map[string]*live.Subscriber{"rep": repSub, "other": otherSub, "viewer": viewerSub, "admin": adminSub} {
			if got := takeTalkChanged(sub); len(got) != 0 {
				t.Fatalf("expected no talk.changed for %s, got %+v", name, got)
			}
		}

		// Talk is marked unread for owner; hidden from everyone else.
		leadTalk := must(e.ProjectTalk(ctx, e.owner, e.p.ID, lead.UserID))(t)
		if !leadTalk.Unread {
			t.Fatalf("expected lead talk marked unread")
		}
		for _, nonOwner := range []Actor{rep, otherMember, viewer, otherAdmin} {
			if talks := must(e.ProjectTalks(ctx, nonOwner, e.p.ID))(t); len(talks) != 0 {
				t.Fatalf("expected empty talks for %s, got %+v", nonOwner.Name, talks)
			}
			e.refused(skip(e.ProjectTalk(ctx, nonOwner, e.p.ID, lead.UserID)), "forbidden")
			e.refused(skip(e.TalkMessages(ctx, nonOwner, e.p.ID, lead.UserID, "", 50)), "forbidden")
			e.refused(e.MarkTalkRead(ctx, nonOwner, e.p.ID, lead.UserID), "forbidden")
		}
		e.refused(e.MarkTalkRead(ctx, e.key(e.owner, "", nil), e.p.ID, lead.UserID), "session_required")

		// NeedsYou points owner to Lead's chat, never leaks talk_agent_id to reporter.
		ownerNeeds := must(e.NeedsYou(ctx, e.owner, e.ws.ID))(t)
		var foundOwnerNeed *Need
		for i := range ownerNeeds.Items {
			if ownerNeeds.Items[i].Issue.ID == isA.ID {
				foundOwnerNeed = &ownerNeeds.Items[i]
			}
		}
		if foundOwnerNeed == nil || foundOwnerNeed.TalkAgentID != lead.UserID {
			t.Fatalf("expected owner need pointing to lead %s, got %+v", lead.UserID, foundOwnerNeed)
		}
		repNeeds := must(e.NeedsYou(ctx, rep, e.ws.ID))(t)
		var foundRepNeed *Need
		for i := range repNeeds.Items {
			if repNeeds.Items[i].Issue.ID == isA.ID {
				foundRepNeed = &repNeeds.Items[i]
			}
		}
		if foundRepNeed == nil || foundRepNeed.TalkAgentID != "" {
			t.Fatalf("expected reporter need without talk_agent_id, got %+v", foundRepNeed)
		}

		// Mark read clears unread even with a frozen clock; a second question marks unread again.
		e.ok(e.MarkTalkRead(ctx, e.owner, e.p.ID, lead.UserID))
		if must(e.ProjectTalk(ctx, e.owner, e.p.ID, lead.UserID))(t).Unread {
			t.Fatalf("expected unread cleared after MarkTalkRead")
		}
		takeTalkChanged(ownerSub)

		// Second agent asks for_person=true directly: both appear and are answered apart.
		isB := e.issue("Task B", IssueInput{})
		must(e.UpdateIssue(ctx, e.owner, isB.ID, IssueInput{AssigneeID: &childB.UserID}))(t)
		qB := must(e.AskQuestion(ctx, childB, isB.ID, QuestionInput{
			Body:      "Which color?",
			Options:   []string{"Blue", "Green"},
			ForPerson: true,
		}))(t)
		if !must(e.ProjectTalk(ctx, e.owner, e.p.ID, lead.UserID))(t).Unread {
			t.Fatalf("expected unread set again on same clock tick")
		}
		msgs := questionMsgs(must(e.TalkMessages(ctx, e.owner, e.p.ID, lead.UserID, "", 50))(t))
		if len(msgs) != 2 {
			t.Fatalf("expected 2 question entries in lead chat, got %+v", msgs)
		}
		if msgs[0].Kind != kindQuestion || msgs[0].Body != "" || msgs[0].Question == nil || msgs[0].Question.ID != qB.ID || msgs[0].IssueKey != isB.Key {
			t.Fatalf("unexpected newest talk message: %+v", msgs[0])
		}
		if msgs[1].Kind != kindQuestion || msgs[1].Question == nil || msgs[1].Question.ID != qA.ID || msgs[1].IssueKey != isA.Key {
			t.Fatalf("unexpected second talk message: %+v", msgs[1])
		}

		// Paging across question entries with before cursor.
		page1 := must(e.TalkMessages(ctx, e.owner, e.p.ID, lead.UserID, "", 1))(t)
		page2 := must(e.TalkMessages(ctx, e.owner, e.p.ID, lead.UserID, page1[0].ID, 1))(t)
		if len(page1) != 1 || len(page2) != 1 || page1[0].ID != msgs[0].ID || page2[0].ID != msgs[1].ID {
			t.Fatalf("unexpected paged talk messages: page1=%+v page2=%+v", page1, page2)
		}

		// Answering qA by reporter on the issue page updates Lead's chat live, leaves qB open.
		takeTalkChanged(ownerSub)
		must(e.AnswerQuestion(ctx, rep, qA.ID, "Redis"))(t)
		if got := takeTalkChanged(ownerSub); len(got) != 1 {
			t.Fatalf("expected talk.changed for owner after reporter answered on issue, got %+v", got)
		}
		for name, sub := range map[string]*live.Subscriber{"rep": repSub, "other": otherSub, "viewer": viewerSub, "admin": adminSub} {
			if got := takeTalkChanged(sub); len(got) != 0 {
				t.Fatalf("expected no talk.changed for %s on answer, got %+v", name, got)
			}
		}
		msgs = questionMsgs(must(e.TalkMessages(ctx, e.owner, e.p.ID, lead.UserID, "", 50))(t))
		for _, m := range msgs {
			switch m.Question.ID {
			case qA.ID:
				if m.Question.State != "answered" || deref(m.Question.Answer) != "Redis" || deref(m.Question.AnsweredBy) != rep.UserID {
					t.Fatalf("expected qA answered live in chat, got %+v", m.Question)
				}
			case qB.ID:
				if m.Question.State != "open" {
					t.Fatalf("expected qB still open, got %+v", m.Question)
				}
			}
		}
		if e.state(isA.ID) != agentWorking || e.state(isB.ID) != agentWaiting {
			t.Fatalf("unexpected agent states: A=%s B=%s", e.state(isA.ID), e.state(isB.ID))
		}

		// Answering qB with own words works the same way and resumes childB.
		must(e.AnswerQuestion(ctx, e.owner, qB.ID, "Use teal"))(t)
		if e.state(isB.ID) != agentWorking {
			t.Fatalf("expected childB working after answer, got %s", e.state(isB.ID))
		}
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE talk_id IS NOT NULL AND agent_id = ?`, lead.UserID); n != jobsBefore {
			t.Fatalf("expected no new talk jobs after answering questions, got %d (was %d)", n, jobsBefore)
		}
	})
}

func TestTalkQuestionsPlansTopAndStandalone(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("TopSoloBox", worksForOwner)
		f.now = time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
		must(e.UpdateRunner(ctx, e.owner, f.runner.ID, RunnerInput{MaxJobs: ptr(int64(10))}))(t)
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsAnswer: ptr(answerAbove), AgentsPlans: ptr(answerAbove)}))(t)

		lead := f.bot
		child := e.runnerAgent(e.owner, "PlanChild")
		must(e.SetAgentSetup(ctx, e.owner, child.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForOwner, Enabled: true,
		}))(t)
		// Standalone agent: no team node, no runner setup, no existing chat.
		solo := e.agent(e.owner, "SoloBot")

		nLead := must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{Role: "Lead", AgentID: lead.UserID}))(t)
		must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{Role: "Child", AgentID: child.UserID, ParentID: &nLead.ID}))(t)
		leadKey, _ := activeJobActor(t, e, f, lead, e.p.ID)
		leadJobsBefore := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE talk_id IS NOT NULL AND agent_id = ?`, lead.UserID)

		// 1. Plan on child stays out while agents_plans=above, enters Lead's chat once passed on, and can be sent back.
		isP1 := e.issue("Plan 1", IssueInput{})
		must(e.UpdateIssue(ctx, e.owner, isP1.ID, IssueInput{AssigneeID: &child.UserID}))(t)
		p1 := must(e.AskQuestion(ctx, child, isP1.ID, QuestionInput{Plan: "Step 1: ship it."}))(t)
		if msgs := questionMsgs(must(e.TalkMessages(ctx, e.owner, e.p.ID, lead.UserID, "", 50))(t)); len(msgs) != 0 {
			t.Fatalf("expected non-for_person plan out of lead chat, got %+v", msgs)
		}
		must(e.DecidePlanAsAgent(ctx, leadKey, isP1.ID, "pass_on", "Owner should check", ""))(t)
		msgs := questionMsgs(must(e.TalkMessages(ctx, e.owner, e.p.ID, lead.UserID, "", 50))(t))
		if len(msgs) != 1 || msgs[0].Kind != kindPlan || msgs[0].Question.ID != p1.ID {
			t.Fatalf("expected passed-on plan in lead chat, got %+v", msgs)
		}
		must(e.SendBackPlan(ctx, e.owner, p1.ID, "Add tests"))(t)
		msgs = questionMsgs(must(e.TalkMessages(ctx, e.owner, e.p.ID, lead.UserID, "", 50))(t))
		if msgs[0].Question.State != "answered" || msgs[0].Question.Approved == nil || *msgs[0].Question.Approved || deref(msgs[0].Question.Answer) != "Add tests" {
			t.Fatalf("expected sent-back plan in lead chat, got %+v", msgs[0].Question)
		}

		// 2. Plan with plan_person=true goes into Lead's chat immediately and can be approved.
		isP2 := e.issue("Plan 2", IssueInput{PlanPerson: ptr(true)})
		must(e.UpdateIssue(ctx, e.owner, isP2.ID, IssueInput{AssigneeID: &child.UserID}))(t)
		p2 := must(e.AskQuestion(ctx, child, isP2.ID, QuestionInput{Plan: "Step 1: refactor."}))(t)
		must(e.ApprovePlan(ctx, e.owner, p2.ID, "Go ahead"))(t)
		msgs = questionMsgs(must(e.TalkMessages(ctx, e.owner, e.p.ID, lead.UserID, "", 50))(t))
		if len(msgs) != 2 || msgs[0].Question.ID != p2.ID || !*msgs[0].Question.Approved || deref(msgs[0].Question.Answer) != "Go ahead" {
			t.Fatalf("expected approved plan in lead chat, got %+v", msgs)
		}

		// 3. Agent at the top: question goes into its own chat without creating a talk job.
		isTop := e.issue("Top task", IssueInput{})
		must(e.UpdateIssue(ctx, e.owner, isTop.ID, IssueInput{AssigneeID: &lead.UserID}))(t)
		qTop := must(e.AskQuestion(ctx, lead, isTop.ID, QuestionInput{Body: "Release today?", Options: []string{"Yes", "No"}}))(t)
		topMsgs := questionMsgs(must(e.TalkMessages(ctx, e.owner, e.p.ID, lead.UserID, "", 50))(t))
		if !slices.ContainsFunc(topMsgs, func(m TalkMessage) bool { return m.Question != nil && m.Question.ID == qTop.ID }) {
			t.Fatalf("expected top agent question in its own chat, got %+v", topMsgs)
		}
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE talk_id IS NOT NULL AND agent_id = ?`, lead.UserID); n != leadJobsBefore {
			t.Fatalf("expected no new talk jobs for top agent question, got %d (was %d)", n, leadJobsBefore)
		}

		// 4. Standalone agent (not in team_nodes, no runner setup): chat is created automatically, no job starts, NeedsYou links to it.
		isSolo := e.issue("Solo task", IssueInput{})
		must(e.UpdateIssue(ctx, e.owner, isSolo.ID, IssueInput{AssigneeID: &solo.UserID}))(t)
		qSolo := must(e.AskQuestion(ctx, solo, isSolo.ID, QuestionInput{Body: "Which icon?", Options: []string{"Star", "Bolt"}, ForPerson: true}))(t)
		soloTalk := must(e.ProjectTalk(ctx, e.owner, e.p.ID, solo.UserID))(t)
		if !soloTalk.Unread {
			t.Fatalf("expected standalone chat marked unread")
		}
		soloMsgs := must(e.TalkMessages(ctx, e.owner, e.p.ID, solo.UserID, "", 50))(t)
		if len(soloMsgs) != 1 || soloMsgs[0].Question == nil || soloMsgs[0].Question.ID != qSolo.ID {
			t.Fatalf("expected standalone question in its own chat, got %+v", soloMsgs)
		}
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE agent_id = ?`, solo.UserID); n != 0 {
			t.Fatalf("expected zero jobs for standalone agent, got %d", n)
		}
		needs := must(e.NeedsYou(ctx, e.owner, e.ws.ID))(t)
		var soloNeed *Need
		for i := range needs.Items {
			if needs.Items[i].Issue.ID == isSolo.ID {
				soloNeed = &needs.Items[i]
			}
		}
		if soloNeed == nil || soloNeed.TalkAgentID != solo.UserID {
			t.Fatalf("expected standalone need pointing to %s, got %+v", solo.UserID, soloNeed)
		}

		// Withdrawing or closing updates state live in the chat.
		must(e.WithdrawQuestion(ctx, solo, qSolo.ID))(t)
		soloMsgs = must(e.TalkMessages(ctx, e.owner, e.p.ID, solo.UserID, "", 50))(t)
		if soloMsgs[0].Question.State != "withdrawn" {
			t.Fatalf("expected withdrawn state live in chat, got %+v", soloMsgs[0].Question)
		}
		qSolo2 := must(e.AskQuestion(ctx, solo, isSolo.ID, QuestionInput{Body: "Close me?", Options: []string{"Yes", "No"}, ForPerson: true}))(t)
		must(e.UpdateIssue(ctx, e.owner, isSolo.ID, IssueInput{StatusID: ptr(e.p.status("Done"))}))(t)
		soloMsgs = must(e.TalkMessages(ctx, e.owner, e.p.ID, solo.UserID, "", 50))(t)
		var closedFound bool
		for _, m := range soloMsgs {
			if m.Question != nil && m.Question.ID == qSolo2.ID && m.Question.State == "closed" {
				closedFound = true
			}
		}
		if !closedFound {
			t.Fatalf("expected closed state for %s in chat, got %+v", qSolo2.ID, soloMsgs)
		}
		if soloTalkAfter := must(e.ProjectTalk(ctx, e.owner, e.p.ID, solo.UserID))(t); soloTalkAfter.OpenQuestions != 0 || soloTalkAfter.HasSetup {
			t.Fatalf("expected standalone talk open_questions=0 and has_setup=false, got %+v", soloTalkAfter)
		}
	})
}

func TestTalkQuestionsToUserMovedAndTalkMeta(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		nora := e.join("Nora", "member")
		otherProject := e.project("Other", "OTHR")
		f := e.runnerSetup("MetaBox", worksForMembers)
		must(e.UpdateRunner(ctx, e.owner, f.runner.ID, RunnerInput{MaxJobs: ptr(int64(10))}))(t)
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsAnswer: ptr(answerAbove), AgentsPlans: ptr(answerAbove)}))(t)

		lead := f.bot
		child := e.runnerAgent(e.owner, "Child")
		soloSetup := e.runnerAgent(e.owner, "SoloSetup")
		soloBare := e.agent(e.owner, "SoloBare")
		for _, bot := range []Actor{child, soloSetup} {
			must(e.SetAgentSetup(ctx, e.owner, bot.UserID, AgentSetupInput{
				RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForMembers, Enabled: true,
			}))(t)
		}
		nLead := must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{Role: "Lead", AgentID: lead.UserID}))(t)
		must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{Role: "Child", AgentID: child.UserID, ParentID: &nLead.ID}))(t)
		leadKey, _ := activeJobActor(t, e, f, lead, e.p.ID)
		jobsBefore := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE talk_id IS NOT NULL AND agent_id = ?`, lead.UserID)

		ownerSub := e.Live.Subscribe(e.owner.UserID, 0)
		noraSub := e.Live.Subscribe(nora.UserID, 0)
		defer func() {
			e.Live.Unsubscribe(ownerSub)
			e.Live.Unsubscribe(noraSub)
		}()

		needFor := func(a Actor, issueID string) *Need {
			needs := must(e.NeedsYou(ctx, a, e.ws.ID))(t)
			for i := range needs.Items {
				if needs.Items[i].Issue.ID == issueID {
					return &needs.Items[i]
				}
			}
			return nil
		}

		// 1. to_user naming someone other than the asking agent's owner never enters any chat.
		isOther := e.issue("For Nora", IssueInput{})
		must(e.UpdateIssue(ctx, e.owner, isOther.ID, IssueInput{AssigneeID: &child.UserID}))(t)
		qOther := must(e.AskQuestion(ctx, child, isOther.ID, QuestionInput{
			Body: "Nora choice?", Options: twoWays, ToUserID: nora.UserID,
		}))(t)
		if msgs := questionMsgs(must(e.TalkMessages(ctx, e.owner, e.p.ID, lead.UserID, "", 50))(t)); len(msgs) != 0 {
			t.Fatalf("question for another person entered lead chat: %+v", msgs)
		}
		if n := needFor(nora, isOther.ID); n == nil || n.TalkAgentID != "" {
			t.Fatalf("expected Nora need with empty talk_agent_id, got %+v", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM talk_questions WHERE question_id = ?`, qOther.ID); n != 0 {
			t.Fatalf("expected no talk_questions row for another person, got %d", n)
		}
		if got := takeTalkChanged(ownerSub); len(got) != 0 {
			t.Fatalf("expected no talk.changed for owner, got %+v", got)
		}
		if got := takeTalkChanged(noraSub); len(got) != 0 {
			t.Fatalf("expected no talk.changed for Nora, got %+v", got)
		}

		// Passing on to another person also keeps it out of chats.
		isPassOther := e.issue("Pass Nora", IssueInput{})
		must(e.UpdateIssue(ctx, e.owner, isPassOther.ID, IssueInput{AssigneeID: &child.UserID}))(t)
		qPassOther := must(e.AskQuestion(ctx, child, isPassOther.ID, QuestionInput{
			Body: "Need Nora?", Options: twoWays,
		}))(t)
		must(e.AnswerQuestionAsAgent(ctx, leadKey, isPassOther.ID, "Asking Nora", true, nora.UserID))(t)
		if n := e.count(`SELECT COUNT(*) FROM talk_questions WHERE question_id = ?`, qPassOther.ID); n != 0 {
			t.Fatalf("expected no talk_questions row after pass_on to Nora, got %d", n)
		}
		if n := needFor(nora, isPassOther.ID); n == nil || n.TalkAgentID != "" {
			t.Fatalf("expected Nora need with empty talk_agent_id after pass_on, got %+v", n)
		}

		// 2. Question already linked, then aimed at another person, disappears from chat, open_questions, and talk_agent_id.
		isRelink := e.issue("Relinked", IssueInput{})
		must(e.UpdateIssue(ctx, e.owner, isRelink.ID, IssueInput{AssigneeID: &child.UserID}))(t)
		qRelink := must(e.AskQuestion(ctx, child, isRelink.ID, QuestionInput{
			Body: "Originally open?", Options: twoWays, ForPerson: true,
		}))(t)
		if msgs := questionMsgs(must(e.TalkMessages(ctx, e.owner, e.p.ID, lead.UserID, "", 50))(t)); len(msgs) != 1 || msgs[0].Question.ID != qRelink.ID {
			t.Fatalf("expected qRelink in lead chat before reassignment, got %+v", msgs)
		}
		e.sql(`UPDATE questions SET to_user = ? WHERE id = ?`, nora.UserID, qRelink.ID)
		if msgs := questionMsgs(must(e.TalkMessages(ctx, e.owner, e.p.ID, lead.UserID, "", 50))(t)); len(msgs) != 0 {
			t.Fatalf("expected qRelink hidden after to_user changed to Nora, got %+v", msgs)
		}
		if n := needFor(nora, isRelink.ID); n == nil || n.TalkAgentID != "" {
			t.Fatalf("expected Nora need with empty talk_agent_id for relinked question, got %+v", n)
		}
		if talk := must(e.ProjectTalk(ctx, e.owner, e.p.ID, lead.UserID))(t); talk.OpenQuestions != 0 {
			t.Fatalf("expected open_questions=0 when linked question points to Nora, got %d", talk.OpenQuestions)
		}

		// 3. to_user naming the asking agent's owner enters the chat like without a name, keeping to_user_id.
		isOwner := e.issue("For Owner", IssueInput{})
		must(e.UpdateIssue(ctx, e.owner, isOwner.ID, IssueInput{AssigneeID: &child.UserID}))(t)
		qOwner := must(e.AskQuestion(ctx, child, isOwner.ID, QuestionInput{
			Body: "Owner choice?", Options: twoWays, ToUserID: e.owner.UserID,
		}))(t)
		msgs := questionMsgs(must(e.TalkMessages(ctx, e.owner, e.p.ID, lead.UserID, "", 50))(t))
		if len(msgs) != 1 || msgs[0].Question.ID != qOwner.ID || deref(msgs[0].Question.ToUserID) != e.owner.UserID {
			t.Fatalf("expected owner-targeted question with to_user_id in lead chat, got %+v", msgs)
		}
		if n := needFor(e.owner, isOwner.ID); n == nil || n.TalkAgentID != lead.UserID {
			t.Fatalf("expected owner need pointing to lead %s, got %+v", lead.UserID, n)
		}
		if talk := must(e.ProjectTalk(ctx, e.owner, e.p.ID, lead.UserID))(t); talk.OpenQuestions != 1 || !talk.HasSetup {
			t.Fatalf("expected lead talk open_questions=1 has_setup=true, got %+v", talk)
		}
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE talk_id IS NOT NULL AND agent_id = ?`, lead.UserID); n != jobsBefore {
			t.Fatalf("expected no new talk jobs, got %d (was %d)", n, jobsBefore)
		}

		// 4. Moved issue leaves TalkMessages, NeedsYou talk_agent_id, and open_questions together.
		isMove := e.issue("Will move", IssueInput{})
		must(e.UpdateIssue(ctx, e.owner, isMove.ID, IssueInput{AssigneeID: &soloSetup.UserID}))(t)
		qMove := must(e.AskQuestion(ctx, soloSetup, isMove.ID, QuestionInput{
			Body: "Move me?", Options: twoWays, ForPerson: true,
		}))(t)
		if talk := must(e.ProjectTalk(ctx, e.owner, e.p.ID, soloSetup.UserID))(t); talk.OpenQuestions != 1 || !talk.HasSetup {
			t.Fatalf("expected soloSetup talk open_questions=1 has_setup=true before move, got %+v", talk)
		}
		must(e.TransferIssue(ctx, e.owner, isMove.ID, TransferInput{ProjectID: otherProject.ID}))(t)
		if msgs := questionMsgs(must(e.TalkMessages(ctx, e.owner, e.p.ID, soloSetup.UserID, "", 50))(t)); len(msgs) != 0 {
			t.Fatalf("expected moved issue question %s hidden from old project chat, got %+v", qMove.ID, msgs)
		}
		if n := needFor(e.owner, isMove.ID); n == nil || n.Question == nil || n.Question.ID != qMove.ID || n.TalkAgentID != "" {
			t.Fatalf("expected open moved-issue need with empty talk_agent_id, got %+v", n)
		}
		if talk := must(e.ProjectTalk(ctx, e.owner, e.p.ID, soloSetup.UserID))(t); talk.OpenQuestions != 0 || !talk.HasSetup {
			t.Fatalf("expected soloSetup talk open_questions=0 has_setup=true after move, got %+v", talk)
		}

		// 5. ProjectTalks reports open_questions and has_setup in one call for all talks.
		isBare := e.issue("Bare solo", IssueInput{})
		must(e.UpdateIssue(ctx, e.owner, isBare.ID, IssueInput{AssigneeID: &soloBare.UserID}))(t)
		must(e.AskQuestion(ctx, soloBare, isBare.ID, QuestionInput{
			Body: "Bare choice?", Options: twoWays, ForPerson: true,
		}))(t)
		talks := must(e.ProjectTalks(ctx, e.owner, e.p.ID))(t)
		byAgent := make(map[string]ProjectTalk, len(talks))
		for _, tk := range talks {
			byAgent[tk.AgentID] = tk
		}
		if tk := byAgent[lead.UserID]; tk.OpenQuestions != 1 || !tk.HasSetup {
			t.Fatalf("unexpected lead talk in list: %+v", tk)
		}
		if tk := byAgent[soloSetup.UserID]; tk.OpenQuestions != 0 || !tk.HasSetup {
			t.Fatalf("unexpected soloSetup talk in list: %+v", tk)
		}
		if tk := byAgent[soloBare.UserID]; tk.OpenQuestions != 1 || tk.HasSetup {
			t.Fatalf("unexpected soloBare talk in list: %+v", tk)
		}
	})
}
