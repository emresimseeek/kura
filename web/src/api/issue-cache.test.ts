import { QueryClient } from "@tanstack/react-query";
import {
  makeAccount,
  makeDetail,
  makeIssue,
  makeProject,
  makeProjectDetail,
} from "@/test/fixtures";
import { belongs, placeInList, placeIssue } from "./issue-cache";
import { keys } from "./keys";
import type { IssueList, IssueQuery } from "./types";

const project = makeProject({ statuses: makeProjectDetail().statuses });
const status = (category: string) =>
  project.statuses.find((item) => item.category === category)?.id ?? "";
const issueIn = (category: string, values = {}) =>
  makeIssue({ project_id: project.id, status_id: status(category), ...values });

function clientWithProject() {
  const client = new QueryClient();
  client.setQueryData(keys.projects("w"), [project]);
  client.setQueryData(keys.account, makeAccount({ id: "me-id" }));
  return client;
}

describe("belongs", () => {
  const client = clientWithProject();
  const check = (query: IssueQuery, issue = issueIn("todo")) => belongs(client, "w", query, issue);

  it("reads the filters like the server does", () => {
    expect(check({ project_id: project.id, category: ["todo"] })).toBe(true);
    expect(check({ project_id: project.id, category: ["!todo"] })).toBe(false);
    expect(check({ project_id: "another" })).toBe(false);
    expect(check({ project_id: ["another", project.id] })).toBe(true);
    expect(check({ project_id: [`!${project.id}`] })).toBe(false);
    expect(check({ assignee_id: ["me"] }, issueIn("todo", { assignee_id: "me-id" }))).toBe(true);
    expect(check({ assignee_id: ["none"] }, issueIn("todo", { assignee_id: "me-id" }))).toBe(false);
    expect(check({ reporter_id: ["!me"] }, issueIn("todo", { reporter_id: "me-id" }))).toBe(false);
    // The days of a moment depend on the time zone of the account, so the server answers.
    expect(check({ created_from: "2026-01-01" }, issueIn("todo"))).toBeUndefined();
    expect(check({}, issueIn("todo", { archived_at: 1 }))).toBe(false);
  });

  it("knows the releases of an issue only from the issue itself", () => {
    const query: IssueQuery = { release_id: ["none"] };
    const detail = (release_ids: string[]) =>
      belongs(client, "w", query, makeDetail({ ...issueIn("todo"), release_ids }));
    expect(detail([])).toBe(true);
    expect(detail(["r"])).toBe(false);
    expect(check(query)).toBeUndefined();
  });

  it("leaves to the server what it cannot tell", () => {
    expect(check({ q: "text" })).toBeUndefined();
    expect(check({ "field.x": ["1"] })).toBeUndefined();
    expect(check({ category: ["todo"] }, issueIn("todo", { project_id: "x" }))).toBeUndefined();
  });
});

describe("placeInList", () => {
  const query: IssueQuery = { project_id: project.id };
  const first = issueIn("todo", { id: "1", rank: "a" });
  const last = issueIn("todo", { id: "2", rank: "c" });
  const list: IssueList = { items: [first, last], total: 2 };
  const ids = (next: IssueList | undefined) => next?.items.map((issue) => issue.id);

  it("puts an issue where its rank says and takes out what left", () => {
    const issue = issueIn("todo", { id: "3", rank: "b" });
    expect(ids(placeInList(list, query, issue, true))).toEqual(["1", "3", "2"]);
    expect(ids(placeInList(list, query, first, false))).toEqual(["2"]);
  });

  it("does not guess the place in a list that is cut off or sorted by a value", () => {
    const issue = issueIn("todo", { id: "3", rank: "b" });
    expect(placeInList({ ...list, total: 9 }, query, issue, true)).toBeUndefined();
    expect(placeInList(list, { ...query, sort: "title" }, issue, true)).toBeUndefined();
    expect(placeInList(list, { project_id: [project.id] }, issue, true)).toBeUndefined();
  });

  it("keeps the other issues as they are", () => {
    const next = placeInList(list, query, { ...first, title: "New name" }, true);
    expect(next?.items[0]?.title).toBe("New name");
    expect(next?.items[1]).toBe(last);
  });
});

describe("placeIssue", () => {
  it("moves an issue from one list to another", () => {
    const client = clientWithProject();
    const todo = keys.issueList("w", { project_id: project.id, category: ["todo"] });
    const done = keys.issueList("w", { project_id: project.id, category: ["done"] });
    const issue = issueIn("todo", { id: "1" });
    client.setQueryData(todo, { items: [issue], total: 1 });
    client.setQueryData(done, { items: [], total: 0 });

    const { unsure } = placeIssue(
      client,
      "w",
      makeDetail({ ...issue, status_id: status("done"), resolved_at: 1 }),
    );
    expect(unsure).toEqual([]);
    expect(client.getQueryData<IssueList>(todo)?.items).toEqual([]);
    expect(client.getQueryData<IssueList>(done)?.items.map((item) => item.id)).toEqual(["1"]);
  });

  it("leaves alone what changed around an issue since the answer was asked for", () => {
    const client = clientWithProject();
    const key = keys.issueList("w", { project_id: project.id });
    const child = issueIn("todo", { id: "child", title: "New" });
    client.setQueryData<IssueList>(key, { items: [child], total: 1 });
    const parent = makeDetail({
      ...issueIn("todo", { id: "parent" }),
      children: [{ ...child, title: "Old" }],
    });
    placeIssue(client, "w", parent, (id) => id !== "child");
    const items = client.getQueryData<IssueList>(key)?.items;
    expect(items?.find((item) => item.id === "child")?.title).toBe("New");
    expect(items?.map((item) => item.id)).toContain("parent");
  });
});
