import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import type { Automation } from "@/api/types";
import { loadLocale, setLocale } from "@/i18n";
import { formatDateTime } from "@/lib/format";
import {
  instance,
  makeAccount,
  makeDetail,
  makeProject,
  makeProjectDetail,
  makeUser,
  makeWorkspace,
} from "@/test/fixtures";
import { mockApi, problem } from "@/test/mock-api";
import { renderApp } from "@/test/render";

afterEach(() => {
  setLocale("en");
  vi.restoreAllMocks();
});

function mockBrowserZone(zone: string) {
  const Real = Intl.DateTimeFormat;
  function FakeDateTimeFormat(
    locales?: Intl.LocalesArgument,
    options?: Intl.DateTimeFormatOptions,
  ) {
    return new Real(locales, options?.timeZone ? options : { ...options, timeZone: zone });
  }
  return vi
    .spyOn(Intl, "DateTimeFormat")
    .mockImplementation(FakeDateTimeFormat as unknown as typeof Intl.DateTimeFormat);
}

const alice = makeUser({ id: "user-1", name: "Alice Chen" });
const bob = makeUser({ id: "user-2", name: "Bob Ortiz" });

const ownOffRule: Automation = {
  id: "rule-own",
  project_id: "project-1",
  name: "Own paused rule",
  enabled: false,
  trigger: { on: "issue.created" },
  condition: {},
  actions: [{ do: "comment", text: "Hello" }],
  after_rules: false,
  max_per_hour: 60,
  runs_as: alice.id,
  runs_as_time_zone: null,
  created_by: alice.id,
  off_reason: null,
  failures: 0,
  next_run_at: null,
  last_run_at: null,
  revision: 1,
  created_at: Date.UTC(2026, 0, 15, 8),
  updated_at: Date.UTC(2026, 0, 15, 8),
};

const otherOffRule: Automation = {
  ...ownOffRule,
  id: "rule-other-off",
  name: "Triage urgent bugs",
  runs_as: bob.id,
  created_by: bob.id,
  revision: 3,
};

const otherOnRule: Automation = {
  ...otherOffRule,
  id: "rule-other-on",
  name: "Notify leads",
  enabled: true,
  revision: 4,
};

const nobodyOffRule: Automation = {
  ...ownOffRule,
  id: "rule-nobody",
  name: "Orphan rule",
  runs_as: null,
  created_by: bob.id,
  revision: 2,
};

function baseRoutes({
  access = "manage",
  archivedAt = null,
  locale = "en",
  rules = [ownOffRule, otherOffRule],
  overrides = {},
}: {
  access?: "manage" | "write" | "read";
  archivedAt?: number | null;
  locale?: "en" | "tr";
  rules?: Automation[];
  overrides?: Record<string, unknown>;
} = {}) {
  return {
    "GET /instance": instance,
    "GET /me": makeAccount({ id: alice.id, name: alice.name, locale }),
    "GET /me/notifications": { unread: 0, items: [] },
    "GET /workspaces": [makeWorkspace()],
    "GET /workspaces/workspace-1/projects": [makeProject({ access, archived_at: archivedAt })],
    "GET /projects/project-1": makeProjectDetail({ access, archived_at: archivedAt }),
    "GET /workspaces/workspace-1/labels": [],
    "GET /workspaces/workspace-1/members": [
      { user: alice, role: "owner", joined_at: 1 },
      { user: bob, role: "member", joined_at: 2 },
    ],
    "GET /workspaces/workspace-1/people": [alice, bob],
    "GET /projects/project-1/sprints": [],
    "GET /projects/project-1/releases": [],
    "GET /projects/project-1/automations": rules,
    "GET /projects/project-1/automations/rule-other-off": otherOffRule,
    "GET /projects/project-1/automations/rule-other-off/runs": [],
    ...overrides,
  };
}

it("renders each row with a named switch, a single menu, and a title link", async () => {
  mockApi(baseRoutes({ rules: [otherOffRule] }));
  const { router } = renderApp("/settings/w/acme/p/WEB/automations");

  const link = await screen.findByRole("link", { name: "Triage urgent bugs" });
  expect(link).toHaveAttribute("href", "/settings/w/acme/p/WEB/automations/rule-other-off");

  expect(screen.getByRole("switch", { name: "Enable Triage urgent bugs" })).toBeInTheDocument();
  expect(
    screen.queryByRole("button", { name: "Runs · Triage urgent bugs" }),
  ).not.toBeInTheDocument();
  expect(screen.queryByRole("link", { name: "Edit Triage urgent bugs" })).not.toBeInTheDocument();
  expect(
    screen.queryByRole("button", { name: "Delete Triage urgent bugs" }),
  ).not.toBeInTheDocument();

  await userEvent.click(screen.getByRole("button", { name: "Actions for Triage urgent bugs" }));
  const menu = await screen.findByRole("menu");
  const items = within(menu).getAllByRole("menuitem");
  expect(items.map((item) => item.textContent?.trim())).toEqual(["Runs", "Edit", "Delete"]);
  expect(within(menu).getByRole("separator")).toBeInTheDocument();

  // Runs opens the runs dialog.
  await userEvent.click(within(menu).getByRole("menuitem", { name: "Runs" }));
  expect(
    await screen.findByRole("dialog", { name: "Runs · Triage urgent bugs" }),
  ).toBeInTheDocument();
  await userEvent.click(screen.getAllByRole("button", { name: "Close" }).at(-1) as HTMLElement);

  // Delete opens the confirmation dialog.
  await userEvent.click(screen.getByRole("button", { name: "Actions for Triage urgent bugs" }));
  await userEvent.click(await screen.findByRole("menuitem", { name: "Delete" }));
  expect(
    await screen.findByRole("alertdialog", { name: "Delete Triage urgent bugs?" }),
  ).toBeInTheDocument();
  await userEvent.click(screen.getByRole("button", { name: "Cancel" }));

  // Edit navigates to the automation page.
  await userEvent.click(screen.getByRole("button", { name: "Actions for Triage urgent bugs" }));
  await userEvent.click(await screen.findByRole("menuitem", { name: "Edit" }));
  await waitFor(() =>
    expect(router.state.location.pathname).toBe(
      "/settings/w/acme/p/WEB/automations/rule-other-off",
    ),
  );
});

it.each(["read", "archived"] as const)(
  "lets a %s view open an automation by name and limits the menu to Runs",
  async (mode) => {
    mockApi(
      baseRoutes({
        access: mode === "read" ? "read" : "manage",
        archivedAt: mode === "archived" ? Date.UTC(2026, 0, 20) : null,
        rules: [otherOffRule],
      }),
    );
    renderApp("/settings/w/acme/p/WEB/automations");

    const link = await screen.findByRole("link", { name: "Triage urgent bugs" });
    expect(link).toHaveAttribute("href", "/settings/w/acme/p/WEB/automations/rule-other-off");

    const toggle = screen.getByRole("switch", { name: "Enable Triage urgent bugs" });
    expect(toggle).toBeDisabled();

    await userEvent.click(screen.getByRole("button", { name: "Actions for Triage urgent bugs" }));
    const menu = await screen.findByRole("menu");
    expect(
      within(menu)
        .getAllByRole("menuitem")
        .map((item) => item.textContent?.trim()),
    ).toEqual(["Runs"]);
  },
);

it("confirms before switching on another user's automation and keeps it unchanged on cancel", async () => {
  let rules = [ownOffRule, otherOffRule, otherOnRule, nobodyOffRule];
  const updateRule = (id: string, enabled: boolean, runsAs: string | null) => {
    let updated!: Automation;
    rules = rules.map((rule) => {
      if (rule.id !== id) return rule;
      updated = { ...rule, enabled, runs_as: runsAs, revision: rule.revision + 1 };
      return updated;
    });
    return updated;
  };
  const calls = mockApi(
    baseRoutes({
      overrides: {
        "GET /projects/project-1/automations": () => rules,
        "PATCH /projects/project-1/automations/rule-other-off": () =>
          updateRule(otherOffRule.id, true, alice.id),
        "PATCH /projects/project-1/automations/rule-nobody": () =>
          updateRule(nobodyOffRule.id, true, alice.id),
        "PATCH /projects/project-1/automations/rule-own": () =>
          updateRule(ownOffRule.id, true, alice.id),
        "PATCH /projects/project-1/automations/rule-other-on": () =>
          updateRule(otherOnRule.id, false, bob.id),
      },
    }),
  );
  renderApp("/settings/w/acme/p/WEB/automations");

  // Switching on someone else's automation asks first and does not PATCH yet.
  const otherToggle = await screen.findByRole("switch", { name: "Enable Triage urgent bugs" });
  await userEvent.click(otherToggle);
  const dialog = await screen.findByRole("alertdialog", { name: "Enable Triage urgent bugs?" });
  expect(
    within(dialog).getByText("Enabling switches this automation from Bob Ortiz to Alice Chen."),
  ).toBeInTheDocument();
  expect(calls.filter((call) => call.method === "PATCH")).toHaveLength(0);

  // Cancel leaves the automation off and unchanged.
  await userEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
  await waitFor(() => expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument());
  expect(otherToggle).not.toBeChecked();
  expect(calls.filter((call) => call.method === "PATCH")).toHaveLength(0);

  // Confirming enables it and sends its revision.
  await userEvent.click(otherToggle);
  const confirm = await screen.findByRole("alertdialog", { name: "Enable Triage urgent bugs?" });
  await userEvent.click(within(confirm).getByRole("button", { name: "Enable" }));
  await waitFor(() =>
    expect(calls.filter((call) => call.method === "PATCH")).toMatchObject([
      {
        path: "/projects/project-1/automations/rule-other-off",
        body: { enabled: true, revision: 3 },
      },
    ]),
  );
  await waitFor(() => expect(otherToggle).toBeChecked());

  // Switching on an automation with no actor explains that it will act for you.
  await userEvent.click(screen.getByRole("switch", { name: "Enable Orphan rule" }));
  const nobodyDialog = await screen.findByRole("alertdialog", { name: "Enable Orphan rule?" });
  expect(
    within(nobodyDialog).getByText("Enabling makes this automation act for Alice Chen."),
  ).toBeInTheDocument();
  await userEvent.click(within(nobodyDialog).getByRole("button", { name: "Cancel" }));

  // Switching on your own automation toggles immediately with no dialog.
  await userEvent.click(screen.getByRole("switch", { name: "Enable Own paused rule" }));
  await waitFor(() =>
    expect(
      calls.some(
        (call) =>
          call.method === "PATCH" && call.path === "/projects/project-1/automations/rule-own",
      ),
    ).toBe(true),
  );
  expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument();

  // Switching off someone else's automation toggles immediately because runs_as does not change.
  await userEvent.click(screen.getByRole("switch", { name: "Enable Notify leads" }));
  await waitFor(() =>
    expect(
      calls.some(
        (call) =>
          call.method === "PATCH" && call.path === "/projects/project-1/automations/rule-other-on",
      ),
    ).toBe(true),
  );
  expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument();
});

it("keeps the enable dialog open on Escape while saving and shows errors", async () => {
  let rejectPatch!: (value: unknown) => void;
  const calls = mockApi(
    baseRoutes({
      rules: [otherOffRule],
      overrides: {
        "PATCH /projects/project-1/automations/rule-other-off": () =>
          new Promise((resolve) => {
            rejectPatch = resolve;
          }),
      },
    }),
  );
  renderApp("/settings/w/acme/p/WEB/automations");

  await userEvent.click(await screen.findByRole("switch", { name: "Enable Triage urgent bugs" }));
  const dialog = await screen.findByRole("alertdialog", { name: "Enable Triage urgent bugs?" });
  await userEvent.click(within(dialog).getByRole("button", { name: "Enable" }));
  await waitFor(() => expect(calls.filter((call) => call.method === "PATCH")).toHaveLength(1));

  await userEvent.keyboard("{Escape}");
  expect(
    screen.getByRole("alertdialog", { name: "Enable Triage urgent bugs?" }),
  ).toBeInTheDocument();

  await act(async () => {
    rejectPatch(problem(500, "internal", "Server error"));
  });
  expect(await within(dialog).findByRole("alert")).toBeInTheDocument();
});

it("closes and refetches on stale conflict when confirming enable", async () => {
  let listCalls = 0;
  mockApi(
    baseRoutes({
      overrides: {
        "GET /projects/project-1/automations": () => {
          listCalls += 1;
          return listCalls === 1
            ? [otherOffRule]
            : [{ ...otherOffRule, enabled: true, runs_as: bob.id, revision: 4 }];
        },
        "PATCH /projects/project-1/automations/rule-other-off": problem(
          409,
          "stale",
          "Someone else changed this",
        ),
      },
    }),
  );
  renderApp("/settings/w/acme/p/WEB/automations");

  await userEvent.click(await screen.findByRole("switch", { name: "Enable Triage urgent bugs" }));
  const dialog = await screen.findByRole("alertdialog", { name: "Enable Triage urgent bugs?" });
  await userEvent.click(within(dialog).getByRole("button", { name: "Enable" }));

  expect(
    await screen.findByText(
      "Someone else changed this automation. Reloading discards your unsaved edits.",
    ),
  ).toBeInTheDocument();
  await waitFor(() => expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument());
  await waitFor(() => expect(listCalls).toBeGreaterThanOrEqual(2));
});

it("shows Turkish labels and takeover messages", async () => {
  setLocale("tr");
  mockApi(baseRoutes({ locale: "tr", rules: [otherOffRule, nobodyOffRule] }));
  renderApp("/settings/w/acme/p/WEB/automations");

  const toggle = await screen.findByRole("switch", { name: "Etkinleştir: Triage urgent bugs" });
  await userEvent.click(screen.getByRole("button", { name: "Triage urgent bugs için işlemler" }));
  const menu = await screen.findByRole("menu");
  expect(
    within(menu)
      .getAllByRole("menuitem")
      .map((item) => item.textContent?.trim()),
  ).toEqual(["Çalışmalar", "Düzenle", "Sil"]);
  await userEvent.keyboard("{Escape}");

  await userEvent.click(toggle);
  const dialog = await screen.findByRole("alertdialog", {
    name: "Triage urgent bugs etkinleştirilsin mi?",
  });
  expect(
    within(dialog).getByText(
      "Etkinleştirmek otomasyonu Bob Ortiz yerine Alice Chen adına geçirir.",
    ),
  ).toBeInTheDocument();
  await userEvent.click(within(dialog).getByRole("button", { name: "Vazgeç" }));

  await userEvent.click(screen.getByRole("switch", { name: "Etkinleştir: Orphan rule" }));
  const nobodyDialog = await screen.findByRole("alertdialog", {
    name: "Orphan rule etkinleştirilsin mi?",
  });
  expect(
    within(nobodyDialog).getByText("Etkinleştirmek otomasyonu Alice Chen adına çalıştırır."),
  ).toBeInTheDocument();
});

it("shows next run in the automation's time zone for own, other, and unknown zones", async () => {
  const nextRunAt = Date.UTC(2027, 0, 4, 6, 0); // 09:00 Europe/Istanbul, 15:00 Asia/Tokyo
  const istanbulRule: Automation = {
    ...ownOffRule,
    id: "rule-ist",
    name: "Monday standup",
    enabled: true,
    trigger: { on: "schedule", every: "1w:mon", time: "09:00" },
    runs_as: alice.id,
    runs_as_time_zone: "Europe/Istanbul",
    next_run_at: nextRunAt,
  };
  const tokyoRule: Automation = {
    ...istanbulRule,
    id: "rule-tyo",
    name: "Tokyo sync",
    runs_as: bob.id,
    runs_as_time_zone: "Asia/Tokyo",
  };
  const unknownRule: Automation = {
    ...istanbulRule,
    id: "rule-unknown",
    name: "Unknown zone rule",
    runs_as: bob.id,
    runs_as_time_zone: "Mars/Olympus",
  };
  mockBrowserZone("UTC");
  mockApi(
    baseRoutes({
      rules: [istanbulRule, tokyoRule, unknownRule],
      overrides: {
        "GET /me": makeAccount({
          id: alice.id,
          name: alice.name,
          time_zone: "Europe/Istanbul",
        }),
      },
    }),
  );
  const first = renderApp("/settings/w/acme/p/WEB/automations");

  const istLine = await screen.findByText(/Next run: Jan 4, 2027, 9:00 AM \(Europe\/Istanbul\)/);
  expect(istLine).toHaveAttribute("title", "Jan 4, 2027, 9:00 AM (Europe/Istanbul)");
  const tokyoLine = screen.getByText(/Next run: Jan 4, 2027, 3:00 PM \(Asia\/Tokyo\)/);
  expect(tokyoLine).toHaveAttribute("title", "Jan 4, 2027, 3:00 PM (Asia/Tokyo)");
  const fallbackText = formatDateTime(nextRunAt);
  const unknownLine = screen.getByText(`Acts for Bob Ortiz · Next run: ${fallbackText}`);
  expect(unknownLine).toHaveAttribute("title", fallbackText);
  first.unmount();

  await loadLocale("tr");
  setLocale("tr");
  mockApi(
    baseRoutes({
      locale: "tr",
      rules: [istanbulRule],
      overrides: {
        "GET /me": makeAccount({
          id: alice.id,
          name: alice.name,
          locale: "tr",
          time_zone: "Europe/Istanbul",
        }),
      },
    }),
  );
  renderApp("/settings/w/acme/p/WEB/automations");
  const trLine = await screen.findByText(/Sonraki çalışma: 4 Oca 2027 09:00 \(Europe\/Istanbul\)/);
  expect(trLine).toHaveAttribute("title", "4 Oca 2027 09:00 (Europe/Istanbul)");
});

it("shows parent issue keys for triggers and conditions and keeps unknown for missing or forbidden parents", async () => {
  const triggerAndCondRule: Automation = {
    ...ownOffRule,
    id: "rule-parent-known",
    name: "Known parent",
    trigger: {
      on: "issue.changed",
      field: "parent_id",
      from: ["none"],
      to: ["parent-1"],
    },
    condition: { parent_id: "parent-2" },
  };
  const missingAndForbiddenRule: Automation = {
    ...ownOffRule,
    id: "rule-parent-unknown",
    name: "Unknown parent",
    trigger: {
      on: "issue.changed",
      field: "parent_id",
      to: ["parent-gone"],
    },
    condition: { parent_id: "!parent-1,parent-forbidden" },
  };
  const keyTriggerRule: Automation = {
    ...ownOffRule,
    id: "rule-parent-key",
    name: "Key parent",
    trigger: {
      on: "issue.changed",
      field: "parent_id",
      to: ["WEB-30"],
    },
    condition: { parent_id: "none" },
  };
  const calls = mockApi(
    baseRoutes({
      rules: [triggerAndCondRule, missingAndForbiddenRule, keyTriggerRule],
      overrides: {
        "GET /issues/parent-1": makeDetail({ id: "parent-1", key: "WEB-10" }),
        "GET /issues/parent-2": makeDetail({ id: "parent-2", key: "WEB-20" }),
        "GET /issues/WEB-30": makeDetail({ id: "parent-3", key: "WEB-30" }),
        "GET /issues/parent-gone": problem(404, "not_found", "Not found"),
        "GET /issues/parent-forbidden": problem(403, "forbidden", "Forbidden"),
      },
    }),
  );

  const first = renderApp("/settings/w/acme/p/WEB/automations");

  expect(
    await screen.findByText(
      "When Parent changes from Empty to WEB-10 (if Parent is WEB-20), comment",
    ),
  ).toBeInTheDocument();
  expect(
    await screen.findByText(
      "When Parent becomes unknown (if Parent is not WEB-10 or unknown), comment",
    ),
  ).toBeInTheDocument();
  expect(
    await screen.findByText("When Parent becomes WEB-30 (if Parent is Empty), comment"),
  ).toBeInTheDocument();

  const issueCalls = calls.filter((call) => call.path.startsWith("/issues/"));
  expect(issueCalls.map((call) => call.path).sort()).toEqual([
    "/issues/WEB-30",
    "/issues/parent-1",
    "/issues/parent-2",
    "/issues/parent-forbidden",
    "/issues/parent-gone",
  ]);
  first.unmount();

  await loadLocale("tr");
  setLocale("tr");
  mockApi(
    baseRoutes({
      locale: "tr",
      rules: [missingAndForbiddenRule],
      overrides: {
        "GET /issues/parent-1": makeDetail({ id: "parent-1", key: "WEB-10" }),
        "GET /issues/parent-gone": problem(404, "not_found", "Not found"),
        "GET /issues/parent-forbidden": problem(403, "forbidden", "Forbidden"),
      },
    }),
  );
  renderApp("/settings/w/acme/p/WEB/automations");
  expect(
    await screen.findByText(
      "Üst issue bilinmeyen olduğunda, eğer Üst issue değil: WEB-10 veya bilinmeyen → yorum ekle",
    ),
  ).toBeInTheDocument();
});
