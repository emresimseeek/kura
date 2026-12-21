import type { CustomField } from "@/api/types";
import { t } from "@/i18n";

/** The fields that a standard can require, besides the custom fields of a project. */
export const standardFields = [
  "assignee_id",
  "priority",
  "due_date",
  "start_date",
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
