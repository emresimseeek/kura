/** What the address of a filled form can carry. Every other name is ignored. */
const names = [
  "project",
  "title",
  "description",
  "type",
  "priority",
  "status",
  "template",
  "assignee",
  "labels",
  "start",
  "due",
  "link",
] as const;

/** The words of a stranger, not yet checked. */
export type NewIssueLink = { [name in (typeof names)[number]]?: string };

/** /new?title=2026 arrives as a number. */
const text = (value: unknown) =>
  typeof value === "string" || typeof value === "number" || typeof value === "boolean"
    ? String(value).trim() || undefined
    : undefined;

export function parseNewIssueLink(search: Record<string, unknown>): NewIssueLink {
  return Object.fromEntries(names.map((name) => [name, text(search[name])]));
}
