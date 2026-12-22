import type { QueryClient, QueryKey } from "@tanstack/react-query";
import { apiUrl } from "./client";
import { keys } from "./keys";
import type { LiveMessage } from "./types";

const firstDelay = 1_000;
const longestDelay = 30_000;
const batchTime = 150;
/** The server closes with this code when the person has too many connections already. */
const tooManyConnections = 4429;

/** Doubles with every failed attempt, with jitter so that clients do not return all at once. */
export function reconnectDelay(attempt: number, random = Math.random()): number {
  const full = Math.min(longestDelay, firstDelay * 2 ** attempt);
  return Math.round(full * (0.5 + random / 2));
}

/** Every query about any issue or page. An open issue can be cached by ID or by key. */
const openItems: QueryKey[] = [["issue"], ["page"]];

/** The query keys a message makes stale. Only what is on screen loads again. */
export function staleKeys(message: LiveMessage): QueryKey[] {
  const { kind, workspace_id: workspace, project_id: project } = message;
  if (kind === "notification") return [keys.notifications];
  if (!workspace) return [keys.workspaces, keys.account];

  switch (kind) {
    case "issue.moved":
      return [keys.issues(workspace), keys.home(workspace), ...openItems];
    case "filter.updated":
      return [keys.filters(workspace)];
    case "template.updated":
      // The template decides which of its pages are incomplete.
      return [keys.templates(workspace), ["pages"], ["page"]];
    case "label.updated":
      // A deleted label also disappears from issues and pages.
      return [keys.labels(workspace), keys.issues(workspace), ...openItems];
  }

  const history: QueryKey[] = [
    [...keys.workspace(workspace), "activity"],
    keys.home(workspace),
    [...keys.workspace(workspace), "search"],
  ];
  if (message.page_id) {
    // An issue shows the pages that mention it.
    return [["pages"], ...openItems, keys.trash(workspace), ...history];
  }
  if (message.issue_id) {
    // Projects count their issues, and sprints and releases do too. A page shows its issues.
    const stale: QueryKey[] = [keys.issues(workspace), keys.projects(workspace), ["sprint"]];
    if (project) stale.push(keys.project(project));
    // A started or stopped timer is a change of its issue. It is shown on every screen.
    return [...stale, ...openItems, keys.timer, keys.trash(workspace), ...history];
  }
  // A project, its settings or its sprints changed, or a member or the workspace itself. The last
  // two can change what the person may see, so nothing of the workspace is kept.
  const stale: QueryKey[] = [keys.workspace(workspace), keys.issues(workspace), ["pages"]];
  if (project) return [...stale, keys.project(project), ["sprint"], ...openItems];
  return [...stale, keys.workspaces, ["project"], ...openItems];
}

/** Keeps the cache current while signed in. Returns a function that closes the connection. */
export function connectLive(queryClient: QueryClient): () => void {
  let socket: WebSocket | undefined;
  let attempt = 0;
  let missedMessages = false;
  let closed = false;
  let reconnectTimer: ReturnType<typeof setTimeout> | undefined;
  let batchTimer: ReturnType<typeof setTimeout> | undefined;
  const pending = new Map<string, QueryKey>();

  const flush = () => {
    batchTimer = undefined;
    const batch = [...pending.values()];
    pending.clear();
    for (const queryKey of batch) void queryClient.invalidateQueries({ queryKey });
  };

  const connect = () => {
    clearTimeout(reconnectTimer);
    reconnectTimer = undefined;
    const url = new URL(apiUrl("/live"), window.location.href);
    url.protocol = url.protocol === "https:" ? "wss:" : "ws:";
    socket = new WebSocket(url);
    socket.onopen = () => {
      attempt = 0;
      if (missedMessages) void queryClient.invalidateQueries();
      missedMessages = false;
    };
    socket.onmessage = (event: MessageEvent<string>) => {
      for (const key of staleKeys(JSON.parse(event.data) as LiveMessage)) {
        pending.set(JSON.stringify(key), key);
      }
      batchTimer ??= setTimeout(flush, batchTime);
    };
    socket.onclose = (event) => {
      if (closed) return;
      // It was open for a moment, which counts as a success, so the next try would come at once.
      if (event.code === tooManyConnections) attempt = Number.POSITIVE_INFINITY;
      // The server also closes the connection when the session ends. Loading the account finds out.
      if (!missedMessages) {
        void queryClient.invalidateQueries({ queryKey: keys.account, exact: true });
      }
      missedMessages = true;
      reconnectTimer = setTimeout(connect, reconnectDelay(attempt));
      attempt += 1;
    };
  };

  const onOnline = () => {
    if (reconnectTimer !== undefined) connect();
  };

  connect();
  window.addEventListener("online", onOnline);
  return () => {
    closed = true;
    clearTimeout(reconnectTimer);
    clearTimeout(batchTimer);
    window.removeEventListener("online", onOnline);
    socket?.close();
  };
}
