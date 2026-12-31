package contract

import (
	"net/http"
	"regexp"
	"strings"
	"sync"
	"testing"
)

// endpoint is one row of the table that drives the suite.
type endpoint struct {
	method, path string
	area         area
	level        level
	// answer is the shape of the success answer; "" means 204 without a body,
	// "file" means bytes that a flow test looks at.
	answer string

	// keys: an endpoint about the caller's own account that works with a key.
	keys bool
	// session: refused for keys, although a member may do it.
	session bool
	// keyManages: needs the level manage and still works with a key.
	keyManages bool
	// noScope: a DELETE that does not need the scope delete.
	noScope bool
	// except holds results that differ from the general rules in expect.
	except map[persona]outcome
	// flow names the test that covers success when one request on its own
	// cannot, because success needs steps before it or changes the caller.
	// The matrix then only runs the callers that must be refused.
	flow string
	// noSuccess marks a flow endpoint whose success answer needs an external
	// GitHub or OAuth account that this suite does not run.
	noSuccess bool
	// root: outside /api/v1, at an address that a standard of the web sets. The
	// document of OpenAPI holds only what is below /api/v1.
	root bool
}

func (e endpoint) key() string { return e.method + " " + e.path }

func (e endpoint) status() int {
	if e.answer == "" {
		return 204
	}
	return 200
}

const (
	file = "file"

	instance     = `{needs_setup: boolean, name, registration, workspace_creation: "everyone"|"admins", providers: ("google"|"github"|"oidc")[], oidc_name: string, email: boolean, max_upload_bytes: int, version: id, reports_enabled: boolean, build: string}`
	issueList    = "{items: Issue[], total: int}"
	bulkResult   = "{changed: int, failed: {id, code: id, detail: id, missing?: StandardMissing[]}[]}"
	notifyRules  = `{email: boolean, kinds: ("assigned"|"mentioned"|"commented"|"status"|"due")[], due_reminder_minutes: int, workspaces: NotificationRule[]}`
	calendarFeed = "{active: boolean, project_id, url?}"
	settings     = `{name, registration, google, google_domains: string[], github, workspace_creation: "everyone"|"admins", require_email_verification: boolean, oidc: boolean, oidc_join: boolean, version_check: boolean, job_steps_days: int, auto_update_mode: "off"|"minor"|"major", auto_update_wait_hours: int, auto_update_quiet_start: string, auto_update_quiet_end: string, auto_update_quiet_tz: string, auto_update_paused: boolean, reports_project_id: string, reports_enabled: boolean, reports_reason: string}`
	authProvider = `{provider: "google"|"github"|"oidc", source: "none"|"env"|"db", configured: boolean, enabled: boolean, client_id: string, has_secret: boolean, redirect_url: string, issuer: string, name: string, trust_email: boolean, join: boolean, allowed_domains: string[]}`
)

// endpoints holds every endpoint of docs/api.md, in the order of the document.
// TestDocumentIsCovered fails when the two differ.
var endpoints = []endpoint{
	// Session and account
	{method: "GET", path: "/instance", area: open, answer: instance},
	{method: "GET", path: "/ready", area: open, answer: "{ready: boolean}"},
	{method: "POST", path: "/setup", area: open, answer: "Account", flow: "TestSetup"},
	{method: "POST", path: "/auth/login", area: open, answer: "Account", flow: "TestLoginAndLogout"},
	{method: "POST", path: "/auth/register", area: open, answer: "Account", flow: "TestRegister"},
	{method: "POST", path: "/auth/logout", area: open, flow: "TestLoginAndLogout"},
	{method: "POST", path: "/auth/forgot-password", area: open, flow: "TestForgottenPassword"},
	{method: "POST", path: "/auth/reset-password", area: open, flow: "TestAdminResetPassword"},
	{method: "POST", path: "/auth/verify-email", area: open, flow: "TestEmailVerification"},
	{method: "GET", path: "/auth/oauth/{provider}", area: open, answer: file, flow: "TestOAuthRedirect"},
	{method: "GET", path: "/auth/oauth/{provider}/callback", area: open, answer: file, flow: "TestOAuthRedirect"},
	{method: "GET", path: "/invitations/{token}", area: open,
		answer: `{workspace_name: string, email, role: "admin"|"member"|"viewer", has_account: boolean, invited_by_name: string, expires_at: time}`},
	{method: "POST", path: "/invitations/{token}/accept", area: account, answer: "Workspace", flow: "TestInvitationAccept"},
	{method: "GET", path: "/me", area: account, answer: "Account", keys: true},
	{method: "GET", path: "/news", area: account, answer: "ReleaseNews", keys: true},
	{method: "POST", path: "/me/news/seen", area: account, answer: "{has_unseen_news: boolean}"},
	{method: "PATCH", path: "/me", area: account, answer: "Account"},
	{method: "POST", path: "/me/delete", area: account, flow: "TestDeleteAccount"},
	{method: "POST", path: "/me/verify-email", area: account, flow: "TestEmailVerification"},
	{method: "GET", path: "/me/invitations", area: account, answer: `{id, workspace_name: string, role: "admin"|"member"|"viewer", invited_by_name: string, expires_at}[]`},
	{method: "POST", path: "/me/invitations/{id}/accept", area: account, answer: "Workspace", flow: "TestOwnInvitations"},
	{method: "POST", path: "/me/invitations/{id}/decline", area: account, flow: "TestOwnInvitations"},
	{method: "POST", path: "/me/password", area: account, flow: "TestChangePassword"},
	{method: "GET", path: "/me/sessions", area: account, answer: "Session[]"},
	{method: "DELETE", path: "/me/sessions/{id}", area: account, flow: "TestSessions"},
	{method: "DELETE", path: "/me/sessions", area: account, flow: "TestSessions"},
	{method: "POST", path: "/me/two-factor", area: account, answer: "{secret, uri: id}", flow: "TestTwoFactor"},
	{method: "POST", path: "/me/two-factor/confirm", area: account, answer: "{recovery_codes: id[]}", flow: "TestTwoFactor"},
	{method: "POST", path: "/me/two-factor/disable", area: account, flow: "TestTwoFactor"},
	{method: "DELETE", path: "/me/providers/{provider}", area: account, flow: "TestProviderNotLinked", noSuccess: true},
	{method: "GET", path: "/me/api-keys", area: account, answer: "ApiKey[]"},
	{method: "POST", path: "/me/api-keys", area: account, answer: "ApiKey & {token}"},
	{method: "PATCH", path: "/me/api-keys/{id}", area: account, answer: "ApiKey"},
	{method: "DELETE", path: "/me/api-keys/{id}", area: account},
	{method: "GET", path: "/me/api-keys/{id}/calls", area: account, answer: "ApiKeyCall[]"},
	{method: "GET", path: "/me/api-keys/{id}/wake-key", area: account, answer: "WakeKeyStatus"},
	{method: "POST", path: "/me/api-keys/{id}/wake-key", area: account, answer: "WakeKeyCreated"},
	{method: "DELETE", path: "/me/api-keys/{id}/wake-key", area: account},
	{method: "GET", path: "/oauth/request", area: account, answer: file, flow: "TestOAuthConnect"},
	{method: "POST", path: "/oauth/decision", area: account, answer: "{redirect_to: id}", flow: "TestOAuthConnect"},
	{method: "GET", path: "/me/notification-settings", area: account, answer: notifyRules},
	{method: "PATCH", path: "/me/notification-settings", area: account, answer: notifyRules},
	{method: "PUT", path: "/me/notification-settings/workspaces/{id}", area: account, answer: "NotificationRule", except: except(notFound, outsider)},
	{method: "DELETE", path: "/me/notification-settings/workspaces/{id}", area: account},
	{method: "GET", path: "/me/calendar-feed", area: account, answer: calendarFeed},
	{method: "POST", path: "/me/calendar-feed", area: account, answer: calendarFeed},
	{method: "DELETE", path: "/me/calendar-feed", area: account},
	{method: "GET", path: "/me/timer", area: account, answer: "TimeEntry & {issue_key: id, issue_title: id}|null", keys: true},

	// Workspaces
	{method: "GET", path: "/workspaces", area: account, answer: "Workspace[]", keys: true},
	{method: "POST", path: "/workspaces", area: account, answer: "Workspace"},
	{method: "PATCH", path: "/workspaces/{id}", area: workspace, level: manage, answer: "Workspace"},
	// A workspace made to be deleted, which not every caller is in.
	{method: "DELETE", path: "/workspaces/{id}", area: workspace, level: own,
		except: also(except(notFound, limitedHere, limitedThere), notFound|sessionRequired, agentKey, weakAgent)},
	{method: "GET", path: "/workspaces/{id}/home", area: workspace, answer: "Home"},
	{method: "GET", path: "/workspaces/{id}/needs-you", area: workspace, answer: "NeedsYou"},
	{method: "GET", path: "/workspaces/{id}/conversations", area: workspace, answer: "ConversationList"},
	{method: "GET", path: "/conversations/{id}", area: open, answer: "ConversationMessagesPage", flow: "TestConversations"},
	{method: "GET", path: "/workspaces/{id}/report", area: workspace, answer: "Report"},
	{method: "POST", path: "/workspaces/{id}/visit", area: workspace, session: true},
	{method: "GET", path: "/workspaces/{id}/members", area: workspace, answer: "Member[]"},
	{method: "GET", path: "/workspaces/{id}/agents", area: workspace, answer: "WorkspaceAgent[]"},
	{method: "GET", path: "/workspaces/{id}/connections", area: workspace, answer: "Connection[]", session: true},
	{method: "PATCH", path: "/workspaces/{id}/members/{user_id}", area: workspace, level: manage, answer: "Member"},
	{method: "DELETE", path: "/workspaces/{id}/members/{user_id}", area: workspace, level: manage},
	// The name belongs to an agent of the administrator.
	{method: "POST", path: "/workspaces/{id}/members/{user_id}/merge", area: account, answer: "Member",
		except: except(notFound, outsider, viewer, member, lead, wsAdmin, owner, limitedHere, limitedThere)},
	{method: "GET", path: "/workspaces/{id}/people", area: workspace, answer: "Person[]"},
	{method: "GET", path: "/workspaces/{id}/activity", area: workspace, answer: "Activity[]"},
	// Enough for this is one project to write in.
	{method: "POST", path: "/workspaces/{id}/files", area: workspace, level: write, answer: "File", except: except(allowed, limitedHere, limitedThere, hereKey, otherKey)},
	{method: "POST", path: "/workspaces/{id}/agents", area: workspace, level: write, answer: "Member", session: true},
	// The agent belongs to the administrator.
	{method: "PATCH", path: "/agents/{id}", area: account, answer: "User",
		except: except(notFound, outsider, viewer, member, lead, wsAdmin, owner, limitedHere, limitedThere)},
	{method: "POST", path: "/agents/{id}/pause", area: account, answer: "{id, paused_at: time|null, issues: int}",
		except: except(notFound, outsider, viewer, member, lead, wsAdmin, owner, limitedHere, limitedThere)},
	{method: "POST", path: "/agents/{id}/resume", area: account, answer: "{id, paused_at: time|null, issues: int}",
		except: except(notFound, outsider, viewer, member, lead, wsAdmin, owner, limitedHere, limitedThere)},
	{method: "GET", path: "/workspaces/{id}/invitations", area: workspace, level: manage, answer: "Invitation[]"},
	{method: "POST", path: "/workspaces/{id}/invitations", area: workspace, level: manage, answer: "Invitation & {url}"},
	{method: "POST", path: "/invitations/{id}/renew", area: workspace, level: manage, answer: "Invitation & {url}"},
	{method: "DELETE", path: "/invitations/{id}", area: workspace, level: manage},
	{method: "GET", path: "/workspaces/{id}/labels", area: workspace, answer: "Label[]"},
	{method: "POST", path: "/workspaces/{id}/labels", area: workspace, level: write, answer: "Label"},
	{method: "PATCH", path: "/labels/{id}", area: workspace, level: write, answer: "Label"},
	{method: "DELETE", path: "/labels/{id}", area: workspace, level: manage, keyManages: true},

	// Projects
	{method: "GET", path: "/workspaces/{id}/projects", area: workspace, answer: "Project[]"},
	{method: "POST", path: "/workspaces/{id}/projects", area: workspace, level: write, answer: "ProjectDetail"},
	{method: "GET", path: "/projects/{id}", area: project, answer: "ProjectDetail"},
	// The case changes only the description, which keys may do.
	{method: "PATCH", path: "/projects/{id}", area: project, level: manage, answer: "ProjectDetail", keyManages: true},
	{method: "DELETE", path: "/projects/{id}", area: project, level: manage},
	// Only the administrator is in the other workspace.
	{method: "POST", path: "/projects/{id}/move", area: project, level: manage, answer: "{project: ProjectDetail, unassigned: int}",
		except: except(notFound, lead, wsAdmin, owner)},
	{method: "PUT", path: "/projects/{id}/members/{user_id}", area: project, level: manage, answer: `{user_id, role: "lead"|"member"|"viewer"}`},
	{method: "DELETE", path: "/projects/{id}/members/{user_id}", area: project, level: manage},
	{method: "POST", path: "/projects/{id}/statuses", area: project, level: manage, answer: "Status"},
	{method: "PATCH", path: "/statuses/{id}", area: project, level: manage, answer: "Status"},
	{method: "DELETE", path: "/statuses/{id}", area: project, level: manage},
	{method: "POST", path: "/projects/{id}/types", area: project, level: manage, answer: "IssueType"},
	{method: "PATCH", path: "/types/{id}", area: project, level: manage, answer: "IssueType"},
	{method: "DELETE", path: "/types/{id}", area: project, level: manage},
	{method: "PUT", path: "/projects/{id}/transitions", area: project, level: manage, answer: "Transition[]"},
	{method: "POST", path: "/projects/{id}/fields", area: project, level: manage, answer: "CustomField"},
	{method: "PATCH", path: "/fields/{id}", area: project, level: manage, answer: "CustomField"},
	{method: "DELETE", path: "/fields/{id}", area: project, level: manage},

	// Standards
	{method: "GET", path: "/workspaces/{id}/standards", area: shared, answer: "WorkspaceStandard[]"},
	{method: "POST", path: "/workspaces/{id}/standards", area: workspace, level: manage, answer: "WorkspaceStandard"},
	{method: "PATCH", path: "/standards/{id}", area: workspace, level: manage, answer: "WorkspaceStandard"},
	{method: "DELETE", path: "/standards/{id}", area: workspace, level: manage},
	{method: "GET", path: "/projects/{id}/standards", area: project, answer: "ProjectStandard[]"},
	{method: "PUT", path: "/projects/{id}/standards/dates", area: project, level: manage, answer: "ProjectStandard[]"},
	{method: "PUT", path: "/projects/{id}/standards/{type_id}", area: project, level: manage, answer: "ProjectStandard"},
	{method: "DELETE", path: "/projects/{id}/standards/{type_id}", area: project, level: manage},
	{method: "GET", path: "/workspaces/{id}/standards/incomplete", area: workspace, level: manage,
		answer: "{issues: int, pages: int, projects: {project_id: id, issues: int, pages: int}[]}"},
	{method: "GET", path: "/projects/{id}/standards/incomplete", area: project, level: manage, answer: "{issues: int, pages: int}"},

	// Issues
	{method: "GET", path: "/workspaces/{id}/issues", area: workspace, answer: issueList},
	{method: "POST", path: "/projects/{id}/issues", area: project, level: write,
		answer: "IssueDetail & {sub_issues: {id, key, title, status_id}[], left_out: LeftOut[]}"},
	{method: "GET", path: "/issues/{issue}", area: project, answer: "IssueDetail"},
	{method: "PATCH", path: "/issues/{issue}", area: project, level: write, answer: "IssueDetail"},
	{method: "DELETE", path: "/issues/{issue}", area: project, level: write},
	{method: "GET", path: "/projects/{id}/similar", area: project, answer: "{id, key, title, status_id}[]"},
	{method: "POST", path: "/issues/{issue}/move", area: project, level: write, answer: "Issue"},
	{method: "POST", path: "/issues/{issue}/restore", area: project, level: write, answer: "Issue"},
	// The other project does not exist for those who are limited to this one.
	{method: "POST", path: "/issues/{issue}/transfer", area: project, level: write, answer: "Issue", except: except(notFound, limitedHere, hereKey)},
	{method: "POST", path: "/issues/{issue}/duplicate", area: project, level: write, answer: "IssueDetail"},
	// Whoever is signed in gets an answer; what they may not change is in failed, see TestBulk.
	{method: "POST", path: "/issues/bulk", area: account, answer: bulkResult, keys: true},
	{method: "GET", path: "/projects/{id}/issues/archive-done", area: project, answer: "{count: int}"},
	{method: "POST", path: "/projects/{id}/issues/archive-done", area: project, level: write, answer: bulkResult},
	{method: "POST", path: "/projects/{id}/issues/move-all", area: project, level: write, answer: bulkResult},
	{method: "POST", path: "/issues/{issue}/links", area: project, level: write, answer: "IssueLink"},
	{method: "DELETE", path: "/issue-links/{id}", area: project, level: write},
	{method: "GET", path: "/projects/{id}/issue-links", area: project, answer: `{id, kind: "blocks"|"relates"|"duplicates", source_id: id, target_id: id}[]`},
	{method: "GET", path: "/issues/{issue}/handovers", area: project, answer: "Handover[]"},
	{method: "GET", path: "/issues/{issue}/urls", area: project, answer: "IssueUrl[]"},
	{method: "POST", path: "/issues/{issue}/urls", area: project, level: write, answer: "IssueUrl"},
	{method: "PATCH", path: "/issue-urls/{id}", area: project, level: write, answer: "IssueUrl"},
	{method: "DELETE", path: "/issue-urls/{id}", area: project, level: write},
	{method: "POST", path: "/issues/{issue}/agent/approve", area: project, level: write, answer: "Issue", flow: "TestAgentApproval"},
	{method: "POST", path: "/issues/{issue}/claim", area: project, level: write, answer: "Claim"},
	{method: "POST", path: "/projects/{id}/claim", area: project, level: write, answer: "Claim"},
	{method: "POST", path: "/issues/{issue}/agent/take-back", area: project, level: write, answer: "Issue", flow: "TestAgentApproval"},
	// Only the agent of an issue asks and takes back, and only people answer.
	{method: "POST", path: "/issues/{issue}/questions", area: project, level: write, answer: "Question", flow: "TestQuestion"},
	{method: "POST", path: "/projects/{id}/questions", area: project, level: write, answer: "Question", flow: "TestQuestion"},
	{method: "GET", path: "/questions/{id}", area: project, answer: "Question", flow: "TestQuestion"},
	{method: "POST", path: "/questions/{id}/seen", area: project, answer: "Question", flow: "TestQuestion"},
	{method: "POST", path: "/questions/{id}/answer", area: project, level: write, session: true, answer: "Question", flow: "TestQuestion"},
	{method: "POST", path: "/questions/{id}/agent-answer", area: open, answer: "Question", flow: "TestQuestion"},
	{method: "POST", path: "/questions/{id}/agent-plan", area: open, answer: "Question", flow: "TestQuestion"},
	{method: "POST", path: "/issues/{issue}/agent-messages", area: open, answer: "MessageAgentResult", flow: "TestQuestion"},
	{method: "POST", path: "/questions/{id}/note", area: project, level: write, answer: "Question", flow: "TestQuestion"},
	{method: "POST", path: "/questions/{id}/withdraw", area: project, level: write, answer: "Question", flow: "TestQuestion"},
	{method: "POST", path: "/questions/{id}/approve", area: project, level: write, session: true, answer: "Question"},
	{method: "POST", path: "/questions/{id}/send-back", area: project, level: write, session: true, answer: "Question"},
	{method: "POST", path: "/issues/{issue}/agent/stop", area: project, level: write, session: true, answer: "Issue"},
	{method: "GET", path: "/issues/{issue}/runs", area: project, answer: "AgentRun[]"},
	// Only the agent that has the issue.
	{method: "PATCH", path: "/issues/{issue}/run", area: project, level: write, answer: "AgentRun", flow: "TestAgentRun"},
	{method: "POST", path: "/projects/{id}/issues/plan", area: project, level: write,
		answer: "{already_created: boolean, issues: {ref: string, id, key, title, status_id, standard_missing: StandardMissing[]}[]}"},
	{method: "GET", path: "/projects/{id}/issue-templates", area: project, answer: "IssueTemplate[]"},
	{method: "POST", path: "/issues/{issue}/template", area: project, level: write, answer: "IssueTemplate"},
	// The case changes only the name. The default needs manage.
	{method: "PATCH", path: "/issue-templates/{id}", area: project, level: write, answer: "IssueTemplate"},
	{method: "DELETE", path: "/issue-templates/{id}", area: project, level: write},
	// An unknown value takes nothing back, and says nothing.
	{method: "POST", path: "/undo", area: account, answer: "{changed: {id, key, fields: id[]}[], skipped: {id: string, key: string, field: id, reason: id, by: id|null}[]}"},
	{method: "POST", path: "/issues/{issue}/agent/resend", area: project, level: write, answer: "Issue", flow: "TestAgentApproval"},
	{method: "GET", path: "/issues/{issue}/time", area: project, answer: "TimeEntry[]"},
	{method: "POST", path: "/issues/{issue}/time", area: project, level: write, answer: "TimeEntry"},
	{method: "POST", path: "/time/{id}/stop", area: project, level: write, answer: "TimeEntry"},
	{method: "PATCH", path: "/time/{id}", area: project, level: write, answer: "TimeEntry"},
	{method: "DELETE", path: "/time/{id}", area: project, level: write},

	// Tokens of runs. An agent that has no run gets it back in refused.
	{method: "PUT", path: "/usage", area: account, answer: "{saved: int, refused: id[]}", keys: true,
		except: except(forbidden, outsider, viewer, member, lead, wsAdmin, owner, admin, limitedHere, limitedThere, readKey, noDeleteKey, hereKey, otherKey, adminKey)},
	{method: "GET", path: "/projects/{id}/usage", area: project, answer: "UsageReport"},
	{method: "GET", path: "/projects/{id}/usage/pulls", area: project, answer: "PullUsageReport"},
	{method: "GET", path: "/workspaces/{id}/usage", area: workspace, answer: "UsageReport"},

	// Comments, files, history
	{method: "GET", path: "/issues/{issue}/comments", area: project, answer: "Comment[]"},
	{method: "GET", path: "/pages/{id}/comments", area: project, answer: "Comment[]"},
	{method: "POST", path: "/issues/{issue}/comments", area: project, level: write, answer: "Comment"},
	{method: "POST", path: "/pages/{id}/comments", area: project, level: write, answer: "Comment"},
	{method: "PATCH", path: "/comments/{id}", area: project, level: write, answer: "Comment"},
	{method: "DELETE", path: "/comments/{id}", area: project, level: write},
	{method: "POST", path: "/issues/{issue}/files", area: project, level: write, answer: "File"},
	{method: "POST", path: "/pages/{id}/files", area: project, level: write, answer: "File"},
	{method: "POST", path: "/uploads/{token}", area: open, answer: "File & {markdown: string}", flow: "TestUpload"},
	{method: "GET", path: "/downloads/{token}", area: open, answer: file, flow: "TestDownload"},
	{method: "POST", path: "/me/avatar", area: account, answer: "Account"},
	{method: "GET", path: "/files/{id}", area: project, answer: file},
	{method: "DELETE", path: "/files/{id}", area: project, level: write},
	{method: "GET", path: "/issues/{issue}/history", area: project, answer: "Event[]"},
	{method: "GET", path: "/pages/{id}/history", area: project, answer: "Event[]"},
	{method: "PUT", path: "/issues/{issue}/watch", area: project},
	{method: "PUT", path: "/pages/{id}/watch", area: project},
	{method: "DELETE", path: "/issues/{issue}/watch", area: project, noScope: true},
	{method: "DELETE", path: "/pages/{id}/watch", area: project, noScope: true},

	// Planning
	{method: "GET", path: "/projects/{id}/sprints", area: project, answer: "Sprint[]"},
	{method: "POST", path: "/projects/{id}/sprints", area: project, level: write, answer: "Sprint"},
	{method: "PATCH", path: "/sprints/{id}", area: project, level: write, answer: "Sprint"},
	{method: "DELETE", path: "/sprints/{id}", area: project, level: write},
	{method: "POST", path: "/sprints/{id}/start", area: project, level: write, answer: "Sprint"},
	{method: "POST", path: "/sprints/{id}/close", area: project, level: write, answer: "Sprint"},
	{method: "GET", path: "/projects/{id}/releases", area: project, answer: "Release[]"},
	{method: "POST", path: "/projects/{id}/releases", area: project, level: write, answer: "Release & {skipped: string[]}"},
	{method: "GET", path: "/projects/{id}/public-releases-preview", area: project, level: manage, session: true, answer: "{project: PublicReleaseProject, items: PublicRelease[], total: int}"},
	{method: "GET", path: "/releases/{id}", area: project, answer: "Release"},
	{method: "PATCH", path: "/releases/{id}", area: project, level: write, answer: "Release"},
	{method: "DELETE", path: "/releases/{id}", area: project, level: write},
	{method: "POST", path: "/releases/{id}/issues", area: project, level: write, answer: "Release & {skipped: string[]}"},
	{method: "GET", path: "/releases/{id}/notes", area: project, answer: "{notes}"},
	{method: "POST", path: "/releases/{id}/release", area: project, level: write, answer: "Release"},
	{method: "POST", path: "/releases/{id}/tag", area: project, level: manage, answer: "ReleaseTag", flow: "TestReleaseTagContract", noSuccess: true,
		// The key of a running job of the lead may ask for a tag, so the other keys are told that and not to sign in.
		except: except(forbidden, noDeleteKey, hereKey, adminKey)},
	{method: "POST", path: "/releases/{id}/tag/stop", area: project, level: write, session: true, answer: "ReleaseTag", flow: "TestReleaseTagContract", noSuccess: true},
	{method: "POST", path: "/releases/{id}/tag/now", area: project, level: manage, session: true, answer: "ReleaseTag", flow: "TestReleaseTagContract", noSuccess: true},
	{method: "GET", path: "/releases/{id}/github-form", area: project, answer: "{url, notes_left_out: boolean}", flow: "TestNoGitHub", noSuccess: true},
	{method: "POST", path: "/projects/{id}/releases/publish", area: project, level: write, answer: "Release & {published: boolean, skipped: string[]}"},
	{method: "GET", path: "/sprints/{id}/burndown", area: project, answer: `{unit: "points"|"issues", total: number, days: {date: date, remaining: number|null, ideal: number}[]}`},
	{method: "GET", path: "/projects/{id}/velocity", area: project, answer: "{sprint_id: id, name, committed: number, completed: number}[]"},
	{method: "GET", path: "/projects/{id}/flow", area: project, answer: "Flow"},
	{method: "GET", path: "/workspaces/{id}/filters", area: workspace, answer: "SavedFilter[]"},
	// The case saves an own filter for the project, which viewers may do too.
	{method: "POST", path: "/workspaces/{id}/filters", area: project, answer: "SavedFilter"},
	{method: "PATCH", path: "/filters/{id}", area: project, answer: "SavedFilter"},
	{method: "DELETE", path: "/filters/{id}", area: project},
	{method: "GET", path: "/workspaces/{id}/pinned-filters", area: workspace, answer: "PinnedFilter[]"},
	{method: "PUT", path: "/filters/{id}/pin", area: project},
	{method: "DELETE", path: "/filters/{id}/pin", area: project, noScope: true},

	// GitHub. The server of this suite reaches none, so what needs an account is in the
	// tests of the API, which have a made-up one.
	{method: "GET", path: "/workspaces/{id}/git-accounts", area: workspace, level: manage, answer: "GitAccount[]"},
	{method: "POST", path: "/workspaces/{id}/git-accounts/app", area: workspace, level: manage, answer: "{action, manifest: string}"},
	{method: "GET", path: "/workspaces/{id}/git-accounts/token", area: workspace, level: manage, answer: "{url}"},
	{method: "POST", path: "/workspaces/{id}/git-accounts/token", area: workspace, level: manage, answer: "GitAccount", flow: "TestNoGitHub", noSuccess: true},
	{method: "DELETE", path: "/git-accounts/{id}", area: open, flow: "TestNoGitHub", noSuccess: true},
	{method: "GET", path: "/git-accounts/{id}/repos", area: open, answer: "GitRepoChoice[]", flow: "TestNoGitHub", noSuccess: true},
	{method: "POST", path: "/projects/{id}/repos/preview", area: open, answer: "RepoPreview", flow: "TestNoGitHub", noSuccess: true},
	{method: "GET", path: "/projects/{id}/repos", area: project, answer: "ProjectRepo[]"},
	{method: "GET", path: "/projects/{id}/repo-addresses", area: project, answer: "ProjectRepoAddress[]"},
	{method: "POST", path: "/projects/{id}/repo-addresses", area: project, level: manage, keyManages: true, answer: "ProjectRepoAddress"},
	{method: "DELETE", path: "/projects/{id}/repo-addresses/{address_id}", area: project, level: manage, keyManages: true},
	{method: "POST", path: "/projects/{id}/repos", area: open, answer: "ProjectRepo", flow: "TestNoGitHub", noSuccess: true},
	{method: "PATCH", path: "/project-repos/{id}", area: open, answer: "ProjectRepo", flow: "TestNoGitHub", noSuccess: true},
	{method: "DELETE", path: "/project-repos/{id}", area: open, flow: "TestNoGitHub", noSuccess: true},
	{method: "POST", path: "/project-repos/{id}/read", area: open, answer: "ProjectRepo", flow: "TestNoGitHub", noSuccess: true},
	{method: "POST", path: "/project-repos/{id}/issues/preview", area: open, answer: "GitIssuePreview", flow: "TestNoGitHub", noSuccess: true},
	{method: "POST", path: "/project-repos/{id}/issues", area: open, answer: "ProjectRepo", flow: "TestNoGitHub", noSuccess: true},
	{method: "GET", path: "/projects/{id}/github-issues", area: project, level: write, session: true, answer: "GitBox"},
	{method: "POST", path: "/github-issues/{id}/accept", area: open, answer: "IssueDetail", flow: "TestNoGitHub", noSuccess: true},
	{method: "POST", path: "/github-issues/{id}/decline", area: open, flow: "TestNoGitHub", noSuccess: true},
	{method: "POST", path: "/github-issues/{id}/duplicate", area: open, flow: "TestNoGitHub", noSuccess: true},
	{method: "POST", path: "/github-comments/{id}/accept", area: open, flow: "TestNoGitHub", noSuccess: true},
	{method: "POST", path: "/github-comments/{id}/decline", area: open, flow: "TestNoGitHub", noSuccess: true},
	{method: "GET", path: "/issues/{issue}/github", area: open, answer: "GitHubText", flow: "TestNoGitHub", noSuccess: true},
	{method: "DELETE", path: "/issues/{issue}/github", area: open, flow: "TestNoGitHub", noSuccess: true},
	{method: "POST", path: "/issues/{issue}/github/text", area: open, answer: "IssueDetail", flow: "TestNoGitHub", noSuccess: true},
	{method: "GET", path: "/projects/{id}/code", area: project, answer: "Code"},
	{method: "GET", path: "/releases/{id}/code", area: project, answer: "Code"},
	{method: "POST", path: "/changes/{id}/issues/{issue}", area: open, answer: "CodeChange", flow: "TestNoGitHub", noSuccess: true},
	{method: "DELETE", path: "/changes/{id}/issues/{issue}", area: open, flow: "TestNoGitHub", noSuccess: true},
	{method: "GET", path: "/git/github/created", area: open, answer: file, flow: "TestNoGitHub"},
	{method: "GET", path: "/git/github/installed", area: open, answer: file, flow: "TestNoGitHub"},
	{method: "POST", path: "/git/github/{account}/events", area: open, flow: "TestNoGitHub", noSuccess: true},

	// Wiki
	{method: "GET", path: "/workspaces/{id}/spaces", area: workspace, answer: "Space[]"},
	{method: "PATCH", path: "/spaces/{id}", area: project, level: manage, session: true, answer: "Space"},
	{method: "GET", path: "/spaces/{id}/public-preview", area: project, level: manage, session: true, answer: "{space: PublicSpace, items: PublicPageNode[]}"},
	{method: "GET", path: "/spaces/{id}/public-preview/pages/{page}", area: project, level: manage, session: true, answer: "PublicPage"},
	{method: "GET", path: "/spaces/{id}/pages", area: project, answer: "PageNode[]"},
	{method: "POST", path: "/spaces/{id}/pages", area: project, level: write, answer: "Page"},
	{method: "GET", path: "/pages/{id}", area: project, answer: "Page"},
	{method: "PATCH", path: "/pages/{id}", area: project, level: write, answer: "Page"},
	{method: "DELETE", path: "/pages/{id}", area: project, level: write},
	{method: "GET", path: "/html-pages/{id}", area: project, answer: file, flow: "TestHTMLPage"},
	{method: "PUT", path: "/pages/{id}/public", area: project, level: manage, session: true, answer: "Page", flow: "TestPublicPage"},
	{method: "PUT", path: "/pages/{id}/confirmation", area: project, level: write, session: true, answer: "Page"},
	{method: "DELETE", path: "/pages/{id}/confirmation", area: project, level: write, session: true},
	{method: "POST", path: "/pages/{id}/move", area: project, level: write, answer: "PageNode"},
	{method: "POST", path: "/pages/{id}/restore", area: project, level: write, answer: "Page"},
	{method: "GET", path: "/pages/{id}/revisions", area: project, answer: "Revision[]"},
	{method: "GET", path: "/pages/{id}/revisions/{n}", area: project, answer: "Revision"},
	{method: "POST", path: "/pages/{id}/issues/{issue}", area: project, level: write},
	{method: "DELETE", path: "/pages/{id}/issues/{issue}", area: project, level: write, noScope: true},
	{method: "GET", path: "/workspaces/{id}/templates", area: workspace, answer: "Template[]"},
	{method: "POST", path: "/workspaces/{id}/templates", area: shared, level: write, answer: "Template"},
	{method: "PATCH", path: "/templates/{id}", area: shared, level: write, answer: "Template"},
	{method: "DELETE", path: "/templates/{id}", area: shared, level: write},
	{method: "GET", path: "/spaces/{id}/export", area: project, answer: file},

	// Search, inbox, live updates
	{method: "GET", path: "/workspaces/{id}/search", area: workspace,
		answer: `{kind: "issue"|"page"|"comment", id, title, key?, issue_id?, page_id?, project_id?, status_id?, title_parts?: TextPart[], passage?: TextPart[],
			state?: "draft"|"published", confirmed?: Confirmation, replaced_by?: Replacement}[]`},
	// The event of a notice of the server belongs to no workspace.
	{method: "GET", path: "/me/notifications", area: account, keys: true,
		answer: "{unread: int, unread_by_workspace: object, unread_system: int, items: {id, event: Event|{id, workspace_id: \"\", project_id: null, issue_id: null, page_id: null, actor_id: null, via: \"system\", kind, field: \"\", old_value: null, new_value: null, created_at}, actor: Person|null, title, key?, read_at, created_at, note?, status_id?, question_id?: id, question_state?: string, question_body?: string, closed_reason?: string, approved?: boolean, comment_id?: id, comment_body?: string, comment_deleted?: boolean, comment_edited_at?: time, comment_outside?: boolean, automation_id?: id, details?: object}[]}"},
	{method: "POST", path: "/me/notifications/read", area: account,
		except: except(allowed, agentKey, weakAgent)},
	{method: "DELETE", path: "/me/notifications", area: account},
	// Everybody has reminders of their own, and only for what they can read. No key has any.
	{method: "GET", path: "/me/reminders", area: account, answer: "Reminder[]"},
	{method: "PUT", path: "/issues/{issue}/reminder", area: project, session: true, answer: "Reminder"},
	{method: "PUT", path: "/pages/{id}/reminder", area: project, session: true, answer: "Reminder"},
	{method: "DELETE", path: "/issues/{issue}/reminder", area: project, session: true, noScope: true},
	{method: "DELETE", path: "/pages/{id}/reminder", area: project, session: true, noScope: true},
	{method: "GET", path: "/workspaces/{id}/trash", area: workspace, answer: "{issues: (Issue & {count: int})[], pages: (PageNode & {count: int})[]}"},
	{method: "GET", path: "/live", area: account, answer: file, flow: "TestLiveReachesOnlyPeopleWithAccess"},

	// Import, export, calendar
	{method: "GET", path: "/projects/{id}/export", area: project, answer: file},
	// The case imports into the project; making a new one is in TestExportAndImport.
	{method: "POST", path: "/workspaces/{id}/import", area: project, level: write,
		answer: "{project_id: id, created: int, incomplete: int, failed: {row?: int, id?, detail: id}[]}"},
	{method: "POST", path: "/spaces/{id}/import", area: project, level: write, answer: "WikiImport"},
	{method: "GET", path: "/workspaces/{id}/import-connections", area: workspace, level: write, answer: "ImportConnection[]", flow: "TestJiraImportLifecycleContract"},
	{method: "POST", path: "/workspaces/{id}/import-connections", area: workspace, level: write, answer: "ImportConnection", flow: "TestJiraImportContract", noSuccess: true},
	{method: "GET", path: "/import-connections/{id}", area: open, answer: "ImportConnection", flow: "TestJiraImportLifecycleContract"},
	{method: "PUT", path: "/import-connections/{id}/token", area: open, answer: "ImportConnection", flow: "TestJiraImportLifecycleContract"},
	{method: "DELETE", path: "/import-connections/{id}", area: open, flow: "TestJiraImportLifecycleContract"},
	{method: "GET", path: "/import-connections/{id}/projects", area: open, answer: "ImportSourceProject[]", flow: "TestJiraImportContract", noSuccess: true},
	{method: "POST", path: "/import-connections/{id}/check", area: open, answer: "ImportRun", flow: "TestJiraImportContract", noSuccess: true},
	{method: "GET", path: "/workspaces/{id}/imports", area: workspace, level: write, answer: "ImportRun[]", flow: "TestJiraImportLifecycleContract"},
	{method: "GET", path: "/imports/{id}", area: open, answer: "ImportRun", flow: "TestJiraImportContract", noSuccess: true},
	{method: "PATCH", path: "/imports/{id}/mapping", area: open, answer: "ImportRun", flow: "TestJiraImportContract", noSuccess: true},
	{method: "GET", path: "/imports/{id}/notes", area: open, answer: "ImportNote[]", flow: "TestJiraImportContract", noSuccess: true},
	{method: "POST", path: "/imports/{id}/start", area: open, answer: "ImportRun", flow: "TestJiraImportLifecycleContract"},
	{method: "POST", path: "/imports/{id}/stop", area: open, answer: "ImportRun", flow: "TestJiraImportLifecycleContract"},
	{method: "POST", path: "/imports/{id}/resume", area: open, answer: "ImportRun", flow: "TestJiraImportLifecycleContract"},
	{method: "DELETE", path: "/imports/{id}", area: open, flow: "TestJiraImportLifecycleContract"},
	{method: "GET", path: "/imports/{id}/report", area: open, answer: "JiraImportReport", flow: "TestJiraImportLifecycleContract"},
	{method: "GET", path: "/calendar/{token}.ics", area: open, answer: file, flow: "TestCalendarFeed"},
	{method: "GET", path: "/public/projects/{id}", area: open, answer: "PublicProject", flow: "TestPublicProject"},
	{method: "GET", path: "/public/projects/{id}/issues", area: open, answer: "{items: PublicIssue[], total: int}", flow: "TestPublicProject"},
	{method: "GET", path: "/public/projects/{id}/issues/{issue}", area: open, answer: "PublicIssue & {description}", flow: "TestPublicProject"},
	{method: "GET", path: "/public/projects/{id}/releases", area: open, answer: "{project: PublicReleaseProject, items: PublicRelease[], total: int}", flow: "TestPublicReleaseNotes"},
	{method: "GET", path: "/public/projects/{id}/releases/{release}", area: open, answer: "PublicRelease & {project: PublicReleaseProject}", flow: "TestPublicReleaseNotes"},
	{method: "GET", path: "/public/projects/{id}/releases/{release}/markdown", area: open, answer: file, flow: "TestPublicReleaseNotes"},
	{method: "GET", path: "/public/spaces/{id}/pages", area: open, answer: "{space: PublicSpace, items: PublicPageNode[]}", flow: "TestPublicWiki"},
	{method: "GET", path: "/public/spaces/{id}/pages/{page}", area: open, answer: "PublicPage", flow: "TestPublicWiki"},
	{method: "GET", path: "/public/spaces/{id}/pages/{page}/markdown", area: open, answer: file, flow: "TestPublicWiki"},
	{method: "GET", path: "/public/spaces/{id}/files/{file}", area: open, answer: file, flow: "TestPublicWiki"},
	{method: "GET", path: "/public/html-pages/{id}/{page}", area: open, answer: file, flow: "TestPublicWiki"},

	// Administration
	{method: "GET", path: "/admin/overview", area: administration, answer: "{users: int, agents: int, workspaces: int, projects: int, issues: int, pages: int, files_bytes}"},
	{method: "GET", path: "/admin/users", area: administration, answer: "AdminUser[]"},
	{method: "PATCH", path: "/admin/users/{id}", area: administration, answer: "AdminUser"},
	{method: "POST", path: "/admin/users", area: administration, answer: "{user: AdminUser, url}"},
	{method: "DELETE", path: "/admin/users/{id}", area: administration},
	{method: "GET", path: "/admin/users/{id}/sessions", area: administration, answer: "Session[]"},
	{method: "DELETE", path: "/admin/users/{id}/sessions", area: administration},
	{method: "DELETE", path: "/admin/users/{id}/sessions/{session_id}", area: administration},
	{method: "GET", path: "/admin/users/{id}/api-keys", area: administration, answer: "ApiKey[]"},
	{method: "DELETE", path: "/admin/users/{id}/api-keys/{key_id}", area: administration},
	{method: "POST", path: "/admin/users/{id}/reset-password", area: administration, answer: "{url}"},
	{method: "GET", path: "/admin/workspaces", area: administration, answer: "{id, name, slug, members: int, projects: int, owners: Person[], created_at}[]"},
	{method: "GET", path: "/admin/workspaces/{id}", area: administration, answer: "{id, name, slug, members: Member[], projects: {id, key, name}[]}"},
	{method: "DELETE", path: "/admin/workspaces/{id}", area: administration},
	{method: "PUT", path: "/admin/workspaces/{id}/members/{user_id}", area: administration, answer: "Member"},
	{method: "DELETE", path: "/admin/workspaces/{id}/members/{user_id}", area: administration},
	{method: "GET", path: "/admin/audit", area: administration, answer: "{id, actor_id, actor_name, action, target_type, target_id, target_name: string, details, ip, created_at}[]"},
	{method: "GET", path: "/admin/system", area: administration, answer: "System"},
	{method: "GET", path: "/admin/settings", area: administration, answer: settings},
	{method: "PATCH", path: "/admin/settings", area: administration, answer: settings},
	{method: "GET", path: "/admin/settings/providers", area: administration, answer: "AuthProvider[]"},
	{method: "PUT", path: "/admin/settings/providers/{provider}", area: administration, answer: "AuthProvider"},
	{method: "DELETE", path: "/admin/settings/providers/{provider}", area: administration},
	{method: "POST", path: "/admin/autoupdate/allow", area: administration, answer: "AutoUpdateStatus", flow: "TestAutoupdateEndpoints"},
	{method: "POST", path: "/admin/autoupdate/install-now", area: administration, answer: "AutoUpdateStatus", flow: "TestAutoupdateEndpoints", noSuccess: true},
	{method: "POST", path: "/admin/test-email", area: administration, flow: "TestForgottenPassword"},
	{method: "GET", path: "/admin/webhooks", area: administration, answer: "Webhook[]"},
	{method: "POST", path: "/admin/webhooks", area: administration, answer: "Webhook & {secret}"},
	{method: "PATCH", path: "/admin/webhooks/{id}", area: administration, answer: "Webhook"},
	{method: "DELETE", path: "/admin/webhooks/{id}", area: administration},
	{method: "POST", path: "/admin/webhooks/{id}/rotate-secret", area: administration, answer: "{secret}"},
	{method: "POST", path: "/admin/webhooks/{id}/test", area: administration, answer: "Delivery"},
	{method: "GET", path: "/admin/webhooks/{id}/deliveries", area: administration, answer: "Delivery[]"},
	{method: "POST", path: "/admin/deliveries/{id}/retry", area: administration, answer: "Delivery"},

	// Runners, jobs, team, talks, proposals, planned work
	{method: "POST", path: "/runners/code", area: open, answer: "{code: id, command: id, expires_at: time}", flow: "TestRunnersAndBrain"},
	{method: "GET", path: "/runners", area: open, answer: "Runner[]", flow: "TestRunnersAndBrain"},
	{method: "PATCH", path: "/runners/{id}", area: open, answer: "Runner", flow: "TestRunnersAndBrain"},
	{method: "POST", path: "/runners/{id}/clean", area: open, answer: "Runner", flow: "TestRunnersAndBrain"},
	{method: "POST", path: "/runners/{id}/check", area: open, answer: "Runner", flow: "TestRunnerProgramCheckFlow"},
	{method: "DELETE", path: "/runners/{id}", area: open, flow: "TestRunnersAndBrain"},
	{method: "GET", path: "/runners/{id}/worktrees/actions", area: open, answer: "RunnerWorktreeAction[]", flow: "TestRunnersAndBrain"},
	{method: "POST", path: "/runners/{id}/worktrees/{key}/discard", area: open, answer: "RunnerWorktreeAction", flow: "TestRunnersAndBrain"},
	{method: "POST", path: "/runners/{id}/worktrees/{key}/push", area: open, answer: "RunnerWorktreeAction", flow: "TestRunnersAndBrain"},
	{method: "GET", path: "/runners/{id}/builds", area: open, answer: "AgentBuild[]", flow: "TestRunnersAndBrain"},
	{method: "GET", path: "/projects/{id}/builds", area: open, answer: "AgentBuild[]", flow: "TestRunnersAndBrain"},
	{method: "PUT", path: "/projects/{id}/builds/order", area: open, answer: "string[]", flow: "TestRunnersAndBrain"},
	{method: "GET", path: "/projects/{id}/env", area: open, answer: "ProjectEnvVar[]", flow: "TestRunnersAndBrain"},
	{method: "PUT", path: "/projects/{id}/env/{name}", area: open, answer: "ProjectEnvVar", flow: "TestRunnersAndBrain"},
	{method: "DELETE", path: "/projects/{id}/env/{name}", area: open, flow: "TestRunnersAndBrain"},
	{method: "GET", path: "/projects/{id}/leak-allows", area: open, answer: "ProjectLeakAllow[]", flow: "TestRunnersAndBrain"},
	{method: "POST", path: "/projects/{id}/leak-allows", area: open, answer: "ProjectLeakAllow", flow: "TestRunnersAndBrain"},
	{method: "DELETE", path: "/projects/{id}/leak-allows/{allowId}", area: open, flow: "TestRunnersAndBrain"},
	{method: "GET", path: "/agents/{id}/setup", area: open, answer: "AgentSetup|null", flow: "TestRunnersAndBrain"},
	{method: "PUT", path: "/agents/{id}/setup", area: open, answer: "AgentSetup", flow: "TestRunnersAndBrain"},
	{method: "GET", path: "/agents/{id}/jobs", area: open, answer: "JobsPage", flow: "TestRunnersAndBrain"},
	{method: "GET", path: "/projects/{id}/jobs", area: open, answer: "JobsPage", flow: "TestRunnersAndBrain"},
	{method: "GET", path: "/issues/{issue}/jobs", area: open, answer: "AgentJob[]", flow: "TestRunnersAndBrain"},
	{method: "GET", path: "/jobs/{id}", area: open, answer: "AgentJob", flow: "TestRunnersAndBrain"},
	{method: "GET", path: "/jobs/{id}/summary", area: open, answer: "JobSummary", flow: "TestRunnersAndBrain"},
	{method: "GET", path: "/jobs/{id}/steps", area: open, answer: "JobStep[]", flow: "TestRunnersAndBrain"},
	{method: "POST", path: "/jobs/{id}/message", area: open, answer: "AgentJob", flow: "TestRunnersAndBrain"},
	{method: "POST", path: "/jobs/{id}/stop", area: open, answer: "AgentJob", flow: "TestRunnersAndBrain"},
	{method: "POST", path: "/jobs/{id}/retry", area: open, answer: "AgentJob", flow: "TestRunnersAndBrain"},
	{method: "GET", path: "/projects/{id}/teams", area: open, answer: "ProjectTeamSummary[]", flow: "TestRunnersAndBrain"},
	{method: "GET", path: "/projects/{id}/team", area: open, answer: "TeamNode[]", flow: "TestRunnersAndBrain"},
	{method: "GET", path: "/projects/{id}/team/status", area: open, answer: "TeamStatusResult", flow: "TestRunnersAndBrain"},
	{method: "POST", path: "/projects/{id}/team", area: open, answer: "TeamNode", flow: "TestRunnersAndBrain"},
	{method: "POST", path: "/projects/{id}/team/agents", area: open, answer: file, flow: "TestTeamAgentsFlow"},
	{method: "PATCH", path: "/projects/{id}/team/{node_id}", area: open, answer: "TeamNode", flow: "TestRunnersAndBrain"},
	{method: "DELETE", path: "/projects/{id}/team/{node_id}", area: open, flow: "TestRunnersAndBrain"},
	{method: "GET", path: "/projects/{id}/talks", area: open, answer: "ProjectTalk[]", flow: "TestRunnersAndBrain"},
	{method: "GET", path: "/projects/{id}/talks/{agent_id}", area: open, answer: "ProjectTalk", flow: "TestRunnersAndBrain"},
	{method: "GET", path: "/projects/{id}/talks/{agent_id}/jobs", area: open, answer: "AgentJob[]", flow: "TestRunnersAndBrain"},
	{method: "GET", path: "/projects/{id}/talks/{agent_id}/messages", area: open, answer: "TalkMessage[]", flow: "TestRunnersAndBrain"},
	{method: "POST", path: "/projects/{id}/talks/{agent_id}/messages", area: open, answer: "AgentJob", flow: "TestRunnersAndBrain"},
	{method: "POST", path: "/projects/{id}/talks/{agent_id}/read", area: open, flow: "TestRunnersAndBrain"},
	{method: "GET", path: "/projects/{id}/proposals", area: open, answer: "AgentProposal[]", flow: "TestRunnersAndBrain"},
	{method: "POST", path: "/projects/{id}/proposals/{proposal_id}/accept", area: open, answer: "AcceptedProposal", flow: "TestRunnersAndBrain"},
	{method: "POST", path: "/projects/{id}/proposals/{proposal_id}/refuse", area: open, answer: "AgentProposal", flow: "TestRunnersAndBrain"},
	{method: "GET", path: "/projects/{id}/planned-work", area: open, answer: "PlannedWork[]", flow: "TestRunnersAndBrain"},
	{method: "POST", path: "/projects/{id}/planned-work", area: open, answer: "PlannedWork", flow: "TestRunnersAndBrain"},
	{method: "PATCH", path: "/projects/{id}/planned-work/{work_id}", area: open, answer: "PlannedWork", flow: "TestRunnersAndBrain"},
	{method: "DELETE", path: "/projects/{id}/planned-work/{work_id}", area: open, flow: "TestRunnersAndBrain"},

	// Automations
	{method: "GET", path: "/projects/{id}/automations", area: open, answer: "Automation[]", flow: "TestAutomations"},
	{method: "POST", path: "/projects/{id}/automations", area: open, answer: "Automation", flow: "TestAutomations"},
	{method: "GET", path: "/projects/{id}/automations/{automation_id}", area: open, answer: "Automation", flow: "TestAutomations"},
	{method: "PATCH", path: "/projects/{id}/automations/{automation_id}", area: open, answer: "Automation", flow: "TestAutomations"},
	{method: "DELETE", path: "/projects/{id}/automations/{automation_id}", area: open, flow: "TestAutomations"},
	{method: "GET", path: "/projects/{id}/automations/{automation_id}/runs", area: open, answer: "AutomationRun[]", flow: "TestAutomations"},
	{method: "POST", path: "/projects/{id}/automations/try", area: open, answer: "AutomationTrial", flow: "TestAutomations"},

	// Documentation MCP servers
	{method: "GET", path: "/me/mcp-servers", area: open, answer: "AgentMCPServer[]", flow: "TestRunnersAndBrain"},
	{method: "POST", path: "/me/mcp-servers", area: open, answer: "AgentMCPServer", flow: "TestRunnersAndBrain"},
	{method: "PATCH", path: "/me/mcp-servers/{id}", area: open, answer: "AgentMCPServer", flow: "TestRunnersAndBrain"},
	{method: "DELETE", path: "/me/mcp-servers/{id}", area: open, flow: "TestRunnersAndBrain"},

	{method: "POST", path: "/wake/poll", area: open, answer: "{items: value, count: int, questions: int, plans: int, news: int, replaced?: boolean}", flow: "TestQuestionBetweenTwoPrograms"},
	{method: "POST", path: "/wake/wrote", area: open, flow: "TestQuestionBetweenTwoPrograms"},

	// Runner protocol
	{method: "POST", path: "/runner/pair", area: open, answer: "{token: id, runner: Runner}", flow: "TestRunnersAndBrain"},
	{method: "POST", path: "/runner/poll", area: open, answer: "{jobs: value, inputs: value, stop: value, max_jobs: int, paused: boolean, build_places?: int, build_order?: value, worktree_actions?: value, check_programs?: boolean, check_request_id?: id, finishing?: boolean, disk: value}", flow: "TestRunnersAndBrain"},
	{method: "POST", path: "/runner/builds", area: open, answer: "{}", flow: "TestRunnersAndBrain"},
	{method: "POST", path: "/runner/jobs/{id}/inputs", area: open, answer: "{}", flow: "TestRunnersAndBrain"},
	{method: "POST", path: "/runner/jobs/{id}/session", area: open, answer: "{}", flow: "TestRunnersAndBrain"},
	{method: "POST", path: "/runner/jobs/{id}/steps", area: open, answer: "{}", flow: "TestRunnersAndBrain"},
	{method: "GET", path: "/runner/jobs/{id}/open-question", area: open, answer: "{open: boolean}", flow: "TestRunnersAndBrain"},
	{method: "POST", path: "/runner/jobs/{id}/paths", area: open, answer: "{}", flow: "TestRunnersAndBrain"},
	{method: "POST", path: "/runner/git-actions/{id}/git", area: open, answer: "{token: id, expires_at: time, push_path?: string}", flow: "TestRunnersAndBrain", noSuccess: true},
	{method: "POST", path: "/runner/git-actions/{id}/result", area: open, answer: "{}", flow: "TestRunnersAndBrain", noSuccess: true},
	{method: "POST", path: "/runner/jobs/{id}/end", area: open, answer: "{}", flow: "TestRunnersAndBrain"},
	{method: "POST", path: "/runner/jobs/{id}/git", area: open, answer: "{token: id, expires_at: time, push_path?: string}", flow: "TestRunnersAndBrain", noSuccess: true},
	{method: "POST", path: "/runner/jobs/{id}/artifacts", area: open, answer: "{repo: string, tag?: string, commit_sha?: string, artifacts: value, unfinished_runs?: value, truncated_runs?: boolean, message?: string}", flow: "TestRunnersAndBrain", noSuccess: true},
	{method: "POST", path: "/runner/jobs/{id}/artifacts/download", area: open, answer: "{}", flow: "TestRunnersAndBrain", noSuccess: true},
	{method: "POST", path: "/runner/jobs/{id}/ci", area: open, answer: "{repo: string, pull_request?: value, commit_sha?: string, runs: value, runs_total: int, runs_truncated?: boolean, logs_truncated?: boolean, message?: string, notice: string}", flow: "TestRunnersAndBrain", noSuccess: true},
	{method: "POST", path: "/runner/jobs/{id}/pull-request", area: open, answer: "{number: int, url: id}", flow: "TestRunnersAndBrain", noSuccess: true},
	{method: "POST", path: "/runner/jobs/{id}/screenshot", area: open, answer: "{}", flow: "TestRunnersAndBrain"},
	{method: "POST", path: "/runner/worktrees/{id}/git", area: open, answer: "{token: id, expires_at: time, push_path?: string, repo?: string}", flow: "TestRunnersAndBrain", noSuccess: true},
	{method: "GET", path: "/runner/jobs/{id}/push/{attempt}/repo.git/info/refs", area: open, answer: file, flow: "TestRunnersAndBrain", noSuccess: true},
	{method: "GET", path: "/runner/git-actions/{id}/push/repo.git/info/refs", area: open, answer: file, flow: "TestRunnersAndBrain", noSuccess: true},
	{method: "GET", path: "/runner/worktrees/{id}/push/{repo}/repo.git/info/refs", area: open, answer: file, flow: "TestRunnersAndBrain", noSuccess: true},
	{method: "POST", path: "/runner/jobs/{id}/push/{attempt}/repo.git/git-receive-pack", area: open, answer: file, flow: "TestRunnersAndBrain", noSuccess: true},
	{method: "POST", path: "/runner/git-actions/{id}/push/repo.git/git-receive-pack", area: open, answer: file, flow: "TestRunnersAndBrain", noSuccess: true},
	{method: "POST", path: "/runner/worktrees/{id}/push/{repo}/repo.git/git-receive-pack", area: open, answer: file, flow: "TestRunnersAndBrain", noSuccess: true},
	{method: "POST", path: "/runner/worktrees/{id}/result", area: open, answer: "{}", flow: "TestRunnersAndBrain"},

	// Agent brain and wiki skills
	{method: "GET", path: "/agents/{id}/brain", area: open, answer: "BrainView", flow: "TestRunnersAndBrain"},
	{method: "GET", path: "/agents/{id}/brain/notes/{noteID}", area: open, answer: "BrainNoteDetail", flow: "TestRunnersAndBrain"},
	{method: "PUT", path: "/agents/{id}/brain/core", area: open, answer: "BrainCore", flow: "TestRunnersAndBrain"},
	{method: "POST", path: "/agents/{id}/brain/notes", area: open, answer: "BrainNoteDetail", flow: "TestRunnersAndBrain"},
	{method: "PATCH", path: "/agents/{id}/brain/notes/{noteID}", area: open, answer: "BrainNoteDetail", flow: "TestRunnersAndBrain"},
	{method: "DELETE", path: "/agents/{id}/brain/notes/{noteID}", area: open, flow: "TestRunnersAndBrain"},
	{method: "POST", path: "/agents/{id}/brain/pins", area: open, answer: "BrainPin", flow: "TestRunnersAndBrain"},
	{method: "DELETE", path: "/agents/{id}/brain/pins/{pinID}", area: open, flow: "TestRunnersAndBrain"},
	{method: "GET", path: "/agents/{id}/brain/changes", area: open, answer: "BrainChange[]", flow: "TestRunnersAndBrain"},
	{method: "GET", path: "/jobs/{id}/brain-changes", area: open, answer: "BrainChange[]", flow: "TestRunnersAndBrain"},
	{method: "POST", path: "/agents/{id}/brain/changes/{changeID}/undo", area: open, answer: "BrainChange", flow: "TestRunnersAndBrain"},
	{method: "POST", path: "/agents/{id}/brain/changes/{changeID}/accept", area: open, answer: "BrainChange", flow: "TestRunnersAndBrain"},
	{method: "POST", path: "/agents/{id}/brain/changes/{changeID}/reject", area: open, answer: "BrainChange", flow: "TestRunnersAndBrain"},
	{method: "PUT", path: "/pages/{id}/skill", area: open, answer: "SkillPage", flow: "TestRunnersAndBrain"},
	{method: "DELETE", path: "/pages/{id}/skill", area: open, flow: "TestRunnersAndBrain"},
	{method: "POST", path: "/pages/{id}/skill/approve", area: open, answer: "SkillPage", flow: "TestRunnersAndBrain"},
	{method: "GET", path: "/projects/{id}/skills", area: open, answer: "SkillPage[]", flow: "TestRunnersAndBrain"},

	// Automated reviews and error ingestion
	{method: "POST", path: "/issues/{issue}/review", area: open, answer: "IssueReview", flow: "TestRunnersAndBrain"},
	{method: "POST", path: "/issues/{issue}/accept", area: open, answer: "IssueDetail", flow: "TestRunnersAndBrain"},
	{method: "GET", path: "/projects/{id}/error-sources", area: open, answer: "ErrorSource[]", flow: "TestRunnersAndBrain"},
	{method: "POST", path: "/projects/{id}/error-sources", area: open, answer: "CreatedErrorSource", flow: "TestRunnersAndBrain"},
	{method: "PATCH", path: "/error-sources/{id}", area: open, answer: "ErrorSource", flow: "TestRunnersAndBrain"},
	{method: "DELETE", path: "/error-sources/{id}", area: open, flow: "TestRunnersAndBrain"},
	{method: "POST", path: "/errors", area: open, answer: "ErrorIngestResult", flow: "TestRunnersAndBrain"},
	{method: "POST", path: "/errors/{token}", area: open, answer: "ErrorIngestResult", flow: "TestRunnersAndBrain"},

	// MCP OAuth (outside /api/v1)
	{method: "GET", path: "/.well-known/oauth-protected-resource", area: open, answer: file, flow: "TestOAuthConnect", root: true},
	{method: "GET", path: "/.well-known/oauth-protected-resource/mcp", area: open, answer: file, flow: "TestOAuthConnect", root: true},
	{method: "GET", path: "/.well-known/oauth-authorization-server", area: open, answer: file, flow: "TestOAuthConnect", root: true},
	{method: "POST", path: "/oauth/register", area: open, answer: file, flow: "TestOAuthConnect", root: true},
	{method: "GET", path: "/oauth/authorize", area: open, answer: file, flow: "TestOAuthConnect", root: true},
	{method: "POST", path: "/oauth/token", area: open, answer: file, flow: "TestOAuthConnect", root: true},
	{method: "POST", path: "/oauth/revoke", area: open, answer: file, flow: "TestOAuthConnect", root: true},

	// Short links
	{method: "POST", path: "/short-links", area: project, level: read, answer: "ShortLink"},
	{method: "GET", path: "/s/{code}", area: open, answer: file, flow: "TestShortLink", root: true},

	// Reports
	{method: "POST", path: "/reports", area: account, answer: "UserReport", keys: true, flow: "TestReports"},
	{method: "GET", path: "/reports", area: account, answer: "UserReport[]", keys: true},
	{method: "POST", path: "/reports/{number}/answer", area: account, answer: "UserReport", keys: true, flow: "TestReports"},
	{method: "POST", path: "/issues/{issue}/report/question", area: project, level: write, answer: "Question", keys: true, flow: "TestReports"},
}

func findEndpoint(key string) *endpoint {
	for i := range endpoints {
		if endpoints[i].key() == key {
			return &endpoints[i]
		}
	}
	return nil
}

// answerOf is the shape of an endpoint for tests that call it themselves.
func answerOf(key string) string { return findEndpoint(key).answer }

var pathParam = regexp.MustCompile(`\{([a-z_]+)\}`)

// params lists the parameters of a path, in order.
func params(path string) []string {
	var out []string
	for _, m := range pathParam.FindAllStringSubmatch(path, -1) {
		out = append(out, m[1])
	}
	return out
}

// fill puts values into the parameters of a path, in order.
func fill(path string, values ...string) string {
	i := 0
	return pathParam.ReplaceAllStringFunc(path, func(string) string {
		i++
		if i > len(values) {
			return "missing-parameter"
		}
		return values[i-1]
	})
}

// matchesPath says whether a real path such as /issues/NOVA-12/move belongs to
// the pattern /issues/{issue}/move.
func matchesPath(pattern, path string) bool {
	path, _, _ = strings.Cut(path, "?")
	re := regexp.QuoteMeta(pattern)
	re = regexp.MustCompile(`\\\{[a-z_]+\\\}`).ReplaceAllString(re, `[^/]+`)
	return regexp.MustCompile("^" + re + "$").MatchString(path)
}

type compiledEndpoint struct {
	ep     endpoint
	re     *regexp.Regexp
	params int
}

var compiledEndpoints = sync.OnceValue(func() []compiledEndpoint {
	out := make([]compiledEndpoint, len(endpoints))
	paramRe := regexp.MustCompile(`\\\{[a-zA-Z_]+\\\}`)
	for i, e := range endpoints {
		re := paramRe.ReplaceAllString(regexp.QuoteMeta(e.path), `[^/]+`)
		out[i] = compiledEndpoint{
			ep:     e,
			re:     regexp.MustCompile("^" + re + "$"),
			params: len(params(e.path)),
		}
	}
	return out
})

var (
	flowMu       sync.Mutex
	flowOK       = map[string]map[string]bool{}
	flowSkipped  = map[string]map[string]bool{}
	flowWatching = map[string]bool{}
)

func topTestName(t *testing.T) string {
	name, _, _ := strings.Cut(t.Name(), "/")
	return name
}

func matchEndpointKey(method, path string, root bool) string {
	path, _, _ = strings.Cut(path, "?")
	bestKey, bestParams := "", 1<<30
	for _, ce := range compiledEndpoints() {
		if ce.ep.method != method || ce.ep.root != root || !ce.re.MatchString(path) {
			continue
		}
		if ce.params < bestParams {
			bestKey, bestParams = ce.ep.key(), ce.params
		}
	}
	return bestKey
}

func recordFlowCall(t *testing.T, method, path string, root bool, status int) {
	if status != http.StatusSwitchingProtocols && (status < 200 || status >= 400) {
		return
	}
	key := matchEndpointKey(method, path, root)
	if key == "" {
		return
	}
	top := topTestName(t)
	flowMu.Lock()
	if flowOK[top] == nil {
		flowOK[top] = map[string]bool{}
	}
	flowOK[top][key] = true
	flowMu.Unlock()
}

func skipFlowCall(t *testing.T, key string) {
	top := topTestName(t)
	flowMu.Lock()
	if flowSkipped[top] == nil {
		flowSkipped[top] = map[string]bool{}
	}
	flowSkipped[top][key] = true
	flowMu.Unlock()
}

func watchFlowCalls(t *testing.T) {
	if strings.Contains(t.Name(), "/") {
		return
	}
	name := t.Name()
	flowMu.Lock()
	if flowWatching[name] {
		flowMu.Unlock()
		return
	}
	flowWatching[name] = true
	flowMu.Unlock()

	var missing []string
	for _, e := range endpoints {
		if e.flow == name && !e.noSuccess {
			missing = append(missing, e.key())
		}
	}
	if len(missing) == 0 {
		return
	}
	t.Cleanup(func() {
		if t.Failed() {
			return
		}
		flowMu.Lock()
		ok := flowOK[name]
		skipped := flowSkipped[name]
		flowMu.Unlock()
		for _, key := range missing {
			if !ok[key] && !skipped[key] {
				t.Errorf("flow %s did not call %s with a success answer", name, key)
			}
		}
	})
}
