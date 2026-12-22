import { screen } from "@testing-library/react";
import {
  instance,
  makeAccount,
  makeProject,
  makeProjectDetail,
  makeWorkspace,
} from "@/test/fixtures";
import { mockApi } from "@/test/mock-api";
import { renderApp } from "@/test/render";

it("shows what stands below the sentence about the repository only together with it", async () => {
  let send = (_: unknown) => {};
  mockApi({
    "GET /instance": instance,
    "GET /me": makeAccount(),
    "GET /me/notifications": { unread: 0, items: [] },
    "GET /workspaces": [makeWorkspace()],
    "GET /workspaces/workspace-1/projects": [makeProject()],
    "GET /projects/project-1": makeProjectDetail(),
    "GET /projects/project-1/releases": [],
    "GET /projects/project-1/repos": () =>
      new Promise((resolve) => {
        send = resolve;
      }),
  });
  const { queryClient } = renderApp("/settings/w/acme/p/WEB/releases");
  await vi.waitFor(() =>
    expect(
      queryClient.isFetching({ predicate: ({ queryKey }) => queryKey.includes("repos") }),
    ).toBe(1),
  );
  expect(screen.getByText("Finished issues join the next release by themselves")).toBeVisible();
  expect(screen.queryByText("Release from GitHub Actions")).not.toBeInTheDocument();

  send([{ id: "repo-1", name: "nova-works/shop", follows_releases: true }]);
  expect(await screen.findByText("Release from GitHub Actions")).toBeInTheDocument();
  expect(screen.getByText(/come from nova-works\/shop at GitHub/)).toBeInTheDocument();
});
