import { checksIssues } from "@/api/standards";
import type {
  AgentState,
  IssueQuery,
  Negatable,
  Priority,
  Project,
  SavedFilter,
  StatusCategory,
} from "@/api/types";
import { persisted } from "@/lib/persisted";

/** The part of an issue query that people choose. Add sort to load issues. */
export type IssueFilters = Pick<
  IssueQuery,
  | "q"
  | "status_id"
  | "category"
  | "type_id"
  | "priority"
  | "assignee_id"
  | "label_id"
  | "sprint_id"
  | "parent_id"
  | "release_id"
  | "due_from"
  | "due_to"
  | "due_date"
  | "start_from"
  | "start_to"
  | "start_date"
  | "created_from"
  | "created_to"
  | "finished_from"
  | "finished_to"
  | "reporter_id"
  | "standard"
  | "ready"
  | "blocked"
  | "agent_state"
  | `field.${string}`
  | `field_from.${string}`
  | `field_to.${string}`
  | `field_empty.${string}`
> & {
  /** Only on screens that show several projects. */
  project_id?: string[];
};

export type FilterName = keyof IssueFilters;

export const priorities: readonly Priority[] = ["urgent", "high", "medium", "low", "none"];
export const categories: readonly StatusCategory[] = ["backlog", "todo", "in_progress", "done"];

export const agentStates: readonly AgentState[] = [
  "needs_approval",
  "queued",
  "working",
  "waiting",
  "quiet",
  "not_started",
  "stopped",
];

/** Splits a text at its commas. One that belongs to a value is written "\\,". */
function list(value: unknown): string[] | undefined {
  const items = Array.isArray(value)
    ? value
    : typeof value === "string"
      ? value.split(/(?<!\\),/).map((item) => item.replaceAll("\\,", ","))
      : [];
  const texts = items.filter((item): item is string => typeof item === "string" && item !== "");
  return texts.length > 0 ? texts : undefined;
}

/** Drops values the server does not know, which can come from an address typed by hand. */
function known<T extends string>(value: unknown, all: readonly T[]): Negatable<T>[] | undefined {
  const { values, negated } = splitNegation(list(value));
  const found = all.filter((item) => values.includes(item));
  return found.length > 0 ? (withNegation(found, negated) as Negatable<T>[]) : undefined;
}

const day = (value: unknown) =>
  typeof value === "string" && /^\d{4}-\d{2}-\d{2}$/.test(value) ? value : undefined;

/** One end of the range of a custom field, which holds dates or numbers. */
const edge = (value: unknown) => {
  const text = typeof value === "number" ? String(value) : value;
  if (typeof text !== "string" || text.trim() === "") return undefined;
  return (day(text) ?? Number.isFinite(Number(text))) ? text : undefined;
};

const flag = (value: unknown) => {
  const text = String(value);
  return text === "true" ? true : text === "false" ? false : undefined;
};

const oneOf = <T extends string>(value: unknown, all: readonly T[]): T | undefined =>
  all.find((item) => item === value);

/** A "!" before the first value turns a filter around: everything but these. */
export function splitNegation(items: string[] = []): { values: string[]; negated: boolean } {
  const negated = items[0]?.startsWith("!") ?? false;
  return { values: negated ? [items[0]?.slice(1) ?? "", ...items.slice(1)] : items, negated };
}

export function withNegation(values: string[], negated: boolean): string[] {
  return values.map((value, index) => (negated && index === 0 ? `!${value}` : value));
}

/** How to read the filters of custom fields, whose names end with the ID of the field. */
const fieldReaders: [prefix: string, read: (value: unknown) => unknown][] = [
  ["field.", list],
  ["field_from.", edge],
  ["field_to.", edge],
  ["field_empty.", flag],
];

/** Reads filters from the address or from a saved filter. */
export function readFilters(source: Record<string, unknown>): IssueFilters {
  const filters: IssueFilters = {
    q: typeof source.q === "string" && source.q ? source.q : undefined,
    project_id: list(source.project_id),
    status_id: list(source.status_id),
    category: known(source.category, categories),
    type_id: list(source.type_id),
    priority: known(source.priority, priorities),
    assignee_id: list(source.assignee_id),
    label_id: list(source.label_id),
    sprint_id: list(source.sprint_id),
    parent_id: list(source.parent_id),
    release_id: list(source.release_id),
    due_from: day(source.due_from),
    due_to: day(source.due_to),
    due_date: oneOf(source.due_date, ["none", "any"]),
    start_from: day(source.start_from),
    start_to: day(source.start_to),
    start_date: oneOf(source.start_date, ["none", "any"]),
    created_from: day(source.created_from),
    created_to: day(source.created_to),
    finished_from: day(source.finished_from),
    finished_to: day(source.finished_to),
    reporter_id: list(source.reporter_id),
    standard: oneOf(source.standard, ["incomplete", "complete"]),
    ready: flag(source.ready) || undefined,
    blocked: flag(source.blocked),
    agent_state: known(source.agent_state, [...agentStates, "none"]),
  };
  const fields = Object.entries(source).map(([name, value]) => {
    const read = fieldReaders.find(([prefix]) => name.startsWith(prefix))?.[1];
    return [name, read?.(value)];
  });
  return Object.fromEntries(
    [...Object.entries(filters), ...fields].filter(([, value]) => value !== undefined),
  );
}

/** The filters with some of them changed. Empty values remove a filter. */
export function changeFilters(
  filters: IssueFilters,
  change: { [name in FilterName]?: unknown },
): IssueFilters {
  return readFilters({ ...filters, ...change });
}

/** The filters without empty ones, as text values like in the address of the server. */
export function writeFilters(filters: IssueFilters): Record<string, string> {
  const entries = Object.entries(readFilters(filters)).map(([name, value]) => {
    const items = Array.isArray(value) ? value.map((item) => item.replaceAll(",", "\\,")) : [value];
    return [name, items.join()];
  });
  return Object.fromEntries(entries);
}

export function filterText(filters: IssueFilters): string | undefined {
  return new URLSearchParams(writeFilters(filters)).toString() || undefined;
}

export function hasFilters(filters: IssueFilters): boolean {
  return filterText(filters) !== undefined;
}

export function sameFilters(a: IssueFilters, b: IssueFilters): boolean {
  return filterText(a) === filterText(b);
}

/**
 * What a pinned filter opens with: exactly what the server counted, which leaves out finished
 * issues unless the filter says otherwise.
 */
export function pinnedFilters({ query }: Pick<SavedFilter, "query">): IssueFilters {
  const filters = readFilters(query);
  return filters.category || filters.status_id ? filters : { ...filters, category: ["!done"] };
}

/** Whether these are the filters that were saved, as they are or as a pinned filter opens them. */
export function isSaved(saved: Pick<SavedFilter, "query">, filters: IssueFilters): boolean {
  return (
    sameFilters(readFilters(saved.query), filters) || sameFilters(pinnedFilters(saved), filters)
  );
}

/**
 * Whether a text of the address or of memory is a pinned filter. Such a one is a place of its own: it
 * does not stay when the person goes on to another screen.
 */
export const isPinned = (pins: Pick<SavedFilter, "query">[] | undefined, text: string) =>
  pins?.some((pin) => isSaved(pin, filtersIn(text, []))) ?? false;

/** What was filtered last, by account and project or workspace, in the form of the address. */
export const remembered = persisted<Record<string, string>>("filters", {});

export function remember(place: string, text: string | undefined) {
  const { [place]: before, ...others } = remembered.get();
  if (before !== text) remembered.set(text ? { ...others, [place]: text } : others);
}

/** Where filters are remembered: the project, or a screen of the whole workspace. */
export const filterPlace = (accountId: string, scopeId: string, view?: "all") =>
  [accountId, scopeId, ...(view ? [view] : [])].join("/");

/** The filters that make no sense on a screen, with those that never do in its project. */
export function withoutOf(
  project: Pick<Project, "standards_enabled" | "dates_from"> | null | undefined,
  unwanted: readonly FilterName[],
): readonly FilterName[] {
  if (!project) return unwanted;
  return checksIssues(project)
    ? [...unwanted, "project_id"]
    : [...unwanted, "project_id", "standard"];
}

/** The filters in a text, which comes from the address, without those that make no sense there. */
export function filtersIn(text: string | undefined, without: readonly FilterName[]): IssueFilters {
  const filters = readFilters(Object.fromEntries(new URLSearchParams(text ?? "")));
  return changeFilters(filters, Object.fromEntries(without.map((name) => [name, undefined])));
}
