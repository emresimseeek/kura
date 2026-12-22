import type { ProjectStandard } from "@/api/types";
import { standardOf, standardsForNew } from "./fields";

const standard: ProjectStandard = {
  type_id: "type-task",
  source: "workspace",
  body: "## Why\n",
  sections: [{ heading: "Why", required: true, guidance: "" }],
  fields: ["priority", "due_date"],
  done: [],
  asks_from: 200,
  dates_from: 100,
};
const issue = (created_at: number) => ({ type_id: "type-task", created_at });
const on = { standards_enabled: true };
const off = { standards_enabled: false };

describe("standardOf", () => {
  it.each([
    ["is older than both", on, 99, []],
    ["is older than the standard", on, 100, ["start_date", "due_date"]],
    ["is new for both", on, 200, ["priority", "due_date", "start_date"]],
    ["needs only dates while standards are off", off, 200, ["start_date", "due_date"]],
  ])("an issue %s", (_, project, created, fields) => {
    const asked = standardOf(issue(created), project, [standard]);
    expect(asked.fields).toEqual(fields);
    expect(asked.sections).toHaveLength(project === on && created >= 200 ? 1 : 0);
  });

  it("asks a type without dates for nothing more", () => {
    expect(standardOf(issue(300), off, [{ ...standard, dates_from: null }]).fields).toEqual([]);
  });
});

describe("standardsForNew", () => {
  it("starts empty while standards are off, with the dates of the workspace", () => {
    expect(standardsForNew(off, [standard])).toMatchObject([
      { type_id: "type-task", body: "", sections: [], fields: ["start_date", "due_date"] },
    ]);
  });
});
