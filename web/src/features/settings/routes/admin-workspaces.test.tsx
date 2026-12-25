import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { instance, makeAccount, makeUser, makeWorkspace } from "@/test/fixtures";
import { mockApi } from "@/test/mock-api";
import { renderApp } from "@/test/render";

it("offers people and agents as members, but not the names of an agent's programs", async () => {
  const workspace = {
    id: "ws",
    name: "Studio",
    slug: "studio",
    members: 0,
    projects: 0,
    owners: [],
  };
  mockApi({
    "GET /instance": instance,
    "GET /me": makeAccount({ is_admin: true }),
    "GET /me/notifications": { unread: 0, items: [] },
    "GET /workspaces": [makeWorkspace()],
    "GET /admin/workspaces": [workspace],
    "GET /admin/workspaces/ws": { id: "ws", name: "Studio", members: [], projects: [] },
    "GET /admin/users": [
      makeUser({ id: "ada", name: "Ada" }),
      makeUser({
        id: "bot",
        name: "Build bot",
        kind: "agent",
        agent_type: "runner",
        owner_id: "ada",
      }),
      makeUser({
        id: "bot-owned",
        name: "Helper",
        kind: "agent",
        agent_type: "runner",
        owner_id: "ada",
        owner_name: "Ada",
      }),
      makeUser({ id: "name", name: "Quill", kind: "agent", owner_id: "ada", program_of: "bot" }),
    ],
  });
  renderApp("/settings/admin/workspaces");
  const actor = userEvent.setup();
  await actor.click(await screen.findByRole("button", { name: "Members of Studio" }));
  const dialog = within(await screen.findByRole("dialog"));

  await actor.click(await dialog.findByRole("combobox", { name: "Person or agent" }));
  expect(await screen.findByRole("option", { name: "Ada" })).toBeVisible();
  expect(screen.getByRole("option", { name: "Helper · Ada · Agent" })).toBeVisible();
  expect(screen.queryByRole("option", { name: /Quill/ })).toBeNull();
  await actor.click(screen.getByRole("option", { name: "Build bot · Agent" }));

  await actor.click(dialog.getByRole("combobox", { name: "Role" }));
  expect(await screen.findByRole("option", { name: "Member" })).toBeVisible();
  expect(screen.queryByRole("option", { name: "Owner" })).toBeNull();
});
