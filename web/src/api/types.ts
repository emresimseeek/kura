// Every type in docs/api.md. File and Event are called StoredFile and HistoryEvent here,
// because the browser already has globals with those names.

// Errors

/** Every code the server sends, and three that client.ts adds: network, bad_response, unknown. */
export type ErrorCode =
  | "oauth_expired"
  | "job_running"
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
  | "imported_work"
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
  | "duplicate_circle"
  | "held"
  | "none_ready"
  | "approval_needed"
  | "stopped"
  | "pinned"
  | "limit_reached"
  | "plan_needed"
  | "agent_paused"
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
  | "no_space"
  | "invalid"
  | "standard_unmet"
  | "done_unmet"
  | "rate_limited"
  | "too_many_codes"
  | "internal"
  | "oauth_failed"
  | "oauth_unreachable"
  | "git_sign_in"
  | "git_no_access"
  | "git_limited"
  | "git_missing"
  | "git_down"
  | "git_connected"
  | "git_expired"
  | "git_token"
  | "git_token_classic"
  | "git_no_repos"
  | "git_branch"
  | "git_releases_taken"
  | "git_issues_taken"
  | "git_issues_off"
  | "git_issues_running"
  | "git_account_gone"
  | "git_permissions"
  | "from_github"
  | "not_on_github"
  | "not_connected"
  | "import_token_missing"
  | "import_no_connection"
  | "import_active"
  | "import_done"
  | "import_finished"
  | "import_unreachable"
  | "import_bad_response"
  | "issues_limit"
  | "items_limit"
  | "wrong_project"
  | "reports_disabled"
  | "busy"
  | "database_unavailable"
  | "network"
  | "bad_response"
  | "unknown";

// People and accounts

export type UserKind = "human" | "agent";

/** Anyone who appears in a workspace, former members and agents included. */
export type AgentType = "runner" | "program";

export interface Person {
  id: string;
  kind: UserKind;
  name: string;
  /** Name of the owner of an agent. null for people and when missing. */
  owner_name: string | null;
  avatar_file_id: string | null;
  /** The program of an agent, such as "claude code". null for people and unknown. */
  program: string | null;
  /** "runner" works on a runner, "program" connects with a key. null for people. */
  agent_type: AgentType | null;
}

export interface User {
  id: string;
  kind: UserKind;
  /** The person an agent belongs to. */
  owner_id: string | null;
  /** Name of the owner of an agent. null for people and when missing. */
  owner_name: string | null;
  /** The agent whose key a program uses that works under this name. null for all others. */
  program_of: string | null;
  /** The program of an agent, such as "claude code". null for people and unknown. */
  program: string | null;
  /** "runner" works on a runner, "program" connects with a key. null for people. */
  agent_type: AgentType | null;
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

/** What members of a workspace see of each other's accounts. */
export type MemberUser = Omit<User, "locale" | "time_zone" | "is_admin"> & {
  /** Since when the owner of an agent has stopped all its work. */
  paused_at: number | null;
  /** What the programs call themselves that work with this account. */
  programs: string[];
  /** The name of the first program of an agent, as long as nobody gave the agent a name of its own. */
  suggested_name: string | null;
};

/** oidc is the OpenID Connect server of this installation, see `Instance.oidc_name`. */
export type Provider = "google" | "github" | "oidc";

export interface Account extends User {
  has_password: boolean;
  two_factor: boolean;
  providers: Provider[];
  email_verified: boolean;
  /** A new address that is used once its link was opened. */
  pending_email: string | null;
  /** The first day of the week in calendars, date pickers and "this week". */
  week_start: WeekStart;
  /** What a project opens with. */
  project_view: ProjectView;
  /** null until the person chose one. It then works like "system". */
  theme_mode: ThemeMode | null;
  theme_ground: ThemeGround;
  theme_accent: ThemeAccent;
  theme_font: ThemeFont;
  theme_code_font: ThemeCodeFont;
  /** Whether the plain "Star on GitHub" link is shown at the foot of the sidebar. */
  show_github_star: boolean;
  /** Whether a newer installed version has release notes the person has not opened yet. */
  has_unseen_news: boolean;
}

export interface ReleaseNewsEntry {
  version: string;
  date: string;
  title: string;
  lines: string[];
  agents?: string[];
}

export interface ReleaseNews {
  current_version: string;
  has_unseen: boolean;
  items: ReleaseNewsEntry[];
}

export type WeekStart = "monday" | "sunday" | "saturday";
export type ProjectView = "board" | "list" | "backlog" | "calendar" | "timeline";
export type ThemeMode = "system" | "light" | "dark";
export type ThemeGround =
  | "kura"
  | "neutral"
  | "stone"
  | "zinc"
  | "mauve"
  | "olive"
  | "mist"
  | "taupe";
export type ThemeAccent =
  | "none"
  | "red"
  | "orange"
  | "amber"
  | "yellow"
  | "lime"
  | "green"
  | "emerald"
  | "teal"
  | "cyan"
  | "sky"
  | "blue"
  | "pink"
  | "rose";
export type ThemeFont =
  | "geist"
  | "inter"
  | "ibm-plex-sans"
  | "source-sans-3"
  | "figtree"
  | "nunito-sans"
  | "atkinson-hyperlegible-next"
  | "source-serif-4"
  | "system";
export type ThemeCodeFont = "geist-mono" | "jetbrains-mono" | "ibm-plex-mono" | "system";

export interface Instance {
  needs_setup: boolean;
  /** Shown in the page title. */
  name: string;
  registration: Registration;
  workspace_creation: WorkspaceCreation;
  providers: Provider[];
  /** What the provider oidc is called, also while it is off. Empty when none is set up. */
  oidc_name: string;
  /** The server can send email. */
  email: boolean;
  max_upload_bytes: number;
  version: string;
  /** Whether reporting to Kura is currently enabled on this instance. */
  reports_enabled: boolean;
  /** The web app that the server has, see api/app-build.ts. Empty without one. */
  build: string;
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

export interface WakeKeyStatus {
  exists: boolean;
  connection_id: string;
  id?: string;
  prefix?: string;
  last_used_at?: number | null;
  created_at?: number;
}

export interface WakeKeyCreated {
  id: string;
  connection_id: string;
  prefix: string;
  token: string;
  created_at: number;
}

export interface ApiKey {
  id: string;
  user_id: string;
  name: string;
  prefix: string;
  /** "browser" for a connection approved in the browser, "key" for a manual API key. */
  kind?: "key" | "browser";
  scopes: ApiKeyScope[];
  /** Limited to project_ids. When that is empty, its projects are gone and the key sees nothing. */
  limited: boolean;
  project_ids: string[];
  /** Each program that uses the key of an agent works under its own name. */
  own_names: boolean;
  last_used_at: number | null;
  last_used_ip: string;
  last_used_via: "api" | "mcp" | null;
  /** Name and version of the program, such as "curl 8.7.1". */
  last_used_client: string;
  /** Like the action of a call. Empty when the key only connected. */
  last_action: string;
  /** Version of kura that last reported tokens with this key, while still in the call record. */
  last_kura_version: string;
  expires_at: number | null;
  revoked_at: number | null;
  created_at: number;
  /** The newest call that is still in the record. Only in the list of the own keys. */
  last_call: ApiKeyCall | null;
}

export interface NewApiKey extends ApiKey {
  token: string;
}

/** One call with a key. The place is null when it is gone, not known or not visible to the reader. */
export interface ApiKeyCall {
  id: string;
  via: "api" | "mcp";
  /** The name of an MCP tool, "PATCH /issues/{issue}", or "(unknown)" at the end. */
  action: string;
  /** Whether the call was there to change something, also when it was refused. */
  writes: boolean;
  /** "ok" or the code of the error. */
  status: string;
  ip: string;
  client: string;
  workspace_id: string | null;
  project_id: string | null;
  issue_id: string | null;
  page_id: string | null;
  /** The key of the issue, or empty. */
  key: string;
  /** The title of the issue or page, or empty. */
  title: string;
  created_at: number;
}

export type ApiKeyCallFilter = "writes" | "errors";

export interface OAuthRequest {
  client: {
    name: string;
    program: string | null;
  };
  redirect: {
    host: string;
    local: boolean;
  };
  scopes: ApiKeyScope[];
  workspaces: { id: string; name: string; slug: string }[];
  computer: string;
  /** Computers where the program is connected already. */
  connected: string[];
}

export interface OAuthDecisionInput {
  request: string;
  allow: boolean;
  workspace_id: string | null;
  scopes: ApiKeyScope[];
  computer: string;
}

export interface OAuthDecisionResult {
  redirect_to: string;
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
  /** Holds for every project whose own setting is "inherit", and for the shared wiki. */
  standards_enabled: boolean;
  /** Since when new issues need a start and a due date in every project. Null when they do not. */
  dates_from: number | null;
  role: WorkspaceRole;
  created_at: number;
  updated_at: number;
}

export type ReachState = "listening" | "asleep" | "no_hook";

export interface ProgramReach {
  program?: string;
  name?: string;
  last_used_at?: number;
  reach: ReachState;
}

export type MemberRunnerState = "free" | "working" | "paused";

export interface MemberRunner {
  program?: string;
  model?: string;
  state?: MemberRunnerState;
}

export interface Member {
  user: MemberUser;
  role: WorkspaceRole;
  /** Sees only project_ids. Filled in for people who manage the workspace. */
  limited: boolean;
  project_ids: string[];
  joined_at: number;
  connections?: ProgramReach[];
  runner?: MemberRunner;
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
  /** What the values of a status, type or sprint are called. Left out when it is gone. */
  old_name?: string;
  new_name?: string;
}

export interface ReportQuery {
  /** Since the last visit when it is left out. */
  since?: number;
  project_id?: string;
  /** Who has an issue, or who finished it. */
  person_id?: string;
}

/** In the order in which they are shown. An issue is in the first one that fits. */
export type ReportGroup = "review" | "stuck" | "finished" | "new";

/** What happened in a workspace while somebody was away. */
export interface Report {
  since: number;
  until: number;
  /** Without those in which nothing happened. */
  projects: ReportProject[];
  /** Runner, program, proposal, and brain items waiting for the caller. Empty for API keys. */
  agents: AgentNeed[];
}

export interface ReportProject {
  project_id: string;
  released: { id: string; name: string; released_at: number }[];
  groups: Record<ReportGroup, ReportItem[]>;
  /** Whole, also when the groups hold only the first of theirs. */
  counts: Record<ReportGroup, number>;
}

export interface ReportItem {
  id: string;
  key: string;
  title: string;
  status_id: string;
  assignee_id: string | null;
  /** Why it is stuck. Empty in the other groups. */
  reason:
    | ""
    | "question"
    | "plan"
    | "not_started"
    | "quiet"
    | "stopped"
    | "approval"
    | "waiting"
    | "failed";
  detail?: string;
  next_step?: string;
  /** Who brought it into its group. Null when Kura or nobody did. */
  by: string | null;
  at: number;
  /** The beginning of the last one. */
  comment: {
    author_id: string | null;
    /** The author in an imported file, when author_id is null. */
    imported_name: string | null;
    text: string;
    created_at: number;
    github: boolean;
    /** Name of the automation that wrote it. */
    automation?: string;
  } | null;
  /** The title is from GitHub, so it can be by a stranger. */
  github: boolean;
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
export type ParentDone = "off" | "tell" | "finish";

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
  /** Finished issues that are in no release join the next planned one. */
  release_auto: boolean;
  /** Whether released versions' notes can be read without sign-in. Off by default. */
  public_release_notes?: boolean;
  /** How long an agent may work without a sign of life. 0 is off. */
  agent_quiet_minutes: number;
  /** Takes an issue back by itself after twice that time. */
  agent_take_back: boolean;
  /** Lets paired runners execute jobs for this project. */
  agents_run: boolean;
  /** What a runner may do with git for this project. */
  agents_rights: "local" | "pull_request" | "full";
  /** Allows runners to build and test in this project. */
  agents_build: boolean;
  /** Allows agents to inspect rendered screens in the builder container's headless browser. */
  agents_browser: boolean;
  /** Adds a Co-authored-by trailer with the job program to agent commits. */
  agents_coauthor: boolean;
  /** Time limit per build run in minutes (1 to 60, default 10). */
  build_minutes: number;
  /** Setup command run before the first build and when lock files change. */
  build_setup: string;
  /** Restrict builds to the built-in package server list plus build_net_hosts. */
  build_net_list: boolean;
  /** Custom host names added to the build network allowlist (at most 100). */
  build_net_hosts: string[];
  /** How far agents may reach the internet: off, docs (search and MCP docs, no page fetch), read (also page fetch), or open (also shell). */
  agents_internet: "off" | "docs" | "read" | "open";
  /** Where bugs and unrelated issues created by an agent job land: backlog or todo. */
  agents_found: "backlog" | "todo";
  /** Max new issues an agent job may create (0 to 50, default 10; 0 disables creating issues). */
  agents_new_issues: number;
  /** Who merges agent pull requests: person (default), auto, or top_agent. Only works when agents_rights is full. */
  agents_merge: "person" | "auto" | "top_agent";
  /** When open agent pull requests follow the default branch: never, needed, or always. */
  agents_follow: "never" | "needed" | "always";
  /** Allows blocked issues to start on top of a green open blocker pull request (up to 3 steps). */
  agents_stack: boolean;
  /** Max automatic CI and conflict wake attempts per issue. */
  agents_ci_attempts?: number;
  /** Max issues of this project running concurrently (1 to 50, default 5). */
  agents_at_once: number;
  /** Who may answer questions: people or above. */
  agents_answer: "people" | "above";
  /** Whether sibling agents with the same parent may message each other. */
  agents_side: boolean;
  /** Who may approve plans: people or above. */
  agents_plans: "people" | "above";
  /** Whether the team agent above looks after waiting and stuck work before a person. */
  agents_lead_watch: boolean;
  /** Who brings out releases: person (default) or top_agent. */
  agents_release: "person" | "top_agent";
  /** Minutes to wait after announcing a release tag before creating it (0 to 1440, default 30). */
  agents_release_minutes: number;
  /** User or agent that reviews work moved to review by an agent. */
  agents_reviewer_id: string | null;
  /** Max automated review rounds before waiting for a person (1 to 10). */
  agents_review_rounds: number;
  /** Monthly counted token budget across all agents (fresh input, cache writes, output). 0 is unlimited. */
  agents_month_tokens: number;
  /** What happens when the last open child of an issue is finished. */
  parent_done: ParentDone;
  /** Finished issues are archived after so many days. 0 is off. */
  archive_after_days: number;
  /** The next sprint begins by itself on its first day. */
  sprints_auto: boolean;
  /** Who turned that on. The days are those of their time zone. */
  sprints_auto_by: string | null;
  /** The project's own choice. */
  standards: ProjectStandardsSetting;
  /** What holds in the end. When false, nothing is checked or marked, apart from dates_from. */
  standards_enabled: boolean;
  /** "on" asks for dates in this project, "off" leaves it out where the workspace asks for them. */
  dates: "inherit" | "on" | "off";
  /**
   * Issues created from this time on need a start and a due date because the project or its
   * workspace asks for them. Null when neither does.
   */
  dates_from: number | null;
  rank: string;
  archived_at: number | null;
  created_at: number;
  updated_at: number;
  access: ProjectAccess;
  issue_count: number;
  done_count: number;
  /** How many issues were finished in the last 28 days. */
  finished_recently: number;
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
  /** What people tell the agents of the project. */
  agent_text: string;
  transitions: Transition[];
  fields: CustomField[];
  members: ProjectMember[];
  /** Counted tokens used by runner jobs in this project during the current month. */
  agents_month_tokens_used: number;
  /** Set when agents_merge is not person while agents_rights is not full. */
  agents_merge_note?: string;
  /** True when agents_build is enabled but no linked runner has a connected build worker. */
  build_no_worker: boolean;
  space_id: string;
  /** What a new issue needs, by the ID of its type. Types that need nothing are left out. */
  required_fields: Record<string, StandardField[]>;
}

export interface ProjectMoveResult {
  project: ProjectDetail;
  /** How many issues lost their assignee. */
  unassigned: number;
  /** Settings, links, or people that could not move to the target workspace. */
  dropped?: string[];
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
  /** Issues in this status need a person. */
  waits_for_person: boolean;
  rank: string;
}

export type IssueTypeLevel = "epic" | "standard" | "subtask";

export interface IssueType {
  id: string;
  project_id: string;
  name: string;
  icon: string;
  level: IssueTypeLevel;
  /** Since when agents need an approved plan for issues of this type. null when they need none. */
  plan_first_at: number | null;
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

// Standards

export type ProjectStandardsSetting = "inherit" | "on" | "off";

export interface StandardSection {
  /** As written in the body, without marks. */
  heading: string;
  required: boolean;
  /** The text below the heading in the body. */
  guidance: string;
}

/** Sections come from the headings of the body. Those that are left out are not required. */
export type StandardSectionInput = Pick<StandardSection, "heading" | "required">;

/**
 * A field that a standard can require. A custom field is "field:" and its ID in a project, and
 * "field:" and its name in a workspace.
 */
export type StandardField =
  | "assignee_id"
  | "priority"
  | "due_date"
  | "start_date"
  | "estimate"
  | "label_ids"
  | `field:${string}`;

/** What is asked for before an issue is finished. */
export type DoneRule = "checked" | "boxes" | "code" | "other";

export interface Standard {
  /** Markdown that a new issue starts with. */
  body: string;
  /** Every section of the body, in its order. */
  sections: StandardSection[];
  /** Required fields. */
  fields: StandardField[];
  /** All are off in a new standard. */
  done: DoneRule[];
  /** Only issues created from this time on are checked. Null for all. */
  asks_from: number | null;
}

/** Holds in every project that has a type of this name and no standard of its own for it. */
export interface WorkspaceStandard extends Standard {
  id: string;
  workspace_id: string;
  type_name: string;
  created_at: number;
  updated_at: number;
}

/** What holds for one issue type of a project. */
export interface ProjectStandard extends Standard {
  type_id: string;
  /** null when neither the project nor the workspace has a standard for the type. */
  source: "project" | "workspace" | null;
  /** As in the project, and null for subtasks. The dates are not among the fields. */
  dates_from: number | null;
}

export interface StandardInput {
  body?: string;
  sections?: StandardSectionInput[];
  fields?: StandardField[];
  done?: DoneRule[];
  /** Check only issues that are created from now on. Left out, nothing changes. */
  new_only?: boolean;
}

export interface WorkspaceStandardInput extends StandardInput {
  /** Needed for a new one. */
  type_name?: string;
}

/** Something a standard asks for that an issue or page lacks. */
export interface StandardMissing {
  /** done comes only with the code "done_unmet". */
  kind: "section" | "field" | "done";
  /** The heading, the field or a DoneRule. A custom field is "field:" and its ID. */
  name: string;
  /** How many boxes are open, for the rule "boxes". */
  count?: number;
  /** The change whose build failed, for the rule "code". Without one nothing is merged yet. */
  change?: string;
}

/** How much would be marked as incomplete with standards on. */
export interface IncompleteCount {
  issues: number;
  pages: number;
}

export interface WorkspaceIncompleteCount extends IncompleteCount {
  /** Projects that follow the workspace and are not archived, also those with nothing incomplete. */
  projects: (IncompleteCount & { project_id: string })[];
}

// Issues

export type Priority = "none" | "low" | "medium" | "high" | "urgent";
export type AgentState =
  | "needs_approval"
  | "queued"
  | "working"
  | "not_started"
  | "quiet"
  | "waiting"
  | "stopped";

export interface Issue {
  id: string;
  project_id: string;
  number: number;
  key: string;
  type_id: string;
  parent_id: string | null;
  status_id: string;
  sprint_id: string | null;
  /** Connected repository chosen for runner jobs. null uses the automatic choice. */
  repo_id?: string | null;
  /** True when this issue intentionally uses no repository. */
  repo_none: boolean;
  plan_person: boolean;
  /** Branch of the newest job on this issue, or empty. */
  active_branch: string;
  title: string;
  priority: Priority;
  assignee_id: string | null;
  reporter_id: string | null;
  estimate: number | null;
  start_date: string | null;
  due_date: string | null;
  recurrence: string | null;
  agent_state: AgentState | null;
  /** What an agent that waits has handed in: a question to answer, or a plan to approve. */
  open_question: Question["kind"] | null;
  /** The last sign of life of the agent that has the issue. null is unknown. */
  agent_seen_at: number | null;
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
  /** The build of the same pull request while it is open. null when nobody knows. */
  build_state: BuildState | null;
  /** What the standard of the type asks for and the issue lacks. Empty while standards are off. */
  standard_missing: StandardMissing[];
  /** The epic above it, however many issues are between. */
  epic_id: string | null;
  /** Since when an agent works on it, and what that one said last. */
  run_started_at: number | null;
  run_line: string;
  /** Why it cannot go on without a person, as in "Needs you", and since when. */
  waits_for: NeedReason | null;
  waits_since: number | null;
  /** It is in "Needs you" of the person who looks. */
  waits_for_you: boolean;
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
  /** The reporter in an imported file, when reporter_id is null. */
  imported_name: string | null;
  urls: IssueUrl[];
  /** Pull requests and commits of connected repositories, the newest first. */
  code: IssueCode[];
  release_ids: string[];
  links: IssueLink[];
  children: Issue[];
  parent: Issue | null;
  pages: IssuePage[];
  files: StoredFile[];
  watching: boolean;
  seconds_spent: number;
  /** From the first time in progress until it was resolved. Null when that is not known. */
  seconds_taken: number | null;
  /** The newest note. */
  handover: Handover | null;
  handover_count: number;
  /** The newest question or plan, whatever became of it. */
  question: Question | null;
  /** The newest plan that waits or was decided about, also when a question came after it. */
  plan: Question | null;
  /** The run that goes on. */
  run: AgentRun | null;
  /** The current or newest runner job for this issue. null when there is none. */
  job?: AgentJob | null;
  /** How often agents worked on it, the present time too. */
  run_count: number;
  /** Who stopped the agent. null unless its state is "stopped". */
  stop: AgentStop | null;
  /** The issue at GitHub that this one came from. null for one that was made here. */
  github: IssueGitHub | null;
  /** By somebody without write rights at GitHub, or a copy of such an issue. */
  outside: boolean;
  /** Who sent this report to Kura and when, for non-confined readers of the receiving project. */
  report?: IssueReport | null;
  /** Latest review verdict on the issue. */
  review: IssueReview | null;
  /** Failing check names currently also red on the default branch head. */
  default_red_checks?: string;
  /** Active merge hold or retry state for an open approved pull request. */
  merge_hold?: IssueMergeHold | null;
  /** Other open jobs or pull requests in this project touching the same files. */
  path_overlaps?: {
    source_kind: "job" | "pull";
    issue_key?: string;
    pr_number?: number;
    agent_name?: string;
    paths: string[];
    count: number;
  }[];
  /** Error tracking counts when the issue came from an error source. */
  error: IssueError | null;
}

export interface IssueMergeHold {
  pr_number: number;
  head_sha: string;
  kind: "release" | "reason" | "follow" | "retry" | "exhausted" | "stopped";
  reason?: string;
  wait_release_id?: string | null;
  wait_release_name?: string;
  held_by?: string | null;
  held_at?: number | null;
  next_wake_at?: number | null;
  auto_tries: number;
  max_auto_tries: number;
}

export interface ReviewProof {
  test: string;
  output: string;
}

export interface ReviewFinding {
  where: string;
  problem: string;
  proof?: ReviewProof;
}

export interface IssueReview {
  id: string;
  issue_id: string;
  reviewer_id: string | null;
  author_id: string | null;
  job_id: string | null;
  head_sha: string;
  verdict: "ok" | "changes";
  findings: ReviewFinding[];
  comment_id: string | null;
  stale: boolean;
  rounds: number;
  max_rounds: number;
  created_at: number;
}

export interface ErrorSource {
  id: string;
  project_id: string;
  name: string;
  token_prefix: string;
  enabled: boolean;
  max_per_hour: number;
  dropped_count: number;
  dropped_since: number | null;
  dropped_note: string;
  created_by: string | null;
  created_at: number;
  last_used_at: number | null;
}

export interface CreatedErrorSource {
  source: ErrorSource;
  token: string;
  url: string;
}

export interface IssueError {
  source_id: string | null;
  source_name: string;
  fingerprint: string;
  level: "error" | "warning";
  count: number;
  first_at: number;
  last_at: number;
  version: string;
}

/**
 * What the agent of an issue needs to know from a person. While it is open the agent waits. A plan
 * is one too: body is its text, and answer what the person wrote, which can be empty.
 */
export interface QuestionText {
  id: string;
  question_id: string;
  author_id: string | null;
  imported_name: string | null;
  body: string;
  created_at: number;
}

export interface QuestionDelivery {
  state: "no_session" | "unopened";
  tries?: number;
  reason?: "no_hook" | "asleep" | "no_connection";
  program?: string;
  last_used_at?: number;
  hook_supported?: boolean;
  next?: string;
}

export interface QuestionReceiver {
  user_id: string | null;
  seen_at: number | null;
  seen_by: string | null;
  answer: string | null;
  answered_by: string | null;
  answered_at: number | null;
  comment_id: string | null;
  delivery?: QuestionDelivery | null;
}

export interface Question {
  id: string;
  issue_id: string | null;
  project_id?: string | null;
  kind: "question" | "plan";
  asked_by: string | null;
  /** The agent in an imported file, when asked_by is null. */
  imported_name: string | null;
  body: string;
  explanation: string;
  /** Two to four ready answers, or empty when a receiver is named. */
  options: string[];
  /** Closed ones had no answer when the issue was finished or taken back. */
  state: "open" | "answered" | "withdrawn" | "closed";
  answer: string | null;
  /** Whether an answered plan was approved or sent back. Otherwise null. */
  approved: boolean | null;
  answered_by: string | null;
  for_person?: boolean;
  passed_on_by?: string | null;
  to_user_id?: string | null;
  wait_for?: "one" | "all";
  receivers?: QuestionReceiver[];
  holds?: boolean;
  delivery?: QuestionDelivery | null;
  waits_for_asker?: boolean;
  seen_at?: number | null;
  seen_by?: string | null;
  closed_reason?:
    | "issue_finished"
    | "issue_taken"
    | "agent_stopped"
    | "agent_removed"
    | "imported"
    | null;
  texts?: QuestionText[];
  answered_name: string | null;
  /** The answer in the thread. */
  comment_id: string | null;
  created_at: number;
  closed_at: number | null;
}

export type RunResult = "done" | "review" | "given_back" | "taken_back" | "stopped" | "replaced";

/** One time that an agent worked on an issue. */
export interface AgentRun {
  id: string;
  issue_id: string;
  agent_id: string | null;
  /** What the program calls itself. Empty when it does not say. */
  program: string;
  started_at: number;
  last_seen_at: number | null;
  ended_at: number | null;
  /** null while it goes on. */
  result: RunResult | null;
  /** What the agent said last about what it does, in its own words. */
  line: string;
  line_at: number | null;
  /** The session, when the program gave its address. */
  url: string;
  /** True when this run belongs to a runner job. */
  from_job?: boolean;
  /** What it used, when its program told that. Only in the list of runs. */
  usage: RunUsage | null;
}

export interface ConnectionKey {
  id: string;
  kind: "key" | "browser";
  name: string;
  prefix: string;
  scopes: ApiKeyScope[];
  limited: boolean;
  project_ids: string[];
  own_names: boolean;
  last_used_at: number | null;
  last_used_via: "api" | "mcp" | null;
  last_used_client: string;
  last_call: ApiKeyCall | null;
  expires_at: number | null;
  created_at: number;
}

export interface Connection {
  agent_id: string;
  agent_name: string;
  program: string | null;
  agent_type: AgentType;
  owner_id: string;
  owner_name: string;
  own: boolean;
  of_runner_agent: boolean;
  last_used_at: number | null;
  key: ConnectionKey | null;
}

export interface WorkspaceAgentProject {
  id: string;
  key: string;
  name: string;
}

export type WorkspaceAgentNowKind =
  | "working"
  | "waiting"
  | "ready"
  | "away"
  | "paused"
  | "disabled"
  | "no_runner";

export interface WorkspaceAgentNow {
  kind: WorkspaceAgentNowKind;
  job_id?: string | null;
  issue_id?: string | null;
  issue_key?: string;
  project_id?: string | null;
  project_key?: string;
}

export interface WorkspaceAgent {
  id: string;
  name: string;
  owner_id: string;
  owner_name: string;
  own: boolean;
  avatar_file_id: string | null;
  role: WorkspaceRole;
  paused_at: number | null;
  disabled_at: number | null;
  program: string | null;
  model: string;
  fallback_program: string;
  fallback_model: string;
  runner_id: string | null;
  runner_name: string;
  runner_online: boolean;
  projects: WorkspaceAgentProject[];
  now: WorkspaceAgentNow;
}

/** What a program counted. New input is without what came from the cache or went into it. */
export interface Tokens {
  input: number;
  cache_write: number;
  cache_read: number;
  output: number;
}

export interface UsageLine extends Tokens {
  model: string;
  /** Used by helpers that the agent started. */
  helper: boolean;
}

export interface RunUsage extends Tokens {
  /** All but what was read from the cache. */
  tokens: number;
  lines: UsageLine[];
}

/** What runner jobs used in the weeks of the flow report. */
export interface UsageReport {
  runs: number;
  weeks: UsageWeek[];
  models: UsageShare[];
  agents: UsageShare[];
  /** Only for a project (talks count toward the project, not epics). */
  epics?: UsageShare[];
  /** Only for a workspace. */
  projects?: UsageShare[];
}

export interface UsageWeek extends Tokens {
  /** Its first day. */
  start: string;
  runs: number;
}

export interface UsageShare extends Tokens {
  /** null for a model, for issues without an epic, and for agents that are gone. */
  id: string | null;
  name: string;
  runs: number;
}

export type PullUsageJobKind =
  | "build"
  | "review"
  | "review_changes"
  | "conflict"
  | "ci"
  | "merge"
  | "messages"
  | "lead_watch"
  | "other";

export interface PullUsagePerPull extends Tokens {
  jobs: number;
}

export interface PullUsageKind extends Tokens {
  kind: PullUsageJobKind;
  jobs: number;
  per_pull?: PullUsagePerPull;
}

export interface PullUsageModel extends Tokens {
  model: string;
  jobs: number;
  per_pull?: PullUsagePerPull;
  kinds: PullUsageKind[];
}

export interface PullUsageReport {
  since: number;
  until: number;
  valid_from: string;
  valid_from_version: string;
  older_jobs: number;
  merged_pulls: number;
  pulls: PullUsageModel[];
  standalone: PullUsageModel[];
  other_issues: PullUsageModel[];
}

export interface AgentStop {
  by: string | null;
  at: number;
  /** Whether the agent has left a handover note since then. */
  handover: boolean;
}

/** What became of an agent when all its work was stopped or allowed again. */
export interface AgentMCPServer {
  id: string;
  name: string;
  url: string;
  has_key: boolean;
  enabled: boolean;
  builtin: string | null;
  created_at: number;
  updated_at: number;
}

export interface AgentMCPServerInput {
  name: string;
  url: string;
  key?: string;
  enabled?: boolean;
}

export interface AgentMCPServerPatch {
  name?: string;
  url?: string;
  key?: string;
  enabled?: boolean;
}

export interface AgentPause {
  id: string;
  /** null when it may work. */
  paused_at: number | null;
  /** How many issues were stopped or started again. */
  issues: number;
}

/** What became of an attempt to take changes back. */
export interface Undone {
  changed: { id: string; key: string; fields: string[] }[];
  skipped: UndoSkipped[];
}

/** A field that stays as it is. */
export interface UndoSkipped {
  /** Empty for an issue that the person can no longer see, and so is the key. */
  id: string;
  key: string;
  field: string;
  reason: "changed" | "gone" | "begun" | "repeated" | "no_access";
  /** Who changed it since. */
  by: string | null;
}

/** What somebody leaves for whoever goes on. At least one part has a text. */
export interface HandoverInput {
  done?: string;
  not_done?: string;
  /** Branch, pull request and files. */
  location?: string;
  watch_out?: string;
}

export interface Handover extends Required<HandoverInput> {
  id: string;
  issue_id: string;
  author_id: string | null;
  /** The author in an imported file, when author_id is null. */
  imported_name: string | null;
  created_at: number;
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
  repo_id?: string;
  repo_none?: boolean;
  plan_person?: boolean;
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
  /** Why the issue is finished although "done_unmet" refused it. It is kept in the history. */
  done_reason?: string;
}

export type IssueCreate = IssueInput & {
  title: string;
  /** The ID or name of an issue template. What is given beside it wins, also when it is empty. */
  template?: string;
};

/** The answer to a new issue. */
export interface NewIssue extends IssueDetail {
  /** Those that came from the template, in its order. */
  sub_issues: Pick<Issue, "id" | "key" | "title" | "status_id">[];
  left_out: LeftOut[];
}

/** An issue and what stands below it, saved to make new ones from. */
export interface IssueTemplate {
  id: string;
  project_id: string;
  name: string;
  title: string;
  description: string;
  type_id: string;
  priority: Priority;
  assignee_id: string | null;
  estimate: number | null;
  label_ids: string[];
  /** Values by custom field ID. */
  fields: Record<string, FieldValue>;
  /** The titles of all issues below it, in their order. */
  sub_issues: string[];
  left_out: LeftOut[];
  /** The form for a new issue starts with it. */
  is_default: boolean;
  created_by: string | null;
  created_at: number;
  updated_at: number;
}

/** Something of a template that is gone or no longer allowed. */
export interface LeftOut {
  field: "type" | "assignee" | "label" | "field";
  /** What it was called when the template was saved. */
  name: string;
}

export interface IssueTemplateInput {
  name?: string;
  /** Not for a template with sub-issues. The one before is no longer the default. */
  is_default?: boolean;
}

export interface IssueMove {
  status_id?: string;
  /** Left out, the place stays. "" is the front of the project. */
  after_id?: string;
  sprint_id?: string;
  done_reason?: string;
}

/** An open issue that may say the same as a new one. */
export interface SimilarIssue {
  id: string;
  key: string;
  title: string;
  status_id: string;
}

/** Without a status and type, those with the same name are used. */
export interface IssueTransfer {
  project_id: string;
  status_id?: string;
  type_id?: string;
  /** As for IssueInput. */
  done_reason?: string;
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
  /** One project, or several and with "!" those to leave out. */
  project_id?: string | string[];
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
  /** The range of a number or date field, both ends included. */
  [from: `field_from.${string}`]: string | undefined;
  [to: `field_to.${string}`]: string | undefined;
  /** true finds issues without a value of the field, false those with one. */
  [empty: `field_empty.${string}`]: boolean | undefined;
  due_from?: string;
  due_to?: string;
  /** "none" finds issues without a due date, "any" those with one. */
  due_date?: "none" | "any";
  start_from?: string;
  start_to?: string;
  start_date?: "none" | "any";
  created_from?: string;
  created_to?: string;
  finished_from?: string;
  finished_to?: string;
  /** User IDs, "none" or "me". */
  reporter_id?: string[];
  /** Whether standard_missing has something. While standards are off, everything is complete. */
  standard?: "incomplete" | "complete";
  /** Planned, not blocked, without an assignee, complete, and no epic. */
  ready?: true;
  blocked?: boolean;
  /** States or "none". */
  agent_state?: Negatable<AgentState | "none">[];
  updated_since?: number;
  activity_since?: number;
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
  | { action: "delete" | "restore" | "archive" }
);

export interface BulkResult {
  changed: number;
  /** missing comes with the codes "standard_unmet" and "done_unmet". */
  failed: { id: string; code: ErrorCode; detail: string; missing?: StandardMissing[] }[];
}

/** Archives every done issue of a project that these match. */
export interface ArchiveDone {
  status_id?: string;
  /** Only issues that were done before this time. */
  resolved_before?: number;
}

/** Moves every issue of one status to another. */
export interface MoveAll {
  from_status_id: string;
  to_status_id: string;
  /** As for IssueInput. It holds for all of them. */
  done_reason?: string;
}

export type IssueLinkKind = "blocks" | "blocked_by" | "relates" | "duplicates" | "duplicated_by";

export interface IssueLink {
  id: string;
  kind: IssueLinkKind;
  issue: Issue;
}

/** A link between two issues of one project. The source blocks or duplicates the target. */
export interface ProjectLink {
  id: string;
  kind: "blocks" | "relates" | "duplicates";
  source_id: string;
  target_id: string;
}

export interface TimeEntry {
  id: string;
  issue_id: string;
  user_id: string | null;
  /** The person in an imported file, when user_id is null. */
  imported_name: string | null;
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
  /** The author in an imported file, when author_id is null. */
  imported_name: string | null;
  agent_message?: boolean;
  to_agent_id?: string | null;
  message_waits?: boolean;
  body: string;
  resolved_at: number | null;
  edited_at: number | null;
  created_at: number;
  /** The automation that wrote it with the rights of the author. */
  automation?: string;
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
  /** Name of the automation that made the change; actor_id is whose rights it used. */
  automation?: string;
  /** Current key of the linked issue in old_value or new_value, when readable and not trashed. */
  old_key?: string;
  new_key?: string;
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

/** The last 12 weeks of a project. Times are medians in seconds, null when too few issues tell. */
export interface Flow {
  /** The first day, later than 12 weeks ago when there were too many issues to read. */
  from: string;
  weeks: FlowWeek[];
  finished: number;
  /** From the start to done. */
  seconds: number | null;
  /** Of the finished issues that have a due date. */
  due: { kept: number; total: number };
  /** Where finished issues waited, the longest first. */
  statuses: FlowStatus[];
  /** Finished issues that no time counts, because their history does not tell it. */
  unknown: number;
}

export interface FlowWeek {
  /** Its first day. */
  start: string;
  finished: number;
  created: number;
  seconds: number | null;
  /** The present week, which is not over. */
  is_open: boolean;
}

export interface FlowStatus {
  /** null for the statuses that were deleted, all together. */
  id: string | null;
  name: string;
  seconds: number;
  issues: number;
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
  /** Who wrote the notes: somebody here, Kura from the finished issues, or GitHub. */
  notes_from: "own" | "draft" | "github";
  /** Merged pull requests and commits in it, once it came out. */
  change_count: number;
  /** null when it is not at GitHub. */
  git: ReleaseGit | null;
  /** Tag announcement or outcome when brought out through Kura. */
  tag?: ReleaseTag;
}

export type ReleaseTagState =
  | "waiting_ci"
  | "announced"
  | "tagging"
  | "done"
  | "stopped"
  | "cancelled"
  | "workflow_blocked"
  | "refused";

export interface ReleaseTag {
  repo_id: string;
  repo_name: string;
  tag_name: string;
  commit_sha: string;
  default_branch: string;
  state: ReleaseTagState;
  requested_by: string | null;
  requested_at: number;
  tag_at: number;
  ended_by: string | null;
  ended_at: number | null;
  end_reason?: string;
  end_note?: string;
  tagged_at: number | null;
  note?: string;
}

export interface ReleaseNeed {
  kind: "announced" | "workflow_blocked" | "tag_failed" | "stalled";
  release_id: string;
  release_name: string;
  project_id: string;
  repo_name?: string;
  tag_name: string;
  commit_sha: string;
  tag_at?: number;
  can_tag_now?: boolean;
  run_url?: string;
  failed_jobs?: string[];
  detail?: string;
  since: number;
}

/** What GitHub says about a release. */
export interface ReleaseGit {
  tag: string;
  title: string;
  url: string;
  draft: boolean;
  prerelease: boolean;
  published_at: number | null;
  /** No longer there. Here it stays. */
  gone: boolean;
  /** The notes at GitHub, when somebody wrote others here. */
  other_notes: string | null;
  build_state: BuildState | null;
  build_url: string | null;
  /** null until the code was read. */
  compare_url: string | null;
}

/** GitHub's form for a new release, filled in. */
export interface ReleaseFormLink {
  url: string;
  /** The notes are too long for an address. Offer them for copying. */
  notes_left_out: boolean;
}

export interface ReleaseName {
  id: string;
  name: string;
}

/** Where a change named the issue. By an address and by hand somebody here linked it. */
export type FoundIn = "title" | "branch" | "text" | "address" | "hand";

/** A pull request, or a commit that came without one. */
export interface Change {
  id: string;
  repo_id: string;
  /** The repository with its owner. */
  repo: string;
  /** Of a pull request. null for a commit. */
  number: number | null;
  /** Of a commit. null for a pull request. */
  sha: string | null;
  title: string;
  url: string;
  author: string;
  bot: boolean;
  state: PullRequestState;
  build_state: BuildState | null;
  build_url: string | null;
  merged_at: number | null;
}

/** An issue that a change is linked to. */
export interface CodeIssue {
  id: string;
  project_id: string;
  key: string;
  title: string;
  status_id: string;
  resolved_at: number | null;
  release_ids: string[];
  found_in: FoundIn;
  /** False when the change only refers to the issue. */
  moves: boolean;
  /** Why the change could not move the issue. */
  refused: string | null;
  /** The planned release that the issue waits for, although its code is in this one. */
  later: ReleaseName | null;
}

export interface CodeChange extends Change {
  issues: CodeIssue[];
  /** How many linked issues the person cannot read. */
  hidden_issues: number;
}

/** What was merged for a release, or since the last one. */
export interface ReleaseCode {
  /** For the code since the last release it is the next planned one, or null when there is none. */
  release_id: string | null;
  /**
   * none: nothing is known, because the project follows no releases, or this one is not at GitHub
   * or from long before the connection. waiting: not read yet. cut: there is more at GitHub.
   * unrelated: no common history, so there is no list. later: the code goes to a planned release
   * that comes before this one.
   */
  state: "none" | "waiting" | "listed" | "cut" | "unrelated" | "later";
  /** The tag that it is counted from. null is the beginning. */
  since: string | null;
  /** The tag of the release, or the branch. */
  until: string | null;
  compare_url: string | null;
  build_state: BuildState | null;
  build_url: string | null;
  /** The newest first, linked or not. */
  changes: CodeChange[];
  /** Other code of the issues of the release: open pull requests, and what was merged elsewhere. */
  related: CodeChange[];
  /** IDs of finished issues without any code. Empty when none of the issues has code. */
  no_code: string[];
  /** Issues of the release whose code already goes out with an earlier one. */
  comes_with: { issue_id: string; release: ReleaseName }[];
}

/** A pull request or commit as the issue shows it. */
export interface IssueCode extends Change {
  found_in: FoundIn;
  /** False when the change only refers to the issue. */
  moves: boolean;
  /** Why the change could not move the issue. */
  refused: string | null;
  /** The entry in urls that is about the same. */
  url_id: string | null;
  /** The first release that came out with it, without pre-releases. */
  release_id: string | null;
}

/** The answer to a change of its issues. */
export interface ChangedRelease extends Release {
  /** The given issues that are not in the project. */
  skipped: string[];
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

/** A saved filter in the sidebar of the person. */
export interface PinnedFilter extends SavedFilter {
  /**
   * How many issues it finds, without finished ones unless it names a status or category. Null when
   * something it names is gone.
   */
  count: number | null;
}

// Wiki

export interface Space {
  id: string;
  workspace_id: string;
  project_id: string | null;
  name: string;
  /** Anyone can read its published pages without signing in. */
  public_wiki: boolean;
}

export type PageState = "draft" | "published";
export type PageKind = "markdown" | "html";

export interface PageNode {
  id: string;
  space_id: string;
  parent_id: string | null;
  title: string;
  icon: string;
  kind?: PageKind;
  state: PageState;
  rank: string;
  archived_at: number | null;
  deleted_at: number | null;
  updated_at: number;
  revision: number;
  /** Required sections of the template that the page lacks. Empty while standards are off. */
  standard_missing: StandardMissing[];
  /** null when nobody has confirmed it. */
  confirmed: Confirmation | null;
  /** null when no other page took its place. */
  replaced_by: Replacement | null;
  /** One-line trigger when the page is marked as a skill. */
  skill_line?: string;
  /** True when the current revision of a skill page is approved by a manager. */
  skill_approved?: boolean;
  /** In the tree of a wiki: people without an account can read it. */
  is_public?: boolean;
  /** In the tree of a wiki: they can also while the switch of the wiki is off. */
  public_by_switch?: boolean;
  /** In the tree of a wiki: they can read what is published below it too. */
  public_below?: boolean;
}

/** Whether people without an account can read a page, and why. */
export interface PageVisitors {
  readable: boolean;
  /** The whole wiki is public. */
  wiki: boolean;
  /** The switch of the page itself, or null while it is off. */
  own: { with_children: boolean } | null;
  /** The nearest page above whose switch includes this one. Null fields when you cannot read it. */
  above: { id: string | null; title: string | null } | null;
}

/** Who read a page and called it right. */
export interface Confirmation {
  /** null when the account is gone. */
  by: string | null;
  at: number;
  /** The version that was read. */
  revision: number;
  /** Whether the title or text changed since. Ticked boxes do not count. */
  changed: boolean;
}

/** The page to read instead. Both are null when the reader cannot open it. */
export interface Replacement {
  id: string | null;
  title: string | null;
}

export interface Page extends PageNode {
  body: string;
  /** The template it was made from, which stays the one it is checked against. */
  template_id: string | null;
  created_by: string | null;
  updated_by: string | null;
  /** The author of this version in an imported file, when updated_by is null. */
  imported_name: string | null;
  created_at: number;
  label_ids: string[];
  files: StoredFile[];
  watching: boolean;
  issues: (Issue & { origin: PageIssueOrigin })[];
  linked_from: PageNode[];
  public?: PageVisitors;
}

export interface PageCreate {
  title: string;
  parent_id?: string;
  kind?: PageKind;
  body?: string;
  file_id?: string;
  template_id?: string;
  icon?: string;
  state?: PageState;
}

/** Send revision along with title or body. */
export interface PageInput {
  title?: string;
  icon?: string;
  body?: string;
  file_id?: string;
  state?: PageState;
  archived?: boolean;
  revision?: number;
  note?: string;
  label_ids?: string[];
  /** The ID of a page that takes its place. "" takes that back. */
  replaced_by?: string;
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
  /** The author in an imported file, when author_id is null. */
  imported_name: string | null;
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
  /** Every section of the body, in its order. */
  sections: StandardSection[];
}

export interface TemplateInput {
  /** Needed for a new one. */
  name?: string;
  icon?: string;
  body?: string;
  sections?: StandardSectionInput[];
  /** "" offers it in the whole workspace. */
  project_id?: string;
  after_id?: string;
}

// Search, inbox, live updates

export type SearchKind = "issue" | "page" | "comment";

/** A piece of a text. match says that it is a word that was found. */
export interface TextPart {
  text: string;
  match?: boolean;
}

export interface SearchResult {
  kind: SearchKind;
  id: string;
  title: string;
  key?: string;
  issue_id?: string;
  page_id?: string;
  project_id?: string;
  status_id?: string;
  /** The title, when words of the search stand in it. */
  title_parts?: TextPart[];
  /** The sentence of the text that was found. */
  passage?: TextPart[];
  /** Only of a page. */
  state?: PageNode["state"];
  confirmed?: Confirmation;
  replaced_by?: Replacement;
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
  /** Only in a notice of the server itself, whose event has no workspace. */
  details?:
    | BackupNotice
    | GitNotice
    | VersionNotice
    | RunnerNotice
    | AutoUpdateNotice
    | ReportNotice;
  /** Only in a reminder, when something was noted. */
  note?: string;
  /** Only in a reminder of an issue: what its status is now. */
  status_id?: string;
  /** Only for an automation event: the ID of the automation. */
  automation_id?: string;
}

/** One that is still to come. Exactly one of issue_id and page_id is set. */
export interface Reminder {
  id: string;
  issue_id: string | null;
  page_id: string | null;
  note: string;
  remind_at: number;
}

/** The day and time where the person lives. */
export interface ReminderInput {
  /** YYYY-MM-DD */
  date: string;
  /** HH:MM */
  time: string;
  note?: string;
}

/** What a notice about a GitHub account says, such as git.expires or git.events. */
export interface GitNotice {
  name: string;
  workspace_id: string;
  workspace: string;
  expires_at?: number | null;
  missing_events?: string[];
  permissions_url?: string | null;
}

/** What a notice of the kind version.security is about: the newest version. */
export interface VersionNotice {
  version: string;
  url: string;
}

/** What a notice about automatic updates is about. */
export interface AutoUpdateNotice {
  version: string;
  detail?: string;
}

/** What a notice of the kind backup.failed or backup.good is about. */
export interface BackupNotice {
  place: BackupPlace["place"];
  name: string;
  problem?: BackupProblem;
  error?: string;
}

/** What a notice about a runner or a non-issue brain change is about. */
export interface RunnerNotice {
  runner_id?: string;
  runner?: string;
  program?: string;
  detail?: string;
  jobs?: number;
  issue_key?: string;
  reason?: string;
  bytes?: number;
  agent_id?: string;
  agent?: string;
  cause?: string;
  used?: number;
  allowed?: number;
  resume_at?: number;
  waiting?: number;
  change_id?: string;
  title?: string;
  project_id?: string;
}

/** What a notice about one of the caller's own reports says. */
export interface ReportNotice {
  code: string;
  title: string;
  state: ReportState;
  question?: string;
  options?: string[];
  decline_kind?: "declined" | "exists";
  reason?: string;
  version?: string;
}

export interface NotificationList {
  unread: number;
  unread_by_workspace?: Record<string, number>;
  unread_system?: number;
  items: Notification[];
}

export interface NotificationQuery {
  unread?: boolean;
  workspace_id?: string;
  include_system?: boolean;
  kind?: NotificationKind[];
  before?: string;
  limit?: number;
}

export type GitState = "pending" | "ok" | "expired" | "no_access" | "paused";
export type BuildState = "running" | "passed" | "failed";
export type ReleaseSource = "releases" | "tags";

/** A person or organization at GitHub whose repositories a workspace can use. */
export interface GitAccount {
  id: string;
  workspace_id: string;
  kind: "app" | "token";
  name: string;
  /** pending is an app that is not installed yet. */
  state: GitState;
  state_at: number;
  /** When a token ends. null is never or unknown. */
  expires_at: number | null;
  /** Without messages from GitHub the server looks every 5 minutes. */
  messages: boolean;
  last_message_at: number | null;
  repo_count: number;
  /** The page of the app, where it can be removed. null for a token. */
  url: string | null;
  /** Where repositories are chosen for the app. null for a token. */
  install_url: string | null;
  /** Permissions the GitHub App installation has not approved yet. */
  missing_permissions: string[];
  /** Webhook events the GitHub App installation is not subscribed to yet. */
  missing_events: string[];
  /** Where the owner approves requested permissions at GitHub. null when none are missing. */
  permissions_url: string | null;
  created_by: string | null;
  created_at: number;
}

/** A form that the browser sends to GitHub, which then creates the app. */
export interface GitAppForm {
  action: string;
  manifest: string;
}

/** A repository that an account can read. */
export interface GitRepoChoice {
  external_id: number;
  name: string;
  private: boolean;
  archived: boolean;
  default_branch: string;
}

/** What connecting a repository would do. */
export interface RepoPreview {
  release_source: ReleaseSource;
  releases: number;
  /** Of them, those that the project has already. */
  matched: number;
  added: number;
  drafts: number;
  prereleases: number;
  /** Titles of a private repository would be shown to more people. */
  wider_readers: boolean;
  /** What is offered for an opened pull request. */
  opened_status_id: string | null;
  /** What is offered for a merged pull request when automated team merging is configured. */
  merged_status_id: string | null;
}

/** A repository that is connected to a project. */
export interface ProjectRepo {
  id: string;
  project_id: string;
  repo_id: string;
  connected_at: number;
  name: string;
  url: string;
  private: boolean;
  default_branch: string;
  /** null follows the default branch. All projects of the repository share it. */
  branch: string | null;
  follows_releases: boolean;
  release_source: ReleaseSource;
  opened_status_id: string | null;
  merged_status_id: string | null;
  /** The status that was chosen has been deleted since. */
  opened_status_gone: boolean;
  merged_status_gone: boolean;
  /** Taking over the releases from before. */
  past: "off" | "waiting" | "running" | "done";
  past_done: number;
  past_total: number;
  /** Issues of GitHub become issues of the project. Only one project of a repository can. */
  follows_issues: boolean;
  /** Taking over the issues from before. */
  issues_past: "off" | "waiting" | "running" | "done";
  issues_done: number;
  issues_total: number;
  state: "ok" | "no_access";
  /** null when the account is disconnected. */
  account_state: GitState | null;
  account_kind: "app" | "token" | null;
  /** Permissions the GitHub App installation has not approved yet. */
  missing_permissions: string[];
  /** Webhook events the GitHub App installation is not subscribed to yet. */
  missing_events: string[];
  /** Where the owner approves requested permissions at GitHub. null when none are missing. */
  permissions_url: string | null;
  messages: boolean;
  last_message_at: number | null;
  /** The last time that everything was read. */
  read_at: number | null;
  failing_since: number | null;
  last_error: string;
  build_state: BuildState | null;
  build_url: string | null;
}

export interface ProjectRepoAddress {
  id: string;
  project_id: string;
  address: string;
  created_by: string | null;
  created_at: number;
}

export interface ConnectRepo {
  account_id: string;
  external_id: number;
  follows_releases?: boolean;
  take_past?: boolean;
  opened_status_id?: string;
  merged_status_id?: string;
}

/** An empty status leaves the issues where they are, an empty branch follows the default one. */
export interface RepoChange {
  branch?: string;
  follows_releases?: boolean;
  release_source?: ReleaseSource;
  take_past?: boolean;
  /** true follows only issues that are opened from now on. */
  follows_issues?: boolean;
  opened_status_id?: string;
  merged_status_id?: string;
}

/** Which issues from before are taken over. New ones follow anyway. */
export interface GitIssueChoice {
  /** none takes only the issues that are opened from now on. */
  state: "none" | "open" | "all";
  /** Only issues with one of these labels of GitHub. */
  labels?: string[];
  /** Only issues opened from this time on. */
  since?: number;
  /** Labels of GitHub that are created in the workspace. Others that it lacks are left out. */
  make_labels?: string[];
}

/** What taking over the issues would do. */
export interface GitIssuePreview {
  /** How many the choice has, without those that are known. */
  issues: number;
  open: number;
  closed: number;
  /** Taken over, declined or deleted here before. They do not come again. */
  known: number;
  comments: number;
  /** Of the issues, those by people who may not write to the repository. They wait for a look. */
  outside: number;
  labels: { name: string; color: string; issues: number; label_id: string | null }[];
  people: { login: string; issues: number; user_id: string | null }[];
  milestones: { title: string; issues: number; release_id: string | null }[];
  /** Issues of a private repository would be shown to more people. */
  wider_readers: boolean;
}

/** The issue at GitHub that an issue came from. */
export interface IssueGitHub {
  repo: string;
  number: number;
  url: string;
  /** Empty when the account was deleted. */
  author: string;
  follows: boolean;
  /** At GitHub. The status here can be another one. */
  state: "open" | "closed";
  /** "completed", "not_planned", "duplicate" or empty. */
  state_reason: string;
  closed_at: number | null;
  /** own once somebody changed it here. It stays then. */
  title_from: "github" | "own";
  text_from: "github" | "own";
  /** GitHub has a later title or text, which was not taken because of a change here. */
  differs: boolean;
  /** Why the issue was not finished here when it was closed at GitHub. It can be settled since. */
  refused: string | null;
  /** hidden is deleted, moved or no longer shown to Kura. */
  gone: "deleted" | "moved" | "hidden" | null;
  gone_at: number | null;
  /** Comments and a later text of strangers that wait for a look. */
  waiting: number;
}

/** A comment of GitHub that is not here, or has another text here. */
export interface GitComment {
  id: string;
  url: string;
  body: string;
  /** Goes back with accept, so that nobody lets in a text that they did not see. */
  revision: number;
  author: string;
  bot: boolean;
  place: "waiting" | "declined";
  /** The comment here, when this is a later text of it. */
  comment_id: string | null;
  created_at: number;
  changed_at: number;
}

export interface GitBoxIssue {
  id: string;
  repo: string;
  number: number;
  url: string;
  title: string;
  /** Markdown by a stranger. */
  body: string;
  revision: number;
  author: string;
  bot: boolean;
  /** The names at GitHub. */
  labels: string[];
  state: "open" | "closed";
  place: "waiting" | "declined";
  comments: GitComment[];
  /** There are more at GitHub than wait here. */
  more_comments: boolean;
  decided_by: string | null;
  decided_at: number | null;
  created_at: number;
  changed_at: number;
}

/** What people without write rights wrote on a public repository, before somebody lets it in. */
export interface GitBox {
  issues: GitBoxIssue[];
  total: number;
  /** Further ones that are only at GitHub, because 200 wait already. They come when there is room. */
  more: number;
  /** Issues of the project where a comment or a later text waits. */
  later: { issue_id: string; key: string; title: string; text: boolean; comments: number }[];
}

export interface GitAccept {
  revision: number;
  /** Which comments come along. The others go on waiting at the issue. */
  comments?: { id: string; revision: number }[];
  type_id?: string;
}

/** What GitHub has for an issue that is here. */
export interface GitHubText {
  title: string;
  body: string;
  revision: number;
  /** The author has no write rights, and nobody let this text in yet. */
  waits: boolean;
  comments: GitComment[];
  /** There are more at GitHub than wait here. */
  more_comments: boolean;
}

/** What of it the issue takes. With neither it keeps what it has. */
export interface GitHubTextChoice {
  title?: boolean;
  body?: boolean;
  revision: number;
}

/** What the start page of a workspace shows. */
export interface Home {
  /** The current week of the signed-in person, both days included. */
  week_from: string;
  week_to: string;
  /** Own open issues that are overdue or have a date in this week. */
  this_week: Issue[];
  /** The other own open issues, most pressing first. */
  next: Issue[];
  activity: ActivityEntry[];
}

/** Why an issue waits for the signed-in person. */
export type NeedReason =
  | "question"
  | "plan"
  | "approval"
  | "waiting"
  | "failed"
  | "not_started"
  | "quiet"
  | "status";

export type AgentNeedKind =
  | "signed_out"
  | "runner_away"
  | "disk_low"
  | "unpushed"
  | "proposal"
  | "brain_change"
  | "team_idle";

export interface AgentNeed {
  kind: AgentNeedKind;
  id: string;
  project_id?: string;
  runner_id?: string;
  runner_name?: string;
  agent_id?: string;
  issue_id?: string;
  issue_key?: string;
  program?: string;
  title?: string;
  commits?: number;
  reason: string;
  next_step: string;
  since: number;
}

/** An issue that cannot go on without the signed-in person. */
export interface Need {
  reason: NeedReason;
  /** When it began to wait. */
  since: number;
  wait_cause?: string;
  started_by?: string | null;
  detail?: string;
  next_step?: string;
  issue: Issue;
  /** Only with the reasons "question" and "plan". */
  question: Question | null;
  /** Agent whose chat holds this question or plan when the caller owns that chat. */
  talk_agent_id?: string;
}

export interface NeedQuestion extends Question {
  /** Key of the issue when this non-holding question was asked on someone else's issue. */
  issue_key?: string;
  /** Title of the issue when this non-holding question was asked on someone else's issue. */
  issue_title?: string;
}

export interface NeedsYou {
  /** Of all of them. The answer holds the first ones. */
  total: number;
  items: Need[];
  /** Open questions that hold no issue and wait for the caller, with or without an issue. Counted in total. */
  questions?: NeedQuestion[];
  /** Projects with a box in which something waits. Not in the total. A stored answer may lack it. */
  github?: GitNeed[];
  /** Runner, program, proposal, and brain items waiting for the caller. */
  agents?: AgentNeed[];
  /** Release tag announcements, workflow blocks, and repeated tag-run failures. */
  releases?: ReleaseNeed[];
}

export interface GitNeed {
  project_id: string;
  issues: number;
  /** Issues that are here, with a comment or a later text that waits. */
  later: number;
}

/** What went to the trash together is one entry. */
export interface Trash {
  issues: (Issue & { count: number })[];
  pages: (PageNode & { count: number })[];
}

export interface LiveMessage {
  kind: string;
  workspace_id?: string;
  project_id?: string;
  issue_id?: string;
  talk_id?: string;
  page_id?: string;
  actor_id?: string;
  /** Job ID for job.changed and job.steps, or build ID for build.changed. */
  id?: string;
  /** Newest step sequence number for job.steps. */
  seq?: number;
  /** Runner ID for build.changed so clients refresh only that runner's list. */
  runner_id?: string;
  /** Only of the kind "build": the web app that the server has. */
  build?: string;
}

export interface ImportResult {
  project_id: string;
  created: number;
  /** How many of the new issues and pages are marked as incomplete. */
  incomplete: number;
  failed: { row?: number; id?: string; detail: string }[];
}

/** What came, or in a dry run would come, from a ZIP of Markdown files. */
export interface WikiImport {
  /** In the order of the tree, each after the page above it. */
  pages: ImportedPage[];
  files: number;
  /** The first new page. null in a dry run. */
  page_id: string | null;
  /** At most 1,000, like left_out. The counts are of all. */
  missing: { path: string; target: string }[];
  missing_count: number;
  left_out: { path: string; reason: LeftOutReason }[];
  left_out_count: number;
  /** Links of the form [[Page]], which stay text. */
  wiki_links: number;
  /** Pages with settings on top of which something is not taken. */
  settings: number;
  /** Pages that somebody confirmed where they come from. */
  confirmed: number;
}

export interface ImportedPage {
  path: string;
  /** The path of the page above. */
  parent: string | null;
  title: string;
  icon: string;
  state: PageState;
  archived: boolean;
  page_id: string | null;
}

export type LeftOutReason =
  | "unused"
  | "hidden"
  | "too_large"
  | "not_text"
  | "name"
  | "encoding"
  | "deep"
  | "twice"
  | "link"
  | "encrypted"
  | "broken";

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

export interface PublicSpace {
  id: string;
  name: string;
}

export interface PublicPageNode {
  id: string;
  space_id: string;
  parent_id: string | null;
  title: string;
  icon: string;
  kind: PageKind;
  rank: string;
  updated_at: number;
}

export interface PublicPageTree {
  space: PublicSpace;
  items: PublicPageNode[];
}

export interface PublicFile {
  id: string;
  name: string;
  mime_type: string;
  size: number;
  url: string;
}

/** A wiki page as a visitor gets it. */
export interface PublicWikiPage {
  space: PublicSpace;
  id: string;
  space_id: string;
  parent_id: string | null;
  title: string;
  icon: string;
  kind: PageKind;
  body: string;
  author_name: string;
  updated_at: number;
  files: PublicFile[];
  /** Empty for an HTML page. */
  markdown_url: string;
  /** Empty for a Markdown page. */
  html_url: string;
}

export interface PublicReleaseProject {
  id: string;
  key: string;
  name: string;
  icon: string;
}

export interface PublicRelease {
  id: string;
  name: string;
  release_date: string | null;
  released_at: number | null;
  notes: string;
  markdown_url: string;
}

export interface PublicReleaseList {
  project: PublicReleaseProject;
  items: PublicRelease[];
  total: number;
}

export interface PublicReleaseDetail extends PublicRelease {
  project: PublicReleaseProject;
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

export interface BackupPlace {
  place: "disk" | "s3";
  /** The path of the folder or the name of the bucket. */
  name: string;
  last_success_at: number | null;
  /** Empty when the last attempt went well. */
  last_error: string;
  last_error_at: number | null;
  problem: BackupProblem;
  /** null before the first one. */
  check: BackupCheck | null;
}

/** What administrators have to look at. A backup is late after 36 hours. */
export type BackupProblem = "" | "failed" | "late" | "damaged" | "unchecked";

/** What reading the last nightly backup back found. */
export interface BackupCheck {
  /** The name of the file that was read. */
  archive: string;
  checked_at: number;
  state: "good" | "damaged" | "unchecked";
  error: string;
  issues: number;
  pages: number;
  files: number;
  /** What was not checked. */
  skipped: ("rows" | "load")[];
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
    /** The places of the nightly backups. */
    backups: BackupPlace[];
  };
  jobs: { waiting: number; failed: number };
  webhooks: { waiting: number; failed: number };
  email: { configured: boolean };
  sign_in: {
    password: boolean;
    google: boolean;
    github: boolean;
    oidc: boolean;
    registration: Registration;
  };
  update: VersionUpdate;
  auto_update: AutoUpdateStatus;
}

export type AutoUpdateMode = "off" | "minor" | "major";

export type AutoUpdateAction =
  | ""
  | "nothing"
  | "wait"
  | "install"
  | "installing"
  | "watching"
  | "bad_signature";

export interface AutoUpdateReport {
  state: "started" | "installed" | "rolled-back" | "failed";
  version: string;
  detail: string;
  at: number;
}

export interface AutoUpdateBadSig {
  version: string;
  error: string;
  at: number;
}

export interface AutoUpdateStatus {
  mode: AutoUpdateMode;
  wait_hours: number;
  quiet_start: string;
  quiet_end: string;
  quiet_tz: string;
  paused: boolean;
  last_next_at: number | null;
  last_action: AutoUpdateAction;
  last_reason: string;
  last_candidate: string;
  wait_until: number | null;
  approved_version: string;
  install_now_version: string;
  bad_signature: AutoUpdateBadSig | null;
  reports: AutoUpdateReport[];
}

/** Whether there is a newer Kura. */
export interface VersionUpdate {
  /** off also for a build without a version, unknown without an answer for 7 days. */
  state: "off" | "unknown" | "current" | "available";
  /** Of the newest version, only when it is available. */
  version: string;
  url: string;
  released_at: number | null;
  /** A version since the running one repairs a security fault. */
  security: boolean;
  /** The last look that had an answer. */
  checked_at: number | null;
}

export interface AdminSettings {
  name: string;
  registration: Registration;
  google: boolean;
  /** Google Workspace domains allowed to join without an invitation. */
  google_domains: string[];
  github: boolean;
  workspace_creation: WorkspaceCreation;
  require_email_verification: boolean;
  oidc: boolean;
  /** New people may join through the provider oidc. */
  oidc_join: boolean;
  /** Look for new versions once a day. */
  version_check: boolean;
  /** Days to keep runner job step logs and finished builds. */
  job_steps_days: number;
  auto_update_mode: AutoUpdateMode;
  auto_update_wait_hours: number;
  auto_update_quiet_start: string;
  auto_update_quiet_end: string;
  auto_update_quiet_tz: string;
  auto_update_paused: boolean;
  reports_project_id: string;
  reports_enabled: boolean;
  reports_reason: string;
}

export type AuthProviderSource = "none" | "env" | "db";

export interface AuthProvider {
  provider: Provider;
  source: AuthProviderSource;
  configured: boolean;
  enabled: boolean;
  client_id: string;
  has_secret: boolean;
  redirect_url: string;
  issuer: string;
  name: string;
  trust_email: boolean;
  join: boolean;
  allowed_domains: string[];
}

export interface AuthProviderInput {
  client_id: string;
  client_secret?: string;
  issuer?: string;
  name?: string;
  trust_email?: boolean;
  enabled?: boolean;
}

export type ReportKind = "missing" | "broken";
export type ReportState = "received" | "in_progress" | "released" | "declined" | "done";

export interface ReportQuestion {
  id: string;
  body: string;
  created_at: number;
}

export interface IssueReportQuestion {
  id: string;
  asked_by: string | null;
  body: string;
  created_at: number;
}

export interface UserReport {
  number: number;
  code: string;
  kind: ReportKind;
  title: string;
  state: ReportState;
  reason: string;
  version: string;
  open_question: string;
  open_questions?: ReportQuestion[];
  created_at: number;
  updated_at: number;
}

export interface ReportInput {
  kind: ReportKind;
  title: string;
  body?: string;
  workspace_id?: string;
}

export interface IssueReport {
  sender_id: string | null;
  sender_name: string;
  kind: ReportKind;
  created_at: number;
  open_questions?: IssueReportQuestion[];
}

/** What a webhook can be about. */
export type WebhookKind =
  | AgentWebhookKind
  | "agent.approval_needed"
  | "issue.created"
  | "issue.assigned"
  | "issue.status"
  | "issue.updated"
  | "issue.deleted"
  | "issue.due"
  | "issue.overdue"
  | "page.published"
  | "page.updated"
  | "page.deleted"
  | "sprint.started"
  | "sprint.closed"
  | "release.released";

/** The only kinds of a webhook with an agent_id. A stop is the one that does not wake the agent. */
export type AgentWebhookKind = "agent.assigned" | "agent.stopped" | "comment.created" | "mentioned";

export interface Webhook {
  id: string;
  workspace_id: string;
  project_id: string | null;
  agent_id: string | null;
  name: string;
  url: string;
  event_kinds: WebhookKind[];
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
  event_kinds?: WebhookKind[];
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
  kind: WebhookKind | "webhook.test";
  state: "pending" | "delivered" | "failed";
  attempts: number;
  status_code: number | null;
  last_error: string;
  created_at: number;
  delivered_at: number | null;
}

// Runners, limits, team, talks, proposals and planned work

export type RunnerProgramName = "claude code" | "codex" | "antigravity" | "opencode";
export type RunnerState = "online" | "offline" | "paused" | "quiet";
export type QuietWeekday = "mon" | "tue" | "wed" | "thu" | "fri" | "sat" | "sun";

export interface QuietHours {
  enabled: boolean;
  days?: QuietWeekday[];
  from?: string;
  to?: string;
}

export interface UnpushedWorktree {
  issue_key: string;
  branch?: string;
  reason: string;
  bytes: number;
  commits?: number;
  /** When Kura removes the copy by itself, for work that is done and merged. */
  removes_at?: number;
}

export interface RunnerWorktreeAction {
  id: string;
  runner_id: string;
  issue_key: string;
  branch: string;
  commits: number;
  action: "discard" | "push";
  state: "queued" | "sent" | "done" | "failed";
  detail: string;
  requested_by: string | null;
  created_at: number;
  updated_at: number;
}

export interface ProjectLeakAllow {
  id: string;
  project_id: string;
  pattern: string;
  created_by: string | null;
  created_at: number;
}

export interface BrainUndoConflict {
  page_id: string;
  expected_revision: number;
  current_revision: number;
  current_title: string;
  current_body: string;
  before_title: string;
  before_body: string;
  after_title: string;
  after_body: string;
}

export interface JobsPage {
  jobs: AgentJob[];
  next_cursor: string | null;
}

export interface RunnerModel {
  id: string;
  label?: string;
  efforts?: string[];
  default?: boolean;
}

export interface RunnerProgram {
  version: string;
  signed_in: boolean;
  detail: string;
  signed_out?: boolean;
  signed_out_at?: number;
  limit_until?: number;
  sandbox_ok?: boolean;
  sandbox_detail?: string;
  models?: RunnerModel[];
}

export interface RunnerDiskDefaults {
  disk_limit_gb: number;
  worktree_days: number;
  build_disk_limit_gb: number;
  build_copy_hours: number;
  min_free_gb: number;
}

export interface RunnerDisk {
  disk_limit_gb: number | null;
  worktree_days: number | null;
  build_disk_limit_gb: number | null;
  build_copy_hours: number | null;
  min_free_gb: number | null;
  defaults: RunnerDiskDefaults;
  clean_request_id?: string;
  clean_requested_at?: number;
}

export interface RunnerDiskInput {
  disk_limit_gb?: number | null;
  worktree_days?: number | null;
  build_disk_limit_gb?: number | null;
  build_copy_hours?: number | null;
  min_free_gb?: number | null;
}

export interface RunnerFinishing {
  version: string;
  running_jobs: number;
  last_seen_at: number | null;
}

export interface Runner {
  id: string;
  name: string;
  version: string;
  restart_due: boolean;
  restart_version?: string;
  platform: string;
  programs: Record<string, RunnerProgram>;
  programs_checked_at?: number;
  check_request_id?: string;
  check_requested_at?: number;
  max_jobs: number;
  build_places: number;
  build_ready: boolean;
  browser_ready: boolean;
  paused_at: number | null;
  quiet_hours: QuietHours;
  in_quiet_hours: boolean;
  disk_used_bytes: number;
  disk_runner_bytes?: number;
  disk_build_bytes?: number;
  disk_free_bytes?: number;
  disk_total_bytes?: number;
  disk_low: boolean;
  disk: RunnerDisk;
  unpushed_worktrees: UnpushedWorktree[];
  memory_bytes: number;
  in_container?: boolean;
  created_at: number;
  last_seen_at: number | null;
  online: boolean;
  state: RunnerState;
  running_jobs: number;
  finishing?: RunnerFinishing;
}

export interface RunnerInput {
  name?: string;
  max_jobs?: number;
  build_places?: number;
  paused?: boolean;
  quiet_hours?: QuietHours;
  disk?: RunnerDiskInput;
}

export type AgentBuildState = "waiting" | "running" | "done" | "failed" | "time" | "stopped";

export interface AgentBuild {
  id: string;
  job_id: string;
  issue_id: string | null;
  issue_key: string;
  project_id: string;
  runner_id: string | null;
  command: string;
  state: AgentBuildState;
  sort_order: number;
  queued_at: number;
  started_at: number | null;
  ended_at: number | null;
  exit_code: number | null;
}

export interface ProjectEnvVar {
  name: string;
  value: string;
  updated_by: string | null;
  updated_at: number;
}

export interface SetupWakes {
  assigned: boolean;
  answered: boolean;
  comment: boolean;
  mentioned: boolean;
  ci: boolean;
}

export interface AgentSetup {
  agent_id: string;
  runner_id: string | null;
  program: RunnerProgramName;
  model: string;
  effort: string;
  fallback_program: RunnerProgramName | "";
  fallback_model: string;
  fallback_effort: string;
  fallback_signed_out: boolean;
  repair_model: string;
  repair_effort: string;
  instructions: string;
  wakes: SetupWakes;
  works_for: "owner" | "managers" | "members";
  works_for_agents: string[];
  own_programs: boolean;
  at_once: number;
  max_minutes: number;
  max_job_tokens: number;
  max_day_tokens: number;
  day_tokens_used: number;
  git_name: string;
  git_email: string;
  brain_after_web: boolean;
  enabled: boolean;
}

export interface AgentSetupInput {
  runner_id?: string | null;
  program: RunnerProgramName;
  model?: string;
  effort?: string;
  fallback_program?: RunnerProgramName | "";
  fallback_model?: string;
  fallback_effort?: string;
  fallback_signed_out?: boolean;
  repair_model?: string;
  repair_effort?: string;
  instructions?: string;
  wakes?: SetupWakes;
  works_for?: "owner" | "managers" | "members";
  works_for_agents?: string[];
  own_programs?: boolean;
  at_once?: number;
  max_minutes?: number;
  max_job_tokens?: number;
  max_day_tokens?: number;
  git_name?: string;
  git_email?: string;
  brain_after_web?: boolean;
  stop_running?: boolean;
  enabled: boolean;
}

export type AgentJobState =
  | "queued"
  | "running"
  | "waiting"
  | "done"
  | "failed"
  | "stopped"
  | "canceled";

export interface AgentJob {
  id: string;
  agent_id: string | null;
  issue_id: string | null;
  talk_id: string | null;
  project_id: string;
  runner_id: string | null;
  program: string;
  model?: string;
  effort?: string;
  fallback_reason?: "limit" | "signed_out" | "";
  choice_reason?: "repair" | "repair_after_fail" | "";
  reason: string;
  state: AgentJobState;
  attempt: number;
  detail: string;
  wait_cause?: string;
  started_by?: string | null;
  branch?: string;
  talk_title?: string;
  not_before: number | null;
  created_at: number;
  started_at: number | null;
  ended_at: number | null;
  /** Fresh input + cache writes + output. Cached reads are excluded. */
  tokens_used: number;
  cache_read_tokens: number;
  runner_away: boolean;
  brain: JobBrainStats;
}

export interface JobStep {
  job_id: string;
  seq: number;
  attempt: number;
  kind: "text" | "tool" | "result" | "message" | "status" | "error";
  title: string;
  body: string;
  at: number;
  ms: number;
}

export interface JobSummaryPull {
  number: number;
  title: string;
  url: string;
  state: "open" | "draft" | "merged" | "closed";
  build_state?: "running" | "passed" | "failed";
  build_url?: string;
}

export interface JobSummaryCode {
  commits: number;
  files_changed?: number;
  lines_added?: number;
  lines_removed?: number;
}

export interface JobSummaryIssue {
  id: string;
  key: string;
  title: string;
  action: "created" | "changed";
  status_from?: string;
  status_to?: string;
  changes?: string[];
}

export interface JobSummaryIssues {
  items: JobSummaryIssue[];
  total: number;
  more: number;
  hidden: number;
}

export interface JobSummaryComment {
  id: string;
  target_kind: "issue" | "page";
  target_id: string;
  target_key?: string;
  target_text: string;
  project_key?: string;
}

export interface JobSummaryComments {
  items: JobSummaryComment[];
  total: number;
  more: number;
  hidden: number;
}

export interface JobSummaryPage {
  id: string;
  space_id: string;
  project_key?: string;
  title: string;
  action: "created" | "updated";
}

export interface JobSummaryPages {
  items: JobSummaryPage[];
  total: number;
  more: number;
  hidden: number;
}

export interface JobSummaryBrainChange {
  id: string;
  target: "core" | "note";
  action: "add" | "update" | "remove" | "core";
  status: "applied" | "pending" | "rejected" | "undone";
  title: string;
}

export interface JobSummaryBrain {
  items: JobSummaryBrainChange[];
  total: number;
  more: number;
  hidden: number;
}

export interface JobSummaryBuild {
  id: string;
  command: string;
  state: "waiting" | "running" | "done" | "failed" | "time" | "stopped";
  exit_code?: number;
}

export interface JobSummaryBuilds {
  total: number;
  failed: number;
  items: JobSummaryBuild[];
  more: number;
}

export interface JobSummaryOpenEnd {
  kind: "question" | "plan" | "unpushed";
  count?: number;
  detail?: string;
}

export interface JobSummary {
  job_id: string;
  state: AgentJobState;
  empty: boolean;
  pull_request?: JobSummaryPull;
  code?: JobSummaryCode;
  issues: JobSummaryIssues;
  comments: JobSummaryComments;
  pages: JobSummaryPages;
  brain: JobSummaryBrain;
  builds?: JobSummaryBuilds;
  tokens_used: number;
  cache_read_tokens: number;
  work_ms: number;
  open_ends: JobSummaryOpenEnd[];
}

export interface ProjectTeamSummary {
  user_id: string;
  name: string;
  agent_count: number;
  working: number;
}

export interface AgentLimitWait {
  cause: "day_limit" | "month_limit" | "limit" | "signed_out" | "program_missing" | "sandbox";
  used?: number;
  allowed?: number;
  resume_at?: number;
  waiting: number;
}

export interface TeamNode {
  id: string;
  project_id: string;
  team_of: string;
  role: string;
  purpose: string;
  duty: "auto" | "divides" | "works";
  effective_duty: "divides" | "works";
  has_children: boolean;
  agent_id: string;
  agent_name: string;
  owner_id: string;
  parent_id: string | null;
  position: number;
  program: RunnerProgramName | null;
  model: string | null;
  effort: string | null;
  instructions: string | null;
  created_at: number;
  updated_at: number;
  effective_program: string;
  effective_model: string;
  effective_effort: string;
  effective_instructions: string;
  has_setup: boolean;
  setup_enabled: boolean;
  has_runner: boolean;
  active_job?: AgentJob;
  limit_wait?: AgentLimitWait;
  tokens_today: number;
}

export interface TeamNodeInput {
  role: string;
  purpose?: string;
  duty?: "auto" | "divides" | "works";
  agent_id: string;
  parent_id?: string | null;
  position?: number;
  program?: RunnerProgramName | null;
  model?: string | null;
  effort?: string | null;
  instructions?: string | null;
}

export interface TeamNodePatch {
  role?: string;
  purpose?: string;
  duty?: "auto" | "divides" | "works";
  agent_id?: string;
  parent_id?: string | null;
  position?: number;
  program?: string | null;
  model?: string | null;
  effort?: string | null;
  instructions?: string | null;
}

export interface TalkWaiter {
  id: string;
  agent_id: string;
  agent_name: string;
  issue_id: string;
  issue_key: string;
  since: number;
}

export type TalkMessageKind =
  | "message"
  | "answer"
  | "agent_answer"
  | "no_answer"
  | "question"
  | "plan";

export type TalkNoAnswerReason = "paused" | "no_runner" | "runner_away" | "job_ended" | "timeout";

export interface ProjectTalk {
  id: string;
  project_id: string;
  agent_id: string;
  agent_name: string;
  unread: boolean;
  open_questions: number;
  has_setup: boolean;
  created_at: number;
  updated_at: number;
  job: AgentJob | null;
  waiting_for: TalkWaiter[];
}

export interface TalkMessage {
  id: string;
  job_id: string;
  kind: TalkMessageKind;
  author_id: string | null;
  agent_id?: string;
  agent_name?: string;
  issue_id?: string;
  issue_key?: string;
  reason?: TalkNoAnswerReason;
  late?: boolean;
  body: string;
  question?: Question;
  created_at: number;
  delivered_at: number | null;
}

export interface AgentProposal {
  id: string;
  project_id: string;
  proposed_by: string | null;
  role: string;
  program: RunnerProgramName;
  model: string;
  effort: string;
  fallback_program: RunnerProgramName | "";
  fallback_model: string;
  fallback_effort: string;
  fallback_signed_out: boolean;
  repair_model: string;
  repair_effort: string;
  instructions: string;
  reason: string;
  state: "open" | "accepted" | "refused";
  decided_by: string | null;
  decided_at: number | null;
  node_id: string | null;
  agent_id: string | null;
  created_at: number;
}

export interface AcceptProposalInput {
  runner_id?: string | null;
  name?: string;
  fallback_program?: RunnerProgramName | "";
  fallback_model?: string;
  fallback_effort?: string;
  fallback_signed_out?: boolean;
  repair_model?: string;
  repair_effort?: string;
  works_for?: "owner" | "managers" | "members";
  at_once?: number;
  max_minutes?: number;
  max_job_tokens?: number;
  max_day_tokens?: number;
  enabled?: boolean;
}

export interface AcceptedProposal {
  proposal: AgentProposal;
  agent: Member;
  setup: AgentSetup;
  node: TeamNode;
}

export interface QuickTeamAgentInput {
  program: RunnerProgramName;
  model?: string;
  effort?: string;
  name?: string;
  runner_id?: string;
  parent_id?: string | null;
}

export interface QuickTeamAgentResult {
  agent: Member;
  setup: AgentSetup;
  node: TeamNode;
  project_changed: string[];
  needs_manager?: string[];
}

export interface PlannedWork {
  id: string;
  project_id: string;
  template_id: string | null;
  title: string;
  description: string;
  agent_id: string | null;
  created_by: string | null;
  time_zone: string;
  run_time: string;
  recurrence: string | null;
  next_run_date: string;
  next_run_at: number;
  last_issue_id: string | null;
  last_run_at: number | null;
  last_skipped_at: number | null;
  enabled: boolean;
  created_at: number;
  updated_at: number;
}

export interface PlannedWorkInput {
  template?: string | null;
  title?: string;
  description?: string;
  agent_id?: string | null;
  date: string;
  time: string;
  recurrence?: string | null;
  enabled?: boolean;
}

export interface PlannedWorkPatch {
  template?: string | null;
  title?: string;
  description?: string;
  agent_id?: string | null;
  date?: string;
  time?: string;
  recurrence?: string | null;
  enabled?: boolean;
}

// Brain, job brain stats, and wiki skills

export interface JobBrainStats {
  role_bytes: number;
  common_bytes: number;
  project_bytes: number;
  task_bytes: number;
  skills_bytes: number;
  total_bytes: number;
  new_session: boolean;
  outside: boolean;
  turn_ran: boolean;
  turn_input: number;
  turn_cache_write: number;
  turn_cache_read: number;
  turn_output: number;
  turn_tokens: number;
}

export type BrainScope = "common" | "project";

export interface BrainNoteRef {
  id: string;
  title: string;
  revision: number;
  bytes: number;
  updated_at: number;
}

export interface BrainNoteDetail {
  id: string;
  scope: BrainScope;
  project_id: string | null;
  kind: "core" | "note";
  title: string;
  body: string;
  revision: number;
  bytes: number;
  updated_at: number;
  revisions: Revision[];
}

export interface BrainCore {
  page_id: string | null;
  body: string;
  revision: number;
  bytes: number;
  limit: number;
  updated_at: number;
}

export interface BrainPin {
  id: string;
  agent_id: string;
  project_id: string | null;
  rule: string;
  pinned_by: string | null;
  created_at: number;
}

export interface BrainScopeView {
  scope: BrainScope;
  project_id: string | null;
  core: BrainCore;
  pins: BrainPin[];
  notes: BrainNoteRef[];
  pending_count: number;
}

export interface BrainProjectSummary {
  project_id: string;
  project_key: string;
  project_name: string;
  note_count: number;
  pending_count: number;
}

export interface BrainUsageSummary {
  jobs: number;
  turn_jobs: number;
  total_bytes: number;
  turn_input: number;
  turn_cache_write: number;
  turn_cache_read: number;
  turn_output: number;
  turn_tokens: number;
}

export interface BrainView {
  agent_id: string;
  common: BrainScopeView | null;
  project: BrainScopeView | null;
  projects: BrainProjectSummary[];
  usage: BrainUsageSummary | null;
}

export interface BrainChange {
  id: string;
  agent_id: string;
  project_id: string | null;
  job_id: string | null;
  issue_id: string | null;
  issue_key: string;
  page_id: string | null;
  target: "core" | "note";
  action: "add" | "update" | "remove" | "core";
  status: "applied" | "pending" | "rejected" | "undone";
  title: string;
  reason: string;
  before_title: string;
  before_body: string;
  after_title: string;
  after_body: string;
  diff: string;
  before_revision: number | null;
  after_revision: number | null;
  author_id: string | null;
  decided_by: string | null;
  decided_at: number | null;
  created_at: number;
}

export interface BrainCoreInput {
  project_id?: string | null;
  body: string;
  revision?: number;
}

export interface BrainNoteInput {
  project_id?: string | null;
  title: string;
  body: string;
}

export interface BrainNoteUpdateInput {
  title?: string;
  body?: string;
  revision?: number;
}

export interface BrainPinInput {
  project_id?: string | null;
  rule: string;
}

export interface SkillInput {
  line: string;
}

export interface SkillPage {
  page_id: string;
  space_id: string;
  project_id: string | null;
  title: string;
  line: string;
  revision: number;
  approved_revision: number | null;
  approved: boolean;
  needs_approval: boolean;
  updated_at: number;
}

/** "all" is for admins of the workspace: the conversations of everybody. */
export type ConversationTab = "you" | "others" | "finished" | "all";

export interface ConversationIssue {
  id: string;
  key: string;
  title: string;
}

export interface Conversation {
  id: string;
  type: "question" | "messages";
  question: Question | null;
  issue: ConversationIssue | null;
  project_id: string;
  from_id: string | null;
  to_id: string | null;
  to_ids?: string[];
  text: string;
  waits_since: number | null;
  last_at: number;
}

export interface ConversationCounts {
  you: number;
  others: number;
}

export interface ConversationList {
  items: Conversation[];
  next: string | null;
  counts: ConversationCounts;
}

export interface ConversationMessagesPage {
  items: Comment[];
  next: string | null;
  issue: ConversationIssue;
  project_id: string;
  agent_a: string | null;
  agent_b: string | null;
}

// Short links

export interface ShortLink {
  code: string;
  url: string;
}

// Automations

export type AutomationTriggerOn =
  | "issue.created"
  | "issue.changed"
  | "issue.resolved"
  | "issue.reopened"
  | "comment.created"
  | "issue.overdue"
  | "pull.merged"
  | "pull.failed"
  | "pull.opened"
  | "release.released"
  | "schedule";

export type AutomationTriggerBy = "people" | "agents";

export interface AutomationTrigger {
  on: AutomationTriggerOn;
  field?: string;
  from?: string[];
  to?: string[];
  by?: AutomationTriggerBy;
  author?: string;
  every?: string;
  time?: string;
  date?: string;
}

export type AutomationAction =
  | {
      do: "set";
      status_id?: string;
      type_id?: string;
      priority?: string;
      assignee_id?: string;
      sprint_id?: string;
      add_label_ids?: string[];
      remove_label_ids?: string[];
      due_in_days?: number;
    }
  | { do: "comment"; text: string }
  | {
      do: "create_issue";
      title: string;
      description?: string;
      child?: boolean;
      status_id?: string;
      type_id?: string;
      priority?: string;
      assignee_id?: string;
      sprint_id?: string;
      add_label_ids?: string[];
      due_in_days?: number;
    }
  | { do: "link"; kind: IssueLinkKind; issue_id: string }
  | { do: "notify"; to: string[]; text: string }
  | { do: "start_agent"; agent_id: string; text?: string };

export type AutomationActionKind = AutomationAction["do"];

export interface Automation {
  id: string;
  project_id: string;
  name: string;
  enabled: boolean;
  trigger: AutomationTrigger;
  condition: Record<string, string>;
  actions: AutomationAction[];
  after_rules: boolean;
  max_per_hour: number;
  runs_as: string | null;
  /** IANA time zone it runs in (for an agent, its owner's), or null without runs_as. */
  runs_as_time_zone: string | null;
  created_by: string | null;
  off_reason: string | null;
  failures: number;
  next_run_at: number | null;
  last_run_at: number | null;
  revision: number;
  created_at: number;
  updated_at: number;
}

export interface AutomationInput {
  name?: string;
  enabled?: boolean;
  trigger?: AutomationTrigger;
  condition?: Record<string, string>;
  actions?: AutomationAction[];
  after_rules?: boolean;
  max_per_hour?: number;
  revision?: number;
}

export interface AutomationTryInput extends AutomationInput {
  automation_id?: string;
}

export type AutomationRunState = "queued" | "done" | "skipped" | "failed";

export interface AutomationRunStep {
  do: string;
  note: string;
  issue_id?: string;
}

export interface AutomationRun {
  id: string;
  automation_id: string;
  issue_id: string | null;
  issue_key?: string;
  title?: string;
  state: AutomationRunState;
  reason: string;
  steps: AutomationRunStep[];
  on: string;
  field?: string;
  actor_id: string | null;
  /** The automation that made the change that started it; actor_id is whose rights it used. */
  automation?: string;
  more?: number;
  depth: number;
  /** When a run begins that waits for a later hour. */
  starts_at?: number;
  created_at: number;
  ended_at: number | null;
}

export interface AutomationTrialIssue {
  issue_id: string;
  key: string;
  title: string;
  at: number;
}

export interface AutomationTrial {
  days: number;
  matched: number;
  runs: number;
  issues: AutomationTrialIssue[];
  partly: boolean;
  note?: string;
}

// External imports (Jira)

export type ImportSourceKind = "jira_cloud" | "jira_server";
export type ImportMode = "dry_run" | "import";
export type ImportState = "running" | "waiting" | "stopped" | "failed" | "done";
export type JiraTypeLevel = "epic" | "standard" | "subtask";
export type JiraStatusCategory = "backlog" | "todo" | "in_progress" | "done";
export type JiraPriority = "none" | "low" | "medium" | "high" | "urgent";

export interface ImportConnection {
  id: string;
  workspace_id: string;
  kind: ImportSourceKind;
  address: string;
  account: string;
  has_token: boolean;
  token_expires_at: number | null;
  created_by: string | null;
  created_at: number;
  updated_at: number;
}

export interface ImportConnectionInput {
  kind: ImportSourceKind;
  address: string;
  account?: string;
  token: string;
}

export interface ImportSourceProject {
  id: string;
  key: string;
  name: string;
  description: string;
  project_type_key: string;
  archived: boolean;
  key_valid: boolean;
  key_issue: string;
  suggested_key: string;
}

export interface ImportCount {
  done: number;
  total: number;
}

export interface ImportNote {
  id: string;
  import_id: string;
  reason: string;
  external_id: string;
  detail: string;
  data: unknown;
  created_at: number;
}

export interface JiraPersonChoice {
  user_id: string;
  add_to_project: boolean;
}

export interface JiraMapping {
  target_key: string;
  types: Record<string, string>;
  statuses: Record<string, string>;
  priorities: Record<string, string>;
  points_field: string;
  start_date_field: string;
  people: Record<string, JiraPersonChoice>;
  credit_others: boolean;
  include_history: boolean;
}

export interface JiraMappingInput {
  target_key?: string;
  types?: Record<string, string>;
  statuses?: Record<string, string>;
  priorities?: Record<string, string>;
  points_field?: string;
  start_date_field?: string;
  people?: Record<string, JiraPersonChoice>;
  credit_others?: boolean;
  include_history?: boolean;
  outside?: boolean;
}

export interface ImportCheckInput {
  source_key: string;
  target_key?: string;
  mapping?: JiraMappingInput;
  outside?: boolean;
}

export interface JiraStartInput extends JiraMappingInput {
  project_id?: string;
  outside?: boolean;
}

export interface JiraDryRunCounts {
  issues: number;
  restricted_issues: number;
  too_large_issues: number;
  comments: number;
  internal_comments: number;
  restricted_comments: number;
  worklogs: number;
  restricted_worklogs: number;
  links: number;
  cross_project_links: number;
  epic_as_relates: number;
  subtasks_promoted: number;
  remote_links: number;
  dropped_remote_links: number;
  files: number;
  restricted_files: number;
  oversized_files: number;
  file_bytes: number;
  labels: number;
  components: number;
  versions: number;
  sprints: number;
  earlier_sprints: number;
  demoted_sprints: number;
  watchers: number;
  votes: number;
  custom_fields: number;
  unsupported_fields: number;
  field_overflows: number;
  invalid_estimates: number;
  start_after_due: number;
  max_issue_number: number;
}

export interface JiraDryRunType {
  id: string;
  name: string;
  kura_name: string;
  subtask: boolean;
  hierarchy_level: number;
  level: JiraTypeLevel;
  truncated?: boolean;
}

export interface JiraDryRunStatus {
  id: string;
  name: string;
  kura_name: string;
  jira_category: string;
  category: JiraStatusCategory;
  unknown_category?: boolean;
  added?: boolean;
  name_truncated?: boolean;
}

export interface JiraDryRunPriority {
  id: string;
  name: string;
  priority: JiraPriority;
  known: boolean;
}

export interface JiraPriorityMerge {
  priority: JiraPriority;
  names: string[];
}

export interface JiraFieldCandidate {
  id: string;
  name: string;
  schema: string;
}

export interface JiraSpecialFields {
  sprint_field_id?: string;
  epic_link_field_id?: string;
  rank_field_id?: string;
  points_field_id?: string;
  start_date_field_id?: string;
  points_candidates?: JiraFieldCandidate[];
  start_date_candidates?: JiraFieldCandidate[];
}

export interface JiraDryRunField {
  id: string;
  name: string;
  kura_name: string;
  schema_type: string;
  schema_custom?: string;
  kura_type?: string;
  mode: "direct" | "as_text" | "unsupported";
  issue_count: number;
  overflow_count?: number;
  option_count?: number;
  too_many_options?: boolean;
}

export interface JiraDryRunLabel {
  name: string;
  reused: boolean;
}

export interface JiraDryRunRelease {
  id: string;
  name: string;
  notes: string;
  release_date: string | null;
  state: "planned" | "released" | "archived";
  truncated?: boolean;
}

export interface JiraDryRunSprint {
  id: number;
  name: string;
  goal: string;
  jira_state: string;
  state: "planned" | "active" | "closed";
  start_date: string | null;
  end_date: string | null;
  activated_date?: string;
  complete_date?: string;
  demoted?: boolean;
  truncated?: boolean;
}

export interface JiraDryRunPerson {
  jira_key: string;
  display_name: string;
  email: string;
  email_state: "missing" | "masked" | "present";
  proposed_user_id: string;
  proposed_user_name: string;
  match_reason: string;
  user_id: string;
  add_to_project: boolean;
  issue_count: number;
  comment_count: number;
  worklog_count: number;
}

export interface JiraDryRunItem {
  kind: string;
  count: number;
  detail: string;
}

export interface JiraDryRunRefusal {
  code: string;
  target: string;
  detail: string;
  size_bytes?: number;
  limit_bytes?: number;
  suggested_key?: string;
}

export interface JiraDryRun {
  ready_to_start: boolean;
  project: {
    source_key: string;
    name: string;
    description: string;
    visibility: string;
    archived: boolean;
    has_lead: boolean;
    lead_name?: string;
  };
  key_valid: boolean;
  key_issue: string;
  suggested_key: string;
  counts: JiraDryRunCounts;
  types: JiraDryRunType[];
  statuses: JiraDryRunStatus[];
  added_statuses: string[];
  priorities: JiraDryRunPriority[];
  priority_merges: JiraPriorityMerge[];
  special_fields: JiraSpecialFields;
  custom_fields: JiraDryRunField[];
  has_resolution: boolean;
  has_components: boolean;
  has_original_estimate: boolean;
  has_rank: boolean;
  labels: JiraDryRunLabel[];
  releases: JiraDryRunRelease[];
  sprints: JiraDryRunSprint[];
  people: JiraDryRunPerson[];
  relates_links: Record<string, number>;
  max_upload_bytes: number;
  disk_free_bytes: number | null;
  left_out: JiraDryRunItem[];
  warnings: JiraDryRunItem[];
  refused: JiraDryRunRefusal[];
}

export interface ImportRun {
  id: string;
  workspace_id: string;
  connection_id: string | null;
  project_id: string | null;
  source: string;
  source_site: string;
  source_key: string;
  source_name: string;
  target_key: string;
  mode: ImportMode;
  state: ImportState;
  mapping: JiraMapping;
  dry_run: JiraDryRun | null;
  counts: Record<string, ImportCount>;
  note_counts: Record<string, number>;
  wait_until: number | null;
  progress_at: number;
  stop_reason: string;
  outside: boolean;
  started_by: string | null;
  started_via: "web" | "api" | "mcp";
  finished_at: number | null;
  last_turn_at: number | null;
  created_at: number;
  updated_at: number;
}

export interface JiraReportRow {
  kind: string;
  jira_count: number;
  imported_count: number;
  existing_count: number;
  skipped_count: number;
  difference: number;
  detail: string;
}

export interface JiraReportDiff {
  kind: string;
  count: number;
  detail: string;
}

export interface JiraImportReport {
  import_id: string;
  project_id: string;
  source: string;
  source_key: string;
  target_key: string;
  state: ImportState;
  second_run: boolean;
  rows: JiraReportRow[];
  differences: JiraReportDiff[];
  note_counts: Record<string, number>;
  restricted_issue_keys: string[];
  incomplete_count: number;
  vouched: boolean;
  withheld: boolean;
  priority_merges: JiraPriorityMerge[];
  relates_links: Record<string, number>;
}
