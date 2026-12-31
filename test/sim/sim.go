package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/emresimseeek/kura/internal/config"
	"github.com/emresimseeek/kura/internal/github"
	"github.com/emresimseeek/kura/internal/github/githubtest"
	"github.com/emresimseeek/kura/internal/service"
	"github.com/emresimseeek/kura/internal/store"
)

const simReleaseName = "v1.0.0"

// simMu serializes simulations inside one process because store and service
// determinism hooks are process-global.
var simMu sync.Mutex

var (
	templateMu    sync.Mutex
	templateBytes []byte
	templateAtMS  int64
)

func openMigratedSimDB(ctx context.Context, dir string, atMS int64) (*store.DB, error) {
	templateMu.Lock()
	raw := templateBytes
	cachedAt := templateAtMS
	templateMu.Unlock()

	if len(raw) == 0 || cachedAt != atMS {
		tmp, err := os.MkdirTemp("", "kura-sim-tpl-")
		if err != nil {
			return nil, err
		}
		defer os.RemoveAll(tmp)
		tdb, err := store.Open(ctx, "", tmp)
		if err != nil {
			return nil, err
		}
		if err := tdb.Migrate(ctx); err != nil {
			_ = tdb.Close()
			return nil, err
		}
		if err := tdb.Q().Exec(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
			_ = tdb.Close()
			return nil, err
		}
		if err := tdb.Close(); err != nil {
			return nil, err
		}
		data, err := os.ReadFile(tmp + "/kura.db")
		if err != nil {
			return nil, err
		}
		templateMu.Lock()
		templateBytes = data
		templateAtMS = atMS
		raw = data
		templateMu.Unlock()
	}
	if err := os.WriteFile(dir+"/kura.db", raw, 0o600); err != nil {
		return nil, err
	}
	return store.Open(ctx, "", dir)
}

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

type world struct {
	cfg      Config
	dir      string
	db       *store.DB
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

	mainRev       int
	mainRevBySHA  map[string]int
	commitSeq     int
	releaseDone   bool
	merges        int
	instanceName  string
	records       []Record
	restoreChecks []func()
}

func ptr[T any](v T) *T { return &v }

// RunSeed generates a scenario from cfg.Seed and runs it.
func RunSeed(ctx context.Context, cfg Config) (RunResult, error) {
	return RunScenario(ctx, Generate(cfg))
}

// RunScenario runs an explicit list of events against real internal/service on
// SQLite with deterministic clock, IDs, randomness, and githubtest.
func RunScenario(ctx context.Context, sc Scenario) (RunResult, error) {
	res, _, err := runScenario(ctx, sc, false)
	return res, err
}

func runScenario(ctx context.Context, sc Scenario, wantTables bool) (RunResult, map[string][]string, error) {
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

		viol, err := w.checkMergeRule(ctx, i)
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
	db, err := openMigratedSimDB(ctx, dir, fake.Now().UnixMilli())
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
	svc, err := service.New(db, sCfg, slog.New(slog.NewTextHandler(io.Discard, nil)), "sim")
	if err != nil {
		db.Close()
		os.RemoveAll(dir)
		undoAll()
		return nil, err
	}
	restores = append(restores, svc.SetClock(fake.Now))
	svc.SetPollTimeout(time.Millisecond)
	svc.HTTP = fake.Client()

	w := &world{
		cfg:           cfg,
		dir:           dir,
		db:            db,
		svc:           svc,
		fake:          fake,
		prByIssue:     map[string]*simPR{},
		mainRevBySHA:  map[string]int{},
		instanceName:  "sim-runner-1",
		restoreChecks: restores,
	}
	if err := w.bootstrap(ctx); err != nil {
		w.close()
		return nil, err
	}
	return w, nil
}

func (w *world) close() {
	w.svc.Shutdown()
	_ = w.db.Close()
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

	// Ensure merged_status_id is set to Done for projects created before team defaults.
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

func (w *world) pollInput(free int) service.RunnerPollInput {
	running := make([]service.RunnerRunningRef, 0, len(w.running))
	for _, j := range w.running {
		running = append(running, service.RunnerRunningRef{Job: j.ID, Attempt: j.Attempt})
	}
	return service.RunnerPollInput{
		Instance: w.instanceName,
		Version:  "2.6.0",
		Platform: "linux/amd64",
		Programs: map[string]service.RunnerProgram{"codex": {Version: "1.0", SignedIn: true}},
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
		UserID: j.Agent.ID,
		Kind:   "agent",
		KeyID:  keyID,
		JobID:  j.ID,
		Via:    "mcp",
		Scopes: []string{service.ScopeRead, service.ScopeWrite},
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
	_, code, msg := service.StatusOf(err)
	if code == "internal" {
		return "err:internal", err.Error()
	}
	return "err:" + code, msg
}

func (w *world) step(ctx context.Context, idx int, ev Event) (Record, error) {
	rec := Record{Step: idx, Event: ev, AtMS: w.fake.Now().UnixMilli()}
	var err error
	switch ev.Kind {
	case EventAssign:
		rec.Result, rec.Detail = w.doAssign(ctx, ev)
	case EventMessage:
		rec.Result, rec.Detail = w.doMessage(ctx, idx, ev)
	case EventJobTake:
		rec.Result, rec.Detail, err = w.doJobTake(ctx)
	case EventJobEnd:
		rec.Result, rec.Detail = w.doJobEnd(ctx, idx, ev)
	case EventCommit:
		rec.Result, rec.Detail, err = w.doCommit(ctx, idx, ev)
	case EventChecksGreen:
		rec.Result, rec.Detail = w.doChecks(ev, true)
	case EventChecksRed:
		rec.Result, rec.Detail = w.doChecks(ev, false)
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
		rec.Result, rec.Detail, err = w.doTimePasses(ctx)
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
				_, err = w.svc.MessageAgent(ctx, actor, service.MessageAgentInput{
					Task: is.id,
					To:   target.name,
					Text: text,
				})
				return resultOf(err)
			}
		}
	}
	_, err := w.svc.AddComment(ctx, w.owner, is.id, "", text, "")
	return resultOf(err)
}

func (w *world) doJobTake(ctx context.Context) (string, string, error) {
	out, err := w.svc.PollRunner(ctx, w.runner, w.pollInput(1))
	if err != nil {
		res, det := resultOf(err)
		return res, det, nil
	}
	if len(out.Stop) > 0 {
		for _, st := range out.Stop {
			w.removeRunning(st.Job)
		}
	}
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
		_ = w.svc.RunnerInputs(ctx, w.runner, inp.Job, service.RunnerInputsAck{
			Attempt:   attempt,
			Delivered: ids,
		})
	}
	var extras []string
	if len(out.Inputs) > 0 {
		extras = append(extras, fmt.Sprintf("inputs=%d", len(out.Inputs)))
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
	for _, j := range out.Jobs {
		w.running = append(w.running, j)
	}
	slices.SortFunc(w.running, func(a, b service.RunnerJob) int {
		return strings.Compare(a.ID, b.ID)
	})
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
	if err := w.svc.RunnerGitActionResult(ctx, w.runner, act.ID, in); err != nil {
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
	if err := w.svc.RunnerWorktreeActionResult(ctx, w.runner, act.ID, in); err != nil {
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
				out, err := w.svc.RunnerPullRequest(ctx, w.runner, j.ID, service.RunnerPullRequestInput{
					Attempt: j.Attempt,
					Branch:  branch,
					Head:    head,
					Title:   fmt.Sprintf("%s simulated change", j.Issue.Key),
					Body:    fmt.Sprintf("Opened in simulation step %d.", idx),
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
			_, err := w.svc.RunnerPullRequest(ctx, w.runner, j.ID, service.RunnerPullRequestInput{
				Attempt: j.Attempt,
				Branch:  pr.branch,
				Head:    head,
				Title:   fmt.Sprintf("%s simulated change", pr.issueKey),
				Body:    fmt.Sprintf("Follow-up pushed in simulation step %d.", idx),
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
	err := w.svc.RunnerEnd(ctx, w.runner, j.ID, service.RunnerEndInput{
		Attempt: j.Attempt,
		Outcome: outcome,
	})
	w.removeRunning(j.ID)
	res, det := resultOf(err)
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

func (w *world) doChecks(ev Event, green bool) (string, string) {
	open := w.openPRs()
	if len(open) == 0 {
		return "skipped:no_open_pr", ""
	}
	pr := open[ev.Slot%len(open)]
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
	return "ok", fmt.Sprintf("pr=#%d head=%s %s", pr.number, pr.headSHA[:12], conclusion)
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
		// Like a real reviewer agent, finish the review job after recording the verdict.
		endErr := w.svc.RunnerEnd(ctx, w.runner, j.ID, service.RunnerEndInput{Attempt: j.Attempt, Outcome: "done"})
		w.removeRunning(j.ID)
		if endErr != nil {
			_, eDet := resultOf(endErr)
			det = strings.TrimSpace(det + " end:" + eDet)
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
		// Like a real lead agent, finish the merge job after merging the pull request.
		endErr := w.svc.RunnerEnd(ctx, w.runner, j.ID, service.RunnerEndInput{Attempt: j.Attempt, Outcome: "done"})
		w.removeRunning(j.ID)
		if endErr != nil {
			eRes, eDet := resultOf(endErr)
			det += fmt.Sprintf(" end:%s(%s)", eRes, eDet)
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
	_ = w.svc.RunnerEnd(ctx, w.runner, j.ID, service.RunnerEndInput{Attempt: j.Attempt, Outcome: "done"})
	w.removeRunning(j.ID)
	return "ok", fmt.Sprintf("issue=%s pr=#%d kind=%s", j.Issue.Key, out.Number, out.Kind)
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

// snapshotDB hashes every row of every non-shadow SQLite table in sorted order.
// portableHash replaces git_accounts.secret so separate OS processes (which
// each generate a fresh RSA key in githubtest) still match byte-for-byte.
func snapshotDB(ctx context.Context, db *store.DB) (fullHash, portableHash string, tables map[string][]string, err error) {
	var names []string
	if err := db.Q().Select(ctx, &names,
		`SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' AND name <> 'search_fts' AND name NOT LIKE 'search_fts_%' ORDER BY name`,
	); err != nil {
		return "", "", nil, err
	}
	full := sha256.New()
	portable := sha256.New()
	tables = make(map[string][]string, len(names))
	for _, table := range names {
		fullRows, portableRows, err := readTableRows(ctx, db, table)
		if err != nil {
			return "", "", nil, err
		}
		tables[table] = fullRows
		fmt.Fprintf(full, "T:%s\n", table)
		for _, r := range fullRows {
			full.Write([]byte(r))
			full.Write([]byte{'\n'})
		}
		fmt.Fprintf(portable, "T:%s\n", table)
		for _, r := range portableRows {
			portable.Write([]byte(r))
			portable.Write([]byte{'\n'})
		}
	}
	return hex.EncodeToString(full.Sum(nil)), hex.EncodeToString(portable.Sum(nil)), tables, nil
}

func readTableRows(ctx context.Context, db *store.DB, table string) (fullRows, portableRows []string, err error) {
	var cols []struct {
		CID       int     `db:"cid"`
		Name      string  `db:"name"`
		Type      string  `db:"type"`
		NotNull   int     `db:"notnull"`
		DfltValue *string `db:"dflt_value"`
		PK        int     `db:"pk"`
	}
	if err := db.Q().Select(ctx, &cols, `PRAGMA table_info("`+table+`")`); err != nil {
		return nil, nil, err
	}
	colNames := make([]string, len(cols))
	secretCol := -1
	for i, c := range cols {
		colNames[i] = c.Name
		if table == "git_accounts" && c.Name == "secret" {
			secretCol = i
		}
	}
	query := `SELECT ` + strings.Join(quoteIdentSlice(colNames), ", ") + ` FROM "` + table + `"`
	err = db.Q().ScanRows(ctx, query, func(scan func(dest ...any) error) (bool, error) {
		vals := make([]any, len(colNames))
		ptrs := make([]any, len(colNames))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := scan(ptrs...); err != nil {
			return false, err
		}
		var fb, pb strings.Builder
		for i, v := range vals {
			if i > 0 {
				fb.WriteByte('|')
				pb.WriteByte('|')
			}
			enc := encodeValue(v)
			fb.WriteString(enc)
			if i == secretCol && v != nil {
				pb.WriteString(`s:"<sealed-app-key>"`)
			} else {
				pb.WriteString(enc)
			}
		}
		fullRows = append(fullRows, fb.String())
		portableRows = append(portableRows, pb.String())
		return true, nil
	})
	if err != nil {
		return nil, nil, err
	}
	slices.Sort(fullRows)
	slices.Sort(portableRows)
	return fullRows, portableRows, nil
}

func quoteIdentSlice(names []string) []string {
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = `"` + n + `"`
	}
	return out
}

func encodeValue(v any) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case int64:
		return "i:" + strconv.FormatInt(x, 10)
	case float64:
		return "f:" + strconv.FormatFloat(x, 'g', -1, 64)
	case bool:
		if x {
			return "b:1"
		}
		return "b:0"
	case string:
		return fmt.Sprintf("s:%q", x)
	case []byte:
		return "x:" + hex.EncodeToString(x)
	default:
		return fmt.Sprintf("u:%T:%v", x, x)
	}
}
