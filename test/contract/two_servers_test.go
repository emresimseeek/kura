package contract

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/store"
)

func waitReady(t *testing.T, srv *server) {
	t.Helper()
	client := &http.Client{Timeout: 2 * time.Second}
	deadline := time.Now().Add(10 * time.Second)
	for {
		resp, err := client.Get(srv.url + "/api/v1/ready")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s did not answer 200 on /api/v1/ready within 10s:\n%s", srv.url, srv.log.tail(20))
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func waitForLog(t *testing.T, srv *server, text string) {
	t.Helper()
	for {
		found, more := srv.log.wrote(text)
		if found {
			return
		}
		select {
		case <-more:
		case <-srv.exited:
			t.Fatalf("the server ended without %q in its log:\n%s", text, srv.log.tail(40))
		case <-t.Context().Done():
			t.Fatalf("the test ended before the server wrote %q:\n%s", text, srv.log.tail(40))
		}
	}
}

func TestTwoServersOnPostgres(t *testing.T) {
	if os.Getenv("KURA_CONTRACT") != "postgres" {
		t.Skip("set KURA_CONTRACT=postgres to run two servers on one PostgreSQL database")
	}
	t.Parallel()
	needServer(t)

	bin, err := kuraBinary()
	if err != nil {
		t.Fatal(err)
	}
	dbURL, drop, err := database()
	if err != nil {
		t.Fatal(err)
	}
	// Registered before server cleanups so drop runs after both servers stop.
	t.Cleanup(drop)

	dir1, err := os.MkdirTemp(tempRoot, "two-a-")
	if err != nil {
		t.Fatal(err)
	}
	dir2, err := os.MkdirTemp(tempRoot, "two-b-")
	if err != nil {
		t.Fatal(err)
	}

	keyBytes := make([]byte, 32)
	if _, err := rand.Read(keyBytes); err != nil {
		t.Fatal(err)
	}
	box := newMailbox(t)

	var (
		hookMu sync.Mutex
		hooks  []string
	)
	hookSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var payload struct {
			Kind     string `json:"kind"`
			IssueKey string `json:"issue_key"`
		}
		_ = json.Unmarshal(raw, &payload)
		hookMu.Lock()
		hooks = append(hooks, payload.Kind+" "+payload.IssueKey)
		hookMu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(hookSrv.Close)

	env := map[string]string{
		"KURA_SECRET_KEY":             hex.EncodeToString(keyBytes),
		"KURA_SMTP_URL":               "smtp://" + box.addr,
		"KURA_SMTP_FROM":              "kura@example.com",
		"KURA_ALLOW_PRIVATE_WEBHOOKS": "true",
	}

	migrate := exec.Command(bin, "migrate")
	migrate.Dir = dir1
	migrate.Env = serverEnv("127.0.0.1:0", "http://127.0.0.1", dir1, dbURL, env)
	if out, err := migrate.CombinedOutput(); err != nil {
		t.Fatalf("%s migrate failed: %v\n%s", bin, err, out)
	}

	s1, err := startBinary(bin, dir1, dbURL, func() {}, env)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s1.stop)
	waitReady(t, s1)
	waitForLog(t, s1, "running background work")

	s2, err := startBinary(bin, dir2, dbURL, func() {}, env)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s2.stop)
	waitReady(t, s2)
	waitForLog(t, s2, "another server runs background work; waiting")

	ctx := t.Context()
	db, err := store.Open(ctx, dbURL, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	var heldCount int
	if err := db.Q().Get(ctx, &heldCount, `SELECT COUNT(*) FROM pg_locks
		WHERE locktype = 'advisory' AND database = (SELECT oid FROM pg_database WHERE datname = current_database())
			AND objid = 727373 AND granted`); err != nil {
		t.Fatal(err)
	}
	if heldCount != 1 {
		t.Fatalf("granted jobs advisory locks = %d, want 1", heldCount)
	}

	c1 := s1.client("two-admin")
	account := rawObject(t, c1, "POST", "/setup", obj{
		"name":      "Olga Example",
		"email":     "olga@example.com",
		"password":  password,
		"workspace": "TwoServers",
		"locale":    "en",
	})
	c1.id, c1.email = str(account, "id"), "olga@example.com"
	// Reminder emails go only to verified addresses with email notifications enabled.
	if err := db.Q().Exec(ctx, `UPDATE users SET email_verified_at = ? WHERE id = ?`, store.Now(), c1.id); err != nil {
		t.Fatal(err)
	}
	rawObject(t, c1, "PATCH", "/me/notification-settings", obj{"email": true})
	ws := str(rawList(t, c1, "/workspaces")[0], "id")
	proj := rawObject(t, c1, "POST", "/workspaces/"+ws+"/projects", obj{"name": "Two", "key": "TWO"})
	projID := str(proj, "id")

	rawObject(t, c1, "POST", "/admin/webhooks", obj{
		"workspace_id": ws,
		"name":         "Hook",
		"url":          hookSrv.URL,
		"event_kinds":  []string{"issue.created"},
	})
	keyObj := rawObject(t, c1, "POST", "/me/api-keys", obj{
		"name":        "BothServersKey",
		"scopes":      []string{"read", "write"},
		"project_ids": []string{},
	})
	keyID, keyTok := str(keyObj, "id"), str(keyObj, "token")

	// Sign in to s2 as well so requests hit the standby directly.
	c2 := s2.client("two-admin-b")
	rawObject(t, c2, "POST", "/auth/login", obj{"email": "olga@example.com", "password": password})

	// Make API key calls against both servers (each flushes its own memory).
	k1 := s1.client("key-a")
	k1.token = keyTok
	rawObject(t, k1, "GET", "/me", nil)
	k2 := s2.client("key-b")
	k2.token = keyTok
	rawList(t, k2, "/workspaces/"+ws+"/projects")

	// Create an issue and an invitation through s2 (the standby without the lock).
	// s1 must still deliver both on its regular rhythm, once each.
	issue1 := rawObject(t, c2, "POST", "/projects/"+projID+"/issues", obj{"title": "From standby"})
	issue1Key := str(issue1, "key")
	rawObject(t, c2, "POST", "/workspaces/"+ws+"/invitations", obj{"email": "invite1@example.com", "role": "viewer"})

	hookCount := func(want string) int {
		hookMu.Lock()
		defer hookMu.Unlock()
		n := 0
		for _, h := range hooks {
			if h == want {
				n++
			}
		}
		return n
	}
	waitHook := func(want string) {
		t.Helper()
		deadline := time.Now().Add(25 * time.Second)
		for hookCount(want) == 0 {
			if time.Now().After(deadline) {
				hookMu.Lock()
				got := append([]string(nil), hooks...)
				hookMu.Unlock()
				t.Fatalf("webhook %q did not arrive within 25s (got %v)", want, got)
			}
			time.Sleep(100 * time.Millisecond)
		}
	}

	var (
		mailMu sync.Mutex
		mails  []string
	)
	stopMail := make(chan struct{})
	mailDone := make(chan struct{})
	go func() {
		defer close(mailDone)
		for {
			select {
			case <-stopMail:
				return
			case m := <-box.mails:
				mailMu.Lock()
				mails = append(mails, m)
				mailMu.Unlock()
			}
		}
	}()
	t.Cleanup(func() {
		close(stopMail)
		<-mailDone
	})

	mailCount := func(substr string) int {
		mailMu.Lock()
		defer mailMu.Unlock()
		n := 0
		for _, m := range mails {
			if strings.Contains(m, substr) {
				n++
			}
		}
		return n
	}
	waitMail := func(substr string) {
		t.Helper()
		deadline := time.Now().Add(25 * time.Second)
		for mailCount(substr) == 0 {
			if time.Now().After(deadline) {
				t.Fatalf("mail matching %q did not arrive within 25s", substr)
			}
			time.Sleep(100 * time.Millisecond)
		}
	}

	waitHook("issue.created " + issue1Key)
	waitMail("invite1@example.com")

	// Confirm API key calls from both processes are recorded.
	deadline := time.Now().Add(15 * time.Second)
	for {
		calls := rawList(t, c1, "/me/api-keys/"+keyID+"/calls")
		var sawMe, sawProjects bool
		for _, call := range calls {
			switch str(call, "action") {
			case "GET /me":
				sawMe = true
			case "GET /workspaces/{id}/projects":
				sawProjects = true
			}
		}
		if sawMe && sawProjects {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("expected calls from both servers, got %v", calls)
		}
		time.Sleep(100 * time.Millisecond)
	}

	// Insert a due reminder before stopping s1 so s2 runs upkeep immediately on takeover.
	const reminderNote = "two-servers-reminder-note"
	remID := store.NewID()
	now := store.Now()
	if err := db.Q().Insert(ctx, "reminders", "id, user_id, issue_id, note, remind_at, created_at",
		remID, c1.id, str(issue1, "id"), reminderNote, now-1000, now-2000); err != nil {
		t.Fatal(err)
	}

	s1.stop()
	waitForLog(t, s2, "running background work")

	// Trigger a second issue and invitation after takeover so we know both upkeep
	// and deliver ran on s2 before asserting the earlier items fired only once.
	issue2 := rawObject(t, c2, "POST", "/projects/"+projID+"/issues", obj{"title": "After takeover"})
	issue2Key := str(issue2, "key")
	rawObject(t, c2, "POST", "/workspaces/"+ws+"/invitations", obj{"email": "invite2@example.com", "role": "viewer"})

	waitMail(reminderNote)
	waitHook("issue.created " + issue2Key)
	waitMail("invite2@example.com")

	if got := hookCount("issue.created " + issue1Key); got != 1 {
		t.Errorf("webhook for %s arrived %d times, want 1", issue1Key, got)
	}
	if got := hookCount("issue.created " + issue2Key); got != 1 {
		t.Errorf("webhook for %s arrived %d times, want 1", issue2Key, got)
	}
	if got := mailCount("invite1@example.com"); got != 1 {
		t.Errorf("mail to invite1@example.com arrived %d times, want 1", got)
	}
	if got := mailCount("invite2@example.com"); got != 1 {
		t.Errorf("mail to invite2@example.com arrived %d times, want 1", got)
	}
	if got := mailCount(reminderNote); got != 1 {
		t.Errorf("reminder mail arrived %d times, want 1", got)
	}
	var toldCount int
	if err := db.Q().Get(ctx, &toldCount, `SELECT COUNT(*) FROM reminders WHERE note = ? AND told_at IS NOT NULL`, reminderNote); err != nil {
		t.Fatal(err)
	}
	if toldCount != 1 {
		t.Errorf("told reminders = %d, want 1", toldCount)
	}
}
