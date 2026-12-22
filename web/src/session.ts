import type { QueryClient } from "@tanstack/react-query";
import { setUnauthenticatedHandler } from "@/api/client";
import { keys } from "@/api/keys";
import { followSession, sessionExpired } from "@/api/session";
import { clearDrafts } from "@/lib/drafts";
import type { router as appRouter } from "@/router";

/** When the session ends, here or in another tab, forgets everything and opens sign-in. */
export function watchSession(queryClient: QueryClient, router: typeof appRouter) {
  const forget = () => {
    queryClient.clear();
    void router.navigate({ to: "/sign-in", search: { redirect: router.state.location.href } });
  };
  setUnauthenticatedHandler(() => {
    sessionExpired();
    // Without an account in the cache there was no session to lose, and the route guards decide.
    if (queryClient.getQueryData(keys.account)) forget();
  });
  followSession(queryClient, {
    onExpired: forget,
    onSignedOut: () => {
      clearDrafts();
      window.location.assign("/sign-in");
    },
    onOther: () => window.location.assign("/"),
  });
}
