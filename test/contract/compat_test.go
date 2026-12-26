package contract

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/store"
)

// TestOldRelease migrates a database with this commit's binary, starts the
// previous release on it, and walks its main paths without enforcing this
// commit's docs/api.md response shapes (newer releases may add fields).
func TestOldRelease(t *testing.T) {
	oldBin := os.Getenv("KURA_CONTRACT_OLD_BINARY")
	if oldBin == "" {
		t.Skip("set KURA_CONTRACT_OLD_BINARY to run this against the last release")
	}
	needServer(t)
	oldBin, err := filepath.Abs(oldBin)
	if err != nil {
		t.Fatal(err)
	}
	newBin, err := kuraBinary()
	if err != nil {
		t.Fatal(err)
	}

	dir, err := os.MkdirTemp(tempRoot, "compat-")
	if err != nil {
		t.Fatal(err)
	}
	dbURL, drop, err := database()
	if err != nil {
		t.Fatal(err)
	}
	dataDir := filepath.Join(dir, "data")

	migrate := exec.Command(newBin, "migrate")
	migrate.Dir = dir
	migrate.Env = serverEnv("127.0.0.1:0", "http://127.0.0.1", dir, dbURL, nil)
	if out, err := migrate.CombinedOutput(); err != nil {
		drop()
		t.Fatalf("%s migrate failed: %v\n%s", newBin, err, out)
	}

	wantVersion := latestMigration(t)
	checkSchemaVersion(t, dbURL, dataDir, wantVersion)

	srv, err := startBinary(oldBin, dir, dbURL, drop, nil)
	if err != nil {
		drop()
		t.Fatalf("starting old release on migrated schema failed: %v", err)
	}
	t.Cleanup(srv.stop)

	admin := srv.client("compat-admin")
	instance := rawObject(t, admin, "GET", "/instance", nil)
	if instance["needs_setup"] != true {
		t.Fatalf("expected needs_setup=true on fresh migrated database, got %v", instance["needs_setup"])
	}

	// Setup, sign out, and sign back in.
	const email = "compat@example.com"
	account := rawObject(t, admin, "POST", "/setup", obj{
		"name":      "Compat Example",
		"email":     email,
		"password":  password,
		"workspace": "Compat",
		"locale":    "en",
	})
	admin.id, admin.email = str(account, "id"), email
	if admin.cookie == nil {
		t.Fatal("POST /setup did not set a session cookie")
	}
	admin.send(t, "POST", "/auth/logout", nil).want(t, 204)
	signedIn := rawObject(t, admin, "POST", "/auth/login", obj{"email": email, "password": password})
	if str(signedIn, "id") != admin.id || admin.cookie == nil {
		t.Fatalf("sign-in returned unexpected account: %v", signedIn)
	}
	if me := rawObject(t, admin, "GET", "/me", nil); str(me, "id") != admin.id {
		t.Fatalf("GET /me returned id %q, want %q", str(me, "id"), admin.id)
	}

	// Workspace and project.
	workspaces := rawList(t, admin, "/workspaces")
	if len(workspaces) == 0 {
		t.Fatal("expected at least one workspace after setup")
	}
	ws := str(workspaces[0], "id")
	proj := rawObject(t, admin, "POST", "/workspaces/"+ws+"/projects", obj{
		"name": "Compat",
		"key":  "CMP",
	})
	projID, spaceID := str(proj, "id"), str(proj, "space_id")
	inProgressID := status(proj, "in_progress")
	if projID == "" || spaceID == "" || inProgressID == "" {
		t.Fatalf("project response missing expected fields: %v", proj)
	}

	word := "compat" + strings.ToLower(letters(6))

	// Issue: create, read, change, comment, move on the board.
	issueTitle := "Compat issue " + word
	issue := rawObject(t, admin, "POST", "/projects/"+projID+"/issues", obj{
		"title":       issueTitle,
		"description": "Created by the previous release on the new schema.",
	})
	issueID, issueKey := str(issue, "id"), str(issue, "key")
	if got := rawObject(t, admin, "GET", "/issues/"+issueID, nil); str(got, "title") != issueTitle {
		t.Fatalf("GET /issues/%s: want title %q, got %q", issueID, issueTitle, str(got, "title"))
	}

	updatedTitle := "Compat updated " + word
	updated := rawObject(t, admin, "PATCH", "/issues/"+issueID, obj{
		"title":    updatedTitle,
		"priority": "high",
		"revision": issue["revision"],
	})
	if str(updated, "title") != updatedTitle || str(updated, "priority") != "high" {
		t.Fatalf("PATCH /issues/%s returned unexpected state: %v", issueID, updated)
	}

	commentBody := "Compat comment " + word
	comment := rawObject(t, admin, "POST", "/issues/"+issueID+"/comments", obj{"body": commentBody})
	comments := rawList(t, admin, "/issues/"+issueID+"/comments")
	if find(comments, "id", str(comment, "id")) == nil {
		t.Fatalf("created comment %q not found in list", str(comment, "id"))
	}

	moved := rawObject(t, admin, "POST", "/issues/"+issueID+"/move", obj{
		"status_id": inProgressID,
		"after_id":  "",
	})
	if str(moved, "status_id") != inProgressID {
		t.Fatalf("POST /issues/%s/move: want status_id %q, got %q", issueID, inProgressID, str(moved, "status_id"))
	}
	if got := rawObject(t, admin, "GET", "/issues/"+issueID, nil); str(got, "status_id") != inProgressID {
		t.Fatalf("GET /issues/%s after move: want status_id %q, got %q", issueID, inProgressID, str(got, "status_id"))
	}

	// Wiki page: create, read, change, list.
	pageTitle := "Compat page " + word
	page := rawObject(t, admin, "POST", "/spaces/"+spaceID+"/pages", obj{
		"title": pageTitle,
		"body":  "Wiki body " + word,
	})
	pageID := str(page, "id")
	if got := rawObject(t, admin, "GET", "/pages/"+pageID, nil); str(got, "title") != pageTitle {
		t.Fatalf("GET /pages/%s: want title %q, got %q", pageID, pageTitle, str(got, "title"))
	}
	updatedPageTitle := "Compat page updated " + word
	if got := rawObject(t, admin, "PATCH", "/pages/"+pageID, obj{"title": updatedPageTitle, "body": "Updated wiki body " + word}); str(got, "title") != updatedPageTitle {
		t.Fatalf("PATCH /pages/%s: want title %q, got %q", pageID, updatedPageTitle, str(got, "title"))
	}
	if pages := rawList(t, admin, "/spaces/"+spaceID+"/pages"); find(pages, "id", pageID) == nil {
		t.Fatalf("page %q not found in space list", pageID)
	}

	// Search finds both the issue and the wiki page.
	hits := rawList(t, admin, "/workspaces/"+ws+"/search?q="+q(word))
	var sawIssue, sawPage bool
	for _, h := range hits {
		switch str(h, "kind") {
		case "issue":
			if str(h, "id") == issueID || str(h, "issue_id") == issueID {
				sawIssue = true
			}
		case "page":
			if str(h, "id") == pageID || str(h, "page_id") == pageID {
				sawPage = true
			}
		}
	}
	if !sawIssue || !sawPage {
		t.Fatalf("search for %q missed issue=%v page=%v (hits=%v)", word, sawIssue, sawPage, hits)
	}

	// File upload and download.
	const fileContent = "compat file content"
	uploaded := rawObject(t, admin, "POST", "/issues/"+issueID+"/files", textFile(fileContent))
	fileID := str(uploaded, "id")
	if fileID == "" {
		t.Fatalf("POST /issues/%s/files returned no id: %v", issueID, uploaded)
	}
	downloaded := admin.send(t, "GET", "/files/"+fileID, nil).want(t, 200)
	if string(downloaded.body) != fileContent {
		t.Fatalf("GET /files/%s: want %q, got %q", fileID, fileContent, downloaded.body)
	}

	// MCP call over /mcp.
	keyObj := rawObject(t, admin, "POST", "/me/api-keys", obj{
		"name":        "compat-mcp",
		"scopes":      []string{"read", "write"},
		"project_ids": []string{},
	})
	keyClient := srv.client("compat-mcp")
	keyClient.token, keyClient.id = str(keyObj, "token"), admin.id
	m := keyClient.tools(t, "http")
	if who := m.use(t, "whoami", nil); str(who, "id") != admin.id {
		t.Fatalf("MCP whoami returned id %q, want %q", str(who, "id"), admin.id)
	}
	if task := m.use(t, "get_task", obj{"task_id": issueKey}); str(task, "title") != updatedTitle {
		t.Fatalf("MCP get_task(%s): want title %q, got %q", issueKey, updatedTitle, str(task, "title"))
	}

	// Runner pairing and poll (woken via check request).
	codeObj := rawObject(t, admin, "POST", "/runners/code", nil)
	pairData := rawObject(t, srv.client("compat-pair"), "POST", "/runner/pair", obj{
		"code":     str(codeObj, "code"),
		"name":     "compat-runner",
		"platform": "linux/amd64",
		"version":  "2.3.0",
	})
	runnerID, runnerToken := str(pairData, "runner", "id"), str(pairData, "token")
	if runnerID == "" || runnerToken == "" {
		t.Fatalf("POST /runner/pair missing runner id or token: %v", pairData)
	}

	pollDone := make(chan pollResult, 1)
	pollExited := make(chan struct{})
	go func() {
		defer close(pollExited)
		pollDone <- postPoll(srv.url, runnerToken, obj{"instance": "compat-i1", "free": 1, "build_ready": false})
	}()
	t.Cleanup(func() {
		srv.stop()
		<-pollExited
	})

	deadline := time.After(15 * time.Second)
	for {
		select {
		case early := <-pollDone:
			t.Fatalf("runner poll returned early: status=%d err=%v body=%s\nserver log:\n%s", early.status, early.err, early.body, srv.log.tail(20))
		case <-deadline:
			t.Fatalf("runner %s did not come online within 15s\nserver log:\n%s", runnerID, srv.log.tail(20))
		default:
		}
		if r := find(rawList(t, admin, "/runners"), "id", runnerID); r != nil && r["online"] == true {
			break
		}
	}

	check := rawObject(t, admin, "POST", "/runners/"+runnerID+"/check", nil)
	reqID := str(check, "check_request_id")
	if reqID == "" {
		t.Fatalf("POST /runners/%s/check returned no check_request_id: %v", runnerID, check)
	}
	pollRes := <-pollDone
	if pollRes.err != nil || pollRes.status != 200 {
		t.Fatalf("POST /runner/poll failed: status=%d err=%v body=%s\nserver log:\n%s", pollRes.status, pollRes.err, pollRes.body, srv.log.tail(20))
	}
	var pollData obj
	if err := json.Unmarshal(pollRes.body, &pollData); err != nil {
		t.Fatalf("POST /runner/poll returned invalid JSON: %v (%s)", err, pollRes.body)
	}
	if pollData["check_programs"] != true || str(pollData, "check_request_id") != reqID {
		t.Fatalf("POST /runner/poll returned unexpected response: %v", pollData)
	}

	// Ensure the old release did not alter schema_migrations.
	checkSchemaVersion(t, dbURL, dataDir, wantVersion)
}

type pollResult struct {
	status int
	body   []byte
	err    error
}

func postPoll(baseURL, token string, body obj) pollResult {
	raw, err := json.Marshal(body)
	if err != nil {
		return pollResult{err: err}
	}
	req, err := http.NewRequest("POST", baseURL+"/api/v1/runner/poll", bytes.NewReader(raw))
	if err != nil {
		return pollResult{err: err}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Forwarded-For", "10.99.99.1")
	resp, err := httpClient.Do(req)
	if err != nil {
		return pollResult{err: err}
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	return pollResult{status: resp.StatusCode, body: data, err: err}
}

func rawObject(t *testing.T, c *client, method, path string, body any) obj {
	t.Helper()
	r := c.send(t, method, path, body).want(t, 200)
	var out obj
	d := json.NewDecoder(bytes.NewReader(r.body))
	d.UseNumber()
	if err := d.Decode(&out); err != nil {
		t.Fatalf("%s: want JSON object, got %v (%s)", r.sent, err, r)
	}
	return out
}

func rawList(t *testing.T, c *client, path string) []obj {
	t.Helper()
	r := c.send(t, "GET", path, nil).want(t, 200)
	var out []obj
	d := json.NewDecoder(bytes.NewReader(r.body))
	d.UseNumber()
	if err := d.Decode(&out); err != nil {
		t.Fatalf("%s: want JSON array, got %v (%s)", r.sent, err, r)
	}
	return out
}

func latestMigration(t *testing.T) string {
	t.Helper()
	files, err := filepath.Glob("../../internal/store/migrations/*.sql")
	if err != nil || len(files) == 0 {
		t.Fatalf("migrations: %d, %v", len(files), err)
	}
	latest := ""
	for _, f := range files {
		base := strings.TrimSuffix(filepath.Base(f), ".sql")
		version, _, _ := strings.Cut(base, ".")
		latest = max(latest, version)
	}
	return latest
}

func checkSchemaVersion(t *testing.T, dbURL, dataDir, want string) {
	t.Helper()
	db, err := store.Open(t.Context(), dbURL, dataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	got, err := db.Version(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("schema version: want %q, got %q", want, got)
	}
}
