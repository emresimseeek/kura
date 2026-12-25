import type { QueryClient } from "@tanstack/react-query";
import { keys } from "@/api/keys";
import { markedAccount } from "@/api/session";
import type { Account } from "@/api/types";
import { loadIssuePanel, loadNewIssue } from "@/features/issues/lazy";
import { lastWorkspace } from "@/features/shell/scope";
import { dataAhead } from "./first-data";
import type { router as appRouter } from "./router";

type Router = typeof appRouter;

const loadChunk = (router: Router, route: Router["routesByPath"][keyof Router["routesByPath"]]) =>
  Promise.resolve(router.loadRouteChunk(route)).catch(() => {});

/** Asks for the code of the first screen while the account and the data are still on their way. */
export function loadFirstScreen(router: Router) {
  // Without a session it is not the screen in the address that opens.
  if (!markedAccount()) return;
  const { pathname, search } = window.location;
  const path = pathname === "/" && lastWorkspace.get() ? `/w/${lastWorkspace.get()}` : pathname;
  const [routes] = router.getMatchedRoutes(path);
  for (const route of routes) void router.loadRouteChunk(route)?.catch(() => {});
  if (new URLSearchParams(search).has("issue")) void loadIssuePanel();
}

/** The screens of a project, in the order of the sidebar. */
const screens = [
  "/w/$slug/p/$projectKey/board",
  "/w/$slug/p/$projectKey/list",
  "/w/$slug/p/$projectKey/backlog",
  "/w/$slug/p/$projectKey/calendar",
  "/w/$slug/p/$projectKey/timeline",
  "/w/$slug/p/$projectKey/sprints",
  "/w/$slug/p/$projectKey/releases",
  "/w/$slug/p/$projectKey/releases/$releaseId",
  "/w/$slug/p/$projectKey/reports",
  "/w/$slug/p/$projectKey/wiki/{-$pageId}",
] as const;

const idle = () =>
  new Promise<void>((resolve) => {
    if ("requestIdleCallback" in window) window.requestIdleCallback(() => resolve());
    else setTimeout(resolve, 200);
  });

/** Lets everything else go first: the browser has to be idle, and nothing may be on its way. */
async function quiet(client: QueryClient) {
  await idle();
  while (client.isFetching() > 0) {
    await new Promise((resolve) => setTimeout(resolve, 100));
    await idle();
  }
}

interface ConnectionInfo {
  saveData?: boolean;
  effectiveType?: "slow-2g" | "2g" | "3g" | "4g";
}

/** Skips background loading when the browser asks to save data or reports a slow connection. */
export function savesData(): boolean {
  const { connection } = navigator as { connection?: ConnectionInfo };
  if (connection?.saveData === true) return true;
  return (
    connection?.effectiveType === "slow-2g" ||
    connection?.effectiveType === "2g" ||
    connection?.effectiveType === "3g"
  );
}

/**
 * Once a screen of a project is there, loads the code and the data of the others while nothing else
 * happens, so that they open at once.
 */
export function loadAhead(router: Router, client: QueryClient) {
  let project = "";
  router.subscribe("onRendered", async () => {
    const params: { slug?: string; projectKey?: string } =
      router.state.matches.at(-1)?.params ?? {};
    const { slug, projectKey } = params;
    const here = projectKey ? `${slug}/${projectKey}` : "";
    if (here === project) return;
    project = here;
    const account = client.getQueryData<Account>(keys.account);
    if (!slug || !here || !account || savesData()) return;

    const turn = async () => {
      await quiet(client);
      // Another project is open by now, or someone else is signed in.
      const now = client.getQueryData<Account>(keys.account);
      if (project !== here || now?.id !== account.id) throw new Error("No longer needed");
    };
    try {
      await turn();
      await loadIssuePanel();
      for (const path of screens) {
        await turn();
        await loadChunk(router, router.routesByPath[path]);
      }
      await turn();
      await loadNewIssue();
      await dataAhead({ client, account, slug, projectKey, onlyMissing: true }, turn);
    } catch {
      // What is not there is loaded when it is needed.
    }
  });
}
