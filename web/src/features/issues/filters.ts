import { useNavigate, useSearch } from "@tanstack/react-router";
import { useEffect, useEffectEvent } from "react";
import { useAccount } from "@/api/account";
import type { IssueQuery, Negatable, Priority, StatusCategory } from "@/api/types";
import { useOptionalProject, useWorkspace } from "@/features/shell";
import { persisted } from "@/lib/persisted";

/** The part of an issue query that people choose. Add project_id and sort to load issues. */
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
  | "standard"
  | `field.${string}`
  | `field_from.${string}`
  | `field_to.${string}`
  | `field_empty.${string}`
>;

export type FilterName = keyof IssueFilters;

export const priorities: readonly Priority[] = ["urgent", "high", "medium", "low", "none"];
export const categories: readonly StatusCategory[] = ["backlog", "todo", "in_progress", "done"];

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
    standard: oneOf(source.standard, ["incomplete", "complete"]),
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

function toText(filters: IssueFilters): string | undefined {
  return new URLSearchParams(writeFilters(filters)).toString() || undefined;
}

export function hasFilters(filters: IssueFilters): boolean {
  return toText(filters) !== undefined;
}

export function sameFilters(a: IssueFilters, b: IssueFilters): boolean {
  return toText(a) === toText(b);
}

/** What was filtered last, by account and project or workspace, in the form of the address. */
const remembered = persisted<Record<string, string>>("filters", {});

function remember(place: string, text: string | undefined) {
  const { [place]: before, ...others } = remembered.get();
  if (before !== text) remembered.set(text ? { ...others, [place]: text } : others);
}

/**
 * The filters of the current screen. They live in the address, so a link shows the same issues.
 * Every view of a project starts with those used there last, unless the address has some.
 * unwanted names filters that make no sense on this screen. They are kept for the others, and so is
 * the one for standards while they are off.
 */
export function useIssueFilters(unwanted: readonly FilterName[] = []): {
  filters: IssueFilters;
  setFilters: (next: IssueFilters) => void;
} {
  const { filters: address } = useSearch({ strict: false });
  const workspace = useWorkspace();
  const project = useOptionalProject();
  const without: readonly FilterName[] =
    project?.standards_enabled === false ? [...unwanted, "standard"] : unwanted;
  const place = `${useAccount().id}/${(project ?? workspace).id}`;
  const navigate = useNavigate();
  const last = remembered.use()[place];
  // Used before the address has them too, so the screen never shows everything for a moment.
  const text = address ?? last;

  const show = (next: string | undefined) => {
    void navigate({
      to: ".",
      search: (previous) => ({ ...previous, filters: next }),
      replace: true,
    });
  };
  const arrive = useEffectEvent((given: string | undefined, at: string) => {
    if (given) remember(at, given);
    else if (remembered.get()[at]) show(remembered.get()[at]);
  });
  useEffect(() => arrive(address, place), [address, place]);

  const filters = readFilters(Object.fromEntries(new URLSearchParams(text ?? "")));
  const kept = Object.fromEntries(without.map((name) => [name, filters[name]]));
  return {
    filters: changeFilters(filters, Object.fromEntries(without.map((name) => [name, undefined]))),
    setFilters: (next) => {
      const all = toText(readFilters({ ...kept, ...next }));
      remember(place, all);
      show(all);
    },
  };
}
