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

it("offers the Kura logo and both settings links when owner type is not stored", async () => {
  await open([makeGitAccount()]);
  const download = await screen.findByRole("link", { name: "Download Kura logo (PNG)" });
  expect(download).toHaveAttribute("href", "/icon-512.png");
  expect(download).toHaveAttribute("download", "kura-logo.png");
  expect(screen.getByRole("link", { name: "Personal app settings" })).toHaveAttribute(
    "href",
    "https://github.com/settings/apps/kura-agent-acme",
  );
  expect(screen.getByRole("link", { name: "Organization app settings" })).toHaveAttribute(
    "href",
    "https://github.com/organizations/acme/settings/apps/kura-agent-acme",
  );
});

it("links directly to the personal or organization app settings when permissions_url reveals it", async () => {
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
  const personalRow = (await screen.findByText("ada")).closest("li");
  const orgRow = screen.getByText("nova-works").closest("li");
  if (!personalRow || !orgRow) throw new Error("expected account rows");
  expect(within(personalRow).getByRole("link", { name: "App settings on GitHub" })).toHaveAttribute(
    "href",
    "https://github.com/settings/apps/kura-ada",
  );
  expect(within(orgRow).getByRole("link", { name: "App settings on GitHub" })).toHaveAttribute(
    "href",
    "https://github.com/organizations/nova-works/settings/apps/kura-nova",
  );
});

it("shows the logo hint for pending and paused apps, and hides it for tokens and dead apps", async () => {
  await open([
    makeGitAccount({ id: "pending", name: "wait-app", state: "pending" }),
    makeGitAccount({ id: "paused", name: "paused-app", state: "paused" }),
    makeGitAccount({ id: "gone", name: "gone-app", state: "no_access" }),
    makeGitAccount({ id: "expired", name: "expired-app", state: "expired" }),
    makeGitAccount({ id: "tok", name: "token-acc", kind: "token", url: null, install_url: null }),
  ]);
  await screen.findByText("wait-app");
  expect(screen.getAllByRole("link", { name: "Download Kura logo (PNG)" })).toHaveLength(2);
  const user = userEvent.setup();
  await user.click(screen.getByRole("button", { name: "Connect GitHub" }));
  expect(
    await screen.findByText(
      "GitHub cannot set an app logo during setup. After connecting, download Kura's logo on this page and upload it in the app settings.",
    ),
  ).toBeVisible();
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
