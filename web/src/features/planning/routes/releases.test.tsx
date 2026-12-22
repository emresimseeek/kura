import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { CodeChange, ProjectRepo, Release, ReleaseCode } from "@/api/types";
import {
  instance,
  makeAccount,
  makeIssue,
  makeProject,
  makeProjectDetail,
  makeWorkspace,
} from "@/test/fixtures";
import { mockApi, problem } from "@/test/mock-api";
import { renderApp } from "@/test/render";

function makeRelease(values: Partial<Release> = {}): Release {
  return {
    id: "release-3",
    project_id: "project-1",
    name: "v1.3.0",
    notes: "",
    state: "planned",
    release_date: null,
    released_at: null,
    issue_count: 1,
    done_count: 0,
    notes_from: "own",
    change_count: 0,
    git: null,
    ...values,
  };
}

const open = makeIssue({ key: "WEB-1", title: "Remember the filter" });
const others = ["WEB-4", "WEB-6", "WEB-7"].map((key) => ({
  id: key,
  project_id: "project-1",
  key,
  title: `Title of ${key}`,
  status_id: "status-todo",
  resolved_at: null,
  release_ids: [],
  found_in: "title" as const,
  moves: true,
  refused: null,
  later: null,
}));

function makeChange(values: Partial<CodeChange>): CodeChange {
  return {
    id: "change-9",
    repo: "nova-works/shop",
    number: 9,
    sha: "0123456789",
    title: "Export knows the time zone",
    url: "https://github.example/pull/9",
    author: "ada",
    bot: false,
    state: "merged",
    build_state: null,
    build_url: null,
    merged_at: 1,
    issues: [],
    hidden_issues: 0,
    ...values,
  } as CodeChange;
}

const code: ReleaseCode = {
  release_id: "release-3",
  state: "listed",
  since: "v1.2.0",
  until: "main",
  compare_url: null,
  build_state: null,
  build_url: null,
  changes: [makeChange({})],
  related: [],
  no_code: [],
  comes_with: [],
};

const releases = [
  makeRelease(),
  makeRelease({ id: "release-2", name: "v1.2.0", state: "released", released_at: 1 }),
];

/** Answers for a project whose next release has one issue. */
const routes = (values: Record<string, unknown> = {}) => ({
  "GET /instance": instance,
  "GET /me": makeAccount(),
  "GET /me/notifications": { unread: 0, items: [] },
  "GET /workspaces": [makeWorkspace()],
  "GET /workspaces/workspace-1/projects": [makeProject()],
  "GET /projects/project-1": makeProjectDetail(),
  "GET /projects/project-1/releases": releases,
  "GET /projects/project-1/repos": [{ id: "repo-1", follows_releases: true } as ProjectRepo],
  "GET /workspaces/workspace-1/issues": ({ query }: { query: Record<string, string> }) => {
    const items = query.release_id === "release-3" ? [open] : [];
    return { items, total: items.length };
  },
  "GET /releases/release-3/code": code,
  ...values,
});

const failure = problem(429, "rate_limited", "Too many requests");
const path = "/w/acme/p/WEB/releases";
const issue = () => screen.findByRole("link", { name: "Remember the filter" });

describe("releases without an answer about the code", () => {
  it("stand there with the error, and keep all of it while it is asked again", async () => {
    let answer: () => unknown = () => failure;
    const calls = mockApi(routes({ "GET /releases/release-3/code": () => answer() }));
    renderApp(path);
    await issue();
    const again = await screen.findByRole("button", { name: "Try again" });
    const asked = () => calls.filter((call) => call.path.endsWith("/code")).length;
    expect(asked()).toBe(1);

    let send = (_: unknown) => {};
    answer = () =>
      new Promise((resolve) => {
        send = resolve;
      });
    again.focus();
    await userEvent.keyboard("{Enter}");
    await waitFor(() => expect(again).toHaveAttribute("aria-disabled", "true"));
    expect(again).toHaveFocus();
    expect(await issue()).toBeInTheDocument();
    expect(asked()).toBe(2);

    send(code);
    await screen.findByRole("button", { name: /^In the code, without an issue/ });
    expect(again).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: /^Open ?1$/ })).toHaveFocus();
  });

  it("are as without a repository when the repositories cannot be read", async () => {
    mockApi(routes({ "GET /projects/project-1/repos": failure }));
    renderApp(path);
    expect(await issue()).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "v1.2.0" })).toBeInTheDocument();
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("keep their issues when the repositories are read at the second try", async () => {
    let failed = false;
    let send = (_: unknown) => {};
    mockApi(
      routes({
        "GET /projects/project-1/repos": () => {
          if (failed) return [{ id: "repo-1", follows_releases: true }];
          failed = true;
          return failure;
        },
        "GET /releases/release-3/code": () =>
          new Promise((resolve) => {
            send = resolve;
          }),
      }),
    );
    const { queryClient } = renderApp(path);
    const row = await issue();
    await waitFor(() =>
      expect(
        queryClient.isFetching({ predicate: ({ queryKey }) => queryKey.includes("code") }),
      ).toBe(1),
    );
    expect(row).toBeInTheDocument();
    send(code);
    await screen.findByRole("button", { name: /^In the code, without an issue/ });
    expect(row).toBeInTheDocument();
  });
});

it("says of code that is out that it came out, and of code to come that it comes", async () => {
  const comes_with = [{ issue_id: open.id, release: { id: "release-2", name: "v1.2.0" } }];
  mockApi(routes({ "GET /releases/release-3/code": { ...code, comes_with } }));
  const { unmount } = renderApp(path);
  expect(await screen.findByText("Came out with v1.2.0")).toBeInTheDocument();
  unmount();

  mockApi(
    routes({
      "GET /projects/project-1/releases": releases.map((release) => ({
        ...release,
        state: "planned",
        release_date: release.id === "release-3" ? "2026-01-01" : "2026-01-02",
      })),
      "GET /releases/release-3/code": { ...code, comes_with },
    }),
  );
  renderApp(path);
  expect(await screen.findByText("Comes with v1.2.0")).toBeInTheDocument();
});

it("says how many issues of a change its row leaves out", async () => {
  const since = { ...code, release_id: null, changes: [makeChange({ issues: others })] };
  mockApi(
    routes({
      "GET /projects/project-1/releases": releases.slice(1),
      "GET /projects/project-1/code": since,
    }),
  );
  renderApp(path);
  const list = await screen.findByRole("list", { name: "Since v1.2.0" });
  const [row] = within(list).getAllByRole("listitem");
  expect(row).toHaveTextContent(/WEB-4WEB-6\+1$/);
});
