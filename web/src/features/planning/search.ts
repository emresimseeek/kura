/** What the search page keeps in the address. */
export interface PlanningSearch {
  q?: string;
  project?: string;
  kind?: string;
}

/** What the activity page keeps in the address. Without a view it is the summary. */
export interface ActivitySearch {
  view?: "all";
  project?: string;
  person?: string;
  /** A time, or a period with a name. Without one it is since the last visit. */
  since?: number | "today" | "day" | "week";
}

const text = (value: unknown) =>
  typeof value === "string" || typeof value === "number" ? String(value) || undefined : undefined;

export function parsePlanningSearch(search: Record<string, unknown>): PlanningSearch {
  return { q: text(search.q), project: text(search.project), kind: text(search.kind) };
}

const periods = ["today", "day", "week"] as const;

export function parseActivitySearch(search: Record<string, unknown>): ActivitySearch {
  const time = Number(search.since);
  return {
    view: search.view === "all" ? "all" : undefined,
    project: text(search.project),
    person: text(search.person),
    since:
      periods.find((name) => name === search.since) ??
      (Number.isSafeInteger(time) && time > 0 ? time : undefined),
  };
}
