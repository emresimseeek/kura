import type { CustomField, StandardMissing } from "@/api/types";
import { t } from "@/i18n";

/** The fields that a standard can require, besides the custom fields of a project. */
export const standardFields = [
  "assignee_id",
  "priority",
  "start_date",
  "due_date",
  "estimate",
  "label_ids",
] as const;

const names: Record<string, () => string> = {
  assignee_id: () => t("issues.field.assignee"),
  priority: () => t("issues.field.priority"),
  due_date: () => t("issues.field.due"),
  start_date: () => t("issues.field.start"),
  estimate: () => t("issues.field.estimate"),
  label_ids: () => t("issues.field.labels"),
};

/** What people call a field of a standard. Undefined for a custom field that is not among these. */
export function standardFieldName(
  name: string,
  customFields: Pick<CustomField, "id" | "name">[] = [],
): string | undefined {
  if (!name.startsWith("field:")) return names[name]?.();
  return customFields.find((field) => name === `field:${field.id}`)?.name;
}

/** One sentence on what an issue lacks before it can be done. */
export function doneGapText({ name, count = 0, change }: StandardMissing): string {
  switch (name) {
    case "checked":
      return t("standards.done.gap.checked");
    case "boxes":
      return t("standards.done.gap.boxes", { count });
    case "code":
      return change ? t("standards.done.gap.failed", { change }) : t("standards.done.gap.unmerged");
    case "other":
      return t("standards.done.gap.other");
    default:
      return t("common.error.done_unmet");
  }
}
