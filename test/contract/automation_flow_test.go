package contract

import (
	"fmt"
	"testing"
	"time"
)

// TestAutomations makes a rule, sees it act on a new issue and switches it off again.
func TestAutomations(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	p := w.newProject(t, obj{})
	path := "/projects/" + str(p, "id") + "/automations"
	rule := obj{"name": "Bugs first", "enabled": true, "trigger": obj{"on": "issue.created"}, "condition": obj{"q": "crash"},
		"actions": []any{obj{"do": "set", "priority": "urgent"}, obj{"do": "comment", "text": "{{key}} goes first"}}}

	w.callers[signedOut].send(t, "GET", path, nil).refused(t, 401, "unauthenticated")
	w.callers[signedOut].send(t, "POST", path+"/try", rule).refused(t, 401, "unauthenticated")
	w.callers[outsider].send(t, "GET", path, nil).refused(t, 404, "not_found")
	w.callers[outsider].send(t, "POST", path, rule).refused(t, 404, "not_found")
	w.admin.send(t, "POST", path, obj{"name": "X", "trigger": obj{"on": "full.moon"}, "actions": rule["actions"]}).refused(t, 422, "invalid")
	w.admin.send(t, "POST", path, obj{"name": "Bad PR author", "trigger": obj{"on": "pull.opened", "author": "[bot]"}, "actions": []any{obj{"do": "create_issue", "title": "Update"}}}).refused(t, 422, "invalid")
	w.admin.send(t, "POST", path, obj{"name": "PR cond", "trigger": obj{"on": "pull.opened"}, "condition": obj{"priority": "high"}, "actions": []any{obj{"do": "create_issue", "title": "Update"}}}).refused(t, 422, "invalid")
	pullRule := w.admin.object(t, "POST", path, obj{"name": "Dependabot", "trigger": obj{"on": "pull.opened", "author": "dependabot[bot]"}, "actions": []any{obj{"do": "create_issue", "title": "Security update"}}}, "Automation")
	if str(pullRule, "trigger", "author") != "dependabot[bot]" {
		t.Errorf("pull.opened rule author: %v", pullRule)
	}
	w.admin.must(t, "DELETE", path+"/"+str(pullRule, "id"), nil)

	trial := w.admin.object(t, "POST", path+"/try", rule, "AutomationTrial")
	if fmt.Sprint(trial["runs"]) != "0" {
		t.Errorf("a trial in an empty project: %v", trial)
	}
	made := w.admin.object(t, "POST", path, rule, "Automation")
	if str(made, "runs_as_time_zone") == "" {
		t.Errorf("missing runs_as_time_zone: %v", made)
	}
	one := path + "/" + str(made, "id")
	chained := w.admin.object(t, "POST", path, obj{
		"name": "After bugs", "enabled": true, "after_rules": true,
		"trigger": obj{"on": "comment.created"},
		"actions": []any{obj{"do": "set", "due_in_days": 2}},
	}, "Automation")
	two := path + "/" + str(chained, "id")
	w.admin.list(t, path, "Automation[]")
	w.callers[outsider].send(t, "GET", one+"/runs", nil).refused(t, 404, "not_found")
	w.callers[outsider].send(t, "PATCH", one, obj{"enabled": false}).refused(t, 404, "not_found")
	w.callers[outsider].send(t, "DELETE", one, nil).refused(t, 404, "not_found")

	is := w.admin.object(t, "POST", "/projects/"+str(p, "id")+"/issues", obj{"title": "A crash"}, answerOf("POST /projects/{id}/issues"))
	var runs []obj
	for end := time.Now().Add(20 * time.Second); ; {
		if runs = w.admin.list(t, one+"/runs", "AutomationRun[]"); len(runs) > 0 && str(runs[0], "state") != "queued" || time.Now().After(end) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if len(runs) != 1 || str(runs[0], "state") != "done" {
		t.Fatalf("runs: %v", runs)
	}
	if _, has := runs[0]["automation"]; has {
		t.Errorf("direct run should not name an automation: %v", runs[0])
	}
	var runsB []obj
	for end := time.Now().Add(20 * time.Second); ; {
		if runsB = w.admin.list(t, two+"/runs", "AutomationRun[]"); len(runsB) > 0 && str(runsB[0], "state") != "queued" || time.Now().After(end) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if len(runsB) != 1 || str(runsB[0], "state") != "done" || str(runsB[0], "automation") != "Bugs first" {
		t.Fatalf("chained runs: %v", runsB)
	}
	if done := w.admin.list(t, one+"/runs?state=done", "AutomationRun[]"); len(done) != 1 {
		t.Errorf("runs?state=done: %v", done)
	}
	if failed := w.admin.list(t, one+"/runs?state=failed", "AutomationRun[]"); len(failed) != 0 {
		t.Errorf("runs?state=failed: %v", failed)
	}
	w.admin.send(t, "GET", one+"/runs?state=bogus", nil).refused(t, 422, "invalid")
	notifs := w.callers[owner].object(t, "GET", "/me/notifications?project_id="+str(p, "id"), nil, answerOf("GET /me/notifications"))
	var foundCreated bool
	for _, item := range objects(notifs["items"]) {
		if str(item, "event", "kind") == "automation.created" && str(item, "automation_id") == str(made, "id") {
			foundCreated = true
		}
	}
	if !foundCreated {
		t.Errorf("owner notifications missing automation_id for %s: %v", str(made, "id"), notifs["items"])
	}
	if got := w.admin.object(t, "GET", "/issues/"+str(is, "id"), nil, "IssueDetail"); str(got, "priority") != "urgent" {
		t.Errorf("the priority is %v", got["priority"])
	}
	if got := w.admin.object(t, "PATCH", one, obj{"enabled": false, "revision": 1}, "Automation"); got["enabled"] != false {
		t.Errorf("it is still on: %v", got)
	}
	w.admin.send(t, "PATCH", one, obj{"name": "Old", "revision": 1}).refused(t, 409, "stale")
	w.admin.object(t, "GET", one, nil, "Automation")
	w.admin.must(t, "DELETE", one, nil)
}
