package runner

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/emresimseeek/kura/internal/runner/program"
	"github.com/emresimseeek/kura/internal/runner/repo"
)

type stopReason int

const (
	stopNone stopReason = iota
	stopServer
	stopShutdown
	stopReplaced
	stopTimeout
	stopOldAttempt
)

type runningJob struct {
	runner   *Runner
	job      Job
	prog     program.Program
	state    jobState
	spool    *stepSpool
	redactor *redactor

	ctx      context.Context
	cancel   context.CancelFunc
	stopMu   sync.Mutex
	reason   stopReason
	stopText string

	stateMu  sync.Mutex
	turnText string

	inboxMu sync.Mutex
	inbox   []InputItem
	inboxCh chan struct{}

	syncWake chan struct{}
	syncStop chan struct{}
	syncDone chan struct{}
	done     chan struct{}
}

func newRunningJob(r *Runner, job Job, prog program.Program) (*runningJob, error) {
	if err := validateJobID(job.ID); err != nil {
		return nil, err
	}
	if job.Attempt <= 0 {
		return nil, errors.New("job attempt must be positive")
	}
	spoolPath, err := jobSpoolPath(r.stateDir, job.ID)
	if err != nil {
		return nil, err
	}
	st, ok, err := loadJobState(r.stateDir, job.ID)
	if err != nil {
		return nil, err
	}
	if !ok {
		st = jobState{
			JobID:    job.ID,
			Attempt:  job.Attempt,
			IssueKey: job.Issue.Key,
			Session:  job.Session,
			NextSeq:  1,
		}
	} else {
		st.Attempt = job.Attempt
		if st.IssueKey == "" {
			st.IssueKey = job.Issue.Key
		}
		if st.Session == "" && job.Session != "" {
			st.Session = job.Session
		}
		if st.NextSeq <= 0 {
			st.NextSeq = 1
		}
		st.PendingEnd = nil
		st.FinishedAt = 0
	}
	if job.Repo != nil {
		st.RepoName = job.Repo.Name
		st.CloneURL = job.Repo.CloneURL
		st.DefaultBranch = job.Repo.DefaultBranch
		st.Branch = job.Repo.Branch
	}

	spool, maxSeq, err := newStepSpool(spoolPath, r.opts.SpoolBytes, r.opts.SpoolSteps)
	if err != nil {
		return nil, err
	}
	if maxSeq >= st.NextSeq {
		st.NextSeq = maxSeq + 1
	}
	st.UpdatedAt = r.now().UnixMilli()
	if err := saveJobState(r.stateDir, st); err != nil {
		return nil, err
	}

	minutes := job.Minutes
	if minutes <= 0 {
		minutes = 120
	}
	if minutes > 1440 {
		minutes = 1440
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(minutes)*time.Minute)

	red := newRedactor(r.cfg.Token, job.Key)

	return &runningJob{
		runner:   r,
		job:      job,
		prog:     prog,
		state:    st,
		spool:    spool,
		redactor: red,
		ctx:      ctx,
		cancel:   cancel,
		inboxCh:  make(chan struct{}, 1),
		syncWake: make(chan struct{}, 1),
		syncStop: make(chan struct{}),
		syncDone: make(chan struct{}),
		done:     make(chan struct{}),
	}, nil
}

func (j *runningJob) requestStop(reason stopReason, detail string) {
	j.stopMu.Lock()
	// Preserve the strongest/first stop reason, except replaced always wins.
	if j.reason == stopNone || (reason == stopReplaced && j.reason != stopReplaced) {
		j.reason = reason
		j.stopText = detail
	}
	j.stopMu.Unlock()
	j.cancel()
}

func (j *runningJob) stopInfo() (stopReason, string) {
	j.stopMu.Lock()
	defer j.stopMu.Unlock()
	if j.reason != stopNone {
		return j.reason, j.stopText
	}
	if errors.Is(j.ctx.Err(), context.DeadlineExceeded) {
		return stopTimeout, "time limit reached"
	}
	return stopNone, ""
}

func (j *runningJob) enqueueInputs(items []InputItem) {
	if len(items) == 0 {
		return
	}
	j.inboxMu.Lock()
	j.inbox = append(j.inbox, items...)
	j.inboxMu.Unlock()
	select {
	case j.inboxCh <- struct{}{}:
	default:
	}
}

func (j *runningJob) drainInbox() []InputItem {
	j.inboxMu.Lock()
	if len(j.inbox) == 0 {
		j.inboxMu.Unlock()
		return nil
	}
	out := j.inbox
	j.inbox = nil
	j.inboxMu.Unlock()
	return out
}

func (j *runningJob) wakeSync() {
	select {
	case j.syncWake <- struct{}{}:
	default:
	}
}

func (j *runningJob) recordStep(kind, title, body string, at time.Time, ms int64) {
	if at.IsZero() {
		at = j.runner.now()
	}
	j.stateMu.Lock()
	seq := j.state.NextSeq
	j.state.NextSeq++
	j.state.UpdatedAt = at.UnixMilli()
	j.stateMu.Unlock()

	step := Step{
		Seq:   seq,
		Kind:  kind,
		Title: j.redactor.Scrub(title),
		Body:  j.redactor.Scrub(body),
		At:    at.UnixMilli(),
		Ms:    ms,
	}
	if err := j.spool.Append(step); err != nil {
		j.runner.log.Warn("step spool write failed", "job", j.job.ID, "err", j.redactor.Scrub(err.Error()))
	}
	j.wakeSync()
}

func (j *runningJob) saveState() error {
	j.stateMu.Lock()
	j.state.UpdatedAt = j.runner.now().UnixMilli()
	cp := j.state
	j.stateMu.Unlock()
	return saveJobState(j.runner.stateDir, cp)
}

func (j *runningJob) setSession(id string) {
	if id == "" {
		return
	}
	j.stateMu.Lock()
	changed := j.state.Session != id
	if changed {
		j.state.Session = id
	}
	j.stateMu.Unlock()
	if changed {
		_ = j.saveState()
		j.wakeSync()
	}
}

func (j *runningJob) inputDelivered(id string) bool {
	j.stateMu.Lock()
	defer j.stateMu.Unlock()
	return slices.Contains(j.state.DeliveredInputs, id)
}

func (j *runningJob) markInputDelivered(id string) {
	j.stateMu.Lock()
	if !slices.Contains(j.state.DeliveredInputs, id) {
		j.state.DeliveredInputs = append(j.state.DeliveredInputs, id)
	}
	if !slices.Contains(j.state.PendingInputsAck, id) {
		j.state.PendingInputsAck = append(j.state.PendingInputsAck, id)
	}
	j.stateMu.Unlock()
	_ = j.saveState()
	j.wakeSync()
}

func (j *runningJob) run() {
	defer close(j.done)
	defer j.redactor.Clear()
	defer func() {
		j.job.Key = ""
	}()

	jobDir := filepath.Join(j.runner.jobsDir, j.job.ID)
	defer os.RemoveAll(jobDir)

	go j.syncLoop()

	endReq, interrupted := j.execute(jobDir)

	// Stop the background sync loop and flush what remains.
	close(j.syncStop)
	<-j.syncDone

	reason, _ := j.stopInfo()
	if reason == stopOldAttempt {
		// Server invalidated this attempt; drop local pending state and spool.
		j.spool.Remove()
		removeJobState(j.runner.stateDir, j.job.ID)
		j.runner.finishActive(j)
		return
	}
	if reason == stopReplaced {
		// Keep worktree and spool untouched on disk; do not call the server.
		j.runner.finishActive(j)
		return
	}
	if interrupted || reason == stopShutdown {
		// Best-effort flush of session/inputs/steps so resume continues in the same session.
		ctx, cancel := context.WithTimeout(context.Background(), j.runner.opts.ShutdownFlushTimeout)
		j.flushOnce(ctx)
		cancel()
		j.runner.finishActive(j)
		return
	}

	// Job finished locally (done, failed, signed_out, limit, time, or user stop).
	// Record worktree finished time before clearing active status.
	j.updateWorktreeRecord(true)

	endReq.Detail = j.redactor.Scrub(singleLine(endReq.Detail, 300))
	j.stateMu.Lock()
	j.state.PendingEnd = &endReq
	j.state.FinishedAt = j.runner.now().UnixMilli()
	j.stateMu.Unlock()
	_ = j.saveState()

	// Move job to pendingEnds BEFORE removing from active so poll always keeps it in running
	// until /end is acknowledged (prevents duplicate resume if the server returns before /end).
	j.runner.moveToPendingEnd(j, endReq)
	j.runner.maybeCleanup()
}

func (j *runningJob) execute(jobDir string) (EndRequest, bool) {
	endReq := EndRequest{Attempt: j.job.Attempt, Outcome: OutcomeFailed}

	if err := os.MkdirAll(jobDir, 0o700); err != nil {
		endReq.Detail = "cannot create job directory: " + err.Error()
		j.recordStep(StepError, "Job setup failed", endReq.Detail, j.runner.now(), 0)
		return endReq, false
	}
	if err := validateMCPURL(j.job.MCPURL, j.runner.cfg.ServerURL); err != nil {
		endReq.Detail = err.Error()
		j.recordStep(StepError, "Job setup failed", endReq.Detail, j.runner.now(), 0)
		return endReq, false
	}
	if j.prog == nil {
		endReq.Detail = fmt.Sprintf("program %q is not available on this runner", j.job.Program)
		j.recordStep(StepError, "Program unavailable", endReq.Detail, j.runner.now(), 0)
		return endReq, false
	}

	workDir := filepath.Join(jobDir, "work")
	if j.job.Repo != nil {
		if err := repo.ValidateRepoName(j.job.Repo.Name); err != nil {
			endReq.Detail = err.Error()
			j.recordStep(StepError, "Invalid repository", endReq.Detail, j.runner.now(), 0)
			return endReq, false
		}
		if _, _, err := repo.ValidateCloneURL(j.job.Repo.CloneURL); err != nil {
			endReq.Detail = err.Error()
			j.recordStep(StepError, "Invalid repository URL", endReq.Detail, j.runner.now(), 0)
			return endReq, false
		}
		if err := repo.ValidateJobBranch(j.job.Repo.Branch, j.job.Issue.Key, j.job.Repo.DefaultBranch); err != nil {
			endReq.Detail = err.Error()
			j.recordStep(StepError, "Invalid branch", endReq.Detail, j.runner.now(), 0)
			return endReq, false
		}

		// Clean finished worktrees before cloning if disk budget is reached.
		j.runner.ensureDiskRoom()

		j.recordStep(StepStatus, "Preparing repository", j.job.Repo.Name+" ("+j.job.Repo.Branch+")", j.runner.now(), 0)
		wtPath, err := j.prepareRepo()
		if err != nil {
			if reason, detail := j.stopInfo(); reason != stopNone {
				return j.stoppedEnd(reason, detail), reason == stopShutdown || reason == stopReplaced
			}
			endReq.Detail = j.redactor.Scrub(err.Error())
			j.recordStep(StepError, "Repository setup failed", endReq.Detail, j.runner.now(), 0)
			return endReq, false
		}
		workDir = wtPath
		j.updateWorktreeRecord(false)
	} else {
		if err := os.MkdirAll(workDir, 0o700); err != nil {
			endReq.Detail = "cannot create work directory: " + err.Error()
			j.recordStep(StepError, "Job setup failed", endReq.Detail, j.runner.now(), 0)
			return endReq, false
		}
	}

	if reason, detail := j.stopInfo(); reason != stopNone {
		return j.stoppedEnd(reason, detail), reason == stopShutdown || reason == stopReplaced
	}

	j.stateMu.Lock()
	resumeID := j.state.Session
	j.stateMu.Unlock()

	spec := program.Spec{
		Dir:          workDir,
		JobDir:       jobDir,
		Model:        j.job.Model,
		Effort:       j.job.Effort,
		Resume:       resumeID,
		Instructions: j.job.Instructions,
		Prompt:       j.job.Prompt,
		MCPURL:       j.job.MCPURL,
		Key:          j.job.Key,
		Network:      j.job.Project.Network,
		Env:          gitIdentityEnv(j.job.Agent),
	}

	progCtx, cancelProg := context.WithCancel(context.Background())
	defer cancelProg()

	session, err := j.prog.Start(progCtx, spec)
	if err != nil {
		endReq.Detail = j.redactor.Scrub(err.Error())
		j.recordStep(StepError, "Program failed to start", endReq.Detail, j.runner.now(), 0)
		return endReq, false
	}
	j.setSession(session.ID())

	// Watch stop signal and ask the session to exit cleanly, then cancel progCtx as backstop.
	watchStop := make(chan struct{})
	stopWatchDone := make(chan struct{})
	go func() {
		defer close(stopWatchDone)
		select {
		case <-j.ctx.Done():
			grace := j.runner.opts.StopGrace
			session.Stop(grace)
			cancelProg()
		case <-watchStop:
		}
	}()

	events := session.Events()
	var turnPushErr error
	for events != nil {
		// Check buffered inputs without blocking events.
		j.deliverPendingInputs(session)

		select {
		case ev, ok := <-events:
			if !ok {
				events = nil
				continue
			}
			j.setSession(session.ID())
			j.handleEvent(ev)
			if ev.Kind == program.Turn {
				if err := j.commitAndMaybePush(); err != nil {
					if errors.Is(err, repo.ErrTamperedWorktree) {
						turnPushErr = err
						j.requestStop(stopServer, err.Error())
					} else if errors.Is(err, repo.ErrRemoteMoved) || errors.Is(err, repo.ErrPushRejected) {
						turnPushErr = err
					}
				}
			}
		case <-j.inboxCh:
			j.deliverPendingInputs(session)
		case <-j.ctx.Done():
			// Drain remaining events until the session closes.
			for ev := range events {
				j.setSession(session.ID())
				j.handleEvent(ev)
			}
			events = nil
		}
	}

	res := session.Wait()
	j.setSession(session.ID())
	close(watchStop)
	cancelProg()
	<-stopWatchDone

	reason, detail := j.stopInfo()
	if reason == stopShutdown || reason == stopReplaced {
		return EndRequest{Attempt: j.job.Attempt, Outcome: OutcomeStopped, Detail: detail, Usage: res.Usage}, true
	}
	if reason == stopOldAttempt {
		return EndRequest{Attempt: j.job.Attempt, Outcome: OutcomeStopped, Detail: detail, Usage: res.Usage}, false
	}
	if reason == stopTimeout {
		return EndRequest{Attempt: j.job.Attempt, Outcome: OutcomeTime, Detail: "time limit reached", Usage: res.Usage}, false
	}
	if reason == stopServer {
		if turnPushErr != nil && errors.Is(turnPushErr, repo.ErrTamperedWorktree) {
			return EndRequest{Attempt: j.job.Attempt, Outcome: OutcomeFailed, Detail: turnPushErr.Error(), Usage: res.Usage}, false
		}
		if detail == "" {
			detail = "stopped"
		}
		return EndRequest{Attempt: j.job.Attempt, Outcome: OutcomeStopped, Detail: detail, Usage: res.Usage}, false
	}

	// Final commit + push + PR check in case the last turn ended with edits and no Turn event.
	if j.job.Repo != nil {
		if err := j.commitAndMaybePush(); err != nil {
			if reason, detail := j.stopInfo(); reason != stopNone {
				return j.stoppedEndWithUsage(reason, detail, res.Usage), reason == stopShutdown || reason == stopReplaced
			}
			turnPushErr = err
		}
	}

	outcome := mapOutcome(res.Outcome)
	endDetail := res.Detail
	if turnPushErr != nil && outcome == OutcomeDone {
		outcome = OutcomeFailed
		endDetail = turnPushErr.Error()
	}
	var until *int64
	if !res.Until.IsZero() {
		ms := res.Until.UnixMilli()
		until = &ms
	}
	return EndRequest{
		Attempt: j.job.Attempt,
		Outcome: outcome,
		Detail:  endDetail,
		Until:   until,
		Usage:   res.Usage,
	}, false
}

func (j *runningJob) stoppedEnd(reason stopReason, detail string) EndRequest {
	return j.stoppedEndWithUsage(reason, detail, nil)
}

func (j *runningJob) stoppedEndWithUsage(reason stopReason, detail string, usage []program.Usage) EndRequest {
	outcome := OutcomeStopped
	if reason == stopTimeout {
		outcome = OutcomeTime
		if detail == "" {
			detail = "time limit reached"
		}
	} else if detail == "" {
		detail = "stopped"
	}
	return EndRequest{Attempt: j.job.Attempt, Outcome: outcome, Detail: detail, Usage: usage}
}

func (j *runningJob) handleEvent(ev program.Event) {
	switch ev.Kind {
	case program.Text:
		if strings.TrimSpace(ev.Body) != "" {
			scrubbed := j.redactor.Scrub(ev.Body)
			j.stateMu.Lock()
			j.turnText = tailUTF8(j.turnText+scrubbed, 16<<10)
			j.state.LastAgentText = tailUTF8(j.turnText, 16<<10)
			j.stateMu.Unlock()
		}
		j.recordStep(StepText, ev.Title, ev.Body, ev.At, 0)
	case program.Tool:
		j.recordStep(StepTool, ev.Title, ev.Body, ev.At, 0)
	case program.ToolResult:
		j.recordStep(StepResult, ev.Title, ev.Body, ev.At, ev.Took.Milliseconds())
	case program.Notice:
		j.recordStep(StepStatus, ev.Title, ev.Body, ev.At, 0)
	case program.Problem:
		j.recordStep(StepError, ev.Title, ev.Body, ev.At, 0)
	case program.Turn:
		if ev.Failed {
			j.recordStep(StepError, ev.Title, ev.Body, ev.At, ev.Took.Milliseconds())
		}
	}
}

func (j *runningJob) deliverPendingInputs(session program.Session) {
	items := j.drainInbox()
	for _, item := range items {
		if j.inputDelivered(item.ID) {
			continue
		}
		j.recordStep(StepMessage, item.Kind, item.Text, j.runner.now(), 0)
		if _, err := session.Send(j.ctx, item.Text); err != nil {
			// Leave undelivered so the server includes it in the next job.
			j.runner.log.Warn("failed to deliver input to program", "job", j.job.ID, "input", item.ID)
			return
		}
		j.markInputDelivered(item.ID)
	}
}

func (j *runningJob) prepareRepo() (string, error) {
	readTok, err := j.getGitTokenWithRetry("read")
	if err != nil {
		if j.ctx.Err() != nil || errors.Is(err, ErrReplaced) || errors.Is(err, ErrStopped) {
			return "", err
		}
		// On resume when an existing local worktree is present and git server token
		// cannot be fetched, continue locally.
		if _, reopenErr := j.runner.repo.ReopenExisting(j.ctx, j.job.Repo.Name, j.job.Issue.Key, j.job.Repo.Branch, j.job.Repo.DefaultBranch); reopenErr == nil {
			wt, _ := j.runner.repo.WorktreePath(j.job.Issue.Key)
			return wt, nil
		}
		return "", err
	}
	j.redactor.Add(readTok)

	res, err := j.runner.repo.Prepare(j.ctx, repo.PrepareRequest{
		RepoName:      j.job.Repo.Name,
		CloneURL:      j.job.Repo.CloneURL,
		DefaultBranch: j.job.Repo.DefaultBranch,
		Branch:        j.job.Repo.Branch,
		IssueKey:      j.job.Issue.Key,
		ReadToken:     readTok,
	})
	if err != nil {
		// If remote fetch failed while reopening an already-valid local working copy, keep going.
		if !errors.Is(err, repo.ErrTamperedWorktree) && !errors.Is(err, repo.ErrInvalidName) && !errors.Is(err, repo.ErrInvalidURL) && j.ctx.Err() == nil {
			if wt, reopenErr := j.runner.repo.ReopenExisting(j.ctx, j.job.Repo.Name, j.job.Issue.Key, j.job.Repo.Branch, j.job.Repo.DefaultBranch); reopenErr == nil {
				j.recordStep(StepStatus, "Using existing worktree", "Could not refresh remote; continuing locally", j.runner.now(), 0)
				return wt, nil
			}
		}
		return "", err
	}

	j.stateMu.Lock()
	if j.state.BaseOID == "" || !res.Reused {
		j.state.BaseOID = res.BaseOID
	}
	if res.RemoteOID != "" && j.state.RemoteOID == "" {
		j.state.RemoteOID = res.RemoteOID
		j.state.LastPushedOID = res.RemoteOID
	} else if res.RemoteOID != "" && res.Reused && j.state.RemoteOID == "" {
		j.state.RemoteOID = res.RemoteOID
	}
	j.stateMu.Unlock()
	_ = j.saveState()
	return res.WorktreeDir, nil
}

func (j *runningJob) commitAndMaybePush() error {
	if j.job.Repo == nil {
		return nil
	}
	j.stateMu.Lock()
	answer := j.turnText
	j.turnText = ""
	j.stateMu.Unlock()

	msg := repo.FormatCommitMessage(answer, j.job.Issue.Key, j.job.Issue.Title)
	authorName := j.job.Agent.GitName
	if authorName == "" {
		authorName = j.job.Agent.Name
	}
	committed, err := j.runner.repo.CommitTurn(j.ctx, repo.CommitRequest{
		RepoName:      j.job.Repo.Name,
		DefaultBranch: j.job.Repo.DefaultBranch,
		Branch:        j.job.Repo.Branch,
		IssueKey:      j.job.Issue.Key,
		Message:       msg,
		AuthorName:    authorName,
		AuthorEmail:   j.job.Agent.GitEmail,
	})
	if err != nil {
		if j.ctx.Err() != nil {
			return j.ctx.Err()
		}
		j.recordStep(StepError, "Commit failed", j.redactor.Scrub(err.Error()), j.runner.now(), 0)
		return err
	}
	if committed.Committed {
		short := committed.HeadOID
		if len(short) > 7 {
			short = short[:7]
		}
		j.recordStep(StepStatus, "Committed "+short, msg, j.runner.now(), 0)
	}
	if j.job.Project.Rights == RightsLocal {
		return nil
	}
	return j.pushAndPR()
}

func (j *runningJob) pushAndPR() error {
	if j.job.Repo == nil || j.job.Project.Rights == RightsLocal {
		return nil
	}
	headOID, err := j.runner.repo.BranchHead(j.ctx, j.job.Repo.Name, j.job.Issue.Key, j.job.Repo.Branch, j.job.Repo.DefaultBranch)
	if err != nil {
		if errors.Is(err, repo.ErrTamperedWorktree) {
			j.recordStep(StepError, "Worktree tampered", err.Error(), j.runner.now(), 0)
		}
		return err
	}

	j.stateMu.Lock()
	baseOID := j.state.BaseOID
	remoteOID := j.state.RemoteOID
	lastPushed := j.state.LastPushedOID
	prURL := j.state.PRURL
	j.stateMu.Unlock()

	knownOID := lastPushed
	if knownOID == "" {
		knownOID = remoteOID
	}
	if knownOID != "" && headOID == knownOID {
		if prURL == "" && lastPushed != "" {
			return j.openPR(headOID)
		}
		return nil
	}
	if knownOID == "" && baseOID != "" && headOID == baseOID {
		return nil
	}

	pushTok, err := j.getGitTokenWithRetry("push")
	if err != nil {
		return err
	}
	j.redactor.Add(pushTok)

	res, err := j.runner.repo.Push(j.ctx, repo.PushRequest{
		RepoName:          j.job.Repo.Name,
		CloneURL:          j.job.Repo.CloneURL,
		DefaultBranch:     j.job.Repo.DefaultBranch,
		Branch:            j.job.Repo.Branch,
		IssueKey:          j.job.Issue.Key,
		BaseOID:           baseOID,
		ExpectedRemoteOID: remoteOID,
		PushToken:         pushTok,
	})
	if err != nil {
		if j.ctx.Err() != nil {
			return j.ctx.Err()
		}
		j.recordStep(StepError, "Push failed", j.redactor.Scrub(err.Error()), j.runner.now(), 0)
		return err
	}
	if !res.Pushed && !res.AlreadyOnRemote {
		return nil
	}

	j.stateMu.Lock()
	j.state.RemoteOID = res.HeadOID
	j.state.LastPushedOID = res.HeadOID
	j.stateMu.Unlock()
	_ = j.saveState()
	j.updateWorktreeRecord(false)

	short := res.HeadOID
	if len(short) > 7 {
		short = short[:7]
	}
	j.recordStep(StepStatus, "Pushed "+j.job.Repo.Branch, "Commit "+short, j.runner.now(), 0)
	return j.openPR(res.HeadOID)
}

func (j *runningJob) openPR(headOID string) error {
	j.stateMu.Lock()
	body := j.state.LastAgentText
	j.stateMu.Unlock()

	title := singleLine(j.job.Issue.Key+" "+j.job.Issue.Title, 256)
	body = j.redactor.Scrub(truncateUTF8(body, 16<<10))

	req := PullRequestRequest{
		Attempt: j.job.Attempt,
		Branch:  j.job.Repo.Branch,
		Head:    headOID,
		Title:   title,
		Body:    body,
	}
	backoff := j.runner.opts.InitialBackoff
	for {
		pr, err := j.runner.client.PullRequest(j.ctx, j.job.ID, req)
		if err == nil {
			j.stateMu.Lock()
			changed := j.state.PRURL != pr.URL || j.state.PRNumber != pr.Number
			j.state.PRURL = pr.URL
			j.state.PRNumber = pr.Number
			j.stateMu.Unlock()
			if changed {
				_ = j.saveState()
				j.recordStep(StepStatus, fmt.Sprintf("Pull request #%d", pr.Number), pr.URL, j.runner.now(), 0)
			}
			return nil
		}
		if j.handleAPIError(err) {
			return err
		}
		if !isTransient(err) {
			j.recordStep(StepError, "Pull request failed", j.redactor.Scrub(err.Error()), j.runner.now(), 0)
			return err
		}
		if err := j.runner.sleepJitter(j.ctx, backoff); err != nil {
			return err
		}
		backoff = nextBackoff(backoff, j.runner.opts.MaxBackoff)
	}
}

func (j *runningJob) getGitTokenWithRetry(purpose string) (string, error) {
	backoff := j.runner.opts.InitialBackoff
	for {
		resp, err := j.runner.client.GitToken(j.ctx, j.job.ID, GitTokenRequest{
			Attempt: j.job.Attempt,
			For:     purpose,
		})
		if err == nil {
			if err := repo.ValidateToken(resp.Token); err != nil {
				return "", err
			}
			return resp.Token, nil
		}
		if j.handleAPIError(err) {
			return "", err
		}
		if !isTransient(err) {
			return "", err
		}
		if err := j.runner.sleepJitter(j.ctx, backoff); err != nil {
			return "", err
		}
		backoff = nextBackoff(backoff, j.runner.opts.MaxBackoff)
	}
}

func (j *runningJob) handleAPIError(err error) bool {
	if errors.Is(err, ErrReplaced) {
		j.runner.triggerReplaced()
		j.requestStop(stopReplaced, "replaced")
		return true
	}
	if errors.Is(err, ErrStopped) {
		j.requestStop(stopOldAttempt, "stopped on server")
		return true
	}
	return false
}

func (j *runningJob) syncLoop() {
	defer close(j.syncDone)

	sleepCtx, cancelSleep := context.WithCancel(j.ctx)
	defer cancelSleep()
	stopWatch := make(chan struct{})
	defer close(stopWatch)
	go func() {
		select {
		case <-j.syncStop:
			cancelSleep()
		case <-stopWatch:
		}
	}()

	backoff := time.Duration(0)
	for {
		// Wait for work or stop; create a timer only when steps wait for batching or backoff.
		if backoff > 0 {
			if err := j.runner.sleepJitter(sleepCtx, backoff); err != nil {
				return
			}
		} else if j.hasPendingSync() && j.spool.Len() < maxBatchSteps {
			delay := j.runner.opts.StepFlushDelay
			if delay > 0 && j.spool.Len() > 0 && !j.needsImmediateSync() {
				timer := time.NewTimer(delay)
				select {
				case <-timer.C:
				case <-j.syncWake:
					timer.Stop()
					if j.spool.Len() < maxBatchSteps && !j.needsImmediateSync() {
						continue
					}
				case <-j.syncStop:
					timer.Stop()
					return
				}
			}
		} else if !j.hasPendingSync() {
			select {
			case <-j.syncWake:
			case <-j.syncStop:
				return
			}
		}

		ctx, cancel := context.WithTimeout(j.ctx, callTimeout)
		err := j.flushOnce(ctx)
		cancel()
		if err == nil {
			backoff = 0
			continue
		}
		if j.handleAPIError(err) {
			return
		}
		if isTransient(err) {
			if backoff == 0 {
				backoff = j.runner.opts.InitialBackoff
			} else {
				backoff = nextBackoff(backoff, j.runner.opts.MaxBackoff)
			}
			continue
		}
		backoff = 0
	}
}

func (j *runningJob) needsImmediateSync() bool {
	j.stateMu.Lock()
	defer j.stateMu.Unlock()
	return (j.state.Session != "" && j.state.Session != j.state.SessionSynced) || len(j.state.PendingInputsAck) > 0
}

func (j *runningJob) hasPendingSync() bool {
	return j.needsImmediateSync() || j.spool.Len() > 0
}

func (j *runningJob) flushOnce(ctx context.Context) error {
	j.stateMu.Lock()
	sess := j.state.Session
	sessSynced := j.state.SessionSynced
	ackIDs := slices.Clone(j.state.PendingInputsAck)
	j.stateMu.Unlock()

	if sess != "" && sess != sessSynced {
		if err := j.runner.client.SetSession(ctx, j.job.ID, SessionRequest{Attempt: j.job.Attempt, Session: sess}); err != nil {
			return err
		}
		j.stateMu.Lock()
		j.state.SessionSynced = sess
		j.stateMu.Unlock()
		_ = j.saveState()
	}

	if len(ackIDs) > 0 {
		if err := j.runner.client.AckInputs(ctx, j.job.ID, InputsAckRequest{Delivered: ackIDs}); err != nil {
			return err
		}
		j.stateMu.Lock()
		j.state.PendingInputsAck = slices.DeleteFunc(j.state.PendingInputsAck, func(id string) bool {
			return slices.Contains(ackIDs, id)
		})
		j.stateMu.Unlock()
		_ = j.saveState()
	}

	for j.spool.Len() > 0 {
		req, count, err := j.spool.NextBatch(j.job.Attempt)
		if err != nil || count == 0 {
			return err
		}
		if err := j.runner.client.SendSteps(ctx, j.job.ID, req); err != nil {
			return err
		}
		if err := j.spool.Ack(count); err != nil {
			return err
		}
	}
	return nil
}

func (j *runningJob) updateWorktreeRecord(finished bool) {
	if j.job.Repo == nil {
		return
	}
	j.stateMu.Lock()
	rec := worktreeRecord{
		IssueKey:      j.job.Issue.Key,
		RepoName:      j.job.Repo.Name,
		Branch:        j.job.Repo.Branch,
		DefaultBranch: j.job.Repo.DefaultBranch,
		BaseOID:       j.state.BaseOID,
		RemoteOID:     j.state.RemoteOID,
		LastJobID:     j.job.ID,
	}
	if finished {
		rec.FinishedAt = j.runner.now().UnixMilli()
	}
	j.stateMu.Unlock()
	j.runner.saveWorktreeRecord(rec)
}

func mapOutcome(o program.Outcome) string {
	switch o {
	case program.Done:
		return OutcomeDone
	case program.Failed:
		return OutcomeFailed
	case program.SignedOut:
		return OutcomeSignedOut
	case program.Limit:
		return OutcomeLimit
	case program.Stopped:
		return OutcomeStopped
	default:
		return OutcomeFailed
	}
}

func gitIdentityEnv(agent JobAgent) []string {
	var env []string
	name := singleLine(agent.GitName, 128)
	if name == "" {
		name = singleLine(agent.Name, 128)
	}
	email := singleLine(agent.GitEmail, 128)
	if name != "" {
		env = append(env, "GIT_AUTHOR_NAME="+name, "GIT_COMMITTER_NAME="+name)
	}
	if email != "" {
		env = append(env, "GIT_AUTHOR_EMAIL="+email, "GIT_COMMITTER_EMAIL="+email)
	}
	return env
}
