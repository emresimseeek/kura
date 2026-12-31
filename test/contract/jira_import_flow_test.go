package contract

import (
	"strings"
	"testing"
)

// TestJiraImportContract checks auth, unknown IDs, and blocked-address refusal
// for the Jira import endpoints without contacting an external Jira instance.
func TestJiraImportContract(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	o, mem, vw, nobody := w.callers[owner], w.callers[member], w.callers[viewer], w.callers[signedOut]
	keyRead, keyWrite := w.callers[readKey], w.callers[noDeleteKey]
	wsConn := "/workspaces/" + w.ws + "/import-connections"

	for _, r := range []struct {
		method, path string
		body         any
	}{
		{"POST", wsConn, obj{"kind": "jira_cloud", "address": "https://example.invalid", "account": "a@example.com", "token": "tok"}},
		{"GET", "/import-connections/" + unknownID + "/projects", nil},
		{"POST", "/import-connections/" + unknownID + "/check", obj{"source_key": "OPS"}},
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
		if r.path != wsConn {
			o.send(t, r.method, r.path, r.body).refused(t, 404, "not_found")
		}
	}

	// Rights mirror JSON import: viewer and read-only key refused; outsider gets 404.
	vw.send(t, "POST", wsConn, obj{"kind": "jira_cloud", "address": "http://127.0.0.1:8080", "account": "a@example.com", "token": "tok"}).refused(t, 403, "forbidden")
	keyRead.send(t, "POST", wsConn, obj{"kind": "jira_cloud", "address": "http://127.0.0.1:8080", "account": "a@example.com", "token": "tok"}).refused(t, 403, "forbidden")
	w.callers[outsider].send(t, "POST", wsConn, obj{"kind": "jira_cloud", "address": "http://127.0.0.1:8080", "account": "a@example.com", "token": "tok"}).refused(t, 404, "not_found")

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
