import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { AdminUser } from "@/api/types";
import { instance, makeAccount, makeUser, makeWorkspace } from "@/test/fixtures";
import { mockApi } from "@/test/mock-api";
import { renderApp } from "@/test/render";

const user = (id: string, name: string, values: Partial<AdminUser> = {}): AdminUser => ({
  ...makeUser({ id, name, kind: "agent", owner_id: "somebody", email: null }),
  last_seen_at: null,
  has_password: false,
  two_factor: false,
  providers: [],
  email_verified: false,
  ...values,
});
const agent = user("agent", "Build bot", { agent_type: "runner" });
const name = user("name", "Quill", { program_of: "agent" });

function open(users: AdminUser[]) {
  mockApi({
    "GET /instance": instance,
    "GET /me": makeAccount({ is_admin: true }),
    "GET /me/notifications": { unread: 0, items: [] },
    "GET /workspaces": [makeWorkspace()],
    "GET /admin/users": users,
  });
  renderApp("/settings/admin/users");
}

/** What the dialog asks before it deletes the name. */
async function question() {
  const actor = userEvent.setup();
  await actor.click(await screen.findByRole("button", { name: "Manage Quill" }));
  await actor.click(await screen.findByRole("button", { name: "Delete" }));
  return within(await screen.findByRole("alertdialog", { name: "Delete Quill?" }));
}

it("says whose name it is, and as whom the program goes on without it", async () => {
  open([agent, name]);
  expect(await screen.findByText("Program of Build bot")).toBeVisible();
  expect(screen.getByText("Agent")).toBeVisible();
  const dialog = await question();
  expect(dialog.getByText("The program then works as Build bot, in all workspaces.")).toBeVisible();
  expect(dialog.queryByText(/keys and agents are removed/)).toBeNull();
});

it("says it in general when the list has no such agent, as in a search", async () => {
  open([name]);
  expect(await screen.findByText("Name of a program")).toBeVisible();
  const dialog = await question();
  expect(dialog.getByText("The program then works as its agent, in all workspaces.")).toBeVisible();
});
