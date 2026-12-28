import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterAll, beforeAll, describe, expect, it } from "vitest";
import type { Issue, Person } from "@/api/types";
import {
  instance,
  makeAccount,
  makeIssue,
  makeProject,
  makeProjectDetail,
  makeUser,
  makeWorkspace,
} from "@/test/fixtures";
import { type ApiCall, mockApi } from "@/test/mock-api";
import { renderApp } from "@/test/render";
import { filterText } from "../filter-values";

function person(overrides: Partial<Person> & { id: string; name: string }): Person {
  const user = makeUser(overrides);
  return {
    id: user.id,
    kind: user.kind,
    owner_name: user.owner_name,
    program: user.program,
    agent_type: user.agent_type,
    name: user.name,
    avatar_file_id: user.avatar_file_id,
  };
}

describe("BoardRoute assignee avatar filter", () => {
  const originalScrollTo = Element.prototype.scrollTo;
  beforeAll(() => {
    Element.prototype.scrollTo = () => {};
  });
  afterAll(() => {
    Element.prototype.scrollTo = originalScrollTo;
  });

  const boardQueryCalls = (calls: ApiCall[]) =>
    calls.filter(
      (call) =>
        call.method === "GET" &&
        call.path === "/workspaces/workspace-1/issues" &&
        call.query.category === "todo,in_progress,done",
    );

  function setupBoard() {
    const nora = person({ id: "u-nora", name: "Nora Reed" });
    const adaAgent = person({
      id: "a-ada",
      name: "Claude Code",
      kind: "agent",
      program: "claude code",
      owner_name: "Ada Stone",
    });
    const ahmetAgent = person({
      id: "a-ahmet",
      name: "Claude Code",
      kind: "agent",
      program: "claude code",
      owner_name: "Ahmet Kaya",
    });
    const backlogOnly = person({ id: "u-backlog", name: "Backlog Person" });

    const allIssues: Issue[] = [
      makeIssue({ id: "i-1", key: "WEB-1", status_id: "status-todo", assignee_id: nora.id }),
      makeIssue({
        id: "i-2",
        key: "WEB-2",
        status_id: "status-in-progress",
        assignee_id: adaAgent.id,
      }),
      makeIssue({
        id: "i-3",
        key: "WEB-3",
        status_id: "status-todo",
        assignee_id: ahmetAgent.id,
      }),
      makeIssue({
        id: "i-4",
        key: "WEB-4",
        status_id: "status-backlog",
        assignee_id: backlogOnly.id,
      }),
    ];

    const calls = mockApi({
      "GET /instance": instance,
      "GET /me": makeAccount({ id: nora.id, name: nora.name }),
      "GET /workspaces": [makeWorkspace()],
      "GET /workspaces/workspace-1/projects": [makeProject()],
      "GET /workspaces/workspace-1/people": [nora, adaAgent, ahmetAgent, backlogOnly],
      "GET /workspaces/workspace-1/members": [],
      "GET /workspaces/workspace-1/labels": [],
      "GET /projects/project-1": makeProjectDetail(),
      "GET /workspaces/workspace-1/issues": (call: ApiCall) => {
        const assigneeFilter = call.query.assignee_id;
        const items = assigneeFilter
          ? allIssues.filter((issue) => assigneeFilter.split(",").includes(issue.assignee_id ?? ""))
          : allIssues;
        return { items, next_cursor: null, total: items.length };
      },
    });
    return { calls, adaAgent };
  }

  it("registers one board query without a filter, keeps all faces while filtered, and toggles off", async () => {
    const { calls, adaAgent } = setupBoard();

    const { queryClient } = renderApp("/w/acme/p/WEB/board");

    const adaButton = await screen.findByRole("button", {
      name: "Claude Code · Ada Stone, 1 issue",
    });
    const ahmetButton = screen.getByRole("button", {
      name: "Claude Code · Ahmet Kaya, 1 issue",
    });
    const noraButton = screen.getByRole("button", { name: "Nora Reed, 1 issue" });

    // Colliding owners are distinguishable in the avatar row.
    expect(adaButton).toHaveTextContent("Ada");
    expect(ahmetButton).toHaveTextContent("Ahmet");
    // Backlog-only assignee is excluded from the board face row.
    expect(screen.queryByRole("button", { name: /Backlog Person/ })).toBeNull();

    // Unfiltered board keeps only one query key (testClient resets staleTime to 0, so the router
    // preload and mount can both fetch that same key).
    const activeBoardQueries = () =>
      queryClient
        .getQueryCache()
        .getAll()
        .filter((entry) => {
          const [kind, ws, params] = entry.queryKey;
          return (
            kind === "issues" &&
            ws === "workspace-1" &&
            typeof params === "object" &&
            params !== null &&
            "category" in params &&
            Array.isArray(params.category) &&
            params.category.join(",") === "todo,in_progress,done"
          );
        });
    expect(activeBoardQueries()).toHaveLength(1);
    expect(boardQueryCalls(calls).every((call) => call.query.assignee_id === undefined)).toBe(true);

    const user = userEvent.setup();
    await user.click(adaButton);

    await waitFor(() => {
      const boardCalls = boardQueryCalls(calls);
      expect(boardCalls.some((call) => call.query.assignee_id === adaAgent.id)).toBe(true);
      expect(boardCalls.some((call) => call.query.assignee_id === undefined)).toBe(true);
    });

    // Chosen face stays pressed, other faces remain visible, and the filter chip mirrors the choice.
    expect(adaButton).toHaveAttribute("aria-pressed", "true");
    expect(ahmetButton).toHaveAttribute("aria-pressed", "false");
    expect(noraButton).toHaveAttribute("aria-pressed", "false");
    expect(await screen.findByRole("button", { name: "Remove the filter Assignee" })).toBeVisible();

    // Clicking the chosen face again clears the assignee filter.
    await user.click(adaButton);
    await waitFor(() => {
      expect(adaButton).toHaveAttribute("aria-pressed", "false");
      expect(screen.queryByRole("button", { name: "Remove the filter Assignee" })).toBeNull();
    });
  });

  it("loads a second query without assignee_id when opening the board already filtered", async () => {
    const { calls, adaAgent } = setupBoard();
    const encoded = encodeURIComponent(filterText({ assignee_id: [adaAgent.id] }) ?? "");

    renderApp(`/w/acme/p/WEB/board?filters=${encoded}`);

    const adaButton = await screen.findByRole("button", {
      name: "Claude Code · Ada Stone, 1 issue",
    });
    const ahmetButton = await screen.findByRole("button", {
      name: "Claude Code · Ahmet Kaya, 1 issue",
    });
    const noraButton = screen.getByRole("button", { name: "Nora Reed, 1 issue" });

    expect(adaButton).toHaveAttribute("aria-pressed", "true");
    expect(ahmetButton).toHaveAttribute("aria-pressed", "false");
    expect(noraButton).toHaveAttribute("aria-pressed", "false");
    const boardCalls = boardQueryCalls(calls);
    expect(boardCalls.some((call) => call.query.assignee_id === adaAgent.id)).toBe(true);
    expect(boardCalls.some((call) => call.query.assignee_id === undefined)).toBe(true);
  });

  it("keeps the same AssigneeFaces buttons mounted when a second filter chip is added", async () => {
    const { adaAgent } = setupBoard();
    const encoded = encodeURIComponent(filterText({ assignee_id: [adaAgent.id] }) ?? "");

    renderApp(`/w/acme/p/WEB/board?filters=${encoded}`);

    const adaButton = await screen.findByRole("button", {
      name: "Claude Code · Ada Stone, 1 issue",
    });
    const user = userEvent.setup();
    await user.click(screen.getByRole("button", { name: "Filter" }));
    await user.click(await screen.findByRole("option", { name: "Priority" }));
    await user.click(await screen.findByRole("option", { name: "High" }));

    expect(await screen.findByRole("button", { name: "Remove the filter Priority" })).toBeVisible();
    expect(screen.getByRole("button", { name: "Claude Code · Ada Stone, 1 issue" })).toBe(
      adaButton,
    );
    expect(adaButton).toHaveAttribute("aria-pressed", "true");
  });
});
