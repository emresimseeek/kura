import type { QueryClient, QueryKey } from "@tanstack/react-query";
import { retryParts } from "@/lib/lazy-part";
import { heardBuild } from "./app-build";
import { api, apiUrl, isApiError } from "./client";
import { setLive } from "./freshness";
import {
  dropIssue,
  forgetBeforeWrite,
  type Placed,
  placeIssue,
  takeBeforeWrite,
} from "./issue-cache";
import { keys } from "./keys";
import type { Account, IssueDetail, LiveMessage } from "./types";

const firstDelay = 1_000;
const longestDelay = 30_000;
/** One change can send several messages, which come together. */
const batchTime = 30;
/** While many come, they are gathered longer. */
const busyTime = 300;
/** With more changed issues at once the lists are loaded again as a whole. */
const issuesAtOnce = 5;
/** A clock that stood still for so long means that the computer slept, and so did the connection. */
const sleepTime = 3 * 60_000;
/** The server closes with this code when the person has too many connections already. */
const tooManyConnections = 4429;

/** Doubles with every failed attempt, with jitter so that clients do not return all at once. */
export function reconnectDelay(attempt: number, random = Math.random()): number {
  const full = Math.min(longestDelay, firstDelay * 2 ** attempt);
  return Math.round(full * (0.5 + random / 2));
}

/** Every query about any issue or page. An open issue can be cached by ID or by key. */
const openItems: QueryKey[] = [["issue"], ["page"]];

/** What strangers wrote. It is kept apart, because it is never stored in the browser. */
const fromGitHub = (project: string): QueryKey[] => [keys.githubBox(project), ["github-text"]];

/** The query keys a message makes stale. Only what is on screen loads again. */
export function staleKeys(message: LiveMessage): QueryKey[] {
  const { kind, workspace_id: workspace, project_id: project } = message;
  if (kind === "notification") return [keys.notifications];
  if (!workspace) return [keys.workspaces, keys.account];

  switch (kind) {
    case "issue.moved":
      return [
        keys.issues(workspace),
        keys.pinnedFilters(workspace),
        keys.home(workspace),
        keys.needsYou(workspace),
        ...openItems,
      ];
    case "issue.usage":
      // The program of an agent tells it at every turn, and nothing else of the issue changed.
      return message.issue_id ? [keys.issueRuns(message.issue_id)] : [];
    case "filter.updated":
      return [keys.filters(workspace)];
    case "template.updated":
      // The template decides which of its pages are incomplete.
      return [keys.templates(workspace), ["pages"], ["page"]];
    case "issue_template.updated":
      return project ? [keys.issueTemplates(project)] : [];
    case "git.updated":
      // An account, a connected repository, or what was read from it.
      return project
        ? [
            keys.projectRepos(project),
            keys.releases(project),
            ["project", project, "code"],
            ...fromGitHub(project),
            keys.needsYou(workspace),
            // Builds and pull requests stand on issues.
            keys.issues(workspace),
            keys.pinnedFilters(workspace),
            ["issue"],
          ]
        : [keys.gitAccounts(workspace), ["project"]];
    case "label.updated":
      // A deleted label also disappears from issues and pages.
      return [
        keys.labels(workspace),
        keys.issues(workspace),
        keys.pinnedFilters(workspace),
        ...openItems,
      ];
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
    // For many issues at once. Projects, sprints and releases count theirs, and a page shows them.
    const stale: QueryKey[] = [keys.issues(workspace), keys.projects(workspace), ["sprint"]];
    stale.push(keys.pinnedFilters(workspace), keys.needsYou(workspace));
    if (project) stale.push(keys.project(project), ...fromGitHub(project));
    // A started or stopped timer is a change of its issue. It is shown on every screen.
    return [...stale, ...openItems, keys.timer, keys.trash(workspace), ...history];
  }
  // A project, its settings or its sprints changed, or a member or the workspace itself. The last
  // two can change what the person may see, so nothing of the workspace is kept.
  const stale: QueryKey[] = [keys.workspace(workspace), keys.issues(workspace), ["pages"]];
  if (project) {
    return [...stale, keys.project(project), ...fromGitHub(project), ["sprint"], ...openItems];
  }
  return [...stale, keys.workspaces, ["project"], ...openItems];
}

/**
 * Marks queries as stale. One that is loading may have asked before the change, so it is loaded once
 * more when its answer is there. Starting it anew each time would never end while many work.
 */
function createRefresher(queryClient: QueryClient) {
  const again = new Set<string>();
  const stop = queryClient.getQueryCache().subscribe((event) => {
    if (event.type !== "updated" || event.action.type !== "success") return;
    if (event.action.manual || !again.delete(event.query.queryHash)) return;
    const { queryKey } = event.query;
    void queryClient.invalidateQueries({ queryKey, exact: true });
  });
  const refresh = (queryKey: QueryKey, exact = false) => {
    for (const query of queryClient.getQueryCache().findAll({ queryKey, exact })) {
      if (query.state.fetchStatus !== "idle") again.add(query.queryHash);
    }
    void queryClient.invalidateQueries({ queryKey, exact }, { cancelRefetch: false });
  };
  return { refresh, stop };
}

type Refresh = ReturnType<typeof createRefresher>["refresh"];

/** Kinds after which projects and sprints count differently, whatever the cache knew before. */
const countedKinds = ["issue.created", "issue.resolved", "issue.reopened"];

/**
 * What a change of an issue makes stale besides the issue itself and the lists it is in. counted
 * holds the projects whose numbers may have changed.
 */
function refreshAround(
  refresh: Refresh,
  message: LiveMessage,
  projects: Set<string>,
  sprints: Set<string>,
  releases: Set<string>,
) {
  const { workspace_id: workspace = "", project_id: project } = message;
  refresh([...keys.workspace(workspace), "activity"]);
  refresh(keys.home(workspace));
  refresh(keys.pinnedFilters(workspace));
  refresh(keys.needsYou(workspace));
  refresh([...keys.workspace(workspace), "search"]);
  // A page shows its issues.
  refresh(["page"]);
  // A new link says only that its issues have changed.
  if (project) refresh(keys.issueLinks(workspace, project));
  if (projects.size > 0) {
    refresh(keys.projects(workspace));
    for (const id of projects) refresh(keys.project(id), true);
  }
  if (sprints.size > 0) {
    refresh(["sprint"]);
    for (const id of sprints) refresh(keys.sprints(id));
  }
  if (releases.size > 0) {
    for (const id of releases) refresh(keys.releases(id));
  }
}

/** Loads one issue and puts it into every list and issue that shows it. */
async function updateIssue(
  queryClient: QueryClient,
  refresh: Refresh,
  workspace: string,
  id: string,
  isLatest: (id: string) => boolean,
): Promise<{ placed: Placed; after: IssueDetail }> {
  // Its comments, history, addresses and time. The issue itself is replaced by the answer.
  for (const { queryKey } of queryClient.getQueryCache().findAll({ queryKey: keys.issue(id) })) {
    if (queryKey.length > 2) refresh(queryKey, true);
  }
  // Lists and issues that are on their way do not know the change yet.
  for (const queryKey of [keys.issues(workspace), ["issue"]]) {
    for (const query of queryClient.getQueryCache().findAll({ queryKey })) {
      if (query.state.fetchStatus !== "idle") refresh(query.queryKey, true);
    }
  }
  const after = await api.get<IssueDetail>(`/issues/${id}`);
  const before = takeBeforeWrite(id, after);
  const placed = placeIssue(queryClient, workspace, after, isLatest, before);
  for (const key of placed.unsure) refresh(key, true);
  for (const other of placed.others) {
    try {
      const parent = await api.get<IssueDetail>(`/issues/${other}`);
      const { unsure } = placeIssue(queryClient, workspace, parent, isLatest);
      for (const key of unsure) refresh(key, true);
    } catch {
      // It can be gone, which says nothing about the issue itself.
      refresh(["issue"]);
    }
  }
  return { placed, after };
}

/** Applies messages to the cache, with as little loading as possible. */
function createUpdater(queryClient: QueryClient) {
  const { refresh, stop } = createRefresher(queryClient);
  /** Counts the changes. An answer that was asked for before the last one of an issue is old. */
  let count = 0;
  const lastChange = new Map<string, number>();

  const change = async (message: LiveMessage, kinds: Set<string>) => {
    const { workspace_id: workspace = "", issue_id: id = "", actor_id: actor } = message;
    const asked = count;
    const gone = kinds.has("issue.deleted");
    // Starting a timer stops the one that runs elsewhere, and a deleted issue has none.
    const own = queryClient.getQueryData<Account>(keys.account)?.id === actor;
    if (own || gone) refresh(keys.timer);
    if (gone || kinds.has("issue.restored")) {
      forgetBeforeWrite(id);
      if (gone) dropIssue(queryClient, id);
      // What it blocked and the parent it had show it too.
      for (const key of staleKeys(message)) refresh(key);
      return;
    }
    try {
      // Its answer also shows the issues around it, which may have changed since.
      const isLatest = (other: string) => (lastChange.get(other) ?? 0) <= asked;
      const { placed, after } = await updateIssue(queryClient, refresh, workspace, id, isLatest);
      const projects = new Set(placed.projects);
      const sprints = new Set(placed.sprints);
      const releases = new Set(placed.releases);
      if (message.project_id && countedKinds.some((kind) => kinds.has(kind))) {
        projects.add(message.project_id);
        if (after.sprint_id !== null || placed.before?.sprint_id != null) {
          sprints.add(message.project_id);
        }
        const hadRelease =
          placed.before && "release_ids" in placed.before && placed.before.release_ids.length > 0;
        if (after.release_ids.length > 0 || hadRelease) {
          releases.add(message.project_id);
        }
      }
      refreshAround(refresh, message, projects, sprints, releases);
    } catch (error) {
      // It is gone, or closed to this person.
      forgetBeforeWrite(id);
      if (isApiError(error) && (error.status === 403 || error.status === 404)) {
        dropIssue(queryClient, id);
      }
      for (const key of staleKeys(message)) refresh(key);
    }
  };

  const apply = (messages: LiveMessage[]) => {
    const issues = new Map<string, { message: LiveMessage; kinds: Set<string> }>();
    const stale = new Map<string, QueryKey>();
    const mark = (message: LiveMessage) => {
      for (const key of staleKeys(message)) stale.set(JSON.stringify(key), key);
    };
    for (const message of messages) {
      // A notification names the issue it is about, which has a message of its own.
      const alone = message.kind === "notification" || message.kind === "issue.usage";
      const about = alone ? undefined : message.issue_id;
      if (!about || !message.workspace_id) mark(message);
      else {
        count += 1;
        lastChange.set(about, count);
        const known = issues.get(about);
        if (known) known.kinds.add(message.kind);
        else issues.set(about, { message, kinds: new Set([message.kind]) });
      }
    }
    // Everything of the workspace is loaded again anyway, or loading the lists is less work.
    const whole = issues.size > issuesAtOnce;
    for (const [id, { message, kinds }] of issues) {
      if (whole || stale.has(JSON.stringify(keys.issues(message.workspace_id ?? "")))) {
        if (kinds.has("issue.deleted")) dropIssue(queryClient, id);
        mark(message);
      } else {
        void change(message, kinds);
      }
    }
    for (const key of stale.values()) refresh(key);
  };
  return { apply, stop };
}

/** The server counts back from when the request arrives, which can take a while on a slow network. */
const underway = 5_000;
/** Until when this page was told of changes, in the time of the page. Nothing was before it began. */
let toldUntil = 0;

/** Keeps the cache current while signed in. Returns a function that closes the connection. */
export function connectLive(queryClient: QueryClient): () => void {
  let connected = false;
  let socket: WebSocket | undefined;
  let attempt = 0;
  let missedMessages = false;
  let closed = false;
  let reconnectTimer: ReturnType<typeof setTimeout> | undefined;
  let batchTimer: ReturnType<typeof setTimeout> | undefined;
  let lastBatch = 0;
  let waiting: LiveMessage[] = [];
  const updater = createUpdater(queryClient);

  const flush = () => {
    batchTimer = undefined;
    lastBatch = Date.now();
    const messages = waiting;
    waiting = [];
    updater.apply(messages);
  };

  const connect = () => {
    clearTimeout(reconnectTimer);
    reconnectTimer = undefined;
    const url = new URL(apiUrl("/live"), window.location.href);
    // The page asks for its data before it connects. The server tells what changed since then.
    const back = Math.ceil(performance.now() - toldUntil) + underway;
    if (!connected) url.searchParams.set("back", String(back));
    url.protocol = url.protocol === "https:" ? "wss:" : "ws:";
    const current = new WebSocket(url);
    socket = current;
    current.onopen = () => {
      attempt = 0;
      setLive(true);
      connected = true;
      if (missedMessages) {
        void retryParts();
        void queryClient.invalidateQueries();
      }
      missedMessages = false;
    };
    current.onmessage = (event: MessageEvent<string>) => {
      const message = JSON.parse(event.data) as LiveMessage;
      if (message.kind === "build") {
        heardBuild(message.build);
        return;
      }
      // More than the server can tell one by one.
      if (message.kind === "missed") {
        void queryClient.invalidateQueries();
        return;
      }
      waiting.push(message);
      const busy = Date.now() - lastBatch < 1_000;
      batchTimer ??= setTimeout(flush, busy ? busyTime : batchTime);
    };
    current.onclose = (event) => {
      if (closed || socket !== current) return;
      lost();
      // It was open for a moment, which counts as a success, so the next try would come at once.
      if (event.code === tooManyConnections) attempt = Number.POSITIVE_INFINITY;
      reconnectTimer = setTimeout(connect, reconnectDelay(attempt));
      attempt += 1;
    };
  };

  const lost = () => {
    setLive(false);
    forgetBeforeWrite();
    // The server also closes the connection when the session ends. Loading the account finds out.
    if (!missedMessages) {
      void queryClient.invalidateQueries({ queryKey: keys.account, exact: true });
    }
    missedMessages = true;
  };

  /** For a connection that may be dead without the browser knowing. */
  const renew = () => {
    const old = socket;
    socket = undefined;
    old?.close();
    lost();
    attempt = 0;
    connect();
  };
  const onOnline = () => {
    if (reconnectTimer !== undefined) connect();
    else renew();
  };
  let lastTick = Date.now();
  const clock = setInterval(() => {
    const slept = Date.now() - lastTick > sleepTime;
    lastTick = Date.now();
    if (slept && reconnectTimer === undefined) renew();
  }, 30_000);

  connect();
  window.addEventListener("online", onOnline);
  return () => {
    closed = true;
    if (connected) toldUntil = performance.now();
    setLive(false);
    forgetBeforeWrite();
    updater.stop();
    clearTimeout(reconnectTimer);
    clearTimeout(batchTimer);
    clearInterval(clock);
    window.removeEventListener("online", onOnline);
    socket?.close();
  };
}
