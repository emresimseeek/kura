// These tests run the background work on a made-up clock, on which months take
// seconds. See testing/synctest.
package jobs_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
	_ "time/tzdata"

	"github.com/emresimseeek/kura/internal/config"
	"github.com/emresimseeek/kura/internal/jobs"
	"github.com/emresimseeek/kura/internal/service"
	"github.com/emresimseeek/kura/internal/service/servicetest"
	"github.com/emresimseeek/kura/internal/store"
	"github.com/emresimseeek/kura/internal/store/storetest"
)

// The server stands where clocks change on 26 March of the years used here.
func TestMain(m *testing.M) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		panic(err)
	}
	time.Local = berlin
	os.Exit(m.Run())
}

func ptr[T any](v T) *T { return &v }

// receiver collects webhooks. It lives outside of the made-up clock, which
// stands still while a connection is open, so it closes each one.
type receiver struct {
	*httptest.Server
	mu     sync.Mutex
	status int
	got    []string
}

func newReceiver(t *testing.T) *receiver {
	r := &receiver{status: 204}
	r.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var body struct {
			Kind     string `json:"kind"`
			IssueKey string `json:"issue_key"`
		}
		raw, _ := io.ReadAll(req.Body)
		_ = json.Unmarshal(raw, &body)
		r.mu.Lock()
		defer r.mu.Unlock()
		r.got = append(r.got, body.Kind+" "+body.IssueKey)
		w.Header().Set("Connection", "close")
		w.WriteHeader(r.status)
	}))
	t.Cleanup(r.Close)
	return r
}

func (r *receiver) answer(status int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.status = status
}

func (r *receiver) take() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := r.got
	r.got = nil
	return out
}

type world struct {
	*service.Service
	t     *testing.T
	year  int
	hooks *receiver
	log   *bytes.Buffer
	owner service.Actor
	ws    string
	p     service.ProjectDetail
	stop  func()
}

func (w *world) ok(err error) {
	w.t.Helper()
	if err != nil {
		w.t.Fatal(err)
	}
}

// start runs the background work until stop. A webhook whose answer is not there
// yet when the server ends is sent again later, so stop lets the answer arrive.
func (w *world) start() {
	ctx, cancel := context.WithCancel(w.t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		jobs.RunWithoutLock(ctx, w.Service)
	}()
	w.stop = func() {
		synctest.Wait()
		cancel()
		<-done
	}
}

// at is a time in the year of the test, on the clock of the server.
func (w *world) at(text string) time.Time {
	w.t.Helper()
	t, err := time.ParseInLocation("2006-01-02 15:04", fmt.Sprintf("%d-%s", w.year, text), time.Local)
	w.ok(err)
	return t
}

func (w *world) date(text string) *string { return ptr(fmt.Sprintf("%d-%s", w.year, text)) }

// skipTo passes time without background work, as when the server is off.
func (w *world) skipTo(text string) {
	w.t.Helper()
	wait := time.Until(w.at(text))
	if wait < 0 {
		w.t.Fatalf("%s has passed", text)
	}
	time.Sleep(wait)
}

// watch runs the background work from one time to another, and notes when the
// receiver gets something.
func (w *world) watch(from, to string) []string {
	w.t.Helper()
	w.skipTo(from)
	w.start()
	defer w.stop()
	var out []string
	for end := w.at(to); time.Now().Before(end); time.Sleep(10 * time.Second) {
		for _, got := range w.hooks.take() {
			out = append(out, time.Now().Format("01-02 15:04 ")+got)
		}
	}
	return out
}

func (w *world) equal(what string, got, want []string) {
	w.t.Helper()
	if !slices.Equal(got, want) {
		w.t.Errorf("%s:\n got %s\nwant %s", what, strings.Join(got, ", "), strings.Join(want, ", "))
	}
}

func (w *world) issue(in service.IssueInput) service.IssueDetail {
	w.t.Helper()
	if in.Title == nil {
		in.Title = ptr("Something")
	}
	is, err := w.CreateIssue(w.t.Context(), w.owner, w.p.ID, in)
	w.ok(err)
	return is
}

func (w *world) status(name string) *string {
	return &w.p.Statuses[slices.IndexFunc(w.p.Statuses, func(s service.Status) bool { return s.Name == name })].ID
}

func (w *world) finish(id string) {
	w.t.Helper()
	_, err := w.MoveIssue(w.t.Context(), w.owner, id, service.MoveInput{StatusID: w.status("Done")})
	w.ok(err)
}

// hook makes a webhook and returns how to remove it.
func (w *world) hook(agent string, kinds ...string) (id string, remove func()) {
	w.t.Helper()
	h, _, err := w.CreateWebhook(w.t.Context(), w.owner, w.ws, service.WebhookInput{Name: ptr("Hook"), URL: &w.hooks.URL, AgentID: &agent, EventKinds: &kinds})
	w.ok(err)
	return h.ID, func() { w.ok(w.DeleteWebhook(w.t.Context(), w.owner, h.ID)) }
}

func (w *world) agent(name string) service.Actor {
	w.t.Helper()
	m, err := w.CreateAgent(w.t.Context(), w.owner, w.ws, name)
	w.ok(err)
	return service.Actor{UserID: m.User.ID, Kind: "agent", Via: "api", KeyID: "key", Scopes: []string{"read", "write"}}
}

func (w *world) setUp(d store.Dialect) {
	t, ctx := w.t, w.t.Context()
	db := storetest.Empty(t, d)
	w.ok(db.Migrate(ctx))
	cfg := config.Config{DataDir: t.TempDir(), BaseURL: "http://kura.test", SecretKey: bytes.Repeat([]byte{7}, 32), AllowPrivateWebhooks: true, BackupKeep: 3}
	var err error
	w.Service, err = service.New(db, cfg, slog.New(slog.NewTextHandler(w.log, nil)), "test")
	w.ok(err)
	w.HTTP = servicetest.LocalHTTP(t)
	u, _, err := w.Setup(ctx, service.SetupInput{Name: "Olga Owner", Email: "olga@example.com", Password: "made-up-password-1", Workspace: "Nova", TimeZone: "Europe/Berlin"}, "", "")
	w.ok(err)
	w.owner = service.Actor{UserID: u.ID, Kind: "human", Via: "web", IsAdmin: true, SessionID: "session"}
	all, err := w.Workspaces(ctx, w.owner)
	w.ok(err)
	w.ws = all[0].ID
	w.p, err = w.CreateProject(ctx, w.owner, w.ws, service.ProjectInput{Name: ptr("Nova"), Key: ptr("NOVA")})
	w.ok(err)
}

func TestOverTime(t *testing.T) {
	// A year has the same days as the one 28 years before. The databases do not
	// share one, because IDs are made for a time and never go back.
	for i, d := range []store.Dialect{store.SQLite, store.Postgres} {
		t.Run(string(d), func(t *testing.T) {
			hooks := newReceiver(t)
			synctest.Test(t, func(t *testing.T) {
				w := &world{t: t, year: 2000 + 28*i, hooks: hooks, log: &bytes.Buffer{}}
				time.Sleep(time.Until(time.Date(w.year, 1, 2, 12, 0, 0, 0, time.Local)))
				w.setUp(d)
				for _, step := range []func(){w.agents, w.retries, w.wakes, w.months, w.clockChange, w.trash, w.backups} {
					step()
				}
				if strings.Contains(w.log.String(), "level=ERROR") {
					t.Error(w.log.String())
				}
			})
		})
	}
}

func (w *world) agentState(id, want string) {
	w.t.Helper()
	is, err := w.Issue(w.t.Context(), w.owner, id)
	w.ok(err)
	if is.AgentState == nil {
		is.AgentState = ptr("missing")
	}
	if *is.AgentState != want {
		w.t.Errorf("%s: the state is %s, want %s", time.Now().Format(time.DateTime), *is.AgentState, want)
	}
}

// agents that do not begin within ten minutes show as not started.
func (w *world) agents() {
	bot := w.agent("Late Bot")
	_, remove := w.hook(bot.UserID, "agent.assigned")
	defer remove()
	w.start()
	defer w.stop()
	screen := w.Live.Subscribe(w.owner.UserID, 0)
	defer w.Live.Unsubscribe(screen)
	is := w.issue(service.IssueInput{AssigneeID: &bot.UserID})
	time.Sleep(9 * time.Minute)
	w.agentState(is.ID, "queued")
	for len(screen.C) > 0 {
		<-screen.C
	}
	time.Sleep(2 * time.Minute)
	w.agentState(is.ID, "not_started")
	if len(screen.C) != 1 {
		w.t.Errorf("%d live messages about an agent that did not start", len(screen.C))
	}
	w.equal("the agent got", w.hooks.take(), []string{"agent.assigned " + is.Key})
}

// retries come at the times that docs/agents.md names.
func (w *world) retries() {
	hook, remove := w.hook("", "issue.created")
	defer remove()
	w.hooks.answer(500)
	defer w.hooks.answer(204)
	start := time.Now()
	w.issue(service.IssueInput{})
	var due time.Duration
	for i, wait := range []time.Duration{0, 10 * time.Second, time.Minute, 5 * time.Minute, 30 * time.Minute, 2 * time.Hour, 6 * time.Hour} {
		due += wait
		if wait > 5*time.Minute {
			// The server can be off meanwhile.
			time.Sleep(wait - 2*time.Minute)
		}
		w.start()
		var got []string
		for time.Since(start) < due+2*time.Minute && len(got) == 0 {
			time.Sleep(time.Second)
			got = w.hooks.take()
		}
		w.stop()
		// The work looks every ten seconds, and each try begins a little late.
		if n, late := len(got), time.Since(start)-due; n != 1 || late < 0 || late > time.Duration(i+1)*11*time.Second {
			w.t.Errorf("try %d: %d requests %s after it was due", i+1, n, late)
		}
	}
	time.Sleep(12 * time.Hour)
	w.start()
	defer w.stop()
	time.Sleep(time.Minute)
	all, err := w.Deliveries(w.t.Context(), w.owner, hook, service.DeliveryQuery{})
	w.ok(err)
	if n := len(w.hooks.take()); n != 0 || len(all) != 1 || all[0].State != "failed" || all[0].Attempts != 7 {
		w.t.Errorf("%d more requests, and the deliveries are %+v", n, all)
	}
}

// wakes of one agent by another are limited, but only for a while.
func (w *world) wakes() {
	ctx := w.t.Context()
	one, two := w.agent("One"), w.agent("Two")
	hook, remove := w.hook(two.UserID, "agent.assigned", "mentioned")
	defer remove()
	before := 0
	woken := func(what string, want int) {
		w.t.Helper()
		all, err := w.Deliveries(ctx, w.owner, hook, service.DeliveryQuery{Limit: 200})
		w.ok(err)
		if got := len(all) - before; got != want {
			w.t.Errorf("%s: woken %d times, want %d", what, got, want)
		}
		before = len(all)
	}
	is := w.issue(service.IssueInput{})
	name := func(by service.Actor, times int) {
		for range times {
			_, err := w.AddComment(ctx, by, is.ID, "", "[@Two](/u/"+two.UserID+")", "")
			w.ok(err)
			time.Sleep(time.Second)
		}
	}
	name(one, 12)
	woken("one issue", 10)
	time.Sleep(23 * time.Hour)
	name(one, 1)
	woken("the same day", 0)
	time.Sleep(time.Hour)
	name(one, 1)
	woken("a day later", 1)
	// The key of a person counts too, because an agent may be using it.
	key := w.owner
	key.Via, key.KeyID, key.Scopes = "api", "key", []string{"read", "write"}
	name(key, 12)
	woken("a person with a key", 10)
	name(w.owner, 1)
	name(key, 1)
	woken("after the person came by", 2)

	time.Sleep(time.Hour)
	var last service.IssueDetail
	assign := func(times int) {
		for range times {
			var err error
			last, err = w.CreateIssue(ctx, one, w.p.ID, service.IssueInput{Title: ptr("For you"), AssigneeID: &two.UserID})
			w.ok(err)
			time.Sleep(time.Second)
		}
	}
	assign(62)
	woken("many issues", 60)
	w.agentState(last.ID, "not_started")
	time.Sleep(time.Hour)
	assign(1)
	woken("an hour later", 1)
	w.agentState(last.ID, "queued")
}

// next returns the only open issue with a title.
func (w *world) next(title string) service.IssueDetail {
	w.t.Helper()
	list, err := w.Issues(w.t.Context(), w.owner, w.ws, service.IssueFilter{Q: title, Category: []string{"todo"}})
	w.ok(err)
	if len(list.Items) != 1 {
		w.t.Fatalf("%d open issues %q", len(list.Items), title)
	}
	is, err := w.Issue(w.t.Context(), w.owner, list.Items[0].ID)
	w.ok(err)
	return is
}

// months have different lengths, and an issue for the 31st stays one.
func (w *world) months() {
	const title = "Close the books"
	w.issue(service.IssueInput{Title: ptr(title), StartDate: w.date("01-29"), DueDate: w.date("01-31"), Recurrence: ptr("1m")})
	var got []string
	for range 4 {
		w.finish(w.next(title).ID)
		is := w.next(title)
		got = append(got, (*is.StartDate)[5:]+" to "+(*is.DueDate)[5:])
	}
	w.equal("dates of a monthly issue", got, []string{"02-27 to 02-29", "03-29 to 03-31", "04-28 to 04-30", "05-29 to 05-31"})
	// Someone who moves the date wants the new day from then on.
	w.finish(w.next(title).ID)
	_, err := w.UpdateIssue(w.t.Context(), w.owner, w.next(title).ID, service.IssueInput{DueDate: w.date("06-29")})
	w.ok(err)
	w.finish(w.next(title).ID)
	if is := w.next(title); (*is.DueDate)[5:] != "07-29" {
		w.t.Errorf("after a new date the next one is %s", *is.DueDate)
	}
}

// clockChange is the night to 26 March, in which an hour is missing.
func (w *world) clockChange() {
	_, remove := w.hook("", "issue.due", "issue.overdue")
	defer remove()
	w.skipTo("03-25 12:00")
	daily := w.issue(service.IssueInput{Title: ptr("Water the plants"), DueDate: w.date("03-25"), Recurrence: ptr("1d")})
	a, b := w.issue(service.IssueInput{DueDate: w.date("03-26")}), w.issue(service.IssueInput{DueDate: w.date("03-27")})
	done := w.issue(service.IssueInput{DueDate: w.date("03-26")})
	got := w.watch("03-25 12:00", "03-25 12:01")
	got = append(got, w.watch("03-25 22:58", "03-26 00:30")...)
	// It is still the 25th in UTC.
	w.finish(daily.ID)
	if due := *w.next("Water the plants").DueDate; due[5:] != "03-27" {
		w.t.Errorf("the daily issue is due on %s", due)
	}
	got = append(got, w.watch("03-26 23:29", "03-26 23:30")...)
	w.finish(w.next("Water the plants").ID)
	if due := *w.next("Water the plants").DueDate; due[5:] != "03-28" {
		w.t.Errorf("the daily issue is due on %s", due)
	}
	w.finish(w.next("Water the plants").ID)
	w.ok(w.DeleteIssue(w.t.Context(), w.owner, w.next("Water the plants").ID, false))
	w.finish(done.ID)
	got = append(got, w.watch("03-26 23:58", "03-27 00:02")...)
	got = append(got, w.watch("03-27 23:58", "03-28 00:02")...)
	w.equal("told", got, []string{
		"03-25 12:00 issue.due " + daily.Key,
		"03-25 23:00 issue.due " + a.Key, "03-25 23:00 issue.due " + done.Key,
		"03-26 00:00 issue.overdue " + daily.Key,
		"03-27 00:00 issue.overdue " + a.Key, "03-27 00:00 issue.due " + b.Key,
		"03-28 00:00 issue.overdue " + b.Key,
	})

	// What became due while the server was off is told, unless it is long ago.
	w.issue(service.IssueInput{DueDate: w.date("03-28")})
	late := w.issue(service.IssueInput{DueDate: w.date("03-29")})
	w.equal("told late", w.watch("03-31 12:00", "03-31 12:05"), []string{"03-31 12:00 issue.overdue " + late.Key})
}

// trash is emptied after 30 days.
func (w *world) trash() {
	ctx := w.t.Context()
	is := w.issue(service.IssueInput{})
	spaces, err := w.Spaces(ctx, w.owner, w.ws)
	w.ok(err)
	page, err := w.CreatePage(ctx, w.owner, spaces[0].ID, service.NewPageInput{Title: "Old"})
	w.ok(err)
	child, err := w.CreatePage(ctx, w.owner, spaces[0].ID, service.NewPageInput{Title: "Below", ParentID: &page.ID})
	w.ok(err)
	kept, err := w.CreatePage(ctx, w.owner, spaces[0].ID, service.NewPageInput{Title: "Kept"})
	w.ok(err)
	w.ok(w.DeleteIssue(ctx, w.owner, is.ID, false))
	w.ok(w.DeletePage(ctx, w.owner, page.ID, false))
	there := func() (out string) {
		w.t.Helper()
		for _, id := range []string{page.ID, child.ID, kept.ID} {
			if _, err := w.Page(ctx, w.owner, id); err == nil {
				out += "page "
			}
		}
		if _, err := w.Issue(ctx, w.owner, is.ID); err == nil {
			out += "issue"
		}
		return out
	}
	time.Sleep(30*24*time.Hour - time.Minute)
	w.start()
	defer w.stop()
	time.Sleep(30 * time.Second)
	if got := there(); got != "page page page issue" {
		w.t.Errorf("before the end there is %q", got)
	}
	// The work looks every hour.
	time.Sleep(time.Hour)
	if got := there(); got != "page " {
		w.t.Errorf("after 30 days there is %q", got)
	}
}

// backups are written once a night, and the oldest ones go.
func (w *world) backups() {
	dir := w.t.TempDir()
	// As after a start with the new setting.
	w.skipTo("06-10 01:30")
	w.Cfg.BackupDir, w.Started = dir, time.Now()
	defer func() { w.Cfg.BackupDir = "" }()
	name := func(day string) string { return "kura-nightly-" + *w.date(day) + ".tar.gz" }
	for _, old := range []string{name("06-07"), name("06-08"), name("06-09"), "notes.txt"} {
		w.ok(os.WriteFile(filepath.Join(dir, old), nil, 0o600))
	}
	there := func() (out []string) {
		w.t.Helper()
		entries, err := os.ReadDir(dir)
		w.ok(err)
		for _, e := range entries {
			out = append(out, e.Name())
		}
		return out
	}
	w.watch("06-10 01:30", "06-10 02:45")
	w.equal("before the time", there(), []string{name("06-07"), name("06-08"), name("06-09"), "notes.txt"})
	w.watch("06-10 02:50", "06-10 05:00")
	w.watch("06-10 09:00", "06-10 10:05")
	w.watch("06-10 22:20", "06-10 23:30")
	w.equal("after the night", there(), []string{name("06-08"), name("06-09"), name("06-10"), "notes.txt"})
	if n := strings.Count(w.log.String(), "wrote the nightly backup"); n != 1 {
		w.t.Errorf("wrote %d backups in one night", n)
	}
	info, err := os.Stat(filepath.Join(dir, name("06-10")))
	w.ok(err)
	if info.Size() == 0 {
		w.t.Error("the backup is empty")
	}
	system, err := w.System(w.t.Context(), w.owner)
	w.ok(err)
	place := system.Storage.Backups[0]
	if c := place.Check; c == nil || c.State != "good" || c.Archive != name("06-10") || c.Issues == 0 || place.Problem != "" {
		w.t.Errorf("after reading it back the place is %+v with %+v", place, c)
	}
	// Nothing runs for two days, and the administrators hear of it once.
	heard := func() (out []string) {
		w.t.Helper()
		list, err := w.Notifications(w.t.Context(), w.owner, service.NotificationQuery{})
		w.ok(err)
		for _, n := range list.Items {
			if n.Details != nil {
				out = append(out, n.Event.Kind)
			}
		}
		return out
	}
	w.equal("while all is well", heard(), nil)
	for range 2 {
		time.Sleep(48 * time.Hour)
		w.ok(w.WatchBackups(w.t.Context()))
	}
	w.equal("without a backup", heard(), []string{"backup.failed"})
}
