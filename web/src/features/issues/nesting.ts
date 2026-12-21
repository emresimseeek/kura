import type { Issue } from "@/api/types";
import type { IssueGroup } from "./groups";

export type ListRow =
  | { kind: "group"; key: string; group: IssueGroup }
  | {
      kind: "issue";
      key: string;
      issue: Issue;
      nested: boolean;
      /** The subtasks shown below it, folded or not. */
      children: number;
      /** Not in the group or not found by the filters, and only there to hold its subtasks. */
      context: boolean;
    };

/**
 * The rows of a list from top to bottom. Every subtask follows its parent, also when the filters
 * or the grouping leave the parent out: it is then added as context. parentOf finds those that are
 * not in the group. Leave it out for a list without nesting.
 */
export function listRows(
  groups: IssueGroup[],
  options: {
    collapsed: ReadonlySet<string>;
    /** Parents whose subtasks are hidden. */
    folded: ReadonlySet<string>;
    parentOf?: (issue: Issue) => Issue | undefined;
  },
): ListRow[] {
  const { collapsed, folded, parentOf } = options;
  const headed = groups.length > 1 || groups.some((group) => group.title !== "");
  const rows: ListRow[] = [];
  for (const group of groups) {
    if (headed) rows.push({ kind: "group", key: `group-${group.id}`, group });
    if (headed && collapsed.has(group.id)) continue;

    const members = new Map(group.items.map((issue) => [issue.id, issue]));
    const children = new Map<string, Issue[]>();
    const top: Issue[] = [];
    for (const issue of group.items) {
      const parent = parentOf?.(issue);
      // The heading of the group already is the epic.
      if (!parent || parent.id === group.epic?.id) {
        top.push(issue);
        continue;
      }
      const siblings = children.get(parent.id);
      if (siblings) {
        siblings.push(issue);
        continue;
      }
      children.set(parent.id, [issue]);
      if (!members.has(parent.id)) top.push(parent);
    }

    for (const issue of top) {
      const below = children.get(issue.id) ?? [];
      const context = !members.has(issue.id);
      rows.push({
        kind: "issue",
        // The same parent can be context in several groups.
        key: context ? `context-${group.id}-${issue.id}` : issue.id,
        issue,
        nested: false,
        children: below.length,
        context,
      });
      if (folded.has(issue.id)) continue;
      for (const child of below) {
        rows.push({
          kind: "issue",
          key: child.id,
          issue: child,
          nested: true,
          children: 0,
          context: false,
        });
      }
    }
  }
  return rows;
}

export function toggled(set: ReadonlySet<string>, id: string): ReadonlySet<string> {
  const next = new Set(set);
  if (!next.delete(id)) next.add(id);
  return next;
}
