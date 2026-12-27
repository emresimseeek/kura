import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import { describe, expect, it } from "vitest";
import type { Person } from "@/api/types";
import { makeIssue, makeProjectDetail, makeUser } from "@/test/fixtures";
import { mockApi } from "@/test/mock-api";
import { renderWithClient } from "@/test/render";
import { AssigneeFaces } from "./assignee-faces";
import type { IssueFilters } from "./filters";
import type { Lookup } from "./lookup";
import { OwnerName } from "./marks";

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

function makePeople(): Person[] {
  return [
    person({ id: "u-nora", name: "Nora Reed" }),
    person({ id: "u-ben", name: "Ben Cole" }),
    person({ id: "u-cam", name: "Cam Park" }),
    person({ id: "u-dan", name: "Dan Hall" }),
    person({ id: "u-eli", name: "Eli Diaz" }),
    person({
      id: "a-ada",
      name: "Claude Code",
      kind: "agent",
      program: "claude code",
      owner_name: "Ada Stone",
    }),
    person({
      id: "a-ahmet",
      name: "Claude Code",
      kind: "agent",
      program: "claude code",
      owner_name: "Ahmet Kaya",
    }),
    person({
      id: "a-zoe",
      name: "Claude Code",
      kind: "agent",
      program: "claude code",
      owner_name: "Zoe Lane",
    }),
  ];
}

function Harness({
  items,
  initial = {},
  onChangeSpy,
}: {
  items: { assignee_id: string | null }[];
  initial?: IssueFilters;
  onChangeSpy?: (next: IssueFilters) => void;
}) {
  const [filters, setFilters] = useState<IssueFilters>(initial);
  return (
    <AssigneeFaces
      workspaceId="workspace-1"
      items={items}
      filters={filters}
      onChange={(next) => {
        onChangeSpy?.(next);
        setFilters(next);
      }}
    />
  );
}

describe("AssigneeFaces", () => {
  it("toggles assignee_id on click, updates aria-pressed, and distinguishes colliding agent owners", async () => {
    mockApi({
      "GET /workspaces/workspace-1/people": makePeople(),
    });
    const changes: IssueFilters[] = [];
    const items = [
      makeIssue({ id: "i1", assignee_id: "a-ada" }),
      makeIssue({ id: "i2", assignee_id: "a-ada" }),
      makeIssue({ id: "i3", assignee_id: "a-ahmet" }),
      makeIssue({ id: "i4", assignee_id: "a-zoe" }),
    ];

    renderWithClient(<Harness items={items} onChangeSpy={(next) => changes.push(next)} />);

    const adaButton = await screen.findByRole("button", {
      name: "Claude Code · Ada Stone, 2 issues",
    });
    const ahmetButton = screen.getByRole("button", {
      name: "Claude Code · Ahmet Kaya, 1 issue",
    });
    const zoeButton = screen.getByRole("button", {
      name: "Claude Code · Zoe Lane, 1 issue",
    });

    expect(adaButton).toHaveAttribute("aria-pressed", "false");
    expect(adaButton).toHaveTextContent("Ada");
    expect(ahmetButton).toHaveAttribute("aria-pressed", "false");
    expect(ahmetButton).toHaveTextContent("Ahmet");
    // Zoe has a distinct initial ("Z"), so her face button does not repeat her owner name.
    expect(zoeButton).not.toHaveTextContent("Zoe");

    const user = userEvent.setup();
    await user.click(adaButton);
    expect(changes.at(-1)).toEqual({ assignee_id: ["a-ada"] });
    expect(adaButton).toHaveAttribute("aria-pressed", "true");
    expect(adaButton.querySelector('[data-slot="selected-badge"]')).not.toBeNull();
    expect(ahmetButton).toHaveAttribute("aria-pressed", "false");

    await user.click(adaButton);
    expect(changes.at(-1)).toEqual({});
    expect(adaButton).toHaveAttribute("aria-pressed", "false");
    expect(adaButton.querySelector('[data-slot="selected-badge"]')).toBeNull();
  });

  it("opens the +N popover with all assignees and selects from it", async () => {
    mockApi({
      "GET /workspaces/workspace-1/people": makePeople(),
    });
    const changes: IssueFilters[] = [];
    const items = [
      makeIssue({ id: "i1", assignee_id: "u-nora" }),
      makeIssue({ id: "i2", assignee_id: "u-nora" }),
      makeIssue({ id: "i3", assignee_id: "u-ben" }),
      makeIssue({ id: "i4", assignee_id: "u-ben" }),
      makeIssue({ id: "i5", assignee_id: "u-cam" }),
      makeIssue({ id: "i6", assignee_id: "u-cam" }),
      makeIssue({ id: "i7", assignee_id: "u-dan" }),
      makeIssue({ id: "i8", assignee_id: "u-dan" }),
      makeIssue({ id: "i9", assignee_id: "u-eli" }),
      makeIssue({ id: "i10", assignee_id: "u-eli" }),
      makeIssue({ id: "i11", assignee_id: "a-ada" }),
      makeIssue({ id: "i12", assignee_id: "a-ahmet" }),
      makeIssue({ id: "i13", assignee_id: "a-zoe" }),
    ];

    renderWithClient(<Harness items={items} onChangeSpy={(next) => changes.push(next)} />);

    const more = await screen.findByRole("button", { name: "Show 3 more assignees" });
    expect(more).toHaveTextContent("+3");

    const user = userEvent.setup();
    await user.click(more);

    const dialog = await screen.findByRole("dialog", { name: "Filter by assignee" });
    const search = within(dialog).getByRole("combobox");
    await user.type(search, "Ahmet");

    // PersonName renders separate spans for the agent name, separator, and owner without spaces.
    const option = within(dialog).getByRole("option", { name: /Claude Code.*Ahmet Kaya/ });
    await user.click(option);

    expect(changes.at(-1)).toEqual({ assignee_id: ["a-ahmet"] });
    const promoted = screen.getByRole("button", { name: "Claude Code · Ahmet Kaya, 1 issue" });
    expect(promoted).toHaveAttribute("aria-pressed", "true");
  });
});

describe("OwnerName", () => {
  it("shows the short owner name only when lookalike agents share a badge letter", () => {
    const project = makeProjectDetail();
    const lookup = {
      workspaceId: "workspace-1",
      today: "2026-12-27",
      project: () => project,
      status: () => project.statuses[1],
      type: () => project.types[0],
      labels: () => [],
      user: () => undefined,
      owner: (id: string | null) => {
        if (id === "a-ada") return { short: "Ada", twin: true, sameBadge: true };
        if (id === "a-ahmet") return { short: "Ahmet", twin: true, sameBadge: true };
        if (id === "a-zoe") return { short: "Zoe", twin: true, sameBadge: false };
        return undefined;
      },
      sprint: () => undefined,
      parent: () => undefined,
      canWrite: () => false,
      isOverdue: () => false,
    } as unknown as Lookup;

    const { rerender, container } = renderWithClient(<OwnerName id="a-ada" lookup={lookup} />);
    expect(container).toHaveTextContent("Ada");

    rerender(<OwnerName id="a-ahmet" lookup={lookup} />);
    expect(container).toHaveTextContent("Ahmet");

    rerender(<OwnerName id="a-zoe" lookup={lookup} />);
    expect(container).toBeEmptyDOMElement();
  });
});
