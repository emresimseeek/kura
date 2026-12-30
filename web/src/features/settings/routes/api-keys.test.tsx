import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, it } from "vitest";
import { keys } from "@/api/keys";
import type { Member } from "@/api/types";
import { instance, makeAccount, makeUser, makeWorkspace } from "@/test/fixtures";
import { mockApi, problem } from "@/test/mock-api";
import { renderApp } from "@/test/render";

const ownerMember: Member = {
  user: {
    ...makeUser({ id: "user-1", name: "Mira Stone" }),
    paused_at: null,
    programs: [],
    suggested_name: null,
  },
  role: "owner",
  limited: false,
  project_ids: [],
  joined_at: 1,
};

const agentMember: Member = {
  user: {
    ...makeUser({
      id: "agent-1",
      kind: "agent",
      owner_id: "user-1",
      owner_name: "Mira Stone",
      name: "Agent Alpha",
      email: "",
    }),
    paused_at: null,
    programs: [],
    suggested_name: null,
  },
  role: "member",
  limited: false,
  project_ids: [],
  joined_at: 2,
};

function baseRoutes(overrides: Record<string, unknown> = {}) {
  return {
    "GET /instance": instance,
    "GET /me": makeAccount({ id: "user-1", name: "Mira Stone" }),
    "GET /me/notifications": { unread: 0, items: [] },
    "GET /me/api-keys": [],
    "GET /workspaces": [makeWorkspace({ id: "workspace-1", slug: "acme", name: "Acme" })],
    "GET /workspaces/workspace-1/projects": [],
    ...overrides,
  };
}

it("keeps Create API key disabled until agents load, then selects the ?of= agent", async () => {
  let resolveMembers: (members: Member[]) => void = () => {};
  const pendingMembers = new Promise<Member[]>((resolve) => {
    resolveMembers = resolve;
  });
  const calls = mockApi(
    baseRoutes({
      "GET /workspaces/workspace-1/members": () => pendingMembers,
    }),
  );

  const { queryClient } = renderApp("/settings/api-keys?of=agent-1");
  const banner = await screen.findByRole("banner");
  const createButton = within(banner).getByRole("button", { name: "Create API key" });

  await waitFor(() => {
    expect(queryClient.getQueryData(keys.apiKeys)).toEqual([]);
    expect(queryClient.getQueryData(keys.workspaces)).toBeDefined();
    expect(calls.some((call) => call.path === "/workspaces/workspace-1/members")).toBe(true);
  });
  expect(createButton).toBeDisabled();
  expect(screen.queryByRole("dialog")).not.toBeInTheDocument();

  await act(async () => {
    resolveMembers([ownerMember, agentMember]);
    await pendingMembers;
  });

  await waitFor(() => expect(createButton).toBeEnabled());
  await userEvent.click(createButton);

  const dialog = await screen.findByRole("dialog");
  expect(within(dialog).getByRole("combobox", { name: "For" })).toHaveTextContent("Agent Alpha");
});

it("enables Create API key if loading workspace members fails", async () => {
  mockApi(
    baseRoutes({
      "GET /workspaces/workspace-1/members": problem(500, "internal", "boom"),
    }),
  );

  renderApp("/settings/api-keys?of=agent-1");
  const banner = await screen.findByRole("banner");
  const createButton = within(banner).getByRole("button", { name: "Create API key" });

  await waitFor(() => expect(createButton).toBeEnabled());
  await userEvent.click(createButton);

  const dialog = await screen.findByRole("dialog");
  expect(within(dialog).getByRole("textbox", { name: "Name" })).toBeInTheDocument();
  expect(within(dialog).queryByRole("combobox", { name: "For" })).not.toBeInTheDocument();
});
