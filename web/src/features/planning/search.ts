/** What the search page keeps in the address. */
export interface PlanningSearch {
  q?: string;
  project?: string;
  kind?: string;
}

const text = (value: unknown) =>
  typeof value === "string" || typeof value === "number" ? String(value) || undefined : undefined;

export function parsePlanningSearch(search: Record<string, unknown>): PlanningSearch {
  return { q: text(search.q), project: text(search.project), kind: text(search.kind) };
}
