import { makeIssue, makeProjectDetail } from "@/test/fixtures";
import { beganUndated, mergeIssueInput } from "./completion";

describe("mergeIssueInput", () => {
  it("keeps the change where nothing was filled in", () => {
    const change = { start_date: "2026-01-05", fields: { a: "1" } };
    const filled = { start_date: undefined, due_date: "2026-01-09", fields: { b: "2" } };
    expect(mergeIssueInput(change, filled)).toEqual({
      start_date: "2026-01-05",
      due_date: "2026-01-09",
      fields: { a: "1", b: "2" },
    });
  });

  it("sends a set of labels without single changes to it", () => {
    expect(mergeIssueInput({ add_label_ids: ["a"] }, { label_ids: ["b"] })).toEqual({
      label_ids: ["b"],
    });
  });
});

describe("beganUndated", () => {
  const asks = makeProjectDetail({ required_fields: { "type-task": ["start_date", "due_date"] } });
  const begun = makeIssue({ status_id: "status-in-progress" });

  it("is true for work that just began without a due date", () => {
    expect(beganUndated(asks, begun, "status-todo")).toBe(true);
  });

  it.each([
    ["it has a due date", asks, { ...begun, due_date: "2026-01-20" }, "status-todo"],
    ["it went on", asks, begun, "status-in-progress"],
    ["it is done", asks, { ...begun, status_id: "status-done" }, "status-todo"],
    ["the project wants no dates", makeProjectDetail(), begun, "status-todo"],
  ])("is false when %s", (_name, project, issue, was) => {
    expect(beganUndated(project, issue, was)).toBe(false);
  });

  it("leaves out subtasks", () => {
    const types = asks.types.map((type) => ({ ...type, level: "subtask" as const }));
    expect(beganUndated({ ...asks, types }, begun, "status-todo")).toBe(false);
  });
});
