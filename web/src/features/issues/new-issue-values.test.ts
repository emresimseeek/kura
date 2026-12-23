import type { IssueType } from "@/api/types";
import { makeIssueTemplate, makeProjectDetail } from "@/test/fixtures";
import { filledBy, firstTemplate, refill } from "./new-issue-values";

const type = (id: string, level: IssueType["level"]) =>
  ({ ...makeProjectDetail().types[0], id, name: id, level }) as IssueType;
const project = makeProjectDetail({
  types: [type("epic", "epic"), type("task", "standard"), type("bug", "standard")],
});
const bug = makeIssueTemplate({
  type_id: "bug",
  priority: "high",
  assignee_id: "u1",
  label_ids: ["l1"],
  estimate: 2.5,
  fields: { f1: "Web", f2: 3 },
});

describe("refill", () => {
  const before = filledBy({}, project);

  it("gives what the template holds, and takes it back without one", () => {
    const filled = refill(before, before, filledBy({}, project, bug));
    expect(filled).toEqual({
      type_id: "bug",
      priority: "high",
      assignee_id: "u1",
      label_ids: ["l1"],
      estimate: "2.5",
      fields: { f1: "Web", f2: 3 },
    });
    expect(refill(filled, filled, before)).toEqual(before);
  });

  it("keeps what somebody changed, also when it was emptied", () => {
    const filled = filledBy({}, project, bug);
    const now = { ...filled, priority: "low" as const, estimate: "", fields: { f1: null, f2: 3 } };
    const other = makeIssueTemplate({ id: "t2", type_id: "task", estimate: 8, label_ids: ["l2"] });
    expect(refill(now, filled, filledBy({}, project, other))).toEqual({
      type_id: "task",
      priority: "low",
      assignee_id: undefined,
      label_ids: ["l2"],
      estimate: "",
      fields: { f1: null },
    });
  });

  it("lets what the form was opened with win", () => {
    const options = { typeId: "task", assigneeId: "u2", priority: "low" as const };
    expect(filledBy(options, project, bug)).toMatchObject({
      type_id: "task",
      assignee_id: "u2",
      priority: "low",
      label_ids: ["l1"],
    });
  });

  it("falls back to the usual type when that of the template is gone", () => {
    expect(filledBy({}, project, { ...bug, type_id: "" }).type_id).toBe("task");
  });
});

describe("firstTemplate", () => {
  const usual = { ...bug, id: "usual", is_default: true };
  const all = [bug, usual];

  it("is the default, or the one that was asked for", () => {
    expect(firstTemplate({}, project, all)).toBe(usual);
    expect(firstTemplate({ templateId: bug.id }, project, all)).toBe(bug);
    expect(firstTemplate({ templateId: "gone" }, project, all)).toBeUndefined();
    expect(firstTemplate({}, project, [bug])).toBeUndefined();
  });

  it("stays away where its type does not fit", () => {
    expect(firstTemplate({ typeId: "task" }, project, all)).toBeUndefined();
    expect(firstTemplate({ typeId: "bug" }, project, all)).toBe(usual);
    const epic = [{ ...usual, type_id: "epic" }];
    expect(firstTemplate({ parentId: "issue-1" }, project, epic)).toBeUndefined();
    expect(firstTemplate({}, project, epic)).toBe(epic[0]);
  });
});
