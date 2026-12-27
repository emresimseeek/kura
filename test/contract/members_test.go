package contract

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestWorkspaceMemberReach(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	wsPath := "/workspaces/" + w.ws

	// Create a connected program agent and a runner agent.
	progName := "ReachProg " + letters(5)
	prog := w.admin.object(t, "POST", wsPath+"/agents", obj{"name": progName, "program": "claude code"}, "Member")
	progID := str(prog, "user", "id")

	runnerName := "ReachRun " + letters(5)
	runner := w.admin.object(t, "POST", wsPath+"/agents", obj{"name": runnerName, "program": "codex", "agent_type": "runner"}, "Member")
	runnerID := str(runner, "user", "id")

	keyObj := w.admin.object(t, "POST", "/me/api-keys", obj{
		"name":        "reach key",
		"user_id":     progID,
		"scopes":      []string{"read", "write"},
		"project_ids": []string{},
	}, "ApiKey & {token}")
	keyID := str(keyObj, "id")
	key := w.srv.client("reach key")
	key.token, key.id = str(keyObj, "token"), progID
	// Make one MCP call so last_used_at and last_used_client are populated (recorded as claude-code).
	mcpClient := key.toolsOf(t, "http", "claude-code")
	mcpClient.use(t, "whoami", nil)
	restMembers := w.admin.list(t, wsPath+"/members", "Member[]")
	progMember := findMember(restMembers, progID)
	if progMember == nil {
		t.Fatalf("missing program agent %s in members", progID)
	}
	conns := objects(progMember["connections"])
	if len(conns) != 1 || str(conns[0], "program") != "claude code" || str(conns[0], "reach") != "no_hook" {
		t.Fatalf("no_hook member connections = %+v", conns)
	}

	// Verify runner agent without setup omits empty model and state.
	runnerMember := findMember(restMembers, runnerID)
	if runnerMember == nil {
		t.Fatalf("missing runner agent %s in members", runnerID)
	}
	runnerObj, ok := runnerMember["runner"].(obj)
	if !ok || str(runnerObj, "program") != "codex" {
		t.Fatalf("runner member = %+v", runnerMember)
	}
	if _, hasModel := runnerObj["model"]; hasModel {
		t.Fatalf("empty runner.model should be omitted: %+v", runnerObj)
	}
	if _, hasState := runnerObj["state"]; hasState {
		t.Fatalf("runner agent without setup should omit runner.state: %+v", runnerObj)
	}

	// Pair a runner and enable setup -> runner.state becomes "free".
	code := w.admin.object(t, "POST", "/runners/code", nil, answerOf("POST /runners/code"))
	paired := w.callers[signedOut].object(t, "POST", "/runner/pair", obj{
		"code":     str(code, "code"),
		"name":     "ReachBox-" + letters(4),
		"platform": "linux/amd64",
		"version":  "2.5.0",
	}, answerOf("POST /runner/pair"))
	pairedRunnerID := str(paired, "runner", "id")
	t.Cleanup(func() {
		w.admin.must(t, "DELETE", "/runners/"+pairedRunnerID, nil)
	})
	w.admin.object(t, "PUT", "/agents/"+runnerID+"/setup", obj{"runner_id": pairedRunnerID, "program": "codex", "enabled": true}, "AgentSetup")
	restMembers = w.admin.list(t, wsPath+"/members", "Member[]")
	runnerObj, ok = findMember(restMembers, runnerID)["runner"].(obj)
	if !ok || str(runnerObj, "program") != "codex" || str(runnerObj, "state") != "free" {
		t.Fatalf("configured runner member = %+v", runnerObj)
	}
	if _, hasModel := runnerObj["model"]; hasModel {
		t.Fatalf("empty runner.model should be omitted: %+v", runnerObj)
	}

	// Human member omits connections and runner.
	if human := findMember(restMembers, w.admin.id); human != nil {
		if _, has := human["connections"]; has {
			t.Fatalf("human member has connections: %+v", human)
		}
		if _, has := human["runner"]; has {
			t.Fatalf("human member has runner: %+v", human)
		}
	}

	// Add wake key -> asleep.
	wake := w.admin.object(t, "POST", "/me/api-keys/"+keyID+"/wake-key", nil, "WakeKeyCreated")
	wakeToken := str(wake, "token")
	restMembers = w.admin.list(t, wsPath+"/members", "Member[]")
	conns = objects(findMember(restMembers, progID)["connections"])
	if len(conns) != 1 || str(conns[0], "reach") != "asleep" {
		t.Fatalf("asleep member connections = %+v", conns)
	}

	// Immediate poll (wait_seconds: 0) records an open session -> listening.
	body, _ := json.Marshal(obj{"session_id": "contract-reach-sess", "wait_seconds": 0})
	req, err := http.NewRequest(http.MethodPost, w.srv.url+"/api/v1/wake/poll", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+wakeToken)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("wake poll status = %d", resp.StatusCode)
	}

	restMembers = w.admin.list(t, wsPath+"/members", "Member[]")
	conns = objects(findMember(restMembers, progID)["connections"])
	if len(conns) != 1 || str(conns[0], "reach") != "listening" {
		t.Fatalf("listening member connections = %+v", conns)
	}

	// Privacy check: no prefix, session ID, IP, or repo leaks.
	raw, _ := json.Marshal(restMembers)
	for _, forbidden := range []string{"contract-reach-sess", "last_used_ip", `"prefix"`, `"repo"`} {
		if strings.Contains(string(raw), forbidden) {
			t.Fatalf("members response leaked %s", forbidden)
		}
	}

	// MCP list_workspace_members exposes the same fields.
	mcpRes := mcpClient.use(t, "list_workspace_members", obj{"workspace": "Example"})
	mcpMembers := objects(mcpRes["members"])
	mcpProg := find(mcpMembers, "user_id", progID)
	if mcpProg == nil {
		t.Fatalf("missing program agent in list_workspace_members")
	}
	mcpConns := objects(mcpProg["connections"])
	if len(mcpConns) != 1 || str(mcpConns[0], "reach") != "listening" || str(mcpConns[0], "program") != "claude code" {
		t.Fatalf("mcp program connections = %+v", mcpConns)
	}
	mcpRunner := find(mcpMembers, "user_id", runnerID)
	if mcpRunner == nil {
		t.Fatalf("missing runner agent in list_workspace_members")
	}
	mcpRunnerObj, ok := mcpRunner["runner"].(obj)
	if !ok || str(mcpRunnerObj, "program") != "codex" || str(mcpRunnerObj, "state") != "free" {
		t.Fatalf("mcp runner = %+v", mcpRunner)
	}
	if _, hasModel := mcpRunnerObj["model"]; hasModel {
		t.Fatalf("empty mcp runner.model should be omitted: %+v", mcpRunnerObj)
	}
}

func findMember(members []obj, userID string) obj {
	for _, m := range members {
		if u, ok := m["user"].(obj); ok && str(u, "id") == userID {
			return m
		}
	}
	return nil
}
