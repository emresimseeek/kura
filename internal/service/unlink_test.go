package service

import (
	"strings"
	"testing"

	"github.com/emresimseeek/kura/internal/store"
)

func TestJobUnlinkRelations(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("Box", worksForOwner)
		e.sql(`UPDATE runners SET max_jobs = 4 WHERE id = ?`, f.runner.ID)

		coder := e.runnerAgent(e.owner, "Coder")
		peer := e.runnerAgent(e.owner, "Peer")
		for _, ag := range []Actor{f.bot, coder, peer} {
			must(e.SetAgentSetup(ctx, e.owner, ag.UserID, AgentSetupInput{
				RunnerID: &f.runner.ID, Program: "codex", Model: "gpt-5", Effort: "high",
				Instructions: "Follow rules.", WorksFor: worksForOwner, AtOnce: 2, MaxMinutes: 60,
				GitName: ag.Name, GitEmail: strings.ToLower(ag.Name) + "@example.com", Enabled: true,
			}))(t)
		}
		leadNode := must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{Role: "Lead", AgentID: f.bot.UserID}))(t)
		must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{Role: "Coder", AgentID: coder.UserID, ParentID: &leadNode.ID}))(t)
		must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{Role: "Peer", AgentID: peer.UserID, ParentID: &leadNode.ID}))(t)

		// Another owner's runner agent and a connected program of e.owner.
		otherOwner := e.join("Other Owner", "member")
		must(e.SetProjectMember(ctx, e.owner, e.p.ID, otherOwner.UserID, "member"))(t)
		otherBot := e.runnerAgent(otherOwner, "OtherBot")
		prog := e.agent(e.owner, "Connected")

		// A program alias of coder (program_of = coder.UserID).
		aliasID := store.NewID()
		e.sql(`INSERT INTO users (id, kind, name, owner_id, program_of, created_at, updated_at) VALUES (?, 'agent', 'Codex', ?, ?, 1, 1)`,
			aliasID, e.owner.UserID, coder.UserID)
		e.sql(`INSERT INTO workspace_members (workspace_id, user_id, role, joined_at) VALUES (?, ?, 'member', 1)`, e.ws.ID, aliasID)

		// Start active jobs for lead and coder in e.p.
		leadIssue := f.issue("Lead work", IssueInput{AssigneeID: &f.bot.UserID})
		coderIssue := f.issue("Coder work", IssueInput{AssigneeID: &coder.UserID})
		p1 := f.poll("inst-1", nil, 4)
		if len(p1.Jobs) != 2 {
			t.Fatalf("expected 2 jobs (lead and coder), got %d", len(p1.Jobs))
		}
		var leadJob, coderJob RunnerJob
		var running []RunnerRunningRef
		for _, j := range p1.Jobs {
			running = append(running, RunnerRunningRef{Job: j.ID, Attempt: j.Attempt})
			switch j.Issue.ID {
			case leadIssue.ID:
				leadJob = j
			case coderIssue.ID:
				coderJob = j
			}
		}
		f.poll("inst-1", running, 2)
		leadKey := must(e.KeyActor(ctx, leadJob.Key, "mcp", ""))(t)
		coderKey := must(e.KeyActor(ctx, coderJob.Key, "mcp", ""))(t)
		coderReadKey := coderKey
		coderReadKey.Scopes = []string{ScopeRead}
		outsideKey := coderKey
		outsideKey.JobOutside = true
		coderWriteNoJob := coder
		readOnlyKey := e.key(e.owner, e.owner.UserID, []string{ScopeRead})

		a := e.issue("A", IssueInput{})
		b := e.issue("B", IssueInput{})
		c := e.issue("C", IssueInput{})

		// 1. Coder removes its own relation (and one created under its program alias).
		ownLink := must(e.LinkIssue(ctx, coderKey, a.ID, "relates", b.ID))(t)
		e.ok(e.UnlinkIssues(ctx, coderKey, ownLink.ID))

		aliasActor := coderKey
		aliasActor.UserID = aliasID
		aliasLink := must(e.LinkIssue(ctx, aliasActor, a.ID, "duplicates", b.ID))(t)
		e.ok(e.UnlinkIssues(ctx, coderKey, aliasLink.ID))

		// Verify history of both issues for duplicates/duplicated_by removal (and keys for added/removed links).
		srcHist := must(e.History(ctx, e.owner, a.ID, "", "", 10))(t)
		dstHist := must(e.History(ctx, e.owner, b.ID, "", "", 10))(t)
		if srcHist[0].Field != "links" || deref(srcHist[0].OldValue) != "duplicates:"+b.ID || srcHist[0].OldKey != b.Key || srcHist[0].NewValue != nil || srcHist[0].NewKey != "" || deref(srcHist[0].ActorID) != coderKey.UserID {
			t.Errorf("source duplicates unlink history = %+v", srcHist[0])
		}
		if srcHist[1].Field != "links" || deref(srcHist[1].NewValue) != b.ID || srcHist[1].NewKey != b.Key {
			t.Errorf("source duplicates add history = %+v", srcHist[1])
		}
		if dstHist[0].Field != "links" || deref(dstHist[0].OldValue) != "duplicated_by:"+a.ID || dstHist[0].OldKey != a.Key || dstHist[0].NewValue != nil || dstHist[0].NewKey != "" || deref(dstHist[0].ActorID) != coderKey.UserID {
			t.Errorf("target duplicated_by unlink history = %+v", dstHist[0])
		}

		// 2. Lead removes a coder's blocks relation; waiting job starts immediately.
		peerIssue := e.issue("Peer waits", IssueInput{AssigneeID: &peer.UserID})
		blockerLink := must(e.LinkIssue(ctx, coderKey, c.ID, "blocks", peerIssue.ID))(t)
		peerJobID := f.jobID(peerIssue.ID)
		if d := must(e.Job(ctx, e.owner, peerJobID))(t).Detail; d != waitBlocker {
			t.Fatalf("expected peer job waiting on blocker, got %q", d)
		}
		e.ok(e.UnlinkIssues(ctx, leadKey, blockerLink.ID))
		if d := must(e.Job(ctx, e.owner, peerJobID))(t).Detail; d != "" {
			t.Fatalf("expected peer job ready immediately after unlinking blocker, got %q", d)
		}
		pNext := f.poll("inst-1", running, 2)
		if len(pNext.Jobs) != 1 || pNext.Jobs[0].Issue.ID != peerIssue.ID {
			t.Fatalf("expected peer job handed out right away, got %+v", pNext.Jobs)
		}

		// Verify history of both issues for blocks/blocked_by removal.
		blkHist := must(e.History(ctx, e.owner, c.ID, "", "", 10))(t)
		tgtHist := must(e.History(ctx, e.owner, peerIssue.ID, "", "", 10))(t)
		if blkHist[0].Field != "links" || deref(blkHist[0].OldValue) != "blocks:"+peerIssue.ID || blkHist[0].OldKey != peerIssue.Key || blkHist[0].NewValue != nil || deref(blkHist[0].ActorID) != leadKey.UserID {
			t.Errorf("source blocks unlink history = %+v", blkHist[0])
		}
		if tgtHist[0].Field != "links" || deref(tgtHist[0].OldValue) != "blocked_by:"+c.ID || tgtHist[0].OldKey != c.Key || tgtHist[0].NewValue != nil || deref(tgtHist[0].ActorID) != leadKey.UserID {
			t.Errorf("target blocked_by unlink history = %+v", tgtHist[0])
		}

		// 3. Refusals: every refused call leaves the relation in place.
		assertKept := func(linkID string) {
			t.Helper()
			if n := e.count(`SELECT COUNT(*) FROM issue_links WHERE id = ?`, linkID); n != 1 {
				t.Fatalf("link %s was removed despite refusal", linkID)
			}
		}

		leadLink := must(e.LinkIssue(ctx, leadKey, a.ID, "relates", c.ID))(t)
		e.refused(e.UnlinkIssues(ctx, coderKey, leadLink.ID), "forbidden")
		assertKept(leadLink.ID)

		peerLink := must(e.LinkIssue(ctx, peer, b.ID, "relates", c.ID))(t)
		e.refused(e.UnlinkIssues(ctx, coderKey, peerLink.ID), "forbidden")
		assertKept(peerLink.ID)

		otherTeamLink := must(e.LinkIssue(ctx, otherBot, a.ID, "blocks", b.ID))(t)
		e.refused(e.UnlinkIssues(ctx, leadKey, otherTeamLink.ID), "forbidden")
		assertKept(otherTeamLink.ID)

		progLink := must(e.LinkIssue(ctx, prog, a.ID, "duplicates", c.ID))(t)
		if err := e.UnlinkIssues(ctx, leadKey, progLink.ID); codeOf(err) != "forbidden" || !strings.Contains(err.Error(), "program outside the team") {
			t.Errorf("program link refusal = %v", err)
		}
		assertKept(progLink.ID)

		personLink := must(e.LinkIssue(ctx, e.owner, b.ID, "blocks", c.ID))(t)
		if err := e.UnlinkIssues(ctx, leadKey, personLink.ID); codeOf(err) != "forbidden" || !strings.Contains(err.Error(), "person") {
			t.Errorf("person link refusal = %v", err)
		}
		assertKept(personLink.ID)

		unknownID := store.NewID()
		e.sql(`INSERT INTO issue_links (id, source_id, target_id, kind, created_by, created_at) VALUES (?, ?, ?, 'blocks', NULL, 1)`,
			unknownID, a.ID, c.ID)
		if err := e.UnlinkIssues(ctx, leadKey, unknownID); codeOf(err) != "forbidden" || !strings.Contains(err.Error(), "Nobody known") {
			t.Errorf("unknown creator link refusal = %v", err)
		}
		assertKept(unknownID)

		coderChild := e.issue("Coder child", IssueInput{ParentID: &coderIssue.ID})
		coderOwnLink := must(e.LinkIssue(ctx, coderKey, coderIssue.ID, "relates", coderChild.ID))(t)
		if err := e.UnlinkIssues(ctx, outsideKey, coderOwnLink.ID); codeOf(err) != "outside_scope" || !strings.Contains(err.Error(), "outside") {
			t.Errorf("outside job link refusal = %v", err)
		}
		e.refused(e.UnlinkIssues(ctx, coderReadKey, coderOwnLink.ID), "forbidden")
		e.refused(e.UnlinkIssues(ctx, readOnlyKey, coderOwnLink.ID), "forbidden")
		e.refused(e.UnlinkIssues(ctx, coderWriteNoJob, coderOwnLink.ID), "forbidden")
		assertKept(coderOwnLink.ID)

		// Relation to a project without access is refused as not_found.
		hidden := e.project("Hidden", "HID")
		hiddenIssue := must(e.CreateIssue(ctx, e.owner, hidden.ID, IssueInput{Title: ptr("Secret")}))(t)
		crossID := store.NewID()
		e.sql(`INSERT INTO issue_links (id, source_id, target_id, kind, created_by, created_at) VALUES (?, ?, ?, 'blocks', ?, 1)`,
			crossID, coderIssue.ID, hiddenIssue.ID, coder.UserID)
		e.refused(e.UnlinkIssues(ctx, coderKey, crossID), "not_found")
		assertKept(crossID)

		// A stop on either issue still holds.
		stoppedIssue := e.issue("Stopped", IssueInput{AssigneeID: &coder.UserID})
		e.stop(stoppedIssue.Issue, e.owner)
		stoppedLink := must(e.LinkIssue(ctx, e.owner, a.ID, "relates", stoppedIssue.ID))(t)
		e.sql(`UPDATE issue_links SET created_by = ? WHERE id = ?`, coder.UserID, stoppedLink.ID)
		e.refused(e.UnlinkIssues(ctx, coderKey, stoppedLink.ID), "stopped")
		assertKept(stoppedLink.ID)

		// An issue finished as a duplicate stays refused until reopened.
		dupIssue := e.issue("Dup", IssueInput{})
		dupLink := must(e.CloseDuplicate(ctx, coderKey, dupIssue.ID, "duplicates", a.ID))(t)
		e.refused(e.UnlinkIssues(ctx, coderKey, dupLink.ID), "wrong_state")
		assertKept(dupLink.ID)

		// HistoryPage resolves legacy plain-ID removals and omits keys of hidden or trashed issues.
		legacyIssue := e.issue("Legacy", IssueInput{})
		trashedIssue := e.issue("Trashed", IssueInput{})
		e.sql(`INSERT INTO events (id, workspace_id, project_id, issue_id, actor_id, via, kind, field, old_value, new_value, created_at)
			VALUES (?, ?, ?, ?, ?, 'web', 'issue.updated', 'links', ?, NULL, 100)`,
			store.NewID(), e.ws.ID, e.p.ID, coderIssue.ID, e.owner.UserID, legacyIssue.ID)
		crossOwnerLink := must(e.LinkIssue(ctx, e.owner, coderIssue.ID, "duplicates", hiddenIssue.ID))(t)
		e.ok(e.UnlinkIssues(ctx, e.owner, crossOwnerLink.ID))
		trashedLink := must(e.LinkIssue(ctx, e.owner, coderIssue.ID, "relates", trashedIssue.ID))(t)
		e.ok(e.UnlinkIssues(ctx, e.owner, trashedLink.ID))
		e.ok(e.DeleteIssue(ctx, e.owner, trashedIssue.ID, false))
		coderHist := must(e.History(ctx, coderKey, coderIssue.ID, "", "", 50))(t)
		var sawLegacy, sawHiddenAdd, sawHiddenDel, sawTrashedAdd, sawTrashedDel bool
		for _, ev := range coderHist {
			if ev.Field != "links" {
				continue
			}
			switch {
			case deref(ev.OldValue) == legacyIssue.ID:
				sawLegacy = true
				if ev.OldKey != legacyIssue.Key {
					t.Errorf("legacy unlink OldKey = %q, want %q", ev.OldKey, legacyIssue.Key)
				}
			case deref(ev.NewValue) == hiddenIssue.ID:
				sawHiddenAdd = true
				if ev.NewKey != "" {
					t.Errorf("hidden add NewKey = %q, want empty", ev.NewKey)
				}
			case deref(ev.OldValue) == "duplicates:"+hiddenIssue.ID:
				sawHiddenDel = true
				if ev.OldKey != "" {
					t.Errorf("hidden unlink OldKey = %q, want empty", ev.OldKey)
				}
			case deref(ev.NewValue) == trashedIssue.ID:
				sawTrashedAdd = true
				if ev.NewKey != "" {
					t.Errorf("trashed add NewKey = %q, want empty", ev.NewKey)
				}
			case deref(ev.OldValue) == "relates:"+trashedIssue.ID:
				sawTrashedDel = true
				if ev.OldKey != "" {
					t.Errorf("trashed unlink OldKey = %q, want empty", ev.OldKey)
				}
			}
		}
		if !sawLegacy || !sawHiddenAdd || !sawHiddenDel || !sawTrashedAdd || !sawTrashedDel {
			t.Errorf("missing expected history events: legacy=%v hiddenAdd=%v hiddenDel=%v trashedAdd=%v trashedDel=%v", sawLegacy, sawHiddenAdd, sawHiddenDel, sawTrashedAdd, sawTrashedDel)
		}
	})
}
