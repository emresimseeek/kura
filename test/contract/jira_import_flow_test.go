package contract

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/jira"
	"github.com/emresimseeek/kura/internal/jira/jiratest"
)

// TestJiraImportContract checks auth, unknown IDs, and blocked-address refusal
// for the Jira import endpoints without contacting an external Jira instance.
func TestJiraImportContract(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	o, mem, vw, nobody := w.callers[owner], w.callers[member], w.callers[viewer], w.callers[signedOut]
	keyRead, keyWrite := w.callers[readKey], w.callers[noDeleteKey]
	wsConn := "/workspaces/" + w.ws + "/import-connections"
	wsImports := "/workspaces/" + w.ws + "/imports"

	for _, r := range []struct {
		method, path string
		body         any
	}{
		{"GET", wsConn, nil},
		{"POST", wsConn, obj{"kind": "jira_cloud", "address": "https://example.invalid", "account": "a@example.com", "token": "tok"}},
		{"GET", "/import-connections/" + unknownID, nil},
		{"PUT", "/import-connections/" + unknownID + "/token", obj{"token": "tok"}},
		{"DELETE", "/import-connections/" + unknownID, nil},
		{"GET", "/import-connections/" + unknownID + "/projects", nil},
		{"POST", "/import-connections/" + unknownID + "/check", obj{"source_key": "OPS"}},
		{"GET", wsImports, nil},
		{"GET", "/imports/" + unknownID, nil},
		{"PATCH", "/imports/" + unknownID + "/mapping", obj{"target_key": "OPS"}},
		{"GET", "/imports/" + unknownID + "/notes", nil},
		{"POST", "/imports/" + unknownID + "/start", obj{}},
		{"POST", "/imports/" + unknownID + "/stop", obj{}},
		{"POST", "/imports/" + unknownID + "/resume", obj{}},
		{"DELETE", "/imports/" + unknownID, nil},
		{"GET", "/imports/" + unknownID + "/report", nil},
	} {
		nobody.send(t, r.method, r.path, r.body).refused(t, 401, "unauthenticated")
		if r.path != wsConn && r.path != wsImports {
			o.send(t, r.method, r.path, r.body).refused(t, 404, "not_found")
		}
	}

	// Rights mirror JSON import: viewer and read-only key refused; outsider gets 404.
	for _, r := range []struct {
		method, path string
		body         any
	}{
		{"GET", wsConn, nil},
		{"POST", wsConn, obj{"kind": "jira_cloud", "address": "http://127.0.0.1:8080", "account": "a@example.com", "token": "tok"}},
		{"GET", wsImports, nil},
	} {
		vw.send(t, r.method, r.path, r.body).refused(t, 403, "forbidden")
		keyRead.send(t, r.method, r.path, r.body).refused(t, 403, "forbidden")
		w.callers[outsider].send(t, r.method, r.path, r.body).refused(t, 404, "not_found")
	}

	// Private/plain-http address gets the exact KURA_IMPORT_PRIVATE_HOSTS refusal.
	for _, by := range []*client{o, mem, keyWrite} {
		res := by.send(t, "POST", wsConn, obj{"kind": "jira_server", "address": "http://127.0.0.1:8080", "token": "fake-pat"})
		res.refused(t, 422, "invalid")
		if !strings.Contains(str(res.errorBody(t), "detail"), "KURA_IMPORT_PRIVATE_HOSTS") {
			t.Fatalf("expected KURA_IMPORT_PRIVATE_HOSTS in refusal, got %s", res)
		}
	}

	// Invalid kind and missing Cloud email are refused with 422.
	o.send(t, "POST", wsConn, obj{"kind": "unknown", "address": "https://jira.example.com", "token": "fake-tok"}).refused(t, 422, "invalid")
	o.send(t, "POST", wsConn, obj{"kind": "jira_cloud", "address": "https://jira.example.com", "token": "fake-tok"}).refused(t, 422, "invalid")
	o.send(t, "POST", wsConn, obj{"kind": "jira_server", "address": "https://jira.example.com", "account": "a@example.com", "token": "fake-tok"}).refused(t, 422, "invalid")
}

// TestJiraImportLifecycleContract checks successful start, stop, resume, report,
// and delete responses against docs/api.md using a local fake Jira server.
func TestJiraImportLifecycleContract(t *testing.T) {
	t.Parallel()
	needServer(t)
	watchFlowCalls(t)

	fake := jiratest.New(jira.KindCloud)
	taskType := jira.IssueType{ID: "2", Name: "Task"}
	stTodo := jira.Status{ID: "s1", Name: "Todo", StatusCategory: jira.StatusCategory{Key: "new"}}
	stDone := jira.Status{ID: "s2", Name: "Done", StatusCategory: jira.StatusCategory{Key: "done"}}
	fake.AddProject(jira.Project{ID: "p-ops", Key: "OPS", Name: "Ops"})
	fake.SetIssueTypes("OPS", []jira.IssueType{taskType})
	fake.SetStatuses("OPS", []jira.IssueTypeWithStatuses{{ID: "2", Name: "Task", Statuses: []jira.Status{stTodo, stDone}}})
	fake.AddIssue("OPS", jiratest.FakeIssue{
		ID: "1", Key: "OPS-1",
		Fields: map[string]any{"summary": "One", "issuetype": taskType, "status": stTodo, "created": "2026-01-01T00:00:00Z", "updated": "2026-01-01T00:00:00Z"},
	})

	var mu sync.Mutex
	armStop := false
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	fakeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		block := armStop && r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/project/OPS") && !strings.Contains(r.URL.Path, "/statuses")
		mu.Unlock()
		if block {
			select {
			case entered <- struct{}{}:
			default:
			}
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		}
		fake.ServeHTTP(w, r)
	}))
	t.Cleanup(fakeSrv.Close)
	fake.SetBaseURL(fakeSrv.URL)
	hostPort := strings.TrimPrefix(fakeSrv.URL, "http://")

	srv, err := startServer(map[string]string{"KURA_IMPORT_PRIVATE_HOSTS": hostPort})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.stop)

	o := srv.client("owner")
	o.setup(t, "owner@example.com")
	wsID := str(o.object(t, "POST", "/workspaces", obj{"name": "Jira WS"}, "Workspace"), "id")
	ownerKey := o.key(t, noDeleteKey, obj{"scopes": allScopes})
	registerMem := func(name, email string) *client {
		inv := o.object(t, "POST", "/workspaces/"+wsID+"/invitations", obj{"email": email, "role": "member"}, "Invitation & {url}")
		c := srv.client(name)
		c.email = email
		out := c.object(t, "POST", "/auth/register", obj{"name": name, "email": email, "password": password, "invite": tokenIn(str(inv, "url"))}, "Account")
		c.id = str(out, "id")
		return c
	}
	mem := registerMem("member", "member@example.com")
	otherMem := registerMem("other", "other@example.com")

	conn := o.object(t, "POST", "/workspaces/"+wsID+"/import-connections", obj{
		"kind": "jira_cloud", "address": fakeSrv.URL, "account": fake.Email(), "token": fake.Token(),
	}, "ImportConnection")
	connID := str(conn, "id")
	memConn := mem.object(t, "POST", "/workspaces/"+wsID+"/import-connections", obj{
		"kind": "jira_cloud", "address": fakeSrv.URL, "account": fake.Email(), "token": fake.Token(),
	}, "ImportConnection")
	memConnID := str(memConn, "id")
	if strings.Contains(string(o.send(t, "GET", "/workspaces/"+wsID+"/import-connections", nil).want(t, 200).body), fake.Token()) {
		t.Fatal("connection list leaked token")
	}
	conns := o.list(t, "/workspaces/"+wsID+"/import-connections", "ImportConnection[]")
	if len(conns) != 2 {
		t.Fatalf("browser owner expected 2 connections, got %v", conns)
	}
	memConns := mem.list(t, "/workspaces/"+wsID+"/import-connections", "ImportConnection[]")
	if len(memConns) != 1 || str(memConns[0], "id") != memConnID {
		t.Fatalf("member expected only own connection, got %v", memConns)
	}
	ownerKeyConns := ownerKey.list(t, "/workspaces/"+wsID+"/import-connections", "ImportConnection[]")
	if len(ownerKeyConns) != 1 || str(ownerKeyConns[0], "id") != connID {
		t.Fatalf("owner API key expected only own connection, got %v", ownerKeyConns)
	}
	otherMem.send(t, "PUT", "/import-connections/"+memConnID+"/token", obj{"token": fake.Token()}).refused(t, 404, "not_found")
	singleConn := o.object(t, "GET", "/import-connections/"+connID, nil, "ImportConnection")
	if str(singleConn, "id") != connID {
		t.Fatalf("unexpected connection view: %v", singleConn)
	}
	o.send(t, "PUT", "/import-connections/"+connID+"/token", obj{"token": "   "}).refused(t, 422, "invalid")
	o.send(t, "PUT", "/import-connections/"+connID+"/token", obj{"token": "wrong-token"}).refused(t, 422, "invalid")
	// Rejected replacement leaves the old token usable.
	if len(o.list(t, "/import-connections/"+connID+"/projects", "ImportSourceProject[]")) != 1 {
		t.Fatal("old token stopped working after rejected PUT /token")
	}
	updatedConn := o.object(t, "PUT", "/import-connections/"+connID+"/token", obj{"token": fake.Token()}, "ImportConnection")
	if updatedConn["has_token"] != true {
		t.Fatalf("expected has_token=true after token update: %v", updatedConn)
	}

	waitDone := func(impID string) obj {
		t.Helper()
		deadline := time.Now().Add(15 * time.Second)
		for time.Now().Before(deadline) {
			run := o.object(t, "GET", "/imports/"+impID, nil, "ImportRun")
			if st := str(run, "state"); st == "done" {
				return run
			} else if st == "failed" || st == "stopped" {
				t.Fatalf("import %s ended in state %s (stop_reason=%s)", impID, st, str(run, "stop_reason"))
			}
			time.Sleep(25 * time.Millisecond)
		}
		t.Fatalf("import %s did not finish in 15s", impID)
		return nil
	}

	dry := o.object(t, "POST", "/import-connections/"+connID+"/check", obj{"source_key": "OPS"}, "ImportRun")
	dryID := str(dry, "id")
	waitDone(dryID)
	memDry := mem.object(t, "POST", "/import-connections/"+memConnID+"/check", obj{"source_key": "OPS"}, "ImportRun")
	memDryID := str(memDry, "id")
	waitDone(memDryID)
	listed := o.list(t, "/workspaces/"+wsID+"/imports", "ImportRun[]")
	if len(listed) != 2 || listed[0]["dry_run"] != nil || listed[1]["dry_run"] != nil {
		t.Fatalf("browser owner expected 2 import views without dry_run, got %v", listed)
	}
	memListed := mem.list(t, "/workspaces/"+wsID+"/imports", "ImportRun[]")
	if len(memListed) != 1 || str(memListed[0], "id") != memDryID {
		t.Fatalf("member expected only own import run, got %v", memListed)
	}
	ownerKeyListed := ownerKey.list(t, "/workspaces/"+wsID+"/imports", "ImportRun[]")
	if len(ownerKeyListed) != 1 || str(ownerKeyListed[0], "id") != dryID {
		t.Fatalf("owner API key expected only own import run, got %v", ownerKeyListed)
	}
	// Mapping permissions for credit_others and outside.
	mem.send(t, "PATCH", "/imports/"+memDryID+"/mapping", obj{"credit_others": true}).refused(t, 403, "forbidden")
	mem.send(t, "PATCH", "/imports/"+memDryID+"/mapping", obj{"outside": false}).refused(t, 403, "forbidden")
	ownerKey.send(t, "PATCH", "/imports/"+dryID+"/mapping", obj{"credit_others": true}).refused(t, 403, "session_required")
	ownerKey.send(t, "PATCH", "/imports/"+dryID+"/mapping", obj{"outside": false}).refused(t, 403, "session_required")
	mapped := o.object(t, "PATCH", "/imports/"+dryID+"/mapping", obj{"credit_others": true, "outside": false}, "ImportRun")
	if mapped["outside"] != false {
		t.Fatalf("expected outside=false persisted on dry run: %v", mapped)
	}
	o.send(t, "PATCH", "/imports/"+dryID+"/mapping", obj{"credit_others": false, "outside": true}).want(t, 200)
	o.send(t, "DELETE", "/imports/"+memDryID, nil).want(t, 204)
	o.send(t, "DELETE", "/import-connections/"+memConnID, nil).want(t, 204)

	mu.Lock()
	armStop = true
	mu.Unlock()
	imp := o.object(t, "POST", "/imports/"+dryID+"/start", obj{}, "ImportRun")
	impID := str(imp, "id")
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("real import did not reach fake Jira in 10s")
	}
	stopped := o.object(t, "POST", "/imports/"+impID+"/stop", obj{}, "ImportRun")
	if str(stopped, "state") != "stopped" {
		t.Fatalf("expected stopped state after POST /stop, got %v", stopped["state"])
	}
	mu.Lock()
	armStop = false
	mu.Unlock()
	close(release)

	resumed := o.object(t, "POST", "/imports/"+impID+"/resume", obj{}, "ImportRun")
	if s := str(resumed, "state"); s != "running" && s != "done" {
		t.Fatalf("expected running/done after POST /resume, got %q", s)
	}
	waitDone(impID)

	rep := o.object(t, "GET", "/imports/"+impID+"/report", nil, "JiraImportReport")
	if str(rep, "state") != "done" || str(rep, "source_key") != "OPS" {
		t.Fatalf("unexpected import report: %v", rep)
	}
	o.send(t, "DELETE", "/imports/"+impID, nil).want(t, 204)
	o.send(t, "GET", "/imports/"+impID, nil).refused(t, 404, "not_found")
	o.send(t, "DELETE", "/import-connections/"+connID, nil).want(t, 204)
	o.send(t, "GET", "/import-connections/"+connID, nil).refused(t, 404, "not_found")
}
