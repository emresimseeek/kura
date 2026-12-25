import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { Notification, NotificationList } from "@/api/types";
import {
  instance,
  makeAccount,
  makeProject,
  makeProjectDetail,
  makeWorkspace,
} from "@/test/fixtures";
import { type ApiCall, mockApi } from "@/test/mock-api";
import { renderApp } from "@/test/render";

const acme = makeWorkspace({ id: "workspace-1", slug: "acme", name: "Acme" });
const north = makeWorkspace({ id: "workspace-2", slug: "north", name: "North" });

function baseRoutes(notifications: (call: ApiCall) => NotificationList) {
  return {
    "GET /instance": instance,
    "GET /me": makeAccount({ is_admin: true }),
    "GET /workspaces": [acme, north],
    "GET /workspaces/workspace-1/projects": [makeProject()],
    "GET /projects/project-1": makeProjectDetail(),
    "GET /workspaces/workspace-1/home": {
      week_from: "2026-12-21",
      week_to: "2026-12-27",
      this_week: [],
      next: [],
      activity: [],
    },
    "GET /workspaces/workspace-1/needs-you": { total: 0, items: [], github: [], agents: [] },
    "GET /me/reminders": [],
    "GET /me/notifications": notifications,
  };
}

describe("unread counts across workspaces", () => {
  it("shows no Inbox number and 'You are up to date.' when 31 are unread only in another workspace, while marking the switcher", async () => {
    const calls = mockApi(
      baseRoutes((call) => ({
        unread: call.query.workspace_id === "workspace-1" ? 0 : 31,
        unread_by_workspace: { "workspace-2": 31 },
        unread_system: 0,
        items: [],
      })),
    );
    renderApp("/w/acme");

    const switcher = await screen.findByRole("button", {
      name: "Switch workspace: Acme, 31 unread notifications in other workspaces",
    });
    expect(await screen.findByText("You are up to date.")).toBeInTheDocument();

    const sidebar = screen.getByRole("navigation", { name: "Main navigation" });
    const inboxLink = within(sidebar).getByRole("link", { name: "Inbox" });
    expect(within(inboxLink).queryByText(/unread/)).not.toBeInTheDocument();
    expect(
      calls.some(
        (call) =>
          call.path === "/me/notifications" &&
          call.query.workspace_id === "workspace-1" &&
          call.query.include_system === "true",
      ),
    ).toBe(true);

    const user = userEvent.setup();
    await user.click(switcher);
    const northItem = await screen.findByRole("menuitemcheckbox", {
      name: "North, 31 unread notifications",
    });
    expect(northItem).toHaveTextContent("31");
    expect(await screen.findByRole("menuitemcheckbox", { name: "Acme" })).not.toHaveTextContent(
      /unread/,
    );
  });

  it("keeps 'Mark all as read' enabled on Inbox when unread items exist only in another workspace", async () => {
    mockApi(
      baseRoutes((call) => ({
        unread: call.query.workspace_id === "workspace-1" ? 0 : 31,
        unread_by_workspace: { "workspace-2": 31 },
        unread_system: 0,
        items: [],
      })),
    );
    renderApp("/w/acme/inbox");

    const user = userEvent.setup();
    await user.click(await screen.findByRole("button", { name: "Actions for the inbox" }));
    const markAll = await screen.findByRole("menuitem", { name: /Mark all as read/ });
    expect(markAll).not.toHaveAttribute("aria-disabled", "true");
    expect(markAll).not.toHaveAttribute("data-disabled");
  });

  it("counts and lists notices without a workspace on Home and Inbox without lighting the switcher", async () => {
    const notice: Notification = {
      id: "n-sys-1",
      event: {
        id: "n-sys-1",
        workspace_id: "",
        project_id: null,
        issue_id: null,
        page_id: null,
        actor_id: null,
        via: "system",
        kind: "backup.failed",
        field: "",
        old_value: null,
        new_value: null,
        created_at: Date.UTC(2026, 11, 25, 12),
      },
      actor: null,
      title: "The nightly backup needs attention",
      read_at: null,
      created_at: Date.UTC(2026, 11, 25, 12),
      details: { place: "disk", name: "/backups", problem: "failed" },
    };
    mockApi(
      baseRoutes((call) => ({
        unread: 1,
        unread_by_workspace: {},
        unread_system: 1,
        items: call.query.include_system === "true" || !call.query.workspace_id ? [notice] : [],
      })),
    );
    renderApp("/w/acme");

    const switcher = await screen.findByRole("button", { name: "Switch workspace: Acme" });
    const sidebar = screen.getByRole("navigation", { name: "Main navigation" });
    await waitFor(() =>
      expect(within(sidebar).getByText("1 unread notification")).toBeInTheDocument(),
    );
    expect(await screen.findByText("The nightly backup needs attention")).toBeInTheDocument();
    expect(screen.getByText(/Folder \/backups/)).toBeInTheDocument();

    const user = userEvent.setup();
    await user.click(switcher);
    expect(await screen.findByRole("menuitemcheckbox", { name: "North" })).toBeInTheDocument();
  });

  it("formats singular and 99+ unread counts in other workspaces", async () => {
    mockApi(
      baseRoutes(() => ({
        unread: 1,
        unread_by_workspace: { "workspace-2": 1 },
        unread_system: 0,
        items: [],
      })),
    );
    const first = renderApp("/w/acme");
    await screen.findByRole("button", {
      name: "Switch workspace: Acme, 1 unread notification in other workspaces",
    });
    first.unmount();

    mockApi(
      baseRoutes(() => ({
        unread: 120,
        unread_by_workspace: { "workspace-2": 120 },
        unread_system: 0,
        items: [],
      })),
    );
    renderApp("/w/acme");
    const switcher = await screen.findByRole("button", {
      name: "Switch workspace: Acme, 120 unread notifications in other workspaces",
    });
    const user = userEvent.setup();
    await user.click(switcher);
    const northItem = await screen.findByRole("menuitemcheckbox", {
      name: "North, 120 unread notifications",
    });
    expect(northItem).toHaveTextContent("99+");
  });
});
