import type { QueryClient } from "@tanstack/react-query";
import {
  createRootRouteWithContext,
  createRoute,
  createRouter,
  type ErrorComponentProps,
  notFound,
  Outlet,
  type RouteComponent,
  type RouterHistory,
  redirect,
  useRouter,
} from "@tanstack/react-router";
import type { ComponentType, ReactNode } from "react";
import { accountQuery } from "@/api/account";
import { isApiError } from "@/api/client";
import { instanceQuery } from "@/api/instance";
import { atHand, queryClient } from "@/api/query-client";
import { markedAccount } from "@/api/session";
import type { Account } from "@/api/types";
import { workspacesQuery } from "@/api/workspaces";
import { isOwnPath } from "@/components/editor/references";
import { ErrorState } from "@/components/error-state";
import { retryFailed } from "@/components/part-boundary";
import { parseAgentsSearch } from "@/features/agents/search";
import { AgentsScreenSkeleton } from "@/features/agents/skeletons";
import { takeReturnPath } from "@/features/auth/return-path";
import {
  ForgotPasswordScreenSkeleton,
  InviteScreenSkeleton,
  OAuthAuthorizeScreenSkeleton,
  RegisterScreenSkeleton,
  ResetPasswordScreenSkeleton,
  SetupScreenSkeleton,
  SignInScreenSkeleton,
  VerifyEmailScreenSkeleton,
} from "@/features/auth/skeletons";
import { ConversationsScreenSkeleton } from "@/features/conversations/skeletons";
import { FromGitHubScreenSkeleton } from "@/features/github-issues/skeletons";
import { loadIssuePanel } from "@/features/issues/lazy";
import { parseNewIssueLink } from "@/features/issues/new-link";
import { type IssueSearch, parseIssueSearch } from "@/features/issues/search";
import {
  AllIssuesScreenSkeleton,
  BacklogScreenSkeleton,
  BoardScreenSkeleton,
  IssuePageScreenSkeleton,
  ListScreenSkeleton,
  MyIssuesScreenSkeleton,
  NeedsYouScreenSkeleton,
} from "@/features/issues/skeletons";
import { parseActivitySearch, parsePlanningSearch } from "@/features/planning/search";
import {
  ActivityScreenSkeleton,
  CalendarScreenSkeleton,
  HomeScreenSkeleton,
  InboxScreenSkeleton,
  PublicProjectScreenSkeleton,
  ReleaseScreenSkeleton,
  ReleasesScreenSkeleton,
  ReportsScreenSkeleton,
  SearchScreenSkeleton,
  SprintsScreenSkeleton,
  TrashScreenSkeleton,
} from "@/features/planning/skeletons";
import { TimelineScreenSkeleton } from "@/features/planning/timeline/skeleton";
import { VisitorScreenSkeleton } from "@/features/public/skeletons";
import {
  AdminAuditScreenSkeleton,
  AdminOverviewScreenSkeleton,
  AdminSettingsScreenSkeleton,
  AdminSystemScreenSkeleton,
  AdminUsersScreenSkeleton,
  AdminWebhooksScreenSkeleton,
  AdminWorkspacesScreenSkeleton,
  ApiKeyScreenSkeleton,
  ApiKeysScreenSkeleton,
  CalendarFeedScreenSkeleton,
  ConnectScreenSkeleton,
  MCPServersScreenSkeleton,
  NotificationsScreenSkeleton,
  PreferencesScreenSkeleton,
  ProfileScreenSkeleton,
  ProjectAccessScreenSkeleton,
  ProjectAgentsScreenSkeleton,
  ProjectAutomationScreenSkeleton,
  ProjectAutomationsScreenSkeleton,
  ProjectCodeScreenSkeleton,
  ProjectErrorSourcesScreenSkeleton,
  ProjectFieldsScreenSkeleton,
  ProjectGeneralScreenSkeleton,
  ProjectIssueTemplatesScreenSkeleton,
  ProjectReleasesScreenSkeleton,
  ProjectSprintsScreenSkeleton,
  ProjectStandardsScreenSkeleton,
  ProjectTransitionsScreenSkeleton,
  ProjectWorkflowScreenSkeleton,
  RunnersScreenSkeleton,
  SecurityScreenSkeleton,
  SettingsSidebarSkeleton,
  WorkspaceAgentsScreenSkeleton,
  WorkspaceConnectedProgramsScreenSkeleton,
  WorkspaceGeneralScreenSkeleton,
  WorkspaceGithubScreenSkeleton,
  WorkspaceLabelsScreenSkeleton,
  WorkspaceMembersScreenSkeleton,
  WorkspaceStandardsScreenSkeleton,
  WorkspaceTemplatesScreenSkeleton,
  WorkspaceTransferJiraScreenSkeleton,
  WorkspaceTransferScreenSkeleton,
} from "@/features/settings/skeletons";
import { LiveUpdates } from "@/features/shell/live-updates";
import { NotFound } from "@/features/shell/not-found";
import { PendingScreen } from "@/features/shell/pending";
import { lastWorkspace } from "@/features/shell/scope";
import {
  ProjectsScreenSkeleton,
  SidebarSkeleton,
  UserScreenSkeleton,
  WhatsNewScreenSkeleton,
} from "@/features/shell/skeletons";
import { PageLinkScreenSkeleton, WikiScreenSkeleton } from "@/features/wiki/skeletons";
import { isShortLink } from "@/lib/short-link";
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
import { lazyPart } from "./lib/lazy-part";

type Load = () => Promise<{ default: () => ReactNode }>;

/** What lies around screens. Loaded when it is first opened. */
function layout(load: Load): RouteComponent {
  return lazyPart(load);
}

/**
 * A screen. Its code is loaded when it is first opened, and until all it needs is there the skeleton
 * shows, which looks like it. src/components/skeletons.tsx says how to make one. The fixed type
 * keeps screens out of the router's type.
 */
function screen(skeleton: ComponentType, load: Load) {
  return { component: layout(load), staticData: { skeleton } };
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
    // A public screen needs neither, and the session may have ended without this tab hearing of it.
    if (markedAccount() && !location.pathname.startsWith("/public/")) {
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
  ...screen(SetupScreenSkeleton, () => import("@/features/auth/routes/setup")),
});

const inviteRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/invite/$token",
  ...screen(InviteScreenSkeleton, () => import("@/features/auth/routes/invite")),
});

const oauthAuthorizeRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/oauth/authorize",
  beforeLoad: async ({ context, location }) => {
    const account = await loadAccount(context.queryClient);
    if (!account) {
      throw redirect({ to: "/sign-in", search: { redirect: safePath(location.href) } });
    }
    return { account };
  },
  ...screen(OAuthAuthorizeScreenSkeleton, () => import("@/features/auth/routes/oauth-authorize")),
});

const resetPasswordRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/reset-password",
  validateSearch: (search): { token?: string } => ({ token: text(search.token) }),
  ...screen(ResetPasswordScreenSkeleton, () => import("@/features/auth/routes/reset-password")),
});

const verifyEmailRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/verify-email",
  validateSearch: (search): { token?: string } => ({ token: text(search.token) }),
  ...screen(VerifyEmailScreenSkeleton, () => import("@/features/auth/routes/verify-email")),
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
    if (account) {
      throw redirect({
        href: search.redirect ?? "/",
        reloadDocument: isShortLink(search.redirect),
      });
    }
  },
});

const signInRoute = createRoute({
  getParentRoute: () => guestRoute,
  path: "/sign-in",
  ...screen(SignInScreenSkeleton, () => import("@/features/auth/routes/sign-in")),
});

const registerRoute = createRoute({
  getParentRoute: () => guestRoute,
  path: "/register",
  ...screen(RegisterScreenSkeleton, () => import("@/features/auth/routes/register")),
});

const forgotPasswordRoute = createRoute({
  getParentRoute: () => guestRoute,
  path: "/forgot-password",
  ...screen(ForgotPasswordScreenSkeleton, () => import("@/features/auth/routes/forgot-password")),
});

/** A public project. Readable by everyone, signed in or not. */
const publicProjectRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/public/$projectId",
  validateSearch: (search): { view?: "list"; issue?: string } => ({
    view: search.view === "list" ? "list" : undefined,
    issue: text(search.issue),
  }),
  ...screen(PublicProjectScreenSkeleton, () => import("@/features/planning/routes/public-project")),
});

// The wiki and the release notes for visitors.

const publicWiki = () => import("@/features/public/routes/public-wiki");

const publicWikiRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/public/spaces/$spaceId",
  ...screen(VisitorScreenSkeleton, publicWiki),
});

const publicWikiPageRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/public/spaces/$spaceId/pages/$pageId",
  ...screen(VisitorScreenSkeleton, publicWiki),
});

const publicReleases = () => import("@/features/public/routes/public-releases");

const publicReleasesRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/public/$projectId/releases",
  ...screen(VisitorScreenSkeleton, publicReleases),
});

const publicReleaseRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/public/$projectId/releases/$releaseId",
  ...screen(VisitorScreenSkeleton, publicReleases),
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
    // Back from a provider, which knows only this page.
    const wanted = safePath(takeReturnPath());
    if (wanted) throw redirect({ href: wanted, reloadDocument: isShortLink(wanted) });
    const workspaces = await atHand(context.queryClient, workspacesQuery);
    const last = workspaces.find((workspace) => workspace.slug === lastWorkspace.get());
    const workspace = last ?? workspaces[0];
    if (workspace) throw redirect({ to: "/w/$slug", params: { slug: workspace.slug } });
  },
  component: layout(() => import("@/features/shell/routes/start")),
  staticData: { skeleton: HomeScreenSkeleton, sidebar: SidebarSkeleton },
});

// What visitors would get, before the switch is on.

const previewWiki = () => import("@/features/public/routes/preview-wiki");

/** The page whose switch a preview takes to be on, when it is not the whole wiki. */
const previewSearch = (
  search: Record<string, unknown>,
): { with_page?: string; with_children?: boolean } => ({
  with_page: text(search.with_page),
  with_children: search.with_children === true || search.with_children === "true" || undefined,
});

const previewWikiRoute = createRoute({
  getParentRoute: () => accountRoute,
  path: "/preview/wiki/$spaceId",
  validateSearch: previewSearch,
  ...screen(VisitorScreenSkeleton, previewWiki),
});

const previewWikiPageRoute = createRoute({
  getParentRoute: () => accountRoute,
  path: "/preview/wiki/$spaceId/pages/$pageId",
  validateSearch: previewSearch,
  ...screen(VisitorScreenSkeleton, previewWiki),
});

const previewReleasesRoute = createRoute({
  getParentRoute: () => accountRoute,
  path: "/preview/releases/$projectId",
  ...screen(VisitorScreenSkeleton, () => import("@/features/public/routes/preview-releases")),
});

const userRoute = createRoute({
  getParentRoute: () => accountRoute,
  path: "/u/$id",
  ...screen(UserScreenSkeleton, () => import("@/features/shell/routes/user")),
});

/** Where links to issues lead that name no workspace, such as those in mails. */
const issueLinkRoute = createRoute({
  getParentRoute: () => accountRoute,
  path: "/i/$ref",
  component: layout(() => import("@/features/shell/routes/issue-link")),
  staticData: { skeleton: IssuePageScreenSkeleton, sidebar: SidebarSkeleton },
});

/** The filled form of a new issue. Other programs link to it, and phones share to it. */
const newIssueLinkRoute = createRoute({
  getParentRoute: () => accountRoute,
  path: "/new",
  validateSearch: parseNewIssueLink,
  component: layout(() => import("@/features/issues/routes/new-issue-link")),
  staticData: { skeleton: HomeScreenSkeleton, sidebar: SidebarSkeleton },
});

const pageLinkRoute = createRoute({
  getParentRoute: () => accountRoute,
  path: "/p/$id",
  component: layout(() => import("@/features/wiki/routes/page-link")),
  staticData: { skeleton: PageLinkScreenSkeleton, sidebar: SidebarSkeleton },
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
  component: layout(() => import("@/features/shell/workspace-layout")),
  staticData: { sidebar: SidebarSkeleton },
});

const workspaceHomeRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "/",
  loader: (from) => workspaceView(from, "home"),
  ...screen(HomeScreenSkeleton, () => import("@/features/planning/routes/home")),
});

const newIssueRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "/new",
  validateSearch: parseNewIssueLink,
  ...screen(HomeScreenSkeleton, () => import("@/features/issues/routes/new-issue-link")),
});

const projectsRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "/projects",
  ...screen(ProjectsScreenSkeleton, () => import("@/features/shell/routes/workspace-home")),
});

const inboxRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "/inbox",
  loader: (from) => workspaceView(from, "inbox"),
  ...screen(InboxScreenSkeleton, () => import("@/features/planning/routes/inbox")),
});

const needsYouRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "/needs-you",
  ...screen(NeedsYouScreenSkeleton, () => import("@/features/issues/routes/needs-you")),
});

const conversationsRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "/conversations",
  validateSearch: (
    search: Record<string, unknown>,
  ): {
    tab?: "you" | "others" | "finished" | "all";
    id?: string;
    project?: string;
    with?: string;
    from?: string;
    to?: string;
  } => ({
    tab:
      search.tab === "others" || search.tab === "finished" || search.tab === "all"
        ? search.tab
        : undefined,
    id: text(search.id),
    project: text(search.project),
    with: text(search.with),
    from: text(search.from),
    to: text(search.to),
  }),
  ...screen(
    ConversationsScreenSkeleton,
    () => import("@/features/conversations/routes/conversations"),
  ),
});

const myIssuesRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "/my-issues",
  loader: (from) => workspaceView(from, "myIssues"),
  ...screen(MyIssuesScreenSkeleton, () => import("@/features/issues/routes/my-issues")),
});

const allIssuesRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "/issues",
  loader: (from) => workspaceView(from, "allIssues"),
  ...screen(AllIssuesScreenSkeleton, () => import("@/features/issues/routes/all-issues")),
});

const searchRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "/search",
  validateSearch: parsePlanningSearch,
  ...screen(SearchScreenSkeleton, () => import("@/features/planning/routes/search")),
});

const activityRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "/activity",
  validateSearch: parseActivitySearch,
  loader: (from) =>
    first(from, (place) => activityData(place, parseActivitySearch({ ...from.location.search }))),
  ...screen(ActivityScreenSkeleton, () => import("@/features/planning/routes/activity")),
});

const trashRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "/trash",
  loader: (from) => workspaceView(from, "trash"),
  ...screen(TrashScreenSkeleton, () => import("@/features/planning/routes/trash")),
});

const whatsNewRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "/whats-new",
  ...screen(WhatsNewScreenSkeleton, () => import("@/features/shell/routes/whats-new")),
});

const issueRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "/issue/$key",
  loader: (from) => first(from, (place, { key = "" }) => issueData(place, key)),
  ...screen(IssuePageScreenSkeleton, () => import("@/features/issues/routes/issue")),
});

const workspaceWikiRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "/wiki/{-$pageId}",
  loader: (from) =>
    first(from, (place, { pageId }) =>
      Promise.all([workspaceViewData("wiki", place), pageId && pageData(place, pageId)]),
    ),
  ...screen(WikiScreenSkeleton, () => import("@/features/wiki/routes/wiki")),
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
  component: layout(() => import("@/features/shell/project-layout")),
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
  ...screen(BoardScreenSkeleton, () => import("@/features/issues/routes/board")),
});

const listRoute = createRoute({
  getParentRoute: () => projectRoute,
  path: "/list",
  loader: (from) => view(from, "list"),
  ...screen(ListScreenSkeleton, () => import("@/features/issues/routes/list")),
});

const backlogRoute = createRoute({
  getParentRoute: () => projectRoute,
  path: "/backlog",
  loader: (from) => view(from, "backlog"),
  ...screen(BacklogScreenSkeleton, () => import("@/features/issues/routes/backlog")),
});

/** What strangers wrote on a public repository. Lines on the lists lead here while something waits. */
const fromGitHubRoute = createRoute({
  getParentRoute: () => projectRoute,
  path: "/from-github",
  validateSearch: (search): { show?: "later" | "declined" } => ({
    show: search.show === "later" || search.show === "declined" ? search.show : undefined,
  }),
  loader: (from) => view(from, "fromGitHub"),
  ...screen(FromGitHubScreenSkeleton, () => import("@/features/github-issues/routes/from-github")),
});

const calendarRoute = createRoute({
  getParentRoute: () => projectRoute,
  path: "/calendar",
  loader: (from) => view(from, "calendar"),
  ...screen(CalendarScreenSkeleton, () => import("@/features/planning/routes/calendar")),
});

const timelineRoute = createRoute({
  getParentRoute: () => projectRoute,
  path: "/timeline",
  loader: (from) => view(from, "timeline"),
  ...screen(TimelineScreenSkeleton, () => import("@/features/planning/routes/timeline")),
});

const sprintsRoute = createRoute({
  getParentRoute: () => projectRoute,
  path: "/sprints",
  loader: (from) => view(from, "sprints"),
  ...screen(SprintsScreenSkeleton, () => import("@/features/planning/routes/sprints")),
});

const projectAgentsPageRoute = createRoute({
  getParentRoute: () => projectRoute,
  path: "/agents",
  validateSearch: parseAgentsSearch,
  ...screen(AgentsScreenSkeleton, () => import("@/features/agents/routes/agents")),
});

const releasesRoute = createRoute({
  getParentRoute: () => projectRoute,
  path: "/releases",
  loader: (from) => view(from, "releases"),
  ...screen(ReleasesScreenSkeleton, () => import("@/features/planning/routes/releases")),
});

const releaseRoute = createRoute({
  getParentRoute: () => projectRoute,
  path: "/releases/$releaseId",
  loader: (from) => first(from, (place, { releaseId = "" }) => releaseData(place, releaseId)),
  ...screen(ReleaseScreenSkeleton, () => import("@/features/planning/routes/release")),
});

const reportsRoute = createRoute({
  getParentRoute: () => projectRoute,
  path: "/reports",
  loader: (from) => view(from, "reports"),
  ...screen(ReportsScreenSkeleton, () => import("@/features/planning/routes/reports")),
});

const projectWikiRoute = createRoute({
  getParentRoute: () => projectRoute,
  path: "/wiki/{-$pageId}",
  loader: (from) =>
    first(from, (place, { pageId }) =>
      Promise.all([viewData("wiki", place), pageId && pageData(place, pageId)]),
    ),
  ...screen(WikiScreenSkeleton, () => import("@/features/wiki/routes/wiki")),
});

// Settings

const settingsRoute = createRoute({
  getParentRoute: () => accountRoute,
  path: "/settings",
  component: layout(() => import("@/features/settings/layout")),
  staticData: { sidebar: SettingsSidebarSkeleton },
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
  ...screen(ProfileScreenSkeleton, () => import("@/features/settings/routes/profile")),
});

const preferencesRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: "/preferences",
  ...screen(PreferencesScreenSkeleton, () => import("@/features/settings/routes/preferences")),
});

const notificationsRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: "/notifications",
  ...screen(NotificationsScreenSkeleton, () => import("@/features/settings/routes/notifications")),
});

const securityRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: "/security",
  ...screen(SecurityScreenSkeleton, () => import("@/features/settings/routes/security")),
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
  ...screen(CalendarFeedScreenSkeleton, () => import("@/features/settings/routes/calendar-feed")),
});

const apiKeysRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: "/api-keys",
  validateSearch: (search): { of?: string } => ({ of: text(search.of) }),
  ...screen(ApiKeysScreenSkeleton, () => import("@/features/settings/routes/api-keys")),
});

const apiKeyRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: "/api-keys/$keyId",
  ...screen(ApiKeyScreenSkeleton, () => import("@/features/settings/routes/api-key")),
});

const connectRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: "/connect",
  validateSearch: (search): { program?: string } => ({ program: text(search.program) }),
  ...screen(ConnectScreenSkeleton, () => import("@/features/settings/routes/connect")),
});

const runnersRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: "/runners",
  validateSearch: (
    search: Record<string, unknown>,
  ): { signIn?: string; runner?: string; back?: string } => ({
    signIn: typeof search.signIn === "string" ? search.signIn : undefined,
    runner: typeof search.runner === "string" ? search.runner : undefined,
    back: typeof search.back === "string" ? search.back : undefined,
  }),
  ...screen(RunnersScreenSkeleton, () => import("@/features/settings/routes/runners")),
});

const mcpServersRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: "/mcp-servers",
  ...screen(MCPServersScreenSkeleton, () => import("@/features/settings/routes/mcp-servers")),
});

const workspaceSettingsRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: "/w/$slug",
  loader: (from) => first(from, workspaceData),
  component: layout(() => import("@/features/settings/workspace-scope")),
});

const workspaceGeneralRoute = createRoute({
  getParentRoute: () => workspaceSettingsRoute,
  path: "/general",
  ...screen(
    WorkspaceGeneralScreenSkeleton,
    () => import("@/features/settings/routes/workspace-general"),
  ),
});

const workspaceMembersRoute = createRoute({
  getParentRoute: () => workspaceSettingsRoute,
  path: "/members",
  ...screen(
    WorkspaceMembersScreenSkeleton,
    () => import("@/features/settings/routes/workspace-members"),
  ),
});

const workspaceAgentsRoute = createRoute({
  getParentRoute: () => workspaceSettingsRoute,
  path: "/agents",
  ...screen(
    WorkspaceAgentsScreenSkeleton,
    () => import("@/features/settings/routes/workspace-agents"),
  ),
});

const workspaceConnectedProgramsRoute = createRoute({
  getParentRoute: () => workspaceSettingsRoute,
  path: "/connected-programs",
  ...screen(
    WorkspaceConnectedProgramsScreenSkeleton,
    () => import("@/features/settings/routes/workspace-connected-programs"),
  ),
});

const workspaceLabelsRoute = createRoute({
  getParentRoute: () => workspaceSettingsRoute,
  path: "/labels",
  ...screen(
    WorkspaceLabelsScreenSkeleton,
    () => import("@/features/settings/routes/workspace-labels"),
  ),
});

const workspaceStandardsRoute = createRoute({
  getParentRoute: () => workspaceSettingsRoute,
  path: "/standards",
  ...screen(
    WorkspaceStandardsScreenSkeleton,
    () => import("@/features/settings/routes/workspace-standards"),
  ),
});

const workspaceTemplatesRoute = createRoute({
  getParentRoute: () => workspaceSettingsRoute,
  path: "/templates",
  ...screen(
    WorkspaceTemplatesScreenSkeleton,
    () => import("@/features/settings/routes/workspace-templates"),
  ),
});

const workspaceGithubRoute = createRoute({
  getParentRoute: () => workspaceSettingsRoute,
  path: "/github",
  ...screen(
    WorkspaceGithubScreenSkeleton,
    () => import("@/features/settings/routes/workspace-github"),
  ),
});

const workspaceTransferRoute = createRoute({
  getParentRoute: () => workspaceSettingsRoute,
  path: "/transfer",
  ...screen(
    WorkspaceTransferScreenSkeleton,
    () => import("@/features/settings/routes/workspace-transfer"),
  ),
});

const workspaceTransferJiraRoute = createRoute({
  getParentRoute: () => workspaceSettingsRoute,
  path: "/transfer/jira",
  validateSearch: (search): { import?: string; connection?: string } => ({
    import: text(search.import),
    connection: text(search.connection),
  }),
  ...screen(
    WorkspaceTransferJiraScreenSkeleton,
    () => import("@/features/settings/routes/workspace-transfer-jira"),
  ),
});

const projectSettingsRoute = createRoute({
  getParentRoute: () => workspaceSettingsRoute,
  path: "/p/$projectKey",
  loader: (from) => first(from, projectData),
  component: layout(() => import("@/features/shell/project-layout")),
});

const projectGeneralRoute = createRoute({
  getParentRoute: () => projectSettingsRoute,
  path: "/general",
  ...screen(
    ProjectGeneralScreenSkeleton,
    () => import("@/features/settings/routes/project-general"),
  ),
});

const projectAccessRoute = createRoute({
  getParentRoute: () => projectSettingsRoute,
  path: "/access",
  ...screen(ProjectAccessScreenSkeleton, () => import("@/features/settings/routes/project-access")),
});

const projectAgentsRoute = createRoute({
  getParentRoute: () => projectSettingsRoute,
  path: "/agents",
  ...screen(ProjectAgentsScreenSkeleton, () => import("@/features/settings/routes/project-agents")),
});

const projectWorkflowRoute = createRoute({
  getParentRoute: () => projectSettingsRoute,
  path: "/workflow",
  ...screen(
    ProjectWorkflowScreenSkeleton,
    () => import("@/features/settings/routes/project-workflow"),
  ),
});

const projectTransitionsRoute = createRoute({
  getParentRoute: () => projectSettingsRoute,
  path: "/transitions",
  ...screen(
    ProjectTransitionsScreenSkeleton,
    () => import("@/features/settings/routes/project-transitions"),
  ),
});

const projectAutomationsRoute = createRoute({
  getParentRoute: () => projectSettingsRoute,
  path: "/automations",
  ...screen(
    ProjectAutomationsScreenSkeleton,
    () => import("@/features/settings/routes/project-automations"),
  ),
});

const projectAutomationNewRoute = createRoute({
  getParentRoute: () => projectSettingsRoute,
  path: "/automations/new",
  validateSearch: (search): { example?: string } => ({ example: text(search.example) }),
  ...screen(
    ProjectAutomationScreenSkeleton,
    () => import("@/features/settings/routes/project-automation"),
  ),
});

const projectAutomationRoute = createRoute({
  getParentRoute: () => projectSettingsRoute,
  path: "/automations/$automationId",
  validateSearch: (search): { tab?: string } => ({ tab: text(search.tab) }),
  ...screen(
    ProjectAutomationScreenSkeleton,
    () => import("@/features/settings/routes/project-automation"),
  ),
});

const projectFieldsRoute = createRoute({
  getParentRoute: () => projectSettingsRoute,
  path: "/fields",
  ...screen(ProjectFieldsScreenSkeleton, () => import("@/features/settings/routes/project-fields")),
});

const projectStandardsRoute = createRoute({
  getParentRoute: () => projectSettingsRoute,
  path: "/standards",
  ...screen(
    ProjectStandardsScreenSkeleton,
    () => import("@/features/settings/routes/project-standards"),
  ),
});

const projectIssueTemplatesRoute = createRoute({
  getParentRoute: () => projectSettingsRoute,
  path: "/issue-templates",
  ...screen(
    ProjectIssueTemplatesScreenSkeleton,
    () => import("@/features/settings/routes/project-issue-templates"),
  ),
});

const projectSprintsRoute = createRoute({
  getParentRoute: () => projectSettingsRoute,
  path: "/sprints",
  ...screen(
    ProjectSprintsScreenSkeleton,
    () => import("@/features/settings/routes/project-sprints"),
  ),
});

const projectReleasesRoute = createRoute({
  getParentRoute: () => projectSettingsRoute,
  path: "/releases",
  ...screen(
    ProjectReleasesScreenSkeleton,
    () => import("@/features/settings/routes/project-releases"),
  ),
});

const projectCodeRoute = createRoute({
  getParentRoute: () => projectSettingsRoute,
  path: "/code",
  ...screen(ProjectCodeScreenSkeleton, () => import("@/features/settings/routes/project-code")),
});

const projectErrorSourcesRoute = createRoute({
  getParentRoute: () => projectSettingsRoute,
  path: "/error-sources",
  ...screen(
    ProjectErrorSourcesScreenSkeleton,
    () => import("@/features/settings/routes/project-error-sources"),
  ),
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
  ...screen(AdminOverviewScreenSkeleton, () => import("@/features/settings/routes/admin-overview")),
});

const adminUsersRoute = createRoute({
  getParentRoute: () => adminRoute,
  path: "/users",
  ...screen(AdminUsersScreenSkeleton, () => import("@/features/settings/routes/admin-users")),
});

const adminWorkspacesRoute = createRoute({
  getParentRoute: () => adminRoute,
  path: "/workspaces",
  ...screen(
    AdminWorkspacesScreenSkeleton,
    () => import("@/features/settings/routes/admin-workspaces"),
  ),
});

const adminAuditRoute = createRoute({
  getParentRoute: () => adminRoute,
  path: "/audit",
  ...screen(AdminAuditScreenSkeleton, () => import("@/features/settings/routes/admin-audit")),
});

const adminSystemRoute = createRoute({
  getParentRoute: () => adminRoute,
  path: "/system",
  ...screen(AdminSystemScreenSkeleton, () => import("@/features/settings/routes/admin-system")),
});

const adminSettingsRoute = createRoute({
  getParentRoute: () => adminRoute,
  path: "/settings",
  ...screen(AdminSettingsScreenSkeleton, () => import("@/features/settings/routes/admin-settings")),
});

const adminWebhooksRoute = createRoute({
  getParentRoute: () => adminRoute,
  path: "/webhooks",
  ...screen(AdminWebhooksScreenSkeleton, () => import("@/features/settings/routes/admin-webhooks")),
});

const routeTree = rootRoute.addChildren([
  setupRoute,
  inviteRoute,
  oauthAuthorizeRoute,
  resetPasswordRoute,
  verifyEmailRoute,
  publicProjectRoute,
  publicWikiRoute,
  publicWikiPageRoute,
  publicReleasesRoute,
  publicReleaseRoute,
  guestRoute.addChildren([signInRoute, registerRoute, forgotPasswordRoute]),
  accountRoute.addChildren([
    startRoute,
    previewWikiRoute,
    previewWikiPageRoute,
    previewReleasesRoute,
    userRoute,
    issueLinkRoute,
    newIssueLinkRoute,
    pageLinkRoute,
    workspaceRoute.addChildren([
      workspaceHomeRoute,
      newIssueRoute,
      projectsRoute,
      inboxRoute,
      needsYouRoute,
      conversationsRoute,
      myIssuesRoute,
      allIssuesRoute,
      searchRoute,
      activityRoute,
      trashRoute,
      whatsNewRoute,
      issueRoute,
      workspaceWikiRoute,
      projectRoute.addChildren([
        projectHomeRoute,
        boardRoute,
        listRoute,
        backlogRoute,
        fromGitHubRoute,
        calendarRoute,
        timelineRoute,
        sprintsRoute,
        projectAgentsPageRoute,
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
      connectRoute,
      runnersRoute,
      mcpServersRoute,
      calendarFeedRoute,
      accountSecurityRoute,
      workspaceSettingsRoute.addChildren([
        workspaceGeneralRoute,
        workspaceMembersRoute,
        workspaceAgentsRoute,
        workspaceConnectedProgramsRoute,
        workspaceLabelsRoute,
        workspaceStandardsRoute,
        workspaceTemplatesRoute,
        workspaceGithubRoute,
        workspaceTransferRoute,
        workspaceTransferJiraRoute,
        projectSettingsRoute.addChildren([
          projectGeneralRoute,
          projectAccessRoute,
          projectAgentsRoute,
          projectWorkflowRoute,
          projectTransitionsRoute,
          projectAutomationsRoute,
          projectAutomationNewRoute,
          projectAutomationRoute,
          projectFieldsRoute,
          projectStandardsRoute,
          projectIssueTemplatesRoute,
          projectSprintsRoute,
          projectReleasesRoute,
          projectCodeRoute,
          projectErrorSourcesRoute,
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
  const retry = async () => {
    await retryFailed(error);
    reset();
    void current.invalidate();
  };
  return <ErrorState error={error} onRetry={() => void retry()} />;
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
    defaultPendingComponent: PendingScreen,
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
