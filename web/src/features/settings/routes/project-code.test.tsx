import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, it } from "vitest";
import type { ProjectRepo, ProjectRepoAddress } from "@/api/types";
import {
  instance,
  makeAccount,
  makeProject,
  makeProjectDetail,
  makeWorkspace,
} from "@/test/fixtures";
import { mockApi } from "@/test/mock-api";
import { renderApp } from "@/test/render";

const repo: ProjectRepo = {
  id: "repo-1",
  project_id: "project-1",
  repo_id: "1",
  connected_at: 1,
  name: "nova-works/rocket",
  url: "https://github.com/nova-works/rocket",
  private: false,
  default_branch: "main",
  branch: null,
  follows_releases: false,
  release_source: "releases",
  opened_status_id: null,
  merged_status_id: null,
  opened_status_gone: false,
  merged_status_gone: false,
  past: "off",
  past_done: 0,
  past_total: 0,
  follows_issues: true,
  issues_past: "done",
  issues_done: 1,
  issues_total: 1,
  state: "ok",
  account_state: "ok",
  account_kind: "app",
  missing_events: [],
  messages: true,
  last_message_at: 1,
  read_at: 1,
  failing_since: null,
  last_error: "",
  build_state: null,
  build_url: null,
  missing_permissions: [],
  permissions_url: null,
};

async function open(access: "read" | "write", values: Partial<ProjectRepo> = {}) {
  mockApi({
    "GET /instance": instance,
    "GET /me": makeAccount(),
    "GET /me/notifications": { unread: 0, items: [] },
    "GET /workspaces": [makeWorkspace({ role: "member" })],
    "GET /workspaces/workspace-1/projects": [makeProject({ access })],
    "GET /projects/project-1": makeProjectDetail({ access }),
    "GET /projects/project-1/repos": [{ ...repo, ...values }],
    "GET /projects/project-1/repo-addresses": [],
  });
  renderApp("/settings/w/acme/p/WEB/code");
  await screen.findByRole("heading", { name: "nova-works/rocket" });
  return screen.queryByRole("link", { name: "Issues from outside" });
}

it("leads everybody who decides about issues of strangers to them, also while nothing waits", async () => {
  expect(await open("write")).toHaveAttribute("href", "/w/acme/p/WEB/from-github");
});

it("does not lead there for people who only read", async () => {
  expect(await open("read")).not.toBeInTheDocument();
});

it("does not lead there for a private repository", async () => {
  expect(await open("write", { private: true })).not.toBeInTheDocument();
});

it("lets project managers manage repository addresses without a GitHub account", async () => {
  let addresses: ProjectRepoAddress[] = [];
  mockApi({
    "GET /instance": instance,
    "GET /me": makeAccount(),
    "GET /me/notifications": { unread: 0, items: [] },
    "GET /workspaces": [makeWorkspace({ role: "owner" })],
    "GET /workspaces/workspace-1/projects": [makeProject({ access: "manage" })],
    "GET /projects/project-1": makeProjectDetail({ access: "manage" }),
    "GET /workspaces/workspace-1/git-accounts": [],
    "GET /projects/project-1/repos": [],
    "GET /projects/project-1/repo-addresses": () => addresses,
    "POST /projects/project-1/repo-addresses": (call: { body: unknown }) => {
      const next: ProjectRepoAddress = {
        id: "addr-1",
        project_id: "project-1",
        address: String((call.body as { address?: string })?.address ?? "")
          .replace(/^https:\/\/[^/]+\//, "gitlab.example.com/")
          .replace(/\.git$/, "")
          .toLowerCase(),
        created_by: "user-1",
        created_at: 1,
      };
      addresses = [next];
      return next;
    },
    "DELETE /projects/project-1/repo-addresses/addr-1": () => {
      addresses = [];
      return undefined;
    },
  });

  renderApp("/settings/w/acme/p/WEB/code");
  await screen.findByText("Connect GitHub to the workspace first.");
  await screen.findByText("No repository addresses yet.");

  const user = userEvent.setup();
  await user.type(
    screen.getByLabelText("Repository address"),
    "https://gitlab.example.com/Team/App.git",
  );
  await user.click(screen.getByRole("button", { name: "Add" }));

  expect(await screen.findByText("gitlab.example.com/team/app")).toBeInTheDocument();
  await user.click(screen.getByRole("button", { name: "Remove gitlab.example.com/team/app" }));
  await waitFor(() => expect(screen.getByText("No repository addresses yet.")).toBeInTheDocument());
});

it("shows repository addresses read-only to non-managers", async () => {
  mockApi({
    "GET /instance": instance,
    "GET /me": makeAccount(),
    "GET /me/notifications": { unread: 0, items: [] },
    "GET /workspaces": [makeWorkspace({ role: "member" })],
    "GET /workspaces/workspace-1/projects": [makeProject({ access: "write" })],
    "GET /projects/project-1": makeProjectDetail({ access: "write" }),
    "GET /projects/project-1/repos": [],
    "GET /projects/project-1/repo-addresses": [
      {
        id: "addr-1",
        project_id: "project-1",
        address: "acme/cedar",
        created_by: "user-1",
        created_at: 1,
      },
    ],
  });

  renderApp("/settings/w/acme/p/WEB/code");
  expect(await screen.findByText("acme/cedar")).toBeInTheDocument();
  expect(screen.queryByLabelText("Repository address")).not.toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "Remove acme/cedar" })).not.toBeInTheDocument();
});
