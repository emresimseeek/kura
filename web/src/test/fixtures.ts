import type {
  Account,
  Instance,
  Issue,
  IssueDetail,
  IssueTemplate,
  Project,
  ProjectDetail,
  Status,
  User,
  Workspace,
} from "@/api/types";

const time = Date.UTC(2026, 0, 15, 9);

export const instance: Instance = {
  needs_setup: false,
  name: "Kura",
  registration: "closed",
  workspace_creation: "everyone",
  providers: [],
  oidc_name: "",
  email: false,
  max_upload_bytes: 25 * 1024 * 1024,
  version: "0.1.0",
  build: "",
};

export function makeUser(values: Partial<User> = {}): User {
  return {
    id: "user-1",
    kind: "human",
    owner_id: null,
    program_of: null,
    program: null,
    email: "mira@example.com",
    name: "Mira Stone",
    avatar_file_id: null,
    locale: "en",
    time_zone: "UTC",
    is_admin: false,
    disabled_at: null,
    created_at: time,
    updated_at: time,
    ...values,
  };
}

export function makeAccount(values: Partial<Account> = {}): Account {
  return {
    ...makeUser(),
    has_password: true,
    two_factor: false,
    providers: [],
    email_verified: true,
    pending_email: null,
    week_start: "monday",
    project_view: "board",
    theme_mode: null,
    theme_ground: "kura",
    theme_accent: "none",
    theme_font: "geist",
    theme_code_font: "geist-mono",
    ...values,
  };
}

export function makeWorkspace(values: Partial<Workspace> = {}): Workspace {
  return {
    id: "workspace-1",
    slug: "acme",
    name: "Acme",
    description: "",
    standards_enabled: false,
    dates_from: null,
    role: "owner",
    created_at: time,
    updated_at: time,
    ...values,
  };
}

export function makeProject(values: Partial<Project> = {}): Project {
  return {
    id: "project-1",
    workspace_id: "workspace-1",
    key: "WEB",
    name: "Website",
    description: "",
    icon: "",
    visibility: "workspace",
    sprints_enabled: false,
    agent_approval: false,
    release_auto: false,
    agent_quiet_minutes: 60,
    agent_take_back: false,
    agents_run: false,
    agents_rights: "pull_request",
    agents_build: false,
    agents_internet: "read",
    agents_found: "backlog",
    agents_merge: "person",
    agents_month_tokens: 100_000_000,
    agents_reviewer_id: null,
    agents_review_rounds: 3,
    parent_done: "off",
    archive_after_days: 0,
    sprints_auto: false,
    sprints_auto_by: null,
    standards: "inherit",
    standards_enabled: false,
    dates: "inherit",
    dates_from: null,
    rank: "a",
    archived_at: null,
    created_at: time,
    updated_at: time,
    access: "manage",
    issue_count: 12,
    done_count: 3,
    finished_recently: 2,
    next_due_date: null,
    statuses: [],
    types: [],
    ...values,
  };
}

const status = (slug: string, name: string, category: Status["category"], color: string) => ({
  id: `status-${slug}`,
  project_id: "project-1",
  name,
  slug,
  category,
  color,
  icon: "",
  waits_for_person: false,
  rank: slug,
});

export function makeProjectDetail(values: Partial<ProjectDetail> = {}): ProjectDetail {
  return {
    ...makeProject(),
    agent_text: "",
    agents_month_tokens_used: 0,
    statuses: [
      status("backlog", "Backlog", "backlog", "gray"),
      status("todo", "Todo", "todo", "gray"),
      status("in-progress", "In Progress", "in_progress", "amber"),
      status("done", "Done", "done", "green"),
    ],
    types: [
      {
        id: "type-task",
        project_id: "project-1",
        name: "Task",
        icon: "task",
        level: "standard",
        plan_first_at: null,
        rank: "a",
      },
    ],
    transitions: [],
    fields: [],
    members: [],
    space_id: "space-1",
    required_fields: {},
    ...values,
  };
}

export function makeIssueTemplate(values: Partial<IssueTemplate> = {}): IssueTemplate {
  return {
    id: "template-1",
    project_id: "project-1",
    name: "Bug report",
    title: "Something is broken",
    description: "What happened, and where?",
    type_id: "type-task",
    priority: "none",
    assignee_id: null,
    estimate: null,
    label_ids: [],
    fields: {},
    sub_issues: [],
    left_out: [],
    is_default: false,
    created_by: "user-1",
    created_at: 1,
    updated_at: 1,
    ...values,
  };
}

export function makeIssue(values: Partial<Issue> = {}): Issue {
  return {
    id: "issue-1",
    project_id: "project-1",
    number: 1,
    key: "WEB-1",
    type_id: "type-task",
    parent_id: null,
    status_id: "status-todo",
    sprint_id: null,
    title: "Write the welcome text",
    priority: "none",
    assignee_id: null,
    reporter_id: "user-1",
    estimate: null,
    start_date: null,
    due_date: null,
    recurrence: null,
    agent_state: null,
    open_question: null,
    agent_seen_at: null,
    rank: "a",
    revision: 1,
    resolved_at: null,
    archived_at: null,
    deleted_at: null,
    created_at: time,
    updated_at: time,
    label_ids: [],
    fields: {},
    comment_count: 0,
    blocked: false,
    child_count: 0,
    child_done_count: 0,
    checklist_total: 0,
    checklist_done: 0,
    pull_request_state: null,
    build_state: null,
    standard_missing: [],
    epic_id: null,
    run_started_at: null,
    run_line: "",
    waits_for: null,
    waits_since: null,
    waits_for_you: false,
    ...values,
  };
}

/** An issue as it is opened, with nothing around it. */
export function makeDetail(values: Partial<IssueDetail> = {}): IssueDetail {
  return {
    ...makeIssue(values),
    description: "",
    imported_name: null,
    urls: [],
    code: [],
    release_ids: [],
    links: [],
    children: [],
    parent: null,
    pages: [],
    files: [],
    watching: false,
    seconds_spent: 0,
    seconds_taken: null,
    handover: null,
    handover_count: 0,
    question: null,
    plan: null,
    run: null,
    run_count: 0,
    stop: null,
    github: null,
    outside: false,
    review: null,
    error: null,
    ...values,
  };
}
