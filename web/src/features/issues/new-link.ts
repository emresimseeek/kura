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

/** The router reads /new?title=2026 as a number, and other texts as whatever JSON they are. */
const text = (value: unknown): string | undefined =>
  (typeof value === "object" && value ? JSON.stringify(value) : String(value ?? "")).trim() ||
  undefined;

export function parseNewIssueLink(search: Record<string, unknown>): NewIssueLink {
  const read = (name: string) => {
    const value = search[name];
    if (!Array.isArray(value)) return text(value);
    // A name that stands there twice counts once, but labels are often given one by one.
    const all = value.map(text).filter((item) => item !== undefined);
    return name === "labels" ? all.join(",") || undefined : all[0];
  };
  return Object.fromEntries(names.map((name) => [name, read(name)]));
}
