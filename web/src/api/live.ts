import type { QueryClient, QueryKey } from "@tanstack/react-query";
import { apiUrl } from "./client";
import { keys } from "./keys";
import type { LiveMessage } from "./types";

const firstDelay = 1_000;
const longestDelay = 30_000;
const batchTime = 150;

/** Doubles with every failed attempt, with jitter so that clients do not return all at once. */
export function reconnectDelay(attempt: number, random = Math.random()): number {
  const full = Math.min(longestDelay, firstDelay * 2 ** attempt);
  return Math.round(full * (0.5 + random / 2));
}

/** The query keys a message makes stale. */
export function staleKeys(message: LiveMessage): QueryKey[] {
  const { workspace_id: workspace, project_id: project, issue_id: issue, page_id: page } = message;
  const stale: QueryKey[] = [keys.notifications];
  if (!workspace) return [...stale, keys.workspaces, keys.account];

  if (!issue && !page) {
    stale.push(keys.workspace(workspace), keys.issues(workspace), ["pages"]);
    if (!project) stale.push(keys.workspaces);
  } else {
    // An issue shows its pages, parent and links, and a page shows its issues. An open issue can
    // be cached by ID or by key, so both groups are refreshed whole. Only what is on screen loads.
    stale.push(["issue"], ["page"], keys.trash(workspace));
  }
  if (issue) stale.push(keys.issues(workspace), keys.projects(workspace), ["sprint"]);
  if (page) stale.push(["pages"]);
  if (project && !page) stale.push(keys.project(project));
  return stale;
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
    socket.onclose = () => {
      if (closed) return;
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
