import { describe, expect, it } from "vitest";
import { countAssignees, isAssigneeSelected, toggleAssigneeFilter } from "./assignee-faces";

const card = (assignee_id: string | null) => ({ assignee_id });

describe("countAssignees", () => {
  it("counts cards per assignee, sorts by count then name, and puts unassigned last", () => {
    const names: Record<string, string> = {
      u1: "Zoe",
      u2: "Ada",
      u3: "Ben",
      u4: "Cam",
    };
    const result = countAssignees(
      [card(null), card("u1"), card("u3"), card("u2"), card("u3"), card("u1"), card(null)],
      undefined,
      undefined,
      { nameOf: (id) => names[id] ?? id },
    );
    expect(result.all).toEqual([
      { id: "u3", count: 2, selected: false },
      { id: "u1", count: 2, selected: false },
      { id: "u2", count: 1, selected: false },
      { id: "none", count: 2, selected: false },
    ]);
    expect(result.overflow).toEqual([]);
  });

  it("keeps positively chosen assignees with zero cards and resolves me to the signed-in user", () => {
    const result = countAssignees([card("u2"), card("u2")], ["me", "u3", "none"], "u1");
    expect(result.all).toEqual([
      { id: "u2", count: 2, selected: false },
      { id: "u1", count: 0, selected: true },
      { id: "u3", count: 0, selected: true },
      { id: "none", count: 0, selected: true },
    ]);
  });

  it("does not duplicate me when the signed-in user also has cards or is listed by ID", () => {
    const result = countAssignees([card("u1"), card("u1")], ["me", "u1"], "u1");
    expect(result.all).toEqual([{ id: "u1", count: 2, selected: true }]);
  });

  it("collapses overflow behind +N, promotes selected people, and never hides a lone person", () => {
    const items = [
      card("u1"),
      card("u1"),
      card("u1"),
      card("u2"),
      card("u2"),
      card("u3"),
      card("u4"),
      card("u5"),
      card("u6"),
      card("u7"),
      card("u8"),
    ];
    // 8 people with maxVisible 5 -> 5 visible, 3 in overflow.
    const base = countAssignees(items, undefined, undefined, { maxVisible: 5 });
    expect(base.visible.map((item) => item.id)).toEqual(["u1", "u2", "u3", "u4", "u5"]);
    expect(base.overflow.map((item) => item.id)).toEqual(["u6", "u7", "u8"]);

    // Selecting u7 keeps it visible inline without scrambling u1..u5.
    const oneChosen = countAssignees(items, ["u7"], undefined, { maxVisible: 5 });
    expect(oneChosen.visible.map((item) => item.id)).toEqual(["u1", "u2", "u3", "u4", "u5", "u7"]);
    expect(oneChosen.overflow.map((item) => item.id)).toEqual(["u6", "u8"]);

    // Selecting u6 too would leave only u8 behind +1, so u8 is shown inline instead.
    const twoChosen = countAssignees(items, ["u6", "u7"], undefined, { maxVisible: 5 });
    expect(twoChosen.visible.map((item) => item.id)).toEqual(twoChosen.all.map((item) => item.id));
    expect(twoChosen.overflow).toEqual([]);
  });

  it("does not mark or synthesize excluded assignees while negated", () => {
    const result = countAssignees([card("u2")], ["!u1", "me"], "u1");
    expect(result.all).toEqual([{ id: "u2", count: 1, selected: false }]);
    expect(isAssigneeSelected("u1", ["!u1"], "u1")).toBe(false);
    expect(isAssigneeSelected("u1", ["!me"], "u1")).toBe(false);
  });
});

describe("toggleAssigneeFilter", () => {
  it("adds, removes, and supports multi-select while keeping other filters", () => {
    const base = { q: "board", priority: ["high" as const] };
    const first = toggleAssigneeFilter(base, "u1", "me-id");
    expect(first).toEqual({ q: "board", priority: ["high"], assignee_id: ["u1"] });

    const second = toggleAssigneeFilter(first, "none", "me-id");
    expect(second).toEqual({ q: "board", priority: ["high"], assignee_id: ["u1", "none"] });

    const removed = toggleAssigneeFilter(second, "u1", "me-id");
    expect(removed).toEqual({ q: "board", priority: ["high"], assignee_id: ["none"] });

    const cleared = toggleAssigneeFilter(removed, "none", "me-id");
    expect(cleared).toEqual({ q: "board", priority: ["high"] });
  });

  it("removes me (and own ID duplicates) when toggling the signed-in user off", () => {
    expect(toggleAssigneeFilter({ assignee_id: ["me"], q: "x" }, "u1", "u1")).toEqual({ q: "x" });
    expect(toggleAssigneeFilter({ assignee_id: ["me", "u2"] }, "u1", "u1")).toEqual({
      assignee_id: ["u2"],
    });
    expect(toggleAssigneeFilter({ assignee_id: ["me", "u1"] }, "u1", "u1")).toEqual({});
    expect(toggleAssigneeFilter({ assignee_id: ["me"] }, "me")).toEqual({});
  });

  it("switches a negated assignee filter to a positive single selection while keeping other filters", () => {
    const negated = { assignee_id: ["!u1", "u2"], priority: ["urgent" as const] };
    expect(toggleAssigneeFilter(negated, "u3", "u9")).toEqual({
      assignee_id: ["u3"],
      priority: ["urgent"],
    });
    expect(toggleAssigneeFilter(negated, "u1", "u9")).toEqual({
      assignee_id: ["u1"],
      priority: ["urgent"],
    });
    expect(toggleAssigneeFilter({ assignee_id: ["!me"] }, "u1", "u1")).toEqual({
      assignee_id: ["u1"],
    });
  });
});
