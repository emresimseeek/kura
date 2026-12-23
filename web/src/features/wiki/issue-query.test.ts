import api from "../../../../docs/api.md?raw";
import { newIssueBlock, onlyProject, readIssueBlock, writeIssueBlock } from "./issue-query";

const read = (...lines: string[]) => readIssueBlock(lines.join("\n"));

describe("readIssueBlock", () => {
  it("reads filters, order and limit", () => {
    expect(
      read(
        "project_id: p1",
        "category: in_progress",
        "assignee_id: me",
        "",
        " sort : due ",
        "limit: 20",
      ),
    ).toEqual({
      filters: { project_id: ["p1"], category: ["in_progress"], assignee_id: ["me"] },
      sort: "due",
      limit: 20,
    });
    expect(read("")).toEqual({ filters: {}, limit: 10 });
  });

  it("reads several values, with room around them and with every way to exclude them", () => {
    expect(read("priority: urgent, high")).toMatchObject({
      filters: { priority: ["urgent", "high"] },
    });
    for (const text of ["!l1,l2", "!l1, !l2"]) {
      expect(read(`label_id: ${text}`)).toMatchObject({ filters: { label_id: ["!l1", "l2"] } });
    }
    expect(read("field.f1: a\\, b, c")).toMatchObject({ filters: { "field.f1": ["a, b", "c"] } });
    expect(read("q: login, and: more")).toMatchObject({ filters: { q: "login, and: more" } });
  });

  it("knows the names of the issue list query, but for those that docs/api.md excludes", () => {
    const namesIn = (text = "") =>
      [...text.matchAll(/`([a-z_.]+)(?:\.FIELD_ID)?`/g)].map((m) => m[1]);
    // Values stand in brackets behind a name.
    const query = /^List query: ([\s\S]*?)\n(?:Multi-value|\n)/m
      .exec(api)?.[1]
      ?.replace(/\([^)]*\)/g, "");
    const all = namesIn(query).map((name) => (/^field/.test(name ?? "") ? `${name}.f1` : name));
    expect(all).toContain("finished_to");
    const refused = all.filter((name) => {
      const answer = read(`${name}: x`);
      return "part" in answer && answer.part === "name";
    });
    const excluded = /Not possible are ([\s\S]*?):/.exec(api)?.[1];
    expect(refused.sort()).toEqual(namesIn(excluded).sort());
  });

  it.each([
    ["an unknown name", ["limit: 5", "", "colour: red"], 3, "name"],
    ["a name that only the API has", ["deleted: true"], 1, "name"],
    ["no name", ["project_id: p1", "just words"], 2, "name"],
    ["no value", ["status_id:"], 1, "value"],
    ["one unknown value among others", ["category: todo, doing"], 1, "value"],
    ["a sign in the middle", ["category: todo, !done"], 1, "value"],
    ["a day that does not exist", ["due_to: 2026-02-31"], 1, "value"],
    ["a word instead of a day", ["due_to: tomorrow"], 1, "value"],
    ["the same name twice", ["label_id: a", "label_id: b"], 2, "value"],
    ["too many rows", ["limit: 51"], 1, "value"],
    ["no rows", ["limit: 0"], 1, "value"],
    ["an unknown order", ["sort: colour"], 1, "value"],
  ])("names the line with %s", (_name, lines, line, part) => {
    expect(read(...lines)).toEqual({ line, part });
  });
});

describe("writeIssueBlock", () => {
  it("writes what it reads", () => {
    const text = [
      "project_id: p1",
      "category: !done",
      "due_from: 2026-02-28",
      "field.f1: a\\, b,c",
      "sort: priority",
      "order: asc",
      "limit: 5",
    ].join("\n");
    const query = readIssueBlock(text);
    if ("line" in query) throw new Error(`line ${query.line}`);
    expect(writeIssueBlock(query)).toBe(text);
  });

  it("starts with the open issues of the project", () => {
    expect(newIssueBlock("p1")).toBe("project_id: p1\ncategory: !done\nlimit: 10");
    expect(newIssueBlock(undefined)).toBe("category: !done\nlimit: 10");
  });
});

it("knows a project only when there is one", () => {
  expect(onlyProject({ project_id: ["p1"] })).toBe("p1");
  expect(onlyProject({ project_id: ["!p1"] })).toBeUndefined();
  expect(onlyProject({ project_id: ["p1", "p2"] })).toBeUndefined();
  expect(onlyProject({})).toBeUndefined();
});
