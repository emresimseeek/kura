import type { FieldValue, IssueCreate, IssueTemplate, ProjectDetail } from "@/api/types";
import type { NewIssueOptions } from "./new-issue";

/** What a template can fill besides the title and the text. */
export interface Filled {
  type_id?: string;
  priority: NonNullable<IssueCreate["priority"]>;
  assignee_id?: string;
  label_ids: string[];
  /** As it is typed. */
  estimate: string;
  /** Values by custom field ID. Without one, the field shows its default. */
  fields: Record<string, FieldValue>;
}

/** What the form starts with. The options win over the template, and the template over the project. */
export function filledBy(
  options: NewIssueOptions,
  project: ProjectDetail,
  template?: IssueTemplate,
): Filled {
  const find = (id: string | undefined) => project.types.find((type) => type.id === id);
  const type =
    find(options.typeId) ??
    find(template?.type_id) ??
    project.types.find((item) => item.level === "standard");
  return {
    type_id: type?.id,
    priority: options.priority ?? template?.priority ?? "none",
    assignee_id: options.assigneeId ?? template?.assignee_id ?? undefined,
    label_ids: options.labelIds ?? template?.label_ids ?? [],
    estimate: template?.estimate == null ? "" : String(template.estimate),
    fields: template?.fields ?? {},
  };
}

const same = (a: unknown, b: unknown) => JSON.stringify(a) === JSON.stringify(b);

/**
 * Another template was chosen. What somebody changed since the form was filled stays, everything
 * else becomes what the new one gives. The type always does, because the sub-issues fit only it.
 */
export function refill(now: Filled, before: Filled, next: Filled): Filled {
  const pick = <Name extends keyof Filled>(name: Name) =>
    same(now[name], before[name]) ? next[name] : now[name];
  const fields = { ...next.fields };
  for (const [id, value] of Object.entries(now.fields)) {
    if (!same(value, before.fields[id])) fields[id] = value;
  }
  return {
    type_id: next.type_id,
    priority: pick("priority"),
    assignee_id: pick("assignee_id"),
    label_ids: pick("label_ids"),
    estimate: pick("estimate"),
    fields,
  };
}

/** The template that a form begins with. Nobody has written anything into it yet. */
export function firstTemplate(
  options: NewIssueOptions,
  project: ProjectDetail,
  templates: IssueTemplate[],
): IssueTemplate | undefined {
  if (options.templateId) return templates.find((item) => item.id === options.templateId);
  const usual = templates.find((item) => item.is_default);
  if (!usual || (options.typeId && options.typeId !== usual.type_id)) return undefined;
  const level = project.types.find((type) => type.id === usual.type_id)?.level;
  // Nothing stands above an epic, and the new issue has its place already.
  return options.parentId && level === "epic" ? undefined : usual;
}
