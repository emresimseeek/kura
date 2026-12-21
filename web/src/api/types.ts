// Every type in docs/api.md. File and Event are called StoredFile and HistoryEvent here,
// because the browser already has globals with those names.

export type UserKind = "human" | "agent";

export interface User {
  id: string;
  kind: UserKind;
  owner_id: string | null;
  email: string | null;
  name: string;
  avatar_file_id: string | null;
  locale: string;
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
}

export interface Instance {
  needs_setup: boolean;
  registration: Registration;
  providers: Provider[];
  email: boolean;
  version: string;
}

export type Registration = "closed" | "open";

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

export interface NotificationSettings {
  email: boolean;
  kinds: string[];
  due_reminder_minutes: number;
}

export interface CalendarFeed {
  active: boolean;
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
  joined_at: number;
}

export interface Invitation {
  id: string;
  email: string;
  role: WorkspaceRole;
  invited_by: string | null;
  expires_at: number;
  created_at: number;
}

export interface NewInvitation extends Invitation {
  url: string;
}

export interface InvitationPreview {
  workspace_name: string;
  email: string;
  role: WorkspaceRole;
  has_account: boolean;
}

export type Color =
  "gray" | "red" | "orange" | "amber" | "green" | "teal" | "blue" | "indigo" | "purple" | "pink";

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
}

export interface ProjectMember {
  user_id: string;
  role: ProjectRole;
}

export interface ProjectDetail extends Project {
  statuses: Status[];
  types: IssueType[];
  transitions: Transition[];
  fields: CustomField[];
  members: ProjectMember[];
  space_id: string;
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
  "text" | "number" | "date" | "checkbox" | "select" | "multi_select" | "user" | "url";

export type FieldValue = string | number | boolean | string[] | null;

export interface CustomField {
  id: string;
  project_id: string;
  name: string;
  type: CustomFieldType;
  options: string[];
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
  comment_count: number;
  blocked: boolean;
  child_count: number;
  child_done_count: number;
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
  fields: Record<string, FieldValue>;
  release_ids: string[];
  links: IssueLink[];
  children: Issue[];
  parent: Issue | null;
  pages: IssuePage[];
  files: StoredFile[];
  watching: boolean;
  seconds_spent: number;
}

/** Fields that are left out stay unchanged. "" clears a text, date or reference, and 0 the estimate. */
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
  recurrence?: string;
  label_ids?: string[];
  fields?: Record<string, FieldValue>;
  release_ids?: string[];
  archived?: boolean;
  revision?: number;
  page_id?: string;
}

export interface IssueMove {
  status_id?: string;
  after_id: string;
  sprint_id?: string;
}

export type IssueSort = "rank" | "created" | "updated" | "due" | "priority";

/** Query of GET /workspaces/{id}/issues. Lists are sent comma separated. */
export interface IssueQuery {
  project_id?: string;
  q?: string;
  status_id?: string[];
  category?: StatusCategory[];
  type_id?: string[];
  priority?: Priority[];
  /** User IDs, "none" or "me". */
  assignee_id?: string[];
  label_id?: string[];
  /** Sprint IDs, "none" or "active". */
  sprint_id?: string[];
  parent_id?: string;
  release_id?: string[];
  due_from?: string;
  due_to?: string;
  updated_since?: number;
  archived?: boolean;
  deleted?: boolean;
  sort?: IssueSort;
  limit?: number;
  offset?: number;
}

export interface IssueList {
  items: Issue[];
  total: number;
}

export type BulkIssues = { ids: string[] } & (
  | { change: IssueInput }
  | { action: "delete" | "archive" }
);

export interface BulkResult {
  changed: number;
  failed: { id: string; detail: string }[];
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
  ended_at: number | null;
  seconds: number;
}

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
  unit: string;
  total: number;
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
  query: Record<string, unknown>;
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
  updated_at: number;
}

export interface Page extends PageNode {
  body: string;
  revision: number;
  created_by: string | null;
  updated_by: string | null;
  created_at: number;
  deleted_at: number | null;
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
  parent_id: string;
  after_id: string;
  space_id?: string;
}

export interface Revision {
  page_id: string;
  revision: number;
  title: string;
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
  created: number;
  failed: { id?: string; detail: string }[];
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

export interface AdminWorkspace {
  id: string;
  name: string;
  slug: string;
  members: number;
  projects: number;
  created_at: number;
}

export interface AuditEntry {
  id: string;
  actor_id: string | null;
  actor_name: string;
  action: string;
  target_type: string;
  target_id: string;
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
  storage: { ok: boolean; files_bytes: number; free_bytes: number; last_backup_at: number | null };
  jobs: { waiting: number; failed: number };
  webhooks: { waiting: number; failed: number };
  email: { configured: boolean };
  sign_in: { password: boolean; google: boolean; github: boolean; registration: Registration };
}

export interface AdminSettings {
  registration: Registration;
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

export interface NewWebhook extends Webhook {
  secret: string;
}

export interface Delivery {
  id: string;
  webhook_id: string;
  event_id: string | null;
  state: "pending" | "delivered" | "failed";
  attempts: number;
  status_code: number | null;
  last_error: string | null;
  created_at: number;
  delivered_at: number | null;
}
