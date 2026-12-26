import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { SearchResult } from "@/api/types";
import { instance, makeAccount, makeProject, makeWorkspace } from "@/test/fixtures";
import { type ApiCall, mockApi } from "@/test/mock-api";
import { renderApp } from "@/test/render";

function makeHits(count: number): SearchResult[] {
  return Array.from({ length: count }, (_, index) => ({
    kind: "issue",
    id: `issue-${index + 1}`,
    key: `WEB-${index + 1}`,
    title: `Order item ${index + 1}`,
    project_id: "project-1",
  }));
}

function setup(responses: Record<string, { items: SearchResult[]; total: string }>) {
  mockApi({
    "GET /instance": instance,
    "GET /me": makeAccount({ locale: "en" }),
    "GET /me/notifications": { unread: 0, items: [] },
    "GET /workspaces": [makeWorkspace()],
    "GET /workspaces/workspace-1/projects": [makeProject()],
    "GET /workspaces/workspace-1/search": ({ query }: ApiCall) => {
      const answer = responses[query.q ?? ""] ?? { items: [], total: "0" };
      return Response.json(answer.items, {
        headers: { "X-Total-Count": answer.total },
      });
    },
  });
}

describe("search page", () => {
  it("announces 0, 1, exact, truncated and 1000+ totals without moving focus", async () => {
    const fifty = makeHits(50);
    setup({
      none: { items: [], total: "0" },
      one: { items: makeHits(1), total: "1" },
      two: { items: makeHits(2), total: "2" },
      many: { items: fifty, total: "120" },
      huge: { items: fifty, total: "1000+" },
    });

    const user = userEvent.setup();
    renderApp("/w/acme/search");
    const input = await screen.findByRole("searchbox", { name: "Search" });
    await waitFor(() => expect(input).toHaveFocus());

    await user.type(input, "none");
    await waitFor(() => {
      const status = screen.getByRole("status");
      expect(status).toHaveTextContent(/\b0\b/);
      expect(status).not.toHaveTextContent(/50/);
    });
    expect(input).toHaveFocus();

    await user.clear(input);
    await user.type(input, "one");
    await waitFor(() => {
      const status = screen.getByRole("status");
      expect(status).toHaveTextContent(/\b1\b/);
      expect(status).not.toHaveTextContent(/first/i);
    });
    expect(input).toHaveFocus();

    await user.clear(input);
    await user.type(input, "two");
    await waitFor(() => {
      const status = screen.getByRole("status");
      expect(status).toHaveTextContent(/\b2\b/);
      expect(status).not.toHaveTextContent(/first/i);
    });
    expect(input).toHaveFocus();

    await user.clear(input);
    await user.type(input, "many");
    await waitFor(() => {
      const status = screen.getByRole("status");
      expect(status).toHaveTextContent(/\b120\b/);
      expect(status).toHaveTextContent(/\b50\b/);
    });
    expect(input).toHaveFocus();

    await user.clear(input);
    await user.type(input, "huge");
    await waitFor(() => {
      const status = screen.getByRole("status");
      expect(status).toHaveTextContent(/1000\+/);
      expect(status).not.toHaveTextContent(/1,000/);
      expect(status).toHaveTextContent(/\b50\b/);
    });
    expect(input).toHaveFocus();
  });
});
