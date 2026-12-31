import type { QueryClient, QueryKey } from "@tanstack/react-query";
import { pinnedFilters } from "@/features/issues/filter-values";
import { retryParts } from "@/lib/lazy-part";
import { heardBuild } from "./app-build";
import { api, apiUrl, isApiError } from "./client";
import { setLive } from "./freshness";
import {
  belongs,
  dropIssue,
  forgetBeforeWrite,
  type Placed,
  placeIssue,
  takeBeforeWrite,
} from "./issue-cache";
import { keys } from "./keys";
import { fetchNewJobSteps, patchJobInCache } from "./runners";
import type {
  Account,
  AgentJob,
  Home,
  Issue,
  IssueDetail,
  IssueQuery,
  LiveMessage,
  NeedsYou,
  PinnedFilter,
  ProjectTalk,
} from "./types";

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
  if (kind === "notification") return [keys.notifications, keys.kuraReports];
  if (kind === "news.seen") return [keys.account];
  if (!workspace) return [keys.workspaces, keys.account];

  switch (kind) {
    case "issue.moved":
      return [
        keys.issues(workspace),
        keys.home(workspace),
        keys.needsYou(workspace),
        keys.conversations(workspace),
        ...openItems,
      ];
    case "issue.usage":
      // The program of an agent tells it at every turn, and nothing else of the issue changed.
      return message.issue_id ? [keys.issueRuns(message.issue_id)] : [];
    case "space.updated":
      // Whether everybody can read a wiki or pages of it, which the pages say too.
      return [keys.spaces(workspace), ["pages"], ["page"]];
    case "filter.updated":
      return [keys.filters(workspace)];
    case "template.updated":
      // The template decides which of its pages are incomplete.
      return [keys.templates(workspace), ["pages"], ["page"]];
    case "issue_template.updated":
      return project ? [keys.issueTemplates(project)] : [];
    case "talk.changed":
      return project ? [keys.projectTalks(project)] : [];
    case "question.updated":
    case "question.answered":
    case "question.corrected":
    case "question.plan_decided":
    case "question.asked_back":
    case "question.noted":
    case "question.closed":
      if (!message.issue_id && !message.page_id) {
        return [
          keys.needsYou(workspace),
          keys.conversations(workspace),
          ["question"],
          ...(project ? [keys.projectTalks(project)] : []),
        ];
      }
      break;
    case "agent.asked":
    case "agent.answered":
    case "agent.withdrew":
    case "agent.passed_question":
    case "agent.messaged":
      if (!message.issue_id && !message.page_id) {
        return [
          keys.needsYou(workspace),
          keys.conversations(workspace),
          ["question"],
          ...(project ? [keys.projectTalks(project)] : []),
        ];
      }
      break;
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
    case "release.tagged":
    case "release.tag_announced":
    case "release.tag_stopped":
    case "release.tag_now":
    case "release.tag_cancelled":
    case "release.tag_workflow_blocked":
    case "release.tag_refused":
    case "release.tag_run_failed":
    case "release.stalled":
      return [
        ...(project ? [keys.releases(project), keys.project(project)] : []),
        keys.needsYou(workspace),
        [...keys.workspace(workspace), "activity"],
      ];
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
    stale.push(
      keys.pinnedFilters(workspace),
      keys.needsYou(workspace),
      keys.conversations(workspace),
      ["conversation-messages"],
    );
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
    if (event.type === "removed") {
      again.delete(event.query.queryHash);
      return;
    }
    if (event.type !== "updated") return;
    if (
      (event.action.type === "setState" || event.action.type === "error") &&
      event.query.state.fetchStatus === "idle"
    ) {
      again.delete(event.query.queryHash);
      return;
    }
    if (event.action.type !== "success") return;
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

const sameJSON = (a: unknown, b: unknown) => JSON.stringify(a) === JSON.stringify(b);

const eventKinds = new Set([
  "comment.created",
  "comment.updated",
  "comment.deleted",
  "issue.created",
  "issue.resolved",
  "issue.reopened",
  "issue.deleted",
  "issue.restored",
]);

const hasEventKind = (kinds: Set<string>) =>
  [...kinds].some((kind) => eventKinds.has(kind) || kind.startsWith("agent."));

const isDetail = (issue: Issue | IssueDetail): issue is IssueDetail => "links" in issue;

const unreadPinKeys = ["archived", "deleted", "updated_since", "activity_since", "key"];

function needsYouMayChange(
  queryClient: QueryClient,
  workspace: string,
  before: Issue | IssueDetail | undefined,
  after: IssueDetail,
  kinds: Set<string>,
): boolean {
  if ([...kinds].some((kind) => kind.startsWith("agent.") || kind.startsWith("question."))) {
    return true;
  }
  const needs = queryClient.getQueryData<NeedsYou>(keys.needsYou(workspace));
  const prev = before ?? needs?.items.find((item) => item.issue.id === after.id)?.issue;
  if (!prev) {
    return after.waits_for_you || !needs || needs.total > needs.items.length;
  }
  if (prev.waits_for_you !== after.waits_for_you) return true;
  if (!after.waits_for_you) return false;
  if (after.waits_for === "quiet" && prev.agent_seen_at !== after.agent_seen_at) return true;
  return (
    prev.waits_for !== after.waits_for ||
    prev.waits_since !== after.waits_since ||
    prev.priority !== after.priority ||
    prev.rank !== after.rank ||
    prev.title !== after.title ||
    prev.status_id !== after.status_id ||
    prev.assignee_id !== after.assignee_id ||
    prev.project_id !== after.project_id ||
    prev.due_date !== after.due_date ||
    prev.open_question !== after.open_question ||
    prev.agent_state !== after.agent_state ||
    prev.blocked !== after.blocked ||
    !sameJSON(prev.label_ids, after.label_ids)
  );
}

function pinnedFiltersMayChange(
  queryClient: QueryClient,
  workspace: string,
  before: Issue | IssueDetail | undefined,
  after: IssueDetail,
  kinds: Set<string>,
): boolean {
  if (kinds.size === 1 && kinds.has("issue.moved")) return false;
  const pins = queryClient.getQueryData<PinnedFilter[]>(keys.pinnedFilters(workspace));
  if (!pins) return true;
  if (pins.length === 0) return false;
  for (const pin of pins) {
    if (pin.count === null) continue;
    if (unreadPinKeys.some((key) => pin.query[key])) return true;
    const query: IssueQuery = {
      ...pinnedFilters(pin),
      ...(pin.project_id ? { project_id: pin.project_id } : {}),
    };
    const afterIn = belongs(queryClient, workspace, query, after);
    if (!before) {
      if (!kinds.has("issue.created") || afterIn !== false) return true;
      continue;
    }
    const beforeIn = belongs(queryClient, workspace, query, before);
    if (beforeIn === undefined || afterIn === undefined || beforeIn !== afterIn) return true;
  }
  return false;
}

function activityMayChange(
  before: Issue | IssueDetail | undefined,
  after: IssueDetail,
  kinds: Set<string>,
): boolean {
  if (hasEventKind(kinds)) return true;
  if (!kinds.has("issue.updated")) return false;
  if (!before || before.updated_at !== after.updated_at) return true;
  if (!isDetail(before)) return true;
  return (
    before.blocked !== after.blocked ||
    before.description !== after.description ||
    before.handover_count !== after.handover_count ||
    !sameJSON(before.release_ids, after.release_ids) ||
    !sameJSON(before.label_ids, after.label_ids) ||
    !sameJSON(before.fields, after.fields) ||
    !sameJSON(
      before.links.map((link) => link.id),
      after.links.map((link) => link.id),
    ) ||
    !sameJSON(before.urls, after.urls) ||
    !sameJSON(
      before.files.map((file) => file.id),
      after.files.map((file) => file.id),
    )
  );
}

function homeMayChange(
  queryClient: QueryClient,
  workspace: string,
  after: IssueDetail,
  kinds: Set<string>,
  activityChanged: boolean,
): boolean {
  if (activityChanged) return true;
  if (!kinds.has("issue.moved")) return false;
  const home = queryClient.getQueryData<Home>(keys.home(workspace));
  if (!home) return true;
  return (
    home.this_week.some((item) => item.id === after.id) ||
    home.next.some((item) => item.id === after.id)
  );
}

function searchMayChange(
  before: Issue | IssueDetail | undefined,
  after: IssueDetail,
  kinds: Set<string>,
): boolean {
  if ([...kinds].some((kind) => eventKinds.has(kind))) return true;
  if (!kinds.has("issue.updated")) return false;
  if (!before) return true;
  if (
    before.title !== after.title ||
    before.project_id !== after.project_id ||
    before.status_id !== after.status_id ||
    before.archived_at !== after.archived_at ||
    before.deleted_at !== after.deleted_at
  ) {
    return true;
  }
  return "description" in before
    ? before.description !== after.description
    : before.updated_at !== after.updated_at;
}

/**
 * What a change of an issue makes stale besides the issue itself and the lists it is in.
 * Inactive queries are only marked stale by invalidateQueries and reload when opened.
 */
function refreshAround(
  queryClient: QueryClient,
  refresh: Refresh,
  message: LiveMessage,
  kinds: Set<string>,
  before: Issue | IssueDetail | undefined,
  after: IssueDetail,
  projects: Set<string>,
  sprints: Set<string>,
  releases: Set<string>,
) {
  const { workspace_id: workspace = "", project_id: project } = message;
  const activityChanged = activityMayChange(before, after, kinds);
  if (activityChanged) refresh([...keys.workspace(workspace), "activity"]);
  if (homeMayChange(queryClient, workspace, after, kinds, activityChanged)) {
    refresh(keys.home(workspace));
  }
  if (pinnedFiltersMayChange(queryClient, workspace, before, after, kinds)) {
    refresh(keys.pinnedFilters(workspace));
  }
  if (needsYouMayChange(queryClient, workspace, before, after, kinds)) {
    refresh(keys.needsYou(workspace));
  }
  if (
    [...kinds].some(
      (kind) =>
        kind.startsWith("agent.") ||
        kind.startsWith("question.") ||
        kind === "issue.resolved" ||
        kind === "issue.reopened" ||
        kind === "issue.deleted" ||
        kind === "issue.restored" ||
        kind === "comment.deleted",
    )
  ) {
    refresh(keys.conversations(workspace));
    if ([...kinds].some((kind) => kind === "agent.messaged" || kind === "comment.deleted")) {
      refresh(["conversation-messages"]);
    }
    if ([...kinds].some((kind) => kind.startsWith("question.") || kind.startsWith("agent."))) {
      refresh(["question"]);
    }
  }
  if (searchMayChange(before, after, kinds)) {
    refresh([...keys.workspace(workspace), "search"]);
  }
  // A page shows its issues.
  refresh(["page"]);
  // A new link says only that its issues have changed.
  if (project) refresh(keys.issueLinks(workspace, project));
  // Marking an issue question seen sends question.updated without talk.changed.
  if (project && kinds.has("question.updated")) refresh(keys.projectTalks(project));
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
      const commentOnly = [...kinds].every(
        (kind) =>
          kind === "comment.created" || kind === "comment.updated" || kind === "comment.deleted",
      );
      const projects = new Set(commentOnly ? [] : placed.projects);
      const sprints = new Set(commentOnly ? [] : placed.sprints);
      const releases = new Set(commentOnly ? [] : placed.releases);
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
      refreshAround(
        queryClient,
        refresh,
        message,
        kinds,
        placed.before,
        after,
        projects,
        sprints,
        releases,
      );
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
      if (message.kind === "build.changed") {
        if (message.project_id) {
          void queryClient.invalidateQueries({
            queryKey: keys.projectBuilds(message.project_id),
            exact: true,
          });
        }
        if (message.runner_id) {
          void queryClient.invalidateQueries({
            queryKey: keys.runnerBuilds(message.runner_id),
            exact: true,
          });
        } else {
          void queryClient.invalidateQueries({ queryKey: keys.runnerBuildsAll });
        }
        continue;
      }
      if (message.kind === "talk.changed") {
        if (message.project_id) {
          const talksKey = keys.projectTalks(message.project_id);
          const talks = queryClient.getQueryData<ProjectTalk[]>(talksKey);
          const talk = message.talk_id
            ? talks?.find((item) => item.id === message.talk_id)
            : undefined;
          if (talk) {
            refresh(talksKey, true);
            const talkKey = keys.projectTalk(message.project_id, talk.agent_id);
            if (queryClient.getQueryCache().find({ queryKey: talkKey, exact: true })) {
              refresh(talkKey, true);
            }
            const msgKey = keys.projectTalkMessages(message.project_id, talk.agent_id);
            if (queryClient.getQueryCache().find({ queryKey: msgKey, exact: true })) {
              refresh(msgKey, true);
            }
          } else {
            refresh(talksKey);
          }
        }
        continue;
      }
      if (message.kind === "job.steps") {
        if (message.id) void fetchNewJobSteps(queryClient, message.id, message.seq);
        continue;
      }
      if (message.kind === "job.changed") {
        if (message.id) {
          const id = message.id;
          void api
            .get<AgentJob>(`/jobs/${id}`)
            .then((job) => {
              patchJobInCache(queryClient, job);
              const summaryKey = keys.jobSummary(id);
              if (queryClient.getQueryCache().find({ queryKey: summaryKey })) {
                void queryClient.invalidateQueries({ queryKey: summaryKey, exact: true });
              }
              if (queryClient.getQueryCache().find({ queryKey: keys.runners, type: "active" })) {
                void queryClient.invalidateQueries({ queryKey: keys.runners, exact: true });
              }
              const teamPrefix = ["team", job.project_id];
              if (queryClient.getQueryCache().find({ queryKey: teamPrefix, type: "active" })) {
                void queryClient.invalidateQueries({ queryKey: teamPrefix });
              }
              const teamsKey = keys.projectTeams(job.project_id);
              if (queryClient.getQueryCache().find({ queryKey: teamsKey, type: "active" })) {
                void queryClient.invalidateQueries({ queryKey: teamsKey, exact: true });
              }
              if (job.talk_id && job.agent_id) {
                const talksKey = keys.projectTalks(job.project_id);
                if (queryClient.getQueryCache().find({ queryKey: talksKey, type: "active" })) {
                  void queryClient.invalidateQueries({ queryKey: talksKey, exact: true });
                }
                const msgKey = keys.projectTalkMessages(job.project_id, job.agent_id);
                if (queryClient.getQueryCache().find({ queryKey: msgKey, type: "active" })) {
                  void queryClient.invalidateQueries({ queryKey: msgKey, exact: true });
                }
              }
            })
            .catch(() => {});
        }
        continue;
      }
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
