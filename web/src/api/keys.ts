import type {
  ApiKeyCallFilter,
  AutomationRunState,
  IssueQuery,
  NotificationQuery,
  ReportQuery,
  SearchKind,
} from "./types";

type SearchQuery = {
  q: string;
  project_id?: string;
  prefer_project_id?: string;
  kind?: SearchKind;
};
type AuditQuery = { action?: string; actor_id?: string; target_type?: string; target_id?: string };

/**
 * Every query key. The first part names the kind of thing, so live.ts can refetch whole groups:
 * invalidating a key also invalidates every longer key that starts with it.
 */
export const keys = {
  instance: ["instance"],
  invitation: (token: string) => ["invitation", token],

  account: ["account"],
  news: (locale: string) => ["news", locale],
  kuraReports: ["kura-reports"],
  sessions: ["account", "sessions"],
  ownInvitations: ["account", "invitations"],
  timer: ["account", "timer"],
  /** Of the signed-in person and all their agents. */
  apiKeys: ["account", "api-keys"],
  mcpServers: ["account", "mcp-servers"],
  apiKeyCalls: (id: string, only?: ApiKeyCallFilter) => ["account", "api-key-calls", id, { only }],
  notificationSettings: ["account", "notification-settings"],
  calendarFeed: ["account", "calendar-feed"],
  runners: ["account", "runners"],
  runnerWorktreeActions: (runnerId: string) => ["runner-worktree-actions", runnerId],
  runnerBuildsAll: ["runner-builds"],
  runnerBuilds: (runnerId: string) => ["runner-builds", runnerId],

  /** Isolated roots so runner setups, brains, talks and jobs stay out of browser persistence. */
  agentSetup: (agentId: string) => ["agent-setup", agentId],
  agentBrain: (agentId: string, projectId?: string) => ["agent-brain", agentId, projectId ?? ""],
  agentBrainNote: (agentId: string, noteId: string) => ["agent-brain", agentId, "note", noteId],
  agentBrainChanges: (
    agentId: string,
    query: { project_id?: string; job_id?: string; status?: string } = {},
  ) => ["agent-brain", agentId, "changes", query],
  projectTeams: (projectId: string) => ["teams", projectId],
  projectTeam: (projectId: string, of?: string) => ["team", projectId, of ?? ""],
  projectTalks: (projectId: string) => ["talks", projectId],
  projectTalk: (projectId: string, agentId: string) => ["talks", projectId, agentId],
  projectTalkJobs: (projectId: string, agentId: string) => ["talks", projectId, agentId, "jobs"],
  projectTalkMessages: (projectId: string, agentId: string) => [
    "talks",
    projectId,
    agentId,
    "messages",
  ],
  projectProposals: (projectId: string, state?: string) => ["proposals", projectId, state ?? "all"],
  projectBuilds: (projectId: string) => ["project-builds", projectId],
  projectEnv: (projectId: string) => ["project-env", projectId],
  projectLeakAllows: (projectId: string) => ["project-leak-allows", projectId],
  projectJobs: (projectId: string, state?: string) => ["project-jobs", projectId, state ?? "all"],
  agentJobs: (agentId: string, state?: string) => ["agent-jobs", agentId, state ?? "all"],
  projectErrorSources: (projectId: string) => ["project-error-sources", projectId],
  job: (jobId: string) => ["job", jobId],
  jobSteps: (jobId: string) => ["job", jobId, "steps"],
  jobSummary: (jobId: string) => ["job", jobId, "summary"],
  jobBrainChanges: (jobId: string) => ["job", jobId, "brain-changes"],

  /** Isolated roots so import data and dry-run emails stay out of browser persistence. */
  importConnections: (workspaceId: string) => ["import-connections", workspaceId],
  importConnection: (id: string) => ["import-connections", "item", id],
  importSourceProjects: (connectionId: string) => ["import-connections", "projects", connectionId],
  imports: (workspaceId: string) => ["imports", workspaceId],
  importRun: (id: string) => ["imports", "item", id],
  importReport: (id: string) => ["imports", "item", id, "report"],
  importNotes: (id: string, reason = "") => ["imports", "item", id, "notes", reason],

  notifications: ["notifications"],
  notificationList: (query: NotificationQuery = {}) => ["notifications", "list", query],
  unreadCount: ["notifications", "unread-count"],
  /** Those to come. One that has come is a notification, whose message loads these again too. */
  reminders: ["notifications", "reminders"],

  workspaces: ["workspaces"],
  workspace: (id: string) => ["workspace", id],
  members: (workspaceId: string) => ["workspace", workspaceId, "members"],
  agents: (workspaceId: string) => ["workspace", workspaceId, "agents"],
  connections: (workspaceId: string) => ["workspace", workspaceId, "connections"],
  people: (workspaceId: string) => ["workspace", workspaceId, "people"],
  /** Leave projectId out for the whole workspace. */
  activity: (workspaceId: string, projectId?: string, personId?: string) => [
    "workspace",
    workspaceId,
    "activity",
    { project_id: projectId, person_id: personId },
  ],
  /** Below the activity, so that every change makes it stale too. */
  reports: (workspaceId: string) => ["workspace", workspaceId, "activity", "report"],
  /** The period and not its first moment, which moves on. */
  report: (workspaceId: string, query: ReportQuery, period: string | number) => [
    "workspace",
    workspaceId,
    "activity",
    "report",
    { ...query, period },
  ],
  invitations: (workspaceId: string) => ["workspace", workspaceId, "invitations"],
  labels: (workspaceId: string) => ["workspace", workspaceId, "labels"],
  projects: (workspaceId: string) => ["workspace", workspaceId, "projects"],
  filters: (workspaceId: string) => ["workspace", workspaceId, "filters"],
  pinnedFilters: (workspaceId: string) => ["workspace", workspaceId, "filters", "pinned"],
  spaces: (workspaceId: string) => ["workspace", workspaceId, "spaces"],
  templates: (workspaceId: string) => ["workspace", workspaceId, "templates"],
  /** The standards of the workspace. Those that hold in a project are projectStandards. */
  standards: (workspaceId: string) => ["workspace", workspaceId, "standards"],
  incomplete: (workspaceId: string) => ["workspace", workspaceId, "standards", "incomplete"],
  home: (workspaceId: string) => ["workspace", workspaceId, "home"],
  needsYou: (workspaceId: string) => ["workspace", workspaceId, "needs-you"],
  conversations: (workspaceId: string) => ["workspace", workspaceId, "conversations"],
  conversationList: (
    workspaceId: string,
    query: { tab: string; project_id?: string; with?: string; from?: string; to?: string },
  ) => ["workspace", workspaceId, "conversations", "list", query],
  conversationCount: (workspaceId: string) => ["workspace", workspaceId, "conversations", "count"],
  conversationMessages: (id: string) => ["conversation-messages", id],
  gitAccounts: (workspaceId: string) => ["workspace", workspaceId, "git-accounts"],
  gitRepoChoices: (workspaceId: string, accountId: string) => [
    "workspace",
    workspaceId,
    "git-accounts",
    accountId,
    "repos",
  ],
  trash: (workspaceId: string) => ["workspace", workspaceId, "trash"],
  search: (workspaceId: string, query: SearchQuery) => ["workspace", workspaceId, "search", query],

  project: (id: string) => ["project", id],
  automations: (projectId: string) => ["project", projectId, "automations"],
  automation: (projectId: string, automationId: string) => [
    "project",
    projectId,
    "automations",
    automationId,
  ],
  automationRuns: (projectId: string, automationId: string, state?: AutomationRunState) => [
    "project",
    projectId,
    "automations",
    automationId,
    "runs",
    ...(state ? [state] : []),
  ],
  sprints: (projectId: string) => ["project", projectId, "sprints"],
  releases: (projectId: string) => ["project", projectId, "releases"],
  projectRepos: (projectId: string) => ["project", projectId, "repos"],
  projectRepoAddresses: (projectId: string) => ["project", projectId, "repo-addresses"],
  /** The code since the last release, or that of one release. */
  code: (projectId: string, releaseId?: string) => [
    "project",
    projectId,
    "code",
    releaseId ?? "next",
  ],
  /**
   * What strangers wrote and nobody let in yet. These have roots of their own, so that the browser
   * keeps none of it, see stored.ts.
   */
  githubBox: (projectId: string) => ["github-box", projectId],
  /** What GitHub has for an issue that is here. */
  githubText: (issueId: string) => ["github-text", issueId],
  issuesPreview: (projectRepoId: string, choice: object) => [
    "github-preview",
    projectRepoId,
    choice,
  ],
  releaseForm: (releaseId: string) => ["release-form", releaseId],
  issueTemplates: (projectId: string) => ["project", projectId, "issue-templates"],
  /** With a root of its own: it reads much history, so not every change loads it again. */
  flow: (projectId: string) => ["flow", projectId],
  /** The same for what agents used, of a project or a whole workspace. */
  usage: (of: "projects" | "workspaces", id: string) => ["usage", of, id],
  pullUsage: (projectId: string, since?: number, until?: number) => [
    "usage",
    "projects",
    projectId,
    "pulls",
    { since, until },
  ],
  projectStandards: (projectId: string) => ["project", projectId, "standards"],
  projectIncomplete: (projectId: string) => ["project", projectId, "standards", "incomplete"],
  similar: (projectId: string, title: string, except?: string) => [
    "project",
    projectId,
    "similar",
    { title, except },
  ],
  velocity: (projectId: string) => ["project", projectId, "velocity"],
  burndown: (sprintId: string) => ["sprint", sprintId, "burndown"],

  /** Every issue list of a workspace. */
  issues: (workspaceId: string) => ["issues", workspaceId],
  issueList: (workspaceId: string, query: IssueQuery) => ["issues", workspaceId, query],
  /** Issues found by the keys that a text mentions. */
  issueKeys: (workspaceId: string, issueKeys: readonly string[]) => [
    "issues",
    workspaceId,
    "keys",
    ...issueKeys,
  ],
  /** The links between the issues of a project. Every change of an issue can change them. */
  archivable: (projectId: string, days: number) => ["issues", "archivable", projectId, days],
  issueLinks: (workspaceId: string, projectId: string) => [
    "issues",
    workspaceId,
    "links",
    projectId,
  ],
  /** Takes the ID. Everything below an issue is cached under its ID too. */
  issue: (id: string) => ["issue", id],
  /** For an issue opened by its key. Two workspaces can have the same key. */
  issueByKey: (workspaceId: string, key: string) => ["issue", `${workspaceId}/${key}`],
  issueComments: (id: string) => ["issue", id, "comments"],
  issueHistory: (id: string) => ["issue", id, "history"],
  issueUrls: (id: string) => ["issue", id, "urls"],
  issueTime: (id: string) => ["issue", id, "time"],
  issueHandovers: (id: string) => ["issue", id, "handovers"],
  issueRuns: (id: string) => ["issue", id, "runs"],
  issueJobs: (id: string) => ["issue", id, "jobs"],

  pages: (spaceId: string) => ["pages", spaceId],
  archivedPages: (spaceId: string) => ["pages", spaceId, "archived"],
  page: (id: string) => ["page", id],
  pageComments: (id: string) => ["page", id, "comments"],
  pageHistory: (id: string) => ["page", id, "history"],
  pageRevisions: (id: string) => ["page", id, "revisions"],
  pageRevision: (id: string, revision: number) => ["page", id, "revisions", revision],

  publicProject: (id: string) => ["public", id],
  publicIssues: (id: string) => ["public", id, "issues"],
  publicIssue: (id: string, ref: string) => ["public", id, "issue", ref],
  /** A preview asks other routes than a visitor, so the two are kept apart. */
  publicPages: (spaceId: string, preview: boolean, mark = "") => [
    "public",
    "wiki",
    spaceId,
    preview,
    mark,
  ],
  publicPage: (spaceId: string, pageId: string, preview: boolean, mark = "") => [
    "public",
    "wiki",
    spaceId,
    preview,
    mark,
    pageId,
  ],
  publicReleases: (projectId: string, preview: boolean) => [
    "public",
    "releases",
    projectId,
    preview,
  ],
  publicRelease: (projectId: string, releaseId: string) => [
    "public",
    "releases",
    projectId,
    "one",
    releaseId,
  ],

  adminOverview: ["admin", "overview"],
  adminUsers: ["admin", "users"],
  adminUserList: (q: string) => ["admin", "users", { q }],
  adminUserSessions: (userId: string) => ["admin", "users", userId, "sessions"],
  adminUserKeys: (userId: string) => ["admin", "users", userId, "api-keys"],
  adminWorkspaces: ["admin", "workspaces"],
  adminWorkspace: (id: string) => ["admin", "workspaces", id],
  adminAudit: ["admin", "audit"],
  adminAuditList: (query: AuditQuery) => ["admin", "audit", query],
  adminSystem: ["admin", "system"],
  adminSettings: ["admin", "settings"],
  adminAuthProviders: ["admin", "settings", "providers"],
  adminWebhooks: ["admin", "webhooks"],
  adminDeliveries: (webhookId: string) => ["admin", "webhooks", webhookId, "deliveries"],
} as const;
