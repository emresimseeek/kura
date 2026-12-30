import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, it, vi } from "vitest";
import type { Member } from "@/api/types";
import { makeUser } from "@/test/fixtures";
import { mockApi } from "@/test/mock-api";
import { renderWithClient } from "@/test/render";
import { MultiUserPicker, UserPicker } from "./user-picker";

const members: Member[] = [
  {
    user: {
      ...makeUser({ id: "u1", name: "Nora Reed", kind: "human" }),
      paused_at: null,
      programs: [],
      suggested_name: null,
    },
    role: "owner",
    limited: false,
    project_ids: [],
    joined_at: 1,
  },
  {
    user: {
      ...makeUser({
        id: "a1",
        name: "Claude Code",
        kind: "agent",
        owner_id: "u1",
        owner_name: "Nora Reed",
        email: null,
      }),
      paused_at: null,
      programs: ["claude code"],
      suggested_name: null,
    },
    role: "member",
    limited: false,
    project_ids: [],
    joined_at: 1,
  },
  {
    user: {
      ...makeUser({
        id: "a2",
        name: "Claude Code",
        kind: "agent",
        owner_id: "u2",
        owner_name: "Ada Stone",
        email: null,
      }),
      paused_at: null,
      programs: ["claude code"],
      suggested_name: null,
    },
    role: "member",
    limited: false,
    project_ids: [],
    joined_at: 1,
  },
];

it("shows and searches both agents by owner name and displays the owner on the trigger", async () => {
  mockApi({
    "GET /workspaces/ws/members": members,
    "GET /workspaces/ws/people": members.map(({ user }) => ({
      id: user.id,
      kind: user.kind,
      name: user.name,
      owner_name: user.owner_name,
      avatar_file_id: user.avatar_file_id,
      program: user.program,
    })),
  });
  const onChange = vi.fn();
  renderWithClient(<UserPicker workspaceId="ws" value="a1" onChange={onChange} label="Assignee" />);
  const trigger = await screen.findByRole("button", {
    name: "Assignee: Claude Code · Nora Reed",
  });
  expect(trigger).toHaveTextContent("Claude Code · Nora Reed");

  const actor = userEvent.setup();
  await actor.click(trigger);
  const dialog = await screen.findByRole("dialog", { name: "Assignee" });
  const options = await screen.findAllByRole("option");
  const texts = options.map((el) => el.textContent ?? "");
  expect(texts.some((text) => text.includes("Claude Code · Nora Reed"))).toBe(true);
  expect(texts.some((text) => text.includes("Claude Code · Ada Stone"))).toBe(true);
  expect(dialog.querySelector('[title="Claude Code · Nora Reed"]')).not.toBeNull();
  expect(dialog.querySelector('[title="Claude Code · Ada Stone"]')).not.toBeNull();

  await actor.type(screen.getByRole("combobox"), "Ada");
  const filtered = screen.getAllByRole("option").map((el) => el.textContent ?? "");
  expect(filtered.some((text) => text.includes("Claude Code · Ada Stone"))).toBe(true);
  expect(filtered.some((text) => text.includes("Claude Code · Nora Reed"))).toBe(false);
  expect(dialog).toBeVisible();
});

it("groups People, Agents, and Connected programs in order with own ones first", async () => {
  const mixed: Member[] = [
    ...members,
    {
      user: {
        ...makeUser({
          id: "r-ada",
          name: "Ada Runner",
          kind: "agent",
          agent_type: "runner",
          owner_id: "u2",
          owner_name: "Ada Stone",
          email: null,
        }),
        paused_at: null,
        programs: [],
        suggested_name: null,
      },
      role: "member",
      limited: false,
      project_ids: [],
      joined_at: 1,
    },
    {
      user: {
        ...makeUser({
          id: "r-nora",
          name: "Nora Runner",
          kind: "agent",
          agent_type: "runner",
          owner_id: "u1",
          owner_name: "Nora Reed",
          email: null,
        }),
        paused_at: null,
        programs: [],
        suggested_name: null,
      },
      role: "member",
      limited: false,
      project_ids: [],
      joined_at: 1,
    },
  ];
  mockApi({
    "GET /workspaces/ws/members": mixed,
    "GET /workspaces/ws/people": mixed.map(({ user }) => ({
      id: user.id,
      kind: user.kind,
      name: user.name,
      owner_name: user.owner_name,
      avatar_file_id: user.avatar_file_id,
      program: user.program,
      agent_type: user.agent_type,
    })),
  });
  const rendered = renderWithClient(
    <UserPicker workspaceId="ws" value={null} onChange={vi.fn()} label="Assignee" />,
  );
  rendered.queryClient.setQueryData(["account"], makeUser({ id: "u1", name: "Nora Reed" }));
  await userEvent.click(await screen.findByRole("button", { name: /Assignee:/ }));
  const dialog = await screen.findByRole("dialog", { name: "Assignee" });
  const text = dialog.textContent ?? "";
  expect(text.indexOf("People")).toBeLessThan(text.indexOf("Agents"));
  expect(text.indexOf("Agents")).toBeLessThan(text.indexOf("Connected programs"));
  expect(text.indexOf("Nora Runner")).toBeLessThan(text.indexOf("Ada Runner"));
  expect(text.indexOf("Claude Code · Nora Reed")).toBeLessThan(
    text.indexOf("Claude Code · Ada Stone"),
  );
});

it("supports extra special options in UserPicker and multi-selection with disabled filtering in MultiUserPicker", async () => {
  const withDisabled: Member[] = [
    ...members,
    {
      user: {
        ...makeUser({ id: "u-disabled", name: "Former Member", disabled_at: 123 }),
        paused_at: null,
        programs: [],
        suggested_name: null,
      },
      role: "member",
      limited: false,
      project_ids: [],
      joined_at: 1,
    },
  ];
  mockApi({
    "GET /workspaces/ws/members": withDisabled,
    "GET /workspaces/ws/people": withDisabled.map(({ user }) => ({
      id: user.id,
      kind: user.kind,
      name: user.name,
      owner_name: user.owner_name,
      avatar_file_id: user.avatar_file_id,
      program: user.program,
      agent_type: user.agent_type,
    })),
  });
  const onChange = vi.fn();
  const onSelectExtra = vi.fn();
  const onMultiChange = vi.fn();

  renderWithClient(
    <>
      <UserPicker
        workspaceId="ws"
        value={null}
        noneLabel="No change"
        extraOptions={[{ value: "none", label: "Unassigned" }]}
        extraValue="none"
        onSelectExtra={onSelectExtra}
        onChange={onChange}
        filter={(user) => user.kind !== "agent"}
        label="Set assignee"
      />
      <MultiUserPicker
        workspaceId="ws"
        values={["none"]}
        noneValue="none"
        noneLabel="Empty"
        emptyLabel="Any"
        onChange={onMultiChange}
        label="From assignee"
      />
    </>,
  );

  const single = await screen.findByRole("button", { name: "Set assignee: Unassigned" });
  await userEvent.click(single);
  expect(await screen.findByRole("option", { name: "No change" })).toBeInTheDocument();
  expect(screen.getByRole("option", { name: "Unassigned" })).toBeInTheDocument();
  expect(screen.queryByRole("option", { name: /Former Member/ })).not.toBeInTheDocument();
  expect(screen.queryByRole("option", { name: /Claude Code/ })).not.toBeInTheDocument();
  await userEvent.click(screen.getByRole("option", { name: "No change" }));
  expect(onChange).toHaveBeenCalledWith(null);

  await userEvent.click(screen.getByRole("button", { name: "From assignee: Empty" }));
  expect(screen.queryByRole("option", { name: /Former Member/ })).not.toBeInTheDocument();
  await userEvent.click(await screen.findByRole("option", { name: "Nora Reed" }));
  expect(onMultiChange).toHaveBeenCalledWith(["none", "u1"]);
});
