package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/emresimseeek/kura/internal/config"
	"github.com/emresimseeek/kura/internal/github"
	"github.com/emresimseeek/kura/internal/github/githubtest"
	"github.com/emresimseeek/kura/internal/service"
	"github.com/emresimseeek/kura/internal/store"
)

const (
	simReleaseName = "v1.0.0"
	maxSavedCalls  = 64
)

var errSimServerCrash = errors.New("simulated server crash")

// simMu serializes simulations inside one process because store and service
// determinism hooks are process-global.
var simMu sync.Mutex

// RunResult captures everything produced by one simulation run.
type RunResult struct {
	Scenario     Scenario      `json:"scenario"`
	Records      []Record      `json:"records"`
	Violation    *Violation    `json:"violation,omitempty"`
	FullHash     string        `json:"full_hash"`
	PortableHash string        `json:"portable_hash"`
	EventsRun    int           `json:"events_run"`
	Merges       int           `json:"merges"`
	Elapsed      time.Duration `json:"elapsed"`
}

func (r RunResult) EventsPerMin() float64 {
	if r.Elapsed <= 0 {
		return 0
	}
	return float64(r.EventsRun) / r.Elapsed.Minutes()
}

type simIssue struct {
	id  string
	key string
}

type simAgent struct {
	id   string
	name string
}

type simPR struct {
	number        int64
	issueID       string
	issueKey      string
	branch        string
	headSHA       string
	authorID      string
	mergedMainRev int
	cleanMergeOf  map[string]string
	ciSuites      map[string]int64
	ciRuns        map[string]int64
	checkedMerged bool
}

type savedRunnerCall struct {
	label string
	fn    func(ctx context.Context, w *world) (string, string)
}

type jobAttempt struct {
	jobID   string
	attempt int64
}

type sentMessage struct {
	commentID   string
	inputID     string
	inputKind   string
	sentEventID string
	issueID     string
	issueKey    string
	fromAgentID string
	fromHuman   bool
	toAgentID   string
	jobID       string
	sentAtMS    int64
	resolved    bool
}

type world struct {
	cfg      Config
	sCfg     config.Config
	dir      string
	db       *store.DB
	closeDB  func()
	svc      *service.Service
	fake     *githubtest.Fake
	app      *githubtest.App
	repo     *githubtest.Repo
	ghClient *github.Client
	instID   int64

	owner     service.Actor
	wsID      string
	projectID string
	repoID    string
	runner    service.RunnerActor
	agents    []simAgent // index 0 is lead (top agent and reviewer)
	issues    []simIssue
	running   []service.RunnerJob
	prs       []*simPR
	prByIssue map[string]*simPR

	mainRev          int
	mainRevBySHA     map[string]int
	commitSeq        int
	releaseDone      bool
	ciSeen           map[string]int64 // head -> when it was first without a result
	merges           int
	instanceSeq      int
	instanceName     string
	signedOut        bool
	sentCalls        []savedRunnerCall
	delayedCalls     []savedRunnerCall
	sentMessages     []sentMessage
	endedAttempts    map[jobAttempt]bool
	pendingViolation *Violation
	records          []Record
	restoreSvcClock  func()
	restoreChecks    []func()
}

func ptr[T any](v T) *T { return &v }

// RunSeed generates a scenario from cfg.Seed and runs it.
func RunSeed(ctx context.Context, cfg Config) (RunResult, error) {
	return RunScenario(ctx, Generate(cfg))
}

// RunScenario runs an explicit list of events against real internal/service on
// SQLite (or PostgreSQL when Config.Dialect == "postgres") with deterministic
// clock, IDs, randomness, and githubtest.
func RunScenario(ctx context.Context, sc Scenario) (RunResult, error) {
	res, _, err := runScenario(ctx, sc, false)
	return res, err
}

func runScenario(ctx context.Context, sc Scenario, wantTables bool) (RunResult, map[string][]string, error) {
	return runScenarioWith(ctx, sc, wantTables, nil)
}

func runScenarioWith(ctx context.Context, sc Scenario, wantTables bool, afterStep func(context.Context, *world, int, Event) error) (RunResult, map[string][]string, error) {
	simMu.Lock()
	defer simMu.Unlock()

	start := time.Now()
	sc.Config = normalizeConfig(sc.Config)

	w, err := newWorld(ctx, sc.Config)
	if err != nil {
		return RunResult{}, nil, err
	}
	defer w.close()

	res := RunResult{
		Scenario: sc,
		Records:  make([]Record, 0, len(sc.Events)),
	}
	for i, ev := range sc.Events {
		if err := ctx.Err(); err != nil {
			return RunResult{}, nil, err
		}
		rec, err := w.step(ctx, i, ev)
		if err != nil {
			return RunResult{}, nil, fmt.Errorf("step %d (%s): %w", i, ev.Kind, err)
		}
		res.Records = append(res.Records, rec)
		res.EventsRun++

		if afterStep != nil {
			if err := afterStep(ctx, w, i, ev); err != nil {
				return RunResult{}, nil, fmt.Errorf("afterStep %d (%s): %w", i, ev.Kind, err)
			}
		}

		viol, err := w.checkAllRules(ctx, i)
		if err != nil {
			return RunResult{}, nil, fmt.Errorf("check rules after step %d: %w", i, err)
		}
		if viol != nil {
			res.Violation = viol
			break
		}
	}

	fullHash, portableHash, tables, err := snapshotDB(ctx, w.db)
	if err != nil {
		return RunResult{}, nil, fmt.Errorf("snapshot db: %w", err)
	}
	res.FullHash = fullHash
	res.PortableHash = portableHash
	res.Merges = w.merges
	res.Elapsed = time.Since(start)
	if !wantTables {
		tables = nil
	}
	return res, tables, nil
}

func newWorld(ctx context.Context, cfg Config) (*world, error) {
	fake := githubtest.New()
	idGen := newDetIDGen(cfg.Seed, fake.Now)
	rng := newDetRand(cfg.Seed)

	var restores []func()
	undoAll := func() {
		for i := len(restores) - 1; i >= 0; i-- {
			restores[i]()
		}
	}
	restores = append(restores,
		store.SetClock(fake.Now),
		store.SetNewID(idGen.Next),
		service.SetRandReader(rng),
	)

	dir, err := os.MkdirTemp("", "kura-sim-")
	if err != nil {
		undoAll()
		return nil, err
	}
	db, closeDB, err := openSimDB(ctx, cfg, dir, fake.Now().UnixMilli())
	if err != nil {
		os.RemoveAll(dir)
		undoAll()
		return nil, err
	}

	sCfg := config.Config{
		DataDir:              dir,
		BaseURL:              "https://kura.test",
		MaxUploadBytes:       1 << 20,
		SecretKey:            simSecretKey(cfg.Seed),
		AllowPrivateWebhooks: true,
		BackupKeep:           1,
	}
	svc, restoreClock, err := newSimService(db, sCfg, fake)
	if err != nil {
		closeDB()
		os.RemoveAll(dir)
		undoAll()
		return nil, err
	}

	w := &world{
		cfg:             cfg,
		sCfg:            sCfg,
		dir:             dir,
		db:              db,
		closeDB:         closeDB,
		svc:             svc,
		fake:            fake,
		prByIssue:       map[string]*simPR{},
		ciSeen:          map[string]int64{},
		mainRevBySHA:    map[string]int{},
		endedAttempts:   map[jobAttempt]bool{},
		instanceSeq:     1,
		instanceName:    "sim-runner-1",
		restoreSvcClock: restoreClock,
		restoreChecks:   restores,
	}
	if err := w.bootstrap(ctx); err != nil {
		w.close()
		return nil, err
	}
	return w, nil
}

func newSimService(db *store.DB, sCfg config.Config, fake *githubtest.Fake) (*service.Service, func(), error) {
	svc, err := service.New(db, sCfg, slog.New(slog.NewTextHandler(io.Discard, nil)), "sim")
	if err != nil {
		return nil, nil, err
	}
	restoreClock := svc.SetClock(fake.Now)
	svc.SetPollTimeout(time.Millisecond)
	svc.HTTP = fake.Client()
	return svc, restoreClock, nil
}

func (w *world) restartServer() error {
	if w.svc != nil {
		w.svc.Shutdown()
	}
	if w.restoreSvcClock != nil {
		w.restoreSvcClock()
		w.restoreSvcClock = nil
	}
	svc, restoreClock, err := newSimService(w.db, w.sCfg, w.fake)
	if err != nil {
		return err
	}
	w.svc = svc
	w.restoreSvcClock = restoreClock
	return nil
}

func (w *world) close() {
	if w.svc != nil {
		w.svc.Shutdown()
	}
	if w.restoreSvcClock != nil {
		w.restoreSvcClock()
	}
	if w.closeDB != nil {
		w.closeDB()
	}
	_ = os.RemoveAll(w.dir)
	for i := len(w.restoreChecks) - 1; i >= 0; i-- {
		w.restoreChecks[i]()
	}
}

func (w *world) bootstrap(ctx context.Context) error {
	now := w.fake.Now().UnixMilli()
	ownerID := store.NewID()
	if err := w.db.Q().Insert(ctx, "users",
		"id, kind, email, email_verified_at, name, locale, time_zone, is_admin, created_at, updated_at",
		ownerID, "human", "owner@example.com", now, "Olga Owner", "en", "UTC", true, now, now,
	); err != nil {
		return fmt.Errorf("create owner: %w", err)
	}
	w.owner = service.Actor{UserID: ownerID, Name: "Olga Owner", Kind: "human", Via: "web", SessionID: "sim-session"}

	ws, err := w.svc.CreateWorkspace(ctx, w.owner, service.WorkspaceInput{Name: ptr("Sim Works")})
	if err != nil {
		return fmt.Errorf("create workspace: %w", err)
	}
	w.wsID = ws.ID

	proj, err := w.svc.CreateProject(ctx, w.owner, w.wsID, service.ProjectInput{Name: ptr("Sim"), Key: ptr("SIM")})
	if err != nil {
		return fmt.Errorf("create project: %w", err)
	}
	w.projectID = proj.ID

	code, err := w.svc.CreateRunnerCode(ctx, w.owner)
	if err != nil {
		return fmt.Errorf("create runner code: %w", err)
	}
	paired, err := w.svc.PairRunner(ctx, service.PairRunnerInput{
		Code: code.Code, Name: "SimBox", Platform: "linux/amd64", Version: "2.6.0",
	}, "192.0.2.1")
	if err != nil {
		return fmt.Errorf("pair runner: %w", err)
	}
	ra, err := w.svc.RunnerActor(ctx, paired.Token, "192.0.2.1")
	if err != nil {
		return fmt.Errorf("runner actor: %w", err)
	}
	w.runner = ra
	if _, err := w.svc.PollRunner(ctx, w.runner, w.pollInput(0)); err != nil {
		return fmt.Errorf("initial poll: %w", err)
	}

	// Connect GitHub App and repository through real service methods.
	form, cookie, err := w.svc.StartGitApp(ctx, w.owner, w.wsID, service.GitAppInput{Organization: "sim-works"})
	if err != nil {
		return fmt.Errorf("start git app: %w", err)
	}
	actionURL, err := url.Parse(form.Action)
	if err != nil {
		return fmt.Errorf("parse git app action URL: %w", err)
	}
	state := actionURL.Query().Get("state")
	ghCode, app := w.fake.Code("sim-works", form.Manifest)
	installURL, err := w.svc.FinishGitApp(ctx, w.owner, state, ghCode, cookie)
	if err != nil {
		return fmt.Errorf("finish git app: %w", err)
	}
	parsedInstall, err := url.Parse(installURL)
	if err != nil {
		return fmt.Errorf("parse git app install URL: %w", err)
	}
	accountID := parsedInstall.Query().Get("state")

	w.repo = w.fake.NewRepo("sim-works/app", true)
	w.mainRevBySHA[w.repo.BranchHead("main")] = 0
	w.app = app
	w.instID = app.Install(w.repo)
	if _, err := w.svc.GitAppInstalled(ctx, w.owner, accountID, w.instID); err != nil {
		return fmt.Errorf("git app installed: %w", err)
	}
	ghApp, err := w.fake.API().App(app.ID(), app.ClientID(), app.Key())
	if err != nil {
		return fmt.Errorf("fake github app client: %w", err)
	}
	w.ghClient = ghApp.Client(w.instID)

	link, err := w.svc.ConnectProjectRepo(ctx, w.owner, w.projectID, service.ProjectRepoInput{
		AccountID:  accountID,
		ExternalID: w.repo.ID(),
	})
	if err != nil {
		return fmt.Errorf("connect repo: %w", err)
	}
	w.repoID = link.RepoID

	leadRes, err := w.svc.CreateQuickTeamAgent(ctx, w.owner, w.projectID, service.QuickTeamAgentInput{Program: "codex", Name: ptr("Lead")})
	if err != nil {
		return fmt.Errorf("create lead: %w", err)
	}
	w.agents = append(w.agents, simAgent{id: leadRes.Node.AgentID, name: "Lead"})
	for i := range w.cfg.Workers {
		name := fmt.Sprintf("Worker %d", i+1)
		workerRes, err := w.svc.CreateQuickTeamAgent(ctx, w.owner, w.projectID, service.QuickTeamAgentInput{Program: "codex", Name: ptr(name)})
		if err != nil {
			return fmt.Errorf("create %s: %w", name, err)
		}
		w.agents = append(w.agents, simAgent{id: workerRes.Node.AgentID, name: name})
	}

	if _, err := w.svc.UpdateProject(ctx, w.owner, w.projectID, service.ProjectInput{
		AgentsMerge:  ptr(w.cfg.MergeMode),
		AgentsFollow: ptr(w.cfg.FollowMode),
		AgentsRights: ptr("full"),
	}); err != nil {
		return fmt.Errorf("update project team settings: %w", err)
	}
	if _, err := w.svc.CreateRelease(ctx, w.owner, w.projectID, service.ReleaseInput{Name: ptr(simReleaseName)}); err != nil {
		return fmt.Errorf("create release: %w", err)
	}
	for i := range w.cfg.Issues {
		is, err := w.svc.CreateIssue(ctx, w.owner, w.projectID, service.IssueInput{
			Title: ptr(fmt.Sprintf("Simulated issue %d", i+1)),
		})
		if err != nil {
			return fmt.Errorf("create issue %d: %w", i+1, err)
		}
		w.issues = append(w.issues, simIssue{id: is.ID, key: is.Key})
	}
	return nil
}

func (w *world) issueKey(issueID string) string {
	for _, is := range w.issues {
		if is.id == issueID {
			return is.key
		}
	}
	return issueID
}

func (w *world) saveSentCall(label string, fn func(ctx context.Context, w *world) (string, string)) {
	w.sentCalls = append(w.sentCalls, savedRunnerCall{label: label, fn: fn})
	if len(w.sentCalls) > maxSavedCalls {
		w.sentCalls = w.sentCalls[len(w.sentCalls)-maxSavedCalls:]
	}
}

func (w *world) queueDelayedCall(label string, fn func(ctx context.Context, w *world) (string, string)) {
	w.delayedCalls = append(w.delayedCalls, savedRunnerCall{label: label, fn: fn})
	if len(w.delayedCalls) > maxSavedCalls {
		w.delayedCalls = w.delayedCalls[len(w.delayedCalls)-maxSavedCalls:]
	}
}

func (w *world) pollInput(free int) service.RunnerPollInput {
	running := make([]service.RunnerRunningRef, 0, len(w.running))
	for _, j := range w.running {
		running = append(running, service.RunnerRunningRef{Job: j.ID, Attempt: j.Attempt})
	}
	return service.RunnerPollInput{
		Instance: w.instanceName,
		Version:  "2.6.0",
		Platform: "linux/amd64",
		Programs: map[string]service.RunnerProgram{"codex": {Version: "1.0", SignedIn: !w.signedOut}},
		Running:  running,
		Free:     free,
	}
}

func (w *world) actorForJob(ctx context.Context, j service.RunnerJob) (service.Actor, error) {
	var keyID string
	if err := w.db.Q().Get(ctx, &keyID, `SELECT key_id FROM agent_jobs WHERE id = ?`, j.ID); err != nil {
		return service.Actor{}, err
	}
	return service.Actor{
		UserID:       j.Agent.ID,
		Kind:         "agent",
		KeyID:        keyID,
		AgentID:      j.Agent.ID,
		JobID:        j.ID,
		JobProjectID: j.Project.ID,
		JobIssueID:   j.Issue.ID,
		Via:          "mcp",
		Scopes:       []string{service.ScopeRead, service.ScopeWrite},
	}, nil
}

func (w *world) removeRunning(jobID string) {
	w.running = slices.DeleteFunc(w.running, func(j service.RunnerJob) bool { return j.ID == jobID })
}

func (w *world) openPRs() []*simPR {
	out := make([]*simPR, 0, len(w.prs))
	for _, pr := range w.prs {
		if w.repo.MergedMethod(pr.number) == "" {
			out = append(out, pr)
		}
	}
	return out
}

func (w *world) jobsWithReason(reason string) []service.RunnerJob {
	out := []service.RunnerJob{}
	for _, j := range w.running {
		if j.Reason == reason {
			out = append(out, j)
		}
	}
	return out
}

func (w *world) setPendingViolation(v *Violation) {
	if w.pendingViolation == nil {
		w.pendingViolation = v
	}
}

func (w *world) hasSentInput(inputID string) bool {
	if inputID == "" {
		return false
	}
	for _, m := range w.sentMessages {
		if m.inputID == inputID {
			return true
		}
	}
	return false
}

func (w *world) hasSentComment(commentID string) bool {
	if commentID == "" {
		return false
	}
	for _, m := range w.sentMessages {
		if m.commentID == commentID {
			return true
		}
	}
	return false
}

func (w *world) callRunnerEnd(ctx context.Context, jobID string, endIn service.RunnerEndInput) error {
	err := w.svc.RunnerEnd(ctx, w.runner, jobID, endIn)
	if err == nil {
		w.endedAttempts[jobAttempt{jobID: jobID, attempt: endIn.Attempt}] = true
	}
	return err
}

func (w *world) trackCommentInputs(ctx context.Context, commentID, issueID, issueKey, authorID string, sentAtMS int64) error {
	var rows []struct {
		ID      string `db:"id"`
		Kind    string `db:"kind"`
		JobID   string `db:"job_id"`
		ToAgent string `db:"to_agent_id"`
		EventID string `db:"event_id"`
	}
	if err := w.db.Q().Select(ctx, &rows, `SELECT inp.id, inp.kind, inp.job_id, COALESCE(j.agent_id, '') AS to_agent_id, e.id AS event_id
		FROM agent_job_inputs inp
		JOIN agent_jobs j ON j.id = inp.job_id
		JOIN events e ON e.id = inp.event_id
		WHERE e.issue_id = ? AND inp.kind IN ('comment', 'mentioned')
			AND (
				(e.kind = 'comment.created' AND COALESCE(e.new_value, '') = ?)
				OR (e.kind = 'mentioned' AND EXISTS (
					SELECT 1 FROM notifications n WHERE n.event_id = e.id AND COALESCE(n.comment_id, '') = ?
				))
			)
		ORDER BY inp.id`, issueID, commentID, commentID); err != nil {
		return err
	}
	for _, r := range rows {
		if w.hasSentInput(r.ID) {
			continue
		}
		w.sentMessages = append(w.sentMessages, sentMessage{
			commentID:   commentID,
			inputID:     r.ID,
			inputKind:   r.Kind,
			sentEventID: r.EventID,
			issueID:     issueID,
			issueKey:    issueKey,
			fromAgentID: authorID,
			fromHuman:   true,
			toAgentID:   r.ToAgent,
			jobID:       r.JobID,
			sentAtMS:    sentAtMS,
		})
	}
	return nil
}

func (w *world) lookupAgentMessagedEventID(ctx context.Context, issueID, actorID, toAgentID string, atMS int64) (string, error) {
	var id string
	err := w.db.Q().Get(ctx, &id, `SELECT id FROM events
		WHERE issue_id = ? AND kind = 'agent.messaged'
			AND COALESCE(actor_id, '') = ? AND COALESCE(new_value, '') = ? AND created_at = ?
		ORDER BY id DESC LIMIT 1`, issueID, actorID, toAgentID, atMS)
	if store.NotFound(err) {
		return "", nil
	}
	return id, err
}

func (w *world) recordPush(ctx context.Context, issueID string, prNum int64, sha, agentID string, jobID *string) error {
	return w.db.Q().Exec(ctx,
		`INSERT INTO agent_job_pushes (issue_id, repo_id, pr_number, head_sha, agent_id, job_id, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		issueID, w.repoID, prNum, sha, agentID, jobID, w.fake.Now().UnixMilli(),
	)
}

func resultOf(err error) (string, string) {
	if err == nil {
		return "ok", ""
	}
	if errors.Is(err, errSimServerCrash) {
		return "err:sim_crash", err.Error()
	}
	_, code, msg := service.StatusOf(err)
	if code == "internal" {
		return "err:internal", err.Error()
	}
	return "err:" + code, msg
}

func (w *world) step(ctx context.Context, idx int, ev Event) (Record, error) {
	rec := Record{Step: idx, Event: ev, AtMS: w.fake.Now().UnixMilli()}
	if err := w.reportCI(ctx); err != nil {
		return rec, err
	}
	var err error
	switch ev.Kind {
	case EventAssign:
		rec.Result, rec.Detail = w.doAssign(ctx, ev)
	case EventMessage:
		rec.Result, rec.Detail = w.doMessage(ctx, idx, ev)
	case EventJobTake:
		rec.Result, rec.Detail, err = w.doJobTake(ctx, ev.Mode)
	case EventJobEnd:
		rec.Result, rec.Detail = w.doJobEnd(ctx, idx, ev)
	case EventCommit:
		rec.Result, rec.Detail, err = w.doCommit(ctx, idx, ev)
	case EventChecksGreen, EventChecksRed:
		rec.Result, rec.Detail = w.doChecks(ev, ev.Kind == EventChecksGreen)
		if rec.Result == "ok" {
			err = w.checkWebhook(ctx)
		}
	case EventVerdict:
		rec.Result, rec.Detail = w.doVerdict(ctx, idx, ev)
	case EventMerge:
		rec.Result, rec.Detail = w.doMerge(ctx, ev)
	case EventHold:
		rec.Result, rec.Detail = w.doHold(ctx, idx, ev)
	case EventRelease:
		rec.Result, rec.Detail = w.doRelease(ctx)
	case EventReadGit:
		rec.Result, rec.Detail, err = w.doReadGit(ctx, true)
	case EventTimePasses:
		w.fake.Pass(time.Duration(max(ev.Minutes, 1)) * time.Minute)
		if err := w.reportCI(ctx); err != nil {
			return rec, err
		}
		rec.Result, rec.Detail, err = w.doTimePasses(ctx)
	case EventServerCrash:
		rec.Result, rec.Detail, err = w.doServerCrash(ctx, idx, ev)
	case EventRunnerCrash:
		rec.Result, rec.Detail = w.doRunnerCrash(ctx, idx, ev)
	case EventDupAnswer:
		rec.Result, rec.Detail = w.doDupAnswer(ctx, ev)
	case EventLateAnswer:
		rec.Result, rec.Detail = w.doLateAnswer(ctx, ev)
	case EventLimit:
		rec.Result, rec.Detail = w.doLimit(ctx, ev)
	case EventPerson:
		rec.Result, rec.Detail = w.doPerson(ctx, idx, ev)
	default:
		return rec, fmt.Errorf("unknown event kind %q", ev.Kind)
	}
	if err != nil {
		return rec, err
	}
	w.records = append(w.records, rec)
	return rec, nil
}

func (w *world) doAssign(ctx context.Context, ev Event) (string, string) {
	is := w.issues[ev.Issue%len(w.issues)]
	target := w.agents[ev.Agent%len(w.agents)]
	actor := w.owner
	if ev.From == 0 {
		for _, j := range w.running {
			if j.Agent.ID == w.agents[0].id && j.Issue.ID == is.id {
				if a, err := w.actorForJob(ctx, j); err == nil {
					actor = a
				}
				break
			}
		}
	}
	_, err := w.svc.UpdateIssue(ctx, actor, is.id, service.IssueInput{AssigneeID: &target.id})
	return resultOf(err)
}

func (w *world) doMessage(ctx context.Context, idx int, ev Event) (string, string) {
	is := w.issues[ev.Issue%len(w.issues)]
	target := w.agents[ev.Agent%len(w.agents)]
	text := fmt.Sprintf("Simulated message %d for %s", idx, target.name)
	if ev.From >= 0 {
		sender := w.agents[ev.From%len(w.agents)]
		for _, j := range w.running {
			if j.Agent.ID == sender.id && sender.id != target.id {
				actor, err := w.actorForJob(ctx, j)
				if err != nil {
					return resultOf(err)
				}
				sentAt := w.fake.Now().UnixMilli()
				out, err := w.svc.MessageAgent(ctx, actor, service.MessageAgentInput{
					Task: is.id,
					To:   target.id,
					Text: text,
				})
				if err != nil {
					return resultOf(err)
				}
				if !out.Queued {
					if strings.TrimSpace(out.Note) == "" {
						w.setPendingViolation(&Violation{
							Rule:      ruleMessageLost,
							IssueKey:  is.key,
							MessageID: out.Comment.ID,
							Reason:    "message was not queued and returned no note telling sender why",
						})
					}
					return "ok", "not_queued"
				}
				var inp struct {
					ID   string `db:"id"`
					Kind string `db:"kind"`
				}
				_ = w.db.Q().Get(ctx, &inp, `SELECT id, kind FROM agent_job_inputs WHERE job_id = ? AND author_id = ? AND kind IN ('agent_message', 'talk_answer') ORDER BY created_at DESC, id DESC LIMIT 1`, out.JobID, sender.id)
				if inp.ID == "" || w.hasSentInput(inp.ID) {
					w.setPendingViolation(&Violation{
						Rule:      ruleMessageLost,
						IssueKey:  is.key,
						JobID:     out.JobID,
						MessageID: out.Comment.ID,
						Reason:    "MessageAgent returned queued=true but no agent_job_inputs row was stored",
					})
					return "ok", "queued_missing_input"
				}
				sentEventID, err := w.lookupAgentMessagedEventID(ctx, is.id, sender.id, target.id, sentAt)
				if err != nil {
					return resultOf(err)
				}
				w.sentMessages = append(w.sentMessages, sentMessage{
					commentID:   out.Comment.ID,
					inputID:     inp.ID,
					inputKind:   inp.Kind,
					sentEventID: sentEventID,
					issueID:     is.id,
					issueKey:    is.key,
					fromAgentID: sender.id,
					toAgentID:   target.id,
					jobID:       out.JobID,
					sentAtMS:    sentAt,
				})
				return "ok", fmt.Sprintf("queued job=%s", out.JobID)
			}
		}
	}
	sentAt := w.fake.Now().UnixMilli()
	cm, err := w.svc.AddComment(ctx, w.owner, is.id, "", text, "")
	if err == nil {
		if tErr := w.trackCommentInputs(ctx, cm.ID, is.id, is.key, w.owner.UserID, sentAt); tErr != nil {
			return resultOf(tErr)
		}
	}
	return resultOf(err)
}

func (w *world) doJobTake(ctx context.Context, mode string) (string, string, error) {
	pollIn := w.pollInput(1)
	out, err := w.svc.PollRunner(ctx, w.runner, pollIn)
	if err != nil {
		res, det := resultOf(err)
		return res, det, nil
	}
	w.saveSentCall("poll", func(ctx context.Context, w *world) (string, string) {
		_, err := w.svc.PollRunner(ctx, w.runner, pollIn)
		return resultOf(err)
	})
	for _, j := range out.Jobs {
		if w.endedAttempts[jobAttempt{jobID: j.ID, attempt: j.Attempt}] {
			w.setPendingViolation(&Violation{
				Rule:     ruleNoDuplicateRun,
				IssueKey: j.Issue.Key,
				JobID:    j.ID,
				Reason:   fmt.Sprintf("PollRunner handed out ended job attempt %d again", j.Attempt),
			})
		}
	}
	if mode == "lost" {
		return "ok", fmt.Sprintf("lost jobs=%d inputs=%d stop=%d git=%d wt=%d",
			len(out.Jobs), len(out.Inputs), len(out.Stop), len(out.GitActions), len(out.WorktreeActions)), nil
	}

	if len(out.Stop) > 0 {
		for _, st := range out.Stop {
			w.removeRunning(st.Job)
		}
	}
	if len(out.Jobs) > 0 {
		existing := map[string]bool{}
		for _, j := range w.running {
			existing[j.ID] = true
		}
		batchSeen := map[string]bool{}
		for _, j := range out.Jobs {
			if existing[j.ID] {
				w.setPendingViolation(&Violation{
					Rule:     ruleNoDuplicateRun,
					IssueKey: j.Issue.Key,
					JobID:    j.ID,
					Reason:   "PollRunner handed out a job that the runner is already running",
				})
			}
			if j.Issue.ID != "" && batchSeen[j.Issue.ID] {
				w.setPendingViolation(&Violation{
					Rule:     ruleNoDuplicateRun,
					IssueKey: j.Issue.Key,
					JobID:    j.ID,
					Reason:   "PollRunner handed out two jobs for the same issue in one poll",
				})
			}
			if j.Issue.ID != "" {
				batchSeen[j.Issue.ID] = true
			}
			w.running = append(w.running, j)
		}
		slices.SortFunc(w.running, func(a, b service.RunnerJob) int {
			return strings.Compare(a.ID, b.ID)
		})
	}
	if mode != "drop_ack" {
		for _, inp := range out.Inputs {
			ids := make([]string, 0, len(inp.Items))
			for _, item := range inp.Items {
				ids = append(ids, item.ID)
			}
			var attempt *int64
			for _, j := range w.running {
				if j.ID == inp.Job {
					attempt = ptr(j.Attempt)
					break
				}
			}
			ack := service.RunnerInputsAck{Attempt: attempt, Delivered: ids}
			jobID := inp.Job
			_ = w.svc.RunnerInputs(ctx, w.runner, jobID, ack)
			w.saveSentCall("inputs:"+jobID, func(ctx context.Context, w *world) (string, string) {
				return resultOf(w.svc.RunnerInputs(ctx, w.runner, jobID, ack))
			})
		}
	}

	var extras []string
	if len(out.Inputs) > 0 {
		if mode == "drop_ack" {
			extras = append(extras, fmt.Sprintf("inputs_unacked=%d", len(out.Inputs)))
		} else {
			extras = append(extras, fmt.Sprintf("inputs=%d", len(out.Inputs)))
		}
	}
	if len(out.Stop) > 0 {
		extras = append(extras, fmt.Sprintf("stop=%d", len(out.Stop)))
	}
	if len(out.GitActions) > 0 {
		outcomes := make([]string, 0, len(out.GitActions))
		for _, act := range out.GitActions {
			outcomes = append(outcomes, w.doGitAction(ctx, act))
		}
		extras = append(extras, "git="+strings.Join(outcomes, ","))
	}
	if len(out.WorktreeActions) > 0 {
		outcomes := make([]string, 0, len(out.WorktreeActions))
		for _, act := range out.WorktreeActions {
			outcomes = append(outcomes, w.doWorktreeAction(ctx, act))
		}
		extras = append(extras, "wt="+strings.Join(outcomes, ","))
	}
	if len(out.Jobs) == 0 {
		if len(extras) > 0 {
			return "ok", strings.Join(extras, " "), nil
		}
		return "skipped:no_job", "", nil
	}
	detail := fmt.Sprintf("job=%s reason=%s issue=%s", out.Jobs[0].ID, out.Jobs[0].Reason, out.Jobs[0].Issue.Key)
	if len(extras) > 0 {
		detail += " " + strings.Join(extras, " ")
	}
	return "ok", detail, nil
}

func (w *world) doGitAction(ctx context.Context, act service.RunnerGitActionRef) string {
	pr := w.prByIssue[act.IssueID]
	curHead := ""
	if act.Branch != "" {
		curHead = w.repo.BranchHead(act.Branch)
	}
	var in service.RunnerGitActionResultInput
	switch {
	case pr == nil || w.repo.MergedMethod(pr.number) != "" || curHead == "":
		in = service.RunnerGitActionResultInput{Status: "missing", Detail: "branch or pull request missing"}
	case act.ExpectedHead != "" && curHead != act.ExpectedHead:
		in = service.RunnerGitActionResultInput{Status: "remote_moved", HeadOID: curHead, Detail: "remote branch moved"}
	default:
		target := act.TargetSHA
		if target == "" {
			target = act.TargetBranch
		}
		if target == "" {
			in = service.RunnerGitActionResultInput{Status: "failed", Detail: "missing target"}
			break
		}
		cmp, err := w.ghClient.CompareCommits(ctx, w.repo.Name(), target, curHead)
		if err != nil {
			in = service.RunnerGitActionResultInput{Status: "failed", Detail: err.Error()}
			break
		}
		if cmp.BehindBy == 0 {
			in = service.RunnerGitActionResultInput{
				Status:    "up_to_date",
				HeadOID:   curHead,
				TargetOID: act.TargetSHA,
			}
			break
		}
		author := act.AuthorName
		if author == "" {
			author = "worker"
		}
		sha := w.repo.MergeBranch(act.Branch, target, author, fmt.Sprintf("Merge %s into %s", act.TargetBranch, act.Branch))
		pr.cleanMergeOf[sha] = curHead
		if act.TargetBranch == "main" {
			if rev, ok := w.mainRevBySHA[act.TargetSHA]; ok && rev > pr.mergedMainRev {
				pr.mergedMainRev = rev
			} else if act.TargetSHA == w.repo.BranchHead("main") {
				pr.mergedMainRev = max(pr.mergedMainRev, w.mainRev)
			}
		}
		pr.headSHA = sha
		w.repo.SetPullHead(pr.number, sha)
		in = service.RunnerGitActionResultInput{
			Status:    "merged",
			HeadOID:   sha,
			TargetOID: act.TargetSHA,
		}
	}
	err := w.svc.RunnerGitActionResult(ctx, w.runner, act.ID, in)
	actID := act.ID
	w.saveSentCall("git_action:"+actID, func(ctx context.Context, w *world) (string, string) {
		return resultOf(w.svc.RunnerGitActionResult(ctx, w.runner, actID, in))
	})
	if err != nil {
		eRes, _ := resultOf(err)
		return fmt.Sprintf("%s:%s(%s)", act.Kind, in.Status, eRes)
	}
	return fmt.Sprintf("%s:%s", act.Kind, in.Status)
}

func (w *world) doWorktreeAction(ctx context.Context, act service.RunnerWorktreeActionRef) string {
	in := service.RunnerWorktreeActionResultInput{OK: true}
	if act.Action == "push" {
		if act.Branch == "" {
			in.OK = false
			in.Detail = "missing branch"
		} else if head := w.repo.BranchHead(act.Branch); head != "" {
			in.HeadSHA = head
		} else {
			in.OK = false
			in.Detail = "branch not found"
		}
	}
	status := "ok"
	if !in.OK {
		status = "failed"
	}
	err := w.svc.RunnerWorktreeActionResult(ctx, w.runner, act.ID, in)
	actID := act.ID
	w.saveSentCall("wt_action:"+actID, func(ctx context.Context, w *world) (string, string) {
		return resultOf(w.svc.RunnerWorktreeActionResult(ctx, w.runner, actID, in))
	})
	if err != nil {
		eRes, _ := resultOf(err)
		return fmt.Sprintf("%s:%s(%s)", act.Action, status, eRes)
	}
	return fmt.Sprintf("%s:%s", act.Action, status)
}

func (w *world) doJobEnd(ctx context.Context, idx int, ev Event) (string, string) {
	if len(w.running) == 0 {
		return "skipped:no_running_job", ""
	}
	j := w.running[ev.Slot%len(w.running)]
	detail := fmt.Sprintf("job=%s reason=%s", j.ID, j.Reason)
	if ev.WithPR && j.Repo != nil && j.Reason != "review" && j.Reason != "merge" && !j.Project.ReadOnly {
		pr, existed := w.prByIssue[j.Issue.ID]
		if !existed {
			branch := j.Repo.Branch
			if branch != "" {
				if w.repo.BranchHead(branch) == "" {
					w.repo.Branch(branch, "main")
				}
				w.commitSeq++
				head := w.repo.CommitWithFiles(branch, "worker", fmt.Sprintf("Work for %s step %d", j.Issue.Key, idx), github.CommitFile{
					SHA:       fmt.Sprintf("blob-%06d", w.commitSeq),
					Filename:  fmt.Sprintf("%s.go", strings.ToLower(j.Issue.Key)),
					Status:    "added",
					Additions: 1,
					Changes:   1,
					Patch:     fmt.Sprintf("@@ -0,0 +1 @@\n+// step %d", idx),
				})
				prIn := service.RunnerPullRequestInput{
					Attempt: j.Attempt,
					Branch:  branch,
					Head:    head,
					Title:   fmt.Sprintf("%s simulated change", j.Issue.Key),
					Body:    fmt.Sprintf("Opened in simulation step %d.", idx),
				}
				out, err := w.svc.RunnerPullRequest(ctx, w.runner, j.ID, prIn)
				jobID := j.ID
				w.saveSentCall("pr:"+jobID, func(ctx context.Context, w *world) (string, string) {
					_, err := w.svc.RunnerPullRequest(ctx, w.runner, jobID, prIn)
					return resultOf(err)
				})
				if err != nil {
					res, det := resultOf(err)
					if res == "err:stopped" {
						w.removeRunning(j.ID)
					}
					return res, detail + " pr:" + det
				}
				pr = &simPR{
					number:        out.Number,
					issueID:       j.Issue.ID,
					issueKey:      j.Issue.Key,
					branch:        branch,
					headSHA:       head,
					authorID:      j.Agent.ID,
					mergedMainRev: w.mainRev,
					cleanMergeOf:  map[string]string{},
					ciSuites:      map[string]int64{},
					ciRuns:        map[string]int64{},
				}
				w.prs = append(w.prs, pr)
				slices.SortFunc(w.prs, func(a, b *simPR) int {
					if a.number < b.number {
						return -1
					}
					if a.number > b.number {
						return 1
					}
					return 0
				})
				w.prByIssue[j.Issue.ID] = pr
				detail += fmt.Sprintf(" pr=#%d", out.Number)
			}
		} else if w.repo.MergedMethod(pr.number) == "" && (j.Reason == "ci" || j.Reason == "review_changes") {
			w.commitSeq++
			head := w.repo.CommitWithFiles(pr.branch, "worker", fmt.Sprintf("Follow-up for %s step %d", pr.issueKey, idx), github.CommitFile{
				SHA:       fmt.Sprintf("blob-%06d", w.commitSeq),
				Filename:  fmt.Sprintf("%s.go", strings.ToLower(pr.issueKey)),
				Status:    "modified",
				Additions: 1,
				Deletions: 1,
				Changes:   2,
				Patch:     fmt.Sprintf("@@ -1 +1 @@\n-// old\n+// step %d", idx),
			})
			w.repo.SetPullHead(pr.number, head)
			pr.headSHA = head
			prIn := service.RunnerPullRequestInput{
				Attempt: j.Attempt,
				Branch:  pr.branch,
				Head:    head,
				Title:   fmt.Sprintf("%s simulated change", pr.issueKey),
				Body:    fmt.Sprintf("Follow-up pushed in simulation step %d.", idx),
			}
			_, err := w.svc.RunnerPullRequest(ctx, w.runner, j.ID, prIn)
			jobID := j.ID
			w.saveSentCall("pr:"+jobID, func(ctx context.Context, w *world) (string, string) {
				_, err := w.svc.RunnerPullRequest(ctx, w.runner, jobID, prIn)
				return resultOf(err)
			})
			if err != nil {
				res, det := resultOf(err)
				if res == "err:stopped" {
					w.removeRunning(j.ID)
				}
				return res, detail + " pr:" + det
			}
			detail += fmt.Sprintf(" push=#%d", pr.number)
		}
	}
	outcome := ev.Outcome
	if outcome == "" {
		outcome = "done"
	}
	// When a non-code work job finishes cleanly without opening a PR, model a
	// normal agent moving the issue to Done rather than silently abandoning it
	// in Todo (silent exits are tested explicitly with Mode: "silent").
	if !ev.WithPR && outcome == "done" && ev.Mode != "delay" && ev.Mode != "silent" &&
		j.Issue.ID != "" && j.Reason != "review" && j.Reason != "merge" && j.Reason != "ci" &&
		j.Reason != "review_changes" && j.Reason != "agent_message" && j.Reason != "lead_stuck" && j.Reason != "lead_waiting" {
		if _, hasPR := w.prByIssue[j.Issue.ID]; !hasPR {
			var doneStatusID string
			if qErr := w.db.Q().Get(ctx, &doneStatusID, `SELECT id FROM statuses WHERE project_id = ? AND category = 'done' ORDER BY rank LIMIT 1`, w.projectID); qErr == nil && doneStatusID != "" {
				if actor, aErr := w.actorForJob(ctx, j); aErr == nil {
					if _, uErr := w.svc.UpdateIssue(ctx, actor, j.Issue.ID, service.IssueInput{StatusID: &doneStatusID}); uErr == nil {
						detail += " closed"
					}
				}
			}
		}
	}
	// A reviewer that finishes says what it found; one that ends without is a fault of
	// the agent, which Mode "silent" plays on purpose.
	if j.Reason == "review" && outcome == "done" && ev.Mode != "silent" {
		detail += w.verdictBeforeEnd(ctx, j)
	}
	endIn := service.RunnerEndInput{
		Attempt: j.Attempt,
		Outcome: outcome,
		Usage:   []service.UsageLine{{Model: "sim", Tokens: service.Tokens{Input: 100}}},
	}
	jobID := j.ID
	endFn := func(ctx context.Context, w *world) (string, string) {
		return resultOf(w.callRunnerEnd(ctx, jobID, endIn))
	}
	if ev.Mode == "delay" {
		w.queueDelayedCall("end:"+jobID+":"+outcome, endFn)
		return "ok", detail + " delayed"
	}
	err := w.callRunnerEnd(ctx, j.ID, endIn)
	w.saveSentCall("end:"+jobID+":"+outcome, endFn)
	if ev.Mode != "lost_reply" || errors.Is(err, errSimServerCrash) {
		if !errors.Is(err, errSimServerCrash) {
			w.removeRunning(j.ID)
		}
	}
	res, det := resultOf(err)
	if ev.Mode == "lost_reply" {
		detail += " lost_reply"
	}
	if det != "" {
		detail += " " + det
	}
	return res, detail
}

func (w *world) doCommit(ctx context.Context, idx int, ev Event) (string, string, error) {
	if ev.Mode == "main" {
		w.mainRev++
		w.commitSeq++
		sha := w.repo.CommitWithFiles("main", "alice", fmt.Sprintf("Advance main %d", w.mainRev), github.CommitFile{
			SHA:       fmt.Sprintf("main-%06d", w.commitSeq),
			Filename:  fmt.Sprintf("main_%d.go", w.mainRev),
			Status:    "added",
			Additions: 1,
			Changes:   1,
			Patch:     fmt.Sprintf("@@ -0,0 +1 @@\n+// main %d", w.mainRev),
		})
		w.mainRevBySHA[sha] = w.mainRev
		return "ok", fmt.Sprintf("main=%s", sha[:12]), nil
	}
	open := w.openPRs()
	if len(open) == 0 {
		return "skipped:no_open_pr", "", nil
	}
	pr := open[ev.Slot%len(open)]
	if ev.Mode == "merge_main" {
		if pr.mergedMainRev >= w.mainRev {
			return "skipped:main_not_ahead", "", nil
		}
		prev := pr.headSHA
		sha := w.repo.MergeBranch(pr.branch, "main", "worker", fmt.Sprintf("Merge main into %s", pr.issueKey))
		pr.cleanMergeOf[sha] = prev
		pr.mergedMainRev = w.mainRev
		pr.headSHA = sha
		w.repo.SetPullHead(pr.number, sha)
		if err := w.recordPush(ctx, pr.issueID, pr.number, sha, pr.authorID, nil); err != nil {
			return "", "", err
		}
		return "ok", fmt.Sprintf("pr=#%d merge_main=%s", pr.number, sha[:12]), nil
	}
	w.commitSeq++
	sha := w.repo.CommitWithFiles(pr.branch, "worker", fmt.Sprintf("Commit on %s step %d", pr.issueKey, idx), github.CommitFile{
		SHA:       fmt.Sprintf("blob-%06d", w.commitSeq),
		Filename:  fmt.Sprintf("%s.go", strings.ToLower(pr.issueKey)),
		Status:    "modified",
		Additions: 1,
		Deletions: 1,
		Changes:   2,
		Patch:     fmt.Sprintf("@@ -1 +1 @@\n-// prev\n+// commit %d", idx),
	})
	pr.headSHA = sha
	w.repo.SetPullHead(pr.number, sha)
	if err := w.recordPush(ctx, pr.issueID, pr.number, sha, pr.authorID, nil); err != nil {
		return "", "", err
	}
	return "ok", fmt.Sprintf("pr=#%d head=%s", pr.number, sha[:12]), nil
}

// ciTakes is how long CI takes at most. Every head of a pull request gets a result,
// also when no event names it: a repository whose CI never answers is not what is played.
const ciTakes = 10 * time.Minute

func (w *world) reportCI(ctx context.Context) error {
	now := w.fake.Now().UnixMilli()
	reported := false
	for _, pr := range w.openPRs() {
		if _, ok := pr.ciSuites[pr.headSHA]; ok {
			continue
		}
		since, seen := w.ciSeen[pr.headSHA]
		if !seen {
			w.ciSeen[pr.headSHA] = now
			continue
		}
		if now-since < ciTakes.Milliseconds() {
			continue
		}
		w.setChecks(pr, true)
		reported = true
	}
	if !reported {
		return nil
	}
	return w.checkWebhook(ctx)
}

// checkWebhook is what GitHub's message about a check result does: Kura reads the
// repository. A read that fails is GitHub being down, which the run plays on purpose.
func (w *world) checkWebhook(ctx context.Context) error {
	_, _, err := w.doReadGit(ctx, true)
	return err
}

func (w *world) doChecks(ev Event, green bool) (string, string) {
	open := w.openPRs()
	if len(open) == 0 {
		return "skipped:no_open_pr", ""
	}
	pr := open[ev.Slot%len(open)]
	return "ok", w.setChecks(pr, green)
}

func (w *world) setChecks(pr *simPR, green bool) string {
	conclusion, state := "failure", "FAILURE"
	if green {
		conclusion, state = "success", "SUCCESS"
	}
	suiteID, ok := pr.ciSuites[pr.headSHA]
	if ok {
		w.repo.SetCheckSuite(suiteID, "completed", conclusion)
		w.repo.SetCheckRun(pr.ciRuns[pr.headSHA], "completed", conclusion)
	} else {
		suiteID = w.repo.AddCheckSuite(pr.headSHA, "completed", conclusion)
		runID := w.repo.AddCheckRun(suiteID, "ci", "completed", conclusion, "")
		pr.ciSuites[pr.headSHA] = suiteID
		pr.ciRuns[pr.headSHA] = runID
	}
	w.repo.Build(pr.headSHA, state)
	return fmt.Sprintf("pr=#%d head=%s %s", pr.number, pr.headSHA[:12], conclusion)
}

func (w *world) finishJobAfter(ctx context.Context, j service.RunnerJob, mode string) string {
	endIn := service.RunnerEndInput{Attempt: j.Attempt, Outcome: "done"}
	jobID := j.ID
	endFn := func(ctx context.Context, w *world) (string, string) {
		return resultOf(w.callRunnerEnd(ctx, jobID, endIn))
	}
	if mode == "delay" {
		w.queueDelayedCall("end:"+jobID+":done", endFn)
		return "end:delayed"
	}
	endErr := w.callRunnerEnd(ctx, j.ID, endIn)
	w.saveSentCall("end:"+jobID+":done", endFn)
	if mode != "lost_reply" && !errors.Is(endErr, errSimServerCrash) {
		w.removeRunning(j.ID)
	}
	if endErr != nil {
		eRes, eDet := resultOf(endErr)
		return fmt.Sprintf("end:%s(%s)", eRes, eDet)
	}
	if mode == "lost_reply" {
		return "end:lost_reply"
	}
	return ""
}

func (w *world) verdictBeforeEnd(ctx context.Context, j service.RunnerJob) string {
	var given bool
	err := w.db.Q().Get(ctx, &given, `SELECT EXISTS (SELECT 1 FROM issue_reviews WHERE job_id = ?)`, j.ID)
	if err == nil && given {
		return ""
	}
	var actor service.Actor
	if err == nil {
		actor, err = w.actorForJob(ctx, j)
	}
	if err == nil {
		_, err = w.svc.ReviewIssue(ctx, actor, j.Issue.ID, service.ReviewInput{Verdict: "ok"})
	}
	if err != nil {
		res, det := resultOf(err)
		return fmt.Sprintf(" verdict:%s(%s)", res, det)
	}
	return " verdict=ok"
}

func (w *world) doVerdict(ctx context.Context, idx int, ev Event) (string, string) {
	reviews := w.jobsWithReason("review")
	if len(reviews) == 0 {
		return "skipped:no_review_job", ""
	}
	j := reviews[ev.Slot%len(reviews)]
	actor, err := w.actorForJob(ctx, j)
	if err != nil {
		return resultOf(err)
	}
	verdict := ev.Verdict
	if verdict == "" {
		verdict = "ok"
	}
	in := service.ReviewInput{Verdict: verdict}
	if verdict == "changes" {
		in.Findings = []service.ReviewFinding{{
			Where:   fmt.Sprintf("%s.go:1", strings.ToLower(j.Issue.Key)),
			Problem: fmt.Sprintf("Simulated finding at step %d", idx),
		}}
	}
	_, err = w.svc.ReviewIssue(ctx, actor, j.Issue.ID, in)
	res, det := resultOf(err)
	if err == nil {
		if endDet := w.finishJobAfter(ctx, j, ev.Mode); endDet != "" {
			det = strings.TrimSpace(det + " " + endDet)
		}
	}
	return res, strings.TrimSpace(fmt.Sprintf("issue=%s verdict=%s %s", j.Issue.Key, verdict, det))
}

func (w *world) doMerge(ctx context.Context, ev Event) (string, string) {
	merges := w.jobsWithReason("merge")
	if len(merges) == 0 {
		return "skipped:no_merge_job", ""
	}
	j := merges[ev.Slot%len(merges)]
	actor, err := w.actorForJob(ctx, j)
	if err != nil {
		return resultOf(err)
	}
	out, err := w.svc.MergeIssuePullRequest(ctx, actor, j.Issue.ID)
	if err == nil {
		det := fmt.Sprintf("issue=%s pr=#%d", j.Issue.Key, out.Number)
		if endDet := w.finishJobAfter(ctx, j, ev.Mode); endDet != "" {
			det += " " + endDet
		}
		return "ok", det
	}
	res, det := resultOf(err)
	return res, fmt.Sprintf("issue=%s %s", j.Issue.Key, det)
}

func (w *world) doHold(ctx context.Context, idx int, ev Event) (string, string) {
	merges := w.jobsWithReason("merge")
	if len(merges) == 0 {
		return "skipped:no_merge_job", ""
	}
	j := merges[ev.Slot%len(merges)]
	actor, err := w.actorForJob(ctx, j)
	if err != nil {
		return resultOf(err)
	}
	var in service.HoldMergeInput
	if ev.Mode == "release" && !w.releaseDone {
		in.WaitForRelease = simReleaseName
	} else {
		in.HoldReason = fmt.Sprintf("Simulated hold at step %d", idx)
	}
	out, err := w.svc.HoldIssuePullRequest(ctx, actor, j.Issue.ID, in)
	if err != nil {
		res, det := resultOf(err)
		return res, fmt.Sprintf("issue=%s %s", j.Issue.Key, det)
	}
	det := fmt.Sprintf("issue=%s pr=#%d kind=%s", j.Issue.Key, out.Number, out.Kind)
	if endDet := w.finishJobAfter(ctx, j, ""); endDet != "" {
		det += " " + endDet
	}
	return "ok", det
}

func (w *world) doRelease(ctx context.Context) (string, string) {
	_, err := w.svc.PublishRelease(ctx, w.owner, w.projectID, service.PublishInput{Name: simReleaseName})
	if err == nil {
		w.releaseDone = true
	}
	return resultOf(err)
}

func (w *world) doTimePasses(ctx context.Context) (string, string, error) {
	now := w.fake.Now()
	var errs []string
	firstRes := ""
	recordErr := func(name string, err error) {
		if err == nil {
			return
		}
		res, det := resultOf(err)
		if firstRes == "" {
			firstRes = res
		}
		if det != "" {
			errs = append(errs, fmt.Sprintf("%s:%s(%s)", name, res, det))
		} else {
			errs = append(errs, fmt.Sprintf("%s:%s", name, res))
		}
	}
	// Match internal/jobs upkeep order, then automate order, using simulated time.
	tasks := []struct {
		name string
		fn   func(context.Context) error
	}{
		{"agents", w.svc.MarkIdleAgents},
		{"quiet_agents", func(ctx context.Context) error { return w.svc.MarkQuietAgents(ctx, now) }},
		{"missing_runners", func(ctx context.Context) error { return w.svc.CheckMissingRunners(ctx, now) }},
		{"talk_waiters", func(ctx context.Context) error { return w.svc.SweepTalkWaiters(ctx, now) }},
		{"undelivered_messages", func(ctx context.Context) error { return w.svc.SweepUndeliveredAgentMessages(ctx, now) }},
		{"lead_watch", func(ctx context.Context) error { return w.svc.SweepLeadWatch(ctx, now) }},
		{"releases", func(ctx context.Context) error { return w.svc.SweepReleases(ctx, now) }},
		{"due_automations", w.svc.QueueDueRules},
		{"automations", w.svc.RunAutomations},
	}
	for _, t := range tasks {
		if err := ctx.Err(); err != nil {
			return "", "", err
		}
		recordErr(t.name, t.fn(ctx))
	}
	if err := ctx.Err(); err != nil {
		return "", "", err
	}
	// Run ReadGitRepos after upkeep so wakes queued by SweepLeadWatch and SweepReleases are picked up immediately.
	if err := w.svc.ReadGitRepos(ctx); err != nil {
		recordErr("read_git", err)
	}
	if len(errs) > 0 {
		return firstRes, strings.Join(errs, "; "), nil
	}
	return "ok", "", nil
}

func (w *world) doReadGit(ctx context.Context, force bool) (string, string, error) {
	if force {
		if err := w.db.Q().Exec(ctx, `UPDATE git_repos SET next_read_at = 0`); err != nil {
			return "", "", err
		}
	}
	if err := w.svc.ReadGitRepos(ctx); err != nil {
		res, det := resultOf(err)
		return res, det, nil
	}
	return "ok", "", nil
}

func (w *world) doServerCrash(ctx context.Context, idx int, ev Event) (string, string, error) {
	if ev.After <= 0 {
		if err := w.restartServer(); err != nil {
			return "", "", err
		}
		return "ok", "restart", nil
	}

	target := ev.Target
	if target == "" {
		if err := w.restartServer(); err != nil {
			return "", "", err
		}
		return "ok", "restart", nil
	}

	// Pre-run simulator DB prep outside the crash hook.
	if target == "read_git" {
		if err := w.db.Q().Exec(ctx, `UPDATE git_repos SET next_read_at = 0`); err != nil {
			return "", "", err
		}
	}
	var (
		preMsgIDs     map[string]bool
		preCommentIDs map[string]bool
	)
	if target == "message" {
		preMsgIDs = map[string]bool{}
		var ids []string
		if err := w.db.Q().Select(ctx, &ids, `SELECT id FROM agent_job_inputs WHERE kind IN ('agent_message', 'talk_answer', 'comment', 'mentioned')`); err != nil {
			return "", "", err
		}
		for _, id := range ids {
			preMsgIDs[id] = true
		}
		preCommentIDs = map[string]bool{}
		var cids []string
		if err := w.db.Q().Select(ctx, &cids, `SELECT id FROM comments`); err != nil {
			return "", "", err
		}
		for _, id := range cids {
			preCommentIDs[id] = true
		}
	}
	if target == "time_passes" {
		w.fake.Pass(time.Duration(max(ev.Minutes, 1)) * time.Minute)
	}

	writes := 0
	crashed := false
	restore := store.SetWriteFault(func(after bool) error {
		if crashed {
			return errSimServerCrash
		}
		if after {
			writes++
			if writes >= ev.After {
				crashed = true
				return errSimServerCrash
			}
		}
		return nil
	})
	var innerRes, innerDet string
	var innerErr error
	switch target {
	case "job_take":
		innerRes, innerDet, innerErr = w.doJobTake(ctx, "lost")
	case "job_end":
		innerRes, innerDet = w.doJobEnd(ctx, idx, Event{Kind: EventJobEnd, Slot: ev.Slot, WithPR: ev.WithPR, Outcome: ev.Outcome})
	case "verdict":
		innerRes, innerDet = w.doVerdict(ctx, idx, Event{Kind: EventVerdict, Slot: ev.Slot, Verdict: ev.Verdict})
	case "merge":
		innerRes, innerDet = w.doMerge(ctx, Event{Kind: EventMerge, Slot: ev.Slot})
	case "hold":
		innerRes, innerDet = w.doHold(ctx, idx, Event{Kind: EventHold, Slot: ev.Slot, Mode: ev.Mode})
	case "assign":
		innerRes, innerDet = w.doAssign(ctx, Event{Kind: EventAssign, Issue: ev.Issue, Agent: ev.Agent, From: ev.From})
	case "message":
		innerRes, innerDet = w.doMessage(ctx, idx, Event{Kind: EventMessage, Issue: ev.Issue, Agent: ev.Agent, From: ev.From})
	case "read_git":
		innerRes, innerDet, innerErr = w.doReadGit(ctx, false)
	case "time_passes":
		innerRes, innerDet, innerErr = w.doTimePasses(ctx)
	case "release":
		innerRes, innerDet = w.doRelease(ctx)
	default:
		restore()
		if err := w.restartServer(); err != nil {
			return "", "", err
		}
		return "ok", fmt.Sprintf("unknown_target=%s restart", target), nil
	}
	restore()

	if innerErr != nil && !errors.Is(innerErr, errSimServerCrash) {
		return "", "", innerErr
	}
	if err := w.restartServer(); err != nil {
		return "", "", err
	}
	if target == "release" && !w.releaseDone {
		var st string
		if err := w.db.Q().Get(ctx, &st, `SELECT state FROM releases WHERE project_id = ? AND name = ?`, w.projectID, simReleaseName); err == nil && st == "published" {
			w.releaseDone = true
		}
	}
	if target == "message" && crashed {
		var rows []struct {
			ID       string `db:"id"`
			JobID    string `db:"job_id"`
			Kind     string `db:"kind"`
			EventID  string `db:"event_id"`
			Body     string `db:"body"`
			MetaRaw  string `db:"meta"`
			AuthorID string `db:"author_id"`
			ToAgent  string `db:"to_agent_id"`
			IssueID  string `db:"issue_id"`
			AtMS     int64  `db:"created_at"`
		}
		if err := w.db.Q().Select(ctx, &rows, `SELECT inp.id, inp.job_id, inp.kind, COALESCE(inp.event_id, '') AS event_id, inp.body, inp.meta,
			COALESCE(inp.author_id, '') AS author_id, COALESCE(j.agent_id, '') AS to_agent_id, COALESCE(j.issue_id, '') AS issue_id, inp.created_at
			FROM agent_job_inputs inp JOIN agent_jobs j ON j.id = inp.job_id
			WHERE inp.kind IN ('agent_message', 'talk_answer', 'comment', 'mentioned')
			ORDER BY inp.created_at, inp.id`); err != nil {
			return "", "", err
		} else {
			var newComments []struct {
				ID        string `db:"id"`
				IssueID   string `db:"issue_id"`
				AuthorID  string `db:"author_id"`
				ToAgentID string `db:"to_agent_id"`
				Body      string `db:"body"`
				AtMS      int64  `db:"created_at"`
			}
			if err := w.db.Q().Select(ctx, &newComments, `SELECT id, COALESCE(issue_id, '') AS issue_id, COALESCE(author_id, '') AS author_id,
				COALESCE(to_agent_id, '') AS to_agent_id, body, created_at
				FROM comments WHERE agent_message = TRUE ORDER BY created_at, id`); err != nil {
				return "", "", err
			}
			for _, r := range rows {
				if preMsgIDs[r.ID] || w.hasSentInput(r.ID) {
					continue
				}
				if r.Kind == "comment" || r.Kind == "mentioned" {
					if r.EventID == "" {
						continue
					}
					var evRow struct {
						ID        string `db:"id"`
						IssueID   string `db:"issue_id"`
						CommentID string `db:"comment_id"`
						ActorID   string `db:"actor_id"`
						ActorKind string `db:"actor_kind"`
					}
					if qErr := w.db.Q().Get(ctx, &evRow, `SELECT e.id, COALESCE(e.issue_id, '') AS issue_id,
						CASE WHEN e.kind = 'comment.created' THEN COALESCE(e.new_value, '')
							ELSE COALESCE((SELECT n.comment_id FROM notifications n WHERE n.event_id = e.id AND n.comment_id IS NOT NULL LIMIT 1), '') END AS comment_id,
						COALESCE(e.actor_id, '') AS actor_id, COALESCE(u.kind, '') AS actor_kind
						FROM events e LEFT JOIN users u ON u.id = e.actor_id WHERE e.id = ?`, r.EventID); qErr == nil {
						w.sentMessages = append(w.sentMessages, sentMessage{
							commentID:   evRow.CommentID,
							inputID:     r.ID,
							inputKind:   r.Kind,
							sentEventID: evRow.ID,
							issueID:     evRow.IssueID,
							issueKey:    w.issueKey(evRow.IssueID),
							fromAgentID: evRow.ActorID,
							fromHuman:   evRow.ActorKind == "human",
							toAgentID:   r.ToAgent,
							jobID:       r.JobID,
							sentAtMS:    r.AtMS,
						})
					} else if !store.NotFound(qErr) {
						return "", "", qErr
					}
					continue
				}
				issueID := r.IssueID
				if issueID == "" && r.MetaRaw != "" {
					var meta struct {
						IssueID string `json:"issue_id"`
					}
					if json.Unmarshal([]byte(r.MetaRaw), &meta) == nil {
						issueID = meta.IssueID
					}
				}
				var commentID, sentEventID string
				for _, cm := range newComments {
					if preCommentIDs[cm.ID] || w.hasSentComment(cm.ID) {
						continue
					}
					if cm.AuthorID != r.AuthorID || cm.ToAgentID != r.ToAgent || cm.IssueID != issueID || cm.AtMS != r.AtMS {
						continue
					}
					if cm.Body != r.Body && !strings.HasSuffix(cm.Body, "\n\n"+r.Body) {
						continue
					}
					commentID = cm.ID
					evID, qErr := w.lookupAgentMessagedEventID(ctx, issueID, r.AuthorID, r.ToAgent, r.AtMS)
					if qErr != nil {
						return "", "", qErr
					}
					sentEventID = evID
					break
				}
				w.sentMessages = append(w.sentMessages, sentMessage{
					commentID:   commentID,
					inputID:     r.ID,
					inputKind:   r.Kind,
					sentEventID: sentEventID,
					issueID:     issueID,
					issueKey:    w.issueKey(issueID),
					fromAgentID: r.AuthorID,
					toAgentID:   r.ToAgent,
					jobID:       r.JobID,
					sentAtMS:    r.AtMS,
				})
			}
		}
	}
	det := fmt.Sprintf("target=%s crashed=%t writes=%d inner=%s", target, crashed, writes, innerRes)
	if innerDet != "" {
		det += "(" + innerDet + ")"
	}
	return "ok", det, nil
}

func (w *world) doRunnerCrash(ctx context.Context, idx int, ev Event) (string, string) {
	mode := ev.Mode
	if mode == "" {
		mode = "hard"
	}
	pushed := ""
	if mode == "push_then_crash" && len(w.running) > 0 {
		j := w.running[ev.Slot%len(w.running)]
		if j.Repo != nil && j.Repo.Branch != "" && j.Reason != "review" && j.Reason != "merge" && !j.Project.ReadOnly {
			if w.repo.BranchHead(j.Repo.Branch) == "" {
				w.repo.Branch(j.Repo.Branch, "main")
			}
			w.commitSeq++
			sha := w.repo.CommitWithFiles(j.Repo.Branch, "worker", fmt.Sprintf("Unreported push %s step %d", j.Issue.Key, idx), github.CommitFile{
				SHA:       fmt.Sprintf("crash-%06d", w.commitSeq),
				Filename:  fmt.Sprintf("%s.go", strings.ToLower(j.Issue.Key)),
				Status:    "modified",
				Additions: 1,
				Deletions: 1,
				Changes:   2,
				Patch:     fmt.Sprintf("@@ -1 +1 @@\n-// old\n+// crash %d", idx),
			})
			if pr := w.prByIssue[j.Issue.ID]; pr != nil && pr.branch == j.Repo.Branch && w.repo.MergedMethod(pr.number) == "" {
				w.repo.SetPullHead(pr.number, sha)
				pr.headSHA = sha
			}
			pushed = " pushed=" + sha[:12]
		}
	}
	dropped := len(w.running)
	w.running = nil
	w.instanceSeq++
	w.instanceName = fmt.Sprintf("sim-runner-%d", w.instanceSeq)
	if mode == "hard_poll" {
		_, err := w.svc.PollRunner(ctx, w.runner, w.pollInput(0))
		res, det := resultOf(err)
		return res, strings.TrimSpace(fmt.Sprintf("mode=%s instance=%s dropped=%d%s %s", mode, w.instanceName, dropped, pushed, det))
	}
	return "ok", fmt.Sprintf("mode=%s instance=%s dropped=%d%s", mode, w.instanceName, dropped, pushed)
}

func (w *world) doDupAnswer(ctx context.Context, ev Event) (string, string) {
	if len(w.sentCalls) == 0 {
		return "skipped:no_sent_call", ""
	}
	call := w.sentCalls[ev.Slot%len(w.sentCalls)]
	res, det := call.fn(ctx, w)
	if det != "" {
		return res, call.label + " " + det
	}
	return res, call.label
}

func (w *world) doLateAnswer(ctx context.Context, ev Event) (string, string) {
	if len(w.delayedCalls) == 0 {
		return "skipped:no_delayed_call", ""
	}
	i := ev.Slot % len(w.delayedCalls)
	call := w.delayedCalls[i]
	w.delayedCalls = append(w.delayedCalls[:i], w.delayedCalls[i+1:]...)
	res, det := call.fn(ctx, w)
	w.saveSentCall(call.label, call.fn)
	if det != "" {
		return res, call.label + " " + det
	}
	return res, call.label
}

func (w *world) doLimit(ctx context.Context, ev Event) (string, string) {
	switch ev.Mode {
	case "runner_limit":
		if len(w.running) == 0 {
			return "skipped:no_running_job", ""
		}
		j := w.running[ev.Slot%len(w.running)]
		until := w.fake.Now().Add(time.Duration(max(ev.Minutes, 1)) * time.Minute).UnixMilli()
		endIn := service.RunnerEndInput{Attempt: j.Attempt, Outcome: "limit", Detail: "Simulated rate limit", Until: &until}
		err := w.callRunnerEnd(ctx, j.ID, endIn)
		jobID := j.ID
		w.saveSentCall("limit:"+jobID, func(ctx context.Context, w *world) (string, string) {
			return resultOf(w.callRunnerEnd(ctx, jobID, endIn))
		})
		if !errors.Is(err, errSimServerCrash) {
			w.removeRunning(j.ID)
		}
		res, det := resultOf(err)
		return res, strings.TrimSpace(fmt.Sprintf("mode=runner_limit job=%s %s", j.ID, det))
	case "signed_out":
		w.signedOut = true
		if len(w.running) == 0 {
			_, err := w.svc.PollRunner(ctx, w.runner, w.pollInput(0))
			res, det := resultOf(err)
			return res, strings.TrimSpace("mode=signed_out poll " + det)
		}
		j := w.running[ev.Slot%len(w.running)]
		endIn := service.RunnerEndInput{Attempt: j.Attempt, Outcome: "signed_out", Detail: "Simulated sign-out"}
		err := w.callRunnerEnd(ctx, j.ID, endIn)
		jobID := j.ID
		w.saveSentCall("signed_out:"+jobID, func(ctx context.Context, w *world) (string, string) {
			return resultOf(w.callRunnerEnd(ctx, jobID, endIn))
		})
		if !errors.Is(err, errSimServerCrash) {
			w.removeRunning(j.ID)
		}
		res, det := resultOf(err)
		return res, strings.TrimSpace(fmt.Sprintf("mode=signed_out job=%s %s", j.ID, det))
	case "signed_in":
		w.signedOut = false
		_, err := w.svc.PollRunner(ctx, w.runner, w.pollInput(0))
		res, det := resultOf(err)
		return res, strings.TrimSpace("mode=signed_in " + det)
	case "runner_max_jobs":
		maxJobs := int64(1 + (ev.Slot % 4))
		_, err := w.svc.UpdateRunner(ctx, w.owner, w.runner.RunnerID, service.RunnerInput{MaxJobs: &maxJobs})
		res, det := resultOf(err)
		return res, strings.TrimSpace(fmt.Sprintf("mode=runner_max_jobs max=%d %s", maxJobs, det))
	case "project_at_once":
		atOnce := int64(1 + (ev.Slot % 4))
		_, err := w.svc.UpdateProject(ctx, w.owner, w.projectID, service.ProjectInput{AgentsAtOnce: &atOnce})
		res, det := resultOf(err)
		return res, strings.TrimSpace(fmt.Sprintf("mode=project_at_once max=%d %s", atOnce, det))
	case "day_tokens":
		target := w.agents[ev.Agent%len(w.agents)]
		err := w.setAgentMaxDayTokens(ctx, target.id, 1)
		res, det := resultOf(err)
		return res, strings.TrimSpace(fmt.Sprintf("mode=day_tokens agent=%s %s", target.name, det))
	case "month_tokens":
		limit := int64(1)
		_, err := w.svc.UpdateProject(ctx, w.owner, w.projectID, service.ProjectInput{AgentsMonthTokens: &limit})
		res, det := resultOf(err)
		return res, strings.TrimSpace("mode=month_tokens " + det)
	case "clear_limits":
		w.signedOut = false
		maxJobs := int64(4)
		atOnce := int64(5)
		month := int64(0)
		_, err := w.svc.UpdateRunner(ctx, w.owner, w.runner.RunnerID, service.RunnerInput{MaxJobs: &maxJobs})
		if err == nil {
			_, err = w.svc.UpdateProject(ctx, w.owner, w.projectID, service.ProjectInput{AgentsAtOnce: &atOnce, AgentsMonthTokens: &month})
		}
		if err == nil {
			for _, ag := range w.agents {
				if sErr := w.setAgentMaxDayTokens(ctx, ag.id, 0); sErr != nil {
					err = sErr
					break
				}
			}
		}
		res, det := resultOf(err)
		return res, strings.TrimSpace("mode=clear_limits " + det)
	case "github_limit":
		mins := max(ev.Minutes, 1)
		w.fake.Limit(time.Duration(mins) * time.Minute)
		return "ok", fmt.Sprintf("mode=github_limit minutes=%d", mins)
	case "github_fail":
		code := 502
		if ev.Slot%2 == 1 {
			code = 0
		}
		w.fake.Fail(code)
		return "ok", fmt.Sprintf("mode=github_fail status=%d", code)
	case "late_pulls":
		late := ev.Slot%2 == 0
		w.fake.LatePulls(late)
		return "ok", fmt.Sprintf("mode=late_pulls late=%t", late)
	default:
		return "skipped:unknown_limit_mode", ev.Mode
	}
}

func (w *world) setAgentMaxDayTokens(ctx context.Context, agentID string, maxDay int64) error {
	st, err := w.svc.AgentSetup(ctx, w.owner, agentID)
	if err != nil {
		return err
	}
	if st == nil {
		return nil
	}
	own := st.OwnPrograms
	brain := st.BrainAfterWeb
	wakes := st.Wakes
	worksForAgents := st.WorksForAgents
	_, err = w.svc.SetAgentSetup(ctx, w.owner, agentID, service.AgentSetupInput{
		RunnerID:          st.RunnerID,
		Program:           st.Program,
		Model:             st.Model,
		Effort:            st.Effort,
		FallbackProgram:   st.FallbackProgram,
		FallbackModel:     st.FallbackModel,
		FallbackEffort:    st.FallbackEffort,
		FallbackSignedOut: st.FallbackSignedOut,
		Instructions:      st.Instructions,
		Wakes:             &wakes,
		WorksFor:          st.WorksFor,
		WorksForAgents:    &worksForAgents,
		OwnPrograms:       &own,
		AtOnce:            st.AtOnce,
		MaxMinutes:        st.MaxMinutes,
		MaxJobTokens:      &st.MaxJobTokens,
		MaxDayTokens:      &maxDay,
		GitName:           st.GitName,
		GitEmail:          st.GitEmail,
		BrainAfterWeb:     &brain,
		Enabled:           st.Enabled,
	})
	return err
}

func (w *world) doPerson(ctx context.Context, idx int, ev Event) (string, string) {
	is := w.issues[ev.Issue%len(w.issues)]
	target := w.agents[ev.Agent%len(w.agents)]
	switch ev.Mode {
	case "stop_issue":
		_, _, err := w.svc.StopAgentJob(ctx, w.owner, is.id, "")
		res, det := resultOf(err)
		return res, strings.TrimSpace(fmt.Sprintf("mode=stop_issue issue=%s %s", is.key, det))
	case "stop_job":
		if len(w.running) == 0 {
			return "skipped:no_running_job", ""
		}
		j := w.running[ev.Slot%len(w.running)]
		_, _, err := w.svc.StopAgentJob(ctx, w.owner, j.Issue.ID, j.ID)
		res, det := resultOf(err)
		return res, strings.TrimSpace(fmt.Sprintf("mode=stop_job job=%s %s", j.ID, det))
	case "pause_agent":
		_, err := w.svc.PauseAgent(ctx, w.owner, target.id)
		res, det := resultOf(err)
		return res, strings.TrimSpace(fmt.Sprintf("mode=pause_agent agent=%s %s", target.name, det))
	case "resume_agent":
		_, err := w.svc.ResumeAgent(ctx, w.owner, target.id, false)
		res, det := resultOf(err)
		return res, strings.TrimSpace(fmt.Sprintf("mode=resume_agent agent=%s %s", target.name, det))
	case "resume_agent_start":
		_, err := w.svc.ResumeAgent(ctx, w.owner, target.id, true)
		res, det := resultOf(err)
		return res, strings.TrimSpace(fmt.Sprintf("mode=resume_agent_start agent=%s %s", target.name, det))
	case "pause_runner":
		paused := true
		_, err := w.svc.UpdateRunner(ctx, w.owner, w.runner.RunnerID, service.RunnerInput{Paused: &paused})
		res, det := resultOf(err)
		return res, strings.TrimSpace("mode=pause_runner " + det)
	case "resume_runner":
		paused := false
		_, err := w.svc.UpdateRunner(ctx, w.owner, w.runner.RunnerID, service.RunnerInput{Paused: &paused})
		res, det := resultOf(err)
		return res, strings.TrimSpace("mode=resume_runner " + det)
	case "take_over":
		_, err := w.svc.UpdateIssue(ctx, w.owner, is.id, service.IssueInput{AssigneeID: &w.owner.UserID})
		res, det := resultOf(err)
		return res, strings.TrimSpace(fmt.Sprintf("mode=take_over issue=%s %s", is.key, det))
	case "hand_back":
		_, err := w.svc.UpdateIssue(ctx, w.owner, is.id, service.IssueInput{AssigneeID: &target.id})
		res, det := resultOf(err)
		return res, strings.TrimSpace(fmt.Sprintf("mode=hand_back issue=%s agent=%s %s", is.key, target.name, det))
	case "close_issue":
		var statusID string
		if err := w.db.Q().Get(ctx, &statusID, `SELECT id FROM statuses WHERE project_id = ? AND category = 'done' ORDER BY rank LIMIT 1`, w.projectID); err != nil {
			return resultOf(err)
		}
		_, err := w.svc.UpdateIssue(ctx, w.owner, is.id, service.IssueInput{StatusID: &statusID})
		res, det := resultOf(err)
		return res, strings.TrimSpace(fmt.Sprintf("mode=close_issue issue=%s %s", is.key, det))
	case "reopen_issue":
		var statusID string
		if err := w.db.Q().Get(ctx, &statusID, `SELECT id FROM statuses WHERE project_id = ? AND category = 'todo' ORDER BY rank LIMIT 1`, w.projectID); err != nil {
			return resultOf(err)
		}
		_, err := w.svc.UpdateIssue(ctx, w.owner, is.id, service.IssueInput{StatusID: &statusID})
		res, det := resultOf(err)
		return res, strings.TrimSpace(fmt.Sprintf("mode=reopen_issue issue=%s %s", is.key, det))
	case "person_review_ok":
		_, err := w.svc.ReviewIssue(ctx, w.owner, is.id, service.ReviewInput{Verdict: "ok"})
		res, det := resultOf(err)
		return res, strings.TrimSpace(fmt.Sprintf("mode=person_review_ok issue=%s %s", is.key, det))
	case "person_review_changes":
		_, err := w.svc.ReviewIssue(ctx, w.owner, is.id, service.ReviewInput{
			Verdict:  "changes",
			Findings: []service.ReviewFinding{{Where: fmt.Sprintf("%s.go:1", strings.ToLower(is.key)), Problem: fmt.Sprintf("Owner requested changes at step %d", idx)}},
		})
		res, det := resultOf(err)
		return res, strings.TrimSpace(fmt.Sprintf("mode=person_review_changes issue=%s %s", is.key, det))
	default:
		return "skipped:unknown_person_mode", ev.Mode
	}
}
