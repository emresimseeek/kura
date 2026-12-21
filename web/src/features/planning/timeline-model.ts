import type { Issue } from "@/api/types";
import { groupBy } from "./group";

export interface Row {
  issue: Issue;
  depth: number;
}

export const isDated = (issue: Issue) => issue.start_date !== null || issue.due_date !== null;

const firstDay = (issue: Issue) => issue.start_date ?? issue.due_date ?? "9999";

/**
 * Children come right after their parent, each level by start date. An issue is shown when it
 * has a date, when something below it does, or when undated issues were asked for.
 */
export function timelineRows(issues: Issue[], undated: boolean): Row[] {
  const ids = new Set(issues.map((issue) => issue.id));
  const children = groupBy(issues, (issue) =>
    issue.parent_id && ids.has(issue.parent_id) ? issue.parent_id : "",
  );
  const walk = (parent: string, depth: number): Row[] =>
    [...(children.get(parent) ?? [])]
      .sort((a, b) => firstDay(a).localeCompare(firstDay(b)))
      .flatMap((issue) => {
        const below = walk(issue.id, depth + 1);
        return undated || isDated(issue) || below.length > 0 ? [{ issue, depth }, ...below] : [];
      });
  return walk("", 0);
}
