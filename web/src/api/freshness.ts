import type { Query } from "@tanstack/react-query";

/** When the live connection opened. Null while there is none. */
let since: number | null = null;

export function setLive(open: boolean) {
  since = open ? Date.now() : null;
}

export function isLive(): boolean {
  return since !== null;
}

/** Data that was on its way while the connection opened may be older than its first message. */
const settling = 1_000;
/** How long data counts as fresh while no message would tell about a change. */
const untold = 30_000;
/** The own account, and people, who change their names without a message. */
const slowTime = 5 * 60_000;

const day = 24 * 60 * 60_000;
/** How long data is kept, in memory and in the browser. */
export const keepTime = day;

/** What live messages tell about, by the first part of its key. */
const told = new Set([
  "workspaces",
  "project",
  "issues",
  "issue",
  "pages",
  "page",
  "notifications",
]);
/** The same for what belongs to a workspace, by the third part. The rest changes with the day. */
const toldHere = new Set(["labels", "projects", "filters", "spaces", "templates", "standards"]);

/**
 * While the live connection is up, a message marks what changed, so data stays fresh until then.
 * Everything else is loaded again when a screen shows it after a while.
 */
export function staleTime({ queryKey, state }: Query): number {
  if (since === null || state.dataUpdatedAt < since + settling) return untold;
  const [kind, , part] = queryKey;
  if (kind === "account" && queryKey.length === 1) return slowTime;
  if (kind === "workspace") {
    if (part === "people" || part === "members") return slowTime;
    return toldHere.has(String(part)) ? Number.POSITIVE_INFINITY : untold;
  }
  return told.has(String(kind)) ? Number.POSITIVE_INFINITY : untold;
}
