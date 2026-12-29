package service

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/store"
)

func TestWaitingQuestionsRules(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
		e.clock = func() time.Time { return now }

		nora := e.join("Nora", "member")
		mia := e.join("Mia", "member")
		viewer := e.join("Vera", "viewer")
		asker := e.agent(e.owner, "Asker")
		noraBot := e.agent(nora, "NoraBot")
		noraKey := e.key(nora, "", []string{ScopeRead, ScopeWrite})
		noReadKey := noraBot
		noReadKey.Scopes = nil
		viewerBot := e.key(viewer, "", []string{ScopeRead})
		jobBot := noraBot
		jobBot.JobID = "job-1"

		// Helper to create an open question/plan assigned to asker.
		askOn := func(proj ProjectDetail, title string, in QuestionInput) (IssueDetail, Question) {
			is := must(e.CreateIssue(ctx, mia, proj.ID, IssueInput{Title: &title}))(t)
			must(e.ClaimIssue(ctx, asker, is.ID, ClaimInput{}))(t)
			if in.Body == "" && in.Plan == "" {
				in.Body = "SECRET_QUESTION_WORDS"
				in.Options = twoWays
			}
			q := must(e.AskQuestion(ctx, asker, is.ID, in))(t)
			return is, q
		}

		// No waiting questions initially.
		if got := e.WaitingQuestionsNotice(ctx, noraBot, "", "codex", e.p.ID); got != "" {
			t.Fatalf("expected empty notice, got %q", got)
		}

		// 1. Named to Nora -> told to Nora's agent and Nora's own key, not Mia, not job key, not no-read key.
		isNamed, _ := askOn(e.p, "SECRET_TITLE_NAMED", QuestionInput{
			Body: "SECRET_BODY_NAMED", Explanation: "SECRET_EXPLANATION", Options: twoWays, ToUserID: nora.UserID,
		})
		// 2. Named to Mia -> NOT told to Nora.
		askOn(e.p, "For Mia", QuestionInput{ToUserID: mia.UserID})
		// 3. Unnamed, for_person=false -> NOT told even when Nora is reporter.
		isPlain := must(e.CreateIssue(ctx, nora, e.p.ID, IssueInput{Title: ptr("Plain")}))(t)
		must(e.ClaimIssue(ctx, asker, isPlain.ID, ClaimInput{}))(t)
		must(e.AskQuestion(ctx, asker, isPlain.ID, QuestionInput{Body: "Plain?", Options: twoWays}))(t)
		// 4. Unnamed, for_person=true where Nora is reporter -> told to Nora.
		isForPerson := must(e.CreateIssue(ctx, nora, e.p.ID, IssueInput{Title: ptr("ForPerson")}))(t)
		must(e.ClaimIssue(ctx, asker, isForPerson.ID, ClaimInput{}))(t)
		must(e.AskQuestion(ctx, asker, isForPerson.ID, QuestionInput{Body: "Decision?", Options: twoWays, ForPerson: true}))(t)
		// 5. Plan named to Nora -> told to Nora.
		isPlan, _ := askOn(e.p, "PlanForNora", QuestionInput{Plan: "SECRET_PLAN_TEXT", ToUserID: nora.UserID})
		// 6. Named to viewer (downgraded after being named) -> not told to viewer.
		isViewer, _ := askOn(e.p, "ForViewer", QuestionInput{ToUserID: mia.UserID})
		e.sql(`UPDATE questions SET to_user = ? WHERE issue_id = ?`, viewer.UserID, isViewer.ID)
		// 7. Answered, withdrawn, archived issue, resolved issue, deleted issue -> not told.
		_, qAns := askOn(e.p, "Answered", QuestionInput{ToUserID: nora.UserID})
		must(e.AnswerQuestion(ctx, nora, qAns.ID, "SQLite"))(t)
		_, qWithdrawn := askOn(e.p, "Withdrawn", QuestionInput{ToUserID: nora.UserID})
		must(e.WithdrawQuestion(ctx, asker, qWithdrawn.ID))(t)
		isArch, _ := askOn(e.p, "Archived", QuestionInput{ToUserID: nora.UserID})
		e.sql(`UPDATE issues SET archived_at = 1 WHERE id = ?`, isArch.ID)
		isDone, _ := askOn(e.p, "Done", QuestionInput{ToUserID: nora.UserID})
		e.sql(`UPDATE issues SET resolved_at = 1 WHERE id = ?`, isDone.ID)
		isDel, _ := askOn(e.p, "Deleted", QuestionInput{ToUserID: nora.UserID})
		e.sql(`UPDATE issues SET deleted_at = 1 WHERE id = ?`, isDel.ID)
		// 8. Archived project -> not told.
		archProj := e.project("Arch", "ARCH")
		askOn(archProj, "InArchProj", QuestionInput{ToUserID: nora.UserID})
		e.sql(`UPDATE projects SET archived_at = 1 WHERE id = ?`, archProj.ID)
		// 9. Out-of-reach project (limited key and private project the agent is not in).
		otherProj := e.project("Other", "OTH")
		isOther, _ := askOn(otherProj, "InOtherProj", QuestionInput{ToUserID: nora.UserID})
		privProj := must(e.CreateProject(ctx, e.owner, e.ws.ID, ProjectInput{Name: ptr("Private"), Key: ptr("PRIV"), Visibility: ptr("private")}))(t)
		must(e.SetProjectMember(ctx, e.owner, privProj.ID, nora.UserID, "member"))(t)
		must(e.SetProjectMember(ctx, e.owner, privProj.ID, mia.UserID, "member"))(t)
		must(e.SetProjectMember(ctx, e.owner, privProj.ID, asker.UserID, "member"))(t)
		isPriv, _ := askOn(privProj, "InPrivProj", QuestionInput{ToUserID: nora.UserID})

		notifsBefore := e.count(`SELECT COUNT(*) FROM notifications`)
		mailsBefore := e.count(`SELECT COUNT(*) FROM notification_mails`)
		sentBefore := len(e.mails())

		// Advance past 1 minute so noraBot refreshes.
		now = now.Add(waitCheckInterval)

		// Job key and no-read key and viewer get nothing.
		if got := e.WaitingQuestionsNotice(ctx, jobBot, "", "codex", e.p.ID); got != "" {
			t.Errorf("job key got %q, want empty", got)
		}
		if got := e.WaitingQuestionsNotice(ctx, noReadKey, "", "codex", e.p.ID); got != "" {
			t.Errorf("no-read key got %q, want empty", got)
		}
		if got := e.WaitingQuestionsNotice(ctx, viewerBot, "", "codex", e.p.ID); got != "" {
			t.Errorf("viewer agent got %q, want empty", got)
		}

		// Calling without a project returns nothing for project-scoped questions.
		if got := e.WaitingQuestionsNotice(ctx, noraBot, "", "codex", ""); got != "" {
			t.Errorf("call without project got %q, want empty", got)
		}

		// Full agent key calling in e.p sees ONLY e.p items (isNamed, isForPerson, isPlan), not otherProj or privProj.
		got := e.WaitingQuestionsNotice(ctx, noraBot, "", "codex", e.p.ID)
		for _, want := range []string{"2 questions and 1 plan wait for your owner", isNamed.Key, isForPerson.Key, isPlan.Key} {
			if !strings.Contains(got, want) {
				t.Errorf("notice %q missing %q", got, want)
			}
		}
		for _, forbid := range []string{isOther.Key, isPriv.Key, isPlain.Key, isViewer.Key, isArch.Key, isDone.Key, isDel.Key, "SECRET_"} {
			if strings.Contains(got, forbid) {
				t.Errorf("notice %q must not contain %q", got, forbid)
			}
		}
		// Calling in otherProj immediately hears isOther (it was NOT held by the e.p call!).
		otherGot := e.WaitingQuestionsNotice(ctx, noraBot, "", "codex", otherProj.ID)
		if !strings.Contains(otherGot, "1 question waits for your owner: "+isOther.Key+".") || strings.Contains(otherGot, isNamed.Key) {
			t.Errorf("otherProj notice got %q", otherGot)
		}

		// Person's own key sees isPriv when calling in privProj (and not held by noraBot).
		privGot := e.WaitingQuestionsNotice(ctx, noraKey, "", "codex", privProj.ID)
		if !strings.Contains(privGot, "1 question waits for your owner: "+isPriv.Key+".") {
			t.Errorf("person key in privProj got %q", privGot)
		}
		// Person's own key sees e.p items after the 10-minute hold expires.
		now = now.Add(mailboxHoldTTL)
		personGot := e.WaitingQuestionsNotice(ctx, noraKey, "", "codex", e.p.ID)
		if !strings.Contains(personGot, "2 questions and 1 plan wait for your owner") || strings.Contains(personGot, isPriv.Key) {
			t.Errorf("person key in e.p got %q", personGot)
		}

		// Limited key sees ONLY e.p (neither key nor count of otherProj/privProj) after the 10-minute hold expires.
		now = now.Add(mailboxHoldTTL)
		limitedKey := e.key(nora, noraBot.UserID, []string{ScopeRead}, e.p.ID)
		limGot := e.WaitingQuestionsNotice(ctx, limitedKey, "", "codex", e.p.ID)
		if !strings.Contains(limGot, "2 questions and 1 plan wait for your owner") {
			t.Errorf("limited key got %q, want 2 questions and 1 plan", limGot)
		}
		if strings.Contains(limGot, isOther.Key) || strings.Contains(limGot, isPriv.Key) {
			t.Errorf("limited key leaked project: %q", limGot)
		}
		if limOther := e.WaitingQuestionsNotice(ctx, limitedKey, "", "codex", otherProj.ID); limOther != "" {
			t.Errorf("limited key in otherProj got %q, want empty", limOther)
		}

		// Verify no notifications or mails were created by checking waiting questions.
		if e.count(`SELECT COUNT(*) FROM notifications`) != notifsBefore ||
			e.count(`SELECT COUNT(*) FROM notification_mails`) != mailsBefore ||
			len(e.mails()) != sentBefore {
			t.Errorf("reading waiting questions changed notifications or mails")
		}

		// When Nora loses write access on the named question, wait rules fall back to NeedsYou.
		// Here qNamed was on an issue reported by Mia, so when Nora is downgraded to viewer she loses it.
		e.sql(`UPDATE workspace_members SET role = 'viewer' WHERE workspace_id = ? AND user_id = ?`, e.ws.ID, nora.UserID)
		now = now.Add(waitCheckInterval)
		if got := e.WaitingQuestionsNotice(ctx, noraBot, "", "other-client", e.p.ID); got != "" {
			t.Errorf("downgraded owner got %q, want empty", got)
		}

		// Restore Nora; now test fallback when named person (Mia) loses write access on a question Nora reported.
		e.sql(`UPDATE workspace_members SET role = 'member' WHERE workspace_id = ? AND user_id = ?`, e.ws.ID, nora.UserID)
		isFallback := must(e.CreateIssue(ctx, nora, e.p.ID, IssueInput{Title: ptr("Fallback")}))(t)
		must(e.ClaimIssue(ctx, asker, isFallback.ID, ClaimInput{}))(t)
		must(e.AskQuestion(ctx, asker, isFallback.ID, QuestionInput{Body: "Fallback?", Options: twoWays, ToUserID: mia.UserID}))(t)
		e.sql(`UPDATE workspace_members SET role = 'viewer' WHERE workspace_id = ? AND user_id = ?`, e.ws.ID, mia.UserID)
		now = now.Add(waitCheckInterval)
		fbGot := e.WaitingQuestionsNotice(ctx, noraBot, "", "fallback-client", e.p.ID)
		if !strings.Contains(fbGot, isFallback.Key) {
			t.Errorf("expected fallback question %s in %q", isFallback.Key, fbGot)
		}
	})
}

func TestWaitingQuestionsClockSessionsAndDuplicates(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		now := time.Date(2026, 12, 26, 14, 0, 0, 0, time.UTC)
		e.clock = func() time.Time { return now }

		nora := e.join("Nora", "member")
		asker := e.agent(e.owner, "Asker")
		noraBot := e.agent(nora, "NoraBot")
		s1 := e.SealClient(noraBot, Client{Name: "codex", Version: "1"})
		s2 := e.SealClient(noraBot, Client{Name: "codex", Version: "1"})
		if s1 == s2 {
			t.Fatal("expected distinct sealed session IDs")
		}

		// Two workspaces both with project key DUP -> both have issue DUP-1.
		ws2 := must(e.CreateWorkspace(ctx, e.owner, WorkspaceInput{Name: ptr("Second")}))(t)
		e.sql(`INSERT INTO workspace_members (workspace_id, user_id, role, joined_at) VALUES (?, ?, 'member', 1)`, ws2.ID, nora.UserID)
		e.sql(`INSERT INTO workspace_members (workspace_id, user_id, role, joined_at) VALUES (?, ?, 'member', 1)`, ws2.ID, asker.UserID)
		e.sql(`INSERT INTO workspace_members (workspace_id, user_id, role, joined_at) VALUES (?, ?, 'member', 1)`, ws2.ID, noraBot.UserID)
		p1 := e.project("Dup One", "DUP")
		p2 := must(e.CreateProject(ctx, e.owner, ws2.ID, ProjectInput{Name: ptr("Dup Two"), Key: ptr("DUP")}))(t)

		// Initially nothing waits (populates cache at now and records p1 on s1).
		if got := e.WaitingQuestionsNotice(ctx, noraBot, s1, "codex 1", p1.ID); got != "" {
			t.Fatalf("unexpected initial notice: %q", got)
		}

		// Ask first DUP-1 question: mailArrived drops Nora's cache right after commit.
		is1 := must(e.CreateIssue(ctx, e.owner, p1.ID, IssueInput{Title: ptr("First DUP")}))(t)
		must(e.ClaimIssue(ctx, asker, is1.ID, ClaimInput{}))(t)
		q1 := must(e.AskQuestion(ctx, asker, is1.ID, QuestionInput{Body: "First?", Options: twoWays, ToUserID: nora.UserID}))(t)

		// Direct SQL changes bypass mailArrived, so the 1-minute cache hides them until expiry.
		e.sql(`UPDATE questions SET state = 'withdrawn', closed_at = 1 WHERE id = ?`, q1.ID)
		// Populate cache with empty state, then flip back via SQL without mailArrived.
		if got := e.WaitingQuestionsNotice(ctx, noraBot, s1, "codex 1", ""); got != "" {
			t.Fatalf("unexpected notice for withdrawn question: %q", got)
		}
		e.sql(`UPDATE questions SET state = 'open', closed_at = NULL WHERE id = ?`, q1.ID)
		now = now.Add(59 * time.Second)
		if got := e.WaitingQuestionsNotice(ctx, noraBot, s1, "codex 1", ""); got != "" {
			t.Fatalf("told before 1 minute cache expiry: %q", got)
		}

		// At exactly 1 minute, s1 (which remembers p1 even across empty waitingItems!) hears DUP-1 once; second call stays silent.
		now = now.Add(time.Second)
		got1 := e.WaitingQuestionsNotice(ctx, noraBot, s1, "codex 1", "")
		if !strings.Contains(got1, "1 question waits for your owner: DUP-1.") {
			t.Fatalf("s1 got %q", got1)
		}
		if again := e.WaitingQuestionsNotice(ctx, noraBot, s1, "codex 1", ""); again != "" {
			t.Fatalf("s1 repeated notice: %q", again)
		}

		// Second session of the same owner is suppressed during the 10-minute hold, then told once.
		if early := e.WaitingQuestionsNotice(ctx, noraBot, s2, "codex 1", p1.ID); early != "" {
			t.Fatalf("s2 got notice inside 10-minute hold: %q", early)
		}
		now = now.Add(mailboxHoldTTL)
		got2 := e.WaitingQuestionsNotice(ctx, noraBot, s2, "codex 1", "")
		if !strings.Contains(got2, "1 question waits for your owner: DUP-1.") {
			t.Fatalf("s2 got %q", got2)
		}
		if again := e.WaitingQuestionsNotice(ctx, noraBot, s2, "codex 1", ""); again != "" {
			t.Fatalf("s2 repeated notice: %q", again)
		}

		// Second DUP-1 in another workspace must not be hidden by the first DUP-1 key,
		// and is not shown until the session uses p2.
		is2 := must(e.CreateIssue(ctx, e.owner, p2.ID, IssueInput{Title: ptr("Second DUP")}))(t)
		if is2.Key != is1.Key {
			t.Fatalf("expected matching keys, got %s vs %s", is1.Key, is2.Key)
		}
		must(e.ClaimIssue(ctx, asker, is2.ID, ClaimInput{}))(t)
		must(e.AskQuestion(ctx, asker, is2.ID, QuestionInput{Body: "Second?", Options: twoWays, ToUserID: nora.UserID}))(t)
		now = now.Add(waitCheckInterval)
		if silent := e.WaitingQuestionsNotice(ctx, noraBot, s1, "codex 1", ""); silent != "" {
			t.Fatalf("s1 heard p2 DUP-1 before using p2: %q", silent)
		}
		dupGot := e.WaitingQuestionsNotice(ctx, noraBot, s1, "codex 1", p2.ID)
		if !strings.Contains(dupGot, "1 question waits for your owner: DUP-1.") {
			t.Fatalf("second DUP-1 was hidden from s1: %q", dupGot)
		}
		// A brand new session s3 that uses both p1 and p2 sees BOTH DUP-1 entries counted together once both holds expire.
		now = now.Add(mailboxHoldTTL)
		s3 := e.SealClient(noraBot, Client{Name: "codex", Version: "1"})
		_ = e.WaitingQuestionsNotice(ctx, noraBot, s3, "codex 1", p1.ID)
		// Reset holds so s3 hears both p1 and p2 on a fresh check once both are remembered.
		e.sql(`DELETE FROM mailbox_items`)
		e.waiting.mu.Lock()
		delete(e.waiting.keys[noraBot.KeyID].sessions, sessionDigest("session", s3))
		e.waiting.mu.Unlock()
		dupBoth := e.WaitingQuestionsNotice(ctx, noraBot, s3, "codex 1", p2.ID)
		if !strings.Contains(dupBoth, "2 questions wait for your owner: DUP-1, DUP-1.") {
			t.Fatalf("expected both DUP-1 counted for s3, got %q", dupBoth)
		}

		// Forged and oversized session IDs fall back to program key and cannot grow memory.
		for i := range waitMaxSessionsKey + 10 {
			fake := fmt.Sprintf("forged-%d-%s", i, strings.Repeat("x", 100))
			if i == 0 {
				fake = strings.Repeat("y", maxSession+1)
			}
			_ = e.WaitingQuestionsNotice(ctx, noraBot, fake, "forged-prog", p1.ID)
		}
		e.waiting.mu.Lock()
		nSess := len(e.waiting.keys[noraBot.KeyID].sessions)
		e.waiting.mu.Unlock()
		// s1, s2, s3 + single fallback entry for "forged-prog" = 4.
		if nSess != 4 {
			t.Errorf("expected 4 sessions after forged IDs, got %d", nSess)
		}

		// Session from another key is rejected by OpenClient and falls back to program.
		otherBot := e.agent(e.owner, "OtherBot")
		otherSess := e.SealClient(otherBot, Client{Name: "other", Version: "1"})
		_ = e.WaitingQuestionsNotice(ctx, noraBot, otherSess, "borrowed-prog", p1.ID)
		e.waiting.mu.Lock()
		if got := len(e.waiting.keys[noraBot.KeyID].sessions); got != 5 {
			t.Errorf("expected 5 sessions after borrowed ID, got %d", got)
		}
		e.waiting.mu.Unlock()

		// Concurrent calls deliver a new question exactly once across goroutines.
		is3 := must(e.CreateIssue(ctx, e.owner, p1.ID, IssueInput{Title: ptr("Concurrent")}))(t)
		must(e.ClaimIssue(ctx, asker, is3.ID, ClaimInput{}))(t)
		must(e.AskQuestion(ctx, asker, is3.ID, QuestionInput{Body: "Race?", Options: twoWays, ToUserID: nora.UserID}))(t)
		now = now.Add(waitCheckInterval)

		var (
			wg      sync.WaitGroup
			mu      sync.Mutex
			notices []string
		)
		for range 8 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if n := e.WaitingQuestionsNotice(ctx, noraBot, s1, "codex 1", ""); n != "" {
					mu.Lock()
					notices = append(notices, n)
					mu.Unlock()
				}
			}()
		}
		wg.Wait()
		if len(notices) != 1 || !strings.Contains(notices[0], is3.Key) {
			t.Errorf("concurrent calls produced %d notices: %v", len(notices), notices)
		}

		// Failing read returns "" cleanly and does not panic or fail.
		canceled, cancel := context.WithCancel(ctx)
		cancel()
		now = now.Add(waitCheckInterval)
		if got := e.WaitingQuestionsNotice(canceled, noraBot, s1, "codex 1", ""); got != "" {
			t.Errorf("failed read returned %q, want empty", got)
		}
	})
}

func TestWaitingQuestionsCapAndEleven(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		now := time.Date(2026, 12, 26, 15, 0, 0, 0, time.UTC)
		e.clock = func() time.Time { return now }

		nora := e.join("Nora", "member")
		asker := e.agent(e.owner, "Asker")
		noraBot := e.agent(nora, "NoraBot")
		var keys []string
		for i := range 11 {
			title := fmt.Sprintf("Q %d", i+1)
			is := must(e.CreateIssue(ctx, e.owner, e.p.ID, IssueInput{Title: &title}))(t)
			must(e.ClaimIssue(ctx, asker, is.ID, ClaimInput{}))(t)
			must(e.AskQuestion(ctx, asker, is.ID, QuestionInput{Body: "Which?", Options: twoWays, ToUserID: nora.UserID}))(t)
			keys = append(keys, is.Key)
		}
		got := e.WaitingQuestionsNotice(ctx, noraBot, "", "client", e.p.ID)
		if !strings.Contains(got, "11 questions wait for your owner: ") || !strings.Contains(got, " and 1 more.") {
			t.Fatalf("unexpected 11-question notice: %q", got)
		}
		for _, k := range keys[:10] {
			if !strings.Contains(got, k) {
				t.Errorf("notice %q missing key %s", got, k)
			}
		}
		if strings.Contains(got, keys[10]) {
			t.Errorf("notice %q should omit 11th key %s", got, keys[10])
		}

		// Verify memory cap evicts oldest sessions per key.
		for i := range waitMaxSessionsKey + 5 {
			now = now.Add(time.Millisecond)
			_ = e.WaitingQuestionsNotice(ctx, noraBot, "", fmt.Sprintf("prog-%d", i), e.p.ID)
		}
		e.waiting.mu.Lock()
		if n := len(e.waiting.keys[noraBot.KeyID].sessions); n > waitMaxSessionsKey {
			t.Errorf("sessions per key = %d, exceeds cap %d", n, waitMaxSessionsKey)
		}
		e.waiting.mu.Unlock()
	})
}

func TestWaitingQuestionsProjectScopingAndMemory(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		now := time.Date(2026, 12, 26, 16, 0, 0, 0, time.UTC)
		e.clock = func() time.Time { return now }

		alice := e.join("Alice", "member")
		asker := e.agent(e.owner, "Asker")
		bot := e.agent(alice, "Bot")
		projA := e.p
		projB := e.project("Cedar", "CED")

		sA := e.SealClient(bot, Client{Name: "claude-code", Version: "1"})
		sB := e.SealClient(bot, Client{Name: "claude-code", Version: "1"})

		// 1. Verified session records projA while nothing waits; clearing sessions must preserve projA.
		if got := e.WaitingQuestionsNotice(ctx, bot, sA, "claude-code 1", projA.ID); got != "" {
			t.Fatalf("expected empty notice, got %q", got)
		}
		if got := e.WaitingQuestionsNotice(ctx, bot, sB, "claude-code 1", projB.ID); got != "" {
			t.Fatalf("expected empty notice, got %q", got)
		}
		isA := must(e.CreateIssue(ctx, e.owner, projA.ID, IssueInput{Title: ptr("Task A")}))(t)
		must(e.ClaimIssue(ctx, asker, isA.ID, ClaimInput{}))(t)
		must(e.AskQuestion(ctx, asker, isA.ID, QuestionInput{Body: "Question A?", Options: twoWays, ToUserID: alice.UserID}))(t)

		isB := must(e.CreateIssue(ctx, e.owner, projB.ID, IssueInput{Title: ptr("Task B")}))(t)
		must(e.ClaimIssue(ctx, asker, isB.ID, ClaimInput{}))(t)
		qB := must(e.AskQuestion(ctx, asker, isB.ID, QuestionInput{Body: "Question B?", Options: twoWays, ToUserID: alice.UserID}))(t)

		// sA calling with no project remembers projA, reports only isA, and does NOT hold qB.
		gotA := e.WaitingQuestionsNotice(ctx, bot, sA, "claude-code 1", "")
		if !strings.Contains(gotA, isA.Key) || strings.Contains(gotA, isB.Key) {
			t.Fatalf("sA got %q, want only %s", gotA, isA.Key)
		}
		if held := e.count(`SELECT COUNT(*) FROM mailbox_items WHERE user_id = ? AND item = ?`, alice.UserID, questionMailItem(qB.ID, 0)); held != 0 {
			t.Fatalf("qB was held by sA: count=%d", held)
		}
		// sB immediately hears isB.
		gotB := e.WaitingQuestionsNotice(ctx, bot, sB, "claude-code 1", "")
		if !strings.Contains(gotB, isB.Key) || strings.Contains(gotB, isA.Key) {
			t.Fatalf("sB got %q, want only %s", gotB, isB.Key)
		}

		// OwnerWaitingQuestions includes project_id for issue-attached questions too.
		waiting, _, err := e.OwnerWaitingQuestions(ctx, bot, e.ws.ID, "")
		e.ok(err)
		byKey := map[string]string{}
		for _, wq := range waiting {
			byKey[wq.Key] = wq.ProjectID
		}
		if byKey[isA.Key] != projA.ID || byKey[isB.Key] != projB.ID {
			t.Fatalf("OwnerWaitingQuestions missing project_id: %+v", waiting)
		}

		// 2. Without a verified session ID (program fallback), projects are NOT mixed across calls.
		e.sql(`DELETE FROM mailbox_items`)
		now = now.Add(waitCheckInterval)
		if got := e.WaitingQuestionsNotice(ctx, bot, "", "same-prog", projA.ID); !strings.Contains(got, isA.Key) || strings.Contains(got, isB.Key) {
			t.Fatalf("stateless projA got %q", got)
		}
		if got := e.WaitingQuestionsNotice(ctx, bot, "", "same-prog", projB.ID); !strings.Contains(got, isB.Key) || strings.Contains(got, isA.Key) {
			t.Fatalf("stateless projB got %q", got)
		}
		// Follow-up stateless call without a project gets nothing (never remembers projA or projB).
		if got := e.WaitingQuestionsNotice(ctx, bot, "", "same-prog", ""); got != "" {
			t.Fatalf("stateless empty call leaked project notice: %q", got)
		}

		// 3. Shared wiki page notification (no project) wakes nobody and is told at next call of any session.
		sharedSpace := e.space("")
		sharedPage := must(e.CreatePage(ctx, e.owner, sharedSpace, NewPageInput{Title: "Shared Note", Body: ptr("Hello")}))(t)
		evShared := store.NewID()
		e.sql(`INSERT INTO events (id, workspace_id, project_id, page_id, via, kind, field, new_value, created_at)
			VALUES (?, ?, NULL, ?, 'api', 'mentioned', '', ?, ?)`, evShared, e.ws.ID, sharedPage.ID, bot.UserID, now.UnixMilli())
		e.sql(`INSERT INTO notifications (id, user_id, event_id, created_at) VALUES ('n-shared', ?, ?, ?)`, bot.UserID, evShared, now.UnixMilli())
		e.waiting.dropOwners(alice.UserID)
		if got := e.WaitingQuestionsNotice(ctx, bot, "", "any-prog", ""); !strings.Contains(got, "page "+sharedPage.ID) {
			t.Fatalf("project-less notice missing on call without project: %q", got)
		}

		// 4. A busy project with >200 unread notifications must not crowd out a quiet project's unread notification.
		now = now.Add(waitCheckInterval)
		evQuiet := store.NewID()
		e.sql(`INSERT INTO events (id, workspace_id, project_id, issue_id, via, kind, field, new_value, created_at)
			VALUES (?, ?, ?, ?, 'api', 'mentioned', '', ?, ?)`, evQuiet, e.ws.ID, projB.ID, isB.ID, bot.UserID, now.UnixMilli())
		e.sql(`INSERT INTO notifications (id, user_id, event_id, created_at) VALUES ('0000-quiet', ?, ?, ?)`, bot.UserID, evQuiet, now.UnixMilli())
		for i := range waitInboxPerProject + 50 {
			evID := store.NewID()
			nID := fmt.Sprintf("9999-%04d", i)
			e.sql(`INSERT INTO events (id, workspace_id, project_id, issue_id, via, kind, field, new_value, created_at)
				VALUES (?, ?, ?, ?, 'api', 'mentioned', '', ?, ?)`, evID, e.ws.ID, projA.ID, isA.ID, bot.UserID, now.UnixMilli())
			e.sql(`INSERT INTO notifications (id, user_id, event_id, created_at) VALUES (?, ?, ?, ?)`, nID, bot.UserID, evID, now.UnixMilli())
		}
		e.waiting.dropOwners(alice.UserID)
		quietGot := e.WaitingQuestionsNotice(ctx, bot, sB, "claude-code 1", projB.ID)
		if !strings.Contains(quietGot, "1 mention waits: "+isB.Key+".") {
			t.Fatalf("quiet project mention was crowded out by busy project: %q", quietGot)
		}

		// 5. CallProject clears when two different projects are read without a deeper item or write.
		callCtx := WithCall(ctx)
		looksAt(callCtx, e.ws.ID, projA.ID, "", "")
		if got := CallProject(callCtx); got != projA.ID {
			t.Fatalf("CallProject = %q, want %q", got, projA.ID)
		}
		looksAt(callCtx, e.ws.ID, projB.ID, "", "")
		if got := CallProject(callCtx); got != "" {
			t.Fatalf("CallProject after two projects = %q, want empty", got)
		}
		looksAt(callCtx, e.ws.ID, projA.ID, isA.ID, "")
		if got := CallProject(callCtx); got != projA.ID {
			t.Fatalf("CallProject after item lookup = %q, want %q", got, projA.ID)
		}

		// 6. sessionProjects respects per-key cap.
		for i := range waitMaxSessionsKey + 5 {
			now = now.Add(time.Millisecond)
			sess := e.SealClient(bot, Client{Name: fmt.Sprintf("p-%d", i), Version: "1"})
			_ = e.WaitingQuestionsNotice(ctx, bot, sess, "cap-prog", projA.ID)
		}
		e.waiting.mu.Lock()
		if n := len(e.waiting.keys[bot.KeyID].sessionProjects); n > waitMaxSessionsKey {
			t.Errorf("sessionProjects per key = %d, exceeds cap %d", n, waitMaxSessionsKey)
		}
		e.waiting.mu.Unlock()
	})
}
