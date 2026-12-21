import type { FieldValue, IssueInput, Standard, StandardMissing } from "@/api/types";

const hasValue = (value: FieldValue | undefined) =>
  Array.isArray(value)
    ? value.length > 0
    : value !== undefined && value !== null && value !== "" && value !== false;

/** Whether a field that a standard asks for has a value. */
export function isFilled(name: string, values: IssueInput): boolean {
  if (name.startsWith("field:")) return hasValue(values.fields?.[name.slice("field:".length)]);
  switch (name) {
    case "assignee_id":
      return hasValue(values.assignee_id);
    case "priority":
      return values.priority !== undefined && values.priority !== "none";
    case "due_date":
      return hasValue(values.due_date);
    case "start_date":
      return hasValue(values.start_date);
    case "estimate":
      return (values.estimate ?? 0) > 0;
    case "label_ids":
      return hasValue(values.label_ids);
    default:
      // A field of a newer server. It answers when the value is missing.
      return true;
  }
}

export function missingFields(standard: Standard, values: IssueInput): StandardMissing[] {
  return standard.fields
    .filter((name) => !isFilled(name, values))
    .map((name) => ({ kind: "field", name }));
}
