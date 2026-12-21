import type { IssueInput } from "@/api/types";

export type LabelChange = Pick<IssueInput, "add_label_ids" | "remove_label_ids">;

import type { Issue } from "@/api/types";

/** Labels that every one of the issues has. A label picker for many issues starts with these. */
export function commonLabelIds(issues: Pick<Issue, "label_ids">[]): string[] {
  const [first, ...rest] = issues;
  return (first?.label_ids ?? []).filter((id) =>
    rest.every((issue) => issue.label_ids.includes(id)),
  );
}

/** What to send when the picked set went from before to after. */
export function labelChange(before: string[], after: string[]): LabelChange {
  return {
    add_label_ids: after.filter((id) => !before.includes(id)),
    remove_label_ids: before.filter((id) => !after.includes(id)),
  };
}
