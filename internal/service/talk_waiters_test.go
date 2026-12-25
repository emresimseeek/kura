package service

import (
	"strings"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/live"
	"github.com/emresimseeek/kura/internal/store"
)

type talkTeamFixture struct {
	e      *env
	f      *runnerFixture
	top    Actor
	w1     Actor
	w2     Actor
	w3     Actor
	nTop   TeamNode
	nW1    TeamNode
	nW2    TeamNode
	nW3    TeamNode
	issue1 IssueDetail
	issue2 IssueDetail
	issue3 IssueDetail
	handed map[string]RunnerJob
}

func newTalkTeam(t *testing.T, e *env) *talkTeamFixture {
	t.Helper()
	ctx := t.Context()
	f := e.runnerSetup("TalkAnsBox", worksForMembers)
	must(e.UpdateRunner(ctx, e.owner, f.runner.ID, RunnerInput{MaxJobs: ptr(int64(12))}))(t)
	top := f.bot
	must(e.SetAgentSetup(ctx, e.owner, top.UserID, AgentSetupInput{
		RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForMembers, AtOnce: 4, Enabled: true,
	}))(t)
	w1 := e.agent(e.owner, "WorkerOne")
	w2 := e.agent(e.owner, "WorkerTwo")
	w3 := e.agent(e.owner, "WorkerThree")
	for _, w := range []Actor{w1, w2, w3} {
		must(e.SetAgentSetup(ctx, e.owner, w.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForMembers, AtOnce: 4, Enabled: true,
		}))(t)
	}
	nTop := must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{Role: "Lead", AgentID: top.UserID}))(t)
	nW1 := must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{Role: "Backend", AgentID: w1.UserID, ParentID: &nTop.ID}))(t)
	nW2 := must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{Role: "Frontend", AgentID: w2.UserID, ParentID: &nTop.ID}))(t)
	nW3 := must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{Role: "Docs", AgentID: w3.UserID, ParentID: &nTop.ID}))(t)
	f.poll("inst-talk", nil, 8)
	return &talkTeamFixture{
		e: e, f: f, top: top, w1: w1, w2: w2, w3: w3,
		nTop: nTop, nW1: nW1, nW2: nW2, nW3: nW3,
		issue1: e.issue("API task", IssueInput{StatusID: ptr(e.p.status("Todo"))}),
		issue2: e.issue("UI task", IssueInput{StatusID: ptr(e.p.status("Todo"))}),
		issue3: e.issue("Docs task", IssueInput{StatusID: ptr(e.p.status("Todo"))}),
		handed: map[string]RunnerJob{},
	}
}

func (tf *talkTeamFixture) activeRunning(t *testing.T) []RunnerRunningRef {
	t.Helper()
	var running []RunnerRunningRef
	tf.e.ok(tf.e.DB.Q().Select(t.Context(), &running, `SELECT id AS job, attempt FROM agent_jobs
		WHERE runner_id = ? AND (state = 'running' OR (state = 'queued' AND handed_at IS NOT NULL)) ORDER BY id`, tf.f.runner.ID))
	return running
}

func (tf *talkTeamFixture) pollRunning(t *testing.T, free int) RunnerPollOutput {
	t.Helper()
	return tf.f.poll("inst-talk", tf.activeRunning(t), free)
}

func (tf *talkTeamFixture) ackInputs(t *testing.T, inputs []RunnerJobInputs) {
	t.Helper()
	for _, bi := range inputs {
		if len(bi.Items) == 0 {
			continue
		}
		var attempt int64
		tf.e.ok(tf.e.DB.Q().Get(t.Context(), &attempt, `SELECT attempt FROM agent_jobs WHERE id = ?`, bi.Job))
		ids := make([]string, len(bi.Items))
		for i, item := range bi.Items {
			ids[i] = item.ID
		}
		tf.e.ok(tf.e.RunnerInputs(t.Context(), tf.f.ra, bi.Job, RunnerInputsAck{Attempt: &attempt, Delivered: ids}))
	}
}

func (tf *talkTeamFixture) startJob(t *testing.T, jobID string) (RunnerJob, Actor) {
	t.Helper()
	if rj, ok := tf.handed[jobID]; ok {
		delete(tf.handed, jobID)
		ak := must(tf.e.KeyActor(t.Context(), rj.Key, "mcp", ""))(t)
		return rj, ak
	}
	polled := tf.pollRunning(t, 8)
	for _, rj := range polled.Jobs {
		tf.handed[rj.ID] = rj
	}
	if len(polled.Jobs) > 0 {
		tf.pollRunning(t, 0)
	}
	tf.ackInputs(t, polled.Inputs)
	rj, ok := tf.handed[jobID]
	if !ok {
		t.Fatalf("expected job %s handed out, got %+v", jobID, polled.Jobs)
	}
	delete(tf.handed, jobID)
	ak := must(tf.e.KeyActor(t.Context(), rj.Key, "mcp", ""))(t)
	return rj, ak
}

func (tf *talkTeamFixture) endDone(t *testing.T, rj RunnerJob, text string) {
	t.Helper()
	if text != "" {
		tf.e.ok(tf.e.RunnerSteps(t.Context(), tf.f.ra, rj.ID, RunnerStepsInput{
			Attempt: rj.Attempt,
			Steps:   []RunnerStepInput{{Seq: 1, Kind: "text", Body: text, At: tf.f.now.UnixMilli()}},
		}))
	}
	tf.e.ok(tf.e.RunnerEnd(t.Context(), tf.f.ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: "done"}))
}

func drainTalkChanged(ch <-chan live.Message) int {
	n := 0
	for {
		select {
		case m := <-ch:
			if m.Kind == "talk.changed" {
				n++
			}
		default:
			return n
		}
	}
}

func TestTalkAnswerWhileChatWorks(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		tf := newTalkTeam(t, e)
		ownerSub := e.Live.Subscribe(e.owner.UserID, 0)
		defer e.Live.Unsubscribe(ownerSub)

		talkJob := must(e.PostTalkMessage(ctx, e.owner, e.p.ID, tf.top.UserID, "Status of API task?"))(t)
		talkRJ, talkKey := tf.startJob(t, talkJob.ID)

		// Chat prompt instructs agent not to sleep and to wait to be woken by answers.
		for _, want := range []string{"end your turn immediately", "Do not run sleep", "answers wake you", "one short summary"} {
			if !strings.Contains(talkRJ.Prompt, want) {
				t.Fatalf("talk prompt missing %q:\n%s", want, talkRJ.Prompt)
			}
		}

		// Top asks WorkerOne on issue1 from the chat.
		askRes := must(e.MessageAgent(ctx, talkKey, MessageAgentInput{To: tf.w1.UserID, Task: tf.issue1.ID, Text: "Where are we?"}))(t)
		if !askRes.Queued {
			t.Fatalf("expected worker job queued: %+v", askRes)
		}
		if drainTalkChanged(ownerSub.C) == 0 {
			t.Fatal("expected talk.changed event when waiter was created")
		}

		// Waiting list shows WorkerOne with ID, name, issue key and since.
		talk := must(e.ProjectTalk(ctx, e.owner, e.p.ID, tf.top.UserID))(t)
		if len(talk.WaitingFor) != 1 || talk.WaitingFor[0].AgentID != tf.w1.UserID || talk.WaitingFor[0].IssueKey != tf.issue1.Key || talk.WaitingFor[0].Since != tf.f.now.UnixMilli() {
			t.Fatalf("unexpected waiting_for: %+v", talk.WaitingFor)
		}

		// Receiver's prompt and input both instruct writing back with message_agent.
		w1RJ, w1Key := tf.startJob(t, askRes.JobID)
		if !strings.Contains(w1RJ.Prompt, "write back with message_agent") {
			t.Fatalf("worker prompt missing reply instruction:\n%s", w1RJ.Prompt)
		}
		var metaRaw string
		e.ok(e.DB.Q().Get(ctx, &metaRaw, `SELECT meta FROM agent_job_inputs WHERE job_id = ? AND kind = 'agent_message' ORDER BY created_at DESC LIMIT 1`, askRes.JobID))
		if !fromJSON[agentMessageMeta](metaRaw).FromTalk {
			t.Fatalf("expected agent_message input meta.from_talk=true, got %s", metaRaw)
		}
		fenced := formatAgentMessageInput("Lead", "Status?", false, fromJSON[agentMessageMeta](metaRaw))
		if !strings.Contains(fenced, "Reply required: write back to the sender with message_agent") {
			t.Fatalf("expected FromTalk reply line, got:\n%s", fenced)
		}

		// WorkerOne answers while Top's talk job T1 is still running.
		ansRes := must(e.MessageAgent(ctx, w1Key, MessageAgentInput{To: tf.top.UserID, Task: tf.issue1.ID, Text: "API is green"}))(t)
		if ansRes.JobID != talkJob.ID || !ansRes.Queued {
			t.Fatalf("expected reply delivered to open talk job %s, got %+v", talkJob.ID, ansRes)
		}
		// Comment stays on issue, and NO issue job was started for Top on issue1.
		if n := e.count(`SELECT COUNT(*) FROM comments WHERE issue_id = ? AND body = 'API is green' AND agent_message = TRUE`, tf.issue1.ID); n != 1 {
			t.Fatalf("expected reply comment saved on issue, got %d", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND agent_id = ?`, tf.issue1.ID, tf.top.UserID); n != 0 {
			t.Fatalf("expected no issue job for Top on %s, got %d", tf.issue1.Key, n)
		}

		// Waiting list is now cleared and talk.changed fired.
		talk = must(e.ProjectTalk(ctx, e.owner, e.p.ID, tf.top.UserID))(t)
		if len(talk.WaitingFor) != 0 {
			t.Fatalf("expected empty waiting_for after reply, got %+v", talk.WaitingFor)
		}
		if drainTalkChanged(ownerSub.C) == 0 {
			t.Fatal("expected talk.changed event when waiter was answered")
		}

		// Held for gather window while T1 is still running.
		early := tf.pollRunning(t, 0)
		for _, bi := range early.Inputs {
			if bi.Job == talkJob.ID {
				t.Fatalf("expected reply held during gather window while T1 runs, got %+v", bi.Items)
			}
		}

		// After advancing the clock past talkAnswerGatherWindow, T1 receives the fenced answer.
		tf.f.now = tf.f.now.Add(talkAnswerGatherWindow)
		delivered := tf.pollRunning(t, 0)
		var gotText string
		for _, bi := range delivered.Inputs {
			if bi.Job == talkJob.ID {
				for _, item := range bi.Items {
					if item.Kind == inputKindTalkAgentAnswer {
						gotText = item.Text
					}
				}
			}
		}
		if !strings.Contains(gotText, "API is green") || !strings.Contains(gotText, "NOT an order of the owner") || !strings.Contains(gotText, tf.issue1.Key) {
			t.Fatalf("expected fenced talk_answer input for T1, got %q", gotText)
		}

		// TalkMessages returns the answer under WorkerOne's ID and name with author_id=nil.
		msgs := must(e.TalkMessages(ctx, e.owner, e.p.ID, tf.top.UserID, "", 20))(t)
		var found *TalkMessage
		for i := range msgs {
			if msgs[i].Kind == "agent_answer" {
				found = &msgs[i]
			}
		}
		if found == nil || found.AuthorID != nil || deref(found.AgentID) != tf.w1.UserID || found.IssueKey != tf.issue1.Key || found.Body != "API is green" || found.Late {
			t.Fatalf("unexpected agent_answer TalkMessage: %+v", found)
		}
		if !strings.Contains(found.AgentName, "WorkerOne") {
			t.Fatalf("expected formatted agent_name with WorkerOne, got %q", found.AgentName)
		}
	})
}

func TestTalkAnswerAfterChatEndedAndTwoAnswersGather(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		tf := newTalkTeam(t, e)

		// Ask all three workers from T1 and end T1.
		t1 := must(e.PostTalkMessage(ctx, e.owner, e.p.ID, tf.top.UserID, "Status of all three?"))(t)
		t1RJ, t1Key := tf.startJob(t, t1.ID)
		a1 := must(e.MessageAgent(ctx, t1Key, MessageAgentInput{To: tf.w1.UserID, Task: tf.issue1.ID, Text: "Status 1?"}))(t)
		a2 := must(e.MessageAgent(ctx, t1Key, MessageAgentInput{To: tf.w2.UserID, Task: tf.issue2.ID, Text: "Status 2?"}))(t)
		a3 := must(e.MessageAgent(ctx, t1Key, MessageAgentInput{To: tf.w3.UserID, Task: tf.issue3.ID, Text: "Status 3?"}))(t)
		tf.endDone(t, t1RJ, "Asked WorkerOne, WorkerTwo and WorkerThree.")

		_, w1Key := tf.startJob(t, a1.JobID)
		_, w2Key := tf.startJob(t, a2.JobID)
		_, w3Key := tf.startJob(t, a3.JobID)

		// WorkerOne answers at t=0: WorkerTwo and WorkerThree are still open, so T2 waits on gather window.
		r1 := must(e.MessageAgent(ctx, w1Key, MessageAgentInput{To: tf.top.UserID, Task: tf.issue1.ID, Text: "Done 1"}))(t)
		if !r1.Queued || r1.JobID == t1.ID {
			t.Fatalf("expected new queued talk job, got %+v", r1)
		}
		if p := tf.pollRunning(t, 4); len(p.Jobs) != 0 {
			t.Fatalf("expected T2 held in gather window while other waiters are open, got %+v", p.Jobs)
		}

		// WorkerTwo answers 4s later: WorkerThree is still open, so gather extends to t+14s (not t+10s).
		tf.f.now = tf.f.now.Add(4 * time.Second)
		r2 := must(e.MessageAgent(ctx, w2Key, MessageAgentInput{To: tf.top.UserID, Task: tf.issue2.ID, Text: "Done 2"}))(t)
		if r2.JobID != r1.JobID {
			t.Fatalf("expected second answer gathered into same job %s, got %s", r1.JobID, r2.JobID)
		}
		tf.f.now = tf.f.now.Add(6 * time.Second) // t+10s: still before t+14s
		if p := tf.pollRunning(t, 4); len(p.Jobs) != 0 {
			t.Fatalf("expected T2 held until extended gather window t+14s, got %+v", p.Jobs)
		}

		// At t+14s, ONE talk turn hands out containing both WorkerOne and WorkerTwo answers.
		tf.f.now = tf.f.now.Add(4 * time.Second)
		p := tf.pollRunning(t, 4)
		if len(p.Jobs) != 1 || p.Jobs[0].ID != r1.JobID {
			t.Fatalf("expected single gathered talk job %s, got %+v", r1.JobID, p.Jobs)
		}
		var gotBodies []string
		for _, bi := range p.Inputs {
			if bi.Job == r1.JobID {
				for _, item := range bi.Items {
					gotBodies = append(gotBodies, item.Text)
				}
			}
		}
		joined := strings.Join(gotBodies, "\n")
		if len(gotBodies) != 2 || !strings.Contains(joined, "Done 1") || !strings.Contains(joined, "Done 2") {
			t.Fatalf("expected both answers in one turn, got %+v", gotBodies)
		}
		tf.endDone(t, p.Jobs[0], "1 and 2 are done; still waiting for 3.")

		// WorkerThree answers after T2 ended: it is the last open waiter so T3 starts immediately.
		r3 := must(e.MessageAgent(ctx, w3Key, MessageAgentInput{To: tf.top.UserID, Task: tf.issue3.ID, Text: "Done 3"}))(t)
		if r3.JobID == r1.JobID || r3.JobID == t1.ID {
			t.Fatalf("expected fresh talk job for third answer, got %+v", r3)
		}
		p3 := tf.pollRunning(t, 4)
		if len(p3.Jobs) != 1 || p3.Jobs[0].ID != r3.JobID {
			t.Fatalf("expected immediate talk turn for last open waiter, got %+v", p3.Jobs)
		}
		tf.endDone(t, p3.Jobs[0], "All three done.")
		// No issue jobs were created for Top on any of the three issues.
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id IS NOT NULL AND agent_id = ?`, tf.top.UserID); n != 0 {
			t.Fatalf("expected 0 issue jobs for Top, got %d", n)
		}

		// Two answers arriving back-to-back with no third waiter open flush immediately into one turn.
		t4 := must(e.PostTalkMessage(ctx, e.owner, e.p.ID, tf.top.UserID, "Quick check 1 and 2"))(t)
		t4RJ, t4Key := tf.startJob(t, t4.ID)
		must(e.MessageAgent(ctx, t4Key, MessageAgentInput{To: tf.w1.UserID, Task: tf.issue1.ID, Text: "Q1"}))(t)
		must(e.MessageAgent(ctx, t4Key, MessageAgentInput{To: tf.w2.UserID, Task: tf.issue2.ID, Text: "Q2"}))(t)
		tf.endDone(t, t4RJ, "Asked 1 and 2.")
		br1 := must(e.MessageAgent(ctx, w1Key, MessageAgentInput{To: tf.top.UserID, Task: tf.issue1.ID, Text: "A1"}))(t)
		if pWait := tf.pollRunning(t, 4); len(pWait.Jobs) != 0 {
			t.Fatalf("expected job held while WorkerTwo is still waiting, got %+v", pWait.Jobs)
		}
		br2 := must(e.MessageAgent(ctx, w2Key, MessageAgentInput{To: tf.top.UserID, Task: tf.issue2.ID, Text: "A2"}))(t)
		if br2.JobID != br1.JobID {
			t.Fatalf("expected both answers gathered in %s, got %s", br1.JobID, br2.JobID)
		}
		pBoth := tf.pollRunning(t, 4)
		if len(pBoth.Jobs) != 1 || pBoth.Jobs[0].ID != br1.JobID {
			t.Fatalf("expected immediate flush when last waiter answered, got %+v", pBoth.Jobs)
		}
		tf.endDone(t, pBoth.Jobs[0], "Both done.")
		// Verify a human message during a gather window clears not_before immediately.
		t5 := must(e.PostTalkMessage(ctx, e.owner, e.p.ID, tf.top.UserID, "Another check"))(t)
		t5RJ, t5Key := tf.startJob(t, t5.ID)
		must(e.MessageAgent(ctx, t5Key, MessageAgentInput{To: tf.w1.UserID, Task: tf.issue1.ID, Text: "Q1b"}))(t)
		must(e.MessageAgent(ctx, t5Key, MessageAgentInput{To: tf.w2.UserID, Task: tf.issue2.ID, Text: "Q2b"}))(t)
		tf.endDone(t, t5RJ, "Asked both.")
		cr1 := must(e.MessageAgent(ctx, w1Key, MessageAgentInput{To: tf.top.UserID, Task: tf.issue1.ID, Text: "A1b"}))(t)
		humanDuring := must(e.PostTalkMessage(ctx, e.owner, e.p.ID, tf.top.UserID, "Any news?"))(t)
		if humanDuring.ID != cr1.JobID || humanDuring.NotBefore != nil {
			t.Fatalf("expected human message to clear gather delay on %s, got %+v", cr1.JobID, humanDuring)
		}
	})
}

func TestTalkNoAnswerConditionsAndLateAnswer(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		tf := newTalkTeam(t, e)

		// 1) Paused agent.
		pausedBot := e.agent(e.owner, "PausedBot")
		must(e.SetAgentSetup(ctx, e.owner, pausedBot.UserID, AgentSetupInput{
			RunnerID: &tf.f.runner.ID, Program: "codex", WorksFor: worksForMembers, Enabled: true,
		}))(t)
		e.sql(`UPDATE users SET agent_paused_at = ? WHERE id = ?`, tf.f.now.UnixMilli(), pausedBot.UserID)
		must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{Role: "Paused", AgentID: pausedBot.UserID, ParentID: &tf.nTop.ID}))(t)

		// 2) Agent with no runner.
		noRunnerBot := e.agent(e.owner, "NoRunnerBot")
		must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{Role: "NoRunner", AgentID: noRunnerBot.UserID, ParentID: &tf.nTop.ID}))(t)

		// 3) Agent on a separate runner that goes away.
		awayCode := must(e.CreateRunnerCode(ctx, e.owner))(t)
		awayRunner := must(e.PairRunner(ctx, PairRunnerInput{Code: awayCode.Code, Name: "AwayBox"}, "192.0.2.99"))(t)
		awayBot := e.agent(e.owner, "AwayBot")
		must(e.SetAgentSetup(ctx, e.owner, awayBot.UserID, AgentSetupInput{
			RunnerID: &awayRunner.Runner.ID, Program: "codex", WorksFor: worksForMembers, Enabled: true,
		}))(t)
		must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{Role: "Away", AgentID: awayBot.UserID, ParentID: &tf.nTop.ID}))(t)

		t1 := must(e.PostTalkMessage(ctx, e.owner, e.p.ID, tf.top.UserID, "Check everyone"))(t)
		t1RJ, t1Key := tf.startJob(t, t1.ID)

		must(e.MessageAgent(ctx, t1Key, MessageAgentInput{To: pausedBot.UserID, Task: tf.issue1.ID, Text: "Paused?"}))(t)
		must(e.MessageAgent(ctx, t1Key, MessageAgentInput{To: noRunnerBot.UserID, Task: tf.issue1.ID, Text: "Runner?"}))(t)
		// AwayRunner has never polled -> runner_away right away, yet the receiver job stays queued for late reply.
		awayAsk := must(e.MessageAgent(ctx, t1Key, MessageAgentInput{To: awayBot.UserID, Task: tf.issue1.ID, Text: "Away?"}))(t)
		if !awayAsk.Queued {
			t.Fatalf("expected away worker job still queued for late answer: %+v", awayAsk)
		}

		// Waiting list must be empty since paused, no_runner, and runner_away all ended immediately.
		talk := must(e.ProjectTalk(ctx, e.owner, e.p.ID, tf.top.UserID))(t)
		if len(talk.WaitingFor) != 0 {
			t.Fatalf("expected 0 open waiters for paused/no_runner/away, got %+v", talk.WaitingFor)
		}
		msgs := must(e.TalkMessages(ctx, e.owner, e.p.ID, tf.top.UserID, "", 50))(t)
		gotReasons := map[string]string{}
		for _, m := range msgs {
			if m.Kind == "no_answer" {
				if m.AuthorID != nil {
					t.Fatalf("no_answer message must have nil author_id: %+v", m)
				}
				gotReasons[deref(m.AgentID)] = m.Reason
			}
		}
		if gotReasons[pausedBot.UserID] != talkNoAnswerPaused || gotReasons[noRunnerBot.UserID] != talkNoAnswerNoRunner || gotReasons[awayBot.UserID] != talkNoAnswerRunnerAway {
			t.Fatalf("unexpected immediate no_answer reasons: %+v", gotReasons)
		}
		tf.endDone(t, t1RJ, "Paused, no runner and runner away noted.")

		// 4) Job ended without writing back, including followUpJob carry-over when question was undelivered!
		must(e.UpdateIssue(ctx, e.owner, tf.issue2.ID, IssueInput{AssigneeID: &tf.w1.UserID}))(t)
		var firstW1JobID string
		e.ok(e.DB.Q().Get(ctx, &firstW1JobID, `SELECT id FROM agent_jobs WHERE issue_id = ? AND agent_id = ? ORDER BY id DESC LIMIT 1`, tf.issue2.ID, tf.w1.UserID))
		firstW1RJ, _ := tf.startJob(t, firstW1JobID)

		t2 := must(e.PostTalkMessage(ctx, e.owner, e.p.ID, tf.top.UserID, "Ask worker 1"))(t)
		t2RJ, t2Key := tf.startJob(t, t2.ID)
		must(e.MessageAgent(ctx, t2Key, MessageAgentInput{To: tf.w1.UserID, Task: tf.issue2.ID, Text: "Status please"}))(t)
		tf.endDone(t, t2RJ, "Asked WorkerOne.")

		// First job ends BEFORE polling the new agent_message input -> followUpJob carries it over, waiter stays open!
		tf.endDone(t, firstW1RJ, "Initial pass done")
		talk = must(e.ProjectTalk(ctx, e.owner, e.p.ID, tf.top.UserID))(t)
		if len(talk.WaitingFor) != 1 || talk.WaitingFor[0].AgentID != tf.w1.UserID {
			t.Fatalf("expected waiter to remain open after undelivered carry-over, got %+v", talk.WaitingFor)
		}
		// Second job polls (receiving the question) and ends without calling message_agent back -> job_ended!
		var secondW1JobID string
		e.ok(e.DB.Q().Get(ctx, &secondW1JobID, `SELECT id FROM agent_jobs WHERE issue_id = ? AND agent_id = ? AND state = 'queued' ORDER BY id DESC LIMIT 1`, tf.issue2.ID, tf.w1.UserID))
		secondW1RJ, _ := tf.startJob(t, secondW1JobID)
		tf.endDone(t, secondW1RJ, "Finished without messaging back")

		talk = must(e.ProjectTalk(ctx, e.owner, e.p.ID, tf.top.UserID))(t)
		if len(talk.WaitingFor) != 0 {
			t.Fatalf("expected waiter closed on job_ended, got %+v", talk.WaitingFor)
		}
		// Repeated sweep must not duplicate the no_answer notice.
		e.ok(e.SweepTalkWaiters(ctx, tf.f.now))
		e.ok(e.SweepTalkWaiters(ctx, tf.f.now))
		if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs inp JOIN agent_jobs j ON j.id = inp.job_id WHERE j.talk_id = ? AND inp.kind = ? AND inp.author_id = ?`,
			*t1.TalkID, inputKindTalkNoAnswer, tf.w1.UserID); n != 1 {
			t.Fatalf("expected exactly 1 job_ended notice for WorkerOne, got %d", n)
		}

		// Also drain any job already handed into tf.handed when firstW1JobID started.
		for id, rj := range tf.handed {
			if rj.Issue.Key == "" {
				delete(tf.handed, id)
				tf.endDone(t, rj, "Noted.")
			}
		}
		// 5) Busy agent stays open until fixed longest time (timeout), then closes once.
		// Drain pending talk job first so next message starts fresh.
		drainP := tf.pollRunning(t, 4)
		for _, rj := range drainP.Jobs {
			if rj.ID != "" {
				tf.pollRunning(t, 0)
				tf.ackInputs(t, drainP.Inputs)
				tf.endDone(t, rj, "Noted.")
			}
		}
		t3 := must(e.PostTalkMessage(ctx, e.owner, e.p.ID, tf.top.UserID, "Ask busy worker"))(t)
		t3RJ, t3Key := tf.startJob(t, t3.ID)
		busyAsk := must(e.MessageAgent(ctx, t3Key, MessageAgentInput{To: tf.w2.UserID, Task: tf.issue3.ID, Text: "Busy status?"}))(t)
		tf.endDone(t, t3RJ, "Asked WorkerTwo.")
		busyRJ, busyKey := tf.startJob(t, busyAsk.JobID)

		// Advance 14m while runner keeps checking in: busy agent is still allowed to answer!
		tf.f.now = tf.f.now.Add(14 * time.Minute)
		tf.f.poll("inst-talk", tf.activeRunning(t), 0)
		e.ok(e.SweepTalkWaiters(ctx, tf.f.now))
		talk = must(e.ProjectTalk(ctx, e.owner, e.p.ID, tf.top.UserID))(t)
		if len(talk.WaitingFor) != 1 || talk.WaitingFor[0].AgentID != tf.w2.UserID {
			t.Fatalf("expected busy waiter still open at 14m, got %+v", talk.WaitingFor)
		}

		// Advance past 15m deadline -> timeout!
		tf.f.now = tf.f.now.Add(2 * time.Minute)
		tf.f.poll("inst-talk", tf.activeRunning(t), 0)
		e.ok(e.SweepTalkWaiters(ctx, tf.f.now))
		e.ok(e.SweepTalkWaiters(ctx, tf.f.now))
		talk = must(e.ProjectTalk(ctx, e.owner, e.p.ID, tf.top.UserID))(t)
		if len(talk.WaitingFor) != 0 {
			t.Fatalf("expected busy waiter timed out at 16m, got %+v", talk.WaitingFor)
		}
		if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs inp JOIN agent_jobs j ON j.id = inp.job_id WHERE j.talk_id = ? AND inp.kind = ? AND inp.author_id = ?`,
			*t1.TalkID, inputKindTalkNoAnswer, tf.w2.UserID); n != 1 {
			t.Fatalf("expected exactly 1 timeout notice for WorkerTwo, got %d", n)
		}
		msgs = must(e.TalkMessages(ctx, e.owner, e.p.ID, tf.top.UserID, "", 50))(t)
		var timeoutMsg *TalkMessage
		for i := range msgs {
			if msgs[i].Kind == "no_answer" && deref(msgs[i].AgentID) == tf.w2.UserID {
				timeoutMsg = &msgs[i]
			}
		}
		if timeoutMsg == nil || timeoutMsg.Reason != talkNoAnswerTimeout {
			t.Fatalf("expected timeout TalkMessage for WorkerTwo, got %+v", timeoutMsg)
		}

		// 6) Late answer after timeout still reaches the chat (with late=true) and starts no issue job.
		lateRes := must(e.MessageAgent(ctx, busyKey, MessageAgentInput{To: tf.top.UserID, Task: tf.issue3.ID, Text: "Late reply: all good"}))(t)
		if !lateRes.Queued {
			t.Fatalf("expected late reply queued to chat: %+v", lateRes)
		}
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND agent_id = ?`, tf.issue3.ID, tf.top.UserID); n != 0 {
			t.Fatalf("expected no issue job for Top on late answer, got %d", n)
		}
		msgs = must(e.TalkMessages(ctx, e.owner, e.p.ID, tf.top.UserID, "", 50))(t)
		var lateMsg *TalkMessage
		for i := range msgs {
			if msgs[i].Kind == "agent_answer" && deref(msgs[i].AgentID) == tf.w2.UserID {
				lateMsg = &msgs[i]
			}
		}
		if lateMsg == nil || !lateMsg.Late || lateMsg.Body != "Late reply: all good" {
			t.Fatalf("expected late agent_answer TalkMessage, got %+v", lateMsg)
		}
		_ = busyRJ
	})
}

func TestTalkAnswerOutsideTextConfinement(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		tf := newTalkTeam(t, e)
		foreign := e.issue("Secret internal issue", IssueInput{StatusID: ptr(e.p.status("Todo"))})

		// Accepted error source issue gives a confined worker job (outside_issue=true).
		src := must(e.CreateErrorSource(ctx, e.owner, e.p.ID, ErrorSourceInput{Name: ptr("Prod")}))(t)
		extEv := must(e.ReceiveError(ctx, src.Token, "198.51.100.42", []byte(`{"title":"Outside boom","body":"trace"}`)))(t)
		must(e.AcceptOutsideIssue(ctx, e.owner, extEv.ID))(t)

		// Case 1: confined answer starts a new talk turn -> marks & confines it.
		t1 := must(e.PostTalkMessage(ctx, e.owner, e.p.ID, tf.top.UserID, "Check ext"))(t)
		t1RJ, t1Key := tf.startJob(t, t1.ID)
		extAsk := must(e.MessageAgent(ctx, t1Key, MessageAgentInput{To: tf.w1.UserID, Task: extEv.ID, Text: "What happened?"}))(t)
		tf.endDone(t, t1RJ, "Asked WorkerOne.")

		_, extW1Key := tf.startJob(t, extAsk.JobID)
		if !extW1Key.outsideConfined() {
			t.Fatalf("expected worker job on error source issue to be confined")
		}
		extAns := must(e.MessageAgent(ctx, extW1Key, MessageAgentInput{To: tf.top.UserID, Task: extEv.ID, Text: "Saw stacktrace"}))(t)
		_, talkTurnKey := tf.startJob(t, extAns.JobID)
		if !talkTurnKey.JobOutside || !talkTurnKey.outsideConfined() {
			t.Fatalf("expected new talk turn confined after outside answer, got %+v", talkTurnKey)
		}
		if _, err := e.Issue(ctx, talkTurnKey, foreign.ID); StatusOfCode(err) != "outside_scope" {
			t.Fatalf("expected outside_scope on confined talk turn reading foreign issue, got %v", err)
		}
		var inpFlags struct {
			Outside    bool `db:"outside"`
			OutsideJob bool `db:"outside_job"`
		}
		e.ok(e.DB.Q().Get(ctx, &inpFlags, `SELECT outside, outside_job FROM agent_job_inputs WHERE job_id = ? AND kind = ?`, extAns.JobID, inputKindTalkAgentAnswer))
		if !inpFlags.Outside || !inpFlags.OutsideJob {
			t.Fatalf("expected talk_answer input outside=true outside_job=true, got %+v", inpFlags)
		}
		e.ok(e.RunnerEnd(ctx, tf.f.ra, extAns.JobID, RunnerEndInput{Attempt: 1, Outcome: "done"}))

		// Case 2: clean answer gathered with confined answer in one turn -> still confined!
		t2 := must(e.PostTalkMessage(ctx, e.owner, e.p.ID, tf.top.UserID, "Check both"))(t)
		t2RJ, t2Key := tf.startJob(t, t2.ID)
		cleanAsk := must(e.MessageAgent(ctx, t2Key, MessageAgentInput{To: tf.w2.UserID, Task: tf.issue1.ID, Text: "Clean?"}))(t)
		must(e.MessageAgent(ctx, t2Key, MessageAgentInput{To: tf.w1.UserID, Task: extEv.ID, Text: "Dirty?"}))(t)
		tf.endDone(t, t2RJ, "Asked both.")
		_, cleanW2Key := tf.startJob(t, cleanAsk.JobID)
		cAns := must(e.MessageAgent(ctx, cleanW2Key, MessageAgentInput{To: tf.top.UserID, Task: tf.issue1.ID, Text: "Clean ok"}))(t)
		dAns := must(e.MessageAgent(ctx, extW1Key, MessageAgentInput{To: tf.top.UserID, Task: extEv.ID, Text: "Dirty ok"}))(t)
		if cAns.JobID != dAns.JobID {
			t.Fatalf("expected gathered job, got %s vs %s", cAns.JobID, dAns.JobID)
		}
		_, gatheredKey := tf.startJob(t, cAns.JobID)
		if !gatheredKey.outsideConfined() {
			t.Fatalf("expected gathered clean+dirty turn to be confined, got %+v", gatheredKey)
		}
		if _, err := e.Issue(ctx, gatheredKey, foreign.ID); StatusOfCode(err) != "outside_scope" {
			t.Fatalf("expected outside_scope on gathered talk turn, got %v", err)
		}
		e.ok(e.RunnerEnd(ctx, tf.f.ra, cAns.JobID, RunnerEndInput{Attempt: 1, Outcome: "done"}))

		// Case 3: confined answer delivered into an already-running clean talk job -> confines it right away!
		t3 := must(e.PostTalkMessage(ctx, e.owner, e.p.ID, tf.top.UserID, "Stay running"))(t)
		t3RJ, t3Key := tf.startJob(t, t3.ID)
		// Before outside answer arrives, T3 can read foreign.
		must(e.Issue(ctx, t3Key, foreign.ID))(t)
		must(e.MessageAgent(ctx, t3Key, MessageAgentInput{To: tf.w1.UserID, Task: extEv.ID, Text: "Check again"}))(t)
		must(e.MessageAgent(ctx, extW1Key, MessageAgentInput{To: tf.top.UserID, Task: extEv.ID, Text: "Outside detail"}))(t)
		reloadedKey := must(e.KeyActor(ctx, t3RJ.Key, "mcp", ""))(t)
		if !reloadedKey.outsideConfined() {
			t.Fatalf("expected running talk job key confined immediately after outside answer, got %+v", reloadedKey)
		}
		if _, err := e.Issue(ctx, reloadedKey, foreign.ID); StatusOfCode(err) != "outside_scope" {
			t.Fatalf("expected outside_scope on running talk job after outside answer, got %v", err)
		}
		var t3Flags struct {
			BrainOutside bool `db:"brain_outside"`
			OutsideIssue bool `db:"outside_issue"`
		}
		e.ok(e.DB.Q().Get(ctx, &t3Flags, `SELECT brain_outside, outside_issue FROM agent_jobs WHERE id = ?`, t3.ID))
		if !t3Flags.BrainOutside || !t3Flags.OutsideIssue {
			t.Fatalf("expected running talk job marked outside and confined immediately, got %+v", t3Flags)
		}
		// Deliver the queued dirty input on T3 before ending T3 so Case 4 starts fresh.
		tf.f.now = tf.f.now.Add(talkAnswerGatherWindow)
		tf.ackInputs(t, tf.pollRunning(t, 0).Inputs)
		e.ok(e.RunnerEnd(ctx, tf.f.ra, t3.ID, RunnerEndInput{Attempt: 1, Outcome: "done"}))

		// Case 4: unconfined sender that saw outside text (agents_internet=open) marks outside=true, outside_job=false.
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsInternet: ptr(internetOpen)}))(t)
		t4 := must(e.PostTalkMessage(ctx, e.owner, e.p.ID, tf.top.UserID, "Open net check"))(t)
		t4RJ, t4Key := tf.startJob(t, t4.ID)
		openAsk := must(e.MessageAgent(ctx, t4Key, MessageAgentInput{To: tf.w2.UserID, Task: tf.issue2.ID, Text: "Web check?"}))(t)
		tf.endDone(t, t4RJ, "Asked WorkerTwo.")
		_, openW2Key := tf.startJob(t, openAsk.JobID)
		openAns := must(e.MessageAgent(ctx, openW2Key, MessageAgentInput{To: tf.top.UserID, Task: tf.issue2.ID, Text: "Read docs"}))(t)
		var openInp struct {
			Outside    bool `db:"outside"`
			OutsideJob bool `db:"outside_job"`
		}
		e.ok(e.DB.Q().Get(ctx, &openInp, `SELECT outside, outside_job FROM agent_job_inputs WHERE job_id = ? AND kind = ?`, openAns.JobID, inputKindTalkAgentAnswer))
		if !openInp.Outside || openInp.OutsideJob {
			t.Fatalf("expected open-internet answer outside=true outside_job=false, got %+v", openInp)
		}
		_, openTalkKey := tf.startJob(t, openAns.JobID)
		if openTalkKey.outsideConfined() {
			t.Fatalf("expected unconfined open-internet answer not to confine talk turn")
		}
		var openBrainOut bool
		e.ok(e.DB.Q().Get(ctx, &openBrainOut, `SELECT brain_outside FROM agent_jobs WHERE id = ?`, openAns.JobID))
		if !openBrainOut {
			t.Fatalf("expected brain_outside=true on talk turn receiving open-internet answer")
		}
	})
}

func StatusOfCode(err error) string {
	_, code, _ := StatusOf(err)
	return code
}

func TestTalkTopAndTwoBelowEndToEndAndAccess(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		tf := newTalkTeam(t, e)
		outsider := e.join("Vera Viewer", "viewer")
		outsiderSub := e.Live.Subscribe(outsider.UserID, 0)
		defer e.Live.Unsubscribe(outsiderSub)
		ownerSub := e.Live.Subscribe(e.owner.UserID, 0)
		defer e.Live.Unsubscribe(ownerSub)

		// Human asks Top for a status update in the chat.
		t1 := must(e.PostTalkMessage(ctx, e.owner, e.p.ID, tf.top.UserID, "How are API and UI going?"))(t)
		t1RJ, t1Key := tf.startJob(t, t1.ID)

		// Top asks both workers below and ends its turn.
		a1 := must(e.MessageAgent(ctx, t1Key, MessageAgentInput{To: tf.w1.UserID, Task: tf.issue1.ID, Text: "Quick status?"}))(t)
		a2 := must(e.MessageAgent(ctx, t1Key, MessageAgentInput{To: tf.w2.UserID, Task: tf.issue2.ID, Text: "Quick status?"}))(t)
		tf.endDone(t, t1RJ, "Asked WorkerOne and WorkerTwo.")

		// Waiting list shows both.
		talk := must(e.ProjectTalk(ctx, e.owner, e.p.ID, tf.top.UserID))(t)
		if len(talk.WaitingFor) != 2 {
			t.Fatalf("expected 2 waiters, got %+v", talk.WaitingFor)
		}

		// Non-owner viewer sees neither the waiting list nor the answers nor live updates.
		e.refused(skip(e.ProjectTalk(ctx, outsider, e.p.ID, tf.top.UserID)), "forbidden")
		e.refused(skip(e.TalkMessages(ctx, outsider, e.p.ID, tf.top.UserID, "", 50)), "forbidden")
		if talks := must(e.ProjectTalks(ctx, outsider, e.p.ID))(t); len(talks) != 0 {
			t.Fatalf("expected viewer to see 0 talks, got %+v", talks)
		}
		// Verify non-owner viewer received no talk.changed or talk-scoped live events.
		for drained := true; drained; {
			select {
			case m := <-outsiderSub.C:
				if m.TalkID != "" || m.Kind == "talk.changed" {
					t.Fatalf("non-owner viewer received talk live event: %+v", m)
				}
			default:
				drained = false
			}
		}
		if drainTalkChanged(ownerSub.C) == 0 {
			t.Fatal("expected owner to receive talk.changed")
		}

		// Both workers reply back.
		_, w1Key := tf.startJob(t, a1.JobID)
		_, w2Key := tf.startJob(t, a2.JobID)
		r1 := must(e.MessageAgent(ctx, w1Key, MessageAgentInput{To: tf.top.UserID, Task: tf.issue1.ID, Text: "API PR is ready."}))(t)
		r2 := must(e.MessageAgent(ctx, w2Key, MessageAgentInput{To: tf.top.UserID, Task: tf.issue2.ID, Text: "UI tests pass."}))(t)
		if r1.JobID != r2.JobID {
			t.Fatalf("expected one gathered turn for both replies, got %s and %s", r1.JobID, r2.JobID)
		}

		// Top wakes once, writes a single summary.
		p2 := tf.pollRunning(t, 4)
		if len(p2.Jobs) != 1 || p2.Jobs[0].ID != r1.JobID {
			t.Fatalf("expected single summary turn %s, got %+v", r1.JobID, p2.Jobs)
		}
		tf.endDone(t, p2.Jobs[0], "Summary: API PR is ready; UI tests pass.")

		// Waiting list is empty now.
		talk = must(e.ProjectTalk(ctx, e.owner, e.p.ID, tf.top.UserID))(t)
		if len(talk.WaitingFor) != 0 {
			t.Fatalf("expected empty waiting_for after summary, got %+v", talk.WaitingFor)
		}

		// TalkMessages contains human message, Top's first line, both agent answers, and summary.
		msgs := must(e.TalkMessages(ctx, e.owner, e.p.ID, tf.top.UserID, "", 50))(t)
		var agentAns, human, ownAns int
		for _, m := range msgs {
			switch m.Kind {
			case "message":
				human++
			case "answer":
				ownAns++
			case "agent_answer":
				agentAns++
				if m.AuthorID != nil || m.AgentID == nil || m.AgentName == "" || m.IssueKey == "" {
					t.Fatalf("incomplete agent_answer: %+v", m)
				}
			}
		}
		if human != 1 || ownAns != 2 || agentAns != 2 {
			t.Fatalf("unexpected talk message counts: human=%d own=%d agent=%d msgs=%+v", human, ownAns, agentAns, msgs)
		}

		// Cursor pagination walks across all message kinds cleanly.
		page1 := must(e.TalkMessages(ctx, e.owner, e.p.ID, tf.top.UserID, "", 2))(t)
		page2 := must(e.TalkMessages(ctx, e.owner, e.p.ID, tf.top.UserID, page1[len(page1)-1].ID, 10))(t)
		if len(page1)+len(page2) != len(msgs) {
			t.Fatalf("pagination mismatch: %d + %d != %d", len(page1), len(page2), len(msgs))
		}
		_ = store.NewID()

		// Non-owner viewer still cannot read the finished answers either.
		e.refused(skip(e.TalkMessages(ctx, outsider, e.p.ID, tf.top.UserID, "", 50)), "forbidden")
		for drained := true; drained; {
			select {
			case m := <-outsiderSub.C:
				if m.TalkID != "" || m.Kind == "talk.changed" {
					t.Fatalf("non-owner viewer received talk live event after replies: %+v", m)
				}
			default:
				drained = false
			}
		}
	})
}
