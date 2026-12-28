import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { AdminSettings } from "@/api/types";
import { instance, makeAccount, makeProject, makeWorkspace } from "@/test/fixtures";
import { mockApi } from "@/test/mock-api";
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
    mockApi({
      "GET /instance": instance,
      "GET /me": makeAccount({ is_admin: true }),
      "GET /me/notifications": { unread: 0, items: [] },
      "GET /workspaces": [makeWorkspace()],
      "GET /workspaces/workspace-1/projects": [makeProject()],
      "GET /admin/settings": makeSettings({
        reports_project_id: "gone-project",
        reports_enabled: false,
        reports_reason: "The receiving project was deleted",
      }),
    });
    renderApp("/settings/admin/settings");

    expect(await screen.findByText("The receiving project was deleted")).toBeInTheDocument();
    expect(screen.getByRole("combobox", { name: "Project for reports" })).toHaveTextContent(
      "Current project (off)",
    );
  });
});
