import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import type {
  ImportConnection,
  ImportRun,
  ImportSourceProject,
  JiraDryRun,
  JiraImportReport,
  Member,
} from "@/api/types";
import { setLocale } from "@/i18n";
import { instance, makeAccount, makeUser, makeWorkspace } from "@/test/fixtures";
import { type ApiCall, mockApi, problem } from "@/test/mock-api";
import { renderApp } from "@/test/render";

const now = Date.UTC(2026, 11, 30, 12);

afterEach(() => {
  setLocale("en");
});

function makeConnection(overrides: Partial<ImportConnection> = {}): ImportConnection {
  return {
    id: "conn-1",
    workspace_id: "workspace-1",
    kind: "jira_cloud",
    address: "https://jira.example.com",
    account: "mira@example.com",
    has_token: true,
    token_expires_at: now + 7 * 86_400_000,
    created_by: "user-1",
    created_at: now,
    updated_at: now,
    ...overrides,
  };
}

function makeDryRun(overrides: Partial<JiraDryRun> = {}): JiraDryRun {
  return {
    ready_to_start: true,
    project: {
      source_key: "OPS",
      name: "Operations",
      description: "Ops work",
      visibility: "private",
      archived: false,
      has_lead: false,
    },
    key_valid: true,
    key_issue: "",
    suggested_key: "OPS",
    counts: {
      issues: 3,
      restricted_issues: 1,
      too_large_issues: 0,
      comments: 2,
      internal_comments: 0,
      restricted_comments: 0,
      worklogs: 1,
      restricted_worklogs: 0,
      links: 1,
      cross_project_links: 0,
      epic_as_relates: 0,
      subtasks_promoted: 0,
      remote_links: 0,
      dropped_remote_links: 0,
      files: 0,
      restricted_files: 0,
      oversized_files: 0,
      file_bytes: 0,
      labels: 1,
      components: 0,
      versions: 1,
      sprints: 1,
      earlier_sprints: 0,
      demoted_sprints: 0,
      watchers: 2,
      votes: 1,
      custom_fields: 0,
      unsupported_fields: 0,
      field_overflows: 0,
      invalid_estimates: 0,
      start_after_due: 0,
      max_issue_number: 4,
    },
    types: [
      {
        id: "t-1",
        name: "Task",
        kura_name: "Task",
        subtask: false,
        hierarchy_level: 0,
        level: "standard",
      },
      {
        id: "t-2",
        name: "Epic",
        kura_name: "Epic",
        subtask: false,
        hierarchy_level: 1,
        level: "epic",
      },
    ],
    statuses: [
      { id: "s-1", name: "To Do", kura_name: "To Do", jira_category: "new", category: "todo" },
      { id: "s-2", name: "Done", kura_name: "Done", jira_category: "done", category: "done" },
    ],
    added_statuses: [],
    priorities: [{ id: "p-1", name: "Major", priority: "medium", known: true }],
    priority_merges: [],
    special_fields: {
      points_candidates: [{ id: "customfield_10016", name: "Story Points", schema: "number" }],
      start_date_candidates: [{ id: "customfield_10015", name: "Start date", schema: "date" }],
    },
    custom_fields: [],
    has_resolution: false,
    has_components: false,
    has_original_estimate: false,
    has_rank: true,
    labels: [{ name: "ops", reused: false }],
    releases: [],
    sprints: [],
    people: [
      {
        jira_key: "acc-1",
        display_name: "Mira Stone",
        email: "mira@example.com",
        email_state: "present",
        proposed_user_id: "user-1",
        proposed_user_name: "Mira Stone",
        match_reason: "email_match",
        user_id: "user-1",
        add_to_project: false,
        issue_count: 2,
        comment_count: 1,
        worklog_count: 1,
      },
      {
        jira_key: "acc-2",
        display_name: "Deniz Kaya",
        email: "deniz@example.com",
        email_state: "present",
        proposed_user_id: "user-2",
        proposed_user_name: "Deniz Kaya",
        match_reason: "email_match",
        user_id: "user-2",
        add_to_project: false,
        issue_count: 1,
        comment_count: 1,
        worklog_count: 0,
      },
    ],
    relates_links: {},
    max_upload_bytes: 25 * 1024 * 1024,
    disk_free_bytes: 50 * 1024 * 1024 * 1024,
    left_out: [
      {
        kind: "archived_issues",
        count: 0,
        detail: "Archived Jira issues are not read by the search endpoints",
      },
    ],
    warnings: [],
    refused: [],
    ...overrides,
  };
}

function makeRun(overrides: Partial<ImportRun> = {}): ImportRun {
  return {
    id: "run-1",
    workspace_id: "workspace-1",
    connection_id: "conn-1",
    project_id: null,
    source: "jira_cloud",
    source_site: "https://jira.example.com",
    source_key: "OPS",
    source_name: "Operations",
    target_key: "OPS",
    mode: "dry_run",
    state: "done",
    mapping: {
      target_key: "OPS",
      types: {},
      statuses: {},
      priorities: {},
      points_field: "customfield_10016",
      start_date_field: "",
      people: {
        "acc-1": { user_id: "user-1", add_to_project: false },
        "acc-2": { user_id: "user-2", add_to_project: false },
      },
      credit_others: false,
      include_history: true,
    },
    dry_run: makeDryRun(),
    counts: { issues: { done: 3, total: 3 } },
    note_counts: {},
    wait_until: null,
    progress_at: now,
    stop_reason: "",
    outside: true,
    started_by: "user-1",
    started_via: "web",
    finished_at: now,
    last_turn_at: now,
    created_at: now,
    updated_at: now,
    ...overrides,
  };
}

const memberUser = (values: Parameters<typeof makeUser>[0]) => ({
  ...makeUser(values),
  paused_at: null,
  programs: [],
  suggested_name: null,
});

const membersList: Member[] = [
  {
    user: memberUser({ id: "user-1", name: "Mira Stone", email: "mira@example.com" }),
    role: "owner",
    limited: false,
    project_ids: [],
    joined_at: now,
  },
  {
    user: memberUser({ id: "user-2", name: "Deniz Kaya", email: "deniz@example.com" }),
    role: "member",
    limited: false,
    project_ids: [],
    joined_at: now,
  },
  {
    user: memberUser({ id: "user-3", name: "Ali Demir", email: "ali@example.com" }),
    role: "viewer",
    limited: false,
    project_ids: [],
    joined_at: now,
  },
];

function baseRoutes(role: "owner" | "member" | "viewer" = "owner", locale: "en" | "tr" = "en") {
  return {
    "GET /instance": instance,
    "GET /me": makeAccount({ locale }),
    "GET /me/notifications": { unread: 0, items: [] },
    "GET /workspaces": [makeWorkspace({ role })],
    "GET /workspaces/workspace-1/projects": [],
    "GET /workspaces/workspace-1/spaces": [],
    "GET /workspaces/workspace-1/members": membersList,
    "GET /workspaces/workspace-1/import-connections": [] as ImportConnection[],
    "GET /workspaces/workspace-1/imports": [] as ImportRun[],
  };
}

it("lists Jira imports beside the existing import and hides it from viewers", async () => {
  mockApi({
    ...baseRoutes("owner"),
    "GET /workspaces/workspace-1/imports": [
      makeRun({
        id: "run-a",
        mode: "import",
        state: "running",
        dry_run: null,
        counts: { issues: { done: 2, total: 5 } },
      }),
    ],
  });
  renderApp("/settings/w/acme/transfer");
  expect(await screen.findByRole("link", { name: "Import from Jira" })).toBeVisible();
  expect(await screen.findByText("OPS → OPS · Operations")).toBeVisible();
  expect(screen.getByText("Import · Issues: 2 of 5")).toBeVisible();
});

it("connects, refuses private hosts naming KURA_IMPORT_PRIVATE_HOSTS, and clears the token field", async () => {
  let calls = 0;
  const projects: ImportSourceProject[] = [
    {
      id: "p-1",
      key: "OPS",
      name: "Operations",
      description: "",
      project_type_key: "software",
      archived: false,
      key_valid: false,
      key_issue: "taken",
      suggested_key: "OPS2",
    },
  ];
  mockApi({
    ...baseRoutes("owner"),
    "POST /workspaces/workspace-1/import-connections": () => {
      calls += 1;
      if (calls === 1) {
        return problem(
          422,
          "invalid",
          "Address is not allowed; list exact host:port values in KURA_IMPORT_PRIVATE_HOSTS to allow a private Jira host (cloud metadata addresses stay refused)",
        );
      }
      return makeConnection();
    },
    "GET /import-connections/conn-1": makeConnection(),
    "GET /import-connections/conn-1/projects": projects,
  });

  renderApp("/settings/w/acme/transfer/jira");
  const user = userEvent.setup();
  await user.type(await screen.findByLabelText("Jira address"), "http://10.0.0.5:8080");
  await user.type(screen.getByLabelText("Email address"), "mira@example.com");
  await user.type(screen.getByLabelText("API token"), "secret-tok-123");
  await user.click(screen.getByRole("button", { name: "Connect and load projects" }));

  expect(await screen.findByRole("alert")).toHaveTextContent("KURA_IMPORT_PRIVATE_HOSTS");

  await user.click(screen.getByRole("button", { name: "Connect and load projects" }));
  expect(await screen.findByText("OPS · Operations")).toBeVisible();
  expect(screen.getByText(/Another project uses or used OPS/)).toBeVisible();
  expect(screen.getByLabelText("Target project key")).toHaveValue("OPS2");
});

it("keeps manager-only controls off by default and hides them from non-managers", async () => {
  let startBody: Record<string, unknown> | undefined;
  mockApi({
    ...baseRoutes("owner"),
    "GET /import-connections/conn-1": makeConnection(),
    "GET /imports/run-1": makeRun(),
    "POST /imports/run-1/start": (req: ApiCall) => {
      startBody = req.body as Record<string, unknown>;
      return makeRun({ id: "run-2", mode: "import", state: "running", dry_run: null });
    },
    "GET /imports/run-2": makeRun({ id: "run-2", mode: "import", state: "running", dry_run: null }),
  });

  renderApp("/settings/w/acme/transfer/jira?import=run-1");
  const creditToggle = await screen.findByRole("checkbox", {
    name: /Credit other people with their work/,
  });
  const outsideToggle = screen.getByRole("checkbox", {
    name: /Only our own people wrote in this Jira/,
  });
  expect(creditToggle).not.toBeChecked();
  expect(outsideToggle).not.toBeChecked();
  expect(screen.queryByRole("checkbox", { name: /Add to project/ })).toBeNull();

  const user = userEvent.setup();
  await user.click(screen.getByRole("button", { name: "Start import" }));
  await screen.findByText(/You can leave this screen at any time/);
  expect(startBody?.outside).toBe(true);
  const people = (startBody?.people ?? {}) as Record<
    string,
    { user_id: string; add_to_project: boolean }
  >;
  expect(people["acc-2"]).toEqual({
    user_id: "",
    add_to_project: false,
  });
  expect(people["acc-1"]).toEqual({
    user_id: "user-1",
    add_to_project: false,
  });
});

it("allows managers to opt into crediting others, adding to project, and own-people flag", async () => {
  let startBody: Record<string, unknown> | undefined;
  mockApi({
    ...baseRoutes("owner"),
    "GET /import-connections/conn-1": makeConnection(),
    "GET /imports/run-1": makeRun(),
    "POST /imports/run-1/start": (req: ApiCall) => {
      startBody = req.body as Record<string, unknown>;
      return makeRun({ id: "run-2", mode: "import", state: "running", dry_run: null });
    },
    "GET /imports/run-2": makeRun({ id: "run-2", mode: "import", state: "running", dry_run: null }),
  });

  renderApp("/settings/w/acme/transfer/jira?import=run-1");
  const user = userEvent.setup();
  await user.click(
    await screen.findByRole("checkbox", { name: /Credit other people with their work/ }),
  );
  const denizRow = screen
    .getByRole("combobox", { name: "Kura account for Deniz Kaya" })
    .closest("li");
  if (!denizRow) throw new Error("Deniz row missing");
  const addBox = within(denizRow).getByRole("checkbox", { name: "Add to project" });
  expect(addBox).not.toBeChecked();
  await user.click(addBox);
  await user.click(
    screen.getByRole("checkbox", { name: /Only our own people wrote in this Jira/ }),
  );
  await user.click(screen.getByRole("button", { name: "Start import" }));

  await screen.findByText(/You can leave this screen at any time/);
  expect(startBody?.outside).toBe(false);
  const people = (startBody?.people ?? {}) as Record<
    string,
    { user_id: string; add_to_project: boolean }
  >;
  expect(people["acc-2"]).toEqual({
    user_id: "user-2",
    add_to_project: true,
  });
});

it("hides manager-only toggles from non-manager members", async () => {
  mockApi({
    ...baseRoutes("member"),
    "GET /import-connections/conn-1": makeConnection(),
    "GET /imports/run-1": makeRun(),
  });
  renderApp("/settings/w/acme/transfer/jira?import=run-1");
  await screen.findByRole("button", { name: "Start import" });
  expect(screen.queryByRole("checkbox", { name: /Credit other people/ })).toBeNull();
  expect(screen.queryByRole("checkbox", { name: /Only our own people/ })).toBeNull();
  expect(screen.queryByRole("checkbox", { name: /Add to project/ })).toBeNull();
});

it("supports replacing a rejected token and resuming, then displays the report", async () => {
  let tokenBody: Record<string, unknown> | undefined;
  const report: JiraImportReport = {
    import_id: "run-9",
    project_id: "proj-1",
    source: "jira_cloud",
    source_key: "OPS",
    target_key: "OPS",
    state: "done",
    second_run: false,
    rows: [
      {
        kind: "issues",
        jira_count: 3,
        imported_count: 2,
        existing_count: 0,
        skipped_count: 1,
        difference: 1,
        detail: "",
      },
    ],
    differences: [
      { kind: "restricted_issues", count: 1, detail: "Issues with a security level were left out" },
    ],
    note_counts: { restricted_issue: 1 },
    restricted_issue_keys: ["OPS-99"],
    incomplete_count: 0,
    vouched: false,
    withheld: false,
    priority_merges: [],
    relates_links: { Blocks: 1 },
  };
  mockApi({
    ...baseRoutes("owner"),
    "GET /import-connections/conn-1": makeConnection({ has_token: true }),
    "GET /imports/run-9": makeRun({
      id: "run-9",
      mode: "import",
      state: "stopped",
      stop_reason: "auth_failed",
      dry_run: null,
      counts: { issues: { done: 1, total: 3 } },
    }),
    "PUT /import-connections/conn-1/token": (req: ApiCall) => {
      tokenBody = req.body as Record<string, unknown>;
      return makeConnection({ has_token: true });
    },
    "POST /imports/run-9/resume": makeRun({
      id: "run-9",
      mode: "import",
      state: "done",
      dry_run: null,
      project_id: "proj-1",
      counts: { issues: { done: 3, total: 3 } },
    }),
    "GET /imports/run-9/report": report,
  });

  renderApp("/settings/w/acme/transfer/jira?import=run-9");
  expect(await screen.findByText(/Jira rejected the token/)).toBeVisible();
  const tokenInput = await screen.findByLabelText("Token");
  expect(tokenInput).toHaveValue("");

  const user = userEvent.setup();
  await user.type(tokenInput, "new-token-456");
  await user.click(screen.getByRole("button", { name: "Save token" }));
  expect(tokenBody).toEqual({ token: "new-token-456" });
  expect(tokenInput).toHaveValue("");

  await user.click(screen.getByRole("button", { name: "Resume" }));
  expect(await screen.findByRole("link", { name: "Open OPS" })).toBeVisible();
  expect(
    screen.getByText("Issues with a security level were left out. Their keys are listed below."),
  ).toBeVisible();
  expect(screen.queryByText("OPS-99")).not.toBeVisible();
  await user.click(screen.getByRole("button", { name: /1 restricted issue key left out/ }));
  expect(screen.getByText("OPS-99")).toBeVisible();
});

it("renders in Turkish", async () => {
  mockApi({
    ...baseRoutes("owner", "tr"),
    "POST /workspaces/workspace-1/import-connections": problem(
      422,
      "invalid",
      "Address is not allowed; list exact host:port values in KURA_IMPORT_PRIVATE_HOSTS to allow a private Jira host (cloud metadata addresses stay refused)",
    ),
  });
  renderApp("/settings/w/acme/transfer/jira");
  const user = userEvent.setup();
  await user.type(await screen.findByLabelText("Jira adresi"), "http://10.0.0.5:8080");
  await user.type(screen.getByLabelText("E-posta adresi"), "mira@example.com");
  await user.type(screen.getByLabelText("API token"), "gizli-token");
  await user.click(screen.getByRole("button", { name: "Bağlan ve projeleri getir" }));
  expect(await screen.findByRole("alert")).toHaveTextContent("KURA_IMPORT_PRIVATE_HOSTS");
  expect(screen.getByRole("alert")).toHaveTextContent("izin verilmiyor");
});

it("restores saved manager people choices, explicit keep-as-text, and own-people flag on return", async () => {
  let savedRun = makeRun({
    mapping: {
      target_key: "OPS",
      types: {},
      statuses: {},
      priorities: {},
      points_field: "customfield_10016",
      start_date_field: "",
      people: {
        "acc-1": { user_id: "user-1", add_to_project: false },
        "acc-2": { user_id: "", add_to_project: false },
        "acc-3": { user_id: "user-2", add_to_project: true },
      },
      credit_others: true,
      include_history: true,
    },
    outside: false,
    dry_run: makeDryRun({
      people: [
        {
          jira_key: "acc-1",
          display_name: "Mira Stone",
          email: "mira@example.com",
          email_state: "present",
          proposed_user_id: "user-1",
          proposed_user_name: "Mira Stone",
          match_reason: "email_match",
          user_id: "user-1",
          add_to_project: false,
          issue_count: 1,
          comment_count: 0,
          worklog_count: 0,
        },
        {
          jira_key: "acc-2",
          display_name: "Deniz Kaya",
          email: "deniz@example.com",
          email_state: "present",
          proposed_user_id: "user-2",
          proposed_user_name: "Deniz Kaya",
          match_reason: "unmatched",
          user_id: "",
          add_to_project: false,
          issue_count: 1,
          comment_count: 0,
          worklog_count: 0,
        },
        {
          jira_key: "acc-3",
          display_name: "Ali Masked",
          email: "",
          email_state: "masked",
          proposed_user_id: "",
          proposed_user_name: "",
          match_reason: "manual",
          user_id: "user-2",
          add_to_project: true,
          issue_count: 1,
          comment_count: 0,
          worklog_count: 0,
        },
      ],
    }),
  });
  let patchBody: Record<string, unknown> | undefined;
  let startBody: Record<string, unknown> | undefined;
  mockApi({
    ...baseRoutes("owner"),
    "GET /import-connections/conn-1": makeConnection(),
    "GET /imports/run-1": () => savedRun,
    "PATCH /imports/run-1/mapping": (req: ApiCall) => {
      patchBody = req.body as Record<string, unknown>;
      savedRun = { ...savedRun, outside: Boolean(patchBody.outside) };
      return savedRun;
    },
    "POST /imports/run-1/start": (req: ApiCall) => {
      startBody = req.body as Record<string, unknown>;
      return makeRun({ id: "run-2", mode: "import", state: "running", dry_run: null });
    },
    "GET /imports/run-2": makeRun({ id: "run-2", mode: "import", state: "running", dry_run: null }),
  });

  renderApp("/settings/w/acme/transfer/jira?import=run-1");
  expect(
    await screen.findByRole("checkbox", { name: /Credit other people with their work/ }),
  ).toBeChecked();
  expect(
    screen.getByRole("checkbox", { name: /Only our own people wrote in this Jira/ }),
  ).toBeChecked();
  // Explicit "Keep name as text" must NOT fall back to proposed_user_id.
  expect(screen.getByRole("combobox", { name: "Kura account for Deniz Kaya" })).toHaveTextContent(
    "Keep name as text",
  );
  const aliRow = screen
    .getByRole("combobox", { name: "Kura account for Ali Masked" })
    .closest("li");
  if (!aliRow) throw new Error("Ali row missing");
  expect(within(aliRow).getByRole("checkbox", { name: "Add to project" })).toBeChecked();

  const user = userEvent.setup();
  await user.click(screen.getByRole("button", { name: "Save mapping" }));
  await waitFor(() => expect(patchBody).toBeDefined());
  expect(patchBody?.credit_others).toBe(true);
  expect(patchBody?.outside).toBe(false);

  await user.click(screen.getByRole("button", { name: "Start import" }));
  await screen.findByText(/You can leave this screen at any time/);
  expect(startBody?.outside).toBe(false);
  const people = startBody?.people as Record<string, { user_id: string; add_to_project: boolean }>;
  expect(people["acc-2"]).toEqual({ user_id: "", add_to_project: false });
  expect(people["acc-3"]).toEqual({ user_id: "user-2", add_to_project: true });
});

it("lets a member claim a masked Jira user as themselves without manager controls", async () => {
  let startBody: Record<string, unknown> | undefined;
  mockApi({
    ...baseRoutes("member"),
    "GET /import-connections/conn-1": makeConnection(),
    "GET /imports/run-1": makeRun({
      dry_run: makeDryRun({
        people: [
          {
            jira_key: "acc-masked",
            display_name: "Mira Cloud",
            email: "",
            email_state: "masked",
            proposed_user_id: "",
            proposed_user_name: "",
            match_reason: "email_masked",
            user_id: "",
            add_to_project: false,
            issue_count: 2,
            comment_count: 0,
            worklog_count: 0,
          },
        ],
      }),
    }),
    "POST /imports/run-1/start": (req: ApiCall) => {
      startBody = req.body as Record<string, unknown>;
      return makeRun({ id: "run-2", mode: "import", state: "running", dry_run: null });
    },
    "GET /imports/run-2": makeRun({ id: "run-2", mode: "import", state: "running", dry_run: null }),
  });

  renderApp("/settings/w/acme/transfer/jira?import=run-1");
  const user = userEvent.setup();
  const meBox = await screen.findByRole("checkbox", { name: "This is me" });
  expect(meBox).not.toBeChecked();
  await user.click(meBox);
  expect(meBox).toBeChecked();
  await user.click(screen.getByRole("button", { name: "Start import" }));
  await screen.findByText(/You can leave this screen at any time/);
  const people = startBody?.people as Record<string, { user_id: string; add_to_project: boolean }>;
  expect(people["acc-masked"]).toEqual({ user_id: "user-1", add_to_project: false });
});

it("does not re-match a coworker after saving with credit off", async () => {
  let savedRun = makeRun();
  mockApi({
    ...baseRoutes("owner"),
    "GET /import-connections/conn-1": makeConnection(),
    "GET /imports/run-1": () => savedRun,
    "PATCH /imports/run-1/mapping": (req: ApiCall) => {
      const body = req.body as Record<string, unknown>;
      const peopleBody = body.people as Record<
        string,
        { user_id: string; add_to_project: boolean }
      >;
      const base = makeDryRun();
      savedRun = {
        ...savedRun,
        mapping: { ...savedRun.mapping, credit_others: false, people: peopleBody },
        dry_run: {
          ...base,
          people: base.people.map((p) => ({
            ...p,
            user_id: peopleBody[p.jira_key]?.user_id ?? "",
            add_to_project: false,
          })),
        },
      };
      return savedRun;
    },
  });

  renderApp("/settings/w/acme/transfer/jira?import=run-1");
  const user = userEvent.setup();
  await user.click(await screen.findByRole("button", { name: "Save mapping" }));
  await screen.findByText("Mapping saved.");
  await user.click(screen.getByRole("checkbox", { name: /Credit other people with their work/ }));
  expect(screen.getByRole("combobox", { name: "Kura account for Deniz Kaya" })).toHaveTextContent(
    "Keep name as text",
  );
});

it("reloads connection token state when a running import finishes and disables Run again", async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true });
  try {
    let finished = false;
    const report: JiraImportReport = {
      import_id: "run-poll",
      project_id: "proj-1",
      source: "jira_cloud",
      source_key: "OPS",
      target_key: "OPS",
      state: "done",
      second_run: false,
      rows: [],
      differences: [],
      note_counts: {},
      restricted_issue_keys: [],
      incomplete_count: 0,
      vouched: false,
      withheld: false,
      priority_merges: [],
      relates_links: {},
    };
    mockApi({
      ...baseRoutes("owner"),
      "GET /import-connections/conn-1": () => makeConnection({ has_token: !finished }),
      "GET /imports/run-poll": () =>
        makeRun({
          id: "run-poll",
          mode: "import",
          state: finished ? "done" : "running",
          project_id: finished ? "proj-1" : null,
          dry_run: null,
          counts: { issues: { done: finished ? 3 : 1, total: 3 } },
        }),
      "GET /imports/run-poll/report": report,
    });

    renderApp("/settings/w/acme/transfer/jira?import=run-poll");
    expect(await screen.findByRole("button", { name: "Stop" })).toBeVisible();

    finished = true;
    await vi.advanceTimersByTimeAsync(1100);

    expect(await screen.findByRole("heading", { name: "Import report" })).toBeVisible();
    expect(await screen.findByRole("button", { name: "Run again" })).toBeDisabled();
    expect(await screen.findByLabelText("Token")).toBeVisible();
  } finally {
    vi.useRealTimers();
  }
});

it("shows specific Jira refusal messages, suggested keys, and friendly copy without API jargon", async () => {
  mockApi({
    ...baseRoutes("owner"),
    "GET /import-connections/conn-1": makeConnection(),
    "GET /imports/run-1": makeRun({
      dry_run: makeDryRun({
        ready_to_start: false,
        key_valid: false,
        key_issue: "taken",
        suggested_key: "OPS2",
        refused: [
          {
            code: "key_taken",
            target: "OPS",
            detail: "Another project uses or used this key",
            suggested_key: "OPS2",
          },
          {
            code: "no_standard_type",
            target: "OPS",
            detail:
              'A project needs at least one standard issue type. Set at least one issue type to "standard" with PATCH /imports/{id}/mapping',
          },
        ],
        left_out: [
          {
            kind: "restricted_issues",
            count: 2,
            detail:
              "Issues with a security level are left out; their keys are in import notes only",
          },
        ],
      }),
    }),
    "PATCH /imports/run-1/mapping": problem(
      409,
      "exists",
      "Another project uses or used this key. Choose a different target_key, such as OPS9",
    ),
  });

  renderApp("/settings/w/acme/transfer/jira?import=run-1");
  const alert = await screen.findByRole("alert");
  expect(alert).toHaveTextContent("OPS2");
  expect(alert).not.toHaveTextContent("PATCH /imports/");

  const user = userEvent.setup();
  await user.click(screen.getByRole("button", { name: /1 left-out item/ }));
  expect(
    screen.getByText(
      "Issues with a security level are left out. Only their keys are kept in the import report.",
    ),
  ).toBeVisible();
  expect(screen.queryByText(/import notes only/)).toBeNull();

  await user.click(screen.getByRole("button", { name: "Save mapping" }));
  expect(await screen.findByText(/Use OPS9 or choose a different project key/)).toBeVisible();
});

it("translates Jira dry-run items and report differences in Turkish", async () => {
  const report: JiraImportReport = {
    import_id: "run-tr",
    project_id: "proj-1",
    source: "jira_cloud",
    source_key: "OPS",
    target_key: "OPS",
    state: "done",
    second_run: false,
    rows: [
      {
        kind: "issues",
        jira_count: 3,
        imported_count: 2,
        existing_count: 0,
        skipped_count: 1,
        difference: 1,
        detail: "",
      },
    ],
    differences: [
      {
        kind: "restricted_issues",
        count: 1,
        detail:
          "Issues with a security level were left out; keys are listed in restricted_issue_keys",
      },
      {
        kind: "watchers",
        count: 2,
        detail: "Watchers were counted only and not subscribed",
      },
      {
        kind: "priority_merged",
        count: 2,
        detail: "Priorities merged into high: Major, Critical",
      },
      {
        kind: "relates_link_type",
        count: 1,
        detail: 'Jira link type "Cloners" became relates',
      },
    ],
    note_counts: {},
    restricted_issue_keys: ["OPS-9"],
    incomplete_count: 0,
    vouched: false,
    withheld: false,
    priority_merges: [{ priority: "high", names: ["Major", "Critical"] }],
    relates_links: { Cloners: 1 },
  };
  mockApi({
    ...baseRoutes("owner", "tr"),
    "GET /import-connections/conn-1": makeConnection({ has_token: false }),
    "GET /imports/run-tr": makeRun({
      id: "run-tr",
      mode: "import",
      state: "done",
      project_id: "proj-1",
      dry_run: null,
    }),
    "GET /imports/run-tr/report": report,
  });

  renderApp("/settings/w/acme/transfer/jira?import=run-tr");
  expect(await screen.findByText("İzleyiciler yalnızca sayıldı, abone yapılmadı.")).toBeVisible();
  expect(screen.getByText(/Yüksek olarak birleştirilen öncelikler: Major, Critical/)).toBeVisible();
  expect(screen.getByText('"Cloners" Jira link türü relates oldu.')).toBeVisible();
  expect(screen.queryByText(/restricted_issue_keys/)).toBeNull();
});
