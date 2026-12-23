import { screen, waitFor } from "@testing-library/react";
import { expect, it } from "vitest";
import {
  instance,
  makeAccount,
  makeProject,
  makeProjectDetail,
  makeWorkspace,
} from "@/test/fixtures";
import { mockApi } from "@/test/mock-api";
import { renderApp } from "@/test/render";

it("opens no standard before it is known whether the project has a repository", async () => {
  let send = (_: unknown) => {};
  mockApi({
    "GET /instance": instance,
    "GET /me": makeAccount(),
    "GET /me/notifications": { unread: 0, items: [] },
    "GET /workspaces": [makeWorkspace()],
    "GET /workspaces/workspace-1/projects": [makeProject()],
    "GET /projects/project-1": makeProjectDetail(),
    "GET /projects/project-1/standards": [],
    "GET /projects/project-1/repos": () =>
      new Promise((resolve) => {
        send = resolve;
      }),
  });
  const { queryClient } = renderApp("/settings/w/acme/p/WEB/standards");
  const answered = (name: string) =>
    queryClient
      .getQueryCache()
      .getAll()
      .some(({ queryKey, state }) => queryKey.includes(name) && state.data !== undefined);
  await waitFor(() => expect(answered("standards")).toBe(true));
  await screen.findByRole("heading", { name: "Standards", level: 1 });
  const buttons = () => screen.queryAllByRole("button", { name: /^Give .* its own standard$/ });
  expect(buttons()).toHaveLength(0);

  send([{ id: "repo-1", name: "nova-works/shop" }]);
  await waitFor(() => expect(buttons()).not.toHaveLength(0));
});
