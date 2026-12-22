import { act, fireEvent, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { SearchResult } from "@/api/types";
import { instance, makeAccount, makeProject, makeWorkspace } from "@/test/fixtures";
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
  async function openPalette() {
    let answer = () => {};
    const found = new Promise((resolve) => {
      answer = () => resolve([lamp]);
    });
    mockApi({
      "GET /instance": instance,
      "GET /me": makeAccount(),
      "GET /me/notifications": { unread: 0, items: [] },
      "GET /workspaces": [makeWorkspace()],
      "GET /workspaces/workspace-1/projects": [makeProject()],
      "GET /workspaces/workspace-1/search": ({ query }: { query: Record<string, string> }) =>
        query.q === "lamp" ? found : [],
    });
    renderApp("/w/acme/inbox");
    await screen.findByRole("button", { name: /^Switch workspace/ });
    await userEvent.click(screen.getByRole("button", { name: "Search" }));
    const input = await screen.findByPlaceholderText("Search or jump to…");
    return {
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
});
