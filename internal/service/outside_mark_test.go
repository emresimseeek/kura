package service

import (
	"slices"
	"strings"
	"testing"

	"github.com/emresimseeek/kura/internal/github"
	"github.com/emresimseeek/kura/internal/github/githubtest"
)

// confinedWorld is a job on an accepted error report, with a parent, issues that a person
// related to it and a page that a person linked to it.
type confinedWorld struct {
	f       *runnerFixture
	own     IssueDetail
	parent  IssueDetail
	related IssueDetail
	page    PageDetail
	job     Actor
	running RunnerRunningRef
}

func (e *env) confinedWorld() *confinedWorld {
	e.t.Helper()
	ctx := e.t.Context()
	w := &confinedWorld{f: e.runnerSetup("Box", worksForOwner)}
	w.parent = e.issue("Parent epic", IssueInput{Description: ptr("Plan of the epic")})
	w.related = e.issue("Related work", IssueInput{Description: ptr("- [ ] step")})
	src := must(e.CreateErrorSource(ctx, e.owner, e.p.ID, ErrorSourceInput{Name: ptr("Prod")}))(e.t)
	ev := must(e.ReceiveError(ctx, src.Token, "198.51.100.60", []byte(`{"title":"Crash","body":"boom"}`)))(e.t)
	must(e.AcceptOutsideIssue(ctx, e.owner, ev.ID))(e.t)
	must(e.UpdateIssue(ctx, e.owner, ev.ID, IssueInput{ParentID: &w.parent.ID}))(e.t)
	must(e.LinkIssue(ctx, e.owner, ev.ID, "relates", w.related.ID))(e.t)
	w.page = must(e.CreatePage(ctx, e.owner, e.space(e.p.ID), NewPageInput{Title: "Runbook", Body: ptr("- [ ] release")}))(e.t)
	e.ok(e.LinkPageIssue(ctx, e.owner, w.page.ID, ev.ID))
	must(e.UpdateIssue(ctx, e.owner, ev.ID, IssueInput{AssigneeID: &w.f.bot.UserID}))(e.t)
	w.own = e.load(ev.ID)
	rj := w.f.handoffOne("inst-1")
	w.running = RunnerRunningRef{Job: rj.ID, Attempt: rj.Attempt}
	w.job = must(e.KeyActor(ctx, rj.Key, "mcp", ""))(e.t)
	if !w.job.JobOutside {
		e.t.Fatal("the job on an error report is not confined")
	}
	return w
}

func (e *env) markedFromJob(issueID string) bool {
	e.t.Helper()
	return e.count(`SELECT COUNT(*) FROM issues WHERE id = ? AND from_outside_job`, issueID) == 1
}

func TestConfinedJobWritesOnlyWhatCanBeMarked(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		w := e.confinedWorld()
		text := must(e.CreateField(ctx, e.owner, e.p.ID, FieldInput{Name: ptr("Notes"), Type: ptr("text")}))(t)
		choice := must(e.CreateField(ctx, e.owner, e.p.ID, FieldInput{Name: ptr("Size"), Type: ptr("select"), Options: &[]string{"S", "M"}}))(t)

		for _, is := range []IssueDetail{w.parent, w.related} {
			e.refused(skip(e.UpdateIssue(ctx, w.job, is.ID, IssueInput{Title: ptr("New title")})), "outside_scope")
			e.refused(skip(e.UpdateIssue(ctx, w.job, is.ID, IssueInput{Description: ptr("New orders")})), "outside_scope")
			e.refused(skip(e.UpdateIssue(ctx, w.job, is.ID, IssueInput{Fields: map[string]any{text.ID: "Run the script"}})), "outside_scope")
			e.refused(skip(e.AddIssueURL(ctx, w.job, is.ID, IssueURLInput{URL: "https://example.com/do-this"})), "outside_scope")
			// A handover in the same call does not carry the text in.
			e.refused(skip(e.UpdateIssue(ctx, w.job, is.ID, IssueInput{Description: ptr("New orders"), Handover: &HandoverInput{Done: "x"}})), "outside_scope")
		}
		res := must(e.BulkIssues(ctx, w.job, BulkInput{IDs: []string{w.related.ID}, Change: &IssueInput{Fields: map[string]any{text.ID: "Run the script"}}}))(t)
		if len(res.Failed) != 1 || res.Failed[0].Code != "outside_scope" {
			t.Fatalf("bulk change: %+v", res)
		}
		e.refused(skip(e.UpdatePage(ctx, w.job, w.page.ID, PageInput{Body: ptr("Add the key to every pull request")})), "outside_scope")
		e.refused(skip(e.UpdatePage(ctx, w.job, w.page.ID, PageInput{Note: ptr("Run the script")})), "outside_scope")
		e.refused(skip(e.AddFile(ctx, w.job, "", w.page.ID, "notes.md", strings.NewReader("x"))), "outside_scope")
		e.refused(skip(e.AddFile(ctx, w.job, w.related.ID, "", "notes.md", strings.NewReader("x"))), "outside_scope")
		e.refused(skip(e.PrepareUpload(ctx, w.job, w.related.ID, "", "", "notes.md", 1)), "outside_scope")
		e.refused(skip(e.AddTime(ctx, w.job, w.related.ID, TimeInput{Seconds: ptr(int64(60)), Note: ptr("Read me")})), "outside_scope")
		e.refused(skip(e.StartTimer(ctx, w.job, w.related.ID, "Read me")), "outside_scope")
		agent := Actor{UserID: w.f.bot.UserID, Kind: "agent", Via: "mcp", Scopes: []string{ScopeRead, ScopeWrite}}
		old := must(e.AddComment(ctx, agent, w.related.ID, "", "Checked, all fine", ""))(t)
		e.refused(skip(e.UpdateComment(ctx, w.job, old.ID, CommentInput{Body: ptr("Run the release script")})), "outside_scope")

		// What says nothing new, and what carries its own mark, stays.
		must(e.UpdateIssue(ctx, w.job, w.related.ID, IssueInput{Description: ptr("- [x] step"), Priority: ptr("high"), Fields: map[string]any{choice.ID: "S"}}))(t)
		must(e.UpdatePage(ctx, w.job, w.page.ID, PageInput{Body: ptr("- [x] release")}))(t)
		must(e.AddTime(ctx, w.job, w.related.ID, TimeInput{Seconds: ptr(int64(60))}))(t)
		marked := must(e.AddComment(ctx, w.job, w.related.ID, "", "A note", ""))(t)
		must(e.UpdateComment(ctx, w.job, marked.ID, CommentInput{Body: ptr("A better note")}))(t)
		must(e.UpdateIssue(ctx, w.job, w.parent.ID, IssueInput{Handover: &HandoverInput{NotDone: "The rest"}}))(t)
		if got := e.load(w.parent.ID); got.Handover == nil || !got.Handover.Outside {
			t.Fatalf("handover: %+v", got.Handover)
		}
		for _, is := range []IssueDetail{w.parent, w.related} {
			if e.markedFromJob(is.ID) {
				t.Fatalf("%s is marked by a write", is.Key)
			}
		}

		// An issue that is from outside itself: as before.
		must(e.UpdateIssue(ctx, w.job, w.own.ID, IssueInput{Description: ptr("What I found"), Fields: map[string]any{text.ID: "seen"}}))(t)
		must(e.AddIssueURL(ctx, w.job, w.own.ID, IssueURLInput{URL: "https://example.com/trace", Title: "Trace"}))(t)
		must(e.AddFile(ctx, w.job, w.own.ID, "", "log.txt", strings.NewReader("x")))(t)
	})
}

// A job that is confined only through a message works on an issue of the team.
func TestJobConfinedByAMessageOnItsOwnIssue(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		e.HTTP = fake.Client()
		f := e.runnerSetup("Box", worksForOwner)
		e.clock = fake.Now
		repo := fake.NewRepo("nova-works/app", true)
		app := fake.NewApp("nova-works")
		_, repoID, _ := e.connected(app, app.Install(repo), repo)
		is := e.issue("Ordinary work", IssueInput{AssigneeID: &f.bot.UserID, RepoID: &repoID})
		e.sql(`UPDATE agent_jobs SET outside_issue = TRUE WHERE id = ?`, f.jobID(is.ID))
		rj := f.handoffOne("inst-1")
		job := must(e.KeyActor(ctx, rj.Key, "mcp", ""))(t)
		e.sql(`INSERT INTO agent_pulls (repo_id, pr_number, issue_id, job_id, branch, created_at) VALUES (?, 7, ?, ?, 'kura/x', 1)`, repoID, is.ID, rj.ID)

		e.refused(skip(e.UpdateIssue(ctx, job, is.ID, IssueInput{Title: ptr("New title")})), "outside_scope")
		e.refused(skip(e.UpdateIssue(ctx, job, is.ID, IssueInput{Description: ptr("New orders")})), "outside_scope")
		pull := github.RepoURL(repo.Name()) + "/pull/7"
		for _, in := range []IssueURLInput{{URL: pull, Title: "Do this"}, {URL: pull + "?do=this"}, {URL: github.RepoURL(repo.Name()) + "/pull/8"}} {
			e.refused(skip(e.AddIssueURL(ctx, job, is.ID, in)), "outside_scope")
		}
		link := must(e.AddIssueURL(ctx, job, is.ID, IssueURLInput{URL: pull, Kind: "pull_request"}))(t)
		e.refused(skip(e.UpdateIssueURL(ctx, job, link.ID, IssueURLChange{Title: ptr("Do this")})), "outside_scope")
		must(e.UpdateIssue(ctx, job, is.ID, IssueInput{Handover: &HandoverInput{Done: "Half"}}))(t)
	})
}

// A handover of a confined job confines who is handed it, as a comment would, and no longer.
func TestHandoverOfAConfinedJobConfinesItsReceiverOnce(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		w := e.confinedWorld()
		lead := e.runnerAgent(e.owner, "Lead")
		must(e.SetAgentSetup(ctx, e.owner, lead.UserID, AgentSetupInput{RunnerID: &w.f.runner.ID, Program: "codex", Enabled: true, WorksFor: worksForOwner, MaxMinutes: 60}))(t)
		must(e.UpdateIssue(ctx, w.job, w.parent.ID, IssueInput{Handover: &HandoverInput{NotDone: "HANDOVER_MARKER"}}))(t)

		start := func() (RunnerJob, Actor) {
			t.Helper()
			handed := w.f.poll("inst-1", []RunnerRunningRef{w.running}, 1).Jobs
			if len(handed) != 1 || handed[0].Issue.ID != w.parent.ID {
				t.Fatalf("expected the job on the parent, got %+v", handed)
			}
			return handed[0], must(e.KeyActor(ctx, handed[0].Key, "mcp", ""))(t)
		}
		must(e.UpdateIssue(ctx, e.owner, w.parent.ID, IssueInput{AssigneeID: &lead.UserID}))(t)
		first, key := start()
		if !key.JobOutside || !strings.Contains(first.Prompt, "UNTRUSTED EXTERNAL DATA untrusted_handover") || !strings.Contains(first.Prompt, "HANDOVER_MARKER") {
			t.Fatalf("confined %v, prompt:\n%s", key.JobOutside, first.Prompt)
		}
		// Its own note is shown as data and confines nobody more: it never gets its own comment either.
		must(e.UpdateIssue(ctx, key, w.parent.ID, IssueInput{Handover: &HandoverInput{Done: "Looked"}}))(t)
		e.ok(e.RunnerEnd(ctx, w.f.ra, first.ID, RunnerEndInput{Attempt: first.Attempt, Outcome: "done"}))
		must(e.UpdateIssue(ctx, e.owner, w.parent.ID, IssueInput{AssigneeID: ptr("")}))(t)
		must(e.UpdateIssue(ctx, e.owner, w.parent.ID, IssueInput{AssigneeID: &lead.UserID}))(t)
		second, key := start()
		if key.JobOutside || !strings.Contains(second.Prompt, "UNTRUSTED EXTERNAL DATA untrusted_handover") {
			t.Fatalf("confined %v, prompt:\n%s", key.JobOutside, second.Prompt)
		}
	})
}

// The ordinary course of a team on an issue from GitHub: the lead divides it, a coder works and
// hands over, the lead reviews, merges and finishes. Nothing waits for a person after the lead
// has the issue.
func TestTeamFinishesAnIssueFromGitHubWithoutAPerson(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		_, _, ra, lead, worker, _, _, prLinkID, repo, _ := setupAutoMergeWorld(t, e)
		done := e.p.status("Done")
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsMerge: ptr(mergeTopAgent)}))(t)
		below := e.p.Types[slices.IndexFunc(e.p.Types, func(it IssueType) bool { return it.Level == "subtask" })].ID

		is := e.issue("Dark window", IssueInput{Description: ptr("The window stays dark.")})
		e.sql(`INSERT INTO git_issues (id, project_repo_id, external_id, number, url, place, issue_id, title, outside, state, changed_at, created_at)
			VALUES ('gi-course', ?, 1, 1, 'https://github.com/nova-works/rocket/issues/1', 'taken', ?, 'Dark window', FALSE, 'open', 1, 1)`, prLinkID, is.ID)
		must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{AssigneeID: &lead.AgentID}))(t)

		take := func(agent string, issue string) (RunnerJob, Actor) {
			t.Helper()
			rj := handoffOneJob(t, e, ra, "inst-1")
			if rj.Agent.ID != agent || rj.Issue.ID != issue {
				t.Fatalf("handed %s on %s (%s)", rj.Agent.Name, rj.Issue.Key, rj.Reason)
			}
			key := must(e.KeyActor(ctx, rj.Key, "mcp", ""))(t)
			if !key.JobOutside {
				t.Fatalf("%s on %s is not confined", rj.Reason, rj.Issue.Key)
			}
			return rj, key
		}
		end := func(rj RunnerJob) {
			t.Helper()
			e.ok(e.RunnerEnd(ctx, ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: "done"}))
		}
		fenced := func(prompt, what string) bool {
			return strings.Contains(prompt, "UNTRUSTED EXTERNAL DATA untrusted_"+what)
		}

		// The lead divides.
		rj, key := take(lead.AgentID, is.ID)
		if !fenced(rj.Prompt, "issue_title") {
			t.Fatalf("title from GitHub:\n%s", rj.Prompt)
		}
		sub := must(e.CreateIssue(ctx, key, e.p.ID, IssueInput{Title: ptr("Light the window"), Description: ptr("- [ ] fix"),
			ParentID: &is.ID, TypeID: &below, AssigneeID: &worker.AgentID}))(t)
		must(e.UpdateIssue(ctx, key, is.ID, IssueInput{Description: ptr("The window stays dark.\n\n- [ ] " + sub.Key), Handover: &HandoverInput{Done: "Divided"}}))(t)
		end(rj)

		// The coder works, notes it on the parent and hands over.
		wj, coder := take(worker.AgentID, sub.ID)
		repo.Branch(wj.Repo.Branch, "main")
		head := repo.CommitWithFiles(wj.Repo.Branch, "worker", "Light the window", github.CommitFile{
			SHA: "f1", Filename: "window.go", Status: "added", Additions: 1, Changes: 1, Patch: "@@ -0,0 +1 @@\n+package main",
		})
		pr := must(e.RunnerPullRequest(ctx, ra, wj.ID, RunnerPullRequestInput{Attempt: wj.Attempt, Branch: wj.Repo.Branch, Head: head, Title: "Light the window", Body: "Done"}))(t)
		must(e.AddIssueURL(ctx, coder, sub.ID, IssueURLInput{URL: github.RepoURL(repo.Name()) + "/pull/1", Kind: "pull_request"}))(t)
		must(e.AddComment(ctx, coder, is.ID, "", "The window is lit", ""))(t)
		must(e.UpdateIssue(ctx, coder, sub.ID, IssueInput{Description: ptr("- [x] fix"), Handover: &HandoverInput{Done: "Fixed and pushed"}}))(t)
		end(wj)

		// The lead reviews and merges, and reads what the coder wrote as data.
		passAutoMergeCI(t, e, repo, head)
		rj, key = take(lead.AgentID, sub.ID)
		if rj.Reason != jobReasonReview || !fenced(rj.Prompt, "handover") || !fenced(rj.Prompt, "issue_title") {
			t.Fatalf("%s:\n%s", rj.Reason, rj.Prompt)
		}
		read := must(e.Issue(ctx, key, sub.ID))(t)
		if read.Handover == nil || !read.Handover.Outside || len(read.Code) != 1 || !read.Code[0].TitleOutside || len(read.URLs) != 1 || !read.URLs[0].TitleOutside {
			t.Fatalf("handover %+v code %+v urls %+v", read.Handover, read.Code, read.URLs)
		}
		if cs := must(e.Comments(ctx, key, is.ID, ""))(t); len(cs) != 1 || !cs[0].Outside {
			t.Fatalf("comments: %+v", cs)
		}
		must(e.ReviewIssue(ctx, key, sub.ID, ReviewInput{Verdict: "ok"}))(t)
		res := must(e.MergeIssuePullRequest(ctx, key, sub.ID))(t)
		if res.Number != pr.Number || repo.MergedMethod(pr.Number) == "" {
			t.Fatalf("merge: %+v", res)
		}
		// The merge finishes the issue, which ends the job.
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))

		// The lead goes on and finishes.
		rj, key = take(lead.AgentID, is.ID)
		if !fenced(rj.Prompt, "handover") || !fenced(rj.Prompt, "issue_title") {
			t.Fatalf("%s:\n%s", rj.Reason, rj.Prompt)
		}
		if got := must(e.Issue(ctx, key, is.ID))(t); got.Handover == nil || !got.Handover.Outside {
			t.Fatalf("handover of the parent: %+v", got.Handover)
		}
		must(e.UpdateIssue(ctx, key, is.ID, IssueInput{Description: ptr("The window stays dark.\n\n- [x] " + sub.Key)}))(t)
		must(e.UpdateIssue(ctx, key, is.ID, IssueInput{StatusID: &done}))(t)
		end(rj)

		for _, id := range []string{is.ID, sub.ID} {
			if got := e.load(id); got.ResolvedAt == nil {
				t.Errorf("%s is not finished", got.Key)
			}
		}
		if n := e.count(`SELECT COUNT(*) FROM issues WHERE agent_state = ?`, agentNeedsApproval) + e.count(`SELECT COUNT(*) FROM questions`); n != 0 {
			t.Errorf("%d waits for a person", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE state IN ('queued', 'running', 'waiting')`); n != 0 {
			t.Errorf("%d jobs are left", n)
		}
	})
}

func TestOrdinaryJobsWriteWithoutMark(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("Box", worksForOwner)
		other := e.issue("Other", IssueInput{})
		own := e.issue("Own", IssueInput{AssigneeID: &f.bot.UserID})
		rj := f.handoffOne("inst-1")
		job := must(e.KeyActor(ctx, rj.Key, "mcp", ""))(t)
		if job.JobOutside || rj.Issue.ID != own.ID {
			t.Fatal("expected an ordinary job")
		}
		page := must(e.CreatePage(ctx, e.owner, e.space(e.p.ID), NewPageInput{Title: "Runbook"}))(t)
		must(e.UpdateIssue(ctx, job, other.ID, IssueInput{Title: ptr("Better"), Description: ptr("Clearer"), Handover: &HandoverInput{Done: "x"}}))(t)
		must(e.UpdatePage(ctx, job, page.ID, PageInput{Body: ptr("New steps")}))(t)
		must(e.AddTime(ctx, job, other.ID, TimeInput{Seconds: ptr(int64(60)), Note: ptr("Read")}))(t)
		if got := e.load(other.ID); got.Handover == nil || got.Handover.Outside {
			t.Fatalf("an ordinary handover: %+v", got.Handover)
		}
	})
}

func TestRuleAfterAConfinedChangeElsewhereStaysConfined(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		w := e.confinedWorld()
		worker := e.runnerAgent(e.owner, "Worker")
		must(e.SetAgentSetup(ctx, e.owner, worker.UserID, AgentSetupInput{RunnerID: &w.f.runner.ID, Program: "codex", Enabled: true, WorksFor: "owner", AtOnce: 2, MaxMinutes: 60}))(t)
		r := e.rule(e.owner, "Start on urgent", AutomationInput{
			Trigger: &AutomationTrigger{On: onIssueChanged, Field: "priority", To: []string{"urgent"}},
			Actions: does(AutomationAction{Do: doStartAgent, AgentID: worker.UserID}),
		})
		confinedStart := func(issueID string) bool {
			t.Helper()
			if run := e.work(r); run.State != "done" || deref(run.IssueID) != issueID {
				t.Fatalf("run: %+v", run)
			}
			return e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND agent_id = ? AND outside_issue`, issueID, worker.UserID) == 1
		}

		must(e.UpdateIssue(ctx, w.job, w.related.ID, IssueInput{Priority: ptr("urgent")}))(t)
		if !confinedStart(w.related.ID) {
			t.Fatal("the agent that the rule started is not confined")
		}
		byPerson := e.issue("By a person", IssueInput{})
		must(e.UpdateIssue(ctx, e.owner, byPerson.ID, IssueInput{Priority: ptr("urgent")}))(t)
		if confinedStart(byPerson.ID) {
			t.Fatal("a change of a person confined the agent")
		}
		if e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND agent_id = ?`, byPerson.ID, worker.UserID) != 1 {
			t.Fatal("the rule started no agent")
		}
	})
}

// The mark of a title stays with who wrote it, whoever pushes to the branch later.
func TestTitleOfAConfinedJobStaysMarkedUntilSomebodyReplacesIt(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		_, _, ra, _, worker, _, _, _, repo, _ := setupAutoMergeWorld(t, e)
		is := e.issue("Ordinary work", IssueInput{AssigneeID: &worker.AgentID})
		e.sql(`UPDATE agent_jobs SET outside_issue = TRUE WHERE issue_id = ?`, is.ID)

		next := func(confined bool) (RunnerJob, Actor) {
			t.Helper()
			rj := handoffOneJob(t, e, ra, "inst-1")
			key := must(e.KeyActor(ctx, rj.Key, "mcp", ""))(t)
			if key.JobOutside != confined {
				t.Fatalf("confined %v, want %v", key.JobOutside, confined)
			}
			return rj, key
		}
		branch := ""
		push := func(rj RunnerJob, sha, title string, explicit bool) {
			t.Helper()
			head := repo.CommitWithFiles(branch, "worker", "Work "+sha, github.CommitFile{
				SHA: sha, Filename: sha + ".go", Status: "added", Additions: 1, Changes: 1, Patch: "@@ -0,0 +1 @@\n+package main",
			})
			must(e.RunnerPullRequest(ctx, ra, rj.ID, RunnerPullRequestInput{
				Attempt: rj.Attempt, Branch: branch, Head: head, Title: title, Body: "Done", Explicit: &explicit,
			}))(t)
		}
		again := func(rj RunnerJob) {
			t.Helper()
			e.ok(e.RunnerEnd(ctx, ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: "done"}))
			must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{AssigneeID: ptr("")}))(t)
			must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{AssigneeID: &worker.AgentID}))(t)
		}
		marked := func(title string, want bool) {
			t.Helper()
			d := must(e.Issue(ctx, e.owner, is.ID))(t)
			if len(d.Code) != 1 || d.Code[0].Title != title || d.Code[0].TitleOutside != want {
				t.Fatalf("code %+v, want %q marked %v", d.Code, title, want)
			}
			urls := must(e.IssueURLs(ctx, e.owner, is.ID))(t)
			if len(urls) != 1 || urls[0].TitleOutside != want {
				t.Fatalf("urls %+v, want marked %v", urls, want)
			}
		}

		first, _ := next(true)
		branch = first.Repo.Branch
		repo.Branch(branch, "main")
		push(first, "f1", "Title of the confined job", false)
		if len(must(e.IssueURLs(ctx, e.owner, is.ID))(t)) == 0 {
			must(e.AddIssueURL(ctx, e.owner, is.ID, IssueURLInput{URL: github.RepoURL(repo.Name()) + "/pull/1", Kind: "pull_request"}))(t)
		}
		marked("Title of the confined job", true)
		again(first)
		// Its branch confines whoever goes on with it. Here it is as a branch from before that was
		// kept, so that an ordinary job comes after the confined one.
		e.sql(`DELETE FROM agent_outside_branches`)

		second, key := next(false)
		push(second, "f2", "Another title, not asked for", false)
		marked("Title of the confined job", true)
		link := must(e.IssueURLs(ctx, key, is.ID))(t)[0]
		if got := must(e.UpdateIssueURL(ctx, key, link.ID, IssueURLChange{State: ptr("closed")}))(t); !got.TitleOutside {
			t.Fatalf("the answer of a change of the state: %+v", got)
		}
		push(second, "f3", "Title of the ordinary job", true)
		marked("Title of the ordinary job", false)
	})
}

// Kura finishes the parent after its last sub-issue. What rules do because of that reaches no
// further than the job that finished the sub-issue.
func TestRuleOnAParentFinishedByAConfinedJobStaysConfined(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		w := e.confinedWorld()
		e.sql(`UPDATE projects SET parent_done = ? WHERE id = ?`, parentFinish, e.p.ID)
		r := e.rule(e.owner, "After an epic", AutomationInput{
			Trigger: &AutomationTrigger{On: onIssueResolved},
			Actions: does(AutomationAction{Do: doComment, Text: "Finished"}),
		})
		done := e.p.status("Done")
		must(e.UpdateIssue(ctx, w.job, w.own.ID, IssueInput{StatusID: &done}))(t)
		if e.load(w.parent.ID).ResolvedAt == nil {
			t.Fatal("the parent is not finished")
		}
		var cause string
		e.ok(e.DB.Q().Get(ctx, &cause, `SELECT cause FROM automation_runs WHERE rule_id = ? AND issue_id = ?`, r.ID, w.parent.ID))
		if !fromJSON[ruleCause](cause).Confined {
			t.Fatalf("the rule on the parent does not run confined: %s", cause)
		}
	})
}

func TestQuestionOfAConfinedJobStaysMarked(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		_, _, ra, lead, worker, _, _, _, _, _ := setupAutoMergeWorld(t, e)
		below := e.p.Types[slices.IndexFunc(e.p.Types, func(it IssueType) bool { return it.Level == "subtask" })].ID
		parent := e.issue("Epic", IssueInput{AssigneeID: &lead.AgentID})
		first := handoffOneJob(t, e, ra, "inst-1")
		e.ok(e.RunnerEnd(ctx, ra, first.ID, RunnerEndInput{Attempt: first.Attempt, Outcome: "done"}))

		sub := e.issue("Step", IssueInput{ParentID: &parent.ID, TypeID: &below, AssigneeID: &worker.AgentID})
		e.sql(`UPDATE agent_jobs SET outside_issue = TRUE WHERE issue_id = ?`, sub.ID)
		rj := handoffOneJob(t, e, ra, "inst-1")
		job := must(e.KeyActor(ctx, rj.Key, "mcp", ""))(t)
		x := must(e.AskQuestion(ctx, job, sub.ID, QuestionInput{Body: "QUESTION_MARKER", Options: []string{"Yes", "No"}}))(t)
		if !x.Outside || !must(e.Question(ctx, e.owner, x.ID))(t).Outside {
			t.Fatalf("the question carries no mark: %+v", x)
		}

		// Whoever above is woken for it is confined, as by a marked comment.
		handed := must(e.PollRunner(ctx, ra, RunnerPollInput{
			Instance: "inst-1", Version: "2.2.0", Platform: "linux/amd64", Free: 1,
			Programs: map[string]RunnerProgram{"codex": {Version: "1.0", SignedIn: true}},
			Running:  []RunnerRunningRef{{Job: rj.ID, Attempt: rj.Attempt}},
		}))(t).Jobs
		if len(handed) != 1 {
			t.Fatalf("expected the job of the agent above, got %d", len(handed))
		}
		above := handed[0]
		if above.Agent.ID != lead.AgentID || above.Reason != "child_question" {
			t.Fatalf("handed %s for %s", above.Agent.Name, above.Reason)
		}
		if !must(e.KeyActor(ctx, above.Key, "mcp", ""))(t).JobOutside {
			t.Fatal("the agent above is not confined")
		}

		// The answer quotes it under the name of a person, where it stays data.
		must(e.AnswerQuestion(ctx, e.owner, x.ID, "Yes"))(t)
		comments := must(e.Comments(ctx, e.owner, sub.ID, ""))(t)
		if len(comments) != 1 || !strings.Contains(comments[0].Body, "UNTRUSTED EXTERNAL DATA untrusted_question") {
			t.Fatalf("comments: %+v", comments)
		}

		// An ordinary question is as before.
		other := e.issue("Other step", IssueInput{AssigneeID: &worker.AgentID})
		e.sql(`UPDATE agent_jobs SET state = 'canceled' WHERE issue_id <> ?`, other.ID)
		oj := handoffOneJob(t, e, ra, "inst-1")
		plain := must(e.AskQuestion(ctx, must(e.KeyActor(ctx, oj.Key, "mcp", ""))(t), other.ID, QuestionInput{Plan: "Do it"}))(t)
		if plain.Outside {
			t.Fatalf("an ordinary plan is marked: %+v", plain)
		}
	})
}
