import type { Issue, ProjectLink } from "@/api/types";
import { groupBy } from "../group";
import type { Mode } from "../timeline-model";
import { dayNumber, type Span } from "./scale";

export interface IssueRow {
  kind: "issue";
  id: string;
  issue: Issue;
  depth: number;
  /** Whether there are rows below it that can be folded. */
  parent: boolean;
  open: boolean;
  span: Span | null;
  /** It has no dates of its own, so its span goes from the first to the last of its children. */
  derived: boolean;
}

export type Row =
  | IssueRow
  /** Says how to begin, while no issue has a date. */
  | { kind: "intro"; id: "intro" }
  /** The heading of the issues without dates. */
  | { kind: "undated"; id: "undated"; count: number; open: boolean };

/** One date alone is one day. */
export function spanOf(issue: Pick<Issue, "start_date" | "due_date">): Span | null {
  const start = issue.start_date ?? issue.due_date;
  const end = issue.due_date ?? issue.start_date;
  if (!start || !end) return null;
  const days = [dayNumber(start), dayNumber(end)] as const;
  return days[0] <= days[1] ? days : [days[1], days[0]];
}

/**
 * The dates each issue had when it came on screen. Order and headings follow them, so that a row
 * stays where it is while its bar is moved or set.
 */
export type SeenSpans = Map<string, Span | null>;

interface Node {
  issue: Issue;
  children: Node[];
  span: Span | null;
  /** The span its place comes from. */
  seen: Span | null;
  derived: boolean;
}

/** Those with dates by their first day, the others behind them in the order of the project. */
function inOrder(nodes: Node[]): Node[] {
  const first = (node: Node) => node.seen?.[0] ?? Number.POSITIVE_INFINITY;
  // The difference of two that are infinite is not a number, and counts as equal.
  return nodes.sort((a, b) => first(a) - first(b) || (b.seen?.[1] ?? 0) - (a.seen?.[1] ?? 0));
}

/** From the first day of all to the last one. */
function around(spans: (Span | null)[]): Span | null {
  const known = spans.filter((span) => span !== null);
  if (known.length === 0) return null;
  return [Math.min(...known.map(([start]) => start)), Math.max(...known.map(([, end]) => end))];
}

function trees(issues: Issue[], seen: SeenSpans): Node[] {
  const ids = new Set(issues.map((issue) => issue.id));
  const below = groupBy(issues, (issue) =>
    issue.parent_id && ids.has(issue.parent_id) ? issue.parent_id : "",
  );
  const build = (issue: Issue): Node => {
    const children = inOrder((below.get(issue.id) ?? []).map(build));
    const own = spanOf(issue);
    const span = own ?? around(children.map((child) => child.span));
    if (!seen.has(issue.id)) seen.set(issue.id, own);
    return {
      issue,
      children,
      span,
      seen: seen.get(issue.id) ?? around(children.map((child) => child.seen)),
      derived: own === null && span !== null,
    };
  };
  return inOrder((below.get("") ?? []).map(build));
}

/**
 * Children come right below their parent. Issues without a date, and with none below them, stand
 * under a heading of their own at the end.
 */
export function timelineRows(
  issues: Issue[],
  seen: SeenSpans,
  folded: ReadonlySet<string>,
  undatedOpen: boolean,
): Row[] {
  const walk = (nodes: Node[], depth: number): IssueRow[] =>
    nodes.flatMap(({ issue, children, span, derived }) => {
      const parent = children.length > 0;
      const open = parent && !folded.has(issue.id);
      const row: IssueRow = {
        kind: "issue",
        id: issue.id,
        issue,
        depth,
        parent,
        open,
        span,
        derived,
      };
      return open ? [row, ...walk(children, depth + 1)] : [row];
    });

  const all = trees(issues, seen);
  const dated = all.filter((node) => node.seen !== null);
  const undated = all.filter((node) => node.seen === null);
  if (undated.length === 0) return walk(dated, 0);
  if (dated.length === 0) return [{ kind: "intro", id: "intro" }, ...walk(undated, 0)];
  return [
    ...walk(dated, 0),
    {
      kind: "undated",
      id: "undated",
      count: undated.filter((node) => node.span === null).length,
      open: undatedOpen,
    },
    ...(undatedOpen ? walk(undated, 0) : []),
  ];
}

/** Where a bar is after moving it, or one of its ends. The ends never cross. */
export function shiftSpan([start, end]: Span, mode: Mode, by: number): Span {
  if (mode === "move") return [start + by, end + by];
  return mode === "start" ? [Math.min(start + by, end), end] : [start, Math.max(end + by, start)];
}

/** The issues that block others, with what they block, while both have a row. */
export function blockingPairs(
  links: ProjectLink[] | undefined,
  rows: ReadonlyMap<string, unknown>,
) {
  return (links ?? []).filter(
    (link) => link.kind === "blocks" && rows.has(link.source_id) && rows.has(link.target_id),
  );
}
