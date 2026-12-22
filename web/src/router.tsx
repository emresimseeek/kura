import type { QueryClient } from "@tanstack/react-query";
import {
  createRootRouteWithContext,
  createRoute,
  createRouter,
  type ErrorComponentProps,
  lazyRouteComponent,
  notFound,
  Outlet,
  type RouteComponent,
  type RouterHistory,
  redirect,
  useRouter,
} from "@tanstack/react-router";
import type { ReactNode } from "react";
import { accountQuery } from "@/api/account";
import { ApiError, isApiError } from "@/api/client";
import { instanceQuery } from "@/api/instance";
import { atHand, queryClient } from "@/api/query-client";
import { markedAccount } from "@/api/session";
import type { Account } from "@/api/types";
import { workspacesQuery } from "@/api/workspaces";
import { isOwnPath } from "@/components/editor/references";
import { ErrorState } from "@/components/error-state";
import { Spinner } from "@/components/ui/spinner";
import { loadIssuePanel } from "@/features/issues/lazy";
import { type IssueSearch, parseIssueSearch } from "@/features/issues/search";
import { parsePlanningSearch } from "@/features/planning/search";
import { LiveUpdates } from "@/features/shell/live-updates";
import { NotFound } from "@/features/shell/not-found";
import { lastWorkspace } from "@/features/shell/scope";
import {
  activityData,
  issueData,
  type Place,
  type ProjectView,
  pageData,
  projectData,
  releaseData,
  viewData,
  type WorkspaceView,
  workspaceData,
  workspaceViewData,
} from "./first-data";

/** Loads a screen when it is first opened. The fixed type keeps screens out of the router's type. */
function screen(load: () => Promise<{ default: () => ReactNode }>): RouteComponent {
  return lazyRouteComponent(load);
}

const text = (value: unknown) => (typeof value === "string" && value ? value : undefined);

/** Only paths on this site, so a crafted sign-in link cannot lead somewhere else. */
export function safePath(value: unknown): string | undefined {
  const path = text(value);
  return path && isOwnPath(path) ? path : undefined;
}

/** How long the screen before stays when the next one has nothing to show yet. */
const holdTime = 250;

interface LoaderContext {
  context: { queryClient: QueryClient; account: Account };
  params: object;
  location: { search: object };
}

/** What the address says about the screen. */
interface Address extends IssueSearch {
  slug?: string;
  projectKey?: string;
  key?: string;
  pageId?: string;
  releaseId?: string;
  project?: string;
}

/**
 * Loads what a screen shows first, before it opens. After a moment it opens anyway and shows that
 * it loads. A failure is shown by the screen, which asks again.
 */
async function first(
  { context, params, location }: LoaderContext,
  load: (place: Place, address: Address) => unknown,
): Promise<void> {
  const search = location.search as Record<string, unknown>;
  const address: Address = {
    ...params,
    ...parseIssueSearch(search),
    project: text(search.project),
  };
  const { slug = "", projectKey, filters } = address;
  const { queryClient: client, account } = context;
  const place = { client, account, slug, projectKey, filters };
  const loading = Promise.resolve(load(place, address)).catch(() => {});
  await Promise.race([loading, new Promise((resolve) => setTimeout(resolve, holdTime))]);
}

const view = (from: LoaderContext, name: ProjectView) =>
  first(from, (place) => viewData(name, place));
const workspaceView = (from: LoaderContext, name: WorkspaceView) =>
  first(from, (place) => workspaceViewData(name, place));

/** The account, or null without a session. */
async function loadAccount(client: QueryClient): Promise<Account | null> {
  try {
    return await atHand(client, accountQuery);
  } catch (error) {
    if (isApiError(error, "unauthenticated")) return null;
    throw error;
  }
}

const rootRoute = createRootRouteWithContext<{ queryClient: QueryClient }>()({
  component: Outlet,
  beforeLoad: async ({ context, location }) => {
    const { queryClient } = context;
    // Someone is signed in, so these are needed next. Asked for together, not one after another.
    if (markedAccount()) {
      atHand(queryClient, accountQuery).catch(() => {});
      atHand(queryClient, workspacesQuery).catch(() => {});
    }
    const instance = await atHand(queryClient, instanceQuery);
    const atSetup = location.pathname === "/setup";
    if (instance.needs_setup && !atSetup) throw redirect({ to: "/setup" });
    if (!instance.needs_setup && atSetup) throw redirect({ to: "/" });
  },
});

// Without a session

const setupRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/setup",
  component: screen(() => import("@/features/auth/routes/setup")),
});

const inviteRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/invite/$token",
  component: screen(() => import("@/features/auth/routes/invite")),
});

const resetPasswordRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/reset-password",
  validateSearch: (search): { token?: string } => ({ token: text(search.token) }),
  component: screen(() => import("@/features/auth/routes/reset-password")),
});

const verifyEmailRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/verify-email",
  validateSearch: (search): { token?: string } => ({ token: text(search.token) }),
  component: screen(() => import("@/features/auth/routes/verify-email")),
});

/** Screens that make no sense with a session. */
const guestRoute = createRoute({
  getParentRoute: () => rootRoute,
  id: "guest",
  validateSearch: (search): { redirect?: string; invite?: string; error?: string } => ({
    redirect: safePath(search.redirect),
    invite: text(search.invite),
    error: text(search.error),
  }),
  beforeLoad: async ({ context, search }) => {
    const account = await loadAccount(context.queryClient);
    if (account) throw redirect({ href: search.redirect ?? "/" });
  },
});

const signInRoute = createRoute({
  getParentRoute: () => guestRoute,
  path: "/sign-in",
  component: screen(() => import("@/features/auth/routes/sign-in")),
});

const registerRoute = createRoute({
  getParentRoute: () => guestRoute,
  path: "/register",
  component: screen(() => import("@/features/auth/routes/register")),
});

const forgotPasswordRoute = createRoute({
  getParentRoute: () => guestRoute,
  path: "/forgot-password",
  component: screen(() => import("@/features/auth/routes/forgot-password")),
});

/** A public project. Readable by everyone, signed in or not. */
const publicProjectRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/public/$projectId",
  validateSearch: (search): { view?: "list"; issue?: string } => ({
    view: search.view === "list" ? "list" : undefined,
    issue: text(search.issue),
  }),
  component: screen(() => import("@/features/planning/routes/public-project")),
});

// With a session

const accountRoute = createRoute({
  getParentRoute: () => rootRoute,
  id: "account",
  component: LiveUpdates,
  beforeLoad: async ({ context, location }) => {
    const account = await loadAccount(context.queryClient);
    if (!account) {
      const target = location.href === "/" ? undefined : location.href;
      throw redirect({ to: "/sign-in", search: { redirect: target } });
    }
    return { account };
  },
});

const startRoute = createRoute({
  getParentRoute: () => accountRoute,
  path: "/",
  beforeLoad: async ({ context }) => {
    const workspaces = await atHand(context.queryClient, workspacesQuery);
    const last = workspaces.find((workspace) => workspace.slug === lastWorkspace.get());
    const workspace = last ?? workspaces[0];
    if (workspace) throw redirect({ to: "/w/$slug", params: { slug: workspace.slug } });
  },
  component: screen(() => import("@/features/shell/routes/start")),
});

const userRoute = createRoute({
  getParentRoute: () => accountRoute,
  path: "/u/$id",
  component: screen(() => import("@/features/shell/routes/user")),
});

/** Where links to issues lead that name no workspace, such as those in mails. */
const issueLinkRoute = createRoute({
  getParentRoute: () => accountRoute,
  path: "/i/$ref",
  component: screen(() => import("@/features/shell/routes/issue-link")),
});

const pageLinkRoute = createRoute({
  getParentRoute: () => accountRoute,
  path: "/p/$id",
  component: screen(() => import("@/features/wiki/routes/page-link")),
});

const workspaceRoute = createRoute({
  getParentRoute: () => accountRoute,
  path: "/w/$slug",
  validateSearch: parseIssueSearch,
  loader: (from) =>
    first(from, (place, { issue }) => {
      if (issue) void loadIssuePanel();
      return Promise.all([workspaceData(place), issue && issueData(place, issue)]);
    }),
  component: screen(() => import("@/features/shell/workspace-layout")),
});

const workspaceHomeRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "/",
  loader: (from) => workspaceView(from, "home"),
  component: screen(() => import("@/features/planning/routes/home")),
});

const projectsRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "/projects",
  component: screen(() => import("@/features/shell/routes/workspace-home")),
});

const inboxRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "/inbox",
  loader: (from) => workspaceView(from, "inbox"),
  component: screen(() => import("@/features/planning/routes/inbox")),
});

const myIssuesRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "/my-issues",
  loader: (from) => workspaceView(from, "myIssues"),
  component: screen(() => import("@/features/issues/routes/my-issues")),
});

const allIssuesRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "/issues",
  loader: (from) => workspaceView(from, "allIssues"),
  component: screen(() => import("@/features/issues/routes/all-issues")),
});

const searchRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "/search",
  validateSearch: parsePlanningSearch,
  component: screen(() => import("@/features/planning/routes/search")),
});

const activityRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "/activity",
  validateSearch: (search): { project?: string } => ({ project: text(search.project) }),
  loader: (from) => first(from, (place, { project }) => activityData(place, project)),
  component: screen(() => import("@/features/planning/routes/activity")),
});

const trashRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "/trash",
  loader: (from) => workspaceView(from, "trash"),
  component: screen(() => import("@/features/planning/routes/trash")),
});

const issueRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "/issue/$key",
  loader: (from) => first(from, (place, { key = "" }) => issueData(place, key)),
  component: screen(() => import("@/features/issues/routes/issue")),
});

const workspaceWikiRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "/wiki/{-$pageId}",
  loader: (from) =>
    first(from, (place, { pageId }) =>
      Promise.all([workspaceViewData("wiki", place), pageId && pageData(place, pageId)]),
    ),
  component: screen(() => import("@/features/wiki/routes/wiki")),
});

const projectRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "/p/$projectKey",
  beforeLoad: ({ params, location }) => {
    // Keys are upper case. A link typed by hand may not be.
    const key = params.projectKey.toUpperCase();
    if (key === params.projectKey) return;
    throw redirect({ href: location.href.replace(`/p/${params.projectKey}`, `/p/${key}`) });
  },
  loader: (from) => first(from, projectData),
  component: screen(() => import("@/features/shell/project-layout")),
});

const projectHomeRoute = createRoute({
  getParentRoute: () => projectRoute,
  path: "/",
  beforeLoad: ({ context, params, search }) => {
    const to = `/w/$slug/p/$projectKey/${context.account.project_view}` as const;
    throw redirect({ to, params, search, replace: true });
  },
});

const boardRoute = createRoute({
  getParentRoute: () => projectRoute,
  path: "/board",
  loader: (from) => view(from, "board"),
  component: screen(() => import("@/features/issues/routes/board")),
});

const listRoute = createRoute({
  getParentRoute: () => projectRoute,
  path: "/list",
  loader: (from) => view(from, "list"),
  component: screen(() => import("@/features/issues/routes/list")),
});

const backlogRoute = createRoute({
  getParentRoute: () => projectRoute,
  path: "/backlog",
  loader: (from) => view(from, "backlog"),
  component: screen(() => import("@/features/issues/routes/backlog")),
});

const calendarRoute = createRoute({
  getParentRoute: () => projectRoute,
  path: "/calendar",
  loader: (from) => view(from, "calendar"),
  component: screen(() => import("@/features/planning/routes/calendar")),
});

const timelineRoute = createRoute({
  getParentRoute: () => projectRoute,
  path: "/timeline",
  loader: (from) => view(from, "timeline"),
  component: screen(() => import("@/features/planning/routes/timeline")),
});

const sprintsRoute = createRoute({
  getParentRoute: () => projectRoute,
  path: "/sprints",
  loader: (from) => view(from, "sprints"),
  component: screen(() => import("@/features/planning/routes/sprints")),
});

const releasesRoute = createRoute({
  getParentRoute: () => projectRoute,
  path: "/releases",
  loader: (from) => view(from, "releases"),
  component: screen(() => import("@/features/planning/routes/releases")),
});

const releaseRoute = createRoute({
  getParentRoute: () => projectRoute,
  path: "/releases/$releaseId",
  loader: (from) => first(from, (place, { releaseId = "" }) => releaseData(place, releaseId)),
  component: screen(() => import("@/features/planning/routes/release")),
});

const reportsRoute = createRoute({
  getParentRoute: () => projectRoute,
  path: "/reports",
  loader: (from) => view(from, "reports"),
  component: screen(() => import("@/features/planning/routes/reports")),
});

const projectWikiRoute = createRoute({
  getParentRoute: () => projectRoute,
  path: "/wiki/{-$pageId}",
  loader: (from) =>
    first(from, (place, { pageId }) =>
      Promise.all([viewData("wiki", place), pageId && pageData(place, pageId)]),
    ),
  component: screen(() => import("@/features/wiki/routes/wiki")),
});

// Settings

const settingsRoute = createRoute({
  getParentRoute: () => accountRoute,
  path: "/settings",
  component: screen(() => import("@/features/settings/layout")),
});

const settingsHomeRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: "/",
  beforeLoad: () => {
    throw redirect({ to: "/settings/profile" });
  },
});

const profileRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: "/profile",
  component: screen(() => import("@/features/settings/routes/profile")),
});

const preferencesRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: "/preferences",
  component: screen(() => import("@/features/settings/routes/preferences")),
});

const notificationsRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: "/notifications",
  component: screen(() => import("@/features/settings/routes/notifications")),
});

const securityRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: "/security",
  component: screen(() => import("@/features/settings/routes/security")),
});

/** The address the server links to after sign-in with a provider. */
const accountSecurityRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: "/account/security",
  beforeLoad: ({ location }) => {
    throw redirect({ href: `/settings/security${location.searchStr}`, replace: true });
  },
});

const calendarFeedRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: "/calendar",
  component: screen(() => import("@/features/settings/routes/calendar-feed")),
});

const apiKeysRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: "/api-keys",
  validateSearch: (search): { of?: string } => ({ of: text(search.of) }),
  component: screen(() => import("@/features/settings/routes/api-keys")),
});

const apiKeyRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: "/api-keys/$keyId",
  component: screen(() => import("@/features/settings/routes/api-key")),
});

const workspaceSettingsRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: "/w/$slug",
  loader: (from) => first(from, workspaceData),
  component: screen(() => import("@/features/settings/workspace-scope")),
});

const workspaceGeneralRoute = createRoute({
  getParentRoute: () => workspaceSettingsRoute,
  path: "/general",
  component: screen(() => import("@/features/settings/routes/workspace-general")),
});

const workspaceMembersRoute = createRoute({
  getParentRoute: () => workspaceSettingsRoute,
  path: "/members",
  component: screen(() => import("@/features/settings/routes/workspace-members")),
});

const workspaceAgentsRoute = createRoute({
  getParentRoute: () => workspaceSettingsRoute,
  path: "/agents",
  component: screen(() => import("@/features/settings/routes/workspace-agents")),
});

const workspaceLabelsRoute = createRoute({
  getParentRoute: () => workspaceSettingsRoute,
  path: "/labels",
  component: screen(() => import("@/features/settings/routes/workspace-labels")),
});

const workspaceStandardsRoute = createRoute({
  getParentRoute: () => workspaceSettingsRoute,
  path: "/standards",
  component: screen(() => import("@/features/settings/routes/workspace-standards")),
});

const workspaceTemplatesRoute = createRoute({
  getParentRoute: () => workspaceSettingsRoute,
  path: "/templates",
  component: screen(() => import("@/features/settings/routes/workspace-templates")),
});

const workspaceTransferRoute = createRoute({
  getParentRoute: () => workspaceSettingsRoute,
  path: "/transfer",
  component: screen(() => import("@/features/settings/routes/workspace-transfer")),
});

const projectSettingsRoute = createRoute({
  getParentRoute: () => workspaceSettingsRoute,
  path: "/p/$projectKey",
  loader: (from) => first(from, projectData),
  component: screen(() => import("@/features/shell/project-layout")),
});

const projectGeneralRoute = createRoute({
  getParentRoute: () => projectSettingsRoute,
  path: "/general",
  component: screen(() => import("@/features/settings/routes/project-general")),
});

const projectAccessRoute = createRoute({
  getParentRoute: () => projectSettingsRoute,
  path: "/access",
  component: screen(() => import("@/features/settings/routes/project-access")),
});

const projectAgentsRoute = createRoute({
  getParentRoute: () => projectSettingsRoute,
  path: "/agents",
  component: screen(() => import("@/features/settings/routes/project-agents")),
});

const projectWorkflowRoute = createRoute({
  getParentRoute: () => projectSettingsRoute,
  path: "/workflow",
  component: screen(() => import("@/features/settings/routes/project-workflow")),
});

const projectTransitionsRoute = createRoute({
  getParentRoute: () => projectSettingsRoute,
  path: "/transitions",
  component: screen(() => import("@/features/settings/routes/project-transitions")),
});

const projectFieldsRoute = createRoute({
  getParentRoute: () => projectSettingsRoute,
  path: "/fields",
  component: screen(() => import("@/features/settings/routes/project-fields")),
});

const projectStandardsRoute = createRoute({
  getParentRoute: () => projectSettingsRoute,
  path: "/standards",
  component: screen(() => import("@/features/settings/routes/project-standards")),
});

const projectSprintsRoute = createRoute({
  getParentRoute: () => projectSettingsRoute,
  path: "/sprints",
  component: screen(() => import("@/features/settings/routes/project-sprints")),
});

const projectReleasesRoute = createRoute({
  getParentRoute: () => projectSettingsRoute,
  path: "/releases",
  component: screen(() => import("@/features/settings/routes/project-releases")),
});

const adminRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: "/admin",
  beforeLoad: ({ context }) => {
    if (!context.account.is_admin) throw notFound();
  },
});

const adminOverviewRoute = createRoute({
  getParentRoute: () => adminRoute,
  path: "/overview",
  component: screen(() => import("@/features/settings/routes/admin-overview")),
});

const adminUsersRoute = createRoute({
  getParentRoute: () => adminRoute,
  path: "/users",
  component: screen(() => import("@/features/settings/routes/admin-users")),
});

const adminWorkspacesRoute = createRoute({
  getParentRoute: () => adminRoute,
  path: "/workspaces",
  component: screen(() => import("@/features/settings/routes/admin-workspaces")),
});

const adminAuditRoute = createRoute({
  getParentRoute: () => adminRoute,
  path: "/audit",
  component: screen(() => import("@/features/settings/routes/admin-audit")),
});

const adminSystemRoute = createRoute({
  getParentRoute: () => adminRoute,
  path: "/system",
  component: screen(() => import("@/features/settings/routes/admin-system")),
});

const adminSettingsRoute = createRoute({
  getParentRoute: () => adminRoute,
  path: "/settings",
  component: screen(() => import("@/features/settings/routes/admin-settings")),
});

const adminWebhooksRoute = createRoute({
  getParentRoute: () => adminRoute,
  path: "/webhooks",
  component: screen(() => import("@/features/settings/routes/admin-webhooks")),
});

const routeTree = rootRoute.addChildren([
  setupRoute,
  inviteRoute,
  resetPasswordRoute,
  verifyEmailRoute,
  publicProjectRoute,
  guestRoute.addChildren([signInRoute, registerRoute, forgotPasswordRoute]),
  accountRoute.addChildren([
    startRoute,
    userRoute,
    issueLinkRoute,
    pageLinkRoute,
    workspaceRoute.addChildren([
      workspaceHomeRoute,
      projectsRoute,
      inboxRoute,
      myIssuesRoute,
      allIssuesRoute,
      searchRoute,
      activityRoute,
      trashRoute,
      issueRoute,
      workspaceWikiRoute,
      projectRoute.addChildren([
        projectHomeRoute,
        boardRoute,
        listRoute,
        backlogRoute,
        calendarRoute,
        timelineRoute,
        sprintsRoute,
        releasesRoute,
        releaseRoute,
        reportsRoute,
        projectWikiRoute,
      ]),
    ]),
    settingsRoute.addChildren([
      settingsHomeRoute,
      profileRoute,
      preferencesRoute,
      notificationsRoute,
      securityRoute,
      apiKeysRoute,
      apiKeyRoute,
      calendarFeedRoute,
      accountSecurityRoute,
      workspaceSettingsRoute.addChildren([
        workspaceGeneralRoute,
        workspaceMembersRoute,
        workspaceAgentsRoute,
        workspaceLabelsRoute,
        workspaceStandardsRoute,
        workspaceTemplatesRoute,
        workspaceTransferRoute,
        projectSettingsRoute.addChildren([
          projectGeneralRoute,
          projectAccessRoute,
          projectAgentsRoute,
          projectWorkflowRoute,
          projectTransitionsRoute,
          projectFieldsRoute,
          projectStandardsRoute,
          projectSprintsRoute,
          projectReleasesRoute,
        ]),
      ]),
      adminRoute.addChildren([
        adminOverviewRoute,
        adminUsersRoute,
        adminWorkspacesRoute,
        adminAuditRoute,
        adminSystemRoute,
        adminSettingsRoute,
        adminWebhooksRoute,
      ]),
    ]),
  ]),
]);

function RouteError({ error, reset }: ErrorComponentProps) {
  const current = useRouter();
  const retry = () => {
    // A script that failed to load stays failed until the page is loaded again.
    if (!(error instanceof ApiError)) {
      window.location.reload();
      return;
    }
    reset();
    void current.invalidate();
  };
  return <ErrorState error={error} onRetry={retry} />;
}

/** Tests pass their own cache and a history in memory. */
export function createAppRouter(client: QueryClient, history?: RouterHistory) {
  return createRouter({
    routeTree,
    history,
    context: { queryClient: client },
    defaultPreload: "intent",
    // The cache of the queries knows what is fresh.
    defaultPreloadStaleTime: 0,
    defaultPendingMs: 300,
    defaultPendingMinMs: 300,
    defaultPendingComponent: () => (
      <div className="flex min-h-40 items-center justify-center">
        <Spinner className="text-muted-foreground" />
      </div>
    ),
    defaultErrorComponent: RouteError,
    defaultNotFoundComponent: NotFound,
  });
}

export const router = createAppRouter(queryClient);

declare module "@tanstack/react-router" {
  interface Register {
    router: typeof router;
  }
}
