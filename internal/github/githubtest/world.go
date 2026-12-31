// Package githubtest is a GitHub in memory for tests. All names in it are
// invented. It answers the calls of package github and signs messages like the
// real one, without a network and with a clock that only moves when it is told to.
package githubtest

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"iter"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/emresimseeek/kura/internal/github"
)

// Fake is a GitHub. Its methods can be used while it answers calls. Every change
// moves the clock on by a minute, so that no two have the same time.
type Fake struct {
	mu     sync.Mutex
	now    time.Time
	lastID int64
	repos  []*Repo
	apps   []*App
	codes  map[string]*App
	tokens map[string]*grant

	readersSeeDrafts bool
	hidesRights      bool
	pullsLate        bool
	pageSize         int
	faults           []int
	limitedUntil     time.Time
	calls            []string
	messages         []Message
}

// New makes an empty GitHub in the year 2026.
func New() *Fake {
	return &Fake{now: time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC), lastID: 1000, codes: map[string]*App{}, tokens: map[string]*grant{}}
}

// grant is what a token may see.
type grant struct {
	owner string
	repos []*Repo
	// app is set for the token of an installation.
	app     *App
	perms   map[string]string
	expires time.Time
	ends    bool
}

func (g *grant) allows(perm, level string) bool {
	if len(g.perms) == 0 {
		return level == "read"
	}
	return github.CoversPermissions(g.perms, map[string]string{perm: level})
}

// TokenInfo returns the scope, permissions and expiry of a minted token.
func (f *Fake) TokenInfo(token string) (repos []int64, perms map[string]string, expires time.Time, ok bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	g := f.tokens[token]
	if g == nil {
		return nil, nil, time.Time{}, false
	}
	for _, r := range g.repos {
		repos = append(repos, r.id)
	}
	return repos, maps.Clone(g.perms), g.expires, true
}

func (f *Fake) id() int64 {
	f.lastID++
	return f.lastID
}

// tick moves the clock and returns the new time.
func (f *Fake) tick() time.Time {
	f.now = f.now.Add(time.Minute)
	return f.now
}

// Now is the time here.
func (f *Fake) Now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now
}

// Pass lets time go by.
func (f *Fake) Pass(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.now = f.now.Add(d)
}

// ShowDrafts decides whether somebody who may only read sees drafts in lists. The
// documentation says no, so that is how it starts.
func (f *Fake) ShowDrafts(show bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.readersSeeDrafts = show
}

// LatePulls decides whether commits name their pull requests yet. GitHub can learn that a
// moment after a merge.
func (f *Fake) LatePulls(late bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pullsLate = late
}

// PageSize makes the pages of lists smaller than what is asked for.
func (f *Fake) PageSize(n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pageSize = n
}

// Fail answers the next calls with these statuses. 0 breaks the connection off.
func (f *Fake) Fail(statuses ...int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.faults = append(f.faults, statuses...)
}

// Limit answers every call that there were too many, for as long as d.
func (f *Fake) Limit(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.limitedUntil = f.now.Add(d)
}

// WithoutFaults runs fn while bypassing queued HTTP faults and rate limits, so
// test invariants can inspect GitHub state without consuming faults meant for
// the server under test.
func (f *Fake) WithoutFaults(fn func()) {
	f.mu.Lock()
	faults := f.faults
	limited := f.limitedUntil
	f.faults = nil
	f.limitedUntil = time.Time{}
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		f.faults = faults
		f.limitedUntil = limited
		f.mu.Unlock()
	}()
	fn()
}

// Calls returns what was asked for since the last time, such as "GET /user" and
// "Compare" for a query. An answer that nothing changed has " 304" behind it.
func (f *Fake) Calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.calls
	f.calls = nil
	return out
}

// Signing in

var key = sync.OnceValue(func() *rsa.PrivateKey {
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return k
})

// App is an app of an account.
type App struct {
	f         *Fake
	id        int64
	botUserID int64
	slug      string
	owner     string
	key       *rsa.PrivateKey
	// secret signs messages. A quiet app sends none.
	secret string
	quiet  bool

	installation int64
	paused       bool
	perms        map[string]string
	events       []string
	repos        []*Repo
	all          bool
}

func (a *App) grantedPerms() map[string]string {
	if a.perms == nil {
		return maps.Clone(github.Permissions)
	}
	return maps.Clone(a.perms)
}

func (a *App) subscribedEvents() []string {
	if a.events == nil {
		return slices.Clone(github.Events)
	}
	return slices.Clone(a.events)
}

// SetEvents sets the webhook events the app installation is subscribed to.
func (a *App) SetEvents(events []string) {
	a.f.mu.Lock()
	defer a.f.mu.Unlock()
	if events == nil {
		a.events = []string{}
		return
	}
	a.events = slices.Clone(events)
}

// SetPermissions sets the permissions granted to the app's installation.
func (a *App) SetPermissions(perms map[string]string) {
	a.f.mu.Lock()
	defer a.f.mu.Unlock()
	a.perms = maps.Clone(perms)
	if a.perms == nil {
		a.perms = map[string]string{}
	}
	if a.installation != 0 {
		a.tell("installation", map[string]any{"action": "new_permissions_accepted"})
	}
}

// Code plays that somebody created an app from a manifest. The result is what
// GitHub sends the browser back with.
func (f *Fake) Code(owner, manifest string) (string, *App) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var in struct {
		Name string `json:"name"`
		Hook struct {
			Active bool `json:"active"`
		} `json:"hook_attributes"`
	}
	if err := json.Unmarshal([]byte(manifest), &in); err != nil {
		panic(err)
	}
	a := &App{f: f, id: f.id(), botUserID: f.id(), owner: owner, key: key(), quiet: !in.Hook.Active}
	a.slug = strings.ToLower(strings.ReplaceAll(in.Name, " ", "-"))
	a.secret = fmt.Sprintf("message-secret-%d", a.id)
	code := fmt.Sprintf("code-%d", a.id)
	f.codes[code] = a
	return code, a
}

// NewApp is an app that sends messages and reads all repositories of its owner.
func (f *Fake) NewApp(owner string) *App {
	code, a := f.Code(owner, `{"name":"Kura","hook_attributes":{"active":true}}`)
	f.mu.Lock()
	delete(f.codes, code)
	f.apps = append(f.apps, a)
	f.mu.Unlock()
	a.Install()
	return a
}

// ID is the number of the app.
func (a *App) ID() int64 { return a.id }

// BotUserID is the user ID of the app's "<slug>[bot]" account, distinct from ID.
func (a *App) BotUserID() int64 { return a.botUserID }

// ClientID is its other ID, with which it signs in.
func (a *App) ClientID() string { return "Iv1." + strconv.FormatInt(a.id, 16) }

// Slug is its name in addresses.
func (a *App) Slug() string { return a.slug }

// Rename gives the app another name. GitHub sends no message for it.
func (a *App) Rename(slug string) {
	a.f.mu.Lock()
	defer a.f.mu.Unlock()
	a.slug = slug
}

// Secret is what its messages are signed with.
func (a *App) Secret() string { return a.secret }

// Key is its private key.
func (a *App) Key() string {
	return string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(a.key)}))
}

// Install lets the app read repositories, or all of its owner when none is given.
// A second time changes the choice.
func (a *App) Install(repos ...*Repo) int64 {
	a.f.mu.Lock()
	defer a.f.mu.Unlock()
	action := "added"
	if a.installation == 0 {
		a.installation, action = a.f.id(), "created"
	}
	a.repos, a.all = repos, len(repos) == 0
	event := "installation_repositories"
	if action == "created" {
		event = "installation"
	}
	a.tell(event, map[string]any{"action": action})
	return a.installation
}

// Uninstall takes the app away from the account.
func (a *App) Uninstall() {
	a.f.mu.Lock()
	defer a.f.mu.Unlock()
	a.tell("installation", map[string]any{"action": "deleted"})
	a.installation, a.repos, a.all = 0, nil, false
}

// Pause suspends the app, or lets it go on.
func (a *App) Pause(paused bool) {
	a.f.mu.Lock()
	defer a.f.mu.Unlock()
	a.paused = paused
	action := "unsuspend"
	if paused {
		action = "suspend"
	}
	a.tell("installation", map[string]any{"action": action})
}

// Token gives the token of a person for repositories.
func (f *Fake) Token(owner string, repos ...*Repo) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	t := fmt.Sprintf("github_pat_%d", f.id())
	f.tokens[t] = &grant{owner: owner, repos: repos}
	return t
}

// Expire lets the token of a person end at a time.
func (f *Fake) Expire(token string, at time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tokens[token].expires, f.tokens[token].ends = at, true
}

// Revoke ends a token at once.
func (f *Fake) Revoke(token string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.tokens, token)
}

// RevokeInstalled ends all tokens of installations, so that new ones are needed.
func (f *Fake) RevokeInstalled() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for t, g := range f.tokens {
		if g.app != nil {
			delete(f.tokens, t)
		}
	}
}

// Repositories

type commit struct {
	sha     string
	order   int64
	parents []string
	message string
	author  string
	bot     bool
	at      time.Time
	pulls   []int64
	build   string
	files   []github.CommitFile
}

type pull struct {
	number                   int64
	title, text, author      string
	bot, draft, fork         bool
	association              string
	branch, base, head       string
	state                    string
	mergeable                *bool
	mergeableState           string
	created, updated, merged time.Time
	// forkID is the repository of a fork, and from the commit where the work began.
	forkID int64
	from   string
}

type checkSuite struct {
	id         int64
	headSHA    string
	status     string
	conclusion string
	appSlug    string
}

type checkRun struct {
	id         int64
	suiteID    int64
	name       string
	headSHA    string
	status     string
	conclusion string
	url        string
	detailsURL string
	appSlug    string
}

type workflowRun struct {
	id           int64
	workflowID   int64
	suiteID      int64
	name         string
	path         string
	pathSet      bool
	event        string
	headBranch   string
	headSHA      string
	status       string
	conclusion   string
	url          string
	runNumber    int64
	runAttempt   int
	createdAt    time.Time
	runStartedAt time.Time
	repoID       int64
	headRepoID   int64
	repoName     string
	headRepoName string
}

type artifact struct {
	id               int64
	runID            int64
	name             string
	zip              []byte
	sizeInBytes      int64
	expired          bool
	digest           string
	noDigest         bool
	downloadStatus   int
	redirectLocation string
	repoID           int64
	headRepoID       int64
	omitWorkflowRun  bool
	createdAt        time.Time
	expiresAt        time.Time
}

// ArtifactInput configures a GitHub Actions artifact added to a fake repository.
type ArtifactInput struct {
	RunID            int64
	Name             string
	Zip              []byte
	SizeInBytes      int64
	Expired          bool
	Digest           string
	NoDigest         bool
	DownloadStatus   int
	RedirectLocation string
	RepoID           int64
	HeadRepoID       int64
	OmitWorkflowRun  bool
	CreatedAt        time.Time
	ExpiresAt        time.Time
}

type tagObject struct {
	sha     string
	tag     string
	message string
	object  string
	typ     string
}

type workflowJob struct {
	id          int64
	runID       int64
	runAttempt  int
	name        string
	headSHA     string
	status      string
	conclusion  string
	url         string
	createdAt   time.Time
	startedAt   time.Time
	completedAt time.Time
	steps       []github.WorkflowJobStep
	log         string
	logStatus   int
}

type release struct {
	id                          int64
	tag, title, notes, target   string
	draft, prerelease           bool
	created, published, updated time.Time
}

// Repo is a repository with one branch, main, and one commit to begin with.
type Repo struct {
	f        *Fake
	id       int64
	name     string
	former   []string
	private  bool
	deleted  bool
	number   int64
	branches map[string]string
	tags     map[string]string
	commits  map[string]*commit
	pulls    map[int64]*pull
	releases []*release

	issues     map[int64]*issue
	comments   []*comment
	labels     map[string]string
	milestones []*milestone
	// rights are what somebody may do, by name.
	rights   map[string]string
	noIssues bool

	checkSuites       []*checkSuite
	checkRuns         []*checkRun
	workflowRuns      []*workflowRun
	workflowJobs      []*workflowJob
	artifacts         []*artifact
	logRedirect       bool
	artifactRedirect  bool
	noSquash          bool
	noMergeCommit     bool
	noRebase          bool
	noDrafts          bool
	mergeStatus       int
	mergeMsg          string
	deleteRefStatus   int
	deleteRefMsg      string
	createTagStatus   int
	createTagMsg      string
	createRefStatus   int
	createRefMsg      string
	loseNextRefAnswer bool
	tagCreateCount    int
	refCreateCount    int
	tagObjects        map[string]tagObject
	mergedMethod      map[int64]string
	mergedCommit      map[int64]MergedCommit
	commitStatuses    map[string]string
	pullFiles         map[int64][]github.PullFile
}

// SetCreateTagFailure makes POST /git/tags return status and message (0 clears it).
func (r *Repo) SetCreateTagFailure(status int, msg string) {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	r.createTagStatus = status
	r.createTagMsg = msg
}

// SetCreateRefFailure makes POST /git/refs return status and message (0 clears it).
func (r *Repo) SetCreateRefFailure(status int, msg string) {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	r.createRefStatus = status
	r.createRefMsg = msg
}

// SetLoseNextRefAnswer makes the next POST /git/refs persist the ref and then drop the connection.
func (r *Repo) SetLoseNextRefAnswer(on bool) {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	r.loseNextRefAnswer = on
}

// TagCreateCount returns how many tag objects were created via POST /git/tags.
func (r *Repo) TagCreateCount() int {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	return r.tagCreateCount
}

// RefCreateCount returns how many refs were created via POST /git/refs.
func (r *Repo) RefCreateCount() int {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	return r.refCreateCount
}

// TagObjectMessage returns the stored annotated tag message for name, if any.
func (r *Repo) TagObjectMessage(name string) (string, bool) {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	for _, obj := range r.tagObjects {
		if obj.tag == name {
			return obj.message, true
		}
	}
	return "", false
}

// AddTagWorkflowRun adds a workflow run triggered by tagName on headSHA.
func (r *Repo) AddTagWorkflowRun(suiteID int64, tagName, headSHA, event, status, conclusion string) int64 {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	id := r.f.id()
	if event == "" {
		event = "push"
	}
	r.workflowRuns = append(r.workflowRuns, &workflowRun{
		id: id, workflowID: 1, suiteID: suiteID, name: "Release", event: event, headBranch: tagName,
		headSHA: headSHA, status: status, conclusion: conclusion,
		url: fmt.Sprintf("%s/actions/runs/%d", github.RepoURL(r.name), id),
	})
	return id
}

// TagCommit returns the commit SHA that tag name currently resolves to.
func (r *Repo) TagCommit(name string) string {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	return r.tags[name]
}

// SetPullFiles configures the files returned by GET /pulls/{number}/files.
func (r *Repo) SetPullFiles(number int64, files []github.PullFile) {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	if r.pullFiles == nil {
		r.pullFiles = map[int64][]github.PullFile{}
	}
	r.pullFiles[number] = append([]github.PullFile(nil), files...)
}

// SetMergeMethods configures which merge methods the repository allows.
func (r *Repo) SetMergeMethods(squash, merge, rebase bool) {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	r.noSquash = !squash
	r.noMergeCommit = !merge
	r.noRebase = !rebase
}

// SetNoDrafts makes draft pull request creation fail with HTTP 422.
func (r *Repo) SetNoDrafts(no bool) {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	r.noDrafts = no
}

// PullTitle returns the title of pull request number.
func (r *Repo) PullTitle(number int64) string {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	if p := r.pulls[number]; p != nil {
		return p.title
	}
	return ""
}

// PullBody returns the body text of pull request number.
func (r *Repo) PullBody(number int64) string {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	if p := r.pulls[number]; p != nil {
		return p.text
	}
	return ""
}

// SetMergeFailure makes PUT /pulls/{n}/merge return status and message (0 clears it).
func (r *Repo) SetMergeFailure(status int, msg string) {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	r.mergeStatus = status
	r.mergeMsg = msg
}

// SetDeleteRefFailure makes DELETE /git/refs/heads/{branch} return status and message (0 clears it).
func (r *Repo) SetDeleteRefFailure(status int, msg string) {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	r.deleteRefStatus = status
	r.deleteRefMsg = msg
}

// SetCommitStatus sets a legacy combined commit status for sha (empty clears it).
func (r *Repo) SetCommitStatus(sha, state string) {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	if r.commitStatuses == nil {
		r.commitStatuses = map[string]string{}
	}
	if state == "" {
		delete(r.commitStatuses, sha)
		return
	}
	r.commitStatuses[sha] = state
}

// MergedCommit records the commit_title and commit_message sent to PUT /pulls/{n}/merge.
type MergedCommit struct {
	Method     string
	Title      string
	Message    string
	HasTitle   bool
	HasMessage bool
}

// MergedMethod returns the merge method recorded when PR number was merged via API.
func (r *Repo) MergedMethod(number int64) string {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	return r.mergedMethod[number]
}

// MergedCommit returns the merge details recorded when PR number was merged via API.
func (r *Repo) MergedCommit(number int64) MergedCommit {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	return r.mergedCommit[number]
}

// IsPullDraft reports whether PR number is currently a draft.
func (r *Repo) IsPullDraft(number int64) bool {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	p := r.pulls[number]
	return p != nil && p.draft
}

// PullNodeID returns the deterministic GraphQL node ID for PR number.
func (r *Repo) PullNodeID(number int64) string {
	return fmt.Sprintf("PR_%d_%d", r.id, number)
}

// Tell sends a raw signed webhook event for this repository to subscribed apps.
func (r *Repo) Tell(event string, body map[string]any) {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	r.tell(event, body)
}

// ReopenPull reopens a closed non-merged pull request.
func (r *Repo) ReopenPull(number int64) {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	p := r.pulls[number]
	if p == nil || p.state == github.Merged {
		return
	}
	p.state = github.Open
	p.updated = r.f.tick()
	r.tellPull("reopened", p)
}

// NewRepo makes a repository such as nova-works/rocket.
func (f *Fake) NewRepo(name string, private bool) *Repo {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := &Repo{f: f, id: f.id(), name: name, private: private, branches: map[string]string{}, tags: map[string]string{},
		commits: map[string]*commit{}, pulls: map[int64]*pull{},
		issues: map[int64]*issue{}, labels: map[string]string{}, rights: map[string]string{"ada": "write"}}
	r.branches["main"] = r.commit("First commit", "ada", nil).sha
	f.repos = append(f.repos, r)
	return r
}

func (r *Repo) owner() string {
	owner, _, _ := strings.Cut(r.name, "/")
	return owner
}

// ID is the number that stays.
func (r *Repo) ID() int64 { return r.id }

// Name is the present name, with the owner in front.
func (r *Repo) Name() string {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	return r.name
}

// Rename gives another name, also one of another owner. The old one leads on.
func (r *Repo) Rename(name string) {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	r.former = append(r.former, r.name)
	r.name = name
}

// Delete removes the repository.
func (r *Repo) Delete() {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	r.deleted = true
}

func (r *Repo) commit(message, author string, parents []string) *commit {
	name, bot := strings.CutSuffix(author, "[bot]")
	c := &commit{order: r.f.id(), parents: parents, message: message, author: name, bot: bot, at: r.f.tick()}
	sum := sha256.Sum256(fmt.Appendf(nil, "%s %d", r.name, c.order))
	c.sha = hex.EncodeToString(sum[:20])
	r.commits[c.sha] = c
	return c
}

// Commit adds a commit to a branch and returns its ID. An author that ends with
// [bot] is a bot.
func (r *Repo) Commit(branch, author, message string) string {
	return r.CommitWithFiles(branch, author, message)
}

// CommitWithFiles adds a commit with explicit changed file metadata to branch.
func (r *Repo) CommitWithFiles(branch, author, message string, files ...github.CommitFile) string {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	c := r.commit(message, author, []string{r.branches[branch]})
	c.files = append([]github.CommitFile(nil), files...)
	r.branches[branch] = c.sha
	r.f.tick()
	r.tell("push", map[string]any{"ref": "refs/heads/" + branch, "after": c.sha})
	return c.sha
}

// MergeBranch appends a two-parent merge commit merging other into branch.
// Leave files empty to represent a clean merge, or pass files to simulate conflict
// resolution or manual edits inside the merge commit.
func (r *Repo) MergeBranch(branch, other, author, message string, files ...github.CommitFile) string {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	p1 := r.branches[branch]
	p2 := r.resolve(other)
	if p1 == "" || p2 == "" {
		panic(fmt.Sprintf("unknown branch or commit: %q %q", branch, other))
	}
	c := r.commit(message, author, []string{p1, p2})
	if len(files) > 0 {
		c.files = append([]github.CommitFile(nil), files...)
	}
	r.branches[branch] = c.sha
	r.f.tick()
	r.tell("push", map[string]any{"ref": "refs/heads/" + branch, "after": c.sha})
	return c.sha
}

// MultiParentCommit appends a commit with arbitrary parent refs to branch (for testing octopus or orphan commits).
func (r *Repo) MultiParentCommit(branch, author, message string, parents ...string) string {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	resolved := make([]string, 0, len(parents))
	for _, p := range parents {
		if sha := r.resolve(p); sha != "" {
			resolved = append(resolved, sha)
		}
	}
	c := r.commit(message, author, resolved)
	r.branches[branch] = c.sha
	r.f.tick()
	r.tell("push", map[string]any{"ref": "refs/heads/" + branch, "after": c.sha})
	return c.sha
}

// DeleteBranch removes a branch, as GitHub does after a merge when the repository is set so.
func (r *Repo) DeleteBranch(name string) {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	delete(r.branches, name)
}

// Branch starts a branch at a branch, tag or commit. For one that is there already
// it plays a force push.
func (r *Repo) Branch(name, at string) {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	r.branches[name] = r.resolve(at)
	r.f.tick()
	r.tell("push", map[string]any{"ref": "refs/heads/" + name, "after": r.branches[name], "forced": true})
}

// Orphan starts a branch that has nothing in common with the others.
func (r *Repo) Orphan(name string) string {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	c := r.commit("Begin anew", "ada", nil)
	r.branches[name] = c.sha
	return c.sha
}

// Tag sets a tag, or moves it, and returns the commit it stands at.
func (r *Repo) Tag(name, at string) string {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	return r.tag(name, at)
}

func (r *Repo) tag(name, at string) string {
	r.tags[name] = r.resolve(at)
	r.f.tick()
	r.tell("create", map[string]any{"ref": name, "ref_type": "tag"})
	return r.tags[name]
}

// Untag removes a tag. A release that it had becomes a draft.
func (r *Repo) Untag(name string) {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	delete(r.tags, name)
	r.tell("push", map[string]any{"ref": "refs/tags/" + name, "after": strings.Repeat("0", 40), "deleted": true})
	for _, rel := range r.releases {
		if rel.tag == name && !rel.draft {
			rel.draft, rel.updated = true, r.f.tick()
			r.tellRelease("unpublished", rel)
		}
	}
}

// Build sets the combined result of the checks: SUCCESS, FAILURE, ERROR, PENDING
// or EXPECTED.
func (r *Repo) Build(at, state string) {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	r.commits[r.resolve(at)].build = state
	r.f.tick()
	r.tell("check_suite", map[string]any{"action": "completed"})
}

// LogRedirect makes job log downloads return a 302 redirect to a hostless URL
// that rejects requests carrying an Authorization header.
func (r *Repo) LogRedirect(on bool) {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	r.logRedirect = on
}

// SetMergeable sets mergeability on a pull request.
func (r *Repo) SetMergeable(number int64, mergeable *bool, state string) {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	p := r.pull(number)
	if mergeable != nil {
		v := *mergeable
		p.mergeable = &v
	} else {
		p.mergeable = nil
	}
	p.mergeableState = state
	p.updated = r.f.tick()
	r.tellPull("synchronize", p)
}

// SetPullHead updates the head SHA of a pull request (for example after a human push).
func (r *Repo) SetPullHead(number int64, sha string) {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	p := r.pull(number)
	p.head = sha
	if !p.fork {
		r.branches[p.branch] = sha
	}
	p.updated = r.f.tick()
	r.tellPull("synchronize", p)
}

// PullHead returns the current head SHA of pull request number.
func (r *Repo) PullHead(number int64) string {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	return r.pull(number).head
}

// BranchHead returns the current commit SHA of branch.
func (r *Repo) BranchHead(branch string) string {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	return r.branches[branch]
}

// AddCheckSuite adds a check suite for headSHA and emits a check_suite webhook when completed.
func (r *Repo) AddCheckSuite(headSHA, status, conclusion string) int64 {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	s := &checkSuite{
		id:         r.f.id(),
		headSHA:    headSHA,
		status:     status,
		conclusion: conclusion,
		appSlug:    "github-actions",
	}
	r.checkSuites = append(r.checkSuites, s)
	r.f.tick()
	if status == "completed" {
		r.tell("check_suite", map[string]any{"action": "completed"})
	}
	return s.id
}

// SetCheckSuite updates the status and conclusion of an existing check suite.
func (r *Repo) SetCheckSuite(suiteID int64, status, conclusion string) {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	for _, s := range r.checkSuites {
		if s.id == suiteID {
			s.status = status
			s.conclusion = conclusion
			break
		}
	}
	r.f.tick()
	if status == "completed" {
		r.tell("check_suite", map[string]any{"action": "completed"})
	}
}

// AddCheckRun adds a check run inside suiteID.
func (r *Repo) AddCheckRun(suiteID int64, name, status, conclusion, rawURL string) int64 {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	var headSHA string
	for _, s := range r.checkSuites {
		if s.id == suiteID {
			headSHA = s.headSHA
			break
		}
	}
	id := r.f.id()
	if rawURL == "" {
		rawURL = fmt.Sprintf("%s/runs/%d", github.RepoURL(r.name), id)
	}
	r.checkRuns = append(r.checkRuns, &checkRun{
		id: id, suiteID: suiteID, name: name, headSHA: headSHA,
		status: status, conclusion: conclusion, url: rawURL, appSlug: "github-actions",
	})
	return id
}

// SetCheckRun updates the status and conclusion of an existing check run.
func (r *Repo) SetCheckRun(runID int64, status, conclusion string) {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	for _, cr := range r.checkRuns {
		if cr.id == runID {
			cr.status = status
			cr.conclusion = conclusion
			break
		}
	}
}

// SetCheckSuiteApp changes the app slug reported for an existing check suite.
func (r *Repo) SetCheckSuiteApp(suiteID int64, appSlug string) {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	for _, s := range r.checkSuites {
		if s.id == suiteID {
			s.appSlug = appSlug
			return
		}
	}
}

// AddWorkflowRun adds a GitHub Actions workflow run linked to suiteID.
func (r *Repo) AddWorkflowRun(suiteID int64, headSHA, status, conclusion string) int64 {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	id := r.f.id()
	r.workflowRuns = append(r.workflowRuns, &workflowRun{
		id: id, suiteID: suiteID, name: "CI", headSHA: headSHA,
		status: status, conclusion: conclusion, url: fmt.Sprintf("%s/actions/runs/%d", github.RepoURL(r.name), id),
	})
	return id
}

// AddWorkflowRunFor adds a GitHub Actions workflow run with workflow identity,
// event, branch, run number, attempt, and timestamps matching GitHub's REST API.
func (r *Repo) AddWorkflowRunFor(suiteID, workflowID int64, name, event, headBranch, headSHA, status, conclusion string) int64 {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	id := r.f.id()
	var runNumber int64
	if workflowID > 0 {
		for _, wr := range r.workflowRuns {
			if wr.workflowID == workflowID {
				runNumber++
			}
		}
		runNumber++
	}
	now := r.f.tick()
	started := now
	if status == "queued" {
		started = time.Time{}
	}
	if name == "" {
		name = "CI"
	}
	r.workflowRuns = append(r.workflowRuns, &workflowRun{
		id: id, workflowID: workflowID, suiteID: suiteID, name: name, event: event, headBranch: headBranch,
		headSHA: headSHA, status: status, conclusion: conclusion,
		url:          fmt.Sprintf("%s/actions/runs/%d", github.RepoURL(r.name), id),
		runNumber:    runNumber,
		runAttempt:   1,
		createdAt:    now,
		runStartedAt: started,
	})
	return id
}

// RerunWorkflowRun updates an existing workflow run in place as GitHub Actions
// does on a re-run: keeping id, check_suite_id, run_number, and created_at while
// incrementing run_attempt and advancing run_started_at.
func (r *Repo) RerunWorkflowRun(runID int64, status, conclusion string) {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	for _, wr := range r.workflowRuns {
		if wr.id == runID {
			if wr.runAttempt < 1 {
				wr.runAttempt = 1
			}
			wr.runAttempt++
			wr.status = status
			wr.conclusion = conclusion
			wr.runStartedAt = r.f.tick()
			return
		}
	}
}

// SetWorkflowRunTimes sets created_at and run_started_at for an existing workflow run.
func (r *Repo) SetWorkflowRunTimes(runID int64, createdAt, runStartedAt time.Time) {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	for _, wr := range r.workflowRuns {
		if wr.id == runID {
			wr.createdAt = createdAt
			wr.runStartedAt = runStartedAt
			return
		}
	}
}

// SetWorkflowRunSource sets event, workflow path, and repository/head_repository
// metadata for an existing workflow run. Passing an empty path clears path explicitly.
func (r *Repo) SetWorkflowRunSource(runID int64, event, path string, repoID, headRepoID int64, repoName, headRepoName string) {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	for _, wr := range r.workflowRuns {
		if wr.id == runID {
			wr.event = event
			wr.path = path
			wr.pathSet = true
			wr.repoID = repoID
			wr.headRepoID = headRepoID
			wr.repoName = repoName
			wr.headRepoName = headRepoName
			return
		}
	}
}

// SetArtifactRedirect makes artifact zip downloads answer with a 302 redirect
// to /_artifacts/{id}?sig=fake-artifact-sig, which rejects Authorization headers.
func (r *Repo) SetArtifactRedirect(on bool) {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	r.artifactRedirect = on
}

// AddArtifact attaches a GitHub Actions artifact to runID using defaults matching
// the repository and a computed sha256 digest of zipData.
func (r *Repo) AddArtifact(runID int64, name string, zipData []byte, expired bool) int64 {
	return r.AddArtifactWith(ArtifactInput{
		RunID:   runID,
		Name:    name,
		Zip:     zipData,
		Expired: expired,
	})
}

// AddArtifactWith attaches a GitHub Actions artifact with customizable metadata
// and fault injection options.
func (r *Repo) AddArtifactWith(in ArtifactInput) int64 {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	id := r.f.id()
	data := make([]byte, len(in.Zip))
	copy(data, in.Zip)
	size := in.SizeInBytes
	if size == 0 {
		size = int64(len(data))
	}
	digest := in.Digest
	if digest == "" && !in.NoDigest {
		sum := sha256.Sum256(data)
		digest = "sha256:" + hex.EncodeToString(sum[:])
	}
	created := in.CreatedAt
	if created.IsZero() {
		created = r.f.now
	}
	expires := in.ExpiresAt
	if expires.IsZero() {
		if in.Expired {
			expires = created.Add(-time.Hour)
		} else {
			expires = created.Add(90 * 24 * time.Hour)
		}
	}
	r.artifacts = append(r.artifacts, &artifact{
		id:               id,
		runID:            in.RunID,
		name:             in.Name,
		zip:              data,
		sizeInBytes:      size,
		expired:          in.Expired,
		digest:           digest,
		noDigest:         in.NoDigest,
		downloadStatus:   in.DownloadStatus,
		redirectLocation: in.RedirectLocation,
		repoID:           in.RepoID,
		headRepoID:       in.HeadRepoID,
		omitWorkflowRun:  in.OmitWorkflowRun,
		createdAt:        created,
		expiresAt:        expires,
	})
	return id
}

// AddWorkflowJob adds a job with plain-text log content to runID.
func (r *Repo) AddWorkflowJob(runID int64, name, status, conclusion, log string) int64 {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	var headSHA string
	for _, wr := range r.workflowRuns {
		if wr.id == runID {
			headSHA = wr.headSHA
			break
		}
	}
	id := r.f.id()
	r.workflowJobs = append(r.workflowJobs, &workflowJob{
		id: id, runID: runID, name: name, headSHA: headSHA,
		status: status, conclusion: conclusion, url: fmt.Sprintf("%s/actions/runs/%d/job/%d", github.RepoURL(r.name), runID, id),
		log: log,
	})
	return id
}

// SetWorkflowJobTimes sets created_at, started_at, and completed_at for jobID.
func (r *Repo) SetWorkflowJobTimes(jobID int64, createdAt, startedAt, completedAt time.Time) {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	for _, j := range r.workflowJobs {
		if j.id == jobID {
			j.createdAt = createdAt
			j.startedAt = startedAt
			j.completedAt = completedAt
			return
		}
	}
}

// SetWorkflowJobSteps sets the step metadata returned for jobID.
func (r *Repo) SetWorkflowJobSteps(jobID int64, steps []github.WorkflowJobStep) {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	for _, j := range r.workflowJobs {
		if j.id == jobID {
			j.steps = slices.Clone(steps)
			return
		}
	}
}

// SetWorkflowJobLogStatus makes the log endpoint for jobID return an HTTP error status.
func (r *Repo) SetWorkflowJobLogStatus(jobID int64, status int) {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	for _, j := range r.workflowJobs {
		if j.id == jobID {
			j.logStatus = status
			return
		}
	}
}

// resolve finds the commit of a revision, as git does for the forms used here.
func (r *Repo) resolve(at string) string {
	at = strings.TrimSuffix(at, "^{commit}")
	if name, ok := strings.CutPrefix(at, "refs/tags/"); ok {
		return r.tags[name]
	}
	if name, ok := strings.CutPrefix(at, "refs/heads/"); ok {
		return r.branches[name]
	}
	if sha := r.branches[at]; sha != "" {
		return sha
	}
	if sha := r.tags[at]; sha != "" {
		return sha
	}
	if github.CommitID.MatchString(at) {
		for sha := range r.commits {
			if strings.HasPrefix(sha, at) {
				return sha
			}
		}
	}
	return ""
}

// upTo returns the commits that can be reached from one, the oldest first.
func (r *Repo) upTo(sha string) []*commit {
	seen := map[string]bool{}
	var out []*commit
	next := []string{sha}
	for len(next) > 0 {
		sha, next = next[0], next[1:]
		c := r.commits[sha]
		if c == nil || seen[sha] {
			continue
		}
		seen[sha] = true
		out = append(out, c)
		next = append(next, c.parents...)
	}
	slices.SortFunc(out, func(a, b *commit) int { return int(a.order - b.order) })
	return out
}

// between returns what head has and base has not. related is false without a common
// commit.
func (r *Repo) between(base, head string) (out []*commit, related bool) {
	there := map[string]bool{}
	for _, c := range r.upTo(base) {
		there[c.sha] = true
	}
	for _, c := range r.upTo(head) {
		if there[c.sha] {
			related = true
		} else {
			out = append(out, c)
		}
	}
	return out, related
}

// Releases

// Release describes a release. Tag is needed, the rest is not.
type Release struct {
	Tag, Title, Notes string
	// Target is where a tag is made that is not there yet: main when empty.
	Target     string
	Draft      bool
	Prerelease bool
}

// Release publishes a release, or saves a draft, and returns its number.
func (r *Repo) Release(in Release) int64 {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	if in.Target == "" {
		in.Target = "main"
	}
	rel := &release{id: r.f.id(), tag: in.Tag, title: in.Title, notes: in.Notes, target: in.Target, draft: in.Draft, prerelease: in.Prerelease, created: r.f.tick()}
	rel.updated = rel.created
	r.releases = append(r.releases, rel)
	r.tellRelease("created", rel)
	if !in.Draft {
		r.publish(rel)
	}
	return rel.id
}

func (r *Repo) publish(rel *release) {
	if r.tags[rel.tag] == "" {
		r.tag(rel.tag, rel.target)
	}
	rel.draft, rel.published = false, r.f.tick()
	rel.updated = rel.published
	r.tellRelease("published", rel)
}

func (r *Repo) release(id int64) *release {
	i := slices.IndexFunc(r.releases, func(rel *release) bool { return rel.id == id })
	if i < 0 {
		panic(fmt.Sprintf("there is no release %d", id))
	}
	return r.releases[i]
}

// Publish publishes a draft.
func (r *Repo) Publish(id int64) {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	r.publish(r.release(id))
}

// Edit replaces title, notes and the mark of a release.
func (r *Repo) Edit(id int64, title, notes string, prerelease bool) {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	rel := r.release(id)
	rel.title, rel.notes, rel.prerelease, rel.updated = title, notes, prerelease, r.f.tick()
	r.tellRelease("edited", rel)
}

// Retag gives a draft another tag. One such as untagged-0ae4d098638d2ecff81c is what GitHub
// makes up when a program changes a draft without naming the tag.
func (r *Repo) Retag(id int64, tag string) {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	rel := r.release(id)
	rel.tag, rel.updated = tag, r.f.tick()
	r.tellRelease("edited", rel)
}

// TakeBack makes a draft of a published release again.
func (r *Repo) TakeBack(id int64) {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	rel := r.release(id)
	rel.draft, rel.updated = true, r.f.tick()
	r.tellRelease("unpublished", rel)
}

// Unrelease deletes a release or draft. Its tag stays.
func (r *Repo) Unrelease(id int64) {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	rel := r.release(id)
	r.f.tick()
	r.releases = slices.DeleteFunc(r.releases, func(other *release) bool { return other == rel })
	r.tellRelease("deleted", rel)
}

// Pull requests

// Pull describes a pull request. Base is main when empty.
type Pull struct {
	Title, Text, Author string
	Branch, Base        string
	Draft               bool
	// Fork says that it comes from another repository, by somebody who is
	// Association here, such as MEMBER or NONE.
	Fork        bool
	Association string
	// Commits are the messages of its commits. Without any it has one with its title.
	Commits []string
}

// Open opens a pull request and returns its number.
func (r *Repo) Open(in Pull) int64 {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	if in.Base == "" {
		in.Base = "main"
	}
	if in.Author == "" {
		in.Author = "ada"
	}
	if in.Association == "" {
		in.Association = "MEMBER"
	}
	if len(in.Commits) == 0 {
		in.Commits = []string{in.Title}
	}
	r.number++
	p := &pull{number: r.number, title: in.Title, text: in.Text, draft: in.Draft, fork: in.Fork, association: in.Association,
		branch: in.Branch, base: in.Base, state: github.Open}
	p.author, p.bot = strings.CutSuffix(in.Author, "[bot]")
	if p.fork {
		p.forkID = r.f.id()
	}
	p.from = r.branches[in.Base]
	p.head = p.from
	for _, message := range in.Commits {
		c := r.commit(message, in.Author, []string{p.head})
		c.pulls = []int64{p.number}
		p.head = c.sha
	}
	if !p.fork {
		r.branches[in.Branch] = p.head
	}
	p.created = r.f.tick()
	p.updated = p.created
	r.pulls[p.number] = p
	r.tellPull("opened", p)
	return p.number
}

func (r *Repo) pull(number int64) *pull {
	p := r.pulls[number]
	if p == nil {
		panic(fmt.Sprintf("there is no pull request %d", number))
	}
	return p
}

// EditPull replaces title and text, and whether it is a draft.
func (r *Repo) EditPull(number int64, title, text string, draft bool) {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	p := r.pull(number)
	p.title, p.text, p.draft, p.updated = title, text, draft, r.f.tick()
	r.tellPull("edited", p)
}

// Close closes a pull request without a merge.
func (r *Repo) Close(number int64) { r.setPull(number, github.Closed, "closed") }

// Reopen opens a closed pull request again.
func (r *Repo) Reopen(number int64) { r.setPull(number, github.Open, "reopened") }

func (r *Repo) setPull(number int64, state, action string) {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	p := r.pull(number)
	p.state, p.updated = state, r.f.tick()
	r.tellPull(action, p)
}

// Merge merges a pull request in one of the ways of GitHub: merge, squash or rebase.
func (r *Repo) Merge(number int64, how string) {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	p := r.pull(number)
	at := r.branches[p.base]
	mine, _ := r.between(p.from, p.head)
	switch how {
	case "merge":
		at = r.commit(fmt.Sprintf("Merge pull request #%d from %s/%s\n\n%s", p.number, r.owner(), p.branch, p.title), p.author, []string{at, p.head}).sha
	case "squash":
		at = r.commit(fmt.Sprintf("%s (#%d)\n\n%s", p.title, p.number, p.text), p.author, []string{at}).sha
	case "rebase":
		for _, c := range mine {
			at = r.commit(c.message, c.author, []string{at}).sha
			r.commits[at].pulls = []int64{p.number}
		}
	default:
		panic("there is no such way to merge: " + how)
	}
	r.commits[at].pulls = []int64{p.number}
	r.branches[p.base] = at
	p.state, p.merged = github.Merged, r.f.tick()
	p.updated = p.merged
	r.tellPull("closed", p)
	r.tell("push", map[string]any{"ref": "refs/heads/" + p.base, "after": at})
}

// Messages

// Message is a signed message, ready to be sent as often and in whatever order a
// test wants.
type Message struct {
	Event     string
	Body      []byte
	Signature string
}

// Request makes the request with which GitHub would bring the message.
func (m Message) Request(address string) *http.Request {
	r, err := http.NewRequest(http.MethodPost, address, strings.NewReader(string(m.Body)))
	if err != nil {
		panic(err)
	}
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("User-Agent", "GitHub-Hookshot/test")
	r.Header.Set(github.EventHeader, m.Event)
	r.Header.Set(github.SignatureHeader, m.Signature)
	return r
}

// Messages returns what was sent since the last time, in the order it happened.
func (f *Fake) Messages() []Message {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.messages
	f.messages = nil
	return out
}

func (a *App) tell(event string, body map[string]any) {
	if a.quiet {
		return
	}
	body["installation"] = map[string]any{"id": a.installation}
	raw, err := json.Marshal(body)
	if err != nil {
		panic(err)
	}
	a.f.messages = append(a.f.messages, Message{event, raw, github.Sign(a.secret, raw)})
}

func (a *App) sees(r *Repo) bool {
	return a.installation != 0 && (slices.Contains(a.repos, r) || a.all && strings.EqualFold(a.owner, r.owner()))
}

func (r *Repo) tell(event string, body map[string]any) {
	for _, a := range r.f.apps {
		if a.sees(r) && !a.paused {
			body["repository"] = r.json()
			a.tell(event, body)
		}
	}
}

func (r *Repo) tellRelease(action string, rel *release) {
	r.tell("release", map[string]any{"action": action, "release": r.releaseJSON(rel)})
}

func (r *Repo) tellPull(action string, p *pull) {
	r.tell("pull_request", map[string]any{"action": action, "number": p.number, "pull_request": r.pullJSON(p)})
}

// Orders returns a list in every order there is. Each result is a slice of its own.
// Seven things have 5040 orders, so keep lists short.
func Orders[T any](list []T) iter.Seq[[]T] {
	return func(yield func([]T) bool) { orders(nil, list, yield) }
}

func orders[T any](begun, rest []T, yield func([]T) bool) bool {
	if len(rest) == 0 {
		return yield(slices.Clone(begun))
	}
	for i := range rest {
		if !orders(append(slices.Clone(begun), rest[i]), slices.Delete(slices.Clone(rest), i, i+1), yield) {
			return false
		}
	}
	return true
}
