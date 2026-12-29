package contract

import (
	"encoding/json"
	"strings"
	"testing"
)

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestReports(t *testing.T) {
	t.Parallel()
	needServer(t)
	watchFlowCalls(t)
	w := getWorld(t)

	recvProj := w.newProject(t, obj{"visibility": "private"}, admin)
	recvID := str(recvProj, "id")
	recvKey := str(recvProj, "key")
	recvName := str(recvProj, "name")
	t.Cleanup(func() {
		w.admin.send(t, "PATCH", "/admin/settings", obj{"reports_project_id": ""})
	})

	// Off by default.
	same(t, "instance reports_enabled off", w.callers[signedOut].object(t, "GET", "/instance", nil, instance)["reports_enabled"], false)
	w.callers[member].send(t, "POST", "/reports", obj{"kind": "broken", "title": "Off"}).refused(t, 404, "reports_disabled")

	// Only admins with a browser session may configure the receiving project.
	w.callers[member].send(t, "PATCH", "/admin/settings", obj{"reports_project_id": recvID}).refused(t, 403, "forbidden")
	w.callers[adminKey].send(t, "PATCH", "/admin/settings", obj{"reports_project_id": recvID}).refused(t, 403, "session_required")
	cfg := w.admin.object(t, "PATCH", "/admin/settings", obj{"reports_project_id": recvID}, settings)
	same(t, "settings reports_enabled", cfg["reports_enabled"], true)
	same(t, "settings reports_project_id", cfg["reports_project_id"], recvID)
	same(t, "settings reports_reason", cfg["reports_reason"], "")

	// Public /instance only tells whether reporting is on, never project details.
	inst := w.callers[signedOut].object(t, "GET", "/instance", nil, instance)
	same(t, "instance reports_enabled on", inst["reports_enabled"], true)
	instJSON := mustJSON(t, inst)
	for _, secret := range []string{recvID, recvKey, recvName} {
		if strings.Contains(instJSON, secret) {
			t.Fatalf("/instance leaked %q: %s", secret, instJSON)
		}
	}

	// Sender without any access to the receiving project, in a workspace of their own.
	sender := w.callers[outsider]
	senderWS := str(sender.object(t, "POST", "/workspaces", obj{"name": "Sender Home"}, "Workspace"), "id")
	senderProj := sender.object(t, "POST", "/workspaces/"+senderWS+"/projects",
		obj{"name": "Sender Proj", "key": letters(5), "description": "", "icon": "rocket"}, "ProjectDetail")
	senderKey := sender.key(t, "sender-key", obj{"scopes": allScopes})
	otherEmail := w.newEmail()
	otherInvite := sender.object(t, "POST", "/workspaces/"+senderWS+"/invitations", obj{"email": otherEmail, "role": "member"}, "Invitation & {url}")
	other := w.srv.client("other-sender")
	other.email = otherEmail
	other.object(t, "POST", "/auth/register",
		obj{"name": "Other Sender", "email": otherEmail, "password": password, "invite": tokenIn(str(otherInvite, "url"))}, "Account")
	liveConn := sender.live(t)

	// Invalid input refused without leaking receiving project info.
	bad := sender.send(t, "POST", "/reports", obj{"kind": "nope", "title": "Bad"})
	bad.refused(t, 422, "invalid")
	for _, secret := range []string{recvID, recvKey, recvName, w.ws} {
		if strings.Contains(string(bad.body), secret) {
			t.Fatalf("refusal leaked %q: %s", secret, bad.body)
		}
	}

	// Other user creates a report that sender must never see.
	otherMarker := "other-secret-" + letters(8)
	otherRep := other.object(t, "POST", "/reports", obj{"kind": "missing", "title": otherMarker, "body": "only other"}, answerOf("POST /reports"))
	same(t, "other number", num(otherRep, "number"), 1)

	// Sender sends reports via session and key, with a mention targeting admin.
	marker := "sender-report-" + letters(8)
	created := sender.object(t, "POST", "/reports", obj{
		"kind":         "broken",
		"title":        marker,
		"body":         "Details mentioning [@Admin](/u/" + w.admin.id + ") and " + recvKey + "-1",
		"workspace_id": senderWS,
	}, answerOf("POST /reports"))
	same(t, "sender number", num(created, "number"), 1)
	same(t, "sender code", created["code"], "R-1")
	same(t, "sender state", created["state"], "received")
	senderKey.object(t, "POST", "/reports", obj{"kind": "missing", "title": marker + " two"}, answerOf("POST /reports"))

	// Fence the live stream by creating an issue in sender's own project (same hub order).
	fence := sender.issue(t, senderProj, nil)
	liveMsgs := liveConn.until(t, "fence issue.created", func(m obj) bool {
		return str(m, "kind") == "issue.created" && str(m, "issue_id") == str(fence, "id")
	})

	// Admin sees the issue in the receiving project with no sender identity attached.
	issues := objects(w.admin.object(t, "GET", "/workspaces/"+w.ws+"/issues?project_id="+recvID+"&limit=50", nil, issueList)["items"])
	var createdKey, createdID string
	for _, is := range issues {
		if str(is, "title") == marker {
			createdKey, createdID = str(is, "key"), str(is, "id")
			if str(is, "reporter_id") != w.admin.id {
				t.Fatalf("expected reporter_id to be setter %s, got %v", w.admin.id, is["reporter_id"])
			}
		}
	}
	if createdID == "" {
		t.Fatalf("receiving project missing issue for report %q", marker)
	}
	// Non-confined reader of the receiving project sees report sender metadata on IssueDetail.
	detail := w.admin.object(t, "GET", "/issues/"+createdKey, nil, "IssueDetail")
	repMeta, ok := detail["report"].(obj)
	if !ok {
		t.Fatalf("expected IssueDetail.report object for reader, got %#v", detail["report"])
	}
	same(t, "IssueDetail.report.sender_id", repMeta["sender_id"], sender.id)
	same(t, "IssueDetail.report.kind", repMeta["kind"], "broken")
	if str(repMeta, "sender_name") == "" || num(repMeta, "created_at") <= 0 {
		t.Fatalf("unexpected IssueDetail.report: %+v", repMeta)
	}

	// Live messages before the fence must not leak the receiving project, workspace, or issue.
	liveJSON := mustJSON(t, liveMsgs)
	for _, secret := range []string{recvID, recvKey, recvName, createdID, createdKey, w.ws} {
		if strings.Contains(liveJSON, secret) {
			t.Fatalf("live stream leaked %q: %s", secret, liveJSON)
		}
	}

	// Sender sees only their own reports and zero receiving project metadata.
	listed := sender.list(t, "/reports", answerOf("GET /reports"))
	same(t, "sender report count", len(listed), 2)
	rawList := mustJSON(t, listed)
	for _, secret := range []string{recvID, recvKey, recvName, createdID, createdKey, otherMarker, w.ws} {
		if strings.Contains(rawList, secret) {
			t.Fatalf("GET /reports leaked %q: %s", secret, rawList)
		}
	}

	// Sender cannot reach the receiving project or issue, or learn about them from search, inbox, or conversations.
	sender.send(t, "GET", "/projects/"+recvID, nil).refused(t, 404, "not_found")
	sender.send(t, "GET", "/issues/"+createdKey, nil).refused(t, 404, "not_found")
	searchRes := sender.list(t, "/workspaces/"+senderWS+"/search?q="+marker, answerOf("GET /workspaces/{id}/search"))
	if len(searchRes) != 0 {
		t.Fatalf("sender search leaked report issue: %s", mustJSON(t, searchRes))
	}
	// Sender answers an open question on their own report without learning receiving metadata.
	// Also verify a person can write to the sender alongside the agent's holding question.
	bot := w.admin.object(t, "POST", "/workspaces/"+w.ws+"/agents", obj{"name": "ReportBot"}, "Member")
	botID := str(bot, "user", "id")
	botKey := w.admin.key(t, "report-bot-key", obj{"user_id": botID, "scopes": allScopes})
	w.admin.must(t, "PUT", "/projects/"+recvID+"/members/"+botID, obj{"role": "member"})
	w.admin.must(t, "PATCH", "/issues/"+createdID, obj{"assignee_id": botID})

	plainIssue := w.admin.issue(t, recvProj, nil)
	w.admin.send(t, "POST", "/issues/"+str(plainIssue, "id")+"/report/question", obj{"body": "Not a report"}).refused(t, 409, "wrong_state")
	w.admin.send(t, "POST", "/issues/"+createdID+"/report/question", obj{"body": "   "}).refused(t, 422, "invalid")
	botKey.send(t, "POST", "/issues/"+createdID+"/report/question", obj{"body": "From agent"}).refused(t, 403, "forbidden")
	sender.send(t, "POST", "/issues/"+createdID+"/report/question", obj{"body": "From sender"}).refused(t, 404, "not_found")
	personQ := w.admin.object(t, "POST", "/issues/"+createdID+"/report/question", obj{"body": "Which browser?"}, answerOf("POST /issues/{issue}/report/question"))
	personQID := str(personQ, "id")
	same(t, "personQ holds", personQ["holds"], false)
	w.admin.send(t, "POST", "/questions/"+personQID+"/answer", obj{"answer": "Wrong"}).refused(t, 403, "forbidden")

	detailWithQ := w.admin.object(t, "GET", "/issues/"+createdKey, nil, "IssueDetail")
	if detailWithQ["question"] != nil {
		t.Fatalf("person report question must not occupy IssueDetail.question: %#v", detailWithQ["question"])
	}
	repWithQ, _ := detailWithQ["report"].(obj)
	if len(objects(repWithQ["open_questions"])) != 1 {
		t.Fatalf("expected 1 open_question on IssueDetail.report, got %#v", repWithQ)
	}

	agentQ := botKey.object(t, "POST", "/issues/"+createdID+"/questions", obj{"body": "Which screen shows this?", "options": []string{"Home", "Search"}}, "Question")
	agentQID := str(agentQ, "id")

	bothReports := sender.list(t, "/reports", answerOf("GET /reports"))
	var bothOpen []obj
	for _, item := range bothReports {
		if num(item, "number") == 1 {
			bothOpen = objects(item["open_questions"])
		}
	}
	if len(bothOpen) != 2 {
		t.Fatalf("expected 2 open_questions on sender report R-1, got %#v", bothOpen)
	}
	bothJSON := mustJSON(t, bothOpen)
	for _, secret := range []string{recvID, recvKey, recvName, createdID, createdKey, w.admin.id, w.ws} {
		if strings.Contains(bothJSON, secret) {
			t.Fatalf("open_questions leaked %q: %s", secret, bothJSON)
		}
	}

	other.send(t, "POST", "/reports/1/answer", obj{"answer": "Own report without question"}).refused(t, 409, "wrong_state")
	other.send(t, "POST", "/reports/2/answer", obj{"answer": "Not mine"}).refused(t, 404, "not_found")
	sender.send(t, "POST", "/reports/1/answer", obj{"answer": ""}).refused(t, 422, "invalid")
	sender.send(t, "POST", "/reports/1/answer", obj{"answer": "Ambiguous"}).refused(t, 409, "several_questions")
	readOnly := sender.key(t, "sender-ro", obj{"scopes": []string{"read"}})
	readOnly.send(t, "POST", "/reports/1/answer", obj{"answer": "No write", "question_id": personQID}).refused(t, 403, "forbidden")

	ansPerson := senderKey.object(t, "POST", "/reports/1/answer", obj{"answer": "Firefox", "question_id": personQID}, answerOf("POST /reports/{number}/answer"))
	same(t, "remaining open_questions count", len(objects(ansPerson["open_questions"])), 1)
	adminInbox := w.admin.object(t, "GET", "/me/notifications", nil, answerOf("GET /me/notifications"))
	if !strings.Contains(mustJSON(t, adminInbox), `"question.answered"`) || !strings.Contains(mustJSON(t, adminInbox), personQID) {
		t.Fatalf("expected question.answered in asker inbox: %s", mustJSON(t, adminInbox))
	}

	answered := senderKey.object(t, "POST", "/reports/1/answer", obj{"answer": "Search screen", "question_id": agentQID}, answerOf("POST /reports/{number}/answer"))
	same(t, "answered open_question cleared", answered["open_question"], "")
	same(t, "answered open_questions empty", len(objects(answered["open_questions"])), 0)
	ansJSON := mustJSON(t, answered)
	for _, secret := range []string{recvID, recvKey, recvName, createdID, createdKey, w.ws} {
		if strings.Contains(ansJSON, secret) {
			t.Fatalf("POST /reports/{number}/answer leaked %q: %s", secret, ansJSON)
		}
	}
	sender.send(t, "POST", "/reports/1/answer", obj{"answer": "Again"}).refused(t, 409, "wrong_state")

	// Sender's inbox includes report.question with no receiving project metadata.
	notifs := sender.object(t, "GET", "/me/notifications", nil, answerOf("GET /me/notifications"))
	notifsJSON := mustJSON(t, notifs)
	if !strings.Contains(notifsJSON, "report.question") {
		t.Fatalf("expected report.question in sender notifications: %s", notifsJSON)
	}
	for _, secret := range []string{recvID, recvKey, recvName, createdID, createdKey, otherMarker, w.ws} {
		if strings.Contains(notifsJSON, secret) {
			t.Fatalf("sender notifications leaked %q: %s", secret, notifsJSON)
		}
	}
	convs := sender.object(t, "GET", "/workspaces/"+senderWS+"/conversations?tab=you", nil, "ConversationList")
	convsJSON := mustJSON(t, convs)
	for _, secret := range []string{recvID, recvKey, recvName, createdID, createdKey, otherMarker} {
		if strings.Contains(convsJSON, secret) {
			t.Fatalf("sender conversations leaked %q: %s", secret, convsJSON)
		}
	}

	// Sender's API key call log must not record receiving workspace, project, or issue.
	keyID := ""
	for _, k := range sender.list(t, "/me/api-keys", "ApiKey[]") {
		if str(k, "name") == "sender-key" {
			keyID = str(k, "id")
		}
	}
	calls := sender.list(t, "/me/api-keys/"+keyID+"/calls", "ApiKeyCall[]")
	callsJSON := mustJSON(t, calls)
	for _, secret := range []string{recvID, recvKey, recvName, createdID, createdKey, w.ws} {
		if strings.Contains(callsJSON, secret) {
			t.Fatalf("sender key call log leaked %q: %s", secret, callsJSON)
		}
	}

	// Archiving the receiving project turns reporting off and shows why to admins only.
	w.admin.must(t, "PATCH", "/projects/"+recvID, obj{"archived": true})
	afterArch := w.admin.object(t, "GET", "/admin/settings", nil, settings)
	same(t, "archived enabled", afterArch["reports_enabled"], false)
	if !strings.Contains(str(afterArch, "reports_reason"), "archived") {
		t.Fatalf("expected archived reason in admin settings, got %+v", afterArch)
	}
	same(t, "instance off after archive", w.callers[signedOut].object(t, "GET", "/instance", nil, instance)["reports_enabled"], false)
	offRes := sender.send(t, "POST", "/reports", obj{"kind": "broken", "title": "After archive"})
	offRes.refused(t, 404, "reports_disabled")
	for _, secret := range []string{recvID, recvKey, recvName, "archived"} {
		if strings.Contains(string(offRes.body), secret) {
			t.Fatalf("disabled refusal leaked %q: %s", secret, offRes.body)
		}
	}
}
