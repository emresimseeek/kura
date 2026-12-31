package runner

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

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
	stopKuraMCP
	stopMove
)

const (
	defaultSleepCheckInterval = 5 * time.Second
	defaultSleepGapThreshold  = 30 * time.Second
	defaultQueuedInputTimeout = 30 * time.Second
	moveHandoverTimeout       = time.Minute
)

// queuedInput is one text that the program has not read yet. One text can answer several inputs.
type queuedInput struct {
	ids  []string
	text string
}

const maxConflictTurns = 2

const maxCreatedCommits = 100

const emptyDoneDetail = "Done without changes to code"

const maxConflictPromptFiles = 20

func formatConflictFiles(files []string) string {
	if len(files) == 0 {
		return "one or more files"
	}
	limit := min(len(files), maxConflictPromptFiles)
	shown := make([]string, 0, limit)
	for _, f := range files[:limit] {
		shown = append(shown, singleLine(f, 200))
	}
	list := strings.Join(shown, ", ")
	if extra := len(files) - limit; extra > 0 {
		return fmt.Sprintf("%s, and %d more (search for conflict markers; the rest can include conflicts without markers)", list, extra)
	}
	return list
}

func conflictSourceLabel(branch, defaultBranch string) string {
	branch = singleLine(branch, 120)
	defaultBranch = singleLine(defaultBranch, 120)
	switch {
	case branch != "" && defaultBranch != "" && branch == defaultBranch:
		return "the default branch (" + branch + ")"
	case branch != "":
		return branch
	case defaultBranch != "":
		return "the default branch (" + defaultBranch + ")"
	default:
		return "the default branch"
	}
}

func formatKeptConflictFiles(files []string) string {
	limit := min(len(files), maxConflictPromptFiles)
	shown := make([]string, 0, limit)
	for _, f := range files[:limit] {
		shown = append(shown, singleLine(f, 200))
	}
	list := strings.Join(shown, ", ")
	if extra := len(files) - limit; extra > 0 {
		return fmt.Sprintf("%s, and %d more", list, extra)
	}
	return list
}

func conflictTurnPromptFor(issueKey, branch, defaultBranch string, files, markerFiles, unmarkedFiles []string) string {
	if len(unmarkedFiles) == 0 {
		return conflictTurnPrompt(issueKey, branch, defaultBranch, files)
	}
	source := conflictSourceLabel(branch, defaultBranch)
	if len(markerFiles) == 0 {
		return fmt.Sprintf(
			"These conflict files from the merge of %s for %s have no conflict markers and are unchanged since preparation: %s.\n"+
				"Decide for each whether to keep it as it is, change it, or delete it (a file left unchanged on this turn will be accepted as kept and named in the summary).\n"+
				"Do not undo other changes from %s and do not run git merge.\n"+
				"Answer with a short summary of your decision and a Commit: line in the repository's style (at most %d characters); the runner makes the commit.",
			source,
			singleLine(issueKey, 80),
			formatKeptConflictFiles(unmarkedFiles),
			source,
			repo.MaxCommitSubjectRunes,
		)
	}
	return fmt.Sprintf(
		"The merge of %s for %s still has unresolved conflicts (no MERGE_HEAD; do not run git merge).\n"+
			"Files with conflict markers to resolve: %s.\n"+
			"Conflict files without markers that are unchanged since preparation: %s (decide for each whether to keep it as it is, change it, or delete it; one left unchanged on this turn will be accepted as kept and named in the summary).\n"+
			"Do not undo other changes from %s. Resolve the markers and decide on the unchanged files, then answer with a short summary and a Commit: line in the repository's style (at most %d characters); the runner makes the commit.",
		source,
		singleLine(issueKey, 80),
		formatConflictFiles(markerFiles),
		formatKeptConflictFiles(unmarkedFiles),
		source,
		repo.MaxCommitSubjectRunes,
	)
}

func conflictTurnPrompt(issueKey, branch, defaultBranch string, files []string) string {
	source := conflictSourceLabel(branch, defaultBranch)
	return fmt.Sprintf(
		"The runner prepared the merge of %s for %s in the working tree and left HEAD where it was (no MERGE_HEAD; do not run git merge).\n"+
			"Files with conflicts: %s.\n"+
			"Other changed, new, or deleted files in the working tree come from %s and must stay; do not undo them.\n"+
			"Resolve every conflict (a file without markers, such as deleted on one side, binary, mode, file/directory, or rename, still needs a decision), then answer with a short summary and a Commit: line in the repository's style (at most %d characters); the runner makes the commit.",
		source,
		singleLine(issueKey, 80),
		formatConflictFiles(files),
		source,
		repo.MaxCommitSubjectRunes,
	)
}

func leakRepairPrompt(summary string) string {
	return fmt.Sprintf("%s\nNothing was committed or pushed. Remove the secret, sensitive file, or oversized file (for example, replace real credentials with placeholders in .env.example or delete stray files), then answer with a short summary and a Commit: line in the repository's style (at most %d characters). Do not commit.", summary, repo.MaxCommitSubjectRunes)
}

type pushPhaseError struct {
	err error
}

func (e *pushPhaseError) Error() string { return e.err.Error() }
func (e *pushPhaseError) Unwrap() error { return e.err }

type longSubjectError struct {
	commitLine string
	prTitle    string
}

func (e *longSubjectError) Error() string {
	if e.commitLine != "" {
		return fmt.Sprintf("commit subject exceeds %d characters", repo.MaxCommitSubjectRunes)
	}
	return fmt.Sprintf("pull request title exceeds %d characters", repo.MaxCommitSubjectRunes)
}

func shortSubjectPrompt(e *longSubjectError) string {
	var b strings.Builder
	if e.commitLine != "" {
		fmt.Fprintf(&b, "Your Commit: line is %d characters (limit %d): %q\n", utf8.RuneCountInString(e.commitLine), repo.MaxCommitSubjectRunes, e.commitLine)
	}
	if e.prTitle != "" {
		fmt.Fprintf(&b, "Your PR-Title: line is %d characters (limit %d): %q\n", utf8.RuneCountInString(e.prTitle), repo.MaxCommitSubjectRunes, e.prTitle)
	}
	fmt.Fprintf(&b, "Do not cut it in the middle; reply with a shorter single-line %s in the repository's style (at most %d characters). Do not modify repository files or commit.", shortSubjectWhat(e), repo.MaxCommitSubjectRunes)
	return b.String()
}

func shortSubjectWhat(e *longSubjectError) string {
	switch {
	case e.commitLine != "" && e.prTitle != "":
		return "Commit: and PR-Title:"
	case e.prTitle != "":
		return "PR-Title:"
	default:
		return "Commit:"
	}
}

type runningJob struct {
	runner   *Runner
	job      Job
	issueKey string
	wtKey    string
	workDir  string
	prog     program.Program
	state    jobState
	spool    *stepSpool
	redactor *redactor
	textBuf  *textJoiner

	ctx           context.Context
	cancel        context.CancelFunc
	stopMu        sync.Mutex
	reason        stopReason
	stopText      string
	deadlineMu    sync.Mutex
	deadline      time.Time
	deadlineTimer *time.Timer
	lastWallCheck time.Time
	sleptTotal    time.Duration
	buildExtTotal time.Duration
	buildExtCap   time.Duration
	moveCh        chan struct{}

	stateMu               sync.Mutex
	queuedInputs          []queuedInput
	finishing             bool
	closingTurn           bool
	madeCommit            bool
	madeAgentCommit       bool
	conflictTurns         int
	conflictAskedParent   string
	conflictAsked         map[string]bool
	conflictPendingParent string
	conflictPending       map[string]bool
	keptConflictFiles     []string
	lastPermissionRefusal string
	lastRefusalFromNotice bool
	toolSeq               int64
	refusalSeq            int64
	toolStartSeq          map[string]int64
	leakRepairTurns       int
	commitSubjectRetries  int
	lastCommitSubject     string
	waitForLeak           bool
	branchGone            bool
	mergedBranch          bool
	deferredDefaultOID    string
	deferredBranch        string
	pendingSyncNeeded     bool
	pendingSyncBranch     string
	pendingSyncSHA        string
	pendingSyncInputs     []InputItem
	syncSquashBases       []repo.SquashBase
	sentUsage             []program.Usage
	codexDir              string

	defaultMergePushRetried bool
	mergedDefaultOnReject   string

	ownerMu          sync.Mutex
	repoUseLock      *repo.FileLock
	projLock         *repo.FileLock
	codexPendingLock *repo.FileLock
	codexDirLocks    map[string]*repo.FileLock

	sessionMu sync.RWMutex
	session   program.Session

	inboxMu sync.Mutex
	inbox   []InputItem
	// inHand is what left the inbox and is not yet in another list. The server hears of it like of the rest.
	inHand  []InputItem
	inboxCh chan struct{}

	syncWake chan struct{}
	syncStop chan struct{}
	syncDone chan struct{}
	flushMu  sync.Mutex
	done     chan struct{}
}

func jobIssueLockKey(job Job) string {
	if job.Issue.ID != "" {
		return "issue:" + job.Issue.ID
	}
	if job.Issue.Key != "" {
		return job.Issue.Key
	}
	return "id:" + job.ID
}

func newRunningJob(r *Runner, job Job, prog program.Program) (*runningJob, error) {
	if err := validateJobID(job.ID); err != nil {
		return nil, err
	}
	if job.Attempt <= 0 {
		return nil, errors.New("job attempt must be positive")
	}
	wtKey := r.resolveWorktreeKey(job, job.Reason == "review" || job.Project.ReadOnly)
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
			JobID:       job.ID,
			Attempt:     job.Attempt,
			IssueID:     job.Issue.ID,
			IssueKey:    job.Issue.Key,
			WorktreeKey: wtKey,
			Session:     job.Session,
			NextSeq:     1,
		}
	} else {
		prevAttempt := st.Attempt
		st.Attempt = job.Attempt
		if st.IssueID == "" {
			st.IssueID = job.Issue.ID
		}
		if st.IssueKey == "" {
			st.IssueKey = job.Issue.Key
		}
		st.WorktreeKey = wtKey
		if st.Session == "" && job.Session != "" {
			st.Session = job.Session
		} else if job.Session == "" && prevAttempt != job.Attempt {
			// Server decided to start a fresh session on this new attempt.
			st.Session = ""
			st.SessionSynced = ""
		}
		if st.NextSeq <= 0 {
			st.NextSeq = 1
		}
		st.PendingEnd = nil
		st.MinimalEndTried = false
		st.FinishedAt = 0
	}
	if job.NextSeq > st.NextSeq {
		st.NextSeq = job.NextSeq
	}
	if job.Repo != nil {
		if st.Branch != "" && st.Branch != job.Repo.Branch {
			st.LastPushedOID = ""
			st.PushedHeadSHA = ""
		}
		st.RepoID = repo.RepoIdentity(job.Repo.GitHubID, job.Repo.Name)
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
	ctx, cancel := context.WithCancel(context.Background())
	red := newRedactor(r.cfg.Token, job.Key, os.Getenv("CLAUDE_CODE_OAUTH_TOKEN"))
	for _, srv := range job.MCPServers {
		red.Add(srv.Key)
	}
	projBuildMin := job.Project.BuildMinutes
	if projBuildMin <= 0 {
		projBuildMin = 10
	}
	rj := &runningJob{
		runner:        r,
		job:           job,
		issueKey:      jobIssueLockKey(job),
		wtKey:         wtKey,
		prog:          prog,
		state:         st,
		spool:         spool,
		redactor:      red,
		textBuf:       newTextJoiner(red, r.opts.TextFlushDelay, r.now),
		ctx:           ctx,
		cancel:        cancel,
		deadline:      r.now().Add(time.Duration(minutes) * time.Minute),
		lastWallCheck: r.now(),
		buildExtCap:   time.Duration(projBuildMin*3) * time.Minute,
		moveCh:        make(chan struct{}, 1),
		inboxCh:       make(chan struct{}, 1),
		syncWake:      make(chan struct{}, 1),
		syncStop:      make(chan struct{}),
		syncDone:      make(chan struct{}),
		done:          make(chan struct{}),
	}
	rj.deadlineTimer = time.AfterFunc(time.Duration(minutes)*time.Minute, func() {
		rj.onDeadlineTimer()
	})
	return rj, nil
}

func (j *runningJob) onDeadlineTimer() {
	slept := j.tickSleepCheck()
	if slept > 0 {
		j.recordStep(StepStatus, "System slept; job timer paused", slept.Truncate(time.Second).String(), j.runner.now(), 0)
	}
	j.deadlineMu.Lock()
	rem := j.deadline.Sub(j.runner.now())
	if rem > 0 {
		if j.deadlineTimer != nil {
			j.deadlineTimer.Reset(rem)
		}
		j.deadlineMu.Unlock()
		return
	}
	j.deadlineMu.Unlock()
	j.requestStop(stopTimeout, "time limit reached")
}

// watchSleep has a goroutine of its own. The one of the session waits for git, builds and the
// server, and such a wait would look like sleep.
func (j *runningJob) watchSleep() {
	ticker := time.NewTicker(j.runner.opts.SleepCheckInterval)
	defer ticker.Stop()
	for {
		select {
		case <-j.done:
			return
		case <-ticker.C:
			if slept := j.tickSleepCheck(); slept > 0 {
				j.recordStep(StepStatus, "System slept; job timer paused", slept.Truncate(time.Second).String(), j.runner.now(), 0)
			}
		}
	}
}

// tickSleepCheck compares wall-clock progress against the expected check interval
// and extends the job deadline by any detected system sleep duration.
func (j *runningJob) tickSleepCheck() time.Duration {
	now := j.runner.now()
	j.deadlineMu.Lock()
	defer j.deadlineMu.Unlock()
	if j.lastWallCheck.IsZero() {
		j.lastWallCheck = now
		return 0
	}
	elapsed := now.Sub(j.lastWallCheck)
	j.lastWallCheck = now
	interval := j.runner.opts.SleepCheckInterval
	if interval <= 0 {
		interval = defaultSleepCheckInterval
	}
	threshold := j.runner.opts.SleepGapThreshold
	if threshold <= 0 {
		threshold = defaultSleepGapThreshold
	}
	if elapsed <= interval+threshold {
		return 0
	}
	slept := elapsed - interval
	j.sleptTotal += slept
	j.deadline = j.deadline.Add(slept)
	if j.deadlineTimer != nil {
		if rem := j.deadline.Sub(now); rem > 0 {
			j.deadlineTimer.Reset(rem)
		}
	}
	return slept
}

func (j *runningJob) sleptDuration() time.Duration {
	j.deadlineMu.Lock()
	defer j.deadlineMu.Unlock()
	return j.sleptTotal
}

func (j *runningJob) extendBuildDeadline(delta time.Duration) {
	if delta <= 0 {
		return
	}
	j.deadlineMu.Lock()
	defer j.deadlineMu.Unlock()
	remainCap := j.buildExtCap - j.buildExtTotal
	if remainCap <= 0 {
		return
	}
	add := min(delta, remainCap)
	j.buildExtTotal += add
	j.deadline = j.deadline.Add(add)
	if j.deadlineTimer != nil {
		if d := j.deadline.Sub(j.runner.now()); d > 0 {
			j.deadlineTimer.Reset(d)
		}
	}
}

func (j *runningJob) currentDeadline() time.Time {
	j.deadlineMu.Lock()
	defer j.deadlineMu.Unlock()
	return j.deadline
}

func (j *runningJob) requestStop(reason stopReason, detail string) bool {
	j.stopMu.Lock()
	changed := false
	// Preserve the strongest/first stop reason, except replaced always wins and
	// harder stops override a graceful move handover.
	if j.reason == stopNone || (reason == stopReplaced && j.reason != stopReplaced) || (j.reason == stopMove && reason != stopMove) {
		j.reason = reason
		j.stopText = detail
		changed = true
	}
	j.stopMu.Unlock()
	if reason == stopMove {
		select {
		case j.moveCh <- struct{}{}:
		default:
		}
		return changed
	}
	j.deadlineMu.Lock()
	if j.deadlineTimer != nil {
		j.deadlineTimer.Stop()
	}
	j.deadlineMu.Unlock()
	j.cancel()
	return changed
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

// enqueueInputs adds genuinely new inputs to the inbox and reports whether any were added.
func (j *runningJob) enqueueInputs(items []InputItem) bool {
	if len(items) == 0 {
		return false
	}
	added := false
	j.inboxMu.Lock()
	for _, item := range items {
		if j.knowsInputLocked(item.ID) || j.inInboxLocked(item.ID) {
			continue
		}
		j.inbox = append(j.inbox, item)
		added = true
	}
	j.inboxMu.Unlock()
	if added {
		select {
		case j.inboxCh <- struct{}{}:
		default:
		}
	}
	return added
}

func (j *runningJob) inInboxLocked(id string) bool {
	has := func(it InputItem) bool { return it.ID == id }
	return slices.ContainsFunc(j.inbox, has) || slices.ContainsFunc(j.inHand, has)
}

func (j *runningJob) knowsInputLocked(id string) bool {
	j.stateMu.Lock()
	defer j.stateMu.Unlock()
	if slices.Contains(j.state.DeliveredInputs, id) || slices.Contains(j.state.SentInputs, id) {
		return true
	}
	for _, qi := range j.queuedInputs {
		if slices.Contains(qi.ids, id) {
			return true
		}
	}
	for _, it := range j.pendingSyncInputs {
		if it.ID == id {
			return true
		}
	}
	return false
}

func (j *runningJob) hasInbox() bool {
	j.inboxMu.Lock()
	defer j.inboxMu.Unlock()
	return len(j.inbox) > 0
}

// drainInbox takes all inputs. They are in hand until letGo.
func (j *runningJob) drainInbox() []InputItem {
	j.inboxMu.Lock()
	defer j.inboxMu.Unlock()
	out := j.inbox
	j.inbox, j.inHand = nil, slices.Clone(out)
	return out
}

// letGo ends that inputs are in hand. What is in no other list by then comes again from the server.
func (j *runningJob) letGo(items []InputItem) {
	j.inboxMu.Lock()
	defer j.inboxMu.Unlock()
	j.inHand = slices.DeleteFunc(j.inHand, func(held InputItem) bool {
		return slices.ContainsFunc(items, func(it InputItem) bool { return it.ID == held.ID })
	})
}

// heldInputs returns input IDs held by this runner that the server has not yet acknowledged.
func (j *runningJob) heldInputs() []string {
	seen := make(map[string]bool)
	var out []string
	add := func(id string) {
		if id != "" && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	j.inboxMu.Lock()
	for _, it := range slices.Concat(j.inbox, j.inHand) {
		add(it.ID)
	}
	j.inboxMu.Unlock()

	j.stateMu.Lock()
	for _, qi := range j.queuedInputs {
		for _, id := range qi.ids {
			add(id)
		}
	}
	for _, it := range j.pendingSyncInputs {
		add(it.ID)
	}
	for _, id := range j.state.PendingInputsAck {
		add(id)
	}
	j.stateMu.Unlock()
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

func (j *runningJob) emitTextChunks(chunks []textChunk) {
	for _, c := range chunks {
		j.stateMu.Lock()
		seq := j.state.NextSeq
		j.state.NextSeq++
		j.state.UpdatedAt = c.at.UnixMilli()
		j.stateMu.Unlock()

		// c.body is already scrubbed by textJoiner after joining pieces.
		step := Step{
			Seq:   seq,
			Kind:  StepText,
			Title: j.redactor.Scrub(c.title),
			Body:  c.body,
			At:    c.at.UnixMilli(),
		}
		if err := j.spool.Append(step); err != nil {
			j.runner.log.Warn("step spool write failed", "job", j.job.ID, "err", j.redactor.Scrub(err.Error()))
		}
	}
	if len(chunks) > 0 {
		j.wakeSync()
	}
}

func clonePtr[T any](p *T) *T {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func (s jobState) clone() jobState {
	s.CreatedCommits = slices.Clone(s.CreatedCommits)
	s.RunnerMergeCommits = slices.Clone(s.RunnerMergeCommits)
	s.SentInputs = slices.Clone(s.SentInputs)
	s.DeliveredInputs = slices.Clone(s.DeliveredInputs)
	s.PendingInputsAck = slices.Clone(s.PendingInputsAck)
	if s.PendingEnd != nil {
		e := *s.PendingEnd
		e.Until = clonePtr(e.Until)
		e.Usage = slices.Clone(e.Usage)
		e.BrainTurn = clonePtr(e.BrainTurn)
		e.CommitsCount = clonePtr(e.CommitsCount)
		e.FilesChanged = clonePtr(e.FilesChanged)
		e.LinesAdded = clonePtr(e.LinesAdded)
		e.LinesRemoved = clonePtr(e.LinesRemoved)
		e.UnpushedCommits = clonePtr(e.UnpushedCommits)
		e.UnpushedFiles = slices.Clone(e.UnpushedFiles)
		s.PendingEnd = &e
	}
	return s
}

func (j *runningJob) saveState() error {
	j.stateMu.Lock()
	j.state.UpdatedAt = j.runner.now().UnixMilli()
	cp := j.state.clone()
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

func (j *runningJob) markInputDelivered(id string) {
	j.stateMu.Lock()
	changed := false
	if !slices.Contains(j.state.DeliveredInputs, id) {
		j.state.DeliveredInputs = append(j.state.DeliveredInputs, id)
		changed = true
	}
	if !slices.Contains(j.state.PendingInputsAck, id) {
		j.state.PendingInputsAck = append(j.state.PendingInputsAck, id)
		changed = true
	}
	j.stateMu.Unlock()
	if changed {
		_ = j.saveState()
		j.wakeSync()
	}
}

func (j *runningJob) markInputSent(id string) {
	j.stateMu.Lock()
	if !slices.Contains(j.state.SentInputs, id) {
		j.state.SentInputs = append(j.state.SentInputs, id)
	}
	j.stateMu.Unlock()
	_ = j.saveState()
}

// handleInputRead takes every queued text off the list that the program has read. It can read
// several at once, one after the other in one text.
func (j *runningJob) handleInputRead(body string) {
	var ackIDs []string
	j.stateMu.Lock()
	j.queuedInputs = slices.DeleteFunc(j.queuedInputs, func(qi queuedInput) bool {
		rest, ok := cutLines(body, qi.text)
		if !ok {
			rest, ok = cutLines(body, j.redactor.Scrub(qi.text))
		}
		if ok {
			body = rest
			ackIDs = append(ackIDs, qi.ids...)
		}
		return ok
	})
	j.stateMu.Unlock()
	for _, id := range ackIDs {
		j.markInputDelivered(id)
	}
}

// cutLines takes text out of body where it stands on lines of its own.
func cutLines(body, text string) (string, bool) {
	if text == "" {
		return body, false
	}
	for from := 0; ; {
		i := strings.Index(body[from:], text)
		if i < 0 {
			return body, false
		}
		start, end := from+i, from+i+len(text)
		if (start == 0 || body[start-1] == '\n') && (end == len(body) || body[end] == '\n') {
			return body[:start] + body[end:], true
		}
		from = start + 1
	}
}

func (j *runningJob) hasQueuedInputs() bool {
	j.stateMu.Lock()
	defer j.stateMu.Unlock()
	return len(j.queuedInputs) > 0
}

func (j *runningJob) isFinishing() bool {
	j.stateMu.Lock()
	defer j.stateMu.Unlock()
	return j.finishing
}

func (j *runningJob) setFinishing() bool {
	j.stateMu.Lock()
	defer j.stateMu.Unlock()
	if j.finishing {
		return false
	}
	j.finishing = true
	return true
}

func (j *runningJob) isClosingTurn() bool {
	j.stateMu.Lock()
	defer j.stateMu.Unlock()
	return j.closingTurn
}

func (j *runningJob) setClosingTurn(v bool) {
	j.stateMu.Lock()
	j.closingTurn = v
	j.stateMu.Unlock()
	j.textBuf.SetClosingTurn(v)
}

func (j *runningJob) run() {
	defer close(j.done)
	go j.watchSleep()
	defer j.redactor.Clear()
	defer func() {
		j.job.Key = ""
		for i := range j.job.MCPServers {
			j.job.MCPServers[i].Key = ""
		}
	}()

	jobDir := filepath.Join(j.runner.jobsDir, j.job.ID)
	defer repo.RemoveTree(jobDir)

	go j.syncLoop()

	endReq, interrupted := j.execute(jobDir)

	// Flush any remaining buffered text before stopping syncLoop.
	j.emitTextChunks(j.textBuf.FlushAll())

	// Stop the background sync loop and flush what remains.
	close(j.syncStop)
	<-j.syncDone

	reason, _ := j.stopInfo()
	if reason == stopOldAttempt {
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
		ctx, cancel := context.WithTimeout(context.Background(), j.runner.opts.ShutdownFlushTimeout)
		j.flushOnce(ctx)
		cancel()
		j.runner.finishActive(j)
		return
	}

	j.updateWorktreeRecord(true)
	j.touchSessionDir()

	endReq.Detail = j.redactor.Scrub(singleLine(endReq.Detail, 300))
	j.stateMu.Lock()
	j.state.PendingEnd = &endReq
	j.state.FinishedAt = j.runner.now().UnixMilli()
	j.stateMu.Unlock()
	_ = j.saveState()

	// Move job to pendingEnds BEFORE releasing active/issue lock so poll always keeps
	// it in running until /end is acknowledged.
	j.runner.moveToPendingEnd(j, endReq)
	if endReq.Outcome == OutcomeSignedOut {
		j.runner.markProgramSignedOut(j.job.Program, endReq.Detail)
		if !j.runner.isFinishing() {
			j.runner.triggerProgramCheck()
		}
	}
	if !j.runner.isFinishing() {
		j.runner.maybeCleanup()
	}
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
		if err := repo.ValidateJobBranchFor(j.job.Repo.Branch, j.job.Issue.ID, j.job.Issue.Key, j.job.Repo.DefaultBranch, j.job.Issue.FormerKeys); err != nil {
			endReq.Detail = err.Error()
			j.recordStep(StepError, "Invalid branch", endReq.Detail, j.runner.now(), 0)
			return endReq, false
		}
	}

	// Wait here instead of in startJob so GC or session cleanup never stalls the poll loop.
	repoLock, projLock, codexPending, lockErr := j.runner.acquireJobResourceLocks(j.ctx, j.job)
	if lockErr != nil {
		if reason, detail := j.stopInfo(); reason != stopNone {
			return j.stoppedEnd(reason, detail), reason == stopShutdown || reason == stopReplaced
		}
		endReq.Detail = "cannot lock job resources: " + j.redactor.Scrub(lockErr.Error())
		j.recordStep(StepError, "Job setup failed", endReq.Detail, j.runner.now(), 0)
		return endReq, false
	}
	j.ownerMu.Lock()
	j.repoUseLock = repoLock
	j.projLock = projLock
	j.codexPendingLock = codexPending
	j.ownerMu.Unlock()
	if reason, detail := j.stopInfo(); reason != stopNone {
		return j.stoppedEnd(reason, detail), reason == stopShutdown || reason == stopReplaced
	}

	workDir := filepath.Join(jobDir, "work")
	if j.job.Repo != nil {
		j.runner.ensureDiskRoom()

		prepTarget := j.job.Repo.Branch
		if j.job.Repo.ReviewHeadSHA != "" {
			if j.job.Repo.ReviewBranch != "" {
				prepTarget = j.job.Repo.ReviewBranch + " @ " + shortOID(j.job.Repo.ReviewHeadSHA)
			} else {
				prepTarget = shortOID(j.job.Repo.ReviewHeadSHA)
			}
		}
		j.recordStep(StepStatus, "Preparing repository", j.job.Repo.Name+" ("+prepTarget+")", j.runner.now(), 0)
		if !j.runner.hasWorktreeRecord(j.worktreeKey()) {
			// The transcript went with the old worktree, so there is nothing to resume.
			j.stateMu.Lock()
			j.state.Session = ""
			j.stateMu.Unlock()
		}
		wtPath, err := j.prepareRepo()
		if err != nil {
			if errors.Is(err, ErrBranchMerged) || errors.Is(err, repo.ErrBranchDisappeared) {
				endReq.Outcome = OutcomeStopped
				endReq.Detail = err.Error()
				j.fillEndCodeStats(&endReq, false)
				return endReq, false
			}
			if reason, detail := j.stopInfo(); reason != stopNone {
				return j.stoppedEnd(reason, detail), reason == stopShutdown || reason == stopReplaced
			}
			endReq.Detail = j.redactor.Scrub(err.Error())
			j.recordStep(StepError, "Repository setup failed", endReq.Detail, j.runner.now(), 0)
			return endReq, false
		}
		workDir = wtPath
		j.workDir = wtPath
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
	_, conflicts := j.runner.worktreeConflicts(j.worktreeKey())

	prompt := j.job.Prompt
	if len(conflicts) > 0 {
		branch, defaultBranch := j.conflictBranchFallback(j.worktreeKey())
		prompt = conflictPromptPrefix(conflicts, branch, defaultBranch) + prompt
	}

	internet := normalizeJobInternet(j.job.Project.Internet)
	var mcpServers []program.MCPServer
	if internet != InternetOff {
		for _, srv := range j.job.MCPServers {
			if err := validateExternalMCPServer(srv); err != nil {
				j.recordStep(StepStatus, "MCP server skipped", singleLine(srv.Name+": "+err.Error(), 200), j.runner.now(), 0)
				continue
			}
			mcpServers = append(mcpServers, program.MCPServer{Name: srv.Name, URL: srv.URL, Key: srv.Key})
		}
	}

	var buildMCP *program.LocalMCPServer
	buildsOn := j.runner.builds.buildsEnabled(j.job)
	artifactsOn := j.runner.builds.artifactsEnabled(j.job)
	ciOn := j.runner.builds.ciRunsEnabled(j.job)
	buildReg, regErr := j.runner.builds.registerJob(j.ctx, j.job, j.worktreeKey(), jobDir, j.extendBuildDeadline)
	if regErr != nil {
		j.recordStep(StepStatus, "Build tool unavailable", j.redactor.Scrub(regErr.Error()), j.runner.now(), 0)
	} else if buildReg != nil {
		if j.isReview() && buildsOn {
			defer func() {
				rmCtx, rmCancel := context.WithTimeout(context.Background(), 30*time.Second)
				defer rmCancel()
				j.runner.builds.removeWorkCopy(rmCtx, j.worktreeKey())
			}()
		}
		defer j.runner.builds.unregisterJob(buildReg)
		j.redactor.Add(buildReg.token)
		if exe, exeErr := os.Executable(); exeErr == nil {
			env := map[string]string{
				"KURA_BUILD_JOB_SOCKET": buildReg.sockPath,
				"KURA_BUILD_JOB_TOKEN":  buildReg.token,
			}
			if !buildsOn {
				env["KURA_BUILD_DISABLE"] = "1"
			}
			if artifactsOn {
				env["KURA_BUILD_ARTIFACTS"] = "1"
			}
			if ciOn {
				env["KURA_BUILD_CI"] = "1"
			}
			if j.runner.builds.browserEnabled(j.job) {
				env["KURA_BUILD_BROWSER"] = "1"
			}
			buildMCP = &program.LocalMCPServer{
				Name:    "runner",
				Command: exe,
				Args:    []string{"build-mcp"},
				Env:     env,
			}
		}
	}

	var buildReadWrite, buildReadOnly []string
	if buildReg != nil {
		buildReadWrite = append(buildReadWrite, buildReg.sockPath)
	}
	if buildMCP != nil && buildMCP.Command != "" {
		buildReadOnly = append(buildReadOnly, buildMCP.Command)
	}

	shellNotice := shellUnavailableNotice(j.job.Program, j.runner.hostnameBlocked.Load(), j.job.Repo != nil, buildMCP != nil && buildsOn, j.isReadOnly())
	if shellNotice != "" {
		prompt = shellNotice + prompt
	}

	if err := j.runner.prepareOwnHome(j.job); err != nil {
		endReq.Detail = "cannot create the home of the job: " + j.redactor.Scrub(err.Error())
		j.recordStep(StepError, "Job setup failed", endReq.Detail, j.runner.now(), 0)
		return endReq, false
	}

	spec := program.Spec{
		Dir:            workDir,
		JobDir:         jobDir,
		RunnerDir:      j.runner.opts.Dir,
		ProjectID:      homeID(j.job),
		ReadOnlyFiles:  buildReadOnly,
		ReadWriteFiles: buildReadWrite,
		Model:          j.job.Model,
		Effort:         j.job.Effort,
		Resume:         resumeID,
		Instructions:   j.job.Instructions,
		Prompt:         prompt,
		MCPURL:         j.job.MCPURL,
		Key:            j.job.Key,
		Internet:       internet,
		MCPServers:     mcpServers,
		BuildMCP:       buildMCP,
		Env:            gitIdentityEnv(j.job.Agent),
	}

	var sessionFullRetried bool
	var prevUsage []program.Usage
	for {
		endRes, retryLater, rotate := j.runOneSession(&spec, shellNotice, &prevUsage, &sessionFullRetried)
		if !rotate {
			return endRes, retryLater
		}
	}
}

func (j *runningJob) runOneSession(specPtr *program.Spec, shellNotice string, prevUsage *[]program.Usage, sessionFullRetried *bool) (EndRequest, bool, bool) {
	spec := *specPtr
	var endReq EndRequest
	endReq.Attempt = j.job.Attempt
	endReq.Outcome = OutcomeFailed

	progCtx, cancelProg := context.WithCancel(context.Background())
	defer cancelProg()

	if j.job.Program == program.Codex {
		shareDir := j.runner.codexShareDir
		if shareDir == "" {
			shareDir, _ = DefaultShareDir()
		}
		binDir := j.runner.codexBinDir
		if binDir == "" {
			binDir, _ = DefaultBinDir()
		}
		if shareDir != "" && binDir != "" {
			dir := resolveCodexVersionDir(shareDir, binDir)
			j.stateMu.Lock()
			j.codexDir = dir
			j.stateMu.Unlock()
			j.lockCodexDir(dir)
		}
	}
	session, err := j.prog.Start(progCtx, spec)
	if err != nil {
		if errors.Is(err, program.ErrKuraMCPUnreachable) {
			endReq.Detail = program.KuraMCPUnreachableDetail
			j.recordStep(StepError, "Kura tools unavailable", endReq.Detail, j.runner.now(), 0)
			return endReq, false, false
		}
		endReq.Detail = j.redactor.Scrub(err.Error())
		j.recordStep(StepError, "Program failed to start", endReq.Detail, j.runner.now(), 0)
		return endReq, false, false
	}
	j.sessionMu.Lock()
	j.session = session
	j.sessionMu.Unlock()
	j.setSession(session.ID())
	startedAt := j.runner.now()
	if !*sessionFullRetried {
		j.deadlineMu.Lock()
		minutes := j.job.Minutes
		if minutes <= 0 {
			minutes = 120
		}
		if minutes > 1440 {
			minutes = 1440
		}
		j.deadline = startedAt.Add(time.Duration(minutes)*time.Minute + j.buildExtTotal)
		j.lastWallCheck = startedAt
		if j.deadlineTimer != nil {
			j.deadlineTimer.Reset(max(j.deadline.Sub(startedAt), time.Millisecond))
		}
		j.deadlineMu.Unlock()
	}

	watchStop := make(chan struct{})
	stopWatchDone := make(chan struct{})
	go func() {
		defer close(stopWatchDone)
		select {
		case <-j.ctx.Done():
			session.Stop(j.runner.opts.StopGrace)
			cancelProg()
		case <-watchStop:
		}
	}()

	finishCtx, cancelFinish := context.WithCancel(j.ctx)
	var finishDone chan struct{}
	startFinish := func() {
		if !j.setFinishing() {
			return
		}
		finishDone = make(chan struct{})
		go func(ch chan struct{}) {
			defer close(ch)
			_ = session.Finish(finishCtx)
		}(finishDone)
	}

	var (
		turnPushErr         error
		betweenTurns        bool
		turnFailed          bool
		turnCommitted       bool
		queuedTimedOut      bool
		pendingUnmarkedErr  error
		deferredCommitErr   error
		mainDone            bool
		mainCommitted       bool
		closingTurnRan      bool
		closingHandoverOnly bool
		closingTurnFailed   bool
		beforeUsage         []program.Usage
		closingTimer        *time.Timer
		closingTimerC       <-chan time.Time
		queuedTimer         *time.Timer
		queuedTimerC        <-chan time.Time
	)
	stopClosingTimer := func() {
		if closingTimer != nil {
			closingTimer.Stop()
			closingTimer = nil
			closingTimerC = nil
		}
	}
	defer stopClosingTimer()
	stopQueuedTimer := func() {
		if queuedTimer != nil {
			queuedTimer.Stop()
			queuedTimer = nil
			queuedTimerC = nil
		}
	}
	defer stopQueuedTimer()
	resetQueuedTimer := func() {
		stopQueuedTimer()
		queuedTimer = time.NewTimer(j.runner.opts.QueuedInputTimeout)
		queuedTimerC = queuedTimer.C
	}

	handleLeakOrFail := func(err error) bool {
		var leakErr *repo.LeakError
		if errors.As(err, &leakErr) {
			if j.leakRepairTurns < 1 {
				if reason, _ := j.stopInfo(); reason == stopNone && j.currentDeadline().Sub(j.runner.now()) >= 30*time.Second {
					sendCtx, sendCancel := context.WithTimeout(j.ctx, 15*time.Second)
					_, sendErr := session.Send(sendCtx, leakRepairPrompt(leakErr.Error()))
					sendCancel()
					if sendErr == nil {
						j.leakRepairTurns++
						betweenTurns = false
						turnCommitted = false
						j.recordStep(StepStatus, "Secret guard repair turn started", leakErr.Error(), j.runner.now(), 0)
						return true
					}
				}
			}
			j.waitForLeak = true
		}
		turnPushErr = err
		startFinish()
		return false
	}

	startClosingOrFinish := func() {
		if j.isReadOnly() {
			startFinish()
			return
		}
		now := j.runner.now()
		elapsed := max(0, now.Sub(startedAt)-j.sleptDuration())
		remaining := j.currentDeadline().Sub(now)
		openQuestion := false
		if j.job.Issue.Key != "" && !j.isReview() {
			qCtx, qCancel := context.WithTimeout(j.ctx, min(5*time.Second, remaining))
			if ok, qErr := j.runner.client.HasOpenQuestion(qCtx, j.job.ID, j.job.Attempt); qErr == nil && ok {
				openQuestion = true
			}
			qCancel()
		}
		if reason, _ := j.stopInfo(); reason != stopNone || closingTurnRan || (!openQuestion && elapsed < j.runner.opts.BrainTurnMinDuration) || remaining < j.runner.opts.BrainTurnMinRemaining {
			startFinish()
			return
		}
		// Report latest token usage before starting the closing turn so job, day, or month limits stop it first.
		flushCtx, flushCancel := context.WithTimeout(j.ctx, min(15*time.Second, remaining))
		flushErr := j.flushOnce(flushCtx)
		flushCancel()
		if flushErr != nil && j.handleAPIError(flushErr) {
			startFinish()
			return
		}
		if reason, _ := j.stopInfo(); reason != stopNone {
			startFinish()
			return
		}
		now = j.runner.now()
		remaining = j.currentDeadline().Sub(now)
		if remaining < j.runner.opts.BrainTurnMinRemaining {
			startFinish()
			return
		}
		beforeUsage = usageSnapshot(session)
		turnTimeout := min(j.runner.opts.BrainTurnTimeout, remaining-30*time.Second)
		sendCtx, sendCancel := context.WithTimeout(j.ctx, min(15*time.Second, turnTimeout))
		closingPrompt := closingTurnPrompt(j.job.Issue.Key)
		closingLabel := "Handover and brain turn"
		if openQuestion {
			closingPrompt = handoverOnlyPrompt(j.job.Issue.Key)
			closingLabel = "Handover turn"
		}
		_, sendErr := session.Send(sendCtx, closingPrompt)
		sendCancel()
		if sendErr != nil {
			closingTurnFailed = true
			j.recordStep(StepStatus, "Closing turn skipped", j.redactor.Scrub(sendErr.Error()), j.runner.now(), 0)
			startFinish()
			return
		}
		j.setClosingTurn(true)
		betweenTurns = false
		closingTurnRan = true
		closingHandoverOnly = openQuestion
		label := j.job.Issue.Key
		if label == "" {
			label = "talk"
		}
		j.recordStep(StepStatus, closingLabel, label, j.runner.now(), 0)
		closingTimer = time.NewTimer(turnTimeout)
		closingTimerC = closingTimer.C
	}

	hasDeferredDefault := func() bool {
		j.stateMu.Lock()
		defer j.stateMu.Unlock()
		return j.deferredDefaultOID != ""
	}

	handleCommitErr := func(err error, isFinal, failed, more bool) bool {
		var pushErr *pushPhaseError
		isPushErr := errors.As(err, &pushErr)
		if isPushErr {
			err = pushErr.err
		}
		var longErr *longSubjectError
		if errors.Is(err, repo.ErrTamperedWorktree) {
			turnPushErr = err
			j.requestStop(stopServer, err.Error())
			return false
		}
		if errors.As(err, &longErr) && isFinal && j.commitSubjectRetries < 1 {
			j.commitSubjectRetries++
			if reason, _ := j.stopInfo(); reason == stopNone && j.currentDeadline().Sub(j.runner.now()) >= 30*time.Second {
				sendCtx, sendCancel := context.WithTimeout(j.ctx, 15*time.Second)
				_, sendErr := session.Send(sendCtx, shortSubjectPrompt(longErr))
				sendCancel()
				if sendErr == nil {
					stopQueuedTimer()
					betweenTurns = false
					j.recordStep(StepStatus, "Requested shorter subject line", longErr.Error(), j.runner.now(), 0)
					return true
				}
			}
			if retryErr := j.commitAndMaybePush(isFinal); retryErr != nil {
				turnPushErr = retryErr
			} else {
				turnCommitted = isFinal
			}
			return false
		}
		if isUnmarkedOnlyConflict(err) && !failed {
			pendingUnmarkedErr = err
			return false
		}
		if errors.Is(err, repo.ErrConflicts) {
			if isFinal && j.conflictTurns < maxConflictTurns && j.sendConflictTurn(session, err) {
				stopQueuedTimer()
				betweenTurns = false
				return true
			}
			turnPushErr = err
			return false
		}
		if isFinal {
			return handleLeakOrFail(err)
		}
		if !failed && !more && turnPushErr == nil && !isPushErr {
			deferredCommitErr = err
		}
		return false
	}

	// advanceSession is the single place that decides whether the session waits,
	// runs a pending target sync, sends the next prompt, starts the closing turn, or ends.
	//
	// States checked in order:
	//  1. Finishing or closing turn: wait (closing turn ends on !ev.More).
	//  2. Terminal failure (turnFailed or turnPushErr != nil): end immediately.
	//  3. Working or next turn announced (!betweenTurns): wait (running a non-final
	//     target sync only right after a non-failed Turn event with ev.More and no open conflict).
	//  4. Unread inbox (hasInbox): deliverPendingInputs; if sentNow wait as working, if
	//     only queued (now=false) stay between turns with the queued-input timer running
	//     (keeping any already running timer), else re-check.
	//  5. Queued input wait expired (queuedTimedOut): run the final commit and push (skipping
	//     closing turn and leaving unread texts undelivered) and end.
	//  6. Queued prompt awaiting InputRead (hasQueuedInputs): run any non-final target sync
	//     when no conflict is open and no commit error is deferred (starting the queued-input timer if a conflict prompt was
	//     sent with now=false), else wait up to QueuedInputTimeout without any program event.
	//  7. Unmarked conflict awaiting its one question (pendingUnmarkedErr != nil): ask or end.
	//  8. Deferred commit error with a waiting target sync: repair secret or end.
	//  9. Pending target sync (hasPendingTargetSync): sync with isFinal=true; end on error,
	//     wait if a conflict prompt was sent (with queued-input timer if queued), mark
	//     turnCommitted once finished with nothing deferred, else re-check (catches a sync
	//     requested meanwhile).
	// 10. Idle between turns with nothing sent and nothing left to wake the job: run final
	//     commit and push if not yet committed as final (or synced as final), then close or end.
	advanceSession := func(allowBusySync bool) {
		for {
			if j.isFinishing() || j.isClosingTurn() {
				stopQueuedTimer()
				return
			}
			if turnFailed || turnPushErr != nil {
				stopQueuedTimer()
				startFinish()
				return
			}
			if !betweenTurns {
				stopQueuedTimer()
				if allowBusySync && j.job.Repo != nil && !j.isReadOnly() && j.hasPendingTargetSync() && pendingUnmarkedErr == nil {
					if _, open := j.runner.worktreeConflicts(j.worktreeKey()); len(open) == 0 {
						didContinue, _, syncErr := j.syncTargetBetweenTurns(session, false)
						if syncErr != nil {
							turnPushErr = syncErr
							startFinish()
							return
						}
						if didContinue {
							turnCommitted = false
						}
					}
				}
				return
			}
			if j.hasInbox() {
				sentNow, sentQueued := j.deliverPendingInputs(session)
				if sentNow {
					stopQueuedTimer()
					queuedTimedOut = false
					betweenTurns = false
					turnCommitted = false
					pendingUnmarkedErr = nil
					deferredCommitErr = nil
					return
				}
				if sentQueued {
					queuedTimedOut = false
					turnCommitted = false
					pendingUnmarkedErr = nil
					deferredCommitErr = nil
					if queuedTimer == nil {
						resetQueuedTimer()
					}
					return
				}
				continue
			}
			if queuedTimedOut {
				stopQueuedTimer()
				queuedTimedOut = false
				j.recordStep(StepStatus, "Queued input not read; finishing", "", j.runner.now(), 0)
				if j.isReadOnly() {
					j.resetReviewWorktree()
					mainCommitted = true
				} else {
					j.commitSubjectRetries = 1
					if err := j.commitAndMaybePush(true); err != nil {
						if errors.Is(err, repo.ErrTamperedWorktree) {
							j.requestStop(stopServer, err.Error())
						}
						var leakErr *repo.LeakError
						if errors.As(err, &leakErr) {
							j.waitForLeak = true
						}
						turnPushErr = err
						startFinish()
						return
					}
					mainCommitted = true
				}
				mainDone = true
				betweenTurns = false
				startFinish()
				return
			}
			if j.hasQueuedInputs() {
				if j.job.Repo != nil && !j.isReadOnly() && j.hasPendingTargetSync() && pendingUnmarkedErr == nil && deferredCommitErr == nil {
					if _, open := j.runner.worktreeConflicts(j.worktreeKey()); len(open) == 0 {
						stopQueuedTimer()
						didContinue, sentNow, syncErr := j.syncTargetBetweenTurns(session, false)
						if syncErr != nil {
							turnPushErr = syncErr
							startFinish()
							return
						}
						if didContinue {
							turnCommitted = false
							if !sentNow && j.hasQueuedInputs() {
								if queuedTimer == nil {
									resetQueuedTimer()
								}
								return
							}
							betweenTurns = false
							return
						}
						continue
					}
				}
				if queuedTimer == nil {
					resetQueuedTimer()
				}
				return
			}
			stopQueuedTimer()
			if pendingUnmarkedErr != nil {
				err := pendingUnmarkedErr
				pendingUnmarkedErr = nil
				if j.sendConflictTurn(session, err) {
					betweenTurns = false
					turnCommitted = false
					return
				}
				turnPushErr = err
				startFinish()
				return
			}
			if deferredCommitErr != nil && j.job.Repo != nil && !j.isReadOnly() && j.hasPendingTargetSync() {
				err := deferredCommitErr
				deferredCommitErr = nil
				handleLeakOrFail(err)
				return
			}
			if j.job.Repo != nil && !j.isReadOnly() && j.hasPendingTargetSync() {
				if _, open := j.runner.worktreeConflicts(j.worktreeKey()); len(open) > 0 {
					turnPushErr = fmt.Errorf("%w: %s", repo.ErrConflicts, strings.Join(open, ", "))
					startFinish()
					return
				}
				didContinue, sentNow, syncErr := j.syncTargetBetweenTurns(session, true)
				if syncErr != nil {
					if errors.Is(syncErr, repo.ErrConflicts) && j.conflictTurns < maxConflictTurns && j.sendConflictTurn(session, syncErr) {
						stopQueuedTimer()
						betweenTurns = false
						turnCommitted = false
						return
					}
					turnPushErr = syncErr
					startFinish()
					return
				}
				if didContinue {
					turnCommitted = false
					if !sentNow && j.hasQueuedInputs() {
						if queuedTimer == nil {
							resetQueuedTimer()
						}
						return
					}
					betweenTurns = false
					return
				}
				if !j.hasPendingTargetSync() && deferredCommitErr == nil && !hasDeferredDefault() {
					turnCommitted = true
				}
				continue
			}
			if j.job.Repo != nil && !j.isReadOnly() && !turnCommitted {
				if err := j.commitAndMaybePush(true); err != nil {
					if handleCommitErr(err, true, false, false) {
						return
					}
					continue
				}
				turnCommitted = true
			}
			mainCommitted = turnCommitted
			mainDone = true
			betweenTurns = false
			startClosingOrFinish()
			return
		}
	}

	events := session.Events()
	for events != nil {
		select {
		case ev, ok := <-events:
			if !ok {
				stopQueuedTimer()
				j.emitTextChunks(j.textBuf.FlushAll())
				events = nil
				continue
			}
			j.setSession(session.ID())
			j.handleEvent(ev)
			if ev.Kind == program.InputRead || ((ev.Kind == program.Text || ev.Kind == program.Tool) && !j.isFinishing() && !j.isClosingTurn()) {
				stopQueuedTimer()
				queuedTimedOut = false
				betweenTurns = false
				turnCommitted = false
				pendingUnmarkedErr = nil
				deferredCommitErr = nil
				continue
			}
			if ev.Kind == program.Notice && ev.Failed && ev.Title == "MCP server kura failed to connect" {
				stopQueuedTimer()
				j.requestStop(stopKuraMCP, program.KuraMCPUnreachableDetail)
				continue
			}
			if ev.Kind == program.Turn {
				stopQueuedTimer()
				queuedTimedOut = false
				if j.isClosingTurn() {
					stopClosingTimer()
					if ev.Failed {
						closingTurnFailed = true
						j.recordStep(StepStatus, "Closing turn failed; continuing", "", j.runner.now(), 0)
					}
					if !ev.More {
						startFinish()
					}
					continue
				}
				pendingUnmarkedErr = nil
				deferredCommitErr = nil
				turnCommitted = false
				betweenTurns = !ev.More
				turnFailed = !ev.More && ev.Failed
				isFinalMain := !ev.More && !ev.Failed && turnPushErr == nil && !j.hasInbox() && !j.hasQueuedInputs() && !j.hasPendingTargetSync()
				if j.isReadOnly() {
					j.resetReviewWorktree()
					turnCommitted = true
					advanceSession(false)
					continue
				}
				if !ev.Failed && !ev.More && turnPushErr == nil {
					if secondParent, _ := j.runner.worktreeConflicts(j.worktreeKey()); secondParent != "" {
						j.promoteConflictAsked(secondParent)
					}
				}
				if err := j.commitAndMaybePush(isFinalMain); err != nil {
					if handleCommitErr(err, isFinalMain, ev.Failed, ev.More) {
						continue
					}
					// ErrRemoteMoved and transient push failures during intermediate turns do not stop it.
				} else {
					turnCommitted = isFinalMain
				}
				advanceSession(!ev.Failed)
				continue
			}
			if queuedTimer != nil {
				resetQueuedTimer()
			}
		case <-queuedTimerC:
			queuedTimer = nil
			queuedTimerC = nil
			if !j.isFinishing() && !j.isClosingTurn() && betweenTurns && j.hasQueuedInputs() {
				queuedTimedOut = true
				advanceSession(false)
			}
		case <-j.moveCh:
			stopQueuedTimer()
			if !j.isFinishing() && !j.isClosingTurn() && !j.isReview() && j.job.Issue.Key != "" {
				moveTimeout := min(moveHandoverTimeout, j.runner.opts.BrainTurnTimeout)
				sendCtx, sendCancel := context.WithTimeout(j.ctx, min(15*time.Second, moveTimeout))
				_, sendErr := session.Send(sendCtx, handoverMovePrompt(j.job.Issue.Key))
				sendCancel()
				if sendErr == nil {
					j.setClosingTurn(true)
					betweenTurns = false
					closingTurnRan = true
					closingHandoverOnly = true
					j.recordStep(StepStatus, "Handover turn before move", j.job.Issue.Key, j.runner.now(), 0)
					closingTimer = time.NewTimer(moveTimeout)
					closingTimerC = closingTimer.C
					continue
				}
			}
			session.Stop(j.runner.opts.StopGrace)
			startFinish()
		case <-closingTimerC:
			stopQueuedTimer()
			closingTimerC = nil
			closingTurnFailed = true
			j.recordStep(StepStatus, "Closing turn timed out; continuing", "", j.runner.now(), 0)
			session.Stop(j.runner.opts.StopGrace)
			startFinish()
		case <-j.textBuf.TimerC():
			j.emitTextChunks(j.textBuf.FlushTimer())
		case <-j.inboxCh:
			if !j.isFinishing() && !j.isClosingTurn() {
				if betweenTurns {
					advanceSession(false)
				} else {
					j.deliverPendingInputs(session)
				}
			}
		case <-j.ctx.Done():
			stopQueuedTimer()
			for ev := range events {
				j.setSession(session.ID())
				j.handleEvent(ev)
			}
			j.emitTextChunks(j.textBuf.FlushAll())
			events = nil
		}
	}

	stopClosingTimer()
	j.emitTextChunks(j.textBuf.FlushAll())
	res := session.Wait()
	j.sessionMu.Lock()
	j.session = nil
	j.sessionMu.Unlock()
	j.setSession(session.ID())
	cancelFinish()
	if finishDone != nil {
		<-finishDone
	}
	close(watchStop)
	cancelProg()
	<-stopWatchDone

	var brainTurn *BrainTurnUsage
	if closingTurnRan && !closingHandoverOnly {
		delta := usageDelta(beforeUsage, res.Usage)
		brainTurn = &BrainTurnUsage{
			Ran:        true,
			Input:      delta.Input,
			CacheWrite: delta.CacheWrite,
			CacheRead:  delta.CacheRead,
			Output:     delta.Output,
		}
	}

	reason, detail := j.stopInfo()
	if closingTurnRan && mainCommitted && j.job.Repo != nil && reason != stopReplaced {
		j.resetAfterClosingTurn()
	}
	if reason == stopShutdown || reason == stopReplaced {
		if reason == stopShutdown && !mainCommitted && !closingTurnRan {
			if j.isReadOnly() {
				j.resetReviewWorktree()
			} else {
				j.commitLocalOnStop()
			}
		}
		req := EndRequest{Attempt: j.job.Attempt, Outcome: OutcomeStopped, Detail: detail, Usage: mergeUsage(*prevUsage, res.Usage), BrainTurn: brainTurn}
		j.fillEndCodeStats(&req, false)
		return req, true, false
	}
	if reason == stopOldAttempt {
		return EndRequest{Attempt: j.job.Attempt, Outcome: OutcomeStopped, Detail: detail, Usage: mergeUsage(*prevUsage, res.Usage), BrainTurn: brainTurn}, false, false
	}
	if reason == stopKuraMCP {
		return EndRequest{Attempt: j.job.Attempt, Outcome: OutcomeFailed, Detail: program.KuraMCPUnreachableDetail, Usage: mergeUsage(*prevUsage, res.Usage), BrainTurn: brainTurn}, false, false
	}
	if reason == stopTimeout {
		if !mainCommitted && !closingTurnRan {
			if j.isReadOnly() {
				j.resetReviewWorktree()
			} else {
				j.commitLocalOnStop()
			}
		}
		req := EndRequest{Attempt: j.job.Attempt, Outcome: OutcomeTime, Detail: "time limit reached", Usage: mergeUsage(*prevUsage, res.Usage), BrainTurn: brainTurn}
		j.fillEndCodeStats(&req, true)
		return req, false, false
	}
	if reason == stopMove {
		if j.job.Repo != nil && !mainCommitted {
			if j.isReadOnly() {
				j.resetReviewWorktree()
			} else if err := j.commitAndMaybePush(true); err != nil {
				j.recordStep(StepError, "Push before move failed", j.redactor.Scrub(err.Error()), j.runner.now(), 0)
			}
		}
		req := EndRequest{Attempt: j.job.Attempt, Outcome: OutcomeStopped, Detail: "Moved to another runner", Usage: mergeUsage(*prevUsage, res.Usage), BrainTurn: brainTurn}
		if j.job.Repo != nil && !j.isReadOnly() {
			j.stateMu.Lock()
			req.PushedHeadSHA = j.state.PushedHeadSHA
			j.stateMu.Unlock()
		}
		return req, false, false
	}
	if reason == stopServer {
		if turnPushErr != nil && errors.Is(turnPushErr, repo.ErrTamperedWorktree) {
			return EndRequest{Attempt: j.job.Attempt, Outcome: OutcomeFailed, Detail: turnPushErr.Error(), Usage: mergeUsage(*prevUsage, res.Usage), BrainTurn: brainTurn}, false, false
		}
		if !mainCommitted && !closingTurnRan {
			if j.isReadOnly() {
				j.resetReviewWorktree()
			} else {
				j.commitLocalOnStop()
			}
		}
		if detail == "" {
			detail = "stopped"
		}
		req := EndRequest{Attempt: j.job.Attempt, Outcome: OutcomeStopped, Detail: detail, Usage: mergeUsage(*prevUsage, res.Usage), BrainTurn: brainTurn}
		j.fillEndCodeStats(&req, true)
		return req, false, false
	}

	if res.SessionFull && !*sessionFullRetried && j.currentDeadline().Sub(j.runner.now()) >= time.Minute {
		*sessionFullRetried = true
		j.clearConflictPending("")
		*prevUsage = mergeUsage(*prevUsage, res.Usage)
		lastNote := truncateUTF8(j.redactor.Scrub(j.textBuf.LastAnswer()), 2000)
		j.stateMu.Lock()
		j.state.Session = ""
		j.state.SessionSynced = ""
		j.finishing = false
		j.closingTurn = false
		j.lastPermissionRefusal = ""
		j.lastRefusalFromNotice = false
		j.toolSeq = 0
		j.refusalSeq = 0
		j.toolStartSeq = nil
		j.stateMu.Unlock()
		j.textBuf.SetClosingTurn(false)
		_ = j.saveState()
		nextPrompt := "The previous session filled its context window and was replaced by a fresh session. Continue from the handover and current branch state."
		if lastNote != "" {
			nextPrompt += "\n\nLast message before rotation (summary):\n" + lastNote
		}
		nextPrompt += "\n\n" + j.job.Prompt
		if _, conflicts := j.runner.worktreeConflicts(j.worktreeKey()); len(conflicts) > 0 {
			branch, defaultBranch := j.conflictBranchFallback(j.worktreeKey())
			nextPrompt = conflictPromptPrefix(conflicts, branch, defaultBranch) + nextPrompt
		}
		if shellNotice != "" {
			nextPrompt = shellNotice + nextPrompt
		}
		specPtr.Resume = ""
		specPtr.Prompt = nextPrompt
		j.recordStep(StepStatus, "Session full; starting fresh session", j.redactor.Scrub(res.Detail), j.runner.now(), 0)
		return EndRequest{}, false, true
	}

	// Unread queued inputs stay unacknowledged so the server hands them to the next job.
	// Final commit + push + PR check (skipped if already committed before the closing turn).
	// When a push was already rejected and ended the session, still commit any files
	// written after the refusal without retrying the push.
	if j.job.Repo != nil && !mainCommitted && !closingTurnRan {
		var rejectedPush *repo.PushRejectedError
		if j.isReadOnly() {
			j.resetReviewWorktree()
		} else if errors.As(turnPushErr, &rejectedPush) {
			j.commitLocalOnStop()
		} else if err := j.commitAndMaybePush(true); err != nil {
			if reason, detail := j.stopInfo(); reason != stopNone {
				return j.stoppedEndWithUsage(reason, detail, mergeUsage(*prevUsage, res.Usage)), reason == stopShutdown || reason == stopReplaced, false
			}
			var leakErr *repo.LeakError
			if errors.As(err, &leakErr) {
				j.waitForLeak = true
			}
			turnPushErr = err
		}
	}

	outcome := mapOutcome(res.Outcome)
	endDetail := res.Detail
	var until *int64
	if !res.Until.IsZero() {
		ms := res.Until.UnixMilli()
		until = &ms
	}
	waitCause := ""
	if mainDone && turnPushErr == nil && closingTurnRan && (closingTurnFailed || outcome != OutcomeDone) {
		if outcome != OutcomeDone {
			j.recordStep(StepStatus, "Closing turn ended with "+outcome+"; job kept as done", j.redactor.Scrub(endDetail), j.runner.now(), 0)
		}
		outcome = OutcomeDone
		endDetail = ""
		until = nil
	} else if turnPushErr != nil && outcome == OutcomeDone {
		if j.waitForLeak {
			outcome = OutcomeWaiting
			waitCause = "leak"
		} else {
			outcome = OutcomeFailed
		}
		var pushErr *repo.PushRejectedError
		if errors.As(turnPushErr, &pushErr) {
			endDetail = j.redactor.Scrub(pushRejectedMessage(pushErr, j.mergedDefaultOnReject))
		} else {
			endDetail = turnPushErr.Error()
		}
	}
	if outcome == OutcomeDone && endDetail == "" && j.job.Issue.Key != "" && !j.madeCodeChangesInJob() {
		if refusal := j.takePermissionRefusal(); refusal != "" {
			endDetail = refusal
		}
	}
	if outcome == OutcomeDone && j.job.Repo != nil && !j.isReadOnly() && endDetail == "" {
		if kept := j.keptConflictDetail(); kept != "" {
			endDetail = kept
		} else if j.doneWithoutCodeChanges() {
			endDetail = emptyDoneDetail
		}
	}
	var lastMessages string
	if outcome == OutcomeLimit || outcome == OutcomeSignedOut {
		lastMessages = j.textBuf.RecentMessages()
		if lastMessages == "" {
			j.stateMu.Lock()
			lastMessages = j.state.LastAgentText
			j.stateMu.Unlock()
		}
		lastMessages = tailUTF8(j.redactor.Scrub(lastMessages), maxLastMessagesBytes)
	}
	req := EndRequest{
		Attempt:      j.job.Attempt,
		Outcome:      outcome,
		Detail:       endDetail,
		WaitCause:    waitCause,
		Until:        until,
		LastMessages: lastMessages,
		Usage:        mergeUsage(*prevUsage, res.Usage),
		SessionFull:  res.SessionFull,
		BrainTurn:    brainTurn,
	}
	j.fillEndCodeStats(&req, false)
	return req, false, false
}

func (j *runningJob) fillEndCodeStats(req *EndRequest, refreshDefault bool) {
	if j.job.Repo == nil || j.isReadOnly() {
		return
	}
	j.stateMu.Lock()
	commits := j.agentCommitCountLocked()
	baseOID := j.state.BaseOID
	lastPushedOID := j.state.LastPushedOID
	remoteOID := j.state.RemoteOID
	if remoteOID == "" {
		remoteOID = lastPushedOID
	}
	pushedOID := j.state.PushedHeadSHA
	j.stateMu.Unlock()
	if commits > 0 {
		req.CommitsCount = &commits
	}
	if lastPushedOID != "" {
		req.HeadSHA = lastPushedOID
	}
	if pushedOID != "" {
		req.PushedHeadSHA = pushedOID
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	if stats, err := j.runner.repo.DiffStatsFor(ctx, j.job.Repo.Name, j.job.Issue.ID, j.job.Issue.Key, j.job.Repo.Branch, j.job.Repo.DefaultBranch, baseOID, j.job.Issue.FormerKeys); err == nil {
		if stats.FilesChanged > 0 || commits > 0 {
			req.FilesChanged = &stats.FilesChanged
			req.LinesAdded = &stats.LinesAdded
			req.LinesRemoved = &stats.LinesRemoved
		}
	}
	unpushed, _, uErr := j.runner.repo.CheckUnpushedFor(ctx, j.job.Repo.Name, j.job.Issue.ID, j.job.Issue.Key, j.worktreeKey(), j.job.Repo.Branch, j.job.Repo.DefaultBranch, baseOID, remoteOID, j.job.Issue.FormerKeys)
	var unpushedCount int64
	if uErr == nil && unpushed {
		unpushedCount = int64(max(0, j.runner.repo.CountUnpushedCommitsFor(ctx, j.job.Repo.Name, j.job.Issue.ID, j.job.Issue.Key, j.job.Repo.Branch, j.job.Repo.DefaultBranch, baseOID, remoteOID, j.job.Issue.FormerKeys)))
	}
	cancel()
	if unpushedCount > 0 {
		req.UnpushedCommits = &unpushedCount
		j.stateMu.Lock()
		branchGone := j.branchGone
		mergedBranch := j.mergedBranch
		j.stateMu.Unlock()
		if !branchGone && !mergedBranch && refreshDefault {
			j.fetchDefaultAfterMerge()
		}
		diffCtx, diffCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer diffCancel()
		files, more, diffErr := j.runner.repo.DiffAgainstDefaultFor(diffCtx, j.job.Repo.Name, j.job.Issue.ID, j.job.Issue.Key, j.job.Repo.Branch, j.job.Repo.DefaultBranch, baseOID, remoteOID, j.job.Issue.FormerKeys)
		if diffErr != nil {
			j.runner.log.Warn("comparing unpushed commits against default branch failed", "job", j.job.ID, "err", j.redactor.Scrub(diffErr.Error()))
		} else if len(files) > 0 {
			req.UnpushedFiles = files
			req.UnpushedFilesMore = more
			if branchGone || mergedBranch {
				req.UnpushedAfterMerge = true
			}
		}
	}
}

func (j *runningJob) commitLocalOnStop() {
	if j.job.Repo == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	secondParent, conflicts := j.runner.worktreeConflicts(j.worktreeKey())

	workDirs, runnerDirs := j.pathDirs()
	public := !j.job.Repo.isPrivate()
	msg := repo.FormatCommitMessageFor(j.textBuf.TakeTurnText(), j.job.Issue.Key, j.job.Issue.Title, j.job.Issue.FormerKeys, public, workDirs, runnerDirs)
	authorName := j.job.Agent.GitName
	if authorName == "" {
		authorName = j.job.Agent.Name
	}
	com, err := j.runner.repo.CommitTurn(ctx, repo.CommitRequest{
		RepoName:          j.job.Repo.Name,
		RepoID:            repo.RepoIdentity(j.job.Repo.GitHubID, j.job.Repo.Name),
		DefaultBranch:     j.job.Repo.DefaultBranch,
		Branch:            j.job.Repo.Branch,
		IssueID:           j.job.Issue.ID,
		IssueKey:          j.job.Issue.Key,
		WorktreeKey:       j.worktreeKey(),
		FormerKeys:        j.job.Issue.FormerKeys,
		Message:           msg,
		Coauthor:          j.commitCoauthor(),
		AuthorName:        authorName,
		AuthorEmail:       j.job.Agent.GitEmail,
		MergeSecondParent: secondParent,
		ConflictFiles:     conflicts,
		ConflictState:     j.runner.worktreeConflictState(j.worktreeKey()),
		ConflictRenames:   j.runner.worktreeConflictRenames(j.worktreeKey()),
		LeakAllow:         j.job.Project.LeakAllow,
		Public:            public,
	})
	if err != nil {
		var leakErr *repo.LeakError
		if errors.As(err, &leakErr) {
			j.runner.log.Warn("local commit on stop blocked by secret guard", "job", j.job.ID, "err", leakErr.Error())
		} else if !errors.Is(err, repo.ErrConflicts) {
			j.runner.log.Warn("local commit on stop failed", "job", j.job.ID, "err", j.redactor.Scrub(err.Error()))
		}
		return
	}
	if com.Committed {
		j.stateMu.Lock()
		j.madeCommit = true
		j.madeAgentCommit = true
		j.state.AgentCommitMade = true
		j.recordCreatedCommitLocked(com.HeadOID)
		baseOID, remoteOID := j.state.BaseOID, j.state.RemoteOID
		j.stateMu.Unlock()
		if !j.isReadOnly() {
			j.runner.recordWorktreeCreatedCommit(j.worktreeKey(), j.job, baseOID, remoteOID, com.HeadOID)
		}
		j.runner.clearWorktreeConflicts(j.worktreeKey())
		j.clearConflictAsked(secondParent)
		j.recordStep(StepStatus, "Committed "+shortOID(com.HeadOID), msg, j.runner.now(), 0)
	}
}

func (j *runningJob) isReview() bool {
	return j.job.Reason == "review"
}

func (j *runningJob) isReadOnly() bool {
	return j.isReview() || j.job.Project.ReadOnly
}

func (j *runningJob) worktreeKey() string {
	if j.wtKey != "" {
		return j.wtKey
	}
	return j.runner.resolveWorktreeKey(j.job, j.isReadOnly())
}

func (j *runningJob) resetReviewWorktree() {
	if j.job.Repo == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	res, err := j.runner.repo.ResetWorktree(ctx, repo.ResetRequest{
		RepoName:      j.job.Repo.Name,
		RepoID:        repo.RepoIdentity(j.job.Repo.GitHubID, j.job.Repo.Name),
		DefaultBranch: j.job.Repo.DefaultBranch,
		Branch:        j.job.Repo.Branch,
		IssueID:       j.job.Issue.ID,
		IssueKey:      j.job.Issue.Key,
		WorktreeKey:   j.worktreeKey(),
		FormerKeys:    j.job.Issue.FormerKeys,
	})
	if err != nil {
		j.runner.log.Warn("reset review worktree failed", "job", j.job.ID, "err", j.redactor.Scrub(err.Error()))
		j.recordStep(StepError, "Review changed files; reset failed", j.redactor.Scrub(err.Error()), j.runner.now(), 0)
		return
	}
	if res.Changed {
		summary := strings.Join(res.Files, ", ")
		if len(res.Files) > 20 {
			summary = fmt.Sprintf("%s (+%d more)", strings.Join(res.Files[:20], ", "), len(res.Files)-20)
		}
		j.recordStep(StepStatus, "Discarded review edits", j.redactor.Scrub(summary), j.runner.now(), 0)
	}
}

func (j *runningJob) resetAfterClosingTurn() {
	if j.job.Repo == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	res, err := j.runner.repo.ResetWorktree(ctx, repo.ResetRequest{
		RepoName:      j.job.Repo.Name,
		RepoID:        repo.RepoIdentity(j.job.Repo.GitHubID, j.job.Repo.Name),
		DefaultBranch: j.job.Repo.DefaultBranch,
		Branch:        j.job.Repo.Branch,
		IssueID:       j.job.Issue.ID,
		IssueKey:      j.job.Issue.Key,
		WorktreeKey:   j.worktreeKey(),
		FormerKeys:    j.job.Issue.FormerKeys,
	})
	if err != nil {
		j.runner.log.Warn("reset after closing turn failed", "job", j.job.ID, "err", j.redactor.Scrub(err.Error()))
		j.recordStep(StepError, "Closing turn changed files; reset failed", j.redactor.Scrub(err.Error()), j.runner.now(), 0)
		return
	}
	if res.Changed {
		summary := strings.Join(res.Files, ", ")
		if len(res.Files) > 20 {
			summary = fmt.Sprintf("%s (+%d more)", strings.Join(res.Files[:20], ", "), len(res.Files)-20)
		}
		j.recordStep(StepStatus, "Reset closing turn changes", j.redactor.Scrub(summary), j.runner.now(), 0)
	}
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
	req := EndRequest{Attempt: j.job.Attempt, Outcome: outcome, Detail: detail, Usage: usage}
	if j.job.Repo != nil && !j.isReadOnly() {
		j.stateMu.Lock()
		req.PushedHeadSHA = j.state.PushedHeadSHA
		j.stateMu.Unlock()
	}
	return req
}

func (j *runningJob) handleEvent(ev program.Event) {
	switch ev.Kind {
	case program.Text:
		j.emitTextChunks(j.textBuf.Add(ev.Title, ev.Body, ev.At, ev.Part))
		return
	case program.InputRead:
		j.handleInputRead(ev.Body)
		return
	}

	// Non-text event closes any open streaming text message before recording this step.
	j.emitTextChunks(j.textBuf.FlushAll())
	j.captureWorkMessages()

	switch ev.Kind {
	case program.Tool:
		j.textBuf.MarkTool()
		j.recordToolStart(ev.Ref)
		j.recordStep(StepTool, ev.Title, ev.Body, ev.At, 0)
	case program.ToolResult:
		kind := StepResult
		if ev.Failed {
			kind = StepError
			if program.IsPermissionRefusal(ev.Body) {
				j.finishToolStart(ev.Ref)
				j.recordPermissionRefusal(ev)
			} else {
				j.clearPermissionRefusal(ev.Ref)
			}
		} else {
			j.clearPermissionRefusal(ev.Ref)
		}
		j.recordStep(kind, ev.Title, ev.Body, ev.At, ev.Took.Milliseconds())
	case program.Notice:
		if ev.Failed && ev.Title == program.PermissionRefusedTitle {
			j.recordPermissionRefusal(ev)
		}
		j.recordStep(StepStatus, ev.Title, ev.Body, ev.At, 0)
	case program.Problem:
		j.recordStep(StepError, ev.Title, ev.Body, ev.At, 0)
	case program.Turn:
		if ev.Failed {
			j.recordStep(StepError, ev.Title, ev.Body, ev.At, ev.Took.Milliseconds())
		} else {
			j.wakeSync()
		}
	}
}

// deliverPendingInputs sends queued non-sync inputs to the session and moves
// branch-sync notices to pendingSyncInputs. sentNow reports whether any input
// was delivered immediately (now=true), and sentQueued whether any input was
// queued for later reading (now=false).
func (j *runningJob) deliverPendingInputs(session program.Session) (sentNow, sentQueued bool) {
	items := j.drainInbox()
	defer j.letGo(items)
	for _, item := range items {
		if j.isFinishing() {
			return sentNow, sentQueued
		}
		j.stateMu.Lock()
		already := slices.Contains(j.state.DeliveredInputs, item.ID) || slices.Contains(j.state.SentInputs, item.ID)
		j.stateMu.Unlock()
		if already {
			continue
		}
		if (item.Kind == "conflict" || item.Kind == "default_moved") && j.job.Repo != nil && !j.isReadOnly() {
			j.stateMu.Lock()
			dup := false
			for _, ex := range j.pendingSyncInputs {
				if ex.ID == item.ID {
					dup = true
					break
				}
			}
			if !dup {
				j.pendingSyncInputs = append(j.pendingSyncInputs, item)
			}
			j.pendingSyncNeeded = true
			j.stateMu.Unlock()
			j.recordStep(StepMessage, item.Kind, item.Text, j.runner.now(), 0)
			continue
		}
		now, err := session.Send(j.ctx, item.Text)
		if err != nil {
			j.runner.log.Warn("failed to deliver input to program", "job", j.job.ID, "input", item.ID)
			return sentNow, sentQueued
		}
		j.markInputSent(item.ID)
		if now {
			sentNow = true
			j.markInputDelivered(item.ID)
		} else {
			sentQueued = true
			j.stateMu.Lock()
			j.queuedInputs = append(j.queuedInputs, queuedInput{
				ids:  []string{item.ID},
				text: item.Text,
			})
			j.stateMu.Unlock()
		}
		j.recordStep(StepMessage, item.Kind, item.Text, j.runner.now(), 0)
	}
	return sentNow, sentQueued
}

func (j *runningJob) prepareRepo() (string, error) {
	wtKey := j.worktreeKey()
	repoID := repo.RepoIdentity(j.job.Repo.GitHubID, j.job.Repo.Name)
	readTok, err := j.getGitTokenWithRetry("read")
	if err != nil {
		if j.ctx.Err() != nil || errors.Is(err, ErrReplaced) || errors.Is(err, ErrStopped) {
			return "", err
		}
		if j.job.Repo.ReviewHeadSHA == "" {
			if wt, reopenErr := j.runner.repo.ReopenExistingFor(j.ctx, j.job.Repo.Name, repoID, j.job.Issue.ID, j.job.Issue.Key, wtKey, j.job.Repo.Branch, j.job.Repo.DefaultBranch, j.job.Issue.FormerKeys); reopenErr == nil {
				return wt, nil
			}
		}
		return "", err
	}
	j.redactor.Add(readTok)

	res, err := j.runner.repo.Prepare(j.ctx, repo.PrepareRequest{
		RepoName:        j.job.Repo.Name,
		RepoID:          repoID,
		CloneURL:        j.job.Repo.CloneURL,
		DefaultBranch:   j.job.Repo.DefaultBranch,
		BaseBranch:      j.job.Repo.BaseBranch,
		Branch:          j.job.Repo.Branch,
		ReviewBranch:    j.job.Repo.ReviewBranch,
		ReviewPRNumber:  j.job.Repo.ReviewPRNumber,
		ReviewHeadSHA:   j.job.Repo.ReviewHeadSHA,
		IssueID:         j.job.Issue.ID,
		IssueKey:        j.job.Issue.Key,
		WorktreeKey:     wtKey,
		FormerKeys:      j.job.Issue.FormerKeys,
		ReadOnly:        j.isReadOnly(),
		ReadToken:       readTok,
		ExpectNewBranch: j.job.Repo.ExpectNewBranch,
	})
	if err != nil {
		if errors.Is(err, repo.ErrBranchDisappeared) {
			j.recordStep(StepStatus, "Remote branch gone", "Remote branch "+j.job.Repo.Branch+" disappeared before fetch; skipping read-only job.", j.runner.now(), 0)
			return "", err
		}
		// Only fall back to ReopenExisting when the remote itself is unreachable and no exact review commit is required.
		if j.job.Repo.ReviewHeadSHA == "" && errors.Is(err, repo.ErrRemoteUnreachable) && j.ctx.Err() == nil {
			if wt, reopenErr := j.runner.repo.ReopenExistingFor(j.ctx, j.job.Repo.Name, repoID, j.job.Issue.ID, j.job.Issue.Key, wtKey, j.job.Repo.Branch, j.job.Repo.DefaultBranch, j.job.Issue.FormerKeys); reopenErr == nil {
				j.recordStep(StepStatus, "Using existing worktree", "Could not refresh remote; continuing locally", j.runner.now(), 0)
				return wt, nil
			}
		}
		return "", err
	}

	if res.Displaced != nil {
		j.runner.recordDisplacedWorktree(wtKey, res.Displaced, j.job.Issue.Key)
		j.runner.builds.removeWorkCopy(j.ctx, wtKey)
		j.recordStep(StepStatus, "Previous worktree moved aside", res.Displaced.Reason, j.runner.now(), 0)
	} else if res.Replaced {
		j.stateMu.Lock()
		keepSession := j.state.Session
		j.stateMu.Unlock()
		j.runner.dropWorktreeRecordExcept(wtKey, keepSession)
		j.runner.builds.removeWorkCopy(j.ctx, wtKey)
	}

	j.stateMu.Lock()
	if j.state.BaseOID == "" || !res.Reused || res.Replaced {
		j.state.BaseOID = res.BaseOID
	}
	if res.Replaced || (!res.Reused && res.RemoteOID != "") {
		j.state.RemoteOID = res.RemoteOID
		if res.Replaced {
			j.state.LastPushedOID = ""
			j.state.PushedHeadSHA = ""
		}
	}
	j.stateMu.Unlock()

	// When the job branch disappeared between ls-remote and fetch, check once
	// whether its pull request was already merged before starting the program.
	if res.RemoteBranchDisappeared && !j.isReadOnly() && j.job.Project.Rights != RightsLocal {
		tok, tokErr := j.getGitTokenWithRetry("push")
		if errors.Is(tokErr, ErrBranchMerged) {
			j.stateMu.Lock()
			j.mergedBranch = true
			j.stateMu.Unlock()
			j.recordStep(StepStatus, "Pull request already merged", "The pull request for "+j.job.Repo.Branch+" was already merged; skipping job start.", j.runner.now(), 0)
			return "", ErrBranchMerged
		}
		if j.ctx.Err() != nil || errors.Is(tokErr, ErrReplaced) || errors.Is(tokErr, ErrStopped) {
			return "", tokErr
		}
		if tokErr == nil {
			j.redactor.Add(tok)
		}
	}

	if j.isReadOnly() {
		_ = j.saveState()
		return res.WorktreeDir, nil
	}

	// While unresolved conflicts remain open for this issue, integrate nothing more;
	// let the agent start with the conflict prompt and merge default later once resolved.
	if _, openConflicts := j.runner.worktreeConflicts(wtKey); len(openConflicts) > 0 {
		if j.job.Repo.MergeDefault && res.TargetOID != "" {
			j.stateMu.Lock()
			j.deferredDefaultOID, j.deferredBranch = res.TargetOID, res.TargetBranch
			j.stateMu.Unlock()
		}
		_ = j.saveState()
		return res.WorktreeDir, nil
	}

	if res.Reused && res.RemoteOID != "" {
		if err := j.integrateTarget(res.RemoteOID, j.job.Repo.Branch, true); err != nil {
			return "", err
		}
	} else if res.Reused && res.FastForwardDefault && res.TargetOID != "" {
		if err := j.integrateTarget(res.TargetOID, res.TargetBranch, false); err != nil {
			return "", err
		}
	}
	if _, openConflicts := j.runner.worktreeConflicts(wtKey); len(openConflicts) > 0 {
		if j.job.Repo.MergeDefault && res.TargetOID != "" {
			j.stateMu.Lock()
			j.deferredDefaultOID, j.deferredBranch = res.TargetOID, res.TargetBranch
			j.stateMu.Unlock()
		}
		_ = j.saveState()
		return res.WorktreeDir, nil
	}
	if j.job.Repo.MergeDefault && res.TargetOID != "" {
		if err := j.integrateTarget(res.TargetOID, res.TargetBranch, false); err != nil {
			return "", err
		}
	}

	_ = j.saveState()
	return res.WorktreeDir, nil
}

func (j *runningJob) integrateTarget(targetOID, label string, isRemoteJobBranch bool) error {
	_, err := j.integrateTargetResult(targetOID, label, isRemoteJobBranch)
	return err
}

func (j *runningJob) integrateTargetResult(targetOID, label string, isRemoteJobBranch bool) (bool, error) {
	wtKey := j.worktreeKey()
	secondParent, conflicts := j.runner.worktreeConflicts(wtKey)

	authorName := j.job.Agent.GitName
	if authorName == "" {
		authorName = j.job.Agent.Name
	}
	public := !j.job.Repo.isPrivate()
	commitMsg := cmp.Or(j.job.Issue.Title, j.job.Issue.Key)
	if public {
		commitMsg = cmp.Or(strings.TrimSpace(repo.StripProjectKeys(j.job.Issue.Title, j.job.Issue.Key, j.job.Issue.FormerKeys)), repo.NeutralCommitMessage)
	}
	intRes, err := j.runner.repo.Integrate(j.ctx, repo.IntegrateRequest{
		RepoName:          j.job.Repo.Name,
		RepoID:            repo.RepoIdentity(j.job.Repo.GitHubID, j.job.Repo.Name),
		DefaultBranch:     j.job.Repo.DefaultBranch,
		Branch:            j.job.Repo.Branch,
		IssueID:           j.job.Issue.ID,
		IssueKey:          j.job.Issue.Key,
		WorktreeKey:       wtKey,
		FormerKeys:        j.job.Issue.FormerKeys,
		TargetOID:         targetOID,
		CommitMessage:     commitMsg,
		MergeMessage:      repo.MergeCommitMessage(label, isRemoteJobBranch, j.job.Issue.Key, j.job.Issue.FormerKeys, public),
		AuthorName:        authorName,
		AuthorEmail:       j.job.Agent.GitEmail,
		MergeSecondParent: secondParent,
		ConflictFiles:     conflicts,
		ConflictState:     j.runner.worktreeConflictState(wtKey),
		ConflictRenames:   j.runner.worktreeConflictRenames(wtKey),
		LeakAllow:         j.job.Project.LeakAllow,
		Public:            public,
		SquashBases:       j.squashBasesFor(label, isRemoteJobBranch),
	})
	recordCommit := func(oid string, agentCommit bool) {
		if oid == "" {
			return
		}
		j.stateMu.Lock()
		j.madeCommit = true
		if agentCommit {
			j.madeAgentCommit = true
			j.state.AgentCommitMade = true
		} else {
			j.recordRunnerMergeCommitLocked(oid)
		}
		j.recordCreatedCommitLocked(oid)
		baseOID, remoteOID := j.state.BaseOID, j.state.RemoteOID
		j.stateMu.Unlock()
		if !j.isReadOnly() {
			j.runner.recordWorktreeCreatedCommit(wtKey, j.job, baseOID, remoteOID, oid)
		}
	}
	if intRes.CommittedOID != "" {
		recordCommit(intRes.CommittedOID, true)
	}
	if intRes.Conflicts {
		j.runner.setWorktreeConflicts(wtKey, j.job, intRes.SecondParent, label, intRes.ConflictFiles, intRes.ConflictState, intRes.ConflictRenames)
		j.clearConflictAsked("")
	}
	if err != nil {
		return false, err
	}
	if !intRes.Conflicts {
		if intRes.ResolvedConflicts {
			j.runner.clearWorktreeConflicts(wtKey)
			j.clearConflictAsked(secondParent)
		}
		if intRes.Merged {
			recordCommit(intRes.HeadOID, false)
		}
		baseAdvanced := false
		if intRes.Merged || (intRes.Changed && intRes.HeadOID != "") {
			j.stateMu.Lock()
			j.state.LastIntegratedOID = intRes.HeadOID
			if !isRemoteJobBranch {
				j.state.DefaultIntegrated = true
			}
			j.stateMu.Unlock()
		}
		if !isRemoteJobBranch && !intRes.Merged && intRes.Changed && intRes.HeadOID != "" {
			j.stateMu.Lock()
			if j.state.RemoteOID == "" && j.state.LastPushedOID == "" && !j.madeCommit && len(j.state.CreatedCommits) == 0 {
				j.state.BaseOID = intRes.HeadOID
				baseAdvanced = true
			}
			j.stateMu.Unlock()
		}
		if isRemoteJobBranch {
			j.stateMu.Lock()
			j.state.RemoteOID = targetOID
			j.stateMu.Unlock()
			_ = j.saveState()
		} else if baseAdvanced || intRes.Merged || intRes.Changed {
			_ = j.saveState()
			if baseAdvanced {
				_ = j.runner.repo.NoteWorktreeBase(wtKey, intRes.HeadOID)
			}
		}
	}

	baseNote := repo.FormatMergeBaseNote(intRes.MergeBaseOID, intRes.MergeBasePR)
	if intRes.Conflicts {
		j.recordStep(StepStatus, "Merge conflicts in "+label, strings.Join(intRes.ConflictFiles, ", ")+baseNote, j.runner.now(), 0)
	} else if intRes.Merged {
		j.recordStep(StepStatus, "Merged "+label, shortOID(intRes.HeadOID)+baseNote, j.runner.now(), 0)
	} else if intRes.Changed {
		j.recordStep(StepStatus, "Updated to "+label, shortOID(intRes.HeadOID), j.runner.now(), 0)
	}
	return intRes.Changed || intRes.Merged, nil
}

func (j *runningJob) commitAndMaybePush(isFinal bool) error {
	if j.job.Repo == nil {
		return nil
	}
	j.captureWorkMessages()
	answer := j.textBuf.TakeTurnText()
	public := !j.job.Repo.isPrivate()
	workDirs, runnerDirs := j.pathDirs()
	subject, foundSubject, subjectTooLong := repo.ParseCommitSubjectIn(answer, workDirs, runnerDirs)
	if foundSubject {
		if public {
			subject = strings.TrimSpace(repo.StripProjectKeys(subject, j.job.Issue.Key, j.job.Issue.FormerKeys))
		}
		if subject != "" {
			j.stateMu.Lock()
			j.lastCommitSubject = subject
			j.stateMu.Unlock()
		}
	}

	wtKey := j.worktreeKey()
	secondParent, conflicts := j.runner.worktreeConflicts(wtKey)

	authorName := j.job.Agent.GitName
	if authorName == "" {
		authorName = j.job.Agent.Name
	}
	commitReq := repo.CommitRequest{
		RepoName:          j.job.Repo.Name,
		RepoID:            repo.RepoIdentity(j.job.Repo.GitHubID, j.job.Repo.Name),
		DefaultBranch:     j.job.Repo.DefaultBranch,
		Branch:            j.job.Repo.Branch,
		IssueID:           j.job.Issue.ID,
		IssueKey:          j.job.Issue.Key,
		WorktreeKey:       wtKey,
		FormerKeys:        j.job.Issue.FormerKeys,
		Coauthor:          j.commitCoauthor(),
		AuthorName:        authorName,
		AuthorEmail:       j.job.Agent.GitEmail,
		MergeSecondParent: secondParent,
		ConflictFiles:     conflicts,
		ConflictState:     j.runner.worktreeConflictState(wtKey),
		ConflictRenames:   j.runner.worktreeConflictRenames(wtKey),
		ConflictAsked:     j.conflictAskedFor(secondParent),
		LeakAllow:         j.job.Project.LeakAllow,
		Public:            public,
	}
	if isFinal && j.commitSubjectRetries < 1 {
		j.stateMu.Lock()
		prTitle := j.state.PRTitle
		prHasTitle := j.state.PRHasTitle
		j.stateMu.Unlock()
		prTitleTooLong := prHasTitle && utf8.RuneCountInString(prTitle) > repo.MaxCommitSubjectRunes
		if subjectTooLong || prTitleTooLong {
			hasChanges, _ := j.runner.repo.HasUncommittedChanges(j.ctx, commitReq)
			if hasChanges || prTitleTooLong {
				longErr := &longSubjectError{}
				if subjectTooLong && hasChanges {
					longErr.commitLine = subject
				}
				if prTitleTooLong {
					longErr.prTitle = prTitle
				}
				if longErr.commitLine != "" || longErr.prTitle != "" {
					return longErr
				}
			}
		}
	}

	msg := repo.FormatCommitMessageFor(answer, j.job.Issue.Key, j.job.Issue.Title, j.job.Issue.FormerKeys, public, workDirs, runnerDirs)
	if !foundSubject {
		j.stateMu.Lock()
		savedSubject := j.lastCommitSubject
		j.stateMu.Unlock()
		if savedSubject != "" {
			if public {
				savedSubject = strings.TrimSpace(repo.StripProjectKeys(savedSubject, j.job.Issue.Key, j.job.Issue.FormerKeys))
			}
			if savedSubject != "" {
				msg = savedSubject
			}
		}
	}
	commitReq.Message = msg
	committed, err := j.runner.repo.CommitTurn(j.ctx, commitReq)
	if err != nil {
		if j.ctx.Err() != nil {
			return j.ctx.Err()
		}
		var leakErr *repo.LeakError
		if errors.As(err, &leakErr) {
			j.recordStep(StepError, "Secret guard blocked commit", leakErr.Error(), j.runner.now(), 0)
			return err
		}
		j.recordStep(StepError, "Commit failed", j.redactor.Scrub(err.Error()), j.runner.now(), 0)
		return err
	}
	if committed.Committed {
		j.stateMu.Lock()
		j.madeCommit = true
		j.madeAgentCommit = true
		j.state.AgentCommitMade = true
		j.recordCreatedCommitLocked(committed.HeadOID)
		baseOID, remoteOID := j.state.BaseOID, j.state.RemoteOID
		j.stateMu.Unlock()
		if !j.isReadOnly() {
			j.runner.recordWorktreeCreatedCommit(wtKey, j.job, baseOID, remoteOID, committed.HeadOID)
		}
		j.runner.clearWorktreeConflicts(wtKey)
		j.clearConflictAsked(secondParent)
		j.recordStep(StepStatus, "Committed "+shortOID(committed.HeadOID), msg, j.runner.now(), 0)
		if len(committed.KeptConflictFiles) > 0 {
			j.recordKeptConflictFiles(committed.KeptConflictFiles)
			j.recordStep(StepStatus, "Kept unchanged conflict files", formatKeptConflictFiles(committed.KeptConflictFiles), j.runner.now(), 0)
		}
		j.reportChangedPaths()
	}
	// If merge_default was deferred while conflicts were open, merge it now that they are resolved.
	if isFinal {
		j.stateMu.Lock()
		defOID, defBranch := j.deferredDefaultOID, j.deferredBranch
		if defOID != "" {
			j.deferredDefaultOID = ""
		}
		j.stateMu.Unlock()
		if defOID != "" {
			if err := j.integrateTarget(defOID, defBranch, false); err != nil {
				return err
			}
			if _, open := j.runner.worktreeConflicts(wtKey); len(open) > 0 {
				return fmt.Errorf("%w: %s", repo.ErrConflicts, strings.Join(open, ", "))
			}
		}
	}
	if j.job.Project.Rights == RightsLocal || j.isReadOnly() {
		return nil
	}
	return j.pushWithRetries(isFinal)
}

func (j *runningJob) pushWithRetries(isFinal bool) error {
	err := j.pushAndPR(isFinal)
	if errors.Is(err, repo.ErrRemoteMoved) && isFinal {
		err = j.integrateAndRetryPush()
	} else if errors.Is(err, repo.ErrRemoteMoved) && !isFinal {
		j.recordStep(StepStatus, "Push deferred", "Remote branch moved; will integrate at job end", j.runner.now(), 0)
		return nil
	}
	var pushErr *repo.PushRejectedError
	if errors.As(err, &pushErr) && j.shouldMergeDefaultOnPushReject(pushErr) {
		if !isFinal {
			j.recordStep(StepStatus, "Push deferred", "Workflow push rejected; will merge "+j.job.Repo.DefaultBranch+" at job end", j.runner.now(), 0)
			return nil
		}
		return j.mergeDefaultAndRetryPush(pushErr)
	}
	if err != nil && !isFinal {
		return &pushPhaseError{err: err}
	}
	return err
}

func (j *runningJob) mergeDefaultAndRetryPush(origErr *repo.PushRejectedError) error {
	j.defaultMergePushRetried = true
	defBranch := j.job.Repo.DefaultBranch
	j.recordStep(StepStatus, "Push rejected (workflows); merging "+defBranch, j.redactor.Scrub(origErr.Reason), j.runner.now(), 0)
	tok, err := j.getGitTokenWithRetry("read")
	if err != nil {
		if errors.Is(err, ErrBranchMerged) || j.ctx.Err() != nil || errors.Is(err, ErrReplaced) || errors.Is(err, ErrStopped) {
			return err
		}
		j.recordStep(StepStatus, "Default branch fetch failed", j.redactor.Scrub(err.Error()), j.runner.now(), 0)
		j.recordPushRejectedStep(origErr, "")
		return origErr
	}
	j.redactor.Add(tok)
	defOID, _, err := j.runner.repo.FetchTargetAndBranchFor(
		j.ctx,
		j.job.Repo.Name,
		j.job.Repo.CloneURL,
		defBranch,
		defBranch,
		j.job.Repo.Branch,
		j.job.Issue.ID,
		j.job.Issue.Key,
		j.job.Issue.FormerKeys,
		tok,
	)
	if err != nil {
		if j.ctx.Err() != nil {
			return j.ctx.Err()
		}
		j.recordStep(StepStatus, "Default branch fetch failed", j.redactor.Scrub(err.Error()), j.runner.now(), 0)
		j.recordPushRejectedStep(origErr, "")
		return origErr
	}
	if defOID == "" {
		j.recordPushRejectedStep(origErr, "")
		return origErr
	}
	changed, err := j.integrateTargetResult(defOID, defBranch, false)
	if err != nil {
		return err
	}
	if _, conflicts := j.runner.worktreeConflicts(j.worktreeKey()); len(conflicts) > 0 {
		j.mergedDefaultOnReject = defBranch
		return fmt.Errorf("%w: %s", repo.ErrConflicts, strings.Join(conflicts, ", "))
	}
	if !changed {
		j.recordPushRejectedStep(origErr, "")
		return origErr
	}
	j.mergedDefaultOnReject = defBranch
	err = j.pushAndPR(true)
	if errors.Is(err, repo.ErrRemoteMoved) {
		return j.integrateAndRetryPush()
	}
	return err
}

func (j *runningJob) integrateAndRetryPush() error {
	tok, err := j.getGitTokenWithRetry("push")
	if err != nil {
		return err
	}
	j.redactor.Add(tok)
	remoteOID, exists, err := j.runner.repo.FetchRemoteBranchFor(
		j.ctx,
		j.job.Repo.Name,
		j.job.Repo.CloneURL,
		j.job.Repo.DefaultBranch,
		j.job.Repo.Branch,
		j.job.Issue.ID,
		j.job.Issue.Key,
		j.job.Issue.FormerKeys,
		tok,
	)
	if err != nil {
		return err
	}
	if !exists {
		j.stateMu.Lock()
		j.branchGone = true
		j.stateMu.Unlock()
		return fmt.Errorf("%w: remote branch was removed", repo.ErrRemoteMoved)
	}
	if err := j.integrateTarget(remoteOID, j.job.Repo.Branch, true); err != nil {
		return err
	}
	if _, conflicts := j.runner.worktreeConflicts(j.worktreeKey()); len(conflicts) > 0 {
		return fmt.Errorf("%w: %s", repo.ErrConflicts, strings.Join(conflicts, ", "))
	}
	return j.pushAndPR(true)
}

func (j *runningJob) fetchDefaultAfterMerge() {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	resp, err := j.runner.client.GitToken(ctx, j.job.ID, GitTokenRequest{
		Attempt: j.job.Attempt,
		For:     "read",
	})
	if err != nil {
		return
	}
	if err := repo.ValidateToken(resp.Token); err != nil {
		return
	}
	j.redactor.Add(resp.Token)
	_, _, _ = j.runner.repo.FetchRemoteBranchFor(
		ctx,
		j.job.Repo.Name,
		j.job.Repo.CloneURL,
		j.job.Repo.DefaultBranch,
		j.job.Repo.Branch,
		j.job.Issue.ID,
		j.job.Issue.Key,
		j.job.Issue.FormerKeys,
		resp.Token,
	)
}

func (j *runningJob) pushAndPR(isFinal bool) error {
	if j.job.Repo == nil || j.job.Project.Rights == RightsLocal || j.isReadOnly() {
		return nil
	}
	j.stateMu.Lock()
	alreadyMerged := j.mergedBranch
	j.stateMu.Unlock()
	if alreadyMerged {
		return ErrBranchMerged
	}
	headOID, err := j.runner.repo.BranchHeadFor(j.ctx, j.job.Repo.Name, j.job.Issue.ID, j.job.Issue.Key, j.job.Repo.Branch, j.job.Repo.DefaultBranch, j.job.Issue.FormerKeys)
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

	knownOID := remoteOID
	if knownOID == "" {
		knownOID = lastPushed
	}
	if knownOID != "" && headOID == knownOID {
		if (prURL == "" && j.isKnownOwnPushedHead(headOID, lastPushed)) || j.hasUnsentExplicitPR() {
			return j.openPR(headOID)
		}
		return nil
	}
	if knownOID == "" && baseOID != "" && headOID == baseOID {
		return nil
	}

	access, through, err := j.getPushAccessWithRetry()
	if err != nil {
		if errors.Is(err, ErrBranchMerged) {
			j.stateMu.Lock()
			j.mergedBranch = true
			j.stateMu.Unlock()
			j.fetchDefaultAfterMerge()
			j.recordStep(StepStatus, "Push skipped (pull request merged)", "The pull request for "+j.job.Repo.Branch+" was already merged; local commits were kept.", j.runner.now(), 0)
		}
		return err
	}
	j.redactor.Add(access)
	j.redactor.Add(through.Token)

	res, err := j.runner.repo.Push(j.ctx, repo.PushRequest{
		RepoName:          j.job.Repo.Name,
		CloneURL:          j.job.Repo.CloneURL,
		DefaultBranch:     j.job.Repo.DefaultBranch,
		Branch:            j.job.Repo.Branch,
		IssueID:           j.job.Issue.ID,
		IssueKey:          j.job.Issue.Key,
		FormerKeys:        j.job.Issue.FormerKeys,
		BaseOID:           baseOID,
		ExpectedRemoteOID: remoteOID,
		PushToken:         access,
		Through:           through,
	})
	if err != nil {
		if j.ctx.Err() != nil {
			return j.ctx.Err()
		}
		var pushErr *repo.PushRejectedError
		if errors.As(err, &pushErr) {
			if j.shouldMergeDefaultOnPushReject(pushErr) {
				return err
			}
			j.recordPushRejectedStep(pushErr, j.mergedDefaultOnReject)
			return err
		}
		if !errors.Is(err, repo.ErrRemoteMoved) || isFinal {
			j.recordStep(StepError, "Push failed", j.redactor.Scrub(err.Error()), j.runner.now(), 0)
		}
		return err
	}
	j.mergedDefaultOnReject = ""
	if !res.Pushed && !res.AlreadyOnRemote {
		return nil
	}

	j.stateMu.Lock()
	j.state.RemoteOID = res.HeadOID
	// Only count AlreadyOnRemote as a push of this job when this job created
	// the commit, so a stale state after fast-forwarding a foreign head cannot qualify.
	ownPush := res.Pushed || (res.AlreadyOnRemote && slices.Contains(j.state.CreatedCommits, res.HeadOID))
	if ownPush {
		j.state.LastPushedOID = res.HeadOID
		j.state.PushedHeadSHA = res.HeadOID
	}
	j.stateMu.Unlock()
	_ = j.saveState()
	j.updateWorktreeRecord(false)

	if !ownPush {
		if j.hasUnsentExplicitPR() || (prURL == "" && j.isKnownOwnPushedHead(res.HeadOID, lastPushed)) {
			return j.openPR(res.HeadOID)
		}
		return nil
	}
	j.recordStep(StepStatus, "Pushed "+j.job.Repo.Branch, "Commit "+shortOID(res.HeadOID), j.runner.now(), 0)
	return j.openPR(res.HeadOID)
}

func (j *runningJob) isKnownOwnPushedHead(headOID, lastPushed string) bool {
	if headOID == "" {
		return false
	}
	if lastPushed != "" && strings.EqualFold(headOID, lastPushed) {
		return true
	}
	if j.job.Repo != nil {
		for _, sha := range j.job.Repo.PushedHeadSHAs {
			if sha != "" && strings.EqualFold(headOID, sha) {
				return true
			}
		}
	}
	wtPushed := j.runner.worktreePushedHead(j.worktreeKey(), j.job)
	return wtPushed != "" && strings.EqualFold(headOID, wtPushed)
}

func (j *runningJob) recordPushRejectedStep(pe *repo.PushRejectedError, mergedDefault string) {
	title := "Push rejected"
	if len(pe.WorkflowFiles) > 0 || isWorkflowPushRejection(pe.Reason) {
		title = "Push rejected (workflows)"
	}
	stepBody := j.redactor.Scrub(pushRejectedMessage(pe, mergedDefault))
	if pe.Reason != "" && len(pe.WorkflowFiles) > 0 {
		stepBody += "\n" + j.redactor.Scrub(pe.Reason)
	}
	j.recordStep(StepError, title, stepBody, j.runner.now(), 0)
}

func (j *runningJob) shouldMergeDefaultOnPushReject(pe *repo.PushRejectedError) bool {
	return pe != nil &&
		len(pe.WorkflowFiles) == 0 &&
		!j.defaultMergePushRetried &&
		j.job.Repo != nil &&
		j.job.Repo.DefaultBranch != "" &&
		isWorkflowPushRejection(pe.Reason)
}

func isWorkflowPushRejection(reason string) bool {
	low := strings.ToLower(reason)
	return strings.Contains(low, "workflow") &&
		(strings.Contains(low, "github app") ||
			strings.Contains(low, "permission") ||
			strings.Contains(low, "refusing to allow"))
}

func pushRejectedMessage(pe *repo.PushRejectedError, mergedDefault string) string {
	if len(pe.WorkflowFiles) > 0 {
		return workflowPushMessage(pe)
	}
	const maxRunes = 275
	prefix := "Push rejected: "
	suffix := ". Fix the cause or ask a person; commit kept on runner."
	if mergedDefault != "" {
		def := mergedDefault
		if r := []rune(def); len(r) > 60 {
			def = string(r[:57]) + "..."
		}
		prefix = "Push rejected after merging " + def + ": "
		suffix = ". A person checks or pushes it; commit kept on runner."
	} else if isWorkflowPushRejection(pe.Reason) {
		suffix = ". A person checks or pushes it; commit kept on runner."
	}
	reason := strings.TrimSpace(pe.Reason)
	if reason == "" {
		reason = "rejected by remote"
	}
	avail := max(maxRunes-utf8.RuneCountInString(prefix)-utf8.RuneCountInString(suffix), 20)
	if r := []rune(reason); len(r) > avail {
		reason = string(r[:avail-3]) + "..."
	}
	return prefix + reason + suffix
}

func workflowPushMessage(pe *repo.PushRejectedError) string {
	const maxListLen = 140
	var shown []string
	used := 0
	for _, f := range pe.WorkflowFiles {
		add := len(f)
		if len(shown) > 0 {
			add += 2
		}
		if len(shown) > 0 && used+add > maxListLen {
			break
		}
		shown = append(shown, f)
		used += add
	}
	list := strings.Join(shown, ", ")
	if rem := len(pe.WorkflowFiles) - len(shown); rem > 0 {
		list += fmt.Sprintf(" and %d more", rem)
	}
	return fmt.Sprintf("Push rejected for workflow files (%s): the GitHub App has no \"Workflows\" permission. A person decides about it; the commit is kept on the runner.", list)
}

func (j *runningJob) recordCreatedCommitLocked(oid string) {
	if oid == "" || slices.Contains(j.state.CreatedCommits, oid) {
		return
	}
	j.state.CreatedCommits = append(j.state.CreatedCommits, oid)
	if len(j.state.CreatedCommits) > maxCreatedCommits {
		j.state.CreatedCommits = j.state.CreatedCommits[len(j.state.CreatedCommits)-maxCreatedCommits:]
	}
}

func (j *runningJob) recordRunnerMergeCommitLocked(oid string) {
	if oid == "" || slices.Contains(j.state.RunnerMergeCommits, oid) {
		return
	}
	j.state.RunnerMergeCommits = append(j.state.RunnerMergeCommits, oid)
	if len(j.state.RunnerMergeCommits) > maxCreatedCommits {
		j.state.RunnerMergeCommits = j.state.RunnerMergeCommits[len(j.state.RunnerMergeCommits)-maxCreatedCommits:]
	}
}

func (j *runningJob) agentCommitCountLocked() int64 {
	var n int64
	for _, oid := range j.state.CreatedCommits {
		if !slices.Contains(j.state.RunnerMergeCommits, oid) {
			n++
		}
	}
	return n
}

func (j *runningJob) recordToolStart(ref string) {
	if j.isClosingTurn() {
		return
	}
	j.stateMu.Lock()
	j.toolSeq++
	if ref != "" {
		if j.toolStartSeq == nil {
			j.toolStartSeq = make(map[string]int64)
		}
		j.toolStartSeq[ref] = j.toolSeq
	}
	j.stateMu.Unlock()
}

func (j *runningJob) finishToolStart(ref string) {
	if ref == "" {
		return
	}
	j.stateMu.Lock()
	delete(j.toolStartSeq, ref)
	j.stateMu.Unlock()
}

func (j *runningJob) recordPermissionRefusal(ev program.Event) {
	if j.isClosingTurn() {
		return
	}
	var text string
	fromNotice := false
	switch {
	case ev.Kind == program.Notice && ev.Failed && ev.Title == program.PermissionRefusedTitle:
		fromNotice = true
		text = strings.TrimSpace(ev.Body)
	case ev.Kind == program.ToolResult && ev.Failed && program.IsPermissionRefusal(ev.Body):
		body := firstNonEmptyLine(ev.Body)
		if title := strings.TrimSpace(ev.Title); title != "" && !strings.Contains(strings.ToLower(body), strings.ToLower(title)) {
			text = title + ": " + body
		} else {
			text = body
		}
	default:
		return
	}
	j.stateMu.Lock()
	defer j.stateMu.Unlock()
	// Keep the runner's refusal summary (which names the refused tool and target) when
	// the program follows it immediately with a generic tool-level denial message.
	if !fromNotice && j.lastRefusalFromNotice && j.lastPermissionRefusal != "" {
		return
	}
	j.lastPermissionRefusal = formatPermissionRefusal(j.redactor.Scrub(text))
	j.lastRefusalFromNotice = fromNotice
	j.refusalSeq = j.toolSeq
}

func (j *runningJob) clearPermissionRefusal(ref string) {
	if j.isClosingTurn() {
		return
	}
	j.stateMu.Lock()
	defer j.stateMu.Unlock()
	var startedAt int64
	var known bool
	if ref != "" {
		startedAt, known = j.toolStartSeq[ref]
		delete(j.toolStartSeq, ref)
	}
	if j.lastPermissionRefusal == "" {
		return
	}
	// Clear only when this result belongs to a call started after the refusal
	// (or when the stream emits bare ToolResult events without Tool starts).
	if (j.toolSeq == 0 && ref == "") || (known && startedAt > j.refusalSeq) {
		j.lastPermissionRefusal = ""
		j.lastRefusalFromNotice = false
		j.refusalSeq = 0
	}
}

func (j *runningJob) takePermissionRefusal() string {
	j.stateMu.Lock()
	defer j.stateMu.Unlock()
	out := j.lastPermissionRefusal
	j.lastPermissionRefusal = ""
	j.lastRefusalFromNotice = false
	j.refusalSeq = 0
	return out
}

func firstNonEmptyLine(s string) string {
	for _, ln := range strings.Split(s, "\n") {
		if t := strings.TrimSpace(ln); t != "" {
			return t
		}
	}
	return ""
}

const permissionRefusedPrefix = "Permission refused: "

func formatPermissionRefusal(text string) string {
	const maxRunes = 270
	clean := strings.TrimSpace(strings.TrimPrefix(singleLine(text, 300), permissionRefusedPrefix))
	if clean == "" {
		clean = "permission check failed"
	}
	avail := max(maxRunes-utf8.RuneCountInString(permissionRefusedPrefix), 20)
	if r := []rune(clean); len(r) > avail {
		clean = string(r[:avail-3]) + "..."
	}
	return permissionRefusedPrefix + clean
}

func (j *runningJob) madeCodeChangesInJob() bool {
	if j.isReadOnly() || j.job.Repo == nil {
		return false
	}
	j.stateMu.Lock()
	madeAgent := j.madeAgentCommit || j.state.AgentCommitMade
	madeAny := j.madeCommit || len(j.state.CreatedCommits) > 0
	defaultIntegrated := j.state.DefaultIntegrated
	baseOID := j.state.BaseOID
	lastIntegrated := j.state.LastIntegratedOID
	j.stateMu.Unlock()
	if madeAgent {
		return true
	}
	if j.job.Reason == "conflict" && (madeAny || defaultIntegrated) {
		return true
	}
	if baseOID != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		headOID, err := j.runner.repo.BranchHeadFor(ctx, j.job.Repo.Name, j.job.Issue.ID, j.job.Issue.Key, j.job.Repo.Branch, j.job.Repo.DefaultBranch, j.job.Issue.FormerKeys)
		if err != nil {
			return true
		}
		if headOID != baseOID && (lastIntegrated == "" || headOID != lastIntegrated) {
			return true
		}
	}
	return false
}

func (j *runningJob) doneWithoutCodeChanges() bool {
	j.stateMu.Lock()
	made := j.madeCommit
	prNum := j.state.PRNumber
	prURL := j.state.PRURL
	remoteOID := j.state.RemoteOID
	lastPushed := j.state.LastPushedOID
	baseOID := j.state.BaseOID
	j.stateMu.Unlock()
	if made || prNum != 0 || prURL != "" || remoteOID != "" || lastPushed != "" {
		return false
	}
	if j.job.Repo != nil && baseOID != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		headOID, err := j.runner.repo.BranchHeadFor(ctx, j.job.Repo.Name, j.job.Issue.ID, j.job.Issue.Key, j.job.Repo.Branch, j.job.Repo.DefaultBranch, j.job.Issue.FormerKeys)
		if err != nil || headOID != baseOID {
			return false
		}
	}
	return true
}

func (j *runningJob) pathDirs() (workDirs, runnerDirs []string) {
	if j.workDir != "" {
		workDirs = append(workDirs, j.workDir)
	} else if j.runner != nil && j.runner.repo != nil && j.job.Repo != nil {
		if wtPath, err := j.runner.repo.WorktreePath(j.worktreeKey()); err == nil {
			workDirs = append(workDirs, wtPath)
		}
	}
	if j.runner != nil && j.runner.opts.Dir != "" {
		runnerDirs = append(runnerDirs, j.runner.opts.Dir)
	}
	return workDirs, runnerDirs
}

func (j *runningJob) captureWorkMessages() {
	msgs := j.textBuf.DrainWorkMessages()
	if len(msgs) == 0 {
		return
	}
	workDirs, runnerDirs := j.pathDirs()
	changed := false
	j.stateMu.Lock()
	for _, msg := range msgs {
		parsed := repo.ParsePRTextIn(msg, workDirs, runnerDirs)
		if parsed.HasTitle {
			j.state.PRTitle = parsed.Title
			j.state.PRHasTitle = true
			changed = true
		}
		if parsed.HasBody {
			j.state.PRBody = parsed.Body
			j.state.PRHasBody = true
			changed = true
		}
	}
	j.stateMu.Unlock()
	if changed {
		_ = j.saveState()
	}
}

func (j *runningJob) hasUnsentExplicitPR() bool {
	j.captureWorkMessages()
	j.stateMu.Lock()
	defer j.stateMu.Unlock()
	if !j.state.PRHasBody || j.state.PRBody == "" {
		return false
	}
	workDirs, runnerDirs := j.pathDirs()
	public := !j.job.Repo.isPrivate()
	title := j.resolvePRTitleLocked(workDirs, runnerDirs)
	body := repo.CleanPRBodyFor(j.state.PRBody, j.job.Issue.Key, j.job.Issue.FormerKeys, public, workDirs, runnerDirs)
	return title != j.state.LastSentPRTitle || body != j.state.LastSentPRBody
}

func (j *runningJob) resolvePRTitleLocked(workDirs, runnerDirs []string) string {
	public := !j.job.Repo.isPrivate()
	switch {
	case j.state.PRHasTitle && j.state.PRTitle != "":
		return repo.CleanPRTitleFor(j.state.PRTitle, j.job.Issue.Title, j.job.Issue.Key, j.job.Issue.FormerKeys, public, workDirs, runnerDirs)
	case j.lastCommitSubject != "":
		return repo.CleanPRTitleFor(j.lastCommitSubject, j.job.Issue.Title, j.job.Issue.Key, j.job.Issue.FormerKeys, public, workDirs, runnerDirs)
	default:
		fallback := j.job.Issue.Key
		if public {
			fallback = repo.NeutralPRTitle
		}
		return repo.CleanPRTitleFor(j.job.Issue.Title, fallback, j.job.Issue.Key, j.job.Issue.FormerKeys, public, workDirs, runnerDirs)
	}
}

func (j *runningJob) hasOpenQuestion(ctx context.Context) bool {
	if j.job.Issue.Key == "" || j.isReview() {
		return false
	}
	qCtx, qCancel := context.WithTimeout(ctx, 5*time.Second)
	defer qCancel()
	ok, err := j.runner.client.HasOpenQuestion(qCtx, j.job.ID, j.job.Attempt)
	return err == nil && ok
}

func (j *runningJob) openPR(headOID string) error {
	j.captureWorkMessages()

	j.stateMu.Lock()
	hasPR := j.state.PRNumber != 0 || j.state.PRURL != ""
	j.stateMu.Unlock()
	if !hasPR && j.hasOpenQuestion(j.ctx) {
		j.recordStep(StepStatus, "Pull request deferred", "Waiting for an answer on "+j.job.Issue.Key, j.runner.now(), 0)
		return nil
	}

	workDirs, runnerDirs := j.pathDirs()
	j.stateMu.Lock()
	title := j.resolvePRTitleLocked(workDirs, runnerDirs)
	explicit := j.state.PRHasBody && j.state.PRBody != ""
	rawBody := j.state.PRBody
	jobCommits := slices.Clone(j.state.CreatedCommits)
	j.stateMu.Unlock()
	commits := mergeCommitLists(j.runner.worktreeCreatedCommits(j.worktreeKey(), j.job), jobCommits, maxCreatedCommits)

	public := !j.job.Repo.isPrivate()
	var body string
	if explicit {
		body = repo.CleanPRBodyFor(rawBody, j.job.Issue.Key, j.job.Issue.FormerKeys, public, workDirs, runnerDirs)
	} else {
		// Never fall back to the agent's last message; use only cleaned issue metadata.
		body = repo.FormatFallbackPRBodyFor(j.job.Issue.Key, j.job.Issue.Title, j.job.Issue.Description, j.job.Issue.FormerKeys, j.job.Issue.Outside, public, workDirs, runnerDirs)
	}
	title = j.redactor.Scrub(title)
	body = j.redactor.Scrub(truncateUTF8(body, 16<<10))

	req := PullRequestRequest{
		Attempt:  j.job.Attempt,
		Branch:   j.job.Repo.Branch,
		Head:     headOID,
		Commits:  commits,
		Title:    title,
		Body:     body,
		Explicit: &explicit,
	}
	backoff := j.runner.opts.InitialBackoff
	for {
		pr, err := j.runner.client.PullRequest(j.ctx, j.job.ID, req)
		if err == nil {
			if pr.Number == 0 && pr.URL == "" {
				return nil
			}
			j.stateMu.Lock()
			changed := j.state.PRURL != pr.URL || j.state.PRNumber != pr.Number
			j.state.PRURL = pr.URL
			j.state.PRNumber = pr.Number
			if explicit {
				j.state.LastSentPRTitle = title
				j.state.LastSentPRBody = body
			}
			j.stateMu.Unlock()
			if changed || explicit {
				_ = j.saveState()
			}
			if changed {
				j.recordStep(StepStatus, fmt.Sprintf("Pull request #%d", pr.Number), pr.URL, j.runner.now(), 0)
			}
			j.runner.clearWorktreeCreatedCommits(j.worktreeKey(), j.job, commits)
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
	resp, err := j.askGitWithRetry(purpose)
	return resp.Token, err
}

// getPushAccessWithRetry returns the token that reads the repository and where to push.
func (j *runningJob) getPushAccessWithRetry() (string, repo.PushAccess, error) {
	resp, err := j.askGitWithRetry("push")
	if err != nil {
		return "", repo.PushAccess{}, err
	}
	through, err := j.runner.client.pushAccess(resp)
	through.Again = j.runner.pushPauses()
	return resp.Token, through, err
}

// maxPushTries bounds how often a push is sent that does not get through to the server:
// with the pauses of the token request some two and a half minutes.
const maxPushTries = 10

// pushPauses waits between the tries of one push, as the token request does.
func (r *Runner) pushPauses() func(context.Context) error {
	backoff, tries := r.opts.InitialBackoff, 1
	return func(ctx context.Context) error {
		if tries >= maxPushTries {
			return fmt.Errorf("the push did not get through in %d tries", tries)
		}
		tries++
		if err := r.sleepJitter(ctx, backoff); err != nil {
			return err
		}
		backoff = nextBackoff(backoff, r.opts.MaxBackoff)
		return nil
	}
}

func (j *runningJob) askGitWithRetry(purpose string) (GitTokenResponse, error) {
	backoff := j.runner.opts.InitialBackoff
	for {
		resp, err := j.runner.client.GitToken(j.ctx, j.job.ID, GitTokenRequest{
			Attempt: j.job.Attempt,
			For:     purpose,
		})
		if err == nil {
			if err := repo.ValidateToken(resp.Token); err != nil {
				return GitTokenResponse{}, err
			}
			return resp, nil
		}
		if j.handleAPIError(err) {
			return GitTokenResponse{}, err
		}
		if !isTransient(err) {
			return GitTokenResponse{}, err
		}
		if err := j.runner.sleepJitter(j.ctx, backoff); err != nil {
			return GitTokenResponse{}, err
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

	var flushTimer *time.Timer
	var flushTimerCh <-chan time.Time
	stopFlushTimer := func() {
		if flushTimer != nil {
			flushTimer.Stop()
			flushTimer = nil
			flushTimerCh = nil
		}
	}
	defer stopFlushTimer()

	backoff := time.Duration(0)
	for {
		if j.ctx.Err() != nil {
			return
		}
		if backoff > 0 {
			stopFlushTimer()
			if err := j.runner.sleepJitter(sleepCtx, backoff); err != nil {
				return
			}
		} else {
			immediate := j.needsImmediateSync() || j.spool.Len() >= maxBatchSteps
			if !immediate {
				if j.spool.Len() > 0 && j.runner.opts.StepFlushDelay > 0 {
					// Start delay from the first unsent step; do not reset it on subsequent wakes.
					if flushTimer == nil {
						flushTimer = time.NewTimer(j.runner.opts.StepFlushDelay)
						flushTimerCh = flushTimer.C
					}
				} else if j.spool.Len() == 0 {
					stopFlushTimer()
				}
				if j.spool.Len() == 0 || flushTimer != nil {
					select {
					case <-flushTimerCh:
						flushTimer = nil
						flushTimerCh = nil
					case <-j.syncWake:
						continue
					case <-j.syncStop:
						return
					case <-j.ctx.Done():
						return
					}
				}
			} else {
				stopFlushTimer()
			}
		}

		if j.ctx.Err() != nil {
			return
		}
		if j.runner.isProxyBlocked() {
			<-sleepCtx.Done()
			return
		}
		ctx, cancel := context.WithTimeout(j.ctx, callTimeout)
		err := j.flushOnce(ctx)
		cancel()
		if err == nil {
			backoff = 0
			continue
		}
		if j.ctx.Err() != nil {
			return
		}
		if errors.Is(err, errProxyBlocked) {
			<-sleepCtx.Done()
			return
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
		backoff = j.runner.opts.InitialBackoff
	}
}

func (j *runningJob) currentUsage() []program.Usage {
	j.sessionMu.RLock()
	sess := j.session
	j.sessionMu.RUnlock()
	if sess == nil {
		return nil
	}
	ur, ok := sess.(program.UsageReporter)
	if !ok {
		return nil
	}
	return slices.Clone(ur.UsageSnapshot())
}

func (j *runningJob) needsImmediateSync() bool {
	j.stateMu.Lock()
	need := (j.state.Session != "" && j.state.Session != j.state.SessionSynced) || len(j.state.PendingInputsAck) > 0
	sent := j.sentUsage
	j.stateMu.Unlock()
	if need {
		return true
	}
	if u := j.currentUsage(); len(u) > 0 && !slices.Equal(u, sent) {
		return true
	}
	return false
}

func (j *runningJob) hasPendingSync() bool {
	return j.needsImmediateSync() || j.spool.Len() > 0
}

func (j *runningJob) flushOnce(ctx context.Context) error {
	j.flushMu.Lock()
	defer j.flushMu.Unlock()

	j.stateMu.Lock()
	sess := j.state.Session
	sessSynced := j.state.SessionSynced
	ackIDs := slices.Clone(j.state.PendingInputsAck)
	if raw := j.textBuf.RecentMessages(); raw != "" {
		j.state.LastAgentText = raw
	}
	j.stateMu.Unlock()

	if sess != "" && sess != sessSynced {
		if err := j.runner.client.SetSession(ctx, j.job.ID, SessionRequest{Attempt: j.job.Attempt, Session: sess}); err != nil {
			if isPermanentClientError(err) {
				j.runner.log.Warn("dropping permanently rejected session update", "job", j.job.ID, "err", j.redactor.Scrub(err.Error()))
				j.stateMu.Lock()
				j.state.SessionSynced = sess
				j.stateMu.Unlock()
				_ = j.saveState()
			} else {
				return err
			}
		} else {
			j.stateMu.Lock()
			j.state.SessionSynced = sess
			j.stateMu.Unlock()
			_ = j.saveState()
		}
	}

	if len(ackIDs) > 0 {
		if err := j.runner.client.AckInputs(ctx, j.job.ID, InputsAckRequest{Delivered: ackIDs}); err != nil {
			if isPermanentClientError(err) {
				j.runner.log.Warn("dropping permanently rejected input ack", "job", j.job.ID, "err", j.redactor.Scrub(err.Error()))
				j.stateMu.Lock()
				j.state.PendingInputsAck = slices.DeleteFunc(j.state.PendingInputsAck, func(id string) bool {
					return slices.Contains(ackIDs, id)
				})
				j.stateMu.Unlock()
				_ = j.saveState()
			} else {
				return err
			}
		} else {
			j.stateMu.Lock()
			j.state.PendingInputsAck = slices.DeleteFunc(j.state.PendingInputsAck, func(id string) bool {
				return slices.Contains(ackIDs, id)
			})
			j.stateMu.Unlock()
			_ = j.saveState()
			j.runner.wakePoll()
		}
	}

	usage := j.currentUsage()
	j.stateMu.Lock()
	unsentUsage := len(usage) > 0 && !slices.Equal(usage, j.sentUsage)
	j.stateMu.Unlock()
	if !unsentUsage {
		usage = nil
	}
	if j.spool.Len() > 0 {
		sent, err := j.runner.flushSpoolStepsWithUsage(ctx, j.job.ID, j.job.Attempt, j.spool, usage)
		if sent && len(usage) > 0 {
			j.stateMu.Lock()
			j.sentUsage = usage
			j.stateMu.Unlock()
		}
		return err
	}
	if len(usage) > 0 {
		if err := j.runner.client.SendSteps(ctx, j.job.ID, StepsRequest{Attempt: j.job.Attempt, Steps: []Step{}, Usage: usage}); err != nil {
			if isPermanentClientError(err) {
				j.stateMu.Lock()
				j.sentUsage = usage
				j.stateMu.Unlock()
				return nil
			}
			return err
		}
		j.stateMu.Lock()
		j.sentUsage = usage
		j.stateMu.Unlock()
	}
	return nil
}

func (j *runningJob) touchSessionDir() {
	projID := homeID(j.job)
	if projID == "" {
		return
	}
	now := j.runner.now()
	homeDir := filepath.Join(j.runner.stateDir, "sessions", projID, "home")
	if st, err := os.Stat(homeDir); err == nil && st.IsDir() {
		_ = os.Chtimes(homeDir, now, now)
	}
	slug := program.ProgramSlug(j.job.Program)
	if slug == "" {
		return
	}
	dir := filepath.Join(j.runner.stateDir, "sessions", projID, slug)
	if st, err := os.Stat(dir); err == nil && st.IsDir() {
		_ = os.Chtimes(dir, now, now)
	}
}

func (j *runningJob) updateWorktreeRecord(finished bool) {
	if j.job.Repo == nil {
		return
	}
	wtKey := j.worktreeKey()
	j.stateMu.Lock()
	rec := worktreeRecord{
		IssueID:       j.job.Issue.ID,
		IssueKey:      j.job.Issue.Key,
		FormerKeys:    slices.Clone(j.job.Issue.FormerKeys),
		WorktreeKey:   wtKey,
		ProjectID:     homeID(j.job),
		RepoID:        repo.RepoIdentity(j.job.Repo.GitHubID, j.job.Repo.Name),
		RepoName:      j.job.Repo.Name,
		Branch:        j.job.Repo.Branch,
		DefaultBranch: j.job.Repo.DefaultBranch,
		BaseOID:       j.state.BaseOID,
		RemoteOID:     j.state.RemoteOID,
		PushedHeadSHA: j.state.PushedHeadSHA,
		LastJobID:     j.job.ID,
		Review:        j.isReadOnly(),
	}
	if j.state.Session != "" {
		rec.Transcripts = []transcriptRef{{Program: j.job.Program, SessionID: j.state.Session, Home: homeID(j.job)}}
	}
	if finished {
		rec.FinishedAt = j.runner.now().UnixMilli()
		if !j.isReadOnly() {
			checkCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			unpushed, reason, _ := j.runner.repo.CheckUnpushedFor(checkCtx, rec.RepoName, rec.IssueID, rec.IssueKey, rec.storageKey(), rec.Branch, rec.DefaultBranch, rec.BaseOID, rec.RemoteOID, rec.FormerKeys)
			if unpushed {
				rec.UnpushedReason = reason
				rec.UnpushedCommits = j.runner.repo.CountUnpushedCommitsFor(checkCtx, rec.RepoName, rec.IssueID, rec.IssueKey, rec.Branch, rec.DefaultBranch, rec.BaseOID, rec.RemoteOID, rec.FormerKeys)
				if wtPath, pathErr := j.runner.repo.WorktreePath(rec.storageKey()); pathErr == nil {
					if sz, szErr := repo.DirSize(wtPath); szErr == nil && sz >= 0 {
						rec.UnpushedBytes = sz
					}
				}
			}
		}
	}
	j.stateMu.Unlock()
	j.runner.saveWorktreeRecord(rec)
}

func shellUnavailableNotice(progName string, hostnameBlocked, hasRepo, hasBuild, readOnly bool) string {
	if progName != program.Antigravity || !hostnameBlocked {
		return ""
	}
	line1 := "Note: run_command cannot start in this environment (sethostname is not permitted inside a sandbox namespace). Do not call run_command or bypass its sandbox"
	if hasRepo {
		line1 += "; git log, git status, and git grep are unavailable"
		if hasBuild {
			line1 += " (run_build has no .git)"
		}
	}
	line1 += "."
	line2 := "Use read_file, edit_file, and write_file for files"
	if readOnly {
		line2 = "Use read_file for files"
	}
	if hasBuild {
		line2 += ", and run_build for builds, tests, and non-git searches (such as grep or ls)"
	}
	line2 += "."
	return line1 + "\n" + line2 + "\n\n"
}

func (j *runningJob) conflictBranchFallback(wtKey string) (branch, defaultBranch string) {
	if j.job.Repo != nil {
		defaultBranch = j.job.Repo.DefaultBranch
	}
	branch = j.runner.worktreeConflictBranch(wtKey)
	if branch == "" && j.job.Repo != nil {
		branch = cmp.Or(j.job.Repo.BaseBranch, j.job.Repo.DefaultBranch)
	}
	return branch, defaultBranch
}

func conflictPromptPrefix(files []string, branch, defaultBranch string) string {
	source := conflictSourceLabel(branch, defaultBranch)
	return fmt.Sprintf(
		"The runner prepared the merge of %s in the working tree and left HEAD where it was (no MERGE_HEAD; do not run git merge).\n"+
			"Files with conflicts: %s.\n"+
			"Other changed, new, or deleted files in the working tree come from %s and must stay; do not undo them.\n"+
			"Resolve every conflict (a file without markers, such as deleted on one side, binary, mode, file/directory, or rename, still needs a decision) and keep the intended changes; the runner makes the commit.\n\n",
		source,
		formatConflictFiles(files),
		source,
	)
}

const (
	defaultBrainTurnMinDuration  = 3 * time.Minute
	defaultBrainTurnTimeout      = 2 * time.Minute
	defaultBrainTurnMinRemaining = time.Minute
)

func handoverMovePrompt(issueKey string) string {
	return fmt.Sprintf("This agent is being moved to another runner. Write a brief handover note on %s with update_task (handover: done, not_done, where, watch_out) so the next runner can continue from your pushed branch.\nDo not modify repository files, do not call brain_change, and do not commit anything in this turn.",
		issueKey)
}

func handoverOnlyPrompt(issueKey string) string {
	return fmt.Sprintf("An open question is waiting for a person on %s. Write a brief handover note on %s with update_task (handover: done, not_done, where, watch_out) so the next attempt can continue smoothly after the answer.\nDo not modify repository files, do not call brain_change, and do not commit anything in this turn.",
		issueKey, issueKey)
}

func closingTurnPrompt(issueKey string) string {
	if issueKey == "" {
		return "Before finishing, answer the brain question: \"What would have saved you time?\"\nYou may make at most 3 changes with brain_change (new note, corrected note, removed note, or rule in the core), explaining why (and naming an issue in this project when it came from one). Rules: keep only what is not in the code, the wiki or the issue; keep what holds, not what happened; name files or commands so the next job can check them; correct or remove wrong/old notes instead of adding a second note beside them; propose shared knowledge for the project wiki; never store secrets.\nDo not modify repository files or commit anything in this turn."
	}
	return fmt.Sprintf("Before finishing, leave a handover note on %s with update_task (handover: done, not_done, where, watch_out).\nThen answer the brain question: \"What would have saved you time?\"\nYou may make at most 3 changes with brain_change (new note, corrected note, removed note, or rule in the core), each naming %s and why. Rules: keep only what is not in the code, the wiki or the issue; keep what holds, not what happened; name files or commands so the next job can check them; correct or remove wrong/old notes instead of adding a second note beside them; propose shared knowledge for the project wiki; never store secrets.\nDo not modify repository files or commit anything in this turn.",
		issueKey, issueKey)
}

func usageSnapshot(s program.Session) []program.Usage {
	if r, ok := s.(program.UsageReporter); ok {
		return r.UsageSnapshot()
	}
	return nil
}

func mergeUsage(a, b []program.Usage) []program.Usage {
	if len(a) == 0 {
		return b
	}
	if len(b) == 0 {
		return a
	}
	type key struct {
		model  string
		helper bool
	}
	totals := make(map[key]program.Usage, len(a)+len(b))
	order := make([]key, 0, len(a)+len(b))
	add := func(list []program.Usage) {
		for _, u := range list {
			k := key{model: u.Model, helper: u.Helper}
			cur, ok := totals[k]
			if !ok {
				order = append(order, k)
				cur.Model = u.Model
				cur.Helper = u.Helper
			}
			cur.Input += u.Input
			cur.CacheWrite += u.CacheWrite
			cur.CacheRead += u.CacheRead
			cur.Output += u.Output
			totals[k] = cur
		}
	}
	add(a)
	add(b)
	out := make([]program.Usage, 0, len(order))
	for _, k := range order {
		out = append(out, totals[k])
	}
	return out
}

func usageDelta(before, after []program.Usage) program.Usage {
	var b, a program.Usage
	for _, u := range before {
		b.Input += u.Input
		b.CacheWrite += u.CacheWrite
		b.CacheRead += u.CacheRead
		b.Output += u.Output
	}
	for _, u := range after {
		a.Input += u.Input
		a.CacheWrite += u.CacheWrite
		a.CacheRead += u.CacheRead
		a.Output += u.Output
	}
	return program.Usage{
		Input:      max(0, a.Input-b.Input),
		CacheWrite: max(0, a.CacheWrite-b.CacheWrite),
		CacheRead:  max(0, a.CacheRead-b.CacheRead),
		Output:     max(0, a.Output-b.Output),
	}
}

func shortOID(oid string) string {
	if len(oid) > 7 {
		return oid[:7]
	}
	return oid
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

func (j *runningJob) lockCodexDir(dir string) {
	if dir == "" {
		return
	}
	clean := filepath.Clean(dir)
	j.ownerMu.Lock()
	_, already := j.codexDirLocks[clean]
	pending := j.codexPendingLock
	j.ownerMu.Unlock()
	if already {
		if pending != nil {
			j.ownerMu.Lock()
			if j.codexPendingLock == pending {
				j.codexPendingLock = nil
			}
			j.ownerMu.Unlock()
			pending.Unlock()
		}
		return
	}
	var tempPending *repo.FileLock
	if pending == nil {
		if fl, err := repo.LockFileShared(codexPendingLockPath(j.runner.stateDir)); err == nil {
			tempPending = fl
		}
	}
	dirLock, err := repo.LockFileShared(codexLockPath(j.runner.stateDir, clean))
	if err == nil {
		j.ownerMu.Lock()
		if j.codexDirLocks == nil {
			j.codexDirLocks = make(map[string]*repo.FileLock)
		}
		j.codexDirLocks[clean] = dirLock
		if j.codexPendingLock == pending {
			j.codexPendingLock = nil
		}
		j.ownerMu.Unlock()
		if pending != nil {
			pending.Unlock()
		}
	}
	if tempPending != nil {
		tempPending.Unlock()
	}
}

func (j *runningJob) releaseResourceLocks() {
	j.ownerMu.Lock()
	repoLock := j.repoUseLock
	projLock := j.projLock
	codexPending := j.codexPendingLock
	codexDirs := j.codexDirLocks
	j.repoUseLock = nil
	j.projLock = nil
	j.codexPendingLock = nil
	j.codexDirLocks = nil
	j.ownerMu.Unlock()

	if codexPending != nil {
		codexPending.Unlock()
	}
	for _, fl := range codexDirs {
		fl.Unlock()
	}
	tbl := ownerTableLockPath(j.runner.stateDir)
	if projLock != nil {
		repo.ReleaseOwnerLock(tbl, projLock)
	}
	if repoLock != nil {
		repo.ReleaseOwnerLock(tbl, repoLock)
	}
}

func (j *runningJob) commitCoauthor() string {
	if !j.job.Project.Coauthor {
		return ""
	}
	return repo.ProgramCoauthor(j.job.Program)
}

func isUnmarkedOnlyConflict(err error) bool {
	var confErr *repo.ConflictError
	return errors.As(err, &confErr) && len(confErr.MarkerFiles) == 0 && len(confErr.UnmarkedFiles) > 0
}

func (j *runningJob) sendConflictTurn(session program.Session, err error) bool {
	if reason, _ := j.stopInfo(); reason != stopNone || j.currentDeadline().Sub(j.runner.now()) < 30*time.Second {
		return false
	}
	wtKey := j.worktreeKey()
	secondParent, files := j.runner.worktreeConflicts(wtKey)
	branch, defaultBranch := j.conflictBranchFallback(wtKey)
	var confErr *repo.ConflictError
	var unmarked []string
	unmarkedOnly := false
	prompt := conflictTurnPrompt(j.job.Issue.Key, branch, defaultBranch, files)
	stepTitle := "Conflict turn started"
	stepBody := strings.Join(files, ", ")
	if errors.As(err, &confErr) && len(confErr.UnmarkedFiles) > 0 {
		unmarked = confErr.UnmarkedFiles
		unmarkedOnly = len(confErr.MarkerFiles) == 0
		prompt = conflictTurnPromptFor(j.job.Issue.Key, branch, defaultBranch, files, confErr.MarkerFiles, unmarked)
		stepTitle = "Conflict decision requested"
		stepBody = strings.Join(confErr.Files, ", ")
	}
	sendCtx, sendCancel := context.WithTimeout(j.ctx, 15*time.Second)
	_, sendErr := session.Send(sendCtx, prompt)
	sendCancel()
	if sendErr != nil {
		return false
	}
	// Unmarked-only questions are already bounded per second parent by conflictAsked,
	// so they do not consume the marker-repair turn counter.
	if !unmarkedOnly {
		j.conflictTurns++
	}
	if len(unmarked) > 0 {
		j.markConflictPending(secondParent, unmarked)
	}
	j.recordStep(StepStatus, stepTitle, stepBody, j.runner.now(), 0)
	return true
}

func (j *runningJob) conflictAskedFor(secondParent string) []string {
	j.stateMu.Lock()
	defer j.stateMu.Unlock()
	if len(j.conflictAsked) == 0 || j.conflictAskedParent != secondParent {
		return nil
	}
	out := make([]string, 0, len(j.conflictAsked))
	for f := range j.conflictAsked {
		out = append(out, f)
	}
	return out
}

func (j *runningJob) markConflictPending(secondParent string, files []string) {
	j.stateMu.Lock()
	defer j.stateMu.Unlock()
	if j.conflictPending == nil || j.conflictPendingParent != secondParent {
		j.conflictPendingParent = secondParent
		j.conflictPending = make(map[string]bool, len(files))
	}
	for _, f := range files {
		j.conflictPending[f] = true
	}
}

func (j *runningJob) promoteConflictAsked(secondParent string) {
	j.stateMu.Lock()
	defer j.stateMu.Unlock()
	if secondParent == "" || len(j.conflictPending) == 0 || j.conflictPendingParent != secondParent {
		return
	}
	if j.conflictAsked == nil || j.conflictAskedParent != secondParent {
		j.conflictAskedParent = secondParent
		j.conflictAsked = make(map[string]bool, len(j.conflictPending))
	}
	for f := range j.conflictPending {
		j.conflictAsked[f] = true
	}
	j.conflictPendingParent = ""
	j.conflictPending = nil
}

func (j *runningJob) clearConflictPending(secondParent string) {
	j.stateMu.Lock()
	defer j.stateMu.Unlock()
	if secondParent == "" || j.conflictPendingParent == secondParent {
		j.conflictPendingParent = ""
		j.conflictPending = nil
	}
}

func (j *runningJob) clearConflictAsked(secondParent string) {
	j.stateMu.Lock()
	defer j.stateMu.Unlock()
	if secondParent == "" || j.conflictAskedParent == secondParent {
		j.conflictAskedParent = ""
		j.conflictAsked = nil
	}
	if secondParent == "" || j.conflictPendingParent == secondParent {
		j.conflictPendingParent = ""
		j.conflictPending = nil
	}
}

func (j *runningJob) recordKeptConflictFiles(files []string) {
	j.stateMu.Lock()
	defer j.stateMu.Unlock()
	for _, f := range files {
		if !slices.Contains(j.keptConflictFiles, f) {
			j.keptConflictFiles = append(j.keptConflictFiles, f)
		}
	}
}

func (j *runningJob) keptConflictDetail() string {
	j.stateMu.Lock()
	files := slices.Clone(j.keptConflictFiles)
	j.stateMu.Unlock()
	if len(files) == 0 {
		return ""
	}
	return "Kept unchanged conflict files: " + formatKeptConflictFiles(files)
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
