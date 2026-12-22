import { mergeIssueInput } from "./completion";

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
