import type { QueryClient, QueryKey } from "@tanstack/react-query";
import { keys } from "./keys";
import { patchQueryData } from "./query-client";
import type {
  Account,
  Issue,
  IssueDetail,
  IssueList,
  IssueQuery,
  IssueSort,
  Priority,
  Project,
  SortOrder,
  Sprint,
  StatusCategory,
} from "./types";

// Changes on their way to the server

export type DetailPart = Partial<Omit<IssueDetail, keyof Issue>>;

/** New values for one issue, split into what lists hold and what only the open issue holds. */
export interface Patch {
  id: string;
  issue: Partial<Issue>;
  detail: DetailPart;
}

/**
 * Patches the server has not answered yet. They are laid over every answer that arrives in the
 * meantime, so a refetch never shows the old state for a moment.
 */
export const pending = new Set<Patch>();

/** The order of the issues of one project. */
export function compareRank(a: Issue, b: Issue): number {
  if (a.rank !== b.rank) return a.rank < b.rank ? -1 : 1;
  return a.id < b.id ? -1 : 1;
}

/** Custom fields are changed one by one, everything else is replaced. */
function merge<T extends Issue>(issue: T, patch: Partial<Issue>): T {
  return { ...issue, ...patch, fields: { ...issue.fields, ...patch.fields } };
}

export function patchList(list: IssueList, query: IssueQuery, { id, issue }: Patch): IssueList {
  const current = list.items.find((item) => item.id === id);
  if (!current) return list;
  const next = merge(current, issue);
  const gone =
    Boolean(next.archived_at) !== Boolean(query.archived) ||
    Boolean(next.deleted_at) !== Boolean(query.deleted);
  if (gone) {
    return { items: list.items.filter((item) => item !== current), total: list.total - 1 };
  }
  if (next.rank === current.rank || (query.sort ?? "rank") !== "rank") {
    return { ...list, items: list.items.map((item) => (item === current ? next : item)) };
  }
  const items = list.items.filter((item) => item !== current);
  const same = (item: Issue) => item.project_id === next.project_id;
  const before = items.findIndex((item) => same(item) && compareRank(item, next) > 0);
  items.splice(before < 0 ? items.findLastIndex(same) + 1 : before, 0, next);
  return { ...list, items };
}

export function patchDetail(detail: IssueDetail, patch: Patch): IssueDetail {
  const apply = <T extends Issue>(issue: T): T =>
    issue.id === patch.id ? merge(issue, patch.issue) : issue;
  const next = {
    ...apply(detail),
    children: detail.children.map(apply),
    parent: detail.parent && apply(detail.parent),
    links: detail.links.map((link) => ({ ...link, issue: apply(link.issue) })),
  };
  if (detail.id !== patch.id) return next;
  // The revision stands for the title and the description together. A newer number over the old
  // description would let the next save overwrite what somebody else wrote, without a conflict.
  const revision = patch.detail.description === undefined ? detail.revision : next.revision;
  return { ...next, ...patch.detail, revision };
}

const isList = (data: unknown): data is IssueList =>
  typeof data === "object" && data !== null && "items" in data;

function eachList(
  queryClient: QueryClient,
  visit: (key: readonly unknown[], list: IssueList) => void,
) {
  for (const [key, data] of queryClient.getQueriesData({ queryKey: ["issues"] })) {
    // Issues found by the keys in a text have a longer key.
    if (key.length === 3 && isList(data)) visit(key, data);
  }
}

function eachDetail(
  queryClient: QueryClient,
  visit: (key: readonly unknown[], detail: IssueDetail) => void,
) {
  for (const [key, data] of queryClient.getQueriesData<IssueDetail>({ queryKey: ["issue"] })) {
    // Longer keys hold comments, history and time.
    if (data && key.length === 2) visit(key, data);
  }
}

export function applyPatch(queryClient: QueryClient, patch: Patch) {
  eachList(queryClient, (key, list) => {
    patchQueryData(queryClient, key, patchList(list, key[2] as IssueQuery, patch));
  });
  eachDetail(queryClient, (key, detail) => {
    patchQueryData(queryClient, key, patchDetail(detail, patch));
  });
}

function cachedDetails(queryClient: QueryClient): IssueDetail[] {
  const found: IssueDetail[] = [];
  eachDetail(queryClient, (_key, detail) => found.push(detail));
  return found;
}

/** An issue can be cached by its ID and by its key, and one of them can be ahead. */
function newest(details: IssueDetail[], id: string): IssueDetail | undefined {
  return details
    .filter((detail) => detail.id === id)
    .sort((a, b) => b.revision - a.revision || b.updated_at - a.updated_at)[0];
}

/**
 * Asks for an issue. When a newer revision got into the cache meanwhile, the answer was read before
 * a save that is known here and would take it back, so what is held counts. Only what arrived
 * meanwhile does: a server that was put back to an older state is believed.
 */
export async function askIssue(
  queryClient: QueryClient,
  ask: () => Promise<IssueDetail>,
): Promise<IssueDetail> {
  const before = cachedDetails(queryClient);
  const answer = await ask();
  const held = newest(cachedDetails(queryClient), answer.id);
  if (!held || held.revision <= answer.revision) return answer;
  return held.revision === newest(before, answer.id)?.revision ? answer : held;
}

/** Every issue that a list or an open issue holds, each as the one with the highest revision. */
function cachedRevisions(queryClient: QueryClient): Map<string, Issue> {
  const found = new Map<string, Issue>();
  const add = (issue: Issue) => {
    if ((found.get(issue.id)?.revision ?? 0) < issue.revision) found.set(issue.id, issue);
  };
  eachList(queryClient, (_key, list) => list.items.forEach(add));
  eachDetail(queryClient, (_key, detail) => add(detail));
  return found;
}

/**
 * The rule of askIssue for the issues of a list. Only the title and its revision are taken from the
 * cache: which issues the list holds, and everything else of them, is as the answer says. So nothing
 * returns to a list that it has left, and nothing has to be asked for again.
 */
export async function askIssueList(
  queryClient: QueryClient,
  ask: () => Promise<IssueList>,
): Promise<IssueList> {
  // Read once before and once after, however long the list is.
  const before = cachedRevisions(queryClient);
  const answer = await ask();
  const held = cachedRevisions(queryClient);
  const items = answer.items.map((item) => {
    const now = held.get(item.id);
    if (!now || now.revision <= item.revision) return item;
    if (now.revision === before.get(item.id)?.revision) return item;
    return { ...item, title: now.title, revision: now.revision };
  });
  return { ...answer, items };
}

/** The issue as the screens know it now. */
export function cachedIssue(queryClient: QueryClient, id: string): Issue | IssueDetail | undefined {
  let found: Issue | IssueDetail | undefined;
  eachList(queryClient, (_key, list) => {
    found ??= list.items.find((item) => item.id === id);
  });
  eachDetail(queryClient, (_key, detail) => {
    if (detail.id === id) found = detail;
    else found ??= detail.children.find((child) => child.id === id);
  });
  return found;
}

/** An issue by its ID or key, as far as a list or an issue around it holds it. */
export function listedIssue(
  queryClient: QueryClient,
  workspaceId: string,
  ref: string,
): Issue | undefined {
  const key = ref.toUpperCase();
  const matches = (item: Issue | null) => item?.id === ref || item?.key === key;
  let found: Issue | undefined;
  eachList(queryClient, (listKey, list) => {
    if (listKey[1] === workspaceId) found ??= list.items.find(matches);
  });
  eachDetail(queryClient, (_key, detail) => {
    const around = [detail.parent, ...detail.children, ...detail.links.map((link) => link.issue)];
    found ??= around.find(matches) ?? undefined;
  });
  return found;
}

/** The patch that puts back what the given one replaces. */
export function inverse(queryClient: QueryClient, patch: Patch): Patch {
  const current = cachedIssue(queryClient, patch.id);
  const pick = (names: string[]) =>
    Object.fromEntries(
      Object.entries(current ?? {}).filter(([name]) => names.includes(name)),
    ) as Partial<IssueDetail>;
  const issue = pick(Object.keys(patch.issue));
  if (patch.issue.fields) {
    const before = issue.fields ?? {};
    issue.fields = Object.fromEntries(
      Object.keys(patch.issue.fields).map((id) => [id, before[id] ?? null]),
    );
  }
  return { id: patch.id, issue, detail: pick(Object.keys(patch.detail)) };
}

export function patchFromAnswer(answer: Issue | IssueDetail): Patch {
  if (!("description" in answer)) return { id: answer.id, issue: answer, detail: {} };
  const {
    description,
    urls,
    release_ids,
    links,
    children,
    parent,
    pages,
    files,
    watching,
    seconds_spent,
    seconds_taken,
    handover,
    handover_count,
    question,
    plan,
    run,
    run_count,
    stop,
    ...issue
  } = answer;
  const detail = {
    description,
    urls,
    release_ids,
    links,
    children,
    parent,
    pages,
    files,
    watching,
    seconds_spent,
    seconds_taken,
    handover,
    handover_count,
    question,
    plan,
    run,
    run_count,
    stop,
  };
  return { id: answer.id, issue, detail };
}

// What the server says about one issue

const same = (a: unknown, b: unknown) => JSON.stringify(a) === JSON.stringify(b);

/** One filter against one issue. Undefined when it cannot be told without the server. */
type Answer = boolean | undefined;

/** Like the server: any of the values, or with a "!" before the first one none of them. */
function choice(values: readonly string[] | undefined, holds: (value: string) => Answer): Answer {
  if (!values?.length) return true;
  const negated = values[0]?.startsWith("!") ?? false;
  const answers = values.map((value, index) =>
    holds(negated && index === 0 ? value.slice(1) : value),
  );
  const any = answers.includes(true) ? true : answers.includes(undefined) ? undefined : false;
  return any === undefined ? undefined : any !== negated;
}

function inRange(
  day: string | null,
  from?: string,
  to?: string,
  presence?: "none" | "any",
): boolean {
  if (presence && (presence === "none") !== (day === null)) return false;
  if (!from && !to) return true;
  return day !== null && (!from || day >= from) && (!to || day <= to);
}

/** The filters below. A query with any other can only be answered by the server. */
const readable = new Set([
  "project_id",
  "status_id",
  "category",
  "type_id",
  "priority",
  "assignee_id",
  "reporter_id",
  "label_id",
  "sprint_id",
  "parent_id",
  "release_id",
  "due_from",
  "due_to",
  "due_date",
  "start_from",
  "start_to",
  "start_date",
  "standard",
  "ready",
  "blocked",
  "agent_state",
  "archived",
  "deleted",
  "sort",
  "order",
]);

/** Whether an issue belongs into a list, as far as the filters can be read here. */
export function belongs(
  queryClient: QueryClient,
  workspaceId: string,
  query: IssueQuery,
  issue: Issue | IssueDetail,
): Answer {
  const names = Object.entries(query).filter(([, value]) => value !== undefined);
  if (names.some(([name]) => !readable.has(name))) return undefined;

  const project = queryClient
    .getQueryData<Project[]>(keys.projects(workspaceId))
    ?.find((item) => item.id === issue.project_id);
  const category = (): StatusCategory | undefined =>
    project?.statuses.find((status) => status.id === issue.status_id)?.category;
  const sprintState = () =>
    queryClient
      .getQueryData<Sprint[]>(keys.sprints(issue.project_id))
      ?.find((sprint) => sprint.id === issue.sprint_id)?.state;
  const me = queryClient.getQueryData<Account>(keys.account)?.id;
  const is = (own: string | null) => (value: string) =>
    value === "none" ? own === null : value === own;
  const person = (own: string | null) => (value: string) =>
    is(own)(value === "me" ? (me ?? "") : value);

  const isReady = (): Answer => {
    if (issue.assignee_id !== null || issue.blocked) return false;
    if (issue.archived_at !== null) return false;
    // Only whoever takes the issue can add the assignee that a standard asks for.
    if (issue.standard_missing.some((gap) => gap.name !== "assignee_id")) return false;
    const level = project?.types.find((type) => type.id === issue.type_id)?.level;
    const own = category();
    return own === undefined || level === undefined
      ? undefined
      : own === "todo" && level !== "epic";
  };

  const answers: Answer[] = [
    choice([query.project_id ?? []].flat(), (value) => value === issue.project_id),
    Boolean(query.archived) === (issue.archived_at !== null) || Boolean(query.deleted),
    Boolean(query.deleted) === (issue.deleted_at !== null),
    choice(query.status_id, is(issue.status_id)),
    choice(query.category, (value) => {
      const own = category();
      return own === undefined ? undefined : own === value;
    }),
    choice(query.type_id, is(issue.type_id)),
    choice(query.priority, (value) => value === issue.priority),
    choice(query.assignee_id, person(issue.assignee_id)),
    choice(query.reporter_id, person(issue.reporter_id)),
    choice(query.label_id, (value) => issue.label_ids.includes(value)),
    choice(query.sprint_id, (value) => {
      if (value !== "active") return is(issue.sprint_id)(value);
      if (issue.sprint_id === null) return false;
      const state = sprintState();
      return state === undefined ? undefined : state === "active";
    }),
    choice(query.parent_id, is(issue.parent_id)),
    choice(query.release_id, (value) => {
      if (!("release_ids" in issue)) return undefined;
      return value === "none" ? issue.release_ids.length === 0 : issue.release_ids.includes(value);
    }),
    inRange(issue.due_date, query.due_from, query.due_to, query.due_date),
    inRange(issue.start_date, query.start_from, query.start_to, query.start_date),
    query.standard === undefined ||
      (query.standard === "incomplete") === issue.standard_missing.length > 0,
    query.ready === undefined || isReady(),
    query.blocked === undefined || query.blocked === issue.blocked,
    choice(query.agent_state, is(issue.agent_state)),
  ];
  if (answers.includes(false)) return false;
  return answers.includes(undefined) ? undefined : true;
}

/** Byte-wise string order matching SQLite BINARY and PostgreSQL COLLATE "C" for ASCII values. */
const compareText = (a: string, b: string): number => (a < b ? -1 : a > b ? 1 : 0);

const priorityRank: Record<Priority, number> = {
  none: 0,
  low: 1,
  medium: 2,
  high: 3,
  urgent: 4,
};

const defaultOrder: Record<IssueSort, SortOrder> = {
  rank: "asc",
  created: "desc",
  updated: "desc",
  due: "asc",
  priority: "desc",
  title: "asc",
  number: "asc",
};

/** Tie-break order: p.rank, p.id, i.rank, i.id. Undefined when a project rank is missing. */
function comparePlace(
  a: Issue,
  b: Issue,
  projectRanks: ReadonlyMap<string, string> | undefined,
  dir: 1 | -1,
): number | undefined {
  if (a.project_id !== b.project_id) {
    const rankA = projectRanks?.get(a.project_id);
    const rankB = projectRanks?.get(b.project_id);
    if (rankA === undefined || rankB === undefined) return undefined;
    if (rankA !== rankB) return compareText(rankA, rankB) * dir;
    return compareText(a.project_id, b.project_id) * dir;
  }
  if (a.rank !== b.rank) return compareText(a.rank, b.rank) * dir;
  if (a.id !== b.id) return compareText(a.id, b.id) * dir;
  return 0;
}

/**
 * Compares two issues as the server's issueOrder does. Returns undefined when the order cannot be
 * guaranteed in the browser (title under database collation, or missing project rank across projects).
 */
export function compareIssue(
  a: Issue,
  b: Issue,
  sort: IssueSort = "rank",
  order?: SortOrder,
  projectRanks?: ReadonlyMap<string, string>,
): number | undefined {
  const dir: 1 | -1 = (order ?? defaultOrder[sort]) === "desc" ? -1 : 1;
  if (sort === "rank") return comparePlace(a, b, projectRanks, dir);
  if (sort === "title") return undefined;
  let primary = 0;
  if (sort === "due") {
    if (a.due_date === null && b.due_date === null) primary = 0;
    else if (a.due_date === null) return 1;
    else if (b.due_date === null) return -1;
    else primary = compareText(a.due_date, b.due_date) * dir;
  } else if (sort === "created") {
    primary = (a.created_at - b.created_at) * dir;
  } else if (sort === "updated") {
    primary = (a.updated_at - b.updated_at) * dir;
  } else if (sort === "priority") {
    primary = (priorityRank[a.priority] - priorityRank[b.priority]) * dir;
  } else {
    primary = (a.number - b.number) * dir;
  }
  if (primary !== 0) return primary;
  return comparePlace(a, b, projectRanks, 1);
}

/** What a list is sorted by. While it stays the same, the issue keeps its place. */
const sortValues: { [sort in IssueSort]: (issue: Issue) => unknown } = {
  rank: (issue) => issue.rank,
  created: (issue) => issue.created_at,
  updated: (issue) => issue.updated_at,
  due: (issue) => issue.due_date,
  priority: (issue) => issue.priority,
  title: (issue) => issue.title,
  number: (issue) => issue.number,
};

/** The list with the issue as it is now, or undefined when only the server knows the list. */
export function placeInList(
  list: IssueList,
  query: IssueQuery,
  issue: Issue,
  member: Answer,
  projectRanks?: ReadonlyMap<string, string>,
): IssueList | undefined {
  const current = list.items.find((item) => item.id === issue.id);
  if (member === undefined) return undefined;
  if (!member && !current) return list;
  const complete = list.items.length === list.total;
  if (!member) {
    if (!complete) return undefined;
    return { items: list.items.filter((item) => item !== current), total: list.total - 1 };
  }
  const sort = query.sort ?? "rank";
  const stays =
    current &&
    current.project_id === issue.project_id &&
    current.rank === issue.rank &&
    sortValues[sort](current) === sortValues[sort](issue);
  if (stays) {
    if (same(current, issue)) return list;
    return { ...list, items: list.items.map((item) => (item === current ? issue : item)) };
  }
  const items = list.items.filter((item) => item !== current);
  if (items.length === 0) {
    return complete ? { items: [issue], total: 1 } : undefined;
  }
  if (sort === "title") return undefined;
  const compare = (a: Issue, b: Issue) => compareIssue(a, b, sort, query.order, projectRanks);
  if (!complete) {
    if (!current) return undefined;
    const last = items.at(-1);
    const cmpLast = last ? compare(issue, last) : undefined;
    if (cmpLast === undefined || cmpLast >= 0) return undefined;
    if ((query.offset ?? 0) > 0) {
      const first = items[0];
      const cmpFirst = first ? compare(issue, first) : undefined;
      if (cmpFirst === undefined || cmpFirst <= 0) return undefined;
    }
  }
  let before = items.length;
  for (let index = 0; index < items.length; index += 1) {
    const item = items[index];
    if (!item) continue;
    const cmp = compare(item, issue);
    if (cmp === undefined) return undefined;
    if (cmp > 0) {
      before = index;
      break;
    }
  }
  items.splice(before, 0, issue);
  return { items, total: current ? list.total : list.total + 1 };
}

const issueNames = (issue: IssueDetail): Issue => {
  const { issue: base } = patchFromAnswer(issue);
  return base as Issue;
};

/**
 * Puts an issue as the server knows it into everything that is cached. Returns the lists that have
 * to be asked for again, because their filters or their order cannot be worked out here.
 */
function place(queryClient: QueryClient, workspaceId: string, issue: Issue | IssueDetail) {
  const unsure: QueryKey[] = [];
  const base = "description" in issue ? issueNames(issue) : issue;
  const projectRanks = new Map(
    queryClient
      .getQueryData<Project[]>(keys.projects(workspaceId))
      ?.map((item) => [item.id, item.rank]) ?? [],
  );
  // An entry that is ahead was saved after this answer was read, or the server was put back to an
  // older state. It stays, and is asked for again, which tells the two apart.
  const ahead = (held: Issue | null | undefined) => (held?.revision ?? 0) > issue.revision;
  eachList(queryClient, (key, list) => {
    if (key[1] !== workspaceId) return;
    if (ahead(list.items.find((item) => item.id === issue.id))) {
      unsure.push(key);
      return;
    }
    const query = key[2] as IssueQuery;
    const next = placeInList(
      list,
      query,
      base,
      belongs(queryClient, workspaceId, query, issue),
      projectRanks,
    );
    if (!next) unsure.push(key);
    else if (next !== list) patchQueryData(queryClient, key, next);
  });
  // Asked for by its key before it existed, or before this person could see it.
  const byKey = keys.issueByKey(workspaceId, issue.key);
  if (queryClient.getQueryState(byKey)?.status === "error") unsure.push(byKey);
  eachDetail(queryClient, (key, detail) => {
    if (detail.id === issue.id) {
      const whole = "description" in issue;
      // A summary with another revision does not bring the description that belongs to it.
      if (ahead(detail) || (!whole && issue.revision !== detail.revision)) unsure.push(key);
      if (ahead(detail)) return;
      const revision = whole ? issue.revision : detail.revision;
      patchQueryData(queryClient, key, { ...detail, ...issue, revision });
      return;
    }
    const is = (item: Issue | null) => item?.id === issue.id;
    const takes = (item: Issue | null) => is(item) && !ahead(item);
    // It became a child of this issue, or is none any more.
    const child = issue.parent_id === detail.id && issue.deleted_at === null;
    if (child !== detail.children.some(is)) unsure.push(key);
    if (!is(detail.parent) && !detail.children.some(is) && !detail.links.some((l) => is(l.issue))) {
      return;
    }
    patchQueryData(queryClient, key, {
      ...detail,
      children: detail.children.map((item) => (takes(item) ? base : item)),
      parent: takes(detail.parent) ? base : detail.parent,
      links: detail.links.map((link) => (takes(link.issue) ? { ...link, issue: base } : link)),
    });
  });
  // What was changed here and is still on its way stays on screen.
  for (const patch of pending) if (patch.id === issue.id) applyPatch(queryClient, patch);
  return unsure;
}

const writtenBefore = new Map<string, { issue: Issue | IssueDetail; updatedAt?: number }>();

/** Remembers an issue before an optimistic write in this tab, keeping the earliest unconsumed one. */
export function rememberBeforeWrite(id: string, issue: Issue | IssueDetail | undefined) {
  if (!issue || writtenBefore.has(id)) return;
  writtenBefore.set(id, { issue });
}

/** Records the server's updated_at after a write so the matching live message consumes the snapshot. */
export function settleBeforeWrite(id: string, updatedAt: number) {
  const entry = writtenBefore.get(id);
  if (entry) entry.updatedAt = Math.max(entry.updatedAt ?? 0, updatedAt);
}

/** Drops one remembered pre-write snapshot, or all of them when id is omitted. */
export function forgetBeforeWrite(id?: string) {
  if (id === undefined) writtenBefore.clear();
  else writtenBefore.delete(id);
}

/** Returns the pre-write snapshot for an issue, consuming it once the server view catches up. */
export function takeBeforeWrite(id: string, after: IssueDetail): Issue | IssueDetail | undefined {
  const entry = writtenBefore.get(id);
  if (!entry) return undefined;
  if (entry.updatedAt === undefined || after.updated_at >= entry.updatedAt) {
    writtenBefore.delete(id);
  }
  return entry.issue;
}

/** Whether the numbers or next due date shown by projects may have changed. */
function changesProjectCounts(before: Issue | undefined, after: Issue): boolean {
  if (!before) return true;
  if (
    before.project_id !== after.project_id ||
    before.resolved_at !== after.resolved_at ||
    before.archived_at !== after.archived_at ||
    before.deleted_at !== after.deleted_at
  ) {
    return true;
  }
  if (
    before.due_date !== after.due_date &&
    after.resolved_at === null &&
    after.archived_at === null &&
    after.deleted_at === null
  ) {
    return true;
  }
  // finished_recently leaves out epics.
  return (
    before.type_id !== after.type_id && (before.resolved_at !== null || after.resolved_at !== null)
  );
}

/** Whether the counts or points shown by sprints may have changed. */
function changesSprintCounts(before: Issue | undefined, after: Issue): boolean {
  if (!before) return after.sprint_id !== null;
  if (before.sprint_id === null && after.sprint_id === null) return false;
  return (
    before.project_id !== after.project_id ||
    before.sprint_id !== after.sprint_id ||
    before.estimate !== after.estimate ||
    before.resolved_at !== after.resolved_at ||
    before.deleted_at !== after.deleted_at
  );
}

/** Whether the counts shown by releases may have changed. */
function changesReleaseCounts(
  before: Issue | IssueDetail | undefined,
  after: IssueDetail,
): boolean {
  if (!before) return after.release_ids.length > 0;
  if ("release_ids" in before) {
    if (before.release_ids.length === 0 && after.release_ids.length === 0) return false;
    if (!same(before.release_ids, after.release_ids)) return true;
  } else {
    if (before.updated_at === after.updated_at) return false;
    return true;
  }
  return (
    before.project_id !== after.project_id ||
    before.resolved_at !== after.resolved_at ||
    before.deleted_at !== after.deleted_at
  );
}

export interface Placed {
  /** Queries that have to be loaded again. */
  unsure: QueryKey[];
  /** The projects whose project-level counts or next due date may have changed. */
  projects: string[];
  /** The projects whose sprint counts or points may have changed. */
  sprints: string[];
  /** The projects whose release counts may have changed. */
  releases: string[];
  /** An issue that shows less or more now, such as the parent it had before. */
  others: string[];
  /** What the cache held before placing this issue (or the pre-write snapshot if supplied). */
  before?: Issue | IssueDetail;
}

const nothing: Placed = {
  unsure: [],
  projects: [],
  sprints: [],
  releases: [],
  others: [],
};

/**
 * Puts an issue with all that belongs to it into the cache, wherever it is shown. isLatest says
 * whether this is the newest answer about an issue. An older one changes nothing.
 */
export function placeIssue(
  queryClient: QueryClient,
  workspaceId: string,
  issue: IssueDetail,
  isLatest: (id: string) => boolean = () => true,
  beforeOverride?: Issue | IssueDetail,
): Placed {
  if (!isLatest(issue.id)) return nothing;
  const before = beforeOverride ?? cachedIssue(queryClient, issue.id);
  const projects = new Set<string>();
  const sprints = new Set<string>();
  const releases = new Set<string>();
  const addBoth = (target: Set<string>) => {
    target.add(issue.project_id);
    if (before) target.add(before.project_id);
  };
  if (changesProjectCounts(before, issue)) addBoth(projects);
  if (changesSprintCounts(before, issue)) addBoth(sprints);
  if (changesReleaseCounts(before, issue)) addBoth(releases);
  const unsure = place(queryClient, workspaceId, issue);
  const around = [issue.parent, ...issue.children, ...issue.links.map((link) => link.issue)];
  for (const other of around) {
    if (!other || !isLatest(other.id)) continue;
    // It can be newer here than the cache. Its own message finds no difference any more.
    const known = cachedIssue(queryClient, other.id);
    unsure.push(...place(queryClient, workspaceId, other));
    const isKnown = known ?? cachedIssue(queryClient, other.id);
    if (isKnown && changesProjectCounts(known, other)) projects.add(other.project_id);
    if (isKnown && changesSprintCounts(known, other)) sprints.add(other.project_id);
  }
  const parent = before?.parent_id;
  return {
    unsure,
    projects: [...projects],
    sprints: [...sprints],
    releases: [...releases],
    others: parent && parent !== issue.parent_id ? [parent] : [],
    before,
  };
}

/** Takes an issue out of every list it is shown in, before the lists are asked for again. */
export function dropIssue(queryClient: QueryClient, id: string) {
  eachList(queryClient, (key, list) => {
    if ((key[2] as IssueQuery).deleted || !list.items.some((item) => item.id === id)) return;
    const items = list.items.filter((item) => item.id !== id);
    patchQueryData(queryClient, key, { items, total: list.total - 1 });
  });
}
