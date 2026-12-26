import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { SearchResult } from "@/api/types";
import {
  instance,
  makeAccount,
  makeProject,
  makeProjectDetail,
  makeWorkspace,
} from "@/test/fixtures";
import { mockApi } from "@/test/mock-api";
import { renderApp } from "@/test/render";

const lamp: Partial<SearchResult> = {
  kind: "page",
  id: "page-1",
  title: "Desk lamp",
  project_id: "project-1",
};

describe("command palette", () => {
  /** Opens the menu. The results for "lamp" come when the test says so, other words find nothing. */
  async function openPalette(path = "/w/acme/inbox") {
    let answer = () => {};
    const queries: Record<string, string>[] = [];
    const found = new Promise((resolve) => {
      answer = () => resolve([lamp]);
    });
    mockApi({
      "GET /instance": instance,
      "GET /me": makeAccount(),
      "GET /me/notifications": { unread: 0, items: [] },
      "GET /workspaces": [makeWorkspace()],
      "GET /workspaces/workspace-1/projects": [makeProject()],
      "GET /projects/project-1": makeProjectDetail(),
      "GET /workspaces/workspace-1/issues": { items: [], total: 0 },
      "GET /workspaces/workspace-1/members": [],
      "GET /workspaces/workspace-1/labels": [],
      "GET /workspaces/workspace-1/filters": [],
      "GET /workspaces/workspace-1/search": ({ query }: { query: Record<string, string> }) => {
        queries.push(query);
        if (query.q === "lamp") return found;
        if (query.q === "1" || query.q === "#1") {
          return [
            {
              kind: "issue",
              id: "issue-1",
              key: "WEB-1",
              title: "Issue one",
              project_id: "project-1",
            },
          ];
        }
        return [];
      },
    });
    renderApp(path);
    await screen.findByRole("button", { name: /^Switch workspace/ });
    await userEvent.click(screen.getByRole("button", { name: "Search" }));
    const input = await screen.findByPlaceholderText("Search or jump to…");
    return {
      queries,
      type: (value: string) => fireEvent.change(input, { target: { value } }),
      press: (key: string) => fireEvent.keyDown(input, { key }),
      answer: () => act(async () => answer()),
    };
  }

  const selected = (name: string | RegExp) => screen.findByRole("option", { name, selected: true });

  it("selects the first result, however late it comes", async () => {
    const { type, answer } = await openPalette();
    type("qxzvw");
    await selected("See all results for “qxzvw”");
    await screen.findByText("No results");
    type("lamp");
    await selected("See all results for “lamp”");
    await answer();
    expect(await selected(/Desk lamp/)).toBeInTheDocument();
  });

  it("keeps what was chosen before the results came", async () => {
    const { type, press, answer } = await openPalette();
    type("lamp");
    await selected("See all results for “lamp”");
    press("ArrowDown");
    await selected("New issue “lamp”");
    await answer();
    await screen.findByRole("option", { name: /Desk lamp/ });
    expect(await selected("New issue “lamp”")).toBeInTheDocument();
  });

  it("searches for a single digit or #number and prefers the open project", async () => {
    const { queries, type } = await openPalette("/w/acme/p/WEB/board");
    type("z");
    await screen.findByText("No results");
    type("1");
    expect(await selected(/WEB-1/)).toBeInTheDocument();
    expect(screen.queryByRole("option", { name: "New issue “1”" })).not.toBeInTheDocument();
    expect(queries).toEqual([
      {
        q: "1",
        project_id: "project-1",
        prefer_project_id: "project-1",
      },
    ]);

    type("#1");
    await screen.findByRole("option", { name: /WEB-1/ });
    await waitFor(() => {
      expect(queries.at(-1)).toEqual({
        q: "#1",
        project_id: "project-1",
        prefer_project_id: "project-1",
      });
    });
  });
});
