import { useNavigate, useSearch } from "@tanstack/react-router";
import { useMemo } from "react";
import type { IssueQuery, Negatable, Priority, StatusCategory } from "@/api/types";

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
  | `field.${string}`
>;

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

/** A "!" before the first value turns a filter around: everything but these. */
export function splitNegation(items: string[] = []): { values: string[]; negated: boolean } {
  const negated = items[0]?.startsWith("!") ?? false;
  return { values: negated ? [items[0]?.slice(1) ?? "", ...items.slice(1)] : items, negated };
}

export function withNegation(values: string[], negated: boolean): string[] {
  return values.map((value, index) => (negated && index === 0 ? `!${value}` : value));
}

const isField = (name: string): name is `field.${string}` => name.startsWith("field.");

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
  };
  for (const name of Object.keys(source)) if (isField(name)) filters[name] = list(source[name]);
  for (const name of Object.keys(filters) as (keyof IssueFilters)[]) {
    if (filters[name] === undefined) delete filters[name];
  }
  return filters;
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

/** The filters of the current screen. They live in the address, so a link shows the same issues. */
export function useIssueFilters(): {
  filters: IssueFilters;
  setFilters: (next: IssueFilters) => void;
} {
  const { filters: text } = useSearch({ strict: false });
  const navigate = useNavigate();
  const filters = useMemo(
    () => readFilters(Object.fromEntries(new URLSearchParams(text ?? ""))),
    [text],
  );
  const setFilters = (next: IssueFilters) => {
    void navigate({
      to: ".",
      search: (previous) => ({ ...previous, filters: toText(next) }),
      replace: true,
    });
  };
  return { filters, setFilters };
}
