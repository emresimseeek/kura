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
  expect(screen.getAllByRole("button", { name: "Create API key" })).toHaveLength(1);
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

it("waits on both create buttons while an invalidated cached member list reloads for ?of=", async () => {
  let membersResponse: () => Promise<Member[]> = async () => [ownerMember];
  let resolveRefetch: (members: Member[]) => void = () => {};
  const pendingRefetch = new Promise<Member[]>((resolve) => {
    resolveRefetch = resolve;
  });
  const calls = mockApi(
    baseRoutes({
      "GET /me/invitations": [],
      "GET /workspaces/workspace-1/members": () => membersResponse(),
    }),
  );

  const { queryClient, router } = renderApp("/settings/api-keys");
  await waitFor(() => {
    expect(queryClient.getQueryData(keys.members("workspace-1"))).toEqual([ownerMember]);
  });
  expect(await screen.findAllByRole("button", { name: "Create API key" })).toHaveLength(2);

  await act(async () => {
    await router.navigate({ to: "/settings/profile" });
  });
  await screen.findByRole("heading", { name: "Profile" });

  const callsBefore = calls.filter(
    (call) => call.path === "/workspaces/workspace-1/members",
  ).length;
  membersResponse = () => pendingRefetch;
  await queryClient.invalidateQueries({
    queryKey: keys.members("workspace-1"),
    refetchType: "none",
  });

  await act(async () => {
    await router.navigate({ to: "/settings/api-keys", search: { of: "agent-1" } });
  });

  const banner = await screen.findByRole("banner");
  const createButton = within(banner).getByRole("button", { name: "Create API key" });
  await waitFor(() => {
    expect(
      calls.filter((call) => call.path === "/workspaces/workspace-1/members").length,
    ).toBeGreaterThan(callsBefore);
  });
  expect(createButton).toBeDisabled();
  expect(screen.getAllByRole("button", { name: "Create API key" })).toHaveLength(1);
  expect(screen.queryByRole("button", { name: /Create a key for/ })).not.toBeInTheDocument();
  expect(screen.queryByRole("dialog")).not.toBeInTheDocument();

  await act(async () => {
    resolveRefetch([ownerMember, agentMember]);
    await pendingRefetch;
  });

  await waitFor(() => expect(createButton).toBeEnabled());
  const emptyAction = await screen.findByRole("button", {
    name: "Create a key for Agent Alpha · Mira Stone",
  });
  await userEvent.click(emptyAction);

  const dialog = await screen.findByRole("dialog");
  expect(within(dialog).getByRole("combobox", { name: "For" })).toHaveTextContent("Agent Alpha");
});

it("shows an error with retry instead of falling back to You when ?of= members fail to load", async () => {
  let shouldFail = true;
  mockApi(
    baseRoutes({
      "GET /workspaces/workspace-1/members": () =>
        shouldFail ? problem(500, "internal", "boom") : [ownerMember, agentMember],
    }),
  );

  renderApp("/settings/api-keys?of=agent-1");
  const banner = await screen.findByRole("banner");
  const createButton = within(banner).getByRole("button", { name: "Create API key" });
  const alert = await screen.findByRole("alert");

  expect(createButton).toBeDisabled();
  expect(screen.getAllByRole("button", { name: "Create API key" })).toHaveLength(1);
  expect(screen.queryByRole("dialog")).not.toBeInTheDocument();

  shouldFail = false;
  await userEvent.click(within(alert).getByRole("button", { name: "Try again" }));

  await waitFor(() => expect(createButton).toBeEnabled());
  expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  await userEvent.click(createButton);

  const dialog = await screen.findByRole("dialog");
  expect(within(dialog).getByRole("combobox", { name: "For" })).toHaveTextContent("Agent Alpha");
});

it("enables Create API key without ?of= if loading workspace members fails", async () => {
  mockApi(
    baseRoutes({
      "GET /workspaces/workspace-1/members": problem(500, "internal", "boom"),
    }),
  );

  renderApp("/settings/api-keys");
  const banner = await screen.findByRole("banner");
  const createButton = within(banner).getByRole("button", { name: "Create API key" });

  await waitFor(() => expect(createButton).toBeEnabled());
  expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  await userEvent.click(createButton);

  const dialog = await screen.findByRole("dialog");
  expect(within(dialog).getByRole("textbox", { name: "Name" })).toBeInTheDocument();
  expect(within(dialog).queryByRole("combobox", { name: "For" })).not.toBeInTheDocument();
});

it("falls back to You when ?of= is not among owners after a successful load", async () => {
  mockApi(
    baseRoutes({
      "GET /workspaces/workspace-1/members": [ownerMember, agentMember],
    }),
  );

  renderApp("/settings/api-keys?of=missing-agent");
  const banner = await screen.findByRole("banner");
  const createButton = within(banner).getByRole("button", { name: "Create API key" });

  await waitFor(() => expect(createButton).toBeEnabled());
  await userEvent.click(createButton);

  const dialog = await screen.findByRole("dialog");
  expect(within(dialog).getByRole("combobox", { name: "For" })).toHaveTextContent("You");
});
