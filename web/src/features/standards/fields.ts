import type {
  FieldValue,
  Issue,
  IssueInput,
  Project,
  ProjectStandard,
  Standard,
  StandardMissing,
} from "@/api/types";
import { noStandard } from "./sections";

const withDates = <S extends Standard>(standard: S): S => ({
  ...standard,
  fields: [...new Set([...standard.fields, "start_date", "due_date"] as const)],
});

/**
 * What holds for an issue that exists. A standard for new issues leaves older ones alone, and so do
 * the dates that the workspace asks for, also while standards are off.
 */
export function standardOf(
  issue: Pick<Issue, "type_id" | "created_at">,
  project: Pick<Project, "standards_enabled">,
  standards: ProjectStandard[] = [],
): Standard {
  const standard = standards.find((item) => item.type_id === issue.type_id);
  if (!standard) return noStandard;
  const holds = project.standards_enabled && issue.created_at >= (standard.asks_from ?? 0);
  const asked: Standard = holds ? standard : noStandard;
  const dated = standard.dates_from !== null && issue.created_at >= standard.dates_from;
  return dated ? withDates(asked) : asked;
}

/** What new issues need, one for each type. */
export function standardsForNew(
  project: Pick<Project, "standards_enabled">,
  standards: ProjectStandard[] = [],
): ProjectStandard[] {
  return standards.map((standard) => {
    const asked = project.standards_enabled ? standard : { ...standard, ...noStandard };
    return standard.dates_from === null ? asked : withDates(asked);
  });
}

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
