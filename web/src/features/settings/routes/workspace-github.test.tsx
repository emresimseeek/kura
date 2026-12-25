import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, it } from "vitest";
import type { GitAccount } from "@/api/types";
import { instance, makeAccount, makeWorkspace } from "@/test/fixtures";
import { mockApi } from "@/test/mock-api";
import { renderApp } from "@/test/render";
import { appSettingsLinks } from "./workspace-github";

function makeGitAccount(overrides: Partial<GitAccount> = {}): GitAccount {
  return {
    id: "git-1",
    workspace_id: "workspace-1",
    kind: "app",
    name: "acme",
    state: "ok",
    state_at: 1,
    expires_at: null,
    messages: true,
    last_message_at: null,
    repo_count: 1,
    url: "https://github.com/apps/kura-agent-acme",
    install_url: "https://github.com/apps/kura-agent-acme/installations/new?state=git-1",
    missing_permissions: [],
    missing_events: [],
    permissions_url: null,
    created_by: "user-1",
    created_at: 1,
    ...overrides,
  };
}

async function open(accounts: GitAccount[]) {
  mockApi({
    "GET /instance": instance,
    "GET /me": makeAccount(),
    "GET /me/notifications": { unread: 0, items: [] },
    "GET /workspaces": [makeWorkspace({ role: "owner" })],
    "GET /workspaces/workspace-1/projects": [],
    "GET /workspaces/workspace-1/git-accounts": accounts,
  });
  renderApp("/settings/w/acme/github");
  await screen.findByRole("button", { name: "Connect GitHub" });
}

it("offers the Kura logo and both settings links in the row menu dialog when owner type is not stored", async () => {
  await open([makeGitAccount()]);
  const row = (await screen.findByText("acme")).closest("li");
  if (!row) throw new Error("expected account row");
  expect(row.children).toHaveLength(1);
  expect(screen.queryByRole("link", { name: "Download Kura logo (PNG)" })).toBeNull();
  expect(screen.queryByText(/Display information/)).toBeNull();

  const user = userEvent.setup();
  await user.click(screen.getByRole("button", { name: "Actions for acme" }));
  const items = await screen.findAllByRole("menuitem");
  const openIndex = items.findIndex((item) => item.textContent?.includes("Open the app on GitHub"));
  const logoIndex = items.findIndex((item) => item.textContent?.includes("Add the Kura logo"));
  expect(openIndex).toBeGreaterThanOrEqual(0);
  expect(logoIndex).toBe(openIndex + 1);
  const logoItem = items[logoIndex];
  if (!logoItem) throw new Error("expected Add the Kura logo menu item");

  await user.click(logoItem);
  const dialog = await screen.findByRole("dialog", { name: "Add the Kura logo" });
  expect(
    within(dialog).getByText(
      "GitHub lets no program set the logo. Download it, then upload it under Display information.",
    ),
  ).toBeVisible();
  expect(within(dialog).queryByRole("img")).toBeNull();
  const download = within(dialog).getByRole("link", { name: "Download Kura logo (PNG)" });
  expect(download).toHaveAttribute("href", "/icon-512.png");
  expect(download).toHaveAttribute("download", "kura-logo.png");
  expect(within(dialog).getByRole("link", { name: "Personal app settings" })).toHaveAttribute(
    "href",
    "https://github.com/settings/apps/kura-agent-acme",
  );
  expect(within(dialog).getByRole("link", { name: "Organization app settings" })).toHaveAttribute(
    "href",
    "https://github.com/organizations/acme/settings/apps/kura-agent-acme",
  );
});

it("links directly to the personal or organization app settings in the dialog when permissions_url reveals it", async () => {
  await open([
    makeGitAccount({
      id: "personal",
      name: "ada",
      url: "https://github.com/apps/kura-ada",
      permissions_url: "https://github.com/settings/installations/12",
    }),
    makeGitAccount({
      id: "org",
      name: "nova-works",
      url: "https://github.com/apps/kura-nova",
      permissions_url: "https://github.com/organizations/nova-works/settings/installations/34",
    }),
  ]);
  await screen.findByText("ada");
  const user = userEvent.setup();

  await user.click(screen.getByRole("button", { name: "Actions for ada" }));
  await user.click(await screen.findByRole("menuitem", { name: "Add the Kura logo" }));
  let dialog = await screen.findByRole("dialog", { name: "Add the Kura logo" });
  expect(within(dialog).getByRole("link", { name: "Download Kura logo (PNG)" })).toHaveAttribute(
    "href",
    "/icon-512.png",
  );
  expect(within(dialog).getByRole("link", { name: "App settings on GitHub" })).toHaveAttribute(
    "href",
    "https://github.com/settings/apps/kura-ada",
  );
  expect(within(dialog).queryByRole("link", { name: "Personal app settings" })).toBeNull();
  expect(within(dialog).queryByRole("link", { name: "Organization app settings" })).toBeNull();
  await user.keyboard("{Escape}");

  await user.click(screen.getByRole("button", { name: "Actions for nova-works" }));
  await user.click(await screen.findByRole("menuitem", { name: "Add the Kura logo" }));
  dialog = await screen.findByRole("dialog", { name: "Add the Kura logo" });
  expect(within(dialog).getByRole("link", { name: "App settings on GitHub" })).toHaveAttribute(
    "href",
    "https://github.com/organizations/nova-works/settings/apps/kura-nova",
  );
  expect(within(dialog).queryByRole("link", { name: "Personal app settings" })).toBeNull();
  expect(within(dialog).queryByRole("link", { name: "Organization app settings" })).toBeNull();
});

it("shows the logo menu entry for ok, pending, and paused apps, and hides it for tokens and dead apps", async () => {
  await open([
    makeGitAccount({ id: "ok", name: "ok-app", state: "ok" }),
    makeGitAccount({ id: "pending", name: "wait-app", state: "pending" }),
    makeGitAccount({ id: "paused", name: "paused-app", state: "paused" }),
    makeGitAccount({ id: "gone", name: "gone-app", state: "no_access" }),
    makeGitAccount({ id: "expired", name: "expired-app", state: "expired" }),
    makeGitAccount({ id: "tok", name: "token-acc", kind: "token", url: null, install_url: null }),
  ]);
  await screen.findByText("wait-app");
  const user = userEvent.setup();

  for (const name of ["ok-app", "wait-app", "paused-app"]) {
    await user.click(screen.getByRole("button", { name: `Actions for ${name}` }));
    expect(await screen.findByRole("menuitem", { name: "Add the Kura logo" })).toBeVisible();
    await user.keyboard("{Escape}");
  }

  for (const name of ["gone-app", "expired-app"]) {
    await user.click(screen.getByRole("button", { name: `Actions for ${name}` }));
    await screen.findByRole("menuitem", { name: "Disconnect" });
    expect(screen.queryByRole("menuitem", { name: "Add the Kura logo" })).toBeNull();
    await user.keyboard("{Escape}");
  }

  expect(screen.queryByRole("button", { name: "Actions for token-acc" })).toBeNull();
});

it("shows missing permissions and events below a row and nothing below when none are missing", async () => {
  await open([
    makeGitAccount({
      id: "warn",
      name: "warn-app",
      missing_permissions: ["contents:write"],
      missing_events: ["issues"],
    }),
    makeGitAccount({ id: "clean", name: "clean-app" }),
  ]);
  const warnRow = (await screen.findByText("warn-app")).closest("li");
  const cleanRow = screen.getByText("clean-app").closest("li");
  if (!warnRow || !cleanRow) throw new Error("expected account rows");
  expect(
    within(warnRow).getByText(
      "Missing app permissions: contents:write. Runner jobs wait until approved on GitHub.",
    ),
  ).toBeVisible();
  expect(
    within(warnRow).getByText(
      "Missing webhook events: issues. Review comments are not delivered until approved on GitHub.",
    ),
  ).toBeVisible();
  expect(cleanRow.children).toHaveLength(1);
});

it("keeps the Connect GitHub modal free of the logo note", async () => {
  await open([makeGitAccount()]);
  const user = userEvent.setup();
  await user.click(screen.getByRole("button", { name: "Connect GitHub" }));
  const dialog = await screen.findByRole("dialog", { name: "Connect GitHub" });
  expect(within(dialog).queryByText(/logo/i)).toBeNull();
});

it("ignores non-GitHub app URLs and unsafe owner names when building settings links", () => {
  expect(
    appSettingsLinks(
      makeGitAccount({
        name: "../admin",
        url: "https://evil.example/apps/fake",
        permissions_url: "https://github.com/organizations/evil/settings/installations/1",
      }),
    ),
  ).toEqual({ personal: "https://github.com/settings/apps" });
  expect(
    appSettingsLinks(
      makeGitAccount({
        name: "acme",
        url: "https://github.com/apps/my%2Fapp",
        permissions_url: null,
      }),
    ),
  ).toEqual({
    personal: "https://github.com/settings/apps",
    organization: "https://github.com/organizations/acme/settings/apps",
  });
});
