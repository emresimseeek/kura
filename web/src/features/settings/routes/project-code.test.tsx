import { screen } from "@testing-library/react";
import { expect, it } from "vitest";
import type { ProjectRepo } from "@/api/types";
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
