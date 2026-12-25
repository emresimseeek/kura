import type { FetchQueryOptions, QueryClient, QueryKey } from "@tanstack/react-query";
import { activityQuery, reportQuery } from "@/api/activity";
import { commentsQuery } from "@/api/discussion";
import { flowQuery } from "@/api/flow";
import { projectReposQuery, releaseCodeQuery } from "@/api/git";
import { githubBoxQuery, loadWaiting } from "@/api/github-issues";
import { homeQuery, unreadHereQuery } from "@/api/home";
import { timerQuery } from "@/api/issue-extras";
import { filtersQuery, issueListQuery, pinnedFiltersQuery } from "@/api/issues";
import { labelsQuery } from "@/api/labels";
import { membersQuery, peopleQuery } from "@/api/members";
import { needsYouQuery } from "@/api/needs-you";
import { unreadQuery } from "@/api/notifications";
import { inboxQuery, releasesQuery, sprintsQuery, trashQuery, velocityQuery } from "@/api/planning";
import { canWriteProject, projectQuery, projectsQuery } from "@/api/projects";
import { atHand } from "@/api/query-client";
import { remindersQuery } from "@/api/reminders";
import { checksIssues, projectStandardsQuery } from "@/api/standards";
import type { Account, Issue, IssueList, IssueQuery, Project, Workspace } from "@/api/types";
import { projectUsageQuery } from "@/api/usage";
import { pageQuery, pagesQuery, spacesQuery } from "@/api/wiki";
import { workspacesQuery } from "@/api/workspaces";
import {
  type FilterName,
  filterPlace,
  filtersIn,
  type IssueFilters,
  isPinned,
  remembered,
  withoutOf,
} from "@/features/issues/filter-values";
import { loadIssue } from "@/features/issues/issue-data";
import {
  allDone,
  allQuery,
  allSort,
  backlogWithout,
  boardQuery,
  boardSort,
  boardWithout,
  calendarQuery,
  epicsQuery,
  known,
  listDone,
  listQuery,
  listSort,
  openSprints,
  ownDone,
  ownQuery,
  ownSort,
  ownSorts,
  ownWithout,
  parentsQuery,
  plannedQuery,
  projectSorts,
  waitingQuery,
} from "@/features/issues/views";
import { finishedQuery, nextRelease, releaseIssuesQuery } from "@/features/planning/release-data";
import type { ActivitySearch } from "@/features/planning/search";

// What each screen shows first. The router asks for it together with the code of the screen, on
// hover, focus or touch at the latest with the click. The screens ask with the same queries.

/** Where the screen is, from the address. */
export interface Place {
  client: QueryClient;
  account: Account;
  slug: string;
  projectKey?: string;
  /** The filters in the address. */
  filters?: string;
  /** Leaves alone what is known but stale. The screen loads it again when it opens. */
  onlyMissing?: boolean;
}

interface InWorkspace extends Place {
  workspace: Workspace;
}

interface InProject extends InWorkspace {
  project: Project;
}

/** Data that cannot be had only means that the screen asks for it, and shows the error. */
type Load = Promise<unknown>;

async function inWorkspace(place: Place, load: (place: InWorkspace) => Load): Load {
  const workspaces = await atHand(place.client, workspacesQuery);
  const workspace = workspaces.find((item) => item.slug === place.slug);
  return workspace && load({ ...place, workspace });
}

async function inProject(place: Place, load: (place: InProject) => Load): Load {
  return inWorkspace(place, async (here) => {
    const projects = await atHand(place.client, projectsQuery(here.workspace.id));
    const project = projects.find((item) => item.key === place.projectKey);
    return project && load({ ...here, project });
  });
}

/** Loads all of it, one at a time when loading ahead so it never crowds the active screen. */
async function all({ client, onlyMissing }: Place, ...queries: { queryKey: QueryKey }[]): Load {
  if (onlyMissing) {
    for (const query of queries) {
      if (client.getQueryData(query.queryKey) !== undefined) continue;
      await client.prefetchQuery(query as FetchQueryOptions);
    }
    return;
  }
  // Known data is shown at once, so nobody waits until it is loaded again.
  await Promise.all(
    queries.map((query) => {
      const loading = client.prefetchQuery(query as FetchQueryOptions);
      return client.getQueryData(query.queryKey) === undefined && loading;
    }),
  );
}

function filtersFor(
  { client, account, filters, workspace }: InWorkspace,
  project: Project | null,
  without: readonly FilterName[],
  view?: "all",
): IssueFilters {
  const place = filterPlace(account.id, (project ?? workspace).id, view);
  const last = remembered.get()[place];
  const pins = client.getQueryData(pinnedFiltersQuery(workspace.id).queryKey);
  const text = filters ?? (last && !isPinned(pins, last) ? last : undefined);
  return filtersIn(text, withoutOf(project, without));
}

const lists = (place: InWorkspace, ...queries: IssueQuery[]) =>
  all(place, ...queries.map((query) => issueListQuery(place.workspace.id, query)));

/** The projects of these issues, for the names of their statuses. */
function projectsOf(place: InWorkspace, issues: Issue[]): Load {
  const ids = [...new Set(issues.map((issue) => issue.project_id))];
  return all(place, ...ids.map(projectQuery));
}

// Around the screens

/** The sidebar and what every screen needs to show names. */
export const workspaceData = (place: Place) =>
  inWorkspace(place, (here) => {
    const { id } = here.workspace;
    return all(
      here,
      projectsQuery(id),
      membersQuery(id),
      peopleQuery(id),
      labelsQuery(id),
      filtersQuery(id),
      pinnedFiltersQuery(id),
      unreadQuery,
      remindersQuery(),
      needsYouQuery(id),
      timerQuery(),
    );
  });

export const projectData = (place: Place) =>
  inProject(place, (here) => {
    const { id, sprints_enabled } = here.project;
    const epics = epicsQuery(here.project);
    return Promise.all([
      all(here, projectQuery(id), releasesQuery(id)),
      sprints_enabled && all(here, sprintsQuery(id)),
      epics && lists(here, epics),
    ]);
  });

// Screens of a project

const views = {
  board: (place) => {
    const { project } = place;
    const filters = filtersFor(place, project, boardWithout(project));
    return lists(place, boardQuery(project, filters, known(boardSort.get(), projectSorts)));
  },
  list: async (place) => {
    const { project } = place;
    const sort = known(listSort.get(), projectSorts);
    const filters = filtersFor(place, project, []);
    const list = lists(place, listQuery(project, filters, { sort, done: listDone.get() }));
    if (place.onlyMissing) {
      await list;
      await waitingAbove(place);
      return;
    }
    return Promise.all([list, waitingAbove(place)]);
  },
  backlog: async (place) => {
    const { client, project } = place;
    const filters = filtersFor(place, project, backlogWithout);
    const waiting = lists(place, waitingQuery(project, filters));
    if (project.sprints_enabled) {
      const open = openSprints(await atHand(client, sprintsQuery(project.id)));
      if (open.length > 0) await lists(place, plannedQuery(project, filters, open));
    }
    return Promise.all([waiting, waitingAbove(place)]);
  },
  fromGitHub: ({ client, project }) =>
    client.prefetchInfiniteQuery(githubBoxQuery(project.id, "waiting")),
  calendar: (place) => {
    const { project } = place;
    return lists(place, calendarQuery(project, filtersFor(place, project, [])));
  },
  timeline: (place) => {
    const { project } = place;
    return lists(place, calendarQuery(project, filtersFor(place, project, [])));
  },
  sprints: (place) => all(place, sprintsQuery(place.project.id)),
  releases: async (place) => {
    const { id } = place.project;
    const code = releaseCode(place);
    const next = nextRelease(await atHand(place.client, releasesQuery(id)));
    return Promise.all([
      lists(place, finishedQuery(id), ...(next ? [releaseIssuesQuery(id, next.id)] : [])),
      code(next?.id),
    ]);
  },
  reports: (place) => {
    const { id, sprints_enabled } = place.project;
    return Promise.all([
      all(place, flowQuery(id), projectUsageQuery(id)),
      sprints_enabled && all(place, sprintsQuery(id), velocityQuery(id)),
    ]);
  },
  wiki: async (place) => {
    const { space_id } = await atHand(place.client, projectQuery(place.project.id));
    return all(place, spacesQuery(place.workspace.id), pagesQuery(space_id, true));
  },
} satisfies Record<string, (place: InProject) => Load>;

/** The line that something from GitHub waits comes with the list below it, not after it. */
const waitingAbove = ({ client, project }: InProject): Load =>
  canWriteProject(project) ? loadWaiting(client, project.id).catch(() => {}) : Promise.resolve();

/** Asks for the code of a release, or for what came since the last, where there is a repository. */
function releaseCode(place: InProject): (id: string | undefined) => Load {
  const { client, project } = place;
  const repos = atHand(client, projectReposQuery(project.id)).catch(() => []);
  return async (id) => {
    if (!(await repos).some((repo) => repo.follows_releases)) return;
    return all(place, releaseCodeQuery(project.id, id));
  };
}

/** The page of one release: its issues and code, and the finished issues that are in none. */
export const releaseData = (place: Place, id: string) =>
  inProject(place, (here) =>
    Promise.all([
      releaseCode(here)(id),
      all(here, releasesQuery(here.project.id)),
      lists(here, releaseIssuesQuery(here.project.id, id), finishedQuery(here.project.id)),
    ]),
  );

export type ProjectView = keyof typeof views;

export const viewData = (view: ProjectView, place: Place) => inProject(place, views[view]);

/** Lists larger than this are loaded when asked for, not ahead of that. */
const mostAhead = 1_000;

function hasLargeCachedList(client: QueryClient, workspaceId: string, projectId: string): boolean {
  for (const [key, data] of client.getQueriesData<IssueList>({
    queryKey: ["issues", workspaceId],
  })) {
    if (key.length !== 3 || !data || !("total" in data)) continue;
    const query = key[2] as IssueQuery;
    if (query.project_id === projectId && data.total > mostAhead) return true;
  }
  return false;
}

/**
 * Loads what the other screens of a project show, one after another, so that it never stands in the
 * way of what the person does. The views follow in the order of the sidebar.
 */
export const dataAhead = (place: Place, pause: () => Promise<void>) =>
  inProject(place, async (here) => {
    const { client, project } = here;
    const total = project.issue_count;
    const open = Math.max(0, project.issue_count - project.done_count);
    const sprints = project.sprints_enabled
      ? await atHand(client, sprintsQuery(project.id)).catch(() => [])
      : [];
    const openSprintList = openSprints(sprints);
    const activeSprint = openSprintList.find((sprint) => sprint.state === "active");
    const openSprintsTotal = openSprintList.reduce((sum, sprint) => sum + sprint.issue_count, 0);
    const projectLarge = () => hasLargeCachedList(client, here.workspace.id, project.id);

    if (
      project.sprints_enabled ? (activeSprint?.issue_count ?? 0) <= mostAhead : total <= mostAhead
    ) {
      await pause();
      await views.board(here).catch(() => {});
    }
    if ((listDone.get() ? total : open) <= mostAhead && !projectLarge()) {
      await pause();
      await views.list(here).catch(() => {});
    }
    const backlogFilters = filtersFor(here, project, backlogWithout);
    const loadWaiting = open <= mostAhead && !projectLarge();
    const loadPlanned =
      project.sprints_enabled && openSprintList.length > 0 && openSprintsTotal <= mostAhead;
    if (loadWaiting) {
      await pause();
      await lists(here, waitingQuery(project, backlogFilters)).catch(() => {});
    }
    if (loadPlanned) {
      await pause();
      await lists(here, plannedQuery(project, backlogFilters, openSprintList)).catch(() => {});
    }
    if (loadWaiting || loadPlanned) {
      await pause();
      await waitingAbove(here);
    }
    if (total <= mostAhead && !projectLarge()) {
      await pause();
      await views.timeline(here).catch(() => {});
      await pause();
      await views.calendar(here).catch(() => {});
    }
    if (project.sprints_enabled) {
      await pause();
      await views.sprints(here).catch(() => {});
    }
    await pause();
    await views.reports(here).catch(() => {});
    await pause();
    await views.wiki(here).catch(() => {});
    if (
      total <= mostAhead &&
      !projectLarge() &&
      project.types.some((type) => type.level === "subtask")
    ) {
      await pause();
      await lists(here, parentsQuery(project)).catch(() => {});
    }
    if (checksIssues(project)) {
      await pause();
      await all(here, projectStandardsQuery(project.id)).catch(() => {});
    }
    await pause();
    await workspaceViews.home(here).catch(() => {});

    const projects = (await atHand(client, projectsQuery(here.workspace.id))).filter(
      (item) => !item.archived_at,
    );
    const workspaceTotal = projects.reduce((sum, item) => sum + item.issue_count, 0);
    const workspaceOpen = projects.reduce(
      (sum, item) => sum + Math.max(0, item.issue_count - item.done_count),
      0,
    );
    if ((ownDone.get() ? workspaceTotal : workspaceOpen) <= mostAhead) {
      await pause();
      await workspaceViews.myIssues(here).catch(() => {});
    }
    if ((allDone.get() ? workspaceTotal : workspaceOpen) <= mostAhead) {
      await pause();
      await workspaceViews.allIssues(here).catch(() => {});
    }
    await pause();
    await workspaceViews.inbox(here).catch(() => {});
  });

// Screens of a workspace

/** The filter for standards makes no sense where no project has them. */
async function withoutStandards(place: InWorkspace): Promise<readonly FilterName[]> {
  const projects = await atHand(place.client, projectsQuery(place.workspace.id));
  const used = projects.some((item) => !item.archived_at && checksIssues(item));
  return used ? [] : ["standard"];
}

const workspaceViews = {
  home: async (place) => {
    const unread = all(place, unreadHereQuery(place.workspace.id));
    const home = await atHand(place.client, homeQuery(place.workspace.id));
    await projectsOf(place, [...home.next, ...home.this_week]);
    return unread;
  },
  myIssues: async (place) => {
    const without = [...ownWithout, ...(await withoutStandards(place))];
    const sort = known(ownSort.get(), ownSorts);
    const query = ownQuery(filtersFor(place, null, without), { sort, done: ownDone.get() });
    const own = await atHand(place.client, issueListQuery(place.workspace.id, query));
    return projectsOf(place, own.items);
  },
  allIssues: async (place) => {
    const filters = filtersFor(place, null, await withoutStandards(place), "all");
    const query = allQuery(filters, { sort: known(allSort.get(), ownSorts), done: allDone.get() });
    const found = await atHand(place.client, issueListQuery(place.workspace.id, query));
    return projectsOf(place, found.items);
  },
  inbox: ({ client }) => client.prefetchInfiniteQuery(inboxQuery({ unread: false })),
  trash: (place) => all(place, trashQuery(place.workspace.id), spacesQuery(place.workspace.id)),
  wiki: async (place) => {
    const spaces = await atHand(place.client, spacesQuery(place.workspace.id));
    const shared = spaces.find((space) => space.project_id === null);
    return shared && all(place, pagesQuery(shared.id, true));
  },
} satisfies Record<string, (place: InWorkspace) => Load>;

export type WorkspaceView = keyof typeof workspaceViews;

export const workspaceViewData = (view: WorkspaceView, place: Place) =>
  inWorkspace(place, workspaceViews[view]);

export const activityData = (place: Place, { view, project, person, since }: ActivitySearch) =>
  inWorkspace(place, ({ client, workspace }) =>
    view === "all"
      ? client.prefetchInfiniteQuery(activityQuery(workspace.id, project, person))
      : client.prefetchQuery(
          reportQuery(workspace.id, since ?? "visit", { project_id: project, person_id: person }),
        ),
  );

export const pageData = (place: Place, id: string) =>
  all(place, pageQuery(id), commentsQuery({ kind: "page", id }));

/** An issue with its project, comments and time. ref is an ID or a key. */
export const issueData = (place: Place, ref: string) =>
  inWorkspace(place, ({ client, workspace }) => loadIssue(client, workspace.id, ref));
