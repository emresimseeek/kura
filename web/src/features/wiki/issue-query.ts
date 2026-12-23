import type { IssueSort, SortOrder } from "@/api/types";
import {
  type FilterName,
  type IssueFilters,
  readFilters,
  writeFilters,
} from "@/features/issues/filter-values";

/** What a block with the language "issues" asks for. */
export interface IssueBlockQuery {
  filters: IssueFilters;
  sort?: IssueSort;
  order?: SortOrder;
  limit: number;
}

/** The first line that cannot be read, counted from 1. */
export interface WrongLine {
  line: number;
  /** Whether its name is unknown, or only what stands behind it is wrong. */
  part: "name" | "value";
}

export const usualLimit = 10;
const mostLimit = 50;

/** Fields have names of their own, which end with their ID. */
const fieldName = /^field(?:_from|_to|_empty)?\.\S+$/;

const filterNames: Record<Exclude<FilterName, `field${string}`>, true> = {
  project_id: true,
  q: true,
  status_id: true,
  category: true,
  type_id: true,
  priority: true,
  assignee_id: true,
  reporter_id: true,
  label_id: true,
  sprint_id: true,
  parent_id: true,
  release_id: true,
  due_from: true,
  due_to: true,
  due_date: true,
  start_from: true,
  start_to: true,
  start_date: true,
  created_from: true,
  created_to: true,
  finished_from: true,
  finished_to: true,
  standard: true,
  ready: true,
  blocked: true,
  agent_state: true,
};

const sorts: Record<IssueSort, true> = {
  rank: true,
  created: true,
  updated: true,
  due: true,
  priority: true,
  title: true,
  number: true,
};
const orders: Record<SortOrder, true> = { asc: true, desc: true };

const isKey = <T extends string>(value: string, all: Record<T, true>): value is T =>
  Object.hasOwn(all, value);

/** A day such as 2026-02-31 has the right form, but the server refuses it. */
function isNoDay(value: string): boolean {
  if (!/^\d{4}-\d{2}-\d{2}$/.test(value)) return false;
  const date = new Date(`${value}T00:00:00Z`);
  return Number.isNaN(date.getTime()) || date.toISOString().slice(0, 10) !== value;
}

/** Room around commas means nothing, and a "!" may stand before every value or only the first. */
function tidy(value: string): string {
  const items = value.split(/(?<!\\),/).map((item) => item.trim());
  const [first = "", ...rest] = items;
  const all = first.startsWith("!") && rest.every((item) => item.startsWith("!"));
  return [first, ...(all ? rest.map((item) => item.slice(1).trim()) : rest)].join();
}

/** The filter of one line, or undefined when its value says nothing or is not known as a whole. */
function readLine(name: string, value: string): IssueFilters | undefined {
  if (name === "q") return { q: value };
  const text = tidy(value);
  if (isNoDay(text)) return undefined;
  const filters = readFilters({ [name]: text });
  const found = Object.values(filters)[0];
  if (found === undefined) return undefined;
  const count = text.split(/(?<!\\),/).length;
  return Array.isArray(found) && found.length !== count ? undefined : filters;
}

/**
 * Reads the text of a block: a name and a value in each line. Nothing is dropped in silence. A line
 * that cannot be read is named, because without it the list would show something else.
 */
export function readIssueBlock(text: string): IssueBlockQuery | WrongLine {
  const query: IssueBlockQuery = { filters: {}, limit: usualLimit };
  const seen = new Set<string>();
  for (const [index, content] of text.split("\n").entries()) {
    if (!content.trim()) continue;
    const line = index + 1;
    const colon = content.indexOf(":");
    const name = content.slice(0, Math.max(0, colon)).trim();
    const value = content.slice(colon + 1).trim();
    const isFilter = isKey(name, filterNames) || fieldName.test(name);
    if (!isFilter && !["sort", "order", "limit"].includes(name)) return { line, part: "name" };
    const wrong: WrongLine = { line, part: "value" };
    if (!value || seen.has(name)) return wrong;
    seen.add(name);

    if (name === "sort") {
      if (!isKey(value, sorts)) return wrong;
      query.sort = value;
    } else if (name === "order") {
      if (!isKey(value, orders)) return wrong;
      query.order = value;
    } else if (name === "limit") {
      const limit = /^\d+$/.test(value) ? Number(value) : 0;
      if (limit < 1 || limit > mostLimit) return wrong;
      query.limit = limit;
    } else {
      const filters = readLine(name, value);
      if (!filters) return wrong;
      Object.assign(query.filters, filters);
    }
  }
  return query;
}

/** The text of a block. The project comes first, because it says the most. */
export function writeIssueBlock({ filters, sort, order, limit }: IssueBlockQuery): string {
  const { project_id, ...others } = writeFilters(filters);
  const lines = Object.entries({ project_id, ...others, sort, order, limit });
  return lines
    .filter(([, value]) => value !== undefined)
    .map(([name, value]) => `${name}: ${String(value).replace(/\s+/g, " ")}`)
    .join("\n");
}

/** What the command of the editor puts into a page: the open issues, of its project if it has one. */
export const newIssueBlock = (projectId: string | undefined) =>
  writeIssueBlock({
    filters: { ...(projectId && { project_id: [projectId] }), category: ["!done"] },
    limit: usualLimit,
  });

/** The project of a list that shows exactly one. Only then it has statuses and fields to name. */
export function onlyProject({ project_id: ids = [] }: IssueFilters): string | undefined {
  return ids.length === 1 && !ids[0]?.startsWith("!") ? ids[0] : undefined;
}
