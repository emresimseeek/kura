/** What /w/$slug and every route below it keep in the address, for example ?issue=NOVA-12. */
export interface IssueSearch {
  issue?: string;
  filters?: string;
}

const text = (value: unknown) => (typeof value === "string" && value ? value : undefined);

export function parseIssueSearch(search: Record<string, unknown>): IssueSearch {
  return { issue: text(search.issue), filters: text(search.filters) };
}
