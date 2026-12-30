import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { keys } from "@/api/keys";
import type { AdminSettings } from "@/api/types";
import { setLocale } from "@/i18n";
import { instance, makeAccount, makeProject, makeWorkspace } from "@/test/fixtures";
import { mockApi, problem } from "@/test/mock-api";
import { renderApp } from "@/test/render";

function makeSettings(overrides: Partial<AdminSettings> = {}): AdminSettings {
  return {
    name: "Kura",
    registration: "closed",
    google: false,
    github: false,
    workspace_creation: "everyone",
    require_email_verification: false,
    oidc: false,
    oidc_join: false,
    version_check: true,
    job_steps_days: 30,
    auto_update_mode: "off",
    auto_update_wait_hours: 24,
    auto_update_quiet_start: "",
    auto_update_quiet_end: "",
    auto_update_quiet_tz: "UTC",
    auto_update_paused: false,
    reports_project_id: "",
    reports_enabled: false,
    reports_reason: "",
    ...overrides,
  };
}

describe("AdminSettings receiving project", () => {
  it("offers only writable non-archived projects and saves the choice or none", async () => {
    let current = makeSettings();
    const calls = mockApi({
      "GET /instance": instance,
      "GET /me": makeAccount({ is_admin: true }),
      "GET /me/notifications": { unread: 0, items: [] },
      "GET /workspaces": [makeWorkspace()],
      "GET /workspaces/workspace-1/projects": [
        makeProject({ id: "p-write", key: "KUR", name: "Kura", access: "manage" }),
        makeProject({ id: "p-read", key: "RO", name: "Read only", access: "read" }),
        makeProject({
          id: "p-arch",
          key: "OLD",
          name: "Archived",
          access: "manage",
          archived_at: 123,
        }),
      ],
      "GET /admin/settings": () => current,
      "PATCH /admin/settings": ({ body }: { body: Record<string, unknown> }) => {
        current = {
          ...current,
          ...body,
          reports_enabled: Boolean(body.reports_project_id ?? current.reports_project_id),
          reports_reason: "",
        };
        return current;
      },
    });
    const actor = userEvent.setup();
    renderApp("/settings/admin/settings");

    const picker = await screen.findByRole("combobox", { name: "Project for reports" });
    await actor.click(picker);
    expect(await screen.findByRole("option", { name: "None (off)" })).toBeVisible();
    expect(screen.getByRole("option", { name: "Kura (KUR)" })).toBeVisible();
    expect(screen.queryByRole("option", { name: /Read only/ })).toBeNull();
    expect(screen.queryByRole("option", { name: /Archived/ })).toBeNull();

    await actor.click(screen.getByRole("option", { name: "Kura (KUR)" }));
    await actor.click(screen.getByRole("button", { name: "Save settings" }));
    expect(await screen.findByText("Saved")).toBeInTheDocument();

    const firstPatch = calls.find((c) => c.method === "PATCH" && c.path === "/admin/settings");
    expect(firstPatch?.body).toMatchObject({ reports_project_id: "p-write" });
    expect(firstPatch?.body).not.toHaveProperty("reports_enabled");
    expect(firstPatch?.body).not.toHaveProperty("reports_reason");

    // Editing another field does not re-send reports_project_id.
    await actor.type(screen.getByLabelText("Instance name"), " HQ");
    await actor.click(screen.getByRole("button", { name: "Save settings" }));
    const patches = calls.filter((c) => c.method === "PATCH" && c.path === "/admin/settings");
    expect(patches).toHaveLength(2);
    expect(patches[1]?.body).not.toHaveProperty("reports_project_id");
  });

  it("shows why reporting turned off when the configured project is unavailable", async () => {
    let current = makeSettings({
      reports_project_id: "gone-project",
      reports_enabled: false,
      reports_reason: "The receiving project was deleted",
    });
    const calls = mockApi({
      "GET /instance": instance,
      "GET /me": makeAccount({ is_admin: true }),
      "GET /me/notifications": { unread: 0, items: [] },
      "GET /workspaces": [makeWorkspace()],
      "GET /workspaces/workspace-1/projects": [makeProject()],
      "GET /admin/settings": () => current,
      "PATCH /admin/settings": ({ body }: { body: Record<string, unknown> }) => {
        current = { ...current, ...body };
        return current;
      },
    });
    const actor = userEvent.setup();
    renderApp("/settings/admin/settings");

    expect(await screen.findByText("The receiving project was deleted")).toBeInTheDocument();
    expect(screen.getByRole("combobox", { name: "Project for reports" })).toHaveTextContent(
      "Current project (off)",
    );
    expect(screen.queryByRole("button", { name: "Turn reporting back on" })).toBeNull();

    // Unrelated saves keep working without sending the unavailable project ID.
    await actor.type(screen.getByLabelText("Instance name"), " HQ");
    await actor.click(screen.getByRole("button", { name: "Save settings" }));
    expect(await screen.findByText("Saved")).toBeInTheDocument();
    const patch = calls.find((c) => c.method === "PATCH" && c.path === "/admin/settings");
    expect(patch?.body).not.toHaveProperty("reports_project_id");
  });

  it("lets a writable admin turn reporting back on for the same project without sending it on unrelated saves", async () => {
    const reason = "The person who chose the receiving project left or was disabled";
    let current = makeSettings({
      reports_project_id: "p-write",
      reports_enabled: false,
      reports_reason: reason,
    });
    const calls = mockApi({
      "GET /instance": instance,
      "GET /me": makeAccount({ is_admin: true }),
      "GET /me/notifications": { unread: 0, items: [] },
      "GET /workspaces": [makeWorkspace()],
      "GET /workspaces/workspace-1/projects": [
        makeProject({ id: "p-write", key: "KUR", name: "Kura", access: "manage" }),
      ],
      "GET /admin/settings": () => current,
      "PATCH /admin/settings": ({ body }: { body: Record<string, unknown> }) => {
        const takesOver = "reports_project_id" in body;
        current = {
          ...current,
          ...body,
          ...(takesOver ? { reports_enabled: true, reports_reason: "" } : {}),
        };
        return current;
      },
    });
    const actor = userEvent.setup();
    renderApp("/settings/admin/settings");

    expect(await screen.findByText(reason)).toBeInTheDocument();
    expect(screen.getByRole("combobox", { name: "Project for reports" })).toHaveTextContent(
      "Kura (KUR)",
    );
    const reenableButton = await screen.findByRole("button", { name: "Turn reporting back on" });

    // Saving an unrelated field does not silently take over the receiving project.
    const nameInput = screen.getByLabelText("Instance name");
    await actor.type(nameInput, " HQ");
    await actor.click(screen.getByRole("button", { name: "Save settings" }));
    expect(await screen.findByText("Saved")).toBeInTheDocument();
    const firstPatch = calls.find((c) => c.method === "PATCH" && c.path === "/admin/settings");
    expect(firstPatch?.body).not.toHaveProperty("reports_project_id");
    expect(screen.getByText(reason)).toBeInTheDocument();

    // Unsaved edits stay intact when turning reporting back on.
    await actor.type(nameInput, " 2");
    await actor.click(reenableButton);
    expect(await screen.findByText("Reporting is back on.")).toBeInTheDocument();
    expect(screen.queryByText(reason)).toBeNull();
    expect(screen.queryByRole("button", { name: "Turn reporting back on" })).toBeNull();
    expect(nameInput).toHaveValue("Kura HQ 2");

    const patches = calls.filter((c) => c.method === "PATCH" && c.path === "/admin/settings");
    expect(patches).toHaveLength(2);
    expect(patches[1]?.body).toEqual({ reports_project_id: "p-write" });
  });
});

describe("AdminSettings job step retention", () => {
  it("saves a higher value without asking and omits job_steps_days on unrelated saves", async () => {
    let current = makeSettings({ job_steps_days: 30 });
    const calls = mockApi({
      "GET /instance": instance,
      "GET /me": makeAccount({ is_admin: true }),
      "GET /me/notifications": { unread: 0, items: [] },
      "GET /workspaces": [makeWorkspace()],
      "GET /workspaces/workspace-1/projects": [makeProject()],
      "GET /admin/settings": () => current,
      "PATCH /admin/settings": ({ body }: { body: Record<string, unknown> }) => {
        current = { ...current, ...body };
        return current;
      },
    });
    const actor = userEvent.setup();
    renderApp("/settings/admin/settings");

    const input = await screen.findByLabelText("Keep the steps of agent jobs (days)");
    expect(input).toHaveValue(30);
    expect(
      screen.getByText(
        "Job steps and finished builds older than this are deleted and cannot be restored. 1 to 3650 days.",
      ),
    ).toBeInTheDocument();

    // Unrelated saves omit job_steps_days.
    await actor.type(screen.getByLabelText("Instance name"), " HQ");
    await actor.click(screen.getByRole("button", { name: "Save settings" }));
    expect(await screen.findByText("Saved")).toBeInTheDocument();

    // Raising the value saves directly without confirmation.
    await actor.clear(input);
    await actor.type(input, "90");
    await actor.click(screen.getByRole("button", { name: "Save settings" }));
    expect(await screen.findByText("Saved")).toBeInTheDocument();
    expect(screen.queryByRole("alertdialog")).toBeNull();
    expect(input).toHaveValue(90);

    // Another unrelated save does not re-send job_steps_days.
    await actor.type(screen.getByLabelText("Instance name"), " 2");
    await actor.click(screen.getByRole("button", { name: "Save settings" }));
    expect(await screen.findByText("Saved")).toBeInTheDocument();

    const patches = calls.filter((c) => c.method === "PATCH" && c.path === "/admin/settings");
    expect(patches).toHaveLength(3);
    expect(patches[0]?.body).not.toHaveProperty("job_steps_days");
    expect(patches[1]?.body).toMatchObject({ job_steps_days: 90 });
    expect(patches[2]?.body).not.toHaveProperty("job_steps_days");
  });

  it("asks before lowering, keeps input on cancel, saves on confirm, and shows save failures in the dialog", async () => {
    let current = makeSettings({ job_steps_days: 30 });
    let failNext = true;
    const calls = mockApi({
      "GET /instance": instance,
      "GET /me": makeAccount({ is_admin: true }),
      "GET /me/notifications": { unread: 0, items: [] },
      "GET /workspaces": [makeWorkspace()],
      "GET /workspaces/workspace-1/projects": [makeProject()],
      "GET /admin/settings": () => current,
      "PATCH /admin/settings": ({ body }: { body: Record<string, unknown> }) => {
        if (failNext) {
          failNext = false;
          return problem(500, "unknown", "Database busy");
        }
        current = { ...current, ...body };
        return current;
      },
    });
    const actor = userEvent.setup();
    renderApp("/settings/admin/settings");

    const nameInput = await screen.findByLabelText("Instance name");
    const input = screen.getByLabelText("Keep the steps of agent jobs (days)");
    await actor.type(nameInput, " HQ");
    await actor.clear(input);
    await actor.type(input, "14");
    await actor.click(screen.getByRole("button", { name: "Save settings" }));

    const firstDialog = await screen.findByRole("alertdialog");
    expect(within(firstDialog).getByText("Keep job steps for 14 days?")).toBeInTheDocument();
    expect(
      within(firstDialog).getByText(
        "This is lower than 30 days. Job steps and finished builds older than 14 days will be deleted and cannot be restored.",
      ),
    ).toBeInTheDocument();
    expect(calls.filter((c) => c.method === "PATCH")).toHaveLength(0);

    // Canceling sends nothing and keeps the typed edits.
    await actor.click(within(firstDialog).getByRole("button", { name: "Cancel" }));
    expect(screen.queryByRole("alertdialog")).toBeNull();
    expect(input).toHaveValue(14);
    expect(nameInput).toHaveValue("Kura HQ");
    expect(calls.filter((c) => c.method === "PATCH")).toHaveLength(0);

    // Confirming when the server fails keeps the dialog open with the error.
    await actor.click(screen.getByRole("button", { name: "Save settings" }));
    const retryDialog = await screen.findByRole("alertdialog");
    await actor.click(within(retryDialog).getByRole("button", { name: "Save and shorten" }));
    expect(await within(retryDialog).findByText("Database busy")).toBeInTheDocument();
    expect(input).toHaveValue(14);

    // Canceling after a failure clears the stale error outside the dialog.
    await actor.click(within(retryDialog).getByRole("button", { name: "Cancel" }));
    expect(screen.queryByText("Database busy")).toBeNull();
    expect(input).toHaveValue(14);

    // Confirming succeeds, closes the dialog, shows Saved, and updates the baseline.
    await actor.click(screen.getByRole("button", { name: "Save settings" }));
    const finalDialog = await screen.findByRole("alertdialog");
    await actor.click(within(finalDialog).getByRole("button", { name: "Save and shorten" }));
    expect(await screen.findByText("Saved")).toBeInTheDocument();
    expect(screen.queryByRole("alertdialog")).toBeNull();
    expect(input).toHaveValue(14);

    // Lowering again compares against the new saved value (14), using singular day wording at 1.
    await actor.clear(input);
    await actor.type(input, "1");
    await actor.click(screen.getByRole("button", { name: "Save settings" }));
    const oneDayDialog = await screen.findByRole("alertdialog");
    expect(within(oneDayDialog).getByText("Keep job steps for 1 day?")).toBeInTheDocument();
    expect(
      within(oneDayDialog).getByText(
        "This is lower than 14 days. Job steps and finished builds older than 1 day will be deleted and cannot be restored.",
      ),
    ).toBeInTheDocument();

    const patches = calls.filter((c) => c.method === "PATCH" && c.path === "/admin/settings");
    expect(patches).toHaveLength(2);
    expect(patches[1]?.body).toMatchObject({ name: "Kura HQ", job_steps_days: 14 });
  });

  it("shows an error at the field and sends nothing for empty, decimal, or out-of-range values", async () => {
    const calls = mockApi({
      "GET /instance": instance,
      "GET /me": makeAccount({ is_admin: true }),
      "GET /me/notifications": { unread: 0, items: [] },
      "GET /workspaces": [makeWorkspace()],
      "GET /workspaces/workspace-1/projects": [makeProject()],
      "GET /admin/settings": () => makeSettings({ job_steps_days: 30 }),
      "PATCH /admin/settings": () => makeSettings(),
    });
    const actor = userEvent.setup();
    renderApp("/settings/admin/settings");

    const input = await screen.findByLabelText("Keep the steps of agent jobs (days)");
    const saveButton = screen.getByRole("button", { name: "Save settings" });

    for (const invalid of ["", "0", "3651", "1.5", "-5"]) {
      await actor.clear(input);
      if (invalid) await actor.type(input, invalid);
      await actor.click(saveButton);
      expect(await screen.findByRole("alert")).toHaveTextContent(
        "Enter a whole number from 1 to 3650.",
      );
      expect(input).toHaveAttribute("aria-invalid", "true");
      expect(calls.filter((c) => c.method === "PATCH")).toHaveLength(0);
    }

    // Returning to the saved value clears the error and does not send job_steps_days.
    await actor.clear(input);
    await actor.type(input, "30");
    expect(input).toHaveAttribute("aria-invalid", "false");
    expect(screen.queryByRole("alert")).toBeNull();
    await actor.click(saveButton);
    expect(await screen.findByText("Saved")).toBeInTheDocument();
    const patch = calls.find((c) => c.method === "PATCH" && c.path === "/admin/settings");
    expect(patch?.body).not.toHaveProperty("job_steps_days");
  });

  it("fetches the latest job_steps_days before deciding to ask and omits it on unrelated saves", async () => {
    let getCount = 0;
    let current = makeSettings({ job_steps_days: 30 });
    const calls = mockApi({
      "GET /instance": instance,
      "GET /me": makeAccount({ is_admin: true }),
      "GET /me/notifications": { unread: 0, items: [] },
      "GET /workspaces": [makeWorkspace()],
      "GET /workspaces/workspace-1/projects": [makeProject()],
      "GET /admin/settings": () => {
        getCount += 1;
        if (getCount === 1) return current;
        if (getCount === 2) {
          current = { ...current, job_steps_days: 80 };
          return current;
        }
        current = { ...current, job_steps_days: 90 };
        return current;
      },
      "PATCH /admin/settings": ({ body }: { body: Record<string, unknown> }) => {
        current = { ...current, ...body };
        return current;
      },
    });
    const actor = userEvent.setup();
    const { queryClient } = renderApp("/settings/admin/settings");

    const input = await screen.findByLabelText("Keep the steps of agent jobs (days)");
    expect(input).toHaveValue(30);

    // Background refetch updates the cache to 80 while the mounted form still shows 30.
    await queryClient.refetchQueries({ queryKey: keys.adminSettings });
    expect(getCount).toBe(2);
    expect(input).toHaveValue(30);

    // Typing 60 reads the server's 90 (not the mounted 30 or cached 80) and asks with 90.
    await actor.clear(input);
    await actor.type(input, "60");
    await actor.click(screen.getByRole("button", { name: "Save settings" }));

    const dialog = await screen.findByRole("alertdialog");
    expect(getCount).toBe(3);
    expect(within(dialog).getByText("Keep job steps for 60 days?")).toBeInTheDocument();
    expect(
      within(dialog).getByText(
        "This is lower than 90 days. Job steps and finished builds older than 60 days will be deleted and cannot be restored.",
      ),
    ).toBeInTheDocument();
    expect(calls.filter((c) => c.method === "PATCH")).toHaveLength(0);

    // Canceling keeps the typed value and sends nothing.
    await actor.click(within(dialog).getByRole("button", { name: "Cancel" }));
    expect(screen.queryByRole("alertdialog")).toBeNull();
    expect(input).toHaveValue(60);
    expect(calls.filter((c) => c.method === "PATCH")).toHaveLength(0);

    // Confirming sends 60.
    await actor.click(screen.getByRole("button", { name: "Save settings" }));
    const confirmDialog = await screen.findByRole("alertdialog");
    await actor.click(within(confirmDialog).getByRole("button", { name: "Save and shorten" }));
    expect(await screen.findByText("Saved")).toBeInTheDocument();
    const patches = calls.filter((c) => c.method === "PATCH" && c.path === "/admin/settings");
    expect(patches).toHaveLength(1);
    expect(patches[0]?.body).toMatchObject({ job_steps_days: 60 });
  });

  it("omits job_steps_days on an unrelated save even after the server changed it", async () => {
    let current = makeSettings({ job_steps_days: 30 });
    const calls = mockApi({
      "GET /instance": instance,
      "GET /me": makeAccount({ is_admin: true }),
      "GET /me/notifications": { unread: 0, items: [] },
      "GET /workspaces": [makeWorkspace()],
      "GET /workspaces/workspace-1/projects": [makeProject()],
      "GET /admin/settings": () => current,
      "PATCH /admin/settings": ({ body }: { body: Record<string, unknown> }) => {
        current = { ...current, ...body };
        return current;
      },
    });
    const actor = userEvent.setup();
    const { queryClient } = renderApp("/settings/admin/settings");

    const nameInput = await screen.findByLabelText("Instance name");
    const input = screen.getByLabelText("Keep the steps of agent jobs (days)");
    expect(input).toHaveValue(30);

    current = { ...current, job_steps_days: 90 };
    await queryClient.refetchQueries({ queryKey: keys.adminSettings });
    expect(input).toHaveValue(30);

    await actor.type(nameInput, " HQ");
    await actor.click(screen.getByRole("button", { name: "Save settings" }));
    expect(await screen.findByText("Saved")).toBeInTheDocument();
    expect(screen.queryByRole("alertdialog")).toBeNull();
    expect(input).toHaveValue(90);

    const patches = calls.filter((c) => c.method === "PATCH" && c.path === "/admin/settings");
    expect(patches).toHaveLength(1);
    expect(patches[0]?.body).toMatchObject({ name: "Kura HQ" });
    expect(patches[0]?.body).not.toHaveProperty("job_steps_days");
  });

  it("shows the read error and saves nothing when checking current job_steps_days fails", async () => {
    let failRead = false;
    const calls = mockApi({
      "GET /instance": instance,
      "GET /me": makeAccount({ is_admin: true }),
      "GET /me/notifications": { unread: 0, items: [] },
      "GET /workspaces": [makeWorkspace()],
      "GET /workspaces/workspace-1/projects": [makeProject()],
      "GET /admin/settings": () => {
        if (failRead) return problem(500, "unknown", "Settings unavailable");
        return makeSettings({ job_steps_days: 30 });
      },
      "PATCH /admin/settings": () => makeSettings(),
    });
    const actor = userEvent.setup();
    renderApp("/settings/admin/settings");

    const input = await screen.findByLabelText("Keep the steps of agent jobs (days)");
    failRead = true;
    await actor.clear(input);
    await actor.type(input, "60");
    await actor.click(screen.getByRole("button", { name: "Save settings" }));

    expect(await screen.findByText("Settings unavailable")).toBeInTheDocument();
    expect(screen.queryByRole("alertdialog")).toBeNull();
    expect(input).toHaveValue(60);
    expect(calls.filter((c) => c.method === "PATCH")).toHaveLength(0);
  });

  it("updates untouched job_steps_days when turning reporting back on", async () => {
    let current = makeSettings({
      job_steps_days: 30,
      reports_project_id: "p-write",
      reports_enabled: false,
      reports_reason: "The person who chose the receiving project left or was disabled",
    });
    const calls = mockApi({
      "GET /instance": instance,
      "GET /me": makeAccount({ is_admin: true }),
      "GET /me/notifications": { unread: 0, items: [] },
      "GET /workspaces": [makeWorkspace()],
      "GET /workspaces/workspace-1/projects": [
        makeProject({ id: "p-write", key: "KUR", name: "Kura", access: "manage" }),
      ],
      "GET /admin/settings": () => current,
      "PATCH /admin/settings": ({ body }: { body: Record<string, unknown> }) => {
        current = {
          ...current,
          ...body,
          ...(body.reports_project_id
            ? { reports_enabled: true, reports_reason: "", job_steps_days: 90 }
            : {}),
        };
        return current;
      },
    });
    const actor = userEvent.setup();
    renderApp("/settings/admin/settings");

    const input = await screen.findByLabelText("Keep the steps of agent jobs (days)");
    expect(input).toHaveValue(30);
    await actor.click(await screen.findByRole("button", { name: "Turn reporting back on" }));
    expect(await screen.findByText("Reporting is back on.")).toBeInTheDocument();
    expect(input).toHaveValue(90);

    await actor.type(screen.getByLabelText("Instance name"), " HQ");
    await actor.click(screen.getByRole("button", { name: "Save settings" }));
    expect(await screen.findByText("Saved")).toBeInTheDocument();
    const patches = calls.filter((c) => c.method === "PATCH" && c.path === "/admin/settings");
    expect(patches).toHaveLength(2);
    expect(patches[1]?.body).not.toHaveProperty("job_steps_days");
  });

  it("ignores Escape while the confirmed save runs and shows Saved on success", async () => {
    let current = makeSettings({ job_steps_days: 30 });
    const deferred: { finish: ((value: AdminSettings) => void) | null } = { finish: null };
    let patchStarted = false;
    mockApi({
      "GET /instance": instance,
      "GET /me": makeAccount({ is_admin: true }),
      "GET /me/notifications": { unread: 0, items: [] },
      "GET /workspaces": [makeWorkspace()],
      "GET /workspaces/workspace-1/projects": [makeProject()],
      "GET /admin/settings": () => current,
      "PATCH /admin/settings": ({ body }: { body: Record<string, unknown> }) => {
        patchStarted = true;
        return new Promise<AdminSettings>((resolve) => {
          deferred.finish = (value) => {
            current = { ...value, ...body };
            resolve(current);
          };
        });
      },
    });
    const actor = userEvent.setup();
    renderApp("/settings/admin/settings");

    const input = await screen.findByLabelText("Keep the steps of agent jobs (days)");
    await actor.clear(input);
    await actor.type(input, "14");
    await actor.click(screen.getByRole("button", { name: "Save settings" }));

    const dialog = await screen.findByRole("alertdialog");
    await actor.click(within(dialog).getByRole("button", { name: "Save and shorten" }));
    await waitFor(() => expect(patchStarted).toBe(true));

    await actor.keyboard("{Escape}");
    expect(screen.getByRole("alertdialog")).toBeInTheDocument();

    deferred.finish?.(current);
    expect(await screen.findByText("Saved")).toBeInTheDocument();
    expect(screen.queryByRole("alertdialog")).toBeNull();
    expect(input).toHaveValue(14);
  });

  it("ignores Escape while the confirmed save runs and shows the error inside the dialog on failure", async () => {
    const current = makeSettings({ job_steps_days: 30 });
    const deferred: { finish: (() => void) | null } = { finish: null };
    let patchStarted = false;
    mockApi({
      "GET /instance": instance,
      "GET /me": makeAccount({ is_admin: true }),
      "GET /me/notifications": { unread: 0, items: [] },
      "GET /workspaces": [makeWorkspace()],
      "GET /workspaces/workspace-1/projects": [makeProject()],
      "GET /admin/settings": () => current,
      "PATCH /admin/settings": () => {
        patchStarted = true;
        return new Promise<unknown>((resolve) => {
          deferred.finish = () => resolve(problem(500, "unknown", "Database busy"));
        });
      },
    });
    const actor = userEvent.setup();
    renderApp("/settings/admin/settings");

    const input = await screen.findByLabelText("Keep the steps of agent jobs (days)");
    await actor.clear(input);
    await actor.type(input, "14");
    await actor.click(screen.getByRole("button", { name: "Save settings" }));

    const dialog = await screen.findByRole("alertdialog");
    await actor.click(within(dialog).getByRole("button", { name: "Save and shorten" }));
    await waitFor(() => expect(patchStarted).toBe(true));

    await actor.keyboard("{Escape}");
    expect(screen.getByRole("alertdialog")).toBeInTheDocument();

    deferred.finish?.();
    expect(await within(dialog).findByText("Database busy")).toBeInTheDocument();
    expect(screen.getByRole("alertdialog")).toBeInTheDocument();
    expect(input).toHaveValue(14);

    // Once the failed save finishes, Escape can close the dialog and clears the stale error.
    await actor.keyboard("{Escape}");
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    expect(screen.queryByText("Database busy")).toBeNull();
  });

  it("renders the field, error, and confirmation dialog in Turkish", async () => {
    setLocale("tr");
    try {
      mockApi({
        "GET /instance": instance,
        "GET /me": makeAccount({ is_admin: true, locale: "tr" }),
        "GET /me/notifications": { unread: 0, items: [] },
        "GET /workspaces": [makeWorkspace()],
        "GET /workspaces/workspace-1/projects": [makeProject()],
        "GET /admin/settings": () => makeSettings({ job_steps_days: 30 }),
        "PATCH /admin/settings": () => makeSettings(),
      });
      const actor = userEvent.setup();
      renderApp("/settings/admin/settings");

      const input = await screen.findByLabelText("Agent job adımlarını sakla (gün)");
      expect(
        screen.getByText(
          "Bundan eski job adımları ve biten build'ler silinir ve geri alınamaz. 1 ile 3650 gün arası.",
        ),
      ).toBeInTheDocument();

      await actor.clear(input);
      await actor.type(input, "0");
      await actor.click(screen.getByRole("button", { name: "Ayarları kaydet" }));
      expect(await screen.findByRole("alert")).toHaveTextContent(
        "1 ile 3650 arasında bir tam sayı gir.",
      );

      await actor.clear(input);
      await actor.type(input, "7");
      await actor.click(screen.getByRole("button", { name: "Ayarları kaydet" }));
      const dialog = await screen.findByRole("alertdialog");
      expect(within(dialog).getByText("Job adımları 7 gün saklansın mı?")).toBeInTheDocument();
      expect(
        within(dialog).getByText(
          "Bu, önceki 30 günden daha düşük. 7 günden eski job adımları ve biten build'ler silinir ve geri alınamaz.",
        ),
      ).toBeInTheDocument();
      expect(within(dialog).getByRole("button", { name: "Kaydet ve kısalt" })).toBeInTheDocument();
    } finally {
      setLocale("en");
    }
  });
});
