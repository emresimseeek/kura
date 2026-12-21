// Every type in docs/api.md. File and Event are called StoredFile and HistoryEvent here,
// because the browser already has globals with those names.

// Errors

/** Every code the server sends, and three that client.ts adds: network, bad_response, unknown. */
export type ErrorCode =
  | "oauth_expired"
  | "unauthenticated"
  | "two_factor_required"
  | "bad_credentials"
  | "bad_code"
  | "bad_key"
  | "forbidden"
  | "session_required"
  | "bad_origin"
  | "bad_password"
  | "registration_closed"
  | "email_unverified"
  | "wrong_email"
  | "not_linked"
  | "disabled"
  | "not_found"
  | "stale"
  | "exists"
  | "ambiguous"
  | "archived"
  | "deleted"
  | "not_deleted"
  | "parent_deleted"
  | "in_use"
  | "needed"
  | "transition"
  | "wrong_state"
  | "last_owner"
  | "last_admin"
  | "last_sign_in"
  | "already_on"
  | "already_linked"
  | "already_set_up"
  | "no_email"
  | "mail_failed"
  | "expired"
  | "too_large"
  | "invalid"
  | "rate_limited"
  | "internal"
  | "oauth_failed"
  | "network"
  | "bad_response"
  | "unknown";

// People and accounts

export type UserKind = "human" | "agent";

/** Anyone who appears in a workspace, former members and agents included. */
export interface Person {
  id: string;
  kind: UserKind;
  name: string;
  avatar_file_id: string | null;
}

export interface User {
  id: string;
  kind: UserKind;
  /** The person an agent belongs to. */
  owner_id: string | null;
  /** null for viewers and limited members, except on their own account. */
  email: string | null;
  name: string;
  avatar_file_id: string | null;
  locale: string;
  /** An IANA name such as "Europe/Istanbul". Due dates end with the day in this zone. */
  time_zone: string;
  is_admin: boolean;
  disabled_at: number | null;
  created_at: number;
  updated_at: number;
}

export type Provider = "google" | "github";

export interface Account extends User {
  has_password: boolean;
  two_factor: boolean;
  providers: Provider[];
  email_verified: boolean;
  /** A new address that is used once its link was opened. */
  pending_email: string | null;
}

export interface Instance {
  needs_setup: boolean;
  /** Shown in the page title. */
  name: string;
  registration: Registration;
  workspace_creation: WorkspaceCreation;
  providers: Provider[];
  /** The server can send email. */
  email: boolean;
  max_upload_bytes: number;
  version: string;
}

export type Registration = "closed" | "open";
export type WorkspaceCreation = "everyone" | "admins";

export interface Session {
  id: string;
  ip: string;
  user_agent: string;
  last_seen_at: number;
  expires_at: number;
  created_at: number;
  current: boolean;
}

export type ApiKeyScope = "read" | "write" | "delete";

export interface ApiKey {
  id: string;
  user_id: string;
  name: string;
  prefix: string;
  scopes: ApiKeyScope[];
  /** Limited to project_ids. When that is empty, its projects are gone and the key sees nothing. */
  limited: boolean;
  project_ids: string[];
  last_used_at: number | null;
  expires_at: number | null;
  created_at: number;
}

export interface NewApiKey extends ApiKey {
  token: string;
}

export interface TwoFactorSetup {
  secret: string;
  uri: string;
}

export interface RecoveryCodes {
  recovery_codes: string[];
}

export type NotificationKind = "assigned" | "mentioned" | "commented" | "status" | "due";

export interface NotificationSettings {
  email: boolean;
  /** A kind that is not listed does not reach the inbox either. */
  kinds: NotificationKind[];
  due_reminder_minutes: number;
  workspaces: NotificationRule[];
}

/** Replaces the personal settings for one workspace. */
export interface NotificationRule {
  workspace_id: string;
  enabled: boolean;
  email: boolean;
  /** null means all projects. */
  project_ids: string[] | null;
}

export interface CalendarFeed {
  active: boolean;
  /** null means the issues assigned to the person in all projects. */
  project_id: string | null;
  /** Only in the answer that creates the feed. */
  url?: string;
}

// Workspaces

export type WorkspaceRole = "owner" | "admin" | "member" | "viewer";

export interface Workspace {
  id: string;
  slug: string;
  name: string;
  description: string;
  role: WorkspaceRole;
  created_at: number;
  updated_at: number;
}

export interface Member {
  user: User;
  role: WorkspaceRole;
  /** Sees only project_ids. Filled in for people who manage the workspace. */
  limited: boolean;
  project_ids: string[];
  joined_at: number;
}

export type InvitationRole = Exclude<WorkspaceRole, "owner">;

export interface Invitation {
  id: string;
  email: string;
  role: InvitationRole;
  limited: boolean;
  project_ids: string[];
  invited_by: string | null;
  expires_at: number;
  created_at: number;
}

/** The answer to creating or renewing. The link is shown only this once. */
export interface NewInvitation extends Invitation {
  url: string;
}

export interface InvitationPreview {
  workspace_name: string;
  email: string;
  role: InvitationRole;
  has_account: boolean;
  invited_by_name: string;
  expires_at: number;
}

/** An open invitation to the caller's own verified address. */
export interface OwnInvitation {
  id: string;
  workspace_name: string;
  role: InvitationRole;
  invited_by_name: string;
  expires_at: number;
}

/** One line of the activity list of a workspace. */
export interface ActivityEntry {
  event: HistoryEvent;
  title: string;
  key?: string;
}

export type Color =
  | "gray"
  | "red"
  | "orange"
  | "amber"
  | "green"
  | "teal"
  | "blue"
  | "indigo"
  | "purple"
  | "pink";

export interface Label {
  id: string;
  workspace_id: string;
  name: string;
  color: Color;
}

// Projects

export type Visibility = "workspace" | "private" | "public";
export type ProjectRole = "lead" | "member" | "viewer";
export type ProjectAccess = "read" | "write" | "manage";

export interface Project {
  id: string;
  workspace_id: string;
  key: string;
  name: string;
  description: string;
  icon: string;
  visibility: Visibility;
  sprints_enabled: boolean;
  agent_approval: boolean;
  rank: string;
  archived_at: number | null;
  created_at: number;
  updated_at: number;
  access: ProjectAccess;
  issue_count: number;
  done_count: number;
  /** The earliest due date among open issues. */
  next_due_date: string | null;
  statuses: Status[];
  types: IssueType[];
}

export interface ProjectMember {
  user_id: string;
  role: ProjectRole;
}

export interface ProjectDetail extends Project {
  transitions: Transition[];
  fields: CustomField[];
  members: ProjectMember[];
  space_id: string;
}

export interface ProjectMoveResult {
  project: ProjectDetail;
  /** How many issues lost their assignee. */
  unassigned: number;
}

export type StatusCategory = "backlog" | "todo" | "in_progress" | "done";

export interface Status {
  id: string;
  project_id: string;
  name: string;
  slug: string;
  category: StatusCategory;
  color: string;
  icon: string;
  rank: string;
}

export type IssueTypeLevel = "epic" | "standard" | "subtask";

export interface IssueType {
  id: string;
  project_id: string;
  name: string;
  icon: string;
  level: IssueTypeLevel;
  rank: string;
}

export interface TransitionInput {
  /** null means from any status. */
  from_status_id: string | null;
  to_status_id: string;
  min_role: "member" | "admin";
}

export interface Transition extends TransitionInput {
  id: string;
}

export type CustomFieldType =
  | "text"
  | "number"
  | "date"
  | "checkbox"
  | "select"
  | "multi_select"
  | "user"
  | "url";

export type FieldValue = string | number | boolean | string[] | null;

export interface CustomField {
  id: string;
  project_id: string;
  name: string;
  type: CustomFieldType;
  options: string[];
  /** Options that stay on issues that have them but are not offered any more. */
  hidden_options: string[];
  default_value: FieldValue;
  required: boolean;
  rank: string;
}

// Issues

export type Priority = "none" | "low" | "medium" | "high" | "urgent";
export type AgentState = "needs_approval" | "queued" | "working" | "not_started";

export interface Issue {
  id: string;
  project_id: string;
  number: number;
  key: string;
  type_id: string;
  parent_id: string | null;
  status_id: string;
  sprint_id: string | null;
  title: string;
  priority: Priority;
  assignee_id: string | null;
  reporter_id: string | null;
  estimate: number | null;
  start_date: string | null;
  due_date: string | null;
  recurrence: string | null;
  agent_state: AgentState | null;
  rank: string;
  revision: number;
  resolved_at: number | null;
  archived_at: number | null;
  deleted_at: number | null;
  created_at: number;
  updated_at: number;
  label_ids: string[];
  /** Values by the ID of the custom field. */
  fields: Record<string, FieldValue>;
  comment_count: number;
  /** An open issue blocks this one. */
  blocked: boolean;
  child_count: number;
  child_done_count: number;
  /** Markdown checkboxes in the description. */
  checklist_total: number;
  checklist_done: number;
  /** The state of the pull request added last. */
  pull_request_state: PullRequestState | null;
}

export type PullRequestState = "open" | "draft" | "merged" | "closed";
export type IssueUrlKind = "link" | "pull_request";

/** A web address or pull request attached to an issue. */
export interface IssueUrl {
  id: string;
  issue_id: string;
  kind: IssueUrlKind;
  url: string;
  title: string;
  /** Only pull requests have a state. */
  state: PullRequestState | null;
  created_by: string | null;
  created_at: number;
}

export interface IssueUrlCreate {
  url: string;
  title?: string;
  kind?: IssueUrlKind;
  state?: PullRequestState;
}

export type PageIssueOrigin = "mention" | "manual" | "created_from";

export interface IssuePage {
  id: string;
  title: string;
  space_id: string;
  origin: PageIssueOrigin;
}

export interface IssueDetail extends Issue {
  description: string;
  urls: IssueUrl[];
  release_ids: string[];
  links: IssueLink[];
  children: Issue[];
  parent: Issue | null;
  pages: IssuePage[];
  files: StoredFile[];
  watching: boolean;
  seconds_spent: number;
}

/**
 * Fields that are left out stay unchanged. "" clears a text, date or reference, 0 the estimate,
 * and null the value of a custom field. Send revision along with title or description.
 */
export interface IssueInput {
  title?: string;
  description?: string;
  type_id?: string;
  status_id?: string;
  priority?: Priority;
  assignee_id?: string;
  parent_id?: string;
  sprint_id?: string;
  estimate?: number;
  start_date?: string;
  due_date?: string;
  /** "1d", "2w", "1m", "1y" or "1w:mon,thu". */
  recurrence?: string;
  /** Replaces the whole set. Not together with add_label_ids and remove_label_ids. */
  label_ids?: string[];
  add_label_ids?: string[];
  remove_label_ids?: string[];
  fields?: Record<string, FieldValue>;
  release_ids?: string[];
  archived?: boolean;
  revision?: number;
  /** Only for a new issue: the page it is made from. */
  page_id?: string;
}

export type IssueCreate = IssueInput & { title: string };

export interface IssueMove {
  status_id?: string;
  /** Left out, the place stays. "" is the front of the project. */
  after_id?: string;
  sprint_id?: string;
}

/** Without a status and type, those with the same name are used. */
export interface IssueTransfer {
  project_id: string;
  status_id?: string;
  type_id?: string;
}

export type IssueSort = "rank" | "created" | "updated" | "due" | "priority" | "title" | "number";
export type SortOrder = "asc" | "desc";

/** A "!" before the first value turns a list filter around: ["!urgent", "high"] is neither. */
export type Negatable<Value extends string> = Value | `!${Value}`;

/**
 * Query of GET /workspaces/{id}/issues. Values of one filter are alternatives, and all filters
 * must match. Lists are sent comma separated, see withQuery.
 */
export interface IssueQuery {
  project_id?: string;
  /** Words of the title and description, or a key. */
  q?: string;
  /** Up to 100 current or former keys. Finds archived issues too. */
  key?: string[];
  status_id?: string[];
  category?: Negatable<StatusCategory>[];
  type_id?: string[];
  priority?: Negatable<Priority>[];
  /** User IDs, "none" or "me". */
  assignee_id?: string[];
  label_id?: string[];
  /** Sprint IDs, "none" or "active". */
  sprint_id?: string[];
  /** Issue IDs or "none". */
  parent_id?: string[];
  release_id?: string[];
  /** Values of a custom field, under "field." and its ID. */
  [field: `field.${string}`]: string[] | undefined;
  due_from?: string;
  due_to?: string;
  updated_since?: number;
  archived?: boolean;
  deleted?: boolean;
  sort?: IssueSort;
  order?: SortOrder;
  limit?: number;
  offset?: number;
}

export interface IssueList {
  items: Issue[];
  total: number;
}

/** At most 500 IDs. */
export type BulkIssues = { ids: string[] } & (
  | { change: Omit<IssueInput, "title" | "description" | "revision" | "page_id"> }
  | { action: "delete" | "archive" }
);

export interface BulkResult {
  changed: number;
  failed: { id: string; code: ErrorCode; detail: string }[];
}

export type IssueLinkKind = "blocks" | "blocked_by" | "relates" | "duplicates" | "duplicated_by";

export interface IssueLink {
  id: string;
  kind: IssueLinkKind;
  issue: Issue;
}

export interface TimeEntry {
  id: string;
  issue_id: string;
  user_id: string | null;
  note: string;
  started_at: number;
  /** null while the timer runs. */
  ended_at: number | null;
  seconds: number;
}

/** The running timer of the signed-in person. */
export interface Timer extends TimeEntry {
  issue_key: string;
  issue_title: string;
}

export type TimeEntryInput =
  | { note?: string; started_at?: number; seconds?: number }
  | { note?: string; start: true };

// Comments, files, history

export interface Comment {
  id: string;
  issue_id: string | null;
  page_id: string | null;
  parent_id: string | null;
  author_id: string | null;
  body: string;
  resolved_at: number | null;
  edited_at: number | null;
  created_at: number;
}

export interface StoredFile {
  id: string;
  issue_id: string | null;
  page_id: string | null;
  uploaded_by: string | null;
  name: string;
  mime_type: string;
  size: number;
  created_at: number;
  url: string;
}

export interface HistoryEvent {
  id: string;
  workspace_id: string;
  project_id: string | null;
  issue_id: string | null;
  page_id: string | null;
  actor_id: string | null;
  via: "web" | "api" | "mcp" | "import" | "system";
  kind: string;
  field: string;
  old_value: string | null;
  new_value: string | null;
  created_at: number;
}

// Planning

export type SprintState = "planned" | "active" | "closed";

export interface Sprint {
  id: string;
  project_id: string;
  name: string;
  goal: string;
  state: SprintState;
  start_date: string | null;
  end_date: string | null;
  started_at: number | null;
  closed_at: number | null;
  rank: string;
  issue_count: number;
  done_count: number;
  points: number;
  done_points: number;
}

export type ReleaseState = "planned" | "released" | "archived";

export interface Release {
  id: string;
  project_id: string;
  name: string;
  notes: string;
  state: ReleaseState;
  release_date: string | null;
  released_at: number | null;
  issue_count: number;
  done_count: number;
}

export interface Burndown {
  unit: "points" | "issues";
  total: number;
  /** remaining is null for days to come. */
  days: { date: string; remaining: number | null; ideal: number }[];
}

export interface VelocityEntry {
  sprint_id: string;
  name: string;
  committed: number;
  completed: number;
}

export interface SavedFilter {
  id: string;
  workspace_id: string;
  project_id: string | null;
  owner_id: string;
  name: string;
  /** Names and text values of the issue query, and "view" and "group_by". */
  query: Record<string, string>;
  is_shared: boolean;
}

// Wiki

export interface Space {
  id: string;
  workspace_id: string;
  project_id: string | null;
  name: string;
}

export type PageState = "draft" | "published";

export interface PageNode {
  id: string;
  space_id: string;
  parent_id: string | null;
  title: string;
  icon: string;
  state: PageState;
  rank: string;
  archived_at: number | null;
  deleted_at: number | null;
  updated_at: number;
}

export interface Page extends PageNode {
  body: string;
  revision: number;
  created_by: string | null;
  updated_by: string | null;
  created_at: number;
  label_ids: string[];
  files: StoredFile[];
  watching: boolean;
  issues: (Issue & { origin: PageIssueOrigin })[];
  linked_from: PageNode[];
}

export interface PageCreate {
  title: string;
  parent_id?: string;
  body?: string;
  template_id?: string;
  icon?: string;
  state?: PageState;
}

/** Send revision along with title or body. */
export interface PageInput {
  title?: string;
  icon?: string;
  body?: string;
  state?: PageState;
  archived?: boolean;
  revision?: number;
  note?: string;
  label_ids?: string[];
}

export interface PageMove {
  /** Left out, the parent stays, or the top level in a new space. "" is the top level. */
  parent_id?: string;
  /** Left out, the page becomes the last one. "" is the front. */
  after_id?: string;
  space_id?: string;
}

export interface Revision {
  page_id: string;
  revision: number;
  title: string;
  /** Left out in the list of revisions. */
  body?: string;
  author_id: string | null;
  note: string;
  created_at: number;
}

export interface Template {
  id: string;
  workspace_id: string;
  project_id: string | null;
  name: string;
  icon: string;
  body: string;
}

// Search, inbox, live updates

export type SearchKind = "issue" | "page" | "comment";

export interface SearchResult {
  kind: SearchKind;
  id: string;
  title: string;
  key?: string;
  issue_id?: string;
  page_id?: string;
  project_id?: string;
  status_id?: string;
}

export interface Notification {
  id: string;
  event: HistoryEvent;
  /** null when the system caused it or the account is deleted. */
  actor: Person | null;
  title: string;
  key?: string;
  read_at: number | null;
  created_at: number;
}

export interface NotificationList {
  unread: number;
  items: Notification[];
}

export interface Trash {
  issues: Issue[];
  pages: PageNode[];
}

export interface LiveMessage {
  kind: string;
  workspace_id?: string;
  project_id?: string;
  issue_id?: string;
  page_id?: string;
  actor_id?: string;
}

export interface ImportResult {
  project_id: string;
  created: number;
  failed: { row?: number; id?: string; detail: string }[];
}

// Public projects, readable without a session

export interface PublicProject {
  id: string;
  key: string;
  name: string;
  description: string;
  icon: string;
  statuses: Status[];
  types: IssueType[];
  labels: Label[];
}

export interface PublicIssue {
  id: string;
  key: string;
  number: number;
  type_id: string;
  parent_id: string | null;
  status_id: string;
  title: string;
  priority: Priority;
  start_date: string | null;
  due_date: string | null;
  label_ids: string[];
  child_count: number;
  child_done_count: number;
  created_at: number;
  updated_at: number;
  resolved_at: number | null;
}

export interface PublicIssueDetail extends PublicIssue {
  description: string;
}

export interface PublicIssueList {
  items: PublicIssue[];
  total: number;
}

// Administration

export interface AdminOverview {
  users: number;
  agents: number;
  workspaces: number;
  projects: number;
  issues: number;
  pages: number;
  files_bytes: number;
}

export interface AdminUser extends User {
  last_seen_at: number | null;
  has_password: boolean;
  two_factor: boolean;
  providers: Provider[];
  email_verified: boolean;
}

/** The link lets the person choose a password. */
export interface NewAdminUser {
  user: AdminUser;
  url: string;
}

export interface AdminUserInput {
  name?: string;
  email?: string;
  is_admin?: boolean;
  disabled?: boolean;
  email_verified?: boolean;
  /** Can only be cleared. */
  avatar_file_id?: "";
}

export interface AdminWorkspace {
  id: string;
  name: string;
  slug: string;
  members: number;
  projects: number;
  owners: Person[];
  created_at: number;
}

export interface AdminWorkspaceDetail {
  id: string;
  name: string;
  slug: string;
  members: Member[];
  projects: { id: string; key: string; name: string }[];
}

export interface AuditEntry {
  id: string;
  actor_id: string | null;
  actor_name: string;
  action: string;
  target_type: string;
  target_id: string;
  target_name: string;
  details: unknown;
  ip: string;
  created_at: number;
}

export interface System {
  checked_at: number;
  version: string;
  go_version: string;
  uptime_seconds: number;
  memory_bytes: number;
  live_connections: number;
  database: {
    ok: boolean;
    engine: string;
    version: string;
    migrations: number;
    size_bytes: number;
    latency_ms: number;
  };
  storage: {
    ok: boolean;
    backend: "disk" | "s3";
    bucket: string;
    files_bytes: number;
    free_bytes: number;
    last_backup_at: number | null;
  };
  jobs: { waiting: number; failed: number };
  webhooks: { waiting: number; failed: number };
  email: { configured: boolean };
  sign_in: { password: boolean; google: boolean; github: boolean; registration: Registration };
}

export interface AdminSettings {
  name: string;
  registration: Registration;
  google: boolean;
  github: boolean;
  workspace_creation: WorkspaceCreation;
  require_email_verification: boolean;
}

export interface Webhook {
  id: string;
  workspace_id: string;
  project_id: string | null;
  agent_id: string | null;
  name: string;
  url: string;
  event_kinds: string[];
  enabled: boolean;
  created_at: number;
}

export interface WebhookInput {
  /** Only for a new webhook. */
  workspace_id?: string;
  project_id?: string;
  agent_id?: string;
  name?: string;
  url?: string;
  event_kinds?: "agent.assigned"[];
  enabled?: boolean;
}

export interface NewWebhook extends Webhook {
  secret: string;
}

export interface Delivery {
  id: string;
  webhook_id: string;
  /** null for a test. */
  event_id: string | null;
  state: "pending" | "delivered" | "failed";
  attempts: number;
  status_code: number | null;
  last_error: string;
  created_at: number;
  delivered_at: number | null;
}
